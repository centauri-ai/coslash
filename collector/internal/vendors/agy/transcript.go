package agy

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	fullsessionv1 "github.com/centauri-ai/coslash/collector/fullsession/v1"
	"github.com/centauri-ai/coslash/collector/internal/session"
	"github.com/centauri-ai/coslash/collector/internal/vendors"
)

const (
	trMaxLineBytes  = 64 << 20
	trMaxBytes      = 512 << 20
	trMaxTitleRunes = 120
)

var (
	trAdditionalMetadataBlock = regexp.MustCompile(`(?s)<ADDITIONAL_METADATA>.*?</ADDITIONAL_METADATA>`)
	trUserSettingsChangeBlock = regexp.MustCompile(`(?s)<USER_SETTINGS_CHANGE>(.*?)</USER_SETTINGS_CHANGE>`)
	trSettingNamePattern      = regexp.MustCompile("(?i)setting\\s+`([^`]+)`")
	trSettingsFromToPattern   = regexp.MustCompile(`(?i)\bfrom\s+.+?\s+to\s+`)
	trSettingsLeadingTo       = regexp.MustCompile(`(?i)^to\s+`)
	trSettingsEffortPattern   = regexp.MustCompile(`(?i)\s*\((?:low|medium|high|xhigh)\)\s*$`)
	trSettingsTrailingParen   = regexp.MustCompile(`\s*\([^()]+\)\s*$`)
)

type toolEvent struct {
	Name       string
	Args       map[string]any
	Result     string
	Status     string
	Cancelled  bool
	InFlight   bool
	Background bool
	At         time.Time
}

type callUsage struct {
	Model     string
	Input     int
	Output    int
	CacheRead int
	At        time.Time
}

type subagentCall struct {
	TypeName string
	Prompt   string
	Role     string
	Turn     int
	At       time.Time
}

type transcript struct {
	FirstRequest   string
	Title          string
	SettingsModel  string
	LastReply      string
	UserTurns      int
	Steps          int
	SystemMessages int
	Errors         int
	UnknownTypes   int
	MalformedLines int
	EOFUnpaired    int
	Tools          []toolEvent
	Usage          []callUsage
	SubagentCalls  []subagentCall
	StartedAt      time.Time
	LastAt         time.Time

	parsed bool
	digest []session.DigestEntry
}

type trRawToolCall struct {
	Name string         `json:"name"`
	Args map[string]any `json:"args"`
}

type trRawStep struct {
	Source          string          `json:"source"`
	Type            string          `json:"type"`
	Status          string          `json:"status"`
	CreatedAt       string          `json:"created_at"`
	Content         string          `json:"content"`
	Model           string          `json:"model"`
	Error           string          `json:"error"`
	InputTokens     *int            `json:"input_tokens"`
	OutputTokens    *int            `json:"output_tokens"`
	CacheReadTokens *int            `json:"cache_read_tokens"`
	ToolCalls       []trRawToolCall `json:"tool_calls"`
}

