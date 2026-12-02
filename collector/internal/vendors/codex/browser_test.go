package codex

import (
	"github.com/centauri-ai/coslash/collector/internal/session"
	"github.com/centauri-ai/coslash/collector/internal/vendors"
	"testing"
)

func TestBrowserToolsAndNestedCommands(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		want        bool
	}{
		{"mcp__playwright__browser_navigate", `{}`, true},
		{"mcp__github__search_code", `{"query":"playwright"}`, false},
		{"exec", `await tools.mcp__claude_in_chrome__navigate({url:'https://example.com'});`, true},
		{"exec", `text(await tools.exec_command({cmd:"pwd"}));text(await tools.exec_command({cmd:"npx playwright test"}));`, true},
		{"exec", `const example = 'tools.mcp__playwright__browser_navigate({})';`, false},
	} {
		row := `{"type":"response_item","payload":{"type":"custom_tool_call","name":` + string(mustJSON(tc.name)) + `,"input":` + string(mustJSON(tc.input)) + `}}`
		parsed := parseLifecycleRows(t, []string{row})
		if parsed.Session.BrowserUse != tc.want {
			t.Fatalf("%s: got %v", tc.input, parsed.Session.BrowserUse)
		}
		payload, err := vendors.EncodeParsedSession(parsed, nil)
		if err != nil {
			t.Fatal(err)
		}
		cached, err := vendors.DecodeParsedSession(payload, nil)
		if err != nil {
			t.Fatal(err)
		}
		if session.Clone(cached.Session).BrowserUse != tc.want {
			t.Fatal("browser marker lost in cache or clone")
		}
	}
}
