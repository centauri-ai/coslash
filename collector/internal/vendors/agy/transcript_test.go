package agy

import (
	"cmp"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/centauri-ai/coslash/collector/internal/session"
)

func trLogPath(home, id string) string {
	return filepath.Join(storeDir(home), "brain", id, ".system_generated", "logs", "transcript_full.jsonl")
}

func trParseFile(t *testing.T, path string, live bool) *transcript {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open transcript %s: %v", path, err)
	}
	parsed, parseErr := parseTranscript(f, live)
	closeErr := f.Close()
	if parseErr != nil {
		t.Fatalf("parse transcript %s: %v", path, parseErr)
	}
	if closeErr != nil {
		t.Fatalf("close transcript %s: %v", path, closeErr)
	}
	return parsed
}

func trToolCounts(tools []toolEvent) (paired, cancelled, inFlight int) {
	for _, ev := range tools {
		switch {
		case ev.Cancelled:
			cancelled++
		case ev.InFlight:
			inFlight++
		default:
			paired++
		}
	}
	return paired, cancelled, inFlight
}

func trSumTokens(usage []callUsage) expectedTokens {
	var out expectedTokens
	for _, u := range usage {
		out.Input += u.Input
		out.Output += u.Output
		out.CacheRead += u.CacheRead
	}
	return out
}

func trModelsByCall(tr *transcript) []string {
	out := make([]string, 0, len(tr.Usage))
	for _, u := range tr.Usage {
		out = append(out, cmp.Or(u.Model, tr.SettingsModel, "agy-unknown"))
	}
	return out
}

func trEditPaths(edits []session.FileEdit) []string {
	out := make([]string, 0, len(edits))
	for _, e := range edits {
		out = append(out, e.Path)
	}
	return out
}

func trValidDigestCategory(cat string) bool {
	switch cat {
	case session.DigestFirstPrompt,
		session.DigestUser,
		session.DigestQuestion,
		session.DigestTodos,
		session.DigestCompaction,
		session.DigestRecap,
		session.DigestPlan,
		session.DigestSubagent:
		return true
	default:
		return false
	}
}

func trAssertNoCanary(t *testing.T, tr *transcript, s *session.Session, canaries ...string) {
	t.Helper()
	rawSession, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal session: %v", err)
	}
	sessionJSON := string(rawSession)

	var trStrings []string
	if tr != nil {
		trStrings = append(trStrings, tr.FirstRequest, tr.Title, tr.SettingsModel, tr.LastReply)
		for _, ev := range tr.Tools {
			trStrings = append(trStrings, ev.Name, ev.Result, ev.Status)
		}
		for _, sc := range tr.SubagentCalls {
			trStrings = append(trStrings, sc.TypeName, sc.Prompt, sc.Role)
		}
	}

	for _, canary := range canaries {
		if strings.Contains(sessionJSON, canary) {
			t.Errorf("session JSON leaked forbidden substring %q: %s", canary, sessionJSON)
		}
		for _, str := range trStrings {
			if strings.Contains(str, canary) {
				t.Errorf("transcript field leaked forbidden substring %q: %q", canary, str)
			}
		}
	}
}

