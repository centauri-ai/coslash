package agy_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io/fs"
	"log"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	fullsessionv1 "github.com/centauri-ai/coslash/collector/fullsession/v1"
	"github.com/centauri-ai/coslash/collector/internal/fullsessionrecord"
	"github.com/centauri-ai/coslash/collector/internal/session"
	"github.com/centauri-ai/coslash/collector/internal/vendors"
	"github.com/centauri-ai/coslash/collector/internal/vendors/agy"
	_ "modernc.org/sqlite"
)

type asmExpectedTokens struct {
	Input     int `json:"input"`
	Output    int `json:"output"`
	CacheRead int `json:"cacheRead"`
}

type asmExpectedConv struct {
	ID            string            `json:"id"`
	ParentID      string            `json:"parentId"`
	AgentName     string            `json:"agentName"`
	BattleID      string            `json:"battleId"`
	WinnerID      string            `json:"winnerId"`
	WorkspaceURIs []string          `json:"workspaceURIs"`
	Placeholder   bool              `json:"placeholder"`
	HasTranscript bool              `json:"hasTranscript"`
	Title         string            `json:"title"`
	UserTurns     int               `json:"userTurns"`
	ToolCalls     int               `json:"toolCalls"`
	Errors        int               `json:"errors"`
	Tokens        asmExpectedTokens `json:"tokens"`
	ModelsByCall  []string          `json:"modelsByCall"`
	FileEdits     []string          `json:"fileEdits"`
}

type asmExpectedFile struct {
	Scenario      string            `json:"scenario"`
	Conversations []asmExpectedConv `json:"conversations"`
}

func asmCopyScenario(t *testing.T, name string) string {
	t.Helper()
	src := filepath.Join("testdata", name, "home")
	dstRoot := t.TempDir()
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		dst := filepath.Join(dstRoot, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o700)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, data, 0o600)
	})
	if err != nil {
		t.Fatalf("copy scenario %s: %v", name, err)
	}
	t.Setenv("HOME", dstRoot)
	t.Setenv("USERPROFILE", dstRoot)
	t.Setenv("AGY_HOME", "")
	return dstRoot
}

func asmLoadExpected(t *testing.T, name string) asmExpectedFile {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name, "expected.json"))
	if err != nil {
		t.Fatalf("read expected %s: %v", name, err)
	}
	var exp asmExpectedFile
	if err := json.Unmarshal(data, &exp); err != nil {
		t.Fatalf("unmarshal expected %s: %v", name, err)
	}
	return exp
}

