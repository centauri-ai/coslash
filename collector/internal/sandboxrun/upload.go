package sandboxrun

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/centauri-ai/coslash/collector/internal/hubclient"
	"github.com/centauri-ai/coslash/collector/internal/sandboxexport"
)

// ErrCredentialRejected means Hub no longer accepts the run credential: the
// run expired or its owner revoked it.
var ErrCredentialRejected = errors.New("Hub no longer accepts this run's credential; the run expired or was revoked")

// Report counts the outcome of one pass or flush.
type Report struct {
	Exported   int  `json:"exported"`
	Uploaded   int  `json:"uploaded"`
	Unchanged  int  `json:"unchanged"`
	Finalizing int  `json:"finalizing"`
	Failed     int  `json:"failed"`
	Skipped    int  `json:"skipped"`
	Excluded   int  `json:"excluded"`
	Limited    bool `json:"limited"`
	// Accepted is every family Hub has published for this run so far.
	Accepted int    `json:"accepted"`
	Problem  string `json:"problem,omitempty"`
}

// Runner uploads one claimed run's sessions.
type Runner struct {
	Dir     string
	State   *State
	HTTP    *http.Client
	Version string
	// Export defaults to sandboxexport.Export; tests replace it.
	Export func(context.Context, sandboxexport.Options) (sandboxexport.Index, error)
}

type staticCredential string

func (c staticCredential) Load(context.Context) (string, error) {
	if c == "" {
		return "", errors.New("the run credential has ended")
	}
	return string(c), nil
}
func (staticCredential) Save(context.Context, string) error { return errors.New("read-only") }
func (staticCredential) Delete(context.Context) error       { return nil }

func (r *Runner) hub() (*hubclient.Client, error) {
	base, err := ParseHub(r.State.Hub)
	if err != nil {
		return nil, err
	}
	return &hubclient.Client{BaseURL: base, HTTP: r.HTTP, Credentials: staticCredential(r.State.Credential),
		UploadsPath: hubclient.SandboxUploadsPath, CollectorVersion: r.Version}, nil
}

// Pass exports the agent's current sessions and uploads each changed family.
// It records progress in the state so a later pass skips accepted content.
func (r *Runner) Pass(ctx context.Context) (Report, error) {
	if r.State.Ended || r.State.Credential == "" {
		return Report{}, errors.New("this sandbox run has ended")
	}
	if !time.Now().Before(r.State.ExpiresAt) {
		return Report{}, errors.New("this sandbox run has expired")
	}
	hub, err := r.hub()
	if err != nil {
		return Report{}, err
	}
	report := Report{}
	r.checkFinalizing(ctx, hub, &report)

	scratch, err := os.MkdirTemp(r.Dir, "export-")
	if err != nil {
		return report, errors.New("cannot create export directory")
	}
	defer os.RemoveAll(scratch)
	output := filepath.Join(scratch, "out")
	export := r.Export
	if export == nil {
		export = sandboxexport.Export
	}
	index, err := export(ctx, sandboxexport.Options{RunID: r.State.RunID, Agent: r.State.Agent,
		Workspace: r.State.Workspace, Output: output, Version: r.Version})
	if err != nil {
		return report, fmt.Errorf("export: %w", err)
	}
	report.Exported, report.Skipped, report.Excluded, report.Limited = len(index.Families), index.Skipped, index.Excluded, index.Limited
	for _, family := range index.Families {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		content := family.Manifest.ContentSHA256
		if r.State.Uploaded[family.ID] == content {
			report.Unchanged++
			continue
		}
		if pending, ok := r.State.Finalizing[family.ID]; ok && pending.ContentSHA256 == content {
			report.Finalizing++
			continue
		}
		status, err := uploadFamily(ctx, hub, output, family)
		switch {
		case err != nil:
			report.Failed++
			report.Problem = problemCode(err)
			var problem hubclient.V4Problem
			if errors.As(err, &problem) && problem.HTTPStatus == http.StatusUnauthorized {
				return report, ErrCredentialRejected
			}
			if errors.As(err, &problem) && problem.Code == "sync_paused" {
				// The owner paused sync; nothing else will upload until they resume.
				return report, nil
			}
		case status.State == "completed":
			r.State.Uploaded[family.ID] = content
			delete(r.State.Finalizing, family.ID)
			report.Uploaded++
		default:
			r.State.Finalizing[family.ID] = Pending{UploadID: status.UploadID, ContentSHA256: content}
			report.Finalizing++
		}
		if err := r.State.Save(r.Dir); err != nil {
			return report, err
		}
	}
	report.Accepted = len(r.State.Uploaded)
	return report, nil
}

