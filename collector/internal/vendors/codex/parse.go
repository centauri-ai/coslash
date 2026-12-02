package codex

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/centauri-ai/coslash/collector/internal/backgroundexec"
	"github.com/centauri-ai/coslash/collector/internal/session"
	"github.com/centauri-ai/coslash/collector/internal/vendors"
)

type codexSessionAnalysis struct {
	browserUse       bool
	sessionID        string
	forkedFromID     string
	parentThreadID   string
	subagentRole     string
	agentNickname    string
	taskName         string
	workingDirectory string

	recordedDirectories map[string]session.RecordedDirectory

	branch           *string
	repository       *string
	entrypoint       *string
	model            string
	timestamps       session.TimestampRange
	turnStartTime    *int64
	activeDurationMs int64
	firstUserPrompt  string
	prompts          int
	turnFinalReply   string
	turnPlanText     string
	turnPlanMode     bool
	turns            int
	toolUseCount     int
	compactions      int
	tokenInfo        *codexTokenInfo
	spawns           map[string]vendors.SpawnState
	tokenSamples     []codexTokenSample
	commands         session.CommandLog
	skills           codexSkills
	commitLog        []session.CommitObservation
	pullRequests     []session.PullRequestLink
	fileEdits        *session.FileEditSet
	digest           session.DigestLog
	plan             []planStep
	turnActive       bool
	waitingForInput  bool
	approvalPending  bool
	lastTurnAborted  bool
	inReview         bool
}

func completedPlanReply(reply string) (string, bool) {
	text := strings.TrimSpace(reply)
	if strings.HasPrefix(text, "<proposed_plan>") && strings.HasSuffix(text, "</proposed_plan>") {
		plan := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(text, "<proposed_plan>"), "</proposed_plan>"))
		return plan, plan != ""
	}
	lower := strings.ToLower(text)
	if !strings.HasPrefix(lower, "# plan") {
		return text, false
	}
	rest := text[len("# plan"):]
	return text, rest == "" || strings.ContainsAny(rest[:1], " \t\r\n:")
}

// Review mode's own generated instruction is not a user turn
func (analysis *codexSessionAnalysis) notePrompt(prompt string, timestamp *int64) {
	analysis.waitingForInput = false
	analysis.approvalPending = false
	analysis.prompts++
	if analysis.firstUserPrompt == "" {
		analysis.firstUserPrompt = prompt
	}
	category := session.DigestUser
	if analysis.prompts == 1 {
		category = session.DigestFirstPrompt
	}
	ts := int64(0)
	if timestamp != nil {
		ts = *timestamp
	}
	analysis.digest.Push(analysis.prompts, category, prompt, ts)
}

func (analysis *codexSessionAnalysis) noteFileChanges(changes codexPatchChanges) {
	for _, entry := range changes {
		change := entry.Change
		isNew := change.Type == "add"
		additions, deletions := unifiedDiffStat(change.UnifiedDiff)
		if change.UnifiedDiff == "" && isNew {
			additions = session.CountLines(change.Content)
		}
		analysis.fileEdits.Add(entry.Path, additions, deletions, isNew)
		if change.UnifiedDiff != "" {
			analysis.fileEdits.Patch(entry.Path, change.UnifiedDiff)
		} else if isNew {
			analysis.fileEdits.Change(entry.Path, "", change.Content)
		}
	}
}

func (analysis *codexSessionAnalysis) noteSubagentStarted(id string, timestamp *int64) {
	if id == "" {
		return
	}
	if _, exists := analysis.spawns[id]; exists {
		return
	}
	turn := max(analysis.prompts, 1)
	analysis.spawns[id] = vendors.SpawnState{Turn: &turn}
	ts := int64(0)
	if timestamp != nil {
		ts = *timestamp
	}
	analysis.digest.PushSubagent(analysis.prompts, id, ts)
}

func (analysis *codexSessionAnalysis) noteCompaction(timestamp *int64) {
	analysis.compactions++
	ts := int64(0)
	if timestamp != nil {
		ts = *timestamp
	}
	analysis.digest.Push(analysis.prompts,
		session.DigestCompaction,
		fmt.Sprintf("context compacted (%d)", analysis.compactions),
		ts,
	)
}

func completedItemText(item codexItem) string {
	text := make([]string, 0, len(item.Content))
	for _, content := range item.Content {
		if content.Text != "" {
			text = append(text, content.Text)
		}
	}
	return strings.Join(text, "\n")
}

// codexFork carries what the fork stage needs: the rollout's cumulative
// token_count sequence and its fork parent, if any.
type codexFork struct {
	forkedFromID string
	samples      []codexTokenSample
}

type parsedSession struct {
	transcript *vendors.ParsedSession
	fork       codexFork
}

// parseTranscript returns shared facts without applying fork normalization.
func parseTranscript(
	ctx context.Context,
	source vendors.ReadSource,
	path string,
	needsApproval func(string, string) bool,
) (*vendors.ParsedSession, error) {
	parsed, err := parseSource(ctx, source, path, needsApproval)
	if err != nil || parsed == nil {
		return nil, err
	}
	return parsed.transcript, nil
}

