package agy

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/centauri-ai/coslash/collector/internal/vendors"
	_ "modernc.org/sqlite"
)

type asmMemCache struct {
	mu    sync.Mutex
	items map[vendors.CacheKey]json.RawMessage
}

func newAsmMemCache() *asmMemCache {
	return &asmMemCache{items: make(map[vendors.CacheKey]json.RawMessage)}
}

func (c *asmMemCache) Lookup(key vendors.CacheKey) (json.RawMessage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	val, ok := c.items[key]
	return val, ok
}

func (c *asmMemCache) Store(key vendors.CacheKey, payload json.RawMessage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items[key] = append(json.RawMessage(nil), payload...)
	return nil
}

type asmCountingReadSource struct {
	base            vendors.ReadSource
	transcriptOpens atomic.Int64
	convDBOpens     atomic.Int64
}

func (s *asmCountingReadSource) Stat(path string) (fs.FileInfo, error) {
	return s.base.Stat(path)
}

func (s *asmCountingReadSource) ReadDir(path string) ([]fs.DirEntry, error) {
	return s.base.ReadDir(path)
}

func (s *asmCountingReadSource) Open(path string) (io.ReadCloser, error) {
	slashed := filepath.ToSlash(path)
	if strings.HasSuffix(slashed, "/transcript_full.jsonl") {
		s.transcriptOpens.Add(1)
	}
	if strings.Contains(slashed, "/conversations/") && strings.HasSuffix(slashed, ".db") {
		s.convDBOpens.Add(1)
	}
	return s.base.Open(path)
}

func TestAsmSubagentFamilyAndChildTitle(t *testing.T) {
	home := copyScenario(t, "v1520-subagent")
	idxSetHome(t, home)
	root := storeDir(home)
	ctx := context.Background()

	fams, err := Families(ctx, root)
	if err != nil {
		t.Fatalf("Families: %v", err)
	}
	const wantRootID = "0c9c3c7b-9c36-442c-8fd5-c6c3d45cad2b"
	const wantChildID = "99ca62ba-35cf-42e2-b6e4-c03b494061e9"
	if len(fams) != 1 || fams[0].ID != wantRootID {
		t.Fatalf("Families = %+v, want 1 family rooted at %s", fams, wantRootID)
	}
	if len(fams[0].MemberIDs) != 2 || fams[0].MemberIDs[0] != wantRootID || fams[0].MemberIDs[1] != wantChildID {
		t.Fatalf("MemberIDs = %v, want [%s %s]", fams[0].MemberIDs, wantRootID, wantChildID)
	}

	parsed, meta, err := Collect(ctx, 0)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if !meta.LivenessChecked {
		t.Fatalf("expected metadata.LivenessChecked = true")
	}
	if len(parsed) != 2 {
		t.Fatalf("len(parsed) = %d, want 2", len(parsed))
	}
	rootSess, childSess := parsed[0], parsed[1]
	if rootSess.Session.ID != wantRootID || rootSess.ParentID != "" {
		t.Fatalf("root = %+v", rootSess)
	}
	if childSess.Session.ID != wantChildID || childSess.ParentID != wantRootID {
		t.Fatalf("child = %+v", childSess)
	}
	if childSess.Session.Name == nil || !strings.HasPrefix(*childSess.Session.Name, "Review `src/stats.py`") {
		t.Fatalf("child Name = %v, want derived from parent invoke_subagent prompt", childSess.Session.Name)
	}
	if childSess.SpawnKey != wantChildID {
		t.Fatalf("child SpawnKey = %q, want %q", childSess.SpawnKey, wantChildID)
	}
	if _, ok := rootSess.Spawns[wantChildID]; !ok {
		t.Fatalf("root Spawns missing child key %q: %+v", wantChildID, rootSess.Spawns)
	}

	famByChild, famMeta, err := GetSessionFamily(ctx, wantChildID)
	if err != nil || !famMeta.LivenessChecked || len(famByChild) != 2 || famByChild[0].Session.ID != wantRootID {
		t.Fatalf("GetSessionFamily(child) = %+v, meta=%+v, err=%v", famByChild, famMeta, err)
	}

	facts, err := GetSessionFacts(ctx, wantRootID)
	if err != nil || facts == nil {
		t.Fatalf("GetSessionFacts(root) = %+v, err=%v", facts, err)
	}
	if len(facts.Session.Subagents) != 1 || facts.Session.Subagents[0].ID != wantChildID {
		t.Fatalf("GetSessionFacts Subagents = %+v", facts.Session.Subagents)
	}
	if facts.Session.Subagents[0].Status != "returned" {
		t.Fatalf("subagent status = %q, want returned", facts.Session.Subagents[0].Status)
	}
}

