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
	Turn       string   // "Your turn"
	NoneWords  []string // "none"
	Answer     string   // "Answer"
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
	Answered   bool   // the user typed a message after that report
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
	var item Item
	switch in.Status {
	case "busy":
		return Item{Class: Working}
	case "waiting":
		text := OneLine(in.WaitingFor)
		if text == "" {
			text = "dialog open"
		}
		// The report tells what the dialog is about. It never gives an answer.
		card := strings.TrimSpace(text + "\n\n" + strings.TrimSpace(Sanitize(in.Report)))
		item = Item{Class: Mine, Kind: KindDialog, Question: text, Card: card}
	default:
		item = classifyReport(Sanitize(in.Report), in.Labels)
		// An answered card must not offer its answer again: a second send
		// could approve the same change twice.
		if in.Answered {
			item.Answer, item.Guessed = "", true
			if item.Class == Mine {
				item.Question = "(answered) " + item.Question
			}
		}
	}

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
		if startsWithNone(value, labels.NoneWords) {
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
	} else if question, ok := findQuestion(lineList); ok {
		item.Class, item.Question, item.Guessed = Mine, question, true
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
			if isOnlyNone(value, labels.NoneWords) {
				continue
			}
			// A bare heading: the question is on the following line.
			for j := i + 1; value == "" && j < len(lineList); j++ {
				value = strings.TrimSpace(lineList[j])
			}
			if value == "" {
				value = line
			}
			if isOnlyNone(value, labels.NoneWords) {
				continue
			}
			return value, true
		}
	}
	return "", false
}

// startsWithNone is for the card line, which may explain itself after the none
// word: "none (already merged)".
func startsWithNone(value string, noneWords []string) bool {
	value = strings.ToLower(strings.Trim(value, "*_`. "))
	for _, none := range noneWords {
		none = strings.ToLower(none)
		if none != "" && (value == none || strings.HasPrefix(value, none+" (") || strings.HasPrefix(value, none+".")) {
			return true
		}
	}
	return false
}

// isOnlyNone is for ask words, where "None. Please run step 1" is a request.
func isOnlyNone(value string, noneWords []string) bool {
	trim := func(r rune) bool { return unicode.IsPunct(r) || unicode.IsSymbol(r) || unicode.IsSpace(r) }
	value = strings.TrimFunc(value, trim)
	for _, none := range noneWords {
		if none != "" && strings.EqualFold(value, strings.TrimFunc(none, trim)) {
			return true
		}
	}
	return false
}

var (
	// codeOrURLPattern matches the parts whose "?" and "." are not punctuation.
	codeOrURLPattern = regexp.MustCompile("`[^`]*`|https?://[^\\s)>\\]]+")
	// sentenceEndPattern matches the end of a sentence within one line.
	sentenceEndPattern = regexp.MustCompile(`(？|。|！|[.?!][*_"')\]）]*(?:\s+|$))`)
)

// findQuestion returns the last sentence ending in a question mark within the
// last paragraph, at most its last 5 lines. Fenced code does not count.
func findQuestion(lineList []string) (string, bool) {
	var textList []string
	fenced := false
	for _, line := range lineList {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~"):
			fenced, line = !fenced, ""
		case fenced:
			line = ""
		}
		textList = append(textList, line)
	}

	end := len(textList)
	for end > 0 && textList[end-1] == "" {
		end--
	}
	for i := end - 1; i >= 0 && i >= end-5 && textList[i] != ""; i-- {
		line := textList[i]
		// Same length as line, so that positions carry over.
		masked := codeOrURLPattern.ReplaceAllStringFunc(line, func(s string) string {
			return strings.Repeat("x", len(s))
		})
		start, question := 0, ""
		for _, loc := range sentenceEndPattern.FindAllStringIndex(masked, -1) {
			if mark := masked[loc[0]:loc[1]]; strings.HasPrefix(mark, "?") || strings.HasPrefix(mark, "？") {
				question = strings.TrimSpace(line[start:loc[1]])
			}
			start = loc[1]
		}
		if question != "" {
			return question, true
		}
	}
	return "", false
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
