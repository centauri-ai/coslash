package agy

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/centauri-ai/coslash/collector/internal/vendors"
)

// Health inspects the local Antigravity CLI store and reports conversation
// counts, missing transcripts, missing root, or unsupported schema errors.
func Health(ctx context.Context) vendors.SourceHealth {
	root, err := Root()
	if err != nil {
		return vendors.SourceHealth{Agent: vendors.AgentAgy, Err: err}
	}
	if err := ctx.Err(); err != nil {
		return vendors.SourceHealth{Agent: vendors.AgentAgy, Root: root, Err: err}
	}

	rootInfo, err := os.Stat(root)
	if errors.Is(err, fs.ErrNotExist) {
		return vendors.SourceHealth{
			Agent:   vendors.AgentAgy,
			Root:    root,
			Missing: true,
			Skipped: []vendors.SkippedPath{},
		}
	}
	if err != nil {
		return vendors.SourceHealth{Agent: vendors.AgentAgy, Root: root, Err: err}
	}
	if !rootInfo.IsDir() {
		return vendors.SourceHealth{
			Agent: vendors.AgentAgy,
			Root:  root,
			Err:   fmt.Errorf("agy: store root is not a directory"),
		}
	}

	rows, err := readIndex(ctx, root)
	if err != nil {
		return vendors.SourceHealth{Agent: vendors.AgentAgy, Root: root, Err: err}
	}

	source := currentReadSource()
	scan := &vendors.SourceScan{Skipped: []vendors.SkippedPath{}}
	kept := make([]indexedMember, 0, len(rows))
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return vendors.SourceHealth{Agent: vendors.AgentAgy, Root: root, Err: err}
		}
		tp := TranscriptPath(root, row.ID)
		tPath, info, err := verifyTranscriptPath(root, row.ID, source)
		if err != nil {
			scan.RecordSkipped(tp, err)
			continue
		}
		kept = append(kept, indexedMember{
			row:            row,
			transcriptPath: tPath,
			info:           info,
		})
	}

	var sessions int
	if len(kept) > 0 {
		sessions = len(buildFamiliesFromMembers(source, kept))
	}

	return vendors.SourceHealth{
		Agent:        vendors.AgentAgy,
		Root:         root,
		Entries:      len(kept),
		Sessions:     sessions,
		Skipped:      scan.Skipped,
		SkippedTotal: scan.SkippedTotal,
	}
}
