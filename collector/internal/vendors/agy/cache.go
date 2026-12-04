package agy

import (
	"fmt"
	"io/fs"
	"time"

	"github.com/centauri-ai/coslash/collector/internal/vendors"
)

// ParserVersion identifies the agy transcript and family assembly schema for ParseCache.
const ParserVersion = "agy-2"

type cachedTranscriptExtra struct {
	SubagentCalls []subagentCall `json:"subagentCalls,omitempty"`
	UnknownTypes  int            `json:"unknownTypes,omitempty"`
	InTurn        bool           `json:"inTurn,omitempty"`
	EOFUnpaired   int            `json:"eofUnpaired,omitempty"`
	Title         string         `json:"title,omitempty"`
	LastReply     string         `json:"lastReply,omitempty"`
	StartedAt     time.Time      `json:"startedAt,omitempty"`
	LastAt        time.Time      `json:"lastAt,omitempty"`
}

func transcriptFingerprint(id, path string, info fs.FileInfo) string {
	return fmt.Sprintf("%s:%s:%d:%d:%s", id, path, info.Size(), info.ModTime().UnixNano(), ParserVersion)
}

func transcriptCacheKey(id, path string, info fs.FileInfo) vendors.CacheKey {
	return vendors.CacheKey{
		Agent:       vendors.AgentAgy,
		Identity:    id,
		Version:     ParserVersion,
		Fingerprint: transcriptFingerprint(id, path, info),
	}
}

func lookupCachedConversation(key vendors.CacheKey) (*vendors.ParsedSession, cachedTranscriptExtra, bool) {
	cache := vendors.ActiveParseCache()
	if cache == nil {
		return nil, cachedTranscriptExtra{}, false
	}
	payload, ok := cache.Lookup(key)
	if !ok {
		return nil, cachedTranscriptExtra{}, false
	}
	var extra cachedTranscriptExtra
	parsed, err := vendors.DecodeParsedSession(payload, &extra)
	if err != nil || parsed == nil || parsed.Session == nil {
		return nil, cachedTranscriptExtra{}, false
	}
	return parsed, extra, true
}

func storeCachedConversation(key vendors.CacheKey, parsed *vendors.ParsedSession, extra cachedTranscriptExtra) {
	cache := vendors.ActiveParseCache()
	if cache == nil {
		return
	}
	payload, err := vendors.EncodeParsedSession(parsed, extra)
	if err != nil {
		return
	}
	_ = cache.Store(key, payload)
}
