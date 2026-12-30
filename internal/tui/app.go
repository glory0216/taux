package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/glory0216/taux/internal/config"
	"github.com/glory0216/taux/internal/model"
	"github.com/glory0216/taux/internal/provider"
	"github.com/glory0216/taux/internal/provider/claude"
	"github.com/glory0216/taux/internal/stats"
	tmuxpkg "github.com/glory0216/taux/internal/tmux"
	"github.com/glory0216/taux/internal/tui/component"
	"github.com/glory0216/taux/internal/tui/view"
)

// tabID identifies which tab is active.
type tabID int

const (
	tabMyTurn tabID = iota
	tabSessions
	tabStats
	tabProjects
	tabCount
)

// viewMode identifies the current view within a tab.
type viewMode int

const (
	viewList viewMode = iota
	viewDetail
)

// --- Bubbletea messages ---

type sessionListMsg struct {
	sessionList []model.Session
	err         error
}

type sessionDetailMsg struct {
	detail *model.SessionDetail
	err    error
}

type statsMsg struct {
	stats *model.StatsCache
	agg   *model.AggregatedStats
	err   error
}

type projectListMsg struct {
	projectList []model.Project
}

type statusMsg struct {
	status *provider.ProviderStatus
}

type tickMsg time.Time

type killResultMsg struct {
	sessionID string
	err       error
}

type deleteResultMsg struct {
	sessionID string
	err       error
}

type memorizeResultMsg struct {
	sessionID string
	outPath   string
	err       error
}

type cleanBrokenResultMsg struct {
	deleted int
	err     error
}

type cleanOldResultMsg struct {
	deleted int
	days    int
	err     error
}

// AttachRequest is exported so the caller can check after TUI exits.
type AttachRequest struct {
	SessionID string
	Alias     string // tmux window name (empty → falls back to short session ID)
}

// ReplayRequest is exported so the caller can launch the replay TUI after dashboard exits.
type ReplayRequest struct {
	SessionID string
	FilePath  string
	Project   string
	Model     string
}

// todayMsg carries a copy of the stats with today's numbers filled in.
type todayMsg model.AggregatedStats

// stateUpdateMsg carries a fresh state map for active sessions.
type stateUpdateMsg map[string]model.SessionState

// stateTickMsg is sent by the 2-second state polling ticker.
type stateTickMsg time.Time

// tmuxWindowMapMsg carries a freshly-built sessionID→windowLabel map.
type tmuxWindowMapMsg map[string]string

// tmuxStateEffectsMsg is a no-op message that signals async tmux side-effects completed.
type tmuxStateEffectsMsg struct{}

// Model is the main bubbletea model for the TUI dashboard.
type Model struct {
	registry *provider.Registry
	cfg      *config.Config
	version  string

	width, height int
	activeTab     tabID
	viewMode      viewMode

	// Session list
	sessionList []model.Session
	cursor      int
	offset      int // scroll offset

	// Detail view
	detail *model.SessionDetail

	// Stats
	stats         *model.StatsCache
	agg           *model.AggregatedStats
	todayTokens   stats.TodayTokensFunc
	supplementing bool

	// Projects
	projectList []model.Project

	// Aggregate status for status bar
	providerStatus *provider.ProviderStatus

	// Filter
	filterActive bool
	filterText   string

	// State
	statusText string
	loading    bool
	err        error
	keys       keyMap

	// Disk usage
	diskUsageBytes int64

	// forceRefresh prevents tick from overwriting a manual refresh in flight
	forceRefresh bool

	// Confirm dialog
	confirmActive bool
	confirmPrompt string
	confirmCmd    tea.Cmd

	// Session alias
	aliasMap        map[string]string
	renameActive    bool
	renameText      string
	renameSessionID string

	// Session notes
	notesMap      map[string]string
	noteActive    bool
	noteText      string
	noteSessionID string

	// Clean old sessions input
	cleanOldActive bool
	cleanOldText   string

	// Attach request (set before quitting to signal attach)
	attachRequest *AttachRequest

	// Replay request (set before quitting to signal replay)
	replayRequest *ReplayRequest

	// tmux window map: sessionID → "[W0]" label
	tmuxWindowMap map[string]string

	// prevStateMap tracks last known states for transition detection
	prevStateMap map[string]model.SessionState

	// Multi-select
	selectedSet map[string]bool

	// Quick Peek panel toggle
	peekEnabled bool

	// "My turn" tab
	turns myTurnState
}

// GetAttachRequest returns the attach request if the user chose to attach.
func (m *Model) GetAttachRequest() *AttachRequest {
	return m.attachRequest
}

// GetReplayRequest returns the replay request if the user chose to replay.
func (m *Model) GetReplayRequest() *ReplayRequest {
	return m.replayRequest
}

// NewModel creates a new TUI model.
func NewModel(registry *provider.Registry, cfg *config.Config, version string, initialStatus string) *Model {
	configDir := filepath.Dir(config.ConfigPath())
	m := &Model{
		registry:      registry,
		cfg:           cfg,
		version:       version,
		keys:          defaultKeyMap,
		aliasMap:      config.LoadAlias(configDir),
		notesMap:      config.LoadNotes(configDir),
		statusText:    initialStatus,
		tmuxWindowMap: make(map[string]string),
		prevStateMap:  make(map[string]model.SessionState),
		selectedSet:   make(map[string]bool),
		turns:         newMyTurnState(config.ExpandPath(cfg.Providers.Claude.DataDir)),
	}
	m.todayTokens = m.claudeTodayTokens
	return m
}

// Init loads initial data.
func (m *Model) Init() tea.Cmd {
	m.loading = true
	return tea.Batch(
		tea.ClearScreen,
		m.loadSessionList(),
		m.loadStats(),
		m.loadStatus(),
		m.tickCmd(),
		m.stateTickCmd(),
		m.loadTurns(),
	)
}

