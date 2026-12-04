package inventory

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/centauri-ai/coslash/collector/internal/collector"
	"github.com/centauri-ai/coslash/collector/internal/session"
	"github.com/centauri-ai/coslash/collector/internal/vendors"
	_ "modernc.org/sqlite"
)

const agyTestDDL = `
CREATE TABLE conversation_summaries (
	conversation_id TEXT PRIMARY KEY,
	title TEXT NOT NULL DEFAULT '',
	last_modified_time TEXT NOT NULL DEFAULT '',
	parent_conversation_id TEXT NOT NULL DEFAULT '',
	battle_id TEXT NOT NULL DEFAULT '',
	workspace_uris TEXT NOT NULL DEFAULT '[]',
	status TEXT NOT NULL DEFAULT '',
	step_count INTEGER NOT NULL DEFAULT 0,
	killed NUMERIC NOT NULL DEFAULT 0,
	not_fully_idle NUMERIC NOT NULL DEFAULT 0,
	raw_summary BLOB
);`

type agyTestRow struct {
	id, title, parentID, battleID string
	lastModified                  int64
}

func createAgyTestDB(tb testing.TB, dbPath string, rows []agyTestRow) {
	tb.Helper()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		tb.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		tb.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA journal_mode=DELETE;"); err != nil {
		_ = db.Close()
		tb.Fatal(err)
	}
	if _, err := db.Exec(agyTestDDL); err != nil {
		_ = db.Close()
		tb.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		_ = db.Close()
		tb.Fatal(err)
	}
	stmt, err := tx.Prepare(`INSERT INTO conversation_summaries (conversation_id, title, last_modified_time, parent_conversation_id, battle_id) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		_ = db.Close()
		tb.Fatal(err)
	}
	for _, r := range rows {
		if _, err := stmt.Exec(r.id, r.title, r.lastModified, r.parentID, r.battleID); err != nil {
			_ = stmt.Close()
			_ = db.Close()
			tb.Fatal(err)
		}
	}
	if err := stmt.Close(); err != nil {
		_ = db.Close()
		tb.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		_ = db.Close()
		tb.Fatal(err)
	}
	if err := db.Close(); err != nil {
		tb.Fatal(err)
	}
}

func writeAgyTranscript(tb testing.TB, agyRoot, id, content string, stamp time.Time) string {
	tb.Helper()
	p := filepath.Join(agyRoot, "brain", id, ".system_generated", "logs", "transcript_full.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		tb.Fatal(err)
	}
	if err := os.Chtimes(p, stamp, stamp); err != nil {
		tb.Fatal(err)
	}
	return p
}

func fileSHA256(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func agySnapshotFingerprint(s *Snapshot) string {
	h := sha256.New()
	for _, f := range s.Files {
		if f.Agent == vendors.AgentAgy {
			fmt.Fprintf(h, "%s:%d:%d\n", f.Path, f.Size, f.ModTimeMs)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func TestAgyInventoryStatsIndexWalAndListedTranscripts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GROK_HOME", "")
	t.Setenv("AGY_HOME", "")

	agyRoot := AgyRoot(home)
	dbPath := filepath.Join(agyRoot, "conversation_summaries.db")
	createAgyTestDB(t, dbPath, []agyTestRow{
		{id: "root-1", title: "Root", lastModified: now.Add(-time.Hour).Unix()},
		{id: "child-1", title: "Subagent", parentID: "root-1", lastModified: now.Add(-30 * time.Minute).Unix()},
		{id: "battle-b", title: "Battle B", battleID: "b1", lastModified: now.Add(-2 * time.Hour).Unix()},
		{id: "battle-a", title: "Battle A", battleID: "b1", lastModified: now.Add(-2 * time.Hour).Unix()},
		{id: "missing-transcript", title: "No transcript", lastModified: now.Add(-time.Hour).Unix()},
	})
	dbStamp := now.Add(-10 * time.Minute)
	if err := os.Chtimes(dbPath, dbStamp, dbStamp); err != nil {
		t.Fatal(err)
	}
	// Simulate an uncheckpointed WAL sidecar on disk.
	walPath := dbPath + "-wal"
	if err := os.WriteFile(walPath, []byte("simulated-nonempty-wal-frames"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(walPath, dbStamp, dbStamp); err != nil {
		t.Fatal(err)
	}

	rootTranscript := writeAgyTranscript(t, agyRoot, "root-1", "{\"step_index\":0}\n", now.Add(-time.Hour))
	childTranscript := writeAgyTranscript(t, agyRoot, "child-1", "{\"step_index\":0}\n{\"step_index\":1}\n", now.Add(-20*time.Minute))
	battleATranscript := writeAgyTranscript(t, agyRoot, "battle-a", "{\"step_index\":0}\n", now.Add(-2*time.Hour))
	battleBTranscript := writeAgyTranscript(t, agyRoot, "battle-b", "{\"step_index\":0}\n", now.Add(-90*time.Minute))

	// Excluded paths that must never be counted or opened:
	convDB := filepath.Join(agyRoot, "conversations", "root-1.db")
	write(t, convDB, 4096, 5*time.Minute)
	lockFile := filepath.Join(agyRoot, "presence", "root-1.lock")
	write(t, lockFile, 16, time.Minute)
	unlisted := writeAgyTranscript(t, agyRoot, "unlisted-orphan", "{\"step_index\":0}\n", time.Now())

	preHashes := map[string]string{
		dbPath:            fileSHA256(t, dbPath),
		walPath:           fileSHA256(t, walPath),
		rootTranscript:    fileSHA256(t, rootTranscript),
		childTranscript:   fileSHA256(t, childTranscript),
		battleATranscript: fileSHA256(t, battleATranscript),
		battleBTranscript: fileSHA256(t, battleBTranscript),
		convDB:            fileSHA256(t, convDB),
		lockFile:          fileSHA256(t, lockFile),
		unlisted:          fileSHA256(t, unlisted),
	}

	snapshot, err := Scan(context.Background(), Options{Home: home, OpenCodeDB: filepath.Join(home, "none.db"), Now: now})
	if err != nil {
		t.Fatal(err)
	}
	// 2 database files (db + wal) + 4 existing indexed transcripts = 6 files; 1 missing transcript skipped.
	if len(snapshot.Files) != 6 || snapshot.Skipped != 1 {
		t.Fatalf("files=%d (%+v), skipped=%d", len(snapshot.Files), snapshot.Files, snapshot.Skipped)
	}
	report := snapshot.Inventory()
	if len(report.Agents) != 1 || report.Agents[0].Agent != vendors.AgentAgy || report.Agents[0].Files != 6 {
		t.Fatalf("inventory agents = %+v", report.Agents)
	}
	// Two logical session families: root-1 (with child-1) and battle-a (with battle-b).
	if report.Windows.All.Sessions != 2 {
		t.Fatalf("sessions = %d, want 2", report.Windows.All.Sessions)
	}

	keep := KeepCached(context.Background(), snapshot)
	if !keep(vendors.AgentAgy, "root-1") || !keep(vendors.AgentAgy, "child-1") || !keep(vendors.AgentAgy, "battle-a") || !keep(vendors.AgentAgy, rootTranscript) || keep(vendors.AgentAgy, "unlisted-orphan") {
		t.Fatal("KeepCached predicate mismatch for agy")
	}

	for p, want := range preHashes {
		if got := fileSHA256(t, p); got != want {
			t.Fatalf("pre-existing file %s modified during Scan", p)
		}
	}

	// Root symlink is allowed (like Grok), while nested symlinks inside brain/ are rejected.
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret.jsonl")
	if err := os.WriteFile(outsideFile, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	nestedLinkDir := filepath.Join(agyRoot, "brain", "missing-transcript", ".system_generated", "logs")
	if err := os.MkdirAll(nestedLinkDir, 0o700); err != nil {
		t.Fatal(err)
	}
	nestedLink := filepath.Join(nestedLinkDir, "transcript_full.jsonl")
	if err := os.Symlink(outsideFile, nestedLink); err == nil {
		rootAlias := filepath.Join(t.TempDir(), "agy-root-link")
		if err := os.Symlink(agyRoot, rootAlias); err == nil {
			t.Setenv("AGY_HOME", rootAlias)
			snap2, err := Scan(context.Background(), Options{Home: home, OpenCodeDB: filepath.Join(home, "none.db"), Now: now})
			if err != nil {
				t.Fatal(err)
			}
			if len(snap2.Files) != 6 || snap2.Skipped != 1 {
				t.Fatalf("symlink scan: files=%d skipped=%d", len(snap2.Files), snap2.Skipped)
			}
		}
	}
}

func TestAgyInventoryDetectsLiveTranscriptGrowth(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GROK_HOME", "")
	t.Setenv("AGY_HOME", "")

	agyRoot := AgyRoot(home)
	dbPath := filepath.Join(agyRoot, "conversation_summaries.db")
	// Placeholder index row (last_modified_time = 0) while agy runs live.
	createAgyTestDB(t, dbPath, []agyTestRow{
		{id: "live-conv", title: "", lastModified: 0},
	})
	t0 := now.Add(-5 * time.Minute)
	if err := os.Chtimes(dbPath, t0, t0); err != nil {
		t.Fatal(err)
	}
	transcriptPath := writeAgyTranscript(t, agyRoot, "live-conv", "{\"step_index\":0,\"type\":\"USER_INPUT\"}\n", t0)

	snap1, err := Scan(context.Background(), Options{Home: home, OpenCodeDB: filepath.Join(home, "none.db"), Now: now})
	if err != nil {
		t.Fatal(err)
	}
	fp1 := agySnapshotFingerprint(snap1)

	// Append a live step to transcript_full.jsonl without modifying conversation_summaries.db.
	f, err := os.OpenFile(transcriptPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("{\"step_index\":1,\"type\":\"PLANNER_RESPONSE\"}\n"); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	t1 := t0.Add(30 * time.Second)
	if err := os.Chtimes(transcriptPath, t1, t1); err != nil {
		t.Fatal(err)
	}

	snap2, err := Scan(context.Background(), Options{Home: home, OpenCodeDB: filepath.Join(home, "none.db"), Now: now})
	if err != nil {
		t.Fatal(err)
	}
	fp2 := agySnapshotFingerprint(snap2)
	if fp1 == fp2 {
		t.Fatalf("expected new fingerprint after live transcript append, stayed %s", fp1)
	}
	if snap2.Inventory().Bytes <= snap1.Inventory().Bytes {
		t.Fatalf("expected inventory bytes to grow: before=%d after=%d", snap1.Inventory().Bytes, snap2.Inventory().Bytes)
	}
}

func TestAgyDiscoverStreamsFakeVendorFamilies(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("GROK_HOME", "")
	t.Setenv("AGY_HOME", "")

	workDir := filepath.Join(home, "repo")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	agyRoot := AgyRoot(home)
	dbPath := filepath.Join(agyRoot, "conversation_summaries.db")
	createAgyTestDB(t, dbPath, []agyTestRow{
		{id: "fam-newer", title: "Newer", lastModified: now.Add(-10 * time.Minute).Unix()},
		{id: "fam-newer-sub", title: "Child", parentID: "fam-newer", lastModified: now.Add(-5 * time.Minute).Unix()},
		{id: "fam-older", title: "Older", lastModified: now.Add(-2 * time.Hour).Unix()},
	})
	writeAgyTranscript(t, agyRoot, "fam-newer", "{\"step_index\":0}\n", now.Add(-10*time.Minute))
	writeAgyTranscript(t, agyRoot, "fam-newer-sub", "{\"step_index\":0}\n", now.Add(-5*time.Minute))
	writeAgyTranscript(t, agyRoot, "fam-older", "{\"step_index\":0}\n", now.Add(-2*time.Hour))

	restore := collector.SetVendorSourceForTest(vendors.AgentAgy, collector.VendorSourceHooks{
		LoadFamily: func(_ context.Context, id string) ([]*vendors.ParsedSession, *vendors.SessionMetadata, error) {
			prompt := "Task for " + id
			switch id {
			case "fam-newer":
				tMs := now.Add(-5 * time.Minute).UnixMilli()
				root := &vendors.ParsedSession{
					Session: &session.Session{
						ID: "fam-newer", Agent: vendors.AgentAgy, WorkingDirectory: workDir,
						StartedAt: tMs - 60_000, LastActivityTime: tMs,
						SessionDetails: session.SessionDetails{FirstPrompt: &prompt, Turns: 1},
					},
					Spawns: map[string]vendors.SpawnState{"s1": {Task: "sub", Completed: true}},
				}
				childPrompt := "Sub task"
				child := &vendors.ParsedSession{
					ParentID: "fam-newer", SpawnKey: "s1", InTurn: false,
					Session: &session.Session{
						ID: "fam-newer-sub", Agent: vendors.AgentAgy, WorkingDirectory: workDir,
						StartedAt: tMs - 30_000, LastActivityTime: tMs,
						SessionDetails: session.SessionDetails{FirstPrompt: &childPrompt, Turns: 1},
					},
				}
				return []*vendors.ParsedSession{root, child}, vendors.EmptySessionMetadata(), nil
			case "fam-older":
				tMs := now.Add(-2 * time.Hour).UnixMilli()
				root := &vendors.ParsedSession{
					Session: &session.Session{
						ID: "fam-older", Agent: vendors.AgentAgy, WorkingDirectory: workDir,
						StartedAt: tMs - 60_000, LastActivityTime: tMs,
						SessionDetails: session.SessionDetails{FirstPrompt: &prompt, Turns: 1},
					},
				}
				return []*vendors.ParsedSession{root}, vendors.EmptySessionMetadata(), nil
			default:
				return nil, vendors.EmptySessionMetadata(), nil
			}
		},
	})
	defer restore()

	snapshot, err := Scan(context.Background(), Options{Home: home, OpenCodeDB: filepath.Join(home, "none.db"), Now: now})
	if err != nil {
		t.Fatal(err)
	}
	var batches []Batch
	for batch, err := range Discover(context.Background(), DiscoverOptions{Snapshot: snapshot, FirstBatchFamilies: 1, BatchFamilies: 1}) {
		if err != nil {
			t.Fatal(err)
		}
		batches = append(batches, batch)
	}
	if len(batches) != 2 {
		t.Fatalf("batches = %d, want 2", len(batches))
	}
	if len(batches[0].Sessions) != 1 || batches[0].Sessions[0].ID != "fam-newer" || len(batches[0].Sessions[0].Subagents) != 1 {
		t.Fatalf("first batch = %+v", batches[0].Sessions)
	}
	if batches[0].ContentBytes[vendors.AgentAgy+"\x00fam-newer"] <= 0 {
		t.Fatalf("missing ContentBytes for agy: %+v", batches[0].ContentBytes)
	}
	if len(batches[1].Sessions) != 1 || batches[1].Sessions[0].ID != "fam-older" || !batches[1].Cursor.Complete {
		t.Fatalf("second batch = %+v, cursor=%+v", batches[1].Sessions, batches[1].Cursor)
	}
}

func setup500AgyStore(tb testing.TB) (string, string) {
	tb.Helper()
	home := tb.TempDir()
	tb.Setenv("HOME", home)
	tb.Setenv("USERPROFILE", home)
	tb.Setenv("GROK_HOME", "")
	tb.Setenv("AGY_HOME", "")

	agyRoot := AgyRoot(home)
	rows := make([]agyTestRow, 500)
	stamp := now.Add(-time.Hour)
	for i := range rows {
		id := fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1)
		rows[i] = agyTestRow{id: id, title: "Synthetic", lastModified: stamp.Unix()}
		writeAgyTranscript(tb, agyRoot, id, "{\"step_index\":0,\"type\":\"USER_INPUT\"}\n", stamp)
	}
	createAgyTestDB(tb, filepath.Join(agyRoot, "conversation_summaries.db"), rows)
	return home, filepath.Join(home, "none.db")
}

// TestAgyInventoryScan500IsFast guards against pathological slowdowns (for
// example per-row database opens). Shared CI runners, Windows in particular,
// are too noisy for a tight wall-clock budget, so it takes the fastest of three
// warm scans against a loose bound; BenchmarkAgyInventoryScan500 tracks the
// real cost (about 30 ms on Linux).
func TestAgyInventoryScan500IsFast(t *testing.T) {
	if testing.Short() {
		t.Skip("wall-clock check skipped in -short mode")
	}
	home, missingDB := setup500AgyStore(t)
	opts := Options{Home: home, OpenCodeDB: missingDB, Now: now}
	// Warm up one scan so a cold SQLite schema cache does not skew timing.
	if _, err := Scan(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	best := time.Duration(1<<63 - 1)
	for range 3 {
		started := time.Now()
		snapshot, err := Scan(context.Background(), opts)
		elapsed := time.Since(started)
		if err != nil {
			t.Fatal(err)
		}
		if len(snapshot.Files) != 501 {
			t.Fatalf("files = %d, want 501 (1 index DB + 500 transcripts)", len(snapshot.Files))
		}
		best = min(best, elapsed)
	}
	if best >= 250*time.Millisecond {
		t.Fatalf("fastest 500-row agy inventory scan took %v, budget is < 250ms", best)
	}
}

func TestAgyInventoryDiscoversDesktopStore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GROK_HOME", "")
	t.Setenv("AGY_HOME", "")

	desktopRoot := filepath.Join(home, ".gemini", "antigravity")
	stamp := now.Add(-time.Hour)
	createAgyTestDB(t, filepath.Join(desktopRoot, "conversation_summaries.db"), []agyTestRow{
		{id: "desktop-1", title: "Desktop Session", lastModified: stamp.Unix()},
	})
	desktopTranscript := writeAgyTranscript(t, desktopRoot, "desktop-1", "{\"step_index\":0,\"type\":\"USER_INPUT\"}\n", stamp)

	snapshot, err := Scan(context.Background(), Options{Home: home, OpenCodeDB: filepath.Join(home, "none.db"), Now: now})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range snapshot.Missing {
		if m == vendors.AgentAgy {
			t.Fatalf("expected agy not to be missing when desktop store exists: %+v", snapshot.Missing)
		}
	}
	found := false
	for _, f := range snapshot.Files {
		if f.Agent == vendors.AgentAgy && f.Path == desktopTranscript && f.Session && f.FamilyID == "desktop-1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("desktop transcript %q not found in inventory files: %+v", desktopTranscript, snapshot.Files)
	}
}

func TestAgyInventoryCountsOverlappingSessionOnce(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GROK_HOME", "")
	t.Setenv("AGY_HOME", "")

	stamp := now.Add(-time.Hour)
	roots := []string{AgyRoot(home), filepath.Join(home, ".gemini", "antigravity")}
	for _, root := range roots {
		createAgyTestDB(t, filepath.Join(root, "conversation_summaries.db"), []agyTestRow{
			{id: "shared-session", title: "Shared", lastModified: stamp.Unix()},
		})
		writeAgyTranscript(t, root, "shared-session", "{\"step_index\":0}\n", stamp)
	}

	snapshot, err := Scan(context.Background(), Options{Home: home, OpenCodeDB: filepath.Join(home, "none.db"), Now: now})
	if err != nil {
		t.Fatal(err)
	}
	var agyFiles, sessionMarkers int
	for _, file := range snapshot.Files {
		if file.Agent != vendors.AgentAgy {
			continue
		}
		agyFiles++
		if file.Session {
			sessionMarkers++
		}
	}
	if agyFiles != 4 || sessionMarkers != 1 {
		t.Fatalf("Antigravity files=%d session markers=%d, want all 4 files and one session marker", agyFiles, sessionMarkers)
	}
	if got := snapshot.Inventory().Windows.All.Sessions; got != 1 {
		t.Fatalf("inventory sessions = %d, want 1", got)
	}
}

func BenchmarkAgyInventoryScan500(b *testing.B) {
	home, missingDB := setup500AgyStore(b)
	opts := Options{Home: home, OpenCodeDB: missingDB, Now: now}
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		snapshot, err := Scan(ctx, opts)
		if err != nil {
			b.Fatal(err)
		}
		if len(snapshot.Files) != 501 {
			b.Fatalf("files = %d", len(snapshot.Files))
		}
	}
}
