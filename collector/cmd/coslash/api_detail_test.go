package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/centauri-ai/coslash/collector/internal/fullsessionrecord"
	"github.com/centauri-ai/coslash/collector/internal/remote"
	"github.com/centauri-ai/coslash/collector/internal/remotefacts"
	"github.com/centauri-ai/coslash/collector/internal/remoteprotocol"
	"github.com/centauri-ai/coslash/collector/internal/session"
	"github.com/centauri-ai/coslash/collector/internal/settings"
	"github.com/centauri-ai/coslash/collector/internal/vendors"
)

const testRemoteSourceID = "r_0123456789abcdef"

func exactDetailSession(body string) session.Session {
	edits := session.NewFileEditSet()
	edits.Add("src/example.go", 1, 1, false)
	edits.Patch("src/example.go", body)
	return session.Session{
		Agent: vendors.AgentCodex, ID: "same-session", WorkingDirectory: "/workspace",
		EditedFileCount: 1, StartedAt: 1000, LastActivityTime: 2000,
		Tokens: map[string]session.ModelTokens{}, Subagents: []session.Subagent{},
		SessionDetails: session.SessionDetails{
			Commands: []string{}, Commits: []string{}, CommitSHAs: []string{}, Todos: []session.Todo{},
			Digest: []session.DigestEntry{}, FileEdits: edits.Edits,
		},
	}
}

func mustLocalDetailRevision(t *testing.T, value session.Session) string {
	t.Helper()
	revision, err := localDetailRevision(t.Context(), value)
	if err != nil {
		t.Fatal(err)
	}
	return revision
}

