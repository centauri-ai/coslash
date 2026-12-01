package agy

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"time"

	fullsessionv1 "github.com/centauri-ai/coslash/collector/fullsession/v1"
	"github.com/centauri-ai/coslash/collector/internal/session"
	"github.com/centauri-ai/coslash/collector/internal/vendors"
)

// Family groups one canonical root conversation with its subagent children and
// any battle siblings sharing the same battle_id.
type Family struct {
	ID              string
	BattleID        string
	MemberIDs       []string
	TranscriptPaths []string
	LatestModified  time.Time

	rows  []indexRow
	infos map[string]fs.FileInfo
}

type indexedMember struct {
	row            indexRow
	transcriptPath string
	info           fs.FileInfo
}

// Families resolves all conversation families with on-disk transcripts under root.
// Conversations missing a regular transcript file are skipped and counted.
func Families(ctx context.Context, root string) ([]Family, error) {
	families, skipped, err := resolveFamilies(ctx, root)
	if err != nil {
		return nil, err
	}
	lastSkippedNoTranscript.Store(int64(skipped))
	return families, nil
}

func resolveFamilies(ctx context.Context, root string) ([]Family, int, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if root == "" {
		return []Family{}, 0, nil
	}
	rows, err := readIndex(ctx, root)
	if errors.Is(err, fs.ErrNotExist) {
		return []Family{}, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}

	source := currentReadSource()
	kept := make([]indexedMember, 0, len(rows))
	byID := make(map[string]indexedMember, len(rows))
	skipped := 0

	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, skipped, err
		}
		if !isSafeID(row.ID) {
			skipped++
			continue
		}
		tPath := transcriptPath(root, row.ID)
		info, statErr := source.Stat(tPath)
		if statErr != nil || !info.Mode().IsRegular() {
			skipped++
			continue
		}
		member := indexedMember{
			row:            row,
			transcriptPath: tPath,
			info:           info,
		}
		kept = append(kept, member)
		byID[row.ID] = member
	}

	if len(kept) == 0 {
		return []Family{}, skipped, nil
	}

	resolveParentRoot := func(id string) string {
		curr := id
		seen := map[string]bool{curr: true}
		for {
			entry, ok := byID[curr]
			if !ok {
				break
			}
			parent := strings.TrimSpace(entry.row.ParentID)
			if parent == "" || seen[parent] {
				break
			}
			if _, exists := byID[parent]; !exists {
				break
			}
			seen[parent] = true
			curr = parent
		}
		return curr
	}

	battleRoot := map[string]string{}
	for _, member := range kept {
		rootID := resolveParentRoot(member.row.ID)
		bid := strings.TrimSpace(byID[rootID].row.BattleID)
		if bid == "" {
			bid = strings.TrimSpace(member.row.BattleID)
		}
		if bid == "" {
			continue
		}
		if prev, exists := battleRoot[bid]; !exists || rootID < prev {
			battleRoot[bid] = rootID
		}
	}

	canonicalFamilyID := func(member indexedMember) (string, string) {
		rootID := resolveParentRoot(member.row.ID)
		bid := strings.TrimSpace(byID[rootID].row.BattleID)
		if bid == "" {
			bid = strings.TrimSpace(member.row.BattleID)
		}
		if bid != "" {
			if canonical, ok := battleRoot[bid]; ok {
				rootID = canonical
			}
		}
		return rootID, bid
	}

	grouped := map[string][]indexedMember{}
	familyBattleID := map[string]string{}
	for _, member := range kept {
		famID, bid := canonicalFamilyID(member)
		grouped[famID] = append(grouped[famID], member)
		if bid != "" && familyBattleID[famID] == "" {
			familyBattleID[famID] = bid
		}
	}

	familyIDs := make([]string, 0, len(grouped))
	for famID := range grouped {
		familyIDs = append(familyIDs, famID)
	}
	slices.Sort(familyIDs)

	families := make([]Family, 0, len(familyIDs))
	for _, famID := range familyIDs {
		members := grouped[famID]
		slices.SortFunc(members, func(a, b indexedMember) int {
			if a.row.ID == famID && b.row.ID != famID {
				return -1
			}
			if b.row.ID == famID && a.row.ID != famID {
				return 1
			}
			return cmp.Compare(a.row.ID, b.row.ID)
		})

		fam := Family{
			ID:              famID,
			BattleID:        familyBattleID[famID],
			MemberIDs:       make([]string, 0, len(members)),
			TranscriptPaths: make([]string, 0, len(members)),
			rows:            make([]indexRow, 0, len(members)),
			infos:           make(map[string]fs.FileInfo, len(members)),
		}
		for _, m := range members {
			fam.MemberIDs = append(fam.MemberIDs, m.row.ID)
			fam.TranscriptPaths = append(fam.TranscriptPaths, m.transcriptPath)
			fam.rows = append(fam.rows, m.row)
			fam.infos[m.row.ID] = m.info
			if m.row.LastModified.After(fam.LatestModified) {
				fam.LatestModified = m.row.LastModified.UTC()
			}
			if mod := m.info.ModTime().UTC(); mod.After(fam.LatestModified) {
				fam.LatestModified = mod
			}
		}
		families = append(families, fam)
	}

	return families, skipped, nil
}

type parsedMember struct {
	row    indexRow
	parsed *vendors.ParsedSession
	extra  cachedTranscriptExtra
}

