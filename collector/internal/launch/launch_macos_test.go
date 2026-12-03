package launch

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestITermUsesBundleIDForDiscoveryAndLaunch(t *testing.T) {
	t.Setenv("COSLASH_HOME", t.TempDir())
	original := runOSAScript
	t.Cleanup(func() { runOSAScript = original })
	var calls [][]string
	runOSAScript = func(_ context.Context, arguments ...string) error {
		calls = append(calls, arguments)
		return nil
	}

	if err := macApplicationAvailable(context.Background(), macITermBundleID); err != nil {
		t.Fatal(err)
	}
	if err := openMacITerm(context.Background(), "/tmp", "true"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 {
		t.Fatalf("osascript calls = %d, want 2", len(calls))
	}
	if !slices.Equal(calls[0], []string{"-e", `id of application id "com.googlecode.iterm2"`}) {
		t.Fatalf("availability lookup = %q", calls[0])
	}
	if !slices.Contains(calls[1], `tell application id "com.googlecode.iterm2"`) {
		t.Fatalf("launch script = %q", calls[1])
	}
}

func testMacTerminalOpeners(t *testing.T, check func(*testing.T, func(context.Context, string, string) error)) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("uses the macOS terminal openers")
	}
	for _, terminal := range []struct {
		name string
		open func(context.Context, string, string) error
	}{{"Terminal", openMacTerminal}, {"iTerm2", openMacITerm}} {
		t.Run(terminal.name, func(t *testing.T) { check(t, terminal.open) })
	}
}

func TestMacTerminalsStageLongCommands(t *testing.T) {
	testMacTerminalOpeners(t, func(t *testing.T, open func(context.Context, string, string) error) {
		home := t.TempDir()
		t.Setenv("COSLASH_HOME", home)
		t.Setenv("SHELL", "/bin/bash")
		t.Setenv("CLAUDE_CODE_CHILD_SESSION", "inherited")
		workingDirectory := t.TempDir()
		cwdPath := filepath.Join(home, "after-cwd")
		markerPath := filepath.Join(home, "after-marker")
		command := "printf '%s' '" + strings.Repeat("x", 1200) + "' > result"
		original := runOSAScript
		t.Cleanup(func() { runOSAScript = original })
		runOSAScript = func(_ context.Context, args ...string) error {
			line := args[len(args)-1]
			if len(line) >= 1024 || strings.Contains(line, strings.Repeat("x", 100)) {
				t.Fatalf("Terminal input is too long: %d bytes", len(line))
			}
			checkState := "; pwd > " + shellQuote(cwdPath) + "; printf '%s' \"${CLAUDE_CODE_CHILD_SESSION-unset}\" > " + shellQuote(markerPath)
			output, err := exec.Command("/bin/bash", "-c", line+checkState).CombinedOutput()
			if err != nil {
				t.Fatalf("staged command failed: %v: %s", err, output)
			}
			return nil
		}
		if err := open(context.Background(), workingDirectory, command); err != nil {
			t.Fatal(err)
		}
		contents, err := os.ReadFile(filepath.Join(workingDirectory, "result"))
		if err != nil || string(contents) != strings.Repeat("x", 1200) {
			t.Fatalf("terminal command result = %q, error = %v", contents, err)
		}
		cwd, err := os.ReadFile(cwdPath)
		if err != nil || strings.TrimSpace(string(cwd)) != workingDirectory {
			t.Fatalf("Terminal shell cwd = %q, error = %v", cwd, err)
		}
		marker, err := os.ReadFile(markerPath)
		if err != nil || string(marker) != "unset" {
			t.Fatalf("Terminal shell marker = %q, error = %v", marker, err)
		}
		files, err := os.ReadDir(filepath.Join(home, "sys-prompts"))
		if err != nil || len(files) != 0 {
			t.Fatalf("staged commands after exit = %v, error = %v", files, err)
		}
	})
}

