package main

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
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/centauri-ai/coslash/collector/internal/hubclient"
	"github.com/centauri-ai/coslash/collector/internal/settings"
)

const (
	hubUsage                    = "usage: coslash hub login [--hub URL] [--scope SCOPE ...] | logout | auth status [--json] | sessions [--agent A] [--repo R] [--limit N] [--space S] | search <text> [--limit N] [--space S] | handoff <id> [--space S] | tools | call <tool> '{…}'"
	hubDefaultURL               = "https://hub.coslash.io/mcp"
	hubAgentKeychainService     = "ai.coslash.hub-agent"
	hubAgentKeychainAccount     = "default"
	hubAgentDeviceGrant         = "urn:ietf:params:oauth:grant-type:device_code"
	hubAgentDefaultScope        = "hub:read"
	hubAgentRequestTimeout      = 20 * time.Second
	hubAgentRefreshLeeway       = 30 * time.Second
	hubAgentMaxResponseBytes    = 1 << 20
	hubAgentDefaultPollInterval = 5 * time.Second
)

type hubAgentCredential struct {
	HubURL       string    `json:"hub_url"`
	Issuer       string    `json:"issuer"`
	ClientID     string    `json:"client_id"`
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	ExpiresAt    time.Time `json:"expires_at"`
	// Scope is the grant the Hub returned: nil when unknown, such as in
	// credentials saved by older CLIs, and empty for a grant without scopes.
	Scope *string `json:"scope,omitempty"`
}

type hubOAuthEndpoints struct {
	Issuer                 string `json:"issuer"`
	RegistrationEndpoint   string `json:"registration_endpoint"`
	DeviceAuthorizationURL string `json:"device_authorization_endpoint"`
	TokenURL               string `json:"token_endpoint"`
	RevocationURL          string `json:"revocation_endpoint"`
}

type hubAgentCLI struct {
	output      io.Writer
	credentials hubclient.CredentialStore
	http        *http.Client
	now         func() time.Time
	sleep       func(context.Context, time.Duration) error
	pollEvery   time.Duration
	lockPath    string
}

func newHubAgentCLI(output io.Writer) *hubAgentCLI {
	lockPath, _ := hubAgentLockPath(runtime.GOOS)
	return &hubAgentCLI{
		output: output, credentials: hubAgentCredentialStore(runtime.GOOS),
		http: &http.Client{Timeout: hubAgentRequestTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		now:  time.Now, sleep: sleepHubContext, pollEvery: hubAgentDefaultPollInterval, lockPath: lockPath,
	}
}

func hubAgentCredentialStore(goos string) hubclient.CredentialStore {
	if goos == "linux" {
		return hubclient.FileCredentialStore{Path: filepath.Join(settings.Home(), "hub-credentials", "agent-access")}
	}
	if goos == "darwin" {
		return hubclient.SealedFileCredentialStore{
			Path:     filepath.Join(settings.Home(), "hub-credentials", "agent-access.enc"),
			Keychain: hubclient.OSKeychain{Service: hubAgentKeychainService, Account: hubAgentKeychainAccount},
		}
	}
	return hubclient.OSKeychain{Service: hubAgentKeychainService, Account: hubAgentKeychainAccount}
}

func runHubCLI(output io.Writer, args []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	return newHubAgentCLI(output).run(ctx, args)
}

func (c *hubAgentCLI) run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New(hubUsage)
	}
	switch args[0] {
	case "login":
		options, err := parseHubLoginArgs(args[1:])
		if err != nil {
			return err
		}
		return c.login(ctx, options.HubURL, strings.Join(options.Scopes, " "))
	case "logout":
		if len(args) != 1 {
			return errors.New(hubUsage)
		}
		return c.logout(ctx)
	case "tools":
		if len(args) != 1 {
			return errors.New(hubUsage)
		}
		return c.listTools(ctx)
	case "sessions":
		words, arguments, err := parseHubQueryArgs(args[1:], "agent", "repo", "limit", "space")
		if err != nil || words != "" {
			return errors.New(hubUsage)
		}
		return c.callTool(ctx, "coslash_list_sessions", mustMarshalHubArguments(arguments))
	case "handoff":
		id, arguments, err := parseHubQueryArgs(args[1:], "space")
		if err != nil || id == "" || strings.Contains(id, " ") {
			return errors.New(hubUsage)
		}
		arguments["id"] = id
		return c.printHandoff(ctx, mustMarshalHubArguments(arguments))
	case "search":
		query, arguments, err := parseHubQueryArgs(args[1:], "limit", "space")
		if err != nil || query == "" {
			return errors.New(hubUsage)
		}
		arguments["query"] = query
		if _, ok := arguments["limit"]; !ok {
			arguments["limit"] = defaultListLimit
		}
		return c.callTool(ctx, "coslash_search_sessions", mustMarshalHubArguments(arguments))
	case "call":
		if len(args) != 3 || !validHubToolName(args[1]) {
			return errors.New(hubUsage)
		}
		arguments := json.RawMessage(args[2])
		var object map[string]json.RawMessage
		if err := json.Unmarshal(arguments, &object); err != nil || object == nil {
			return errors.New("tool arguments must be a JSON object")
		}
		return c.callTool(ctx, args[1], arguments)
	default:
		return errors.New(hubUsage)
	}
}

