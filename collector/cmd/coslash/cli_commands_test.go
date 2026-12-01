// CLI command contract and loopback API tests.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/centauri-ai/coslash/collector/internal/launch"
	"github.com/centauri-ai/coslash/collector/internal/session"
	"github.com/centauri-ai/coslash/collector/internal/settings"
	"github.com/centauri-ai/coslash/collector/internal/synthesis"
	"github.com/centauri-ai/coslash/collector/internal/vendors"
)

func TestRuntimeRoundTripKeepsTokenSeparate(t *testing.T) {
	home := t.TempDir()
	t.Setenv("COSLASH_HOME", home)
	lock, err := acquireRuntimeLock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := writeToken("secret"); err != nil {
		t.Fatal(err)
	}
	if err := writeRuntime("http://127.0.0.1:4321"); err != nil {
		t.Fatal(err)
	}
	ready, err := acquireRuntimeReadiness()
	if err != nil {
		t.Fatal(err)
	}
	defer ready.Close()

	baseURL, token, err := readRuntime()
	if err != nil {
		t.Fatal(err)
	}
	if baseURL != "http://127.0.0.1:4321" || token != "secret" {
		t.Fatalf("runtime = %q/%q", baseURL, token)
	}
	data, err := os.ReadFile(home + "/runtime.json")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("secret")) {
		t.Fatalf("runtime descriptor contains token: %s", data)
	}
	if err := os.WriteFile(home+"/runtime.json", []byte(`{"baseURL":"https://example.com"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readRuntime(); err == nil {
		t.Fatal("readRuntime accepted a non-loopback URL")
	}
}

func TestUIURLPrintsCurrentRuntimeAccessURL(t *testing.T) {
	writeTestRuntime(t, "http://127.0.0.1:4321", "secret")
	var stdout, stderr bytes.Buffer
	if code := runCLI(&stdout, &stderr, []string{"ui-url"}); code != 0 {
		t.Fatalf("ui-url exit = %d, stderr = %q", code, stderr.String())
	}
	if stdout.String() != "http://127.0.0.1:4321/#t=secret\n" || stderr.Len() != 0 {
		t.Fatalf("stdout = %q, stderr = %q", stdout.String(), stderr.String())
	}
	for _, args := range [][]string{{"ui-url", "--help"}, {"ui-url", "-h"}, {"ui-url", "unexpected"}} {
		stdout.Reset()
		stderr.Reset()
		code := runCLI(&stdout, &stderr, args)
		if args[1] == "unexpected" {
			if code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "usage:") {
				t.Fatalf("invalid arguments: exit = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
			}
		} else if code != 0 || stdout.String() != "usage: coslash ui-url\n" || stderr.Len() != 0 {
			t.Fatalf("help: exit = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
		}
	}
}

func TestUIURLRejectsStaleRuntimeWithoutPrintingToken(t *testing.T) {
	t.Setenv("COSLASH_HOME", t.TempDir())
	if err := writeToken("stale-secret"); err != nil {
		t.Fatal(err)
	}
	if err := writeRuntime("http://127.0.0.1:4321"); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := runCLI(&stdout, &stderr, []string{"ui-url"}); code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "coSlash app is not running") || strings.Contains(stderr.String(), "stale-secret") {
		t.Fatalf("stale runtime: exit = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
	}
}

func TestReadRuntimeRejectsDescriptorWithoutOwnerLock(t *testing.T) {
	t.Setenv("COSLASH_HOME", t.TempDir())
	if err := writeToken("secret"); err != nil {
		t.Fatal(err)
	}
	if err := writeRuntime("http://127.0.0.1:4321"); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := runCLI(&stdout, &stderr, []string{"sessions"}); code == 0 {
		t.Fatal("sessions trusted stale discovery files")
	}
	if !strings.Contains(stderr.String(), "coSlash app is not running") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestRemoveRuntimeOnlyRemovesOwnedDiscovery(t *testing.T) {
	home := t.TempDir()
	t.Setenv("COSLASH_HOME", home)
	if err := writeToken("replacement"); err != nil {
		t.Fatal(err)
	}
	if err := writeRuntime("http://127.0.0.1:4321"); err != nil {
		t.Fatal(err)
	}
	if err := removeRuntime("http://127.0.0.1:4321", "original"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"runtime.json", "token"} {
		if _, err := os.Stat(filepath.Join(home, name)); err != nil {
			t.Fatalf("replacement %s was removed: %v", name, err)
		}
	}

	if err := removeRuntime("http://127.0.0.1:4321", "replacement"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"runtime.json", "token"} {
		if _, err := os.Stat(filepath.Join(home, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("owned %s remains: %v", name, err)
		}
	}
}

func TestLocalAPIClientRejectsRedirects(t *testing.T) {
	received := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received = true
		w.WriteHeader(http.StatusNoContent)
	}))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	writeTestRuntime(t, server.URL, "secret")

	var stdout, stderr bytes.Buffer
	if code := runCLI(&stdout, &stderr, []string{"send", "codex:session", "--to", "claude", "private task"}); code == 0 {
		t.Fatalf("send accepted a redirect: %s", stdout.String())
	}
	if received {
		t.Fatal("redirect target received the authenticated request")
	}
}

func TestRuntimeLockAllowsOnlyOneServer(t *testing.T) {
	t.Setenv("COSLASH_HOME", t.TempDir())
	first, err := acquireRuntimeLock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := acquireRuntimeLock(); err == nil {
		first.Close()
		t.Fatal("second server acquired the runtime lock")
	} else if !errors.Is(err, errRuntimeAlreadyRunning) {
		first.Close()
		t.Fatalf("second runtime lock error=%v, want %v", err, errRuntimeAlreadyRunning)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	third, err := acquireRuntimeLock()
	if err != nil {
		t.Fatalf("lock remained held after close: %v", err)
	}
	third.Close()
}

func TestRuntimeReadinessPreservesExclusiveOwnership(t *testing.T) {
	home := t.TempDir()
	t.Setenv("COSLASH_HOME", home)
	lock, err := acquireRuntimeLock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	ready, err := acquireRuntimeReadiness()
	if err != nil {
		t.Fatal(err)
	}
	defer ready.Close()
	probe, err := os.OpenFile(filepath.Join(home, "runtime.lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	if !runtimeFileExclusivelyLocked(probe) {
		t.Fatal("readiness publication released exclusive singleton ownership")
	}
}

func TestRuntimeLockAcquisitionClearsStaleDiscovery(t *testing.T) {
	t.Setenv("COSLASH_HOME", t.TempDir())
	if err := writeToken("stale-token"); err != nil {
		t.Fatal(err)
	}
	if err := writeRuntime("http://127.0.0.1:4321"); err != nil {
		t.Fatal(err)
	}
	lock, err := acquireRuntimeLock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	for _, name := range []string{runtimeFilename, "token"} {
		if _, err := os.Stat(filepath.Join(settings.Home(), name)); !os.IsNotExist(err) {
			t.Fatalf("stale %s still exists: %v", name, err)
		}
	}

	var stdout, stderr bytes.Buffer
	if code := runCLI(&stdout, &stderr, []string{"sessions"}); code == 0 {
		t.Fatalf("sessions trusted stale discovery during restart: %s", stdout.String())
	}
	if !strings.Contains(stderr.String(), "coSlash app is not running") {
		t.Fatalf("sessions did not reject stale discovery before a request: %s", stderr.String())
	}
}

func TestExclusiveRuntimeLockIsNotReady(t *testing.T) {
	called := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		io.WriteString(w, "[]")
	}))
	defer server.Close()
	t.Setenv("COSLASH_HOME", t.TempDir())
	lock, err := acquireRuntimeLock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := writeToken("stale-token"); err != nil {
		t.Fatal(err)
	}
	if err := writeRuntime(server.URL); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if code := runCLI(&stdout, &stderr, []string{"sessions"}); code == 0 {
		t.Fatalf("sessions trusted discovery while startup lock was exclusive: %s", stdout.String())
	}
	if called {
		t.Fatal("runtime endpoint received a request before startup was ready")
	}
}

func TestRunSessionsFiltersUIFieldsAndPrintsJSON(t *testing.T) {
	var gotToken string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotToken = r.Header.Get("X-Coslash-Token")
		if r.URL.Path != "/api/sessions" || r.URL.Query().Get("sourceAware") != "" {
			t.Fatalf("request = %s", r.URL.String())
		}
		if r.URL.Query().Has("id") {
			io.WriteString(w, `[]`)
			return
		}
		io.WriteString(w, `[
			{"agent":"codex","id":"one","name":"Auth work","repo":"centauri/coslash","branch":"main","cwd":"/secret/path","firstPrompt":"SECRET"},
			{"agent":"claude","id":"two","name":"Docs","repo":"other/repo","branch":"docs"}
		]`)
	}))
	defer server.Close()
	writeTestRuntime(t, server.URL, "secret")

	var stdout, stderr bytes.Buffer
	if code := runCLI(&stdout, &stderr, []string{"sessions", "AUTH"}); code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	sessions := decodeCLISessionItems(t, stdout.Bytes())
	if len(sessions) != 1 || sessions[0]["id"] != "codex:one" || sessions[0]["title"] != "Auth work" || sessions[0]["updated_at"] != "1970-01-01T00:00:00Z" || gotToken != "secret" {
		t.Fatalf("sessions = %#v, token = %q", sessions, gotToken)
	}
	if _, present := sessions[0]["firstPrompt"]; present {
		t.Fatalf("sessions exposed transcript content: %#v", sessions)
	}
	if _, present := sessions[0]["cwd"]; present {
		t.Fatalf("sessions exposed working directory: %#v", sessions)
	}
}

func TestRunSessionsLooksUpExactIDWithoutListing(t *testing.T) {
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.RawQuery)
		if !r.URL.Query().Has("id") {
			io.WriteString(w, `[{"agent":"codex","id":"listed","name":"Remote collection duplication"}]`)
			return
		}
		agent := r.URL.Query().Get("agent")
		if agent == "" {
			agent = "claude"
		}
		io.WriteString(w, `[{"agent":"`+agent+`","id":"abc-123","name":"Exact"}]`)
	}))
	defer server.Close()
	writeTestRuntime(t, server.URL, "secret")

	for _, test := range []struct {
		query    string
		requests []string
		id       string
	}{
		{query: "claude:abc-123", requests: []string{"agent=claude&id=abc-123"}, id: "claude:abc-123"},
		{query: "abc-123", requests: []string{"agent=&id=abc-123"}, id: "claude:abc-123"},
		{query: "cursor:abc-123", requests: []string{"agent=cursor&id=abc-123"}, id: "cursor:abc-123"},
		{query: "Remote collection", requests: []string{""}, id: "codex:listed"},
	} {
		requests = nil
		var stdout, stderr bytes.Buffer
		if code := runCLI(&stdout, &stderr, []string{"sessions", test.query}); code != 0 {
			t.Fatalf("%q: code = %d, stderr = %s", test.query, code, stderr.String())
		}
		sessions := decodeCLISessionItems(t, stdout.Bytes())
		if len(sessions) != 1 || sessions[0]["id"] != test.id || !slices.Equal(requests, test.requests) {
			t.Fatalf("%q: sessions = %#v, requests = %q", test.query, sessions, requests)
		}
	}
}

func TestRunSessionsFiltersAgentBeforeLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `[{"agent":"claude","id":"other","branch":"feature/codex","mtime":400},{"agent":"codex","id":"older","mtime":100},{"agent":"codex","id":"newest","mtime":300},{"agent":"cursor","id":"cursor","mtime":500},{"agent":"opencode","id":"open","mtime":200},{"agent":"agy","id":"agy-session","mtime":600}]`)
	}))
	defer server.Close()
	writeTestRuntime(t, server.URL, "secret")

	for _, agent := range []string{"claude", "codex", "cursor", "opencode", vendors.AgentAgy} {
		var stdout, stderr bytes.Buffer
		if code := runCLI(&stdout, &stderr, []string{"sessions", "--agent", agent, "--limit", "1"}); code != 0 {
			t.Fatalf("agent %s: code=%d stderr=%s", agent, code, stderr.String())
		}
		got := decodeCLISessionItems(t, stdout.Bytes())
		if len(got) != 1 || got[0]["agent"] != agent || (agent == "codex" && got[0]["id"] != "codex:newest") {
			t.Fatalf("agent %s: sessions=%#v", agent, got)
		}
	}
	var stdout, stderr bytes.Buffer
	if code := runCLI(&stdout, &stderr, []string{"sessions", "codex", "--agent", "claude", "--limit", "1"}); code != 0 {
		t.Fatalf("combined query: code=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"id":"claude:other"`) {
		t.Fatalf("combined query: %s", stdout.String())
	}
	stdout.Reset()
	if code := runCLI(&stdout, &stderr, []string{"sessions"}); code != 0 {
		t.Fatalf("unfiltered: code=%d stderr=%s", code, stderr.String())
	}
	var order []any
	for _, item := range decodeCLISessionItems(t, stdout.Bytes()) {
		order = append(order, item["id"])
	}
	if !slices.Equal(order, []any{"agy:agy-session", "cursor:cursor", "claude:other", "codex:newest", "opencode:open", "codex:older"}) {
		t.Fatalf("sessions are not newest first: %v", order)
	}
	for _, args := range [][]string{{"--agent", "other"}, {"--agent"}, {"--limit", "0"}, {"--limit", "abc"}, {"--limit"}, {"--recent", "1"}, {"--json"}} {
		stdout.Reset()
		stderr.Reset()
		if code := runCLI(&stdout, &stderr, append([]string{"sessions"}, args...)); code != 1 || stdout.Len() != 0 {
			t.Fatalf("invalid args %q: code=%d stdout=%s stderr=%s", args, code, stdout.String(), stderr.String())
		}
	}
}