// Update handles messages.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case tickMsg:
		if m.forceRefresh {
			// Skip tick — a manual refresh is in flight
			return m, m.tickCmd()
		}
		return m, tea.Batch(
			m.loadSessionList(),
			m.loadStatus(),
			m.tickCmd(),
		)

	case sessionListMsg:
		m.loading = false
		m.forceRefresh = false
		if msg.err != nil {
			m.err = msg.err
			return m, nil
		}
		m.sessionList = msg.sessionList
		m.projectList = model.BuildProjectList(msg.sessionList)
		if m.statusText == "Refreshing..." {
			m.statusText = ""
		}
		// Clamp cursor
		filtered := m.filteredSessionList()
		if m.cursor >= len(filtered) {
			m.cursor = max(0, len(filtered)-1)
		}
		// Update the tmux window map and today's stats asynchronously
		return m, tea.Batch(m.refreshTmuxWindowMapCmd(), m.supplementToday())

	case tmuxWindowMapMsg:
		m.tmuxWindowMap = map[string]string(msg)
		return m, nil

	case tmuxStateEffectsMsg:
		return m, nil

	case stateUpdateMsg:
		// Apply state updates to session list and detect transitions.
		// Collect tmux side-effects to run asynchronously (exec.Command blocks).
		stateMap := map[string]model.SessionState(msg)
		type sideEffect struct {
			fn func()
		}
		var effects []func()
		for i := range m.sessionList {
			s := &m.sessionList[i]
			if s.Status != model.SessionActive {
				continue
			}
			if newState, ok := stateMap[s.ID]; ok {
				// Treat transient Unknown as "no change" — the tail-read heuristic
				// can momentarily fail on sidechain-heavy turns. Keeping the old
				// state prevents alert oscillation (e.g. waiting→unknown→waiting).
				if newState == model.StateUnknown || newState == "" {
					s.State = m.prevStateMap[s.ID]
					continue
				}
				prev := m.prevStateMap[s.ID]
				// Notify on working→waiting_input transition
				if prev == model.StateWorking && newState == model.StateWaitingInput {
					alias := config.GetAlias(m.aliasMap, s.ID)
					if alias == "" {
						alias = s.ShortID
					}
					notifyAlias := alias
					effects = append(effects, func() {
						_ = tmuxDisplayMsg(" " + notifyAlias + " is waiting")
						renameTmuxWindowSuffix(notifyAlias, "!")
					})
				} else if newState == model.StateWorking && prev != model.StateWorking {
					alias := config.GetAlias(m.aliasMap, s.ID)
					if alias == "" {
						alias = s.ShortID
					}
					workAlias := alias
					effects = append(effects, func() {
						renameTmuxWindowSuffix(workAlias, "*")
					})
				}
				m.prevStateMap[s.ID] = newState
				s.State = newState
			}
		}
		if len(effects) == 0 {
			return m, nil
		}
		capturedEffects := effects
		return m, func() tea.Msg {
			for _, fn := range capturedEffects {
				fn()
			}
			return tmuxStateEffectsMsg{}
		}

	case stateTickMsg:
		return m, tea.Batch(m.loadActiveStates(), m.loadTurns(), m.stateTickCmd())

	case turnListMsg:
		m.setTurns(msg)
		return m, nil

	case sendResultMsg:
		if msg.err != nil {
			m.statusText = "Send failed: " + msg.err.Error()
		} else {
			m.statusText = "Sent to " + msg.name
		}
		return m, m.loadTurns()

	case jumpResultMsg:
		if msg.err != nil {
			m.statusText = msg.err.Error()
			return m, nil
		}
		return m, tea.Quit

	case sessionDetailMsg:
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			m.statusText = "Error loading session detail"
			return m, nil
		}
		m.detail = msg.detail
		m.viewMode = viewDetail
		return m, nil

	case statsMsg:
		if msg.err == nil {
			m.stats = msg.stats
			m.agg = msg.agg
			return m, m.supplementToday()
		}
		return m, nil

	case todayMsg:
		m.supplementing = false
		// A reload may have brought today's numbers in the meantime.
		if m.agg != nil && m.agg.TodaySessions == 0 && m.agg.TodayMessages == 0 {
			m.agg.TodaySessions, m.agg.TodayMessages = msg.TodaySessions, msg.TodayMessages
			m.agg.TodayTokens, m.agg.TodayCacheRead, m.agg.TodayCacheWrite = msg.TodayTokens, msg.TodayCacheRead, msg.TodayCacheWrite
		}
		return m, nil

	case statusMsg:
		m.providerStatus = msg.status
		return m, nil

	case aliasMoveMsg:
		delete(m.aliasMap, msg.oldSID)
		return m, m.applyAlias(msg.newSID, msg.alias)

	case killResultMsg:
		if msg.err != nil {
			m.statusText = "Kill failed: " + msg.err.Error()
		} else {
			m.statusText = "Killed session " + msg.sessionID
		}
		return m, m.loadSessionList()

	case deleteResultMsg:
		if msg.err != nil {
			m.statusText = "Delete failed: " + msg.err.Error()
		} else {
			m.statusText = "Deleted session " + msg.sessionID
		}
		return m, m.loadSessionList()

	case memorizeResultMsg:
		if msg.err != nil {
			m.statusText = "Memorize failed: " + msg.err.Error()
		} else {
			short := msg.sessionID
			if len(short) > 6 {
				short = short[:6]
			}
			m.statusText = "Memorized " + short + " → " + msg.outPath
		}
		return m, m.loadSessionList()

	case cleanBrokenResultMsg:
		if msg.err != nil {
			m.statusText = "Clean failed: " + msg.err.Error()
		} else if msg.deleted == 0 {
			m.statusText = "No broken sessions found"
		} else {
			m.statusText = fmt.Sprintf("Cleaned %d broken sessions", msg.deleted)
		}
		return m, m.loadSessionList()

	case cleanOldResultMsg:
		if msg.err != nil {
			m.statusText = "Clean failed: " + msg.err.Error()
		} else if msg.deleted == 0 {
			m.statusText = fmt.Sprintf("No sessions older than %dd", msg.days)
		} else {
			m.statusText = fmt.Sprintf("Deleted %d sessions older than %dd", msg.deleted, msg.days)
		}
		return m, m.loadSessionList()

	case multiKillResultMsg:
		m.selectedSet = make(map[string]bool)
		if msg.err != nil {
			m.statusText = fmt.Sprintf("Multi-kill failed: %s", msg.err.Error())
		} else {
			m.statusText = fmt.Sprintf("Killed %d sessions", msg.count)
		}
		return m, m.loadSessionList()

	case tileResultMsg:
		if msg.err != nil {
			m.statusText = "Tile failed: " + msg.err.Error()
		} else {
			m.statusText = "Windows tiled"
		}
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)
	}

	return m, nil
}

