package archetype

import (
	"regexp"

	"github.com/centauri-ai/coslash/collector/internal/session"
)

var commandClasses = map[string]*regexp.Regexp{
	"testBuild": regexp.MustCompile(`^(?:\S*/)?(?:pytest|vitest|jest|tsc|eslint|ruff|mypy|golangci-lint|staticcheck)(?:\s|$)|^(?:go\s+(?:test|build|vet)|(?:npm|pnpm|yarn)\s+(?:run\s+)?(?:test|build|lint|typecheck)|make\s+(?:test|check|smoke|build|lint|release)|cargo\s+(?:test|build)|(?:npx\s+)?playwright\s+test)(?:\s|$)`),
	"push":      regexp.MustCompile(`^git\s+(?:(?:-C|-c|--git-dir|--work-tree)\s+\S+\s+)*push(?:\s|$)`),
}

func Classify(commands []string) Commands {
	out := Commands{N: len(commands), Count: map[string]int{}, First: map[string]float64{}}
	for i, command := range commands {
		hits := map[string]bool{}
		if session.BrowserCommand(command) {
			hits["browser"] = true
		}
		for _, part := range session.CommandParts(command) {
			for class, pattern := range commandClasses {
				if pattern.MatchString(part) {
					hits[class] = true
				}
			}
		}
		if len(session.ParseCommitAttempts(command)) > 0 {
			hits["commit"] = true
		}
		if session.IsPullRequestCreate(command) {
			hits["pr"] = true
		}
		for class := range hits {
			out.Count[class]++
			if _, exists := out.First[class]; !exists {
				out.First[class] = (float64(i) + 0.5) / float64(len(commands))
			}
		}
	}
	return out
}