func TestRunSessionsDefaultLimit(t *testing.T) {
	var listed []string
	for index := range defaultListLimit + 5 {
		listed = append(listed, fmt.Sprintf(`{"agent":"codex","id":"s%d","mtime":%d}`, index, index))
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "["+strings.Join(listed, ",")+"]")
	}))
	defer server.Close()
	writeTestRuntime(t, server.URL, "secret")
	var stdout, stderr bytes.Buffer
	if code := runCLI(&stdout, &stderr, []string{"sessions"}); code != 0 {
		t.Fatalf("code=%d stderr=%s", code, stderr.String())
	}
	if got := decodeCLISessionItems(t, stdout.Bytes()); len(got) != defaultListLimit || got[0]["id"] != fmt.Sprintf("codex:s%d", defaultListLimit+4) {
		t.Fatalf("default list = %d items, first %v", len(got), got[0]["id"])
	}
}

func decodeCLISessionItems(t *testing.T, data []byte) []map[string]any {
	t.Helper()
	var output struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(data, &output); err != nil || output.Items == nil {
		t.Fatalf("sessions output is not {\"items\": [...]}: %v\n%s", err, data)
	}
	return output.Items
}

func TestResolveSessionID(t *testing.T) {
	known := map[string][]string{"shared": {"claude", "codex"}, "only-pi": {"pi"}, "only-agy": {"agy"}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agent, id := r.URL.Query().Get("agent"), r.URL.Query().Get("id")
		if slices.Contains(known[id], agent) {
			io.WriteString(w, `[{"agent":"`+agent+`","id":"`+id+`"}]`)
			return
		}
		io.WriteString(w, `[]`)
	}))
	defer server.Close()
	writeTestRuntime(t, server.URL, "secret")
	client, err := newLocalAPIClient()
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		value, claude, codex string
		want, err            string
	}{
		{value: "codex:abc", want: "codex:abc"},
		{value: "only-pi", want: "pi:only-pi"},
		{value: "only-agy", want: "agy:only-agy"},
		{value: "shared", err: "session shared matches claude:shared, codex:shared; pass one of them"},
		{value: "missing", err: "session not found"},
		{claude: "current", want: "claude:current"},
		{codex: "current", want: "codex:current"},
		{claude: "outer", codex: "inner", err: "more than one current agent session (claude:outer, codex:inner); pass a session <id>"},
		{err: "no current agent session; pass a session <id>"},
		{value: "codex:explicit", claude: "current", want: "codex:explicit"},
	} {
		t.Setenv("CLAUDE_CODE_SESSION_ID", test.claude)
		t.Setenv("CODEX_SESSION_ID", test.codex)
		agent, id, err := resolveSessionID(client, test.value)
		if test.err != "" {
			if err == nil || err.Error() != test.err {
				t.Errorf("%+v: err = %v", test, err)
			}
			continue
		}
		if err != nil || agent+":"+id != test.want {
			t.Errorf("%+v: got %s:%s, %v", test, agent, id, err)
		}
	}
}

