package archetype

import "math"

type Signal struct {
	Key    string   `json:"key"`
	Label  string   `json:"label"`
	Value  *float64 `json:"value"`
	Pull   *float64 `json:"pull"`
	Toward string   `json:"toward"`
	Weight int      `json:"weight"`
	Reason string   `json:"reason,omitempty"`
}
type Axis struct {
	Pair       string   `json:"pair"`
	First      string   `json:"first"`
	Second     string   `json:"second"`
	Letter     string   `json:"letter"`
	Score      *float64 `json:"score"`
	Strength   *float64 `json:"strength"`
	Borderline bool     `json:"borderline"`
	Signals    []Signal `json:"signals"`
}
type Type struct {
	Code        string `json:"code"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Axes        []Axis `json:"axes"`
}
type rule struct {
	key, label    string
	mid, max, min float64
	reverse       bool
	weight        int
}

var axes = []struct {
	pair, first, second string
	rules               []rule
}{
	{"EI", "Ensemble", "Immersed", []rule{{"depth", "Sessions at once", 1.5, 3, 1, false, 2}, {"reposPerDay", "Repos per day", 2, 5, 1, false, 1}, {"withSub", "Sessions with subagents", .15, 1, 0, false, 1}, {"compacted", "Sessions compacted", .25, 1, 0, true, 1}}},
	{"SN", "Shipper", "Navigator", []rule{{"closed", "Sessions with a commit or PR", .5, 1, 0, false, 2}, {"withEdits", "Sessions with edits", .5, 1, 0, false, 1}}},
	{"TF", "Test-led", "Feel-led", []rule{{"editedTested", "Editing sessions tested", .5, 1, 0, false, 2}, {"testRunsPerRound", "Test/build runs per round", .5, 3, 0, false, 1}, {"browser", "Sessions with recorded browser activity", .15, 1, 0, false, 1}}},
	{"JP", "Judge", "Patron", []rule{{"youShare", "Decisions made by you", .5, 1, 0, false, 2}, {"turnTime", "Agent minutes per round", 2, 10, 0, true, 1}, {"rounds", "Rounds per session", 6, 20, 0, false, 1}, {"withAsk", "Sessions asking you", .2, 1, 0, false, 1}, {"withSkill", "Sessions using skills", .3, 1, 0, false, 1}}},
}

func Lean(x, mid, maximum, minimum float64) float64 {
	if x <= minimum {
		return 0
	}
	if x >= maximum {
		return 1
	}
	if x <= mid {
		return .5 * (x - minimum) / (mid - minimum)
	}
	return .5 + .5*(x-mid)/(maximum-mid)
}
func Score(m Metrics) Type {
	result := Type{Axes: []Axis{}}
	for _, spec := range axes {
		axis := Axis{Pair: spec.pair, First: spec.first, Second: spec.second, Signals: []Signal{}}
		sum, weights := 0.0, 0.0
		for _, r := range spec.rules {
			signal := Signal{Key: r.key, Label: r.label, Value: m[r.key], Weight: r.weight, Toward: spec.pair[:1]}
			if r.reverse {
				signal.Toward = spec.pair[1:]
			}
			switch {
			case r.key == "browser":
				signal.Reason = "left out of scoring: observed share is a lower bound; browser detection is incomplete"
				if signal.Value == nil || *signal.Value == 0 {
					signal.Reason = "left out: no recognized browser evidence; usage is unknown"
				}
			case r.key == "youShare" && (m["decisions"] == nil || *m["decisions"] < 5):
				signal.Reason = "left out: needs at least 5 cited decisions"
			case r.key == "editedTested" && signal.Value == nil:
				signal.Reason = "left out: needs at least 1 editing session with recorded commands"
			case signal.Value == nil:
				signal.Reason = "left out: not recorded for these sessions"
			default:
				pull := Lean(*signal.Value, r.mid, r.max, r.min)
				if r.reverse {
					pull = 1 - pull
				}
				signal.Pull = number(pull)
				sum += pull * float64(r.weight)
				weights += float64(r.weight)
			}
			axis.Signals = append(axis.Signals, signal)
		}
		if weights > 0 {
			score := sum / weights
			axis.Score = number(score)
			axis.Letter = spec.pair[:1]
			if score < .5 {
				axis.Letter = spec.pair[1:]
			}
			axis.Strength = number(math.Max(score, 1-score))
			axis.Borderline = math.Abs(score-.5) <= .03+1e-9
		} else {
			axis.Letter = "?"
		}
		result.Code += axis.Letter
		result.Axes = append(result.Axes, axis)
	}
	if name, ok := names[result.Code]; ok {
		result.Name = name[0]
		result.Description = name[1]
	} else {
		result.Name = "Still taking shape"
		result.Description = "More recorded activity is needed to describe every axis."
	}
	return result
}