// handleKey processes key presses.
func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// If confirm dialog is active, handle y/n
	if m.confirmActive {
		return m.handleConfirmKey(msg)
	}

	// If rename is active, handle text input
	if m.renameActive {
		return m.handleRenameKey(msg)
	}

	// If note input is active, handle text input
	if m.noteActive {
		return m.handleNoteKey(msg)
	}

	// If clean-old days input is active, handle text input
	if m.cleanOldActive {
		return m.handleCleanOldKey(msg)
	}

	// If filter is active, handle text input
	if m.filterActive {
		return m.handleFilterKey(msg)
	}

	if m.turns.input != nil {
		return m.handleSendKey(msg)
	}

	if m.activeTab == tabMyTurn && m.viewMode == viewList {
		if cmd, handled := m.handleMyTurnKey(msg); handled {
			return m, cmd
		}
	}

	switch {
	case matchKey(msg, m.keys.Quit):
		return m, tea.Quit

	case matchKey(msg, m.keys.Back):
		if m.viewMode == viewDetail {
			m.viewMode = viewList
			m.detail = nil
			return m, nil
		}
		return m, tea.Quit

	case matchKey(msg, m.keys.Tab):
		m.activeTab = (m.activeTab + 1) % tabCount
		m.viewMode = viewList
		m.cursor = 0
		m.offset = 0
		return m, nil

	case matchKey(msg, m.keys.ShiftTab):
		m.activeTab = (m.activeTab + tabCount - 1) % tabCount
		m.viewMode = viewList
		m.cursor = 0
		m.offset = 0
		return m, nil

	case matchKey(msg, m.keys.Up):
		if m.viewMode == viewList {
			if m.cursor > 0 {
				m.cursor--
				if m.cursor < m.offset {
					m.offset = m.cursor
				}
			}
		}
		return m, nil

	case matchKey(msg, m.keys.Down):
		if m.viewMode == viewList {
			filtered := m.currentListLen()
			if m.cursor < filtered-1 {
				m.cursor++
				visibleCount := m.visibleSessionCount()
				if m.cursor >= m.offset+visibleCount {
					m.offset = m.cursor - visibleCount + 1
				}
			}
		}
		return m, nil

	case matchKey(msg, m.keys.PageDown):
		if m.viewMode == viewList {
			filtered := m.currentListLen()
			visibleCount := m.visibleSessionCount()
			m.cursor += visibleCount
			if m.cursor >= filtered {
				m.cursor = filtered - 1
			}
			if m.cursor >= m.offset+visibleCount {
				m.offset = m.cursor - visibleCount + 1
			}
		}
		return m, nil

	case matchKey(msg, m.keys.PageUp):
		if m.viewMode == viewList {
			visibleCount := m.visibleSessionCount()
			m.cursor -= visibleCount
			if m.cursor < 0 {
				m.cursor = 0
			}
			if m.cursor < m.offset {
				m.offset = m.cursor
			}
		}
		return m, nil

	case matchKey(msg, m.keys.Enter):
		if m.viewMode == viewList && m.activeTab == tabSessions {
			filtered := m.filteredSessionList()
			if m.cursor >= 0 && m.cursor < len(filtered) {
				m.loading = true
				return m, m.loadSessionDetail(filtered[m.cursor].ID)
			}
		}
		return m, nil

	case matchKey(msg, m.keys.Search):
		if m.viewMode == viewList {
			m.filterActive = true
			return m, nil
		}
		return m, nil

	case matchKey(msg, m.keys.Refresh):
		m.loading = true
		m.statusText = "Refreshing..."
		m.registry.ClearAllCache()
		m.forceRefresh = true
		return m, tea.Batch(
			m.loadSessionList(),
			m.loadStats(),
			m.loadStatus(),
			m.loadTurns(),
		)

	case matchKey(msg, m.keys.Kill):
		if m.activeTab == tabSessions && m.viewMode == viewList {
			// Multi-kill if any selected
			if len(m.selectedSet) > 0 {
				n := len(m.selectedSet)
				ids := make([]string, 0, n)
				for id := range m.selectedSet {
					ids = append(ids, id)
				}
				m.setConfirm(
					fmt.Sprintf("Kill %d sessions? [y/N]", n),
					m.killMultiSession(ids),
				)
				return m, nil
			}
			filtered := m.filteredSessionList()
			if m.cursor >= 0 && m.cursor < len(filtered) {
				s := filtered[m.cursor]
				short := s.ShortID
				if s.Status == model.SessionActive {
					m.setConfirm(fmt.Sprintf("Kill session %s? [y/N]", short), m.killSession(s.ID))
				} else {
					m.setConfirm(fmt.Sprintf("Delete session %s? [y/N]", short), m.deleteSession(s.ID))
				}
			}
		}
		return m, nil

	case matchKey(msg, m.keys.Delete):
		if m.activeTab == tabSessions && m.viewMode == viewList {
			filtered := m.filteredSessionList()
			if m.cursor >= 0 && m.cursor < len(filtered) {
				s := filtered[m.cursor]
				m.setConfirm(fmt.Sprintf("Delete session %s? [y/N]", s.ShortID), m.deleteSession(s.ID))
			}
		}
		return m, nil

	case matchKey(msg, m.keys.Memorize):
		if m.activeTab == tabSessions && m.viewMode == viewList {
			filtered := m.filteredSessionList()
			if m.cursor >= 0 && m.cursor < len(filtered) {
				s := filtered[m.cursor]
				memorizeDir := config.ExpandPath(m.cfg.Memorize.Dir)
				m.setConfirm(
					fmt.Sprintf("Memorize & delete %s? [y/N]", s.ShortID),
					m.memorizeAndDeleteSession(s.ID, memorizeDir),
				)
			}
		}
		return m, nil

	case matchKey(msg, m.keys.MemorizeKeep):
		if m.activeTab == tabSessions && m.viewMode == viewList {
			filtered := m.filteredSessionList()
			if m.cursor >= 0 && m.cursor < len(filtered) {
				s := filtered[m.cursor]
				memorizeDir := config.ExpandPath(m.cfg.Memorize.Dir)
				m.setConfirm(
					fmt.Sprintf("Memorize %s (keep file)? [y/N]", s.ShortID),
					m.memorizeSessionOnly(s.ID, memorizeDir),
				)
			}
		}
		return m, nil

	case matchKey(msg, m.keys.Attach):
		if m.activeTab == tabSessions && m.viewMode == viewList {
			filtered := m.filteredSessionList()
			if m.cursor >= 0 && m.cursor < len(filtered) {
				s := filtered[m.cursor]
				if s.Environment == "ide" {
					m.statusText = "Cannot attach: IDE session (use Cursor/VSCode)"
					return m, nil
				}
				if isBrokenSession(s) {
					sid := s.ID
					m.setConfirm(
						fmt.Sprintf("Broken session %s. Delete it? [y/N]", s.ShortID),
						m.deleteSession(sid),
					)
					return m, nil
				}
				alias := config.GetAlias(m.aliasMap, s.ID)
				// Check if a tmux window is already open for this session
				if os.Getenv("TMUX") != "" {
					winName := alias
					if winName == "" {
						winName = s.ShortID
						if len(winName) > 6 {
							winName = winName[:6]
						}
					}
					if winID, found := tmuxpkg.FindWindowByName(winName); found {
						_ = tmuxpkg.SelectWindow(winID)
						m.statusText = "Jumped to window: " + winName
						return m, nil
					}
				}
				m.attachRequest = &AttachRequest{
					SessionID: s.ID,
					Alias:     alias,
				}
				return m, tea.Quit
			}
		}
		return m, nil

	case matchKey(msg, m.keys.Replay):
		if m.activeTab == tabSessions && m.viewMode == viewList {
			filtered := m.filteredSessionList()
			if m.cursor >= 0 && m.cursor < len(filtered) {
				s := filtered[m.cursor]
				if s.FilePath == "" {
					m.statusText = "No file path for this session"
					return m, nil
				}
				m.replayRequest = &ReplayRequest{
					SessionID: s.ID,
					FilePath:  s.FilePath,
					Project:   s.Project,
					Model:     s.Model,
				}
				return m, tea.Quit
			}
		}
		return m, nil

	case matchKey(msg, m.keys.CleanBroken):
		m.setConfirm("Clean all broken sessions? [y/N]", m.cleanBrokenSessions())
		return m, nil

	case matchKey(msg, m.keys.CleanOld):
		m.cleanOldActive = true
		m.cleanOldText = "30"
		m.statusText = ""
		return m, nil

	case matchKey(msg, m.keys.Rename):
		if m.activeTab == tabSessions && m.viewMode == viewList {
			filtered := m.filteredSessionList()
			if m.cursor >= 0 && m.cursor < len(filtered) {
				s := filtered[m.cursor]
				m.renameActive = true
				m.renameSessionID = s.ID
				m.renameText = config.GetAlias(m.aliasMap, s.ID)
				m.statusText = ""
			}
		}
		return m, nil

	case matchKey(msg, m.keys.Note):
		if m.activeTab == tabSessions && m.viewMode == viewList {
			filtered := m.filteredSessionList()
			if m.cursor >= 0 && m.cursor < len(filtered) {
				s := filtered[m.cursor]
				m.noteActive = true
				m.noteSessionID = s.ID
				m.noteText = config.GetNote(m.notesMap, s.ID)
				m.statusText = ""
			}
		}
		return m, nil

	case matchKey(msg, m.keys.Peek):
		m.peekEnabled = !m.peekEnabled
		return m, nil

	case matchKey(msg, m.keys.Select):
		// Only act when not in filter mode
		if !m.filterActive && m.activeTab == tabSessions && m.viewMode == viewList {
			filtered := m.filteredSessionList()
			if m.cursor >= 0 && m.cursor < len(filtered) {
				s := filtered[m.cursor]
				if m.selectedSet[s.ID] {
					delete(m.selectedSet, s.ID)
				} else {
					m.selectedSet[s.ID] = true
				}
			}
		}
		return m, nil

	case matchKey(msg, m.keys.Escape):
		// Clear multi-select on Escape (when no other modal is active)
		if len(m.selectedSet) > 0 {
			m.selectedSet = make(map[string]bool)
			m.statusText = ""
			return m, nil
		}
		// Default back behavior
		if m.viewMode == viewDetail {
			m.viewMode = viewList
			m.detail = nil
		}
		return m, nil

	case matchKey(msg, m.keys.Tile):
		if m.activeTab == tabSessions && m.viewMode == viewList {
			// Collect open tmux window names for AI sessions
			var winNames []string
			seen := make(map[string]bool)
			for _, s := range m.sessionList {
				if s.Status != model.SessionActive {
					continue
				}
				alias := config.GetAlias(m.aliasMap, s.ID)
				name := alias
				if name == "" {
					name = s.ShortID
					if len(name) > 6 {
						name = name[:6]
					}
				}
				if !seen[name] {
					seen[name] = true
					winNames = append(winNames, name)
				}
			}
			if len(winNames) == 0 {
				m.statusText = "No active sessions to tile"
				return m, nil
			}
			m.setConfirm(
				fmt.Sprintf("Tile %d sessions into panes? Windows will be merged (irreversible) [y/N]", len(winNames)),
				m.tileWindows(winNames),
			)
		}
		return m, nil
	}

	return m, nil
}