func parseTranscript(r io.Reader, live bool) (*transcript, error) {
	out := &transcript{parsed: true}
	reader := bufio.NewReader(r)
	totalBytes := 0

	var (
		queue       []int
		digest      session.DigestLog
		sawUserText bool
		turnRecap   string
		turnRecapMs int64
		recapTurn   int
	)

	flushCancelled := func() {
		for _, idx := range queue {
			out.Tools[idx].Cancelled = true
		}
		queue = queue[:0]
	}

	flushTurnRecap := func() {
		if turnRecap == "" {
			return
		}
		digest.Push(max(recapTurn, 1), session.DigestRecap, turnRecap, turnRecapMs)
		turnRecap = ""
		turnRecapMs = 0
	}

	firstLine := true
	for {
		line, hasNewline, atEOF, err := trReadLine(reader, trMaxBytes-totalBytes)
		totalBytes += len(line)
		if err != nil {
			return nil, err
		}
		if firstLine && len(line) > 0 {
			line = bytes.TrimPrefix(line, []byte("\xef\xbb\xbf"))
			firstLine = false
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			if trimmed[0] != '{' {
				if !hasNewline && atEOF {
					break
				}
				out.MalformedLines++
				continue
			}
			var step trRawStep
			if err := json.Unmarshal(trimmed, &step); err != nil {
				if !hasNewline && atEOF {
					break
				}
				out.MalformedLines++
				continue
			}

			out.Steps++
			stepAt, stepMs := trParseStepTime(step.CreatedAt)
			if !stepAt.IsZero() {
				if out.StartedAt.IsZero() || stepAt.Before(out.StartedAt) {
					out.StartedAt = stepAt
				}
				if out.LastAt.IsZero() || stepAt.After(out.LastAt) {
					out.LastAt = stepAt
				}
			}

			switch step.Type {
			case "USER_INPUT":
				flushCancelled()
				flushTurnRecap()
				out.UserTurns++
				req, settingsBlocks := trUnwrapUserInput(step.Content)
				if out.SettingsModel == "" {
					for _, block := range settingsBlocks {
						if model, ok := modelFromSettingsText(block); ok {
							out.SettingsModel = model
							break
						}
					}
				}
				if req != "" {
					if out.FirstRequest == "" {
						out.FirstRequest = req
						out.Title = trTitle(req)
					}
					category := session.DigestUser
					if !sawUserText {
						category = session.DigestFirstPrompt
						sawUserText = true
					}
					digest.Push(out.UserTurns, category, req, stepMs)
				}

			case "PLANNER_RESPONSE":
				flushCancelled()
				if step.Status == "ERROR" || step.Error != "" {
					out.Errors++
				}
				if step.InputTokens != nil || step.OutputTokens != nil || step.CacheReadTokens != nil {
					out.Usage = append(out.Usage, callUsage{
						Model:     normalizeModel(step.Model),
						Input:     trDerefInt(step.InputTokens),
						Output:    trDerefInt(step.OutputTokens),
						CacheRead: trDerefInt(step.CacheReadTokens),
						At:        stepAt,
					})
				}
				for _, call := range step.ToolCalls {
					idx := len(out.Tools)
					out.Tools = append(out.Tools, toolEvent{
						Name: call.Name,
						Args: trFilterToolArgs(call.Name, call.Args),
						At:   stepAt,
					})
					queue = append(queue, idx)
					if call.Name == "invoke_subagent" {
						turn := max(out.UserTurns, 1)
						sc := subagentCall{
							TypeName: trStringArg(call.Args, "TypeName"),
							Prompt:   trStringArg(call.Args, "Prompt"),
							Role:     trStringArg(call.Args, "Role"),
							Turn:     turn,
							At:       stepAt,
						}
						out.SubagentCalls = append(out.SubagentCalls, sc)
						digest.PushSubagentTask(turn, sc.TypeName, sc.Prompt, stepMs)
					}
				}
				if step.Status != "ERROR" {
					if reply := strings.TrimSpace(step.Content); reply != "" {
						turnRecap = reply
						turnRecapMs = stepMs
						recapTurn = max(out.UserTurns, 1)
						out.LastReply = reply
					}
				}

			case "GENERIC":
				result := trStripGenericHeaders(step.Content)
				if result == "" && step.Status == "ERROR" {
					result = step.Error
				}
				if len(queue) > 0 {
					idx := queue[0]
					queue = queue[1:]
					status := cmp.Or(step.Status, "DONE")
					out.Tools[idx].Status = status
					out.Tools[idx].Result = session.TruncateOutput(result)
					out.Tools[idx].Background = status == "RUNNING"
				}
				if step.Status == "ERROR" {
					out.Errors++
				}

			case "ERROR_MESSAGE":
				out.Errors++

			case "SYSTEM_MESSAGE":
				out.SystemMessages++

			default:
				out.UnknownTypes++
			}
		}
		if atEOF {
			break
		}
	}

	flushTurnRecap()
	out.EOFUnpaired = len(queue)
	for _, idx := range queue {
		if live {
			out.Tools[idx].InFlight = true
		} else {
			out.Tools[idx].Cancelled = true
		}
	}
	out.digest = digest.Entries()
	return out, nil
}

