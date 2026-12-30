package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/glory0216/taux/internal/config"
	"github.com/glory0216/taux/internal/model"
	"github.com/glory0216/taux/internal/notify"
	"github.com/glory0216/taux/internal/provider/claude"
	"github.com/glory0216/taux/internal/tmux"
	"github.com/glory0216/taux/internal/turn"
)

// providerSessionSnapshot stores just enough info about an active non-Claude session
// to produce a useful notification if the process disappears on the next poll.
type providerSessionSnapshot struct {
	PID     int    `json:"pid"`
	ShortID string `json:"short_id"`
	Project string `json:"project"`
}

// watchState persists active session IDs and alerted states between invocations.
type watchState struct {
	ActiveIDList    []string                               `json:"active_ids"`
	WaitingIDList   []string                               `json:"waiting_ids"`    // sessions already alerted as waiting
	ProviderSession map[string][]providerSessionSnapshot   `json:"provider_session"` // non-Claude providers: name → snapshots
}

// detectGoneSnapshots returns the snapshots whose PID no longer appears in currentPIDSet.
func detectGoneSnapshots(prev []providerSessionSnapshot, currentPIDSet map[int]bool) []providerSessionSnapshot {
	var gone []providerSessionSnapshot
	for _, s := range prev {
		if !currentPIDSet[s.PID] {
			gone = append(gone, s)
		}
	}
	return gone
}

// sessionTeamInfo caches per-session team metadata to avoid repeated file reads.
type sessionTeamInfo struct {
	teamName  string
	agentName string
	project   string
}

func newStatusCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Status bar output for tmux",
		Long:  "Single-line output for tmux status-right. Designed to complete in <50ms.",
		RunE: func(_ *cobra.Command, _ []string) error {
			claudeDataDir := config.ExpandPath(app.Config.Providers.Claude.DataDir)

			// Claude-specific: active process list for pane detection and notifications
			claudeActiveList, _ := claude.FindActiveProcess()

			// Notification: completion + input waiting (Claude-specific state detection)
			if app.Config.General.NotifyDesktop {
				notifySessionEvent(claudeActiveList, claudeDataDir, app)
			}

			// Count active sessions across ALL providers via registry
			activeCount := countAllActiveProcesses(app, len(claudeActiveList))

			// Output: active count + current pane's session branch (Claude-specific)
			if activeCount == 0 {
				fmt.Print("#[fg=colour242]\u25cb#[fg=default]")
			} else {
				branchStr := currentPaneBranch(claudeActiveList, claudeDataDir)
				if branchStr != "" {
					fmt.Printf("#[fg=green]\u25cf %d#[fg=default]  %s", activeCount, branchStr)
				} else {
					fmt.Printf("#[fg=green]\u25cf %d#[fg=default]", activeCount)
				}
			}
			fmt.Print(myTurnSegment(claude.NewTurnReader(claudeDataDir).Read(app.Config.Turn.Labels(), time.Now())))

			return nil
		},
	}

	return cmd
}

