package launch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/centauri-ai/coslash/collector/internal/grokcli"
	"github.com/centauri-ai/coslash/collector/internal/review"
	"github.com/centauri-ai/coslash/collector/internal/settings"
	"github.com/centauri-ai/coslash/collector/internal/vendors"
)

func TestReviewRejectsUnavailableWorkingDirectory(t *testing.T) {
	_, err := Review(context.Background(), review.Launch{
		Reviewer:         "invalid",
		WorkingDirectory: filepath.Join(t.TempDir(), "missing"),
	})
	if !errors.Is(err, ErrWorkingDirectoryUnavailable) {
		t.Fatalf("Review() error = %v", err)
	}
}

func TestCleanupReviewScratchRemovesOnlyStaleCursorData(t *testing.T) {
	t.Setenv("COSLASH_HOME", t.TempDir())
	cutoff := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)
	for name, modified := range map[string]time.Time{
		"cursor-stale": cutoff.Add(-time.Hour),
		"cursor-fresh": cutoff.Add(time.Hour),
		"unrelated":    cutoff.Add(-time.Hour),
	} {
		path := filepath.Join(reviewScratchDir(), name)
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
	}
	if err := cleanupReviewScratch(cutoff); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"cursor-stale": false, "cursor-fresh": true, "unrelated": true} {
		_, err := os.Stat(filepath.Join(reviewScratchDir(), name))
		if (err == nil) != want {
			t.Fatalf("review scratch %q: exists=%t, want %t (err=%v)", name, err == nil, want, err)
		}
	}
}

func TestReviewCLICommands(t *testing.T) {
	stubOpenCodeMajor(t, 1)
	name := "Review — Bob's change (12345678)"
	prompt := "Review Bob's change\nDo not edit."
	sandbox := "enabled"
	if runtime.GOOS == "windows" {
		sandbox = "disabled"
	}
	cursorBin := cursorReviewerExecutable()
	cursorArgs := []string{"--print", "--mode=ask", "--sandbox", sandbox, "--trust", "--add-dir", "/repo", "--output-format", "text"}
	if strings.EqualFold(filepath.Ext(cursorBin), ".ps1") {
		cursorArgs = append([]string{"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", cursorBin}, cursorArgs...)
		cursorBin = "powershell.exe"
	}
	tests := map[string]reviewCommandSpec{
		"claude": {
			bin:   "claude",
			args:  []string{"-p", "--name", name, "--permission-mode", "plan", "--safe-mode", "--restricted", "--strict-mcp-config", "--tools", "Read,Glob,Grep"},
			stdin: prompt,
		},
		"codex": {
			bin: "codex",
			args: []string{
				"exec", "--ignore-user-config", "--ignore-rules",
				"--disable", "hooks", "--disable", "plugins", "--disable", "apps",
				"--sandbox", "read-only", "--skip-git-repo-check", "-",
			},
			stdin: prompt,
		},
		"opencode": {
			bin:   "opencode",
			args:  []string{"run", "--pure", "--title", name},
			env:   []string{`OPENCODE_PERMISSION={"edit":"deny","bash":"deny"}`},
			stdin: prompt + "\nUse the supplied worktree snapshot for the review. Read the contents of untracked files named in git status with the file reader. Do not run shell commands.\n",
		},
		"cursor": {
			bin:   cursorBin,
			args:  cursorArgs,
			stdin: prompt + "\nUse the supplied worktree snapshot for the review. Read the contents of untracked files named in git status with the file reader. Do not run shell commands.\n",
		},
	}
	for reviewer, want := range tests {
		got, err := reviewCLICommand(t.Context(), reviewer, "/repo", name, prompt)
		if err != nil {
			t.Fatalf("reviewCLICommand(t.Context(), %q): %v", reviewer, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("reviewCLICommand(t.Context(), %q) = %#v, want %#v", reviewer, got, want)
		}
	}
}

func snapshotTestRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	snapshotGit(t, repo, "init", "-q")
	snapshotGit(t, repo, "config", "user.email", "test@example.com")
	snapshotGit(t, repo, "config", "user.name", "Test")
	snapshotCommit(t, repo, "base.txt", "base content\n")
	return repo
}

