package diagnostics

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/centauri-ai/coslash/collector/internal/collector"
	"github.com/centauri-ai/coslash/collector/internal/vendors"
	"github.com/centauri-ai/coslash/collector/internal/vendors/agy"
	"github.com/centauri-ai/coslash/collector/internal/vendors/pi"
)

func TestCursorDiagnosticsTreatEitherLaneAsInstalled(t *testing.T) {
	for _, source := range []Source{
		{Agent: "cursor", Label: "Cursor", State: SourceOK, Entries: 1, Sessions: 1, CLI: CLI{Name: "agent"}, IDE: &CLI{Name: "cursor", Found: true}},
		{Agent: "cursor", Label: "Cursor", State: SourceOK, Entries: 1, Sessions: 1, CLI: CLI{Name: "agent", Found: true}, IDE: &CLI{Name: "cursor"}},
	} {
		for _, check := range derive(&Snapshot{Sources: []Source{source}}) {
			if strings.HasPrefix(check.ID, "cli.cursor") {
				t.Fatalf("unexpected Cursor CLI warning with an installed lane: %#v", check)
			}
		}
	}
}

func TestPiNewReleaseDoesNotHideExtensionRecovery(t *testing.T) {
	for _, test := range []struct {
		version            string
		installed, restart bool
		status             Status
		fix                string
	}{
		{"1.0.0", true, false, StatusOK, ""},
		{"1.1.0", true, false, StatusWarn, ""},
		{"1.1.0", false, false, StatusWarn, "Restart coSlash to install the extension, then restart Pi."},
		{"1.1.0", true, true, StatusWarn, "Restart Pi to load the current extension."},
		{"0.99.0", true, false, StatusWarn, "Install a stable Pi release at least 0.99.1, then restart Pi."},
		{"unknown", true, false, StatusWarn, "Install a stable Pi release at least 0.99.1, then restart Pi."},
	} {
		check := piExtensionCheck(&Snapshot{
			piExtension: pi.ExtensionHealth{Installed: test.installed, RestartRequired: test.restart},
			Sources:     []Source{{Agent: "pi", CLI: CLI{Found: true, Version: test.version}}},
		})
		if check.Status != test.status || check.Fix != test.fix {
			t.Fatalf("%+v: %+v", test, check)
		}
		if test.version == "1.1.0" && test.installed && !test.restart && !strings.Contains(check.Detail, "not yet tested") {
			t.Fatalf("new release must be untested, not incompatible: %+v", check)
		}
	}
}

func TestPiMissingCLIReportsManagedInstallSearch(t *testing.T) {
	source := Source{Agent: "pi", Label: "Pi", State: SourceOK, Entries: 1, CLI: CLI{Name: "pi"}}
	for _, platform := range []string{"darwin", "windows"} {
		found := false
		for _, check := range derive(&Snapshot{Platform: Platform{OS: platform}, Sources: []Source{source}}) {
			if check.ID == "cli.pi" {
				wantManaged := platform == "windows"
				if strings.Contains(check.Detail, "managed installation") != wantManaged || !strings.Contains(check.Detail, "not found on PATH") {
					t.Fatalf("%s missing Pi CLI detail = %q", platform, check.Detail)
				}
				found = true
			}
		}
		if !found {
			t.Fatalf("%s missing Pi CLI check", platform)
		}
	}
}

func TestCursorDiagnosticsWarnWhenBothLanesAreMissing(t *testing.T) {
	source := Source{Agent: "cursor", Label: "Cursor", State: SourceOK, Entries: 1, Sessions: 1, CLI: CLI{Name: "agent"}, IDE: &CLI{Name: "cursor"}}
	for _, check := range derive(&Snapshot{Sources: []Source{source}}) {
		if check.ID == "cli.cursor" && strings.Contains(check.Detail, "Neither Cursor IDE nor agent CLI") {
			return
		}
	}
	t.Fatal("missing combined Cursor launch-tool warning")
}

func TestCursorEmptySourceNamesBothLanes(t *testing.T) {
	check := sourceCheck(Source{Agent: "cursor", Label: "Cursor", Root: "/cursor", State: SourceEmpty, CLI: CLI{Name: "agent"}, IDE: &CLI{Name: "cursor"}}, "darwin")
	if !strings.Contains(check.Fix, "Cursor IDE") || !strings.Contains(check.Fix, "agent") {
		t.Fatalf("fix = %q, want both Cursor lanes", check.Fix)
	}
}

func TestWindowsUnreadableSourceUsesNativeGuidance(t *testing.T) {
	check := sourceCheck(Source{Label: "Codex", Root: `C:\Users\me\.codex\sessions`, State: SourceUnreadable, Error: "access denied"}, "windows")
	if strings.Contains(check.Fix, "ls -la") || !strings.Contains(check.Fix, "Windows account") {
		t.Fatalf("fix = %q, want Windows access guidance", check.Fix)
	}
}

func TestReadableButMalformedCodexRolloutPointsToHubFailureList(t *testing.T) {
	check := sourceCheck(Source{
		Agent: "codex", Label: "Codex", Root: "/synthetic/.codex/sessions",
		State: SourceUnreadable, Error: "invalid transcript data: first row type \"event_msg\" is not session_meta",
	}, "darwin")
	if check.Status != StatusFail || !strings.Contains(check.Detail, "readable but could not be parsed") || !strings.Contains(check.Fix, "Didn't sync") || strings.Contains(check.Fix, "ls -la") {
		t.Fatalf("Codex malformed rollout check = %+v", check)
	}
}

