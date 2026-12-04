package session

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAttachCostPreservesAuthoritativeZero(t *testing.T) {
	s := &Session{}
	zero := 0.0
	AttachCost(s, &zero)
	if s.Cost == nil || *s.Cost != 0 {
		t.Fatalf("cost = %v, want non-nil zero", s.Cost)
	}
}

func TestAttachCostDoesNotMarkAuthoritativeCostIncomplete(t *testing.T) {
	cost := 1.25
	s := &Session{Tokens: map[string]ModelTokens{
		"gpt-5":          {InputTokens: 100, Cost: .75},
		"unlisted-model": {InputTokens: 100},
	}}
	AttachCost(s, &cost)
	if s.Cost == nil || *s.Cost != cost || s.UnpricedModels == nil || len(s.UnpricedModels) != 0 {
		t.Fatalf("cost = %v, unpriced = %#v; want authoritative cost and empty unpriced list", s.Cost, s.UnpricedModels)
	}
	if got := s.Tokens["gpt-5"].Cost; got != .75 {
		t.Fatalf("model cost = %v, want authoritative provider cost 0.75", got)
	}
}

func TestAttachCostEstimatesWhenTokenRowsExist(t *testing.T) {
	s := &Session{Tokens: map[string]ModelTokens{"gpt-5": {InputTokens: 1_000_000}}}
	AttachCost(s, nil)
	if s.Cost == nil {
		t.Fatal("cost is nil, want estimate")
	}
	if used := s.Tokens["gpt-5"]; used.Cost <= 0 || used.Cost != *s.Cost {
		t.Fatalf("model cost = %v, aggregate = %v; want matching positive estimates", used.Cost, *s.Cost)
	}
}

func TestAttachCostLeavesCostUnknownWithoutRecordedCostOrTokens(t *testing.T) {
	s := &Session{}
	AttachCost(s, nil)
	if s.Cost != nil {
		t.Fatalf("cost = %v, want nil", s.Cost)
	}
}

func TestCloneDeepCopiesFileEditChangeIDs(t *testing.T) {
	source := &Session{SessionDetails: SessionDetails{FileEdits: []FileEdit{
		FileEditWithIdentifiedChanges("example.go", 1, 1, 1, false, []string{"change-1"}, nil),
	}}}

	cloned := Clone(source)
	cloned.FileEdits[0].ChangeIDs[0] = "changed"

	if got := source.FileEdits[0].ChangeIDs[0]; got != "change-1" {
		t.Fatalf("source change ID = %q, want %q", got, "change-1")
	}
}

func TestCloneKeepsNilAndEmptyCollectionsDistinct(t *testing.T) {
	empty := Clone(&Session{Tokens: map[string]ModelTokens{}, SessionDetails: SessionDetails{Commits: []string{}}})
	if empty.Tokens == nil || empty.Commits == nil {
		t.Fatalf("empty collections became nil: tokens=%v commits=%v", empty.Tokens, empty.Commits)
	}
	absent := Clone(&Session{})
	if absent.Tokens != nil || absent.Commits != nil {
		t.Fatalf("nil collections became empty: tokens=%v commits=%v", absent.Tokens, absent.Commits)
	}
}

