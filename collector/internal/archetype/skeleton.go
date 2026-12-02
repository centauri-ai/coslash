package archetype

import (
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/centauri-ai/coslash/collector/internal/session"
)

type Round struct {
	Turn                 int
	Start, End           int64
	Timed                bool
	Prompt, Answer       int
	Ask, Sub, Plan, Comp bool
}
type Decision struct {
	Turn  int
	ByYou bool
}
type Commands struct {
	N     int
	Count map[string]int
	First map[string]float64
}
type Skeleton struct {
	Source, Agent, ID, Revision, Repo, Entrypoint         string
	Start, End                                            int64
	Worker, Mirror, BrowserUse                            bool
	Rounds                                                []Round
	Tools, Compactions, Files, Commits, PRs, Skills, Subs int
	Cost                                                  *float64
	Commands                                              Commands
	Decisions                                             []Decision
	Available                                             Availability
}

var cutMarker = regexp.MustCompile(`…?\s*\[(\d+) more chars truncated\]$`)

func promptLength(text string) int {
	match := cutMarker.FindStringSubmatchIndex(text)
	if match == nil {
		return utf8.RuneCountInString(text)
	}
	removed, _ := strconv.Atoi(text[match[2]:match[3]])
	return utf8.RuneCountInString(text[:match[0]]) + removed
}
func BuildSkeleton(source string, s *session.Session) Skeleton {
	out := Skeleton{Source: source, Agent: s.Agent, ID: s.ID, Revision: s.DetailRevision,
		Worker: s.AgentWorker, Mirror: s.LocalSSHMirror, BrowserUse: s.BrowserUse, Tools: s.ToolUses, Compactions: s.Compactions,
		Files: len(s.FileEdits), Commits: len(s.Commits), PRs: s.PullRequests, Skills: len(s.Skills), Subs: len(s.Subagents),
		Commands: Classify(s.Commands), Available: ForVendor(s.Agent)}
	if s.Entrypoint != nil {
		out.Entrypoint = *s.Entrypoint
	}
	repo := strings.ReplaceAll(s.WorkingDirectory, `\`, "/")
	if s.Repository != nil && *s.Repository != "" {
		repo = strings.TrimSuffix(*s.Repository, ".git")
	} else {
		for _, marker := range []string{"/.claude/worktrees/", "/.codex/worktrees/", "/.worktrees/"} {
			if i := strings.Index(repo, marker); i >= 0 {
				repo = repo[:i]
				break
			}
		}
	}
	out.Repo = path.Base(strings.TrimRight(repo, "/"))
	if repo == "" {
		out.Repo = ""
	}
	if s.Cost != nil {
		total := *s.Cost
		known := true
		for _, child := range s.Subagents {
			if child.Cost == nil {
				known = false
			} else {
				total += *child.Cost
			}
		}
		if known {
			out.Cost = &total
		}
	}
	turns := map[int]*Round{}
	for _, e := range s.Digest {
		turn := max(1, e.Turn)
		r := turns[turn]
		if r == nil {
			r = &Round{Turn: turn}
			turns[turn] = r
		}
		prompt := e.Category == session.DigestFirstPrompt || e.Category == session.DigestUser
		if prompt && e.Time > 0 && (r.Start == 0 || e.Time < r.Start) {
			r.Start = e.Time
			r.Prompt = promptLength(e.Description)
			if turn == 1 && s.FirstPrompt != nil {
				r.Prompt = utf8.RuneCountInString(*s.FirstPrompt)
			}
		}
		if !prompt && e.Time > 0 {
			r.End = max(r.End, e.Time)
			r.Timed = true
		}
		switch e.Category {
		case session.DigestQuestion:
			r.Ask = true
		case session.DigestSubagent:
			r.Sub = true
		case session.DigestTodos:
			r.Plan = true
		case session.DigestPlan:
			r.Plan = true
			r.Answer = utf8.RuneCountInString(e.Description)
		case session.DigestRecap:
			r.Answer = utf8.RuneCountInString(e.Description)
		case session.DigestCompaction:
			r.Comp = true
		}
	}
	for _, r := range turns {
		if r.Start == 0 {
			continue
		}
		if r.End < r.Start {
			r.Timed = false
			r.End = r.Start
		}
		out.Rounds = append(out.Rounds, *r)
	}
	sort.Slice(out.Rounds, func(i, j int) bool { return out.Rounds[i].Turn < out.Rounds[j].Turn })
	if len(out.Rounds) > 0 {
		out.Start = out.Rounds[0].Start
		for _, r := range out.Rounds {
			out.End = max(out.End, r.End, r.Start)
		}
	}
	if s.Synthesis != nil {
		for _, d := range s.Synthesis.Decisions {
			if d.Cited && len(d.Evidence) > 0 {
				out.Decisions = append(out.Decisions, Decision{Turn: d.Evidence[0].Turn, ByYou: d.ByYou})
			}
		}
	}
	return out
}
func (s Skeleton) Active() float64 {
	total := 0.0
	for _, r := range s.Rounds {
		if r.Timed {
			total += float64(r.End-r.Start) / 60000
		}
	}
	return total
}