func parseSource(
	ctx context.Context,
	source vendors.ReadSource,
	path string,
	needsApproval func(string, string) bool,
) (*parsedSession, error) {
	analysis, err := analyzeCodexSessionSource(ctx, source, path, needsApproval)
	if err != nil {
		return nil, err
	}
	if analysis.subagentRole == guardianRole {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	parsed := &vendors.ParsedSession{
		Session:         analysis.unifiedSession(path),
		LogPath:         path,
		LogModifiedAtMs: vendors.SourceModificationTime(source, path),
		ParentID:        analysis.parentThreadID,
		InTurn:          analysis.turnActive,
		Stopped:         analysis.lastTurnAborted,
		Spawns:          analysis.spawns,
		Commands:        analysis.commands.Labelled(),
	}
	if (analysis.waitingForInput || analysis.approvalPending) && parsed.InTurn {
		status := "waiting"
		parsed.Session.Status = &status
	}
	if parsed.ParentID != "" {
		// Codex does not ship agent description
		parsed.Name = cmp.Or(analysis.taskName, analysis.firstUserPrompt, analysis.agentNickname)
		parsed.SpawnKey = parsed.Session.ID
	} else {
		parsed.Name = analysis.firstUserPrompt
	}
	return &parsedSession{
		transcript: parsed,
		fork:       codexFork{forkedFromID: forkParentID(path, analysis.forkedFromID), samples: analysis.tokenSamples},
	}, nil
}

func forkParentID(path, metadataID string) string {
	if metadataID != "" {
		return metadataID
	}
	ids := rolloutIDs(path)
	if len(ids) < 2 {
		return ""
	}
	return ids[len(ids)-2]
}

func analyzeCodexSessionSource(
	ctx context.Context,
	source vendors.ReadSource,
	file string,
	needsApproval func(string, string) bool,
) (*codexSessionAnalysis, error) {
	rows, err := vendors.ParseJSONLSource[codexRow](ctx, source, file)
	if err != nil {
		return nil, err
	}
	questionAnswers, err := questionAnswersByCall(ctx, rows)
	if err != nil {
		return nil, err
	}
	completedCalls, err := completedCallIDs(ctx, rows)
	if err != nil {
		return nil, err
	}
	commitLog, err := commitObservationsByCall(ctx, rows)
	if err != nil {
		return nil, err
	}
	pullRequests, err := pullRequestLinksContext(ctx, rows, SessionIDFromRollout(file))
	if err != nil {
		return nil, err
	}
	ownIDs := rolloutIDs(file)
	var metas []codexMeta
	analysis := &codexSessionAnalysis{
		spawns:       map[string]vendors.SpawnState{},
		fileEdits:    session.NewFileEditSet(),
		commitLog:    commitLog,
		pullRequests: pullRequests,
	}
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var timestamp *int64
		if row.Timestamp != "" {
			milliseconds, err := session.RFC3339ToUnixEpoch(row.Timestamp)
			if err != nil {
				log.Printf("%s: skipping unparseable timestamp %q: %v", file, row.Timestamp, err)
			} else {
				timestamp = &milliseconds
				analysis.timestamps.Note(milliseconds)
			}
		}
		switch row.Type {
		case "session_meta":
			analysis.sessionID = row.Payload.SessionID
			analysis.workingDirectory = row.Payload.Cwd
			if row.Payload.Originator != "" {
				analysis.entrypoint = &row.Payload.Originator
			}
			if row.Payload.Git != nil && row.Payload.Git.Branch != "" {
				analysis.branch = &row.Payload.Git.Branch
			}
			meta := codexMeta{
				payloadID:        row.Payload.ID,
				sessionID:        row.Payload.SessionID,
				forkedFromID:     row.Payload.ForkedFromID,
				parentThreadID:   row.Payload.ParentThreadID,
				subagentRole:     subagentRole(row.Payload.Source),
				agentNickname:    row.Payload.AgentNickname,
				workingDirectory: row.Payload.Cwd,
				entrypoint:       row.Payload.Originator,
			}
			if row.Payload.Git != nil {
				meta.branch = row.Payload.Git.Branch
				meta.repository = session.CanonicalOriginURL(row.Payload.Git.RepositoryURL)
			}
			if timestamp != nil {
				meta.at = *timestamp
			}
			metas = append(metas, meta)
		case "turn_context":
			if row.Payload.Model != "" {
				analysis.model = row.Payload.Model
			}
			if row.Payload.Mode.Mode != "" {
				analysis.turnPlanMode = row.Payload.Mode.Mode == "plan"
			}
		case "compacted":
			analysis.noteCompaction(timestamp)
		case "event_msg":
			switch row.Payload.Type {
			case "item_completed":
				item := row.Payload.Item
				switch item.Type {
				case "UserMessage":
					message := completedItemText(item)
					if !analysis.inReview && message != "" && !session.IsHarnessWrapped(message) {
						analysis.notePrompt(message, timestamp)
					}
				case "AgentMessage":
					if item.Phase == "final_answer" || item.Phase == "" {
						analysis.turnFinalReply = strings.TrimSpace(completedItemText(item))
					}
				case "Plan":
					analysis.turnPlanText = strings.TrimSpace(item.Text)
				case "FileChange":
					analysis.noteFileChanges(item.Changes)
				case "SubAgentActivity":
					if item.Kind == "started" {
						analysis.noteSubagentStarted(item.AgentThreadID, timestamp)
					}
				}
			case "user_message":
				if analysis.inReview {
					continue
				}
				if row.Payload.Message != "" && !session.IsHarnessWrapped(row.Payload.Message) {
					prompt := promptText(row.Payload.Message)
					if prompt == "" {
						prompt = row.Payload.Message
					}
					analysis.notePrompt(prompt, timestamp)
				}
			case "entered_review_mode":
				analysis.inReview = true
				review := "/review"
				if row.Payload.UserFacingHint != "" {
					review += " · " + row.Payload.UserFacingHint
				}
				analysis.notePrompt(review, timestamp)
			case "exited_review_mode":
				analysis.inReview = false
			case "sub_agent_activity":
				if row.Payload.Kind == "started" {
					analysis.noteSubagentStarted(row.Payload.AgentThreadID, timestamp)
				}
			case "agent_message":
				if row.Payload.Phase == "final_answer" || row.Payload.Phase == "" {
					analysis.turnFinalReply = strings.TrimSpace(row.Payload.Message)
				}
			case "token_count":
				if row.Payload.Info != nil {
					analysis.tokenInfo = row.Payload.Info
					analysis.tokenSamples = append(analysis.tokenSamples, codexTokenSample{
						model: analysis.model,
						usage: row.Payload.Info.TotalTokenUsage,
					})
				}
			case "context_compacted":
				analysis.noteCompaction(timestamp)
			case "task_started":
				if !analysis.turnActive {
					analysis.turnFinalReply = ""
					analysis.turnPlanText = ""
					if row.Payload.ModeKind != "" {
						analysis.turnPlanMode = row.Payload.ModeKind == "plan"
					}
					analysis.turnStartTime = timestamp
					analysis.turns++
				}
				analysis.turnActive = true
			case "task_complete", "turn_aborted":
				if row.Payload.Type == "task_complete" && analysis.turnActive &&
					analysis.prompts > 0 && (analysis.turnPlanText != "" || analysis.turnFinalReply != "") {
					ts := int64(0)
					if timestamp != nil {
						ts = *timestamp
					}
					category, description := session.DigestRecap, analysis.turnFinalReply
					if analysis.turnPlanText != "" {
						category, description = session.DigestPlan, analysis.turnPlanText
					} else if analysis.turnPlanMode {
						if plan, ok := completedPlanReply(description); ok {
							category, description = session.DigestPlan, plan
						}
					}
					analysis.digest.Push(
						analysis.prompts,
						category,
						description,
						ts,
					)
				}
				analysis.turnFinalReply = ""
				analysis.turnPlanText = ""
				analysis.turnPlanMode = false
				analysis.lastTurnAborted = row.Payload.Type == "turn_aborted"
				analysis.turnActive = false
				if analysis.turnStartTime != nil && timestamp != nil {
					if span := *timestamp - *analysis.turnStartTime; span > 0 {
						analysis.activeDurationMs += span
					}
					analysis.turnStartTime = nil
				}
			case "patch_apply_end":
				analysis.noteFileChanges(row.Payload.Changes)
			}
		case "response_item":
			analysis.skills.note(row.Payload)
			if (row.Payload.Type == "function_call_output" || row.Payload.Type == "custom_tool_call_output") &&
				analysis.commands.Pending(row.Payload.CallID) {
				result := decodeCodexCommandResult(row.Payload.Output)
				analysis.commands.AttachOutput(row.Payload.CallID, session.TruncateOutput(result.output))
			}
			switch row.Payload.Type {
			case "agent_message":
				if analysis.taskName == "" {
					analysis.taskName = assignedTaskName(row.Payload)
				}
			case "custom_tool_call", "function_call":
				analysis.toolUseCount++
				analysis.browserUse = analysis.browserUse || session.BrowserTool(row.Payload.Name)
				if row.Payload.Name == "exec" || row.Payload.Name == "exec_command" {
					analysis.browserUse = analysis.browserUse || (row.Payload.Name == "exec" && session.BrowserScript(payloadText(row.Payload)))
					for _, command := range commandsFrom(row.Payload) {
						analysis.browserUse = analysis.browserUse || session.BrowserCommand(command)
					}
				}
				if command, ok := commandFrom(row.Payload); ok {
					analysis.commands.NoteCall(row.Payload.CallID, command, "")
				}
				if questions := questionsFrom(row.Payload); len(questions) > 0 {
					answers, answered := questionAnswers[row.Payload.CallID]
					_, completed := completedCalls[row.Payload.CallID]
					analysis.waitingForInput = analysis.waitingForInput ||
						(!answered && !completed)
					for _, question := range questions {
						answer := strings.Join(answers[question.id].values(), ", ")
						ts := int64(0)
						if timestamp != nil {
							ts = *timestamp
						}
						analysis.digest.PushQuestion(analysis.prompts, question.text, answer, ts)
					}
				}
				if commands := execApprovalCommands(row.Payload); len(commands) > 0 {
					_, completed := completedCalls[row.Payload.CallID]
					// allow-once decisions are not in the rollout, so keep Waiting until
					// tool output. Consume serverRequest/resolved if live events are added.
					for _, command := range commands {
						analysis.approvalPending = analysis.approvalPending ||
							(!completed && needsApproval(command, analysis.workingDirectory))
						if err := ctx.Err(); err != nil {
							return nil, err
						}
					}
				}
				analysis.notePlan(row.Payload, timestamp)
			case "function_call_output":
				if id := spawnedAgentID(row.Payload.Output); id != "" {
					turn := max(analysis.prompts, 1)
					analysis.spawns[id] = vendors.SpawnState{Turn: &turn}
					ts := int64(0)
					if timestamp != nil {
						ts = *timestamp
					}
					analysis.digest.PushSubagent(analysis.prompts, id, ts)
				}
				analysis.notePlan(row.Payload, timestamp)
			}
		}
	}
	// Lineage, parentage, and context all come from the rollout's OWN meta —
	// a fork's inlined ancestor metas must not win last-write on cwd/branch.
	own := ownMeta(metas, ownIDs)
	analysis.sessionID = own.sessionID
	analysis.forkedFromID = own.forkedFromID
	analysis.parentThreadID = own.parentThreadID
	analysis.subagentRole = own.subagentRole
	analysis.agentNickname = own.agentNickname
	analysis.workingDirectory = own.workingDirectory
	ownID := cmp.Or(own.payloadID, own.sessionID)
	if len(metas) > 1 && ownID != "" {
		analysis.recordedDirectories = map[string]session.RecordedDirectory{}
		for _, m := range metas {
			if cmp.Or(m.payloadID, m.sessionID) == ownID {
				session.NoteDirectory(analysis.recordedDirectories, m.workingDirectory, m.repository, m.at)
			}
		}
	}
	analysis.branch = nil
	if own.branch != "" {
		analysis.branch = &own.branch
	}
	analysis.repository = nil
	if own.repository != "" {
		analysis.repository = &own.repository
	}
	analysis.entrypoint = nil
	if own.entrypoint != "" {
		analysis.entrypoint = &own.entrypoint
	}
	return analysis, nil
}

