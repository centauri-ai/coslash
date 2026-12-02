package remotefacts

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/centauri-ai/coslash/collector/internal/session"
	"github.com/centauri-ai/coslash/collector/internal/vendors"
)

func validFamily() Family {
	return Family{
		SchemaVersion: SchemaVersion, ParserVersion: "parser-v1", Vendor: "codex",
		FamilyID: "root", State: StateComplete,
		Sessions:     []Session{{ID: "root", StartedAtMs: 1, LastActivityAtMs: 2, Usage: []ModelUsage{}, Spawns: []Spawn{}, CommandLabels: []string{}}},
		Metadata:     Metadata{Names: []MetadataName{}, Live: []MetadataLive{}},
		Fingerprints: []Fingerprint{{Key: "opaque-1", Size: 12, ModifiedAtMs: 2}},
	}
}

func TestFromParsedCapsOverLimitLists(t *testing.T) {
	nCmd, nSpawn, nModel := MaxCommands+1, MaxSpawnsPerSession+1, MaxModelsPerSession+1
	cmds := make([]session.SubagentCommand, nCmd)
	raw := make([]string, nCmd)
	spawns := map[string]vendors.SpawnState{}
	tokens := map[string]session.ModelTokens{}
	for i := 0; i < nSpawn; i++ {
		key := fmt.Sprintf("s%03d", i)
		spawns[key] = vendors.SpawnState{}
		if i < nCmd {
			cmds[i] = session.SubagentCommand{Label: "cmd"}
			raw[i] = "x"
		}
		if i < nModel {
			tokens[key] = session.ModelTokens{Cost: 1}
		}
	}
	last := fmt.Sprintf("s%03d", MaxSpawnsPerSession)
	f, err := FromParsed("claude", "root", "parser-v1", StateComplete, "", []*vendors.ParsedSession{
		{Session: &session.Session{ID: "root", StartedAt: 1, LastActivityTime: 2, Tokens: tokens, SessionDetails: session.SessionDetails{Commands: raw}}, Commands: cmds, Spawns: spawns},
		{Session: &session.Session{ID: "child", StartedAt: 1, LastActivityTime: 2}, ParentID: "root", SpawnKey: last},
	}, vendors.EmptySessionMetadata(), []vendors.FileFingerprint{{Key: "opaque", Size: 1, ModifiedAtMs: 2}})
	if err != nil {
		t.Fatal(err)
	}
	s := f.Sessions[0]
	if s.ID != "root" {
		s = f.Sessions[1]
	}
	if len(s.CommandLabels) != MaxCommands || len(s.Commands) != MaxCommands || len(s.Display.Commands) != MaxCommands {
		t.Fatalf("commands %d %d %d", len(s.CommandLabels), len(s.Commands), len(s.Display.Commands))
	}
	if len(s.Usage) != MaxModelsPerSession || s.RecordedCostMicros == nil || *s.RecordedCostMicros != int64(nModel)*1_000_000 {
		t.Fatalf("usage %d cost %v", len(s.Usage), s.RecordedCostMicros)
	}
	kept := false
	for _, spawn := range s.Spawns {
		kept = kept || spawn.Key == last
	}
	if len(s.Spawns) != MaxSpawnsPerSession || !kept {
		t.Fatalf("spawns %d kept %v", len(s.Spawns), kept)
	}
}

func TestFromParsedCompactsOversizedFamily(t *testing.T) {
	large := strings.Repeat("x", 600<<10)
	parsed := []*vendors.ParsedSession{
		{Session: &session.Session{ID: "root", StartedAt: 1, LastActivityTime: 2, Summary: &large}},
		{Session: &session.Session{ID: "child", StartedAt: 1, LastActivityTime: 2, Summary: &large}, ParentID: "root"},
	}
	f, err := FromParsed("codex", "root", "parser-v1", StateComplete, "", parsed, vendors.EmptySessionMetadata(), []vendors.FileFingerprint{{Key: "opaque", Size: 1, ModifiedAtMs: 2}})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if len(encoded) > MaxFamilyBytes || len(f.Sessions) != 2 {
		t.Fatalf("family has %d sessions and is %d bytes", len(f.Sessions), len(encoded))
	}
}

