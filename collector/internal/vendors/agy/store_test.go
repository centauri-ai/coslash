package agy

import (
	"os"
	"path/filepath"
	"testing"
)

func idxSetHome(t *testing.T, home string) {
	t.Helper()
	t.Setenv("AGY_HOME", "")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
}

func TestRootDefaultFromHome(t *testing.T) {
	home := t.TempDir()
	idxSetHome(t, home)

	got, err := Root()
	if err != nil {
		t.Fatalf("Root() error: %v", err)
	}
	want := filepath.Join(home, ".gemini", "antigravity-cli")
	if got != want {
		t.Fatalf("Root() = %q, want %q", got, want)
	}
}

func TestRootAGYHomeOverride(t *testing.T) {
	home := t.TempDir()
	idxSetHome(t, home)
	override := filepath.Join(t.TempDir(), "custom-agy")
	t.Setenv("AGY_HOME", override+string(os.PathSeparator))

	got, err := Root()
	if err != nil {
		t.Fatalf("Root() error: %v", err)
	}
	if got != override {
		t.Fatalf("Root() = %q, want %q", got, override)
	}
}

func TestRootFollowsSymlinkStore(t *testing.T) {
	copiedHome := copyScenario(t, "v1520-symlink-source")
	exp := loadExpected(t, "v1520-symlink-source")
	linkParent := t.TempDir()
	linkRoot := filepath.Join(linkParent, "agy-link")
	if err := os.Symlink(storeDir(copiedHome), linkRoot); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	t.Setenv("AGY_HOME", linkRoot)

	got, err := Root()
	if err != nil {
		t.Fatalf("Root() error: %v", err)
	}
	if got != linkRoot {
		t.Fatalf("Root() = %q, want %q", got, linkRoot)
	}
	tp := transcriptPath(got, exp.Conversations[0].ID)
	if info, err := os.Stat(tp); err != nil || info.Size() == 0 {
		t.Fatalf("Stat(%q) through symlink: info=%v err=%v", tp, info, err)
	}
}

func TestStorePathsAndSafeID(t *testing.T) {
	root := filepath.Join(t.TempDir(), "store")
	id := "c6dbb731-3fb5-4aa4-8c46-9a5712ee1d9b"

	if got, want := indexDBPath(root), filepath.Join(root, "conversation_summaries.db"); got != want {
		t.Errorf("indexDBPath = %q, want %q", got, want)
	}
	if got, want := transcriptPath(root, id), filepath.Join(root, "brain", id, ".system_generated", "logs", "transcript_full.jsonl"); got != want {
		t.Errorf("transcriptPath = %q, want %q", got, want)
	}
	if got, want := presenceLockPath(root, id), filepath.Join(root, "presence", id+".lock"); got != want {
		t.Errorf("presenceLockPath = %q, want %q", got, want)
	}

	if !isSafeID(id) {
		t.Errorf("isSafeID(%q) = false, want true", id)
	}
	for _, bad := range []string{"", ".", "..", "../escape", "a/b", `a\b`, "C:drive", "bad\x00id"} {
		if isSafeID(bad) {
			t.Errorf("isSafeID(%q) = true, want false", bad)
		}
	}
}

func TestRootsDefaultAndOverride(t *testing.T) {
	home := t.TempDir()
	idxSetHome(t, home)

	got, err := Roots()
	if err != nil {
		t.Fatalf("Roots() error: %v", err)
	}
	wantCLI := filepath.Join(home, ".gemini", "antigravity-cli")
	wantDesktop := filepath.Join(home, ".gemini", "antigravity")
	if len(got) != 2 || got[0] != wantCLI || got[1] != wantDesktop {
		t.Fatalf("Roots() = %q, want [%q %q]", got, wantCLI, wantDesktop)
	}
	if ep := entrypointForRoot(wantCLI); ep != "agy" {
		t.Errorf("entrypointForRoot(CLI) = %q, want %q", ep, "agy")
	}
	if ep := entrypointForRoot(wantDesktop); ep != EntrypointDesktop {
		t.Errorf("entrypointForRoot(Desktop) = %q, want %q", ep, EntrypointDesktop)
	}

	override := filepath.Join(t.TempDir(), "antigravity")
	t.Setenv("AGY_HOME", override)
	got, err = Roots()
	if err != nil {
		t.Fatalf("Roots(AGY_HOME) error: %v", err)
	}
	if len(got) != 1 || got[0] != override {
		t.Fatalf("Roots(AGY_HOME) = %q, want [%q]", got, override)
	}
	if ep := entrypointForRoot(override); ep != "agy" {
		t.Errorf("entrypointForRoot(AGY_HOME) = %q, want %q", ep, "agy")
	}
}