func TestPiExtensionCheckAppearsOnlyWhenPiIsDetected(t *testing.T) {
	if !vendors.PiCollectionSupported() {
		t.Skip("Pi extension integration is unsupported on this platform")
	}
	snapshot := &Snapshot{Platform: Platform{OS: runtime.GOOS}}
	for _, check := range derive(snapshot) {
		if check.ID == "pi.extension" {
			t.Fatal("Pi extension check appeared without a Pi CLI or ~/.pi")
		}
	}
	snapshot.piDetected = true
	for _, check := range derive(snapshot) {
		if check.ID == "pi.extension" {
			return
		}
	}
	t.Fatal("Pi extension check missing when Pi is detected")
}

func TestOpenCodePluginCheckAppearsOnlyWhenOpenCodeIsDetected(t *testing.T) {
	hasCheck := func(snapshot *Snapshot) bool {
		for _, check := range derive(snapshot) {
			if check.ID == "opencode.plugin" {
				return true
			}
		}
		return false
	}
	missing := Source{Agent: vendors.AgentOpenCode, State: SourceMissing, CLI: CLI{Name: "opencode"}}
	if hasCheck(&Snapshot{Sources: []Source{missing}}) {
		t.Fatal("OpenCode plugin check appeared without an OpenCode CLI or database")
	}
	withCLI := missing
	withCLI.CLI.Found = true
	withDatabase := missing
	withDatabase.State = SourceEmpty
	for _, source := range []Source{withCLI, withDatabase} {
		if !hasCheck(&Snapshot{Sources: []Source{source}}) {
			t.Fatalf("OpenCode plugin check missing for %+v", source)
		}
	}
}

func TestCursorIDEExecutableFindsApplicationBundle(t *testing.T) {
	t.Setenv("PATH", "")
	home := t.TempDir()
	path := filepath.Join(home, "Applications", "Cursor.app", "Contents", "MacOS", "Cursor")
	if runtime.GOOS == "windows" {
		path = filepath.Join(home, "AppData", "Local", "Programs", "cursor", "Cursor.exe")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := cursorIDEExecutable(home); got != path {
		t.Fatalf("Cursor executable = %q, want %q", got, path)
	}
}

func TestCursorIDEExecutableSkipsNonExecutableBundleBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows executables do not use Unix execute bits")
	}
	t.Setenv("PATH", "")
	home := t.TempDir()
	path := filepath.Join(home, "Applications", "Cursor.app", "Contents", "MacOS", "Cursor")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := cursorIDEExecutable(home); got == path {
		t.Fatalf("Cursor executable = %q, want non-executable candidate skipped", got)
	}
}

func TestUnsupportedPiSynthesisOffersSupportedBackend(t *testing.T) {
	snapshot := &Snapshot{piSynthesisUnsupported: true, Synthesis: Synthesis{Enabled: true}}
	for _, check := range derive(snapshot) {
		if check.ID == "synthesis" {
			if check.Status != StatusWarn || check.Detail != "Pi synthesis is unavailable on this platform." || check.Fix != "Open Settings and choose another synthesis backend." {
				t.Fatalf("wrong platform recovery: %#v", check)
			}
			return
		}
	}
	t.Fatal("missing synthesis check")
}

func TestUnsupportedGrokSynthesisOffersSupportedBackend(t *testing.T) {
	snapshot := &Snapshot{grokSynthesisUnsupported: true, Synthesis: Synthesis{Enabled: true}}
	for _, check := range derive(snapshot) {
		if check.ID == "synthesis" {
			if check.Status != StatusWarn || check.Detail != "Grok synthesis is supported only on macOS and Windows." || check.Fix != "Open Settings and choose another synthesis backend." {
				t.Fatalf("wrong platform recovery: %#v", check)
			}
			return
		}
	}
	t.Fatal("missing synthesis check")
}

func TestGrokSourceLabel(t *testing.T) {
	if got := sourceLabel("grok"); got != "Grok" {
		t.Fatalf("sourceLabel(grok) = %q, want Grok", got)
	}
}

func TestAgyDiagnosticsLabelExecutableAndRoot(t *testing.T) {
	if got := sourceLabel(vendors.AgentAgy); got != "Antigravity" {
		t.Fatalf("sourceLabel(agy) = %q, want Antigravity", got)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("AGY_HOME", "")

	wantDefaultRoot := filepath.Join(home, ".gemini", "antigravity-cli")
	if got, err := agy.Root(); err != nil || got != wantDefaultRoot {
		t.Fatalf("agy.Root(default) = %q, %v; want %q", got, err, wantDefaultRoot)
	}

	binDir := t.TempDir()
	exeName := "agy"
	if runtime.GOOS == "windows" {
		exeName = "agy.exe"
	}
	exePath := filepath.Join(binDir, exeName)
	if err := os.WriteFile(exePath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)

	source := collectSource(t.Context(), home, collector.SourceHealth{
		Agent:    vendors.AgentAgy,
		Entries:  1,
		Sessions: 1,
	}, false)
	wantDisplayRoot := filepath.Join("~", ".gemini", "antigravity-cli")
	if source.Label != "Antigravity" || source.Root != wantDisplayRoot || source.State != SourceOK ||
		source.CLI.Name != "agy" || !source.CLI.Found || source.CLI.Path != exePath {
		t.Fatalf("collectSource(agy) = %+v", source)
	}

	override := filepath.Join(t.TempDir(), "custom-agy")
	t.Setenv("AGY_HOME", override)
	if got, err := agy.Root(); err != nil || got != override {
		t.Fatalf("agy.Root(AGY_HOME) = %q, %v; want %q", got, err, override)
	}
	overrideSource := collectSource(t.Context(), home, collector.SourceHealth{
		Agent:   vendors.AgentAgy,
		Missing: true,
	}, false)
	if overrideSource.Root != override || overrideSource.State != SourceMissing {
		t.Fatalf("collectSource(agy override) = %+v", overrideSource)
	}
}