func TestLocalSSHMirrorIsNotSerialized(t *testing.T) {
	encoded, err := json.Marshal(Session{LocalSSHMirror: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "LocalSSHMirror") {
		t.Fatalf("local SSH mirror marker serialized: %s", encoded)
	}
}

func TestComposer25FastPricing(t *testing.T) {
	tokens := map[string]ModelTokens{
		"composer-2.5-fast": {InputTokens: 1_000_000, OutputTokens: 1_000_000},
	}
	if got := EstimatedCost(tokens); got != 18 {
		t.Fatalf("cost = %v, want 18", got)
	}
}

func TestPiAccountingAndContextClone(t *testing.T) {
	cost := 2.0
	source := &Session{TokensUnavailable: true, Cost: &cost, UnattributedTokens: &ModelTokens{InputTokens: 4}, TranscriptPath: "/private/transcript"}
	AttachCost(source, &cost)
	if source.Cost == nil || *source.Cost != 2 {
		t.Fatal("known cost lost with unavailable tokens")
	}
	source.CostUnavailable = true
	AttachCost(source, &cost)
	if source.Cost != nil {
		t.Fatal("unknown cost fabricated")
	}
	selected := true
	description := "selected context"
	source.Digest = []DigestEntry{{ContextSelected: &selected, ContextDescription: &description, Active: &selected, Inherited: &selected}}
	cloned := Clone(source)
	cloned.UnattributedTokens.InputTokens = 7
	*cloned.Digest[0].ContextSelected = false
	*cloned.Digest[0].ContextDescription = "changed"
	if source.UnattributedTokens.InputTokens != 4 || !*source.Digest[0].ContextSelected || *source.Digest[0].ContextDescription != description {
		t.Fatal("clone aliases private Pi details")
	}
	revision, err := LocalDetailRevision(t.Context(), *source)
	if err != nil {
		t.Fatal(err)
	}
	other, err := LocalDetailRevision(t.Context(), *cloned)
	if err != nil || revision == other {
		t.Fatal("selected context did not change detail revision")
	}
}

func TestAgyGeminiBareModelLookupAndExistingVendors(t *testing.T) {
	gemini4Want, ok := models["gemini/gemini-4-carbon"]
	if !ok {
		t.Fatal("models.json missing gemini/gemini-4-carbon")
	}
	usage := map[string]ModelTokens{"gemini-4-carbon": {InputTokens: 1, OutputTokens: 2, CacheReadInputTokens: 4}}
	wantCost := gemini4Want.Input + 2*gemini4Want.Output + 4*gemini4Want.CacheRead
	if got := EstimatedCost(usage); got != wantCost {
		t.Fatalf("Gemini estimate = %v, want %v", got, wantCost)
	}
	cases := []struct {
		model     string
		wantFound bool
		wantRef   string
	}{
		{model: "gemini-4-carbon", wantFound: true, wantRef: "gemini/gemini-4-carbon"},
		{model: "gemini-4-argon", wantFound: true, wantRef: "gemini/gemini-4-argon"},
		{model: "gemini-3.8-flash", wantFound: true, wantRef: "gemini-3.8-flash"},
		{model: "agy-unknown", wantFound: false},
		{model: "other/gemini-4-carbon", wantFound: false},
		{model: "claude-sonnet-4-5-20250929", wantFound: true},
		{model: "gpt-5", wantFound: true, wantRef: "gpt-5"},
		{model: "openai.gpt-5", wantFound: true, wantRef: "gpt-5"},
	}
	for _, tc := range cases {
		t.Run(tc.model, func(t *testing.T) {
			got, found := modelInfoFor(tc.model)
			if found != tc.wantFound {
				t.Fatalf("modelInfoFor(%q) found = %v, want %v", tc.model, found, tc.wantFound)
			}
			if !tc.wantFound {
				return
			}
			if tc.wantRef != "" {
				want := models[tc.wantRef]
				if got != want {
					t.Fatalf("modelInfoFor(%q) = %+v, want %+v", tc.model, got, want)
				}
			}
		})
	}
	window := ContextWindowFor("gemini-4-carbon")
	if window == nil || *window != gemini4Want.ContextWindow {
		t.Fatalf("ContextWindowFor(gemini-4-carbon) = %v, want %d", window, gemini4Want.ContextWindow)
	}
	unpriced := UnpricedModels(map[string]ModelTokens{
		"gemini-4-carbon": {InputTokens: 1_000_000},
		"agy-unknown":     {InputTokens: 100},
	})
	if len(unpriced) != 1 || unpriced[0] != "agy-unknown" {
		t.Fatalf("UnpricedModels = %v, want [agy-unknown]", unpriced)
	}
}
