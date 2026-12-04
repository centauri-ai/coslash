package sessionbackupproducer

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/centauri-ai/coslash/collector/internal/collector"
	"github.com/centauri-ai/coslash/collector/internal/remote"
	"github.com/centauri-ai/coslash/collector/internal/session"
	"github.com/centauri-ai/coslash/collector/internal/vendors"
	"github.com/centauri-ai/coslash/collector/internal/vendors/agy"
	sessionbackupv1 "github.com/centauri-ai/coslash/collector/sessionbackup/v1"
	_ "modernc.org/sqlite"
)

func setupAgyBackupFixture(t *testing.T) (home, agyRoot, dbPath, rootTranscript, childTranscript string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("AGY_HOME", "")

	agyRoot = filepath.Join(home, ".gemini", "antigravity-cli")
	dbPath = filepath.Join(agyRoot, "conversation_summaries.db")
	if err := os.MkdirAll(agyRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	ddl := `
		PRAGMA journal_mode=DELETE;
		CREATE TABLE conversation_summaries (
			conversation_id TEXT PRIMARY KEY,
			title TEXT NOT NULL DEFAULT '',
			parent_conversation_id TEXT NOT NULL DEFAULT '',
			battle_id TEXT NOT NULL DEFAULT '',
			workspace_uris TEXT NOT NULL DEFAULT '[]',
			status TEXT NOT NULL DEFAULT '',
			last_modified_time TEXT NOT NULL DEFAULT '',
			step_count INTEGER NOT NULL DEFAULT 0,
			killed NUMERIC NOT NULL DEFAULT 0,
			not_fully_idle NUMERIC NOT NULL DEFAULT 0,
			raw_summary BLOB
		);`
	if _, err := db.Exec(ddl); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO conversation_summaries (conversation_id, title, parent_conversation_id, battle_id, raw_summary) VALUES ('root-id', 'Root Title', '', '', X'089601')`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO conversation_summaries (conversation_id, title, parent_conversation_id, battle_id, raw_summary) VALUES ('child-id', 'Child Title', 'root-id', '', X'089602')`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	writeFile := func(rel, content string) string {
		p := filepath.Join(agyRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	rootTranscript = writeFile("brain/root-id/.system_generated/logs/transcript_full.jsonl", "{\"step_index\":0,\"type\":\"USER_INPUT\"}\n")
	childTranscript = writeFile("brain/child-id/.system_generated/logs/transcript_full.jsonl", "{\"step_index\":0,\"type\":\"USER_INPUT\"}\n")

	// Excluded files that must never be captured or opened:
	writeFile("conversations/root-id.db", "forbidden-conversation-db")
	writeFile("presence/root-id.lock", "lock")
	writeFile("brain/root-id/attachment.png", "png-bytes")
	writeFile("brain/root-id/.system_generated/steps/0.json", "{}")
	return home, agyRoot, dbPath, rootTranscript, childTranscript
}

func shaFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestAgyBackupProducerRejectsSSHAndHandlesMissingAndNonRoot(t *testing.T) {
	home, _, _, _, _ := setupAgyBackupFixture(t)
	mgr := New(Options{
		Root:             t.TempDir(),
		CollectorVersion: "test",
		ParserVersion:    "test",
		LocalHome:        func() (string, error) { return home, nil },
	})
	ctx := context.Background()

	_, err := mgr.Prepare(ctx, Selection{SourceKind: sessionbackupv1.SourceSSH, SourceID: "remote-1", Agent: vendors.AgentAgy, SessionID: "root-id"})
	var prepErr *PreparationError
	if !errors.As(err, &prepErr) || len(prepErr.Coverage.Problems) == 0 || prepErr.Coverage.Problems[0].Code != sessionbackupv1.ProblemUnsupported {
		t.Fatalf("SSH selection err = %v", err)
	}

	_, err = mgr.Prepare(ctx, Selection{SourceKind: sessionbackupv1.SourceLocal, SourceID: "local", Agent: vendors.AgentAgy, SessionID: "does-not-exist"})
	if !errors.As(err, &prepErr) || !prepErr.SourceMissing {
		t.Fatalf("missing session err = %+v", err)
	}

	_, err = mgr.Prepare(ctx, Selection{SourceKind: sessionbackupv1.SourceLocal, SourceID: "local", Agent: vendors.AgentAgy, SessionID: "child-id"})
	if !errors.As(err, &prepErr) || len(prepErr.Coverage.Problems) == 0 || prepErr.Coverage.Problems[0].Code != sessionbackupv1.ProblemUnattributable {
		t.Fatalf("non-root child selection err = %+v", err)
	}

	emptyHome := t.TempDir()
	mgrEmpty := New(Options{
		Root:             t.TempDir(),
		CollectorVersion: "test",
		ParserVersion:    "test",
		LocalHome:        func() (string, error) { return emptyHome, nil },
	})
	_, err = mgrEmpty.Prepare(ctx, Selection{SourceKind: sessionbackupv1.SourceLocal, SourceID: "local", Agent: vendors.AgentAgy, SessionID: "root-id"})
	if !errors.As(err, &prepErr) || !prepErr.SourceMissing {
		t.Fatalf("missing agy root err = %+v", err)
	}
}

func TestFreezeAgyFamilyFromDesktopStore(t *testing.T) {
	home, cliRoot, _, _, _ := setupAgyBackupFixture(t)
	desktopRoot := filepath.Join(home, ".gemini", "antigravity")
	if err := os.Rename(cliRoot, desktopRoot); err != nil {
		t.Fatal(err)
	}

	staging := t.TempDir()
	frozen, err := freezeAgyFamilyFromRoots(
		context.Background(),
		staging,
		[]string{cliRoot, desktopRoot},
		"root-id",
		nil,
	)
	if err != nil {
		t.Fatalf("freezeAgyFamilyFromRoots(desktop) error: %v", err)
	}
	if len(frozen.ids) != 2 || frozen.ids[0] != "root-id" || frozen.ids[1] != "child-id" {
		t.Fatalf("frozen ids = %v, want [root-id child-id]", frozen.ids)
	}
}

func TestFreezeAgyFamilyContinuesAfterUnusableDuplicateRoot(t *testing.T) {
	home, cliRoot, dbPath, rootTranscript, childTranscript := setupAgyBackupFixture(t)
	desktopRoot := filepath.Join(home, ".gemini", "antigravity")
	if err := os.MkdirAll(desktopRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agy.IndexDBPath(desktopRoot), db, 0o600); err != nil {
		t.Fatal(err)
	}
	desktopTranscript := []byte("{\"store\":\"desktop\"}\n")
	for id, sourcePath := range map[string]string{"root-id": rootTranscript, "child-id": childTranscript} {
		content := desktopTranscript
		if id == "child-id" {
			content, err = os.ReadFile(sourcePath)
			if err != nil {
				t.Fatal(err)
			}
		}
		target := agy.TranscriptPath(desktopRoot, id)
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(rootTranscript); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(rootTranscript, 0o700); err != nil {
		t.Fatal(err)
	}

	staging := t.TempDir()
	frozen, err := freezeAgyFamilyFromRoots(context.Background(), staging, []string{cliRoot, desktopRoot}, "root-id", nil)
	if err != nil {
		t.Fatalf("freezeAgyFamilyFromRoots() error: %v", err)
	}
	if len(frozen.ids) != 2 || frozen.ids[0] != "root-id" || frozen.ids[1] != "child-id" {
		t.Fatalf("frozen ids = %v, want [root-id child-id]", frozen.ids)
	}
	gotTranscript, err := os.ReadFile(filepath.Join(staging, "members", "root-id", "raw", "agy-transcript.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if string(gotTranscript) != string(desktopTranscript) {
		t.Fatalf("frozen transcript = %q, want Desktop copy %q", gotTranscript, desktopTranscript)
	}
}

func TestFreezeAgyFamilyAllowlistAndMutationStability(t *testing.T) {
	_, agyRoot, dbPath, rootTranscript, childTranscript := setupAgyBackupFixture(t)
	convDB := filepath.Join(agyRoot, "conversations", "root-id.db")
	beforeHashes := map[string]string{
		dbPath:          shaFile(t, dbPath),
		rootTranscript:  shaFile(t, rootTranscript),
		childTranscript: shaFile(t, childTranscript),
		convDB:          shaFile(t, convDB),
	}

	staging := t.TempDir()
	frozen, err := freezeAgyFamily(context.Background(), staging, agyRoot, "root-id", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(frozen.ids) != 2 || frozen.ids[0] != "root-id" || frozen.ids[1] != "child-id" {
		t.Fatalf("frozen ids = %v", frozen.ids)
	}
	// Exactly 2 artifacts per member: agy-index-row and agy-transcript.
	if len(frozen.writes.artifacts) != 4 {
		t.Fatalf("artifacts = %+v, want 4", frozen.writes.artifacts)
	}
	for _, art := range frozen.writes.artifacts {
		if art.Source != sessionbackupv1.ArtifactSourceAgy {
			t.Fatalf("unexpected artifact source: %+v", art)
		}
		if art.SourceKey != sessionbackupv1.SourceKeyAgyIndexRow && art.SourceKey != sessionbackupv1.SourceKeyAgyTranscript {
			t.Fatalf("disallowed artifact source key: %+v", art)
		}
	}
	// Verify raw_summary protobuf blob was stripped from agy-index-row.json.
	rowBytes, err := os.ReadFile(filepath.Join(staging, "members", "root-id", "raw", "agy-index-row.json"))
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := sessionbackupv1.DecodeDatabaseRows(rowBytes, "root-id")
	if err != nil {
		t.Fatalf("agy-index-row is not contract rows: %v", err)
	}
	table := decoded.Tables[0]
	if slices.Contains(table.Columns, "raw_summary") || !slices.Contains(table.Columns, "title") ||
		table.Rows[0].Values[slices.Index(table.Columns, "title")].Value != "Root Title" {
		t.Fatalf("unexpected agy-index-row rows: %s", rowBytes)
	}

	for p, want := range beforeHashes {
		if got := shaFile(t, p); got != want {
			t.Fatalf("pre-existing file %s modified during freezeAgyFamily", p)
		}
	}

	// Root symlink succeeds.
	rootLink := filepath.Join(t.TempDir(), "agy-link")
	if err := os.Symlink(agyRoot, rootLink); err == nil {
		if _, err := freezeAgyFamily(context.Background(), t.TempDir(), rootLink, "root-id", nil); err != nil {
			t.Fatalf("root symlink freeze failed: %v", err)
		}
	}

	// Transcript mutation during capture fails with ProblemUnstable.
	_, err = freezeAgyFamily(context.Background(), t.TempDir(), agyRoot, "root-id", func() {
		f, openErr := os.OpenFile(rootTranscript, os.O_WRONLY|os.O_APPEND, 0o600)
		if openErr == nil {
			_, _ = f.WriteString("{\"step_index\":1}\n")
			_ = f.Close()
		}
	})
	var capErr *captureError
	if !errors.As(err, &capErr) || capErr.code != sessionbackupv1.ProblemUnstable {
		t.Fatalf("expected ProblemUnstable after transcript append, got %v", err)
	}

	// Index row mutation during capture fails with ProblemUnstable.
	_, err = freezeAgyFamily(context.Background(), t.TempDir(), agyRoot, "root-id", func() {
		db, openErr := sql.Open("sqlite", dbPath)
		if openErr == nil {
			_, _ = db.Exec(`UPDATE conversation_summaries SET title = 'Mutated' WHERE conversation_id = 'root-id'`)
			_ = db.Close()
		}
	})
	if !errors.As(err, &capErr) || capErr.code != sessionbackupv1.ProblemUnstable {
		t.Fatalf("expected ProblemUnstable after index row mutation, got %v", err)
	}

	// D-16: a placeholder child without a transcript is skipped cleanly, whereas a
	// nested symlink child is rejected with ProblemUnattributable.
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO conversation_summaries (conversation_id, title, parent_conversation_id, battle_id, raw_summary) VALUES ('placeholder-child', '', 'root-id', '', NULL)`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	_ = db.Close()

	frozenWithPlaceholder, err := freezeAgyFamily(context.Background(), t.TempDir(), agyRoot, "root-id", nil)
	if err != nil || len(frozenWithPlaceholder.ids) != 2 {
		t.Fatalf("freeze with placeholder child = %+v, %v", frozenWithPlaceholder, err)
	}

	symlinkChildDir := filepath.Join(agyRoot, "brain", "placeholder-child")
	if err := os.Symlink(filepath.Join(agyRoot, "brain", "child-id"), symlinkChildDir); err == nil {
		_, err = freezeAgyFamily(context.Background(), t.TempDir(), agyRoot, "root-id", nil)
		if !errors.As(err, &capErr) || capErr.code != sessionbackupv1.ProblemUnattributable {
			t.Fatalf("expected ProblemUnattributable for nested symlink child, got %v", err)
		}
		_ = os.Remove(symlinkChildDir)
	}
}

func TestAgyDatabaseValueFailsCaptureForUnencodableValues(t *testing.T) {
	for name, val := range map[string]any{
		"invalid utf8 bytes":  []byte{0xff, 0xfe},
		"invalid utf8 string": string([]byte{0xff, 0xfe}),
		"oversized text":      strings.Repeat("x", sessionbackupv1.MaxDatabaseValueBytes+1),
		"nan float":           math.NaN(),
		"inf float":           math.Inf(1),
		"unsupported type":    struct{}{},
	} {
		if got, err := agyDatabaseValue(val); err == nil {
			t.Fatalf("%s: expected error, got %+v", name, got)
		}
	}

	_, agyRoot, dbPath, _, _ := setupAgyBackupFixture(t)
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE conversation_summaries SET title = X'FFFE' WHERE conversation_id = 'root-id'`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	_ = db.Close()

	_, err = freezeAgyFamily(context.Background(), t.TempDir(), agyRoot, "root-id", nil)
	var capErr *captureError
	if !errors.As(err, &capErr) || capErr.code != sessionbackupv1.ProblemInvalid {
		t.Fatalf("expected ProblemInvalid for non-UTF8 column value, got %v", err)
	}
}

func TestAgyCaptureIgnoresUnrelatedBadRows(t *testing.T) {
	_, agyRoot, dbPath, _, _ := setupAgyBackupFixture(t)
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO conversation_summaries (conversation_id, title) VALUES ('other-bad-title', X'FFFE')`,
		`INSERT INTO conversation_summaries (conversation_id, title) VALUES ('other-symlink', 'Other')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
	}
	_ = db.Close()
	badDir := filepath.Join(agyRoot, "brain", "other-bad-title", ".system_generated", "logs")
	if err := os.MkdirAll(badDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, "transcript_full.jsonl"), []byte("{\"step_index\":0,\"type\":\"USER_INPUT\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(agyRoot, "brain", "child-id"), filepath.Join(agyRoot, "brain", "other-symlink")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	frozen, err := freezeAgyFamily(context.Background(), t.TempDir(), agyRoot, "root-id", nil)
	if err != nil || len(frozen.ids) != 2 {
		t.Fatalf("freeze root-id with unrelated bad rows = %+v, %v", frozen, err)
	}
	_, err = freezeAgyFamily(context.Background(), t.TempDir(), agyRoot, "other-bad-title", nil)
	var capErr *captureError
	if !errors.As(err, &capErr) || capErr.code != sessionbackupv1.ProblemInvalid {
		t.Fatalf("expected ProblemInvalid when the target row itself is unencodable, got %v", err)
	}
}

func TestPrepareAgyEndToEndWithFakeVendor(t *testing.T) {
	home, _, _, _, _ := setupAgyBackupFixture(t)
	workDir := filepath.Join(home, "repo")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	var familyLoads int
	restore := collector.SetVendorSourceForTest(vendors.AgentAgy, collector.VendorSourceHooks{
		LoadFamily: func(_ context.Context, id string) ([]*vendors.ParsedSession, *vendors.SessionMetadata, error) {
			familyLoads++
			t0 := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC).UnixMilli()
			p1 := "Root prompt"
			root := &vendors.ParsedSession{
				Session: &session.Session{
					ID: "root-id", Agent: vendors.AgentAgy, WorkingDirectory: workDir,
					StartedAt: t0, LastActivityTime: t0 + 10_000,
					TokensKnown: true,
					Tokens:      map[string]session.ModelTokens{"claude-sonnet-4-5": {InputTokens: 100, OutputTokens: 50}},
					SessionDetails: session.SessionDetails{
						FirstPrompt: &p1, Turns: 1, ToolUses: 1,
						Digest: []session.DigestEntry{
							{Category: session.DigestFirstPrompt, Description: p1, Turn: 1, Time: t0},
							{Category: session.DigestSubagent, Description: "Worker", SpawnKey: "s1", Turn: 1, Time: t0 + 1_000},
						},
					},
				},
				Spawns: map[string]vendors.SpawnState{"s1": {Task: "Sub prompt", Completed: true}},
			}
			p2 := "Sub prompt"
			child := &vendors.ParsedSession{
				ParentID: "root-id", SpawnKey: "s1", InTurn: false,
				Session: &session.Session{
					ID: "child-id", Agent: vendors.AgentAgy, WorkingDirectory: workDir,
					StartedAt: t0 + 1_000, LastActivityTime: t0 + 5_000,
					TokensKnown:    true,
					Tokens:         map[string]session.ModelTokens{"claude-sonnet-4-5": {InputTokens: 50, OutputTokens: 20}},
					SessionDetails: session.SessionDetails{FirstPrompt: &p2, Turns: 1},
				},
			}
			return []*vendors.ParsedSession{root, child}, vendors.EmptySessionMetadata(), nil
		},
	})
	defer restore()

	repoURL := "https://github.com/example/agy-repo"
	bundlesDir := t.TempDir()
	mgr := New(Options{
		Root:             bundlesDir,
		CollectorVersion: "0.0.0-test",
		ParserVersion:    "0.0.0-test",
		LocalHome:        func() (string, error) { return home, nil },
		OpenSource: func(context.Context, Selection) (SourceHandle, error) {
			return SourceHandle{
				Source: vendors.LocalReadSource,
				Home:   home,
				Enrichment: map[string]remote.BackupSessionEnrichment{
					"root-id":  {Repository: &repoURL},
					"child-id": {Repository: &repoURL},
				},
			}, nil
		},
	})

	prepared, err := mgr.Prepare(context.Background(), Selection{
		SourceKind: sessionbackupv1.SourceLocal,
		SourceID:   "local",
		Agent:      vendors.AgentAgy,
		SessionID:  "root-id",
	})
	if familyLoads != 1 {
		t.Fatalf("LoadVendorFamily calls = %d, want 1", familyLoads)
	}
	if err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	if _, err := sessionbackupv1.VerifyDirectory(filepath.Join(bundlesDir, prepared.BundleID)); err != nil {
		t.Fatalf("VerifyDirectory failed: %v", err)
	}
}
