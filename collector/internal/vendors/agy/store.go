package agy

import (
	"os"
	"path/filepath"
	"strings"
)

// Root returns the Antigravity CLI store directory: $AGY_HOME when set,
// otherwise <home>/.gemini/antigravity-cli.
func Root() (string, error) {
	if override := os.Getenv("AGY_HOME"); override != "" {
		return filepath.Clean(override), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".gemini", "antigravity-cli"), nil
}

func indexDBPath(root string) string {
	return filepath.Join(root, "conversation_summaries.db")
}

func transcriptPath(root, id string) string {
	return filepath.Join(root, "brain", id, ".system_generated", "logs", "transcript_full.jsonl")
}

func presenceLockPath(root, id string) string {
	return filepath.Join(root, "presence", id+".lock")
}

func isSafeID(id string) bool {
	return id != "" && id != "." && id != ".." &&
		!strings.ContainsAny(id, `/\`+"\x00") &&
		filepath.VolumeName(id) == ""
}
