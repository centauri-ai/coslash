//go:build windows

package main

import (
	"context"
	"errors"
)

// Sandboxes run Linux. On Windows, start claims the run with --stream=false
// and flush uploads in the foreground.
func startStreamer(string) (int, error) {
	return 0, errors.New("background streaming needs Linux or macOS; use start --stream=false and run flush")
}

func holdStreamLock(string) (func(), bool, error) { return func() {}, true, nil }

func streaming(string) bool { return false }

func stopStreamer(context.Context, string, int) error { return nil }

func lockRun(context.Context, string) (func(), error) { return func() {}, nil }