func TestLatestLocalDetailReturnsParsedRevisionAfterListChanges(t *testing.T) {
	current := exactDetailSession("@@\n-old\n+new\n")
	listedRevision := mustLocalDetailRevision(t, current)
	current.Commands = append(current.Commands, "new command")
	response := httptest.NewRecorder()
	handleSessionDetail(response, httptest.NewRequest(http.MethodGet,
		"/api/session-detail?source=local&agent=codex&session=same-session&revision=latest", nil),
		func(context.Context, string, string) (*session.Session, error) { return &current, nil }, remote.NewManager(remote.Options{}))
	if response.Code != http.StatusOK {
		t.Fatalf("detail status = %d: %s", response.Code, response.Body.String())
	}
	var detail sessionDetailResponse
	if err := json.Unmarshal(response.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Revision == listedRevision || detail.Revision != mustLocalDetailRevision(t, current) ||
		len(detail.Session.Commands) != 1 || len(detail.Session.FileEdits[0].ChangeIDs) != 1 {
		t.Fatalf("latest detail = %#v, listed revision = %q", detail, listedRevision)
	}
}

func TestLocalDetailReturnsParentSynthesisRevision(t *testing.T) {
	current := exactDetailSession("@@\n-old\n+new\n")
	current.SynthesisRevision = 1000
	response := httptest.NewRecorder()
	handleSessionDetail(response, httptest.NewRequest(http.MethodGet,
		"/api/session-detail?source=local&agent=codex&session=same-session&revision=latest", nil),
		func(context.Context, string, string) (*session.Session, error) { return &current, nil }, remote.NewManager(remote.Options{}))
	if response.Code != http.StatusOK {
		t.Fatalf("detail status = %d: %s", response.Code, response.Body.String())
	}
	var detail sessionDetailResponse
	if err := json.Unmarshal(response.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Session.LastActivityTime != 2000 || detail.SynthesisRevision != 1000 {
		t.Fatalf("family activity = %d, parent synthesis revision = %d", detail.Session.LastActivityTime, detail.SynthesisRevision)
	}
}

func TestLocalDetailRevisionTracksParsedContentNotLiveFacts(t *testing.T) {
	base := exactDetailSession("@@\n-old\n+new\n")
	base.Subagents = []session.Subagent{{ID: "subagent", Status: session.SubagentRunning}}
	revision := mustLocalDetailRevision(t, base)

	live := *session.Clone(&base)
	status := "busy"
	branch := "main"
	repository := "centauri/coslash"
	lastEditAt := int64(3000)
	live.Status = &status
	live.Branch = &branch
	live.Repository = &repository
	live.RepositoryLocalOnly = true
	live.Commits = []string{"live repository commit"}
	live.Git = &session.GitDrift{BaseBranch: "main", Ahead: 1}
	live.LastEditAt = &lastEditAt
	live.ReviewPending = true
	live.Subagents[0].Status = session.SubagentReturned
	if got := mustLocalDetailRevision(t, live); got != revision {
		t.Fatalf("live facts changed detail revision: got %q, want %q", got, revision)
	}

	live.Commands = append(live.Commands, "untimed parsed command")
	if got := mustLocalDetailRevision(t, live); got == revision {
		t.Fatal("parsed command did not change detail revision")
	}
	commitOnly := *session.Clone(&base)
	commitOnly.CommitLog = append(commitOnly.CommitLog, session.CommitObservation{Hash: "abc1234", Subject: "parsed commit"})
	if got := mustLocalDetailRevision(t, commitOnly); got == revision {
		t.Fatal("parsed commit observation did not change detail revision")
	}
}

func TestLocalDetailRevisionIgnoresCollectionTimeFallback(t *testing.T) {
	base := exactDetailSession("@@\n-old\n+new\n")
	base.StartedAt = base.LastActivityTime
	base.ActivityFallback = true
	revision := mustLocalDetailRevision(t, base)

	base.StartedAt++
	base.LastActivityTime++
	if got := mustLocalDetailRevision(t, base); got != revision {
		t.Fatalf("collection-time fallback changed detail revision: got %q, want %q", got, revision)
	}
}

func TestExactLocalDetailAndDiffUseRevisionAndChangeMembership(t *testing.T) {
	local := exactDetailSession("@@\n-local old\n+local new\n")
	revision := mustLocalDetailRevision(t, local)
	reader := func(_ context.Context, agent, sessionID string) (*session.Session, error) {
		if agent != vendors.AgentCodex || sessionID != local.ID {
			t.Fatalf("local identity = %q/%q", agent, sessionID)
		}
		copy := local
		return &copy, nil
	}

	detailRequest := httptest.NewRequest(http.MethodGet,
		"/api/session-detail?source=local&agent=codex&session=same-session&revision="+revision, nil)
	detailResponse := httptest.NewRecorder()
	handleSessionDetail(detailResponse, detailRequest, reader, remote.NewManager(remote.Options{}))
	if detailResponse.Code != http.StatusOK {
		t.Fatalf("detail status = %d: %s", detailResponse.Code, detailResponse.Body.String())
	}
	var detail sessionDetailResponse
	if err := json.Unmarshal(detailResponse.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.SourceID != localSourceID || detail.Agent != vendors.AgentCodex || detail.SessionID != local.ID || detail.Revision != revision {
		t.Fatalf("detail identity = %#v", detail)
	}
	if len(detail.Session.FileEdits) != 1 || len(detail.Session.FileEdits[0].ChangeIDs) != 1 {
		t.Fatalf("detail changes = %#v", detail.Session.FileEdits)
	}
	changeID := detail.Session.FileEdits[0].ChangeIDs[0]

	diffRequest := httptest.NewRequest(http.MethodGet,
		"/api/diff?source=local&agent=codex&session=same-session&revision="+revision+"&path=../../secret&change="+changeID, nil)
	diffResponse := httptest.NewRecorder()
	handleExactDiff(diffResponse, diffRequest, reader, remote.NewManager(remote.Options{}))
	if diffResponse.Code != http.StatusOK {
		t.Fatalf("diff status = %d: %s", diffResponse.Code, diffResponse.Body.String())
	}
	var diffBody struct {
		Changes []session.FileChange `json:"changes"`
	}
	if err := json.Unmarshal(diffResponse.Body.Bytes(), &diffBody); err != nil {
		t.Fatal(err)
	}
	if len(diffBody.Changes) != 1 || diffBody.Changes[0].Text != "@@\n-local old\n+local new\n" {
		t.Fatalf("changes = %#v", diffBody.Changes)
	}

	for _, test := range []struct {
		name   string
		target string
		status int
		code   string
	}{
		{name: "stale revision", target: "/api/session-detail?source=local&agent=codex&session=same-session&revision=1999", status: http.StatusConflict, code: errCodeDetailStale},
		{name: "foreign change", target: "/api/diff?source=local&agent=codex&session=same-session&revision=" + revision + "&change=change-999999-999999", status: http.StatusNotFound, code: errCodeChangeMissing},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, test.target, nil)
			response := httptest.NewRecorder()
			if test.name == "stale revision" {
				handleSessionDetail(response, request, reader, remote.NewManager(remote.Options{}))
			} else {
				handleExactDiff(response, request, reader, remote.NewManager(remote.Options{}))
			}
			if response.Code != test.status {
				t.Fatalf("status = %d, want %d", response.Code, test.status)
			}
			var body apiErrorBody
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body.Code != test.code {
				t.Fatalf("error = %#v, decode=%v", body, err)
			}
		})
	}
}

