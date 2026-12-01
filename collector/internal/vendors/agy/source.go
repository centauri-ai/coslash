package agy

import (
	"cmp"
	"context"
	"io/fs"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/centauri-ai/coslash/collector/internal/session"
	"github.com/centauri-ai/coslash/collector/internal/vendors"
)

type readSourceHolder struct {
	rs vendors.ReadSource
}

var (
	activeReadSource        atomic.Pointer[readSourceHolder]
	lastSkippedNoTranscript atomic.Int64
	lastUnknownStepTypes    atomic.Int64
)

// Diagnostics reports the most recent agy collection's skip and unknown-step counts.
type Diagnostics struct {
	SkippedNoTranscript int64
	UnknownStepTypes    int64
}

// LastDiagnostics returns the agy_skipped_no_transcript and agy_unknown_step_types
// counters recorded by the most recent collection pass.
func LastDiagnostics() Diagnostics {
	return Diagnostics{
		SkippedNoTranscript: lastSkippedNoTranscript.Load(),
		UnknownStepTypes:    lastUnknownStepTypes.Load(),
	}
}

func currentReadSource() vendors.ReadSource {
	if h := activeReadSource.Load(); h != nil && h.rs != nil {
		return h.rs
	}
	return vendors.LocalReadSource
}

func setReadSourceForTest(rs vendors.ReadSource) func() {
	prev := activeReadSource.Swap(&readSourceHolder{rs: rs})
	return func() {
		activeReadSource.Store(prev)
	}
}

// Collect reads the Antigravity index and transcripts, assembling conversation
// families, token usage, pricing, and live session metadata.
func Collect(ctx context.Context, since int64) ([]*vendors.ParsedSession, *vendors.SessionMetadata, error) {
	metadata := vendors.EmptySessionMetadata()
	metadata.LivenessChecked = true
	if err := ctx.Err(); err != nil {
		return nil, metadata, err
	}
	root, err := Root()
	if err != nil {
		return []*vendors.ParsedSession{}, metadata, nil
	}
	families, skipped, err := resolveFamilies(ctx, root)
	if err != nil {
		return nil, metadata, err
	}
	lastSkippedNoTranscript.Store(int64(skipped))

	now := time.Now()
	var unknownSteps int64
	parsed := make([]*vendors.ParsedSession, 0)

	for _, fam := range families {
		if err := ctx.Err(); err != nil {
			return nil, metadata, err
		}
		members, famUnknown, famLive, famLatestMs, err := loadFamilyMembers(ctx, root, fam, metadata, now)
		if err != nil {
			return nil, metadata, err
		}
		unknownSteps += int64(famUnknown)
		if len(members) == 0 {
			continue
		}
		if since > 0 && !famLive && famLatestMs < since {
			continue
		}
		for _, m := range members {
			parsed = append(parsed, m.parsed)
		}
	}

	lastUnknownStepTypes.Store(unknownSteps)
	return parsed, metadata, nil
}

// GetSessionFamily loads the complete family containing id (root or member).
func GetSessionFamily(ctx context.Context, id string) ([]*vendors.ParsedSession, *vendors.SessionMetadata, error) {
	metadata := vendors.EmptySessionMetadata()
	metadata.LivenessChecked = true
	if err := ctx.Err(); err != nil {
		return nil, metadata, err
	}
	if !isSafeID(id) {
		return nil, metadata, nil
	}
	root, err := Root()
	if err != nil {
		return nil, metadata, nil
	}
	families, skipped, err := resolveFamilies(ctx, root)
	if err != nil {
		return nil, metadata, err
	}
	lastSkippedNoTranscript.Store(int64(skipped))

	var target *Family
	for i := range families {
		for _, memberID := range families[i].MemberIDs {
			if memberID == id {
				target = &families[i]
				break
			}
		}
		if target != nil {
			break
		}
	}
	if target == nil {
		return nil, metadata, nil
	}

	members, famUnknown, _, _, err := loadFamilyMembers(ctx, root, *target, metadata, time.Now())
	if err != nil {
		return nil, metadata, err
	}
	lastUnknownStepTypes.Store(int64(famUnknown))
	if len(members) == 0 {
		return nil, metadata, nil
	}
	out := make([]*vendors.ParsedSession, 0, len(members))
	for _, m := range members {
		out = append(out, m.parsed)
	}
	return out, metadata, nil
}

