package hubclient

import (
	"context"
	"errors"
	"net/http"
	"time"
)

type listBatchTransport func(*http.Request) (*http.Response, error)

func (f listBatchTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type V4Worktree struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}
type V4Location struct {
	Availability string `json:"availability,omitempty"`
	CWD          string `json:"cwd,omitempty"`
	Root         string `json:"root,omitempty"`
	Source       string `json:"source,omitempty"`
	ObservedAt   string `json:"observedAt,omitempty"`
	Head         string `json:"head,omitempty"`
	Evidence     string `json:"evidence,omitempty"`
}
type V4ListItem struct {
	LocationVersion int64       `json:"locationVersion,omitempty"`
	Worktree        *V4Worktree `json:"worktree,omitempty"`
	MainCheckout    bool        `json:"mainCheckout,omitempty"`
	Location        *V4Location `json:"location,omitempty"`
	V4Session
	ActivityAt   time.Time `json:"activityAt"`
	ContentBytes int64     `json:"contentBytes"`
}

type V4ListResult struct {
	LocalKeyHash string        `json:"localKeyHash"`
	SessionID    string        `json:"sessionId,omitempty"`
	State        string        `json:"state"`
	Code         string        `json:"code,omitempty"`
	RetryAfter   time.Duration `json:"-"`
}

func (c *Client) V4ListBatch(ctx context.Context, items []V4ListItem) ([]V4ListResult, error) {
	if len(items) < 1 || len(items) > 50 {
		return nil, errors.New("v4 listing batch must contain 1 to 50 items")
	}
	if !c.configured() {
		return nil, ErrNotPaired
	}
	httpClient := c.httpClient()
	base := httpClient.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	var status int
	var retryHeader string
	httpClient.Transport = listBatchTransport(func(req *http.Request) (*http.Response, error) {
		resp, err := base.RoundTrip(req)
		if err == nil {
			status = resp.StatusCode
			retryHeader = resp.Header.Get("Retry-After")
		}
		return resp, err
	})
	var result struct {
		Results []V4ListResult `json:"results"`
	}
	err := (&Client{BaseURL: c.BaseURL, HTTP: httpClient, Credentials: c.Credentials}).v4Request(ctx, http.MethodPost, "/v4/sessions:list-batch", struct {
		Items []V4ListItem `json:"items"`
	}{items}, &result)
	if err == nil && status == http.StatusMultiStatus {
		if retryAfter := parseRetryAfter(retryHeader, time.Now()); retryAfter > 0 {
			for i := range result.Results {
				result.Results[i].RetryAfter = retryAfter
			}
		}
	}
	return result.Results, err
}
