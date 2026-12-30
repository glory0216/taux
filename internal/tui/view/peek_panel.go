package view

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/glory0216/taux/internal/format"
	"github.com/glory0216/taux/internal/model"
)

var (
	peekBorderStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#374151"))
	peekTitleStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#7C3AED"))
	peekLabelStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#9CA3AF"))
	peekValueStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#D1D5DB"))
	peekNoteStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("#A78BFA"))
)

// RenderPeekPanel renders a "quick peek" panel for the selected session.
// panelWidth is the desired width of the panel (e.g. 30% of terminal).
// height is the available height.
func RenderPeekPanel(s *model.Session, aliasMap map[string]string, notesMap map[string]string, panelWidth, height int) string {
	if s == nil || panelWidth < 10 {
		return ""
	}

	innerWidth := panelWidth - 4 // account for border and padding

	var lines []string

	// Title
	title := peekTitleStyle.Render("Quick Peek")
	lines = append(lines, title)
	lines = append(lines, peekBorderStyle.Render(strings.Repeat("─", innerWidth)))

	addRow := func(label, value string) {
		l := peekLabelStyle.Render(label + ":")
		v := peekValueStyle.Render(truncate(value, innerWidth-len(label)-2))
		lines = append(lines, l+" "+v)
	}

	// ShortID
	addRow("ID", s.ShortID)

	// Alias
	alias := ""
	if aliasMap != nil {
		alias = aliasMap[s.ID]
	}
	if alias != "" {
		addRow("Alias", alias)
	}

	// Provider / Model
	addRow("Prov", s.Provider)
	addRow("Model", format.ShortenModel(s.Model))

	// Branch
	if s.GitBranch != "" {
		addRow("Branch", s.GitBranch)
	}

	// Project
	if s.Project != "" {
		addRow("Project", s.Project)
	}

	// Last active
	lastT := s.LastActive
	if lastT.IsZero() {
		lastT = s.StartedAt
	}
	addRow("Last", format.FormatLastActive(lastT))

	// Status / State
	statusStr := string(s.Status)
	if s.State != "" {
		statusStr += " / " + string(s.State)
	}
	addRow("State", statusStr)

	// Message count
	addRow("Msgs", fmt.Sprintf("%d", s.MessageCount))

	// File size
	addRow("Size", format.FormatSizeShort(s.FileSize))

	// Note
	if notesMap != nil {
		if note := notesMap[s.ID]; note != "" {
			lines = append(lines, peekBorderStyle.Render(strings.Repeat("─", innerWidth)))
			lines = append(lines, peekNoteStyle.Render(truncate("📝 "+note, innerWidth)))
		}
	}

	// Description
	if s.Description != "" {
		lines = append(lines, peekBorderStyle.Render(strings.Repeat("─", innerWidth)))
		// wrap description across lines
		desc := s.Description
		for len([]rune(desc)) > 0 {
			chunk := string([]rune(desc)[:min(innerWidth, len([]rune(desc)))])
			lines = append(lines, peekValueStyle.Render(chunk))
			desc = string([]rune(desc)[len([]rune(chunk)):])
		}
	}

	// Pad to height
	for len(lines) < height {
		lines = append(lines, "")
	}
	if len(lines) > height {
		lines = lines[:height]
	}

	// Render each line at fixed width with left border
	border := peekBorderStyle.Render("│")
	var rendered []string
	for _, line := range lines {
		// Pad line to innerWidth using ANSI-aware width measurement
		visLen := ansi.StringWidth(line)
		if visLen > innerWidth {
			line = ansi.Truncate(line, innerWidth, "")
		} else {
			line = line + strings.Repeat(" ", innerWidth-visLen)
		}
		rendered = append(rendered, border+" "+line+" "+border)
	}

	return strings.Join(rendered, "\n")
}

