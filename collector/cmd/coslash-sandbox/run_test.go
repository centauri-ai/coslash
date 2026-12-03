package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/centauri-ai/coslash/collector/internal/hubclient"
	"github.com/centauri-ai/coslash/collector/internal/sandboxexport"
	"github.com/centauri-ai/coslash/collector/internal/sandboxrun"
	"github.com/centauri-ai/coslash/collector/internal/vendors/codex"
)

const (
	testCode       = "csl_ec_abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrst"
	testCredential = "csl_sbx_abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrst"
	testRunID      = "490ead5d-39a0-4748-b83d-481122768c3b"
)

// fakeHub implements the sandbox claim and upload routes closely enough to
// drive the whole start/flush flow.
type fakeHub struct {
	mu        sync.Mutex
	claims    int
	created   []hubclient.V4Create
	chunks    map[string][]byte
	finalized int
	badAuth   []string
	// keys maps an idempotency key to its upload's state, as Hub does.
	keys map[string]string
	// unavailable is how many creates answer 503 temporary_unavailable.
	unavailable int
	// ends counts self:end calls; once revoked, the credential gets 401.
	ends    int
	revoked bool
}

func (h *fakeHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if r.URL.Path == "/v4/sandbox-runs:claim" {
		var body struct{ Code string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Code != testCode || h.claims > 0 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h.claims++
		_ = json.NewEncoder(w).Encode(sandboxrun.Claim{RunID: testRunID, Credential: testCredential,
			ExpiresAt: time.Now().Add(time.Hour).UTC(), Agent: "codex"})
		return
	}
	if h.revoked && r.Header.Get("Authorization") == "Bearer "+testCredential {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+testCredential || r.Header.Get("Cookie") != "" {
		h.badAuth = append(h.badAuth, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == hubclient.SandboxEndPath {
		h.ends++
		h.revoked = true
		w.WriteHeader(http.StatusNoContent)
		return
	}
	path, ok := strings.CutPrefix(r.URL.Path, hubclient.SandboxUploadsPath)
	if !ok {
		h.badAuth = append(h.badAuth, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
		return
	}
	status := func(state string) hubclient.V4Status {
		s := hubclient.V4Status{UploadID: "upload-1", SessionID: "session-1", State: state}
		if state == "completed" {
			s.RevisionID = "revision-1"
		}
		return s
	}
	switch {
	case r.Method == http.MethodPost && path == "":
		var create hubclient.V4Create
		_ = json.NewDecoder(r.Body).Decode(&create)
		h.created = append(h.created, create)
		if h.unavailable > 0 {
			h.unavailable--
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, `{"code":"temporary_unavailable"}`)
			return
		}
		if h.keys == nil {
			h.keys = map[string]string{}
		}
		if state, ok := h.keys[create.IdempotencyKey]; ok && state != "open" {
			_ = json.NewEncoder(w).Encode(status("completed"))
			return
		}
		h.keys[create.IdempotencyKey] = "open"
		s := status("open")
		for a, artifact := range create.Manifest.Artifacts {
			for c, chunk := range artifact.Chunks {
				s.Missing = append(s.Missing, hubclient.V4Missing{ArtifactOrdinal: a, ChunkOrdinal: c, Offset: chunk.Offset, Bytes: chunk.Bytes, SHA256: chunk.SHA256})
			}
		}
		_ = json.NewEncoder(w).Encode(s)
	case r.Method == http.MethodPost && path == "/upload-1/chunks:sign":
		w.WriteHeader(http.StatusNotImplemented)
	case r.Method == http.MethodPut && strings.HasPrefix(path, "/upload-1/chunks/"):
		body, _ := io.ReadAll(r.Body)
		h.chunks[path] = body
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPost && path == "/upload-1/chunks:confirm":
		_ = json.NewEncoder(w).Encode(status("open"))
	case r.Method == http.MethodPost && path == "/upload-1/finalize":
		h.finalized++
		for key := range h.keys {
			h.keys[key] = "finalizing"
		}
		_ = json.NewEncoder(w).Encode(status("finalizing"))
	case r.Method == http.MethodGet && path == "/upload-1":
		_ = json.NewEncoder(w).Encode(status("completed"))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func writeCodexSession(t *testing.T, home, id, cwd string) {
	t.Helper()
	dir := filepath.Join(codex.SessionsRoot(home), "2026", "08", "18")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	encodedCWD, _ := json.Marshal(cwd)
	rollout := fmt.Sprintf(`{"timestamp":"2026-08-18T10:00:00Z","type":"session_meta","payload":{"id":%q,"cwd":%s,"originator":"codex_cli_rs","source":"cli"}}
{"timestamp":"2026-08-18T10:00:01Z","type":"event_msg","payload":{"type":"user_message","message":"synthetic request"}}
{"timestamp":"2026-08-18T10:00:02Z","type":"turn_context","payload":{"model":"gpt-5"}}
{"timestamp":"2026-08-18T10:00:03Z","type":"event_msg","payload":{"type":"agent_message","message":"synthetic answer"}}
{"timestamp":"2026-08-18T10:00:04Z","type":"event_msg","payload":{"type":"task_complete"}}
`, id, encodedCWD)
	if err := os.WriteFile(filepath.Join(dir, "rollout-2026-08-18T10-00-00-"+id+".jsonl"), []byte(rollout), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStartAndFinalFlushUploadThroughTheSandboxRoutes(t *testing.T) {
	hub := &fakeHub{chunks: map[string][]byte{}}
	server := httptest.NewServer(hub)
	defer server.Close()

	// The store lives under a run home that is not $HOME, the way Canvas
	// mounts /workspace/.codex; CODEX_HOME points at it.
	runHome := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", filepath.Join(runHome, ".codex"))
	workspace, _ := filepath.EvalSymlinks(t.TempDir())
	writeCodexSession(t, runHome, "11111111-2222-3333-4444-555555555555", workspace)
	writeCodexSession(t, runHome, "22222222-3333-4444-5555-666666666666", t.TempDir())
	stateDir := filepath.Join(t.TempDir(), "state")

	var stdout, stderr bytes.Buffer
	args := []string{"start", "--hub", server.URL, "--code", testCode, "--workspace", workspace, "--state", stateDir, "--stream=false"}
	if code := run(t.Context(), args, &stdout, &stderr); code != 0 {
		t.Fatalf("start=%d stderr=%s", code, stderr.String())
	}
	if strings.Contains(stdout.String(), testCredential) || strings.Contains(stderr.String(), testCredential) {
		t.Fatal("start printed the run credential")
	}
	var started struct {
		RunID, Agent, Home string
		Streaming          bool
	}
	if err := json.Unmarshal(stdout.Bytes(), &started); err != nil || started.RunID != testRunID || started.Agent != "codex" || started.Home != runHome || started.Streaming {
		t.Fatalf("start output %s err=%v", stdout.String(), err)
	}
	info, err := os.Stat(filepath.Join(stateDir, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Windows has no Unix permission bits; elsewhere only the owner may read it.
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("state file mode %v", info.Mode().Perm())
	}

	stdout.Reset()
	stderr.Reset()
	if code := run(t.Context(), []string{"flush", "--final", "--state", stateDir}, &stdout, &stderr); code != 0 {
		t.Fatalf("flush=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var flushed struct {
		sandboxrun.Report
		Complete, Ended bool
	}
	if err := json.Unmarshal(stdout.Bytes(), &flushed); err != nil || !flushed.Complete || !flushed.Ended ||
		flushed.Exported != 1 || flushed.Excluded != 1 || flushed.Accepted != 1 {
		t.Fatalf("flush output %s err=%v", stdout.String(), err)
	}
	if len(hub.badAuth) != 0 || len(hub.created) != 1 || hub.finalized != 1 || len(hub.chunks) == 0 || hub.ends != 1 {
		t.Fatalf("hub saw badAuth=%v created=%d finalized=%d chunks=%d ends=%d", hub.badAuth, len(hub.created), hub.finalized, len(hub.chunks), hub.ends)
	}
	session := hub.created[0].Session
	if session.Agent != "codex" || session.InstallID != testRunID || len(session.LocalKeyHash) != 64 || len(hub.created[0].IdempotencyKey) < 16 {
		t.Fatalf("create session %+v key %q", session, hub.created[0].IdempotencyKey)
	}

	state, err := sandboxrun.LoadState(stateDir)
	if err != nil || state.Credential != "" || !state.Ended {
		t.Fatalf("after final flush the credential must be gone: %+v err=%v", state, err)
	}
	if code := run(t.Context(), []string{"flush", "--state", stateDir}, io.Discard, io.Discard); code != 1 {
		t.Fatalf("flush after the run ended = %d, want 1", code)
	}
}

func TestStartRejectsAUsedCode(t *testing.T) {
	hub := &fakeHub{chunks: map[string][]byte{}, claims: 1}
	server := httptest.NewServer(hub)
	defer server.Close()
	var stderr bytes.Buffer
	args := []string{"start", "--hub", server.URL, "--code", testCode, "--workspace", t.TempDir(), "--state", t.TempDir(), "--stream=false"}
	if code := run(t.Context(), args, io.Discard, &stderr); code != 1 || !strings.Contains(stderr.String(), "enroll the sandbox again") {
		t.Fatalf("start=%d stderr=%s", code, stderr.String())
	}
}

func TestStartRequiresHTTPSAndAWellFormedCode(t *testing.T) {
	for _, args := range [][]string{
		{"start", "--hub", "http://hub.example.com", "--code", testCode},
		{"start", "--hub", "https://hub.example.com/path", "--code", testCode},
		{"start", "--hub", "https://hub.example.com", "--code", "csl_ec_short"},
		{"start", "--hub", "https://hub.example.com", "--code", testCredential},
	} {
		args = append(args, "--state", t.TempDir(), "--workspace", t.TempDir())
		if code := run(t.Context(), args, io.Discard, io.Discard); code != 1 {
			t.Errorf("%v = %d, want 1", args, code)
		}
	}
}

func TestStoreHome(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	t.Setenv("CODEX_HOME", filepath.Join(workspace, ".codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(root, "claude-config"))
	if home, warning := storeHome("codex", ""); home != workspace || warning != "" {
		t.Errorf("codex home=%q warning=%q", home, warning)
	}
	if home, warning := storeHome("claude", ""); home != "" || !strings.Contains(warning, "--home") {
		t.Errorf("claude home=%q warning=%q", home, warning)
	}
	explicit := filepath.Join(root, "data")
	if home, _ := storeHome("codex", explicit); home != explicit {
		t.Errorf("explicit home=%q", home)
	}
	if home, warning := storeHome("grok", ""); home != "" || warning != "" {
		t.Errorf("grok home=%q warning=%q", home, warning)
	}
}

// TestMain lets the test binary act as `coslash-sandbox stream` when start
// launches it in the background.
func TestMain(m *testing.M) {
	if os.Getenv("COSLASH_SANDBOX_TEST_AS_COMMAND") == "1" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
		stop()
		os.Exit(code)
	}
	os.Exit(m.Run())
}

func TestStreamerUploadsInTheBackgroundAndFinalFlushStopsIt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("background streaming is Linux and macOS only")
	}
	hub := &fakeHub{chunks: map[string][]byte{}}
	server := httptest.NewServer(hub)
	defer server.Close()
	runHome := t.TempDir()
	t.Setenv("HOME", runHome)
	t.Setenv("COSLASH_SANDBOX_TEST_AS_COMMAND", "1")
	workspace, _ := filepath.EvalSymlinks(t.TempDir())
	writeCodexSession(t, runHome, "11111111-2222-3333-4444-555555555555", workspace)
	stateDir := filepath.Join(t.TempDir(), "state")

	var stdout, stderr bytes.Buffer
	args := []string{"start", "--hub", server.URL, "--code", testCode, "--workspace", workspace, "--state", stateDir}
	if code := run(t.Context(), args, &stdout, &stderr); code != 0 {
		t.Fatalf("start=%d stderr=%s", code, stderr.String())
	}
	pid := readPID(stateDir)
	t.Cleanup(func() { _ = stopStreamer(context.Background(), stateDir, pid) })
	deadline := time.Now().Add(20 * time.Second)
	for {
		hub.mu.Lock()
		finalized := hub.finalized
		hub.mu.Unlock()
		if finalized == 1 {
			break
		}
		if time.Now().After(deadline) {
			log, _ := os.ReadFile(filepath.Join(stateDir, "stream.log"))
			t.Fatalf("streamer did not upload; log=%s", log)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !streaming(stateDir) {
		t.Fatal("streamer exited after its first pass")
	}
	stdout.Reset()
	if code := run(t.Context(), []string{"flush", "--final", "--state", stateDir}, &stdout, &stderr); code != 0 {
		t.Fatalf("flush=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if streaming(stateDir) {
		t.Fatal("final flush left the streamer running")
	}
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if hub.finalized != 1 || len(hub.badAuth) != 0 || hub.ends != 1 {
		t.Fatalf("finalized=%d badAuth=%v ends=%d: the family must upload once and the run end", hub.finalized, hub.badAuth, hub.ends)
	}
	log, _ := os.ReadFile(filepath.Join(stateDir, "stream.log"))
	if bytes.Contains(log, []byte(testCredential)) {
		t.Fatal("stream log contains the run credential")
	}
}

// startForegroundRun claims a run with one in-workspace Codex session and no
// background upload, and returns its state directory.
func startForegroundRun(t *testing.T, hub *fakeHub) string {
	t.Helper()
	server := httptest.NewServer(hub)
	t.Cleanup(server.Close)
	// Windows ignores $HOME, so name the store through CODEX_HOME.
	runHome := t.TempDir()
	t.Setenv("HOME", runHome)
	t.Setenv("CODEX_HOME", filepath.Join(runHome, ".codex"))
	workspace, _ := filepath.EvalSymlinks(t.TempDir())
	writeCodexSession(t, runHome, "11111111-2222-3333-4444-555555555555", workspace)
	stateDir := filepath.Join(t.TempDir(), "state")
	var stderr bytes.Buffer
	args := []string{"start", "--hub", server.URL, "--code", testCode, "--workspace", workspace, "--state", stateDir, "--stream=false"}
	if code := run(t.Context(), args, io.Discard, &stderr); code != 0 {
		t.Fatalf("start=%d stderr=%s", code, stderr.String())
	}
	return stateDir
}

type flushOutput struct {
	sandboxrun.Report
	Complete, Ended bool
}

func flush(t *testing.T, stateDir string, args ...string) (int, flushOutput, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(t.Context(), append([]string{"flush", "--state", stateDir}, args...), &stdout, &stderr)
	var out flushOutput
	if stdout.Len() > 0 {
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("flush output %q: %v", stdout.String(), err)
		}
	}
	return code, out, stderr.String()
}

func TestFinalFlushRetriesWhileHubIsTemporarilyUnavailable(t *testing.T) {
	retryDelay = time.Millisecond
	t.Cleanup(func() { retryDelay = 0 })
	hub := &fakeHub{chunks: map[string][]byte{}, unavailable: 2}
	stateDir := startForegroundRun(t, hub)
	code, out, stderr := flush(t, stateDir, "--final")
	if out.Exported != 1 {
		t.Fatalf("exported %d sessions, want 1; stderr=%s", out.Exported, stderr)
	}
	if code != 0 || !out.Complete || !out.Ended || out.Accepted != 1 || out.Failed != 0 {
		t.Fatalf("flush=%d out=%+v stderr=%s", code, out, stderr)
	}
	if len(hub.created) != 3 || hub.finalized != 1 || hub.ends != 1 {
		t.Fatalf("created=%d finalized=%d ends=%d, want two retries then one upload", len(hub.created), hub.finalized, hub.ends)
	}
}

func TestFinalFlushEndsTheRunEvenWhenSessionsWereSkipped(t *testing.T) {
	exportSessions = func(ctx context.Context, opts sandboxexport.Options) (sandboxexport.Index, error) {
		index, err := sandboxexport.Export(ctx, opts)
		index.Skipped++ // as if one session could not be read
		return index, err
	}
	t.Cleanup(func() { exportSessions = nil })
	hub := &fakeHub{chunks: map[string][]byte{}}
	stateDir := startForegroundRun(t, hub)
	code, out, stderr := flush(t, stateDir, "--final")
	if code != 3 || !out.Complete || !out.Ended || out.Skipped != 1 || out.Accepted != 1 {
		t.Fatalf("flush=%d out=%+v stderr=%s, want exit 3 with the run ended and the skip reported", code, out, stderr)
	}
	state, err := sandboxrun.LoadState(stateDir)
	if err != nil || state.Credential != "" || !state.Ended || hub.ends != 1 {
		t.Fatalf("state %+v err=%v ends=%d: the run must end on Hub and locally", state, err, hub.ends)
	}
}

func TestFinalFlushKeepsTheRunWhenHubFailsAnUpload(t *testing.T) {
	retryDelay = time.Millisecond
	t.Cleanup(func() { retryDelay = 0 })
	hub := &fakeHub{chunks: map[string][]byte{}, unavailable: 100}
	stateDir := startForegroundRun(t, hub)
	code, out, stderr := flush(t, stateDir, "--final")
	if code != 3 || out.Complete || out.Ended || out.Failed != 1 || out.Problem != "temporary_unavailable" {
		t.Fatalf("flush=%d out=%+v stderr=%s, want exit 3 with the run still open", code, out, stderr)
	}
	state, err := sandboxrun.LoadState(stateDir)
	if err != nil || state.Credential == "" || state.Ended || hub.ends != 0 {
		t.Fatalf("state ended=%v err=%v ends=%d: a failed upload must keep the credential", state.Ended, err, hub.ends)
	}
}

func TestRejectedCredentialEndsTheRunLocally(t *testing.T) {
	hub := &fakeHub{chunks: map[string][]byte{}}
	stateDir := startForegroundRun(t, hub)
	hub.mu.Lock()
	hub.revoked = true // the owner revoked the run
	hub.mu.Unlock()
	code, _, stderr := flush(t, stateDir)
	if code != 1 || !strings.Contains(stderr, "run credential rejected (revoked or expired)") {
		t.Fatalf("flush=%d stderr=%q", code, stderr)
	}
	state, err := sandboxrun.LoadState(stateDir)
	if err != nil || state.Credential != "" || !state.Ended {
		t.Fatalf("state %+v err=%v: a rejected credential must be forgotten", state, err)
	}
	var stdout bytes.Buffer
	if code := run(t.Context(), []string{"status", "--state", stateDir}, &stdout, io.Discard); code != 0 || !strings.Contains(stdout.String(), `"ended":true`) {
		t.Fatalf("status=%d %s", code, stdout.String())
	}
}