func TestAsmBattleFamilyNoWinner(t *testing.T) {
	home := copyScenario(t, "synthetic-battle")
	idxSetHome(t, home)
	root := storeDir(home)
	ctx := context.Background()

	fams, err := Families(ctx, root)
	if err != nil {
		t.Fatalf("Families: %v", err)
	}
	const wantRootID = "5ca1ab1e-0000-4000-8000-000000000002"
	const wantSiblingID = "5ca1ab1e-0000-4000-8000-000000000003"
	if len(fams) != 1 || fams[0].ID != wantRootID || fams[0].BattleID != "battle-1" {
		t.Fatalf("Families = %+v", fams)
	}
	if len(fams[0].MemberIDs) != 2 || fams[0].MemberIDs[0] != wantRootID || fams[0].MemberIDs[1] != wantSiblingID {
		t.Fatalf("MemberIDs = %v", fams[0].MemberIDs)
	}

	parsed, _, err := GetSessionFamily(ctx, wantSiblingID)
	if err != nil || len(parsed) != 2 {
		t.Fatalf("GetSessionFamily(sibling) = %+v, err=%v", parsed, err)
	}
	if parsed[0].Session.ID != wantRootID || parsed[0].ParentID != "" {
		t.Fatalf("battle root = %+v", parsed[0])
	}
	if parsed[1].Session.ID != wantSiblingID || parsed[1].ParentID != wantRootID {
		t.Fatalf("battle sibling = %+v", parsed[1])
	}
}

func TestAsmRescanOpensZeroTranscripts(t *testing.T) {
	home := copyScenario(t, "v1520-subagent")
	idxSetHome(t, home)
	root := storeDir(home)
	ctx := context.Background()

	cache := newAsmMemCache()
	vendors.SetParseCache(cache)
	t.Cleanup(func() { vendors.SetParseCache(nil) })

	counter := &asmCountingReadSource{base: vendors.LocalReadSource}
	restore := setReadSourceForTest(counter)
	t.Cleanup(restore)

	first, _, err := Collect(ctx, 0)
	if err != nil || len(first) != 2 {
		t.Fatalf("first Collect = %+v, err=%v", first, err)
	}
	if got := counter.transcriptOpens.Load(); got != 2 {
		t.Fatalf("first Collect transcriptOpens = %d, want 2", got)
	}

	// Touching a non-transcript file (such as a conversation .db or -wal sidecar)
	// must not invalidate the transcript fingerprint.
	convDir := filepath.Join(root, "conversations")
	if err := os.MkdirAll(convDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(convDir, first[0].Session.ID+".db"), []byte("sidecar"), 0o600); err != nil {
		t.Fatal(err)
	}

	counter.transcriptOpens.Store(0)
	second, _, err := Collect(ctx, 0)
	if err != nil || len(second) != 2 {
		t.Fatalf("second Collect = %+v, err=%v", second, err)
	}
	if got := counter.transcriptOpens.Load(); got != 0 {
		t.Fatalf("second Collect transcriptOpens = %d, want 0", got)
	}
	if got := counter.convDBOpens.Load(); got != 0 {
		t.Fatalf("convDBOpens = %d, want 0", got)
	}

	tPath := transcriptPath(root, first[0].Session.ID)
	info, err := os.Stat(tPath)
	if err != nil {
		t.Fatal(err)
	}
	wantFP := fmt.Sprintf("%s:%d:%d:%s", first[0].Session.ID, info.Size(), info.ModTime().UnixNano(), ParserVersion)
	if gotFP := transcriptFingerprint(first[0].Session.ID, info); gotFP != wantFP {
		t.Fatalf("fingerprint = %q, want %q", gotFP, wantFP)
	}
}

