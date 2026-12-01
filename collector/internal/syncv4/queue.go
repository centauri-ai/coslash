package syncv4

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/centauri-ai/coslash/collector/internal/atomicfile"
	"github.com/centauri-ai/coslash/collector/internal/hubclient"
	"github.com/centauri-ai/coslash/collector/internal/sessionbackupproducer"
	"github.com/centauri-ai/coslash/collector/internal/settings"
)

const (
	recentWindow     = 72 * time.Hour
	capRetryInterval = 20 * time.Second
	capMaxAttempts   = 3
)

type Entry struct {
	LocationCWD string `json:"locationCwd,omitempty"`

	ListedLocationVersion    int64 `json:"listedLocationVersion,omitempty"`
	AttemptedLocationVersion int64 `json:"attemptedLocationVersion,omitempty"`

	Key                  string                          `json:"key"`
	Selection            sessionbackupproducer.Selection `json:"selection"`
	Session              hubclient.V4Session             `json:"session"`
	Activity             int64                           `json:"activity"`
	SyncedActivity       int64                           `json:"syncedActivity"`
	SourceRevision       string                          `json:"sourceRevision,omitempty"`
	SyncedSourceRevision string                          `json:"syncedSourceRevision,omitempty"`
	Recent               bool                            `json:"recent"`
	CatchUpPlanVersion   int64                           `json:"catchUpPlanVersion,omitempty"`
	ChangedPlanVersion   int64                           `json:"changedPlanVersion,omitempty"`
	ContentBytes         int64                           `json:"contentBytes,omitempty"`
	Live                 bool                            `json:"live,omitempty"`
	ChangedAt            int64                           `json:"changedAt,omitempty"`
	LastSentAt           int64                           `json:"lastSentAt,omitempty"`
	Frozen               *frozenCapture                  `json:"frozen,omitempty"`
	CapAttempts          int                             `json:"capAttempts,omitempty"`
	CapRetryAt           int64                           `json:"capRetryAt,omitempty"`
	CapQuiet             bool                            `json:"capQuiet,omitempty"`
	Listed               bool                            `json:"listed,omitempty"`
	ListRejected         bool                            `json:"listRejected,omitempty"`
	Priority             bool                            `json:"priority,omitempty"`
	BundleID             string                          `json:"bundleId,omitempty"`
	ContentSHA256        string                          `json:"contentSha256,omitempty"`
	Manifest             *hubclient.V4Manifest           `json:"manifest,omitempty"`
	UploadID             string                          `json:"uploadId,omitempty"`
	SessionID            string                          `json:"sessionId,omitempty"`
	RevisionID           string                          `json:"revisionId,omitempty"`
	FailureCode          string                          `json:"failureCode,omitempty"`
	Attempt              int                             `json:"attempt,omitempty"`
	BackoffAttempt       int                             `json:"backoffAttempt,omitempty"`
	RetryAt              time.Time                       `json:"retryAt,omitempty"`
	Excluded             bool                            `json:"excluded,omitempty"`
	ServerLeftOut        bool                            `json:"serverLeftOut,omitempty"`
	// ParkedVersion is the Local version that recorded a failure that would
	// repeat for the same source. The entry is not retried until its source
	// changes, the Hub asks for a retry, or Local runs a different version.
	ParkedVersion string `json:"parkedVersion,omitempty"`
	// LoggedFailure is the Hub log code and Hub session ID last logged for
	// this entry, so a failure that repeats on every pass or every source
	// change is logged once. A completed sync or a Hub retry clears it.
	LoggedFailure string `json:"loggedFailure,omitempty"`
	// SourceBlocked retains a verified capture until discovery can hash its source again.
	SourceBlocked bool   `json:"sourceBlocked,omitempty"`
	SourceEpoch   uint64 `json:"sourceEpoch,omitempty"`
}

type frozenCapture struct {
	Activity       int64               `json:"activity"`
	SourceRevision string              `json:"sourceRevision,omitempty"`
	Session        hubclient.V4Session `json:"session"`
	Current        *frozenCurrent      `json:"current,omitempty"`
}

type frozenCurrent struct {
	Activity       int64               `json:"activity"`
	SourceRevision string              `json:"sourceRevision,omitempty"`
	Session        hubclient.V4Session `json:"session"`
}

func uploadEntry(entry Entry) Entry {
	if f := entry.Frozen; f != nil {
		entry.Activity, entry.SourceRevision, entry.Session = f.Activity, f.SourceRevision, f.Session
	}
	return entry
}

type state struct {
	Version              int                `json:"version"`
	ScaleVersion         int                `json:"scaleVersion,omitempty"`
	InstallID            string             `json:"installId"`
	CapUnstable          int64              `json:"cap_unstable,omitempty"`
	Binding              string             `json:"binding,omitempty"`
	Entries              []Entry            `json:"entries"`
	ConfigVersion        int64              `json:"configVersion,omitempty"`
	Config               hubclient.V4Config `json:"config"`
	PlanStartedAt        int64              `json:"planStartedAt,omitempty"`
	CatchUpFrozenVersion int64              `json:"catchUpFrozenVersion,omitempty"`
	LiveOnlyPlanVersion  int64              `json:"liveOnlyPlanVersion,omitempty"`
	NextCheckInSeconds   int                `json:"nextCheckInSeconds,omitempty"`
	IdleListRetryUntil   time.Time          `json:"idleListRetryUntil,omitempty"`
	LastCheckInAtMs      int64              `json:"lastCheckInAtMs,omitempty"`
	LastCheckInResult    string             `json:"lastCheckInResult,omitempty"`
	LastHubFailure       *HubContactFailure `json:"lastHubFailure,omitempty"`
	Phase                string             `json:"phase,omitempty"`
	RateBytesSec         float64            `json:"rateBytesSec,omitempty"`
	RateSamples          int                `json:"rateSamples,omitempty"`
	Rates                []RateSample       `json:"rates,omitempty"`
	LastProgressAt       int64              `json:"lastProgressAt,omitempty"`
	HistoryCursorAt      int64              `json:"historyCursorAt,omitempty"`
	// PolicyKnown records that Config came from a Hub check-in, including
	// the owner's version-0 default policy.
	PolicyKnown            bool            `json:"policyKnown,omitempty"`
	PolicyBlocked          bool            `json:"policyBlocked,omitempty"`
	MinVersion             string          `json:"minVersion,omitempty"`
	RecommendedVersion     string          `json:"recommendedVersion,omitempty"`
	RecommendedDownloadURL string          `json:"recommendedDownloadUrl,omitempty"`
	UpdateRequired         bool            `json:"updateRequired,omitempty"`
	RecommendedUpdate      bool            `json:"recommendedUpdate,omitempty"`
	Update                 *UpdateAttempt  `json:"updateAttempt,omitempty"`
	Commands               []commandRecord `json:"commands,omitempty"`
	// DiscardBundles are prepared bundles no entry refers to any more. The
	// runner deletes them at the start of its next pass.
	DiscardBundles []string `json:"discardBundles,omitempty"`
	// Log holds sync log lines the Hub has not acknowledged, oldest first.
	Log    []LogLine `json:"log,omitempty"`
	LogSeq int64     `json:"logSeq,omitempty"`
	// Inventory is the last stat-only inventory; it is reported once the
	// Hub has advertised scale-import/v1 in HubCapabilities.
	Inventory       *hubclient.DeviceInventory `json:"inventory,omitempty"`
	HubCapabilities []string                   `json:"hubCapabilities,omitempty"`
}