// ownMeta finds the rollout's own meta among the ancestor metas a fork inlines.
// A fork may label its newest meta with any filename ID, so row recency takes
// precedence over which matching ancestor ID the row carries.
func ownMeta(metas []codexMeta, ownIDs []string) codexMeta {
	if len(metas) == 0 {
		return codexMeta{}
	}
	for i := len(metas) - 1; i >= 0; i-- {
		meta := metas[i]
		if slices.Contains(ownIDs, cmp.Or(meta.payloadID, meta.sessionID)) {
			return meta
		}
	}
	isAncestor := make(map[string]struct{}, len(metas))
	for _, meta := range metas {
		if meta.forkedFromID != "" {
			isAncestor[meta.forkedFromID] = struct{}{}
		}
	}
	head := codexMeta{}
	found := 0
	for _, meta := range metas {
		if _, ok := isAncestor[meta.sessionID]; !ok {
			head = meta
			found++
		}
	}
	if found == 1 {
		return head
	}
	return metas[0]
}

func (analysis *codexSessionAnalysis) unifiedSession(filePath string) *session.Session {
	sessionID := SessionIDFromRollout(filePath)
	if sessionID == "" {
		sessionID = analysis.sessionID
	}
	unifiedSessionDetails := session.SessionDetails{
		Turns:          analysis.turns,
		ToolUses:       analysis.toolUseCount,
		Compactions:    analysis.compactions,
		Errors:         0, // Codex does not report exit code (may change in the future)
		Commands:       analysis.commands.Raw(),
		Skills:         analysis.skills.log.Entries(),
		CommandOutputs: analysis.commands.Outputs(),
		Commits:        session.CommitSubjects(analysis.commitLog),
		FileEdits:      analysis.fileEdits.Edits,
		Digest:         analysis.digest.Entries(),
	}
	unifiedSessionDetails.SetPullRequestLinks(analysis.pullRequests)
	if analysis.model != "" {
		unifiedSessionDetails.Model = &analysis.model
	}
	if analysis.firstUserPrompt != "" {
		unifiedSessionDetails.FirstPrompt = &analysis.firstUserPrompt
	}
	unifiedSession := session.Session{
		BrowserUse:          analysis.browserUse,
		Agent:               vendors.AgentCodex,
		ID:                  sessionID,
		RecordedDirectories: analysis.recordedDirectories, WorkingDirectory: analysis.workingDirectory,
		Branch:           analysis.branch,
		Repository:       analysis.repository,
		Entrypoint:       analysis.entrypoint,
		CommitLog:        analysis.commitLog,
		StartedAt:        analysis.timestamps.Earliest,
		LastActivityTime: analysis.timestamps.Latest,
		EditedFileCount:  len(analysis.fileEdits.Edits),
		SessionDetails:   unifiedSessionDetails,
		Tokens:           map[string]session.ModelTokens{},
		Subagents:        []session.Subagent{},
	}
	if duration := analysis.durationMs(); duration > 0 || analysis.timestamps.Latest > 0 {
		unifiedSession.DurationMs = &duration
	}
	todos := []session.Todo{}
	for _, step := range analysis.plan {
		todos = append(todos, session.Todo{Text: step.step, Done: step.status == "completed"})
	}
	unifiedSession.Todos = todos
	if summary := analysis.digest.LastRecap(); summary != "" {
		unifiedSession.Summary = &summary
	}
	if analysis.tokenInfo != nil {
		unifiedSession.Tokens = tokenBuckets(analysis.tokenSamples, nil, filePath)
		contextTokens := analysis.tokenInfo.LastTokenUsage.InputTokens
		unifiedSession.ContextTokens = &contextTokens
		if analysis.tokenInfo.ModelContextWindow > 0 {
			window := analysis.tokenInfo.ModelContextWindow
			unifiedSession.ContextWindow = &window
		}
	}
	return &unifiedSession
}

