package agy

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHealthFoundScenarios(t *testing.T) {
	cases := []struct {
		scenario     string
		wantEntries  int
		wantSessions int
	}{
		{"v153-simple", 1, 1},
		{"v1520-subagent", 2, 1},
		{"synthetic-battle", 2, 1},
		{"synthetic-placeholder-complete", 1, 1},
	}

	for _, tc := range cases {
		t.Run(tc.scenario, func(t *testing.T) {
			home := copyScenario(t, tc.scenario)
			idxSetHome(t, home)
			root := storeDir(home)
			before := idxSnapshotStore(t, root)

			got := Health(t.Context())
			if got.Err != nil {
				t.Fatalf("Health() Err = %v, want nil", got.Err)
			}
			if got.Agent != "agy" {
				t.Errorf("Agent = %q, want %q", got.Agent, "agy")
			}
			if got.Root != root {
				t.Errorf("Root = %q, want %q", got.Root, root)
			}
			if got.Missing {
				t.Error("Missing = true, want false")
			}
			if got.Entries != tc.wantEntries || got.Sessions != tc.wantSessions {
				t.Errorf("Entries=%d Sessions=%d, want %d and %d", got.Entries, got.Sessions, tc.wantEntries, tc.wantSessions)
			}
			if got.SkippedTotal != 0 {
				t.Errorf("SkippedTotal = %d, want 0", got.SkippedTotal)
			}
			idxAssertStoreUnchanged(t, root, before)
		})
	}
}

func TestHealthMissingRootAndEmptyDir(t *testing.T) {
	home := t.TempDir()
	idxSetHome(t, home)

	got := Health(t.Context())
	if got.Err != nil {
		t.Fatalf("missing root Err = %v, want nil", got.Err)
	}
	if !got.Missing {
		t.Fatal("missing root Missing = false, want true")
	}
	if got.Agent != "agy" || got.Entries != 0 || got.Sessions != 0 {
		t.Fatalf("unexpected missing health: %+v", got)
	}

	emptyStore := filepath.Join(t.TempDir(), "empty-agy")
	if err := os.MkdirAll(emptyStore, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGY_HOME", emptyStore)
	got = Health(t.Context())
	if got.Err != nil || got.Missing || got.Entries != 0 || got.Sessions != 0 {
		t.Fatalf("unexpected empty store health: %+v", got)
	}
}

func TestHealthUnsupportedSchema(t *testing.T) {
	root := filepath.Join(t.TempDir(), "unsupported-store")
	idxCreateIndexDB(t, root, `CREATE TABLE conversation_summaries (conversation_id TEXT PRIMARY KEY)`)
	t.Setenv("AGY_HOME", root)

	got := Health(t.Context())
	if got.Missing {
		t.Fatal("Missing = true on unsupported schema, want false")
	}
	if !errors.Is(got.Err, errUnsupportedStore) {
		t.Fatalf("Err = %v, want errUnsupportedStore", got.Err)
	}
	if !strings.Contains(got.Err.Error(), "unsupported agy store; update agy or coSlash") {
		t.Fatalf("Err text = %q, want substring %q", got.Err.Error(), "unsupported agy store; update agy or coSlash")
	}
}

func TestHealthSkipsMissingTranscript(t *testing.T) {
	home := copyScenario(t, "v1520-subagent")
	root := storeDir(home)
	t.Setenv("AGY_HOME", root)

	childTranscript := transcriptPath(root, "99ca62ba-35cf-42e2-b6e4-c03b494061e9")
	if err := os.Remove(childTranscript); err != nil {
		t.Fatal(err)
	}

	got := Health(t.Context())
	if got.Err != nil {
		t.Fatalf("Health() Err = %v, want nil", got.Err)
	}
	if got.Entries != 1 || got.Sessions != 1 {
		t.Errorf("Entries=%d Sessions=%d, want 1 and 1", got.Entries, got.Sessions)
	}
	if got.SkippedTotal != 1 || len(got.Skipped) != 1 {
		t.Fatalf("SkippedTotal=%d len(Skipped)=%d, want 1", got.SkippedTotal, len(got.Skipped))
	}
}

func TestHealthDesktopOnlyAndCombinedStores(t *testing.T) {
	home := copyScenario(t, "v153-simple")
	cliDir := filepath.Join(home, ".gemini", "antigravity-cli")
	desktopDir := filepath.Join(home, ".gemini", "antigravity")
	if err := os.Rename(cliDir, desktopDir); err != nil {
		t.Fatal(err)
	}
	idxSetHome(t, home)

	got := Health(t.Context())
	if got.Err != nil {
		t.Fatalf("Health(desktop-only) Err = %v, want nil", got.Err)
	}
	if got.Missing {
		t.Fatal("Health(desktop-only) Missing = true, want false")
	}
	if got.Root != desktopDir {
		t.Errorf("Health(desktop-only) Root = %q, want %q", got.Root, desktopDir)
	}
	if got.Entries != 1 || got.Sessions != 1 {
		t.Errorf("Health(desktop-only) Entries=%d Sessions=%d, want 1 and 1", got.Entries, got.Sessions)
	}

	cliSrc := copyScenario(t, "v1520-subagent")
	if err := os.Rename(filepath.Join(cliSrc, ".gemini", "antigravity-cli"), cliDir); err != nil {
		t.Fatal(err)
	}
	combined := Health(t.Context())
	if combined.Err != nil || combined.Missing {
		t.Fatalf("Health(combined) = %+v", combined)
	}
	if combined.Entries != 3 || combined.Sessions != 2 {
		t.Errorf("Health(combined) Entries=%d Sessions=%d, want 3 and 2", combined.Entries, combined.Sessions)
	}
}

func TestHealthCountsOverlappingSessionOnce(t *testing.T) {
	home := copyScenario(t, "v153-simple")
	desktopSrc := copyScenario(t, "v153-simple")
	desktopDir := filepath.Join(home, ".gemini", "antigravity")
	if err := os.Rename(filepath.Join(desktopSrc, ".gemini", "antigravity-cli"), desktopDir); err != nil {
		t.Fatal(err)
	}
	idxSetHome(t, home)

	got := Health(t.Context())
	if got.Err != nil || got.Missing {
		t.Fatalf("Health() = %+v", got)
	}
	if got.Entries != 2 || got.Sessions != 1 {
		t.Fatalf("Health() Entries=%d Sessions=%d, want 2 entries and 1 session", got.Entries, got.Sessions)
	}
}
