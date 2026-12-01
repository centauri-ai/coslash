package agy

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/centauri-ai/coslash/collector/internal/vendors"
)

const idxAgentName = "agy"

// Health inspects the local Antigravity CLI store and reports conversation
// counts, missing transcripts, missing root, or unsupported schema errors.
func Health(ctx context.Context) vendors.SourceHealth {
	root, err := Root()
	if err != nil {
		return vendors.SourceHealth{Agent: idxAgentName, Err: err}
	}
	if err := ctx.Err(); err != nil {
		return vendors.SourceHealth{Agent: idxAgentName, Root: root, Err: err}
	}

	rootInfo, err := os.Stat(root)
	if errors.Is(err, fs.ErrNotExist) {
		return vendors.SourceHealth{
			Agent:   idxAgentName,
			Root:    root,
			Missing: true,
			Skipped: []vendors.SkippedPath{},
		}
	}
	if err != nil {
		return vendors.SourceHealth{Agent: idxAgentName, Root: root, Err: err}
	}
	if !rootInfo.IsDir() {
		return vendors.SourceHealth{
			Agent: idxAgentName,
			Root:  root,
			Err:   fmt.Errorf("agy: store root is not a directory"),
		}
	}

	rows, err := readIndex(ctx, root)
	if err != nil {
		return vendors.SourceHealth{Agent: idxAgentName, Root: root, Err: err}
	}

	scan := &vendors.SourceScan{Skipped: []vendors.SkippedPath{}}
	entries := 0
	sessions := 0
	seenBattles := map[string]bool{}
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return vendors.SourceHealth{Agent: idxAgentName, Root: root, Err: err}
		}
		tp := transcriptPath(root, row.ID)
		info, err := os.Stat(tp)
		if err != nil {
			scan.RecordSkipped(tp, err)
			continue
		}
		if info.IsDir() {
			scan.RecordSkipped(tp, errors.New("transcript path is a directory"))
			continue
		}
		entries++
		if row.ParentID == "" {
			if row.BattleID != "" {
				if seenBattles[row.BattleID] {
					continue
				}
				seenBattles[row.BattleID] = true
			}
			sessions++
		}
	}

	return vendors.SourceHealth{
		Agent:        idxAgentName,
		Root:         root,
		Entries:      entries,
		Sessions:     sessions,
		Skipped:      scan.Skipped,
		SkippedTotal: scan.SkippedTotal,
	}
}