func tokenBuckets(
	samples []codexTokenSample,
	parentUsages []codexTokenUsage,
	filePath string,
) map[string]session.ModelTokens {
	buckets := map[string]session.ModelTokens{}
	shared := sharedUsagePrefix(samples, parentUsages)
	previous := codexTokenUsage{}
	if shared > 0 {
		previous = samples[shared-1].usage
	}
	for _, sample := range samples[shared:] {
		delta := subtractUsage(sample.usage, previous)
		previous = sample.usage
		if sample.model == "" {
			log.Printf(
				"%s: token usage without a turn_context model, omitting token delta",
				filePath,
			)
			continue
		}
		current := buckets[sample.model]
		// Fresh input cannot go negative in real Codex data when cache-read and
		// cache-write totals move independently, so clamp it per delta.
		current.InputTokens += max(
			0,
			delta.InputTokens-delta.CachedInputTokens-delta.CacheWriteInputTokens,
		)
		current.CacheCreationInputTokens += delta.CacheWriteInputTokens
		current.CacheReadInputTokens += delta.CachedInputTokens
		current.OutputTokens += delta.OutputTokens
		buckets[sample.model] = current
	}
	return buckets
}

func sharedUsagePrefix(samples []codexTokenSample, parent []codexTokenUsage) int {
	shared := 0
	for shared < len(samples) && shared < len(parent) && samples[shared].usage == parent[shared] {
		shared++
	}
	return shared
}