type commandRecord struct {
	ID     string                    `json:"id"`
	Result hubclient.V4CommandResult `json:"result"`
	At     time.Time                 `json:"at,omitempty"`
}

type Queue struct {
	mu                    sync.Mutex
	updateWake            chan struct{}
	completionWake        chan struct{}
	path                  string
	state                 state
	activeSince           time.Time
	currentKey            string
	currentBytesDone      int64
	currentBytesTotal     int64
	diagnosticsRoots      map[string]string
	diagnosticsAccount    func() hubclient.DiagnosticsAccount
	diagnosticsAdvertised bool
	// held names started commands that are still waiting on work, such as a
	// retry waiting on its session's upload. It lives in memory only, so a
	// restart reports them as execution_interrupted.
	held                    map[string]bool
	deferredLocationListing bool
}

func Open(root string) (*Queue, error) {
	if root == "" {
		root = filepath.Join(settings.Home(), "sync-v4")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	if err := protectQueueDirectory(root); err != nil {
		return nil, err
	}
	q := &Queue{path: filepath.Join(root, "queue.json"), updateWake: make(chan struct{}, 1), completionWake: make(chan struct{}, 1)}
	data, err := readQueueFile(q.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil && len(data) == 0 {
		return nil, errors.New("empty v4 queue")
	}
	if len(data) != 0 {
		if err := json.Unmarshal(data, &q.state); err != nil || q.state.Version != 1 || q.state.InstallID == "" {
			return nil, errors.New("invalid v4 queue")
		}
		if q.state.Inventory != nil && !storedInventoryHasD60(data) {
			q.state.Inventory = nil
		}
		for i := range q.state.Commands {
			command := &q.state.Commands[i]
			if command.Result.Result == "in_progress" {
				command.Result = hubclient.V4CommandResult{CommandID: command.ID, Result: "failed", Error: "execution_interrupted"}
			}
		}
		// Reconcile post-start non-catch-up selections; frozen catch-up membership has its own marker.
		for i := range q.state.Entries {
			entry := &q.state.Entries[i]
			if f := entry.Frozen; f != nil && f.Current != nil {
				entry.Activity, entry.SourceRevision, entry.Session = f.Current.Activity, f.Current.SourceRevision, f.Current.Session
				f.Current = nil
			}
			if plan := q.state.Config.ImportPlan; plan != nil {
				if entry.Listed && !isCatchUpEntry(*entry, *plan) && q.state.PlanStartedAt > 0 && entry.Activity >= q.state.PlanStartedAt {
					entry.ChangedPlanVersion = plan.Version
				}
			}
			q.state.Entries[i].Listed = false
		}
		q.pruneCommands(time.Now())
		if err := q.save(); err != nil {
			return nil, err
		}
		return q, nil
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	q.state = state{Version: 1, InstallID: fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])}
	if err := q.save(); err != nil {
		return nil, err
	}
	return q, nil
}

// SetActiveSince sets the live-update boundary for the current process.
func (q *Queue) SetActiveSince(at time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.activeSince = at
}

func (q *Queue) ActiveSince() time.Time {
	q.mu.Lock()
	defer q.mu.Unlock()
	planStartedAt := time.Time{}
	if q.state.PlanStartedAt > 0 {
		planStartedAt = time.UnixMilli(q.state.PlanStartedAt)
	}
	return q.activeSinceLocked(planStartedAt)
}

func (q *Queue) activeSinceLocked(planStartedAt time.Time) time.Time {
	if !q.activeSince.IsZero() {
		return q.activeSince
	}
	return planStartedAt
}

func storedInventoryHasD60(data []byte) bool {
	var persisted struct {
		Inventory *struct {
			Windows map[string]json.RawMessage `json:"windows"`
		} `json:"inventory"`
	}
	if err := json.Unmarshal(data, &persisted); err != nil || persisted.Inventory == nil {
		return false
	}
	_, ok := persisted.Inventory.Windows["d60"]
	return ok
}

func (q *Queue) InstallID() string { q.mu.Lock(); defer q.mu.Unlock(); return q.state.InstallID }

func (q *Queue) Rebind(binding string) error {
	if len(binding) != 64 {
		return errors.New("invalid v4 binding")
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.state.Binding == binding {
		return nil
	}
	prior := q.state
	prior.Entries = append([]Entry(nil), q.state.Entries...)
	priorDiagnostics := q.diagnosticsAdvertised
	q.diagnosticsAdvertised = false
	q.state.HubCapabilities = nil
	if q.state.Binding != "" {
		for i := range q.state.Entries {
			entry := &q.state.Entries[i]
			q.abandon(entry.BundleID)
			entry.ParkedVersion, entry.LoggedFailure = "", ""
			entry.SourceBlocked = false
			entry.SyncedActivity, entry.SyncedSourceRevision = 0, ""
			entry.BundleID, entry.ContentSHA256, entry.UploadID, entry.SessionID, entry.RevisionID, entry.FailureCode = "", "", "", "", "", ""
			entry.ListedLocationVersion = 0
			entry.AttemptedLocationVersion = 0
			entry.Listed, entry.ListRejected, entry.ServerLeftOut = false, false, false
			entry.Manifest, entry.Attempt = nil, 0
			entry.Frozen, entry.LastSentAt = nil, 0
			entry.CapAttempts, entry.CapRetryAt, entry.CapQuiet = 0, 0, false
			entry.BackoffAttempt, entry.RetryAt = 0, time.Time{}
		}
		q.state.ConfigVersion, q.state.PolicyKnown, q.state.PolicyBlocked = 0, false, false
		q.state.IdleListRetryUntil = time.Time{}
		q.deferredLocationListing = false
		q.state.LastCheckInAtMs, q.state.LastCheckInResult, q.state.LastHubFailure = 0, "", nil
		q.state.Config = hubclient.V4Config{}
		q.state.PlanStartedAt, q.state.Phase = 0, ""
		q.state.LiveOnlyPlanVersion = 0
		q.state.Commands = nil
		q.state.Update = nil
		// Unsent lines name the previous binding's sessions.
		q.state.Log = nil
		q.state.MinVersion, q.state.RecommendedVersion, q.state.RecommendedDownloadURL = "", "", ""
		q.state.UpdateRequired, q.state.RecommendedUpdate = false, false
	}
	q.state.Binding = binding
	if err := q.save(); err != nil {
		q.state = prior
		q.diagnosticsAdvertised = priorDiagnostics
		return err
	}
	return nil
}

func (q *Queue) Policy() (int64, hubclient.V4Config, string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.state.ConfigVersion, q.state.Config, q.state.MinVersion
}

func (q *Queue) PolicyBlocked() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.state.PolicyBlocked
}

func (q *Queue) RecordCheckIn(at time.Time, result string) error {
	if at.IsZero() {
		at = time.Now()
	}
	result = safeCheckInResult(result)
	q.mu.Lock()
	defer q.mu.Unlock()
	previousAt, previousResult := q.state.LastCheckInAtMs, q.state.LastCheckInResult
	q.state.LastCheckInAtMs, q.state.LastCheckInResult = at.UnixMilli(), result
	if err := q.save(); err != nil {
		q.state.LastCheckInAtMs, q.state.LastCheckInResult = previousAt, previousResult
		return err
	}
	return nil
}

// RecordHubContact updates the consecutive failed-contact streak. It reports
// whether the cause changed so callers can log transitions without repeating
// a line on every retry.
func (q *Queue) RecordHubContact(at time.Time, err error) (bool, error) {
	if at.IsZero() {
		at = time.Now()
	}
	var failure hubclient.HubFailure
	if err != nil {
		var ok bool
		failure, ok = hubclient.ClassifyHubFailure(err)
		if !ok {
			return false, nil
		}
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	previous := q.state.LastHubFailure
	changed := false
	if err == nil {
		if previous == nil {
			return false, nil
		}
		q.state.LastHubFailure = nil
		changed = true
	} else if previous != nil && previous.Cause == failure.Cause {
		updated := *previous
		if updated.Attempts < int(^uint(0)>>1) {
			updated.Attempts++
		}
		updated.RawError = failure.RawError
		q.state.LastHubFailure = &updated
	} else {
		q.state.LastHubFailure = &HubContactFailure{
			Cause: failure.Cause, SinceMs: at.UTC().UnixMilli(), Attempts: 1, RawError: failure.RawError,
		}
		changed = true
	}
	if saveErr := q.save(); saveErr != nil {
		q.state.LastHubFailure = previous
		return false, saveErr
	}
	if changed {
		if err == nil {
			log.Printf("Hub contact recovered: cause=ok")
		} else {
			log.Printf("Hub contact failed: cause=%s", failure.Cause)
		}
	}
	return changed, nil
}

func (q *Queue) LastHubFailure() *HubContactFailure {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.state.LastHubFailure == nil {
		return nil
	}
	failure := *q.state.LastHubFailure
	return &failure
}

func safeCheckInResult(value string) string {
	if value == "ok" || value == hubclient.FailureDNS || value == hubclient.FailureConnect || value == hubclient.FailureTLS ||
		value == hubclient.FailureProxy || value == hubclient.FailureHubUnavailable || value == hubclient.FailureRejected ||
		value == "hub_unreachable" || value == "consent_unavailable" || value == "paused" || value == "local_error" || value == "not_paired" {
		return value
	}
	for _, prefix := range []string{"hub:", "hub_rejected:"} {
		if strings.HasPrefix(value, prefix) {
			code := strings.TrimPrefix(value, prefix)
			if len(code) == 0 || len(code) > 64 {
				return "failed"
			}
			for _, char := range code {
				if !(char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '_' || char == '-') {
					return "failed"
				}
			}
			return prefix + code
		}
	}
	return "failed"
}

func (q *Queue) SetPolicyBlocked() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.state.PolicyBlocked {
		return nil
	}
	q.state.PolicyBlocked = true
	if err := q.save(); err != nil {
		q.state.PolicyBlocked = false
		return err
	}
	return nil
}

func (q *Queue) ApplyPolicy(result hubclient.V4CheckIn) error {
	return q.ApplyPolicyAt(result, time.Now())
}

func (q *Queue) ApplyPolicyAt(result hubclient.V4CheckIn, now time.Time) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	prior := q.state
	prior.Entries = append([]Entry(nil), q.state.Entries...)
	prior.DiscardBundles = append([]string(nil), q.state.DiscardBundles...)
	if result.ConfigVersion > q.state.ConfigVersion || !q.state.PolicyKnown {
		oldPlan := q.state.Config.ImportPlan
		refreshListings := result.Config.ImportPlan != nil &&
			(oldPlan == nil || oldPlan.Version != result.Config.ImportPlan.Version || q.state.PlanStartedAt == 0)
		completedBackfill := oldPlan != nil && oldPlan.Backfill && q.state.Phase == "complete" &&
			result.Config.ImportPlan != nil && !result.Config.ImportPlan.Backfill
		q.state.ConfigVersion = result.ConfigVersion
		q.state.Config = result.Config
		q.state.PolicyKnown = true
		q.state.PolicyBlocked = false
		q.state.IdleListRetryUntil = time.Time{}
		if result.Config.ImportPlan != nil {
			q.state.ScaleVersion = 1
			if oldPlan == nil || oldPlan.Version != result.Config.ImportPlan.Version || q.state.PlanStartedAt == 0 {
				q.state.PlanStartedAt = now.UnixMilli()
				q.state.Phase = "warm_start"
				q.state.CatchUpFrozenVersion = 0
				q.state.LiveOnlyPlanVersion = 0
				if completedBackfill {
					q.state.Phase = "complete"
					q.state.CatchUpFrozenVersion = result.Config.ImportPlan.Version
					q.state.LiveOnlyPlanVersion = result.Config.ImportPlan.Version
				}
				for i := range q.state.Entries {
					q.state.Entries[i].CatchUpPlanVersion = 0
					q.state.Entries[i].ChangedPlanVersion = 0
				}
			}
		}
		if result.Config.ImportPlan == nil {
			q.state.PlanStartedAt, q.state.Phase = 0, "awaiting_plan"
			q.state.CatchUpFrozenVersion = 0
			q.state.LiveOnlyPlanVersion = 0
		}
		for i := range q.state.Entries {
			entry := &q.state.Entries[i]
			if refreshListings {
				entry.Listed = false
			}
			entry.ServerLeftOut = false
			entry.ListRejected = false
			setExcluded(entry, leftOut(entry.Session, result.Config.LeaveOut))
			if entry.Excluded {
				q.exclude(entry)
			}
		}
	}
	if result.NextCheckInSeconds > 0 {
		q.state.NextCheckInSeconds = result.NextCheckInSeconds
	}
	q.state.MinVersion = result.MinVersion
	q.state.RecommendedVersion = result.RecommendedVersion
	q.state.RecommendedDownloadURL = result.RecommendedDownloadURL
	q.state.UpdateRequired = result.UpdateRequired
	q.state.RecommendedUpdate = result.RecommendedUpdate
	q.state.HubCapabilities = append([]string(nil), result.Capabilities...)
	if err := q.save(); err != nil {
		q.state = prior
		return err
	}
	q.diagnosticsAdvertised = slices.Contains(result.Capabilities, hubclient.CapabilityLocalDiagnostics)
	return nil
}