type hubLoginOptions struct {
	HubURL string
	Scopes []string
}

func parseHubLoginArgs(args []string) (hubLoginOptions, error) {
	options := hubLoginOptions{HubURL: hubDefaultURL}
	var scopes []string
	seenScopes := map[string]bool{}
	seenHub := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--hub":
			if seenHub || i+1 >= len(args) {
				return hubLoginOptions{}, errors.New(hubUsage)
			}
			seenHub = true
			i++
			options.HubURL = args[i]
		case "--scope":
			if i+1 >= len(args) {
				return hubLoginOptions{}, errors.New(hubUsage)
			}
			i++
			scope := args[i]
			if !validHubAgentScope(scope) || seenScopes[scope] {
				return hubLoginOptions{}, errors.New("Hub scope is invalid or repeated")
			}
			seenScopes[scope] = true
			scopes = append(scopes, scope)
		default:
			return hubLoginOptions{}, errors.New(hubUsage)
		}
	}
	if _, err := validateHubURL(options.HubURL); err != nil {
		return hubLoginOptions{}, err
	}
	if len(scopes) == 0 {
		scopes = strings.Fields(hubAgentDefaultScope)
	}
	options.Scopes = scopes
	return options, nil
}

func validHubAgentScope(scope string) bool {
	switch scope {
	case "hub:read", "hub:write", "hub:share", "hub:admin":
		return true
	default:
		return false
	}
}

func validHubToolName(value string) bool {
	if !strings.HasPrefix(value, "coslash_") || len(value) <= len("coslash_") || len(value) > 64 {
		return false
	}
	for _, character := range value {
		if character != '_' && (character < 'a' || character > 'z') && (character < '0' || character > '9') {
			return false
		}
	}
	return true
}

func validateHubURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Path != "/mcp" {
		return nil, errors.New("Hub URL must be an absolute /mcp endpoint")
	}
	if err := validateHubWebURL(parsed); err != nil {
		return nil, errors.New("Hub URL must use HTTPS outside loopback development")
	}
	return parsed, nil
}

func validateHubWebURL(parsed *url.URL) error {
	if parsed == nil || parsed.Host == "" || parsed.User != nil {
		return errors.New("invalid Hub URL")
	}
	if parsed.Scheme == "https" {
		return nil
	}
	if parsed.Scheme == "http" {
		ip := net.ParseIP(parsed.Hostname())
		if strings.EqualFold(parsed.Hostname(), "localhost") || ip != nil && ip.IsLoopback() {
			return nil
		}
	}
	return errors.New("Hub URL must use HTTPS outside loopback development")
}

func (c *hubAgentCLI) discover(ctx context.Context, hubURL string) (hubOAuthEndpoints, error) {
	resource, err := validateHubURL(hubURL)
	if err != nil {
		return hubOAuthEndpoints{}, err
	}
	resourceURL := *resource
	resourceURL.Path = "/.well-known/oauth-protected-resource/mcp"
	resourceURL.RawPath = ""
	var protected struct {
		Resource             string   `json:"resource"`
		AuthorizationServers []string `json:"authorization_servers"`
	}
	if err := c.getJSON(ctx, resourceURL.String(), &protected); err != nil {
		return hubOAuthEndpoints{}, fmt.Errorf("discover Hub authorization server: %w", err)
	}
	if protected.Resource != hubURL || len(protected.AuthorizationServers) == 0 {
		return hubOAuthEndpoints{}, errors.New("Hub authorization metadata does not match the selected /mcp URL")
	}
	issuerURL, err := validateIssuerURL(protected.AuthorizationServers[0], resource)
	if err != nil {
		return hubOAuthEndpoints{}, err
	}
	metadataURL := *issuerURL
	metadataURL.Path = "/.well-known/oauth-authorization-server"
	metadataURL.RawPath = ""
	var endpoints hubOAuthEndpoints
	if err := c.getJSON(ctx, metadataURL.String(), &endpoints); err != nil {
		return hubOAuthEndpoints{}, fmt.Errorf("read Hub OAuth metadata: %w", err)
	}
	if endpoints.Issuer != strings.TrimRight(issuerURL.String(), "/") {
		return hubOAuthEndpoints{}, errors.New("Hub OAuth issuer metadata does not match the authorization server")
	}
	for _, endpoint := range []string{endpoints.RegistrationEndpoint, endpoints.DeviceAuthorizationURL, endpoints.TokenURL, endpoints.RevocationURL} {
		if err := validateOAuthEndpoint(endpoint, issuerURL); err != nil {
			return hubOAuthEndpoints{}, err
		}
	}
	return endpoints, nil
}

