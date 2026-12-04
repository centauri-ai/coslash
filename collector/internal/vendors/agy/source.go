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

var activeReadSource atomic.Pointer[readSourceHolder]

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

// Collect reads all configured Antigravity indexes and transcripts, assembling
// conversation families, token usage, pricing, and live session metadata.
func Collect(ctx context.Context, since int64) ([]*vendors.ParsedSession, *vendors.SessionMetadata, error) {
	metadata := vendors.EmptySessionMetadata()
	metadata.LivenessChecked = true
	if err := ctx.Err(); err != nil {
		return nil, metadata, err
	}
	roots, err := Roots()
	if err != nil {
		return []*vendors.ParsedSession{}, metadata, nil
	}

	now := time.Now()
	parsed := make([]*vendors.ParsedSession, 0)
	seen := make(map[string]bool)
	familySets := make([][]Family, len(roots))
	remainingCopies := make(map[string]int)

	for i, root := range roots {
		if err := ctx.Err(); err != nil {
			return nil, metadata, err
		}
		families, _, err := resolveFamilies(ctx, root)
		if err != nil {
			return nil, metadata, err
		}
		familySets[i] = families
		for _, fam := range families {
			for _, memberID := range fam.MemberIDs {
				remainingCopies[memberID]++
			}
		}
	}

	for i, root := range roots {
		families := familySets[i]
		for _, fam := range families {
			for _, memberID := range fam.MemberIDs {
				remainingCopies[memberID]--
			}
		}
		for _, fam := range families {
			if err := ctx.Err(); err != nil {
				return nil, metadata, err
			}
			if since > 0 && !fam.LatestModified.IsZero() && fam.LatestModified.UnixMilli() < since && !isFamilyLive(root, fam, now) {
				hasLaterCopy := false
				for _, memberID := range fam.MemberIDs {
					if remainingCopies[memberID] > 0 {
						hasLaterCopy = true
						break
					}
				}
				if !hasLaterCopy {
					for _, memberID := range fam.MemberIDs {
						seen[memberID] = true
					}
					continue
				}
				members, _, _, err := loadFamilyMembers(ctx, root, fam, vendors.EmptySessionMetadata(), now)
				if err != nil {
					return nil, metadata, err
				}
				for _, member := range members {
					seen[member.parsed.Session.ID] = true
				}
				continue
			}
			members, famLive, famLatestMs, err := loadFamilyMembers(ctx, root, fam, metadata, now)
			if err != nil {
				return nil, metadata, err
			}
			if len(members) == 0 {
				continue
			}
			unique := make([]*parsedMember, 0, len(members))
			for _, m := range members {
				if seen[m.parsed.Session.ID] {
					continue
				}
				seen[m.parsed.Session.ID] = true
				unique = append(unique, m)
			}
			if since > 0 && !famLive && famLatestMs < since {
				continue
			}
			for _, m := range unique {
				parsed = append(parsed, m.parsed)
			}
		}
	}

	return parsed, metadata, nil
}

