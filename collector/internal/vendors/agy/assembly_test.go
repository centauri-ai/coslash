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
	"slices"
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

type asmFailingOpenReadSource struct {
	vendors.ReadSource
	failPath string
}

func (s *asmFailingOpenReadSource) Open(path string) (io.ReadCloser, error) {
	if filepath.Clean(path) == filepath.Clean(s.failPath) {
		return nil, fs.ErrPermission
	}
	return s.ReadSource.Open(path)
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
	wantFP := fmt.Sprintf("%s:%s:%d:%d:%s", first[0].Session.ID, tPath, info.Size(), info.ModTime().UnixNano(), ParserVersion)
	if gotFP := transcriptFingerprint(first[0].Session.ID, tPath, info); gotFP != wantFP {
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
	if h := Health(ctx); h.SkippedTotal != 1 {
		t.Fatalf("Health(ctx).SkippedTotal = %d, want 1", h.SkippedTotal)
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
	if parsed[0].InTurn {
		t.Fatalf("killed placeholder must not stay InTurn")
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
	if !testing.Short() && !raceEnabled && elapsed >= 200*time.Millisecond {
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

func asmInsertFullRow(t testing.TB, dbPath, id, title, parentID, agentName, battleID, lastMod string, notFullyIdle, killed int) {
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
	) VALUES (?, ?, '', 1, ?, '["file:///home/dev/repo"]',
		'CASCADE_RUN_STATUS_IDLE', '', 'default-cli-project', ?, ?, 0,
		?, '', ?, ?, ?, 0, 'antigravity-cli', NULL, '')`,
		id, title, lastMod, agentName, parentID, battleID, notFullyIdle, killed, lastMod)
	if err != nil {
		t.Fatal(err)
	}
}

func asmWriteTranscript(t testing.TB, root, id, content string, modTime time.Time) {
	t.Helper()
	tPath := transcriptPath(root, id)
	if err := os.MkdirAll(filepath.Dir(tPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if !modTime.IsZero() {
		_ = os.Chtimes(tPath, modTime, modTime)
	}
}

func TestAsmParentCyclesMissingParentsAndOrphans(t *testing.T) {
	home := asmBuildSyntheticStore(t, 0)
	idxSetHome(t, home)
	root := storeDir(home)
	dbPath := indexDBPath(root)
	ctx := context.Background()

	mod := time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)
	validStep := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-01T01:00:00Z","content":"<USER_REQUEST>\nHello cycle\n</USER_REQUEST>"}` + "\n"

	// 2-node parent cycle (cycle-b <-> cycle-a) plus cycle-c pointing into cycle-b.
	asmInsertFullRow(t, dbPath, "cycle-b", "Node B", "cycle-a", "", "", "2026-12-01 01:00:00+00:00", 0, 0)
	asmInsertFullRow(t, dbPath, "cycle-a", "Node A", "cycle-b", "", "", "2026-12-01 01:00:00+00:00", 0, 0)
	asmInsertFullRow(t, dbPath, "cycle-c", "Node C", "cycle-b", "", "", "2026-12-01 01:00:00+00:00", 0, 0)
	asmWriteTranscript(t, root, "cycle-b", validStep, mod)
	asmWriteTranscript(t, root, "cycle-a", validStep, mod)
	asmWriteTranscript(t, root, "cycle-c", validStep, mod)

	// Child referencing a missing parent -> becomes its own root family.
	asmInsertFullRow(t, dbPath, "missing-parent-child", "Orphaned child", "non-existent-parent", "research", "", "2026-12-01 01:00:00+00:00", 0, 0)
	asmWriteTranscript(t, root, "missing-parent-child", validStep, mod)

	// Unindexed transcript directory on disk -> ignored.
	asmWriteTranscript(t, root, "unindexed-disk-orphan", validStep, mod)

	fams, err := Families(ctx, root)
	if err != nil {
		t.Fatalf("Families: %v", err)
	}
	if len(fams) != 2 {
		t.Fatalf("len(fams) = %d, want 2: %+v", len(fams), fams)
	}
	if fams[0].ID != "cycle-a" || fams[0].MemberIDs[0] != "cycle-a" || len(fams[0].MemberIDs) != 3 {
		t.Fatalf("cycle family = %+v, want root cycle-a with 3 members", fams[0])
	}
	if fams[1].ID != "missing-parent-child" || len(fams[1].MemberIDs) != 1 || fams[1].MemberIDs[0] != "missing-parent-child" {
		t.Fatalf("missing-parent family = %+v", fams[1])
	}

	parsed, _, err := Collect(ctx, 0)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(parsed) != 4 {
		t.Fatalf("len(parsed) = %d, want 4", len(parsed))
	}
	facts, err := GetSessionFacts(ctx, "cycle-a")
	if err != nil || facts == nil || facts.ParentID != "" {
		t.Fatalf("GetSessionFacts(cycle-a) = %+v, err=%v", facts, err)
	}
}

func TestAsmBattleRootByTranscriptStartTimeAndOwnBattleID(t *testing.T) {
	home := asmBuildSyntheticStore(t, 0)
	idxSetHome(t, home)
	root := storeDir(home)
	dbPath := indexDBPath(root)
	ctx := context.Background()

	mod := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC)
	// Lexically larger ID starts earlier -> must win battle root.
	earlyID := "5ca1ab1e-0000-4000-8000-000000000009"
	lateID := "5ca1ab1e-0000-4000-8000-000000000001"
	earlyTranscript := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-01T01:00:01Z","content":"<USER_REQUEST>\nBattle prompt\n</USER_REQUEST>"}` + "\n"
	lateTranscript := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-01T01:00:10Z","content":"<USER_REQUEST>\nBattle prompt\n</USER_REQUEST>"}` + "\n"

	asmInsertFullRow(t, dbPath, lateID, "Battle Late", "", "", "battle-time", "2026-12-01 02:00:00+00:00", 0, 0)
	asmInsertFullRow(t, dbPath, earlyID, "Battle Early", "", "", "battle-time", "2026-12-01 02:00:00+00:00", 0, 0)
	asmWriteTranscript(t, root, lateID, lateTranscript, mod)
	asmWriteTranscript(t, root, earlyID, earlyTranscript, mod)

	// A child whose own battle_id differs from its parent's stays in its parent's
	// family; it never leads or joins the other battle.
	asmInsertFullRow(t, dbPath, "parent-b1", "Parent B1", "", "", "battle-1", "2026-12-01 02:00:00+00:00", 0, 0)
	asmInsertFullRow(t, dbPath, "child-own-b2", "Child Own B2", "parent-b1", "", "battle-2", "2026-12-01 02:00:00+00:00", 0, 0)
	asmInsertFullRow(t, dbPath, "peer-b2", "Peer B2", "", "", "battle-2", "2026-12-01 02:00:00+00:00", 0, 0)
	asmWriteTranscript(t, root, "parent-b1", lateTranscript, mod)
	asmWriteTranscript(t, root, "child-own-b2", lateTranscript, mod)
	asmWriteTranscript(t, root, "peer-b2", earlyTranscript, mod)

	fams, err := Families(ctx, root)
	if err != nil {
		t.Fatalf("Families: %v", err)
	}
	byBattle := map[string]Family{}
	for _, f := range fams {
		byBattle[f.BattleID] = f
	}
	bTime, ok := byBattle["battle-time"]
	if !ok || bTime.ID != earlyID || bTime.MemberIDs[0] != earlyID {
		t.Fatalf("battle-time family = %+v, want root %s", bTime, earlyID)
	}
	b2, ok := byBattle["battle-2"]
	if !ok || b2.ID != "peer-b2" || len(b2.MemberIDs) != 1 {
		t.Fatalf("battle-2 family = %+v, want root peer-b2 alone", b2)
	}
	b1, ok := byBattle["battle-1"]
	if !ok || b1.ID != "parent-b1" || !slices.Contains(b1.MemberIDs, "child-own-b2") {
		t.Fatalf("battle-1 family = %+v, want root parent-b1 with child-own-b2", b1)
	}
}

func TestAsmSameTypeSubagentsMatchedInCreationOrder(t *testing.T) {
	home := asmBuildSyntheticStore(t, 0)
	idxSetHome(t, home)
	root := storeDir(home)
	dbPath := indexDBPath(root)
	ctx := context.Background()

	mod := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	parentID := "10000000-0000-4000-8000-000000000000"
	// First created child has lexically larger UUID; second created child has lexically smaller UUID.
	firstChildID := "ffffffff-0000-4000-8000-000000000001"
	secondChildID := "00000000-0000-4000-8000-000000000002"

	parentTranscript := strings.Join([]string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-01T03:00:00Z","content":"<USER_REQUEST>\nRun two researchers\n</USER_REQUEST>"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-01T03:00:01Z","model":"gemini-4-carbon-medium","input_tokens":100,"output_tokens":20,"tool_calls":[{"name":"invoke_subagent","args":{"TypeName":"research","Prompt":"First research task","Role":"First Researcher"}},{"name":"invoke_subagent","args":{"TypeName":"research","Prompt":"Second research task","Role":"Second Researcher"}}]}`,
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-01T03:00:10Z","content":"First done"}`,
		`{"step_index":3,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-01T03:00:11Z","content":"Second done"}`,
	}, "\n") + "\n"
	firstChildTranscript := `{"step_index":0,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-01T03:00:02Z","model":"gemini-4-carbon-medium","input_tokens":50,"output_tokens":10,"content":"First child result"}` + "\n"
	secondChildTranscript := `{"step_index":0,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-01T03:00:05Z","model":"gemini-4-carbon-medium","input_tokens":50,"output_tokens":10,"content":"Second child result"}` + "\n"

	asmInsertFullRow(t, dbPath, parentID, "Parent", "", "", "", "2026-12-01 03:00:12+00:00", 0, 0)
	asmInsertFullRow(t, dbPath, firstChildID, "", parentID, "research", "", "2026-12-01 03:00:03+00:00", 0, 0)
	asmInsertFullRow(t, dbPath, secondChildID, "", parentID, "research", "", "2026-12-01 03:00:06+00:00", 0, 0)
	asmWriteTranscript(t, root, parentID, parentTranscript, mod)
	asmWriteTranscript(t, root, firstChildID, firstChildTranscript, mod)
	asmWriteTranscript(t, root, secondChildID, secondChildTranscript, mod)

	facts, err := GetSessionFacts(ctx, parentID)
	if err != nil || facts == nil {
		t.Fatalf("GetSessionFacts: %+v, err=%v", facts, err)
	}
	bySubID := map[string]string{}
	for _, sub := range facts.Session.Subagents {
		bySubID[sub.ID] = sub.Task
	}
	if bySubID[firstChildID] != "First research task" {
		t.Fatalf("first created child (%s) task = %q, want %q", firstChildID, bySubID[firstChildID], "First research task")
	}
	if bySubID[secondChildID] != "Second research task" {
		t.Fatalf("second created child (%s) task = %q, want %q", secondChildID, bySubID[secondChildID], "Second research task")
	}
}

func TestAsmLiveRunningToolsAndInteractiveStatus(t *testing.T) {
	home := asmBuildSyntheticStore(t, 0)
	idxSetHome(t, home)
	root := storeDir(home)

	now := time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC)
	unpairedTranscript := strings.Join([]string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-01T03:50:00Z","content":"<USER_REQUEST>\nRun tool\n</USER_REQUEST>"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-01T03:50:01Z","model":"gemini-4-carbon-medium","input_tokens":100,"output_tokens":20,"tool_calls":[{"name":"run_command","args":{"CommandLine":"sleep 60","toolSummary":"Sleep"}}]}`,
	}, "\n") + "\n"
	asmWriteTranscript(t, root, "live-unpaired", unpairedTranscript, now)
	tPath := transcriptPath(root, "live-unpaired")
	info, err := os.Stat(tPath)
	if err != nil {
		t.Fatal(err)
	}
	row := indexRow{
		ID:            "live-unpaired",
		WorkspaceURIs: []string{"file:///home/dev/repo"},
		LastModified:  now.Add(-10 * time.Minute),
	}

	// Verify parseTranscript with live=true marks EOF unpaired calls InFlight, not Cancelled.
	f, err := os.Open(tPath)
	if err != nil {
		t.Fatal(err)
	}
	trLive, err := parseTranscript(f, true)
	_ = f.Close()
	if err != nil || len(trLive.Tools) != 1 || !trLive.Tools[0].InFlight || trLive.Tools[0].Cancelled {
		t.Fatalf("live parseTranscript tools = %+v, err=%v", trLive.Tools, err)
	}

	// Verify applyConversationOverlay with live=true uses Live="interactive" and LiveStatus:
	// 1. With EOF unpaired tools in flight -> InTurn=true, Live="interactive", Status="busy".
	meta := vendors.EmptySessionMetadata()
	pm, _, ok := parseConversation(root, row, info, now, meta)
	if !ok {
		t.Fatal("parseConversation failed")
	}
	applyConversationOverlay(pm.parsed, &pm.extra, root, row, info, tPath, true, now, meta)
	if !pm.parsed.InTurn {
		t.Fatal("expected InTurn=true when live session has unpaired tool call at EOF")
	}
	if enr := meta.Lookup("live-unpaired"); enr == nil || enr.Live != "interactive" {
		t.Fatalf("Live = %+v, want interactive", enr)
	}
	if pm.parsed.Session.Status == nil || *pm.parsed.Session.Status != "busy" {
		t.Fatalf("Status = %v, want busy", pm.parsed.Session.Status)
	}

	// 2. Settled turn (no unpaired tools) with stale activity and lock held -> InTurn=false, Live="interactive", Status="idle".
	settledTranscript := strings.Join([]string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-01T03:50:00Z","content":"<USER_REQUEST>\nDone prompt\n</USER_REQUEST>"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-01T03:50:01Z","model":"gemini-4-carbon-medium","input_tokens":100,"output_tokens":20,"content":"All done."}`,
	}, "\n") + "\n"
	asmWriteTranscript(t, root, "live-settled", settledTranscript, now.Add(-10*time.Minute))
	settledPath := transcriptPath(root, "live-settled")
	settledInfo, err := os.Stat(settledPath)
	if err != nil {
		t.Fatal(err)
	}
	settledRow := indexRow{
		ID:           "live-settled",
		LastModified: now.Add(-10 * time.Minute),
	}
	metaSettled := vendors.EmptySessionMetadata()
	pmSettled, _, ok := parseConversation(root, settledRow, settledInfo, now, metaSettled)
	if !ok {
		t.Fatal("parseConversation(live-settled) failed")
	}
	applyConversationOverlay(pmSettled.parsed, &pmSettled.extra, root, settledRow, settledInfo, settledPath, true, now, metaSettled)
	if pmSettled.parsed.InTurn {
		t.Fatal("settled live conversation must have InTurn=false")
	}
	if enr := metaSettled.Lookup("live-settled"); enr == nil || enr.Live != "interactive" {
		t.Fatalf("Live = %+v, want interactive", enr)
	}
	if pmSettled.parsed.Session.Status == nil || *pmSettled.parsed.Session.Status != "idle" {
		t.Fatalf("stale settled live Status = %v, want idle", pmSettled.parsed.Session.Status)
	}
	// Within 2m activity window -> LiveStatus decides "busy".
	recentNow := time.Date(2026, 12, 1, 3, 51, 0, 0, time.UTC)
	applyConversationOverlay(pmSettled.parsed, &pmSettled.extra, root, settledRow, settledInfo, settledPath, true, recentNow, metaSettled)
	if pmSettled.parsed.Session.Status == nil || *pmSettled.parsed.Session.Status != "busy" {
		t.Fatalf("recent settled live Status = %v, want busy", pmSettled.parsed.Session.Status)
	}
}

