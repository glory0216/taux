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
	headerStyle      = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#9CA3AF"))
	rowStyle         = lipgloss.NewStyle()
	selectedRowStyle = lipgloss.NewStyle().Bold(true).Background(lipgloss.Color("#1F2937"))
	activeIconStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#22C55E"))
	workingIconStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#22C55E"))
	waitingIconStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#FBBF24"))
	deadIconStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("#6B7280"))
	ideRowStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("#6B7280"))
	ideSelStyle      = lipgloss.NewStyle().Bold(true).Background(lipgloss.Color("#1F2937")).Foreground(lipgloss.Color("#9CA3AF"))
	aliasStyle       = lipgloss.NewStyle().Foreground(lipgloss.Color("#FBBF24"))
	windowStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("#38BDF8"))
	checkStyle       = lipgloss.NewStyle().Foreground(lipgloss.Color("#22C55E"))
	noteStyle        = lipgloss.NewStyle().Foreground(lipgloss.Color("#A78BFA"))
)

// RenderSessionList renders the session table.
// tmuxWindowMap maps sessionID → "[W0]" style label (may be nil).
// notesMap maps sessionID → note text (may be nil).
// selectedSet maps sessionID → bool for multi-select (may be nil).
func RenderSessionList(sessionList []model.Session, aliasMap map[string]string, tmuxWindowMap map[string]string, notesMap map[string]string, selectedSet map[string]bool, cursor, offset, width, height int) string {
	if len(sessionList) == 0 {
		return lipgloss.NewStyle().
			Foreground(lipgloss.Color("#9CA3AF")).
			Padding(1, 2).
			Render("No sessions found. Start a Claude Code session to see it here.")
	}

	// Column widths
	colStatus := 4
	colID     := 8
	colAlias  := 16
	colWin    := 5  // "[W0]" or blank
	colEnv    := 3
	colProv   := 7
	colProject := 12
	colModel  := 12
	colBranch := 8
	colMsgs   := 6
	colSize   := 8
	colMem    := 7
	colCPU    := 5
	colLast   := 9 // "LAST" — wider for "yesterday"

	// Build header manually (avoids fmt.Sprintf width-arg counting issues)
	_ = colStatus // icon column rendered via status icon, no header text needed
	header := fmt.Sprintf("%-3s %-4s %-*s %-*s %-*s %-*s %-*s %-*s %-*s %-*s %*s %*s %*s %*s %*s",
		"",    // check col
		"",    // icon col
		colID, "ID",
		colAlias, "ALIAS",
		colWin, "WIN",
		colEnv, "ENV",
		colProv, "PROV",
		colProject, "PROJECT",
		colModel, "MODEL",
		colBranch, "BRANCH",
		colMsgs, "MSGS",
		colSize, "SIZE",
		colMem, "MEM",
		colCPU, "CPU",
		colLast, "LAST",
	)
	headerLine := headerStyle.Render(truncate(header, width))

	// Each session takes 2 lines: main row + description
	rowsPerSession := 2

	// Rows
	var rowList []string
	rowList = append(rowList, headerLine)

	// Calculate visible range (each session uses 2 lines)
	visibleCount := (height - 1) / rowsPerSession // -1 for header
	visibleEnd := offset + visibleCount
	if visibleEnd > len(sessionList) {
		visibleEnd = len(sessionList)
	}
	if offset > len(sessionList) {
		offset = 0
	}

	descStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#6B7280"))

	for i := offset; i < visibleEnd; i++ {
		s := sessionList[i]

		// Multi-select checkbox
		checkStr := "[ ]"
		if selectedSet != nil && selectedSet[s.ID] {
			checkStr = checkStyle.Render("[✓]")
		}

		// Status icon (with state for active sessions)
		var icon string
		if s.Status == model.SessionActive {
			switch s.State {
			case model.StateWaitingInput:
				icon = waitingIconStyle.Render(" \u270b")
			case model.StateWorking:
				icon = workingIconStyle.Render(" \u25b6")
			default:
				icon = activeIconStyle.Render(" \u25cf")
			}
		} else {
			icon = deadIconStyle.Render(" \u25cb")
		}

		// Last active time
		lastT := s.LastActive
		if lastT.IsZero() {
			lastT = s.StartedAt
		}
		lastStr := format.FormatLastActive(lastT)

		// Environment indicator
		envStr := "CLI"
		envStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#9CA3AF"))
		if s.Environment == "ide" {
			envStr = "IDE"
			envStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#38BDF8"))
		}

		// Alias
		alias := ""
		if aliasMap != nil {
			alias = aliasMap[s.ID]
		}
		aliasField := fmt.Sprintf("%-*s", colAlias, truncate(alias, colAlias))
		if alias != "" {
			aliasField = aliasStyle.Render(aliasField)
		}

		// Tmux window label
		winLabel := ""
		if tmuxWindowMap != nil {
			winLabel = tmuxWindowMap[s.ID]
		}
		winField := fmt.Sprintf("%-*s", colWin, truncate(winLabel, colWin))
		if winLabel != "" {
			winField = windowStyle.Render(winField)
		}

		// MEM/CPU (only for active sessions)
		memStr := "-"
		cpuStr := "-"
		if s.Status == model.SessionActive && s.RSS > 0 {
			memStr = format.FormatSizeShort(s.RSS)
		}
		if s.Status == model.SessionActive && s.CPUPercent > 0 {
			cpuStr = fmt.Sprintf("%.1f%%", s.CPUPercent)
		}

		// Provider
		provField := fmt.Sprintf("%-*s", colProv, truncate(s.Provider, colProv))

		row := fmt.Sprintf("%s %s %-*s %s %s %s %s %-*s %-*s %-*s %*d %*s %*s %*s %*s",
			checkStr,
			icon,
			colID, s.ShortID,
			aliasField,
			winField,
			envStyle.Render(fmt.Sprintf("%-*s", colEnv, envStr)),
			provField,
			colProject, truncate(s.Project, colProject),
			colModel, truncate(format.ShortenModel(s.Model), colModel),
			colBranch, truncate(s.GitBranch, colBranch),
			colMsgs, s.MessageCount,
			colSize, format.FormatSizeShort(s.FileSize),
			colMem, memStr,
			colCPU, cpuStr,
			colLast, lastStr,
		)

		// Description line (indented under the row)
		desc := s.Description
		// Append note if present
		if notesMap != nil {
			if note := notesMap[s.ID]; note != "" {
				noteText := "📝 " + note
				if desc != "" {
					desc = desc + "  " + noteText
				} else {
					desc = noteText
				}
			}
		}
		maxDescWidth := width - 6
		if maxDescWidth > 0 && desc != "" {
			desc = "    " + truncate(desc, maxDescWidth)
		} else {
			desc = ""
		}

		isIDE := s.Environment == "ide"
		if i == cursor {
			sel := selectedRowStyle
			if isIDE {
				sel = ideSelStyle
			}
			rowList = append(rowList, sel.Width(width).Render(truncate(row, width)))
			if desc != "" {
				rowList = append(rowList, sel.Width(width).Render(desc))
			} else {
				rowList = append(rowList, "")
			}
		} else if isIDE {
			rowList = append(rowList, ideRowStyle.Render(truncate(row, width)))
			rowList = append(rowList, ideRowStyle.Render(desc))
		} else {
			rowList = append(rowList, rowStyle.Render(truncate(row, width)))
			if desc != "" {
				rowList = append(rowList, noteStyle.Render(desc))
			} else {
				rowList = append(rowList, descStyle.Render(desc))
			}
		}
	}

	// Pad remaining height
	for len(rowList) < height {
		rowList = append(rowList, "")
	}

	return strings.Join(rowList, "\n")
}

// truncate trims a string to a maximum visible width, adding ellipsis if needed.
// It is ANSI-aware: escape sequences are not counted toward the visible width.
func truncate(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if ansi.StringWidth(s) <= maxWidth {
		return s
	}
	if maxWidth <= 3 {
		return ansi.Truncate(s, maxWidth, "")
	}
	return ansi.Truncate(s, maxWidth-1, "") + "\u2026"
}