func TestMacTerminalsRemoveLauncherBeforeExec(t *testing.T) {
	testMacTerminalOpeners(t, func(t *testing.T, open func(context.Context, string, string) error) {
		t.Setenv("COSLASH_HOME", t.TempDir())
		t.Setenv("SHELL", "/bin/bash")
		workingDirectory := t.TempDir()
		original := runOSAScript
		t.Cleanup(func() { runOSAScript = original })
		runOSAScript = func(_ context.Context, args ...string) error {
			files, err := os.ReadDir(handoffDir())
			if err != nil || len(files) != 1 {
				t.Fatalf("staged launcher = %v, error = %v", files, err)
			}
			process := exec.Command("/bin/bash", "-c", args[len(args)-1])
			process.Env = append(os.Environ(), "LAUNCHER_FILE="+filepath.Join(handoffDir(), files[0].Name()))
			if output, err := process.CombinedOutput(); err != nil {
				t.Fatalf("launcher survived until exec: %v: %s", err, output)
			}
			return nil
		}
		command := shellJoin("exec", "/bin/sh", "-c", `test ! -e "$LAUNCHER_FILE" && printf done > result`)
		if err := open(context.Background(), workingDirectory, command); err != nil {
			t.Fatal(err)
		}
		if contents, err := os.ReadFile(filepath.Join(workingDirectory, "result")); err != nil || string(contents) != "done" {
			t.Fatalf("agent result = %q, error = %v", contents, err)
		}
	})
}

func TestMacTerminalsRetainDispatchedCommandAfterCancellation(t *testing.T) {
	testMacTerminalOpeners(t, func(t *testing.T, open func(context.Context, string, string) error) {
		t.Setenv("COSLASH_HOME", t.TempDir())
		t.Setenv("SHELL", "/bin/bash")
		workingDirectory := t.TempDir()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		original := runOSAScript
		t.Cleanup(func() { runOSAScript = original })
		var line string
		runOSAScript = func(_ context.Context, args ...string) error {
			line = args[len(args)-1]
			cancel()
			return ctx.Err()
		}
		if err := open(ctx, workingDirectory, "printf done > result"); err != nil {
			t.Fatalf("ambiguous dispatch error = %v", err)
		}
		if output, err := exec.Command("/bin/bash", "-c", line).CombinedOutput(); err != nil {
			t.Fatalf("queued Terminal command failed: %v: %s", err, output)
		}
		contents, err := os.ReadFile(filepath.Join(workingDirectory, "result"))
		if err != nil || string(contents) != "done" {
			t.Fatalf("queued Terminal result = %q, error = %v", contents, err)
		}
	})
}

func TestMacTerminalsUseFishSource(t *testing.T) {
	testMacTerminalOpeners(t, func(t *testing.T, open func(context.Context, string, string) error) {
		t.Setenv("COSLASH_HOME", t.TempDir())
		t.Setenv("SHELL", "/opt/homebrew/bin/fish")
		original := runOSAScript
		t.Cleanup(func() { runOSAScript = original })
		runOSAScript = func(_ context.Context, args ...string) error {
			if line := args[len(args)-1]; !strings.HasPrefix(line, "source ") {
				t.Fatalf("fish Terminal command = %q", line)
			}
			return nil
		}
		if err := open(context.Background(), "/repo", "codex"); err != nil {
			t.Fatal(err)
		}
	})
}