func attachFamilyMembers(members []*parsedMember) {
	if len(members) == 0 {
		return
	}
	root := members[0]
	root.parsed.ParentID = ""
	root.parsed.Session.ParentSessionID = ""

	byID := make(map[string]*parsedMember, len(members))
	usedCalls := make(map[string][]bool, len(members))
	for _, m := range members {
		byID[m.row.ID] = m
		if len(m.extra.SubagentCalls) > 0 {
			usedCalls[m.row.ID] = make([]bool, len(m.extra.SubagentCalls))
		}
	}

	for _, m := range members[1:] {
		parentID := strings.TrimSpace(m.row.ParentID)
		isSubagent := parentID != ""
		if parentID == "" || byID[parentID] == nil || parentID == m.row.ID {
			parentID = root.row.ID
		}
		parent := byID[parentID]
		m.parsed.ParentID = parentID
		m.parsed.Session.ParentSessionID = parentID
		m.parsed.Result = cmp.Or(derefString(m.parsed.Session.Summary), m.extra.LastReply)

		if isSubagent {
			agentName := strings.TrimSpace(m.row.AgentName)
			matchedIdx := -1
			for i, sc := range parent.extra.SubagentCalls {
				if !usedCalls[parentID][i] && sc.TypeName == agentName {
					matchedIdx = i
					usedCalls[parentID][i] = true
					break
				}
			}
			if matchedIdx >= 0 {
				sc := parent.extra.SubagentCalls[matchedIdx]
				childTitle := cmp.Or(trTitle(sc.Prompt), trTitle(sc.Role), m.extra.Title, childFallbackName(agentName))
				setMemberName(m.parsed, childTitle)
				if m.parsed.Session.FirstPrompt == nil && sc.Prompt != "" {
					first := trClampUTF8(sc.Prompt, fullsessionv1.MaxStringBytes)
					m.parsed.Session.FirstPrompt = &first
				}
				spawnKey := m.row.ID
				m.parsed.SpawnKey = spawnKey
				setNthSubagentDigestSpawnKey(parent.parsed.Session, matchedIdx, spawnKey)
				if parent.parsed.Spawns == nil {
					parent.parsed.Spawns = map[string]vendors.SpawnState{}
				}
				turn := max(sc.Turn, 1)
				parent.parsed.Spawns[spawnKey] = vendors.SpawnState{
					Turn:      &turn,
					Task:      sc.Prompt,
					Completed: !m.parsed.InTurn,
					Active:    m.parsed.InTurn,
				}
			} else {
				childTitle := cmp.Or(m.extra.Title, childFallbackName(agentName))
				setMemberName(m.parsed, childTitle)
			}
			continue
		}

		// Battle sibling attached to the family root (D-04r: no winner field).
		siblingTitle := cmp.Or(m.extra.Title, trTitle(m.row.Title))
		if siblingTitle != "" {
			setMemberName(m.parsed, siblingTitle)
		}
	}
}

func childFallbackName(agentName string) string {
	agentName = strings.TrimSpace(agentName)
	if agentName == "" {
		return "subagent"
	}
	return agentName + " subagent"
}

func setMemberName(parsed *vendors.ParsedSession, title string) {
	if parsed == nil || title == "" {
		return
	}
	clamped := trClampUTF8(title, fullsessionv1.MaxStringBytes)
	parsed.Name = clamped
	if parsed.Session != nil {
		parsed.Session.Name = &clamped
	}
}

func setNthSubagentDigestSpawnKey(s *session.Session, targetIdx int, spawnKey string) {
	if s == nil || targetIdx < 0 {
		return
	}
	seen := 0
	for i := range s.Digest {
		if s.Digest[i].Category != session.DigestSubagent {
			continue
		}
		if seen == targetIdx {
			s.Digest[i].SpawnKey = spawnKey
			return
		}
		seen++
	}
}

func subagentsFromFamily(root *vendors.ParsedSession, family []*vendors.ParsedSession, metadata *vendors.SessionMetadata) []session.Subagent {
	if root == nil || root.Session == nil {
		return []session.Subagent{}
	}
	subagents := make([]session.Subagent, 0)
	for _, item := range family {
		if item == nil || item.Session == nil || item.ParentID != root.Session.ID {
			continue
		}
		s := item.Session
		spawn := root.Spawns[item.SpawnKey]
		task := cmp.Or(spawn.Task, derefString(s.FirstPrompt))
		result := cmp.Or(item.Result, derefString(s.Summary))
		status := session.SubagentReturned
		if item.Stopped {
			status = session.SubagentAborted
		} else if item.InTurn {
			status = session.SubagentRunning
			if metadata != nil && metadata.LivenessChecked {
				if enrichment := metadata.Lookup(s.ID); enrichment == nil || enrichment.Live == "" {
					status = session.SubagentAborted
				}
			}
		}
		subagent := session.Subagent{
			ID:          s.ID,
			ParentID:    root.Session.ID,
			Name:        cmp.Or(derefString(s.Name), item.Name, s.ID),
			Model:       s.Model,
			Status:      status,
			Task:        session.Truncate(task, session.TruncateTextLimit),
			Result:      session.Truncate(result, session.TruncateTextLimit),
			DurationMs:  s.DurationMs,
			ToolUses:    s.ToolUses,
			Commands:    item.Commands,
			Tokens:      s.Tokens,
			TokensKnown: s.TokensKnown,
			Cost:        s.Cost,
		}
		if spawn.Turn != nil {
			turn := *spawn.Turn
			subagent.SpawnedAtTurn = &turn
		}
		linkSubagentDigest(root.Session, item.SpawnKey, subagent)
		subagents = append(subagents, subagent)
	}
	return subagents
}

func linkSubagentDigest(parent *session.Session, spawnKey string, subagent session.Subagent) {
	if parent == nil || spawnKey == "" {
		return
	}
	for i := range parent.Digest {
		if parent.Digest[i].Category == session.DigestSubagent && parent.Digest[i].SpawnKey == spawnKey && parent.Digest[i].SubagentID == "" {
			parent.Digest[i].SubagentID = subagent.ID
			parent.Digest[i].Description = subagent.Name
			return
		}
	}
}