func validateIssuerURL(raw string, resource *url.URL) (*url.URL, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Path != "" && parsed.Path != "/" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("Hub authorization server URL is invalid")
	}
	if err := validateHubWebURL(parsed); err != nil {
		return nil, errors.New("Hub authorization server must use HTTPS outside loopback development")
	}
	if resource.Scheme == "https" && parsed.Scheme != "https" {
		return nil, errors.New("Hub authorization server must use HTTPS")
	}
	return parsed, nil
}

func validateOAuthEndpoint(raw string, issuer *url.URL) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Scheme != issuer.Scheme || !strings.EqualFold(parsed.Host, issuer.Host) {
		return errors.New("Hub OAuth endpoint does not match its authorization server")
	}
	if err := validateHubWebURL(parsed); err != nil {
		return errors.New("Hub OAuth endpoint must use HTTPS outside loopback development")
	}
	return nil
}

func (c *hubAgentCLI) login(ctx context.Context, hubURL, scope string) error {
	if _, err := validateHubURL(hubURL); err != nil {
		return err
	}
	var revision uint64
	if err := c.withCredentialLock(ctx, func(_ context.Context, lock *os.File) error {
		var err error
		revision, err = advanceHubAgentRevision(lock)
		return err
	}); err != nil {
		return err
	}
	endpoints, err := c.discover(ctx, hubURL)
	if err != nil {
		return err
	}
	registration, err := c.postJSON(ctx, endpoints.RegistrationEndpoint, map[string]any{
		"client_name": "coSlash Local CLI", "redirect_uris": []string{"http://127.0.0.1"},
	})
	if err != nil {
		return fmt.Errorf("register coSlash Hub CLI: %w", err)
	}
	var client struct {
		ClientID string `json:"client_id"`
	}
	if err := json.Unmarshal(registration, &client); err != nil || client.ClientID == "" {
		return errors.New("Hub did not return a client ID")
	}
	deviceResponse, err := c.postForm(ctx, endpoints.DeviceAuthorizationURL, url.Values{
		"client_id": {client.ClientID}, "resource": {hubURL}, "scope": {scope},
	})
	if err != nil {
		return fmt.Errorf("start Hub device authorization: %w", err)
	}
	var device struct {
		DeviceCode              string `json:"device_code"`
		UserCode                string `json:"user_code"`
		VerificationURI         string `json:"verification_uri"`
		VerificationURIComplete string `json:"verification_uri_complete"`
		ExpiresIn               int    `json:"expires_in"`
		Interval                int    `json:"interval"`
	}
	if err := json.Unmarshal(deviceResponse, &device); err != nil || device.DeviceCode == "" || device.UserCode == "" || device.ExpiresIn < 1 {
		return errors.New("Hub returned an invalid device authorization response")
	}
	if !validHubUserCode(device.UserCode) || device.ExpiresIn > 900 || device.Interval < 0 || device.Interval > 60 {
		return errors.New("Hub returned an invalid device authorization response")
	}
	verificationURI := device.VerificationURIComplete
	if verificationURI == "" {
		verificationURI = device.VerificationURI
	}
	if err := validateHubLinkURL(verificationURI, endpoints.Issuer); err != nil {
		return err
	}
	fmt.Fprintf(c.output, "Open %s\nEnter code: %s\nWaiting for Hub approval...\n", verificationURI, device.UserCode)
	interval := time.Duration(device.Interval) * time.Second
	if interval < time.Second {
		interval = hubAgentDefaultPollInterval
	}
	deadline := c.now().Add(time.Duration(device.ExpiresIn) * time.Second)
	tokens, err := c.pollDeviceToken(ctx, endpoints, hubURL, client.ClientID, device.DeviceCode, interval, deadline)
	if err != nil {
		return err
	}
	credential := hubAgentCredential{
		HubURL: hubURL, Issuer: endpoints.Issuer, ClientID: client.ClientID,
		AccessToken: tokens.AccessToken, RefreshToken: tokens.RefreshToken,
		ExpiresAt: c.now().Add(time.Duration(tokens.ExpiresIn) * time.Second), Scope: tokens.Scope,
	}
	if credential.Scope == nil {
		credential.Scope = &scope
	}
	err = c.withCredentialLock(ctx, func(ctx context.Context, lock *os.File) error {
		current, err := readHubAgentRevision(lock)
		if err != nil {
			return err
		}
		if current != revision {
			return errHubLoginSuperseded
		}
		if err := c.saveCredentialInTransaction(ctx, credential); err != nil {
			return fmt.Errorf("save Hub credentials: %w", err)
		}
		stored, err := c.loadCredentialInTransaction(ctx)
		if err != nil || stored.AccessToken != credential.AccessToken || stored.RefreshToken != credential.RefreshToken || stored.HubURL != credential.HubURL || !slices.Equal(hubScopeValues(stored.Scope), hubScopeValues(credential.Scope)) {
			return errors.New("Hub credentials were not retained; disconnect this CLI in Hub and try again")
		}
		return nil
	})
	if err != nil {
		// Consent was granted but these tokens will not be used.
		c.revokeBestEffort(ctx, endpoints, credential)
		return err
	}
	fmt.Fprintln(c.output, "Connected to coSlash Hub.")
	if credential.RefreshToken == "" {
		fmt.Fprintf(c.output, "Hub did not issue a refresh token; access expires in %s and will need another device login.\n", time.Duration(tokens.ExpiresIn)*time.Second)
	}
	return nil
}

