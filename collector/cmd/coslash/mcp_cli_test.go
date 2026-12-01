package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestMCPConfigPreservesOtherServersAndHasNoCredential(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(path, []byte(`{"mcpServers":{"other":{"url":"https://other.example/mcp"}},"unrelated":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeMCPConfig(path, "mcpServers", mcpDefaultURL, false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var value struct {
		Servers   map[string]map[string]string `json:"mcpServers"`
		Unrelated bool                         `json:"unrelated"`
	}
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	if !value.Unrelated || value.Servers["other"]["url"] != "https://other.example/mcp" || value.Servers[mcpServerName]["url"] != mcpDefaultURL {
		t.Fatalf("unexpected MCP config: %s", data)
	}
	if strings.Contains(string(data), "Bearer") || strings.Contains(string(data), "token") {
		t.Fatalf("credential text in MCP config: %s", data)
	}
	if err := writeMCPConfig(path, "mcpServers", "https://other.example/mcp", false); err == nil {
		t.Fatal("setup replaced an existing coSlash endpoint")
	}
	created := filepath.Join(t.TempDir(), ".cursor", "mcp.json")
	if err := writeMCPConfig(created, "mcpServers", mcpDefaultURL, false); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(created)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("new MCP config mode: %v %v", info, err)
		}
	}
}

func TestMCPConfigSetupKeepsKeyOrderFormattingAndMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	original := "{\n    \"zeta\": 1,\n    \"mcpServers\": {\n        \"other\": {\"url\": \"https://other.example/mcp\"}\n    },\n    \"alpha\": [1, 2]\n}\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeMCPConfig(path, "mcpServers", mcpDefaultURL, false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n    \"zeta\": 1,\n    \"mcpServers\": {\n        \"other\": {\"url\": \"https://other.example/mcp\"},\n        \"coslash\": {\n            \"url\": \"" + mcpDefaultURL + "\"\n        }\n    },\n    \"alpha\": [1, 2]\n}\n"
	if string(data) != want {
		t.Fatalf("MCP config =\n%s\nwant\n%s", data, want)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o644 {
			t.Fatalf("MCP config mode: %v %v", info, err)
		}
	}
	if err := os.WriteFile(path, []byte(`{"zeta":1,"mcpServers":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeMCPConfig(path, "mcpServers", mcpDefaultURL, false); err != nil {
		t.Fatal(err)
	}
	if data, err = os.ReadFile(path); err != nil {
		t.Fatal(err)
	}
	if want := `{"zeta":1,"mcpServers":{"coslash":{"url":"` + mcpDefaultURL + `"}}}`; string(data) != want {
		t.Fatalf("compact MCP config = %s, want %s", data, want)
	}
}

func TestOpenCodeJSONCSetupPreservesCommentsAndExistingSettings(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	path := filepath.Join(root, "opencode", "opencode.jsonc")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	original := []byte("{\n  // Keep this setting\n  \"model\": \"example/model\",\n  \"mcp\": {\n    \"other\": {\"type\": \"remote\", \"url\": \"https://other.example/mcp\"},\n  },\n}\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	selected, err := opencodeMCPConfigPath()
	if err != nil || selected != path {
		t.Fatalf("selected config: %q %v", selected, err)
	}
	if err := writeMCPConfig(selected, "mcp", mcpDefaultURL, true); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"// Keep this setting", "example/model", "other.example/mcp", mcpDefaultURL, `"scope": "hub:read"`} {
		if !strings.Contains(string(data), expected) {
			t.Fatalf("missing %q in config: %s", expected, data)
		}
	}
	want := "{\n  // Keep this setting\n  \"model\": \"example/model\",\n  \"mcp\": {\n    \"other\": {\"type\": \"remote\", \"url\": \"https://other.example/mcp\"},\n    \"coslash\": {\n      \"enabled\": true,\n      \"oauth\": {\n        \"scope\": \"hub:read\"\n      },\n      \"type\": \"remote\",\n      \"url\": \"" + mcpDefaultURL + "\"\n    },\n  },\n}\n"
	if string(data) != want {
		t.Fatalf("OpenCode config =\n%s\nwant\n%s", data, want)
	}
	if err := writeMCPConfig(selected, "mcp", mcpDefaultURL, true); err != nil {
		t.Fatalf("idempotent setup: %v", err)
	}
	if err := writeMCPConfig(selected, "mcp", "https://other.example/mcp", true); err == nil {
		t.Fatal("setup replaced an existing coSlash endpoint")
	}
	if err := os.WriteFile(strings.TrimSuffix(path, "c"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := opencodeMCPConfigPath(); err == nil {
		t.Fatal("setup accepted two competing OpenCode config files")
	}
}

func TestOpenCodeSetupReplacesOnlyTheLegacyScope(t *testing.T) {
	legacyEntry := func(enabled bool) string {
		return fmt.Sprintf(`{"type":"remote","url":%q,"enabled":%t,"oauth":{"scope":"mcp:read mcp:ask"}}`, mcpDefaultURL, enabled)
	}
	for _, jsonc := range []bool{false, true} {
		path, comment := filepath.Join(t.TempDir(), "opencode.json"), ""
		if jsonc {
			path, comment = path+"c", "// keep\n"
		}
		setup := func(entry string) (string, string, error) {
			original := "{" + comment + `"mcp":{"coslash":` + entry + "}}\n"
			if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
				t.Fatal(err)
			}
			err := writeMCPConfig(path, "mcp", mcpDefaultURL, true)
			data, _ := os.ReadFile(path)
			return original, string(data), err
		}
		original, config, err := setup(legacyEntry(true))
		if want := strings.Replace(original, "mcp:read mcp:ask", "hub:read", 1); err != nil || config != want {
			t.Fatalf("jsonc=%t: legacy entry repair = %v\n%s\nwant\n%s", jsonc, err, config, want)
		}
		if _, _, err := setup(legacyEntry(false)); err == nil {
			t.Fatalf("jsonc=%t: setup replaced an entry the user changed", jsonc)
		}
	}
}

func TestMCPSetupRejectsUnsafeURLsAndSymlinkConfig(t *testing.T) {
	for _, endpoint := range []string{
		"http://example.com/mcp", "https://user:pass@example.com/mcp", "https://example.com/mcp?token=x", "https://example.com/other",
	} {
		if err := validateMCPEndpoint(endpoint); err == nil {
			t.Errorf("accepted %q", endpoint)
		}
	}
	if err := validateMCPEndpoint("http://127.0.0.1:8080/mcp"); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "mcp.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := writeMCPConfig(link, "mcpServers", mcpDefaultURL, false); err == nil {
		t.Fatal("setup followed an MCP config symlink")
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "keep" {
		t.Fatalf("target changed: %q %v", data, err)
	}
}

func TestMCPSwitchClearsNativeClientBeforePrompting(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX test executable")
	}
	commandLog := installFakeMCPAgents(t, "claude", "codex", "opencode")
	for _, agent := range []string{"claude", "codex", "opencode"} {
		var stdout bytes.Buffer
		if code := runCLI(&stdout, &stdout, []string{"mcp", "switch", agent}); code != 0 {
			t.Fatalf("switch %s: %s", agent, stdout.String())
		}
		if !strings.Contains(stdout.String(), "Switch the coSlash account in your browser") {
			t.Fatalf("missing account-switch instruction: %s", stdout.String())
		}
	}
	data, err := os.ReadFile(commandLog)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "mcp logout coslash \nmcp logout coslash \nmcp logout coslash \n" {
		t.Fatalf("unexpected native logout commands: %q", data)
	}
	var stdout bytes.Buffer
	if code := runCLI(&stdout, &stdout, []string{"mcp", "switch", "cursor"}); code == 0 || !strings.Contains(stdout.String(), "Cursor does not expose MCP credential logout") {
		t.Fatalf("Cursor switch should require explicit credential cleanup: %s", stdout.String())
	}
}

func TestMCPSetupAndLoginInvokeAgentsWithoutCredentialArguments(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX test executable")
	}
	commandLog := installFakeMCPAgents(t, "claude", "codex", "opencode", "cursor-agent")
	for _, agent := range []string{"claude", "codex"} {
		var stdout bytes.Buffer
		if code := runCLI(&stdout, &stdout, []string{"mcp", "setup", agent}); code != 0 {
			t.Fatalf("setup %s: %s", agent, stdout.String())
		}
	}
	for _, agent := range []string{"claude", "codex", "opencode", "cursor"} {
		var stdout bytes.Buffer
		if code := runCLI(&stdout, &stdout, []string{"mcp", "login", agent}); code != 0 {
			t.Fatalf("login %s: %s", agent, stdout.String())
		}
	}
	data, err := os.ReadFile(commandLog)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{
		"mcp add --transport http --scope user coslash " + mcpDefaultURL,
		"mcp add coslash --url " + mcpDefaultURL + " --oauth-client-registration dcr --oauth-resource " + mcpDefaultURL,
		"mcp login coslash", "mcp auth coslash",
	} {
		if !strings.Contains(string(data), expected) {
			t.Errorf("missing %q in %q", expected, data)
		}
	}
	if strings.Contains(string(data), "Bearer") || strings.Contains(string(data), "access_token") {
		t.Fatalf("credential in agent argv: %q", data)
	}
}

// installFakeMCPAgents puts POSIX stand-ins for the agent CLIs on PATH and
// returns the file where they append their arguments.
func installFakeMCPAgents(t *testing.T, executables ...string) string {
	t.Helper()
	root := t.TempDir()
	commandLog := filepath.Join(root, "argv")
	for _, executable := range executables {
		if err := os.WriteFile(filepath.Join(root, executable), []byte("#!/bin/sh\nprintf '%s ' \"$@\" >> \"$MCP_TEST_LOG\"\nprintf '\\n' >> \"$MCP_TEST_LOG\"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", root)
	t.Setenv("MCP_TEST_LOG", commandLog)
	return commandLog
}
