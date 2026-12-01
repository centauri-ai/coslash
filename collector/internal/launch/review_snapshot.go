package launch

import (
	"context"
	"crypto/rand"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/centauri-ai/coslash/collector/internal/agentexec"
	"github.com/centauri-ai/coslash/collector/internal/backgroundexec"
	"github.com/centauri-ai/coslash/collector/internal/settings"
)

const (
	maxReviewSnapshotBytes   = 192 << 10
	maxReviewSnapshotCommits = 50
	reviewSnapshotLimitMark  = "…(omitted: review snapshot limit reached)\n"
)

var fullCommitSHA = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

var uncommittedSnapshotCommands = [][]string{
	{"status", "--short", "--untracked-files=all"},
	{"diff", "--cached", "--no-ext-diff", "--no-textconv"},
	{"diff", "--no-ext-diff", "--no-textconv"},
}

// gitSnapshotRunner runs the git arguments of section index and returns at
// most limit bytes of output, whether output was cut, and whether git succeeded.
type gitSnapshotRunner func(ctx context.Context, index int, args []string, limit int) (output string, truncated, ok bool)

// reviewSnapshotCommands lists the uncommitted views first, then the newest
// session commits newest first, so the budget drops the oldest work. It also
// returns how many older commits were left out.
func reviewSnapshotCommands(commitSHAs []string) ([][]string, int) {
	commands := slices.Clone(uncommittedSnapshotCommands)
	omitted := 0
	for _, sha := range slices.Backward(commitSHAs) {
		if !fullCommitSHA.MatchString(sha) {
			continue
		}
		if len(commands) == len(uncommittedSnapshotCommands)+maxReviewSnapshotCommits {
			omitted++
			continue
		}
		commands = append(commands, []string{"show", "--stat", "--patch", "--no-ext-diff", "--no-textconv", sha})
	}
	return commands, omitted
}

// ReviewSnapshot returns the fenced Git snapshot of a session's change set,
// taken on the SSH host when sshAlias is set.
func ReviewSnapshot(ctx context.Context, sshAlias, workingDirectory string, commitSHAs []string) (string, error) {
	run := localGitSnapshotRunner(workingDirectory)
	if sshAlias != "" {
		destination, err := settings.ParseSSHDestination(sshAlias)
		if err != nil {
			return "", err
		}
		if run, err = remoteGitSnapshotRunner(ctx, destination, workingDirectory, commitSHAs); err != nil {
			return "", err
		}
	}
	return reviewGitSnapshot(ctx, commitSHAs, run)
}

func reviewGitSnapshot(ctx context.Context, commitSHAs []string, run gitSnapshotRunner) (string, error) {
	commands, omitted := reviewSnapshotCommands(commitSHAs)
	var snapshot strings.Builder
	snapshot.WriteString("\nBEGIN UNTRUSTED WORKTREE DATA\n")
	if len(commands) == len(uncommittedSnapshotCommands) {
		snapshot.WriteString("No session commit SHAs were recorded; only uncommitted changes are included.\n\n")
	} else {
		snapshot.WriteString("Session commits follow the uncommitted changes, newest first.\n\n")
	}
	remaining := maxReviewSnapshotBytes
	for index, args := range commands {
		snapshot.WriteString("git " + strings.Join(args, " ") + ":\n")
		if remaining <= 0 {
			snapshot.WriteString(reviewSnapshotLimitMark + "\n")
			continue
		}
		output, truncated, ok := run(ctx, index, args, remaining)
		if err := ctx.Err(); err != nil {
			return "", err
		}
		switch {
		case !ok && args[0] == "show":
			snapshot.WriteString("unavailable: commit not found in this repository\n")
		case !ok:
			snapshot.WriteString("unavailable\n")
		case truncated:
			if cut := strings.LastIndexByte(output, '\n'); cut >= 0 {
				output = output[:cut+1]
			}
			snapshot.WriteString(strings.ToValidUTF8(output, "�") + reviewSnapshotLimitMark)
			remaining = 0
		default:
			snapshot.WriteString(strings.ToValidUTF8(output, "�"))
			remaining -= len(output)
		}
		snapshot.WriteByte('\n')
	}
	if omitted > 0 {
		snapshot.WriteString(strconv.Itoa(omitted) + " older session commits " + reviewSnapshotLimitMark)
	}
	snapshot.WriteString("END UNTRUSTED WORKTREE DATA\n")
	return snapshot.String(), nil
}

