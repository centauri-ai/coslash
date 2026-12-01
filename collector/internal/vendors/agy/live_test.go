package agy

import (
	"runtime"
	"testing"
	"time"
)

func TestLiveByActivity(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name         string
		lastActivity time.Time
		now          time.Time
		want         bool
	}{
		{"zero_activity", time.Time{}, now, false},
		{"zero_now", now, time.Time{}, false},
		{"recent_30s", now.Add(-30 * time.Second), now, true},
		{"exact_2m_boundary", now.Add(-2 * time.Minute), now, true},
		{"stale_over_2m", now.Add(-2*time.Minute - time.Millisecond), now, false},
		{"stale_1h", now.Add(-time.Hour), now, false},
		{"slight_clock_skew_ahead", now.Add(5 * time.Second), now, true},
		{"far_future_rejected", now.Add(5 * time.Minute), now, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isLiveByActivity(tc.lastActivity, tc.now); got != tc.want {
				t.Errorf("isLiveByActivity(%v, %v) = %v, want %v", tc.lastActivity, tc.now, got, tc.want)
			}
		})
	}
}

func TestLiveRejectsInvalidInputs(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-10 * time.Second)
	root := t.TempDir()

	if isLive("", "valid-id", recent, now) {
		t.Error("isLive with empty root returned true")
	}
	for _, badID := range []string{"", ".", "..", "../escape", "a/b", `a\b`} {
		if isLive(root, badID, recent, now) {
			t.Errorf("isLive with invalid id %q returned true", badID)
		}
	}
}

func TestLiveOtherOSActivity(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("Linux uses /proc/locks; tested in live_linux_test.go")
	}
	root := t.TempDir()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	if !isLive(root, "conv-active", now.Add(-90*time.Second), now) {
		t.Error("expected isLive=true when lastActivity is within 2 minutes")
	}
	if isLive(root, "conv-stale", now.Add(-3*time.Minute), now) {
		t.Error("expected isLive=false when lastActivity exceeds 2 minutes")
	}
	if isLive(root, "conv-zero", time.Time{}, now) {
		t.Error("expected isLive=false when lastActivity is zero")
	}
}
