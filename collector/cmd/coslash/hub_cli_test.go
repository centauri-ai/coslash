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
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/centauri-ai/coslash/collector/internal/hubclient"
)

func TestHubCLIDeviceLoginCallConfirmationAndResult(t *testing.T) {
	var devicePolls atomic.Int32
	var actionPolls atomic.Int32
	var toolRetries atomic.Int32
	var searchCalls atomic.Int32
	var endpoint string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveTestHubMetadata(w, r, endpoint) {
			return
		}
		switch r.URL.Path {
		case "/oauth/register":
			var body struct {
				Name      string   `json:"client_name"`
				Redirects []string `json:"redirect_uris"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Name != "coSlash Local CLI" || len(body.Redirects) != 1 {
				http.Error(w, "bad registration", http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"client_id": "client_test"})
		case "/oauth/device_authorization":
			if err := r.ParseForm(); err != nil || r.Form.Get("client_id") != "client_test" || r.Form.Get("resource") != endpoint || r.Form.Get("scope") != "hub:read hub:write hub:share hub:admin" {
				http.Error(w, "bad device request", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device_code": "device_secret", "user_code": "ABCD-EFGH", "verification_uri": serverOrigin(r) + "/agents/activate",
				"verification_uri_complete": serverOrigin(r) + "/agents/activate?user_code=ABCD-EFGH", "expires_in": 60, "interval": 1,
			})
		case "/oauth/token":
			if err := r.ParseForm(); err != nil {
				http.Error(w, "bad token request", http.StatusBadRequest)
				return
			}
			if r.Form.Get("grant_type") != hubAgentDeviceGrant || r.Form.Get("resource") != endpoint {
				http.Error(w, "unexpected token request", http.StatusBadRequest)
				return
			}
			if devicePolls.Add(1) == 1 {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "authorization_pending"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "access_secret", "token_type": "Bearer", "expires_in": 3600,
			})
		case "/mcp":
			if r.Header.Get("Authorization") != "Bearer access_secret" {
				http.Error(w, "missing bearer", http.StatusUnauthorized)
				return
			}
			var request struct {
				ID     int    `json:"id"`
				Method string `json:"method"`
				Params struct {
					Name      string          `json:"name"`
					Arguments json.RawMessage `json:"arguments"`
				} `json:"params"`
			}
			if json.NewDecoder(r.Body).Decode(&request) != nil {
				http.Error(w, "bad MCP request", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			switch request.Method {
			case "tools/list":
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"tools":[{"name":"coslash_delete_sessions","title":"Delete sessions","inputSchema":{"type":"object"},"annotations":{"destructiveHint":true}}]}}`, request.ID)
			case "tools/call":
				switch request.Params.Name {
				case "coslash_search_sessions", "coslash_list_sessions":
					want := map[string]any{"query": "retry backoff", "limit": 5.0, "space": "me"}
					if request.Params.Name == "coslash_list_sessions" {
						want = map[string]any{"agent": "codex", "repo": "team/api", "limit": 3.0}
					}
					var args map[string]any
					if json.Unmarshal(request.Params.Arguments, &args) != nil || !reflect.DeepEqual(args, want) {
						http.Error(w, "bad session query", http.StatusBadRequest)
						return
					}
					searchCalls.Add(1)
					writeTestRPC(w, request.ID, map[string]any{"structuredContent": map[string]any{"items": []any{}, "next_cursor": nil}})
				case "coslash_get_handoff":
					var args map[string]any
					if json.Unmarshal(request.Params.Arguments, &args) != nil || !reflect.DeepEqual(args, map[string]any{"id": "ses_1", "space": "org:team"}) {
						http.Error(w, "bad handoff request", http.StatusBadRequest)
						return
					}
					writeTestRPC(w, request.ID, map[string]any{"structuredContent": map[string]any{"handoff": "# Handoff\x1b[31m\u202e\n\n- step \U0001F469\u200d\U0001F4BB\n", "untrusted": true}})
				case "coslash_delete_sessions":
					if toolRetries.Add(1) == 1 {
						result := map[string]any{"isError": true, "structuredContent": map[string]any{"error": map[string]any{
							"code": "CONFIRMATION_REQUIRED", "message": "Approval required", "approve_url": serverOrigin(r) + "/approve/pa_test",
							"action_id": "pa_test", "expires_in_s": 30,
						}}}
						writeTestRPC(w, request.ID, result)
						return
					}
					var args map[string]any
					_ = json.Unmarshal(request.Params.Arguments, &args)
					if args["session_ids"] == nil {
						http.Error(w, "missing call arguments", http.StatusBadRequest)
						return
					}
					writeTestRPC(w, request.ID, map[string]any{"structuredContent": map[string]any{"deleted": 1}})
				case "coslash_get_action":
					state := "pending"
					if actionPolls.Add(1) > 1 {
						state = "approved"
					}
					writeTestRPC(w, request.ID, map[string]any{"structuredContent": map[string]any{"action_id": "pa_test", "state": state}})
				default:
					http.Error(w, "unexpected tool", http.StatusBadRequest)
				}
			default:
				http.Error(w, "unexpected method", http.StatusBadRequest)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	endpoint = server.URL + "/mcp"
	store, lockPath := newTestHubStore(t)
	var output bytes.Buffer
	cli := newTestHubCLI(&output, store, server.Client(), lockPath)
	cli.sleep = func(context.Context, time.Duration) error { return nil }

	if err := cli.run(context.Background(), []string{"login", "--hub", endpoint,
		"--scope", "hub:read", "--scope", "hub:write", "--scope", "hub:share", "--scope", "hub:admin"}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"tools"},
		{"search", "retry", "--limit", "5", "backoff", "--space", "me"},
		{"sessions", "--agent", "codex", "--repo", "team/api", "--limit", "3"},
		{"handoff", "ses_1", "--space", "org:team"},
		{"call", "coslash_delete_sessions", `{"session_ids":["synthetic-session"]}`},
	} {
		if err := cli.run(context.Background(), args); err != nil {
			t.Fatalf("%q: %v", args, err)
		}
	}
	if devicePolls.Load() != 2 || actionPolls.Load() != 2 || toolRetries.Load() != 2 || searchCalls.Load() != 2 {
		t.Fatalf("poll/call counts = device %d, action %d, call %d, search %d", devicePolls.Load(), actionPolls.Load(), toolRetries.Load(), searchCalls.Load())
	}
	for _, expected := range []string{
		"Open " + server.URL + "/agents/activate?user_code=ABCD-EFGH",
		`"title": "Delete sessions"`, `"inputSchema"`, `"destructiveHint": true`, "# Handoff[31m\n\n- step \U0001F469\u200d\U0001F4BB\n",
		`"items"`,
		"Human approval required. Open " + server.URL + "/approve/pa_test", `"deleted": 1`, "did not issue a refresh token",
	} {
		if !strings.Contains(output.String(), expected) {
			t.Errorf("CLI output missing %q: %s", expected, output.String())
		}
	}
	if strings.Contains(output.String(), "access_secret") || strings.ContainsAny(output.String(), "\x1b\u202e") {
		t.Fatalf("CLI printed an OAuth token: %s", output.String())
	}
	if credential := storedTestHubCredential(t, store); credential.AccessToken != "access_secret" || credential.RefreshToken != "" || credential.ClientID != "client_test" {
		t.Fatalf("stored Hub agent credentials are incomplete: %+v", credential)
	}
}

