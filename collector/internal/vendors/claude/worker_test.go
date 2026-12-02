package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/centauri-ai/coslash/collector/internal/session"
	"github.com/centauri-ai/coslash/collector/internal/vendors"
)

func TestWorkerRequiresSidechainAndAgentID(t *testing.T) {
	for _, tc := range []struct {
		name      string
		sidechain bool
		agent     string
		want      bool
	}{{"worker", true, "worker-1", true}, {"sidechain only", true, "", false}, {"agent only", false, "worker-1", false}, {"typed", false, "", false}} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "root.jsonl")
			row := map[string]any{"type": "user", "sessionId": "root", "timestamp": "2026-11-20T10:00:00Z", "isSidechain": tc.sidechain, "agentId": tc.agent, "message": map[string]any{"content": "Build a useful feature"}}
			data, err := json.Marshal(row)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, append(data, '\n'), 0600); err != nil {
				t.Fatal(err)
			}
			parsed, err := parseSource(t.Context(), vendors.LocalReadSource, path)
			if err != nil {
				t.Fatal(err)
			}
			if parsed.transcript.Session.AgentWorker != tc.want {
				t.Fatalf("worker=%v", parsed.transcript.Session.AgentWorker)
			}
			payload, err := encodeCached(parsed)
			if err != nil {
				t.Fatal(err)
			}
			cached, err := decodeCached(payload)
			if err != nil {
				t.Fatal(err)
			}
			if cached.transcript.Session.AgentWorker != tc.want {
				t.Fatal("cache lost worker flag")
			}
			value := cached.transcript.Session
			if session.Clone(value).AgentWorker != tc.want {
				t.Fatal("clone lost worker flag")
			}
			before, err := session.LocalDetailRevision(t.Context(), *value)
			if err != nil {
				t.Fatal(err)
			}
			value.AgentWorker = !value.AgentWorker
			after, err := session.LocalDetailRevision(t.Context(), *value)
			if err != nil {
				t.Fatal(err)
			}
			if before != after {
				t.Fatal("worker overlay changed revision")
			}
		})
	}
}
