package syncv4

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/centauri-ai/coslash/collector/internal/hubclient"
	"github.com/centauri-ai/coslash/collector/internal/session"
	"github.com/centauri-ai/coslash/collector/internal/sessionbackupproducer"
)

func TestIdleListingHonorsRetryAfterHintAndFifteenMinuteCap(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	root := t.TempDir()
	queue, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	plan := hubclient.V4ImportPlan{Version: 1, Window: "3d", MaxSessionsPerAgent: 30}
	policy := hubclient.V4CheckIn{
		ConfigVersion: 1,
		MinVersion:    "0.0.3",
		Capabilities:  []string{hubclient.CapabilityScaleImport},
		Config:        hubclient.V4Config{ImportPlan: &plan, LeaveOut: []string{}},
	}
	if err := queue.ApplyPolicyAt(policy, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	activity := now.Add(-2 * time.Hour).UnixMilli()
	key := localKey("local", "codex", "idle-1")
	initial := Entry{
		Key:                  key,
		Selection:            sessionbackupproducer.Selection{SourceID: "local", Agent: "codex", SessionID: "idle-1"},
		Session:              hubclient.V4Session{InstallID: queue.InstallID(), LocalKeyHash: key, Agent: "codex", Title: "Idle session"},
		Activity:             activity,
		SyncedActivity:       activity,
		SourceRevision:       "rev-1",
		SyncedSourceRevision: "rev-1",
		RevisionID:           "accepted-1",
		SessionID:            "ses_idle_1",
	}
	if err := queue.Merge([]Entry{initial}, now); err != nil {
		t.Fatal(err)
	}
	if err := queue.FreezeCatchUp(plan); err != nil {
		t.Fatal(err)
	}

	var retryAfterHeader string
	listCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v4/devices/me/check-in":
			_ = json.NewEncoder(w).Encode(policy)
		case "/v4/sessions:list-batch":
			listCalls++
			if retryAfterHeader != "" {
				w.Header().Set("Retry-After", retryAfterHeader)
			}
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = io.WriteString(w, `{"results":[{"localKeyHash":"`+key+`","sessionId":"ses_idle_1","state":"existing"}]}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	base, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	backup := sessionbackupproducer.New(sessionbackupproducer.Options{Root: t.TempDir()})
	unchangedCard := &session.Session{
		ID:               "idle-1",
		Agent:            "codex",
		LastActivityTime: activity,
		DetailRevision:   "rev-1",
	}
	newRunner := func(q *Queue) *Runner {
		return &Runner{
			Version:           "0.4.4",
			Queue:             q,
			Backup:            backup,
			RequireImportPlan: true,
			Now:               func() time.Time { return now },
			Discover:          func(context.Context) ([]*session.Session, error) { return []*session.Session{unchangedCard}, nil },
			DiscoverBatches: func(_ context.Context, emit func(DiscoveryBatch) error) error {
				return emit(DiscoveryBatch{Sessions: []*session.Session{unchangedCard}})
			},
			Hub: &hubclient.Client{BaseURL: base, Credentials: fixedCredential{}, CollectorVersion: "0.4.4"},
		}
	}

	retryAfterHeader = "120"
	runner := newRunner(queue)
	if err := runner.SyncOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if listCalls != 1 {
		t.Fatalf("initial list-batch calls = %d, want 1", listCalls)
	}

	queue, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	runner = newRunner(queue)
	for _, elapsed := range []time.Duration{30 * time.Second, 119 * time.Second} {
		now = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC).Add(elapsed)
		runner.RequestDiscovery()
		if err := runner.SyncOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		if listCalls != 1 {
			t.Fatalf("list-batch ran early at +%s: calls=%d, want 1", elapsed, listCalls)
		}
		if got, want := queue.nextRetryDelayAt(now), 2*time.Minute-elapsed; got != want {
			t.Fatalf("nextRetryDelayAt(+%s) = %s, want %s", elapsed, got, want)
		}
	}

	retryAfterHeader = "3600"
	secondListAt := time.Date(2026, 11, 30, 12, 2, 0, 0, time.UTC)
	now = secondListAt
	if err := runner.SyncOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if listCalls != 2 {
		t.Fatalf("list-batch calls at 120s boundary = %d, want 2", listCalls)
	}

	queue, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	runner = newRunner(queue)
	now = secondListAt.Add(15*time.Minute - time.Second)
	runner.RequestDiscovery()
	if err := runner.SyncOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if listCalls != 2 {
		t.Fatalf("list-batch ran before 15m cap: calls=%d, want 2", listCalls)
	}

	now = secondListAt.Add(15 * time.Minute)
	if err := runner.SyncOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if listCalls != 3 {
		t.Fatalf("list-batch calls at 15m cap = %d, want 3", listCalls)
	}
}

func TestLocalChangeBypassesRetryAfterHoldImmediately(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	lane := "cursor-cli"
	manager, prepared, _ := fixtureCursorBundle(t, lane)
	sessionID := prepared.Selection.SessionID
	agent := prepared.Selection.Agent
	key := localKey("local", agent, sessionID)

	queue, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	plan := hubclient.V4ImportPlan{Version: 1, Window: "3d", MaxSessionsPerAgent: 30}
	policy := hubclient.V4CheckIn{
		ConfigVersion: 1,
		MinVersion:    "0.0.3",
		Capabilities:  []string{hubclient.CapabilityScaleImport},
		Config:        hubclient.V4Config{ImportPlan: &plan, LeaveOut: []string{}},
	}
	if err := queue.ApplyPolicyAt(policy, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	initialActivity := now.Add(-2 * time.Hour).UnixMilli()
	entry := Entry{
		Key:                  key,
		Selection:            prepared.Selection,
		Session:              hubclient.V4Session{InstallID: queue.InstallID(), LocalKeyHash: key, Agent: agent, Title: "Active work"},
		Activity:             initialActivity,
		SyncedActivity:       initialActivity,
		SourceRevision:       "rev-1",
		SyncedSourceRevision: "rev-1",
		RevisionID:           "accepted-1",
		SessionID:            "ses_1",
	}
	if err := queue.Merge([]Entry{entry}, now); err != nil {
		t.Fatal(err)
	}
	if err := queue.FreezeCatchUp(plan); err != nil {
		t.Fatal(err)
	}

	listCalls, uploadCreates := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v4/devices/me/check-in":
			_ = json.NewEncoder(w).Encode(policy)
		case "/v4/sessions:list-batch":
			listCalls++
			var body struct {
				Items []hubclient.V4ListItem `json:"items"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			results := make([]hubclient.V4ListResult, len(body.Items))
			for i, item := range body.Items {
				results[i] = hubclient.V4ListResult{
					LocalKeyHash: item.LocalKeyHash,
					SessionID:    "ses_" + item.LocalKeyHash[:8],
					State:        "existing",
				}
			}
			w.Header().Set("Retry-After", "600")
			w.WriteHeader(http.StatusMultiStatus)
			_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
		case "/v4/uploads":
			uploadCreates++
			var create hubclient.V4Create
			if err := json.NewDecoder(r.Body).Decode(&create); err != nil {
				t.Error(err)
			}
			_ = json.NewEncoder(w).Encode(hubclient.V4Status{
				SessionID:  "ses_" + create.Session.LocalKeyHash[:8],
				State:      "completed",
				RevisionID: "accepted-next",
			})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	base, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}

	cards := []*session.Session{{
		ID:               sessionID,
		Agent:            agent,
		Entrypoint:       &lane,
		LastActivityTime: initialActivity,
		DetailRevision:   "rev-1",
	}}
	runner := &Runner{
		Version:           "0.4.4",
		Queue:             queue,
		Backup:            manager,
		RequireImportPlan: true,
		Now:               func() time.Time { return now },
		Discover:          func(context.Context) ([]*session.Session, error) { return cards, nil },
		DiscoverBatches: func(_ context.Context, emit func(DiscoveryBatch) error) error {
			return emit(DiscoveryBatch{Sessions: cards})
		},
		Hub: &hubclient.Client{BaseURL: base, Credentials: fixedCredential{}, CollectorVersion: "0.4.4"},
	}

	if err := runner.SyncOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if listCalls != 1 || uploadCreates != 0 || !queue.IdleListingHeld(now.Add(time.Minute)) {
		t.Fatalf("after initial pass: lists=%d creates=%d held=%v", listCalls, uploadCreates, queue.IdleListingHeld(now.Add(time.Minute)))
	}

	now = now.Add(5 * time.Second)
	cards[0] = &session.Session{
		ID:               sessionID,
		Agent:            agent,
		Entrypoint:       &lane,
		LastActivityTime: now.UnixMilli(),
		DetailRevision:   "rev-2",
	}
	runner.RequestDiscovery()
	if err := runner.SyncOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if listCalls != 2 || uploadCreates != 1 {
		t.Fatalf("changed session was delayed: lists=%d creates=%d, want 2 and 1", listCalls, uploadCreates)
	}
	if got := queue.Entries()[0]; pending(got) || got.RevisionID != "accepted-next" {
		t.Fatalf("changed session did not complete immediately: %+v", got)
	}

	now = now.Add(5 * time.Second)
	newKey := localKey("local", agent, "brand-new-session")
	if _, err := queue.MergePlannedDiscovery([]Entry{{
		Key:            newKey,
		Selection:      prepared.Selection,
		BundleID:       prepared.BundleID,
		Session:        hubclient.V4Session{InstallID: queue.InstallID(), LocalKeyHash: newKey, Agent: agent, Title: "New session"},
		Activity:       now.UnixMilli(),
		SourceRevision: "rev-new",
	}}, now, plan, queue.ActiveSince()); err != nil {
		t.Fatal(err)
	}
	if err := runner.runPlanned(t.Context()); err != nil {
		t.Fatal(err)
	}
	if listCalls != 3 || uploadCreates != 2 {
		t.Fatalf("new session was delayed: lists=%d creates=%d, want 3 and 2", listCalls, uploadCreates)
	}
}

func TestAbsentRetryAfterKeepsExistingListingCadence(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	root := t.TempDir()
	queue, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	plan := hubclient.V4ImportPlan{Version: 1, Window: "3d", MaxSessionsPerAgent: 30}
	policy := hubclient.V4CheckIn{
		ConfigVersion: 1,
		MinVersion:    "0.0.3",
		Capabilities:  []string{hubclient.CapabilityScaleImport},
		Config:        hubclient.V4Config{ImportPlan: &plan, LeaveOut: []string{}},
	}
	if err := queue.ApplyPolicyAt(policy, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	activity := now.Add(-2 * time.Hour).UnixMilli()
	key := localKey("local", "codex", "no-header")
	if err := queue.Merge([]Entry{{
		Key:                  key,
		Selection:            sessionbackupproducer.Selection{SourceID: "local", Agent: "codex", SessionID: "no-header"},
		Session:              hubclient.V4Session{InstallID: queue.InstallID(), LocalKeyHash: key, Agent: "codex", Title: "No header"},
		Activity:             activity,
		SyncedActivity:       activity,
		SourceRevision:       "rev-1",
		SyncedSourceRevision: "rev-1",
		RevisionID:           "accepted-1",
		SessionID:            "ses_no_header",
	}}, now); err != nil {
		t.Fatal(err)
	}
	if err := queue.FreezeCatchUp(plan); err != nil {
		t.Fatal(err)
	}

	listCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v4/devices/me/check-in":
			_ = json.NewEncoder(w).Encode(policy)
		case "/v4/sessions:list-batch":
			listCalls++
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = io.WriteString(w, `{"results":[{"localKeyHash":"`+key+`","sessionId":"ses_no_header","state":"existing"}]}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	base, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	backup := sessionbackupproducer.New(sessionbackupproducer.Options{Root: t.TempDir()})
	card := &session.Session{ID: "no-header", Agent: "codex", LastActivityTime: activity, DetailRevision: "rev-1"}
	run := func(q *Queue) {
		t.Helper()
		r := &Runner{
			Version:           "0.4.4",
			Queue:             q,
			Backup:            backup,
			RequireImportPlan: true,
			Now:               func() time.Time { return now },
			Discover:          func(context.Context) ([]*session.Session, error) { return []*session.Session{card}, nil },
			DiscoverBatches: func(_ context.Context, emit func(DiscoveryBatch) error) error {
				return emit(DiscoveryBatch{Sessions: []*session.Session{card}})
			},
			Hub: &hubclient.Client{BaseURL: base, Credentials: fixedCredential{}, CollectorVersion: "0.4.4"},
		}
		r.RequestDiscovery()
		if err := r.SyncOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
	}

	run(queue)
	if listCalls != 1 || queue.IdleListingHeld(now.Add(time.Second)) {
		t.Fatalf("first pass without header: lists=%d held=%v", listCalls, queue.IdleListingHeld(now.Add(time.Second)))
	}

	now = now.Add(time.Second)
	queue, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	run(queue)
	if listCalls != 2 {
		t.Fatalf("second pass 1s later without Retry-After header: lists=%d, want 2", listCalls)
	}
}

type retryAfterLocationHub struct {
	*planHub
	retryAfter time.Duration
	reject     bool
}

func (h *retryAfterLocationHub) V4ListBatch(_ context.Context, items []hubclient.V4ListItem) ([]hubclient.V4ListResult, error) {
	h.lists = append(h.lists, append([]hubclient.V4ListItem(nil), items...))
	results := make([]hubclient.V4ListResult, len(items))
	for i, item := range items {
		state, code := "existing", ""
		if h.reject {
			state, code = "rejected", "invalid_item"
		}
		results[i] = hubclient.V4ListResult{
			LocalKeyHash: item.LocalKeyHash,
			SessionID:    "ses_" + item.LocalKeyHash,
			State:        state,
			Code:         code,
			RetryAfter:   h.retryAfter,
		}
	}
	return results, nil
}

func TestLocationListingHonorsRetryAfterAndBypassesOnNewCheckout(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	if err := session.UseLocationMemory(""); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.UseLocationMemory("") })

	queueDir := t.TempDir()
	q, err := Open(queueDir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := hubclient.V4Config{ImportPlan: &hubclient.V4ImportPlan{Version: 1, Window: "all", History: true}}
	if err := q.ApplyPolicyAt(hubclient.V4CheckIn{ConfigVersion: 1, Config: cfg, Capabilities: []string{hubclient.CapabilityWorktreeLabels}}, now); err != nil {
		t.Fatal(err)
	}
	s := &session.Session{ID: "loc-id", Agent: "codex", WorkingDirectory: "/repo/work", LastActivityTime: 1}
	entry := Entry{
		Key: "loc-key", Session: hubclient.V4Session{Agent: "codex", LocalKeyHash: "loc-key"},
		Selection: sessionbackupproducer.Selection{SourceID: "local", Agent: "codex", SessionID: s.ID},
		Activity:  1, SyncedActivity: 1, SourceRevision: "unchanged", SyncedSourceRevision: "unchanged",
		SessionID: "ses_loc", RevisionID: "rev_loc", Listed: true,
	}
	if err := q.Merge([]Entry{entry}, now); err != nil {
		t.Fatal(err)
	}
	hub := &retryAfterLocationHub{planHub: &planHub{plan: cfg.ImportPlan}, retryAfter: 2 * time.Minute, reject: true}
	r := Runner{Queue: q, Hub: hub, config: cfg, checkedAt: now, lastLocationProbe: now, Now: func() time.Time { return now }}

	probe := &session.CheckoutObservation{
		Location: session.Location{Root: s.WorkingDirectory, Label: "work", Repo: "example.org/o/project", Availability: "available", HeadKind: "branch", Head: "main", LastSeen: now.UnixMilli()},
		CloneKey: "clone", CheckoutKey: "tree",
	}
	if err := session.RecordLocations(ctx, "local", []*session.Session{s}, map[string]*session.CheckoutObservation{s.WorkingDirectory: probe}); err != nil {
		t.Fatal(err)
	}

	if err := r.syncLocations(ctx); err == nil {
		t.Fatal("expected rejected location result error")
	}
	if len(hub.lists) != 1 {
		t.Fatalf("initial location lists = %d, want 1", len(hub.lists))
	}

	now = now.Add(20 * time.Second)
	q, err = Open(queueDir)
	if err != nil {
		t.Fatal(err)
	}
	r = Runner{Queue: q, Hub: hub, config: cfg, checkedAt: now, lastLocationProbe: now, Now: func() time.Time { return now }}
	if err := r.syncLocations(ctx); err != nil {
		t.Fatalf("held location sync after restart returned error: %v", err)
	}
	if len(hub.lists) != 1 {
		t.Fatalf("location list retried during Retry-After hold after restart: %d", len(hub.lists))
	}

	hub.reject = false
	probe.Head = "feature"
	if err := session.RecordLocations(ctx, "local", []*session.Session{s}, map[string]*session.CheckoutObservation{s.WorkingDirectory: probe}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Second)
	r.checkedAt, r.lastLocationProbe = now, now
	if err := r.syncLocations(ctx); err != nil {
		t.Fatal(err)
	}
	if len(hub.lists) != 2 {
		t.Fatalf("new checkout change did not bypass Retry-After hold: lists=%d, want 2", len(hub.lists))
	}
}