func TestHandleExactSessionReturnsOneOrNone(t *testing.T) {
	load := func(_ context.Context, agent, id string) (*session.Session, error) {
		if agent == "" && id == "abc-123" {
			return &session.Session{Agent: "claude", ID: id}, nil
		}
		return nil, nil
	}
	for query, want := range map[string]int{"id=abc-123": 1, "agent=codex&id=abc-123": 0} {
		recorder := httptest.NewRecorder()
		handleExactSession(recorder, httptest.NewRequest(http.MethodGet, "/api/sessions?"+query, nil), load)
		var sessions []session.Session
		if err := json.Unmarshal(recorder.Body.Bytes(), &sessions); err != nil || len(sessions) != want {
			t.Fatalf("%s: status = %d, body = %s", query, recorder.Code, recorder.Body.String())
		}
	}
}

func TestSessionMatchesOnlyUISearchFields(t *testing.T) {
	name, repo, branch := "Auth work", "centauri/coslash", "feature/login"
	value := session.Session{
		Agent: "codex", Name: &name, Repository: &repo, Branch: &branch,
		WorkingDirectory: "/private/workspace",
	}
	for _, query := range []string{"auth", "CENTAURI", "LOGIN", "CODEX"} {
		if !sessionMatches(value, query) {
			t.Fatalf("query %q did not match", query)
		}
	}
	for _, query := range []string{"/private/workspace"} {
		if sessionMatches(value, query) {
			t.Fatalf("query %q matched a private field", query)
		}
	}
}

func TestParseLocalSessionSelector(t *testing.T) {
	for _, wantAgent := range []string{"claude", "codex", "cursor", "opencode", vendors.AgentAgy} {
		agent, id, ok := parseLocalSessionSelector(wantAgent + ":session-1")
		if !ok || agent != wantAgent || id != "session-1" {
			t.Fatalf("selector = %q/%q/%v", agent, id, ok)
		}
	}
	for _, value := range []string{"session-1", "other:session-1", "codex:"} {
		if _, _, ok := parseLocalSessionSelector(value); ok {
			t.Fatalf("accepted selector %q", value)
		}
	}
	if validAgent(vendors.AgentAgy) || !validSessionAgent(vendors.AgentAgy) {
		t.Fatal("agy must be a session source, not a launch target")
	}
}