func (t *transcript) apply(s *session.Session) {
	if t == nil || s == nil {
		return
	}

	title := t.Title
	if title == "" && t.FirstRequest != "" {
		title = trTitle(t.FirstRequest)
	}
	if title != "" {
		name := trClampUTF8(title, fullsessionv1.MaxStringBytes)
		s.Name = &name
	}
	if t.FirstRequest != "" {
		first := trClampUTF8(t.FirstRequest, fullsessionv1.MaxStringBytes)
		s.FirstPrompt = &first
	}

	s.Turns = t.UserTurns
	s.ToolUses = len(t.Tools)
	s.Errors = t.Errors

	commands, commitLog, pullRequests := t.extractCommands()
	s.Commands = commands.Raw()
	s.CommandOutputs = commands.Outputs()
	s.CommitLog = commitLog
	s.Commits = session.CommitSubjects(commitLog)
	s.SetPullRequestLinks(session.NewPullRequestLinks(pullRequests))

	edits := t.extractFileEdits()
	s.FileEdits = edits.Edits
	s.EditedFileCount = len(s.FileEdits)

	if s.Todos == nil {
		s.Todos = []session.Todo{}
	}
	if s.Subagents == nil {
		s.Subagents = []session.Subagent{}
	}

	var digestEntries []session.DigestEntry
	var lastRecap string
	if t.parsed {
		digestEntries = slices.Clone(t.digest)
		for i := len(digestEntries) - 1; i >= 0; i-- {
			if digestEntries[i].Category == session.DigestRecap {
				lastRecap = digestEntries[i].Description
				break
			}
		}
	} else {
		var fallback session.DigestLog
		if t.FirstRequest != "" {
			fallback.Push(1, session.DigestFirstPrompt, t.FirstRequest, trTimeUnixMs(t.StartedAt))
		}
		for _, sc := range t.SubagentCalls {
			fallback.PushSubagentTask(max(sc.Turn, 1), sc.TypeName, sc.Prompt, trTimeUnixMs(sc.At))
		}
		if strings.TrimSpace(t.LastReply) != "" {
			fallback.Push(max(t.UserTurns, 1), session.DigestRecap, t.LastReply, trTimeUnixMs(t.LastAt))
		}
		digestEntries = fallback.Entries()
		lastRecap = fallback.LastRecap()
	}
	if digestEntries == nil {
		digestEntries = []session.DigestEntry{}
	}
	s.Digest = digestEntries

	if lastRecap != "" {
		if summary := session.Truncate(lastRecap, session.TruncateTextLimit); summary != "" {
			s.Summary = &summary
		}
	}

	if !t.StartedAt.IsZero() && s.StartedAt == 0 {
		s.StartedAt = t.StartedAt.UnixMilli()
	}
	if !t.LastAt.IsZero() {
		if lastMs := t.LastAt.UnixMilli(); lastMs > s.LastActivityTime {
			s.LastActivityTime = lastMs
		}
	}
	if s.StartedAt > 0 && s.LastActivityTime >= s.StartedAt {
		dur := int(s.LastActivityTime - s.StartedAt)
		s.DurationMs = &dur
	}
}

func (t *transcript) labelledCommands() []session.SubagentCommand {
	if t == nil {
		return []session.SubagentCommand{}
	}
	commands, _, _ := t.extractCommands()
	return commands.Labelled()
}

