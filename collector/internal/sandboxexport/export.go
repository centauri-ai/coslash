// Package sandboxexport prepares the parsed artifacts of a single sandbox run.
package sandboxexport

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	fullsessionv1 "github.com/centauri-ai/coslash/collector/fullsession/v1"
	"github.com/centauri-ai/coslash/collector/internal/atomicfile"
	"github.com/centauri-ai/coslash/collector/internal/collector"
	"github.com/centauri-ai/coslash/collector/internal/hubclient"
	"github.com/centauri-ai/coslash/collector/internal/sessionbackupproducer"
	"github.com/centauri-ai/coslash/collector/internal/syncv4"
	sessionbackupv1 "github.com/centauri-ai/coslash/collector/sessionbackup/v1"
	"github.com/google/uuid"
)

const (
	IndexName   = "manifest.json"
	maxFamilies = 32
	maxBytes    = 128 << 20
)

type Options struct {
	RunID     string
	Agent     string
	Workspace string
	Output    string
	Version   string
}

type Index struct {
	SchemaVersion string   `json:"schemaVersion"`
	RunID         string   `json:"runId"`
	Agent         string   `json:"agent"`
	Families      []Family `json:"families"`
	Skipped       int      `json:"skipped"`
	Excluded      int      `json:"excluded"`
	Limited       bool     `json:"limited"`
}

type Family struct {
	ID         string               `json:"id"`
	Repository string               `json:"repository,omitempty"`
	Artifacts  []string             `json:"files"`
	Session    hubclient.V4Session  `json:"session"`
	Manifest   hubclient.V4Manifest `json:"manifest"`
}

// Export reads the selected agent's store in the launcher-provisioned home.
// Only a completed index makes the output available to a consumer.
func Export(ctx context.Context, opts Options) (Index, error) {
	runID, err := uuid.Parse(opts.RunID)
	if err != nil || runID == uuid.Nil || runID.String() != opts.RunID {
		return Index{}, errors.New("run ID must be a nonzero canonical UUID")
	}
	workspace, err := filepath.EvalSymlinks(opts.Workspace)
	if err != nil || !filepath.IsAbs(workspace) {
		return Index{}, errors.New("workspace must be an existing absolute directory")
	}
	workspaceInfo, err := os.Stat(workspace)
	if err != nil || !workspaceInfo.IsDir() {
		return Index{}, errors.New("workspace must be an existing absolute directory")
	}
	if opts.Output == "" {
		return Index{}, errors.New("output directory is required")
	}
	sessions, err := collector.ListAgent(ctx, opts.Agent)
	if err != nil {
		return Index{}, errors.New("agent session discovery failed")
	}

	spool, err := os.MkdirTemp("", "coslash-sandbox-")
	if err != nil {
		return Index{}, errors.New("cannot create private capture spool")
	}
	defer os.RemoveAll(spool)
	backup := sessionbackupproducer.New(sessionbackupproducer.Options{
		Root: spool, Lifecycle: ctx, CollectorVersion: opts.Version,
	})
	defer backup.Close()

	if err := os.Mkdir(opts.Output, 0o700); err != nil {
		return Index{}, errors.New("output directory must be new and have an existing parent")
	}
	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(opts.Output)
		}
	}()

	index := Index{SchemaVersion: "coslash-sandbox-export/v1", RunID: opts.RunID, Agent: opts.Agent, Families: []Family{}}
	var used int64
	attempts := 0
	for _, item := range sessions {
		if ctx.Err() != nil {
			return Index{}, ctx.Err()
		}
		if !withinWorkspace(workspace, item.WorkingDirectory) {
			index.Excluded++
			continue
		}
		if attempts == maxFamilies || used == maxBytes {
			index.Limited = true
			break
		}
		attempts++
		selection := sessionbackupproducer.Selection{
			SourceKind: sessionbackupv1.SourceLocal, SourceID: opts.RunID, Agent: opts.Agent, SessionID: item.ID, OmitPRCreation: true,
		}
		prepared, err := backup.Prepare(ctx, selection)
		if err != nil {
			if ctx.Err() != nil {
				return Index{}, ctx.Err()
			}
			index.Skipped++
			continue
		}
		family, size, err := exportFamily(ctx, backup, prepared, opts.Output, workspace, len(index.Families), maxBytes-used)
		family.Session = syncv4.SessionMetadata(item, opts.RunID)
		if discardErr := backup.Discard(prepared.BundleID); discardErr != nil {
			return Index{}, errors.New("cannot remove private capture")
		}
		switch {
		case errors.Is(err, errExportLimit):
			index.Limited = true
			index.Skipped++
		case errors.Is(err, errOutsideWorkspace):
			index.Excluded++
		case err != nil:
			return Index{}, err
		default:
			used += size
			index.Families = append(index.Families, family)
		}
	}
	if err := ctx.Err(); err != nil {
		return Index{}, err
	}
	data, err := json.Marshal(index)
	if err != nil {
		return Index{}, err
	}
	if err := atomicfile.Write(filepath.Join(opts.Output, IndexName), data, 0o600, nil); err != nil {
		return Index{}, errors.New("cannot publish export manifest")
	}
	published = true
	return index, nil
}