// GetSessionFacts loads the session facts for id.
func GetSessionFacts(ctx context.Context, id string) (*vendors.ParsedSession, error) {
	if id == "" {
		return nil, nil
	}
	family, metadata, err := GetSessionFamily(ctx, id)
	if err != nil || len(family) == 0 {
		return nil, err
	}
	var target *vendors.ParsedSession
	for _, item := range family {
		if item.Session.ID == id {
			target = item
			break
		}
	}
	if target == nil || target.ParentID != "" {
		return target, nil
	}
	target.Session.Subagents = subagentsFromFamily(target, family, metadata)
	return target, nil
}

func loadFamilyMembers(
	ctx context.Context,
	root string,
	fam Family,
	metadata *vendors.SessionMetadata,
	now time.Time,
) ([]*parsedMember, int, bool, int64, error) {
	members := make([]*parsedMember, 0, len(fam.rows))
	unknownSteps := 0
	anyLive := false
	latestMs := fam.LatestModified.UnixMilli()

	for _, row := range fam.rows {
		if err := ctx.Err(); err != nil {
			return nil, unknownSteps, anyLive, latestMs, err
		}
		info := fam.infos[row.ID]
		if info == nil {
			tPath := transcriptPath(root, row.ID)
			statInfo, err := currentReadSource().Stat(tPath)
			if err != nil || !statInfo.Mode().IsRegular() {
				continue
			}
			info = statInfo
		}
		pm, live, ok := parseConversation(root, row, info, now, metadata)
		if !ok {
			continue
		}
		if live {
			anyLive = true
		}
		unknownSteps += pm.extra.UnknownTypes
		if pm.parsed.Session.LastActivityTime > latestMs {
			latestMs = pm.parsed.Session.LastActivityTime
		}
		members = append(members, pm)
	}

	if len(members) == 0 {
		return nil, unknownSteps, anyLive, latestMs, nil
	}
	attachFamilyMembers(members)
	return members, unknownSteps, anyLive, latestMs, nil
}

func parseConversation(
	root string,
	row indexRow,
	info fs.FileInfo,
	now time.Time,
	metadata *vendors.SessionMetadata,
) (*parsedMember, bool, bool) {
	tPath := transcriptPath(root, row.ID)
	key := transcriptCacheKey(row.ID, info)

	if cached, extra, ok := lookupCachedConversation(key); ok {
		live := isConversationLive(root, row, info, extra.LastAt, now)
		applyConversationOverlay(cached, &extra, row, info, tPath, live, metadata)
		return &parsedMember{row: row, parsed: cached, extra: extra}, live, true
	}

	f, err := currentReadSource().Open(tPath)
	if err != nil {
		return nil, false, false
	}
	tr, parseErr := parseTranscript(f, false)
	_ = f.Close()
	if parseErr != nil || tr == nil {
		return nil, false, false
	}
	live := isConversationLive(root, row, info, tr.LastAt, now)

	entrypoint := vendors.AgentAgy
	s := &session.Session{
		ID:               row.ID,
		Agent:            vendors.AgentAgy,
		WorkingDirectory: firstWorkspacePath(row.WorkspaceURIs),
		Entrypoint:       &entrypoint,
	}
	tr.apply(s)
	applyTokens(s, tr)

	if s.LastActivityTime == 0 && !row.LastModified.IsZero() {
		s.LastActivityTime = row.LastModified.UTC().UnixMilli()
	}
	if s.LastActivityTime == 0 {
		s.LastActivityTime = info.ModTime().UTC().UnixMilli()
	}
	if s.StartedAt == 0 {
		s.StartedAt = s.LastActivityTime
	}
	if s.LastActivityTime < s.StartedAt {
		s.LastActivityTime = s.StartedAt
	}
	if s.DurationMs == nil && s.StartedAt > 0 && s.LastActivityTime >= s.StartedAt {
		dur := int(s.LastActivityTime - s.StartedAt)
		s.DurationMs = &dur
	}

	inTurn := isTranscriptInTurn(tr)
	extra := cachedTranscriptExtra{
		SubagentCalls: tr.SubagentCalls,
		UnknownTypes:  tr.UnknownTypes,
		InTurn:        inTurn,
		Title:         cmp.Or(tr.Title, trTitle(tr.FirstRequest)),
		LastReply:     tr.LastReply,
		LastAt:        tr.LastAt,
	}

	parsed := &vendors.ParsedSession{
		Session:         s,
		LogPath:         tPath,
		LogModifiedAtMs: info.ModTime().UTC().UnixMilli(),
		ParentID:        strings.TrimSpace(row.ParentID),
		Name:            extra.Title,
		InTurn:          inTurn,
		Result:          cmp.Or(derefString(s.Summary), tr.LastReply),
		Commands:        tr.labelledCommands(),
	}

	storeCachedConversation(key, parsed, extra)
	applyConversationOverlay(parsed, &extra, row, info, tPath, live, metadata)
	return &parsedMember{row: row, parsed: parsed, extra: extra}, live, true
}