// setConfirm activates the confirm dialog.
func (m *Model) setConfirm(prompt string, cmd tea.Cmd) {
	m.confirmActive = true
	m.confirmPrompt = prompt
	m.confirmCmd = cmd
	m.statusText = ""
}

// handleConfirmKey handles y/n input for the confirm dialog.
func (m *Model) handleConfirmKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	defer func() {
		m.confirmActive = false
		m.confirmPrompt = ""
	}()

	s := string(msg.Runes)
	if s == "y" || s == "Y" {
		cmd := m.confirmCmd
		m.confirmCmd = nil
		return m, cmd
	}

	m.confirmCmd = nil
	m.statusText = "Cancelled"
	return m, nil
}

// handleRenameKey handles text input for session rename.
func (m *Model) handleRenameKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEscape:
		m.renameActive = false
		m.renameText = ""
		m.renameSessionID = ""
		m.statusText = "Cancelled"
		return m, nil
	case tea.KeyEnter:
		alias := strings.TrimSpace(m.renameText)
		sid := m.renameSessionID
		m.renameActive = false
		m.renameText = ""
		m.renameSessionID = ""

		if alias == "" {
			// Remove alias
			return m, m.applyAlias(sid, "")
		}

		// Check for duplicate alias on a different session
		if existingSID := m.findSessionByAlias(alias); existingSID != "" && existingSID != sid {
			existingShort := existingSID
			if len(existingShort) > 6 {
				existingShort = existingShort[:6]
			}
			// Capture values for the confirm closure
			newSID, newAlias := sid, alias
			m.setConfirm(
				fmt.Sprintf("\"%s\" already used by %s. Move? [y/N]", alias, existingShort),
				func() tea.Msg {
					return aliasMoveMsg{oldSID: existingSID, newSID: newSID, alias: newAlias}
				},
			)
			return m, nil
		}

		return m, m.applyAlias(sid, alias)
	case tea.KeyBackspace:
		if len(m.renameText) > 0 {
			m.renameText = m.renameText[:len(m.renameText)-1]
		}
		return m, nil
	default:
		if msg.Type == tea.KeyRunes {
			m.renameText += string(msg.Runes)
		}
		return m, nil
	}
}

// handleNoteKey handles text input for session note.
func (m *Model) handleNoteKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEscape:
		m.noteActive = false
		m.noteText = ""
		m.noteSessionID = ""
		m.statusText = "Cancelled"
		return m, nil
	case tea.KeyEnter:
		note := strings.TrimSpace(m.noteText)
		sid := m.noteSessionID
		m.noteActive = false
		m.noteText = ""
		m.noteSessionID = ""

		if note == "" {
			delete(m.notesMap, sid)
		} else {
			m.notesMap[sid] = note
		}
		configDir := filepath.Dir(config.ConfigPath())
		if err := config.SaveNotes(configDir, m.notesMap); err != nil {
			m.statusText = "Save note failed: " + err.Error()
		} else if note == "" {
			m.statusText = "Note removed"
		} else {
			m.statusText = "Note saved"
		}
		return m, nil
	case tea.KeyBackspace:
		if len(m.noteText) > 0 {
			m.noteText = m.noteText[:len(m.noteText)-1]
		}
		return m, nil
	default:
		if msg.Type == tea.KeyRunes {
			m.noteText += string(msg.Runes)
		}
		return m, nil
	}
}