func TestAsmStoreUnchanged(t *testing.T) {
	home := copyScenario(t, "v1520-subagent")
	idxSetHome(t, home)
	root := storeDir(home)

	convDir := filepath.Join(root, "conversations")
	if err := os.MkdirAll(convDir, 0o700); err != nil {
		t.Fatal(err)
	}
	canaryDB := filepath.Join(convDir, "0c9c3c7b-9c36-442c-8fd5-c6c3d45cad2b.db")
	if err := os.WriteFile(canaryDB, []byte("untouched-conversation-db"), 0o600); err != nil {
		t.Fatal(err)
	}

	counter := &asmCountingReadSource{base: vendors.LocalReadSource}
	restore := setReadSourceForTest(counter)
	t.Cleanup(restore)

	before := idxSnapshotStore(t, root)
	ctx := context.Background()

	if _, err := Families(ctx, root); err != nil {
		t.Fatalf("Families: %v", err)
	}
	if _, _, err := Collect(ctx, 0); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if _, _, err := GetSessionFamily(ctx, "0c9c3c7b-9c36-442c-8fd5-c6c3d45cad2b"); err != nil {
		t.Fatalf("GetSessionFamily: %v", err)
	}
	if _, err := GetSessionFacts(ctx, "0c9c3c7b-9c36-442c-8fd5-c6c3d45cad2b"); err != nil {
		t.Fatalf("GetSessionFacts: %v", err)
	}
	if h := Health(ctx); h.Err != nil || h.Missing {
		t.Fatalf("Health: %+v", h)
	}

	if got := counter.convDBOpens.Load(); got != 0 {
		t.Fatalf("conversations/*.db opened %d times, want 0", got)
	}
	idxAssertStoreUnchanged(t, root, before)
}

func TestAsmSkipsConversationWithoutTranscript(t *testing.T) {
	home := copyScenario(t, "v153-simple")
	idxSetHome(t, home)
	root := storeDir(home)
	ctx := context.Background()

	const indexOnlyID = "5ca1ab1e-0000-4000-8000-999999999999"
	asmInsertIndexRow(t, indexDBPath(root), indexOnlyID, "Index only conversation", "")

	parsed, _, err := Collect(ctx, 0)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(parsed) != 1 || parsed[0].Session.ID != "c6dbb731-3fb5-4aa4-8c46-9a5712ee1d9b" {
		t.Fatalf("Collect = %+v, want only conversation with transcript", parsed)
	}
	for _, p := range parsed {
		if p.Session.ID == indexOnlyID {
			t.Fatalf("index-only conversation %s must not be returned", indexOnlyID)
		}
	}
	if got := LastDiagnostics().SkippedNoTranscript; got != 1 {
		t.Fatalf("SkippedNoTranscript = %d, want 1", got)
	}
}

