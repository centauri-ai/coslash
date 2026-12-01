//go:build linux

package agy

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func idxEncodeLinuxDev(maj, minr uint32) uint64 {
	return (uint64(minr) & 0xff) | (uint64(maj) << 8) | ((uint64(minr) & ^uint64(0xff)) << 12) | ((uint64(maj) & ^uint64(0xfff)) << 32)
}

func TestLiveFlockLinux(t *testing.T) {
	root := t.TempDir()
	id := "c6dbb731-3fb5-4aa4-8c46-9a5712ee1d9b"
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-5 * time.Second)

	// No presence lock file -> not live even with recent activity.
	if isLive(root, id, recent, now) {
		t.Fatal("isLive = true before lock file exists, want false")
	}

	lockPath := presenceLockPath(root, id)
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	// Persistent unlocked file -> not live even with recent activity.
	if isLive(root, id, recent, now) {
		t.Fatal("isLive = true with unlocked presence file, want false")
	}

	// Hold flock -> live (even with zero lastActivity, as on a placeholder row).
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("Flock LOCK_EX: %v", err)
	}
	if !isLive(root, id, time.Time{}, now) {
		t.Fatal("isLive = false while flock is held, want true")
	}
	if isLive(root, "other-conversation", recent, now) {
		t.Fatal("isLive = true for unrelated conversation while flock held on id")
	}

	// Release flock -> immediately not live while file remains on disk.
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatalf("Flock LOCK_UN: %v", err)
	}
	if isLive(root, id, recent, now) {
		t.Fatal("isLive = true after releasing flock, want false")
	}
}

func TestLiveProcLocksParsingAndFallback(t *testing.T) {
	t.Run("hex_major_minor_and_nvme_extended", func(t *testing.T) {
		sample := strings.Join([]string{
			"1: POSIX  ADVISORY  WRITE 100 08:01:4194321 0 EOF",
			"2: -> FLOCK  ADVISORY  WRITE 200 08:01:99999 0 EOF",
			"3: FLOCK  ADVISORY  WRITE 12345 103:104:4194321 0 EOF",
		}, "\n")

		// POSIX on 08:01:4194321 does not count as FLOCK.
		if held, valid := hasHeldFlock(strings.NewReader(sample), 0x08, 0x01, 4194321); !valid || held {
			t.Fatalf("POSIX line: held=%v valid=%v, want false, true", held, valid)
		}
		// Waiter (->) on 08:01:99999 does not count as held.
		if held, valid := hasHeldFlock(strings.NewReader(sample), 0x08, 0x01, 99999); !valid || held {
			t.Fatalf("waiter line: held=%v valid=%v, want false, true", held, valid)
		}
		// NVMe major 0x103 (259), extended minor 0x104 (260), decimal inode 4194321 matches.
		if held, valid := hasHeldFlock(strings.NewReader(sample), 0x103, 0x104, 4194321); !valid || !held {
			t.Fatalf("FLOCK match: held=%v valid=%v, want true, true", held, valid)
		}
		// Empty /proc/locks is valid (zero locks held on system).
		if held, valid := hasHeldFlock(strings.NewReader(""), 0x08, 0x01, 1); !valid || held {
			t.Fatalf("empty /proc/locks: held=%v valid=%v, want false, true", held, valid)
		}
		// Unparseable format triggers invalid=false for fallback.
		if held, valid := hasHeldFlock(strings.NewReader("unexpected kernel format line\n"), 0x08, 0x01, 1); valid || held {
			t.Fatalf("unparseable /proc/locks: held=%v valid=%v, want false, false", held, valid)
		}
	})

	t.Run("dev_split_roundtrip", func(t *testing.T) {
		for _, pair := range [][2]uint32{{0, 0x1d}, {8, 1}, {0xfd, 0}, {259, 260}, {0xfff, 0xfffff}} {
			dev := idxEncodeLinuxDev(pair[0], pair[1])
			if gotMaj, gotMin := linuxMajor(dev), linuxMinor(dev); gotMaj != pair[0] || gotMin != pair[1] {
				t.Errorf("dev(%#x,%#x) -> (%#x,%#x)", pair[0], pair[1], gotMaj, gotMin)
			}
		}
	})

	t.Run("fallback_to_activity_when_proc_locks_unavailable_or_corrupt", func(t *testing.T) {
		root := t.TempDir()
		id := "fallback-session"
		lockPath := presenceLockPath(root, id)
		if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(lockPath, nil, 0o644); err != nil {
			t.Fatal(err)
		}

		now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
		missingLocks := filepath.Join(t.TempDir(), "no-proc-locks")
		if !isLiveLinux(root, id, missingLocks, now.Add(-30*time.Second), now) {
			t.Error("expected activity fallback true when /proc/locks is missing")
		}
		if isLiveLinux(root, id, missingLocks, now.Add(-5*time.Minute), now) {
			t.Error("expected activity fallback false when stale and /proc/locks is missing")
		}

		badLocks := filepath.Join(t.TempDir(), "bad-locks")
		if err := os.WriteFile(badLocks, []byte("unrecognized lock table\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if !isLiveLinux(root, id, badLocks, now.Add(-30*time.Second), now) {
			t.Error("expected activity fallback true when /proc/locks format is unrecognized")
		}
	})
}