// notifySessionEvent detects completed sessions and sessions waiting for input,
// then alerts the corresponding tmux window tab.
func notifySessionEvent(activeList []claude.ProcessInfo, claudeDataDir string, app *App) {
	configDir := filepath.Dir(config.ConfigPath())
	statePath := filepath.Join(configDir, ".watch-state.json")

	// Hold an exclusive flock for the entire read-modify-write cycle.
	// tmux fires `taux status` every ~10s; without a lock, concurrent
	// processes can race on the file and drop notifications or alias data.
	_ = os.MkdirAll(configDir, 0o755)
	stateFile, err := os.OpenFile(statePath, os.O_RDWR|os.O_CREATE, 0o644)
	if err == nil {
		defer stateFile.Close()
		if ferr := syscall.Flock(int(stateFile.Fd()), syscall.LOCK_EX); ferr != nil {
			// Filesystem does not support advisory locks (e.g. NFS).
			// Continue without a lock — notifications may occasionally duplicate
			// but this is preferable to silently dropping all notifications.
			fmt.Fprintf(os.Stderr, "taux: flock: %v\n", ferr)
		} else {
			defer syscall.Flock(int(stateFile.Fd()), syscall.LOCK_UN) //nolint:errcheck
		}
	}

	// Build current active state
	currentIDSet := make(map[string]bool, len(activeList))
	var currentIDList []string
	for _, proc := range activeList {
		if proc.SessionID != "" {
			currentIDSet[proc.SessionID] = true
			currentIDList = append(currentIDList, proc.SessionID)
		}
	}

	// Read previous state (from locked file)
	var prev watchState
	if stateFile != nil {
		if data, err := io.ReadAll(stateFile); err == nil {
			_ = json.Unmarshal(data, &prev)
		}
	}
	prevWaitingSet := make(map[string]bool)
	for _, id := range prev.WaitingIDList {
		prevWaitingSet[id] = true
	}

	aliasMap := config.LoadAlias(configDir)
	prevActiveSet := make(map[string]bool, len(prev.ActiveIDList))
	for _, id := range prev.ActiveIDList {
		prevActiveSet[id] = true
	}

	// 0) Auto-alias new child sessions (teamName present = agent-spawned)
	autoAliasNewSession(currentIDList, prevActiveSet, aliasMap, claudeDataDir, configDir)

	// 1) Detect gone sessions (were active, now gone)
	sessionProjectMap := goneProjectMap(prev.ActiveIDList, currentIDSet, func() ([]model.Session, error) {
		return claude.ScanSession(claudeDataDir)
	})
	for _, prevID := range prev.ActiveIDList {
		if currentIDSet[prevID] {
			continue
		}
		shortID := prevID
		if len(shortID) > 6 {
			shortID = shortID[:6]
		}
		project := sessionProjectMap[prevID]
		alias := config.GetAlias(aliasMap, prevID)
		// Check JSONL now: if last state was end_turn → user closed it
		// Otherwise → agent was interrupted or session ended mid-work
		lastState := claude.DetectSessionState(prevID, claudeDataDir)
		if lastState == claude.StateWaitingInput {
			msg := formatClosedMessage(shortID, project, alias)
			_ = notify.Send("taux", msg)
		} else {
			msg := formatCompletionMessage(shortID, project, alias)
			_ = notify.Send("taux", msg)
		}
	}

	// 2) Detect sessions waiting for input
	var currentWaitingList []string
	liveMap := claude.LiveStatesByID(claudeDataDir)
	for _, sid := range currentIDList {
		state := claude.StateOf(sid, claudeDataDir, liveMap)
		// A state that cannot be read for a moment must not alert again.
		if state == claude.StateUnknown && prevWaitingSet[sid] {
			currentWaitingList = append(currentWaitingList, sid)
		}
		if state == claude.StateWaitingInput {
			currentWaitingList = append(currentWaitingList, sid)

			// Desktop notify on new transition only
			if !prevWaitingSet[sid] {
				shortID := sid
				if len(shortID) > 6 {
					shortID = shortID[:6]
				}
				alias := config.GetAlias(aliasMap, sid)
				msg := "\u270b " + shortID
				if alias != "" {
					msg += " (" + alias + ")"
				}
				msg += " waiting for input"
				_ = notify.Send("taux", msg)
			}
		}
	}

	// Save current state
	current := watchState{
		ActiveIDList:  currentIDList,
		WaitingIDList: currentWaitingList,
	}

	// 3) Non-Claude provider completion notifications
	notifyProviderEvents(context.Background(), app, &prev, &current)

	if data, err := json.Marshal(current); err == nil && stateFile != nil {
		_ = stateFile.Truncate(0)
		_, _ = stateFile.WriteAt(data, 0)
	}
}

// goneProjectMap maps session IDs to project names for the notifications about
// gone sessions. The scan reads every log, so it runs only when one is gone.
func goneProjectMap(prevIDList []string, currentIDSet map[string]bool, scan func() ([]model.Session, error)) map[string]string {
	result := make(map[string]string)
	if !slices.ContainsFunc(prevIDList, func(id string) bool { return !currentIDSet[id] }) {
		return result
	}
	if sessionList, err := scan(); err == nil {
		for _, s := range sessionList {
			result[s.ID] = s.Project
		}
	}
	return result
}

