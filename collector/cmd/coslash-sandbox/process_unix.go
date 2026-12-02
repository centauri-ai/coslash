//go:build !windows

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// startStreamer starts `coslash-sandbox stream` in its own session so it
// outlives the agent's shell command. The credential stays in the state file.
func startStreamer(stateDir string) (int, error) {
	self, err := os.Executable()
	if err != nil {
		return 0, err
	}
	logFile, err := os.OpenFile(filepath.Join(stateDir, "stream.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, err
	}
	defer logFile.Close()
	cmd := exec.Command(self, "stream", "--state", stateDir)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	// Reap the child if this process outlives it (tests do); the CLI exits
	// right away and the child is reparented.
	go func() { _ = cmd.Wait() }()
	return pid, nil
}

// holdStreamLock takes the lock a streamer holds for its whole life. The
// kernel drops it when the streamer exits, even if nothing reaps the process,
// which a sandbox's PID 1 often does not.
func holdStreamLock(stateDir string) (func(), bool, error) {
	file, err := os.OpenFile(filepath.Join(stateDir, "stream.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return func() { _ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN); file.Close() }, true, nil
}

// streaming reports whether a streamer holds the run's stream lock.
func streaming(stateDir string) bool {
	release, acquired, err := holdStreamLock(stateDir)
	if err != nil {
		return false
	}
	if acquired {
		release()
	}
	return !acquired
}

// stopStreamer asks a running streamer to stop and waits until it has.
func stopStreamer(ctx context.Context, stateDir string, pid int) error {
	if !streaming(stateDir) {
		return nil
	}
	if pid > 0 {
		if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
	}
	for streaming(stateDir) {
		select {
		case <-ctx.Done():
			return errors.New("the background streamer did not stop")
		case <-time.After(100 * time.Millisecond):
		}
	}
	return nil
}

// lockRun serializes passes between the streamer and flush.
func lockRun(ctx context.Context, stateDir string) (func(), error) {
	file, err := os.OpenFile(filepath.Join(stateDir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN); file.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			file.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			file.Close()
			return nil, errors.New("another coslash-sandbox pass is still running")
		case <-time.After(200 * time.Millisecond):
		}
	}
}