func TestExactLocalDetailAcceptsGrokSessions(t *testing.T) {
	local := exactDetailSession("")
	local.Agent = vendors.AgentGrok
	revision := mustLocalDetailRevision(t, local)
	reader := func(_ context.Context, agent, sessionID string) (*session.Session, error) {
		if agent != vendors.AgentGrok || sessionID != local.ID {
			t.Fatalf("local identity = %q/%q", agent, sessionID)
		}
		copy := local
		return &copy, nil
	}

	request := httptest.NewRequest(http.MethodGet,
		"/api/session-detail?source=local&agent=grok&session=same-session&revision="+revision, nil)
	response := httptest.NewRecorder()
	handleSessionDetail(response, request, reader, remote.NewManager(remote.Options{}))
	if response.Code != http.StatusOK {
		t.Fatalf("detail status = %d: %s", response.Code, response.Body.String())
	}
}

func TestExactLocalDetailAcceptsAgySessions(t *testing.T) {
	local := exactDetailSession("")
	local.Agent = vendors.AgentAgy
	revision := mustLocalDetailRevision(t, local)
	reader := func(_ context.Context, agent, sessionID string) (*session.Session, error) {
		if agent != vendors.AgentAgy || sessionID != local.ID {
			t.Fatalf("local identity = %q/%q", agent, sessionID)
		}
		copy := local
		return &copy, nil
	}

	request := httptest.NewRequest(http.MethodGet,
		"/api/session-detail?source=local&agent=agy&session=same-session&revision="+revision, nil)
	response := httptest.NewRecorder()
	handleSessionDetail(response, request, reader, remote.NewManager(remote.Options{}))
	if response.Code != http.StatusOK {
		t.Fatalf("detail status = %d: %s", response.Code, response.Body.String())
	}
}

func TestExactLocalDetailAcceptsCursorSessions(t *testing.T) {
	local := exactDetailSession("")
	local.Agent = vendors.AgentCursor
	revision := mustLocalDetailRevision(t, local)
	reader := func(_ context.Context, agent, sessionID string) (*session.Session, error) {
		if agent != vendors.AgentCursor || sessionID != local.ID {
			t.Fatalf("local identity = %q/%q", agent, sessionID)
		}
		copy := local
		return &copy, nil
	}

	request := httptest.NewRequest(http.MethodGet,
		"/api/session-detail?source=local&agent=cursor&session=same-session&revision="+revision, nil)
	response := httptest.NewRecorder()
	handleSessionDetail(response, request, reader, remote.NewManager(remote.Options{}))
	if response.Code != http.StatusOK {
		t.Fatalf("detail status = %d: %s", response.Code, response.Body.String())
	}
}