func validHubUserCode(value string) bool {
	if len(value) < 4 || len(value) > 16 {
		return false
	}
	for _, character := range value {
		if character != '-' && (character < 'A' || character > 'Z') && (character < '0' || character > '9') {
			return false
		}
	}
	return true
}

func validateVerificationURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" || strings.ContainsAny(raw, "\r\n\t") {
		return errors.New("Hub returned an invalid device verification URL")
	}
	if err := validateHubWebURL(parsed); err != nil {
		return errors.New("Hub verification URL must use HTTPS outside loopback development")
	}
	return nil
}

func validateHubLinkURL(raw, issuer string) error {
	if err := validateVerificationURL(raw); err != nil {
		return err
	}
	link, _ := url.Parse(raw)
	issuerURL, _ := url.Parse(issuer)
	if !strings.EqualFold(link.Scheme, issuerURL.Scheme) || !strings.EqualFold(link.Host, issuerURL.Host) {
		return errors.New("Hub link does not match its authorization server")
	}
	return nil
}

type hubOAuthToken struct {
	AccessToken  string  `json:"access_token"`
	RefreshToken string  `json:"refresh_token"`
	TokenType    string  `json:"token_type"`
	ExpiresIn    int     `json:"expires_in"`
	Scope        *string `json:"scope"`
}

func (c *hubAgentCLI) pollDeviceToken(ctx context.Context, endpoints hubOAuthEndpoints, resource, clientID, deviceCode string, interval time.Duration, deadline time.Time) (hubOAuthToken, error) {
	for c.now().Before(deadline) {
		data, err := c.postForm(ctx, endpoints.TokenURL, url.Values{
			"grant_type": {hubAgentDeviceGrant}, "device_code": {deviceCode},
			"client_id": {clientID}, "resource": {resource},
		})
		if err == nil {
			var tokens hubOAuthToken
			if json.Unmarshal(data, &tokens) != nil || tokens.AccessToken == "" || tokens.ExpiresIn < 1 || tokens.ExpiresIn > 86400 || !strings.EqualFold(tokens.TokenType, "bearer") {
				return hubOAuthToken{}, errors.New("Hub returned an invalid access token")
			}
			return tokens, nil
		}
		var oauthErr *hubOAuthError
		if !errors.As(err, &oauthErr) {
			return hubOAuthToken{}, fmt.Errorf("poll Hub device authorization: %w", err)
		}
		switch oauthErr.Code {
		case "authorization_pending", "temporarily_unavailable":
		case "slow_down":
			interval += 5 * time.Second
		case "access_denied":
			return hubOAuthToken{}, errors.New("Hub device authorization was denied")
		case "expired_token":
			return hubOAuthToken{}, errors.New("Hub device authorization expired; run coslash hub login again")
		default:
			return hubOAuthToken{}, fmt.Errorf("Hub device authorization failed: %s", safeHubErrorCode(oauthErr.Code))
		}
		if err := c.sleep(ctx, interval); err != nil {
			return hubOAuthToken{}, err
		}
	}
	return hubOAuthToken{}, errors.New("Hub device authorization expired; run coslash hub login again")
}

func (c *hubAgentCLI) logout(ctx context.Context) error {
	return c.withCredentialLock(ctx, func(ctx context.Context, lock *os.File) error {
		if _, err := advanceHubAgentRevision(lock); err != nil {
			return err
		}
		return c.logoutInTransaction(ctx)
	})
}

func (c *hubAgentCLI) logoutInTransaction(ctx context.Context) error {
	credential, err := c.loadCredentialInTransaction(ctx)
	if err != nil && !errors.Is(err, hubclient.ErrNotPaired) {
		if deleteErr := c.credentials.Delete(ctx); deleteErr != nil {
			return fmt.Errorf("delete unreadable Hub credentials: %w", deleteErr)
		}
		return errors.New("local credentials were removed, but Hub could not revoke the token; revoke this client in Hub settings")
	}
	var revokeErr error
	if err == nil {
		token := credential.RefreshToken
		if token == "" {
			token = credential.AccessToken
		}
		if token != "" {
			endpoints, discoverErr := c.discover(ctx, credential.HubURL)
			if discoverErr == nil {
				_, revokeErr = c.postForm(ctx, endpoints.RevocationURL, url.Values{"client_id": {credential.ClientID}, "token": {token}})
			} else {
				revokeErr = discoverErr
			}
		}
	}
	if err := c.credentials.Delete(ctx); err != nil {
		return fmt.Errorf("delete Hub credentials: %w", err)
	}
	fmt.Fprintln(c.output, "Hub credentials removed.")
	if revokeErr != nil {
		return errors.New("local credentials were removed, but Hub could not revoke the token; revoke this client in Hub settings")
	}
	return nil
}