// aliasMoveMsg is dispatched when the user confirms moving an alias from one session to another.
type aliasMoveMsg struct {
	oldSID string
	newSID string
	alias  string
}

// findSessionByAlias returns the session ID that currently holds the given alias, or "".
func (m *Model) findSessionByAlias(alias string) string {
	for sid, a := range m.aliasMap {
		if a == alias {
			return sid
		}
	}
	return ""
}

// applyAlias sets or removes an alias, persists to disk, and returns a tea.Cmd
// that asynchronously renames any open tmux window named after this session.
func (m *Model) applyAlias(sid, alias string) tea.Cmd {
	oldAlias := m.aliasMap[sid]

	if alias == "" {
		delete(m.aliasMap, sid)
	} else {
		m.aliasMap[sid] = alias
	}

	configDir := filepath.Dir(config.ConfigPath())
	if err := config.SaveAlias(configDir, m.aliasMap); err != nil {
		m.statusText = "Save alias failed: " + err.Error()
	} else if alias == "" {
		m.statusText = "Alias removed"
	} else {
		m.statusText = "Alias set: " + alias
	}

	// Best-effort: rename the tmux window that was opened for this session.
	// The window was named after the old alias (if any) or the short session ID.
	shortID := sid
	if len(shortID) > 6 {
		shortID = shortID[:6]
	}
	oldName := oldAlias
	if oldName == "" {
		oldName = shortID
	}
	newName := alias
	if newName == "" {
		newName = shortID
	}
	if oldName == newName || os.Getenv("TMUX") == "" {
		return nil
	}
	return func() tea.Msg {
		renameTmuxWindow(oldName, newName)
		return tmuxStateEffectsMsg{}
	}
}

// renameTmuxWindow finds a tmux window by name and renames it.
// No-op if tmux is not running or no matching window exists.
func renameTmuxWindow(oldName, newName string) {
	if os.Getenv("TMUX") == "" || oldName == newName {
		return
	}
	// List all windows across all sessions: "windowID windowName"
	out, err := exec.Command("tmux", "list-windows", "-a", "-F", "#{window_id} #{window_name}").Output()
	if err != nil {
		return
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		parts := strings.SplitN(line, " ", 2)
		if len(parts) == 2 && parts[1] == oldName {
			_ = exec.Command("tmux", "rename-window", "-t", parts[0], newName).Run()
			return // rename first match only
		}
	}
}

// handleFilterKey handles key input while the filter bar is active.
func (m *Model) handleFilterKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEscape:
		m.filterActive = false
		m.filterText = ""
		m.cursor = 0
		m.offset = 0
		return m, nil
	case tea.KeyEnter:
		m.filterActive = false
		m.cursor = 0
		m.offset = 0
		return m, nil
	case tea.KeyBackspace:
		if len(m.filterText) > 0 {
			m.filterText = m.filterText[:len(m.filterText)-1]
			m.cursor = 0
			m.offset = 0
		}
		return m, nil
	default:
		if msg.Type == tea.KeyRunes {
			m.filterText += string(msg.Runes)
			m.cursor = 0
			m.offset = 0
		}
		return m, nil
	}
}

// handleCleanOldKey handles text input for the days prompt (L key).
func (m *Model) handleCleanOldKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEscape:
		m.cleanOldActive = false
		m.cleanOldText = ""
		m.statusText = "Cancelled"
		return m, nil
	case tea.KeyEnter:
		text := strings.TrimSpace(m.cleanOldText)
		m.cleanOldActive = false
		m.cleanOldText = ""

		days, err := strconv.Atoi(text)
		if err != nil || days <= 0 {
			m.statusText = "Invalid number: " + text
			return m, nil
		}

		m.setConfirm(
			fmt.Sprintf("Delete all sessions older than %dd? [y/N]", days),
			m.cleanOldSessions(days),
		)
		return m, nil
	case tea.KeyBackspace:
		if len(m.cleanOldText) > 0 {
			m.cleanOldText = m.cleanOldText[:len(m.cleanOldText)-1]
		}
		return m, nil
	default:
		if msg.Type == tea.KeyRunes {
			m.cleanOldText += string(msg.Runes)
		}
		return m, nil
	}
}

// View renders the TUI.
func (m *Model) View() string {
	if m.width == 0 || m.height == 0 {
		return "Loading..."
	}

	var sections []string

	// Greeting banner. "My turn" goes without it to leave room for the cards.
	if m.activeTab != tabMyTurn {
		sections = append(sections, m.renderGreeting())
	}

	// Tab bar
	myTurnTitle := m.cfg.Turn.TabTitle
	if n := len(m.turns.mine); n > 0 {
		myTurnTitle = fmt.Sprintf("%s %d", myTurnTitle, n)
	}
	tabBar := component.RenderTabs(
		[]string{myTurnTitle, "Sessions", "Stats", "Projects"},
		int(m.activeTab),
		m.width,
	)
	sections = append(sections, tabBar)

	// Filter bar (if active or has text)
	if m.activeTab != tabMyTurn && (m.filterActive || m.filterText != "") {
		sections = append(sections, view.RenderFilterBar(m.filterText, m.filterActive, m.width))
	}

	// Separator
	sections = append(sections, DimStyle.Render(strings.Repeat("─", m.width)))

	// Status bar text
	displayStatus := m.statusText
	if m.confirmActive {
		displayStatus = m.confirmPrompt
	} else if m.cleanOldActive {
		displayStatus = "Days (default 30): " + m.cleanOldText + "█"
	} else if m.renameActive {
		displayStatus = "Rename: " + m.renameText + "█"
	} else if m.noteActive {
		displayStatus = "Note: " + m.noteText + "█"
	} else if len(m.selectedSet) > 0 {
		displayStatus = fmt.Sprintf("%d selected — K=kill  Esc=clear", len(m.selectedSet))
	}
	if m.activeTab == tabMyTurn {
		sections = append(sections, m.renderMyTurn(displayStatus, max(m.height-len(sections), 1)))
		return strings.Join(sections, "\n")
	}

	// Main content
	contentHeight := m.contentHeight()
	var content string
	switch {
	case m.viewMode == viewDetail && m.detail != nil:
		content = view.RenderSessionDetail(m.detail, m.width, contentHeight)
	case m.activeTab == tabSessions:
		// Show peek panel if enabled and terminal is wide enough
		showPeek := m.peekEnabled && m.width >= 120
		filtered := m.filteredSessionList()
		if showPeek {
			peekWidth := m.width * 30 / 100
			listWidth := m.width - peekWidth - 1
			listContent := view.RenderSessionList(filtered, m.aliasMap, m.tmuxWindowMap, m.notesMap, m.selectedSet, m.cursor, m.offset, listWidth, contentHeight)
			// Get selected session for peek
			var peekSession *model.Session
			if m.cursor >= 0 && m.cursor < len(filtered) {
				s := filtered[m.cursor]
				peekSession = &s
			}
			peekContent := view.RenderPeekPanel(peekSession, m.aliasMap, m.notesMap, peekWidth, contentHeight)
			content = lipgloss.JoinHorizontal(lipgloss.Top, listContent, peekContent)
		} else {
			content = view.RenderSessionList(filtered, m.aliasMap, m.tmuxWindowMap, m.notesMap, m.selectedSet, m.cursor, m.offset, m.width, contentHeight)
		}
	case m.activeTab == tabStats:
		content = view.RenderStatsPanel(m.stats, m.agg, m.diskUsageBytes, m.width, contentHeight)
	case m.activeTab == tabProjects:
		content = view.RenderProjectList(m.projectList, m.cursor, m.offset, m.width, contentHeight)
	}
	sections = append(sections, content)

	// Bottom separator
	sections = append(sections, DimStyle.Render(strings.Repeat("─", m.width)))

	statusBar := component.RenderStatusBar(m.providerStatus, displayStatus, m.width)
	sections = append(sections, statusBar)

	return strings.Join(sections, "\n")
}

