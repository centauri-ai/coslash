//go:build darwin

package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func configureExecutablePath() {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	paths := filepath.SplitList(os.Getenv("PATH"))
	for _, directory := range []string{
		filepath.Join(home, ".local", "bin"),
		filepath.Join(home, ".opencode", "bin"),
		filepath.Join(home, ".grok", "bin"),
		"/opt/homebrew/bin",
		"/usr/local/bin",
	} {
		if !slices.Contains(paths, directory) {
			paths = append(paths, directory)
		}
	}
	_ = os.Setenv("PATH", strings.Join(paths, string(os.PathListSeparator)))
}