func TestAsmCorruptTranscriptIsolated(t *testing.T) {
	home := copyScenario(t, "v153-simple")
	idxSetHome(t, home)
	root := storeDir(home)
	ctx := context.Background()

	const corruptID = "5ca1ab1e-0000-4000-8000-888888888888"
	asmInsertIndexRow(t, indexDBPath(root), corruptID, "Corrupt conversation", "")
	corruptPath := transcriptPath(root, corruptID)
	if err := os.MkdirAll(filepath.Dir(corruptPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(corruptPath, []byte("{{{not valid jsonl\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	parsed, _, err := Collect(ctx, 0)
	if err != nil {
		t.Fatalf("Collect with corrupt sibling failed: %v", err)
	}
	// Malformed transcript lines are skipped, so the corrupt conversation may
	// appear as an empty session; it must never hide or alter the valid one.
	var valid *vendors.ParsedSession
	for _, session := range parsed {
		switch session.Session.ID {
		case "c6dbb731-3fb5-4aa4-8c46-9a5712ee1d9b":
			valid = session
		case corruptID:
			if session.Session.SessionDetails.Turns != 0 {
				t.Fatalf("corrupt transcript produced turns: %+v", session.Session.SessionDetails)
			}
		default:
			t.Fatalf("unexpected session %q", session.Session.ID)
		}
	}
	if valid == nil || valid.Session.SessionDetails.Turns == 0 {
		t.Fatalf("Collect = %+v, want valid sibling preserved", parsed)
	}
}

func TestAsmSymlinkedStore(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skipping symlinked store test on Windows")
	}
	home := copyScenario(t, "v1520-symlink-source")
	realStore := storeDir(home)
	linkStore := filepath.Join(t.TempDir(), "agy-store-symlink")
	if err := os.Symlink(realStore, linkStore); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	t.Setenv("AGY_HOME", linkStore)

	ctx := context.Background()
	fams, err := Families(ctx, linkStore)
	if err != nil || len(fams) != 1 {
		t.Fatalf("Families via symlink = %+v, err=%v", fams, err)
	}
	parsed, _, err := Collect(ctx, 0)
	if err != nil || len(parsed) != 1 || parsed[0].Session.ID != "d762e45b-8a4f-4429-b176-7708ade365ce" {
		t.Fatalf("Collect via symlink = %+v, err=%v", parsed, err)
	}
}

func TestAsmKilledNotMappedToStopped(t *testing.T) {
	home := copyScenario(t, "v1520-killed-placeholder")
	idxSetHome(t, home)
	ctx := context.Background()

	parsed, _, err := Collect(ctx, 0)
	if err != nil || len(parsed) != 1 {
		t.Fatalf("Collect = %+v, err=%v", parsed, err)
	}
	if parsed[0].Stopped {
		t.Fatalf("Stopped must not be set from index row killed flag")
	}
	if parsed[0].StatusHint == nil || *parsed[0].StatusHint != "idle" {
		t.Fatalf("StatusHint = %v, want idle", parsed[0].StatusHint)
	}
}

func TestAsmCollect500SecondScanUnder200ms(t *testing.T) {
	home := asmBuildSyntheticStore(t, 500)
	idxSetHome(t, home)
	ctx := context.Background()

	cache := newAsmMemCache()
	vendors.SetParseCache(cache)
	t.Cleanup(func() { vendors.SetParseCache(nil) })

	counter := &asmCountingReadSource{base: vendors.LocalReadSource}
	restore := setReadSourceForTest(counter)
	t.Cleanup(restore)

	first, _, err := Collect(ctx, 0)
	if err != nil || len(first) != 500 {
		t.Fatalf("first Collect len=%d, err=%v", len(first), err)
	}

	counter.transcriptOpens.Store(0)
	start := time.Now()
	second, _, err := Collect(ctx, 0)
	elapsed := time.Since(start)
	if err != nil || len(second) != 500 {
		t.Fatalf("second Collect len=%d, err=%v", len(second), err)
	}
	if got := counter.transcriptOpens.Load(); got != 0 {
		t.Fatalf("second scan opened %d transcripts, want 0", got)
	}
	if elapsed >= 200*time.Millisecond {
		t.Fatalf("second scan of 500 sessions took %v, want < 200ms", elapsed)
	}
}

func BenchmarkAsmCollectCached500(b *testing.B) {
	home := asmBuildSyntheticStore(b, 500)
	b.Setenv("HOME", home)
	b.Setenv("USERPROFILE", home)
	b.Setenv("AGY_HOME", "")
	ctx := context.Background()

	cache := newAsmMemCache()
	vendors.SetParseCache(cache)
	b.Cleanup(func() { vendors.SetParseCache(nil) })

	if _, _, err := Collect(ctx, 0); err != nil {
		b.Fatalf("warm Collect: %v", err)
	}
	b.ResetTimer()
	for range b.N {
		sessions, _, err := Collect(ctx, 0)
		if err != nil || len(sessions) != 500 {
			b.Fatalf("Collect len=%d, err=%v", len(sessions), err)
		}
	}
}

func asmInsertIndexRow(t testing.TB, dbPath, id, title, parentID string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`INSERT INTO conversation_summaries (
		conversation_id, title, preview, step_count, last_modified_time, workspace_uris,
		status, source, project_id, agent_name, parent_conversation_id, nesting_depth,
		battle_id, winning_conversation_id, not_fully_idle, killed,
		last_user_input_time, last_user_input_step_index, app_data_dir, raw_summary, group_id
	) VALUES (?, ?, '', 1, '2026-11-30 19:45:00+00:00', '["file:///home/dev/repo"]',
		'CASCADE_RUN_STATUS_IDLE', '', 'default-cli-project', '', ?, 0,
		'', '', 0, 0, '2026-11-30 19:45:00+00:00', 0, 'antigravity-cli', NULL, '')`,
		id, title, parentID)
	if err != nil {
		t.Fatal(err)
	}
}

func asmBuildSyntheticStore(tb testing.TB, count int) string {
	tb.Helper()
	home := tb.TempDir()
	root := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(root, 0o700); err != nil {
		tb.Fatal(err)
	}
	dbPath := indexDBPath(root)
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		tb.Fatal(err)
	}
	defer db.Close()

	_, err = db.Exec(`CREATE TABLE conversation_summaries (
		conversation_id text PRIMARY KEY,
		title text NOT NULL DEFAULT "",
		preview text NOT NULL DEFAULT "",
		step_count integer NOT NULL DEFAULT 0,
		last_modified_time datetime NOT NULL,
		workspace_uris text NOT NULL,
		status text NOT NULL DEFAULT "",
		source text NOT NULL DEFAULT "",
		project_id text NOT NULL DEFAULT "",
		agent_name text NOT NULL DEFAULT "",
		parent_conversation_id text NOT NULL DEFAULT "",
		nesting_depth integer NOT NULL DEFAULT 0,
		battle_id text NOT NULL DEFAULT "",
		winning_conversation_id text NOT NULL DEFAULT "",
		not_fully_idle numeric NOT NULL DEFAULT false,
		killed numeric NOT NULL DEFAULT false,
		last_user_input_time datetime NOT NULL,
		last_user_input_step_index integer NOT NULL DEFAULT -1,
		app_data_dir text NOT NULL DEFAULT "",
		raw_summary blob,
		group_id text NOT NULL DEFAULT ""
	);`)
	if err != nil {
		tb.Fatal(err)
	}

	tx, err := db.Begin()
	if err != nil {
		tb.Fatal(err)
	}
	stmt, err := tx.Prepare(`INSERT INTO conversation_summaries (
		conversation_id, title, preview, step_count, last_modified_time, workspace_uris,
		status, source, project_id, agent_name, parent_conversation_id, nesting_depth,
		battle_id, winning_conversation_id, not_fully_idle, killed,
		last_user_input_time, last_user_input_step_index, app_data_dir, raw_summary, group_id
	) VALUES (?, ?, 'ok', 2, '2026-11-30 19:45:00+00:00', '["file:///home/dev/repo"]',
		'CASCADE_RUN_STATUS_IDLE', '', 'default-cli-project', '', '', 0,
		'', '', 0, 0, '2026-11-30 19:45:00+00:00', 0, 'antigravity-cli', NULL, '')`)
	if err != nil {
		tb.Fatal(err)
	}

	sampleTranscript := []byte(
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-30T19:45:00Z","content":"<USER_REQUEST>\nSynthetic benchmark prompt\n</USER_REQUEST>"}` + "\n" +
			`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-30T19:45:02Z","model":"gemini-4-carbon-medium","input_tokens":1000,"cache_read_tokens":200,"output_tokens":50,"content":"Done."}` + "\n",
	)
	past := time.Date(2026, 11, 30, 19, 45, 2, 0, time.UTC)

	for i := range count {
		id := fmt.Sprintf("5ca1ab1e-0000-4000-8000-%012d", i)
		if _, err := stmt.Exec(id, fmt.Sprintf("Session %d", i)); err != nil {
			tb.Fatal(err)
		}
		tPath := transcriptPath(root, id)
		if err := os.MkdirAll(filepath.Dir(tPath), 0o700); err != nil {
			tb.Fatal(err)
		}
		if err := os.WriteFile(tPath, sampleTranscript, 0o600); err != nil {
			tb.Fatal(err)
		}
		_ = os.Chtimes(tPath, past, past)
	}
	if err := stmt.Close(); err != nil {
		tb.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		tb.Fatal(err)
	}
	return home
}
