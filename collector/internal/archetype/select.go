package archetype

import (
	"cmp"
	"slices"
	"strconv"
)

const MaxSmallRounds = 2
const MaxSmallActiveMin = 2
const UnstableBelow = 5

type SmallRule struct {
	MaxRounds    int `json:"maxRounds"`
	MaxActiveMin int `json:"maxActiveMin"`
}
type Coverage struct {
	Listed        int       `json:"listed"`
	OutsideWindow int       `json:"outsideWindow"`
	Automation    int       `json:"automation"`
	Workers       int       `json:"workers"`
	Mirrors       int       `json:"mirrors"`
	NoRecord      int       `json:"noRecord"`
	ForkCopies    int       `json:"forkCopies"`
	TooSmall      int       `json:"tooSmall"`
	Kept          int       `json:"kept"`
	SmallRule     SmallRule `json:"smallRule"`
}

func Select(inputs []Skeleton, since, until int64, remoteClaudeIDs map[string]bool) ([]Skeleton, Coverage) {
	coverage := Coverage{Listed: len(inputs), SmallRule: SmallRule{MaxSmallRounds, MaxSmallActiveMin}}
	remoteClaude := make(map[string]bool, len(remoteClaudeIDs))
	for id, present := range remoteClaudeIDs {
		remoteClaude[id] = present
	}
	for _, s := range inputs {
		if s.Source != "local" && s.Agent == "claude" {
			remoteClaude[s.ID] = true
		}
	}
	families := map[string]Skeleton{}
	// Stable identity order also breaks equal-length fork ties independently of input order.
	ordered := slices.Clone(inputs)
	slices.SortFunc(ordered, func(a, b Skeleton) int {
		return cmp.Compare(a.Source+"\x00"+a.Agent+"\x00"+a.ID, b.Source+"\x00"+b.Agent+"\x00"+b.ID)
	})
	for _, s := range ordered {
		if s.Start < since || s.Start > until || len(s.Rounds) == 0 {
			coverage.OutsideWindow++
			continue
		}
		if s.Entrypoint == "sdk-cli" || s.Entrypoint == "codex_exec" {
			coverage.Automation++
			continue
		}
		if s.Worker {
			coverage.Workers++
			continue
		}
		if s.Source == "local" && s.Mirror && remoteClaude[s.ID] {
			coverage.Mirrors++
			continue
		}
		// Family collapse is deliberately source-scoped: equal timestamps on two
		// machines are not evidence that they are the same session.
		key := s.Source + "\x00" + s.Agent + "\x00" + strconv.FormatInt(s.Start, 10)
		if prior, ok := families[key]; ok {
			coverage.ForkCopies++
			if len(s.Rounds) <= len(prior.Rounds) {
				continue
			}
		}
		families[key] = s
	}
	kept := []Skeleton{}
	for _, s := range families {
		timed := false
		for _, r := range s.Rounds {
			timed = timed || r.Timed
		}
		if timed && len(s.Rounds) <= MaxSmallRounds && s.Active() < MaxSmallActiveMin {
			coverage.TooSmall++
			continue
		}
		kept = append(kept, s)
	}
	slices.SortFunc(kept, func(a, b Skeleton) int {
		return cmp.Or(cmp.Compare(a.Start, b.Start), cmp.Compare(a.Source+"\x00"+a.Agent+"\x00"+a.ID, b.Source+"\x00"+b.Agent+"\x00"+b.ID))
	})
	coverage.Kept = len(kept)
	return kept, coverage
}
