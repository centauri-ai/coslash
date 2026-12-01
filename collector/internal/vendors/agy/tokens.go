package agy

import (
	"cmp"
	"maps"
	"slices"

	"github.com/centauri-ai/coslash/collector/internal/session"
)

const agyUnknownModel = "agy-unknown"

func applyTokens(s *session.Session, tr *transcript) {
	if s == nil {
		return
	}
	s.Tokens = map[string]session.ModelTokens{}
	var primaryModel string
	if tr != nil {
		settingsModel := normalizeModel(tr.SettingsModel)
		if len(tr.Usage) > 0 {
			for _, u := range tr.Usage {
				model := cmp.Or(normalizeModel(u.Model), settingsModel, agyUnknownModel)
				primaryModel = model
				entry := s.Tokens[model]
				entry.InputTokens += u.Input
				entry.OutputTokens += u.Output
				entry.CacheReadInputTokens += u.CacheRead
				s.Tokens[model] = entry
			}
			last := tr.Usage[len(tr.Usage)-1]
			if ctxTokens := session.ContextTokens(last.Input, last.CacheRead, 0); ctxTokens > 0 {
				s.ContextTokens = &ctxTokens
			}
		} else if settingsModel != "" {
			primaryModel = settingsModel
		}
	}
	if primaryModel != "" {
		s.Model = &primaryModel
		s.ContextWindow = session.ContextWindowFor(primaryModel)
	}
	s.ObservedModels = slices.Sorted(maps.Keys(s.Tokens))
	s.TokensKnown = len(s.Tokens) > 0
	session.AttachCost(s, nil)
	if s.UnpricedModels == nil {
		s.UnpricedModels = []string{}
	}
}