func subtractUsage(total, base codexTokenUsage) codexTokenUsage {
	return codexTokenUsage{
		InputTokens:           max(0, total.InputTokens-base.InputTokens),
		CachedInputTokens:     max(0, total.CachedInputTokens-base.CachedInputTokens),
		CacheWriteInputTokens: max(0, total.CacheWriteInputTokens-base.CacheWriteInputTokens),
		OutputTokens:          max(0, total.OutputTokens-base.OutputTokens),
	}
}

func (analysis *codexSessionAnalysis) durationMs() int {
	if analysis.activeDurationMs > 0 {
		return int(analysis.activeDurationMs)
	}
	return analysis.timestamps.SpanMs()
}

func assignedTaskName(payload codexPayload) string {
	if payload.Recipient == "" || !strings.Contains(string(payload.Content), "NEW_TASK") {
		return ""
	}
	return payload.Recipient[strings.LastIndex(payload.Recipient, "/")+1:]
}

func spawnedAgentID(output json.RawMessage) string {
	var body string
	if json.Unmarshal(output, &body) != nil {
		return ""
	}
	var spawned struct {
		AgentID string `json:"agent_id"`
	}
	if json.Unmarshal([]byte(body), &spawned) != nil {
		return ""
	}
	return spawned.AgentID
}

const requestMarker = "## My request for Codex:"

func promptText(message string) string {
	if marker := strings.Index(message, requestMarker); marker >= 0 {
		message = message[marker+len(requestMarker):]
	}
	return strings.TrimSpace(message)
}

func unifiedDiffStat(diff string) (additions, deletions int) {
	lines := make([]string, 0)
	for _, line := range strings.Split(diff, "\n") {
		if strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---") ||
			strings.HasPrefix(line, "@@") {
			continue
		}
		lines = append(lines, line)
	}
	return session.DiffStat(lines)
}

var execCmdPattern = regexp.MustCompile(
	`(?:^|[{,]\s*)(?:"cmd"|cmd)\s*:\s*("(?:[^"\\]|\\.)*"|\x60[^\x60\\]*\x60)`,
)
var pullRequestDirectivePattern = regexp.MustCompile(
	`::git-create-pr\{[^}\n]*\burl="(https://github\.com/[^/\s"]+/[^/\s"]+/pull/[0-9]+)"[^}\n]*\}`,
)
var requestUserInputCallPattern = regexp.MustCompile(`\brequest_user_input\s*\(`)
var escalatedSandboxPattern = regexp.MustCompile(
	`(?:"sandbox_permissions"|sandbox_permissions)\s*:\s*"require_escalated"`,
)
var execCommandCallPattern = regexp.MustCompile(`\btools\.exec_command\s*\(`)
var questionIDPattern = regexp.MustCompile(`"id"\s*:\s*("(?:[^"\\]|\\.)*")`)
var questionPattern = regexp.MustCompile(`"question"\s*:\s*("(?:[^"\\]|\\.)*")`)
var planStepPattern = regexp.MustCompile(
	`"?step"?\s*:\s*("(?:[^"\\]|\\.)*")\s*,\s*"?status"?\s*:\s*"(\w+)"`,
)

func (analysis *codexSessionAnalysis) notePlan(payload codexPayload, timestamp *int64) {
	text := payloadText(payload)
	if payload.Name != "update_plan" && !strings.Contains(text, "update_plan") {
		return
	}
	matches := planStepPattern.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return
	}
	before := make(map[string]string, len(analysis.plan))
	for _, step := range analysis.plan {
		before[step.step] = step.status
	}
	steps := make([]planStep, 0, len(matches))
	for _, m := range matches {
		var text string
		if err := json.Unmarshal([]byte(m[1]), &text); err != nil {
			continue
		}
		status := m[2]
		steps = append(steps, planStep{step: text, status: status})
		if status == "completed" && before[text] != "completed" {
			ts := int64(0)
			if timestamp != nil {
				ts = *timestamp
			}
			analysis.digest.Push(analysis.prompts, session.DigestTodos, "completed — "+text, ts)
		}
	}
	analysis.plan = steps
}