var (
	errExportLimit      = errors.New("export size limit exceeded")
	errOutsideWorkspace = errors.New("family has a member outside the approved workspace")
)

func exportFamily(ctx context.Context, backup *sessionbackupproducer.Manager, prepared *sessionbackupproducer.Prepared, output, workspace string, ordinal int, available int64) (Family, int64, error) {
	artifacts := syncv4.CuratedArtifacts(prepared)
	var size int64
	for _, artifact := range artifacts {
		if artifact.ByteLength > min(int64(fullsessionv1.MaxRecordBytes), available-size) {
			return Family{}, 0, errExportLimit
		}
		size += artifact.ByteLength
	}
	reader, err := backup.Reader(prepared.BundleID)
	if err != nil {
		return Family{}, 0, errors.New("cannot open prepared family")
	}
	manifest, err := syncv4.BuildCuratedManifest(ctx, backup, prepared)
	if err != nil {
		return Family{}, 0, err
	}

	dir := fmt.Sprintf("family-%02d", ordinal)
	if err := os.Mkdir(filepath.Join(output, dir), 0o700); err != nil {
		return Family{}, 0, errors.New("cannot create family output directory")
	}
	family := Family{ID: prepared.Selection.SessionID, Repository: prepared.Manifest.Repository.Canonical, Manifest: manifest}
	for artifactOrdinal, artifact := range artifacts {
		if err := ctx.Err(); err != nil {
			return Family{}, 0, err
		}
		data := make([]byte, artifact.ByteLength)
		for offset := 0; offset < len(data); {
			if err := ctx.Err(); err != nil {
				return Family{}, 0, err
			}
			n, err := reader.Read(artifact.LogicalName, int64(offset), data[offset:])
			if err != nil || n == 0 {
				return Family{}, 0, errors.New("cannot read prepared record")
			}
			offset += n
		}
		digest := sha256.Sum256(data)
		if hex.EncodeToString(digest[:]) != artifact.SHA256 {
			return Family{}, 0, errors.New("prepared record changed")
		}
		var record struct {
			Session struct {
				CWD string `json:"cwd"`
			} `json:"session"`
		}
		if err := json.Unmarshal(data, &record); err != nil {
			return Family{}, 0, errors.New("cannot inspect prepared record")
		}
		if (record.Session.CWD != "" || artifact.MemberID == family.ID) && !withinWorkspace(workspace, record.Session.CWD) {
			if err := os.RemoveAll(filepath.Join(output, dir)); err != nil {
				return Family{}, 0, errors.New("cannot discard excluded family")
			}
			return Family{}, 0, errOutsideWorkspace
		}
		name := fmt.Sprintf("%s/%04d.json", dir, artifactOrdinal)
		if err := atomicfile.Write(filepath.Join(output, filepath.FromSlash(name)), data, 0o600, nil); err != nil {
			return Family{}, 0, errors.New("cannot write prepared record")
		}
		family.Artifacts = append(family.Artifacts, name)
	}
	if err := atomicfile.SyncDir(filepath.Join(output, dir)); err != nil {
		return Family{}, 0, errors.New("cannot sync family output")
	}
	return family, size, nil
}

func withinWorkspace(workspace, cwd string) bool {
	if !filepath.IsAbs(cwd) {
		return false
	}
	resolved, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return false
	}
	relative, err := filepath.Rel(workspace, resolved)
	return err == nil && filepath.IsLocal(relative)
}
