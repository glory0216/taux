package view

import (
	"regexp"
	"slices"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// The small part of markdown that reports use, for display only.

var (
	boldStyle = lipgloss.NewStyle().Bold(true)
	codeStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#38BDF8"))

	// inlinePattern matches inline code, an escaped character, or bold text.
	inlinePattern    = regexp.MustCompile("`([^`]+)`|\\\\([[:punct:]])|\\*\\*(.+?)\\*\\*")
	headingPattern   = regexp.MustCompile(`^\s*#{1,6}\s+`)
	listPattern      = regexp.MustCompile(`^(\s*(?:[-*+]|\d+[.)])\s+|\s*>\s?)(.*)$`)
	separatorPattern = regexp.MustCompile(`^:?-+:?$`)
)

// inline resolves escapes, code and bold. Styles are applied word by word so
// that wrapping at spaces never splits one.
func inline(s string, bold, styled bool) string {
	style := func(text string, st lipgloss.Style) string {
		if !styled {
			return text
		}
		wordList := strings.Split(text, " ")
		for i, word := range wordList {
			if word != "" {
				wordList[i] = st.Render(word)
			}
		}
		return strings.Join(wordList, " ")
	}
	plain := func(text string) string {
		if bold {
			return style(text, boldStyle)
		}
		return text
	}

	var b strings.Builder
	last := 0
	for _, m := range inlinePattern.FindAllStringSubmatchIndex(s, -1) {
		b.WriteString(plain(s[last:m[0]]))
		switch {
		case m[2] >= 0:
			b.WriteString(style(s[m[2]:m[3]], codeStyle.Bold(bold)))
		case m[4] >= 0:
			b.WriteString(plain(s[m[4]:m[5]]))
		default:
			b.WriteString(inline(s[m[6]:m[7]], true, styled))
		}
		last = m[1]
	}
	b.WriteString(plain(s[last:]))
	return b.String()
}

// PlainText removes the markdown markers from one line.
func PlainText(s string) string {
	s = headingPattern.ReplaceAllString(s, "")
	if m := listPattern.FindStringSubmatch(s); m != nil {
		s = m[2]
	}
	return inline(s, false, false)
}

// RenderMarkdown lays out text in lines no wider than width.
func RenderMarkdown(text string, width int) []string {
	width = max(width, 2)
	lineList := strings.Split(text, "\n")
	var result []string
	fenced := false
	for i := 0; i < len(lineList); i++ {
		line := lineList[i]
		trimmed := strings.TrimSpace(line)
		isList := listPattern.FindStringSubmatch(line)
		switch {
		case strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~"):
			fenced = !fenced
		case fenced || (strings.HasPrefix(line, "    ") && isList == nil):
			result = append(result, strings.Split(ansi.Hardwrap(line, width, true), "\n")...)
		case trimmed == "---":
			result = append(result, dimStyle.Render(strings.Repeat("─", width)))
		case strings.HasPrefix(trimmed, "|"):
			end := i + 1
			for end < len(lineList) && strings.HasPrefix(strings.TrimSpace(lineList[end]), "|") {
				end++
			}
			result = append(result, renderTable(lineList[i:end], width)...)
			i = end - 1
		case headingPattern.MatchString(line):
			result = append(result, wrap(inline(headingPattern.ReplaceAllString(line, ""), true, true), width)...)
		case isList != nil && ansi.StringWidth(isList[1]) < width/2:
			indent := strings.Repeat(" ", ansi.StringWidth(isList[1]))
			for j, part := range wrap(inline(isList[2], false, true), width-len(indent)) {
				if j == 0 {
					result = append(result, isList[1]+part)
				} else {
					result = append(result, indent+part)
				}
			}
		default:
			result = append(result, wrap(inline(line, false, true), width)...)
		}
	}
	return result
}

// tableCells splits one table line at the pipes outside inline code.
func tableCells(line string) []string {
	line = strings.TrimPrefix(strings.TrimSpace(line), "|")
	var cellList []string
	var cell strings.Builder
	code, escaped := false, false
	for _, r := range line {
		if r == '|' && !code && !escaped {
			cellList = append(cellList, strings.TrimSpace(cell.String()))
			cell.Reset()
			continue
		}
		code = code != (r == '`')
		escaped = r == '\\' && !escaped
		cell.WriteRune(r)
	}
	if rest := strings.TrimSpace(cell.String()); rest != "" {
		cellList = append(cellList, rest)
	}
	return cellList
}

// renderTable aligns the columns, wrapping cells when the table is too wide.
func renderTable(lineList []string, width int) []string {
	const gap = " │ "
	var rowList [][]string
	var widthList []int
	header := false
	for _, line := range lineList {
		cellList := tableCells(line)
		if len(rowList) == 1 && !slices.ContainsFunc(cellList, func(c string) bool { return !separatorPattern.MatchString(c) }) {
			header = true
			continue
		}
		for i, cell := range cellList {
			if i == len(widthList) {
				widthList = append(widthList, 2) // room for one wide character
			}
			widthList[i] = max(widthList[i], ansi.StringWidth(inline(cell, false, false)))
		}
		rowList = append(rowList, cellList)
	}
	if len(widthList) == 0 {
		return nil
	}

	total := (len(widthList) - 1) * ansi.StringWidth(gap)
	for _, w := range widthList {
		total += w
	}
	for ; total > width; total-- {
		widest := 0
		for i, w := range widthList {
			if w > widthList[widest] {
				widest = i
			}
		}
		if widthList[widest] <= 2 {
			break // too many columns; the lines are cut below
		}
		widthList[widest]--
	}

	var result []string
	for rowIndex, row := range rowList {
		cellLines := make([][]string, len(widthList))
		height := 1
		for i := range widthList {
			if i < len(row) {
				cellLines[i] = wrap(inline(row[i], header && rowIndex == 0, true), widthList[i])
				height = max(height, len(cellLines[i]))
			}
		}
		for n := range height {
			partList := make([]string, len(widthList))
			for i, w := range widthList {
				part := ""
				if n < len(cellLines[i]) {
					part = cellLines[i][n]
				}
				partList[i] = pad(part, w)
			}
			result = append(result, fit(strings.Join(partList, gap), width))
		}
		if header && rowIndex == 0 {
			ruleList := make([]string, len(widthList))
			for i, w := range widthList {
				ruleList[i] = strings.Repeat("─", w)
			}
			result = append(result, fit(strings.Join(ruleList, "─┼─"), width))
		}
	}
	return result
}
