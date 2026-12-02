package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"log"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/centauri-ai/coslash/collector/internal/archetype"
	"github.com/centauri-ai/coslash/collector/internal/fullsessionrecord"
	"github.com/centauri-ai/coslash/collector/internal/remote"
	"github.com/centauri-ai/coslash/collector/internal/session"
	"github.com/centauri-ai/coslash/collector/internal/synthesis"
)

type archetypeSource struct {
	SourceID string `json:"sourceId"`
	Label    string `json:"label"`
	State    string `json:"state"`
}
type archetypeWindow struct {
	Since int64 `json:"since"`
	Until int64 `json:"until"`
}
type archetypeResponse struct {
	Partial       bool                       `json:"partial"`
	Sources       []archetypeSource          `json:"sources"`
	Window        archetypeWindow            `json:"window"`
	UnstableBelow int                        `json:"unstableBelow"`
	Coverage      archetype.Coverage         `json:"coverage"`
	Groups        map[string]archetype.Group `json:"groups"`
}
type archetypeRemoteKey struct{ Source, Agent, ID, Revision string }
type localArchetypeEntry struct {
	Skeleton archetype.Skeleton
	Activity int64
}
type archetypeHandler struct {
	synthesis       *synthesis.Manager
	remote          *remote.Manager
	now             func() time.Time
	mu              sync.Mutex
	key             [32]byte
	response        []byte
	remoteSkeletons map[archetypeRemoteKey]archetype.Skeleton
	local           []localArchetypeEntry
	localSince      int64
	localAt         time.Time
}

func newArchetypeHandler(mgr *synthesis.Manager, manager *remote.Manager) *archetypeHandler {
	return &archetypeHandler{synthesis: mgr, remote: manager, now: time.Now, remoteSkeletons: map[archetypeRemoteKey]archetype.Skeleton{}}
}