type codexQuestion struct {
	id   string
	text string
}

func questionsFrom(payload codexPayload) []codexQuestion {
	text := payloadText(payload)
	if payload.Name != "request_user_input" && !requestUserInputCallPattern.MatchString(text) {
		return nil
	}
	var arguments struct {
		Questions []struct {
			ID       string `json:"id"`
			Question string `json:"question"`
		} `json:"questions"`
	}
	if err := json.Unmarshal([]byte(text), &arguments); err == nil && len(arguments.Questions) > 0 {
		questions := make([]codexQuestion, 0, len(arguments.Questions))
		for _, item := range arguments.Questions {
			question := item.Question
			if strings.TrimSpace(question) == "" {
				question = "requested user input"
			}
			questions = append(questions, codexQuestion{id: item.ID, text: question})
		}
		return questions
	}

	ids := questionIDPattern.FindAllStringSubmatch(text, -1)
	questionMatches := questionPattern.FindAllStringSubmatch(text, -1)
	questions := make([]codexQuestion, 0, len(questionMatches))
	for i, match := range questionMatches {
		var question string
		if json.Unmarshal([]byte(match[1]), &question) != nil {
			continue
		}
		if strings.TrimSpace(question) == "" {
			question = "requested user input"
		}
		id := ""
		if i < len(ids) {
			_ = json.Unmarshal([]byte(ids[i][1]), &id)
		}
		questions = append(questions, codexQuestion{id: id, text: question})
	}
	if len(questions) == 0 {
		return []codexQuestion{{text: "requested user input"}}
	}
	return questions
}

type codexQuestionAnswer struct {
	Answers  []string `json:"answers"`
	Selected []string `json:"selected"`
	Other    string   `json:"other"`
}

func (answer codexQuestionAnswer) values() []string {
	values := make([]string, 0, len(answer.Answers)+len(answer.Selected)+1)
	values = append(values, answer.Answers...)
	values = append(values, answer.Selected...)
	if answer.Other != "" {
		values = append(values, answer.Other)
	}

	cleaned := values[:0]
	for _, value := range values {
		value = strings.TrimSpace(strings.TrimPrefix(value, "user_note:"))
		if value != "" {
			cleaned = append(cleaned, value)
		}
	}
	return cleaned
}

func questionAnswersByCall(ctx context.Context, rows []codexRow) (map[string]map[string]codexQuestionAnswer, error) {
	answersByCall := make(map[string]map[string]codexQuestionAnswer)
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if row.Type != "response_item" ||
			(row.Payload.Type != "function_call_output" && row.Payload.Type != "custom_tool_call_output") ||
			row.Payload.CallID == "" {
			continue
		}
		if answers, ok := questionAnswersFrom(row.Payload.Output); ok {
			answersByCall[row.Payload.CallID] = answers
		}
	}
	return answersByCall, nil
}

func completedCallIDs(ctx context.Context, rows []codexRow) (map[string]struct{}, error) {
	completed := make(map[string]struct{})
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if row.Type == "response_item" &&
			(row.Payload.Type == "function_call_output" || row.Payload.Type == "custom_tool_call_output") &&
			row.Payload.CallID != "" {
			completed[row.Payload.CallID] = struct{}{}
		}
	}
	return completed, nil
}

func execApprovalCommands(payload codexPayload) []string {
	if payload.Name != "exec_command" {
		if payload.Name != "exec" {
			return nil
		}
		text := payloadText(payload)
		starts := execCommandCallPattern.FindAllStringIndex(text, -1)
		commands := []string{}
		for i, start := range starts {
			end := len(text)
			if i+1 < len(starts) {
				end = starts[i+1][0]
			}
			segment := text[start[0]:end]
			if !escalatedSandboxPattern.MatchString(segment) {
				continue
			}
			command, _ := commandFrom(codexPayload{Input: segment})
			commands = append(commands, command)
		}
		return commands
	}
	var arguments struct {
		SandboxPermissions string `json:"sandbox_permissions"`
	}
	if json.Unmarshal([]byte(payloadText(payload)), &arguments) != nil ||
		arguments.SandboxPermissions != "require_escalated" {
		return nil
	}
	command, _ := commandFrom(payload)
	return []string{command}
}

func commandNeedsApproval(ctx context.Context, command, cwd string) bool {
	if command == "" {
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return true
	}
	rules := activeRuleFiles(home, cwd)
	if len(rules) == 0 {
		return true
	}
	arguments := execPolicyArguments(rules, command)
	output, err := backgroundexec.CommandContext(ctx, "codex", arguments...).Output()
	if err != nil {
		return true
	}
	var result struct {
		Decision string `json:"decision"`
	}
	if json.Unmarshal(output, &result) != nil {
		return true
	}
	return result.Decision != "allow" && result.Decision != "forbidden"
}

