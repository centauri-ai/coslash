// Command coslash-sandbox uploads coding-agent sessions from a short-lived
// sandbox to its owner's coSlash Hub, and exports them for a launcher.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/centauri-ai/coslash/collector/internal/sandboxexport"
	"github.com/centauri-ai/coslash/collector/internal/sandboxrun"
)

var version = "development"

const usage = `usage:
  coslash-sandbox start --hub URL --code CODE [--agent AGENT] [--workspace DIR] [--home DIR] [--interval 60s] [--stream=false]
  coslash-sandbox flush [--final] [--timeout 2m]
  coslash-sandbox status
  coslash-sandbox export --run-id UUID --agent AGENT --workspace DIR --output DIR

start, flush and status take --state DIR (default $XDG_STATE_HOME/coslash-sandbox).`

// agents are the agent IDs whose Linux stores Local can read.
var agents = []string{"agy", "claude", "codex", "cursor", "grok", "opencode", "pi"}

func main() {
	log.SetOutput(io.Discard)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	switch args[0] {
	case "export":
		return runExport(ctx, args[1:], stdout, stderr)
	case "start":
		return runStart(ctx, args[1:], stdout, stderr)
	case "stream":
		return runStream(ctx, args[1:], stdout, stderr)
	case "flush":
		return runFlush(ctx, args[1:], stdout, stderr)
	case "status":
		return runStatus(args[1:], stdout, stderr)
	case "--version", "version":
		fmt.Fprintln(stdout, "coslash-sandbox", version)
		return 0
	}
	fmt.Fprintln(stderr, usage)
	return 2
}

func fail(stderr io.Writer, err error) int {
	fmt.Fprintln(stderr, "coslash-sandbox:", err)
	return 1
}

func stateFlag(flags *flag.FlagSet) *string {
	return flags.String("state", "", "private directory for the run's state (default $XDG_STATE_HOME/coslash-sandbox)")
}

func resolveState(value string) (string, error) {
	if value == "" {
		return sandboxrun.DefaultStateDir()
	}
	return filepath.Abs(value)
}

