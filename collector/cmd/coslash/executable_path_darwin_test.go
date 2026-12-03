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

func TestExecutablePathNeedsScriptRuntimeDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")
	agentDirectory := filepath.Join(home, ".local", "bin")
	runtimeDirectory := filepath.Join(home, "custom-runtime")
	for _, directory := range []string{agentDirectory, runtimeDirectory} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for path, script := range map[string]string{
		filepath.Join(agentDirectory, "npm-agent"):              "#!/usr/bin/env coslash-test-runtime\n",
		filepath.Join(runtimeDirectory, "coslash-test-runtime"): "#!/bin/sh\nprintf runtime-ok\n",
	} {
		if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	configureExecutablePath()
	agent, err := exec.LookPath("npm-agent")
	if err != nil {
		t.Fatal(err)
	}
	if err := exec.Command(agent).Run(); err == nil {
		t.Fatal("script started without its runtime on PATH")
	}
	t.Setenv("PATH", runtimeDirectory+string(os.PathListSeparator)+os.Getenv("PATH"))
	configureExecutablePath()
	if output, err := exec.Command(agent).CombinedOutput(); err != nil || string(output) != "runtime-ok" {
		t.Fatalf("explicit runtime PATH: output = %q, error = %v", output, err)
	}
}
