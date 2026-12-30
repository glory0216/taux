// Package turn decides whether a Claude Code session is waiting for the user
// and what it asks. It only looks at values passed in.
package turn

import (
	"regexp"
	"strings"
	"time"
	"unicode"
)

// Labels are the words of the report card, set in the [turn] config section.
type Labels struct {
	Turn       string // "Your turn"
	None       string // "none"
	Answer     string // "Answer"
	AskWords   []string
	StaleAfter time.Duration // zero or less disables the stale group
}

// Class is the group a session belongs to.
type Class int

const (
	Working Class = iota // busy, only counted
	Mine                 // waiting for the user
	Hidden               // the card says there is nothing to do
	NoCard               // idle without a card, listed when expanded
	Stale                // idle longer than StaleAfter, folded
)

// KindDialog is the kind of a session with an open dialog.
const KindDialog = "dialog"

// Input is what is known about one session.
type Input struct {
	Report     string // text of the last assistant report
	Status     string // live status: "busy", "idle", "waiting"
	WaitingFor string
	StatusAt   time.Time
	Now        time.Time
	Labels     Labels
}

// Item is the classification of one session.
type Item struct {
	Class    Class
	Kind     string
	Question string
	Answer   string // one line, ready to send; empty if the card has none
	Card     string
	Guessed  bool // no card line, judged from the wording
}

// Classify sorts a session into a group.
func Classify(in Input) Item {
	switch in.Status {
	case "busy":
		return Item{Class: Working}
	case "waiting":
		text := OneLine(in.WaitingFor)
		if text == "" {
			text = "dialog open"
		}
		return Item{Class: Mine, Kind: KindDialog, Question: text, Card: text}
	}

	item := classifyReport(Sanitize(in.Report), in.Labels)
	if in.Labels.StaleAfter > 0 && !in.StatusAt.IsZero() && in.Now.Sub(in.StatusAt) > in.Labels.StaleAfter {
		item.Class = Stale
	}
	return item
}

func classifyReport(report string, labels Labels) Item {
	lineList := strings.Split(strings.TrimSpace(report), "\n")
	last := strings.TrimSpace(lineList[len(lineList)-1])

	turnLine := regexp.MustCompile(`^\*\*\s*` + regexp.QuoteMeta(labels.Turn) +
		`\s*(?:[(（]([^)）]*)[)）])?\s*:\s*\*\*\s*(.*)$`)
	if m := turnLine.FindStringSubmatch(last); m != nil {
		kind, value := strings.TrimSpace(m[1]), strings.TrimSpace(m[2])
		item := Item{Class: Mine, Kind: kind, Question: value, Card: strings.Join(lineList, "\n")}
		if isNone(value, labels.None) {
			item.Class, item.Question = Hidden, ""
		}
		// Only a card that opens with "---" may carry an answer: elsewhere an
		// answer line could be an example quoted in the report.
		for i := len(lineList) - 1; i >= 0; i-- {
			if strings.TrimSpace(lineList[i]) == "---" {
				card := lineList[i:]
				item.Card = strings.Join(card, "\n")
				if item.Class == Mine {
					item.Answer = findAnswer(card, labels.Answer)
				}
				break
			}
		}
		if item.Class == Mine && kind == "" {
			item.Guessed = true
		}
		return item
	}

	item := Item{Class: NoCard, Question: last, Card: strings.Join(lineList, "\n")}
	if question, ok := findAsk(lineList, labels); ok {
		item.Class, item.Question, item.Guessed = Mine, question, true
	} else if trimmed := strings.TrimRight(last, "*_`\"') "); strings.HasSuffix(trimmed, "?") || strings.HasSuffix(trimmed, "？") {
		item.Class, item.Guessed = Mine, true
	}
	return item
}

// findAnswer returns the text between the backticks of the last answer line.
func findAnswer(card []string, label string) string {
	answerLine := regexp.MustCompile(`^\*\*\s*` + regexp.QuoteMeta(label) + "\\s*:\\s*\\*\\*\\s*`(.+)`$")
	for i := len(card) - 1; i >= 0; i-- {
		if m := answerLine.FindStringSubmatch(strings.TrimSpace(card[i])); m != nil {
			return strings.TrimSpace(m[1])
		}
	}
	return ""
}

// findAsk looks for a line that starts with one of the ask words and has a
// value other than the none word. The last such line wins.
func findAsk(lineList []string, labels Labels) (string, bool) {
	for i := len(lineList) - 1; i >= 0; i-- {
		line := strings.TrimLeft(lineList[i], "#>-*_ ")
		for _, word := range labels.AskWords {
			if word == "" || len(line) < len(word) || !strings.EqualFold(line[:len(word)], word) {
				continue
			}
			value := strings.Trim(strings.TrimLeft(line[len(word):], "*_:： "), "*_ ")
			if isNone(value, labels.None) {
				continue
			}
			// A bare heading: the question is on the following line.
			for j := i + 1; value == "" && j < len(lineList); j++ {
				value = strings.TrimSpace(lineList[j])
			}
			if value == "" {
				value = line
			}
			if isNone(value, labels.None) {
				continue
			}
			return value, true
		}
	}
	return "", false
}

func isNone(value, none string) bool {
	value = strings.ToLower(strings.Trim(value, "*_`. "))
	none = strings.ToLower(none)
	return none != "" && (value == none || strings.HasPrefix(value, none+" (") || strings.HasPrefix(value, none+"."))
}

var ansiPattern = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]|\x1b\\][^\x07\x1b]*(\x07|\x1b\\\\)?|\x1b.")

// Sanitize removes ANSI escapes, control characters and text direction
// overrides, keeping line breaks. Everything shown or sent goes through it.
func Sanitize(s string) string {
	s = ansiPattern.ReplaceAllString(s, "")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\u2028' || r == '\u2029':
			return '\n'
		case r == '\t':
			return ' '
		case unicode.IsControl(r), r >= '\u202a' && r <= '\u202e', r >= '\u2066' && r <= '\u2069':
			return -1
		}
		return r
	}, s)
}

// OneLine sanitizes s and joins its lines.
func OneLine(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(Sanitize(s), "\n", " "))
}
