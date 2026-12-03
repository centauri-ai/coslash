package archetype

import (
	"bytes"
	"encoding/json"
	"flag"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/centauri-ai/coslash/collector/internal/session"
)

func TestCommandClasses(t *testing.T) {
	for _, tc := range []struct {
		command, class string
		want           bool
	}{
		{"go test ./...", "testBuild", true}, {"cd collector && go build ./...", "testBuild", true}, {"pnpm run typecheck", "testBuild", true}, {"make release", "testBuild", true}, {"npx playwright test", "browser", true}, {"open https://example.com", "browser", true}, {"git -C repo push origin main", "push", true}, {"git commit -m 'test'", "commit", true}, {"gh pr create --title test", "pr", true}, {"git log --grep commit", "commit", false}, {"echo playwright", "browser", false}, {"echo 'go test'", "testBuild", false}, {"echo 'x; playwright test'", "browser", false}, {"npm install", "testBuild", false},
	} {
		t.Run(tc.command, func(t *testing.T) {
			got := Classify([]string{"pwd", tc.command})
			if (got.Count[tc.class] > 0) != tc.want {
				t.Fatalf("got %+v", got)
			}
			if tc.want && got.First[tc.class] != .75 {
				t.Fatal(got.First)
			}
		})
	}
}
func TestSkeletonRoundsAndLengths(t *testing.T) {
	prompt := "日本語 prompt"
	s := &session.Session{Agent: "claude", SessionDetails: session.SessionDetails{FirstPrompt: &prompt, Digest: []session.DigestEntry{
		{Turn: 0, Category: "todos", Time: 90}, {Turn: 1, Category: "first_prompt", Description: "cut", Time: 100}, {Turn: 1, Category: "plan", Description: "a plan", Time: 200},
		{Turn: 2, Category: "user", Description: "世界… [300 more chars truncated]", Time: 300}, {Turn: 2, Category: "recap", Description: "done", Time: 500},
		{Turn: 3, Category: "user", Description: "untimed reply", Time: 600}, {Turn: 3, Category: "recap", Description: "done"}, {Turn: 4, Category: "recap", Time: 900},
	}}}
	got := BuildSkeleton("local", s)
	if len(got.Rounds) != 3 || got.Rounds[0].Prompt != 10 || !got.Rounds[0].Plan || got.Rounds[0].Answer != 6 || got.Rounds[1].Prompt != 302 || got.Rounds[2].Timed {
		t.Fatalf("%+v", got.Rounds)
	}
	if strings.Contains(string(mustJSON(t, got)), "日本語") {
		t.Fatal("skeleton retained text")
	}
}
func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func sample(id string, start int64, minutes float64, rounds int) Skeleton {
	s := Skeleton{ID: id, Source: "local", Agent: "claude", Start: start, End: start + int64(minutes*60000), Available: ForVendor("claude"), Commands: Classify(nil)}
	for i := 0; i < rounds; i++ {
		s.Rounds = append(s.Rounds, Round{Turn: i + 1, Start: start + int64(i)*60000, End: start + int64(i)*60000 + int64(minutes*60000/float64(rounds)), Timed: true})
	}
	return s
}
func TestSelectionOrderBoundariesAndFamilies(t *testing.T) {
	a := sample("a", 1000, 2, 2)
	fork := a
	fork.ID = "fork"
	fork.Rounds = append(slices.Clone(a.Rounds), Round{Turn: 3})
	auto := sample("auto", 2000, 1, 1)
	auto.Entrypoint = "sdk-cli"
	auto.Worker = true
	worker := sample("worker", 3000, 1, 1)
	worker.Worker = true
	tiny := sample("tiny", 4000, 1.999, 2)
	exact := sample("exact", 5000, 2, 2)
	untimed := sample("untimed", 6000, 0, 1)
	untimed.Rounds[0].Timed = false
	remoteCopy := a
	remoteCopy.Source = "remote"
	kept, c := Select([]Skeleton{a, fork, auto, worker, tiny, exact, untimed, remoteCopy}, 1, 999999, nil)
	if c.Automation != 1 || c.Workers != 1 || c.ForkCopies != 1 || c.TooSmall != 1 || len(kept) != 4 {
		t.Fatalf("%+v, %+v", c, kept)
	}
	mirror := sample("mirror", 7000, 4, 3)
	mirror.Mirror = true
	remote := mirror
	remote.Source = "ssh"
	_, c = Select([]Skeleton{mirror, remote}, 1, 999999, nil)
	if c.Mirrors != 1 {
		t.Fatal(c)
	}
	slices.Reverse(kept)
	again, _ := Select(kept, 1, 999999, nil)
	slices.Reverse(kept)
	if !reflect.DeepEqual(again, kept) {
		t.Fatal("selection depends on order")
	}
}
func TestDepthAgainstReference(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	zone := time.FixedZone("UTC+2", 2*3600)
	for n := 1; n <= 100; n++ {
		windows := []window{}
		for i := 0; i < n; i++ {
			start := rng.Int64N(3 * 1440)
			windows = append(windows, window{start * 60000, (start + 1 + rng.Int64N(120)) * 60000, i % 10})
		}
		minutesAtLeast := map[int64][]int{}
		for at := int64(0); at < 4*1440; at++ {
			active := map[int]bool{}
			for _, w := range windows {
				if w.start <= at*60000 && w.end > at*60000 {
					active[w.session] = true
				}
			}
			day := (at + 120) / 1440
			for len(minutesAtLeast[day]) <= len(active) {
				minutesAtLeast[day] = append(minutesAtLeast[day], 0)
			}
			for k := 1; k <= len(active); k++ {
				minutesAtLeast[day][k]++
			}
		}
		peaks, days := 0, 0
		for _, atLeast := range minutesAtLeast {
			if len(atLeast) < 2 || atLeast[1] < 30 {
				continue
			}
			peak := 1
			for k, minutes := range atLeast {
				if minutes >= 5 {
					peak = max(peak, k)
				}
			}
			peaks += peak
			days++
		}
		got := Depth(windows, zone)
		if days == 0 {
			if got != nil {
				t.Fatalf("n=%d depth=%v expected none", n, *got)
			}
			continue
		}
		if want := float64(peaks) / float64(days); got == nil || *got != want {
			t.Fatalf("n=%d depth=%v expected=%v", n, got, want)
		}
	}
}
func TestDepthAveragesDailyPeaks(t *testing.T) {
	const minute, day = int64(60000), int64(1440 * 60000)
	for _, tc := range []struct {
		name    string
		windows []window
		want    *float64
	}{
		{"a long solo session does not hide a parallel burst", []window{{0, 600 * minute, 0}, {60 * minute, 70 * minute, 1}, {60 * minute, 70 * minute, 2}}, number(3)},
		{"an overlap under five minutes is not a peak", []window{{0, 600 * minute, 0}, {60 * minute, 64 * minute, 1}}, number(1)},
		{"days average their peaks", []window{{0, 60 * minute, 0}, {0, 60 * minute, 1}, {day, day + 60*minute, 0}}, number(1.5)},
		{"days under thirty minutes are skipped", []window{{0, 29 * minute, 0}, {0, 29 * minute, 1}}, nil},
	} {
		if got := Depth(tc.windows, time.UTC); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}
func TestDepthAdvancesAcrossSkippedMidnight(t *testing.T) {
	zone, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2018, time.November, 4, 23, 30, 0, 0, zone).UnixMilli()
	end := time.Date(2018, time.November, 5, 0, 30, 0, 0, zone).UnixMilli()
	if got := Depth([]window{{start, end, 0}}, zone); !reflect.DeepEqual(got, number(1)) {
		t.Fatalf("got %v want 1", got)
	}
}
func TestMetricsMissingInputsAndQuantiles(t *testing.T) {
	for _, values := range [][]float64{{1}, {1, 2}, make([]float64, 100)} {
		q := spread(values)
		if q == nil || q[2] != *Quantile(values, .5) {
			t.Fatal(q)
		}
	}
	s := sample("a", 1, 3, 3)
	s.Available = Availability{}
	for i := range s.Rounds {
		s.Rounds[i].Timed = false
	}
	g := Profile([]Skeleton{s}, time.UTC)
	for _, key := range []string{"editedTested", "withSkill", "turnTime", "depth", "reposPerDay", "cost"} {
		if g.Metrics[key] != nil {
			t.Fatalf("%s should be unknown", key)
		}
	}
	if g.AMBTI.Axes[2].Score != nil || g.AMBTI.Axes[2].Letter != "?" {
		t.Fatal(g.AMBTI)
	}
}
func TestLeanMonotonicAndScoringNeeds(t *testing.T) {
	if Lean(0, 2, 6, 1) != 0 || Lean(2, 2, 6, 1) != .5 || Lean(7, 2, 6, 1) != 1 {
		t.Fatal("boundaries")
	}
	last := 0.0
	for i := 0; i <= 1000; i++ {
		v := Lean(float64(i)/100, 2, 6, 1)
		if v < last {
			t.Fatal("not monotonic")
		}
		last = v
	}
	m := Metrics{"depth": number(1.5), "reposPerDay": number(2), "withSub": number(.15), "compacted": number(.25), "decisions": number(4), "youShare": number(1)}
	g := Score(m)
	if !g.Axes[0].Borderline || g.Axes[0].Letter != "E" || g.Axes[3].Signals[0].Pull != nil {
		t.Fatal(g)
	}
}
func TestProfileReorderingAndTimeBoundaries(t *testing.T) {
	a := sample("a", 1000000, 3, 3)
	a.Repo = "repo"
	b := sample("b", 1060000, 3, 3)
	b.Agent = "codex"
	b.Repo = "repo"
	g := Profile([]Skeleton{a, b}, time.UTC)
	reverse := Profile([]Skeleton{b, a}, time.UTC)
	if !reflect.DeepEqual(g, reverse) {
		t.Fatal("profile depends on session order")
	}
	if *g.Metrics["parallel"] != 1 || *g.Metrics["sameRepo"] != 1 {
		t.Fatal(g.Metrics)
	}
	if _, ok := gap([]Round{{Timed: true, End: 1}, {Start: 1 + 120*60000}}, 0); !ok {
		t.Fatal("two hour gap excluded")
	}
	if _, ok := gap([]Round{{Timed: true, End: 1}, {Start: 2 + 120*60000}}, 0); ok {
		t.Fatal("parked gap included")
	}
}

