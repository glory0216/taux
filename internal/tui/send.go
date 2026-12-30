package tui

import (
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/glory0216/taux/internal/provider/claude"
	"github.com/glory0216/taux/internal/turn"
)

// paneDeps are the outside effects of jumping to and typing into a pane.
type paneDeps struct {
	tmux      func(args ...string) (string, error)
	readState func(pid int) (claude.LiveState, bool)
	alive     func(pid int) bool
	parentMap func() map[int]int
	sleep     func(time.Duration)
}

func newPaneDeps(claudeDataDir string) paneDeps {
	return paneDeps{
		tmux: func(args ...string) (string, error) {
			out, err := exec.Command("tmux", args...).CombinedOutput()
			if err != nil {
				return "", fmt.Errorf("tmux %s: %s", args[0], strings.TrimSpace(string(out)))
			}
			return strings.TrimSpace(string(out)), nil
		},
		readState: func(pid int) (claude.LiveState, bool) {
			return claude.ReadLiveState(claude.LiveStateDir(claudeDataDir), pid)
		},
		alive:     claude.ProcessAlive,
		parentMap: claude.BuildPPIDMap,
		sleep:     time.Sleep,
	}
}

// sendText types text into the session's pane and presses Enter. opened is the
// state seen when the input was opened. Every check runs again here: Enter in
// a pane with a permission dialog would approve it.
func (d paneDeps) sendText(opened claude.LiveState, text string) error {
	text = turn.OneLine(text)
	if text == "" {
		return errors.New("empty text")
	}
	state, ok := d.readState(opened.PID)
	switch {
	case !ok:
		return errors.New("the session's state file is gone")
	case state.SessionID != opened.SessionID:
		return errors.New("the process now runs another session")
	case !d.alive(state.PID):
		return errors.New("the session process has exited")
	case state.Status != "idle":
		return fmt.Errorf("the session is %q, not idle", state.Status)
	case state.StatusUpdatedAt.IsZero() || !state.StatusUpdatedAt.Equal(opened.StatusUpdatedAt):
		return errors.New("the session changed since the input was opened")
	case state.PaneID == "" || state.PaneID != opened.PaneID:
		return errors.New("the session has no tmux pane, or it moved")
	}
	if err := d.checkPane(state); err != nil {
		return err
	}

	// tmux reads a trailing ";" in an argument as a command separator.
	draft, found, err := d.inputBox(state.PaneID)
	switch {
	case err != nil:
		return err
	case !found:
		return errors.New("no input box, a dialog or menu may be open")
	case draft != "":
		return errors.New("the input box already has text")
	}

	// tmux reads a trailing ";" in an argument as a command separator.
	keys := text
	if strings.HasSuffix(keys, ";") {
		keys = strings.TrimSuffix(keys, ";") + `\;`
	}
	if _, err := d.tmux("send-keys", "-t", state.PaneID, "-l", "--", keys); err != nil {
		return err
	}
	// Enter only once the text is seen in the box: a dialog that took the keys
	// would take Enter as an approval.
	shown := d.poll(15, func() bool {
		draft, found, err := d.inputBox(state.PaneID)
		return err == nil && found && holdsText(draft, text)
	})
	if !shown {
		return errors.New("typed but not submitted, check that pane")
	}
	if _, err := d.tmux("send-keys", "-t", state.PaneID, "Enter"); err != nil {
		return err
	}
	submitted := d.poll(20, func() bool {
		draft, found, err := d.inputBox(state.PaneID)
		return err == nil && (!found || !holdsText(draft, text))
	})
	if !submitted {
		return errors.New("typed, but it may not have been submitted")
	}
	return nil
}

func (d paneDeps) inputBox(paneID string) (draft string, found bool, err error) {
	screen, err := d.tmux("capture-pane", "-p", "-e", "-t", paneID)
	if err != nil {
		return "", false, err
	}
	draft, found = parseInputBox(screen)
	return draft, found, nil
}

// poll tries done every 100ms, at most tries times.
func (d paneDeps) poll(tries int, done func() bool) bool {
	for i := 0; i < tries; i++ {
		if done() {
			return true
		}
		d.sleep(100 * time.Millisecond)
	}
	return false
}

// checkPane verifies that the pane exists, takes keys, and runs the session.
func (d paneDeps) checkPane(state claude.LiveState) error {
	out, err := d.tmux("display-message", "-p", "-t", state.PaneID, "#{pane_id} #{pane_pid} #{pane_in_mode}")
	if err != nil {
		return err
	}
	// display-message can succeed for a missing pane, so compare the ID.
	field := strings.Fields(out)
	if len(field) != 3 || field[0] != state.PaneID {
		return errors.New("the pane no longer exists")
	}
	if field[2] != "0" {
		return errors.New("the pane is in copy mode")
	}
	panePID, err := strconv.Atoi(field[1])
	if err != nil || panePID <= 1 || !claude.IsChildOf(state.PID, panePID, d.parentMap()) {
		return errors.New("the pane does not run this session")
	}
	return nil
}

// jump shows the session's pane in the current tmux client. A pane ID is a
// valid target for all three commands, and survives session and window renames.
func (d paneDeps) jump(state claude.LiveState) error {
	if state.PaneID == "" {
		return errors.New("no tmux location for this session")
	}
	for _, command := range []string{"switch-client", "select-window", "select-pane"} {
		if _, err := d.tmux(command, "-t", state.PaneID); err != nil {
			return err
		}
	}
	return nil
}

// copyToClipboard uses the first clipboard tool found, then the tmux buffer.
func copyToClipboard(text string) error {
	commandList := [][]string{
		{"wl-copy"},
		{"xclip", "-selection", "clipboard"},
		{"xsel", "-ib"},
		{"tmux", "load-buffer", "-w", "-"},
	}
	if runtime.GOOS == "darwin" {
		commandList = append([][]string{{"pbcopy"}}, commandList...)
	}
	for _, command := range commandList {
		if _, err := exec.LookPath(command[0]); err != nil {
			continue
		}
		cmd := exec.Command(command[0], command[1:]...)
		cmd.Stdin = strings.NewReader(text)
		return cmd.Run()
	}
	return errors.New("no clipboard tool found")
}
