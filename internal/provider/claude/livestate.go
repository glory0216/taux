package claude

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// LiveState is what a running Claude Code process reports about itself in
// sessions/<pid>.json. The format is internal to Claude Code, so every field
// is optional.
type LiveState struct {
	PID             int
	SessionID       string
	Name            string
	Kind            string // "interactive" or "bg"
	Status          string // "busy", "idle", "waiting", or something newer
	WaitingFor      string
	TmuxSession     string // empty together with WindowID and PaneID when not in tmux
	WindowID        string // "@17"
	PaneID          string // "%29"
	StatusUpdatedAt time.Time
}

var (
	tmuxFieldPattern = regexp.MustCompile(`^(.*):(@\d+)\.(%\d+)$`)
	// sessionIDPattern keeps an ID safe to use inside a file name and a glob.
	sessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

// LiveStateDir returns the directory holding the per-process state files.
func LiveStateDir(dataDir string) string {
	return filepath.Join(dataDir, "sessions")
}

// ProcessAlive reports whether a process with this pid exists.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// ReadLiveState reads the state file of one process. It does not check that
// the process is still alive.
func ReadLiveState(dir string, pid int) (LiveState, bool) {
	return readLiveStateFile(filepath.Join(dir, strconv.Itoa(pid)+".json"))
}

func readLiveStateFile(path string) (LiveState, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return LiveState{}, false
	}
	var raw struct {
		PID             int    `json:"pid"`
		SessionID       string `json:"sessionId"`
		Name            string `json:"name"`
		Kind            string `json:"kind"`
		Status          string `json:"status"`
		WaitingFor      string `json:"waitingFor"`
		Tmux            string `json:"tmux"`
		StatusUpdatedAt int64  `json:"statusUpdatedAt"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return LiveState{}, false
	}
	if raw.PID == 0 {
		raw.PID, _ = strconv.Atoi(strings.TrimSuffix(filepath.Base(path), ".json"))
	}
	if raw.PID <= 0 || !sessionIDPattern.MatchString(raw.SessionID) {
		return LiveState{}, false
	}
	state := LiveState{
		PID:        raw.PID,
		SessionID:  raw.SessionID,
		Name:       raw.Name,
		Kind:       raw.Kind,
		Status:     raw.Status,
		WaitingFor: raw.WaitingFor,
	}
	if m := tmuxFieldPattern.FindStringSubmatch(raw.Tmux); m != nil {
		state.TmuxSession, state.WindowID, state.PaneID = m[1], m[2], m[3]
	}
	if raw.StatusUpdatedAt > 0 {
		state.StatusUpdatedAt = time.UnixMilli(raw.StatusUpdatedAt)
	}
	return state, true
}

// LoadLiveStates returns one state per session for the processes that are
// still alive, ordered by session ID. When a session has two live files, the
// one with a tmux location wins, then the newest status.
func LoadLiveStates(dir string) []LiveState {
	entryList, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	bySession := make(map[string]LiveState)
	for _, entry := range entryList {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		state, ok := readLiveStateFile(filepath.Join(dir, entry.Name()))
		if !ok || !ProcessAlive(state.PID) {
			continue
		}
		if old, seen := bySession[state.SessionID]; seen && !preferState(state, old) {
			continue
		}
		bySession[state.SessionID] = state
	}

	result := make([]LiveState, 0, len(bySession))
	for _, state := range bySession {
		result = append(result, state)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].SessionID < result[j].SessionID })
	return result
}

func preferState(a, b LiveState) bool {
	if (a.PaneID != "") != (b.PaneID != "") {
		return a.PaneID != ""
	}
	return a.StatusUpdatedAt.After(b.StatusUpdatedAt)
}
