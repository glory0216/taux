package turn

import (
	"strings"
	"testing"
	"time"
)

var testLabels = Labels{
	Turn:       "Your turn",
	NoneWords:  []string{"none", "nothing"},
	Answer:     "Answer",
	AskWords:   []string{"decision needed", "needs you"},
	StaleAfter: 24 * time.Hour,
}

func TestClassify(t *testing.T) {
	now := time.Date(2030, 1, 2, 12, 0, 0, 0, time.UTC)
	card := "Done the first part.\n\n---\n### Pick a color\n\n| | A | B |\n|---|---|---|\n\n```\nx := 1\n```\n\n**Answer:** `go with A`\n\n**Your turn(decision):** which color?"
	korean := Labels{Turn: "내 차례", NoneWords: []string{"없음", "없습니다"}, Answer: "답 예시", AskWords: []string{"결정 필요"}, StaleAfter: time.Hour}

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
		{name: "stale dialog", in: Input{Status: "waiting", StatusAt: now.Add(-48 * time.Hour)}, class: Stale},
		{name: "question then a sentence", in: Input{Status: "idle", Report: "Intro.\n\nShould I merge it? The tests pass."}, class: Mine, question: "Should I merge it?", guessed: true},
		{name: "question mid paragraph", in: Input{Status: "idle", Report: "Done. Keep **both?** I would.\nMore text.\nAnd more."}, class: Mine, question: "Keep **both?**", guessed: true},
		{name: "full-width mark", in: Input{Status: "idle", Report: "진행할까요？그다음은 배포입니다."}, class: Mine, question: "진행할까요？", guessed: true},
		{name: "question with code", in: Input{Status: "idle", Report: "Run `a.b?` now or later? I wait."}, class: Mine, question: "Run `a.b?` now or later?", guessed: true},
		{name: "mark only in code and URL", in: Input{Status: "idle", Report: "Uses `x ? y : z` and https://example.com/a? b.\n\n```\nwhy?\n```"}, class: NoCard, question: "```"},
		{name: "question in an earlier paragraph", in: Input{Status: "idle", Report: "Why did it fail?\n\nFixed now."}, class: NoCard, question: "Fixed now."},
		{name: "question above the last 5 lines", in: Input{Status: "idle", Report: "Why?\na\nb\nc\nd\ne"}, class: NoCard, question: "e"},
		{name: "second none word", in: Input{Status: "idle", Report: "**Your turn:** Nothing (merged)"}, class: Hidden},
		{name: "ask word with second none word", in: Input{Status: "idle", Report: "**Needs you:** Nothing.\nDone."}, class: NoCard, question: "Done."},
		{name: "none followed by a request", in: Input{Status: "idle", Report: "Needs you: None. Please run steps 1 and 2"}, class: Mine, question: "None. Please run steps 1 and 2", guessed: true},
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

func TestDialogCard(t *testing.T) {
	got := Classify(Input{
		Status: "waiting", WaitingFor: "dialog open", Labels: testLabels,
		Report: "About to delete the cache.\n\n---\n**Answer:** `yes`\n**Your turn(check):** ok?",
	})
	if !strings.HasPrefix(got.Card, "dialog open\n\nAbout to delete the cache.") || got.Answer != "" || got.Kind != KindDialog {
		t.Errorf("item = %+v", got)
	}
}

func TestAnswered(t *testing.T) {
	classify := func(status, report string) Item {
		return Classify(Input{Status: status, Report: report, Answered: true, Labels: testLabels})
	}
	got := classify("idle", "---\n**Answer:** `yes`\n**Your turn(check):** apply it?")
	if got.Class != Mine || got.Answer != "" || !got.Guessed || got.Question != "(answered) apply it?" {
		t.Errorf("card: %+v", got)
	}
	if got := classify("idle", "**Your turn:** none"); got.Class != Hidden || got.Question != "" {
		t.Errorf("none card: %+v", got)
	}
	if got := classify("idle", "Finished."); got.Class != NoCard || got.Question != "Finished." {
		t.Errorf("no card: %+v", got)
	}
	if got := classify("waiting", "Finished."); got.Guessed || got.Question != "dialog open" {
		t.Errorf("dialog: %+v", got)
	}
}