func activeRuleFiles(home, cwd string) []string {
	directories := []string{
		filepath.Join(home, ".codex", "rules"),
		filepath.Join(string(filepath.Separator), "etc", "codex", "rules"),
	}
	projectDirectories := []string{}
	for directory := filepath.Clean(cwd); directory != "."; directory = filepath.Dir(directory) {
		projectDirectories = append(projectDirectories, filepath.Join(directory, ".codex", "rules"))
		if parent := filepath.Dir(directory); parent == directory {
			break
		}
	}
	for i := len(projectDirectories) - 1; i >= 0; i-- {
		directories = append(directories, projectDirectories[i])
	}
	files := []string{}
	seen := map[string]struct{}{}
	for _, directory := range directories {
		matches, _ := filepath.Glob(filepath.Join(directory, "*.rules"))
		for _, match := range matches {
			if _, exists := seen[match]; exists {
				continue
			}
			seen[match] = struct{}{}
			files = append(files, match)
		}
	}
	return files
}

func execPolicyArguments(rules []string, command string) []string {
	arguments := []string{"execpolicy", "check"}
	for _, rule := range rules {
		arguments = append(arguments, "--rules", rule)
	}
	return append(arguments, strings.Fields(command)...)
}

type codexCommandResult struct {
	output    string
	succeeded bool
}

func pullRequestLinksContext(ctx context.Context, rows []codexRow, sessionID string) ([]session.PullRequestLink, error) {
	urls := map[string]struct{}{}
	created := map[string]bool{}
	calls := map[string]codexPullRequestCall{}
	// Calls are attributable only in a rollout with a single, own header.
	ownCalls := false
	headers := 0
	for _, row := range rows {
		if row.Type == "session_meta" {
			headers++
			ownCalls = headers == 1 && sessionID != "" && row.Payload.ID == sessionID && row.Payload.ForkedFromID == ""
		}
	}
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if row.Type == "response_item" && row.Payload.CallID != "" {
			switch row.Payload.Type {
			case "function_call", "custom_tool_call":
				call := codexPullRequestCall{commands: commandsFrom(row.Payload), tool: session.IsPullRequestCreateTool(row.Payload.Name)}
				if ownCalls && row.Payload.Type == "function_call" && row.Payload.Name == "exec_command" {
					var args struct {
						Cmd string `json:"cmd"`
					}
					if json.Unmarshal([]byte(row.Payload.Arguments), &args) == nil {
						call.creatorCommand = args.Cmd
					}
				} else if ownCalls && row.Payload.Type == "custom_tool_call" && row.Payload.Name == "exec" && len(call.commands) == 1 {
					call.creatorCommand = call.commands[0]
				}
				if call.tool || slices.ContainsFunc(call.commands, session.IsPullRequestCreate) {
					calls[row.Payload.CallID] = call
				}
			case "function_call_output", "custom_tool_call_output":
				call, ok := calls[row.Payload.CallID]
				if !ok {
					continue
				}
				delete(calls, row.Payload.CallID)
				if call.tool {
					failed := strings.Contains(string(row.Payload.Output), `isError\":true`) ||
						strings.Contains(string(row.Payload.Output), `isError":true`)
					if result := decodeCodexCommandResult(row.Payload.Output); !failed {
						for _, url := range session.CreatedPullRequestURLs(true, result.output) {
							urls[url] = struct{}{}
						}
					}
					continue
				}
				// A script can run several commands. Its output has one result for
				// each, so pair them by position and only when the counts agree.
				results := decodeCodexCommandResults(row.Payload.Output)
				if len(results) != len(call.commands) {
					continue
				}
				for i, command := range call.commands {
					if results[i].succeeded && session.IsPullRequestCreate(command) {
						if command == call.creatorCommand && len(call.commands) == 1 {
							if url := session.ConfirmedCreateURL(command, results[i].output); url != "" {
								created[url] = true
							}
						}
						for _, url := range session.CreatedPullRequestURLs(false, results[i].output) {
							urls[url] = struct{}{}
						}
					}
				}
			}
			continue
		}
		if row.Type == "event_msg" {
			item := row.Payload.Item
			if item.Type == "CommandExecution" && item.ExitCode != nil && *item.ExitCode == 0 &&
				len(item.Command) > 0 && session.IsPullRequestCreate(item.Command[len(item.Command)-1]) {
				if row.Payload.Type == "item_completed" && row.Payload.ThreadID == sessionID && sessionID != "" && isShellExecution(item.Command) {
					if url := session.ConfirmedCreateURL(item.Command[len(item.Command)-1], item.AggregatedOutput); url != "" {
						created[url] = true
					}
				}
				for _, url := range session.PullRequestURLs(item.AggregatedOutput) {
					urls[url] = struct{}{}
				}
			}
			continue
		}
		if row.Type != "response_item" {
			continue
		}
		if row.Payload.Type != "message" || row.Payload.Role != "assistant" ||
			row.Payload.Phase != "final_answer" {
			continue
		}
		var content []codexText
		if json.Unmarshal(row.Payload.Content, &content) != nil {
			continue
		}
		for _, block := range content {
			for _, match := range pullRequestDirectivePattern.FindAllStringSubmatch(block.Text, -1) {
				urls[match[1]] = struct{}{}
			}
		}
	}
	links := session.NewPullRequestLinks(urls)
	for i := range links {
		links[i].Created = created[links[i].URL]
	}
	return links, nil
}

func isShellExecution(argv []string) bool {
	if len(argv) != 3 || (argv[1] != "-c" && argv[1] != "-lc") {
		return false
	}
	switch filepath.Base(argv[0]) {
	case "sh", "bash", "zsh", "dash", "ksh":
		return true
	}
	return false
}

