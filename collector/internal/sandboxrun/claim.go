// Package sandboxrun claims a Hub sandbox run and uploads one run's sessions.
//
// The owner's agent enrolls the run through MCP and passes the single-use
// enrollment code to the sandbox. The sandbox exchanges it for a run
// credential that can only upload this run's sessions to the owner's personal
// space, and expires with the run.
package sandboxrun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	enrollmentPrefix = "csl_ec_"
	credentialPrefix = "csl_sbx_"
)

var tokenBody = regexp.MustCompile(`^[a-z2-7]{52}$`)

// ErrCodeRejected means Hub refused the enrollment code. Hub answers a used,
// expired, revoked or unknown code identically, and a Hub without sandbox
// runs answers the same way.
var ErrCodeRejected = errors.New("Hub rejected the enrollment code: it is used, expired, revoked or unknown, or this Hub does not offer sandbox runs; ask the owner's agent to enroll the sandbox again")

// Claim is the run identity a successful claim returns.
type Claim struct {
	RunID      string    `json:"runId"`
	Credential string    `json:"credential"`
	ExpiresAt  time.Time `json:"expiresAt"`
	Agent      string    `json:"agent,omitempty"`
}

// ValidCode reports whether code has the enrollment code format.
func ValidCode(code string) bool {
	body, ok := strings.CutPrefix(code, enrollmentPrefix)
	return ok && tokenBody.MatchString(body)
}

func validCredential(credential string) bool {
	body, ok := strings.CutPrefix(credential, credentialPrefix)
	return ok && tokenBody.MatchString(body)
}

// ParseHub accepts an HTTPS Hub origin, or plain HTTP on loopback for tests.
func ParseHub(raw string) (*url.URL, error) {
	hub, err := url.Parse(strings.TrimRight(raw, "/"))
	if err != nil || hub.Host == "" || hub.User != nil || hub.RawQuery != "" || hub.Fragment != "" ||
		(hub.Path != "" && hub.Path != "/") {
		return nil, errors.New("hub must be an origin such as https://hub.coslash.io")
	}
	if hub.Scheme != "https" && !(hub.Scheme == "http" && loopback(hub.Hostname())) {
		return nil, errors.New("hub must use https")
	}
	hub.Path = ""
	return hub, nil
}

func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ClaimRun exchanges a single-use enrollment code for the run credential.
func ClaimRun(ctx context.Context, client *http.Client, hub *url.URL, code string) (Claim, error) {
	if !ValidCode(code) {
		return Claim{}, errors.New("enrollment code must look like csl_ec_ followed by 52 characters")
	}
	body, err := json.Marshal(struct {
		Code string `json:"code"`
	}{code})
	if err != nil {
		return Claim{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hub.JoinPath("/v4/sandbox-runs:claim").String(), bytes.NewReader(body))
	if err != nil {
		return Claim{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	noRedirect := *client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := noRedirect.Do(req)
	if err != nil {
		return Claim{}, fmt.Errorf("reach Hub: %w", err)
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode == http.StatusUnauthorized:
		return Claim{}, ErrCodeRejected
	case response.StatusCode == http.StatusNotFound:
		return Claim{}, errors.New("this Hub does not offer sandbox runs yet")
	case response.StatusCode < 200 || response.StatusCode >= 300:
		return Claim{}, fmt.Errorf("Hub claim failed with HTTP %d", response.StatusCode)
	}
	var claim Claim
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<16)).Decode(&claim); err != nil {
		return Claim{}, errors.New("Hub returned an unreadable claim")
	}
	if id, err := uuid.Parse(claim.RunID); err != nil || id.String() != claim.RunID || !validCredential(claim.Credential) || claim.ExpiresAt.IsZero() {
		return Claim{}, errors.New("Hub returned an incomplete claim")
	}
	return claim, nil
}
