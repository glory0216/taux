package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/glory0216/taux/internal/config"
	"github.com/glory0216/taux/internal/provider/claude"
	"github.com/glory0216/taux/internal/turn"
)

func turnSession(id, status string, class turn.Class, at int64) claude.TurnSession {
	return claude.TurnSession{
		State: claude.LiveState{
			PID: 1, SessionID: id, Name: "작업 " + id, Status: status, PaneID: "%1",
			StatusUpdatedAt: time.UnixMilli(at),
		},
		Item: turn.Item{
			Class: class, Kind: "결정", Guessed: id == "b",
			Question: strings.Repeat("어느 쪽으로 진행할까요 ", 10),
			Answer:   "go with " + id,
			Card:     "---\n### 카드 " + id + "\n\n" + strings.Repeat("긴 줄입니다 ", 30) + "\n\n" + strings.Repeat("more\n", 40),
		},
	}
}

func testModel() *Model {
	cfg := config.DefaultConfig()
	cfg.Providers.Claude.DataDir = "/nonexistent"
	m := &Model{cfg: cfg, keys: defaultKeyMap, turns: newMyTurnState("/nonexistent")}
	m.width, m.height = 80, 24
	return m
}

func press(m *Model, keys string) tea.Cmd {
	msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(keys)}
	switch keys {
	case "enter":
		msg = tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		msg = tea.KeyMsg{Type: tea.KeyEsc}
	case "down":
		msg = tea.KeyMsg{Type: tea.KeyDown}
	}
	_, cmd := m.handleKey(msg)
	return cmd
}

func TestMyTurnOrderAndSelection(t *testing.T) {
	m := testModel()
	dialog := turnSession("d", "waiting", turn.Mine, 900)
	dialog.Item.Kind = turn.KindDialog
	m.setTurns([]claude.TurnSession{
		turnSession("b", "idle", turn.Mine, 500),
		turnSession("a", "idle", turn.Mine, 100),
		dialog,
		turnSession("w", "busy", turn.Working, 1),
		turnSession("n", "idle", turn.NoCard, 1),
		turnSession("h", "idle", turn.Hidden, 1),
		turnSession("s", "idle", turn.Stale, 1),
	})
	order := func() string {
		var ids string
		for _, s := range m.turns.rows() {
			ids += s.State.SessionID
		}
		return ids
	}
	if order() != "dab" || m.turns.selected != "d" || m.turns.working != 1 {
		t.Fatalf("order %s, selected %s", order(), m.turns.selected)
	}

	press(m, "down")
	m.setTurns([]claude.TurnSession{turnSession("a", "idle", turn.Mine, 100), turnSession("c", "idle", turn.Mine, 50)})
	if m.turns.selected != "a" {
		t.Errorf("selection moved to %s after reorder", m.turns.selected)
	}
	m.setTurns([]claude.TurnSession{turnSession("c", "idle", turn.Mine, 50), turnSession("n", "idle", turn.NoCard, 1)})
	if m.turns.selected != "c" {
		t.Errorf("selected %q after the session left", m.turns.selected)
	}
	press(m, "o")
	if order() != "cn" {
		t.Errorf("expanded order %s", order())
	}
}

func TestMyTurnSendInput(t *testing.T) {
	m := testModel()
	m.setTurns([]claude.TurnSession{turnSession("a", "idle", turn.Mine, 100)})
	var sent string
	f := newFakePane()
	f.state.SessionID, f.state.PID, f.state.PaneID = "a", 100, "%3"
	f.state.StatusUpdatedAt = time.UnixMilli(100)
	m.turns.deps = f.deps
	m.turns.mine[0].State = f.state

	press(m, "s")
	if string(m.turns.input) != "go with a" {
		t.Fatalf("input = %q", string(m.turns.input))
	}
	press(m, "q") // typed, not quit
	press(m, "esc")
	if m.turns.input != nil || f.calls != nil {
		t.Fatalf("esc: input %q, calls %q", string(m.turns.input), f.calls)
	}

	press(m, "s")
	press(m, "!")
	cmd := press(m, "enter")
	msg, ok := cmd().(sendResultMsg)
	if !ok || msg.err != nil {
		t.Fatalf("result = %+v", msg)
	}
	sent = f.sent()[0][5]
	if sent != "go with a!" {
		t.Errorf("sent %q", sent)
	}

	// An emptied input is never sent.
	f.calls = nil
	press(m, "s")
	m.turns.input, m.turns.cursor = []rune{}, 0
	if cmd := press(m, "enter"); cmd != nil || f.calls != nil {
		t.Errorf("empty input sent: %q", f.calls)
	}

	m.turns.input = nil
	m.turns.mine[0].State.Status = "waiting"
	press(m, "s")
	if m.turns.input != nil || !strings.Contains(m.statusText, "not idle") {
		t.Errorf("status %q", m.statusText)
	}
}

func TestMyTurnCopy(t *testing.T) {
	m := testModel()
	m.setTurns([]claude.TurnSession{turnSession("a", "idle", turn.Mine, 100)})
	f := newFakePane()
	m.turns.deps = f.deps
	var copied string
	m.turns.copy = func(s string) error { copied = s; return nil }

	if msg := press(m, "y")().(jumpResultMsg); msg.err != nil || copied != "go with a" || len(f.calls) != 3 {
		t.Fatalf("err %v, copied %q, calls %q", msg.err, copied, f.calls)
	}

	m.turns.mine[0].Item.Answer = ""
	f.calls, copied = nil, ""
	if cmd := press(m, "y"); cmd != nil || copied != "" || m.statusText != "No answer text in this card" {
		t.Errorf("cmd %v, status %q", cmd != nil, m.statusText)
	}

	// enter never asks for a resume of the session.
	press(m, "enter")
	if m.attachRequest != nil {
		t.Error("attach requested")
	}
}

func TestMyTurnRender(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {40, 12}, {20, 5}, {10, 2}} {
		m := testModel()
		m.width, m.height = size[0], size[1]
		var list []claude.TurnSession
		for i, id := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"} {
			list = append(list, turnSession(id, "idle", turn.Mine, int64(i)))
		}
		m.setTurns(list)
		for range 9 {
			press(m, "down")
		}

		check := func(label string, want ...string) {
			t.Helper()
			// Two lines are the tab bar and the separator.
			body := m.renderMyTurn(m.statusText, max(m.height-2, 1))
			lineList := strings.Split(body, "\n")
			if len(lineList) > max(m.height-2, 1) {
				t.Errorf("%v %s: %d lines", size, label, len(lineList))
			}
			for _, line := range lineList {
				if ansi.StringWidth(line) > m.width {
					t.Errorf("%v %s: line too wide: %q", size, label, ansi.Strip(line))
				}
			}
			if m.width < 40 {
				return
			}
			for _, w := range want {
				if !strings.Contains(ansi.Strip(body), w) {
					t.Errorf("%v %s: missing %q in\n%s", size, label, w, ansi.Strip(body))
				}
			}
		}
		check("list", ">", "작업 j", "working 0")
		press(m, "s")
		check("send", "Send to 작업 j", "go with j", "esc cancel")
		m.turns.input, m.turns.cursor = []rune(strings.Repeat("가나다", 60)), 90
		check("long input", "가나다")
	}

	m := testModel()
	m.setTurns([]claude.TurnSession{turnSession("a", "idle", turn.Mine, 1)})
	body := ansi.Strip(m.renderMyTurn("", 22))
	if !strings.Contains(body, "### 카드 a") || !strings.Contains(body, "\n \n") {
		t.Errorf("preview lost its blank line:\n%s", body)
	}
}