func runStart(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("start", flag.ContinueOnError)
	flags.SetOutput(stderr)
	hub := flags.String("hub", "", "Hub origin, for example https://hub.coslash.io")
	code := flags.String("code", "", "single-use enrollment code from coslash_enroll_sandbox (or COSLASH_SANDBOX_CODE)")
	agent := flags.String("agent", "", "agent whose sessions to upload (default: the agent the run was enrolled for)")
	workspace := flags.String("workspace", "", "only sessions started inside this directory upload (default: current directory)")
	home := flags.String("home", "", "home directory that holds the agent's store, such as /workspace for /workspace/.codex")
	interval := flags.Duration("interval", time.Minute, "time between uploads while the agent runs (15s to 10m)")
	stream := flags.Bool("stream", true, "keep uploading in the background until the run ends")
	stateValue := stateFlag(flags)
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || *interval < 15*time.Second || *interval > 10*time.Minute {
		return 2
	}
	if *code == "" {
		*code = os.Getenv("COSLASH_SANDBOX_CODE")
	}
	stateDir, err := resolveState(*stateValue)
	if err != nil {
		return fail(stderr, err)
	}
	if existing, err := sandboxrun.LoadState(stateDir); err == nil && !existing.Ended && time.Now().Before(existing.ExpiresAt) {
		return fail(stderr, fmt.Errorf("run %s is already active in %s; run flush --final first", existing.RunID, stateDir))
	}
	hubURL, err := sandboxrun.ParseHub(*hub)
	if err != nil {
		return fail(stderr, err)
	}
	if !sandboxrun.ValidCode(*code) {
		return fail(stderr, errors.New("pass the enrollment code with --code csl_ec_… (or COSLASH_SANDBOX_CODE)"))
	}
	if *workspace == "" {
		if *workspace, err = os.Getwd(); err != nil {
			return fail(stderr, err)
		}
	}
	if *workspace, err = filepath.Abs(*workspace); err != nil {
		return fail(stderr, err)
	}
	if info, err := os.Stat(*workspace); err != nil || !info.IsDir() {
		return fail(stderr, errors.New("workspace must be an existing directory"))
	}

	claim, err := sandboxrun.ClaimRun(ctx, &http.Client{Timeout: 30 * time.Second}, hubURL, *code)
	if err != nil {
		return fail(stderr, err)
	}
	switch {
	case *agent == "":
		*agent = claim.Agent
	case claim.Agent != "" && *agent != claim.Agent:
		return fail(stderr, fmt.Errorf("this run was enrolled for %s, not %s", claim.Agent, *agent))
	}
	if !slices.Contains(agents, *agent) {
		return fail(stderr, fmt.Errorf("pass --agent, one of %s", strings.Join(agents, ", ")))
	}
	effectiveHome, warning := storeHome(*agent, *home)
	if warning != "" {
		fmt.Fprintln(stderr, "coslash-sandbox:", warning)
	}
	state := &sandboxrun.State{Hub: hubURL.String(), RunID: claim.RunID, Credential: claim.Credential, ExpiresAt: claim.ExpiresAt,
		Agent: *agent, Workspace: *workspace, Home: effectiveHome, Uploaded: map[string]string{}, Finalizing: map[string]sandboxrun.Pending{}}
	if err := state.Save(stateDir); err != nil {
		return fail(stderr, fmt.Errorf("save run state: %w", err))
	}
	_ = os.WriteFile(filepath.Join(stateDir, "interval"), []byte(interval.String()), 0o600)

	pid := 0
	if *stream {
		if pid, err = startStreamer(stateDir); err != nil {
			return fail(stderr, fmt.Errorf("start background upload: %w", err))
		}
		_ = os.WriteFile(filepath.Join(stateDir, "stream.pid"), []byte(strconv.Itoa(pid)), 0o600)
	}
	_ = json.NewEncoder(stdout).Encode(struct {
		RunID     string    `json:"runId"`
		Agent     string    `json:"agent"`
		ExpiresAt time.Time `json:"expiresAt"`
		Workspace string    `json:"workspace"`
		Home      string    `json:"home,omitempty"`
		State     string    `json:"state"`
		Streaming bool      `json:"streaming"`
		Next      string    `json:"next"`
	}{claim.RunID, *agent, claim.ExpiresAt, *workspace, effectiveHome, stateDir, pid > 0,
		"run `coslash-sandbox flush --final` before the sandbox ends"})
	return 0
}

// storeHome returns the home directory the agent's store lives under. Local
// reads ~/.codex and ~/.claude, so a CODEX_HOME or CLAUDE_CONFIG_DIR that
// names such a directory moves the effective home to its parent.
func storeHome(agent, explicit string) (string, string) {
	if explicit != "" {
		abs, err := filepath.Abs(explicit)
		if err != nil {
			return "", "ignoring --home: " + err.Error()
		}
		return abs, ""
	}
	var variable, dirName string
	switch agent {
	case "codex":
		variable, dirName = "CODEX_HOME", ".codex"
	case "claude":
		variable, dirName = "CLAUDE_CONFIG_DIR", ".claude"
	default:
		return "", ""
	}
	value := os.Getenv(variable)
	if value == "" {
		return "", ""
	}
	clean := filepath.Clean(value)
	if filepath.Base(clean) != dirName || !filepath.IsAbs(clean) {
		return "", fmt.Sprintf("%s=%s is not a %s directory; pass --home so the store can be found", variable, value, dirName)
	}
	return filepath.Dir(clean), ""
}

// useHome points store discovery at the run's effective home.
func useHome(state *sandboxrun.State) {
	if state.Home != "" {
		os.Setenv("HOME", state.Home)
		os.Setenv("USERPROFILE", state.Home)
	}
}

// Tests replace these to simulate export skips and to retry quickly.
var (
	exportSessions func(context.Context, sandboxexport.Options) (sandboxexport.Index, error)
	retryDelay     time.Duration
)

func runner(stateDir string, state *sandboxrun.State) *sandboxrun.Runner {
	return &sandboxrun.Runner{Dir: stateDir, State: state, HTTP: &http.Client{Timeout: 2 * time.Minute}, Version: version,
		Export: exportSessions, RetryDelay: retryDelay}
}