func TestTranscriptScenarios(t *testing.T) {
	names := scenarios(t)
	if len(names) < 16 {
		t.Fatalf("scenarios count = %d, want at least 16", len(names))
	}

	wantSettings153 := map[string]string{
		"v153-simple":    "gemini-3.8-flash",
		"v153-read-edit": "gemini-4-argon",
	}

	for _, scen := range names {
		t.Run(scen, func(t *testing.T) {
			home := copyScenario(t, scen)
			exp := loadExpected(t, scen)

			parsedByID := make(map[string]*transcript, len(exp.Conversations))
			sessionByID := make(map[string]*session.Session, len(exp.Conversations))

			for _, conv := range exp.Conversations {
				logPath := trLogPath(home, conv.ID)
				if !conv.HasTranscript {
					if _, err := os.Stat(logPath); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("%s/%s: expected missing transcript, stat err = %v", scen, conv.ID, err)
					}
					continue
				}

				tr := trParseFile(t, logPath, false)
				var s session.Session
				tr.apply(&s)

				parsedByID[conv.ID] = tr
				sessionByID[conv.ID] = &s

				if tr.Title != conv.Title {
					t.Errorf("%s/%s: tr.Title = %q, want %q", scen, conv.ID, tr.Title, conv.Title)
				}
				if conv.Title == "" {
					if s.Name != nil {
						t.Errorf("%s/%s: s.Name = %q, want nil", scen, conv.ID, *s.Name)
					}
					if s.FirstPrompt != nil {
						t.Errorf("%s/%s: s.FirstPrompt = %q, want nil", scen, conv.ID, *s.FirstPrompt)
					}
				} else {
					if s.Name == nil || *s.Name != conv.Title {
						t.Errorf("%s/%s: s.Name = %v, want %q", scen, conv.ID, s.Name, conv.Title)
					}
					if s.FirstPrompt == nil || *s.FirstPrompt == "" {
						t.Errorf("%s/%s: s.FirstPrompt is empty, want non-empty", scen, conv.ID)
					}
				}

				if tr.UserTurns != conv.UserTurns || s.Turns != conv.UserTurns {
					t.Errorf("%s/%s: turns = (%d, %d), want %d", scen, conv.ID, tr.UserTurns, s.Turns, conv.UserTurns)
				}
				if len(tr.Tools) != conv.ToolCalls || s.ToolUses != conv.ToolCalls {
					t.Errorf("%s/%s: toolCalls = (%d, %d), want %d", scen, conv.ID, len(tr.Tools), s.ToolUses, conv.ToolCalls)
				}

				paired, cancelled, inFlight := trToolCounts(tr.Tools)
				if paired != conv.PairedResults {
					t.Errorf("%s/%s: pairedResults = %d, want %d", scen, conv.ID, paired, conv.PairedResults)
				}
				if cancelled != conv.CancelledCalls {
					t.Errorf("%s/%s: cancelledCalls = %d, want %d", scen, conv.ID, cancelled, conv.CancelledCalls)
				}
				if inFlight != conv.InFlightCalls {
					t.Errorf("%s/%s: inFlightCalls = %d, want %d", scen, conv.ID, inFlight, conv.InFlightCalls)
				}

				if tr.Errors != conv.Errors || s.Errors != conv.Errors {
					t.Errorf("%s/%s: errors = (%d, %d), want %d", scen, conv.ID, tr.Errors, s.Errors, conv.Errors)
				}
				if tr.SystemMessages != conv.SystemMessages {
					t.Errorf("%s/%s: systemMessages = %d, want %d", scen, conv.ID, tr.SystemMessages, conv.SystemMessages)
				}

				gotTokens := trSumTokens(tr.Usage)
				if gotTokens != conv.Tokens {
					t.Errorf("%s/%s: tokens = %+v, want %+v", scen, conv.ID, gotTokens, conv.Tokens)
				}

				gotModels := trModelsByCall(tr)
				if !slices.Equal(gotModels, conv.ModelsByCall) {
					t.Errorf("%s/%s: modelsByCall = %v, want %v", scen, conv.ID, gotModels, conv.ModelsByCall)
				}

				gotEdits := trEditPaths(s.FileEdits)
				if !slices.Equal(gotEdits, conv.FileEdits) {
					t.Errorf("%s/%s: fileEdits = %v, want %v", scen, conv.ID, gotEdits, conv.FileEdits)
				}
				if s.EditedFileCount != len(conv.FileEdits) {
					t.Errorf("%s/%s: EditedFileCount = %d, want %d", scen, conv.ID, s.EditedFileCount, len(conv.FileEdits))
				}

				if len(s.Commands) != len(s.CommandOutputs) {
					t.Errorf("%s/%s: Commands len %d != CommandOutputs len %d", scen, conv.ID, len(s.Commands), len(s.CommandOutputs))
				}
				for i, out := range s.CommandOutputs {
					if out != nil && (strings.HasPrefix(*out, "Created At:") || strings.HasPrefix(*out, "Completed At:")) {
						t.Errorf("%s/%s: CommandOutputs[%d] retained GENERIC timestamp header: %q", scen, conv.ID, i, *out)
					}
				}

				for i, entry := range s.Digest {
					if !trValidDigestCategory(entry.Category) {
						t.Errorf("%s/%s: Digest[%d] has invalid category %q", scen, conv.ID, i, entry.Category)
					}
				}

				trAssertNoCanary(t, tr, &s,
					"<USER_REQUEST>",
					"</USER_REQUEST>",
					"<ADDITIONAL_METADATA>",
					"<USER_SETTINGS_CHANGE>",
				)

				// C-2/C-4 boundary: apply writes details only, never tokens/models/availability flags.
				if s.Tokens != nil || s.Cost != nil || s.Model != nil || s.ObservedModels != nil {
					t.Errorf("%s/%s: apply populated token/model fields owned by agy-07", scen, conv.ID)
				}
				if s.TokensUnavailable || s.CostUnavailable || s.DetailsIncomplete || s.UnattributedTokens != nil {
					t.Errorf("%s/%s: apply set forbidden availability flag", scen, conv.ID)
				}

				if exp.AgyVersion == "1.5.3" {
					for i, u := range tr.Usage {
						if u.Model != "" {
							t.Errorf("%s/%s: 1.5.3 usage[%d].Model = %q, want empty", scen, conv.ID, i, u.Model)
						}
					}
					if wantModel, ok := wantSettings153[scen]; ok && tr.SettingsModel != wantModel {
						t.Errorf("%s/%s: SettingsModel = %q, want %q", scen, conv.ID, tr.SettingsModel, wantModel)
					}
				}
			}

			switch scen {
			case "v1520-parallel-cancel":
				conv := exp.Conversations[0]
				_, cancelled, _ := trToolCounts(parsedByID[conv.ID].Tools)
				if cancelled != 1 {
					t.Fatalf("v1520-parallel-cancel: cancelled = %d, want 1", cancelled)
				}

			case "synthetic-error-message":
				conv := exp.Conversations[0]
				tr := parsedByID[conv.ID]
				s := sessionByID[conv.ID]
				if tr.Errors != 2 {
					t.Fatalf("synthetic-error-message: Errors = %d, want 2", tr.Errors)
				}
				trAssertNoCanary(t, tr, s, "synthetic thinking text that must never be stored")

			case "v1520-subagent":
				root := parsedByID["0c9c3c7b-9c36-442c-8fd5-c6c3d45cad2b"]
				rootSess := sessionByID["0c9c3c7b-9c36-442c-8fd5-c6c3d45cad2b"]
				if len(root.SubagentCalls) != 1 {
					t.Fatalf("v1520-subagent root: SubagentCalls = %d, want 1", len(root.SubagentCalls))
				}
				if root.SubagentCalls[0].TypeName != "research" || root.SubagentCalls[0].Prompt == "" {
					t.Errorf("v1520-subagent root: SubagentCalls[0] = %+v", root.SubagentCalls[0])
				}
				sawSubagentDigest := false
				for _, d := range rootSess.Digest {
					if d.Category == session.DigestSubagent && d.SpawnKey == "research" {
						sawSubagentDigest = true
					}
				}
				if !sawSubagentDigest {
					t.Errorf("v1520-subagent root: missing subagent digest entry in %+v", rootSess.Digest)
				}

				child := parsedByID["99ca62ba-35cf-42e2-b6e4-c03b494061e9"]
				childSess := sessionByID["99ca62ba-35cf-42e2-b6e4-c03b494061e9"]
				if child.Title != "" || childSess.Name != nil {
					t.Errorf("v1520-subagent child: Title=%q Name=%v, want empty/nil", child.Title, childSess.Name)
				}
				if child.SystemMessages != 1 {
					t.Errorf("v1520-subagent child: SystemMessages = %d, want 1", child.SystemMessages)
				}

			case "synthetic-background-task":
				conv := exp.Conversations[0]
				tr := parsedByID[conv.ID]
				if len(tr.Tools) != 1 || !tr.Tools[0].Background || tr.Tools[0].Cancelled || tr.Tools[0].InFlight || tr.Errors != 0 {
					t.Errorf("synthetic-background-task: tool=%+v errors=%d", tr.Tools, tr.Errors)
				}
			}
		})
	}
}