func TestExactLocalChangeIDsRemainBoundAfterFileReordering(t *testing.T) {
	edits := session.NewFileEditSet()
	edits.Add("a.go", 1, 1, false)
	edits.Patch("a.go", "@@\n-old a\n+new a\n")
	edits.Add("b.go", 1, 1, false)
	edits.Patch("b.go", "@@\n-old b\n+new b\n")
	local := exactDetailSession("")
	local.SessionDetails.FileEdits = edits.Edits
	revision := mustLocalDetailRevision(t, local)

	reader := func(context.Context, string, string) (*session.Session, error) {
		copy := local
		return &copy, nil
	}
	detailResponse := httptest.NewRecorder()
	handleSessionDetail(detailResponse, httptest.NewRequest(http.MethodGet,
		"/api/session-detail?source=local&agent=codex&session=same-session&revision="+revision, nil),
		reader, remote.NewManager(remote.Options{}))
	if detailResponse.Code != http.StatusOK {
		t.Fatalf("detail status = %d: %s", detailResponse.Code, detailResponse.Body.String())
	}
	var detail sessionDetailResponse
	if err := json.Unmarshal(detailResponse.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	changeID := detail.Session.FileEdits[0].ChangeIDs[0]

	// A later untimed row can edit a.go without advancing LastActivityTime,
	// moving that file behind b.go in FileEditSet's most-recent-first order.
	edits.Add("a.go", 1, 1, false)
	edits.Patch("a.go", "@@\n-new a\n+newer a\n")
	local.SessionDetails.FileEdits = edits.Edits
	updatedRevision := mustLocalDetailRevision(t, local)
	if updatedRevision == revision {
		t.Fatal("untimed parsed change did not advance detail revision")
	}
	staleDetailResponse := httptest.NewRecorder()
	handleSessionDetail(staleDetailResponse, httptest.NewRequest(http.MethodGet,
		"/api/session-detail?source=local&agent=codex&session=same-session&revision="+revision, nil),
		reader, remote.NewManager(remote.Options{}))
	if staleDetailResponse.Code != http.StatusConflict {
		t.Fatalf("stale detail status = %d: %s", staleDetailResponse.Code, staleDetailResponse.Body.String())
	}

	diffResponse := httptest.NewRecorder()
	handleExactDiff(diffResponse, httptest.NewRequest(http.MethodGet,
		"/api/diff?source=local&agent=codex&session=same-session&revision="+revision+"&change="+changeID, nil),
		reader, remote.NewManager(remote.Options{}))
	if diffResponse.Code != http.StatusConflict {
		t.Fatalf("stale diff status = %d: %s", diffResponse.Code, diffResponse.Body.String())
	}

	diffResponse = httptest.NewRecorder()
	handleExactDiff(diffResponse, httptest.NewRequest(http.MethodGet,
		"/api/diff?source=local&agent=codex&session=same-session&revision="+updatedRevision+"&change="+changeID, nil),
		reader, remote.NewManager(remote.Options{}))
	if diffResponse.Code != http.StatusOK {
		t.Fatalf("updated diff status = %d: %s", diffResponse.Code, diffResponse.Body.String())
	}
	var diff exactDiffResponse
	if err := json.Unmarshal(diffResponse.Body.Bytes(), &diff); err != nil {
		t.Fatal(err)
	}
	if len(diff.Changes) != 1 || diff.Changes[0].Text != "@@\n-old a\n+new a\n" {
		t.Fatalf("changes = %#v", diff.Changes)
	}
}

func TestExactDiffRejectsDuplicateAndOversizedChangeSelections(t *testing.T) {
	reader := func(context.Context, string, string) (*session.Session, error) {
		t.Fatal("invalid selections must be rejected before reading session detail")
		return nil, nil
	}
	manager := remote.NewManager(remote.Options{})

	tests := []struct {
		name   string
		target string
		status int
		code   string
	}{
		{
			name: "duplicate",
			target: "/api/diff?source=local&agent=codex&session=same-session&revision=2000" +
				"&change=change-000000-000000&change=change-000000-000000",
			status: http.StatusBadRequest,
			code:   errCodeChangeDuplicate,
		},
	}

	var oversized strings.Builder
	oversized.WriteString("/api/diff?source=local&agent=codex&session=same-session&revision=2000")
	for index := 0; index <= maxExactDiffChanges; index++ {
		fmt.Fprintf(&oversized, "&change=change-%06d-000000", index)
	}
	tests = append(tests, struct {
		name   string
		target string
		status int
		code   string
	}{name: "too many", target: oversized.String(), status: http.StatusRequestEntityTooLarge, code: errCodeDiffTooLarge})

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			handleExactDiff(response, httptest.NewRequest(http.MethodGet, test.target, nil), reader, manager)
			var body apiErrorBody
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if response.Code != test.status || body.Code != test.code {
				t.Fatalf("response = %d %#v, want %d/%s", response.Code, body, test.status, test.code)
			}
		})
	}
}