// parseHubQueryArgs splits words from the named --flag value pairs. Words
// join into one query; --limit must be a positive integer.
func parseHubQueryArgs(args []string, flags ...string) (string, map[string]any, error) {
	arguments := map[string]any{}
	var words []string
	for index := 0; index < len(args); index++ {
		name, isFlag := strings.CutPrefix(args[index], "--")
		if !isFlag {
			words = append(words, args[index])
			continue
		}
		if !slices.Contains(flags, name) || index+1 == len(args) {
			return "", nil, errors.New(hubUsage)
		}
		index++
		if name != "limit" {
			arguments[name] = args[index]
			continue
		}
		limit, err := strconv.Atoi(args[index])
		if err != nil || limit < 1 {
			return "", nil, errors.New(hubUsage)
		}
		arguments[name] = limit
	}
	return strings.TrimSpace(strings.Join(words, " ")), arguments, nil
}

func mustMarshalHubArguments(arguments map[string]any) json.RawMessage {
	data, _ := json.Marshal(arguments)
	return data
}

func (c *hubAgentCLI) listTools(ctx context.Context) error {
	result, err := c.mcpRequest(ctx, "tools/list", map[string]any{})
	if err != nil {
		return err
	}
	var response map[string]json.RawMessage
	if err := json.Unmarshal(result, &response); err != nil {
		return errors.New("Hub returned an invalid tools/list result")
	}
	rawTools, ok := response["tools"]
	if !ok {
		return errors.New("Hub returned an invalid tools/list result")
	}
	var tools []any
	if err := json.Unmarshal(rawTools, &tools); err != nil {
		return errors.New("Hub returned an invalid tools/list result")
	}
	return writeHubJSON(c.output, tools)
}

func (c *hubAgentCLI) callTool(ctx context.Context, name string, arguments json.RawMessage) error {
	result, err := c.mcpToolCall(ctx, name, arguments)
	if err != nil {
		return err
	}
	payload, err := hubToolPayload(result)
	if err != nil {
		return err
	}
	if result.IsError {
		code, data := hubToolError(payload)
		if code != "CONFIRMATION_REQUIRED" {
			return c.toolFailure(name, payload)
		}
		return c.confirmToolCall(ctx, name, arguments, data)
	}
	return writeHubJSON(c.output, payload)
}

func (c *hubAgentCLI) toolFailure(name string, payload any) error {
	_ = writeHubJSON(c.output, payload)
	code, _ := hubToolError(payload)
	if code == "" {
		return fmt.Errorf("Hub tool %s failed", name)
	}
	return fmt.Errorf("Hub tool %s failed (%s)", name, safeHubErrorCode(code))
}

// isTextJoiner reports the zero-width joiner and non-joiner, which shape emoji
// and scripts and cannot reorder or hide terminal text.
func isTextJoiner(character rune) bool {
	return character == '\u200c' || character == '\u200d'
}

// printHandoff prints the handoff Markdown, like the local handoff command,
// without the terminal control characters that untrusted session text can hold.
func (c *hubAgentCLI) printHandoff(ctx context.Context, arguments json.RawMessage) error {
	const name = "coslash_get_handoff"
	result, err := c.mcpToolCall(ctx, name, arguments)
	if err != nil {
		return err
	}
	payload, err := hubToolPayload(result)
	if err != nil {
		return err
	}
	object, _ := payload.(map[string]any)
	handoff, ok := object["handoff"].(string)
	if result.IsError || !ok {
		return c.toolFailure(name, payload)
	}
	handoff = strings.Map(func(character rune) rune {
		if character != '\n' && character != '\t' && (unicode.IsControl(character) || unicode.Is(unicode.Cf, character) && !isTextJoiner(character)) {
			return -1
		}
		return character
	}, handoff)
	_, err = fmt.Fprintln(c.output, strings.TrimSuffix(handoff, "\n"))
	return err
}