// renderGreeting builds the box banner header with live stats, key hints, and git URL.
func (m *Model) renderGreeting() string {
	w := m.width
	if w < 20 {
		w = 20
	}

	// Gather stats
	activeCount := 0
	totalCount := len(m.sessionList)
	for _, s := range m.sessionList {
		if s.Status == model.SessionActive {
			activeCount++
		}
	}
	todayTokens := ""
	if m.agg != nil && m.agg.TodayTokens > 0 {
		todayTokens = fmt.Sprintf(" · %s tokens today", formatCompactNumber(m.agg.TodayTokens))
	}

	// Inner width (inside box borders)
	inner := w - 4 // 2 for "│ " and " │"
	if inner < 10 {
		inner = 10
	}

	borderColor := lipgloss.NewStyle().Foreground(ColorBorder)
	titleColor := lipgloss.NewStyle().Bold(true).Foreground(ColorPrimary)
	dimColor := lipgloss.NewStyle().Foreground(ColorDim)
	activeColor := lipgloss.NewStyle().Foreground(ColorActive)
	keyColor := lipgloss.NewStyle().Foreground(ColorAccent)
	labelColor := lipgloss.NewStyle().Foreground(lipgloss.Color("#D1D5DB"))

	// Build lines
	topBorder := borderColor.Render("┌" + strings.Repeat("─", inner+2) + "┐")
	botBorder := borderColor.Render("└" + strings.Repeat("─", inner+2) + "┘")

	pad := func(content string, visibleLen int) string {
		gap := inner - visibleLen
		if gap < 0 {
			gap = 0
		}
		return borderColor.Render("│") + " " + content + strings.Repeat(" ", gap) + " " + borderColor.Render("│")
	}

	// Line 1: Logo + version
	logo := titleColor.Render("⬡  t a u x")
	ver := dimColor.Render("v" + m.version)
	logoVisLen := 10 // "⬡  t a u x"
	verVisLen := len("v" + m.version)
	gap := inner - logoVisLen - verVisLen
	if gap < 1 {
		gap = 1
	}
	line1 := logo + strings.Repeat(" ", gap) + ver
	line1Full := borderColor.Render("│") + " " + line1 + " " + borderColor.Render("│")

	// Line 2: Subtitle
	subtitle := dimColor.Render("extend tmux for AI sessions")
	line2 := pad(subtitle, 28)

	// Line 3: empty
	lineEmpty := pad("", 0)

	// Line 4: Stats
	statsStr := activeColor.Render(fmt.Sprintf("● %d active", activeCount)) +
		dimColor.Render(fmt.Sprintf(" · ○ %d sessions", totalCount)) +
		dimColor.Render(todayTokens)
	statsVisLen := len(fmt.Sprintf("● %d active · ○ %d sessions", activeCount, totalCount)) + len(todayTokens)
	line4 := pad(statsStr, statsVisLen)

	// Line 5: Keys row 1 — session actions
	kr1 := keyColor.Render("a") + labelColor.Render(" attach") + "  " +
		keyColor.Render("K") + labelColor.Render(" kill") + "    " +
		keyColor.Render("d") + labelColor.Render(" delete") + "  " +
		keyColor.Render("/") + labelColor.Render(" search")
	kr1VisLen := len("a attach  K kill    d delete  / search")
	line5 := pad(kr1, kr1VisLen)

	// Line 6: Keys row 2 — memorize & maintenance
	kr2 := keyColor.Render("M") + labelColor.Render(" memorize") + "  " +
		keyColor.Render("m") + labelColor.Render(" archive") + "  " +
		keyColor.Render("C") + labelColor.Render(" clean") + "  " +
		keyColor.Render("L") + labelColor.Render(" clean old")
	kr2VisLen := len("M memorize  m archive  C clean  L clean old")
	line6 := pad(kr2, kr2VisLen)

	// Line 7: Keys row 3 — navigation & misc
	kr3 := keyColor.Render("R") + labelColor.Render(" replay") + "  " +
		keyColor.Render("n") + labelColor.Render(" rename") + "  " +
		keyColor.Render("r") + labelColor.Render(" refresh") + "   " +
		keyColor.Render("q") + labelColor.Render(" quit")
	kr3VisLen := len("R replay  n rename  r refresh   q quit")
	line7 := pad(kr3, kr3VisLen)

	return strings.Join([]string{
		topBorder,
		line1Full,
		line2,
		lineEmpty,
		line4,
		lineEmpty,
		line5,
		line6,
		line7,
		botBorder,
	}, "\n")
}

// formatCompactNumber formats a number with SI suffixes.
func formatCompactNumber(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// --- Commands ---

func (m *Model) loadSessionList() tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		sessionList, err := m.registry.AllSession(ctx, provider.Filter{})
		return sessionListMsg{sessionList: sessionList, err: err}
	}
}

func (m *Model) loadSessionDetail(id string) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		for _, p := range m.registry.Available() {
			detail, err := p.GetSession(ctx, id)
			if err == nil && detail != nil {
				return sessionDetailMsg{detail: detail}
			}
		}
		return sessionDetailMsg{err: fmt.Errorf("session %s not found", id)}
	}
}