func TestHubCLILogoutRevokesAndDeletesAgentCredentials(t *testing.T) {
	var endpoint string
	var revoked atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveTestHubMetadata(w, r, endpoint) {
			return
		}
		switch r.URL.Path {
		case "/oauth/revoke":
			if err := r.ParseForm(); err != nil || r.Form.Get("client_id") != "client_test" || r.Form.Get("token") != "refresh_secret" {
				http.Error(w, "unexpected revoke request", http.StatusBadRequest)
				return
			}
			revoked.Store(true)
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	endpoint = server.URL + "/mcp"
	store, lockPath := newTestHubStore(t)
	credential := testHubCredential(endpoint, server.URL, time.Now().Add(time.Hour))
	credential.RefreshToken = "refresh_secret"
	saveTestHubCredential(t, store, credential)
	var output bytes.Buffer
	if err := newTestHubCLI(&output, store, server.Client(), lockPath).run(context.Background(), []string{"logout"}); err != nil {
		t.Fatal(err)
	}
	if !revoked.Load() || !strings.Contains(output.String(), "Hub credentials removed") {
		t.Fatalf("logout did not revoke and report completion: revoked=%t output=%q", revoked.Load(), output.String())
	}
	if _, err := store.Load(context.Background()); !errors.Is(err, hubclient.ErrNotPaired) {
		t.Fatalf("Hub credentials remain after logout: %v", err)
	}
}

func TestHubCLILogoutRemovesUnreadableCredential(t *testing.T) {
	store, lockPath := newTestHubStore(t)
	if err := store.Save(context.Background(), `{"access_token":"truncated`); err != nil {
		t.Fatal(err)
	}
	err := newTestHubCLI(io.Discard, store, nil, lockPath).logout(context.Background())
	if err == nil || !strings.Contains(err.Error(), "revoke this client in Hub settings") {
		t.Fatalf("logout unreadable credential = %v", err)
	}
	if _, err := store.Load(context.Background()); !errors.Is(err, hubclient.ErrNotPaired) {
		t.Fatalf("local credential remains after logout: %v", err)
	}
}

func TestHubCLIRefreshesAndPersistsRotatedTokens(t *testing.T) {
	// Only the refreshed access token is valid, so the request must use it.
	fixture := newRotatingHubFixture(t, "access_unused", "refresh_old")
	store, lockPath := newTestHubStore(t)
	saveTestHubCredential(t, store, testHubCredential(fixture.endpoint, fixture.server.URL, time.Now().Add(-time.Second)))
	if _, err := newTestHubCLI(io.Discard, store, fixture.server.Client(), lockPath).mcpRequest(context.Background(), "ping", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if fixture.refreshCount() != 1 {
		t.Fatalf("refresh calls = %d, want 1", fixture.refreshCount())
	}
	if updated := storedTestHubCredential(t, store); updated.AccessToken != "access_1" || updated.RefreshToken != "refresh_1" {
		t.Fatalf("rotated credentials were not persisted: %+v", updated)
	}
}

func TestHubCLIURLAndToolValidation(t *testing.T) {
	for _, raw := range []string{"http://example.com/mcp", "https://example.com/", "https://user:pass@example.com/mcp", "https://example.com/mcp?token=x"} {
		if _, err := validateHubURL(raw); err == nil {
			t.Errorf("accepted Hub URL %q", raw)
		}
	}
	if _, err := validateHubURL("http://127.0.0.1:8000/mcp"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"coslash_delete_sessions", "coslash_get_action"} {
		if !validHubToolName(name) {
			t.Errorf("rejected tool %q", name)
		}
	}
	for _, name := range []string{"coslash.search", "other_tool", "coslash_", "coslash_delete_sessions;echo"} {
		if validHubToolName(name) {
			t.Errorf("accepted tool %q", name)
		}
	}
	if _, err := parseHubLoginArgs([]string{"--hub", "https://example.com/mcp"}); err != nil {
		t.Fatal(err)
	}
	if _, err := parseHubLoginArgs([]string{"--hub", "https://example.com"}); err == nil {
		t.Fatal("accepted Hub origin without /mcp")
	}
}

func TestHubLoginScopesDefaultAndValidation(t *testing.T) {
	defaults, err := parseHubLoginArgs(nil)
	if err != nil || defaults.HubURL != "https://hub.coslash.io/mcp" || strings.Join(defaults.Scopes, " ") != "hub:read" {
		t.Fatalf("default login options = %+v, %v", defaults, err)
	}
	requested, err := parseHubLoginArgs([]string{"--scope", "hub:read", "--scope", "hub:share", "--hub", "http://127.0.0.1:18380/mcp"})
	if err != nil || requested.HubURL != "http://127.0.0.1:18380/mcp" || strings.Join(requested.Scopes, " ") != "hub:read hub:share" {
		t.Fatalf("explicit login options = %+v, %v", requested, err)
	}
	for _, args := range [][]string{
		{"--scope", "hub:ask"},
		{"--scope", "mcp:read"},
		{"--scope", "hub:share", "--scope", "hub:share"},
		{"--scope"},
		{"--other", "value"},
	} {
		if _, err := parseHubLoginArgs(args); err == nil {
			t.Errorf("accepted invalid login arguments %q", args)
		}
	}
	cli := &hubAgentCLI{}
	for _, args := range [][]string{
		{"search"}, {"search", "x", "--agent", "codex"}, {"search", "x", "--repo", "team/api"}, {"sessions", "auth"}, {"sessions", "--limit", "0"}, {"sessions", "--space"},
		{"handoff"}, {"handoff", "a", "b"}, {"tools", "--json"}, {"call", "coslash_get_action", "--json", "{}"},
	} {
		if err := cli.run(context.Background(), args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}

func TestHubAgentCredentialStoreUsesIsolatedServiceAndLinuxFile(t *testing.T) {
	mac, ok := hubAgentCredentialStore("darwin").(hubclient.SealedFileCredentialStore)
	if !ok || filepath.Base(mac.Path) != "agent-access.enc" {
		t.Fatalf("macOS Hub agent credential store = %#v", mac)
	}
	macKeychain, ok := mac.Keychain.(hubclient.OSKeychain)
	if !ok || macKeychain.Service != hubAgentKeychainService || macKeychain.Service == "ai.coslash.hub-device" {
		t.Fatalf("macOS Hub agent keychain = %#v", mac.Keychain)
	}
	linux, ok := hubAgentCredentialStore("linux").(hubclient.FileCredentialStore)
	if !ok || filepath.Base(linux.Path) != "agent-access" || strings.Contains(linux.Path, "hub-device") {
		t.Fatalf("Linux Hub agent credential store = %#v", linux)
	}
}

func serverOrigin(r *http.Request) string {
	return "http://" + r.Host
}

func serveTestHubMetadata(w http.ResponseWriter, r *http.Request, endpoint string) bool {
	origin := serverOrigin(r)
	switch r.URL.Path {
	case "/.well-known/oauth-protected-resource/mcp":
		_ = json.NewEncoder(w).Encode(map[string]any{"resource": endpoint, "authorization_servers": []string{origin}})
	case "/.well-known/oauth-authorization-server":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": origin, "registration_endpoint": origin + "/oauth/register",
			"device_authorization_endpoint": origin + "/oauth/device_authorization",
			"token_endpoint":                origin + "/oauth/token", "revocation_endpoint": origin + "/oauth/revoke",
		})
	default:
		return false
	}
	return true
}

func writeTestRPC(w http.ResponseWriter, id int, result any) {
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func TestHubGrantedScopePersistence(t *testing.T) {
	t.Run("login uses server grant or requested scopes when omitted", func(t *testing.T) {
		for _, test := range []struct {
			grant *string
			want  string
		}{
			{ptr("hub:read"), "hub:read"},
			{ptr(""), ""},
			{nil, "hub:read hub:write"},
		} {
			fixture := newLoginHubFixture(t)
			fixture.scope = test.grant
			store, lockPath := newTestHubStore(t)
			cli := newTestHubCLI(io.Discard, store, fixture.server.Client(), lockPath)
			if err := cli.login(context.Background(), fixture.endpoint, "hub:read hub:write"); err != nil {
				t.Fatal(err)
			}
			stored, err := cli.loadCredential(context.Background())
			if err != nil || stored.Scope == nil || *stored.Scope != test.want {
				t.Fatalf("grant %v stored as %v, %v; want %q", test.grant, stored.Scope, err, test.want)
			}
		}
	})
	t.Run("a credential without scope stays unknown", func(t *testing.T) {
		store, lockPath := newTestHubStore(t)
		if err := store.Save(context.Background(), `{"hub_url":"http://127.0.0.1:1/mcp","issuer":"http://127.0.0.1:1","client_id":"client_test","access_token":"access","expires_at":"2099-01-01T00:00:00Z"}`); err != nil {
			t.Fatal(err)
		}
		cli := newTestHubCLI(io.Discard, store, nil, lockPath)
		stored, err := cli.loadCredential(context.Background())
		if err != nil || stored.Scope != nil {
			t.Fatalf("legacy credential scope = %v, %v", stored.Scope, err)
		}
		if err := cli.withCredentialLock(context.Background(), func(ctx context.Context, _ *os.File) error {
			return cli.saveCredentialInTransaction(ctx, stored)
		}); err != nil {
			t.Fatal(err)
		}
		if raw, _ := store.Load(context.Background()); strings.Contains(raw, `"scope"`) {
			t.Fatalf("round trip added a scope: %s", raw)
		}
	})
	for _, test := range []struct {
		name          string
		before, grant *string
		want          *string
	}{
		{"refresh replaces the grant", ptr("hub:read hub:write"), ptr("hub:read"), ptr("hub:read")},
		{"refresh records an empty grant", ptr("hub:read"), ptr(""), ptr("")},
		{"refresh without scope keeps the known grant", ptr("hub:read"), nil, ptr("hub:read")},
		{"refresh without scope keeps an empty grant", ptr(""), nil, ptr("")},
		{"refresh without scope keeps unknown", nil, nil, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newRotatingHubFixture(t, "access_old", "refresh_old")
			fixture.scope = test.grant
			store, lockPath := newTestHubStore(t)
			credential := testHubCredential(fixture.endpoint, fixture.server.URL, time.Now().Add(-time.Minute))
			credential.Scope = test.before
			saveTestHubCredential(t, store, credential)
			cli := newTestHubCLI(io.Discard, store, fixture.server.Client(), lockPath)
			if _, err := cli.mcpRequest(context.Background(), "ping", map[string]any{}); err != nil {
				t.Fatal(err)
			}
			stored := storedTestHubCredential(t, store)
			if (stored.Scope == nil) != (test.want == nil) || stored.Scope != nil && *stored.Scope != *test.want {
				t.Fatalf("scope after refresh = %v, want %v", stored.Scope, test.want)
			}
		})
	}
}
