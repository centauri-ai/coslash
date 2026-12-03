package archetype

import (
	"math"
	"slices"
	"sort"
	"time"
)

type Metrics map[string]*float64
type Spread [5]float64
type RoundProfile struct {
	Prompt     *float64 `json:"plen"`
	Answer     *float64 `json:"alen"`
	Work       *float64 `json:"d"`
	Wait       *float64 `json:"wait"`
	WorkSpread *Spread  `json:"dSpread"`
	WaitSpread *Spread  `json:"waitSpread"`
	Ask        float64  `json:"ask"`
	Sub        float64  `json:"sub"`
	Plan       float64  `json:"plan"`
	Comp       float64  `json:"comp"`
	You        float64  `json:"you"`
	Agent      float64  `json:"agent"`
}
type Milestone struct {
	Share *float64 `json:"share"`
	At    *float64 `json:"at"`
}
type Group struct {
	Sessions   int                  `json:"sessions"`
	Metrics    Metrics              `json:"metrics"`
	Rounds     []RoundProfile       `json:"rounds"`
	Milestones map[string]Milestone `json:"milestones"`
	AMBTI      Type                 `json:"ambti"`
}

func number(v float64) *float64 { return &v }
func Quantile(values []float64, p float64) *float64 {
	if len(values) == 0 {
		return nil
	}
	sorted := slices.Clone(values)
	sort.Float64s(sorted)
	pos := math.Max(0, math.Min(1, p)) * float64(len(sorted)-1)
	low := int(pos)
	high := min(low+1, len(sorted)-1)
	return number(sorted[low] + (sorted[high]-sorted[low])*(pos-float64(low)))
}
func spread(values []float64) *Spread {
	if len(values) == 0 {
		return nil
	}
	return &Spread{*Quantile(values, .1), *Quantile(values, .25), *Quantile(values, .5), *Quantile(values, .75), *Quantile(values, .9)}
}
func share(hits, total int) *float64 {
	if total == 0 {
		return nil
	}
	return number(float64(hits) / float64(total))
}
func gap(rounds []Round, i int) (float64, bool) {
	if i+1 >= len(rounds) || !rounds[i].Timed {
		return 0, false
	}
	value := float64(rounds[i+1].Start-rounds[i].End) / 60000
	return value, value >= 0 && value <= 120
}
func Profile(sessions []Skeleton, location *time.Location) Group {
	g := Group{Sessions: len(sessions), Metrics: Metrics{}, Rounds: []RoundProfile{}, Milestones: map[string]Milestone{}}
	m := g.Metrics
	samples := map[string][]float64{}
	hits, totals := map[string]int{}, map[string]int{}
	addShare := func(key string, available, hit bool) {
		if available {
			totals[key]++
			if hit {
				hits[key]++
			}
		}
	}
	tests, totalTestRounds, decisions, you := 0, 0, 0, 0
	costSum, knownActive := 0.0, 0.0
	for _, s := range sessions {
		n := len(s.Rounds)
		samples["rounds"] = append(samples["rounds"], float64(n))
		timed := 0
		ask := false
		for i, r := range s.Rounds {
			ask = ask || r.Ask
			if r.Timed {
				samples["turnTime"] = append(samples["turnTime"], float64(r.End-r.Start)/60000)
				timed++
			}
			if v, ok := gap(s.Rounds, i); ok {
				samples["replyGap"] = append(samples["replyGap"], v)
			}
		}
		if timed > 0 {
			samples["active"] = append(samples["active"], s.Active())
			samples["wall"] = append(samples["wall"], float64(s.End-s.Start)/60000)
		}
		if s.Available.Tools && n > 0 {
			samples["toolsPerPrompt"] = append(samples["toolsPerPrompt"], float64(s.Tools)/float64(n))
		}
		addShare("withEdits", s.Available.Edits, s.Files > 0)
		addShare("closed", s.Available.Commands, s.Commits > 0 || s.PRs > 0)
		addShare("withPR", s.Available.Commands, s.PRs > 0)
		addShare("withSkill", s.Available.Skills, s.Skills > 0)
		addShare("withSub", s.Available.Subagents, s.Subs > 0)
		addShare("withAsk", s.Available.Ask, ask)
		addShare("compacted", s.Available.Compactions, s.Compactions > 0)
		addShare("browser", true, s.BrowserUse || s.Commands.Count["browser"] > 0)
		if s.Available.Edits && s.Files > 0 {
			samples["filesPerEditingSession"] = append(samples["filesPerEditingSession"], float64(s.Files))
			addShare("editedTested", s.Available.Commands, s.Commands.Count["testBuild"] > 0)
		}
		if s.Available.Commands {
			tests += s.Commands.Count["testBuild"]
			totalTestRounds += n
		}
		if s.Cost != nil {
			samples["cost"] = append(samples["cost"], *s.Cost)
			if timed > 0 {
				costSum += *s.Cost
				knownActive += s.Active()
			}
		}
		decisions += len(s.Decisions)
		for _, d := range s.Decisions {
			if d.ByYou {
				you++
			}
		}
		for _, class := range []string{"testBuild", "browser", "commit", "push", "pr"} {
			addShare("milestone:"+class, s.Available.Commands, s.Commands.Count[class] > 0)
			if v, ok := s.Commands.First[class]; ok {
				samples["milestone:"+class] = append(samples["milestone:"+class], v)
			}
		}
	}
	for _, key := range []string{"rounds", "turnTime", "replyGap", "wall", "active", "toolsPerPrompt", "filesPerEditingSession", "cost"} {
		m[key] = Quantile(samples[key], .5)
	}
	for _, key := range []string{"withEdits", "closed", "withPR", "withSkill", "withSub", "withAsk", "compacted", "browser", "editedTested"} {
		m[key] = share(hits[key], totals[key])
	}
	m["testRunsPerRound"] = share(tests, totalTestRounds)
	m["costP75"] = Quantile(samples["cost"], .75)
	m["costPerActiveHour"] = nil
	if knownActive > 0 {
		m["costPerActiveHour"] = number(costSum / (knownActive / 60))
	}
	m["decisions"] = number(float64(decisions))
	m["youShare"] = share(you, decisions)
	m["keyDecisionsPerSession"] = share(decisions, len(sessions))
	for _, class := range []string{"testBuild", "browser", "commit", "push", "pr"} {
		g.Milestones[class] = Milestone{share(hits["milestone:"+class], totals["milestone:"+class]), Quantile(samples["milestone:"+class], .5)}
	}
	if m["rounds"] != nil {
		n := max(1, int(math.Round(*m["rounds"])))
		g.Rounds = make([]RoundProfile, n)
		type bin struct {
			prompt, answer, work, wait  []float64
			total, ask, sub, plan, comp int
			you, agent                  float64
		}
		bins := make([]bin, n)
		for _, s := range sessions {
			for i, r := range s.Rounds {
				b := &bins[min(n-1, int((float64(i)+.5)/float64(len(s.Rounds))*float64(n)))]
				b.total++
				b.prompt = append(b.prompt, float64(r.Prompt))
				b.answer = append(b.answer, float64(r.Answer))
				if r.Timed {
					b.work = append(b.work, float64(r.End-r.Start)/60000)
				}
				if v, ok := gap(s.Rounds, i); ok {
					b.wait = append(b.wait, v)
				}
				if r.Ask {
					b.ask++
				}
				if r.Sub {
					b.sub++
				}
				if r.Plan {
					b.plan++
				}
				if r.Comp {
					b.comp++
				}
				for _, d := range s.Decisions {
					if d.Turn == r.Turn {
						if d.ByYou {
							b.you++
						} else {
							b.agent++
						}
					}
				}
			}
		}
		for i, b := range bins {
			r := RoundProfile{Prompt: Quantile(b.prompt, .5), Answer: Quantile(b.answer, .5), Work: Quantile(b.work, .5), Wait: Quantile(b.wait, .5), WorkSpread: spread(b.work), WaitSpread: spread(b.wait), You: b.you / float64(len(sessions)), Agent: b.agent / float64(len(sessions))}
			if b.total > 0 {
				r.Ask = float64(b.ask) / float64(b.total)
				r.Sub = float64(b.sub) / float64(b.total)
				r.Plan = float64(b.plan) / float64(b.total)
				r.Comp = float64(b.comp) / float64(b.total)
			}
			g.Rounds[i] = r
		}
	}
	crossSession(sessions, m, location)
	g.AMBTI = Score(m)
	return g
}