func TestValidateRejectsUnsortedAndUnboundedFacts(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Family)
	}{
		{"absolute-looking fingerprint with whitespace", func(f *Family) { f.Fingerprints[0].Key = "bad key" }},
		{"path-like fingerprint", func(f *Family) { f.Fingerprints[0].Key = "/tmp/secret" }},
		{"oversized display", func(f *Family) { f.Sessions[0].Name = strings.Repeat("x", MaxDisplayBytes+1) }},
		{"unknown parent", func(f *Family) { f.Sessions[0].ParentID = "missing" }},
		{"second root", func(f *Family) {
			f.Sessions = append(f.Sessions, Session{ID: "orphan", StartedAtMs: 1, LastActivityAtMs: 2, Usage: []ModelUsage{}, Spawns: []Spawn{}, CommandLabels: []string{}})
		}},
		{"negative count", func(f *Family) { f.Sessions[0].Counts.Errors = -1 }},
		{"unstructured stale reason", func(f *Family) {
			f.State, f.StaleReason = StateStale, "a transcript-derived failure"
		}},
		{"complete family carrying stale reason", func(f *Family) {
			f.StaleReason = StaleReasonReadFailed
		}},
		{"partial family carrying stale reason", func(f *Family) {
			f.State, f.StaleReason = StatePartial, StaleReasonReadFailed
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := validFamily()
			test.mutate(&f)
			if Validate(f) == nil {
				t.Fatal("invalid family accepted")
			}
		})
	}
}

func TestValidateHeaderMappingsMustReferenceFingerprint(t *testing.T) {
	f := validFamily()
	f.HeaderMappings = []HeaderMapping{{Key: "missing", SessionID: "root"}}
	if err := Validate(f); err == nil {
		t.Fatal("accepted header mapping without a matching fingerprint")
	}
}

func TestParsedRoundTripPreservesSessionDetails(t *testing.T) {
	model, branch, status, prompt := "gpt-5", "main", "waiting", "ship the fix"
	cost := 1.25
	turn := 3
	parsed := []*vendors.ParsedSession{{
		Session: &session.Session{Agent: "codex", ID: "root", Summary: &prompt, WorkingDirectory: "/workspace", Branch: &branch, Repository: &branch, StartedAt: 10, LastActivityTime: 20, Tokens: map[string]session.ModelTokens{"gpt-5": {InputTokens: 2, OutputTokens: 3, Cost: .5}}, SessionDetails: session.SessionDetails{Model: &model, Turns: 4, FirstPrompt: &prompt, Commands: []string{"go test ./..."}, Commits: []string{"abc123 fix"}, Todos: []session.Todo{{Text: "test", Done: true}}, Digest: []session.DigestEntry{{Turn: 1, Category: session.DigestUser, Description: prompt}}, FileEdits: []session.FileEdit{{Path: "main.go", Additions: 1}}}},
		Name:    "safe name", StatusHint: &status, RecordedCost: &cost, Spawns: map[string]vendors.SpawnState{"spawn": {Turn: &turn, Completed: true}}, Commands: []session.SubagentCommand{{Label: "tests", Command: "SECRET RAW COMMAND"}},
	}}
	f, err := FromParsed("codex", "root", "parser-v1", StateComplete, "", parsed, vendors.EmptySessionMetadata(), []vendors.FileFingerprint{{Key: "opaque", Size: 1, ModifiedAtMs: 2}})
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := f.Parsed()
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Session.ID != "root" || got[0].Session.WorkingDirectory != "/workspace" || *got[0].Session.FirstPrompt != prompt || got[0].Session.Commands[0] != "go test ./..." || got[0].Session.FileEdits[0].Path != "main.go" || got[0].Name != "safe name" || got[0].Commands[0].Label != "tests" || got[0].Commands[0].Command != "SECRET RAW COMMAND" || *got[0].RecordedCost != cost {
		t.Fatalf("round trip = %#v", got[0])
	}
}

// This reviewed census requires an explicit decision for every source field.
func TestFieldPrivacyAllowlistIsComplete(t *testing.T) {
	assertCensus(t, reflect.TypeOf(vendors.ParsedSession{}), map[string]bool{
		"Session": true, "LogPath": false, "LogModifiedAtMs": false,
		"ParentID": true, "SpawnKey": true, "Stopped": true, "Result": false, "Spawns": true,
		"Commands": true, "Name": true, "InTurn": true, "StatusHint": true, "RecordedCost": true,
		"RecordedModelCosts": false, "CostIncomplete": false, // local Grok composition provenance
	})
	assertCensus(t, reflect.TypeOf(session.Session{}), map[string]bool{
		"Agent": true, "ID": true, "ParentSessionID": false, "Name": true, "Summary": true, "Status": true,
		"WorkingDirectory": true, "Branch": true, "Repository": true, "RepositoryLocalOnly": true, "RecordedDirectories": false, "Locations": false,
		"EditedFileCount": true, "DurationMs": true, "Tokens": true, "Cost": true,
		"UnpricedModels": true, "Subagents": true, "StartedAt": true, "LastActivityTime": true,
		"SynthesisRevision": false,
		"TokensKnown":       false, "TokensUnavailable": false, "CostUnavailable": false, "UnattributedTokens": false, "TranscriptPath": false,
		"ActivityFallback": false, "DetailRevision": false, "Entrypoint": true,
		"LocalSSHMirror": false,
		"BrowserUse":     false,
		"AgentWorker":    false,
		"ReviewPending":  false, "ReviewError": false,
		"CommitLog": true, "SessionDetails": true,
	})
	assertCensus(t, reflect.TypeOf(session.SessionDetails{}), map[string]bool{
		"AgentError": false,
		"Model":      true, "ObservedModels": false, "ContextTokens": true, "ContextWindow": true, "Turns": true,
		"ToolUses": true, "Errors": true, "Compactions": true, "FirstPrompt": true,
		"Skills": false, "Commands": true, "CommandOutputs": false, "Commits": true, "PullRequests": true, "PullRequestLinks": true, "Todos": true,
		"CommitSHAs": false, // recomputed only from local repository history
		"Digest":     true, "FileEdits": true, "Git": true, "GitProbed": true,
		"LastEditAt": true, "Synthesis": true, "SynthesisPending": true,
		"DeclaredGoal": true, "CompactionSeed": true, "DetailsIncomplete": false,
	})
}