func TestExactDiffResponseEnforcesEncodedByteLimit(t *testing.T) {
	for _, test := range []struct {
		name             string
		maxTextBytes     int
		maxResponseBytes int
	}{
		{name: "text body", maxTextBytes: 32, maxResponseBytes: 1024},
		{name: "encoded response", maxTextBytes: 1024, maxResponseBytes: 32},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			writeExactDiffResponse(
				response,
				[]session.FileChange{{Text: strings.Repeat("x", 64)}},
				test.maxTextBytes,
				test.maxResponseBytes,
			)
			var body apiErrorBody
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if response.Code != http.StatusRequestEntityTooLarge || body.Code != errCodeDiffTooLarge {
				t.Fatalf("response = %d %#v", response.Code, body)
			}
		})
	}
}

func TestSessionDetailReportsMissingAndUnreadableLocalStates(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet,
		"/api/session-detail?source=local&agent=codex&session=same-session&revision=2000", nil)
	for _, test := range []struct {
		name   string
		reader localDetailReader
		status int
		code   string
	}{
		{
			name: "missing", reader: func(context.Context, string, string) (*session.Session, error) { return nil, nil },
			status: http.StatusNotFound, code: errCodeDetailMissing,
		},
		{
			name: "unreadable", reader: func(context.Context, string, string) (*session.Session, error) {
				return nil, errors.New("parse failed")
			},
			status: http.StatusInternalServerError, code: errCodeDetailCorrupt,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			handleSessionDetail(response, request.Clone(request.Context()), test.reader, remote.NewManager(remote.Options{}))
			var body apiErrorBody
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if response.Code != test.status || body.Code != test.code {
				t.Fatalf("response = %d %#v, want %d/%s", response.Code, body, test.status, test.code)
			}
		})
	}
}

func TestSessionDetailLogsUnreadableLocalCause(t *testing.T) {
	var logs bytes.Buffer
	previousWriter := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(previousWriter) })

	request := httptest.NewRequest(http.MethodGet,
		"/api/session-detail?source=local&agent=codex&session=same-session&revision=2000", nil)
	response := httptest.NewRecorder()
	handleSessionDetail(response, request, func(context.Context, string, string) (*session.Session, error) {
		return nil, errors.New("parse failed")
	}, remote.NewManager(remote.Options{}))

	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusInternalServerError)
	}
	for _, expected := range []string{"read local session detail", `agent="codex"`, `session="same-session"`, "parse failed"} {
		if !strings.Contains(logs.String(), expected) {
			t.Fatalf("log %q does not contain %q", logs.String(), expected)
		}
	}
}