// runStream is the background loop start launches. It uploads once per
// interval until the run expires, its credential is rejected, or it is told
// to stop. It writes one JSON line per pass and never prints the credential.
func runStream(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("stream", flag.ContinueOnError)
	flags.SetOutput(stderr)
	stateValue := stateFlag(flags)
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return 2
	}
	stateDir, err := resolveState(*stateValue)
	if err != nil {
		return fail(stderr, err)
	}
	release, acquired, err := holdStreamLock(stateDir)
	if err != nil {
		return fail(stderr, err)
	}
	if !acquired {
		return fail(stderr, errors.New("another streamer is already uploading this run"))
	}
	defer release()
	interval := time.Minute
	if data, err := os.ReadFile(filepath.Join(stateDir, "interval")); err == nil {
		if parsed, err := time.ParseDuration(strings.TrimSpace(string(data))); err == nil && parsed >= 15*time.Second {
			interval = parsed
		}
	}
	encoder := json.NewEncoder(stdout)
	for {
		state, err := sandboxrun.LoadState(stateDir)
		if err != nil {
			return fail(stderr, err)
		}
		if state.Ended || !time.Now().Before(state.ExpiresAt) {
			return 0
		}
		useHome(state)
		report, err := pass(ctx, stateDir, state)
		line := struct {
			At time.Time `json:"at"`
			sandboxrun.Report
			Error string `json:"error,omitempty"`
		}{At: time.Now().UTC(), Report: report}
		if err != nil {
			line.Error = err.Error()
		}
		_ = encoder.Encode(line)
		if errors.Is(err, sandboxrun.ErrCredentialRejected) {
			if err := endLocally(ctx, stateDir); err != nil {
				return fail(stderr, err)
			}
			return 1
		}
		wait := min(interval, time.Until(state.ExpiresAt))
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(wait):
		}
	}
}

// endLocally forgets a run's credential after Hub rejected it, so status
// shows the run ended and no later command tries the credential again.
func endLocally(ctx context.Context, stateDir string) error {
	unlock, err := lockRun(ctx, stateDir)
	if err != nil {
		return err
	}
	defer unlock()
	state, err := sandboxrun.LoadState(stateDir)
	if err != nil {
		return err
	}
	return state.End(stateDir)
}

func pass(ctx context.Context, stateDir string, state *sandboxrun.State) (sandboxrun.Report, error) {
	unlock, err := lockRun(ctx, stateDir)
	if err != nil {
		return sandboxrun.Report{}, err
	}
	defer unlock()
	// Reload under the lock: flush may have changed the run meanwhile.
	fresh, err := sandboxrun.LoadState(stateDir)
	if err != nil {
		return sandboxrun.Report{}, err
	}
	*state = *fresh
	return runner(stateDir, state).Pass(ctx)
}