func TestModelNormalize(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"gemini-4-carbon-low", "gemini-4-carbon"},
		{"gemini-4-carbon-medium", "gemini-4-carbon"},
		{"gemini-4-carbon-high", "gemini-4-carbon"},
		{"gemini-4-carbon-xhigh", "gemini-4-carbon"},
		{"  gemini-3.8-flash-HIGH  ", "gemini-3.8-flash"},
		{"gemini-4-argon", "gemini-4-argon"},
		{"claude-sonnet-4-6", "claude-sonnet-4-6"},
		{"gemini-2.5-pro-preview", "gemini-2.5-pro-preview"},
		{"-high", "-high"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := normalizeModel(tc.in); got != tc.want {
			t.Errorf("normalizeModel(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestModelFromSettingsText(t *testing.T) {
	cases := []struct {
		name   string
		in     string
		want   string
		wantOK bool
	}{
		{
			name:   "short to form from brief",
			in:     "to Gemini 4 Carbon (Medium)",
			want:   "gemini-4-carbon",
			wantOK: true,
		},
		{
			name:   "v153 flash with dot in version",
			in:     "The user changed setting `Model Selection` from None to Gemini 3.8 Flash (Medium). No need to acknowledge this change, just keep it in mind for future actions.",
			want:   "gemini-3.8-flash",
			wantOK: true,
		},
		{
			name:   "v153 argon high",
			in:     "The user changed setting `Model Selection` from None to Gemini 4 Argon (High). No need to acknowledge this change.",
			want:   "gemini-4-argon",
			wantOK: true,
		},
		{
			name:   "switch between two models xhigh",
			in:     "The user changed setting `Model Selection` from Gemini 3.8 Flash (Low) to Gemini 4 Carbon (XHigh).",
			want:   "gemini-4-carbon",
			wantOK: true,
		},
		{
			name:   "model selection without effort parens",
			in:     "The user changed setting `Model Selection` from None to Claude Sonnet 4.6.",
			want:   "claude-sonnet-4.6",
			wantOK: true,
		},
		{
			name:   "changed to None",
			in:     "The user changed setting `Model Selection` from Gemini 4 Carbon (Medium) to None.",
			want:   "",
			wantOK: false,
		},
		{
			name:   "other setting ignored",
			in:     "The user changed setting `Terminal Auto Execution` from Off to On.",
			want:   "",
			wantOK: false,
		},
		{
			name:   "unrelated prose ignored",
			in:     "Please refactor from line 10 to line 20 in stats.py.",
			want:   "",
			wantOK: false,
		},
		{
			name:   "empty",
			in:     "   ",
			want:   "",
			wantOK: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := modelFromSettingsText(tc.in)
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("modelFromSettingsText(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestTranscriptPairingAndLiveEOF(t *testing.T) {
	lines := strings.Join([]string{
		`{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-12-01T00:00:01Z","content":"<USER_REQUEST>\nRun checks\n</USER_REQUEST>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-01T00:00:02Z","model":"gemini-4-carbon-medium","input_tokens":100,"output_tokens":20,"cache_read_tokens":0,"tool_calls":[{"name":"run_command","args":{"CommandLine":"pytest -q","toolSummary":"Run pytest"}},{"name":"run_command","args":{"CommandLine":"ruff check","toolSummary":"Run ruff"}}]}`,
		`{"step_index":2,"type":"GENERIC","status":"DONE","created_at":"2026-12-01T00:00:03Z","content":"Created At: 2026-12-01T00:00:02Z\nCompleted At: 2026-12-01T00:00:03Z\nCreated At: 2026-12-01T00:00:02Z\nCompleted At: 2026-12-01T00:00:03Z\n3 passed"}`,
		// Second tool in step 1 is superseded by next PLANNER_RESPONSE -> always Cancelled.
		`{"step_index":3,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-01T00:00:04Z","model":"gemini-4-carbon-medium","input_tokens":120,"output_tokens":15,"cache_read_tokens":50,"tool_calls":[{"name":"read_file","args":{"Path":"/home/dev/repo/a.py"}}]}`,
		// Step 3 tool is superseded by USER_INPUT -> always Cancelled.
		`{"step_index":4,"type":"USER_INPUT","status":"DONE","created_at":"2026-12-01T00:00:05Z","content":"<USER_REQUEST>\nContinue\n</USER_REQUEST>"}`,
		// Step 5 leaves 2 tools queued at EOF.
		`{"step_index":5,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-01T00:00:06Z","model":"gemini-4-carbon-medium","input_tokens":140,"output_tokens":30,"cache_read_tokens":80,"tool_calls":[{"name":"run_command","args":{"CommandLine":"go test ./..."}},{"name":"read_file","args":{"Path":"/home/dev/repo/b.py"}}]}`,
	}, "\n") + "\n"

	dead, err := parseTranscript(strings.NewReader(lines), false)
	if err != nil {
		t.Fatalf("parseTranscript(live=false): %v", err)
	}
	paired, cancelled, inFlight := trToolCounts(dead.Tools)
	if paired != 1 || cancelled != 4 || inFlight != 0 {
		t.Fatalf("live=false counts = (paired=%d, cancelled=%d, inFlight=%d), want (1, 4, 0)", paired, cancelled, inFlight)
	}

	live, err := parseTranscript(strings.NewReader(lines), true)
	if err != nil {
		t.Fatalf("parseTranscript(live=true): %v", err)
	}
	paired, cancelled, inFlight = trToolCounts(live.Tools)
	if paired != 1 || cancelled != 2 || inFlight != 2 {
		t.Fatalf("live=true counts = (paired=%d, cancelled=%d, inFlight=%d), want (1, 2, 2)", paired, cancelled, inFlight)
	}
	if !live.Tools[1].Cancelled || !live.Tools[2].Cancelled {
		t.Errorf("mid-transcript superseded calls should remain Cancelled even when live=true: %+v", live.Tools)
	}
	if !live.Tools[3].InFlight || !live.Tools[4].InFlight {
		t.Errorf("EOF queued calls should be InFlight when live=true: %+v", live.Tools)
	}

	var s session.Session
	live.apply(&s)
	if len(s.Commands) != 3 || len(s.CommandOutputs) != 3 {
		t.Fatalf("commands=%v outputs=%v, want 3 entries", s.Commands, s.CommandOutputs)
	}
	if s.CommandOutputs[0] == nil || *s.CommandOutputs[0] != "3 passed" {
		t.Errorf("CommandOutputs[0] = %v, want %q", s.CommandOutputs[0], "3 passed")
	}
	if s.CommandOutputs[1] != nil || s.CommandOutputs[2] != nil {
		t.Errorf("unpaired commands must have nil outputs: %+v", s.CommandOutputs)
	}
}

func TestTranscriptPartialLineAndCorruption(t *testing.T) {
	validStep := `{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-12-01T00:00:00Z","content":"<USER_REQUEST>\nHello\n</USER_REQUEST>"}`

	t.Run("partial final line without newline ignored", func(t *testing.T) {
		raw := validStep + "\n" + `{"step_index":1,"type":"PLANNER_RESPONSE","content":"half-writt`
		tr, err := parseTranscript(strings.NewReader(raw), true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if tr.Steps != 1 || tr.UserTurns != 1 || tr.Title != "Hello" {
			t.Fatalf("got Steps=%d UserTurns=%d Title=%q", tr.Steps, tr.UserTurns, tr.Title)
		}
	})

	t.Run("single partial line at EOF ignored", func(t *testing.T) {
		tr, err := parseTranscript(strings.NewReader(`{"step_index":0`), true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if tr.Steps != 0 {
			t.Fatalf("Steps = %d, want 0", tr.Steps)
		}
	})

	t.Run("complete final line without newline parsed", func(t *testing.T) {
		tr, err := parseTranscript(strings.NewReader(validStep), false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if tr.Steps != 1 || tr.Title != "Hello" {
			t.Fatalf("Steps=%d Title=%q, want 1 / Hello", tr.Steps, tr.Title)
		}
	})

	t.Run("malformed rows are skipped between valid rows", func(t *testing.T) {
		secondStep := strings.Replace(validStep, `"step_index":0`, `"step_index":2`, 1)
		raw := validStep + "\n" + `{"step_index": bad}` + "\nnot-json\n" + secondStep + "\n"
		tr, err := parseTranscript(strings.NewReader(raw), false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if tr.Steps != 2 || tr.UserTurns != 2 || tr.Title != "Hello" || tr.MalformedLines != 2 {
			t.Fatalf("got Steps=%d UserTurns=%d Title=%q MalformedLines=%d, want 2 / 2 / Hello / 2", tr.Steps, tr.UserTurns, tr.Title, tr.MalformedLines)
		}
	})

	t.Run("malformed row only returns empty transcript", func(t *testing.T) {
		tr, err := parseTranscript(strings.NewReader("not-json-at-all\n"), false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if tr.Steps != 0 || tr.MalformedLines != 1 {
			t.Fatalf("Steps = %d, MalformedLines = %d, want 0 / 1", tr.Steps, tr.MalformedLines)
		}
	})
}

func TestTranscriptUnknownTypeAndSystemMessage(t *testing.T) {
	raw := strings.Join([]string{
		`{"step_index":0,"type":"SYSTEM_MESSAGE","status":"DONE","created_at":"2026-12-01T00:00:00Z","content":"The following is a <SYSTEM_MESSAGE> subagent instructions"}`,
		`{"step_index":1,"type":"FUTURE_STEP_V99","status":"DONE","created_at":"2026-12-01T00:00:01Z","content":"ignored future payload"}`,
		`{"step_index":2,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-01T00:00:02Z","model":"gemini-4-carbon-low","input_tokens":50,"output_tokens":10,"cache_read_tokens":0,"content":"Finished child task.","tool_calls":[{"name":"read_file","args":{"Path":"/home/dev/repo/main.go"}}]}`,
		`{"step_index":3,"type":"UNKNOWN_HEARTBEAT","status":"DONE","created_at":"2026-12-01T00:00:03Z"}`,
		`{"step_index":4,"type":"GENERIC","status":"DONE","created_at":"2026-12-01T00:00:04Z","content":"Created At: 2026-12-01T00:00:02Z\nCompleted At: 2026-12-01T00:00:04Z\npackage main"}`,
	}, "\n") + "\n"

	tr, err := parseTranscript(strings.NewReader(raw), false)
	if err != nil {
		t.Fatalf("parseTranscript: %v", err)
	}
	if tr.Steps != 5 || tr.SystemMessages != 1 || tr.UnknownTypes != 2 || tr.Errors != 0 {
		t.Fatalf("Steps=%d SystemMessages=%d UnknownTypes=%d Errors=%d", tr.Steps, tr.SystemMessages, tr.UnknownTypes, tr.Errors)
	}
	if tr.Title != "" || tr.UserTurns != 0 {
		t.Fatalf("child without USER_INPUT must keep Title empty: Title=%q UserTurns=%d", tr.Title, tr.UserTurns)
	}
	// Unknown step between PLANNER_RESPONSE and GENERIC must not disturb tool pairing.
	paired, cancelled, inFlight := trToolCounts(tr.Tools)
	if paired != 1 || cancelled != 0 || inFlight != 0 {
		t.Fatalf("counts = (%d, %d, %d), want (1, 0, 0)", paired, cancelled, inFlight)
	}

	var s session.Session
	tr.apply(&s)
	if s.Name != nil || s.FirstPrompt != nil {
		t.Errorf("Name=%v FirstPrompt=%v, want nil", s.Name, s.FirstPrompt)
	}
	if len(s.Digest) != 1 || s.Digest[0].Category != session.DigestRecap || s.Digest[0].Description != "Finished child task." {
		t.Errorf("unexpected Digest: %+v", s.Digest)
	}
}

func TestTranscriptBackgroundAndErrors(t *testing.T) {
	raw := strings.Join([]string{
		`{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-12-01T00:00:10Z","content":"<USER_REQUEST>\nStart server and test\n</USER_REQUEST>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-01T00:00:11Z","tool_calls":[{"name":"run_command","args":{"CommandLine":"npm run dev"}},{"name":"run_command","args":{"CommandLine":"curl localhost:3000"}}]}`,
		`{"step_index":2,"type":"GENERIC","status":"RUNNING","created_at":"2026-12-01T00:00:12Z","content":"Background task bg-1 started"}`,
		`{"step_index":3,"type":"GENERIC","status":"ERROR","created_at":"2026-12-01T00:00:13Z","content":"Created At: 2026-12-01T00:00:12Z\nCompleted At: 2026-12-01T00:00:13Z\nEncountered error in step execution: connection refused"}`,
		// PLANNER_RESPONSE ERROR without token keys should count error without adding bogus usage.
		`{"step_index":4,"type":"PLANNER_RESPONSE","status":"ERROR","created_at":"2026-12-01T00:00:09Z","error":"upstream rate limit","content":"should not become summary"}`,
		`{"step_index":5,"source":"SYSTEM","type":"ERROR_MESSAGE","status":"DONE","created_at":"2026-12-01T00:00:14Z","content":"API error 429"}`,
	}, "\n") + "\n"

	tr, err := parseTranscript(strings.NewReader(raw), false)
	if err != nil {
		t.Fatalf("parseTranscript: %v", err)
	}
	if tr.Errors != 3 {
		t.Fatalf("Errors = %d, want 3 (GENERIC ERROR + PLANNER_RESPONSE ERROR + ERROR_MESSAGE)", tr.Errors)
	}
	if len(tr.Usage) != 0 {
		t.Fatalf("Usage = %+v, want empty when token fields absent", tr.Usage)
	}
	if len(tr.Tools) != 2 {
		t.Fatalf("Tools = %d, want 2", len(tr.Tools))
	}
	if !tr.Tools[0].Background || tr.Tools[0].Status != "RUNNING" || tr.Tools[0].Cancelled || tr.Tools[0].InFlight {
		t.Errorf("Tools[0] = %+v, want Background RUNNING paired", tr.Tools[0])
	}
	if tr.Tools[1].Status != "ERROR" || tr.Tools[1].Result != "Encountered error in step execution: connection refused" {
		t.Errorf("Tools[1] = %+v", tr.Tools[1])
	}

	var s session.Session
	tr.apply(&s)
	if s.Summary != nil {
		t.Errorf("ERROR planner response must not populate Summary: %q", *s.Summary)
	}
	if s.StartedAt > s.LastActivityTime || s.DurationMs == nil || *s.DurationMs != 5000 {
		t.Errorf("StartedAt=%d LastActivityTime=%d DurationMs=%v", s.StartedAt, s.LastActivityTime, s.DurationMs)
	}
}

func TestTranscriptCommandsAndFileEdits(t *testing.T) {
	longRequestFirstLine := strings.Repeat("語", 140)
	oversizedOutput := strings.Repeat("x", session.CommandOutputLimit+2048)

	steps := []map[string]any{
		{
			"step_index": 0,
			"type":       "USER_INPUT",
			"status":     "DONE",
			"created_at": "2026-12-01T00:00:01Z",
			"content":    "<USER_REQUEST>\n" + longRequestFirstLine + "\nsecond line ignored in title\n</USER_REQUEST>",
		},
		{
			"step_index": 1,
			"type":       "PLANNER_RESPONSE",
			"status":     "DONE",
			"created_at": "2026-12-01T00:00:02Z",
			"content":    "Intermediate progress note.",
			"tool_calls": []map[string]any{
				{"name": "write_file", "args": map[string]any{"Path": "/home/dev/repo/new.go", "Content": "package main\nfunc a() {}\n"}},
				{"name": "edit_file", "args": map[string]any{"Path": "/home/dev/repo/new.go", "Target": "func a() {}", "Replacement": "func a() int { return 1 }"}},
				{"name": "replace_file_content", "args": map[string]any{"TargetFile": "/home/dev/repo/legacy.go", "TargetContent": "old", "ReplacementContent": "new\nline"}},
				{"name": "multi_replace_file_content", "args": map[string]any{
					"TargetFile": "/home/dev/repo/multi.go",
					"ReplacementChunks": []map[string]any{
						{"TargetContent": "x", "ReplacementContent": "y"},
					},
				}},
				{"name": "run_command", "args": map[string]any{"CommandLine": "git commit -m 'feat: add parser'", "toolSummary": "Git commit"}},
				{"name": "run_command", "args": map[string]any{"CommandLine": "git commit --dry-run -m 'nope'", "toolSummary": "Dry run"}},
				{"name": "run_command", "args": map[string]any{"CommandLine": "gh pr create --fill", "toolSummary": "Create PR"}},
				{"name": "run_command", "args": map[string]any{"CommandLine": "cat huge.log", "toolSummary": "Read huge log"}},
				{"name": "update_steps", "args": map[string]any{}},
				{"name": "search_web", "args": map[string]any{"query": "golang"}},
			},
		},
		{"step_index": 2, "type": "GENERIC", "status": "DONE", "content": "Created At: 2026-12-01T00:00:02Z\nCompleted At: 2026-12-01T00:00:02Z\nCreated file /home/dev/repo/new.go"},
		{"step_index": 3, "type": "GENERIC", "status": "DONE", "content": "Created At: 2026-12-01T00:00:02Z\nCompleted At: 2026-12-01T00:00:02Z\nEdited file"},
		{"step_index": 4, "type": "GENERIC", "status": "DONE", "content": "Replaced content"},
		{"step_index": 5, "type": "GENERIC", "status": "DONE", "content": "Replaced chunks"},
		{"step_index": 6, "type": "GENERIC", "status": "DONE", "content": "Created At: 2026-12-01T00:00:02Z\nCompleted At: 2026-12-01T00:00:02Z\n[main 1a2b3c4] feat: add parser\n 1 file changed, 2 insertions(+)"},
		{"step_index": 7, "type": "GENERIC", "status": "DONE", "content": "[main 9999999] nope"},
		{"step_index": 8, "type": "GENERIC", "status": "DONE", "content": "https://github.com/centauri-ai/coslash/pull/999\n"},
		{"step_index": 9, "type": "GENERIC", "status": "DONE", "content": oversizedOutput},
		{"step_index": 10, "type": "GENERIC", "status": "DONE", "content": "OK"},
		{"step_index": 11, "type": "GENERIC", "status": "DONE", "content": "Results"},
		{
			"step_index": 12,
			"type":       "PLANNER_RESPONSE",
			"status":     "DONE",
			"created_at": "2026-12-01T00:00:05Z",
			"content":    "All edits and checks completed.",
		},
	}

	var buf strings.Builder
	for _, st := range steps {
		line, err := json.Marshal(st)
		if err != nil {
			t.Fatalf("marshal step: %v", err)
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}

	tr, err := parseTranscript(strings.NewReader(buf.String()), false)
	if err != nil {
		t.Fatalf("parseTranscript: %v", err)
	}
	if utf8.RuneCountInString(tr.Title) != 120 || strings.Contains(tr.Title, "\n") {
		t.Fatalf("Title rune len = %d, Title = %q", utf8.RuneCountInString(tr.Title), tr.Title)
	}

	var s session.Session
	tr.apply(&s)

	if s.ToolUses != 10 {
		t.Errorf("ToolUses = %d, want 10", s.ToolUses)
	}
	wantEdits := []string{"/home/dev/repo/new.go", "/home/dev/repo/legacy.go", "/home/dev/repo/multi.go"}
	if got := trEditPaths(s.FileEdits); !slices.Equal(got, wantEdits) {
		t.Errorf("FileEdits = %v, want %v", got, wantEdits)
	}
	if !s.FileEdits[0].IsNew {
		t.Errorf("new.go should have IsNew=true: %+v", s.FileEdits[0])
	}
	if len(s.Commits) != 1 || !strings.Contains(s.Commits[0], "feat: add parser") {
		t.Errorf("Commits = %v, want 1 non-dry-run commit", s.Commits)
	}
	if s.PullRequests != 1 || len(s.PullRequestLinks) != 1 || s.PullRequestLinks[0].URL != "https://github.com/centauri-ai/coslash/pull/999" {
		t.Errorf("PullRequests=%d PullRequestLinks=%+v", s.PullRequests, s.PullRequestLinks)
	}
	if s.CommandOutputs[3] == nil || len(*s.CommandOutputs[3]) >= len(oversizedOutput) || len(*s.CommandOutputs[3]) > session.CommandOutputLimit+128 {
		t.Errorf("CommandOutputs[3] len = %d, want truncated near %d", len(*s.CommandOutputs[3]), session.CommandOutputLimit)
	}
	labelled := tr.labelledCommands()
	if len(labelled) != 4 || labelled[0].Label != "Git commit" {
		t.Errorf("labelledCommands = %+v", labelled)
	}
	if s.Summary == nil || *s.Summary != "All edits and checks completed." {
		t.Errorf("Summary = %v, want final recap", s.Summary)
	}
}

func TestTranscriptFileEditsOnlyCompletedCalls(t *testing.T) {
	tr := &transcript{Tools: []toolEvent{
		{
			Name:   "write_file",
			Args:   map[string]any{"Path": "/repo/complete.go", "Content": "package complete"},
			Result: "Created file /repo/complete.go",
			Status: "DONE",
		},
		{
			Name:   "edit_file",
			Args:   map[string]any{"Path": "/repo/error.go", "Target": "old", "Replacement": "new"},
			Status: "ERROR",
		},
		{
			Name:       "replace_file_content",
			Args:       map[string]any{"TargetFile": "/repo/running.go", "TargetContent": "old", "ReplacementContent": "new"},
			Status:     "RUNNING",
			Background: true,
		},
		{
			Name:      "multi_replace_file_content",
			Args:      map[string]any{"TargetFile": "/repo/cancelled.go", "ReplacementChunks": []any{}},
			Cancelled: true,
		},
		{
			Name:     "write_file",
			Args:     map[string]any{"Path": "/repo/in-flight.go", "Content": "package pending"},
			InFlight: true,
		},
	}}

	var s session.Session
	tr.apply(&s)
	if got := trEditPaths(s.FileEdits); !slices.Equal(got, []string{"/repo/complete.go"}) {
		t.Fatalf("FileEdits paths = %v, want only completed operation", got)
	}
	if s.EditedFileCount != 1 {
		t.Fatalf("EditedFileCount = %d, want 1", s.EditedFileCount)
	}
}

func TestTranscriptDryRunDetectionIgnoresShellComments(t *testing.T) {
	for _, command := range []string{
		"git commit -m 'release' # --dry-run is disabled",
		"git commit -m 'release';# --dry-run is disabled",
	} {
		if trCommandHasDryRun(command) {
			t.Errorf("trCommandHasDryRun(%q) = true, want false", command)
		}
		tr := &transcript{Tools: []toolEvent{{
			Name:   "run_command",
			Args:   map[string]any{"CommandLine": command},
			Result: "[main abcdefg] release",
			Status: "DONE",
		}}}
		_, commits, _ := tr.extractCommands()
		if len(commits) != 1 {
			t.Errorf("extractCommands(%q) returned %d commits, want 1", command, len(commits))
		}
	}
	if !trCommandHasDryRun("git commit -m 'release' --dry-run") {
		t.Error("trCommandHasDryRun should detect an actual dry-run option")
	}
	if !trCommandHasDryRun("git commit -m 'release'\\ # --dry-run") {
		t.Error("trCommandHasDryRun should preserve a flag after an escaped space")
	}
}

func TestTranscriptPrivacyNoScaffoldingOrThinking(t *testing.T) {
	raw := strings.Join([]string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-01T00:00:00Z","content":"<USER_REQUEST>\nFix bug in parser\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nCANARY_META_SECRET local time workstation path\n</ADDITIONAL_METADATA>\n<USER_SETTINGS_CHANGE>\nThe user changed setting ` + "`Model Selection`" + ` from None to Gemini 4 Carbon (Medium). CANARY_SETTINGS_SECRET\n</USER_SETTINGS_CHANGE>"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-01T00:00:01Z","model":"gemini-4-carbon-medium","thinking":"CANARY_THINKING_SECRET_1 private chain of thought","input_tokens":500,"output_tokens":120,"cache_read_tokens":0,"content":"Fixed the parser bug.","tool_calls":[{"name":"run_command","args":{"CommandLine":"go test ./..."}}]}`,
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-01T00:00:02Z","content":"Created At: 2026-12-01T00:00:01Z\nCompleted At: 2026-12-01T00:00:02Z\nok"}`,
		`{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"ERROR","created_at":"2026-12-01T00:00:03Z","thinking":"CANARY_THINKING_SECRET_2 error thought","error":"network timeout"}`,
	}, "\n") + "\n"

	tr, err := parseTranscript(strings.NewReader(raw), false)
	if err != nil {
		t.Fatalf("parseTranscript: %v", err)
	}
	var s session.Session
	tr.apply(&s)

	if tr.SettingsModel != "gemini-4-carbon" {
		t.Fatalf("SettingsModel = %q, want gemini-4-carbon", tr.SettingsModel)
	}
	if tr.Title != "Fix bug in parser" || tr.FirstRequest != "Fix bug in parser" {
		t.Fatalf("Title=%q FirstRequest=%q", tr.Title, tr.FirstRequest)
	}
	if tr.Usage[0].Output != 120 {
		t.Fatalf("Output tokens = %d, want 120 without double counting thinking", tr.Usage[0].Output)
	}

	trAssertNoCanary(t, tr, &s,
		"CANARY_META_SECRET",
		"CANARY_SETTINGS_SECRET",
		"CANARY_THINKING_SECRET_1",
		"CANARY_THINKING_SECRET_2",
		"<USER_REQUEST>",
		"</USER_REQUEST>",
		"<ADDITIONAL_METADATA>",
		"</ADDITIONAL_METADATA>",
		"<USER_SETTINGS_CHANGE>",
		"</USER_SETTINGS_CHANGE>",
	)
}

func TestTranscriptApplyDetailsOnlyAndFallback(t *testing.T) {
	var nilTr *transcript
	var zero session.Session
	nilTr.apply(&zero)

	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	t1 := t0.Add(15 * time.Second)
	literal := &transcript{
		FirstRequest: "Inspect repository\nMore details",
		LastReply:    "Repository inspected.",
		UserTurns:    1,
		Errors:       0,
		SubagentCalls: []subagentCall{
			{TypeName: "research", Prompt: "Check docs", At: t0},
		},
		StartedAt: t0,
		LastAt:    t1,
	}

	var s session.Session
	literal.apply(&s)
	if s.Name == nil || *s.Name != "Inspect repository" {
		t.Fatalf("Name = %v, want Inspect repository", s.Name)
	}
	if len(s.Digest) != 3 {
		t.Fatalf("Digest len = %d, want 3 (first_prompt, subagent, recap): %+v", len(s.Digest), s.Digest)
	}
	if s.DurationMs == nil || *s.DurationMs != 15000 {
		t.Fatalf("DurationMs = %v, want 15000", s.DurationMs)
	}
}

func TestTranscriptLeadingBOMAndParseTimeBounds(t *testing.T) {
	hugeResult := strings.Repeat("r", session.CommandOutputLimit+4096)
	raw := "\xef\xbb\xbf" + strings.Join([]string{
		`{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-12-01T00:00:01Z","content":"<USER_REQUEST>\nBOM prompt\n</USER_REQUEST>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-01T00:00:02Z","tool_calls":[{"name":"run_command","args":{"CommandLine":"echo ok","toolSummary":"Echo","WaitMsBeforeAsync":5000,"extraBlob":"discarded"}},{"name":"search_web","args":{"query":"golang"}}]}`,
		`{"step_index":2,"type":"GENERIC","status":"DONE","created_at":"2026-12-01T00:00:03Z","content":"` + hugeResult + `"}`,
		`{"step_index":3,"type":"GENERIC","status":"DONE","created_at":"2026-12-01T00:00:04Z","content":"web result"}`,
	}, "\n") + "\n"

	tr, err := parseTranscript(strings.NewReader(raw), false)
	if err != nil {
		t.Fatalf("parseTranscript: %v", err)
	}
	if tr.MalformedLines != 0 || tr.Title != "BOM prompt" || tr.UserTurns != 1 {
		t.Fatalf("BOM parse = Steps=%d UserTurns=%d Title=%q MalformedLines=%d", tr.Steps, tr.UserTurns, tr.Title, tr.MalformedLines)
	}
	if len(tr.Tools) != 2 {
		t.Fatalf("len(Tools) = %d, want 2", len(tr.Tools))
	}
	if _, hasExtra := tr.Tools[0].Args["extraBlob"]; hasExtra {
		t.Fatalf("expected extraBlob arg key to be stripped: %+v", tr.Tools[0].Args)
	}
	if _, hasWait := tr.Tools[0].Args["WaitMsBeforeAsync"]; hasWait {
		t.Fatalf("expected WaitMsBeforeAsync arg key to be stripped: %+v", tr.Tools[0].Args)
	}
	if tr.Tools[0].Args["CommandLine"] != "echo ok" || tr.Tools[0].Args["toolSummary"] != "Echo" {
		t.Fatalf("unexpected kept run_command args: %+v", tr.Tools[0].Args)
	}
	if tr.Tools[1].Args != nil {
		t.Fatalf("expected search_web args to be nil, got %+v", tr.Tools[1].Args)
	}
	if len(tr.Tools[0].Result) >= len(hugeResult) || tr.Tools[0].Result != session.TruncateOutput(hugeResult) {
		t.Fatalf("expected Result truncated at parse time, got len=%d", len(tr.Tools[0].Result))
	}
}
