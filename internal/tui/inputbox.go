package tui

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// A session can be "idle" while a dialog or menu has the keyboard, so the
// screen is the only proof that typed text lands in the input box.

var (
	// escapePattern matches a CSI sequence (parameters and final byte captured),
	// an OSC sequence, or any other two-byte escape.
	escapePattern = regexp.MustCompile("\x1b\\[([0-?]*)[ -/]*([@-~])|\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)?|\x1b.")
	// rulePattern matches the lines above and below the input box. The upper
	// one may carry a session name.
	rulePattern = regexp.MustCompile(`^───+( [^│┼┤]*)?$`)
)

type screenRune struct {
	r            rune
	dim, reverse bool
}

// parseScreen splits "capture-pane -e" output into lines of runes with the
// attributes that matter here.
func parseScreen(screen string) [][]screenRune {
	var dim, reverse bool
	var lineList [][]screenRune
	for _, line := range strings.Split(screen, "\n") {
		var runeList []screenRune
		add := func(s string) {
			for _, r := range s {
				runeList = append(runeList, screenRune{r, dim, reverse})
			}
		}
		last := 0
		for _, m := range escapePattern.FindAllStringSubmatchIndex(line, -1) {
			add(line[last:m[0]])
			last = m[1]
			if m[4] < 0 || line[m[4]:m[5]] != "m" {
				continue
			}
			paramList := strings.Split(line[m[2]:m[3]], ";")
			for i := 0; i < len(paramList); i++ {
				n, err := strconv.Atoi(paramList[i])
				if err != nil && paramList[i] != "" {
					continue
				}
				switch n {
				case 0:
					dim, reverse = false, false
				case 2:
					dim = true
				case 22:
					dim = false
				case 7:
					reverse = true
				case 27:
					reverse = false
				case 38, 48, 58: // a color: skip its own parameters
					if i+1 < len(paramList) && paramList[i+1] == "5" {
						i += 2
					} else if i+1 < len(paramList) && paramList[i+1] == "2" {
						i += 4
					}
				}
			}
		}
		add(line[last:])
		lineList = append(lineList, runeList)
	}
	return lineList
}

func plainLine(line []screenRune) string {
	var b strings.Builder
	for _, c := range line {
		b.WriteRune(c.r)
	}
	return strings.TrimRightFunc(b.String(), unicode.IsSpace)
}

// parseInputBox finds the input box on a captured screen. draft is what the
// box holds, without whitespace and dim placeholder text; "" means empty.
// found is false for anything that is not clearly the box.
func parseInputBox(screen string) (draft string, found bool) {
	lineList := parseScreen(screen)
	prompt := -1
	for i, line := range lineList {
		if strings.HasPrefix(strings.TrimLeftFunc(plainLine(line), unicode.IsSpace), "❯") {
			prompt = i
		}
	}
	// The box starts at the first column, right below a rule. Menu entries are
	// indented or have other text above them.
	if prompt < 1 || !strings.HasPrefix(plainLine(lineList[prompt]), "❯") ||
		!rulePattern.MatchString(plainLine(lineList[prompt-1])) {
		return "", false
	}

	content := lineList[prompt][1:]
	end := prompt + 1
	for ; end < len(lineList) && !rulePattern.MatchString(plainLine(lineList[end])); end++ {
		// Wrapped text is indented under the prompt.
		if text := plainLine(lineList[end]); text != "" && !strings.HasPrefix(text, "  ") {
			return "", false
		}
		content = append(content[:len(content):len(content)], lineList[end]...)
	}
	if end == len(lineList) {
		return "", false
	}

	var typed []screenRune
	placeholder := false
	for _, c := range content {
		switch {
		case unicode.IsSpace(c.r):
		case c.dim:
			placeholder = placeholder || len(typed) == 1
		default:
			typed = append(typed, c)
		}
	}
	// The cursor covers the first letter of a placeholder.
	if placeholder && len(typed) == 1 && typed[0].reverse {
		return "", true
	}
	var b strings.Builder
	for _, c := range typed {
		b.WriteRune(c.r)
	}
	return b.String(), true
}

// holdsText reports whether the box content is the typed text. Long text may
// scroll inside the box, so its start and end are enough.
func holdsText(draft, text string) bool {
	want := []rune(strings.Join(strings.Fields(text), ""))
	if len(want) <= 60 {
		return draft == string(want)
	}
	return strings.HasPrefix(draft, string(want[:40])) && strings.HasSuffix(draft, string(want[len(want)-20:]))
}