func snapshotGit(t *testing.T, repo string, args ...string) string {
	t.Helper()
	output, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func snapshotCommit(t *testing.T, repo, name, content string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshotGit(t, repo, "add", name)
	snapshotGit(t, repo, "commit", "-q", "-m", "add "+name)
	return snapshotGit(t, repo, "rev-parse", "HEAD")
}

func TestReviewGitSnapshotListsFilesInUntrackedDirectories(t *testing.T) {
	repo := t.TempDir()
	if output, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, output)
	}
	path := filepath.Join(repo, "new-package", "main.go")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("package newpackage\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := reviewGitSnapshot(context.Background(), nil, localGitSnapshotRunner(repo))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snapshot, "?? new-package/main.go") || strings.Contains(snapshot, "?? new-package/\n") {
		t.Fatalf("untracked file is not named in snapshot: %s", snapshot)
	}
}

func TestReviewGitSnapshotIncludesCommittedOnlyChanges(t *testing.T) {
	repo := snapshotTestRepo(t)
	first := snapshotCommit(t, repo, "first.txt", "first session change\n")
	second := snapshotCommit(t, repo, "second.txt", "second session change\n")
	snapshot, err := reviewGitSnapshot(context.Background(), []string{first, second}, localGitSnapshotRunner(repo))
	if err != nil {
		t.Fatal(err)
	}
	newest, oldest := strings.Index(snapshot, "+second session change"), strings.Index(snapshot, "+first session change")
	if newest < 0 || oldest < 0 || newest > oldest {
		t.Fatalf("session commits missing or not newest first: %s", snapshot)
	}
	if strings.Contains(snapshot, "+base content") || strings.Contains(snapshot, "No session commit SHAs") {
		t.Fatalf("snapshot includes work outside the session: %s", snapshot)
	}
	if !strings.HasPrefix(snapshot, "\nBEGIN UNTRUSTED WORKTREE DATA\n") || !strings.HasSuffix(snapshot, "END UNTRUSTED WORKTREE DATA\n") {
		t.Fatalf("snapshot is not fenced: %s", snapshot)
	}
}

func TestReviewGitSnapshotIncludesCommittedAndUncommittedChanges(t *testing.T) {
	repo := snapshotTestRepo(t)
	committed := snapshotCommit(t, repo, "committed.txt", "committed change\n")
	if err := os.WriteFile(filepath.Join(repo, "staged.txt"), []byte("staged change\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshotGit(t, repo, "add", "staged.txt")
	if err := os.WriteFile(filepath.Join(repo, "base.txt"), []byte("unstaged change\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := reviewGitSnapshot(context.Background(), []string{committed}, localGitSnapshotRunner(repo))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"A  staged.txt", " M base.txt", "+staged change", "+unstaged change", "+committed change"} {
		if !strings.Contains(snapshot, want) {
			t.Errorf("snapshot missing %q: %s", want, snapshot)
		}
	}
}

func TestReviewGitSnapshotReportsMissingAndUnreachableSHAs(t *testing.T) {
	repo := snapshotTestRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "base.txt"), []byte("uncommitted\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := reviewGitSnapshot(context.Background(), nil, localGitSnapshotRunner(repo))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snapshot, "No session commit SHAs were recorded") || !strings.Contains(snapshot, "+uncommitted") {
		t.Fatalf("snapshot without SHAs: %s", snapshot)
	}
	unreachable := strings.Repeat("ab", 20)
	snapshot, err = reviewGitSnapshot(context.Background(), []string{"abc123", "--output=/tmp/x", unreachable}, localGitSnapshotRunner(repo))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snapshot, "git show --stat --patch --no-ext-diff --no-textconv "+unreachable+":\nunavailable: commit not found") ||
		strings.Contains(snapshot, "abc123\n") || strings.Contains(snapshot, "--output") || !strings.Contains(snapshot, "+uncommitted") {
		t.Fatalf("snapshot with unreachable SHA: %s", snapshot)
	}
}

func TestReviewGitSnapshotOmitsOldestWorkWhenOversized(t *testing.T) {
	repo := snapshotTestRepo(t)
	oldest := snapshotCommit(t, repo, "oldest.txt", "oldest change\n")
	large := snapshotCommit(t, repo, "large.txt", strings.Repeat("large line\n", maxReviewSnapshotBytes/10))
	newest := snapshotCommit(t, repo, "newest.txt", "newest change\n")
	snapshot, err := reviewGitSnapshot(context.Background(), []string{oldest, large, newest}, localGitSnapshotRunner(repo))
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot) > maxReviewSnapshotBytes+4<<10 {
		t.Fatalf("snapshot length = %d", len(snapshot))
	}
	if !strings.Contains(snapshot, "+newest change") || strings.Contains(snapshot, "+oldest change") {
		t.Fatalf("snapshot did not keep the newest work: %.2000s", snapshot)
	}
	_, largeSection, _ := strings.Cut(snapshot, large+":\n")
	_, oldestSection, _ := strings.Cut(snapshot, oldest+":\n")
	if !strings.Contains(largeSection, "+large line\n"+reviewSnapshotLimitMark) || !strings.HasPrefix(oldestSection, reviewSnapshotLimitMark) {
		t.Fatalf("oversized sections lack omission markers")
	}
}

