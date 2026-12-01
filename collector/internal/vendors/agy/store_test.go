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