func TestAsmCollectSinceSkipsOldFamiliesBeforeParsing(t *testing.T) {
	home := asmBuildSyntheticStore(t, 0)
	idxSetHome(t, home)
	root := storeDir(home)
	dbPath := indexDBPath(root)
	ctx := context.Background()

	oldTime := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	newTime := time.Date(2026, 12, 1, 5, 0, 0, 0, time.UTC)
	step := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-20T00:00:00Z","content":"<USER_REQUEST>\nPrompt\n</USER_REQUEST>"}` + "\n"

	asmInsertFullRow(t, dbPath, "old-conv", "Old", "", "", "", "2026-11-20 00:00:00+00:00", 0, 0)
	asmInsertFullRow(t, dbPath, "new-conv", "New", "", "", "", "2026-12-01 05:00:00+00:00", 0, 0)
	asmWriteTranscript(t, root, "old-conv", step, oldTime)
	asmWriteTranscript(t, root, "new-conv", step, newTime)

	counter := &asmCountingReadSource{base: vendors.LocalReadSource}
	restore := setReadSourceForTest(counter)
	t.Cleanup(restore)

	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	parsed, _, err := Collect(ctx, since)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(parsed) != 1 || parsed[0].Session.ID != "new-conv" {
		t.Fatalf("Collect(since) = %+v, want only new-conv", parsed)
	}
	if got := counter.transcriptOpens.Load(); got != 1 {
		t.Fatalf("transcriptOpens = %d, want 1 (old family skipped before parsing)", got)
	}
}

