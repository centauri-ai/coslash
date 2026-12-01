// Package diagnostics reports local coSlash readiness without hiding probe failures.
package diagnostics

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/centauri-ai/coslash/collector/internal/collector"
	"github.com/centauri-ai/coslash/collector/internal/launch"
	"github.com/centauri-ai/coslash/collector/internal/settings"
	"github.com/centauri-ai/coslash/collector/internal/vendors"
	"github.com/centauri-ai/coslash/collector/internal/vendors/opencode"
	"github.com/centauri-ai/coslash/collector/internal/vendors/pi"
)

type Status string

const (
	StatusOK   Status = "ok"
	StatusWarn Status = "warn"
	StatusFail Status = "fail"
)

type SourceState string

const (
	SourceOK         SourceState = "ok"
	SourceEmpty      SourceState = "empty"
	SourceMissing    SourceState = "missing"
	SourceUnreadable SourceState = "unreadable"
)

type Snapshot struct {
	Version                  string    `json:"version"`
	GeneratedAt              int64     `json:"generatedAt"`
	Platform                 Platform  `json:"platform"`
	Storage                  Storage   `json:"storage"`
	Synthesis                Synthesis `json:"synthesis"`
	Sources                  []Source  `json:"sources"`
	Hub                      *HubSync  `json:"hub,omitempty"`
	Remote                   *Remote   `json:"remote,omitempty"`
	Checks                   []Check   `json:"checks"`
	openCodePlugin           opencode.PluginHealth
	openCodePluginError      string
	piExtension              pi.ExtensionHealth
	piExtensionError         string
	piDetected               bool
	piSynthesisUnsupported   bool
	grokSynthesisUnsupported bool
	homeError                string
}

type HubSync struct {
	Origin            string             `json:"origin"`
	DeviceName        string             `json:"deviceName"`
	DeviceID          string             `json:"deviceId,omitempty"`
	Paired            bool               `json:"paired"`
	LastCheckInAtMs   *int64             `json:"lastCheckInAtMs,omitempty"`
	LastCheckInResult string             `json:"lastCheckInResult"`
	LastFailure       *HubFailure        `json:"lastFailure,omitempty"`
	SyncState         string             `json:"syncState"`
	PolicyKnown       bool               `json:"policyKnown"`
	Pending           int                `json:"pending"`
	Failing           int                `json:"failing"`
	Parked            int                `json:"parked"`
	TopFailureCodes   []FailureCodeCount `json:"topFailureCodes"`
}

type HubFailure struct {
	Host     string `json:"host"`
	Cause    string `json:"cause"`
	SinceMs  int64  `json:"sinceMs"`
	Attempts int    `json:"attempts"`
	Sentence string `json:"sentence"`
	RawError string `json:"rawError"`
	Active   bool   `json:"active,omitempty"`
}

type FailureCodeCount struct {
	Code  string `json:"code"`
	Count int    `json:"count"`
}

type Remote struct {
	SourceID         string  `json:"sourceId"`
	Label            string  `json:"label"`
	State            string  `json:"state"`
	Complete         bool    `json:"complete"`
	Reason           *string `json:"reason,omitempty"`
	LastSuccessAtMs  *int64  `json:"lastSuccessAtMs,omitempty"`
	CoverageSinceMs  *int64  `json:"coverageSinceMs,omitempty"`
	RoundTripMs      *int64  `json:"roundTripMs,omitempty"`
	Error            string  `json:"error,omitempty"`
	Transport        string  `json:"transport,omitempty"`
	HelperState      string  `json:"helperState,omitempty"`
	HelperVersion    string  `json:"helperVersion,omitempty"`
	HelperCompatible bool    `json:"helperCompatible,omitempty"`
	HelperFallback   bool    `json:"helperFallback,omitempty"`
	HelperReason     *string `json:"helperReason,omitempty"`
	RequestBytes     int     `json:"requestBytes,omitempty"`
	ResponseBytes    int     `json:"responseBytes,omitempty"`
	Records          int     `json:"records,omitempty"`
}