// HubAdvertises reports whether the last check-in response listed the
// capability.
func (q *Queue) HubAdvertises(capability string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return slices.Contains(q.state.HubCapabilities, capability)
}

// SetInventory records the latest stat-only inventory for check-in.
func (q *Queue) SetInventory(inventory hubclient.DeviceInventory) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	prior := q.state.Inventory
	q.state.Inventory = &inventory
	if err := q.save(); err != nil {
		q.state.Inventory = prior
		return err
	}
	return nil
}

// Inventory returns the recorded inventory, or nil before the first scan.
func (q *Queue) Inventory() *hubclient.DeviceInventory {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.state.Inventory == nil {
		return nil
	}
	inventory := *q.state.Inventory
	inventory.Agents = append([]hubclient.InventoryAgent(nil), inventory.Agents...)
	return &inventory
}

type UpdatePrompt struct {
	Available   bool   `json:"available"`
	Required    bool   `json:"required"`
	Version     string `json:"version,omitempty"`
	DownloadURL string `json:"downloadUrl,omitempty"`
}

func (q *Queue) UpdatePrompt() UpdatePrompt {
	q.mu.Lock()
	defer q.mu.Unlock()
	prompt := UpdatePrompt{Available: q.state.UpdateRequired || q.state.RecommendedUpdate,
		Required: q.state.UpdateRequired, Version: q.state.RecommendedVersion}
	if prompt.Required && prompt.Version == "" {
		prompt.Version = q.state.MinVersion
	}
	if parsed, err := url.Parse(q.state.RecommendedDownloadURL); err == nil && parsed.Scheme == "https" && parsed.Host != "" && parsed.User == nil {
		prompt.DownloadURL = parsed.String()
	}
	return prompt
}

