package agy

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/centauri-ai/coslash/collector/internal/vendors"
)

const (
	// EntrypointDesktop is the entrypoint reported for sessions from the
	// Antigravity Desktop store (~/.gemini/antigravity).
	EntrypointDesktop = "agy-desktop"
)

// Root returns the Antigravity CLI store directory: $AGY_HOME when set,
// otherwise <home>/.gemini/antigravity-cli.
func Root() (string, error) {
	if override := strings.TrimSpace(os.Getenv("AGY_HOME")); override != "" {
		return filepath.Clean(override), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".gemini", "antigravity-cli"), nil
}

// RootForHome returns the Antigravity CLI store directory for a given user home,
// honoring $AGY_HOME when set.
func RootForHome(home string) string {
	if override := strings.TrimSpace(os.Getenv("AGY_HOME")); override != "" {
		return filepath.Clean(override)
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".gemini", "antigravity-cli")
}

// DesktopRootForHome returns the Antigravity Desktop store directory for a given user home.
func DesktopRootForHome(home string) string {
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".gemini", "antigravity")
}

// Roots returns all Antigravity store directories to scan. When $AGY_HOME is set,
// only that override directory is returned; otherwise both CLI (~/.gemini/antigravity-cli)
// and Desktop (~/.gemini/antigravity) stores are returned.
func Roots() ([]string, error) {
	if override := strings.TrimSpace(os.Getenv("AGY_HOME")); override != "" {
		return []string{filepath.Clean(override)}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return RootsForHome(home), nil
}

// RootsForHome returns all Antigravity store directories for a given user home,
// honoring $AGY_HOME when set.
func RootsForHome(home string) []string {
	if override := strings.TrimSpace(os.Getenv("AGY_HOME")); override != "" {
		return []string{filepath.Clean(override)}
	}
	if home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, ".gemini", "antigravity-cli"),
		filepath.Join(home, ".gemini", "antigravity"),
	}
}

func entrypointForRoot(root string) string {
	if strings.TrimSpace(os.Getenv("AGY_HOME")) != "" {
		return vendors.AgentAgy
	}
	if filepath.Base(filepath.Clean(root)) == "antigravity" {
		return EntrypointDesktop
	}
	return vendors.AgentAgy
}

// IndexDBPath returns the path to conversation_summaries.db under root.
func IndexDBPath(root string) string {
	return filepath.Join(root, "conversation_summaries.db")
}

func indexDBPath(root string) string {
	return IndexDBPath(root)
}

// TranscriptPath returns the canonical transcript_full.jsonl path for id under root.
func TranscriptPath(root, id string) string {
	return filepath.Join(root, "brain", id, ".system_generated", "logs", "transcript_full.jsonl")
}

func transcriptPath(root, id string) string {
	return TranscriptPath(root, id)
}

func presenceLockPath(root, id string) string {
	return filepath.Join(root, "presence", id+".lock")
}

// IsSafeID reports whether id is a valid single-segment conversation identifier.
func IsSafeID(id string) bool {
	return id != "" && id != "." && id != ".." &&
		!strings.ContainsAny(id, `/\:`+"\x00")
}

func isSafeID(id string) bool {
	return IsSafeID(id)
}

// ConversationIDFromTranscriptPath extracts the conversation ID from a canonical
// brain/<id>/.system_generated/logs/transcript_full.jsonl path.
func ConversationIDFromTranscriptPath(path string) string {
	normalized := filepath.ToSlash(filepath.Clean(path))
	const suffix = "/.system_generated/logs/transcript_full.jsonl"
	if !strings.HasSuffix(normalized, suffix) {
		return ""
	}
	prefix := strings.TrimSuffix(normalized, suffix)
	idx := strings.LastIndex(prefix, "/brain/")
	if idx < 0 {
		return ""
	}
	id := prefix[idx+len("/brain/"):]
	if !IsSafeID(id) {
		return ""
	}
	return id
}

// VerifyTranscriptPath validates id and confirms that the canonical transcript path
// under root is a regular file without symlinks inside brain/.
func VerifyTranscriptPath(root, id string) (string, fs.FileInfo, error) {
	return verifyTranscriptPath(root, id, currentReadSource())
}

func verifyTranscriptPath(root, id string, source vendors.ReadSource) (string, fs.FileInfo, error) {
	if !IsSafeID(id) {
		return "", nil, fmt.Errorf("%w: agy: invalid conversation id %q", vendors.ErrInvalidData, id)
	}
	tPath := TranscriptPath(root, id)
	if source == vendors.LocalReadSource {
		cur := root
		for _, seg := range []string{"brain", id, ".system_generated", "logs"} {
			cur = filepath.Join(cur, seg)
			info, err := os.Lstat(cur)
			if err != nil {
				return "", nil, err
			}
			if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
				return "", nil, fmt.Errorf("%w: agy: non-directory or symlink at %s", vendors.ErrInvalidData, cur)
			}
		}
		info, err := os.Lstat(tPath)
		if err != nil {
			return "", nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return "", nil, fmt.Errorf("%w: agy: non-regular transcript at %s", vendors.ErrInvalidData, tPath)
		}
		return tPath, info, nil
	}
	info, err := source.Stat(tPath)
	if err != nil {
		return "", nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", nil, fmt.Errorf("%w: agy: non-regular transcript at %s", vendors.ErrInvalidData, tPath)
	}
	return tPath, info, nil
}