// currentPaneBranch finds the Claude session running in the current tmux pane
// and returns its git branch (with [wt] suffix if in a worktree).
// Returns "" if no session is found in the current pane.
func currentPaneBranch(activeList []claude.ProcessInfo, claudeDataDir string) string {
	panePID, err := tmux.CurrentPanePID()
	if err != nil || panePID == 0 {
		return ""
	}

	// Build PPID map once (single ps call) then walk in memory for each session.
	ppidMap := claude.BuildPPIDMap()

	// Find the active session whose PID is a child of the current pane
	var matched *claude.ProcessInfo
	for i := range activeList {
		if activeList[i].SessionID != "" && claude.IsChildOf(activeList[i].PID, panePID, ppidMap) {
			matched = &activeList[i]
			break
		}
	}
	if matched == nil {
		return ""
	}

	// Get branch from session metadata (quick scan of first ~40 lines)
	branch, cwd := claude.QuickBranchAndCWD(matched.SessionID, claudeDataDir)
	if branch == "" {
		return ""
	}

	result := "#[fg=colour242]" + branch + "#[fg=default]"
	if cwd != "" && claude.IsWorktree(cwd) {
		result += " #[fg=colour242][wt]#[fg=default]"
	}
	return result
}

// myTurnSegment counts the sessions waiting for the user, or is "" for none.
func myTurnSegment(sessionList []claude.TurnSession) string {
	n := 0
	for _, s := range sessionList {
		if s.Item.Class == turn.Mine {
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("  #[fg=yellow]\u270b %d#[fg=default]", n)
}

// formatCompletionMessage builds the notification string for a completed session.
func formatCompletionMessage(shortID, project, alias string) string {
	msg := "\u2713 " + shortID
	if alias != "" {
		msg += " (" + alias + ")"
	}
	if project != "" {
		msg += " [" + project + "]"
	}
	msg += " completed"
	return msg
}

// autoAliasNewSession assigns an alias to newly appeared agent-spawned sessions.
// A child session is identified by having a teamName in its metadata.
// Alias format: "parentAlias/agentName" or "teamName/agentName" or just "agentName".
func autoAliasNewSession(currentIDList []string, prevActiveSet map[string]bool, aliasMap map[string]string, claudeDataDir, configDir string) {
	// Pre-compute team info for all active sessions to avoid O(n²) file reads when
	// buildChildAlias scans all sessions looking for a parent.
	teamInfoByID := make(map[string]sessionTeamInfo, len(currentIDList))
	for _, sid := range currentIDList {
		t, a, p := claude.QuickTeamInfo(sid, claudeDataDir)
		teamInfoByID[sid] = sessionTeamInfo{t, a, p}
	}

	changed := false
	for _, sid := range currentIDList {
		if prevActiveSet[sid] || aliasMap[sid] != "" {
			continue
		}
		info := teamInfoByID[sid]
		if info.teamName == "" {
			continue
		}
		alias := buildChildAlias(aliasMap, currentIDList, sid, info.teamName, info.agentName, info.project, teamInfoByID)
		if alias == "" {
			continue
		}
		aliasMap[sid] = alias
		changed = true
	}

	if changed {
		_ = config.SaveAlias(configDir, aliasMap)
	}
}

// buildChildAlias creates an alias for a child session by looking for a parent alias.
// Parent heuristic: active session in same project without teamName that has an alias.
func buildChildAlias(aliasMap map[string]string, activeIDList []string, childSID, teamName, agentName, project string, teamInfoByID map[string]sessionTeamInfo) string {
	suffix := agentName
	if suffix == "" {
		suffix = teamName
	}

	for _, sid := range activeIDList {
		if sid == childSID {
			continue
		}
		pInfo := teamInfoByID[sid]
		if pInfo.project != project || pInfo.teamName != "" {
			continue
		}
		if parentAlias := aliasMap[sid]; parentAlias != "" {
			return parentAlias + "/" + suffix
		}
	}

	return suffix
}

// formatClosedMessage builds the notification string for a manually closed session.
func formatClosedMessage(shortID, project, alias string) string {
	msg := "\u23f9 " + shortID
	if alias != "" {
		msg += " (" + alias + ")"
	}
	if project != "" {
		msg += " [" + project + "]"
	}
	msg += " closed"
	return msg
}

// countAllActiveProcesses returns the total number of active agent sessions
// across all registered providers. Claude processes are passed in: finding
// them runs lsof and is too slow to do twice.
func countAllActiveProcesses(app *App, claudeCount int) int {
	ctx := context.Background()
	total := 0
	for _, p := range app.Registry.Available() {
		if p.Name() == "claude" {
			total += claudeCount
		} else if status, err := p.GetStatus(ctx); err == nil {
			total += status.ActiveCount
		}
	}
	return total
}

// buildProviderSnapshot builds a snapshot from a session for persistence between polls.
func buildProviderSnapshot(s model.Session) providerSessionSnapshot {
	shortID := s.ShortID
	if shortID == "" {
		if len(s.ID) >= 6 {
			shortID = s.ID[:6]
		} else {
			shortID = s.ID
		}
	}
	return providerSessionSnapshot{PID: s.PID, ShortID: shortID, Project: s.Project}
}

// currentPIDSet builds a set of active PIDs from a session list (excludes PID 0).
func currentPIDSet(sessionList []model.Session) map[int]bool {
	set := make(map[int]bool, len(sessionList))
	for _, s := range sessionList {
		if s.PID > 0 {
			set[s.PID] = true
		}
	}
	return set
}

// notifyProviderEvents sends completion notifications for non-Claude providers
// when a previously-seen process PID disappears. Cursor is skipped because
// its process runs persistently regardless of session activity.
//
// Reliability note: PID-to-session mapping is only deterministic for providers
// that expose the session ID in process arguments (currently only Codex via
// --resume). For Gemini, Aider, and OpenCode the mapping is positional — if
// the session list order changes between polls (e.g. a new session is created),
// a false-positive completion notification may fire once. This is a known
// limitation that cannot be fixed without upstream CLI support.
func notifyProviderEvents(ctx context.Context, app *App, prev *watchState, current *watchState) {
	if current.ProviderSession == nil {
		current.ProviderSession = make(map[string][]providerSessionSnapshot)
	}

	for _, prov := range app.Registry.Available() {
		name := prov.Name()
		if name == "claude" || name == "cursor" {
			continue
		}

		activeSessions, err := prov.ActiveSession(ctx)
		if err != nil {
			continue
		}

		pidSet := currentPIDSet(activeSessions)

		// Build snapshot list for this poll cycle.
		// For providers with reliable PID→session mapping (Codex exposes session ID
		// via --resume in process args), store full session metadata.
		// For positional providers (Gemini, Aider, OpenCode), store only the PID so
		// that a session-list reorder does not trigger a false-positive completion
		// notification with the wrong session name.
		reliableMapping := name == "codex"
		var snapshots []providerSessionSnapshot
		for _, s := range activeSessions {
			if s.PID > 0 {
				if reliableMapping {
					snapshots = append(snapshots, buildProviderSnapshot(s))
				} else {
					snapshots = append(snapshots, providerSessionSnapshot{PID: s.PID})
				}
			}
		}
		current.ProviderSession[name] = snapshots

		// Notify for sessions whose PID disappeared since last poll.
		// Use "taux" as app name (same as Claude) so macOS groups all taux
		// notifications together; provider name appears in the message body.
		for _, gone := range detectGoneSnapshots(prev.ProviderSession[name], pidSet) {
			var msg string
			if gone.ShortID != "" {
				msg = "[" + name + "] " + formatCompletionMessage(gone.ShortID, gone.Project, "")
			} else {
				msg = "[" + name + "] \u2713 session completed"
			}
			_ = notify.Send("taux", msg)
		}
	}
}
