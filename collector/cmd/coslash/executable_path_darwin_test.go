//go:build darwin

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestExecutablePathFindsAgentsWithLaunchdEnvironment(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")
	for _, agent := range []struct{ name, directory string }{
		{"claude", ".local/bin"},
		{"opencode", ".opencode/bin"},
		{"grok", ".grok/bin"},
	} {
		path := filepath.Join(home, agent.directory, agent.name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	configureExecutablePath()
	for _, name := range []string{"claude", "opencode", "grok"} {
		path, err := exec.LookPath(name)
		if err != nil || !strings.HasPrefix(path, home+string(filepath.Separator)) {
			t.Errorf("%s resolved to %q, %v; want the installed agent under %s", name, path, err, home)
		}
	}
}

func TestExecutablePathPreservesInheritedAgentAndIsIdempotent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	preferred := filepath.Join(home, "custom-bin")
	for _, dir := range []string{preferred, filepath.Join(home, ".local", "bin")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "claude"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", preferred+":/usr/bin:/bin")
	configureExecutablePath()
	path, err := exec.LookPath("claude")
	if err != nil || path != filepath.Join(preferred, "claude") {
		t.Fatalf("inherited agent resolved to %q, %v", path, err)
	}
	before := os.Getenv("PATH")
	configureExecutablePath()
	if after := os.Getenv("PATH"); after != before {
		t.Fatalf("repeated startup changed PATH: %q -> %q", before, after)
	}
}