func TestAsmCollectSinceKeepsCLIAsCanonicalDuplicate(t *testing.T) {
	home := asmBuildSyntheticStore(t, 0)
	idxSetHome(t, home)
	cliRoot := storeDir(home)
	dbPath := indexDBPath(cliRoot)
	oldTime := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	newTime := time.Date(2026, 12, 1, 5, 0, 0, 0, time.UTC)
	asmInsertFullRow(t, dbPath, "shared-conv", "Shared", "", "", "", "2026-11-20 00:00:00+00:00", 0, 0)
	asmWriteTranscript(t, cliRoot, "shared-conv", `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-20T00:00:00Z","content":"<USER_REQUEST>\nCLI copy\n</USER_REQUEST>"}`+"\n", oldTime)

	desktopRoot := filepath.Join(home, ".gemini", "antigravity")
	if err := os.MkdirAll(desktopRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(indexDBPath(desktopRoot), db, 0o600); err != nil {
		t.Fatal(err)
	}
	asmWriteTranscript(t, desktopRoot, "shared-conv", `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-01T05:00:00Z","content":"<USER_REQUEST>\nWEB copy\n</USER_REQUEST>"}`+"\n", newTime)

	since := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC).UnixMilli()
	parsed, _, err := Collect(context.Background(), since)
	if err != nil {
		t.Fatalf("Collect(since): %v", err)
	}
	if len(parsed) != 0 {
		t.Fatalf("Collect(since) = %+v, want no session because the canonical CLI copy is old", parsed)
	}
}