func TestRemoteDetailAndDiffRemainReadableFromRestartedOfflineCache(t *testing.T) {
	remoteSession := exactDetailSession("@@\n-remote old\n+remote new\n")
	record, err := fullsessionrecord.FromSession(testRemoteSourceID, remoteSession)
	if err != nil {
		t.Fatal(err)
	}
	family := remotefacts.Family{
		SchemaVersion: remotefacts.SchemaVersion, ParserVersion: "test/1", Vendor: vendors.AgentCodex,
		FamilyID: remoteSession.ID, State: remotefacts.StateComplete,
		Sessions: []remotefacts.Session{{
			ID: remoteSession.ID, StartedAtMs: remoteSession.StartedAt, LastActivityAtMs: remoteSession.LastActivityTime,
			Counts: remotefacts.Counts{}, Usage: []remotefacts.ModelUsage{}, Spawns: []remotefacts.Spawn{}, CommandLabels: []string{},
		}},
		Fingerprints: []remotefacts.Fingerprint{{Key: "file-1", Size: 10, ModifiedAtMs: 1000}},
	}
	if err := remotefacts.Validate(family); err != nil {
		t.Fatal(err)
	}
	cache := remote.NewCache(t.TempDir())
	if err := cache.StoreV2(testRemoteSourceID, remote.CachedSnapshotV2{
		BaselineID: "generation-1", FetchedAtMs: 1000,
		Families: []remote.CachedFamilyV2{{
			Vendor: vendors.AgentCodex, FamilyID: remoteSession.ID, Facts: family,
			Fingerprint: "fingerprint-1", LastSuccessAtMs: 1000,
		}},
		FullRecords: []remoteprotocol.FullRecord{{FamilyID: remoteSession.ID, Record: record}},
	}); err != nil {
		t.Fatal(err)
	}
	manager := remote.NewManager(remote.Options{Cache: cache})
	t.Cleanup(manager.Shutdown)
	if err := manager.ApplySettings(&settings.RemoteSettings{
		ID: testRemoteSourceID, SSHAlias: "offline-host", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	localCalls := 0
	localReader := func(context.Context, string, string) (*session.Session, error) {
		localCalls++
		return nil, errors.New("remote request reached local parser")
	}
	detailTarget := "/api/session-detail?source=" + testRemoteSourceID + "&agent=codex&session=" + remoteSession.ID + "&revision=" + record.RevisionID
	latestResponse := httptest.NewRecorder()
	handleSessionDetail(latestResponse, httptest.NewRequest(http.MethodGet,
		"/api/session-detail?source="+testRemoteSourceID+"&agent=codex&session="+remoteSession.ID+"&revision=latest", nil), localReader, manager)
	if latestResponse.Code != http.StatusOK {
		t.Fatalf("latest remote detail status = %d: %s", latestResponse.Code, latestResponse.Body.String())
	}
	var latest sessionDetailResponse
	if err := json.Unmarshal(latestResponse.Body.Bytes(), &latest); err != nil {
		t.Fatal(err)
	}
	if latest.Revision != record.RevisionID || len(latest.Session.FileEdits) != 1 {
		t.Fatalf("latest remote detail = %#v", latest)
	}
	detailResponse := httptest.NewRecorder()
	handleSessionDetail(detailResponse, httptest.NewRequest(http.MethodGet, detailTarget, nil), localReader, manager)
	if detailResponse.Code != http.StatusOK {
		t.Fatalf("detail status = %d: %s", detailResponse.Code, detailResponse.Body.String())
	}
	var detail sessionDetailResponse
	if err := json.Unmarshal(detailResponse.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if !detail.CachedOffline || localCalls != 0 || len(detail.Session.FileEdits) != 1 || len(detail.Session.FileEdits[0].ChangeIDs) != 1 {
		t.Fatalf("cached detail = %#v, local calls=%d", detail, localCalls)
	}
	localParityReader := func(_ context.Context, agent, sessionID string) (*session.Session, error) {
		if agent != remoteSession.Agent || sessionID != remoteSession.ID {
			t.Fatalf("local parity identity = %q/%q", agent, sessionID)
		}
		copy := remoteSession
		return &copy, nil
	}
	localRevision := mustLocalDetailRevision(t, remoteSession)
	localDetailResponse := httptest.NewRecorder()
	handleSessionDetail(
		localDetailResponse,
		httptest.NewRequest(http.MethodGet, "/api/session-detail?source=local&agent=codex&session=same-session&revision="+localRevision, nil),
		localParityReader,
		manager,
	)
	if localDetailResponse.Code != http.StatusOK {
		t.Fatalf("local parity detail status = %d: %s", localDetailResponse.Code, localDetailResponse.Body.String())
	}
	var localDetail sessionDetailResponse
	if err := json.Unmarshal(localDetailResponse.Body.Bytes(), &localDetail); err != nil {
		t.Fatal(err)
	}
	localChangeID := localDetail.Session.FileEdits[0].ChangeIDs[0]
	changeID := detail.Session.FileEdits[0].ChangeIDs[0]
	// Change IDs are source-local opaque selectors. Compare the portable
	// detail payload independently from their source-specific representation.
	for index := range localDetail.Session.FileEdits {
		localDetail.Session.FileEdits[index].ChangeIDs = nil
	}
	for index := range detail.Session.FileEdits {
		detail.Session.FileEdits[index].ChangeIDs = nil
	}
	localDetailJSON, _ := json.Marshal(localDetail.Session)
	remoteDetailJSON, _ := json.Marshal(detail.Session)
	if string(localDetailJSON) != string(remoteDetailJSON) {
		t.Fatalf("local/remote detail differ\nlocal=%s\nremote=%s", localDetailJSON, remoteDetailJSON)
	}

	diffTarget := "/api/diff?source=" + testRemoteSourceID + "&agent=codex&session=" + remoteSession.ID + "&revision=" + record.RevisionID + "&change=" + changeID
	diffResponse := httptest.NewRecorder()
	handleExactDiff(diffResponse, httptest.NewRequest(http.MethodGet, diffTarget, nil), localReader, manager)
	if diffResponse.Code != http.StatusOK || !strings.Contains(diffResponse.Body.String(), "remote new") {
		t.Fatalf("diff status = %d: %s", diffResponse.Code, diffResponse.Body.String())
	}
	localDiffResponse := httptest.NewRecorder()
	handleExactDiff(
		localDiffResponse,
		httptest.NewRequest(http.MethodGet, "/api/diff?source=local&agent=codex&session=same-session&revision="+localRevision+"&change="+localChangeID, nil),
		localParityReader,
		manager,
	)
	if localDiffResponse.Code != http.StatusOK || localDiffResponse.Body.String() != diffResponse.Body.String() {
		t.Fatalf("local/remote diff differ\nlocal=%s\nremote=%s", localDiffResponse.Body.String(), diffResponse.Body.String())
	}

	staleTarget := "/api/session-detail?source=" + testRemoteSourceID + "&agent=codex&session=" + remoteSession.ID + "&revision=" + strings.Repeat("a", 64)
	staleResponse := httptest.NewRecorder()
	handleSessionDetail(staleResponse, httptest.NewRequest(http.MethodGet, staleTarget, nil), localReader, manager)
	if staleResponse.Code != http.StatusConflict {
		t.Fatalf("stale status = %d: %s", staleResponse.Code, staleResponse.Body.String())
	}
}

func TestRemoteClaudeDetailAndDiffRemainBoundToCachedRevision(t *testing.T) {
	remoteSession := exactDetailSession("@@\n-remote old\n+remote new\n")
	remoteSession.Agent = vendors.AgentClaude
	firstPrompt := "first Claude prompt"
	remoteSession.FirstPrompt = &firstPrompt
	record, err := fullsessionrecord.FromSession(testRemoteSourceID, remoteSession)
	if err != nil {
		t.Fatal(err)
	}
	family := remotefacts.Family{
		SchemaVersion: remotefacts.SchemaVersion, ParserVersion: "test/1", Vendor: vendors.AgentClaude,
		FamilyID: remoteSession.ID, State: remotefacts.StateComplete,
		Sessions: []remotefacts.Session{{
			ID: remoteSession.ID, StartedAtMs: remoteSession.StartedAt, LastActivityAtMs: remoteSession.LastActivityTime,
			Counts: remotefacts.Counts{}, Usage: []remotefacts.ModelUsage{}, Spawns: []remotefacts.Spawn{}, CommandLabels: []string{},
		}},
		Fingerprints: []remotefacts.Fingerprint{{Key: "file-1", Size: 10, ModifiedAtMs: 1000}},
	}
	if err := remotefacts.Validate(family); err != nil {
		t.Fatal(err)
	}
	cache := remote.NewCache(t.TempDir())
	if err := cache.StoreV2(testRemoteSourceID, remote.CachedSnapshotV2{
		BaselineID: "generation-1",
		Families: []remote.CachedFamilyV2{{
			Vendor: vendors.AgentClaude, FamilyID: remoteSession.ID, Facts: family,
			Fingerprint: "fingerprint-1", LastSuccessAtMs: 1000,
		}},
		FullRecords: []remoteprotocol.FullRecord{{FamilyID: remoteSession.ID, Record: record}},
	}); err != nil {
		t.Fatal(err)
	}
	manager := remote.NewManager(remote.Options{Cache: cache})
	if err := manager.ApplySettings(&settings.RemoteSettings{
		ID: testRemoteSourceID, SSHAlias: "offline-host", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	manager.Shutdown()
	restarted := remote.NewManager(remote.Options{Cache: cache})
	t.Cleanup(restarted.Shutdown)
	if err := restarted.ApplySettings(&settings.RemoteSettings{
		ID: testRemoteSourceID, SSHAlias: "offline-host", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	localReader := func(context.Context, string, string) (*session.Session, error) {
		return nil, errors.New("remote request reached local parser")
	}
	detailTarget := "/api/session-detail?source=" + testRemoteSourceID + "&agent=claude&session=" + remoteSession.ID + "&revision=" + record.RevisionID
	detailResponse := httptest.NewRecorder()
	handleSessionDetail(detailResponse, httptest.NewRequest(http.MethodGet, detailTarget, nil), localReader, restarted)
	if detailResponse.Code != http.StatusOK {
		t.Fatalf("Claude detail status = %d: %s", detailResponse.Code, detailResponse.Body.String())
	}
	var detail sessionDetailResponse
	if err := json.Unmarshal(detailResponse.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Agent != vendors.AgentClaude || detail.Revision != record.RevisionID || detail.Session.FirstPrompt == nil ||
		*detail.Session.FirstPrompt != "first Claude prompt" || len(detail.Session.FileEdits) != 1 {
		t.Fatalf("Claude cached detail = %#v", detail)
	}
	changeID := detail.Session.FileEdits[0].ChangeIDs[0]
	diffTarget := "/api/diff?source=" + testRemoteSourceID + "&agent=claude&session=" + remoteSession.ID + "&revision=" + record.RevisionID + "&change=" + changeID
	diffResponse := httptest.NewRecorder()
	handleExactDiff(diffResponse, httptest.NewRequest(http.MethodGet, diffTarget, nil), localReader, restarted)
	if diffResponse.Code != http.StatusOK || !strings.Contains(diffResponse.Body.String(), "remote new") {
		t.Fatalf("Claude diff status = %d: %s", diffResponse.Code, diffResponse.Body.String())
	}
	staleResponse := httptest.NewRecorder()
	handleSessionDetail(staleResponse, httptest.NewRequest(http.MethodGet,
		strings.Replace(detailTarget, "revision="+record.RevisionID, "revision="+strings.Repeat("a", 64), 1), nil), localReader, restarted)
	if staleResponse.Code != http.StatusConflict {
		t.Fatalf("Claude stale revision status = %d: %s", staleResponse.Code, staleResponse.Body.String())
	}
	foreignResponse := httptest.NewRecorder()
	handleExactDiff(foreignResponse, httptest.NewRequest(http.MethodGet,
		strings.Replace(diffTarget, "change="+changeID, "change=change-999999-999999", 1), nil), localReader, restarted)
	if foreignResponse.Code != http.StatusNotFound {
		t.Fatalf("Claude foreign change status = %d: %s", foreignResponse.Code, foreignResponse.Body.String())
	}
}