func TestReviewGitSnapshotListsOnlyNewestCommits(t *testing.T) {
	var shas []string
	for index := range maxReviewSnapshotCommits + 2 {
		shas = append(shas, fmt.Sprintf("%040x", index))
	}
	ran := 0
	snapshot, err := reviewGitSnapshot(context.Background(), shas, func(context.Context, int, []string, int) (string, bool, bool) {
		ran++
		return "change\n", false, true
	})
	if err != nil {
		t.Fatal(err)
	}
	if ran != 3+maxReviewSnapshotCommits || strings.Contains(snapshot, shas[1]+":") || !strings.Contains(snapshot, shas[2]+":") ||
		!strings.Contains(snapshot, "\n2 older session commits "+reviewSnapshotLimitMark+"END UNTRUSTED WORKTREE DATA\n") {
		t.Fatalf("ran %d commands; snapshot tail: %s", ran, snapshot[len(snapshot)-300:])
	}
}

func TestRemoteReviewSnapshotRunsGitOnRemoteHost(t *testing.T) {
	sha := strings.Repeat("cd", 20)
	original := reviewCommandContext
	t.Cleanup(func() { reviewCommandContext = original })
	var commands []string
	reviewCommandContext = func(ctx context.Context, bin string, args ...string) *exec.Cmd {
		if bin != "ssh" {
			t.Fatalf("binary = %q", bin)
		}
		script := args[len(args)-1]
		commands = append(commands, script)
		output := ""
		if marker := regexp.MustCompile(`coslash-snapshot-[A-Za-z0-9]+`).FindString(script); marker != "" {
			for _, body := range []string{" M remote.go\n", "", "+remote unstaged\n", "+remote commit\n"} {
				output += body + "\n" + marker + " 0 " + strconv.Itoa(len(body)) + "\n"
			}
		} else {
			output = "remote review"
		}
		command := exec.CommandContext(ctx, os.Args[0], "-test.run=TestReviewResultHelper")
		command.Env = append(os.Environ(), "REVIEW_RESULT_OUTPUT="+output)
		return command
	}
	result, err := Review(context.Background(), review.Launch{
		Reviewer: "claude", SSHAlias: "agent-box", WorkingDirectory: "/remote/repo", CommitSHAs: []string{sha},
	})
	if err != nil || result != "remote review" || len(commands) != 2 {
		t.Fatalf("result=%q err=%v commands=%q", result, err, commands)
	}
	if want := "cd '/remote/repo' || exit 1; GIT_OPTIONAL_LOCKS=0; export GIT_OPTIONAL_LOCKS; "; !strings.HasPrefix(commands[0], want) ||
		!strings.Contains(commands[0], `{ 'git' '-c' 'core.fsmonitor=false' 'status' '--short' '--untracked-files=all' 2>/dev/null; echo "$?" >"$d/s"; } | head -c "$((r + 1))"`) ||
		!strings.Contains(commands[0], "'show' '--stat' '--patch' '--no-ext-diff' '--no-textconv' '"+sha+"'") {
		t.Fatalf("snapshot command = %q", commands[0])
	}

	destination, err := settings.ParseSSHDestination("agent-box")
	if err != nil {
		t.Fatal(err)
	}
	run, err := remoteGitSnapshotRunner(context.Background(), destination, "/remote/repo", []string{sha})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := reviewGitSnapshot(context.Background(), []string{sha}, run)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"git status --short --untracked-files=all:\n M remote.go\n", "git diff --no-ext-diff --no-textconv:\n+remote unstaged\n", sha + ":\n+remote commit\n"} {
		if !strings.Contains(snapshot, want) {
			t.Errorf("remote snapshot missing %q: %s", want, snapshot)
		}
	}
}