func (t *transcript) extractCommands() (session.CommandLog, []session.CommitObservation, map[string]struct{}) {
	var commands session.CommandLog
	commitLog := []session.CommitObservation{}
	var pullRequests map[string]struct{}
	for i, ev := range t.Tools {
		if ev.Name != "run_command" {
			continue
		}
		cmd := trClampUTF8(trStringArg(ev.Args, "CommandLine"), fullsessionv1.MaxStringBytes)
		if cmd == "" {
			continue
		}
		label := trClampUTF8(trStringArg(ev.Args, "toolSummary"), fullsessionv1.MaxStringBytes)
		id := strconv.Itoa(i)
		commands.NoteCall(id, cmd, label)
		if ev.Cancelled || ev.InFlight {
			continue
		}
		output := session.TruncateOutput(ev.Result)
		commands.AttachOutput(id, output)
		succeeded := ev.Status == "DONE" && trCommandSucceeded(ev.Result)
		if !trCommandHasDryRun(cmd) {
			commitLog = append(commitLog, session.ParseCommitObservations(cmd, ev.Result, succeeded)...)
			if succeeded && session.IsPullRequestCreate(cmd) {
				if pullRequests == nil {
					pullRequests = map[string]struct{}{}
				}
				for _, url := range session.CreatedPullRequestURLs(false, ev.Result) {
					pullRequests[url] = struct{}{}
				}
			}
		}
	}
	return commands, commitLog, pullRequests
}

func (t *transcript) extractFileEdits() *session.FileEditSet {
	edits := session.NewFileEditSet()
	for _, ev := range t.Tools {
		if ev.Cancelled || ev.InFlight || ev.Status != "DONE" {
			continue
		}
		switch ev.Name {
		case "edit_file":
			path := trClampUTF8(strings.TrimSpace(trStringArg(ev.Args, "Path")), fullsessionv1.MaxStringBytes)
			if path == "" {
				continue
			}
			target := trClampUTF8(trStringArg(ev.Args, "Target"), fullsessionv1.MaxTextBytes/2)
			replacement := trClampUTF8(trStringArg(ev.Args, "Replacement"), fullsessionv1.MaxTextBytes/2)
			edits.Add(path, session.CountLines(replacement), session.CountLines(target), false)
			edits.Change(path, target, replacement)

		case "write_file":
			path := trClampUTF8(strings.TrimSpace(trStringArg(ev.Args, "Path")), fullsessionv1.MaxStringBytes)
			if path == "" {
				continue
			}
			content := trClampUTF8(trStringArg(ev.Args, "Content", "CodeContent", "Contents"), fullsessionv1.MaxTextBytes)
			isNew := strings.HasPrefix(strings.TrimSpace(ev.Result), "Created file")
			edits.Add(path, session.CountLines(content), 0, isNew)
			edits.Write(path, content)

		case "replace_file_content":
			path := trClampUTF8(strings.TrimSpace(trStringArg(ev.Args, "Path", "TargetFile")), fullsessionv1.MaxStringBytes)
			if path == "" {
				continue
			}
			target := trClampUTF8(trStringArg(ev.Args, "TargetContent", "Target"), fullsessionv1.MaxTextBytes/2)
			replacement := trClampUTF8(trStringArg(ev.Args, "ReplacementContent", "Replacement"), fullsessionv1.MaxTextBytes/2)
			edits.Add(path, session.CountLines(replacement), session.CountLines(target), false)
			edits.Change(path, target, replacement)

		case "multi_replace_file_content":
			path := trClampUTF8(strings.TrimSpace(trStringArg(ev.Args, "Path", "TargetFile")), fullsessionv1.MaxStringBytes)
			if path == "" {
				continue
			}
			chunks, _ := ev.Args["ReplacementChunks"].([]any)
			added := false
			for _, rawChunk := range chunks {
				chunk, ok := rawChunk.(map[string]any)
				if !ok {
					continue
				}
				target := trClampUTF8(trStringArg(chunk, "TargetContent", "Target"), fullsessionv1.MaxTextBytes/4)
				replacement := trClampUTF8(trStringArg(chunk, "ReplacementContent", "Replacement"), fullsessionv1.MaxTextBytes/4)
				edits.Add(path, session.CountLines(replacement), session.CountLines(target), false)
				edits.Change(path, target, replacement)
				added = true
			}
			if !added {
				edits.Add(path, 0, 0, false)
			}
		}
	}
	return edits
}

