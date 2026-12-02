package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/centauri-ai/coslash/collector/internal/session"
	"github.com/centauri-ai/coslash/collector/internal/vendors"
)

func TestBrowserToolMarker(t *testing.T) {
	for _, name := range []string{"mcp__playwright__browser_navigate", "mcp__github__search_code"} {
		path := filepath.Join(t.TempDir(), "root.jsonl")
		row := map[string]any{"type": "assistant", "sessionId": "root", "timestamp": "2026-12-01T10:00:00Z", "message": map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": "browser-1", "name": name, "input": map[string]any{"url": "https://example.com"}}}}}
		data, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, append(data, '\n'), 0600); err != nil {
			t.Fatal(err)
		}
		parsed, err := parseSource(t.Context(), vendors.LocalReadSource, path)
		if err != nil {
			t.Fatal(err)
		}
		want := name == "mcp__playwright__browser_navigate"
		if parsed.transcript.Session.BrowserUse != want {
			t.Fatal("browser marker incorrect")
		}
		payload, err := encodeCached(parsed)
		if err != nil {
			t.Fatal(err)
		}
		cached, err := decodeCached(payload)
		if err != nil {
			t.Fatal(err)
		}
		if session.Clone(cached.transcript.Session).BrowserUse != want {
			t.Fatal("cache or clone lost browser marker")
		}
	}
}
