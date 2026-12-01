package collector

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/centauri-ai/coslash/collector/internal/session"
	"github.com/centauri-ai/coslash/collector/internal/vendors"
	"github.com/centauri-ai/coslash/collector/internal/vendors/agy"
)

func setIsolatedCollectorEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GROK_HOME", filepath.Join(home, ".grok"))
	t.Setenv("AGY_HOME", "")
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(home, ".pi", "agent"))
	return home
}

func TestAgyStubVendorRegistrationIsErrorFree(t *testing.T) {
	home := setIsolatedCollectorEnv(t)
	ctx := context.Background()

	sources := Sources(ctx)
	var agySource *SourceHealth
	for i := range sources {
		if sources[i].Agent == vendors.AgentAgy {
			agySource = &sources[i]
			break
		}
	}
	if agySource == nil {
		t.Fatalf("agy missing from Sources: %+v", sources)
	}
	wantRoot := filepath.Join(home, ".gemini", "antigravity-cli")
	if !agySource.Missing || agySource.Root != wantRoot {
		t.Fatalf("missing agy source = %+v, want root %q missing=true", *agySource, wantRoot)
	}

	targetDir := filepath.Join(t.TempDir(), "real-agy-store")
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(t.TempDir(), "agy-link")
	if err := os.Symlink(targetDir, linkPath); err == nil {
		t.Setenv("AGY_HOME", linkPath)
		health := agy.Health(ctx)
		if health.Missing || health.Err != nil || health.Root != linkPath {
			t.Fatalf("symlinked AGY_HOME health = %+v", health)
		}
	}
	t.Setenv("AGY_HOME", "")
	if err := os.MkdirAll(wantRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if health := agy.Health(ctx); health.Missing || health.Err != nil {
		t.Fatalf("existing agy root health = %+v", health)
	}

	sessions, err := List(ctx, 0)
	if err != nil || len(sessions) != 0 {
		t.Fatalf("List = %v, err = %v", sessions, err)
	}
	for _, agent := range []string{"", vendors.AgentAgy} {
		facts, err := GetSessionFacts(ctx, agent, "missing-agy-id")
		if err != nil || facts != nil {
			t.Fatalf("GetSessionFacts(%q) = %v, err = %v", agent, facts, err)
		}
		preview, err := GetSessionForPreview(ctx, agent, "missing-agy-id")
		if err != nil || preview != nil {
			t.Fatalf("GetSessionForPreview(%q) = %v, err = %v", agent, preview, err)
		}
	}
	detail, err := GetSessionDetail(ctx, vendors.AgentAgy, "missing-agy-id")
	if err != nil || detail != nil {
		t.Fatalf("GetSessionDetail = %v, err = %v", detail, err)
	}
	changes, err := GetSessionChanges(ctx, vendors.AgentAgy, "missing-agy-id")
	if err != nil || changes != nil {
		t.Fatalf("GetSessionChanges = %v, err = %v", changes, err)
	}
	family, metadata, err := LoadVendorFamily(ctx, vendors.AgentAgy, "missing-agy-id")
	if err != nil || len(family) != 0 || metadata == nil {
		t.Fatalf("LoadVendorFamily = %v, metadata=%v, err=%v", family, metadata, err)
	}
}

func fakeAgyFamily(workDir string) ([]*vendors.ParsedSession, *vendors.SessionMetadata) {
	started := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC).UnixMilli()
	ended := started + 45_000
	prompt := "Implement collector wiring"
	parent := &vendors.ParsedSession{
		Session: &session.Session{
			ID:               "11111111-2222-4333-8444-555555555555",
			Agent:            vendors.AgentAgy,
			WorkingDirectory: workDir,
			StartedAt:        started,
			LastActivityTime: ended,
			TokensKnown:      true,
			Tokens: map[string]session.ModelTokens{
				"claude-sonnet-4-5": {InputTokens: 1200, OutputTokens: 400},
			},
			SessionDetails: session.SessionDetails{
				FirstPrompt: &prompt,
				Turns:       2,
				ToolUses:    3,
				Digest: []session.DigestEntry{
					{Category: session.DigestFirstPrompt, Description: prompt, Turn: 1, Time: started},
					{Category: session.DigestSubagent, Description: "Codebase Researcher", SpawnKey: "call-1", Turn: 1, Time: started + 5_000},
				},
			},
		},
		Spawns: map[string]vendors.SpawnState{
			"call-1": {Task: "Inspect collector wiring", Completed: true},
		},
	}
	childPrompt := "Inspect collector wiring"
	child := &vendors.ParsedSession{
		ParentID: parent.Session.ID,
		SpawnKey: "call-1",
		Name:     "Codebase Researcher",
		InTurn:   true,
		Session: &session.Session{
			ID:               "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee",
			Agent:            vendors.AgentAgy,
			WorkingDirectory: workDir,
			StartedAt:        started + 5_000,
			LastActivityTime: ended + 5_000,
			TokensKnown:      true,
			Tokens: map[string]session.ModelTokens{
				"claude-sonnet-4-5": {InputTokens: 500, OutputTokens: 150},
			},
			SessionDetails: session.SessionDetails{
				FirstPrompt: &childPrompt,
				Turns:       1,
				ToolUses:    2,
			},
		},
	}
	meta := vendors.EmptySessionMetadata()
	meta.LivenessChecked = true
	meta.Sessions[parent.Session.ID] = &vendors.SessionEnrichment{Name: "Wired agy session"}
	meta.Sessions[child.Session.ID] = &vendors.SessionEnrichment{Live: "working"}
	return []*vendors.ParsedSession{parent, child}, meta
}

