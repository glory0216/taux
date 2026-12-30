package view

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// MyTurnRow is one line of the "My turn" list; Group marks a heading line.
type MyTurnRow struct {
	Group    string
	Since    time.Time
	Name     string
	Kind     string
	Question string
	Selected bool
}

// SendInput is the open one-line editor.
type SendInput struct {
	Name     string
	Question string
	Text     []rune
	Cursor   int
}

// MyTurn is everything the tab body shows. All strings must already be free of
// control characters; Preview may hold line breaks.
type MyTurn struct {
	Rows    []MyTurnRow
	Preview string
	Scroll  int // preview lines scrolled past
	Send    *SendInput
	Working int
	NoCard  int
	Stale   int
	Message string
	Now     time.Time
}

var dimStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#9CA3AF"))

// RenderMyTurn draws exactly height lines, none wider than width.
func RenderMyTurn(data MyTurn, width, height int) string {
	footer := []string{
		dimStyle.Render(fit(fmt.Sprintf(" working %d, no card %d, stale %d (o: show)", data.Working, data.NoCard, data.Stale), width)),
		dimStyle.Render(fit(" enter jump  y copy+jump  s send  q quit", width)),
	}
	if data.Message != "" {
		footer[1] = waitingIconStyle.Render(fit(" "+data.Message, width))
	}
	body := max(height-len(footer), 0)

	var lineList []string
	if data.Send != nil {
		lineList = renderSend(data.Send, width, body)
	} else {
		lineList = renderList(data, width, body)
	}
	for len(lineList) < body {
		lineList = append(lineList, "")
	}
	lineList = append(lineList[:body], footer...)
	return strings.Join(lineList[:max(min(height, len(lineList)), 0)], "\n")
}

func renderList(data MyTurn, width, height int) []string {
	if len(data.Rows) == 0 {
		return []string{dimStyle.Render(fit(" Nothing is waiting for you.", width))}
	}

	// The list takes what it needs, up to half when there is a preview.
	listHeight := min(len(data.Rows), height)
	if data.Preview != "" && height >= 5 {
		listHeight = min(listHeight, height/2)
	}
	selected := 0
	for i, row := range data.Rows {
		if row.Selected {
			selected = i
		}
	}
	first := max(selected-listHeight+1, 0)

	nameWidth := min(max(width/4, 10), 24)
	kindWidth := 10
	var lineList []string
	for _, row := range data.Rows[first:min(first+listHeight, len(data.Rows))] {
		if row.Group != "" {
			lineList = append(lineList, headerStyle.Render(fit(" "+row.Group, width)))
			continue
		}
		line := fit(fmt.Sprintf(" %s %s %s %s",
			pad(sinceText(row.Since, data.Now), 5), pad(row.Name, nameWidth), pad(row.Kind, kindWidth), PlainText(row.Question)), width)
		if row.Selected {
			line = selectedRowStyle.Render(pad(">"+strings.TrimPrefix(line, " "), width))
		}
		lineList = append(lineList, line)
	}

	room := height - len(lineList) - 1
	if data.Preview == "" || room < 1 {
		return lineList
	}
	lineList = append(lineList, dimStyle.Render(strings.Repeat("─", width)))
	previewList := RenderMarkdown(data.Preview, width-1)
	start := min(data.Scroll, max(len(previewList)-room, 0))
	previewList = previewList[start:]
	if len(previewList) > room {
		previewList = append(previewList[:room-1], dimStyle.Render("… pgdn for more"))
	}
	for _, line := range previewList {
		lineList = append(lineList, fit(" "+line, width))
	}
	return lineList
}

func renderSend(send *SendInput, width, height int) []string {
	// The input line comes first in priority, so it stays on a tiny screen.
	textWidth := max(width-4, 4)
	before := string(send.Text[:send.Cursor])
	for ansi.StringWidth(before) > textWidth-2 {
		_, size := firstRune(before)
		before = before[size:]
	}
	at, after := " ", ""
	if send.Cursor < len(send.Text) {
		at, after = string(send.Text[send.Cursor]), string(send.Text[send.Cursor+1:])
	}
	input := " > " + before + lipgloss.NewStyle().Reverse(true).Render(at) + after
	lineList := []string{
		headerStyle.Render(fit(" Send to "+send.Name, width)),
		ansi.Truncate(input, width, ""),
		dimStyle.Render(fit(" enter send  esc cancel", width)),
		"",
	}
	for _, line := range wrap(PlainText(send.Question), width-1) {
		lineList = append(lineList, fit(" "+line, width))
	}
	return lineList[:min(len(lineList), height)]
}

func firstRune(s string) (rune, int) {
	for _, r := range s {
		return r, len(string(r))
	}
	return 0, 0
}

// wrap breaks text into lines no wider than width, preferring spaces.
func wrap(text string, width int) []string {
	return strings.Split(ansi.Wrap(text, max(width, 2), ""), "\n")
}

// fit cuts s to width columns, counting wide characters as two.
func fit(s string, width int) string {
	return ansi.Truncate(s, max(width, 0), "…")
}

// pad fits s into exactly width columns.
func pad(s string, width int) string {
	s = fit(s, width)
	return s + strings.Repeat(" ", max(width-ansi.StringWidth(s), 0))
}

// sinceText is the time of day, or the date for an earlier day.
func sinceText(t, now time.Time) string {
	switch {
	case t.IsZero():
		return "-"
	case t.Year() == now.Year() && t.YearDay() == now.YearDay():
		return t.Format("15:04")
	default:
		return t.Format("01/02")
	}
}
