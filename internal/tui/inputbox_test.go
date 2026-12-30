package tui

import (
	"strings"
	"testing"
)

const (
	dimOn  = "\x1b[2m"
	dimOff = "\x1b[0m"
	cursor = "\x1b[7m \x1b[0m"
)

var rule = strings.Repeat("─", 40)

// screenWith is a made-up screen whose input box holds content.
func screenWith(content string) string {
	return "⏺ Done.\n\n" + rule + "\n❯\u00a0" + content + cursor + "\n" + rule + "\n  ? for shortcuts"
}

var suggestionDialog = strings.Join([]string{
	"⏺ Done.",
	"",
	rule,
	" Teach auto mode about your environment?",
	"",
	" \x1b[38;5;153m❯ 1. Yes\x1b[39m",
	"   2. Not now",
	"",
	" enter to confirm · esc to cancel",
}, "\n")

func TestParseInputBox(t *testing.T) {
	box := func(lineList ...string) string { return strings.Join(lineList, "\n") }
	tests := []struct {
		name   string
		screen string
		found  bool
		draft  string
	}{
		{"empty", screenWith(""), true, ""},
		{"dim placeholder", box(rule, "❯\u00a0"+dimOn+`Try "fix the tests"`+dimOff, rule), true, ""},
		{"placeholder under the cursor", box(rule, "❯ \x1b[7mT\x1b[0;2mry this\x1b[0m", rule), true, ""},
		{"draft", screenWith("half a sentence"), true, "halfasentence"},
		{"one letter under the cursor", box(rule, "❯ \x1b[7mx\x1b[0m", rule), true, "x"},
		{"draft with the cursor at its start", box(rule, "❯ \x1b[7ml\x1b[0ms -l", rule), true, "ls-l"},
		{"wrapped draft", box(rule, "❯ the first part of", "  the second part"+cursor, rule, "  footer"), true, "thefirstpartofthesecondpart"},
		{"true color is not dim", box(rule, "❯ \x1b[38;2;200;2;2mred\x1b[0m", rule), true, "red"},
		{"256 color is not dim", box(rule, "❯ \x1b[38;5;2mgreen\x1b[0m", rule), true, "green"},
		{"suggestion dialog", suggestionDialog, false, ""},
		{"permission dialog", box(rule, " Bash command", "", "   make deploy", "", " Do you want to proceed?", " ❯ 1. Yes", "   2. No, and tell Claude what to do (esc)"), false, ""},
		{"menu at the first column", box("Pick one", "❯ 1. Yes", "  2. No", rule), false, ""},
		{"menu between rules", box(rule, "❯ 1. Yes", "  2. No", rule), true, "1.Yes2.No"},
		{"menu below a box in the transcript", box(rule, "❯ ", rule, " Continue?", "  ❯ 1. Yes"), false, ""},
		{"earlier prompt in the transcript", box("❯ run the tests", "⏺ They pass.", rule, "❯ ", rule), true, ""},
		{"only an earlier prompt", box("❯ run the tests", "⏺ They pass."), false, ""},
		{"rule with a session name", box(rule+" my session ──", "❯ ", rule), true, ""},
		{"footer below the box", box(rule, "❯ ", rule, "  ⏵⏵ auto mode on", "  ❯ not a box"), false, ""},
		{"footer lines", box(rule, "❯ ", rule, "  ⏵⏵ auto mode on", "  2 shells"), true, ""},
		{"no rule below", box(rule, "❯ "), false, ""},
		{"text between the box and the rule", box(rule, "❯ ", "Press y to confirm", rule), false, ""},
		{"narrow pane", box("─────", "❯ hi", "  the"+cursor, "  re", "─────"), true, "hithere"},
		{"table border is not a rule", box("├──────┼──────┤", "❯ ", rule), false, ""},
		{"empty screen", "", false, ""},
	}
	for _, tt := range tests {
		draft, found := parseInputBox(tt.screen)
		if draft != tt.draft || found != tt.found {
			t.Errorf("%s: draft %q, found %v", tt.name, draft, found)
		}
	}
}