func normalizeModel(id string) string {
	id = strings.TrimSpace(id)
	for _, suffix := range []string{"-low", "-medium", "-high", "-xhigh"} {
		if len(id) > len(suffix) && strings.EqualFold(id[len(id)-len(suffix):], suffix) {
			return id[:len(id)-len(suffix)]
		}
	}
	return id
}

func modelFromSettingsText(text string) (string, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", false
	}
	hasModelSetting := false
	if m := trSettingNamePattern.FindStringSubmatch(text); m != nil {
		if !strings.EqualFold(strings.TrimSpace(m[1]), "Model Selection") {
			return "", false
		}
		hasModelSetting = true
	}

	var rest string
	if loc := trSettingsFromToPattern.FindStringIndex(text); loc != nil {
		rest = text[loc[1]:]
	} else if loc := trSettingsLeadingTo.FindStringIndex(text); loc != nil {
		rest = text[loc[1]:]
	} else {
		return "", false
	}

	if idx := strings.IndexAny(rest, "\r\n<"); idx >= 0 {
		rest = rest[:idx]
	}
	if idx := strings.Index(rest, ". "); idx >= 0 {
		rest = rest[:idx]
	}
	rest = strings.TrimSuffix(strings.TrimSpace(rest), ".")

	hasEffort := trSettingsEffortPattern.MatchString(rest)
	if !hasModelSetting && !hasEffort && !trSettingsLeadingTo.MatchString(text) {
		return "", false
	}

	rest = trSettingsTrailingParen.ReplaceAllString(rest, "")
	rest = strings.TrimSpace(rest)
	if rest == "" || strings.EqualFold(rest, "none") {
		return "", false
	}

	id := normalizeModel(strings.Join(strings.Fields(strings.ToLower(rest)), "-"))
	if !trValidSettingsModelID(id) {
		return "", false
	}
	return id, true
}

func trValidSettingsModelID(id string) bool {
	if id == "" {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		alnum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if i == 0 && !alnum {
			return false
		}
		if !alnum && c != '-' && c != '.' && c != '_' {
			return false
		}
	}
	return true
}

func trUnwrapUserInput(content string) (string, []string) {
	var settings []string
	for _, m := range trUserSettingsChangeBlock.FindAllStringSubmatch(content, -1) {
		if s := strings.TrimSpace(m[1]); s != "" {
			settings = append(settings, s)
		}
	}
	cleaned := trAdditionalMetadataBlock.ReplaceAllString(content, "")
	cleaned = trUserSettingsChangeBlock.ReplaceAllString(cleaned, "")
	if openIdx := strings.Index(cleaned, "<USER_REQUEST>"); openIdx >= 0 {
		inner := cleaned[openIdx+len("<USER_REQUEST>"):]
		if closeIdx := strings.LastIndex(inner, "</USER_REQUEST>"); closeIdx >= 0 {
			return strings.TrimSpace(inner[:closeIdx]), settings
		}
		return strings.TrimSpace(inner), settings
	}
	return strings.TrimSpace(cleaned), settings
}

func trTitle(request string) string {
	request = strings.TrimSpace(request)
	if request == "" {
		return ""
	}
	line, _, _ := strings.Cut(request, "\n")
	line = strings.TrimRight(line, " \t\r")
	runes := []rune(line)
	if len(runes) > trMaxTitleRunes {
		return string(runes[:trMaxTitleRunes])
	}
	return line
}

func trStripGenericHeaders(text string) string {
	for {
		line, rest, hasNewline := strings.Cut(text, "\n")
		trimmed := strings.TrimSuffix(line, "\r")
		if strings.HasPrefix(trimmed, "Created At:") || strings.HasPrefix(trimmed, "Completed At:") {
			if !hasNewline {
				return ""
			}
			text = rest
			continue
		}
		return text
	}
}

func trReadLine(reader *bufio.Reader, remaining int) ([]byte, bool, bool, error) {
	var line []byte
	for {
		fragment, err := reader.ReadSlice('\n')
		if len(fragment) > trMaxLineBytes-len(line) || len(fragment) > remaining-len(line) {
			return nil, false, false, fmt.Errorf("%w: agy transcript exceeds size limit", vendors.ErrInvalidData)
		}
		line = append(line, fragment...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			return line, false, true, nil
		}
		if err != nil {
			return nil, false, false, err
		}
		return line, true, false, nil
	}
}