func TestMirrorWithoutRemoteFullRecordStillExcluded(t *testing.T) {
	mirror := sample("mirror", 1000, 3, 3)
	mirror.Mirror = true
	kept, c := Select([]Skeleton{mirror}, 1, 999999, map[string]bool{"mirror": true})
	if len(kept) != 0 || c.Mirrors != 1 {
		t.Fatal(c)
	}
}

var update = flag.Bool("update", false, "rewrite testdata/groups.json")

// metricsFor puts every scored signal halfway between its neutral point and the extreme of code's letter.
func metricsFor(code string) Metrics {
	m := Metrics{"active": number(30), "wall": number(55), "replyGap": number(3), "toolsPerPrompt": number(17), "filesPerEditingSession": number(8), "cost": number(1.2), "costP75": number(2), "costPerActiveHour": number(2.4), "decisions": number(8), "keyDecisionsPerSession": number(4), "sameRepo": number(.25), "parallel": number(.5), "handoffs": number(2)}
	for i, axis := range axes {
		for _, r := range axis.rules {
			value := (r.min + r.mid) / 2
			if (code[i] == axis.pair[0]) != r.reverse {
				value = (r.mid + r.max) / 2
			}
			m[r.key] = number(value)
		}
	}
	return m
}
func TestScoreReachesEveryTypeAndExplainsMissingSignals(t *testing.T) {
	for bits := range 16 {
		code := ""
		for i, axis := range axes {
			code += string(axis.pair[bits>>i&1])
		}
		if got := Score(metricsFor(code)); got.Code != code || names[code][0] != got.Name {
			t.Fatalf("want %s got %+v", code, got)
		}
	}
	for i, spec := range axes {
		m := metricsFor("ESTJ")
		for _, r := range spec.rules {
			m[r.key] = number(r.mid)
		}
		if axis := Score(m).Axes[i]; !axis.Borderline || axis.Letter != spec.pair[:1] {
			t.Fatalf("%s: %+v", spec.pair, axis)
		}
	}
	m := metricsFor("ESTJ")
	m["decisions"], m["editedTested"] = number(4), nil
	for _, r := range axes[0].rules {
		m[r.key] = nil
	}
	got := Score(m)
	if got.Code != "?STJ" || got.Axes[0].Signals[0].Reason != "left out: not recorded for these sessions" || got.Axes[2].Signals[0].Reason != "left out: needs at least 1 editing session with recorded commands" || got.Axes[3].Signals[0].Reason != "left out: needs at least 5 cited decisions" {
		t.Fatalf("%+v", got)
	}
}