func (q *Queue) Results() []hubclient.V4CommandResult {
	q.mu.Lock()
	defer q.mu.Unlock()
	results := make([]hubclient.V4CommandResult, 0, len(q.state.Commands))
	if update := q.state.Update; update != nil {
		result := hubclient.V4CommandResult{CommandID: update.ID, Result: "in_progress", Progress: &hubclient.V4CommandProgress{Stage: update.Stage}}
		if update.Stage == "failed" {
			result.Result, result.Error, result.Progress = "failed", update.Error, nil
		} else if update.HandoffReady {
			result.Result, result.Progress = "done", nil
		}
		results = append(results, result)
	}
	for _, item := range q.state.Commands {
		if item.Result.Result != "" && item.Result.Result != "in_progress" && !q.held[item.ID] {
			results = append(results, item.Result)
		}
	}
	if len(results) < 100 {
		for _, item := range q.state.Commands {
			if item.Result.Result == "in_progress" {
				results = append(results, item.Result)
				if len(results) == 100 {
					break
				}
			}
		}
	}
	if len(results) > 100 {
		results = results[:100]
	}
	return results
}

func (q *Queue) AcknowledgeResults(results []hubclient.V4CommandResult) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	prior := append([]commandRecord(nil), q.state.Commands...)
	acked := make(map[string]bool, len(results))
	for _, result := range results {
		acked[result.CommandID] = true
	}
	for i := range q.state.Commands {
		if acked[q.state.Commands[i].ID] && q.state.Commands[i].Result.Result != "in_progress" {
			q.state.Commands[i].Result = hubclient.V4CommandResult{}
		}
	}
	if err := q.save(); err != nil {
		q.state.Commands = prior
		return err
	}
	return nil
}

func (q *Queue) StartCommand(id string) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	prior := append([]commandRecord(nil), q.state.Commands...)
	q.pruneCommands(time.Now())
	for _, item := range q.state.Commands {
		if item.ID == id {
			return false, nil
		}
	}
	q.state.Commands = append(q.state.Commands, commandRecord{ID: id,
		Result: hubclient.V4CommandResult{CommandID: id, Result: "failed", Error: "execution_interrupted"}, At: time.Now()})
	q.pruneCommands(time.Now())
	if err := q.save(); err != nil {
		q.state.Commands = prior
		return false, err
	}
	return true, nil
}

// HoldCommand keeps a started command out of Results until FinishCommand
// records its outcome.
func (q *Queue) HoldCommand(id string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.held == nil {
		q.held = make(map[string]bool)
	}
	q.held[id] = true
}

func (q *Queue) FinishCommand(result hubclient.V4CommandResult) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := range q.state.Commands {
		if q.state.Commands[i].ID == result.CommandID {
			prior := q.state.Commands[i].Result
			q.state.Commands[i].Result = result
			if err := q.save(); err != nil {
				q.state.Commands[i].Result = prior
				return err
			}
			delete(q.held, result.CommandID)
			return nil
		}
	}
	return errors.New("v4 command was not started")
}

func (q *Queue) RetrySession(serverID string) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := range q.state.Entries {
		entry := &q.state.Entries[i]
		if entry.SessionID != serverID || entry.Excluded || entry.FailureCode == "session_deleted" {
			continue
		}
		prior := *entry
		priorHold := q.state.IdleListRetryUntil
		priorDiscards := slices.Clone(q.state.DiscardBundles)
		if entry.SourceBlocked {
			if entry.Frozen != nil {
				q.abandon(entry.BundleID)
				entry.BundleID, entry.ContentSHA256, entry.UploadID, entry.Manifest = "", "", "", nil
				entry.Frozen = nil
				entry.Attempt++
			}
			entry.Priority = true
			entry.FailureCode, entry.LoggedFailure = "", ""
			entry.BackoffAttempt, entry.RetryAt = 0, time.Time{}
			q.state.IdleListRetryUntil = time.Time{}
			if err := q.save(); err != nil {
				*entry = prior
				q.state.IdleListRetryUntil = priorHold
				q.state.DiscardBundles = priorDiscards
				return false, err
			}
			return true, nil
		}

		q.abandon(entry.BundleID)
		entry.ParkedVersion, entry.LoggedFailure = "", ""
		entry.Priority = true
		entry.SyncedActivity = 0
		entry.SyncedSourceRevision = ""
		entry.RevisionID = ""
		entry.FailureCode = ""
		entry.BundleID, entry.ContentSHA256, entry.UploadID = "", "", ""
		entry.Manifest = nil
		entry.Frozen = nil
		entry.Attempt++
		entry.BackoffAttempt, entry.RetryAt = 0, time.Time{}
		q.state.IdleListRetryUntil = time.Time{}
		if err := q.save(); err != nil {
			*entry = prior
			q.state.IdleListRetryUntil = priorHold
			q.state.DiscardBundles = priorDiscards
			return false, err
		}
		return true, nil
	}
	return false, nil
}

