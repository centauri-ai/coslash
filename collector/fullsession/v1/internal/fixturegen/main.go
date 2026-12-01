package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	fullsessionv1 "github.com/centauri-ai/coslash/collector/fullsession/v1"
)

type manifest struct {
	SchemaVersion    string          `json:"schemaVersion"`
	CollectorVersion string          `json:"collectorVersion"`
	Fixtures         []manifestEntry `json:"fixtures"`
}
type manifestEntry struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Valid  bool   `json:"valid"`
	Reason string `json:"reason,omitempty"`
}

func main() {
	valid, err := fullsessionv1.Freeze(record())
	if err != nil {
		panic(err)
	}
	canonical, err := fullsessionv1.Marshal(valid)
	if err != nil {
		panic(err)
	}
	escapingInput := record()
	escapingSummary := "<tag>& line\u2028paragraph\u2029 quote=\" slash=\\ controls=\b\f\n\r\t\x00\x01"
	escapingInput.Session.Summary = &escapingSummary
	escaping, err := fullsessionv1.Freeze(escapingInput)
	if err != nil {
		panic(err)
	}
	escapingCanonical, err := fullsessionv1.Marshal(escaping)
	if err != nil {
		panic(err)
	}
	boundaryValues, err := fullsessionv1.Freeze(boundaryValuesRecord())
	if err != nil {
		panic(err)
	}
	boundaryValuesCanonical, err := fullsessionv1.Marshal(boundaryValues)
	if err != nil {
		panic(err)
	}
	boundaryItems, err := fullsessionv1.Freeze(boundaryItemsRecord())
	if err != nil {
		panic(err)
	}
	boundaryItemsCanonical, err := fullsessionv1.Marshal(boundaryItems)
	if err != nil {
		panic(err)
	}
	timestampOutOfRange := valid
	timestampOutOfRange.Session.LastActivityAtMs = fullsessionv1.MaxSessionTimestampMs + 1
	timestampOutOfRangeBytes, err := canonicalWithRevision(timestampOutOfRange)
	if err != nil {
		panic(err)
	}
	negativeCount := valid
	negativeCount.Session.Turns = -1
	negativeCountBytes, err := canonicalWithRevision(negativeCount)
	if err != nil {
		panic(err)
	}
	tooManyItems := boundaryItems
	tooManyItems.Session.Commands = append(tooManyItems.Session.Commands, "")
	tooManyItemsBytes, err := canonicalWithRevision(tooManyItems)
	if err != nil {
		panic(err)
	}
	grok, err := fullsessionv1.Freeze(grokRecord())
	if err != nil {
		panic(err)
	}
	grokCanonical, err := fullsessionv1.Marshal(grok)
	if err != nil {
		panic(err)
	}
	agy, err := fullsessionv1.Freeze(agyRecord())
	if err != nil {
		panic(err)
	}
	agyCanonical, err := fullsessionv1.Marshal(agy)
	if err != nil {
		panic(err)
	}
	unknownAgent := agy
	unknownAgent.Agent = "unknown"
	unknownAgentBytes, err := canonicalWithRevision(unknownAgent)
	if err != nil {
		panic(err)
	}
	inconsistentCost := grok
	unattributed := *grok.Session.UnattributedTokens
	unattributed.CostMicroUSD = new(int64)
	inconsistentCost.Session.UnattributedTokens = &unattributed
	inconsistentCostBytes, err := canonicalWithRevision(inconsistentCost)
	if err != nil {
		panic(err)
	}
	mixedUsage := grok
	mixedUsage.Session.Usage = []fullsessionv1.ModelUsage{{Model: "grok-4.7", InputTokens: 12, CostMicroUSD: new(int64)}}
	mixedUsageBytes, err := canonicalWithRevision(mixedUsage)
	if err != nil {
		panic(err)
	}
	outputs, err := fullsessionv1.Freeze(commandOutputsRecord())
	if err != nil {
		panic(err)
	}
	outputsCanonical, err := fullsessionv1.Marshal(outputs)
	if err != nil {
		panic(err)
	}
	boundaryOutputs, err := fullsessionv1.Freeze(boundaryCommandOutputsRecord())
	if err != nil {
		panic(err)
	}
	boundaryOutputsCanonical, err := fullsessionv1.Marshal(boundaryOutputs)
	if err != nil {
		panic(err)
	}
	outputsMismatch := outputs
	outputsMismatch.Session.CommandOutputs = outputs.Session.CommandOutputs[:2]
	outputsMismatchBytes, err := canonicalWithRevision(outputsMismatch)
	if err != nil {
		panic(err)
	}
	oversizeOutput := strings.Repeat("x", fullsessionv1.MaxStringBytes+1)
	outputsOversize := outputs
	outputsOversize.Session.CommandOutputs = []*string{&oversizeOutput, nil, nil}
	outputsOversizeBytes, err := canonicalWithRevision(outputsOversize)
	if err != nil {
		panic(err)
	}
	outputsOverflow := boundaryOutputs
	outputsOverflow.Session.Commits = []string{""}
	outputsOverflowBytes, err := canonicalWithRevision(outputsOverflow)
	if err != nil {
		panic(err)
	}
	links, err := fullsessionv1.Freeze(pullRequestLinksRecord())
	if err != nil {
		panic(err)
	}
	linksCanonical, err := fullsessionv1.Marshal(links)
	if err != nil {
		panic(err)
	}
	mutateLinks := func(mutate func(*fullsessionv1.Session)) []byte {
		value := links
		value.Session.PullRequestLinks = append([]fullsessionv1.PullRequestLink(nil), links.Session.PullRequestLinks...)
		mutate(&value.Session)
		data, err := canonicalWithRevision(value)
		if err != nil {
			panic(err)
		}
		return data
	}
	skills := record()
	skills.Session.Skills = []fullsessionv1.Skill{{Name: "review", Content: "# Review\nFirst captured version.\n"}, {Name: "review", Content: "# Review\nSecond captured version.\n"}}
	skills, err = fullsessionv1.Freeze(skills)
	if err != nil {
		panic(err)
	}
	skillsCanonical, err := fullsessionv1.Marshal(skills)
	if err != nil {
		panic(err)
	}
	piBytes := func(mutate func(*fullsessionv1.Record)) []byte {
		value, err := fullsessionv1.Freeze(piRecord())
		if err != nil {
			panic(err)
		}
		if mutate != nil {
			mutate(&value)
		}
		data, err := canonicalWithRevision(value)
		if err != nil {
			panic(err)
		}
		return data
	}
	entries := []struct {
		path   string
		data   []byte
		valid  bool
		reason string
	}{
		{"valid/codex.json", canonical, true, ""},
		{"valid/skills.json", skillsCanonical, true, ""},
		{"valid/grok.json", grokCanonical, true, ""},
		{"valid/agy.json", agyCanonical, true, ""},
		{"invalid/unknown-agent.json", unknownAgentBytes, false, "unrecognized agent"},
		{"valid/pi.json", piBytes(nil), true, ""},
		{"valid/pi-unavailable.json", piBytes(func(r *fullsessionv1.Record) {
			r.Session.Usage, r.Session.UnattributedTokens, r.Session.CostMicroUSD = nil, nil, nil
		}), true, ""},
		{"valid/pi-zero.json", piBytes(func(r *fullsessionv1.Record) {
			r.Session.Usage, r.Session.UnattributedTokens, r.Session.CostMicroUSD = []fullsessionv1.ModelUsage{}, nil, new(int64)
		}), true, ""},
		{"invalid/pi-parent.json", piBytes(func(r *fullsessionv1.Record) { r.ParentSessionID = "fork-parent" }), false, "Pi fork lineage is not subagent lineage"},
		{"invalid/pi-negative-unattributed.json", piBytes(func(r *fullsessionv1.Record) { r.Session.UnattributedTokens.InputTokens = -1 }), false, "negative unattributed counter"},
		{"invalid/pi-invalid-entry-id.json", piBytes(func(r *fullsessionv1.Record) { r.Session.Digest[0].SourceEntryID = "/private/transcript" }), false, "source entry is not an opaque identifier"},
		{"invalid/non-pi-null-model-cost.json", piBytes(func(r *fullsessionv1.Record) {
			r.Agent, r.Session.DetailsIncomplete, r.Session.Digest, r.Session.UnattributedTokens = "codex", false, nil, nil
		}), false, "unknown model cost is Pi-only"},
		{"invalid/grok-inconsistent-cost.json", inconsistentCostBytes, false, "unattributed and enclosing costs differ in presence"},
		{"invalid/grok-mixed-usage.json", mixedUsageBytes, false, "attributed and unattributed usage coexist"},
		{"valid/escaping.json", escapingCanonical, true, ""},
		{"valid/boundary-values.json", boundaryValuesCanonical, true, ""},
		{"valid/boundary-items.json", boundaryItemsCanonical, true, ""},
		{"invalid/malformed.json", []byte(`{"schemaVersion":`), false, "malformed JSON"},
		{"invalid/unknown-field.json", bytes.Replace(canonical, []byte(`"schemaVersion"`), []byte(`"unknown":true,"schemaVersion"`), 1), false, "unknown field"},
		{"invalid/incomplete-body.json", bytes.Replace(canonical, []byte(`"text":"@@\n-old\n+new\n"`), []byte(`"text":""`), 1), false, "missing declared change body"},
		{"invalid/timestamp-out-of-range.json", timestampOutOfRangeBytes, false, "session timestamp exceeds year 9999"},
		{"invalid/negative-count.json", negativeCountBytes, false, "negative count"},
		{"invalid/too-many-items.json", tooManyItemsBytes, false, "aggregate collection exceeds item limit"},
		{"invalid/bad-revision.json", bytes.Replace(canonical, []byte(valid.RevisionID), []byte("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"), 1), false, "revision hash mismatch"},
		{"invalid/bad-body-hash.json", bytes.Replace(canonical, []byte(valid.Session.FileEdits[0].Changes[0].SHA256), []byte("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"), 1), false, "change hash mismatch"},
		{"valid/command-outputs.json", outputsCanonical, true, ""},
		{"valid/boundary-command-outputs.json", boundaryOutputsCanonical, true, ""},
		{"invalid/command-outputs-length-mismatch.json", outputsMismatchBytes, false, "command outputs and commands differ in length"},
		{"invalid/command-outputs-empty.json", bytes.Replace(grokCanonical, []byte(`"commands":null,`), []byte(`"commands":null,"commandOutputs":[],`), 1), false, "command outputs present without commands"},
		{"invalid/command-output-invalid-utf8.json", bytes.Replace(outputsCanonical, []byte(`"ok\n"`), []byte("\"ok\xff\""), 1), false, "command output is not valid UTF-8"},
		{"invalid/subagent-command-output-invalid-utf8.json", bytes.Replace(outputsCanonical, []byte(`"output":"PASS"`), []byte("\"output\":\"PASS\xff\""), 1), false, "subagent command output is not valid UTF-8"},
		{"invalid/command-output-oversize.json", outputsOversizeBytes, false, "command output exceeds the string limit"},
		{"invalid/command-outputs-too-many-items.json", outputsOverflowBytes, false, "command outputs exceed the aggregate item limit"},
		{"valid/pull-request-links.json", linksCanonical, true, ""},
		{"invalid/pull-request-links-bad-url.json", mutateLinks(func(s *fullsessionv1.Session) {
			s.PullRequestLinks[0].URL = "http://github.com/acme/api/pull/2"
		}), false, "pull request URL is not an https GitHub pull URL"},
		{"invalid/pull-request-links-mismatch.json", mutateLinks(func(s *fullsessionv1.Session) {
			s.PullRequestLinks[0].Number = 3
		}), false, "pull request link differs from its URL"},
		{"invalid/pull-request-links-duplicate.json", mutateLinks(func(s *fullsessionv1.Session) {
			s.PullRequestLinks[1] = s.PullRequestLinks[0]
		}), false, "pull request URLs repeat"},
		{"invalid/pull-request-links-unsorted.json", mutateLinks(func(s *fullsessionv1.Session) {
			s.PullRequestLinks[0], s.PullRequestLinks[1] = s.PullRequestLinks[1], s.PullRequestLinks[0]
		}), false, "pull request links are not sorted by repository and number"},
		{"invalid/pull-request-links-count-mismatch.json", mutateLinks(func(s *fullsessionv1.Session) {
			s.PullRequests = 1
		}), false, "pull request count differs from the number of links"},
	}
	output := manifest{SchemaVersion: fullsessionv1.SchemaVersion, CollectorVersion: "fixturegen/1"}
	for _, entry := range entries {
		path := filepath.Join("testdata", "fixtures", entry.path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			panic(err)
		}
		if err := os.WriteFile(path, entry.data, 0o644); err != nil {
			panic(err)
		}
		sum := sha256.Sum256(entry.data)
		output.Fixtures = append(output.Fixtures, manifestEntry{Path: entry.path, SHA256: hex.EncodeToString(sum[:]), Valid: entry.valid, Reason: entry.reason})
	}
	data, err := json.MarshalIndent(output, "", "  ")
	if err != nil {
		panic(err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(filepath.Join("testdata", "fixtures", "manifest.json"), data, 0o644); err != nil {
		panic(err)
	}
}

func boundaryValuesRecord() fullsessionv1.Record {
	cost := fullsessionv1.MaxCostMicroUSD
	return fullsessionv1.Record{
		SourceID: strings.Repeat("s", 512), Agent: "claude", SessionID: strings.Repeat("i", 512),
		Session: fullsessionv1.Session{
			StartedAtMs: fullsessionv1.MaxSessionTimestampMs, LastActivityAtMs: fullsessionv1.MaxSessionTimestampMs,
			CostMicroUSD: &cost, Usage: []fullsessionv1.ModelUsage{{Model: "boundary-model", CostMicroUSD: &cost}},
			Subagents: []fullsessionv1.Subagent{{ID: "boundary-subagent", CostMicroUSD: &cost}},
		},
	}
}

func boundaryItemsRecord() fullsessionv1.Record {
	return fullsessionv1.Record{
		SourceID: "boundary-source", Agent: "codex", SessionID: "boundary-items",
		Session: fullsessionv1.Session{
			StartedAtMs: 1, LastActivityAtMs: 1, Commands: make([]string, fullsessionv1.MaxItems),
		},
	}
}

func canonicalWithRevision(record fullsessionv1.Record) ([]byte, error) {
	record.RevisionID = ""
	preimage, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(preimage)
	record.RevisionID = hex.EncodeToString(digest[:])
	return json.Marshal(record)
}

func record() fullsessionv1.Record {
	name, summary, status := "Complete SSH fixture", "Preserves parsed detail and ordered changes.", "inactive"
	branch, entrypoint, model := "feature/full-data", "codex", "gpt-5"
	firstPrompt, goal := "Restore the complete session without dropping diffs.", "Ship one complete thin path."
	duration, contextTokens, contextWindow := 12_000, 12_345, 272_000
	subModel, subDuration, subTurn := "gpt-5-mini", 2_000, 2
	cost, subagentCost := int64(125_000), int64(1_000)
	return fullsessionv1.Record{
		SourceID: "r_0123456789abcdef", Agent: "codex", SessionID: "019f4dde-db5b-7100-bdc0-09b5aaaac56f",
		Session: fullsessionv1.Session{
			Name: &name, Summary: &summary, Status: &status, WorkingDirectory: "/workspace/coslash",
			Branch: &branch, EditedFileCount: 1, DurationMs: &duration,
			Usage:        []fullsessionv1.ModelUsage{{Model: "gpt-5", InputTokens: 2000, OutputTokens: 400, CacheReadInputTokens: 800, CostMicroUSD: &cost}},
			CostMicroUSD: &cost, UnpricedModels: []string{}, StartedAtMs: 1_800_000_000_000,
			LastActivityAtMs: 1_800_000_012_000, Entrypoint: &entrypoint, Model: &model,
			ContextTokens: &contextTokens, ContextWindow: &contextWindow, Turns: 3, ToolUses: 4,
			FirstPrompt: &firstPrompt, Commands: []string{"go test ./..."}, Commits: []string{"feat: preserve complete SSH records"},
			CommitSHAs: []string{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}, Todos: []fullsessionv1.Todo{{Text: "verify restart", Done: true}},
			Digest: []fullsessionv1.DigestEntry{{Turn: 1, Category: "first_prompt", Description: firstPrompt, TimeMs: 1_800_000_000_000}},
			FileEdits: []fullsessionv1.FileEdit{{Path: "collector/example.go", Additions: 2, Deletions: 1, Edits: 2, Changes: []fullsessionv1.FileChange{
				{Kind: "diff", Operation: "Patch", Additions: 1, Deletions: 1, Text: "@@\n-old\n+new\n"},
				{Kind: "content", Operation: "Write", Additions: 1, Text: "package example\n"},
			}}},
			Subagents:    []fullsessionv1.Subagent{{ID: "agent-1", Name: "verify", Model: &subModel, Status: "returned", Task: "run focused tests", Result: "all passed", DurationMs: &subDuration, SpawnedAtTurn: &subTurn, ToolUses: 1, Commands: []fullsessionv1.SubagentCommand{{Label: "tests", Command: "go test ./..."}}, Usage: []fullsessionv1.ModelUsage{}, CostMicroUSD: &subagentCost}},
			Synthesis:    &fullsessionv1.SessionSynthesis{Goals: []string{goal}, Outcome: "complete", KeyDecisions: []string{"use exact revisions"}, NextStep: "handoff"},
			DeclaredGoal: &goal,
		},
	}
}

func grokRecord() fullsessionv1.Record {
	zero := int64(0)
	return fullsessionv1.Record{
		SourceID: "local-fixture", Agent: "grok", SessionID: "grok-unattributed",
		Session: fullsessionv1.Session{
			StartedAtMs: 1_800_000_000_000, LastActivityAtMs: 1_800_000_012_000,
			Usage:              []fullsessionv1.ModelUsage{},
			UnattributedTokens: &fullsessionv1.UnattributedUsage{InputTokens: 12, OutputTokens: 3, CacheReadInputTokens: 4},
			Subagents:          []fullsessionv1.Subagent{{ID: "grok-child", UnattributedTokens: &fullsessionv1.UnattributedUsage{InputTokens: 7, CostMicroUSD: &zero}, CostMicroUSD: &zero}},
		},
	}
}

func agyRecord() fullsessionv1.Record {
	name, summary, status := "Antigravity contract fixture", "Preserves bare Gemini model usage and subagent lineage.", "inactive"
	entrypoint, model, subModel := "agy", "gemini-4-carbon", "gemini-4-carbon"
	firstPrompt := "Add agy support to the collector contracts."
	duration, subDuration, subTurn := 15_000, 4_000, 1
	contextTokens, contextWindow := 1_500, 1_048_576
	cost, subCost := int64(4_050), int64(1_200)
	output := "ok\n"
	return fullsessionv1.Record{
		SourceID: "local-fixture", Agent: "agy", SessionID: "agy-root",
		Session: fullsessionv1.Session{
			Name: &name, Summary: &summary, Status: &status, WorkingDirectory: "/workspace/coslash",
			EditedFileCount: 0, DurationMs: &duration,
			Usage:        []fullsessionv1.ModelUsage{{Model: "gemini-4-carbon", InputTokens: 1_000, OutputTokens: 200, CacheReadInputTokens: 500, CostMicroUSD: &cost}},
			CostMicroUSD: &cost, UnpricedModels: []string{}, StartedAtMs: 1_800_000_000_000,
			LastActivityAtMs: 1_800_000_015_000, Entrypoint: &entrypoint, Model: &model,
			ContextTokens: &contextTokens, ContextWindow: &contextWindow, Turns: 2, ToolUses: 2,
			FirstPrompt: &firstPrompt, Commands: []string{"go test ./..."}, CommandOutputs: []*string{&output},
			Digest: []fullsessionv1.DigestEntry{{Turn: 1, Category: "first_prompt", Description: firstPrompt, TimeMs: 1_800_000_000_000}},
			Subagents: []fullsessionv1.Subagent{{
				ID: "agy-child", Name: "Research subagent", Model: &subModel, Status: "returned",
				Task: "inspect contracts", Result: "all sites enumerated", DurationMs: &subDuration, SpawnedAtTurn: &subTurn,
				ToolUses: 1, Commands: []fullsessionv1.SubagentCommand{{Label: "test", Command: "go test ./...", Output: &output}},
				Usage: []fullsessionv1.ModelUsage{{Model: "gemini-4-carbon", InputTokens: 500, OutputTokens: 20, CostMicroUSD: &subCost}}, CostMicroUSD: &subCost,
			}},
		},
	}
}

// commandOutputsRecord pairs each command with its output: a real output, a
// command without a result (null), and a real empty output.
func commandOutputsRecord() fullsessionv1.Record {
	value := record()
	value.Agent, value.SessionID = "claude", "claude-command-outputs"
	ok, failed, empty, pass := "ok\n", "exit status 1\n", "", "PASS"
	value.Session.Commands = []string{"go test ./...", "sleep 100", "false", "true"}
	value.Session.CommandOutputs = []*string{&ok, nil, &failed, &empty}
	subagent := value.Session.Subagents[0]
	subagent.Commands = []fullsessionv1.SubagentCommand{{Label: "tests", Command: "go test ./...", Output: &pass}, {Label: "wait", Command: "sleep 100"}}
	value.Session.Subagents = []fullsessionv1.Subagent{subagent}
	return value
}

func boundaryCommandOutputsRecord() fullsessionv1.Record {
	return fullsessionv1.Record{
		SourceID: "boundary-source", Agent: "claude", SessionID: "boundary-command-outputs",
		Session: fullsessionv1.Session{
			StartedAtMs: 1, LastActivityAtMs: 1,
			Commands: make([]string, fullsessionv1.MaxItems/2), CommandOutputs: make([]*string, fullsessionv1.MaxItems/2),
		},
	}
}

func pullRequestLinksRecord() fullsessionv1.Record {
	value := record()
	value.Agent, value.SessionID = "claude", "claude-pull-request-links"
	value.Session.PullRequests = 3
	value.Session.PullRequestLinks = []fullsessionv1.PullRequestLink{
		{URL: "https://github.com/acme/api/pull/2", Repository: "acme/api", Number: 2},
		{URL: "https://github.com/acme/api/pull/10", Repository: "acme/api", Number: 10},
		{URL: "https://github.com/acme/web/pull/1", Repository: "acme/web", Number: 1},
	}
	return value
}

func piRecord() fullsessionv1.Record {
	value := pullRequestLinksRecord()
	value.Agent, value.SessionID = "pi", "pi-fork"
	value.Session.Subagents = []fullsessionv1.Subagent{}
	value.Session.Usage = []fullsessionv1.ModelUsage{
		{Model: "provider/known-zero", InputTokens: 12, CostMicroUSD: new(int64)},
		{Model: "provider/unknown", InputTokens: 9007199254740993},
	}
	value.Session.UnattributedTokens = &fullsessionv1.UnattributedUsage{InputTokens: 7}
	yes, no, context := true, false, "Retained after compaction"
	value.Session.Digest = []fullsessionv1.DigestEntry{
		{Turn: 1, Category: "user", Description: "Inherited prompt", TimeMs: 1_800_000_000_000, SourceEntryID: "e1", BranchID: "b1", Inherited: &yes, Active: &no, ContextSelected: &yes, ContextDescription: &context},
		{Turn: 2, Category: "user", Description: "Current branch", TimeMs: 1_800_000_001_000, SourceEntryID: "e2", ParentEntryID: "e1", BranchID: "b2", Inherited: &no, Active: &yes, ContextSelected: &no},
	}
	value.Session.DetailsIncomplete = true
	value.Session.Skills = []fullsessionv1.Skill{{Name: "review", Content: "# Synthetic captured instructions\n"}}
	return value
}
