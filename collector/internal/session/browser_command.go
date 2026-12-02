package session

import (
	"regexp"
	"strings"
)

var inlineBrowserHeredoc = regexp.MustCompile(`^(?:\S*/)?(?:node|nodejs|python[0-9.]*)\s+(?:(?:--input-type=module|-u|-B|-)\s+)*<<-?\s*['"]?(\w+)['"]?\s*$`)
var inlineBrowserEval = regexp.MustCompile(`^(?:\S*/)?(?:node|nodejs|python[0-9.]*)\s+(?:--input-type=module\s+)?(?:-e|-c|--eval)\s+`)

func inlineBrowser(command string) bool {
	header, body, multiline := strings.Cut(command, "\n")
	for _, part := range CommandParts(header) {
		if match := inlineBrowserHeredoc.FindStringSubmatch(part); multiline && match != nil {
			if end := strings.Index("\n"+body, "\n"+match[1]); end >= 0 {
				tail := body[end+len(match[1]):]
				if tail == "" || strings.HasPrefix(tail, "\n") || strings.HasPrefix(tail, "\r\n") {
					return BrowserScript(body[:end])
				}
			}
		}
		if loc := inlineBrowserEval.FindStringIndex(part); loc != nil {
			script := strings.TrimSpace(part[loc[1]:])
			if len(script) >= 2 && (script[0] == '\'' || script[0] == '"') && script[len(script)-1] == script[0] && BrowserScript(script[1:len(script)-1]) {
				return true
			}
		}
	}
	return false
}

var browserCommandPattern = regexp.MustCompile(`^(?:\S*/)?(?:(?:npx\s+)?(?:playwright|puppeteer)|agent-browser|browser-use|screencapture)(?:\s|$)|^(?:chrome|chromium)\s+.*--headless|^(?:open|xdg-open)\s+https?://`)

// BrowserCommand recognizes recorded commands and inline interpreter input.
// It never opens script files or expands package aliases from the current repo.
func BrowserCommand(command string) bool {
	if inlineBrowser(command) {
		return true
	}
	header, _, _ := strings.Cut(command, "\n")
	if strings.Contains(header, "<<") {
		command = header
	}
	for _, part := range CommandParts(command) {
		if browserCommandPattern.MatchString(part) {
			return true
		}
	}
	return false
}

// Shell separators locate executable positions, so prose such as "echo playwright"
// does not count. Quoted separators are kept inside their original argument.
func CommandParts(command string) []string {
	var parts []string
	start := 0
	quote := rune(0)
	escaped := false
	for i, c := range command {
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && quote != '\'' {
			escaped = true
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if strings.ContainsRune(";&|\n", c) {
			parts = append(parts, strings.TrimSpace(command[start:i]))
			start = i + 1
		}
	}
	return append(parts, strings.TrimSpace(command[start:]))
}