func (q *Queue) Entries() []Entry {
	q.mu.Lock()
	defer q.mu.Unlock()
	entries := append([]Entry(nil), q.state.Entries...)
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Priority != entries[j].Priority {
			return entries[i].Priority
		}
		if entries[i].Recent != entries[j].Recent {
			return entries[i].Recent
		}
		if entries[i].Activity != entries[j].Activity {
			return entries[i].Activity > entries[j].Activity
		}
		return entries[i].Key < entries[j].Key
	})
	return entries
}

// ForgetMissingSource drops only the matching local queue entry after a
// complete source-family lookup confirmed that its local files are gone.
// Removing the entry never requests deletion of its Hub session.
func (q *Queue) ForgetMissingSource(expected Entry) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i, stored := range q.state.Entries {
		if stored.Key != expected.Key {
			continue
		}
		if stored.Selection != expected.Selection || stored.Activity != expected.Activity ||
			stored.SourceRevision != expected.SourceRevision || stored.SourceEpoch != expected.SourceEpoch ||
			stored.Attempt != expected.Attempt || stored.BundleID != expected.BundleID || stored.UploadID != expected.UploadID {
			return nil
		}
		previousEntries := slices.Clone(q.state.Entries)
		previousDiscards := slices.Clone(q.state.DiscardBundles)
		q.abandon(stored.BundleID)
		q.state.Entries = slices.Delete(q.state.Entries, i, i+1)
		if err := q.save(); err != nil {
			q.state.Entries = previousEntries
			q.state.DiscardBundles = previousDiscards
			return err
		}
		return nil
	}
	return nil
}

func (q *Queue) LogSequence() int64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.state.LogSeq
}

// SessionStatus returns local session identities, their Hub membership state,
// and parked failure codes without exposing session content or server IDs.
func (q *Queue) SessionStatus() (map[string]string, map[string]string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	states := make(map[string]string, len(q.state.Entries))
	failures := make(map[string]string, len(q.state.Entries))
	for _, entry := range q.state.Entries {
		selection := entry.Selection
		if selection.SourceID == "" || selection.Agent == "" || selection.SessionID == "" {
			continue
		}
		key := selection.SourceID + ":" + selection.Agent + ":" + selection.SessionID
		switch {
		case entry.Excluded:
			states[key] = "left_out"
		case entry.ParkedVersion != "":
			states[key] = "parked_failed"
			if entry.FailureCode != "" {
				failures[key] = entry.FailureCode
			}
		case q.currentKey == entry.Key:
			states[key] = "syncing"
		case entry.RevisionID != "":
			states[key] = "in_hub"
		default:
			states[key] = "not_in_hub"
		}
	}
	return states, failures
}

// SessionStates returns session membership states for callers that do not need
// the additional failure details.
func (q *Queue) SessionStates() map[string]string {
	states, _ := q.SessionStatus()
	return states
}

func (q *Queue) Matches(entry Entry) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, stored := range q.state.Entries {
		if stored.Key == entry.Key {
			if (stored.Frozen == nil) != (entry.Frozen == nil) {
				return false
			}
			sameSource := stored.Activity == entry.Activity && stored.SourceRevision == entry.SourceRevision
			if f := stored.Frozen; f != nil && entry.Frozen != nil {
				sameSource = f.Activity == entry.Activity && f.SourceRevision == entry.SourceRevision && reflect.DeepEqual(f, entry.Frozen)
			}
			return !stored.Excluded && !stored.SourceBlocked && !leftOut(stored.Session, q.state.Config.LeaveOut) && sameSource &&
				stored.Attempt == entry.Attempt && stored.BundleID == entry.BundleID && stored.UploadID == entry.UploadID
		}
	}
	return false
}

func (q *Queue) unfreeze(entry *Entry) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := range q.state.Entries {
		stored := &q.state.Entries[i]
		if stored.Key != entry.Key {
			continue
		}
		if stored.Frozen == nil || entry.Frozen == nil || !reflect.DeepEqual(stored.Frozen, entry.Frozen) || stored.Attempt != entry.Attempt || stored.BundleID != entry.BundleID || stored.UploadID != entry.UploadID || stored.Excluded {
			return errors.New("stale v4 queue entry")
		}
		prior, discards := *stored, slices.Clone(q.state.DiscardBundles)
		q.abandon(stored.BundleID)
		stored.Frozen = nil
		stored.BundleID, stored.ContentSHA256, stored.UploadID, stored.Manifest = "", "", "", nil
		stored.Attempt++
		if err := q.save(); err != nil {
			*stored, q.state.DiscardBundles = prior, discards
			return err
		}
		*entry = *stored
		return nil
	}
	return errors.New("v4 queue entry missing")
}

func (q *Queue) capUnstable(entry *Entry, now time.Time) error {
	q.mu.Lock()
	var exhausted bool
	var diagnosticCount int64
	defer func() {
		q.mu.Unlock()
		if exhausted {
			log.Printf("live capture fallback: cap_unstable=%d", diagnosticCount)
		}
	}()
	for i := range q.state.Entries {
		stored := &q.state.Entries[i]
		if stored.Key != entry.Key {
			continue
		}
		if stored.Frozen == nil || entry.Frozen == nil || !reflect.DeepEqual(stored.Frozen, entry.Frozen) || stored.Attempt != entry.Attempt || stored.BundleID != entry.BundleID || stored.UploadID != entry.UploadID || stored.Excluded || stored.SourceBlocked || leftOut(stored.Session, q.state.Config.LeaveOut) {
			return errors.New("stale v4 queue entry")
		}
		prior, discards, count := *stored, slices.Clone(q.state.DiscardBundles), q.state.CapUnstable
		q.abandon(stored.BundleID)
		stored.Frozen = nil
		stored.BundleID, stored.ContentSHA256, stored.UploadID, stored.Manifest = "", "", "", nil
		stored.Attempt++
		if stored.CapAttempts < capMaxAttempts {
			stored.CapAttempts++
		}
		stored.CapRetryAt = now.Add(capRetryInterval).UnixMilli()
		if stored.CapAttempts >= capMaxAttempts {
			stored.CapRetryAt, stored.CapQuiet = 0, true
			if q.state.CapUnstable < int64(^uint64(0)>>1) {
				q.state.CapUnstable++
			}
		}
		if err := q.save(); err != nil {
			*stored, q.state.DiscardBundles, q.state.CapUnstable = prior, discards, count
			return err
		}
		*entry = *stored
		exhausted, diagnosticCount = stored.CapQuiet, q.state.CapUnstable
		return nil
	}
	return errors.New("v4 queue entry missing")
}

