package main

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestPollerWakesOnlyWhenIdle(t *testing.T) {
	control := newSyncLoopControl(nil)
	control.beginPass()
	if signalActiveChange(control, true) {
		t.Fatal("active poller interrupted an in-progress sync pass")
	}
	select {
	case <-control.wake:
		t.Fatal("busy-loop poller queued a wake")
	default:
	}
	control.setIdle(true)
	if !signalActiveChange(control, true) {
		t.Fatal("idle loop did not accept a changed-session wake")
	}
	select {
	case <-control.wake:
	default:
		t.Fatal("idle wake signal was not queued")
	}
}

func TestPollerSilentWhilePaused(t *testing.T) {
	control := newSyncLoopControl(func() bool { return true })
	if signalActiveChange(control, true) {
		t.Fatal("paused device was woken by the active poller")
	}
	select {
	case <-control.wake:
		t.Fatal("paused poller queued a wake")
	default:
	}
}

func TestActivePollSnapshotDetectsRecentChanges(t *testing.T) {
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	old := now.Add(-time.Minute).UnixMilli()
	previous := map[string]string{"session:codex\x00a.jsonl": "" + itoa(old) + ":12", "root:/codex": "1:0"}
	modified := map[string]string{"session:codex\x00a.jsonl": "" + itoa(now.UnixMilli()) + ":20", "root:/codex": "2:0"}
	if !activeSnapshotChanged(previous, modified, now) {
		t.Fatal("active session change was not detected")
	}
	agedOut := map[string]string{"root:/codex": "1:0"}
	if activeSnapshotChanged(previous, agedOut, now.Add(31*time.Minute)) {
		t.Fatal("session older than 30 minutes caused an active wake")
	}
}

func TestActivePollTracksOpenCodeDatabaseOverride(t *testing.T) {
	home := t.TempDir()
	database := filepath.Join(t.TempDir(), "custom.db")
	dataHome := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dataHome)
	t.Setenv("OPENCODE_DB", database)
	if err := os.WriteFile(database, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	if err := os.Chtimes(database, now, now); err != nil {
		t.Fatal(err)
	}
	previous, err := activeSnapshot(context.Background(), home, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := previous["root:"+database]; !ok {
		t.Fatalf("custom OpenCode database was not tracked: %v", previous)
	}

	if err := os.WriteFile(database, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	changedAt := now.Add(time.Minute)
	if err := os.Chtimes(database, changedAt, changedAt); err != nil {
		t.Fatal(err)
	}
	current, err := activeSnapshot(context.Background(), home, changedAt)
	if err != nil {
		t.Fatal(err)
	}
	if !activeSnapshotChanged(previous, current, changedAt) {
		t.Fatal("custom OpenCode database change did not trigger a sync wake")
	}
}

func TestActivePollTracksPiTranscriptChanges(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	transcript := writePiInventoryFixture(t, home)
	now := time.Now().UTC().Truncate(time.Millisecond)
	if err := os.Chtimes(transcript, now, now); err != nil {
		t.Fatal(err)
	}
	previous, err := activeSnapshot(context.Background(), home, now)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("updated\n"); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	changedAt := now.Add(time.Minute)
	if err := os.Chtimes(transcript, changedAt, changedAt); err != nil {
		t.Fatal(err)
	}
	current, err := activeSnapshot(context.Background(), home, changedAt)
	if err != nil {
		t.Fatal(err)
	}
	if !activeSnapshotChanged(previous, current, changedAt) {
		t.Fatal("Pi transcript change did not trigger an active wake")
	}
}

func itoa(value int64) string {
	return strconv.FormatInt(value, 10)
}

func TestActivePollTracksAgyWalAndBrainTranscriptsIgnoringPresence(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("GROK_HOME", "")
	t.Setenv("AGY_HOME", "")
	t.Setenv("COSLASH_HOME", filepath.Join(home, "coslash"))
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(home, "pi-agent"))
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	t.Setenv("COSLASH_PI_SESSION_ROOTS", "")

	agyRoot := filepath.Join(home, ".gemini", "antigravity-cli")
	dbPath := filepath.Join(agyRoot, "conversation_summaries.db")
	if err := os.MkdirAll(agyRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA journal_mode=WAL; CREATE TABLE conversation_summaries (conversation_id TEXT PRIMARY KEY); INSERT INTO conversation_summaries VALUES ('conv-1');"); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Truncate(time.Millisecond)
	transcript := filepath.Join(agyRoot, "brain", "conv-1", ".system_generated", "logs", "transcript_full.jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcript, []byte("{\"step_index\":0}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(transcript, now, now); err != nil {
		t.Fatal(err)
	}

	previous, err := activeSnapshot(context.Background(), home, now)
	if err != nil {
		t.Fatal(err)
	}
	// A second idle poll with no writes must not wake.
	idle, err := activeSnapshot(context.Background(), home, now.Add(5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if activeSnapshotChanged(previous, idle, now.Add(5*time.Second)) {
		t.Fatal("idle poll triggered false wake")
	}

	// Presence lock and conversation DB mutations must NOT wake the poller.
	presenceLock := filepath.Join(agyRoot, "presence", "conv-1.lock")
	convDB := filepath.Join(agyRoot, "conversations", "conv-1.db")
	for _, p := range []string{presenceLock, convDB} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("ignored"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	afterIgnored, err := activeSnapshot(context.Background(), home, now.Add(10*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if activeSnapshotChanged(idle, afterIgnored, now.Add(10*time.Second)) {
		t.Fatal("presence/ or conversations/ mutation triggered an unwanted wake")
	}

	// Appending to transcript_full.jsonl wakes the poller.
	f, err := os.OpenFile(transcript, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("{\"step_index\":1}\n"); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	tTranscript := now.Add(20 * time.Second)
	if err := os.Chtimes(transcript, tTranscript, tTranscript); err != nil {
		t.Fatal(err)
	}
	afterTranscript, err := activeSnapshot(context.Background(), home, tTranscript)
	if err != nil {
		t.Fatal(err)
	}
	if !activeSnapshotChanged(afterIgnored, afterTranscript, tTranscript) {
		t.Fatal("agy transcript append did not wake poller")
	}

	// Updating conversation_summaries.db-wal wakes the poller.
	walPath := dbPath + "-wal"
	if err := os.WriteFile(walPath, []byte("wal-frame-update"), 0o600); err != nil {
		t.Fatal(err)
	}
	tWal := now.Add(30 * time.Second)
	if err := os.Chtimes(walPath, tWal, tWal); err != nil {
		t.Fatal(err)
	}
	afterWal, err := activeSnapshot(context.Background(), home, tWal)
	if err != nil {
		t.Fatal(err)
	}
	if !activeSnapshotChanged(afterTranscript, afterWal, tWal) {
		t.Fatal("agy -wal update did not wake poller")
	}
}