func trParseStepTime(raw string) (time.Time, int64) {
	if raw == "" {
		return time.Time{}, 0
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, 0
	}
	return parsed, parsed.UnixMilli()
}

func trTimeUnixMs(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func trDerefInt(v *int) int {
	if v == nil {
		return 0
	}
	return *v
}

func trStringArg(args map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := args[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func trFilterToolArgs(name string, args map[string]any) map[string]any {
	if len(args) == 0 {
		return nil
	}
	switch name {
	case "run_command":
		return trFilterStringKeys(args, "CommandLine", "toolSummary")
	case "edit_file":
		return trFilterStringKeys(args, "Path", "Target", "Replacement")
	case "write_file":
		return trFilterStringKeys(args, "Path", "Content", "CodeContent", "Contents")
	case "replace_file_content":
		return trFilterStringKeys(args, "Path", "TargetFile", "TargetContent", "Target", "ReplacementContent", "Replacement")
	case "multi_replace_file_content":
		kept := trFilterStringKeys(args, "Path", "TargetFile")
		if rawChunks, ok := args["ReplacementChunks"].([]any); ok && len(rawChunks) > 0 {
			chunks := make([]any, 0, len(rawChunks))
			for _, rc := range rawChunks {
				if cm, ok := rc.(map[string]any); ok {
					if filtered := trFilterStringKeys(cm, "TargetContent", "Target", "ReplacementContent", "Replacement"); len(filtered) > 0 {
						chunks = append(chunks, filtered)
					}
				}
			}
			if len(chunks) > 0 {
				if kept == nil {
					kept = map[string]any{}
				}
				kept["ReplacementChunks"] = chunks
			}
		}
		return kept
	case "invoke_subagent":
		return trFilterStringKeys(args, "TypeName", "Prompt", "Role")
	default:
		return nil
	}
}

func trFilterStringKeys(args map[string]any, keys ...string) map[string]any {
	var out map[string]any
	for _, k := range keys {
		if v, ok := args[k].(string); ok && v != "" {
			if out == nil {
				out = make(map[string]any, len(keys))
			}
			out[k] = v
		}
	}
	return out
}

func trClampUTF8(text string, limit int) string {
	text = strings.ToValidUTF8(text, "\uFFFD")
	text = strings.ReplaceAll(text, "\x00", "\uFFFD")
	if len(text) <= limit {
		return text
	}
	text = text[:limit]
	for !utf8.ValidString(text) {
		text = text[:len(text)-1]
	}
	return strings.Clone(text)
}

func trCommandSucceeded(result string) bool {
	const prefix = "Command exited with code "
	if !strings.HasPrefix(result, prefix) {
		return true
	}
	rest := result[len(prefix):]
	return strings.HasPrefix(rest, "0.") || strings.HasPrefix(rest, "0\n") || strings.HasPrefix(rest, "0\r") || rest == "0"
}

func trCommandHasDryRun(command string) bool {
	masked := []byte(command)
	var quote byte
	wordStart := true
	for i := 0; i < len(masked); i++ {
		ch := masked[i]
		if quote != '\'' && ch == '\\' {
			masked[i] = ' '
			if i+1 < len(masked) {
				i++
				masked[i] = ' '
			}
			wordStart = false
			continue
		}
		if quote == 0 && ch == '#' && wordStart {
			for i < len(masked) && masked[i] != '\n' {
				masked[i] = ' '
				i++
			}
			continue
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			masked[i] = ' '
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			masked[i] = ' '
			wordStart = false
			continue
		}
		wordStart = strings.ContainsRune(" \t\r\n;|&()<>", rune(ch))
	}
	for _, field := range strings.Fields(string(masked)) {
		if field == "--dry-run" || strings.HasPrefix(field, "--dry-run=") {
			return true
		}
	}
	return false
}