// runFlush uploads everything now and waits until Hub has published it.
// With --final it first stops the background upload. Once Hub has every
// session that could be exported, it ends the run on Hub and deletes the
// run credential. Sessions the export skipped or left out by a limit do not
// keep the run open: they are reported, and the exit status is 3.
func runFlush(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("flush", flag.ContinueOnError)
	flags.SetOutput(stderr)
	final := flags.Bool("final", false, "stop background upload and end the run once everything is in Hub")
	timeout := flags.Duration("timeout", 2*time.Minute, "how long to wait for Hub to publish (at most 10m)")
	stateValue := stateFlag(flags)
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || *timeout <= 0 || *timeout > 10*time.Minute {
		return 2
	}
	stateDir, err := resolveState(*stateValue)
	if err != nil {
		return fail(stderr, err)
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	state, err := sandboxrun.LoadState(stateDir)
	if err != nil {
		return fail(stderr, err)
	}
	if *final {
		if err := stopStreamer(ctx, stateDir, readPID(stateDir)); err != nil {
			return fail(stderr, err)
		}
	}
	useHome(state)
	report, err := pass(ctx, stateDir, state)
	if errors.Is(err, sandboxrun.ErrCredentialRejected) {
		if endErr := endLocally(context.WithoutCancel(ctx), stateDir); endErr != nil {
			return fail(stderr, errors.Join(err, endErr))
		}
	}
	if err != nil {
		return fail(stderr, err)
	}
	waited, err := runner(stateDir, state).Wait(ctx, 2*time.Second)
	if errors.Is(err, sandboxrun.ErrCredentialRejected) {
		if endErr := endLocally(context.WithoutCancel(ctx), stateDir); endErr != nil {
			return fail(stderr, errors.Join(err, endErr))
		}
	}
	if err != nil {
		return fail(stderr, err)
	}
	report.Failed += waited.Failed
	report.Finalizing = len(state.Finalizing)
	report.Accepted = len(state.Uploaded)
	if waited.Problem != "" {
		report.Problem = waited.Problem
	}
	// Complete means Hub has every session the export produced. Skips and
	// limits are local and another flush cannot fix them.
	complete := report.Failed == 0 && report.Finalizing == 0
	if *final && complete {
		if err := runner(stateDir, state).End(ctx); err != nil {
			return fail(stderr, fmt.Errorf("Hub has every session, but the run could not be ended; run flush --final again: %w", err))
		}
		if err := state.End(stateDir); err != nil {
			return fail(stderr, err)
		}
	}
	_ = json.NewEncoder(stdout).Encode(struct {
		sandboxrun.Report
		Complete bool `json:"complete"`
		Ended    bool `json:"ended"`
	}{report, complete, state.Ended})
	if !complete || report.Skipped > 0 || report.Limited {
		return 3
	}
	return 0
}

func readPID(stateDir string) int {
	data, err := os.ReadFile(filepath.Join(stateDir, "stream.pid"))
	if err != nil {
		return 0
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	return pid
}

func runStatus(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("status", flag.ContinueOnError)
	flags.SetOutput(stderr)
	stateValue := stateFlag(flags)
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return 2
	}
	stateDir, err := resolveState(*stateValue)
	if err != nil {
		return fail(stderr, err)
	}
	state, err := sandboxrun.LoadState(stateDir)
	if err != nil {
		return fail(stderr, err)
	}
	_ = json.NewEncoder(stdout).Encode(struct {
		RunID      string    `json:"runId"`
		Hub        string    `json:"hub"`
		Agent      string    `json:"agent"`
		ExpiresAt  time.Time `json:"expiresAt"`
		Streaming  bool      `json:"streaming"`
		Accepted   int       `json:"accepted"`
		Finalizing int       `json:"finalizing"`
		Ended      bool      `json:"ended"`
	}{state.RunID, state.Hub, state.Agent, state.ExpiresAt, streaming(stateDir), len(state.Uploaded), len(state.Finalizing), state.Ended})
	return 0
}

func runExport(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("export", flag.ContinueOnError)
	flags.SetOutput(stderr)
	opts := sandboxexport.Options{Version: version}
	flags.StringVar(&opts.RunID, "run-id", "", "Hub or launcher run UUID")
	flags.StringVar(&opts.Agent, "agent", "", "coSlash agent identifier")
	flags.StringVar(&opts.Workspace, "workspace", "", "approved workspace's absolute path")
	flags.StringVar(&opts.Output, "output", "", "new directory for curated artifacts and manifest")
	timeout := flags.Duration("timeout", 30*time.Second, "maximum time to collect and publish local output")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || *timeout <= 0 || *timeout > 2*time.Minute {
		return 2
	}

	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	index, err := sandboxexport.Export(ctx, opts)
	if err != nil {
		return fail(stderr, err)
	}
	report := struct {
		Exported int  `json:"exported"`
		Skipped  int  `json:"skipped"`
		Excluded int  `json:"excluded"`
		Limited  bool `json:"limited"`
	}{len(index.Families), index.Skipped, index.Excluded, index.Limited}
	if err := json.NewEncoder(stdout).Encode(report); err != nil {
		return 1
	}
	if index.Skipped > 0 || index.Limited {
		return 3
	}
	return 0
}