func asmScenarios(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir("testdata")
	if err != nil {
		t.Fatalf("readdir testdata: %v", err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && e.Name() != "golden" {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	return names
}

func TestAsmScenarioGoldens(t *testing.T) {
	names := asmScenarios(t)
	if len(names) < 15 {
		t.Fatalf("found %d scenarios, want >= 15", len(names))
	}

	updateGoldens := os.Getenv("UPDATE_AGY_GOLDENS") == "1"
	goldenDir := filepath.Join("testdata", "golden")
	if updateGoldens {
		if err := os.MkdirAll(goldenDir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	for _, scenario := range names {
		t.Run(scenario, func(t *testing.T) {
			home := asmCopyScenario(t, scenario)
			exp := asmLoadExpected(t, scenario)
			ctx := context.Background()

			storeRoot := filepath.Join(home, ".gemini", "antigravity-cli")
			families, err := agy.Families(ctx, storeRoot)
			if err != nil {
				t.Fatalf("Families: %v", err)
			}
			if len(families) != 1 {
				t.Fatalf("len(families) = %d, want 1", len(families))
			}

			parsed, metadata, err := agy.Collect(ctx, 0)
			if err != nil {
				t.Fatalf("Collect: %v", err)
			}
			if !metadata.LivenessChecked {
				t.Fatalf("metadata.LivenessChecked = false, want true")
			}
			if len(parsed) != len(exp.Conversations) {
				t.Fatalf("len(parsed) = %d, want %d", len(parsed), len(exp.Conversations))
			}

			byID := make(map[string]*vendors.ParsedSession, len(parsed))
			for _, p := range parsed {
				byID[p.Session.ID] = p
			}

			for _, ec := range exp.Conversations {
				got, ok := byID[ec.ID]
				if !ok {
					t.Fatalf("missing conversation %s", ec.ID)
				}
				s := got.Session
				if s.Turns != ec.UserTurns {
					t.Fatalf("%s: Turns = %d, want %d", ec.ID, s.Turns, ec.UserTurns)
				}
				if s.ToolUses != ec.ToolCalls {
					t.Fatalf("%s: ToolUses = %d, want %d", ec.ID, s.ToolUses, ec.ToolCalls)
				}
				if s.Errors != ec.Errors {
					t.Fatalf("%s: Errors = %d, want %d", ec.ID, s.Errors, ec.Errors)
				}
				if s.EditedFileCount != len(ec.FileEdits) {
					t.Fatalf("%s: EditedFileCount = %d, want %d", ec.ID, s.EditedFileCount, len(ec.FileEdits))
				}

				var sumIn, sumOut, sumCache int
				for _, mt := range s.Tokens {
					sumIn += mt.InputTokens
					sumOut += mt.OutputTokens
					sumCache += mt.CacheReadInputTokens
				}
				if sumIn != ec.Tokens.Input || sumOut != ec.Tokens.Output || sumCache != ec.Tokens.CacheRead {
					t.Fatalf("%s: tokens = (%d,%d,%d), want (%d,%d,%d)",
						ec.ID, sumIn, sumOut, sumCache, ec.Tokens.Input, ec.Tokens.Output, ec.Tokens.CacheRead)
				}

				if len(ec.ModelsByCall) > 0 {
					wantModel := ec.ModelsByCall[len(ec.ModelsByCall)-1]
					if s.Model == nil || *s.Model != wantModel {
						t.Fatalf("%s: Model = %v, want %q", ec.ID, s.Model, wantModel)
					}
					if strings.HasPrefix(wantModel, "gemini-4-") {
						if s.Cost == nil || *s.Cost <= 0 {
							t.Fatalf("%s: expected positive Gemini 4 cost for %q, got %v", ec.ID, wantModel, s.Cost)
						}
						if len(s.UnpricedModels) != 0 {
							t.Fatalf("%s: expected 0 unpriced models for %q, got %v", ec.ID, wantModel, s.UnpricedModels)
						}
					}
				}
			}

			records, err := fullsessionrecord.FromParsedFamily(ctx, "agy-golden", vendors.AgentAgy, vendors.LocalReadSource, parsed, metadata)
			if err != nil {
				t.Fatalf("FromParsedFamily: %v", err)
			}
			if len(records) != len(exp.Conversations) {
				t.Fatalf("len(records) = %d, want %d", len(records), len(exp.Conversations))
			}

			for i, record := range records {
				if err := fullsessionv1.Validate(record); err != nil {
					t.Fatalf("Validate record[%d]: %v", i, err)
				}
			}

			canonical, err := fullsessionv1.Marshal(records[0])
			if err != nil {
				t.Fatalf("Marshal root record: %v", err)
			}

			goldenPath := filepath.Join(goldenDir, scenario+".record.json")
			if updateGoldens {
				if err := os.WriteFile(goldenPath, append(canonical, '\n'), 0o644); err != nil {
					t.Fatalf("write golden %s: %v", goldenPath, err)
				}
			}

			rawGolden, err := os.ReadFile(goldenPath)
			if err != nil {
				t.Fatalf("read golden %s: %v", goldenPath, err)
			}
			want, err := fullsessionv1.Decode(bytes.TrimRight(rawGolden, "\r\n"))
			if err != nil {
				t.Fatalf("Decode golden %s: %v", goldenPath, err)
			}
			// The transcript fixes the model and usage. The embedded catalog supplies prices and context limits.
			want.Session.CostMicroUSD = priceGoldenUsage(want.Session.Usage)
			for i := range want.Session.Subagents {
				child := &want.Session.Subagents[i]
				child.CostMicroUSD = priceGoldenUsage(child.Usage)
			}
			if want.Session.Model != nil {
				want.Session.ContextWindow = session.ContextWindowFor(*want.Session.Model)
			}
			want, err = fullsessionv1.Freeze(want)
			if err != nil {
				t.Fatal(err)
			}
			wantBytes, err := fullsessionv1.Marshal(want)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(wantBytes, canonical) {
				t.Fatalf("golden mismatch for %s:\ngot:  %s\nwant: %s", scenario, canonical, wantBytes)
			}
		})
	}
}

func priceGoldenUsage(usage []fullsessionv1.ModelUsage) *int64 {
	if len(usage) == 0 {
		return nil
	}
	var total float64
	for i, row := range usage {
		cost := session.EstimatedCost(map[string]session.ModelTokens{
			row.Model: {InputTokens: row.InputTokens, OutputTokens: row.OutputTokens, CacheReadInputTokens: row.CacheReadInputTokens},
		})
		usage[i].CostMicroUSD = new(int64(math.Round(cost * 1e6)))
		total += cost
	}
	return new(int64(math.Round(total * 1e6)))
}

func TestAsmUnknownModelUploadable(t *testing.T) {
	home := asmCopyScenario(t, "v153-simple")
	ctx := context.Background()

	const id = "c6dbb731-3fb5-4aa4-8c46-9a5712ee1d9b"
	tPath := filepath.Join(home, ".gemini", "antigravity-cli", "brain", id, ".system_generated", "logs", "transcript_full.jsonl")
	unknownTranscript := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-30T19:45:00Z","content":"<USER_REQUEST>\nHello without model\n</USER_REQUEST>"}` + "\n" +
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-30T19:45:01Z","model":"","input_tokens":500,"cache_read_tokens":100,"output_tokens":25,"content":"Hi"}` + "\n"
	if err := os.WriteFile(tPath, []byte(unknownTranscript), 0o600); err != nil {
		t.Fatal(err)
	}

	parsed, metadata, err := agy.Collect(ctx, 0)
	if err != nil || len(parsed) != 1 {
		t.Fatalf("Collect = %+v, err=%v", parsed, err)
	}
	s := parsed[0].Session
	if s.Model == nil || *s.Model != "agy-unknown" {
		t.Fatalf("Model = %v, want agy-unknown", s.Model)
	}
	if !s.TokensKnown {
		t.Fatalf("TokensKnown = false, want true")
	}
	if !slices.Contains(s.UnpricedModels, "agy-unknown") {
		t.Fatalf("UnpricedModels = %v, want to contain agy-unknown", s.UnpricedModels)
	}
	if s.TokensUnavailable || s.CostUnavailable || s.DetailsIncomplete || s.UnattributedTokens != nil {
		t.Fatalf("forbidden availability flags set: %+v", s)
	}

	records, err := fullsessionrecord.FromParsedFamily(ctx, "agy-test", vendors.AgentAgy, vendors.LocalReadSource, parsed, metadata)
	if err != nil || len(records) != 1 {
		t.Fatalf("FromParsedFamily(agy-unknown) = %+v, err=%v", records, err)
	}
	frozen, err := fullsessionv1.Freeze(records[0])
	if err != nil {
		t.Fatalf("Freeze(agy-unknown): %v", err)
	}
	if err := fullsessionv1.Validate(frozen); err != nil {
		t.Fatalf("Validate(agy-unknown): %v", err)
	}
}

func TestAsmMultipleSubagentsSameTypeAndFallback(t *testing.T) {
	home := asmCopyScenario(t, "v1520-subagent")
	ctx := context.Background()
	storeRoot := filepath.Join(home, ".gemini", "antigravity-cli")
	dbPath := filepath.Join(storeRoot, "conversation_summaries.db")

	const rootID = "0c9c3c7b-9c36-442c-8fd5-c6c3d45cad2b"
	const extraChildID = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`INSERT INTO conversation_summaries (
		conversation_id, title, preview, step_count, last_modified_time, workspace_uris,
		status, source, project_id, agent_name, parent_conversation_id, nesting_depth,
		battle_id, winning_conversation_id, not_fully_idle, killed,
		last_user_input_time, last_user_input_step_index, app_data_dir, raw_summary, group_id
	) VALUES (?, '', 'done', 2, '2026-11-30 19:47:20+00:00', '["file:///home/dev/repo"]',
		'CASCADE_RUN_STATUS_IDLE', '', 'default-cli-project', 'research', ?, 1,
		'', '', 0, 0, '2026-11-30 19:47:20+00:00', -1, 'antigravity-cli', NULL, '')`,
		extraChildID, rootID)
	if err != nil {
		t.Fatal(err)
	}

	childTPath := filepath.Join(storeRoot, "brain", extraChildID, ".system_generated", "logs", "transcript_full.jsonl")
	if err := os.MkdirAll(filepath.Dir(childTPath), 0o700); err != nil {
		t.Fatal(err)
	}
	childBody := `{"step_index":0,"source":"SYSTEM","type":"SYSTEM_MESSAGE","status":"DONE","created_at":"2026-11-30T19:47:15Z","content":"Extra subagent task"}` + "\n" +
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-30T19:47:20Z","model":"gemini-4-carbon-medium","input_tokens":100,"cache_read_tokens":0,"output_tokens":20,"content":"Extra subagent reply"}` + "\n"
	if err := os.WriteFile(childTPath, []byte(childBody), 0o600); err != nil {
		t.Fatal(err)
	}

	parsed, _, err := agy.GetSessionFamily(ctx, rootID)
	if err != nil || len(parsed) != 3 {
		t.Fatalf("GetSessionFamily len=%d, err=%v", len(parsed), err)
	}
	if parsed[2].Session.ID != extraChildID {
		t.Fatalf("parsed[2].ID = %s, want %s", parsed[2].Session.ID, extraChildID)
	}
	if parsed[2].Session.Name == nil || *parsed[2].Session.Name != "research subagent" {
		t.Fatalf("fallback child Name = %v, want 'research subagent'", parsed[2].Session.Name)
	}
}

func TestAsmBattleSiblingEmitsNoSpawnRowWarning(t *testing.T) {
	home := asmCopyScenario(t, "synthetic-battle")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("AGY_HOME", "")
	ctx := context.Background()

	var logBuf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(prevOut)

	parsed, metadata, err := agy.Collect(ctx, 0)
	if err != nil || len(parsed) != 2 {
		t.Fatalf("Collect: %+v, err=%v", parsed, err)
	}
	records, err := fullsessionrecord.FromParsedFamily(ctx, "agy-test", vendors.AgentAgy, vendors.LocalReadSource, parsed, metadata)
	if err != nil || len(records) != 2 {
		t.Fatalf("FromParsedFamily: %+v, err=%v", records, err)
	}
	if strings.Contains(logBuf.String(), "has no spawn row") {
		t.Fatalf("unexpected spawn row warning for battle sibling: %q", logBuf.String())
	}
}