func TestBoundedBufferCapsDiagnostics(t *testing.T) {
	for _, data := range []string{"four", "long diagnostic"} {
		copied := boundedBuffer{limit: 4}
		n, err := io.Copy(&copied, struct{ io.Reader }{strings.NewReader(data)})
		if err != nil || n != int64(len(data)) || copied.String() != data[:4] || copied.truncated != (len(data) > 4) {
			t.Fatalf("copy bypassed bounds: %d %v %+v", n, err, copied)
		}
	}
	buffer := boundedBuffer{limit: 4}
	if written, err := buffer.Write([]byte("secret diagnostic")); err != nil || written != 17 {
		t.Fatalf("Write() = %d, %v", written, err)
	}
	if got := buffer.String(); got != "secr" {
		t.Fatalf("String() = %q", got)
	}
	if !buffer.truncated {
		t.Fatal("buffer did not mark truncated output")
	}
	exact := boundedBuffer{limit: 4}
	_, _ = exact.Write([]byte("four"))
	if exact.truncated {
		t.Fatal("buffer marked exact-size output as truncated")
	}
}

func TestReviewCapturesResult(t *testing.T) {
	t.Setenv("REVIEW_RESULT_OUTPUT", "Found a race")
	original := reviewCommandContext
	t.Cleanup(func() { reviewCommandContext = original })
	reviewCommandContext = func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		return exec.CommandContext(ctx, os.Args[0], "-test.run=TestReviewResultHelper")
	}
	result, err := Review(context.Background(), review.Launch{Reviewer: "codex", WorkingDirectory: t.TempDir()})
	if err != nil || result != "Found a race" {
		t.Fatalf("result=%q err=%v", result, err)
	}
}

func TestReviewRunsRemoteCLIWithoutLocalWorkingDirectory(t *testing.T) {
	t.Setenv("REVIEW_RESULT_OUTPUT", "remote review")
	original := reviewCommandContext
	t.Cleanup(func() { reviewCommandContext = original })
	var binary string
	var arguments []string
	reviewCommandContext = func(ctx context.Context, bin string, args ...string) *exec.Cmd {
		binary, arguments = bin, args
		return exec.CommandContext(ctx, os.Args[0], "-test.run=TestReviewResultHelper")
	}
	result, err := Review(context.Background(), review.Launch{
		Reviewer: "codex", SSHAlias: "agent-box", WorkingDirectory: "/remote/only/worktree",
		Name: "Review — Change (12345678)", Prompt: "review this",
	})
	if err != nil || result != "remote review" {
		t.Fatalf("result=%q err=%v", result, err)
	}
	if binary != "ssh" || !slices.Contains(arguments, "-T") || slices.Contains(arguments, "-tt") ||
		!strings.Contains(arguments[len(arguments)-1], "cd '/remote/only/worktree' || exit 1;") ||
		!strings.Contains(arguments[len(arguments)-1], "'codex' 'exec' '--ignore-user-config' '--ignore-rules' '--disable' 'hooks' '--disable' 'plugins' '--disable' 'apps' '--sandbox' 'read-only'") ||
		!strings.Contains(arguments[len(arguments)-1], `trap 'rm -f "$marker"' EXIT`) {
		t.Fatalf("remote command = %q %q", binary, arguments)
	}
}

