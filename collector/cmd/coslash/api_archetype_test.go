package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/centauri-ai/coslash/collector/internal/archetype"
	"github.com/centauri-ai/coslash/collector/internal/httpsec"
	"github.com/centauri-ai/coslash/collector/internal/remote"
	"github.com/centauri-ai/coslash/collector/internal/session"
	"github.com/centauri-ai/coslash/collector/internal/settings"
)

func stubSessions(t *testing.T, list func() []*session.Session) {
	old := listSessions
	t.Cleanup(func() { listSessions = old })
	listSessions = func(context.Context, int64) ([]*session.Session, error) { return list(), nil }
}
func getArchetype(t *testing.T, h http.Handler) (archetypeResponse, string) {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/insights/archetype", nil))
	var response archetypeResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	return response, w.Body.String()
}
func TestArchetypeGuardMethodsAndRevisionCache(t *testing.T) {
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	value := &session.Session{Agent: "claude", ID: "session", DetailRevision: "first", SessionDetails: session.SessionDetails{Digest: []session.DigestEntry{{Turn: 1, Category: "first_prompt", Description: "SECRET prompt path /private/foo", Time: now.Add(-10 * time.Minute).UnixMilli()}, {Turn: 1, Category: "recap", Description: "SECRET reply", Time: now.Add(-5 * time.Minute).UnixMilli()}}, Commands: []string{"echo SECRET command"}}}
	stubSessions(t, func() []*session.Session { return []*session.Session{value} })
	handler := newArchetypeHandler(nil, nil)
	handler.now = func() time.Time { return now }
	mux := http.NewServeMux()
	mux.Handle("GET /api/insights/archetype", handler)
	guard := httpsec.Guard{Addr: "127.0.0.1:8787", Token: "test-token"}
	server := guard.Wrap(mux)
	request := func(method, query, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1:8787/api/insights/archetype"+query, nil)
		if token != "" {
			r.Header.Set("X-Coslash-Token", token)
		}
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		return w
	}
	if r := request("GET", "", ""); r.Code != http.StatusUnauthorized {
		t.Fatal(r.Code)
	}
	if r := request("POST", "", "test-token"); r.Code != http.StatusMethodNotAllowed {
		t.Fatal(r.Code)
	}
	if r := request("GET", "?window=nope", "test-token"); r.Code != http.StatusBadRequest {
		t.Fatal(r.Code)
	}
	first := request("GET", "", "test-token")
	if first.Code != 200 {
		t.Fatal(first.Code, first.Body.String())
	}
	if strings.Contains(first.Body.String(), "SECRET") {
		t.Fatal("endpoint leaked transcript text")
	}
	var response archetypeResponse
	if err := json.Unmarshal(first.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Coverage.Kept != 1 || response.Groups["all"].Metrics["editedTested"] != nil {
		t.Fatal(response)
	}
	key := handler.key
	if second := request("GET", "", "test-token"); second.Body.String() != first.Body.String() || handler.key != key {
		t.Fatal("cache missed stable request")
	}
	value.DetailRevision = "second"
	handler.observeLocal([]*session.Session{value}, now.AddDate(0, 0, -14).UnixMilli(), now)
	request("GET", "", "test-token")
	if handler.key == key {
		t.Fatal("revision did not invalidate cache")
	}
	key = handler.key
	value.AgentWorker = true
	handler.observeLocal([]*session.Session{value}, now.AddDate(0, 0, -14).UnixMilli(), now)
	request("GET", "", "test-token")
	if handler.key == key {
		t.Fatal("local overlay did not invalidate cache")
	}
}
func TestArchetypeEmptyUnknownAndFixedErrors(t *testing.T) {
	stubSessions(t, func() []*session.Session { return nil })
	response, _ := getArchetype(t, newArchetypeHandler(nil, nil))
	if response.Groups["all"].AMBTI.Code != "????" || response.Coverage.SmallRule.MaxRounds != archetype.MaxSmallRounds {
		t.Fatal(response)
	}
}

func TestArchetypeReportsPartialRemoteSource(t *testing.T) {
	stubSessions(t, func() []*session.Session { return nil })
	manager := remote.NewManager(remote.Options{Cache: remote.NewCache(t.TempDir()), Open: func(context.Context, string, remote.OpenOptions) (*remote.Session, error) {
		return nil, errors.New("offline")
	}})
	defer manager.Shutdown()
	if err := manager.ApplySettings(&settings.RemoteSettings{ID: "r_0123456789abcdef", SSHAlias: "test-alias", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	response, body := getArchetype(t, newArchetypeHandler(nil, manager))
	if !response.Partial || len(response.Sources) != 2 || response.Sources[1].Label != "SSH" {
		t.Fatal(response)
	}
	if strings.Contains(body, "test-alias") {
		t.Fatal("SSH alias leaked")
	}
}

func TestArchetypeSnapshotCoverageExpiryAndSupersededPublication(t *testing.T) {
	now := time.UnixMilli(2_000_000_000_000)
	h := newArchetypeHandler(nil, nil)
	h.now = func() time.Time { return now }
	makeSession := func(id string, activity int64) *session.Session {
		return &session.Session{ID: id, Agent: "claude", LastActivityTime: activity, SessionDetails: session.SessionDetails{Digest: []session.DigestEntry{{Turn: 1, Category: "first_prompt", Time: activity - 300000}, {Turn: 1, Category: "recap", Time: activity}}}}
	}
	earlier, recent := makeSession("earlier", now.Add(-48*time.Hour).UnixMilli()), makeSession("recent", now.Add(-time.Hour).UnixMilli())
	calls := 0
	stubSessions(t, func() []*session.Session {
		calls++
		return []*session.Session{earlier, recent}
	})
	cutoff := now.Add(-14 * 24 * time.Hour).UnixMilli()
	if _, err := h.localInputs(t.Context(), cutoff); err != nil {
		t.Fatal(err)
	}
	if _, err := h.localInputs(t.Context(), cutoff); err != nil || calls != 1 {
		t.Fatal("cached read recollected", calls, err)
	}
	now = now.Add(time.Second)
	recent.DetailRevision = "new"
	h.observeLocal([]*session.Session{recent}, now.Add(-24*time.Hour).UnixMilli(), now)
	values, err := h.localInputs(t.Context(), cutoff)
	if err != nil || len(values) != 2 {
		t.Fatal("narrow list lost older coverage", values, err)
	}
	h.observeLocal(nil, 0, now.Add(-time.Hour))
	values, err = h.localInputs(t.Context(), cutoff)
	if err != nil || len(values) != 2 {
		t.Fatal("stale publication overwrote snapshot")
	}
	now = now.Add(time.Minute)
	if _, err := h.localInputs(t.Context(), cutoff); err != nil || calls != 2 {
		t.Fatal("expired snapshot was retained", calls, err)
	}
}