type RemoteHealth struct {
	SourceID         string
	Label            string
	State            string
	Complete         bool
	Reason           *string
	LastSuccessAtMs  *int64
	CoverageSinceMs  *int64
	RoundTripMs      *int64
	Error            string
	Transport        string
	HelperState      string
	HelperVersion    string
	HelperCompatible bool
	HelperFallback   bool
	HelperReason     *string
	RequestBytes     int
	ResponseBytes    int
	Records          int
}

type Platform struct {
	OS                      string `json:"os"`
	Arch                    string `json:"arch"`
	TerminalLaunchSupported bool   `json:"terminalLaunchSupported"`
}

type Storage struct {
	Home     string `json:"home"`
	Writable bool   `json:"writable"`
	Error    string `json:"error"`
}

type Synthesis struct {
	Enabled  bool   `json:"enabled"`
	Model    string `json:"model"`
	CLIFound bool   `json:"cliFound"`
	Reason   string `json:"reason"`
	Error    string `json:"error"`
}

type Source struct {
	Agent        string        `json:"agent"`
	Label        string        `json:"label"`
	Root         string        `json:"root"`
	State        SourceState   `json:"state"`
	Entries      int           `json:"entries"`
	Sessions     int           `json:"sessions"`
	Skipped      []SkippedPath `json:"skipped"`
	SkippedTotal int           `json:"skippedTotal"`
	Error        string        `json:"error"`
	CLI          CLI           `json:"cli"`
	IDE          *CLI          `json:"ide,omitempty"`
}

type SkippedPath struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

type CLI struct {
	Name    string `json:"name"`
	Found   bool   `json:"found"`
	Path    string `json:"path"`
	Version string `json:"version"`
}

type Check struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status Status `json:"status"`
	Detail string `json:"detail"`
	Fix    string `json:"fix"`
}

var terminalAvailable = launch.Available

func CollectWithHub(ctx context.Context, version string, includeVersions bool, hub *HubSync) *Snapshot {
	snapshot := collectLocal(ctx, version, includeVersions)
	snapshot.Hub = hub
	if hub != nil {
		snapshot.Checks = append(snapshot.Checks, hubSyncCheck(hub))
	}
	return snapshot
}

func CollectWithRemote(
	ctx context.Context,
	version string,
	includeVersions bool,
	remoteHealth *RemoteHealth,
) *Snapshot {
	snapshot := collectLocal(ctx, version, includeVersions)
	if remoteHealth == nil || remoteHealth.SourceID == "" {
		return snapshot
	}
	snapshot.Remote = &Remote{
		SourceID: remoteHealth.SourceID, Label: remoteHealth.Label,
		State: remoteHealth.State, Complete: remoteHealth.Complete, Reason: remoteHealth.Reason,
		LastSuccessAtMs: remoteHealth.LastSuccessAtMs, CoverageSinceMs: remoteHealth.CoverageSinceMs,
		RoundTripMs: remoteHealth.RoundTripMs, Error: remoteHealth.Error,
		Transport: remoteHealth.Transport, HelperState: remoteHealth.HelperState,
		HelperVersion: remoteHealth.HelperVersion, HelperCompatible: remoteHealth.HelperCompatible,
		HelperFallback: remoteHealth.HelperFallback, HelperReason: remoteHealth.HelperReason,
		RequestBytes: remoteHealth.RequestBytes, ResponseBytes: remoteHealth.ResponseBytes,
		Records: remoteHealth.Records,
	}
	snapshot.Checks = append(snapshot.Checks, remoteCheck(snapshot.Remote))
	return snapshot
}