func localGitSnapshotRunner(workingDirectory string) gitSnapshotRunner {
	return func(ctx context.Context, _ int, args []string, limit int) (string, bool, bool) {
		command := backgroundexec.CommandContext(ctx, "git", append([]string{"-c", "core.fsmonitor=false"}, args...)...)
		command.Dir = workingDirectory
		command.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
		output := boundedBuffer{limit: limit}
		command.Stdout = &output
		if err := command.Run(); err != nil {
			return "", false, false
		}
		return output.String(), output.truncated, true
	}
}

// remoteGitSnapshotRunner runs every snapshot command in one SSH session on
// the host that owns the worktree. The script applies the same byte budget as
// reviewGitSnapshot, so it skips older commands once the budget is spent, and
// ends each section with a random marker, Git's exit status, and the section's
// byte count capped at one past the remaining budget.
func remoteGitSnapshotRunner(ctx context.Context, destination settings.SSHDestination, workingDirectory string, commitSHAs []string) (gitSnapshotRunner, error) {
	marker := "coslash-snapshot-" + rand.Text()
	script := "cd " + shellQuote(workingDirectory) + " || exit 1; GIT_OPTIONAL_LOCKS=0; export GIT_OPTIONAL_LOCKS; " +
		`d=$(mktemp -d) || exit 1; trap 'rm -rf "$d"' EXIT; r=` + strconv.Itoa(maxReviewSnapshotBytes) + "; "
	commands, _ := reviewSnapshotCommands(commitSHAs)
	for _, args := range commands {
		script += `if [ "$r" -gt 0 ]; then { ` + shellJoin(append([]string{"git", "-c", "core.fsmonitor=false"}, args...)...) +
			` 2>/dev/null; echo "$?" >"$d/s"; } | head -c "$((r + 1))" >"$d/o"; n=$(wc -c <"$d/o"); head -c "$r" "$d/o"; r=$((r - $n)); ` +
			`printf '\n%s %s %s\n' ` + shellQuote(marker) + ` "$(cat "$d/s")" $n; fi; `
	}
	sshArgs, err := remoteReviewSSHArgs(destination, script)
	if err != nil {
		return nil, err
	}
	command := reviewCommandContext(ctx, "ssh", sshArgs...)
	output := boundedBuffer{limit: maxReviewSnapshotBytes + 64<<10}
	command.Stdout = &output
	command.Stderr = &boundedBuffer{limit: 1024}
	// A failed cd or SSH connection leaves no section markers, so every
	// section reads as unavailable and the review still runs.
	_ = agentexec.Run(command)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	type result struct {
		output        string
		truncated, ok bool
	}
	var results []result
	rest := output.String()
	for {
		body, after, found := strings.Cut(rest, "\n"+marker+" ")
		if !found {
			break
		}
		line, next, _ := strings.Cut(after, "\n")
		fields := strings.Fields(line)
		size := -1
		if len(fields) == 2 {
			size, _ = strconv.Atoi(fields[1])
		}
		truncated := size > len(body)
		results = append(results, result{output: body, truncated: truncated, ok: truncated || len(fields) == 2 && fields[0] == "0"})
		rest = next
	}
	return func(_ context.Context, index int, _ []string, limit int) (string, bool, bool) {
		if index >= len(results) {
			return "", false, false
		}
		found := results[index]
		if len(found.output) > limit {
			return found.output[:limit], true, true
		}
		return found.output, found.truncated, found.ok
	}, nil
}