func TestMacCShellLaunchChangesInteractiveDirectory(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("uses the macOS terminal opener")
	}
	home := t.TempDir()
	parentDirectory := t.TempDir()
	originalDirectory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(originalDirectory) })
	if err := os.Chdir(parentDirectory); err != nil {
		t.Fatal(err)
	}
	parentDirectory, err = os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	workingDirectory := "requested ' directory"
	if err := os.Mkdir(workingDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	absoluteWorkingDirectory := filepath.Join(parentDirectory, workingDirectory)
	cwdPath := filepath.Join(home, "cwd")
	t.Setenv("COSLASH_HOME", home)
	t.Setenv("SHELL", "/bin/csh")
	original := runOSAScript
	t.Cleanup(func() { runOSAScript = original })
	runOSAScript = func(_ context.Context, args ...string) error {
		line := args[len(args)-1]
		prefix := "cd " + shellQuote(workingDirectory) + " && /bin/sh "
		if !strings.HasPrefix(line, prefix) {
			t.Fatalf("csh Terminal command = %q, want prefix %q", line, prefix)
		}
		output, err := exec.Command("/bin/sh", "-c", line+"; pwd > "+shellQuote(cwdPath)).CombinedOutput()
		if err != nil {
			t.Fatalf("csh launcher command failed: %v: %s", err, output)
		}
		return nil
	}
	if err := openMacTerminal(context.Background(), workingDirectory, "pwd > result"); err != nil {
		t.Fatal(err)
	}
	cwd, err := os.ReadFile(cwdPath)
	if err != nil || strings.TrimSpace(string(cwd)) != absoluteWorkingDirectory {
		t.Fatalf("interactive shell cwd = %q, error = %v", cwd, err)
	}
	result, err := os.ReadFile(filepath.Join(absoluteWorkingDirectory, "result"))
	if err != nil || strings.TrimSpace(string(result)) != absoluteWorkingDirectory {
		t.Fatalf("agent working directory = %q, error = %v", result, err)
	}
}

func TestMacTerminalsRemoveStagedCommandOnLaunchFailure(t *testing.T) {
	testMacTerminalOpeners(t, func(t *testing.T, open func(context.Context, string, string) error) {
		home := t.TempDir()
		t.Setenv("COSLASH_HOME", home)
		original := runOSAScript
		t.Cleanup(func() { runOSAScript = original })
		runOSAScript = func(context.Context, ...string) error { return errors.New("Terminal unavailable") }
		if err := open(context.Background(), "/repo", "codex"); err == nil {
			t.Fatal("Terminal failure was ignored")
		}
		files, err := os.ReadDir(filepath.Join(home, "sys-prompts"))
		if err != nil || len(files) != 0 {
			t.Fatalf("staged commands after failure = %v, error = %v", files, err)
		}
	})
}

func TestTerminalScriptClearsSessionMarkersInKnownShells(t *testing.T) {
	command := "'claude' '--resume' 'id'"
	original := "cd '/repo' && " + command
	for shell, clear := range map[string]string{
		"/bin/zsh": "unset ", "/bin/bash": "unset ", "/bin/sh": "unset ", "/opt/homebrew/bin/bash": "unset ",
		"/opt/homebrew/bin/fish": "set --erase ",
	} {
		script := terminalScript(shell, "/repo", command)
		prefix, rest, found := strings.Cut(script, "; ")
		if !found || rest != original || !strings.HasPrefix(prefix, clear) {
			t.Fatalf("%s script = %q, want %q prefix then %q", shell, script, clear, original)
		}
		names := strings.Fields(strings.TrimPrefix(prefix, clear))
		if !slices.Contains(names, "CLAUDE_CODE_CHILD_SESSION") || !slices.Contains(names, "CODEX_SESSION_ID") || slices.Contains(names, "CODEX_HOME") {
			t.Fatalf("%s cleared names = %q", shell, names)
		}
	}
	for _, shell := range []string{"/usr/local/bin/nu", ""} {
		if script := terminalScript(shell, "/repo", command); script != original {
			t.Fatalf("%q script = %q, want %q", shell, script, original)
		}
	}
}

func TestOSAScriptOmitsSessionMarkers(t *testing.T) {
	t.Setenv("CLAUDE_CODE_CHILD_SESSION", "1")
	t.Setenv("CODEX_HOME", "/codex-home")
	env := osascriptCommand(context.Background(), "-e", "return").Env
	if slices.Contains(env, "CLAUDE_CODE_CHILD_SESSION=1") || !slices.Contains(env, "CODEX_HOME=/codex-home") {
		t.Fatalf("osascript environment = %q", env)
	}
}
