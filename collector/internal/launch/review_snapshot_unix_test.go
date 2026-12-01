//go:build !windows

package launch

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/centauri-ai/coslash/collector/internal/settings"
)

func TestRemoteSnapshotScriptEnforcesBudgetOnHost(t *testing.T) {
	repo := snapshotTestRepo(t)
	oldest := snapshotCommit(t, repo, "oldest.txt", "oldest change\n")
	large := snapshotCommit(t, repo, "large.txt", strings.Repeat("large line\n", maxReviewSnapshotBytes/5))
	newest := snapshotCommit(t, repo, "newest.txt", "newest change\n")
	if err := os.WriteFile(repo+"/base.txt", []byte("uncommitted\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	original := reviewCommandContext
	t.Cleanup(func() { reviewCommandContext = original })
	var transferred int
	reviewCommandContext = func(ctx context.Context, _ string, args ...string) *exec.Cmd {
		script := args[len(args)-1]
		output, err := exec.CommandContext(ctx, "sh", "-c", script).Output()
		if err != nil {
			t.Fatalf("remote script: %v", err)
		}
		transferred = len(output)
		command := exec.CommandContext(ctx, "cat")
		command.Stdin = bytes.NewReader(output)
		return command
	}
	destination, err := settings.ParseSSHDestination("agent-box")
	if err != nil {
		t.Fatal(err)
	}
	shas := []string{oldest, large, newest}
	run, err := remoteGitSnapshotRunner(context.Background(), destination, repo, shas)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := reviewGitSnapshot(context.Background(), shas, run)
	if err != nil {
		t.Fatal(err)
	}
	if transferred > maxReviewSnapshotBytes+4<<10 {
		t.Fatalf("remote script sent %d bytes", transferred)
	}
	_, largeSection, _ := strings.Cut(snapshot, large+":\n")
	_, oldestSection, _ := strings.Cut(snapshot, oldest+":\n")
	if !strings.Contains(snapshot, " M base.txt") || !strings.Contains(snapshot, "+uncommitted") || !strings.Contains(snapshot, "+newest change") ||
		!strings.Contains(largeSection, "+large line\n"+reviewSnapshotLimitMark) || !strings.HasPrefix(oldestSection, reviewSnapshotLimitMark) {
		t.Fatalf("remote snapshot: %.3000s", snapshot)
	}
}
