package agy

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type idxFileDigest struct {
	size int64
	hash [sha256.Size]byte
}

func idxSnapshotStore(t *testing.T, root string) map[string]idxFileDigest {
	t.Helper()
	snap := map[string]idxFileDigest{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		snap[filepath.ToSlash(rel)] = idxFileDigest{
			size: info.Size(),
			hash: sha256.Sum256(data),
		}
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return snap
}

func idxAssertStoreUnchanged(t *testing.T, root string, before map[string]idxFileDigest) {
	t.Helper()
	after := idxSnapshotStore(t, root)
	for rel, want := range before {
		got, ok := after[rel]
		if !ok {
			t.Errorf("pre-existing file deleted: %s", rel)
			continue
		}
		if got != want {
			t.Errorf("pre-existing file modified: %s (size %d->%d, hash %x->%x)", rel, want.size, got.size, want.hash[:8], got.hash[:8])
		}
	}
	for rel := range after {
		if _, existed := before[rel]; existed {
			continue
		}
		if rel != "conversation_summaries.db-wal" && rel != "conversation_summaries.db-shm" {
			t.Errorf("unexpected file created in store: %s", rel)
		}
	}
}

func idxCreateIndexDB(t *testing.T, root string, statements ...string) string {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	dbPath := indexDBPath(root)
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range statements {
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			t.Fatalf("exec %q: %v", stmt, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return dbPath
}

func TestReadIndexAllScenarios(t *testing.T) {
	for _, name := range scenarios(t) {
		t.Run(name, func(t *testing.T) {
			home := copyScenario(t, name)
			exp := loadExpected(t, name)

			rows, err := readIndex(t.Context(), storeDir(home))
			if err != nil {
				t.Fatalf("readIndex(%s): %v", name, err)
			}
			if len(rows) != len(exp.Conversations) {
				t.Fatalf("len(rows) = %d, want %d", len(rows), len(exp.Conversations))
			}

			byID := make(map[string]indexRow, len(rows))
			for _, r := range rows {
				byID[r.ID] = r
			}

			for _, want := range exp.Conversations {
				got, ok := byID[want.ID]
				if !ok {
					t.Errorf("missing conversation %s", want.ID)
					continue
				}
				if got.ParentID != want.ParentID {
					t.Errorf("%s ParentID = %q, want %q", want.ID, got.ParentID, want.ParentID)
				}
				if got.AgentName != want.AgentName {
					t.Errorf("%s AgentName = %q, want %q", want.ID, got.AgentName, want.AgentName)
				}
				if got.BattleID != want.BattleID {
					t.Errorf("%s BattleID = %q, want %q", want.ID, got.BattleID, want.BattleID)
				}
				if got.WinnerID != want.WinnerID {
					t.Errorf("%s WinnerID = %q, want %q", want.ID, got.WinnerID, want.WinnerID)
				}
				if !slices.Equal(got.WorkspaceURIs, want.WorkspaceURIs) {
					t.Errorf("%s WorkspaceURIs = %v, want %v", want.ID, got.WorkspaceURIs, want.WorkspaceURIs)
				}
				if got.Placeholder != want.Placeholder {
					t.Errorf("%s Placeholder = %v, want %v", want.ID, got.Placeholder, want.Placeholder)
				}
				if want.Placeholder && !got.LastModified.IsZero() {
					t.Errorf("%s placeholder has non-zero LastModified %v", want.ID, got.LastModified)
				}
				if !want.Placeholder && got.LastModified.IsZero() {
					t.Errorf("%s non-placeholder has zero LastModified", want.ID)
				}
				if got.Status == "" {
					t.Errorf("%s Status is empty", want.ID)
				}
			}

			if name == "v1520-subagent" {
				child := byID["99ca62ba-35cf-42e2-b6e4-c03b494061e9"]
				if child.NestingDepth != 1 {
					t.Errorf("subagent NestingDepth = %d, want 1", child.NestingDepth)
				}
				root := byID["0c9c3c7b-9c36-442c-8fd5-c6c3d45cad2b"]
				if root.Preview == "" || root.StepCount != 8 || root.Title != "" || root.Killed || root.NotFullyIdle {
					t.Errorf("unexpected root metadata: %+v", root)
				}
			}
			if name == "synthetic-placeholder-complete" {
				row := rows[0]
				if !row.NotFullyIdle || row.Killed || row.StepCount != 0 {
					t.Errorf("unexpected placeholder flags: %+v", row)
				}
			}
		})
	}
}

func TestReadIndexPlaceholders(t *testing.T) {
	for _, scenario := range []string{"v1520-killed-placeholder", "synthetic-placeholder-complete"} {
		home := copyScenario(t, scenario)
		rows, err := readIndex(t.Context(), storeDir(home))
		if err != nil {
			t.Fatalf("%s: readIndex error: %v", scenario, err)
		}
		if len(rows) != 1 {
			t.Fatalf("%s: len(rows) = %d, want 1", scenario, len(rows))
		}
		if !rows[0].Placeholder || !rows[0].LastModified.IsZero() {
			t.Fatalf("%s: got Placeholder=%v LastModified=%v, want true and zero time", scenario, rows[0].Placeholder, rows[0].LastModified)
		}
	}
}

func TestReadIndexSymlinkedStore(t *testing.T) {
	home := copyScenario(t, "v1520-symlink-source")
	exp := loadExpected(t, "v1520-symlink-source")
	linkRoot := filepath.Join(t.TempDir(), "linked-store")
	if err := os.Symlink(storeDir(home), linkRoot); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	rows, err := readIndex(t.Context(), linkRoot)
	if err != nil {
		t.Fatalf("readIndex through symlink: %v", err)
	}
	if len(rows) != 1 || rows[0].ID != exp.Conversations[0].ID {
		t.Fatalf("rows = %+v, want ID %s", rows, exp.Conversations[0].ID)
	}
}

func TestReadIndexMissingRootAndEmptyDir(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	rows, err := readIndex(t.Context(), missing)
	if err != nil || rows != nil {
		t.Fatalf("missing root: rows=%v err=%v, want nil, nil", rows, err)
	}

	emptyDir := filepath.Join(t.TempDir(), "empty-store")
	if err := os.MkdirAll(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rows, err = readIndex(t.Context(), emptyDir)
	if err != nil || rows != nil {
		t.Fatalf("empty dir: rows=%v err=%v, want nil, nil", rows, err)
	}

	fileRoot := filepath.Join(t.TempDir(), "file-root")
	if err := os.WriteFile(fileRoot, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readIndex(t.Context(), fileRoot); err == nil {
		t.Fatal("expected error when store root is a file")
	}
}

func TestReadIndexSchemaProbe(t *testing.T) {
	t.Run("missing_table", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "store")
		idxCreateIndexDB(t, root, `CREATE TABLE other (id TEXT)`)
		_, err := readIndex(t.Context(), root)
		if !errors.Is(err, errUnsupportedStore) {
			t.Fatalf("err = %v, want errUnsupportedStore", err)
		}
		if !strings.Contains(err.Error(), "unsupported agy store; update agy or coSlash") {
			t.Fatalf("unexpected error text: %v", err)
		}
	})

	for _, dropped := range requiredIndexColumns {
		t.Run("missing_"+dropped, func(t *testing.T) {
			var cols []string
			for _, col := range requiredIndexColumns {
				if col != dropped {
					cols = append(cols, col+" TEXT")
				}
			}
			root := filepath.Join(t.TempDir(), "store")
			idxCreateIndexDB(t, root, `CREATE TABLE conversation_summaries (`+strings.Join(cols, ", ")+`)`)
			_, err := readIndex(t.Context(), root)
			if !errors.Is(err, errUnsupportedStore) {
				t.Fatalf("dropped %s: err = %v, want errUnsupportedStore", dropped, err)
			}
		})
	}

	t.Run("minimal_required_columns_only", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "store")
		idxCreateIndexDB(t, root,
			`CREATE TABLE conversation_summaries (
				conversation_id TEXT PRIMARY KEY,
				workspace_uris TEXT NOT NULL,
				status TEXT NOT NULL,
				parent_conversation_id TEXT NOT NULL,
				last_modified_time DATETIME NOT NULL,
				step_count INTEGER NOT NULL,
				killed NUMERIC NOT NULL,
				not_fully_idle NUMERIC NOT NULL
			)`,
			`INSERT INTO conversation_summaries VALUES (
				'conv-minimal',
				'["file:///home/dev/repo"]',
				'CASCADE_RUN_STATUS_IDLE',
				'',
				'2026-12-01 01:02:03.456+00:00',
				3,
				1,
				0
			)`,
		)
		rows, err := readIndex(t.Context(), root)
		if err != nil {
			t.Fatalf("minimal schema readIndex: %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("len(rows) = %d, want 1", len(rows))
		}
		got := rows[0]
		if got.ID != "conv-minimal" || got.Title != "" || got.Preview != "" || got.AgentName != "" ||
			got.BattleID != "" || got.WinnerID != "" || got.NestingDepth != 0 || !got.Killed || got.NotFullyIdle ||
			got.Placeholder || got.StepCount != 3 {
			t.Fatalf("unexpected minimal row: %+v", got)
		}
	})
}

func TestReadIndexCorruptAndLockedDB(t *testing.T) {
	t.Run("corrupt", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "store")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(indexDBPath(root), []byte("this is not a sqlite database"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := readIndex(t.Context(), root)
		if err == nil {
			t.Fatal("expected error on corrupt SQLite file")
		}
		if errors.Is(err, errUnsupportedStore) {
			t.Fatalf("corrupt DB misclassified as errUnsupportedStore: %v", err)
		}
	})

	t.Run("locked_busy_timeout", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "store")
		dbPath := idxCreateIndexDB(t, root,
			`PRAGMA journal_mode=DELETE`,
			`CREATE TABLE conversation_summaries (
				conversation_id TEXT PRIMARY KEY,
				workspace_uris TEXT,
				status TEXT,
				parent_conversation_id TEXT,
				last_modified_time TEXT,
				step_count INTEGER,
				killed INTEGER,
				not_fully_idle INTEGER
			)`,
		)

		locker, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		locker.SetMaxOpenConns(1)
		conn, err := locker.Conn(t.Context())
		if err != nil {
			locker.Close()
			t.Fatal(err)
		}
		if _, err := conn.ExecContext(t.Context(), `BEGIN EXCLUSIVE`); err != nil {
			conn.Close()
			locker.Close()
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
			_ = conn.Close()
			_ = locker.Close()
		})

		start := time.Now()
		_, readErr := readIndex(t.Context(), root)
		elapsed := time.Since(start)
		if readErr == nil {
			t.Fatal("expected busy error when database is exclusively locked")
		}
		if elapsed > 10*time.Second {
			t.Fatalf("readIndex took too long under lock: %v", elapsed)
		}
	})
}

func TestReadIndexReadOnlyInvariant(t *testing.T) {
	home := copyScenario(t, "v1520-subagent")
	root := storeDir(home)

	canaryDir := filepath.Join(root, "conversations")
	if err := os.MkdirAll(canaryDir, 0o755); err != nil {
		t.Fatal(err)
	}
	canaryDB := filepath.Join(canaryDir, "0c9c3c7b-9c36-442c-8fd5-c6c3d45cad2b.db")
	if err := os.WriteFile(canaryDB, []byte("protobuf-canary-never-opened"), 0o644); err != nil {
		t.Fatal(err)
	}

	before := idxSnapshotStore(t, root)

	rows, err := readIndex(t.Context(), root)
	if err != nil {
		t.Fatalf("readIndex: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("len(rows) = %d, want 2", len(rows))
	}

	idxAssertStoreUnchanged(t, root, before)

	err = filepath.WalkDir("testdata", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.HasSuffix(path, "-wal") || strings.HasSuffix(path, "-shm") {
			t.Errorf("sidecar dirtied committed testdata: %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk testdata: %v", err)
	}
}