type hubMCPToolResult struct {
	IsError           bool            `json:"isError"`
	StructuredContent json.RawMessage `json:"structuredContent"`
	Content           []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

func hubToolPayload(result hubMCPToolResult) (any, error) {
	if len(result.StructuredContent) > 0 && string(result.StructuredContent) != "null" {
		var value any
		if err := json.Unmarshal(result.StructuredContent, &value); err != nil {
			return nil, errors.New("Hub returned invalid structured tool content")
		}
		return value, nil
	}
	for _, item := range result.Content {
		if item.Type == "text" {
			var value any
			if json.Unmarshal([]byte(item.Text), &value) == nil {
				return value, nil
			}
			return item.Text, nil
		}
	}
	return nil, errors.New("Hub returned an empty tool result")
}

func hubToolError(payload any) (string, map[string]any) {
	root, ok := payload.(map[string]any)
	if !ok {
		return "", nil
	}
	data, ok := root["error"].(map[string]any)
	if !ok {
		data = root
	}
	code, _ := data["code"].(string)
	return code, data
}

func (c *hubAgentCLI) confirmToolCall(ctx context.Context, tool string, arguments json.RawMessage, failure map[string]any) error {
	approvalURL, _ := failure["approve_url"].(string)
	actionID, _ := failure["action_id"].(string)
	seconds, _ := failure["expires_in_s"].(float64)
	if approvalURL == "" || actionID == "" || seconds < 1 || seconds > 300 {
		return errors.New("Hub requested approval without a valid action link")
	}
	credential, err := c.loadCredential(ctx)
	if err != nil {
		return err
	}
	if err := validateHubLinkURL(approvalURL, credential.Issuer); err != nil {
		return errors.New("Hub returned an invalid approval URL")
	}
	fmt.Fprintf(c.output, "Human approval required. Open %s\n", approvalURL)
	deadline := c.now().Add(time.Duration(seconds) * time.Second)
	for c.now().Before(deadline) {
		if err := c.sleep(ctx, c.pollEvery); err != nil {
			return err
		}
		result, err := c.mcpToolCall(ctx, "coslash_get_action", json.RawMessage(fmt.Sprintf(`{"action_id":%q}`, actionID)))
		if err != nil {
			return fmt.Errorf("check Hub approval: %w", err)
		}
		payload, err := hubToolPayload(result)
		if err != nil {
			return err
		}
		if result.IsError {
			return errors.New("Hub rejected the action status request")
		}
		status, _ := payload.(map[string]any)
		state, _ := status["state"].(string)
		switch state {
		case "pending":
			continue
		case "denied":
			return errors.New("Hub action was denied")
		case "expired":
			return errors.New("Hub approval expired")
		case "completed":
			if value, ok := status["result"]; ok {
				return writeHubJSON(c.output, value)
			}
			return errors.New("Hub action completed without a result")
		case "approved":
			retry, err := c.mcpToolCall(ctx, tool, arguments)
			if err != nil {
				return err
			}
			retryPayload, err := hubToolPayload(retry)
			if err != nil {
				return err
			}
			if retry.IsError {
				_ = writeHubJSON(c.output, retryPayload)
				code, _ := hubToolError(retryPayload)
				if code == "" {
					return errors.New("Hub action could not be completed")
				}
				return fmt.Errorf("Hub action could not be completed (%s)", safeHubErrorCode(code))
			}
			return writeHubJSON(c.output, retryPayload)
		default:
			return errors.New("Hub returned an unknown action status")
		}
	}
	return errors.New("Hub approval expired")
}

func (c *hubAgentCLI) mcpToolCall(ctx context.Context, name string, arguments json.RawMessage) (hubMCPToolResult, error) {
	var result hubMCPToolResult
	request := map[string]any{"name": name, "arguments": json.RawMessage(arguments)}
	response, err := c.mcpRequest(ctx, "tools/call", request)
	if err != nil {
		return result, err
	}
	if err := json.Unmarshal(response, &result); err != nil {
		return result, errors.New("Hub returned an invalid tool result")
	}
	return result, nil
}

type hubRPCError struct {
	Code int `json:"code"`
}

func (e *hubRPCError) Error() string { return fmt.Sprintf("Hub MCP request failed (%d)", e.Code) }

func (c *hubAgentCLI) mcpRequest(ctx context.Context, method string, params any) (json.RawMessage, error) {
	credential, err := c.loadCredential(ctx)
	var lockErr *hubCredentialLockError
	if errors.As(err, &lockErr) {
		return nil, err
	}
	if err != nil {
		return nil, errors.New("Hub is not logged in; run coslash hub login")
	}
	result, _, err := c.mcpRequestWith(ctx, credential, method, params)
	return result, err
}

// mcpRequestWith sends one MCP request with the connection in snapshot,
// refreshing when it expired and retrying once after an HTTP 401. It returns
// the credential it last used.
func (c *hubAgentCLI) mcpRequestWith(ctx context.Context, snapshot hubAgentCredential, method string, params any) (json.RawMessage, hubAgentCredential, error) {
	credential, err := c.refreshIfNeeded(ctx, snapshot, false)
	if err != nil {
		return nil, snapshot, err
	}
	result, status, err := c.sendMCP(ctx, credential, method, params)
	if err != nil {
		return nil, credential, err
	}
	if status == http.StatusUnauthorized {
		credential, err = c.refreshIfNeeded(ctx, credential, true)
		if errors.Is(err, errHubRefreshUnavailable) {
			// The Hub rejected an unexpired token that cannot be refreshed.
			return nil, snapshot, &hubHTTPStatusError{Status: http.StatusUnauthorized, MCP: true, message: err.Error()}
		}
		if err != nil {
			return nil, snapshot, err
		}
		result, status, err = c.sendMCP(ctx, credential, method, params)
		if err != nil {
			return nil, credential, err
		}
	}
	if status != http.StatusOK {
		return nil, credential, &hubHTTPStatusError{Status: status, MCP: true}
	}
	var response struct {
		Error  *hubRPCError    `json:"error"`
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(result, &response) != nil {
		return nil, credential, errors.New("Hub returned an invalid JSON-RPC response")
	}
	if response.Error != nil {
		return nil, credential, response.Error
	}
	if len(response.Result) == 0 {
		return nil, credential, errors.New("Hub returned an empty JSON-RPC result")
	}
	return response.Result, credential, nil
}

func (c *hubAgentCLI) sendMCP(ctx context.Context, credential hubAgentCredential, method string, params any) ([]byte, int, error) {
	requestBody, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": method, "params": params,
	})
	if err != nil {
		return nil, 0, errors.New("encode Hub MCP request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, credential.HubURL, bytes.NewReader(requestBody))
	if err != nil {
		return nil, 0, errors.New("create Hub MCP request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+credential.AccessToken)
	response, err := c.http.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("connect to Hub MCP: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, hubAgentMaxResponseBytes+1))
	if err != nil {
		return nil, response.StatusCode, fmt.Errorf("read Hub MCP response: %w", err)
	}
	if len(body) > hubAgentMaxResponseBytes {
		return nil, response.StatusCode, errors.New("read Hub MCP response")
	}
	return body, response.StatusCode, nil
}

// refreshIfNeeded returns a usable credential for the connection in snapshot.
// It reloads the stored credential under the Hub credential lock so that only
// one process rotates a refresh token; replaying a rotated token revokes the
// whole token family on the Hub. force refreshes after the Hub rejected
// snapshot's access token, unless another process already replaced it.
func (c *hubAgentCLI) refreshIfNeeded(ctx context.Context, snapshot hubAgentCredential, force bool) (hubAgentCredential, error) {
	if !force && c.credentialFresh(snapshot) {
		return snapshot, nil
	}
	var refreshed hubAgentCredential
	err := c.withCredentialLock(ctx, func(ctx context.Context, _ *os.File) error {
		current, err := c.loadCredentialInTransaction(ctx)
		if errors.Is(err, hubclient.ErrNotPaired) {
			return errHubConnectionChanged
		}
		if err != nil {
			return err
		}
		if !sameHubConnection(current, snapshot) {
			return errHubConnectionChanged
		}
		if current.AccessToken != snapshot.AccessToken && c.credentialFresh(current) {
			refreshed = current
			return nil
		}
		refreshed, err = c.rotateCredentialInTransaction(ctx, current)
		return err
	})
	return refreshed, err
}

func (c *hubAgentCLI) credentialFresh(credential hubAgentCredential) bool {
	return credential.ExpiresAt.After(c.now().Add(hubAgentRefreshLeeway))
}

// sameHubConnection reports whether two credentials belong to one login. A
// refresh keeps the client; every login registers a new one.
func sameHubConnection(left, right hubAgentCredential) bool {
	return left.HubURL == right.HubURL && left.Issuer == right.Issuer && left.ClientID == right.ClientID
}

// rotateCredentialInTransaction exchanges credential's refresh token and saves
// the result. The caller must hold the Hub credential lock.
func (c *hubAgentCLI) rotateCredentialInTransaction(ctx context.Context, credential hubAgentCredential) (hubAgentCredential, error) {
	if credential.RefreshToken == "" {
		return hubAgentCredential{}, errHubRefreshUnavailable
	}
	endpoints, err := c.discover(ctx, credential.HubURL)
	if err != nil {
		return hubAgentCredential{}, err
	}
	data, err := c.postForm(ctx, endpoints.TokenURL, url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {credential.RefreshToken},
		"client_id": {credential.ClientID}, "resource": {credential.HubURL},
	})
	if err != nil {
		return hubAgentCredential{}, fmt.Errorf("refresh Hub access: %w", err)
	}
	var tokens hubOAuthToken
	if json.Unmarshal(data, &tokens) != nil || tokens.AccessToken == "" || tokens.RefreshToken == "" || tokens.ExpiresIn < 1 || tokens.ExpiresIn > 86400 || !strings.EqualFold(tokens.TokenType, "bearer") {
		return hubAgentCredential{}, errors.New("Hub returned an invalid refreshed token")
	}
	credential.AccessToken = tokens.AccessToken
	credential.RefreshToken = tokens.RefreshToken
	credential.ExpiresAt = c.now().Add(time.Duration(tokens.ExpiresIn) * time.Second)
	if tokens.Scope != nil {
		credential.Scope = tokens.Scope
	}
	if err := c.saveCredentialInTransaction(ctx, credential); err != nil {
		return hubAgentCredential{}, fmt.Errorf("save refreshed Hub credentials: %w", err)
	}
	return credential, nil
}

// hubScopeValues distinguishes an unknown grant (nil) from an empty one.
func hubScopeValues(scope *string) []string {
	if scope == nil {
		return nil
	}
	return []string{*scope}
}

// loadCredential reads a snapshot of the stored credential under the Hub
// credential lock, so a concurrent save or legacy migration cannot interleave.
func (c *hubAgentCLI) loadCredential(ctx context.Context) (hubAgentCredential, error) {
	var credential hubAgentCredential
	err := c.withCredentialLock(ctx, func(ctx context.Context, _ *os.File) error {
		var err error
		credential, err = c.loadCredentialInTransaction(ctx)
		return err
	})
	return credential, err
}

// loadCredentialInTransaction requires the caller to hold the Hub credential lock.
func (c *hubAgentCLI) loadCredentialInTransaction(ctx context.Context) (hubAgentCredential, error) {
	value, err := c.credentials.Load(ctx)
	if errors.Is(err, hubclient.ErrNotPaired) {
		return hubAgentCredential{}, err
	}
	if err != nil {
		return hubAgentCredential{}, &hubCredentialStoreError{err: err}
	}
	var credential hubAgentCredential
	if json.Unmarshal([]byte(value), &credential) != nil || credential.HubURL == "" || credential.Issuer == "" || credential.ClientID == "" || credential.AccessToken == "" || credential.ExpiresAt.IsZero() {
		return hubAgentCredential{}, errHubStoredCredentialInvalid
	}
	if _, err := validateHubURL(credential.HubURL); err != nil {
		return hubAgentCredential{}, errHubStoredCredentialInvalid
	}
	return credential, nil
}

// saveCredentialInTransaction requires the caller to hold the Hub credential lock.
func (c *hubAgentCLI) saveCredentialInTransaction(ctx context.Context, credential hubAgentCredential) error {
	encoded, err := json.Marshal(credential)
	if err != nil {
		return errors.New("encode Hub credentials")
	}
	if err := c.credentials.Save(ctx, string(encoded)); err != nil {
		return &hubCredentialStoreError{err: err, save: true}
	}
	return nil
}

type hubOAuthError struct {
	Code string `json:"error"`
}

func (e *hubOAuthError) Error() string { return safeHubErrorCode(e.Code) }

func safeHubErrorCode(value string) string {
	if value == "" || len(value) > 64 {
		return "UNKNOWN"
	}
	for _, character := range value {
		if (character < 'a' || character > 'z') && (character < 'A' || character > 'Z') && (character < '0' || character > '9') && character != '_' {
			return "UNKNOWN"
		}
	}
	return value
}

func (c *hubAgentCLI) getJSON(ctx context.Context, endpoint string, target any) error {
	body, status, err := c.request(ctx, http.MethodGet, endpoint, "", nil)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return hubHTTPError(status, body)
	}
	if err := json.Unmarshal(body, target); err != nil {
		return errors.New("Hub returned invalid JSON metadata")
	}
	return nil
}

func (c *hubAgentCLI) postJSON(ctx context.Context, endpoint string, value any) ([]byte, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return nil, errors.New("encode Hub OAuth request")
	}
	response, status, err := c.request(ctx, http.MethodPost, endpoint, "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, hubHTTPError(status, response)
	}
	return response, nil
}

func (c *hubAgentCLI) postForm(ctx context.Context, endpoint string, values url.Values) ([]byte, error) {
	response, status, err := c.request(ctx, http.MethodPost, endpoint, "application/x-www-form-urlencoded", strings.NewReader(values.Encode()))
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, hubHTTPError(status, response)
	}
	return response, nil
}

func (c *hubAgentCLI) request(ctx context.Context, method, endpoint, contentType string, body io.Reader) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, 0, errors.New("create Hub request")
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Accept", "application/json")
	response, err := c.http.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("connect to Hub: %w", err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, hubAgentMaxResponseBytes+1))
	if err != nil {
		return nil, response.StatusCode, fmt.Errorf("read Hub response: %w", err)
	}
	if len(data) > hubAgentMaxResponseBytes {
		return nil, response.StatusCode, errors.New("read Hub response")
	}
	return data, response.StatusCode, nil
}