// TestSharedGroups pins the Go-scored groups that the frontend tests render.
func TestSharedGroups(t *testing.T) {
	group := func(m Metrics, timed bool) Group {
		g := Group{Sessions: 12, Metrics: m, Milestones: map[string]Milestone{}, AMBTI: Score(m)}
		for i := range 6 {
			r := RoundProfile{Prompt: number(120 + float64(i)*10), Answer: number(240), Ask: .5, Sub: .3, Comp: .2, You: .4, Agent: .3}
			if timed {
				r.Work, r.Wait, r.WorkSpread, r.WaitSpread = number(3), number(2), &Spread{1, 2, 3, 4, 5}, &Spread{.5, 1, 2, 3, 4}
			}
			g.Rounds = append(g.Rounds, r)
		}
		for _, class := range []string{"testBuild", "browser", "commit", "push", "pr"} {
			g.Milestones[class] = Milestone{Share: number(.7), At: number(.65)}
		}
		return g
	}
	groups := map[string]Group{}
	for _, code := range []string{"ESTJ", "INTJ", "INTP"} {
		groups[code] = group(metricsFor(code), true)
	}
	m := metricsFor("ESTJ")
	for _, r := range axes[0].rules {
		m[r.key] = number(r.mid)
	}
	groups["borderline-EI"] = group(m, true)
	m = metricsFor("INTJ")
	m["decisions"] = number(4)
	groups["left-out-decisions"] = group(m, true)
	m = metricsFor("ESTJ")
	for _, r := range axes[2].rules {
		m[r.key] = nil
	}
	groups["axis-unavailable"] = group(m, true)
	m = metricsFor("ESTJ")
	for _, key := range []string{"turnTime", "replyGap", "depth", "reposPerDay", "sameRepo", "handoffs", "active", "wall"} {
		m[key] = nil
	}
	groups["untimed"] = group(m, false)
	got := append(mustJSON(t, groups), '\n')
	path := filepath.Join("testdata", "groups.json")
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("testdata/groups.json is stale; run go test ./internal/archetype -run TestSharedGroups -update")
	}
}
func BenchmarkProfile1000(b *testing.B) {
	sessions := make([]Skeleton, 1000)
	for i := range sessions {
		sessions[i] = sample("session", int64(i)*60000, 10, 6)
		sessions[i].Repo = "repo"
	}
	b.ResetTimer()
	for b.Loop() {
		Profile(sessions, nil)
	}
}