func isFamilyLive(root string, fam Family, now time.Time) bool {
	for _, row := range fam.rows {
		info := fam.infos[row.ID]
		if isConversationLive(root, row, info, time.Time{}, now) {
			return true
		}
	}
	return false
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
	roots, err := Roots()
	if err != nil {
		return nil, metadata, nil
	}

	for _, root := range roots {
		if err := ctx.Err(); err != nil {
			return nil, metadata, err
		}
		if _, _, err := verifyTranscriptPath(root, id, currentReadSource()); err != nil {
			continue
		}
		families, _, err := resolveFamilies(ctx, root)
		if err != nil {
			return nil, metadata, err
		}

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
			continue
		}

		members, _, _, err := loadFamilyMembers(ctx, root, *target, metadata, time.Now())
		if err != nil {
			return nil, metadata, err
		}
		if len(members) == 0 {
			return nil, metadata, nil
		}
		out := make([]*vendors.ParsedSession, 0, len(members))
		for _, m := range members {
			out = append(out, m.parsed)
		}
		return out, metadata, nil
	}
	return nil, metadata, nil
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
) ([]*parsedMember, bool, int64, error) {
	members := make([]*parsedMember, 0, len(fam.rows))
	anyLive := false
	latestMs := fam.LatestModified.UnixMilli()

	for _, row := range fam.rows {
		if err := ctx.Err(); err != nil {
			return nil, anyLive, latestMs, err
		}
		info := fam.infos[row.ID]
		if info == nil {
			_, statInfo, err := verifyTranscriptPath(root, row.ID, currentReadSource())
			if err != nil {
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
		if pm.parsed.Session.LastActivityTime > latestMs {
			latestMs = pm.parsed.Session.LastActivityTime
		}
		members = append(members, pm)
	}

	if len(members) == 0 {
		return nil, anyLive, latestMs, nil
	}
	attachFamilyMembers(members)
	return members, anyLive, latestMs, nil
}

func parseConversation(
	root string,
	row indexRow,
	info fs.FileInfo,
	now time.Time,
	metadata *vendors.SessionMetadata,
) (*parsedMember, bool, bool) {
	tPath := transcriptPath(root, row.ID)
	key := transcriptCacheKey(row.ID, tPath, info)

	if cached, extra, ok := lookupCachedConversation(key); ok {
		live := isConversationLive(root, row, info, extra.LastAt, now)
		applyConversationOverlay(cached, &extra, root, row, info, tPath, live, now, metadata)
		return &parsedMember{row: row, info: info, parsed: cached, extra: extra}, live, true
	}

	f, err := currentReadSource().Open(tPath)
	if err != nil {
		return nil, false, false
	}
	initialLive := isConversationLive(root, row, info, time.Time{}, now)
	tr, parseErr := parseTranscript(f, initialLive)
	_ = f.Close()
	if parseErr != nil || tr == nil {
		return nil, false, false
	}
	live := isConversationLive(root, row, info, tr.LastAt, now)
	if live != initialLive && tr.EOFUnpaired > 0 {
		for i := len(tr.Tools) - tr.EOFUnpaired; i < len(tr.Tools); i++ {
			tr.Tools[i].InFlight = live
			tr.Tools[i].Cancelled = !live
		}
	}

	entrypoint := entrypointForRoot(root)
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

	baseInTurn := isTranscriptBaseInTurn(tr)
	extra := cachedTranscriptExtra{
		SubagentCalls: tr.SubagentCalls,
		UnknownTypes:  tr.UnknownTypes,
		InTurn:        baseInTurn,
		EOFUnpaired:   tr.EOFUnpaired,
		Title:         cmp.Or(tr.Title, trTitle(tr.FirstRequest), trTitle(row.Title)),
		LastReply:     tr.LastReply,
		StartedAt:     tr.StartedAt,
		LastAt:        tr.LastAt,
	}

	parsed := &vendors.ParsedSession{
		Session:         s,
		LogPath:         tPath,
		LogModifiedAtMs: info.ModTime().UTC().UnixMilli(),
		ParentID:        strings.TrimSpace(row.ParentID),
		Name:            extra.Title,
		InTurn:          baseInTurn,
		Result:          cmp.Or(derefString(s.Summary), tr.LastReply),
		Commands:        tr.labelledCommands(),
	}

	storeCachedConversation(key, parsed, extra)
	applyConversationOverlay(parsed, &extra, root, row, info, tPath, live, now, metadata)
	return &parsedMember{row: row, info: info, parsed: parsed, extra: extra}, live, true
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
	root string,
	row indexRow,
	info fs.FileInfo,
	tPath string,
	live bool,
	now time.Time,
	metadata *vendors.SessionMetadata,
) {
	if parsed == nil || parsed.Session == nil {
		return
	}
	s := parsed.Session
	s.ID = row.ID
	s.Agent = vendors.AgentAgy
	s.WorkingDirectory = firstWorkspacePath(row.WorkspaceURIs)
	entrypoint := entrypointForRoot(root)
	s.Entrypoint = &entrypoint

	parsed.LogPath = tPath
	parsed.LogModifiedAtMs = info.ModTime().UTC().UnixMilli()
	parsed.ParentID = strings.TrimSpace(row.ParentID)
	parsed.Stopped = false

	trInTurn := extra != nil && (extra.InTurn || (live && extra.EOFUnpaired > 0))
	parsed.InTurn = !row.Killed && !(row.Placeholder && !live) && (row.NotFullyIdle || trInTurn)

	if live {
		if metadata != nil {
			metadata.Session(row.ID).Live = "interactive"
		}
		status := session.LiveStatus(parsed.InTurn, s.LastActivityTime, now.UnixMilli())
		s.Status = &status
		parsed.StatusHint = nil
	} else {
		status := "idle"
		s.Status = &status
		parsed.StatusHint = &status
	}

	if extra != nil && extra.Title != "" && parsed.ParentID == "" {
		setMemberName(parsed, extra.Title)
	}
}

func isTranscriptBaseInTurn(tr *transcript) bool {
	if tr == nil {
		return false
	}
	for _, ev := range tr.Tools {
		if ev.Background {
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