func (q *Queue) CapUnstableCount() int64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.state.CapUnstable
}

func (q *Queue) freeze(entry *Entry) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := range q.state.Entries {
		stored := &q.state.Entries[i]
		if stored.Key != entry.Key {
			continue
		}
		if stored.Frozen != nil || stored.Excluded || stored.SourceBlocked || leftOut(stored.Session, q.state.Config.LeaveOut) || stored.Activity != entry.Activity || stored.SourceRevision != entry.SourceRevision || stored.Attempt != entry.Attempt || stored.BundleID != entry.BundleID || stored.UploadID != entry.UploadID {
			return errors.New("stale v4 queue entry")
		}
		stored.Frozen = &frozenCapture{Activity: entry.Activity, SourceRevision: entry.SourceRevision, Session: entry.Session}
		if err := q.save(); err != nil {
			stored.Frozen = nil
			return err
		}
		*entry = uploadEntry(*stored)
		return nil
	}
	return errors.New("v4 queue entry missing")
}

func (q *Queue) Merge(found []Entry, now time.Time) error {
	_, err := q.merge(found, now, nil, time.Time{})
	return err
}

// MergePlannedDiscovery counts only newly discovered entries that are
// currently in the plan and still need Hub listing.
func (q *Queue) MergePlannedDiscovery(found []Entry, now time.Time, plan hubclient.V4ImportPlan, activeSince time.Time) (int, error) {
	return q.merge(found, now, &plan, activeSince)
}

func (q *Queue) merge(found []Entry, now time.Time, plan *hubclient.V4ImportPlan, activeSince time.Time) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	changePlan := plan
	if changePlan == nil {
		changePlan = q.state.Config.ImportPlan
	}
	index := make(map[string]int, len(q.state.Entries))
	for i, entry := range q.state.Entries {
		index[entry.Key] = i
	}
	for _, item := range found {
		if item.Key == "" || item.Session.Agent == "" {
			continue
		}
		if i, ok := index[item.Key]; ok {
			entry := &q.state.Entries[i]
			entry.LocationCWD = item.LocationCWD
			if entry.LastSentAt == 0 {
				entry.LastSentAt = now.UnixMilli()
			}
			sourceChanged := entry.FailureCode == "compressed_source" || item.SourceRevision != "" && item.SourceRevision != entry.SourceRevision
			entry.Recent = entry.Recent || item.Activity >= now.Add(-recentWindow).UnixMilli()
			wasLive := entry.Live
			if item.ContentBytes > 0 || entry.ContentBytes == 0 {
				entry.ContentBytes = item.ContentBytes
			}
			entry.Live = item.Live
			if item.Live && !wasLive && entry.ChangedAt == 0 && item.Activity >= now.Add(-2*time.Minute).UnixMilli() {
				entry.ChangedAt = now.UnixMilli()
			}
			if wasLive && !item.Live {
				entry.Session = item.Session
				entry.Listed = false
			}
			if item.Activity > entry.Activity || sourceChanged {
				q.state.IdleListRetryUntil = time.Time{}
				if item.ContentBytes <= 0 {
					entry.ContentBytes = 0
				}
				entry.ChangedAt = now.UnixMilli()
				entry.Listed = false
				entry.ListRejected = false
				entry.Activity = max(entry.Activity, item.Activity)
				entry.SourceRevision = item.SourceRevision
				if entry.SourceBlocked {
					entry.SourceEpoch++
				}
				entry.SourceBlocked = false
				entry.Session = item.Session
				if entry.Frozen == nil {
					q.abandon(entry.BundleID)
					entry.ParkedVersion = ""
					entry.BundleID, entry.ContentSHA256, entry.UploadID, entry.FailureCode = "", "", "", ""
					entry.Manifest, entry.RevisionID = nil, ""
					entry.Attempt = 0
					entry.BackoffAttempt, entry.RetryAt = 0, time.Time{}
				}
			}
			if q.planChangeIsEligible(*entry, now, changePlan, activeSince, sourceChanged) {
				entry.ChangedPlanVersion = changePlan.Version
			}
		} else {
			item.Recent = item.Activity >= now.Add(-recentWindow).UnixMilli()
			item.ChangedAt = now.UnixMilli()
			if item.LastSentAt == 0 {
				item.LastSentAt = now.UnixMilli()
			}
			if q.planChangeIsEligible(item, now, changePlan, activeSince, false) {
				item.ChangedPlanVersion = changePlan.Version
			}
			if !item.Listed && (changePlan == nil || q.state.PlanStartedAt <= 0 || q.inPlanScopeLocked(item, *changePlan, time.UnixMilli(q.state.PlanStartedAt))) {
				q.state.IdleListRetryUntil = time.Time{}
			}
			index[item.Key] = len(q.state.Entries)
			q.state.Entries = append(q.state.Entries, item)
		}
	}
	pendingListings := 0
	if plan != nil && q.state.Config.ImportPlan != nil && q.state.Config.ImportPlan.Version == plan.Version && q.state.PlanStartedAt > 0 {
		startedAt := time.UnixMilli(q.state.PlanStartedAt)
		counted := make(map[string]bool, len(found))
		for _, item := range found {
			if item.Key == "" || counted[item.Key] {
				continue
			}
			counted[item.Key] = true
			storedIndex, ok := index[item.Key]
			if !ok {
				continue
			}
			entry := q.state.Entries[storedIndex]
			if entry.Listed || entry.RevisionID != "" || entry.Excluded || entry.ListRejected || leftOut(entry.Session, q.state.Config.LeaveOut) {
				continue
			}
			if q.inPlanScopeLocked(entry, *plan, startedAt) && (plan.History || plan.Backfill || entry.CatchUpPlanVersion == plan.Version || entry.ChangedPlanVersion == plan.Version || entry.Priority || entry.Activity >= startedAt.UnixMilli()) {
				pendingListings++
			}
		}
	}
	if err := q.save(); err != nil {
		return 0, err
	}
	return pendingListings, nil
}

func (q *Queue) planChangeIsEligible(entry Entry, now time.Time, plan *hubclient.V4ImportPlan, activeSince time.Time, sourceChanged bool) bool {
	current := q.state.Config.ImportPlan
	if plan == nil || current == nil || current.Version != plan.Version || q.state.PlanStartedAt <= 0 || now.UnixMilli() < q.state.PlanStartedAt {
		return false
	}
	if plan.History {
		return true
	}
	if plan.Backfill {
		return inWindow(entry, *plan, time.UnixMilli(q.state.PlanStartedAt))
	}
	sourceInScope := q.state.LiveOnlyPlanVersion == plan.Version || entry.Activity >= q.state.PlanStartedAt
	return sourceChanged && sourceInScope ||
		!activeSince.IsZero() && entry.Activity >= activeSince.UnixMilli()
}

