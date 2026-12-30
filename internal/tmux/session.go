package tmux

import (
	"os/exec"
	"strings"
)

// ClaudePane holds information about a tmux pane running Claude Code.
type ClaudePane struct {
	SessionName string
	WindowIndex string
	PanePID     string
	Command     string
}

// FindClaudeSession finds tmux panes running Claude Code.
// It lists all panes across all sessions and filters for those
// whose current command contains "claude".
func FindClaudeSession() ([]ClaudePane, error) {
	out, err := exec.Command("tmux", "list-panes", "-a", "-F",
		"#{session_name}:#{window_index}:#{pane_pid}:#{pane_current_command}").Output()
	if err != nil {
		return nil, err
	}

	var list []ClaudePane
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		partList := strings.SplitN(line, ":", 4)
		if len(partList) < 4 {
			continue
		}
		cmd := strings.ToLower(partList[3])
		if strings.Contains(cmd, "claude") {
			list = append(list, ClaudePane{
				SessionName: partList[0],
				WindowIndex: partList[1],
				PanePID:     partList[2],
				Command:     partList[3],
			})
		}
	}
	return list, nil
}
