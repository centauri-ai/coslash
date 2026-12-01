//go:build linux

package agy

import (
	"bufio"
	"errors"
	"io"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const defaultProcLocksPath = "/proc/locks"

func platformIsLive(root, id string, lastActivity, now time.Time) bool {
	return isLiveLinux(root, id, defaultProcLocksPath, lastActivity, now)
}

func isLiveLinux(root, id, locksPath string, lastActivity, now time.Time) bool {
	info, err := os.Stat(presenceLockPath(root, id))
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		return isLiveByActivity(lastActivity, now)
	}
	if info.IsDir() {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return isLiveByActivity(lastActivity, now)
	}

	f, err := os.Open(locksPath)
	if err != nil {
		return isLiveByActivity(lastActivity, now)
	}
	defer f.Close()

	held, valid := hasHeldFlock(
		f,
		linuxMajor(uint64(st.Dev)),
		linuxMinor(uint64(st.Dev)),
		uint64(st.Ino),
	)
	if !valid {
		return isLiveByActivity(lastActivity, now)
	}
	return held
}

// hasHeldFlock scans /proc/locks for an active FLOCK matching (wantMajor,
// wantMinor, wantIno). Lines look like:
//
//	1: FLOCK  ADVISORY  WRITE 12345 08:01:4194321 0 EOF
//
// Waiter lines contain "->" as the second token and do not represent a held
// lock. Major and minor device numbers in /proc/locks are hexadecimal; the
// inode is decimal.
func hasHeldFlock(r io.Reader, wantMajor, wantMinor uint32, wantIno uint64) (held bool, valid bool) {
	scanner := bufio.NewScanner(r)
	nonEmpty := 0
	recognized := 0
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		nonEmpty++
		fields := strings.Fields(line)
		if len(fields) < 6 || !strings.HasSuffix(fields[0], ":") {
			continue
		}
		if fields[1] == "->" {
			if len(fields) >= 7 {
				recognized++
			}
			continue
		}
		if len(fields) < 8 || !strings.Contains(fields[5], ":") {
			continue
		}
		recognized++
		if fields[1] != "FLOCK" {
			continue
		}
		parts := strings.Split(fields[5], ":")
		if len(parts) != 3 {
			continue
		}
		maj, err1 := strconv.ParseUint(parts[0], 16, 32)
		minr, err2 := strconv.ParseUint(parts[1], 16, 32)
		ino, err3 := strconv.ParseUint(parts[2], 10, 64)
		if err1 != nil || err2 != nil || err3 != nil {
			continue
		}
		if uint32(maj) == wantMajor && uint32(minr) == wantMinor && ino == wantIno {
			return true, true
		}
	}
	if scanner.Err() != nil {
		return false, false
	}
	if nonEmpty > 0 && recognized == 0 {
		return false, false
	}
	return false, true
}

func linuxMajor(dev uint64) uint32 {
	return uint32(((dev >> 8) & 0xfff) | ((dev >> 32) & ^uint64(0xfff)))
}

func linuxMinor(dev uint64) uint32 {
	return uint32((dev & 0xff) | ((dev >> 12) & ^uint64(0xff)))
}