func TestCollectAndGetSessionFamilyDesktopAndCLI(t *testing.T) {
	// Desktop-only store: CLI store does not exist, Desktop store has a scenario.
	desktopHome := copyScenario(t, "v153-simple")
	cliDir := filepath.Join(desktopHome, ".gemini", "antigravity-cli")
	desktopDir := filepath.Join(desktopHome, ".gemini", "antigravity")
	if err := os.Rename(cliDir, desktopDir); err != nil {
		t.Fatal(err)
	}
	idxSetHome(t, desktopHome)
	desktopExp := loadExpected(t, "v153-simple")
	desktopID := desktopExp.Conversations[0].ID

	parsed, _, err := Collect(t.Context(), 0)
	if err != nil {
		t.Fatalf("Collect(desktop-only) error: %v", err)
	}
	if len(parsed) != 1 || parsed[0].Session.ID != desktopID {
		t.Fatalf("Collect(desktop-only) got %d sessions, want 1 (%s)", len(parsed), desktopID)
	}
	if parsed[0].Session.Entrypoint == nil || *parsed[0].Session.Entrypoint != EntrypointDesktop {
		t.Fatalf("desktop Entrypoint = %v, want %q", parsed[0].Session.Entrypoint, EntrypointDesktop)
	}

	fam, _, err := GetSessionFamily(t.Context(), desktopID)
	if err != nil {
		t.Fatalf("GetSessionFamily(desktop) error: %v", err)
	}
	if len(fam) != 1 || fam[0].Session.ID != desktopID || fam[0].Session.Entrypoint == nil || *fam[0].Session.Entrypoint != EntrypointDesktop {
		t.Fatalf("GetSessionFamily(desktop) = %+v", fam)
	}

	// Combined CLI + Desktop stores: copy a distinct scenario into the CLI root.
	cliSrcHome := copyScenario(t, "v1520-subagent")
	if err := os.Rename(filepath.Join(cliSrcHome, ".gemini", "antigravity-cli"), cliDir); err != nil {
		t.Fatal(err)
	}
	cliExp := loadExpected(t, "v1520-subagent")
	cliRootID := cliExp.Conversations[0].ID

	combined, _, err := Collect(t.Context(), 0)
	if err != nil {
		t.Fatalf("Collect(combined) error: %v", err)
	}
	byID := map[string]string{}
	for _, p := range combined {
		ep := ""
		if p.Session.Entrypoint != nil {
			ep = *p.Session.Entrypoint
		}
		byID[p.Session.ID] = ep
	}
	if len(combined) != 3 {
		t.Fatalf("Collect(combined) len = %d, want 3 (2 CLI + 1 Desktop)", len(combined))
	}
	if byID[cliRootID] != "agy" {
		t.Errorf("CLI session entrypoint = %q, want %q", byID[cliRootID], "agy")
	}
	if byID[desktopID] != EntrypointDesktop {
		t.Errorf("Desktop session entrypoint = %q, want %q", byID[desktopID], EntrypointDesktop)
	}

	// Boundary case: duplicate ID across both stores is emitted once (CLI wins).
	dupHome := copyScenario(t, "v153-simple")
	dupDesktopSrc := copyScenario(t, "v153-simple")
	if err := os.Rename(
		filepath.Join(dupDesktopSrc, ".gemini", "antigravity-cli"),
		filepath.Join(dupHome, ".gemini", "antigravity"),
	); err != nil {
		t.Fatal(err)
	}
	idxSetHome(t, dupHome)
	deduped, _, err := Collect(t.Context(), 0)
	if err != nil {
		t.Fatalf("Collect(duplicate) error: %v", err)
	}
	if len(deduped) != 1 || deduped[0].Session.Entrypoint == nil || *deduped[0].Session.Entrypoint != "agy" {
		t.Fatalf("Collect(duplicate) = %d sessions (ep=%v), want 1 with CLI entrypoint", len(deduped), deduped[0].Session.Entrypoint)
	}
}