func isConversationLive(root string, row indexRow, info fs.FileInfo, lastAt, now time.Time) bool {
	activity := lastAt
	if activity.IsZero() {
		activity = row.LastModified
	}
	if activity.IsZero() && info != nil {
		activity = info.ModTime()
	}
	return isLive(root, row.ID, activity, now)
}

func applyConversationOverlay(
	parsed *vendors.ParsedSession,
	extra *cachedTranscriptExtra,
	row indexRow,
	info fs.FileInfo,
	tPath string,
	live bool,
	metadata *vendors.SessionMetadata,
) {
	if parsed == nil || parsed.Session == nil {
		return
	}
	s := parsed.Session
	s.ID = row.ID
	s.Agent = vendors.AgentAgy
	s.WorkingDirectory = firstWorkspacePath(row.WorkspaceURIs)
	entrypoint := vendors.AgentAgy
	s.Entrypoint = &entrypoint

	parsed.LogPath = tPath
	parsed.LogModifiedAtMs = info.ModTime().UTC().UnixMilli()
	parsed.ParentID = strings.TrimSpace(row.ParentID)
	parsed.Stopped = false
	parsed.InTurn = live || (extra != nil && extra.InTurn)

	status := "idle"
	if live {
		status = "busy"
		if metadata != nil {
			metadata.Session(row.ID).Live = "busy"
		}
	}
	parsed.StatusHint = &status

	if extra != nil && extra.Title != "" && parsed.ParentID == "" {
		setMemberName(parsed, extra.Title)
	}
}

func isTranscriptInTurn(tr *transcript) bool {
	if tr == nil {
		return false
	}
	for _, ev := range tr.Tools {
		if ev.InFlight {
			return true
		}
	}
	if tr.Steps > 0 && len(tr.Usage) == 0 && len(tr.Tools) == 0 && strings.TrimSpace(tr.LastReply) == "" {
		return true
	}
	return false
}

func firstWorkspacePath(uris []string) string {
	for _, raw := range uris {
		if p := fileURIToPath(raw); p != "" {
			return p
		}
	}
	return ""
}

func fileURIToPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "file") {
		return ""
	}
	p := u.Path
	if p == "" {
		return ""
	}
	hasDrive := len(p) >= 3 && p[0] == '/' && isASCIIAlpha(p[1]) && p[2] == ':'
	if hasDrive {
		p = p[1:]
	}
	hasUNC := u.Host != "" && !strings.EqualFold(u.Host, "localhost")
	if hasUNC {
		p = "//" + u.Host + p
	}
	if hasDrive || hasUNC {
		return filepath.FromSlash(p)
	}
	return p
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