func (m *Model) loadStats() tea.Cmd {
	return func() tea.Msg {
		claudeDataDir := config.ExpandPath(m.cfg.Providers.Claude.DataDir)
		statsPath := filepath.Join(claudeDataDir, "stats-cache.json")

		data, err := os.ReadFile(statsPath)
		if err != nil {
			return statsMsg{err: err}
		}

		var statsCache model.StatsCache
		if err := json.Unmarshal(data, &statsCache); err != nil {
			return statsMsg{err: err}
		}

		overrideMap := m.cfg.Pricing.ToTokenPriceMap()
		agg := stats.AggregateStats(&statsCache, overrideMap)

		// Disk usage
		projectsDir := filepath.Join(claudeDataDir, "projects")
		pattern := filepath.Join(projectsDir, "*", "*.jsonl")
		matchList, _ := filepath.Glob(pattern)
		var diskBytes int64
		for _, match := range matchList {
			if st, statErr := os.Stat(match); statErr == nil {
				diskBytes += st.Size()
			}
		}
		agg.DiskUsageBytes = diskBytes

		return statsMsg{stats: &statsCache, agg: agg}
	}
}

func (m *Model) loadStatus() tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		status, _ := m.registry.AggregateStatus(ctx)
		return statusMsg{status: status}
	}
}

func (m *Model) killSession(id string) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		for _, p := range m.registry.Available() {
			if err := p.KillSession(ctx, id); err == nil {
				return killResultMsg{sessionID: id}
			}
		}
		return killResultMsg{sessionID: id, err: fmt.Errorf("no provider could kill session %s", id)}
	}
}

func (m *Model) deleteSession(id string) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		for _, p := range m.registry.Available() {
			if err := p.DeleteSession(ctx, id); err == nil {
				return deleteResultMsg{sessionID: id}
			}
		}
		return deleteResultMsg{sessionID: id, err: fmt.Errorf("delete failed")}
	}
}

func (m *Model) memorizeAndDeleteSession(id string, outDir string) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		// Try each provider for memorize (currently only claude supports it)
		for _, p := range m.registry.Available() {
			if cp, ok := p.(interface {
				MemorizeSession(id string, outDir string) (string, error)
			}); ok {
				outPath, err := cp.MemorizeSession(id, outDir)
				if err != nil {
					return memorizeResultMsg{sessionID: id, err: err}
				}
				// Delete the session after memorize
				_ = p.DeleteSession(ctx, id)
				return memorizeResultMsg{sessionID: id, outPath: outPath}
			}
		}
		return memorizeResultMsg{sessionID: id, err: fmt.Errorf("no provider supports memorize")}
	}
}

func (m *Model) memorizeSessionOnly(id string, outDir string) tea.Cmd {
	return func() tea.Msg {
		for _, p := range m.registry.Available() {
			if cp, ok := p.(interface {
				MemorizeSession(id string, outDir string) (string, error)
			}); ok {
				outPath, err := cp.MemorizeSession(id, outDir)
				if err != nil {
					return memorizeResultMsg{sessionID: id, err: err}
				}
				return memorizeResultMsg{sessionID: id, outPath: outPath}
			}
		}
		return memorizeResultMsg{sessionID: id, err: fmt.Errorf("no provider supports memorize")}
	}
}

func (m *Model) cleanBrokenSessions() tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		sessionList, err := m.registry.AllSession(ctx, provider.Filter{})
		if err != nil {
			return cleanBrokenResultMsg{err: err}
		}

		cutoff := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
		var deleted int
		for _, s := range sessionList {
			isBroken := false
			if s.StartedAt.IsZero() && s.LastActive.IsZero() {
				isBroken = true
			} else if !s.StartedAt.IsZero() && s.StartedAt.Before(cutoff) {
				isBroken = true
			} else if s.StartedAt.IsZero() && !s.LastActive.IsZero() && s.LastActive.Before(cutoff) {
				isBroken = true
			}
			if isBroken {
				for _, p := range m.registry.Available() {
					if err := p.DeleteSession(ctx, s.ID); err == nil {
						deleted++
						break
					}
				}
			}
		}
		return cleanBrokenResultMsg{deleted: deleted}
	}
}

// isBrokenSession returns true if a session has broken/missing timestamps.
func isBrokenSession(s model.Session) bool {
	cutoff := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if s.StartedAt.IsZero() && s.LastActive.IsZero() {
		return true
	}
	if !s.StartedAt.IsZero() && s.StartedAt.Before(cutoff) {
		return true
	}
	if s.StartedAt.IsZero() && !s.LastActive.IsZero() && s.LastActive.Before(cutoff) {
		return true
	}
	return false
}

func (m *Model) cleanOldSessions(days int) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		sessionList, err := m.registry.AllSession(ctx, provider.Filter{})
		if err != nil {
			return cleanOldResultMsg{days: days, err: err}
		}

		cutoff := time.Now().AddDate(0, 0, -days)
		var deleted int
		for _, s := range sessionList {
			ts := s.LastActive
			if ts.IsZero() {
				ts = s.StartedAt
			}
			if ts.IsZero() || ts.Before(cutoff) {
				for _, p := range m.registry.Available() {
					if err := p.DeleteSession(ctx, s.ID); err == nil {
						deleted++
						break
					}
				}
			}
		}
		return cleanOldResultMsg{deleted: deleted, days: days}
	}
}

func (m *Model) tickCmd() tea.Cmd {
	return tea.Tick(30*time.Second, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

func (m *Model) stateTickCmd() tea.Cmd {
	return tea.Tick(2*time.Second, func(t time.Time) tea.Msg {
		return stateTickMsg(t)
	})
}

func (m *Model) loadActiveStates() tea.Cmd {
	// Snapshot active sessions to avoid data race
	var activeSessions []model.Session
	for _, s := range m.sessionList {
		if s.Status == model.SessionActive {
			activeSessions = append(activeSessions, s)
		}
	}
	claudeDataDir := config.ExpandPath(m.cfg.Providers.Claude.DataDir)
	return func() tea.Msg {
		stateMap := make(map[string]model.SessionState)
		liveMap := claude.LiveStatesByID(claudeDataDir)
		for _, s := range activeSessions {
			cs := claude.StateOf(s.ID, claudeDataDir, liveMap)
			switch cs {
			case claude.StateWorking:
				stateMap[s.ID] = model.StateWorking
			case claude.StateWaitingInput:
				stateMap[s.ID] = model.StateWaitingInput
			default:
				stateMap[s.ID] = model.StateUnknown
			}
		}
		return stateUpdateMsg(stateMap)
	}
}

func (m *Model) killMultiSession(ids []string) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		var lastErr error
		var killed int
		for _, id := range ids {
			for _, p := range m.registry.Available() {
				if err := p.KillSession(ctx, id); err == nil {
					killed++
					break
				} else {
					lastErr = err
				}
			}
		}
		return multiKillResultMsg{count: killed, err: lastErr}
	}
}

