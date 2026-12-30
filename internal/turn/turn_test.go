package turn

import (
	"strings"
	"testing"
	"time"
)

var testLabels = Labels{
	Turn:       "Your turn",
	None:       "none",
	Answer:     "Answer",
	AskWords:   []string{"decision needed", "needs you"},
	StaleAfter: 24 * time.Hour,
}

func TestClassify(t *testing.T) {
	now := time.Date(2030, 1, 2, 12, 0, 0, 0, time.UTC)
	card := "Done the first part.\n\n---\n### Pick a color\n\n| | A | B |\n|---|---|---|\n\n```\nx := 1\n```\n\n**Answer:** `go with A`\n\n**Your turn(decision):** which color?"
	korean := Labels{Turn: "내 차례", None: "없음", Answer: "답 예시", AskWords: []string{"결정 필요"}, StaleAfter: time.Hour}

	tests := []struct {
		name     string
		in       Input
		class    Class
		kind     string
		question string
		answer   string
		guessed  bool
	}{
		{name: "busy", in: Input{Status: "busy", Report: card}, class: Working},
		{name: "dialog", in: Input{Status: "waiting", WaitingFor: "dialog open", Report: card}, class: Mine, kind: "dialog", question: "dialog open"},
		{name: "old dialog is not stale", in: Input{Status: "waiting", StatusAt: now.Add(-48 * time.Hour)}, class: Mine, kind: "dialog", question: "dialog open"},
		{name: "card with kind", in: Input{Status: "idle", Report: card}, class: Mine, kind: "decision", question: "which color?", answer: "go with A"},
		{name: "none card", in: Input{Status: "idle", Report: "All merged?\n\n**Your turn:** none"}, class: Hidden},
		{name: "question guess", in: Input{Status: "idle", Report: "Two ways exist.\nShould I continue?"}, class: Mine, question: "Should I continue?", guessed: true},
		{name: "ask word label", in: Input{Status: "idle", Report: "**Needs you:** run the script\n\nDetails follow."}, class: Mine, question: "run the script", guessed: true},
		{name: "ask word heading", in: Input{Status: "idle", Report: "## Decision needed\n\nkeep or drop\n\nmore."}, class: Mine, question: "keep or drop", guessed: true},
		{name: "ask word with none", in: Input{Status: "idle", Report: "Needs you: none\nFinished."}, class: NoCard, question: "Finished."},
		{name: "no card", in: Input{Status: "idle", Report: "Finished."}, class: NoCard, question: "Finished."},
		{name: "empty report", in: Input{Status: "idle"}, class: NoCard},
		{name: "stale whatever the card says", in: Input{Status: "idle", StatusAt: now.Add(-25 * time.Hour), Report: "**Your turn:** none"}, class: Stale},
		{name: "earlier rule in report", in: Input{Status: "idle", Report: "intro\n---\n**Answer:** `wrong`\n---\n### Card\n**Your turn(check):** ok?"}, class: Mine, kind: "check", question: "ok?"},
		{name: "answer outside a card", in: Input{Status: "idle", Report: "**Answer:** `example`\n**Your turn(check):** ok?"}, class: Mine, kind: "check", question: "ok?"},
		{name: "missing answer line", in: Input{Status: "idle", Report: "---\n### T\n**Your turn(check):** ok?"}, class: Mine, kind: "check", question: "ok?"},
		{name: "control characters", in: Input{Status: "idle", Report: "---\n**Answer:** `ye\x1b[31ms\x07\r\u202e`\n**Your turn(check):** \x1b]0;title\x07ok\x00?"}, class: Mine, kind: "check", question: "ok?", answer: "yes"},
		{name: "non-Latin labels", in: Input{Status: "idle", Labels: korean, Report: "---\n**답 예시:** `A 로 진행`\n**내 차례(결정):** 어느 쪽?"}, class: Mine, kind: "결정", question: "어느 쪽?", answer: "A 로 진행"},
		{name: "non-Latin none", in: Input{Status: "idle", Labels: korean, Report: "끝\n**내 차례:** 없음"}, class: Hidden},
		{name: "non-Latin ask word", in: Input{Status: "idle", Labels: korean, Report: "**결정 필요:** 지울까\n끝."}, class: Mine, question: "지울까", guessed: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.in.Now = now
			if tt.in.Labels.Turn == "" {
				tt.in.Labels = testLabels
			}
			got := Classify(tt.in)
			if got.Class != tt.class {
				t.Fatalf("Class = %v, want %v", got.Class, tt.class)
			}
			if tt.class == Stale {
				return
			}
			if got.Kind != tt.kind || got.Question != tt.question || got.Answer != tt.answer || got.Guessed != tt.guessed {
				t.Errorf("got kind=%q question=%q answer=%q guessed=%v", got.Kind, got.Question, got.Answer, got.Guessed)
			}
		})
	}

	got := Classify(Input{Status: "idle", Report: card, Labels: testLabels, Now: now})
	if !strings.HasPrefix(got.Card, "---\n### Pick a color") || !strings.Contains(got.Card, "|---|---|---|") || !strings.Contains(got.Card, "x := 1") {
		t.Errorf("Card = %q", got.Card)
	}
}