func TestRunHandoffAcceptsCursorSelector(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/handoff" || r.URL.Query().Get("agent") != "cursor" || r.URL.Query().Get("id") != "session-1" {
			t.Fatalf("handoff request = %s", r.URL.String())
		}
		io.WriteString(w, "# Handoff - Cursor\n")
	}))
	defer server.Close()
	writeTestRuntime(t, server.URL, "secret")
	var stdout, stderr bytes.Buffer
	if code := runCLI(&stdout, &stderr, []string{"handoff", "cursor:session-1"}); code != 0 || stdout.String() != "# Handoff - Cursor\n" {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestRunHandoffAndSendPreserveServerOutcomes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/handoff":
			if r.URL.Query().Get("agent") != "codex" || r.URL.Query().Get("id") != "session-1" {
				t.Fatalf("handoff identity = %q/%q", r.URL.Query().Get("agent"), r.URL.Query().Get("id"))
			}
			io.WriteString(w, "# Handoff — Test\n")
		case "/api/send":
			body, _ := io.ReadAll(r.Body)
			if r.URL.Query().Get("agent") != "codex" || r.URL.Query().Get("id") != "session-1" || r.URL.Query().Get("to") != "claude" || string(body) != "fix it" {
				t.Fatalf("send = %s, body = %q", r.URL.String(), body)
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	writeTestRuntime(t, server.URL, "secret")

	var stdout, stderr bytes.Buffer
	if code := runCLI(&stdout, &stderr, []string{"handoff", "codex:session-1"}); code != 0 || stdout.String() != "# Handoff — Test\n" {
		t.Fatalf("handoff code = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := runCLI(&stdout, &stderr, []string{"send", "codex:session-1", "--to", "claude", "fix it"}); code != 0 {
		t.Fatalf("send code = %d, stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Success:") {
		t.Fatalf("send stdout = %q", stdout.String())
	}
}

func TestRunSendOpenCode(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/send" || r.URL.Query().Get("to") != "opencode" {
			t.Fatalf("request = %s", r.URL.String())
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	writeTestRuntime(t, server.URL, "secret")
	var stdout, stderr bytes.Buffer
	if code := runCLI(&stdout, &stderr, []string{"send", "codex:session-1", "--to", "opencode"}); code != 0 {
		t.Fatalf("code=%d stderr=%q", code, stderr.String())
	}
}

func TestWriteSendResultPrintsHeadlessOutput(t *testing.T) {
	var stdout bytes.Buffer
	data, err := json.Marshal(launch.SendResult{Output: "Findings\n", SessionID: "01234567-89ab-4def-8123-456789abcdef"})
	if err != nil {
		t.Fatal(err)
	}
	handled, err := writeSendResult(&stdout, data, "claude", "codex:session-1")
	if err != nil || !handled || stdout.String() != "Target session: claude:01234567-89ab-4def-8123-456789abcdef\nFindings\n" {
		t.Fatalf("handled=%t output=%q err=%v", handled, stdout.String(), err)
	}
}

func TestRunSendCursorRequestsServerAndExplainsPaste(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/send" || r.URL.Query().Get("to") != "cursor" {
			t.Fatalf("request = %s", r.URL.String())
		}
		body, _ := io.ReadAll(r.Body)
		if string(body) != "fix it" {
			t.Fatalf("task = %q", body)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	writeTestRuntime(t, server.URL, "secret")
	var stdout, stderr bytes.Buffer
	if code := runCLI(&stdout, &stderr, []string{"send", "opencode:session-1", "--to", "cursor", "fix it"}); code != 0 {
		t.Fatalf("code=%d stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "paste") {
		t.Fatalf("stdout=%q", stdout.String())
	}
}

func TestRunSendCursorReportsServerFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "could not copy Cursor handoff", http.StatusInternalServerError)
	}))
	defer server.Close()
	writeTestRuntime(t, server.URL, "secret")
	var stdout, stderr bytes.Buffer
	if code := runCLI(&stdout, &stderr, []string{"send", "opencode:session-1", "--to", "cursor"}); code == 0 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "could not copy Cursor handoff") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestValidAgentMatchesLocalAgents(t *testing.T) {
	for _, agent := range localAgents {
		if !validAgent(agent) {
			t.Fatalf("%s", agent)
		}
	}
	if validAgent(vendors.AgentAgy) || !validSessionAgent(vendors.AgentAgy) {
		t.Fatal("agy must be a session source, not a launch target")
	}
	if validAgent("other") {
		t.Fatal("other")
	}
}