func TestFakeAgyVendorFlowsThroughCollectorPaths(t *testing.T) {
	home := setIsolatedCollectorEnv(t)
	workDir := filepath.Join(home, "repo")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const rootID = "11111111-2222-4333-8444-555555555555"
	const childID = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"

	restore := SetVendorSourceForTest(vendors.AgentAgy, VendorSourceHooks{
		Collect: func(context.Context, int64) ([]*vendors.ParsedSession, *vendors.SessionMetadata, error) {
			family, meta := fakeAgyFamily(workDir)
			return family, meta, nil
		},
		LoadFacts: func(_ context.Context, id string) (*vendors.ParsedSession, error) {
			family, _ := fakeAgyFamily(workDir)
			if id == rootID {
				return family[0], nil
			}
			return nil, nil
		},
		LoadFamily: func(_ context.Context, id string) ([]*vendors.ParsedSession, *vendors.SessionMetadata, error) {
			if id == rootID || id == childID {
				family, meta := fakeAgyFamily(workDir)
				return family, meta, nil
			}
			return nil, vendors.EmptySessionMetadata(), nil
		},
	})
	defer restore()

	ctx := context.Background()
	listed, err := List(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].Agent != vendors.AgentAgy || listed[0].ID != rootID {
		t.Fatalf("List = %+v", listed)
	}
	got := listed[0]
	if got.Cost == nil || *got.Cost <= 0 {
		t.Fatalf("expected default AttachCost pricing on agy session, got Cost=%v UnpricedModels=%v", got.Cost, got.UnpricedModels)
	}
	if len(got.Subagents) != 1 || got.Subagents[0].ID != childID || got.Subagents[0].Status != session.SubagentRunning {
		t.Fatalf("expected live in-turn agy subagent to remain running after parent invoke_subagent completed, got %+v", got.Subagents)
	}

	facts, err := GetSessionFacts(ctx, "", rootID)
	if err != nil || facts == nil || facts.ID != rootID {
		t.Fatalf("GetSessionFacts = %+v, err = %v", facts, err)
	}
	preview, err := GetSessionForPreview(ctx, "", childID)
	if err != nil || preview == nil || preview.ID != rootID {
		t.Fatalf("GetSessionForPreview(child) = %+v, err = %v", preview, err)
	}
	detail, err := GetSessionDetail(ctx, vendors.AgentAgy, rootID)
	if err != nil || detail == nil || detail.ID != rootID || len(detail.Subagents) != 1 {
		t.Fatalf("GetSessionDetail = %+v, err = %v", detail, err)
	}
	changes, err := GetSessionChanges(ctx, vendors.AgentAgy, rootID)
	if err != nil || changes == nil || changes.ID != rootID {
		t.Fatalf("GetSessionChanges = %+v, err = %v", changes, err)
	}

	family, meta := fakeAgyFamily(workDir)
	localPortable, err := ComposePortable(ctx, vendors.LocalReadSource, map[string]vendors.RemoteCollection{
		vendors.AgentAgy: {Sessions: family, Metadata: meta},
	})
	if err != nil || len(localPortable) != 2 {
		t.Fatalf("ComposePortable(local) = %+v, err = %v", localPortable, err)
	}
	familyRemote, metaRemote := fakeAgyFamily(workDir)
	remotePortable, err := ComposePortable(ctx, nil, map[string]vendors.RemoteCollection{
		vendors.AgentAgy: {Sessions: familyRemote, Metadata: metaRemote},
	})
	if err != nil || len(remotePortable) != 0 {
		t.Fatalf("ComposePortable(remote) = %+v, err = %v", remotePortable, err)
	}
}

func TestAgySubagentStatusTransitions(t *testing.T) {
	parent := &vendors.ParsedSession{
		Session: &session.Session{Agent: vendors.AgentAgy, ID: "parent"},
		Spawns:  map[string]vendors.SpawnState{"call-1": {Completed: true}},
	}
	checked := vendors.EmptySessionMetadata()
	checked.LivenessChecked = true

	t.Run("stopped is aborted", func(t *testing.T) {
		child := &vendors.ParsedSession{Session: &session.Session{Agent: vendors.AgentAgy, ID: "c"}, SpawnKey: "call-1", Stopped: true, InTurn: true}
		if got := subagentStatus(child, parent, checked, true); got != session.SubagentAborted {
			t.Fatalf("got %q, want %q", got, session.SubagentAborted)
		}
	})
	t.Run("settled turn is returned", func(t *testing.T) {
		child := &vendors.ParsedSession{Session: &session.Session{Agent: vendors.AgentAgy, ID: "c"}, SpawnKey: "call-1", InTurn: false}
		if got := subagentStatus(child, parent, checked, true); got != session.SubagentReturned {
			t.Fatalf("got %q, want %q", got, session.SubagentReturned)
		}
	})
	t.Run("in-turn without live lock when liveness checked is aborted", func(t *testing.T) {
		child := &vendors.ParsedSession{Session: &session.Session{Agent: vendors.AgentAgy, ID: "c"}, SpawnKey: "call-1", InTurn: true}
		if got := subagentStatus(child, parent, checked, true); got != session.SubagentAborted {
			t.Fatalf("got %q, want %q", got, session.SubagentAborted)
		}
	})
	t.Run("in-turn with live lock is running despite completed spawn call", func(t *testing.T) {
		live := vendors.EmptySessionMetadata()
		live.LivenessChecked = true
		live.Sessions["c"] = &vendors.SessionEnrichment{Live: "working"}
		child := &vendors.ParsedSession{Session: &session.Session{Agent: vendors.AgentAgy, ID: "c"}, SpawnKey: "call-1", InTurn: true}
		if got := subagentStatus(child, parent, live, true); got != session.SubagentRunning {
			t.Fatalf("got %q, want %q", got, session.SubagentRunning)
		}
	})
}
