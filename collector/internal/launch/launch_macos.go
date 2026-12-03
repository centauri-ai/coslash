package launch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/centauri-ai/coslash/collector/internal/agentexec"
)

var runOSAScript = func(ctx context.Context, arguments ...string) error {
	return osascriptCommand(ctx, arguments...).Run()
}

const macITermBundleID = "com.googlecode.iterm2"

// A terminal application that osascript starts inherits this environment.
func osascriptCommand(ctx context.Context, arguments ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, "osascript", arguments...)
	command.Env = agentexec.WithoutSessionMarkers(os.Environ())
	return command
}

func macApplicationAvailable(ctx context.Context, name string) error {
	switch name {
	case "Terminal":
		return runOSAScript(ctx, "-e", `id of application "Terminal"`)
	case macITermBundleID:
		return runOSAScript(ctx, "-e", `id of application id "`+macITermBundleID+`"`)
	default:
		return fmt.Errorf("unknown application %q", name)
	}
}

func openMacTerminal(ctx context.Context, workingDirectory, command string) error {
	return runMacTerminalScript(ctx, workingDirectory, command,
		"-e", "on run argv",
		"-e", `tell application "Terminal" to do script (item 1 of argv)`,
		"-e", `tell application "Terminal" to activate`,
		"-e", "end run",
	)
}

func openMacITerm(ctx context.Context, workingDirectory, command string) error {
	return runMacTerminalScript(ctx, workingDirectory, command,
		"-e", "on run argv",
		"-e", `tell application id "`+macITermBundleID+`"`,
		"-e", `set newWindow to (create window with default profile)`,
		"-e", `tell current session of newWindow to write text (item 1 of argv)`,
		"-e", `activate`,
		"-e", `end tell`,
		"-e", "end run",
	)
}

func runMacTerminalScript(ctx context.Context, workingDirectory, command string, appleScript ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	source := "."
	csh := false
	switch filepath.Base(shell) {
	case "fish":
		source = "source"
	case "csh", "tcsh":
		shell, source = "/bin/sh", "/bin/sh"
		csh = true
	}
	path, err := writeHandoffFile("")
	if err != nil {
		return err
	}
	scriptWorkingDirectory := workingDirectory
	if csh {
		scriptWorkingDirectory = "."
	}
	script := "rm -f " + shellQuote(path) + "\n" + terminalScript(shell, scriptWorkingDirectory, command) + "\n"
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		return errors.Join(fmt.Errorf("launch: staging terminal script: %w", err), removeHandoffFile(path))
	}
	commandLine := source + " " + shellQuote(path)
	if csh {
		commandLine = "cd " + shellQuote(workingDirectory) + " && " + commandLine + "; rm -f " + shellQuote(path)
	}
	if err := runOSAScript(ctx, append(appleScript, "--", commandLine)...); err != nil {
		if ctx.Err() != nil {
			// The terminal may still run a command accepted before cancellation.
			return nil
		}
		return errors.Join(err, removeHandoffFile(path))
	}
	return nil
}

// terminalScript also clears the session markers in the terminal shell, which
// keeps its own environment when the terminal was already running. The script
// of any other shell is unchanged.
func terminalScript(shell, workingDirectory, command string) string {
	script := "cd " + shellQuote(workingDirectory) + " && " + command
	markers := strings.Join(agentexec.SessionMarkers(), " ")
	switch name := filepath.Base(shell); {
	case slices.Contains([]string{"sh", "bash", "zsh", "ksh", "dash"}, name):
		return "unset " + markers + "; " + script
	case name == "fish":
		return "set --erase " + markers + "; " + script
	default:
		return script
	}
}