func TestRunSessionsAcceptsAgyAgentFilter(t *testing.T) {
	if agent, id, ok := parseLocalSessionSelector("agy:session-1"); !ok || agent != "agy" || id != "session-1" {
		t.Fatalf("selector = %q/%q/%v", agent, id, ok)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `[{"agent":"claude","id":"c-1","mtime":400},{"agent":"agy","id":"agy-older","mtime":100},{"agent":"agy","id":"agy-newest","mtime":300}]`)
	}))
	defer server.Close()
	writeTestRuntime(t, server.URL, "secret")

	var stdout, stderr bytes.Buffer
	if code := runCLI(&stdout, &stderr, []string{"sessions", "--agent", "agy", "--limit", "1"}); code != 0 {
		t.Fatalf("code=%d stderr=%s", code, stderr.String())
	}
	if got := decodeCLISessionItems(t, stdout.Bytes()); len(got) != 1 || got[0]["agent"] != "agy" || got[0]["id"] != "agy:agy-newest" {
		t.Fatalf("sessions=%#v", got)
	}

	stdout.Reset()
	stderr.Reset()
	if code := runCLI(&stdout, &stderr, []string{"sessions", "--agent", "unknown"}); code != 1 || stdout.Len() != 0 || stderr.String() != "Error: "+sessionsUsage()+"\n" {
		t.Fatalf("unknown agent: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestSubcommandHelpExitsSuccessfullyWithoutApp(t *testing.T) {
	for _, test := range []struct {
		command string
		usage   string
	}{
		{"sessions", sessionsUsage() + "\n"},
		{"handoff", handoffUsage + "\n"},
		{"send", sendUsage() + "\n"},
		{"review", reviewHelp() + "\n"},
		{"doctor", "usage: coslash doctor [--json] [--fix-links [--yes]]\n"},
	} {
		for _, flag := range []string{"--help", "-h"} {
			var stdout, stderr bytes.Buffer
			if code := runCLI(&stdout, &stderr, []string{test.command, flag}); code != 0 || stdout.String() != test.usage || stderr.Len() != 0 {
				t.Fatalf("%s %s: code=%d stdout=%q stderr=%q", test.command, flag, code, stdout.String(), stderr.String())
			}
		}
	}
	var stdout, stderr bytes.Buffer
	if code := runCLI(&stdout, &stderr, []string{"sessions", "--bad"}); code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "usage:") {
		t.Fatalf("invalid flag: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestRootHelpVersionAndUnknownCommand(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"help"}} {
		var stdout, stderr bytes.Buffer
		if code := runCLI(&stdout, &stderr, args); code != 0 || stderr.Len() != 0 {
			t.Fatalf("%v: code=%d stderr=%q", args, code, stderr.String())
		}
		for _, want := range []string{"connect", "sessions", "doctor", "status", "mcp", "version", "check local setup and Hub sync health"} {
			if !strings.Contains(stdout.String(), want) {
				t.Fatalf("%v help omitted %q: %s", args, want, stdout.String())
			}
		}
	}
	var stdout, stderr bytes.Buffer
	if code := runCLI(&stdout, &stderr, []string{"version"}); code != 0 || stdout.String() != version+"\n" || stderr.Len() != 0 {
		t.Fatalf("version: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := runCLI(&stdout, &stderr, []string{"unknown"}); code != 2 || !strings.Contains(stderr.String(), "unknown command") || !strings.Contains(stderr.String(), "doctor") {
		t.Fatalf("unknown command: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := runCLI(&stdout, &stderr, []string{"help", "status"}); code != 0 || stdout.String() != "usage: coslash status [--json] [--retry]\n" || stderr.Len() != 0 {
		t.Fatalf("status help: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestStatusRetryRequestsImmediateLocalSync(t *testing.T) {
	retried := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/sync/retry" || r.Header.Get("X-Coslash-Token") != "secret" {
			t.Fatalf("retry request = %s %s token=%q", r.Method, r.URL.Path, r.Header.Get("X-Coslash-Token"))
		}
		retried = true
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	writeTestRuntime(t, server.URL, "secret")
	t.Setenv("COSLASH_V4_SYNC", "0")

	var stdout, stderr bytes.Buffer
	code := runCLI(&stdout, &stderr, []string{"status", "--retry", "--json"})
	if !retried || stdout.Len() == 0 || code == 2 {
		t.Fatalf("status --retry: retried=%t code=%d stdout=%q stderr=%q", retried, code, stdout.String(), stderr.String())
	}
}

// A command that parses reaches app discovery, which fails first without a running app.
func TestPluginSkillCommandsParse(t *testing.T) {
	t.Setenv("COSLASH_HOME", t.TempDir())
	paths, err := filepath.Glob("../../../plugins/coslash/skills/*/SKILL.md")
	if err != nil || len(paths) == 0 {
		t.Fatalf("skills = %v, %v", paths, err)
	}
	command := regexp.MustCompile("`coslash ([^`]+)`")
	checked := 0
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range command.FindAllStringSubmatch(string(data), -1) {
			args := strings.Fields(match[1])
			// Leading flags start the app, doctor runs real diagnostics, and Hub
			// commands require the separate fake-Hub OAuth tests.
			if strings.HasPrefix(args[0], "-") || args[0] == "doctor" || args[0] == "hub" {
				continue
			}
			for _, variant := range skillCommandVariants(args) {
				var stdout, stderr bytes.Buffer
				code := runCLI(&stdout, &stderr, variant)
				errText := stderr.String()
				want := "coSlash app is not running"
				if len(variant) >= 4 && variant[0] == "review" && variant[2] == "--with" && variant[3] == vendors.AgentGrok && !vendors.GrokSynthesisSupported() {
					want = "Grok review is supported only on macOS and Windows"
				}
				if code != 1 || !strings.Contains(errText, want) {
					t.Errorf("%s: coslash %s: code=%d stderr=%q", path, strings.Join(variant, " "), code, errText)
				}
				checked++
			}
		}
	}
	if checked == 0 {
		t.Fatal("no skill commands found")
	}
}

func skillCommandVariants(args []string) [][]string {
	variants := [][]string{nil}
	for _, arg := range args {
		switch {
		case strings.HasPrefix(arg, "["):
			continue
		case arg == "<id>":
			arg = "claude:session-1"
		case arg == "N":
			arg = "1"
		}
		var next [][]string
		for _, alternative := range strings.Split(arg, "|") {
			for _, variant := range variants {
				next = append(next, append(slices.Clone(variant), alternative))
			}
		}
		variants = next
	}
	return variants
}

func TestRunReviewPreservesServerOutcomes(t *testing.T) {
	reviewer := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/reviews" ||
			r.URL.Query().Get("source") != "local" || r.URL.Query().Get("agent") != "codex" || r.URL.Query().Get("id") != "session-1" ||
			r.URL.Query().Get("reviewer") != reviewer {
			t.Fatalf("request = %s %s", r.Method, r.URL.String())
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	writeTestRuntime(t, server.URL, "secret")

	selectedReviewers := slices.Clone(localAgents)
	if !vendors.GrokSynthesisSupported() {
		selectedReviewers = slices.DeleteFunc(selectedReviewers, func(agent string) bool {
			return agent == vendors.AgentGrok
		})
	}
	for _, selected := range selectedReviewers {
		reviewer = selected
		var stdout, stderr bytes.Buffer
		if code := runCLI(&stdout, &stderr, []string{"review", "codex:session-1", "--with", selected}); code != 0 {
			t.Fatalf("reviewer = %q, code = %d, stderr = %q", selected, code, stderr.String())
		}
		if got := stdout.String(); got != "Success: started "+selected+" review for session codex:session-1\n" {
			t.Fatalf("reviewer = %q, stdout = %q", selected, got)
		}
	}
}

func TestRunReviewStatusReturnsResultWithoutStartingReview(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/reviews" || r.URL.Query().Get("agent") != "codex" || r.URL.Query().Get("id") != "session-1" {
			t.Fatalf("request = %s %s", r.Method, r.URL.String())
		}
		io.WriteString(w, `{"status":"completed","result":"Found a race"}`)
	}))
	defer server.Close()
	writeTestRuntime(t, server.URL, "secret")

	var stdout, stderr bytes.Buffer
	if code := runCLI(&stdout, &stderr, []string{"review", "status", "codex:session-1"}); code != 0 || stdout.String() != "{\"status\":\"completed\",\"result\":\"Found a race\"}\n" {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := runCLI(&stdout, &stderr, []string{"review", "status", "--help"}); code != 0 || stdout.String() != reviewStatusUsage+"\n" {
		t.Fatalf("help code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

func TestRunReviewRejectsInvalidArguments(t *testing.T) {
	for _, args := range [][]string{
		{"review"},
		{"review", "session-1"},
		{"review", "session-1", "--with", "codex"},
		{"review", "codex:session-1", "--with"},
		{"review", "codex:session-1", "--with", "invalid"},
		{"review", "codex:session-1", "--with", "codex", "extra"},
	} {
		var stdout, stderr bytes.Buffer
		if code := runCLI(&stdout, &stderr, args); code != 1 || !strings.HasPrefix(stderr.String(), "Error: ") {
			t.Fatalf("args = %#v, code = %d, stderr = %q", args, code, stderr.String())
		}
	}
}

func TestRunReviewReportsAPIError(t *testing.T) {
	for _, message := range []string{
		"reviewer is not installed or supported",
		"session not found",
		"review already running",
	} {
		t.Run(message, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, message, http.StatusConflict)
			}))
			defer server.Close()
			writeTestRuntime(t, server.URL, "secret")

			var stdout, stderr bytes.Buffer
			if code := runCLI(&stdout, &stderr, []string{"review", "codex:session-1", "--with", "codex"}); code != 1 {
				t.Fatalf("code = %d", code)
			}
			if got := stderr.String(); got != "Error: "+message+"\n" {
				t.Fatalf("stderr = %q", got)
			}
		})
	}
}

func TestRunCLIReportsServerErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "session not found", http.StatusNotFound)
	}))
	defer server.Close()
	writeTestRuntime(t, server.URL, "secret")

	var stdout, stderr bytes.Buffer
	if code := runCLI(&stdout, &stderr, []string{"handoff", "codex:missing"}); code != 1 {
		t.Fatalf("code = %d", code)
	}
	if got := stderr.String(); !strings.Contains(got, "Error: session not found") {
		t.Fatalf("stderr = %q", got)
	}
}

func TestHandleHandoffAndSendUseCanonicalSession(t *testing.T) {
	name := "Test"
	found := &session.Session{Agent: "codex", ID: "session-1", Name: &name, WorkingDirectory: "/workspace"}
	getSession := func(_ context.Context, agent, id string) (*session.Session, error) {
		if agent != found.Agent || id != found.ID {
			t.Fatalf("identity = %q/%q", agent, id)
		}
		return found, nil
	}

	response := httptest.NewRecorder()
	handleHandoff(response, httptest.NewRequest(http.MethodGet, "/api/handoff?agent=codex&id=session-1", nil), getSession)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "# Handoff — Test") {
		t.Fatalf("handoff response = %d %q", response.Code, response.Body.String())
	}

	home := t.TempDir()
	t.Setenv("COSLASH_HOME", home)
	store := settings.Open()
	var launched []string
	open := func(_ context.Context, terminal, agent, cwd, sessionID, mode, handoff, prompt string) error {
		launched = []string{terminal, agent, cwd, sessionID, mode, handoff, prompt}
		return nil
	}
	response = httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/send?agent=codex&id=session-1&to=claude", strings.NewReader("fix it"))
	handleSend(response, request, store, getSession, func(string) bool { return true }, open, nil)
	if response.Code != http.StatusNoContent {
		t.Fatalf("send response = %d %q", response.Code, response.Body.String())
	}
	if len(launched) != 7 || launched[1] != "claude" || launched[2] != "/workspace" ||
		launched[4] != launch.NewSession || !strings.Contains(launched[5], "# Handoff — Test") || launched[6] != "fix it" {
		t.Fatalf("launch = %#v", launched)
	}
}

func TestHandleSendUsesHeadlessForTaskAndReturnsResult(t *testing.T) {
	t.Setenv("COSLASH_HOME", t.TempDir())
	workingDirectory := t.TempDir()
	getSession := func(context.Context, string, string) (*session.Session, error) {
		return &session.Session{Agent: "codex", ID: "session-1", WorkingDirectory: workingDirectory}, nil
	}
	called, opened := false, false
	headless := func(_ context.Context, target, cwd, handoff, task, access string) (launch.SendResult, error) {
		called = true
		if target != vendors.AgentClaude || cwd != workingDirectory || task != "fix it" || access != "read-only" || handoff == "" {
			t.Fatalf("headless arguments = %q %q %q %q %q", target, cwd, handoff, task, access)
		}
		return launch.SendResult{Output: "Findings", SessionID: "01234567-89ab-4def-8123-456789abcdef"}, nil
	}
	open := func(context.Context, string, string, string, string, string, string, string) error {
		opened = true
		return nil
	}
	startedAt := time.Now()
	response := &sendDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	request := httptest.NewRequest(http.MethodPost, "/api/send?agent=codex&id=session-1&to=claude", strings.NewReader("fix it"))
	handleSend(response, request, settings.Open(), getSession, func(string) bool { return true }, open, headless)
	var result launch.SendResult
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil || result.Output != "Findings" || result.SessionID == "" || !called || opened {
		t.Fatalf("response=%d body=%q headless=%t terminal=%t", response.Code, response.Body.String(), called, opened)
	}
	if response.writeDeadline.Before(startedAt.Add(headlessSendResponseTimeout - time.Second)) {
		t.Fatalf("response deadline = %v; want at least %v", response.writeDeadline, startedAt.Add(headlessSendResponseTimeout-time.Second))
	}

	called, opened = false, false
	response = &sendDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	request = httptest.NewRequest(http.MethodPost, "/api/send?agent=codex&id=session-1&to=claude&access=workspace-write", strings.NewReader("fix it"))
	handleSend(response, request, settings.Open(), getSession, func(string) bool { return true }, open,
		func(_ context.Context, _, _, _, _, access string) (launch.SendResult, error) {
			if access != "workspace-write" {
				t.Fatalf("access = %q", access)
			}
			called = true
			return launch.SendResult{Output: "Findings"}, nil
		})
	if response.Code != http.StatusOK || !called || opened {
		t.Fatalf("workspace-write response=%d headless=%t terminal=%t", response.Code, called, opened)
	}

	called, opened = false, false
	response = &sendDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	request = httptest.NewRequest(http.MethodPost, "/api/send?agent=codex&id=session-1&to=claude&access=admin", strings.NewReader("fix it"))
	handleSend(response, request, settings.Open(), getSession, func(string) bool { return true }, open, headless)
	if response.Code != http.StatusBadRequest || called || opened {
		t.Fatalf("invalid access response=%d headless=%t terminal=%t", response.Code, called, opened)
	}

	response = &sendDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	request = httptest.NewRequest(http.MethodPost, "/api/send?agent=codex&id=session-1&to=claude", nil)
	handleSend(response, request, settings.Open(), getSession, func(string) bool { return true }, open, headless)
	if response.Code != http.StatusBadRequest || called || opened {
		t.Fatalf("empty task response=%d headless=%t terminal=%t", response.Code, called, opened)
	}

	response = &sendDeadlineRecorder{ResponseRecorder: httptest.NewRecorder(), deadlineErr: http.ErrNotSupported}
	request = httptest.NewRequest(http.MethodPost, "/api/send?agent=codex&id=session-1&to=claude", strings.NewReader("fix it"))
	handleSend(response, request, settings.Open(), getSession, func(string) bool { return true }, open, headless)
	if response.Code != http.StatusInternalServerError || called || opened {
		t.Fatalf("deadline failure response=%d headless=%t terminal=%t", response.Code, called, opened)
	}
}