func (q *Queue) Update(entry Entry) error {
	return q.update(entry, nil)
}

func (q *Queue) update(entry Entry, line *LogLine) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := range q.state.Entries {
		if q.state.Entries[i].Key == entry.Key {
			stored := q.state.Entries[i]
			frozen := stored.Frozen != nil && entry.Frozen != nil && reflect.DeepEqual(stored.Frozen, entry.Frozen) && entry.Activity == stored.Frozen.Activity && entry.SourceRevision == stored.Frozen.SourceRevision && !stored.Excluded && !stored.SourceBlocked && !leftOut(stored.Session, q.state.Config.LeaveOut) && (entry.Attempt == stored.Attempt || entry.Attempt == stored.Attempt+1) && (stored.BundleID == "" || entry.BundleID == "" || entry.BundleID == stored.BundleID) && (stored.UploadID == "" || entry.UploadID == "" || entry.UploadID == stored.UploadID)
			latest := stored.Frozen != nil && entry.Frozen != nil && reflect.DeepEqual(stored.Frozen, entry.Frozen) && entry.SourceEpoch == stored.SourceEpoch && entry.Activity == stored.Activity && entry.SourceRevision == stored.SourceRevision && entry.Attempt == stored.Attempt && entry.BundleID == stored.BundleID && entry.UploadID == stored.UploadID && entry.RevisionID == stored.RevisionID && entry.SyncedActivity == stored.SyncedActivity && entry.SyncedSourceRevision == stored.SyncedSourceRevision && entry.LastSentAt == stored.LastSentAt && entry.ContentSHA256 == stored.ContentSHA256 && reflect.DeepEqual(entry.Manifest, stored.Manifest)
			if !frozen && !latest && (entry.Activity < stored.Activity || entry.SourceRevision != stored.SourceRevision || stored.Frozen != nil || entry.Frozen != nil) {
				return errors.New("stale v4 queue entry")
			}
			if frozen {
				entry.Activity, entry.SourceRevision, entry.Session = stored.Activity, stored.SourceRevision, stored.Session
				entry.ChangedAt, entry.Live, entry.Listed, entry.ListRejected, entry.Recent = stored.ChangedAt, stored.Live, stored.Listed, stored.ListRejected, stored.Recent
				entry.Selection, entry.CatchUpPlanVersion, entry.ChangedPlanVersion = stored.Selection, stored.CatchUpPlanVersion, stored.ChangedPlanVersion
				entry.ServerLeftOut = stored.ServerLeftOut
				entry.SourceEpoch = stored.SourceEpoch
				entry.Priority = stored.Priority && pending(entry)
				if entry.RevisionID != "" {
					entry.Frozen = nil
				}
			}
			if entry.SourceBlocked != stored.SourceBlocked {
				entry.SourceEpoch = stored.SourceEpoch + 1
			}
			entry.LocationCWD = stored.LocationCWD
			entry.ListedLocationVersion = stored.ListedLocationVersion
			entry.AttemptedLocationVersion = stored.AttemptedLocationVersion
			priorEntry := q.state.Entries[i]
			priorDiscards := slices.Clone(q.state.DiscardBundles)
			priorLog, priorLogSeq := slices.Clone(q.state.Log), q.state.LogSeq
			priorProgress, priorCursor := q.state.LastProgressAt, q.state.HistoryCursorAt
			if entry.Excluded && !q.state.Entries[i].Excluded {
				q.exclude(&entry)
			}
			if stored := q.state.Entries[i].BundleID; stored != entry.BundleID {
				q.abandon(stored)
			}
			q.state.Entries[i] = entry
			if entry.RevisionID != "" && !pending(entry) && (priorEntry.RevisionID != entry.RevisionID || pending(priorEntry)) {
				q.state.LastProgressAt = time.Now().UnixMilli()
				if plan := q.state.Config.ImportPlan; plan != nil && !isCatchUpEntry(entry, *plan) && entry.Activity < q.state.PlanStartedAt {
					q.state.HistoryCursorAt = entry.Activity
				}
			}
			if line != nil && !q.pendingDeviceLine(*line) {
				q.appendLog(*line)
			}
			if err := q.save(); err != nil {
				q.state.Entries[i] = priorEntry
				q.state.DiscardBundles = priorDiscards
				q.state.Log, q.state.LogSeq = priorLog, priorLogSeq
				q.state.LastProgressAt, q.state.HistoryCursorAt = priorProgress, priorCursor
				return err
			}
			return nil
		}
	}
	return errors.New("v4 queue entry missing")
}

// abandon schedules a prepared bundle that no entry uses for deletion. The
// caller holds q.mu.
func (q *Queue) abandon(bundleID string) {
	if bundleID != "" && !slices.Contains(q.state.DiscardBundles, bundleID) {
		q.state.DiscardBundles = append(q.state.DiscardBundles, bundleID)
	}
}

func (q *Queue) exclude(entry *Entry) {
	q.abandon(entry.BundleID)
	entry.BundleID, entry.ContentSHA256, entry.UploadID, entry.Manifest = "", "", "", nil
	entry.Frozen = nil
	entry.Priority = false
}

// Discards lists the abandoned bundles still to delete.
func (q *Queue) Discards() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	return slices.Clone(q.state.DiscardBundles)
}

// ForgetDiscards drops deleted bundles from the discard list.
func (q *Queue) ForgetDiscards(deleted []string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	prior := slices.Clone(q.state.DiscardBundles)
	q.state.DiscardBundles = slices.DeleteFunc(q.state.DiscardBundles, func(id string) bool { return slices.Contains(deleted, id) })
	if err := q.save(); err != nil {
		q.state.DiscardBundles = prior
		return err
	}
	return nil
}

// Agents lists, sorted, the agents of the sessions this install has queued.
func (q *Queue) Agents() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	seen := map[string]bool{}
	agents := []string{}
	for _, entry := range q.state.Entries {
		if agent := entry.Session.Agent; agent != "" && !seen[agent] {
			seen[agent] = true
			agents = append(agents, agent)
		}
	}
	sort.Strings(agents)
	return agents
}

// InFlight counts entries with an open or finalizing upload whose revision
// Local has not recorded yet.
func (q *Queue) InFlight() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	count := 0
	for _, entry := range q.state.Entries {
		if entry.UploadID != "" && entry.RevisionID == "" {
			count++
		}
	}
	return count
}

func (q *Queue) Progress() hubclient.V4Queue {
	return q.progressAt(time.Now())
}