func commitObservationsByCall(ctx context.Context, rows []codexRow) ([]session.CommitObservation, error) {
	commands := map[string]string{}
	observations := []session.CommitObservation{}
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if row.Type != "response_item" || row.Payload.CallID == "" {
			continue
		}
		if row.Payload.Type == "function_call" || row.Payload.Type == "custom_tool_call" {
			if command, ok := commandFrom(row.Payload); ok {
				commands[row.Payload.CallID] = command
			}
			continue
		}
		if row.Payload.Type != "function_call_output" &&
			row.Payload.Type != "custom_tool_call_output" {
			continue
		}
		command, ok := commands[row.Payload.CallID]
		if !ok {
			continue
		}
		result := decodeCodexCommandResult(row.Payload.Output)
		observations = append(observations, session.ParseCommitObservations(
			command, result.output, result.succeeded,
		)...)
		delete(commands, row.Payload.CallID)
	}
	return observations, nil
}

// unwrapExecOutput returns the output of a code-mode block that holds the JSON
// result of tools.exec_command, and the text itself for any other block.
func unwrapExecOutput(text string) string {
	var decoded struct {
		Output *string `json:"output"`
	}
	if strings.HasPrefix(text, "{") && json.Unmarshal([]byte(text), &decoded) == nil && decoded.Output != nil {
		return *decoded.Output
	}
	return text
}

func decodeCodexCommandResult(raw json.RawMessage) codexCommandResult {
	var blocks []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) == nil && len(blocks) > 0 {
		parts := make([]string, 0, len(blocks))
		for _, block := range blocks {
			if block.Text != "" {
				parts = append(parts, unwrapExecOutput(block.Text))
			}
		}
		return codexCommandResult{
			output:    strings.Join(parts, "\n"),
			succeeded: strings.HasPrefix(blocks[0].Text, "Script completed"),
		}
	}
	body := string(raw)
	var encoded string
	if json.Unmarshal(raw, &encoded) == nil {
		body = encoded
	}
	var decoded struct {
		Output   *string `json:"output"`
		ExitCode *int    `json:"exit_code"`
	}
	if json.Unmarshal([]byte(body), &decoded) == nil &&
		(decoded.Output != nil || decoded.ExitCode != nil) {
		output := ""
		if decoded.Output != nil {
			output = *decoded.Output
		}
		return codexCommandResult{
			output:    output,
			succeeded: decoded.ExitCode != nil && *decoded.ExitCode == 0,
		}
	}
	return codexCommandResult{output: body}
}

func questionAnswersFrom(output json.RawMessage) (map[string]codexQuestionAnswer, bool) {
	var encoded string
	if err := json.Unmarshal(output, &encoded); err != nil {
		return nil, false
	}
	var result struct {
		Answers map[string]codexQuestionAnswer `json:"answers"`
	}
	if err := json.Unmarshal([]byte(encoded), &result); err != nil || result.Answers == nil {
		return nil, false
	}
	return result.Answers, true
}

func payloadText(payload codexPayload) string {
	if payload.Input != "" {
		return payload.Input
	}
	return string(payload.Arguments)
}

// codexPullRequestCall is a tool call that can create a pull request: the
// commands of its script, or a GitHub MCP create call.
type codexPullRequestCall struct {
	commands       []string
	creatorCommand string
	tool           bool
}

// commandsFrom returns every command that a code-mode script or an exec call runs.
func commandsFrom(payload codexPayload) []string {
	var commands []string
	for _, m := range execCmdPattern.FindAllStringSubmatch(payloadText(payload), -1) {
		if command, ok := literalCommand(m[1]); ok {
			commands = append(commands, command)
		}
	}
	return commands
}

// decodeCodexCommandResults returns one result for each command of a script.
// A code-mode output is a "Script completed" header and then one block for each
// command. A block holds the JSON result of the command, or its plain text,
// which has no exit code and so does not count as a success. Any other output
// holds the result of a single command.
func decodeCodexCommandResults(raw json.RawMessage) []codexCommandResult {
	var blocks []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil || len(blocks) == 0 {
		return []codexCommandResult{decodeCodexCommandResult(raw)}
	}
	if !strings.HasPrefix(blocks[0].Text, "Script completed") {
		return nil
	}
	results := make([]codexCommandResult, 0, len(blocks)-1)
	for _, block := range blocks[1:] {
		var decoded struct {
			Output   *string `json:"output"`
			ExitCode *int    `json:"exit_code"`
		}
		result := codexCommandResult{output: block.Text}
		if strings.HasPrefix(block.Text, "{") && json.Unmarshal([]byte(block.Text), &decoded) == nil && decoded.ExitCode != nil {
			result.output = ""
			if decoded.Output != nil {
				result.output = *decoded.Output
			}
			result.succeeded = *decoded.ExitCode == 0
		}
		results = append(results, result)
	}
	return results
}

func commandFrom(payload codexPayload) (string, bool) {
	text := payloadText(payload)
	m := execCmdPattern.FindStringSubmatch(text)
	if m == nil {
		return "", false
	}
	return literalCommand(m[1])
}

func literalCommand(literal string) (string, bool) {
	if literal[0] == '`' {
		return literal[1 : len(literal)-1], !strings.Contains(literal, "${")
	}
	var command string
	err := json.Unmarshal([]byte(literal), &command)
	return command, err == nil
}