type sendDeadlineRecorder struct {
	*httptest.ResponseRecorder
	writeDeadline time.Time
	deadlineErr   error
}

func (w *sendDeadlineRecorder) SetWriteDeadline(deadline time.Time) error {
	w.writeDeadline = deadline
	return w.deadlineErr
}

func TestHandleSendCursorCopiesValidatedHandoffBeforeLaunch(t *testing.T) {
	t.Setenv("COSLASH_HOME", t.TempDir())
	workingDirectory := t.TempDir()
	previous := writeCursorClipboard
	defer func() { writeCursorClipboard = previous }()
	copied := ""
	writeCursorClipboard = func(_ context.Context, value string) error { copied = value; return nil }
	launched := false
	getSession := func(context.Context, string, string) (*session.Session, error) {
		return &session.Session{Agent: "opencode", ID: "session-1", WorkingDirectory: workingDirectory}, nil
	}
	open := func(context.Context, string, string, string, string, string, string, string) error {
		if copied == "" {
			t.Fatal("Cursor launched before handoff was copied")
		}
		launched = true
		return nil
	}
	for _, available := range []bool{false, true} {
		copied, launched = "", false
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/api/send?agent=opencode&id=session-1&to=cursor", strings.NewReader("fix it"))
		handleSend(response, request, settings.Open(), getSession, func(string) bool { return available }, open, nil)
		if !available {
			if response.Code != http.StatusBadRequest || copied != "" || launched {
				t.Fatalf("unavailable response=%d copied=%q launched=%t", response.Code, copied, launched)
			}
			continue
		}
		if response.Code != http.StatusNoContent || !launched || !strings.Contains(copied, "User task:\nfix it") {
			t.Fatalf("response=%d copied=%q launched=%t", response.Code, copied, launched)
		}
	}
	workingDirectory = "/missing"
	copied, launched = "", false
	response := httptest.NewRecorder()
	handleSend(response, httptest.NewRequest(http.MethodPost, "/api/send?agent=opencode&id=session-1&to=cursor", nil), settings.Open(), getSession, func(string) bool { return true }, open, nil)
	if response.Code != http.StatusConflict || copied != "" || launched {
		t.Fatalf("missing directory response=%d copied=%q launched=%t", response.Code, copied, launched)
	}
	workingDirectory = t.TempDir()
	writeCursorClipboard = func(context.Context, string) error { return errors.New("clipboard unavailable") }
	launched = false
	response = httptest.NewRecorder()
	handleSend(response, httptest.NewRequest(http.MethodPost, "/api/send?agent=opencode&id=session-1&to=cursor", nil), settings.Open(), getSession, func(string) bool { return true }, open, nil)
	if response.Code != http.StatusInternalServerError || launched {
		t.Fatalf("clipboard failure response=%d launched=%t", response.Code, launched)
	}
	writeCursorClipboard = func(_ context.Context, value string) error { copied = value; return nil }
	copied = ""
	response = httptest.NewRecorder()
	handleSend(response, httptest.NewRequest(http.MethodPost, "/api/send?agent=opencode&id=session-1&to=cursor", nil), settings.Open(), getSession, func(string) bool { return true },
		func(context.Context, string, string, string, string, string, string, string) error {
			return errors.New("terminal unavailable")
		}, nil)
	if response.Code != http.StatusInternalServerError || copied == "" || !strings.Contains(response.Body.String(), "handoff remains on the clipboard") {
		t.Fatalf("launch failure response=%d copied=%q body=%q", response.Code, copied, response.Body.String())
	}
}