func TestRemoteReviewFailureAttemptsRemoteCleanup(t *testing.T) {
	t.Setenv("REVIEW_FAILURE_HELPER", "1")
	t.Setenv("REVIEW_RESULT_OUTPUT", "cleanup")
	original := reviewCommandContext
	t.Cleanup(func() { reviewCommandContext = original })
	var commands []string
	reviewCommandContext = func(ctx context.Context, bin string, args ...string) *exec.Cmd {
		if bin != "ssh" {
			t.Fatalf("binary = %q", bin)
		}
		commands = append(commands, args[len(args)-1])
		if len(commands) == 2 {
			return exec.CommandContext(ctx, os.Args[0], "-test.run=TestReviewFailureHelper")
		}
		return exec.CommandContext(ctx, os.Args[0], "-test.run=TestReviewResultHelper")
	}
	_, err := Review(context.Background(), review.Launch{
		Reviewer: "codex", SSHAlias: "agent-box", WorkingDirectory: "/remote/repo",
	})
	if err == nil || len(commands) != 3 || !strings.Contains(commands[2], `kill -TERM "$pid"`) {
		t.Fatalf("review error = %v, commands = %q", err, commands)
	}
}

func TestReviewFailureHelper(t *testing.T) {
	if os.Getenv("REVIEW_FAILURE_HELPER") == "1" {
		os.Exit(1)
	}
}

func TestRemoteReviewerOptionsExcludeOpenCode(t *testing.T) {
	t.Setenv("REVIEW_RESULT_OUTPUT", "claude\ncodex\nopencode\n")
	original := reviewCommandContext
	t.Cleanup(func() { reviewCommandContext = original })
	reviewCommandContext = func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		return exec.CommandContext(ctx, os.Args[0], "-test.run=TestReviewResultHelper")
	}
	options, err := RemoteReviewerOptions(context.Background(), "agent-box")
	if err != nil || !reflect.DeepEqual(options, []ReviewerOption{
		{ID: "claude", Label: "Claude Code CLI", Executable: "claude"},
		{ID: "codex", Label: "Codex CLI", Executable: "codex"},
	}) {
		t.Fatalf("options = %#v, %v", options, err)
	}
}

func TestReviewCLIAvailableRequiresReviewFlags(t *testing.T) {
	original := reviewCommandContext
	t.Cleanup(func() { reviewCommandContext = original })
	var binary string
	var arguments []string
	reviewCommandContext = func(ctx context.Context, bin string, args ...string) *exec.Cmd {
		binary, arguments = bin, args
		return exec.CommandContext(ctx, os.Args[0], "-test.run=TestReviewResultHelper")
	}
	for _, test := range []struct {
		reviewer string
		help     string
		want     bool
	}{
		{"claude", "--safe-mode --restricted --strict-mcp-config --tools", true},
		{"claude", "--safe-mode --strict-mcp-config --tools", false},
		{"codex", "--ignore-user-config --ignore-rules --disable --sandbox", true},
		{"codex", "--ignore-user-config --ignore-rules --sandbox", false},
	} {
		t.Setenv("REVIEW_RESULT_OUTPUT", test.help)
		if got := ReviewCLIAvailable(context.Background(), test.reviewer); got != test.want {
			t.Errorf("ReviewCLIAvailable(%q) = %v, want %v for %q", test.reviewer, got, test.want, test.help)
		}
		if binary != test.reviewer || len(arguments) == 0 || arguments[len(arguments)-1] != "--help" {
			t.Errorf("help command = %q %q", binary, arguments)
		}
	}
}

func TestReviewCLIAvailableHonorsRequestCancellation(t *testing.T) {
	t.Setenv("REVIEW_RESULT_OUTPUT", "--safe-mode --restricted --strict-mcp-config --tools")
	original := reviewCommandContext
	t.Cleanup(func() { reviewCommandContext = original })
	reviewCommandContext = func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		return exec.CommandContext(ctx, os.Args[0], "-test.run=TestReviewResultHelper")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if ReviewCLIAvailable(ctx, "claude") {
		t.Fatal("canceled probe reported Claude available")
	}
}

func TestReviewResultHelper(t *testing.T) {
	if output := os.Getenv("REVIEW_RESULT_OUTPUT"); output != "" {
		_, _ = os.Stdout.WriteString(output)
		os.Exit(0)
	}
}

