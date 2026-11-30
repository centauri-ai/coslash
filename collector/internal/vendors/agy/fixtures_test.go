package agy

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// expectedFile is testdata/<scenario>/expected.json (agy-fixtures/v2).
type expectedFile struct {
	Scenario      string                 `json:"scenario"`
	AgyVersion    string                 `json:"agyVersion"`
	Synthetic     bool                   `json:"synthetic"`
	Conversations []expectedConversation `json:"conversations"`
}

type expectedTokens struct {
	Input     int `json:"input"`
	Output    int `json:"output"`
	CacheRead int `json:"cacheRead"`
}

type expectedConversation struct {
	ID             string         `json:"id"`
	ParentID       string         `json:"parentId"`
	AgentName      string         `json:"agentName"`
	BattleID       string         `json:"battleId"`
	WinnerID       string         `json:"winnerId"`
	WorkspaceURIs  []string       `json:"workspaceURIs"`
	Placeholder    bool           `json:"placeholder"`
	HasTranscript  bool           `json:"hasTranscript"`
	Title          string         `json:"title"`
	UserTurns      int            `json:"userTurns"`
	ToolCalls      int            `json:"toolCalls"`
	PairedResults  int            `json:"pairedResults"`
	CancelledCalls int            `json:"cancelledCalls"`
	InFlightCalls  int            `json:"inFlightCalls"`
	Errors         int            `json:"errors"`
	SystemMessages int            `json:"systemMessages"`
	Tokens         expectedTokens `json:"tokens"`
	ModelsByCall   []string       `json:"modelsByCall"`
	FileEdits      []string       `json:"fileEdits"`
}

// copyScenario copies testdata/<name>/home into a temporary directory and
// returns the copy's home. Tests must read the copy: opening the WAL index
// creates SQLite side files, and committed fixtures must stay unchanged.
func copyScenario(t *testing.T, name string) string {
	t.Helper()
	src := filepath.Join("testdata", name, "home")
	dst := filepath.Join(t.TempDir(), "home")
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatalf("copy scenario %s: %v", name, err)
	}
	return dst
}

// storeDir returns the agy store inside a copied scenario home.
func storeDir(home string) string {
	return filepath.Join(home, ".gemini", "antigravity-cli")
}

// loadExpected reads testdata/<name>/expected.json.
func loadExpected(t *testing.T, name string) expectedFile {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name, "expected.json"))
	if err != nil {
		t.Fatalf("read expected %s: %v", name, err)
	}
	var out expectedFile
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decode expected %s: %v", name, err)
	}
	return out
}

// scenarios lists every fixture scenario directory.
func scenarios(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir("testdata")
	if err != nil {
		t.Fatalf("read testdata: %v", err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && e.Name() != "golden" {
			names = append(names, e.Name())
		}
	}
	return names
}

func TestFixturesLoad(t *testing.T) {
	names := scenarios(t)
	if len(names) == 0 {
		t.Fatal("no fixture scenarios")
	}
	for _, name := range names {
		exp := loadExpected(t, name)
		if len(exp.Conversations) == 0 {
			t.Errorf("%s: no conversations in expected.json", name)
		}
		home := copyScenario(t, name)
		if _, err := os.Stat(filepath.Join(storeDir(home), "conversation_summaries.db")); err != nil {
			t.Errorf("%s: missing index: %v", name, err)
		}
	}
}