func TestHandleSendCursorCancelsClipboardBeforeLaunch(t *testing.T) {
	t.Setenv("COSLASH_HOME", t.TempDir())
	previous := writeCursorClipboard
	t.Cleanup(func() { writeCursorClipboard = previous })
	entered := make(chan struct{})
	writeCursorClipboard = func(ctx context.Context, _ string) error {
		close(entered)
		<-ctx.Done()
		return ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request := httptest.NewRequest(http.MethodPost, "/api/send?agent=opencode&id=session-1&to=cursor", nil).WithContext(ctx)
	response := httptest.NewRecorder()
	workingDirectory := t.TempDir()
	launched := false
	done := make(chan struct{})
	go func() {
		defer close(done)
		handleSend(response, request, settings.Open(),
			func(context.Context, string, string) (*session.Session, error) {
				return &session.Session{Agent: "opencode", ID: "session-1", WorkingDirectory: workingDirectory}, nil
			},
			func(string) bool { return true },
			func(context.Context, string, string, string, string, string, string, string) error {
				launched = true
				return nil
			}, nil)
	}()
	select {
	case <-entered:
	case <-done:
		t.Fatal("send returned before starting clipboard copy")
	}
	cancel()
	<-done
	if launched || response.Code == http.StatusNoContent {
		t.Fatalf("canceled send launched=%t response=%d", launched, response.Code)
	}
}

func TestHandleSendDoesNotLaunchAfterRequestCancellation(t *testing.T) {
	name := "Test"
	found := &session.Session{Agent: "codex", ID: "session-1", Name: &name, WorkingDirectory: "/workspace"}
	home := t.TempDir()
	t.Setenv("COSLASH_HOME", home)
	store := settings.Open()
	launched := false
	open := func(context.Context, string, string, string, string, string, string, string) error {
		launched = true
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	request := httptest.NewRequest(http.MethodPost, "/api/send?agent=codex&id=session-1&to=claude", nil).WithContext(ctx)
	response := httptest.NewRecorder()
	handleSend(response, request, store, func(context.Context, string, string) (*session.Session, error) {
		return found, nil
	}, func(string) bool { return true }, open, nil)
	if launched {
		t.Fatal("canceled request launched an agent")
	}
}

type unavailableWorkingDirectoryError struct{}

func (unavailableWorkingDirectoryError) Error() string {
	return "launch: working directory is unavailable"
}

func (unavailableWorkingDirectoryError) Is(target error) bool {
	return target.Error() == "launch: working directory is unavailable"
}

func TestHandleSendReportsUnavailableWorkingDirectory(t *testing.T) {
	t.Setenv("COSLASH_HOME", t.TempDir())
	response := httptest.NewRecorder()
	handleSend(
		response,
		httptest.NewRequest(http.MethodPost, "/api/send?agent=codex&id=session-1&to=claude", nil),
		settings.Open(),
		func(context.Context, string, string) (*session.Session, error) {
			return &session.Session{Agent: "codex", ID: "session-1", WorkingDirectory: "/missing"}, nil
		},
		func(string) bool { return true },
		func(context.Context, string, string, string, string, string, string, string) error {
			return unavailableWorkingDirectoryError{}
		},
		nil)
	var body struct{ Code, Error string }
	if response.Code != http.StatusConflict || json.Unmarshal(response.Body.Bytes(), &body) != nil || body.Code != "working_directory_unavailable" || body.Error != "Session working directory is unavailable." {
		t.Fatalf("response = %d %q", response.Code, response.Body.String())
	}
}

func TestHandleSendRejectsUnavailableTarget(t *testing.T) {
	t.Setenv("COSLASH_HOME", t.TempDir())
	launched := false
	response := httptest.NewRecorder()
	handleSend(
		response,
		httptest.NewRequest(http.MethodPost, "/api/send?id=session-1&to=codex", nil),
		settings.Open(),
		func(context.Context, string, string) (*session.Session, error) {
			return &session.Session{Agent: "claude", ID: "session-1", WorkingDirectory: "/workspace"}, nil
		},
		func(string) bool { return false },
		func(context.Context, string, string, string, string, string, string, string) error {
			launched = true
			return nil
		},
		nil)
	if response.Code != http.StatusBadRequest || response.Body.String() != "target is not installed or supported\n" || launched {
		t.Fatalf("response = %d %q, launched = %v", response.Code, response.Body.String(), launched)
	}
}

func TestHandleSendRejectsOversizedGeneratedHandoff(t *testing.T) {
	prompt := strings.Repeat("x", launch.MaxHandoffBytes)
	found := &session.Session{
		Agent: "codex", ID: "session-1", WorkingDirectory: "/workspace",
		SessionDetails: session.SessionDetails{FirstPrompt: &prompt},
	}
	t.Setenv("COSLASH_HOME", t.TempDir())
	launched := false
	response := httptest.NewRecorder()
	handleSend(
		response,
		httptest.NewRequest(http.MethodPost, "/api/send?agent=codex&id=session-1&to=claude", nil),
		settings.Open(),
		func(context.Context, string, string) (*session.Session, error) { return found, nil },
		func(string) bool { return true },
		func(context.Context, string, string, string, string, string, string, string) error {
			launched = true
			return nil
		},
		nil)
	if response.Code != http.StatusRequestEntityTooLarge || launched {
		t.Fatalf("response = %d %q, launched = %v", response.Code, response.Body.String(), launched)
	}
}

func TestHandleSendHidesInvalidSettingsDetails(t *testing.T) {
	home := t.TempDir()
	t.Setenv("COSLASH_HOME", home)
	if err := os.WriteFile(home+"/settings.json", []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	handleSend(
		response,
		httptest.NewRequest(http.MethodPost, "/api/send?id=session-1&to=claude", nil),
		settings.Open(),
		func(context.Context, string, string) (*session.Session, error) {
			t.Fatal("loaded session with invalid settings")
			return nil, nil
		},
		func(string) bool { return true },
		func(context.Context, string, string, string, string, string, string, string) error { return nil },
		nil)
	want := "settings are invalid; open Settings to repair them\n"
	if response.Code != http.StatusConflict || response.Body.String() != want {
		t.Fatalf("response = %d %q, want %d %q", response.Code, response.Body.String(), http.StatusConflict, want)
	}
}

func TestCanonicalSessionUsesListedNameAndSynthesis(t *testing.T) {
	name := "Resolved name"
	value := &session.Session{ID: "session-1", Name: &name, LastActivityTime: 42}
	mgr := synthesis.NewManager(nil, nil)
	found, err := canonicalSession(t.Context(), "codex", "session-1", mgr, func(_ context.Context, agent, id string) (*session.Session, error) {
		if agent != "codex" || id != "session-1" {
			t.Fatalf("load = %q/%q", agent, id)
		}
		return value, nil
	})
	if err != nil || found == nil || found.Name == nil || *found.Name != name {
		t.Fatalf("session = %#v, err = %v", found, err)
	}
}

func writeTestRuntime(t *testing.T, baseURL, token string) {
	t.Helper()
	t.Setenv("COSLASH_HOME", t.TempDir())
	lock, err := acquireRuntimeLock()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
	if err := writeToken(token); err != nil {
		t.Fatal(err)
	}
	if err := writeRuntime(baseURL); err != nil {
		t.Fatal(err)
	}
	ready, err := acquireRuntimeReadiness()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ready.Close() })
}