func TestAsmCollectSinceFallsBackWhenCLITranscriptCannotOpen(t *testing.T) {
	home := asmBuildSyntheticStore(t, 0)
	idxSetHome(t, home)
	cliRoot := storeDir(home)
	oldTime := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	newTime := time.Date(2026, 12, 1, 5, 0, 0, 0, time.UTC)
	asmInsertFullRow(t, indexDBPath(cliRoot), "shared-conv", "Shared", "", "", "", "2026-11-20 00:00:00+00:00", 0, 0)
	asmWriteTranscript(t, cliRoot, "shared-conv", `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-20T00:00:00Z","content":"<USER_REQUEST>\nCLI copy\n</USER_REQUEST>"}`+"\n", oldTime)

	desktopRoot := filepath.Join(home, ".gemini", "antigravity")
	if err := os.MkdirAll(desktopRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := os.ReadFile(indexDBPath(cliRoot))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(indexDBPath(desktopRoot), db, 0o600); err != nil {
		t.Fatal(err)
	}
	asmWriteTranscript(t, desktopRoot, "shared-conv", `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-01T05:00:00Z","content":"<USER_REQUEST>\nWEB copy\n</USER_REQUEST>"}`+"\n", newTime)

	restore := setReadSourceForTest(&asmFailingOpenReadSource{
		ReadSource: vendors.LocalReadSource,
		failPath:   transcriptPath(cliRoot, "shared-conv"),
	})
	t.Cleanup(restore)
	since := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC).UnixMilli()
	parsed, _, err := Collect(context.Background(), since)
	if err != nil {
		t.Fatalf("Collect(since): %v", err)
	}
	if len(parsed) != 1 || parsed[0].Session.Name == nil || *parsed[0].Session.Name != "WEB copy" {
		t.Fatalf("Collect(since) = %+v, want the usable Desktop duplicate", parsed)
	}
}

