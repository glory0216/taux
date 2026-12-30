package tui

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/glory0216/taux/internal/provider/claude"
)

type fakePane struct {
	deps    paneDeps
	state   claude.LiveState
	found   bool
	alive   bool
	display string
	parents map[int]int
	fail    string // tmux subcommand that fails
	calls   [][]string

	// Screens before typing, after typing and after Enter. An empty typed
	// screen shows the sent text in the box.
	before, typed, after string
}

func newFakePane() *fakePane {
	f := &fakePane{
		state: claude.LiveState{
			PID: 200, SessionID: "s1", Status: "idle", PaneID: "%3",
			StatusUpdatedAt: time.UnixMilli(1000),
		},
		found: true, alive: true,
		display: "%3 100 0",
		parents: map[int]int{200: 150, 150: 100},
		before:  screenWith(""),
		after:   screenWith(""),
	}
	f.deps = paneDeps{
		tmux: func(args ...string) (string, error) {
			f.calls = append(f.calls, args)
			if args[0] == f.fail {
				return "", errors.New("tmux failed")
			}
			if args[0] != "capture-pane" {
				return f.display, nil
			}
			switch sent := f.sent(); {
			case len(sent) == 0:
				return f.before, nil
			case len(sent) == 1 && f.typed != "":
				return f.typed, nil
			case len(sent) == 1:
				return screenWith(strings.ReplaceAll(sent[0][5], `\;`, ";")), nil
			}
			return f.after, nil
		},
		readState: func(int) (claude.LiveState, bool) { return f.state, f.found },
		alive:     func(int) bool { return f.alive },
		parentMap: func() map[int]int { return f.parents },
		sleep:     func(time.Duration) {},
	}
	return f
}

func (f *fakePane) sent() [][]string {
	var sent [][]string
	for _, call := range f.calls {
		if call[0] == "send-keys" {
			sent = append(sent, call)
		}
	}
	return sent
}

func TestSendTextRefusals(t *testing.T) {
	tests := []struct {
		name   string
		change func(f *fakePane)
		text   string
		want   string
	}{
		{"empty", func(*fakePane) {}, " \x1b[31m\n", "empty text"},
		{"no state file", func(f *fakePane) { f.found = false }, "ok", "state file is gone"},
		{"other session", func(f *fakePane) { f.state.SessionID = "s2" }, "ok", "another session"},
		{"dead", func(f *fakePane) { f.alive = false }, "ok", "exited"},
		{"dialog", func(f *fakePane) { f.state.Status = "waiting" }, "ok", "not idle"},
		{"busy", func(f *fakePane) { f.state.Status = "busy" }, "ok", "not idle"},
		{"unknown status", func(f *fakePane) { f.state.Status = "" }, "ok", "not idle"},
		{"status changed", func(f *fakePane) { f.state.StatusUpdatedAt = time.UnixMilli(2000) }, "ok", "changed since"},
		{"no status time", func(f *fakePane) { f.state.StatusUpdatedAt = time.Time{} }, "ok", "changed since"},
		{"no pane", func(f *fakePane) { f.state.PaneID = "" }, "ok", "no tmux pane"},
		{"moved pane", func(f *fakePane) { f.state.PaneID = "%9" }, "ok", "it moved"},
		{"pane lookup fails", func(f *fakePane) { f.fail = "display-message" }, "ok", "tmux failed"},
		{"pane gone", func(f *fakePane) { f.display = "  " }, "ok", "no longer exists"},
		{"another pane answered", func(f *fakePane) { f.display = "%4 100 0" }, "ok", "no longer exists"},
		{"copy mode", func(f *fakePane) { f.display = "%3 100 1" }, "ok", "copy mode"},
		{"dialog on an idle session", func(f *fakePane) { f.before = suggestionDialog }, "ok", "no input box"},
		{"draft", func(f *fakePane) { f.before = screenWith("half a sentence") }, "ok", "already has text"},
		{"capture fails", func(f *fakePane) { f.fail = "capture-pane" }, "ok", "tmux failed"},
		{"pane runs something else", func(f *fakePane) { f.parents = map[int]int{200: 1} }, "ok", "does not run"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakePane()
			opened := f.state
			tt.change(f)
			err := f.deps.sendText(opened, tt.text)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if sent := f.sent(); sent != nil {
				t.Errorf("sent keys: %v", sent)
			}
		})
	}
}

func TestSendTextArguments(t *testing.T) {
	for text, want := range map[string]string{
		"go with A":              "go with A",
		"-rf --help":             "-rf --help",
		`a; kill-server $(x) "'`: `a; kill-server $(x) "'`,
		"run it;":                `run it\;`,
		";":                      `\;`,
		"two\nlines":             "two lines",
		"답 A 로":                  "답 A 로",
	} {
		f := newFakePane()
		f.state.PID = 100 // the pane process itself
		if err := f.deps.sendText(f.state, text); err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		wantSent := [][]string{
			{"send-keys", "-t", "%3", "-l", "--", want},
			{"send-keys", "-t", "%3", "Enter"},
		}
		if got := f.sent(); !reflect.DeepEqual(got, wantSent) {
			t.Errorf("%q: calls = %q", text, got)
		}
	}
}

func TestSendTextNoEnterAfterFailure(t *testing.T) {
	f := newFakePane()
	f.fail = "send-keys"
	if err := f.deps.sendText(f.state, "ok"); err == nil {
		t.Fatal("no error")
	}
	if got := f.sent(); len(got) != 1 {
		t.Errorf("calls = %q", got)
	}
}

func TestSendTextVerifiesTheScreen(t *testing.T) {
	long := strings.Repeat("a long answer ", 20)
	tests := []struct {
		name         string
		typed, after string
		text         string
		want         string
		keys         int // send-keys calls
	}{
		{"normal", "", screenWith(""), "ok", "", 2},
		{"dialog opened while typing", suggestionDialog, "", "ok", "not submitted", 1},
		{"text never shows", screenWith(""), "", "ok", "not submitted", 1},
		{"other text shows", screenWith("okay"), "", "ok", "not submitted", 1},
		{"pasted placeholder", screenWith("[Pasted text #1 +3 lines]"), "", long, "not submitted", 1},
		{"long text scrolled in the box", screenWith(long[:100] + long[200:]), screenWith(""), long, "", 2},
		{"still in the box after Enter", "", screenWith("ok"), "ok", "may not have been submitted", 2},
		{"a dialog after Enter", "", suggestionDialog, "ok", "", 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakePane()
			f.typed, f.after = tt.typed, tt.after
			err := f.deps.sendText(f.state, tt.text)
			if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
			if got := f.sent(); len(got) != tt.keys {
				t.Errorf("send-keys calls = %q", got)
			}
		})
	}
}

func TestJump(t *testing.T) {
	f := newFakePane()
	if err := f.deps.jump(f.state); err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"switch-client", "-t", "%3"}, {"select-window", "-t", "%3"}, {"select-pane", "-t", "%3"}}
	if !reflect.DeepEqual(f.calls, want) {
		t.Errorf("calls = %q", f.calls)
	}
	f.calls = nil
	if err := f.deps.jump(claude.LiveState{}); err == nil || f.calls != nil {
		t.Errorf("err = %v, calls = %q", err, f.calls)
	}
}