func hubHTTPError(status int, body []byte) error {
	var oauthError hubOAuthError
	if json.Unmarshal(body, &oauthError) == nil && oauthError.Code != "" {
		return &oauthError
	}
	return &hubHTTPStatusError{Status: status}
}

// hubHTTPStatusError is an unsuccessful Hub HTTP status without an OAuth error code.
type hubHTTPStatusError struct {
	Status  int
	MCP     bool
	message string
}

func (e *hubHTTPStatusError) Error() string {
	if e.message != "" {
		return e.message
	}
	if e.MCP {
		return fmt.Sprintf("Hub MCP request failed (HTTP %d)", e.Status)
	}
	return fmt.Sprintf("Hub request failed (HTTP %d)", e.Status)
}

// hubCredentialStoreError is a failure of the OS credential store or file,
// keeping the store's own message.
type hubCredentialStoreError struct {
	err  error
	save bool
}

func (e *hubCredentialStoreError) Error() string { return e.err.Error() }
func (e *hubCredentialStoreError) Unwrap() error { return e.err }

var (
	errHubStoredCredentialInvalid = errors.New("stored Hub credentials are invalid; run coslash hub login again")
	errHubRefreshUnavailable      = errors.New("Hub access token expired and no refresh token is available; run coslash hub login")
)

func writeHubJSON(output io.Writer, value any) error {
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return errors.New("encode JSON output")
	}
	_, err = fmt.Fprintln(output, string(encoded))
	return err
}

func sleepHubContext(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