func TestCloneDisplayStripsLocalReviewState(t *testing.T) {
	clone, err := cloneDisplay(session.Session{ReviewPending: true, ReviewError: "private failure"})
	if err != nil {
		t.Fatal(err)
	}
	if clone.ReviewPending || clone.ReviewError != "" {
		t.Fatalf("review state crossed remote boundary: %#v", clone)
	}
	encoded, err := json.Marshal(clone)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encoded, []byte("reviewPending")) || bytes.Contains(encoded, []byte("reviewError")) {
		t.Fatalf("review state fields crossed remote boundary: %s", encoded)
	}
}

func assertCensus(t *testing.T, typ reflect.Type, decisions map[string]bool) {
	t.Helper()
	for i := 0; i < typ.NumField(); i++ {
		name := typ.Field(i).Name
		if _, ok := decisions[name]; !ok {
			t.Errorf("%s.%s lacks a privacy decision", typ.Name(), name)
		}
	}
	for name := range decisions {
		if _, ok := typ.FieldByName(name); !ok {
			t.Errorf("privacy census contains removed field %s.%s", typ.Name(), name)
		}
	}
}

func TestCloneDisplayDropsCommandOutputs(t *testing.T) {
	output := "secret output"
	source := session.Session{
		SessionDetails: session.SessionDetails{Commands: []string{"ls"}, CommandOutputs: []*string{&output}},
		Subagents:      []session.Subagent{{Commands: []session.SubagentCommand{{Label: "ls", Command: "ls", Output: &output}}}},
	}
	clone, err := cloneDisplay(source)
	if err != nil {
		t.Fatal(err)
	}
	if clone.CommandOutputs != nil || clone.Subagents[0].Commands[0].Output != nil {
		t.Fatalf("clone kept outputs: %+v", clone)
	}
	if source.Subagents[0].Commands[0].Output == nil {
		t.Fatal("cloneDisplay mutated its caller's subagent commands")
	}
}

func TestParsedRoundTripPreservesPullRequestLinks(t *testing.T) {
	links := []session.PullRequestLink{{URL: "https://github.com/acme/api/pull/2", Repository: "acme/api", Number: 2}}
	s := &session.Session{Agent: "codex", ID: "root", StartedAt: 10, LastActivityTime: 20, Tokens: map[string]session.ModelTokens{}}
	s.SetPullRequestLinks(links)
	f, err := FromParsed("codex", "root", "parser-v1", StateComplete, "", []*vendors.ParsedSession{{Session: s}}, vendors.EmptySessionMetadata(), []vendors.FileFingerprint{{Key: "opaque", Size: 1, ModifiedAtMs: 2}})
	if err != nil {
		t.Fatal(err)
	}
	if f.Sessions[0].Display.PullRequestLinks != nil {
		t.Fatal("display must not duplicate the links")
	}
	got, _, err := f.Parsed()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got[0].Session.PullRequestLinks, links) || got[0].Session.PullRequests != 1 {
		t.Fatalf("links = %#v, count = %d", got[0].Session.PullRequestLinks, got[0].Session.PullRequests)
	}
	f.Sessions[0].Counts.PullRequests = 2
	if err := Validate(f); err == nil {
		t.Fatal("a count that differs from the links must be rejected")
	}
	f.Sessions[0].Counts.PullRequests = 1
	f.Sessions[0].PullRequestLinks[0].Number = 3
	if err := Validate(f); err == nil {
		t.Fatal("links that differ from their URL must be rejected")
	}
}
