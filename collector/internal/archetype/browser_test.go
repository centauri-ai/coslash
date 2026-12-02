package archetype

import (
	"github.com/centauri-ai/coslash/collector/internal/session"
	"testing"
	"time"
)

func TestBrowserObservationsAreLowerBoundsNotScoringEvidence(t *testing.T) {
	a, b := sample("a", 1000, 4, 3), sample("b", 5000, 4, 3)
	a.BrowserUse = true
	g := Profile([]Skeleton{a, b}, time.UTC)
	if g.Metrics["browser"] == nil || *g.Metrics["browser"] != .5 {
		t.Fatal(g.Metrics["browser"])
	}
	var signal Signal
	for _, s := range g.AMBTI.Axes[2].Signals {
		if s.Key == "browser" {
			signal = s
		}
	}
	if signal.Pull != nil || signal.Reason == "" {
		t.Fatal("incomplete browser coverage affected scoring")
	}
	before := g.AMBTI.Axes[2].Score
	a.BrowserUse = false
	after := Profile([]Skeleton{a, b}, time.UTC)
	if *before != *after.AMBTI.Axes[2].Score {
		t.Fatal("browser observations changed T/F")
	}
	value := &session.Session{Agent: "claude", BrowserUse: true}
	if !BuildSkeleton("local", value).BrowserUse {
		t.Fatal("local browser evidence lost")
	}
}

func TestPRHasNoSeparateShippingWeight(t *testing.T) {
	m := metricsFor("ESTJ")
	a := Score(m).Axes[1]
	m["withPR"] = number(0)
	b := Score(m).Axes[1]
	if len(a.Signals) != 2 || *a.Score != *b.Score {
		t.Fatal("PR activity counted separately")
	}
}
