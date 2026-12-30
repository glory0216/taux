package tui

import (
	"cmp"
	"fmt"
	"slices"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/glory0216/taux/internal/config"
	"github.com/glory0216/taux/internal/provider/claude"
	"github.com/glory0216/taux/internal/tui/view"
	"github.com/glory0216/taux/internal/turn"
)

// myTurnState is the state of the "My turn" tab.
type myTurnState struct {
	reader  *claude.TurnReader
	deps    paneDeps
	copy    func(string) error
	loading bool

	mine, noCard, stale []claude.TurnSession
	working             int

	selected string // session ID
	expanded bool
	scroll   int // preview scroll

	// Send input; open when input != nil.
	input  []rune
	cursor int
	target claude.TurnSession
}

type turnListMsg []claude.TurnSession

type sendResultMsg struct {
	name string
	err  error
}

type jumpResultMsg struct{ err error }

func newMyTurnState(claudeDataDir string) myTurnState {
	return myTurnState{
		reader: claude.NewTurnReader(claudeDataDir),
		deps:   newPaneDeps(claudeDataDir),
		copy:   copyToClipboard,
	}
}

// loadTurns reads the live sessions off the UI loop, one read at a time.
func (m *Model) loadTurns() tea.Cmd {
	if m.turns.loading {
		return nil
	}
	m.turns.loading = true
	reader, labels := m.turns.reader, m.cfg.Turn.Labels()
	return func() tea.Msg {
		return turnListMsg(reader.Read(labels, time.Now()))
	}
}

// setTurns groups and orders the sessions, keeping the selection on the same
// session.
func (m *Model) setTurns(sessionList []claude.TurnSession) {
	t := &m.turns
	index := max(slices.IndexFunc(t.rows(), t.isSelected), 0)

	t.loading = false
	t.mine, t.noCard, t.stale, t.working = nil, nil, nil, 0
	for _, s := range sessionList {
		switch s.Item.Class {
		case turn.Working:
			t.working++
		case turn.Mine:
			t.mine = append(t.mine, s)
		case turn.NoCard:
			t.noCard = append(t.noCard, s)
		case turn.Stale:
			t.stale = append(t.stale, s)
		}
	}
	for _, group := range [][]claude.TurnSession{t.mine, t.noCard, t.stale} {
		// Dialogs first, then the longest waiting.
		slices.SortStableFunc(group, func(a, b claude.TurnSession) int {
			if ad, bd := a.Item.Kind == turn.KindDialog, b.Item.Kind == turn.KindDialog; ad != bd {
				if ad {
					return -1
				}
				return 1
			}
			return cmp.Compare(a.State.StatusUpdatedAt.UnixMilli(), b.State.StatusUpdatedAt.UnixMilli())
		})
	}

	rows := t.rows()
	if len(rows) == 0 {
		t.selected, t.scroll = "", 0
	} else if !slices.ContainsFunc(rows, t.isSelected) {
		t.selected, t.scroll = rows[min(index, len(rows)-1)].State.SessionID, 0
	}
}

// rows are the selectable sessions in display order.
func (t *myTurnState) rows() []claude.TurnSession {
	if !t.expanded {
		return t.mine
	}
	return slices.Concat(t.mine, t.noCard, t.stale)
}

func (t *myTurnState) isSelected(s claude.TurnSession) bool {
	return s.State.SessionID == t.selected
}

func (t *myTurnState) current() (claude.TurnSession, bool) {
	rows := t.rows()
	i := slices.IndexFunc(rows, t.isSelected)
	if i < 0 {
		return claude.TurnSession{}, false
	}
	return rows[i], true
}

func (t *myTurnState) move(delta int) {
	rows := t.rows()
	if len(rows) == 0 {
		return
	}
	i := slices.IndexFunc(rows, t.isSelected)
	i = min(max(i+delta, 0), len(rows)-1)
	t.selected, t.scroll = rows[i].State.SessionID, 0
}

// turnName is what the user knows the session by.
func (m *Model) turnName(s claude.TurnSession) string {
	name := config.GetAlias(m.aliasMap, s.State.SessionID)
	if name == "" {
		name = s.State.Name
	}
	if name = turn.OneLine(name); name != "" {
		return name
	}
	return s.State.SessionID[:min(6, len(s.State.SessionID))]
}