func TestAsmParseCacheSeparatesAntigravityStores(t *testing.T) {
	home := asmBuildSyntheticStore(t, 0)
	idxSetHome(t, home)
	cliRoot := storeDir(home)
	stamp := time.Date(2026, 11, 30, 19, 45, 2, 0, time.UTC)
	asmInsertFullRow(t, indexDBPath(cliRoot), "shared-conv", "", "", "", "", "2026-11-30 19:45:02+00:00", 0, 0)
	asmWriteTranscript(t, cliRoot, "shared-conv", `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-30T19:45:02Z","content":"<USER_REQUEST>\nCLI copy\n</USER_REQUEST>"}`+"\n", stamp)
	cache := newAsmMemCache()
	vendors.SetParseCache(cache)
	t.Cleanup(func() { vendors.SetParseCache(nil) })

	first, _, err := Collect(context.Background(), 0)
	if err != nil || len(first) != 1 || first[0].Name != "CLI copy" {
		t.Fatalf("Collect(CLI) = %+v, err=%v", first, err)
	}
	cliPath := transcriptPath(cliRoot, "shared-conv")
	cliInfo, err := os.Stat(cliPath)
	if err != nil {
		t.Fatal(err)
	}
	desktopRoot := filepath.Join(home, ".gemini", "antigravity")
	if err := os.Rename(cliRoot, desktopRoot); err != nil {
		t.Fatal(err)
	}
	desktopInfo, err := os.Stat(transcriptPath(desktopRoot, "shared-conv"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcriptPath(desktopRoot, "shared-conv"), []byte(`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-30T19:45:02Z","content":"<USER_REQUEST>\nWEB copy\n</USER_REQUEST>"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(transcriptPath(desktopRoot, "shared-conv"), stamp, stamp); err != nil {
		t.Fatal(err)
	}
	desktopInfo, err = os.Stat(transcriptPath(desktopRoot, "shared-conv"))
	if err != nil {
		t.Fatal(err)
	}
	if cliInfo.Size() != desktopInfo.Size() || !cliInfo.ModTime().Equal(desktopInfo.ModTime()) {
		t.Fatalf("transcript stat differs: CLI=%d/%s desktop=%d/%s", cliInfo.Size(), cliInfo.ModTime(), desktopInfo.Size(), desktopInfo.ModTime())
	}
	second, _, err := Collect(context.Background(), 0)
	if err != nil || len(second) != 1 || second[0].Name != "WEB copy" {
		t.Fatalf("Collect(Desktop) = %+v, err=%v", second, err)
	}
}

func TestAsmGetSessionFactsStatsTargetTranscriptFirst(t *testing.T) {
	home := copyScenario(t, "v1520-subagent")
	idxSetHome(t, home)
	ctx := context.Background()

	counter := &asmCountingReadSource{base: vendors.LocalReadSource}
	restore := setReadSourceForTest(counter)
	t.Cleanup(restore)

	fam, _, err := GetSessionFamily(ctx, "non-existent-id")
	if err != nil || len(fam) != 0 {
		t.Fatalf("GetSessionFamily(missing) = %+v, err=%v", fam, err)
	}
	facts, err := GetSessionFacts(ctx, "non-existent-id")
	if err != nil || facts != nil {
		t.Fatalf("GetSessionFacts(missing) = %+v, err=%v", facts, err)
	}
	if got := counter.transcriptOpens.Load(); got != 0 {
		t.Fatalf("transcriptOpens = %d, want 0", got)
	}
}
