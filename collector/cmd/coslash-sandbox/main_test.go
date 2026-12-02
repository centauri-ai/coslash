package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	fullsessionv1 "github.com/centauri-ai/coslash/collector/fullsession/v1"
	"github.com/centauri-ai/coslash/collector/internal/sandboxexport"
	"github.com/centauri-ai/coslash/collector/internal/vendors/codex"
)

func TestExportWritesOnlyCuratedWorkspaceRecords(t *testing.T) {
	runHome := t.TempDir()
	t.Setenv("HOME", runHome)
	t.Setenv("USERPROFILE", runHome)
	workspace := t.TempDir()
	other := t.TempDir()
	dir := filepath.Join(codex.SessionsRoot(runHome), "2026", "08", "18")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const runID = "490ead5d-39a0-4748-b83d-481122768c3b"
	const allowed = "11111111-2222-3333-4444-555555555555"
	const excluded = "22222222-3333-4444-5555-666666666666"
	for id, cwd := range map[string]string{allowed: workspace, excluded: other} {
		encodedCWD, err := json.Marshal(cwd)
		if err != nil {
			t.Fatal(err)
		}
		rollout := fmt.Sprintf(`{"timestamp":"2026-08-18T10:00:00Z","type":"session_meta","payload":{"id":%q,"cwd":%s,"originator":"codex_cli_rs","source":"cli"}}
{"timestamp":"2026-08-18T10:00:01Z","type":"event_msg","payload":{"type":"user_message","message":"synthetic request"}}
{"timestamp":"2026-08-18T10:00:02Z","type":"turn_context","payload":{"model":"gpt-5"}}
{"timestamp":"2026-08-18T10:00:03Z","type":"event_msg","payload":{"type":"agent_message","message":"synthetic answer"}}
{"timestamp":"2026-08-18T10:00:04Z","type":"event_msg","payload":{"type":"task_complete"}}
`, id, encodedCWD)
		path := filepath.Join(dir, "rollout-2026-08-18T10-00-00-"+id+".jsonl")
		if err := os.WriteFile(path, []byte(rollout), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	output := filepath.Join(t.TempDir(), "checkpoint")
	args := []string{"export", "--run-id", runID, "--agent", "codex", "--workspace", workspace, "--output", output}
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), args, &stdout, &stderr); code != 0 {
		t.Fatalf("export exit %d: %s%s", code, stdout.String(), stderr.String())
	}
	data, err := os.ReadFile(filepath.Join(output, sandboxexport.IndexName))
	if err != nil {
		t.Fatal(err)
	}
	var index sandboxexport.Index
	if err := json.Unmarshal(data, &index); err != nil {
		t.Fatal(err)
	}
	if index.RunID != runID || index.Excluded != 1 || len(index.Families) != 1 || index.Families[0].ID != allowed {
		t.Fatalf("index = %+v", index)
	}
	family := index.Families[0]
	if len(family.Artifacts) != 1 || len(family.Manifest.Artifacts) != 1 {
		t.Fatalf("family = %+v", family)
	}
	recordPath := filepath.Join(output, filepath.FromSlash(family.Artifacts[0]))
	record, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := fullsessionv1.Decode(record)
	if err != nil || parsed.SessionID != allowed || parsed.SourceID != runID ||
		parsed.Session.FirstPrompt == nil || *parsed.Session.FirstPrompt != "synthetic request" {
		t.Fatalf("canonical record identity or content missing: %v", err)
	}
	sum := sha256.Sum256(record)
	artifact := family.Manifest.Artifacts[0]
	if artifact.SHA256 != hex.EncodeToString(sum[:]) || artifact.Bytes != int64(len(record)) {
		t.Fatalf("artifact digest or size mismatch: %+v", artifact)
	}
	if files, err := os.ReadDir(filepath.Dir(recordPath)); err != nil || len(files) != 1 {
		t.Fatalf("exported source artifacts: %v, %v", files, err)
	}
	if code := run(t.Context(), args, &stdout, &stderr); code != 1 {
		t.Fatalf("existing output was accepted: %d", code)
	}
	original, err := os.ReadFile(filepath.Join(output, sandboxexport.IndexName))
	if err != nil || !bytes.Equal(original, data) {
		t.Fatal("second attempt changed published output")
	}
}