// handleMyTurnKey handles the keys that act on the "My turn" tab. handled is
// false for keys that keep their global meaning.
func (m *Model) handleMyTurnKey(msg tea.KeyMsg) (cmd tea.Cmd, handled bool) {
	t := &m.turns
	switch {
	case matchKey(msg, m.keys.Up):
		t.move(-1)
	case matchKey(msg, m.keys.Down):
		t.move(1)
	case matchKey(msg, m.keys.PageUp):
		t.scroll = max(t.scroll-5, 0)
	case matchKey(msg, m.keys.PageDown):
		t.scroll += 5
	case matchKey(msg, m.keys.Search):
		return nil, true // nothing to filter here
	case msg.String() == "o":
		t.expanded = !t.expanded
		if rows := t.rows(); len(rows) > 0 && !slices.ContainsFunc(rows, t.isSelected) {
			t.selected, t.scroll = rows[0].State.SessionID, 0
		}
	case matchKey(msg, m.keys.Enter), msg.String() == "y", msg.String() == "s":
		s, ok := t.current()
		if !ok {
			return nil, true
		}
		switch msg.String() {
		case "enter":
			return m.jumpTo(s.State), true
		case "y":
			if s.Item.Answer == "" {
				m.statusText = "No answer text in this card"
				return nil, true
			}
			copyText, deps, answer := t.copy, t.deps, s.Item.Answer
			state := s.State
			return func() tea.Msg {
				if err := copyText(answer); err != nil {
					return jumpResultMsg{fmt.Errorf("copy failed: %w", err)}
				}
				if err := deps.jump(state); err != nil {
					return jumpResultMsg{fmt.Errorf("copied, but %w", err)}
				}
				return jumpResultMsg{}
			}, true
		default:
			switch {
			case s.State.Status != "idle":
				m.statusText = fmt.Sprintf("Cannot send: the session is %q, not idle", s.State.Status)
			case s.State.PaneID == "":
				m.statusText = "Cannot send: no tmux location for this session"
			default:
				t.target = s
				t.input = append(make([]rune, 0, len(s.Item.Answer)), []rune(s.Item.Answer)...)
				t.cursor = len(t.input)
				m.statusText = ""
			}
		}
	default:
		return nil, false
	}
	return nil, true
}

func (m *Model) jumpTo(state claude.LiveState) tea.Cmd {
	deps := m.turns.deps
	return func() tea.Msg { return jumpResultMsg{deps.jump(state)} }
}

// handleSendKey edits the send input.
func (m *Model) handleSendKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	t := &m.turns
	switch msg.Type {
	case tea.KeyCtrlC:
		return m, tea.Quit
	case tea.KeyEsc:
		t.input = nil
		m.statusText = "Send cancelled"
	case tea.KeyEnter:
		text := turn.OneLine(string(t.input))
		if text == "" {
			m.statusText = "Nothing to send"
			return m, nil
		}
		t.input = nil
		m.statusText = "Sending..."
		deps, state, name := t.deps, t.target.State, m.turnName(t.target)
		return m, func() tea.Msg { return sendResultMsg{name, deps.sendText(state, text)} }
	case tea.KeyLeft:
		t.cursor = max(t.cursor-1, 0)
	case tea.KeyRight:
		t.cursor = min(t.cursor+1, len(t.input))
	case tea.KeyHome, tea.KeyCtrlA:
		t.cursor = 0
	case tea.KeyEnd, tea.KeyCtrlE:
		t.cursor = len(t.input)
	case tea.KeyBackspace:
		if t.cursor > 0 {
			t.input = slices.Delete(t.input, t.cursor-1, t.cursor)
			t.cursor--
		}
	case tea.KeyDelete:
		if t.cursor < len(t.input) {
			t.input = slices.Delete(t.input, t.cursor, t.cursor+1)
		}
	case tea.KeyCtrlU:
		t.input = slices.Delete(t.input, 0, t.cursor)
		t.cursor = 0
	case tea.KeyRunes, tea.KeySpace:
		// A paste may carry line breaks and control characters.
		var typed []rune
		for _, r := range msg.Runes {
			if r == '\n' || r == '\r' || r == '\t' {
				r = ' '
			}
			if !unicode.IsControl(r) {
				typed = append(typed, r)
			}
		}
		t.input = slices.Insert(t.input, t.cursor, typed...)
		t.cursor += len(typed)
	}
	return m, nil
}

// renderMyTurn draws the tab body; message replaces the key hints when set.
func (m *Model) renderMyTurn(message string, height int) string {
	t := &m.turns
	row := func(s claude.TurnSession) view.MyTurnRow {
		kind := turn.OneLine(s.Item.Kind)
		if s.Item.Guessed {
			kind += " ?"
		}
		return view.MyTurnRow{
			Since:    s.State.StatusUpdatedAt,
			Name:     m.turnName(s),
			Kind:     kind,
			Question: turn.OneLine(s.Item.Question),
			Selected: t.isSelected(s),
		}
	}
	data := view.MyTurn{
		Working: t.working,
		NoCard:  len(t.noCard),
		Stale:   len(t.stale),
		Message: message,
		Now:     time.Now(),
		Scroll:  t.scroll,
	}
	for _, s := range t.mine {
		data.Rows = append(data.Rows, row(s))
	}
	if t.expanded {
		for _, group := range []struct {
			title string
			list  []claude.TurnSession
		}{{"No card", t.noCard}, {"Stale", t.stale}} {
			if len(group.list) == 0 {
				continue
			}
			data.Rows = append(data.Rows, view.MyTurnRow{Group: group.title})
			for _, s := range group.list {
				data.Rows = append(data.Rows, row(s))
			}
		}
	}
	if s, ok := t.current(); ok {
		data.Preview = s.Item.Card
	}
	if t.input != nil {
		data.Send = &view.SendInput{
			Name:     m.turnName(t.target),
			Question: turn.OneLine(t.target.Item.Question),
			Text:     t.input,
			Cursor:   t.cursor,
		}
	}
	return view.RenderMyTurn(data, m.width, height)
}