func TestCursorReviewUsesPrivateReadOnlyConfig(t *testing.T) {
	t.Setenv("COSLASH_HOME", t.TempDir())
	t.Setenv("REVIEW_CURSOR_HELPER", "1")
	original := reviewCommandContext
	t.Cleanup(func() { reviewCommandContext = original })
	reviewCommandContext = func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		return exec.CommandContext(ctx, os.Args[0], "-test.run=TestCursorReviewHelper")
	}
	result, err := Review(context.Background(), review.Launch{Reviewer: "cursor", WorkingDirectory: t.TempDir(), Prompt: "review"})
	if err != nil || result != "secure" {
		t.Fatalf("result=%q err=%v", result, err)
	}
}

func TestCursorReviewHelper(t *testing.T) {
	if os.Getenv("REVIEW_CURSOR_HELPER") != "1" {
		return
	}
	path := filepath.Join(os.Getenv("CURSOR_DATA_DIR"), ".cursor", "cli.json")
	contents, err := os.ReadFile(path)
	if err == nil && strings.Contains(string(contents), "Mcp(*)") && strings.Contains(string(contents), "Write(*)") {
		_, _ = os.Stdout.WriteString("secure")
		os.Exit(0)
	}
	os.Exit(1)
}

func TestReviewerOptionsAreCollectedAgents(t *testing.T) {
	t.Setenv("GROK_HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	t.Setenv("PATH", "")
	got := ReviewerOptions()
	want := []ReviewerOption{
		{ID: "claude", Label: "Claude Code CLI", Executable: "claude"},
		{ID: "codex", Label: "Codex CLI", Executable: "codex"},
		{ID: "opencode", Label: "OpenCode CLI", Executable: "opencode"},
		{ID: "cursor", Label: "Cursor CLI", Executable: cursorReviewerExecutable()},
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		want = append(want, ReviewerOption{ID: "pi", Label: "Pi CLI", Executable: "pi"})
	}
	if vendors.GrokSynthesisSupported() {
		want = append(want, ReviewerOption{ID: "grok", Label: "Grok CLI", Executable: "grok"})
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ReviewerOptions() = %#v, want %#v", got, want)
	}
}

func TestGrokReviewCommandIsolatesTheSession(t *testing.T) {
	prompt := "Review the change\nDo not edit."
	if !vendors.GrokSynthesisSupported() {
		if _, err := reviewCLICommand(t.Context(), vendors.AgentGrok, "/repo", "name", prompt); err == nil || !strings.Contains(err.Error(), "macOS") {
			t.Fatalf("error = %v", err)
		}
		return
	}
	home := t.TempDir()
	t.Setenv("PATH", "")
	t.Setenv("USERPROFILE", t.TempDir())
	t.Setenv("GROK_HOME", home)
	if err := os.WriteFile(filepath.Join(home, "auth.json"), []byte(`{"token":"secret"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	t.Chdir(root)
	if err := os.Mkdir("coslash", 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COSLASH_HOME", "coslash")
	if runtime.GOOS == "darwin" {
		executable, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(executable, filepath.Join(root, "grok")); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", root)
	}
	got, err := reviewCLICommand(t.Context(), vendors.AgentGrok, ".", "name", prompt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(got.cleanup)
	expectedBin, expectedProfile := "grok", "coslash-review"
	if runtime.GOOS == "darwin" {
		expectedBin, expectedProfile = "/usr/bin/sandbox-exec", "off"
	}
	if got.bin != expectedBin || got.stdin != "" || !slices.Contains(got.args, "--prompt-file") || !slices.Contains(got.args, "--sandbox") || !slices.Contains(got.args, expectedProfile) || !slices.Contains(got.args, "read_file,grep,list_dir") {
		t.Fatalf("command = %#v", got)
	}
	if strings.Contains(strings.Join(got.args, "\n"), prompt) {
		t.Fatal("review prompt is in argv")
	}
	path := got.args[slices.Index(got.args, "--prompt-file")+1]
	if !filepath.IsAbs(path) {
		t.Fatalf("prompt path = %q", path)
	}
	body, err := os.ReadFile(path)
	wantPrompt := prompt + "\nUse the supplied worktree snapshot for the review. Read the contents of untracked files named in git status with the file reader. Do not run shell commands.\n"
	if runtime.GOOS == "darwin" {
		resolvedRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			t.Fatal(err)
		}
		wantPrompt += fmt.Sprintf("\nThe selected worktree is %q. Use absolute paths to read its files; the current directory is private review scratch.\n", resolvedRoot)
	}
	if err != nil || string(body) != wantPrompt {
		t.Fatalf("prompt file = %q, err = %v", body, err)
	}
	grokHome := filepath.Join(filepath.Dir(path), "home")
	if !slices.Contains(got.env, "GROK_HOME="+grokHome) || !slices.Contains(got.env, "GROK_MEMORY=0") || !filepath.IsAbs(grokHome) {
		t.Fatalf("env = %q", got.env)
	}
	if runtime.GOOS == "darwin" {
		resolved, err := filepath.EvalSymlinks(filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		if got.dir != resolved {
			t.Fatalf("review cwd=%q", got.dir)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(path), "review.sb")); err != nil {
			t.Fatal(err)
		}
	} else {
		sandbox, err := os.ReadFile(filepath.Join(grokHome, "sandbox.toml"))
		if err != nil || !strings.Contains(string(sandbox), "extends = \"strict\"") || !strings.Contains(string(sandbox), strings.ReplaceAll(filepath.Dir(path), `\`, `\\`)) {
			t.Fatalf("sandbox=%q, err=%v", sandbox, err)
		}
	}
	auth, err := os.ReadFile(filepath.Join(grokHome, "auth.json"))
	if err != nil || string(auth) != `{"token":"secret"}` {
		t.Fatalf("auth = %q, err = %v", auth, err)
	}
	if runtime.GOOS != "windows" {
		link, err := os.Readlink(filepath.Join(grokHome, "auth.json"))
		if err != nil || link != filepath.Join(home, "auth.json") {
			t.Fatalf("auth link = %q, err = %v", link, err)
		}
	}
	got.cleanup()
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("review scratch survived cleanup: %v", err)
	}
}

func TestGrokReviewerFindsInstalledExecutable(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows installation path")
	}
	home := t.TempDir()
	t.Setenv("GROK_HOME", home)
	t.Setenv("PATH", "")
	path := filepath.Join(home, "bin", "grok.exe")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !ReviewerAvailable(vendors.AgentGrok) || grokcli.Executable() != path {
		t.Fatal("installed Grok reviewer unavailable without PATH")
	}
	for _, option := range HandoffTargetOptions(t.Context()) {
		if option.Agent == vendors.AgentGrok && !option.Available {
			t.Fatal("installed Grok handoff target unavailable")
		}
	}
}

func TestReviewCLICommandRejectsUnknownReviewer(t *testing.T) {
	if _, err := reviewCLICommand(t.Context(), "invalid", "/repo", "name", "prompt"); err == nil {
		t.Fatal("reviewCLICommand(t.Context(), ) accepted an unsupported reviewer")
	}
}

func TestReviewSetsPWDToWorkingDirectory(t *testing.T) {
	stubOpenCodeMajor(t, 1)
	workingDirectory := t.TempDir()
	output := filepath.Join(t.TempDir(), "pwd")
	t.Setenv("REVIEW_PWD_OUTPUT", output)
	original := reviewCommandContext
	t.Cleanup(func() { reviewCommandContext = original })
	reviewCommandContext = func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		return exec.CommandContext(ctx, os.Args[0], "-test.run=TestReviewWorkingDirectoryHelper")
	}

	if _, err := Review(context.Background(), review.Launch{Reviewer: "opencode", WorkingDirectory: workingDirectory}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != workingDirectory {
		t.Fatalf("PWD = %q, want %q", got, workingDirectory)
	}
}

func TestReviewWorkingDirectoryHelper(t *testing.T) {
	output := os.Getenv("REVIEW_PWD_OUTPUT")
	if output == "" {
		return
	}
	workingDirectory, err := os.Getwd()
	if err != nil {
		os.Exit(2)
	}
	if err := os.WriteFile(output, []byte(workingDirectory), 0o600); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}