type multiKillResultMsg struct {
	count int
	err   error
}

func (m *Model) tileWindows(winNames []string) tea.Cmd {
	return func() tea.Msg {
		err := tmuxTileWindows(winNames)
		if err != nil {
			return tileResultMsg{err: err}
		}
		return tileResultMsg{}
	}
}

type tileResultMsg struct {
	err error
}

// refreshTmuxWindowMapCmd returns a tea.Cmd that asynchronously rebuilds the
// sessionID→windowLabel map and delivers the result as tmuxWindowMapMsg.
// The map is rebuilt from scratch each time to avoid stale entries.
func (m *Model) refreshTmuxWindowMapCmd() tea.Cmd {
	if os.Getenv("TMUX") == "" {
		return nil
	}
	// Snapshot immutable data needed in the goroutine.
	aliasSnapshot := make(map[string]string, len(m.aliasMap))
	for k, v := range m.aliasMap {
		aliasSnapshot[k] = v
	}
	shortIDSnap := make(map[string]string, len(m.sessionList))
	for _, s := range m.sessionList {
		shortIDSnap[s.ShortID] = s.ID
		if len(s.ShortID) > 6 {
			shortIDSnap[s.ShortID[:6]] = s.ID
		}
	}
	return func() tea.Msg {
		// Build reverse alias map: alias → sessionID
		reverseAlias := make(map[string]string, len(aliasSnapshot))
		for id, alias := range aliasSnapshot {
			reverseAlias[alias] = id
		}

		out, err := tmuxListWindowNames()
		if err != nil {
			return tmuxWindowMapMsg(nil)
		}
		result := make(map[string]string)
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			parts := strings.SplitN(line, " ", 2)
			if len(parts) != 2 {
				continue
			}
			winIdx := parts[0]
			winName := strings.TrimRight(parts[1], "*!") // strip state suffix
			label := "[W" + winIdx + "]"
			if sid, ok := reverseAlias[winName]; ok {
				result[sid] = label
				continue
			}
			if sid, ok := shortIDSnap[winName]; ok {
				result[sid] = label
			}
		}
		return tmuxWindowMapMsg(result)
	}
}

// renameTmuxWindowSuffix finds a window by base name (without suffix) and renames it.
// suffix "" removes any existing suffix marker (* or !).
func renameTmuxWindowSuffix(baseName, suffix string) {
	if os.Getenv("TMUX") == "" {
		return
	}
	out, err := exec.Command("tmux", "list-windows", "-a", "-F", "#{window_id} #{window_name}").Output()
	if err != nil {
		return
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		parts := strings.SplitN(line, " ", 2)
		if len(parts) != 2 {
			continue
		}
		winID, winName := parts[0], parts[1]
		// Strip existing suffix
		cleanName := strings.TrimRight(winName, "*!")
		if cleanName == baseName {
			newName := baseName + suffix
			if newName != winName {
				_ = exec.Command("tmux", "rename-window", "-t", winID, newName).Run()
			}
			return
		}
	}
}

// tmuxDisplayMsg shows a brief notification in tmux status bar.
func tmuxDisplayMsg(msg string) error {
	if os.Getenv("TMUX") == "" {
		return nil
	}
	return exec.Command("tmux", "display-message", "-d", "3000", msg).Run()
}

// tmuxListWindowNames returns "windowIndex windowName" lines from current tmux session.
func tmuxListWindowNames() (string, error) {
	out, err := exec.Command("tmux", "list-windows", "-F", "#{window_index} #{window_name}").Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// tmuxTileWindows calls the tmux package function.
func tmuxTileWindows(winNames []string) error {
	return tmuxpkg.TileSessionWindows(winNames)
}

// --- Helpers ---

func (m *Model) filteredSessionList() []model.Session {
	if m.filterText == "" {
		return m.sessionList
	}

	aliasMap := m.aliasMap
	// First: metadata filter (fast)
	metaFiltered := provider.FilterSessionList(m.sessionList, m.filterText, func(id string) string {
		return config.GetAlias(aliasMap, id)
	})

	// If metadata matched some sessions, return those
	if len(metaFiltered) > 0 {
		return metaFiltered
	}

	// Fallback: full-text search in session files (slower)
	var result []model.Session
	for _, s := range m.sessionList {
		if s.FilePath != "" && claude.SearchInSession(s.FilePath, m.filterText) {
			result = append(result, s)
		}
	}
	return result
}

func (m *Model) currentListLen() int {
	switch m.activeTab {
	case tabSessions:
		return len(m.filteredSessionList())
	case tabProjects:
		return len(m.projectList)
	default:
		return 0
	}
}

func (m *Model) visibleSessionCount() int {
	// Sessions tab uses 2 lines per session (row + description)
	h := m.contentHeight()
	return max((h-1)/2, 1) // -1 for header, /2 for two lines each
}

func (m *Model) contentHeight() int {
	// Chrome: greeting(10) + tabs(1) + separator(1) + separator(1) + statusbar(1) = 14
	// Plus filter bar if active
	used := 14
	if m.filterActive || m.filterText != "" {
		used++
	}
	h := m.height - used
	if h < 1 {
		h = 1
	}
	return h
}

func matchKey(msg tea.KeyMsg, binding key.Binding) bool {
	for _, k := range binding.Keys() {
		if msg.String() == k {
			return true
		}
	}
	return false
}

// supplementToday fills today's numbers from live session data. It reads all of
// today's logs, so it runs off the UI loop, one at a time, on a copy.
func (m *Model) supplementToday() tea.Cmd {
	if m.supplementing || m.agg == nil || len(m.sessionList) == 0 ||
		m.agg.TodaySessions > 0 || m.agg.TodayMessages > 0 {
		return nil
	}
	m.supplementing = true
	agg := *m.agg // only the scalar Today fields are written
	sessionList := slices.Clone(m.sessionList)
	dataDir, todayTokens := config.ExpandPath(m.cfg.Providers.Claude.DataDir), m.todayTokens
	return func() tea.Msg {
		stats.SupplementToday(&agg, sessionList, dataDir, todayTokens)
		return todayMsg(agg)
	}
}

// claudeTodayTokens adapts claude.SumTodayTokens to the stats.TodayTokensFunc signature.
func (m *Model) claudeTodayTokens(dataDir string) stats.TodayTokens {
	ts := claude.SumTodayTokens(dataDir)
	return stats.TodayTokens{
		IOTokens:   ts.IOTokens,
		CacheRead:  ts.CacheRead,
		CacheWrite: ts.CacheWrite,
	}
}