func (q *Queue) progressAt(now time.Time) hubclient.V4Queue {
	q.mu.Lock()
	defer q.mu.Unlock()
	var progress hubclient.V4Queue
	progress.FirstSync.HistoryState = "complete"
	entries := q.state.Entries
	plan := q.state.Config.ImportPlan
	planned := plan != nil && (q.state.CatchUpFrozenVersion == plan.Version || hubclient.ScaleImportEnabled() && slices.Contains(q.state.HubCapabilities, hubclient.CapabilityScaleImport))
	if planned {
		entries = q.plannedEntriesLocked(*plan)
		if !plan.History && !plan.Backfill {
			progress.FirstSync.HistoryState = "syncing"
		}
	}
	startedAt := time.Time{}
	if q.state.PlanStartedAt > 0 {
		startedAt = time.UnixMilli(q.state.PlanStartedAt)
	}
	activeSince := q.activeSinceLocked(startedAt)
	recentSettled := 0
	for _, entry := range entries {
		if entry.Excluded || entry.FailureCode == "session_deleted" {
			continue
		}
		recent := entry.Recent
		if planned {
			recent = inWindow(entry, *plan, startedAt)
			if q.state.CatchUpFrozenVersion == plan.Version {
				recent = planRecent(entry, *plan, activeSince)
			}
		}
		if recent {
			progress.FirstSync.RecentTotal++
			if caughtUp(entry) {
				progress.FirstSync.RecentDone++
			}
		}
		settled := settledForCatchUp(entry, now)
		if recent && settled {
			recentSettled++
		} else if !recent && !settled && (plan == nil || plan.History || plan.Backfill) {
			progress.FirstSync.HistoryState = "syncing"
		}
		if pending(entry) && entry.ParkedVersion == "" {
			progress.Pending++
		}
		// rate_limited is the Hub's active-upload back-pressure, not a failure.
		if entry.FailureCode != "" && entry.FailureCode != "rate_limited" {
			progress.Failing++
		}
	}
	if plan != nil && !plan.History && !plan.Backfill && q.state.CatchUpFrozenVersion == plan.Version && recentSettled == progress.FirstSync.RecentTotal {
		progress.FirstSync.HistoryState = "off"
	}
	if q.state.Inventory != nil && hubclient.ScaleImportEnabled() && slices.Contains(q.state.HubCapabilities, hubclient.CapabilityScaleImport) {
		inventory := *q.state.Inventory
		inventory.Agents = append([]hubclient.InventoryAgent{}, inventory.Agents...)
		if q.state.PolicyKnown && len(q.state.Config.LeaveOut) > 0 {
			// A stat-only walk cannot associate every source with its repo or
			// working directory. Suppress window counts under leave-out rules
			// until parsed, policy-filtered counts are available.
			inventory.Windows = hubclient.InventoryWindows{}
		}
		progress.Inventory = &inventory
	}
	return progress
}

func (q *Queue) NextCheckInDelay() time.Duration {
	q.mu.Lock()
	seconds := q.state.NextCheckInSeconds
	q.mu.Unlock()
	return BaseCheckInCadence(seconds)
}

func (q *Queue) IdleListingHeld(now time.Time) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return !q.state.IdleListRetryUntil.IsZero() && now.Before(q.state.IdleListRetryUntil)
}

func (q *Queue) HoldIdleListing(until time.Time) error {
	if until.IsZero() {
		return nil
	}
	until = until.UTC()
	q.mu.Lock()
	defer q.mu.Unlock()
	if !until.After(q.state.IdleListRetryUntil) {
		return nil
	}
	prior := q.state.IdleListRetryUntil
	q.state.IdleListRetryUntil = until
	if err := q.save(); err != nil {
		q.state.IdleListRetryUntil = prior
		return err
	}
	return nil
}

func (q *Queue) ClearIdleListingHold() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.state.IdleListRetryUntil.IsZero() {
		return nil
	}
	prior := q.state.IdleListRetryUntil
	q.state.IdleListRetryUntil = time.Time{}
	if err := q.save(); err != nil {
		q.state.IdleListRetryUntil = prior
		return err
	}
	return nil
}

func (q *Queue) SetDeferredLocationListing(deferred bool) {
	q.mu.Lock()
	q.deferredLocationListing = deferred
	q.mu.Unlock()
}

func (q *Queue) hasHeldIdleListingLocked() bool {
	if q.deferredLocationListing {
		return true
	}
	plan := q.state.Config.ImportPlan
	if plan == nil {
		return false
	}
	for _, entry := range q.plannedEntriesLocked(*plan) {
		if entry.Listed || entry.Excluded || entry.SourceBlocked || entry.ListRejected || entry.FailureCode == "session_deleted" {
			continue
		}
		return true
	}
	return false
}

func (q *Queue) PlanStartedAt() time.Time {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.state.PlanStartedAt <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(q.state.PlanStartedAt)
}

func (q *Queue) DiscoveryPlan() (*hubclient.V4ImportPlan, time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.state.Config.ImportPlan == nil {
		return nil, time.Time{}
	}
	plan := *q.state.Config.ImportPlan
	startedAt := time.Time{}
	if q.state.PlanStartedAt > 0 {
		startedAt = time.UnixMilli(q.state.PlanStartedAt)
	}
	return &plan, startedAt
}

func (q *Queue) InPlanScope(entry Entry, plan hubclient.V4ImportPlan) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.state.Config.ImportPlan == nil || q.state.Config.ImportPlan.Version != plan.Version {
		return false
	}
	startedAt := time.Time{}
	if q.state.PlanStartedAt > 0 {
		startedAt = time.UnixMilli(q.state.PlanStartedAt)
	}
	return q.inPlanScopeLocked(entry, plan, startedAt)
}

func pending(entry Entry) bool {
	return entry.RevisionID == "" || entry.SyncedActivity < entry.Activity || entry.SourceRevision != "" && entry.SyncedSourceRevision != entry.SourceRevision
}

func caughtUp(entry Entry) bool {
	return !pending(entry) || entry.SyncedActivity > 0 || entry.ParkedVersion != "" || entry.ListRejected || entry.FailureCode == "session_deleted"
}

// A live revision held for quiet time has no catch-up work to attempt yet.
func settledForCatchUp(entry Entry, now time.Time) bool {
	return caughtUp(entry) || !readyLive(entry, now)
}

func (q *Queue) save() error {
	serialized := q.state
	serialized.Entries = slices.Clone(q.state.Entries)
	for i := range serialized.Entries {
		entry := &serialized.Entries[i]
		if entry.Frozen != nil {
			frozen := *entry.Frozen
			frozen.Current = &frozenCurrent{Activity: entry.Activity, SourceRevision: entry.SourceRevision, Session: entry.Session}
			entry.Activity, entry.SourceRevision, entry.Session, entry.Frozen = frozen.Activity, frozen.SourceRevision, frozen.Session, &frozen
		}
	}
	data, err := json.Marshal(serialized)
	if err != nil {
		return err
	}
	return atomicfile.Write(q.path, data, 0o600, protectQueueFile)
}
