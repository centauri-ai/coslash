package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/centauri-ai/coslash/collector/internal/inventory"
	"github.com/centauri-ai/coslash/collector/internal/vendors/claude"
	"github.com/centauri-ai/coslash/collector/internal/vendors/codex"
	"github.com/centauri-ai/coslash/collector/internal/vendors/cursor"
)

const activePollInterval = 20 * time.Second
const activePollWindow = 30 * time.Minute

func runActivePoller(ctx context.Context, home string, control *syncLoopControl) {
	if home == "" {
		var err error
		if home, err = os.UserHomeDir(); err != nil {
			return
		}
	}
	previous, _ := activeSnapshot(ctx, home, time.Now())
	ticker := time.NewTicker(activePollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			current, err := activeSnapshot(ctx, home, now)
			if err == nil {
				changed := activeSnapshotChanged(previous, current, now)
				if !changed || signalActiveChange(control, true) {
					previous = current
				}
			}
		}
	}
}

func signalActiveChange(control *syncLoopControl, changed bool) bool {
	return changed && control.wakeIfIdle()
}

// activeSnapshot keeps metadata for sessions modified in the last 30 minutes
// and agent root mtimes; Pi source planning also reads its settings, runtime
// metadata, and transcript headers.
func activeSnapshot(ctx context.Context, home string, now time.Time) (map[string]string, error) {
	roots := []string{
		codex.SessionsRoot(home),
		codex.ArchivedDir(home),
		claude.ProjectsRoot(home),
		cursor.ProjectsRoot(home),
	}
	dataHome := os.Getenv("XDG_DATA_HOME")
	if dataHome == "" {
		dataHome = filepath.Join(home, ".local", "share")
	}
	openCodeDB := inventory.OpenCodeDatabasePath(home)
	agyRoot := inventory.AgyRoot(home)
	agyDB := filepath.Join(agyRoot, "conversation_summaries.db")
	agyBrain := filepath.Join(agyRoot, "brain")
	roots = append(roots, filepath.Join(dataHome, "opencode"), openCodeDB, openCodeDB+"-wal", agyDB, agyDB+"-wal", agyBrain)

	inventorySnapshot, err := scanLocalInventory(ctx, inventory.Options{Home: home, OpenCodeDB: openCodeDB, Now: now})
	if err != nil {
		return nil, err
	}
	snapshot := make(map[string]string)
	for _, root := range roots {
		info, err := os.Stat(root)
		if err != nil {
			snapshot["root:"+root] = "missing"
			continue
		}
		snapshot["root:"+root] = fmt.Sprintf("%d:%d", info.ModTime().UnixNano(), info.Size())
	}
	cutoff := now.Add(-activePollWindow).UnixMilli()
	for _, file := range inventorySnapshot.Files {
		if file.ModTimeMs >= cutoff {
			snapshot["session:"+file.Agent+"\x00"+file.Path] = fmt.Sprintf("%d:%d", file.ModTimeMs, file.Size)
		}
	}
	recordActiveAgyBrainTranscripts(agyRoot, agyBrain, cutoff, snapshot)
	return snapshot, nil
}

func recordActiveAgyBrainTranscripts(agyRoot, agyBrain string, cutoff int64, snapshot map[string]string) {
	rootInfo, err := os.Lstat(agyRoot)
	if err == nil && rootInfo.Mode()&os.ModeSymlink != 0 {
		rootInfo, err = os.Stat(agyRoot)
	}
	if err != nil || !rootInfo.IsDir() {
		return
	}
	brainInfo, err := os.Lstat(agyBrain)
	if err != nil || brainInfo.Mode()&os.ModeSymlink != 0 || !brainInfo.IsDir() {
		return
	}
	entries, err := os.ReadDir(agyBrain)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		sysDir := filepath.Join(agyBrain, entry.Name(), ".system_generated")
		logsDir := filepath.Join(sysDir, "logs")
		if info, err := os.Lstat(sysDir); err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			continue
		}
		if info, err := os.Lstat(logsDir); err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			continue
		}
		transcript := filepath.Join(logsDir, "transcript_full.jsonl")
		info, err := os.Lstat(transcript)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if modTimeMs := info.ModTime().UnixMilli(); modTimeMs >= cutoff {
			snapshot["session:agy\x00"+transcript] = fmt.Sprintf("%d:%d", modTimeMs, info.Size())
		}
	}
}

func activeSnapshotChanged(previous, current map[string]string, now time.Time) bool {
	cutoff := now.Add(-activePollWindow).UnixMilli()
	for key, value := range current {
		if old, ok := previous[key]; !ok || old != value {
			return true
		}
	}
	for key := range previous {
		if _, ok := current[key]; ok {
			continue
		}
		if strings.HasPrefix(key, "session:") {
			parts := strings.SplitN(previous[key], ":", 2)
			if len(parts) == 2 {
				modifiedAt, err := strconv.ParseInt(parts[0], 10, 64)
				if err == nil && modifiedAt >= cutoff {
					return true
				}
			}
		}
		// Root directory changes, including creation or removal, are active
		// changes even if no session file has appeared yet.
		if strings.HasPrefix(key, "root:") {
			return true
		}
	}
	return false
}