func collectLocal(ctx context.Context, version string, includeVersions bool) *Snapshot {
	userHome, userHomeErr := os.UserHomeDir()
	state := settings.Open().State()
	config := state.Config.Synthesis
	snapshot := &Snapshot{
		Version:     version,
		GeneratedAt: time.Now().UnixMilli(),
		Platform:    platformSnapshot(ctx, state.Config.Launch.Terminal),
		Sources:     []Source{},
		Checks:      []Check{},
	}
	if userHomeErr != nil {
		snapshot.homeError = userHomeErr.Error()
	}
	snapshot.openCodePlugin = opencode.PluginDiagnostics(ctx)
	snapshot.openCodePlugin.Path = displayPath(userHome, snapshot.openCodePlugin.Path)
	if snapshot.openCodePlugin.Err != nil {
		snapshot.openCodePluginError = displayError(userHome, snapshot.openCodePlugin.Err.Error())
	}

	snapshot.piExtension = pi.ExtensionDiagnostics(ctx)
	snapshot.piExtension.Path = displayPath(userHome, snapshot.piExtension.Path)
	if snapshot.piExtension.Err != nil {
		snapshot.piExtensionError = displayError(userHome, snapshot.piExtension.Err.Error())
	}
	storageHome := settings.Home()
	snapshot.Storage = probeStorage(storageHome)
	snapshot.Storage.Home = displayPath(userHome, storageHome)
	snapshot.Storage.Error = displayError(userHome, snapshot.Storage.Error)

	for _, health := range collector.Sources(ctx) {
		source := collectSource(ctx, userHome, health, includeVersions)
		snapshot.Sources = append(snapshot.Sources, source)
		if source.Agent == vendors.AgentPi && source.CLI.Found {
			snapshot.piDetected = true
		}
	}
	if !snapshot.piDetected && userHome != "" {
		if info, err := os.Stat(filepath.Join(userHome, ".pi")); err == nil && info.IsDir() {
			snapshot.piDetected = true
		}
	}

	snapshot.piSynthesisUnsupported = config.Backend == settings.BackendPi && !vendors.PiSupported()
	snapshot.grokSynthesisUnsupported = config.Backend == settings.BackendGrok && !vendors.GrokSynthesisSupported()
	synthesisCLI := settings.BackendExecutable(config.Backend)
	synthesisCLIFound := false
	if !snapshot.piSynthesisUnsupported && !snapshot.grokSynthesisUnsupported {
		_, err := exec.LookPath(synthesisCLI)
		synthesisCLIFound = err == nil
	}
	snapshot.Synthesis = Synthesis{
		Enabled:  state.Valid && state.Persisted && config.Enabled,
		Model:    config.Model,
		CLIFound: synthesisCLIFound,
	}
	if !state.Valid {
		snapshot.Synthesis.Error = displayError(userHome, state.Error)
	} else if snapshot.Synthesis.Enabled && snapshot.piSynthesisUnsupported {
		snapshot.Synthesis.Reason = "Pi synthesis is unavailable on this platform."
	} else if snapshot.Synthesis.Enabled && snapshot.grokSynthesisUnsupported {
		snapshot.Synthesis.Reason = "Grok synthesis is supported only on macOS and Windows."
	} else if snapshot.Synthesis.Enabled && !synthesisCLIFound {
		if config.Backend == settings.BackendPi {
			snapshot.Synthesis.Reason = piCLIMissingReason(runtime.GOOS) + "."
		} else {
			snapshot.Synthesis.Reason = fmt.Sprintf("%s CLI is not on PATH.", synthesisCLI)
		}
	}
	snapshot.Checks = derive(snapshot)
	return snapshot
}

func platformSnapshot(ctx context.Context, terminal string) Platform {
	supported := runtime.GOOS == "darwin"
	if runtime.GOOS == "windows" {
		supported = terminalAvailable(ctx, terminal)
	}
	return Platform{
		OS:                      runtime.GOOS,
		Arch:                    runtime.GOARCH,
		TerminalLaunchSupported: supported,
	}
}

