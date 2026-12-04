package agy

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/centauri-ai/coslash/collector/internal/vendors"
)

// Health inspects all configured local Antigravity stores (CLI and Desktop, or
// $AGY_HOME when set) and reports conversation counts, missing transcripts,
// missing roots, or unsupported schema errors.
func Health(ctx context.Context) vendors.SourceHealth {
	roots, err := Roots()
	if err != nil {
		return vendors.SourceHealth{Agent: vendors.AgentAgy, Err: err}
	}
	if len(roots) == 0 {
		return vendors.SourceHealth{
			Agent:   vendors.AgentAgy,
			Missing: true,
			Skipped: []vendors.SkippedPath{},
		}
	}
	if err := ctx.Err(); err != nil {
		return vendors.SourceHealth{Agent: vendors.AgentAgy, Root: roots[0], Err: err}
	}

	source := currentReadSource()
	scan := &vendors.SourceScan{Skipped: []vendors.SkippedPath{}}
	var (
		foundAny      bool
		reportedRoot  string
		rootWithData  string
		totalEntries  int
		totalSessions int
		seenSessions  = make(map[string]bool)
	)

	for _, root := range roots {
		if err := ctx.Err(); err != nil {
			return vendors.SourceHealth{Agent: vendors.AgentAgy, Root: root, Err: err}
		}

		rootInfo, err := os.Stat(root)
		if errors.Is(err, fs.ErrNotExist) {
			continue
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

		foundAny = true
		if reportedRoot == "" {
			reportedRoot = root
		}

		rows, err := readIndex(ctx, root)
		if err != nil {
			return vendors.SourceHealth{Agent: vendors.AgentAgy, Root: root, Err: err}
		}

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

		if len(kept) > 0 {
			if rootWithData == "" {
				rootWithData = root
			}
			totalEntries += len(kept)
			for _, fam := range buildFamiliesFromMembers(source, kept) {
				if !seenSessions[fam.ID] {
					seenSessions[fam.ID] = true
					totalSessions++
				}
			}
		}
	}

	if !foundAny {
		return vendors.SourceHealth{
			Agent:   vendors.AgentAgy,
			Root:    roots[0],
			Missing: true,
			Skipped: []vendors.SkippedPath{},
		}
	}
	if rootWithData != "" {
		reportedRoot = rootWithData
	}

	return vendors.SourceHealth{
		Agent:        vendors.AgentAgy,
		Root:         reportedRoot,
		Entries:      totalEntries,
		Sessions:     totalSessions,
		Skipped:      scan.Skipped,
		SkippedTotal: scan.SkippedTotal,
	}
}
