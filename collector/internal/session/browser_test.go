package session

import "testing"

func TestBrowserEvidence(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{`const {chromium} = require('playwright'); const b = await chromium.launch();`, true},
		{"from playwright.sync_api import sync_playwright\nwith sync_playwright() as p:\n browser = p.chromium.launch()", true},
		{`await tools.mcp__playwright__browser_navigate({url: 'https://example.com'});`, true},
		{`await tools.mcp__claude_in_chrome__read_page({});`, true},
		{`const p = await import('playwright'); p.chromium.launch();`, true},
		{"from selenium import webdriver\ndriver = webdriver.Chrome()", true},
		{`await tools.mcp__chrome_devtools__navigate_page({url:'https://example.com'});`, true},
		{`// tools.mcp__playwright__browser_navigate({})`, false},
		{`const example = "tools.mcp__playwright__browser_navigate({})";`, false},
		{`const example = "from 'playwright'"; other.launch();`, false},
		{`import {chromium} from 'playwright'; console.log('chromium.launch()');`, false},
		{"# from playwright.sync_api import sync_playwright\nother.launch()", false},
		{`await tools.mcp__github__search_code({query:'browser_navigate'});`, false},
	} {
		if got := BrowserScript(tc.text); got != tc.want {
			t.Errorf("BrowserScript(%q)=%v, want %v", tc.text, got, tc.want)
		}
	}
}

func TestBrowserCommands(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"npx playwright test", true},
		{"cd app && npx playwright test", true},
		{"node --input-type=module <<'JS'\nimport { chromium } from '@playwright/test';\nconst b = await chromium.launch();\nJS", true},
		{"python3 <<'PY'\nfrom playwright.sync_api import sync_playwright\np.chromium.launch()\nPY\n", true},
		{`node -e "const p = require('puppeteer'); p.launch();"`, true},
		{"echo 'npx playwright test'", false},
		{"cat <<'JS'\nimport { chromium } from 'playwright'; chromium.launch();\nJS", false},
		{"cat <<'EOF'\nnpx playwright test\nEOF", false},
		{"node check.js", false},
		{"python3 browser_check.py", false},
		{"npm run browser-check", false},
		{`node -e "console.log('playwright');"`, false},
	} {
		if got := BrowserCommand(tc.text); got != tc.want {
			t.Errorf("BrowserCommand(%q)=%v, want %v", tc.text, got, tc.want)
		}
	}
}
