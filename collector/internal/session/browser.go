package session

import (
	"regexp"
	"strings"
)

// BrowserTool recognizes browser operations, not web searches or tool discovery.
func BrowserTool(name string) bool {
	name = strings.TrimPrefix(name, "tools.")
	if !strings.HasPrefix(name, "mcp__") {
		return false
	}
	end := strings.LastIndex(name, "__")
	if end < 5 {
		return false
	}
	server, action := name[:end], name[end+2:]
	if !strings.Contains(server, "browser") && !strings.Contains(server, "playwright") && !strings.Contains(server, "chrome") && !strings.Contains(server, "puppeteer") {
		return false
	}
	switch action {
	case "browser_navigate", "browser_click", "browser_snapshot", "browser_take_screenshot", "browser_evaluate", "browser_run_code", "browser_fill_form", "browser_type", "browser_wait_for", "navigate", "read_page", "computer", "javascript_tool", "puppeteer_navigate", "puppeteer_screenshot", "puppeteer_click", "puppeteer_evaluate", "navigate_page", "take_snapshot", "take_screenshot", "evaluate_script", "click", "fill", "wait_for":
		return true
	}
	return false
}

var browserToolCall = regexp.MustCompile(`\btools\.(mcp__\w+)\s*\(`)
var browserImport = regexp.MustCompile(`\b(?:from\s*['"](?:@playwright/test|playwright(?:-core)?|puppeteer(?:-core)?)['"]|(?:require|import)\s*\(\s*['"](?:@playwright/test|playwright(?:-core)?|puppeteer(?:-core)?)['"]\s*\)|from\s+(?:playwright\.(?:sync_api|async_api)|selenium(?:\.[a-zA-Z_]\w*)*)\s+import\b|import\s+(?:playwright|selenium)\b)`)
var browserOperation = regexp.MustCompile(`\.\s*(?:goto|screenshot|navigate|newPage|new_page|launch|connect_over_cdp|Chrome|Firefox|Edge|Remote)\s*\(`)

// BrowserScript inspects recorded executable input only. Strings and comments
// cannot supply a tool invocation or operation; arbitrary script files stay opaque.
func BrowserScript(source string) bool {
	code := executableText(source)
	for _, match := range browserToolCall.FindAllStringSubmatchIndex(code, -1) {
		if BrowserTool(code[match[2]:match[3]]) {
			return true
		}
	}
	if !browserOperation.MatchString(code) {
		return false
	}
	for _, match := range browserImport.FindAllStringIndex(source, -1) {
		if code[match[0]] != ' ' {
			return true
		}
	}
	return false
}

func executableText(source string) string {
	code := []byte(source)
	for i := 0; i < len(source); {
		start := i
		switch {
		case source[i] == '#' || strings.HasPrefix(source[i:], "//"):
			for i < len(source) && source[i] != '\n' {
				i++
			}
		case strings.HasPrefix(source[i:], "/*"):
			i += 2
			for i < len(source) && !strings.HasPrefix(source[i:], "*/") {
				i++
			}
			i = min(len(source), i+2)
		case source[i] == '\'' || source[i] == '"' || source[i] == '`':
			quote := source[i : i+1]
			if strings.HasPrefix(source[i:], strings.Repeat(quote, 3)) {
				quote = strings.Repeat(quote, 3)
			}
			i += len(quote)
			for i < len(source) {
				if source[i] == '\\' {
					i = min(len(source), i+2)
					continue
				}
				if strings.HasPrefix(source[i:], quote) {
					i += len(quote)
					break
				}
				i++
			}
		default:
			i++
			continue
		}
		for j := start; j < i; j++ {
			if code[j] != '\n' {
				code[j] = ' '
			}
		}
	}
	return string(code)
}
