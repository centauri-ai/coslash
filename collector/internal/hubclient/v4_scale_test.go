package hubclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestV4ListItemUsesFrozenWireFields(t *testing.T) {
	item := V4ListItem{V4Session: V4Session{InstallID: "install", LocalKeyHash: "key", Agent: "codex", Title: "title"},
		ActivityAt: time.Date(2026, 9, 29, 12, 0, 0, 0, time.UTC), ContentBytes: 42}
	data, err := json.Marshal(item)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{"installId", "localKeyHash", "agent", "title", "activityAt", "contentBytes"} {
		if _, ok := fields[required]; !ok {
			t.Fatalf("missing %s in %s", required, data)
		}
	}
	if _, ok := fields["live"]; ok {
		t.Fatalf("uncontracted live field in %s", data)
	}
}

func TestV4ListBatchRejectsInvalidCountBeforeRequest(t *testing.T) {
	client := &Client{}
	for _, count := range []int{0, 51} {
		if _, err := client.V4ListBatch(context.Background(), make([]V4ListItem, count)); err == nil {
			t.Fatalf("accepted %d listing items", count)
		}
	}
}

func TestV4ListBatchReadsRetryAfterFrom207(t *testing.T) {
	var status int
	var retryHeader string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v4/sessions:list-batch" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if retryHeader != "" {
			w.Header().Set("Retry-After", retryHeader)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status >= 400 {
			_, _ = io.WriteString(w, `{"code":"rate_limited"}`)
			return
		}
		_, _ = io.WriteString(w, `{"results":[{"localKeyHash":"key-1","sessionId":"ses_1","state":"existing"}]}`)
	}))
	defer server.Close()
	base, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := &Client{BaseURL: base, Credentials: &memoryCredentials{}}
	items := []V4ListItem{{V4Session: V4Session{InstallID: "install", LocalKeyHash: "key-1", Agent: "codex", Title: "Title"}, ActivityAt: time.Now().UTC()}}

	for _, tc := range []struct {
		name   string
		status int
		header string
		want   time.Duration
	}{
		{name: "207 with hint", status: http.StatusMultiStatus, header: "120", want: 2 * time.Minute},
		{name: "207 without hint", status: http.StatusMultiStatus, header: "", want: 0},
		{name: "207 disabled zero", status: http.StatusMultiStatus, header: "0", want: 0},
		{name: "207 invalid header", status: http.StatusMultiStatus, header: "not-a-duration", want: 0},
		{name: "200 ignores hint", status: http.StatusOK, header: "120", want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, retryHeader = tc.status, tc.header
			results, err := client.V4ListBatch(context.Background(), items)
			if err != nil {
				t.Fatal(err)
			}
			if len(results) != 1 || results[0].RetryAfter != tc.want || results[0].SessionID != "ses_1" {
				t.Fatalf("results = %+v, want RetryAfter=%s", results, tc.want)
			}
			encoded, err := json.Marshal(results[0])
			if err != nil {
				t.Fatal(err)
			}
			var wire map[string]any
			if err := json.Unmarshal(encoded, &wire); err != nil {
				t.Fatal(err)
			}
			if _, ok := wire["retryAfter"]; ok {
				t.Fatalf("unexpected retryAfter field in wire JSON: %s", encoded)
			}
		})
	}

	status, retryHeader = http.StatusTooManyRequests, "5"
	_, err = client.V4ListBatch(context.Background(), items)
	var problem V4Problem
	if !errors.As(err, &problem) || problem.HTTPStatus != http.StatusTooManyRequests || problem.RetryAfter != 5*time.Second {
		t.Fatalf("429 problem = %+v (err=%v), want 429 with 5s RetryAfter", problem, err)
	}
}