func collectSource(
	ctx context.Context,
	userHome string,
	health collector.SourceHealth,
	includeVersion bool,
) Source {
	root := health.Root
	if health.Agent == vendors.AgentAgy && root == "" {
		root = agyRoot(userHome)
	}
	source := Source{
		Agent:        health.Agent,
		Label:        sourceLabel(health.Agent),
		Root:         displayPath(userHome, root),
		State:        SourceUnreadable,
		Entries:      health.Entries,
		Sessions:     health.Sessions,
		Skipped:      []SkippedPath{},
		SkippedTotal: health.SkippedTotal,
		CLI:          CLI{Name: health.Agent},
	}
	if health.Agent == "cursor" {
		source.CLI.Name = settings.CursorExecutable()
		source.IDE = &CLI{Name: "cursor"}
	}
	switch {
	case health.Err != nil:
		source.Error = displayError(userHome, health.Err.Error())
	case health.Missing:
		source.State = SourceMissing
	case health.Entries == 0 && health.SkippedTotal > 0:
		source.Error = fmt.Sprintf("source skipped %d unreadable entries", health.SkippedTotal)
		if len(health.Skipped) > 0 {
			source.Error += "; first failure: " + health.Skipped[0].Error
		}
		source.Error = displayError(userHome, source.Error)
	case health.Entries == 0:
		source.State = SourceEmpty
	default:
		source.State = SourceOK
	}
	for _, skipped := range health.Skipped {
		source.Skipped = append(source.Skipped, SkippedPath{
			Path:  displayPath(userHome, skipped.Path),
			Error: displayError(userHome, skipped.Error),
		})
	}
	if source.IDE != nil {
		if path := cursorIDEExecutable(userHome); path != "" {
			source.IDE.Found = true
			source.IDE.Path = displayPath(userHome, path)
			if includeVersion {
				source.IDE.Version = commandVersion(ctx, path)
			}
		}
	} else if path, err := sourceExecutable(health.Agent); err == nil {
		source.CLI.Found = true
		source.CLI.Path = displayPath(userHome, path)
		if includeVersion || health.Agent == "pi" {
			source.CLI.Version = commandVersion(ctx, path)
		}
	}
	if source.IDE != nil {
		if path := launch.CursorCLIExecutable(userHome); path != "" {
			source.CLI.Found = true
			source.CLI.Path = displayPath(userHome, path)
			if includeVersion {
				source.CLI.Version = commandVersion(ctx, path)
			}
		}
	}
	return source
}

func sourceExecutable(agent string) (string, error) {
	if agent == vendors.AgentPi {
		return vendors.PiExecutable()
	}
	if agent == vendors.AgentGrok {
		if path := launch.GrokExecutable(); path != "" {
			return path, nil
		}
	}
	return exec.LookPath(agent)
}

func cursorIDEExecutable(home string) string {
	return launch.CursorExecutable(home)
}

func sourceLabel(agent string) string {
	if agent == vendors.AgentAgy {
		return "Antigravity"
	}
	if agent == "pi" {
		return "Pi"
	}
	if agent == "claude" {
		return "Claude Code"
	}
	if agent == "codex" {
		return "Codex"
	}
	if agent == "opencode" {
		return "OpenCode"
	}
	if agent == "cursor" {
		return "Cursor"
	}
	if agent == "grok" {
		return "Grok"
	}
	return agent
}

func agyRoot(home string) string {
	if override := strings.TrimSpace(os.Getenv("AGY_HOME")); override != "" {
		return filepath.Clean(override)
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".gemini", "antigravity-cli")
}

func probeStorage(home string) Storage {
	storage := Storage{Home: home}
	if err := os.MkdirAll(home, 0o700); err != nil {
		storage.Error = err.Error()
		return storage
	}
	probe, err := os.CreateTemp(home, ".diagnostics-*")
	if err != nil {
		storage.Error = err.Error()
		return storage
	}
	probePath := probe.Name()
	closeErr := probe.Close()
	removeErr := os.Remove(probePath)
	if err := errors.Join(closeErr, removeErr); err != nil {
		storage.Error = err.Error()
		return storage
	}
	storage.Writable = true
	return storage
}