func (h *archetypeHandler) observeLocal(values []*session.Session, since int64, started time.Time) []localArchetypeEntry {
	entries := make([]localArchetypeEntry, 0, len(values))
	for _, s := range values {
		value := *s
		value.Synthesis = h.synthesis.Lookup(s.Agent, s.ID, synthesis.Revision(s))
		entries = append(entries, localArchetypeEntry{archetype.BuildSkeleton(localSourceID, &value), s.LastActivityTime})
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if started.Before(h.localAt) {
		return entries
	}
	if h.local != nil && since > h.localSince {
		seen := make(map[string]bool, len(entries))
		for _, e := range entries {
			seen[e.Skeleton.Agent+"\x00"+e.Skeleton.ID] = true
		}
		for _, e := range h.local {
			if e.Activity < since && !seen[e.Skeleton.Agent+"\x00"+e.Skeleton.ID] {
				entries = append(entries, e)
			}
		}
	} else {
		h.localSince = since
	}
	h.local, h.localAt = entries, started
	return entries
}

func (h *archetypeHandler) localInputs(ctx context.Context, since int64) ([]archetype.Skeleton, error) {
	h.mu.Lock()
	fresh := h.local != nil && h.localSince <= since && h.now().Sub(h.localAt) < time.Minute
	entries := h.local
	h.mu.Unlock()
	if !fresh {
		started := h.now()
		values, err := listSessions(ctx, since)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		entries = h.observeLocal(values, since, started)
	}
	inputs := make([]archetype.Skeleton, 0, len(entries))
	for _, e := range entries {
		if e.Activity >= since || e.Skeleton.Start >= since {
			inputs = append(inputs, e.Skeleton)
		}
	}
	return inputs, nil
}
func (h *archetypeHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	days := 14
	if raw := r.URL.Query().Get("window"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 90 {
			http.Error(w, "window must be between 1 and 90 days", http.StatusBadRequest)
			return
		}
		days = n
	}
	// A minute boundary keeps reopening cheap while letting sessions age out.
	now := h.now().Truncate(time.Minute)
	since := now.AddDate(0, 0, -days).UnixMilli()
	inputs, err := h.localInputs(r.Context(), since)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		log.Printf("archetype: list sessions: %v", err)
		http.Error(w, "could not load session archetype", http.StatusInternalServerError)
		return
	}
	response := archetypeResponse{Sources: []archetypeSource{{localSourceID, "Local Mac", "ok"}}, Window: archetypeWindow{since, now.UnixMilli()}, UnstableBelow: archetype.UnstableBelow, Groups: map[string]archetype.Group{}}
	noRecord := 0
	remoteClaudeIDs := map[string]bool{}
	nextRemote := map[archetypeRemoteKey]archetype.Skeleton{}
	if h.remote != nil {
		result := h.remote.ListView(since)
		if result.Health.SourceID != "" {
			response.Sources = append(response.Sources, archetypeSource{result.Health.SourceID, "SSH", string(result.Health.State)})
			response.Partial = result.Health.State != remote.StateOK
		}
		for _, row := range result.Sessions {
			if row.Key.Agent == "claude" {
				remoteClaudeIDs[row.Key.SourceSessionID] = true
			}
			if r.Context().Err() != nil {
				return
			}
			key := archetypeRemoteKey{row.Key.SourceID, row.Key.Agent, row.Key.SourceSessionID, row.RevisionID}
			h.mu.Lock()
			s, ok := h.remoteSkeletons[key]
			h.mu.Unlock()
			if !ok {
				record, err := h.remote.ReadLatestFullSession(key.Source, key.Agent, key.ID)
				if err != nil || record == nil {
					if err != nil {
						log.Printf("archetype: read remote full record: %v", err)
					}
					noRecord++
					continue
				}
				value, err := fullsessionrecord.ToSession(*record)
				if err != nil {
					log.Printf("archetype: decode remote session: %v", err)
					noRecord++
					continue
				}
				s = archetype.BuildSkeleton(key.Source, value)
				s.Revision = record.RevisionID
			}
			nextRemote[key] = s
			inputs = append(inputs, s)
		}
	}
	slices.SortFunc(inputs, func(a, b archetype.Skeleton) int { return sessionIdentityCompare(a, b) })
	keyData, _ := json.Marshal(struct {
		Days    int
		Minute  int64
		Partial bool
		Sources []archetypeSource
		Missing int
		Mirrors map[string]bool
		Inputs  []archetype.Skeleton
	}{days, now.UnixMilli(), response.Partial, response.Sources, noRecord, remoteClaudeIDs, inputs})
	key := sha256.Sum256(keyData)
	h.mu.Lock()
	cached := h.response
	hit := h.key == key && cached != nil
	h.mu.Unlock()
	if hit {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(cached)
		return
	}
	kept, coverage := archetype.Select(inputs, since, now.UnixMilli(), remoteClaudeIDs)
	coverage.Listed += noRecord
	coverage.NoRecord = noRecord
	response.Coverage = coverage
	response.Groups["all"] = archetype.Profile(kept, now.Location())
	groups := map[string][]archetype.Skeleton{}
	for _, s := range kept {
		groups[s.Agent] = append(groups[s.Agent], s)
	}
	for agent, group := range groups {
		response.Groups[agent] = archetype.Profile(group, now.Location())
	}
	payload, err := json.Marshal(response)
	if err != nil {
		log.Printf("archetype: encode: %v", err)
		http.Error(w, "could not load session archetype", http.StatusInternalServerError)
		return
	}
	if r.Context().Err() != nil {
		return
	}
	h.mu.Lock()
	h.key = key
	h.response = payload
	h.remoteSkeletons = nextRemote
	h.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(payload)
}
func sessionIdentityCompare(a, b archetype.Skeleton) int {
	return slices.Compare([]string{a.Source, a.Agent, a.ID}, []string{b.Source, b.Agent, b.ID})
}

var _ http.Handler = (*archetypeHandler)(nil)