type window struct {
	start, end int64
	session    int
}

func nextLocalDay(from int64, location *time.Location) int64 {
	local := time.UnixMilli(from).In(location)
	year, month, day := local.Date()
	nextDate := time.Date(year, month, day+1, 0, 0, 0, 0, time.UTC)
	next := time.Date(nextDate.Year(), nextDate.Month(), nextDate.Day(), 0, 0, 0, 0, location)
	ny, nm, nd := next.In(location).Date()
	if next.UnixMilli() > from && ny == nextDate.Year() && nm == nextDate.Month() && nd == nextDate.Day() {
		return next.UnixMilli()
	}

	// A skipped midnight can normalize to the previous date. Find the first
	// instant after from whose local date changes instead of trusting that value.
	sameDay := func(at int64) bool {
		y, m, d := time.UnixMilli(at).In(location).Date()
		return y == year && m == month && d == day
	}
	lo, hi := from, from+int64(time.Hour/time.Millisecond)
	for sameDay(hi) {
		lo, hi = hi, hi+int64(time.Hour/time.Millisecond)
	}
	for lo+1 < hi {
		mid := lo + (hi-lo)/2
		if sameDay(mid) {
			lo = mid
		} else {
			hi = mid
		}
	}
	return hi
}

// Depth averages each day's peak: the most sessions running together for at least
// 5 minutes that day. Days with under 30 minutes of running time are skipped.
func Depth(windows []window, location *time.Location) *float64 {
	type boundary struct {
		at             int64
		session, delta int
	}
	events := make([]boundary, 0, len(windows)*2)
	for _, w := range windows {
		if w.end > w.start {
			events = append(events, boundary{w.start, w.session, 1}, boundary{w.end, w.session, -1})
		}
	}
	if len(events) == 0 {
		return nil
	}
	sort.Slice(events, func(i, j int) bool { return events[i].at < events[j].at })
	counts := map[int]int{}
	active := 0
	last := events[0].at
	timeByCount := map[int64][]int64{}
	for i := 0; i < len(events); {
		at := events[i].at
		for from := last; active > 0 && from < at; {
			local := time.UnixMilli(from).In(location)
			day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC).UnixMilli()
			to := min(at, nextLocalDay(from, location))
			byCount := timeByCount[day]
			for len(byCount) <= active {
				byCount = append(byCount, 0)
			}
			byCount[active] += to - from
			timeByCount[day] = byCount
			from = to
		}
		for i < len(events) && events[i].at == at {
			e := events[i]
			before := counts[e.session]
			counts[e.session] += e.delta
			if before == 0 && counts[e.session] > 0 {
				active++
			}
			if before > 0 && counts[e.session] == 0 {
				active--
			}
			i++
		}
		last = at
	}
	peaks, days := 0, 0
	for _, byCount := range timeByCount {
		running, peak := int64(0), 0
		for k := len(byCount) - 1; k >= 1; k-- {
			running += byCount[k]
			if peak == 0 && running >= 5*60000 {
				peak = k
			}
		}
		if running >= 30*60000 {
			peaks += peak
			days++
		}
	}
	if days == 0 {
		return nil
	}
	return number(float64(peaks) / float64(days))
}
func crossSession(sessions []Skeleton, m Metrics, location *time.Location) {
	if location == nil {
		location = time.UTC
	}
	windows := []window{}
	timed := map[int]bool{}
	days := map[string]map[string]bool{}
	for i, s := range sessions {
		for _, r := range s.Rounds {
			if r.Timed && r.End > r.Start {
				windows = append(windows, window{r.Start, r.End, i})
				timed[i] = true
				if s.Repo != "" {
					for at := r.Start; at < r.End; {
						day := time.UnixMilli(at).In(location)
						key := day.Format("2006-01-02")
						if days[key] == nil {
							days[key] = map[string]bool{}
						}
						days[key][s.Repo] = true
						at = nextLocalDay(at, location)
					}
				}
			}
		}
	}
	m["depth"] = Depth(windows, location)
	m["reposPerDay"] = nil
	if len(days) > 0 {
		total := 0
		for _, repos := range days {
			total += len(repos)
		}
		m["reposPerDay"] = number(float64(total) / float64(len(days)))
	}
	sort.Slice(windows, func(i, j int) bool { return windows[i].start < windows[j].start })
	parallel, same := map[int]bool{}, map[int]bool{}
	active := []window{}
	for _, w := range windows {
		retained := active[:0]
		for _, a := range active {
			if a.end <= w.start {
				continue
			}
			retained = append(retained, a)
			if a.session == w.session {
				continue
			}
			parallel[a.session] = true
			parallel[w.session] = true
			sa, sw := sessions[a.session], sessions[w.session]
			if sa.Repo != "" && sa.Repo == sw.Repo && sa.Agent != sw.Agent {
				same[a.session] = true
				same[w.session] = true
			}
		}
		active = append(retained, w)
	}
	m["parallel"] = share(len(parallel), len(timed))
	m["sameRepo"] = share(len(same), len(timed))
	m["handoffs"] = nil
	if len(timed) > 0 {
		handoffs := 0
		for i, s := range sessions {
			if !timed[i] || s.Repo == "" {
				continue
			}
			for j, other := range sessions {
				if i != j && timed[j] && s.Agent != other.Agent && s.Repo == other.Repo && other.Start >= s.End && other.Start-s.End <= 30*60000 {
					handoffs++
					break
				}
			}
		}
		m["handoffs"] = number(float64(handoffs))
	}
}