// checkFinalizing moves uploads Hub has finished publishing to Uploaded.
func (r *Runner) checkFinalizing(ctx context.Context, hub *hubclient.Client, report *Report) {
	for id, pending := range r.State.Finalizing {
		status, err := hub.V4Status(ctx, pending.UploadID)
		if err != nil {
			continue
		}
		switch status.State {
		case "completed":
			r.State.Uploaded[id] = pending.ContentSHA256
			delete(r.State.Finalizing, id)
		case "finalizing":
		default:
			// Failed or aborted: forget it, so the next export uploads again.
			delete(r.State.Finalizing, id)
			report.Failed++
			report.Problem = status.FailureCode
		}
	}
	_ = r.State.Save(r.Dir)
}

// Wait polls until Hub has published every finalizing upload or ctx ends.
func (r *Runner) Wait(ctx context.Context, every time.Duration) (Report, error) {
	hub, err := r.hub()
	if err != nil {
		return Report{}, err
	}
	report := Report{}
	for len(r.State.Finalizing) > 0 {
		r.checkFinalizing(ctx, hub, &report)
		if len(r.State.Finalizing) == 0 {
			break
		}
		select {
		case <-ctx.Done():
			report.Finalizing = len(r.State.Finalizing)
			return report, nil
		case <-time.After(every):
		}
	}
	return report, nil
}

func problemCode(err error) string {
	var problem hubclient.V4Problem
	if errors.As(err, &problem) {
		return problem.Code
	}
	return "upload_failed"
}

// uploadFamily sends one exported family through the v4 upload protocol and
// returns the status after finalize.
func uploadFamily(ctx context.Context, hub *hubclient.Client, output string, family sandboxexport.Family) (hubclient.V4Status, error) {
	manifest := family.Manifest
	if len(family.Artifacts) != len(manifest.Artifacts) {
		return hubclient.V4Status{}, errors.New("export manifest and files disagree")
	}
	data := make([][]byte, len(family.Artifacts))
	for i, name := range family.Artifacts {
		body, err := os.ReadFile(filepath.Join(output, filepath.FromSlash(name)))
		if err != nil {
			return hubclient.V4Status{}, errors.New("cannot read exported record")
		}
		sum := sha256.Sum256(body)
		if int64(len(body)) != manifest.Artifacts[i].Bytes || hex.EncodeToString(sum[:]) != manifest.Artifacts[i].SHA256 {
			return hubclient.V4Status{}, errors.New("exported record changed")
		}
		data[i] = body
	}
	key := sha256.Sum256([]byte(family.ID + "\x00" + manifest.ContentSHA256))
	status, err := hub.V4Create(ctx, hubclient.V4Create{IdempotencyKey: hex.EncodeToString(key[:]), Session: family.Session, Manifest: manifest})
	if err != nil {
		return status, err
	}
	if status.State == "completed" || status.State == "finalizing" {
		return status, nil
	}
	if status.State != "open" || status.UploadID == "" {
		return status, fmt.Errorf("Hub did not open the upload (state %q)", status.State)
	}
	var sent []hubclient.V4Missing
	confirm := func() error {
		if len(sent) == 0 {
			return nil
		}
		_, err := hub.V4Confirm(ctx, status.UploadID, sent...)
		sent = sent[:0]
		return err
	}
	for _, missing := range status.Missing {
		if missing.ArtifactOrdinal < 0 || missing.ArtifactOrdinal >= len(data) {
			return status, errors.New("Hub asked for an unknown artifact")
		}
		body := data[missing.ArtifactOrdinal]
		if missing.Offset < 0 || missing.Bytes < 1 || missing.Offset+missing.Bytes > int64(len(body)) {
			return status, errors.New("Hub asked for an out-of-range chunk")
		}
		chunk := body[missing.Offset : missing.Offset+missing.Bytes]
		if sum := sha256.Sum256(chunk); hex.EncodeToString(sum[:]) != missing.SHA256 {
			return status, errors.New("Hub asked for a chunk that does not match the export")
		}
		if err := hub.V4PutChunk(ctx, status.UploadID, missing, bytes.NewReader(chunk)); err != nil {
			return status, err
		}
		sent = append(sent, missing)
		if len(sent) == hubclient.V4MaxConfirm {
			if err := confirm(); err != nil {
				return status, err
			}
		}
	}
	if err := confirm(); err != nil {
		return status, err
	}
	return hub.V4Finalize(ctx, status.UploadID)
}

// MarshalReport is the one-line JSON a command prints.
func MarshalReport(report Report) []byte {
	data, _ := json.Marshal(report)
	return data
}
