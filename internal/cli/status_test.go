package cli

import (
	"context"
	"testing"

	"github.com/glory0216/taux/internal/model"
	"github.com/glory0216/taux/internal/provider"
	"github.com/glory0216/taux/internal/provider/claude"
	"github.com/glory0216/taux/internal/turn"
)

// --- buildProviderSnapshot ---

func TestBuildProviderSnapshot_usesPIDAndShortID(t *testing.T) {
	s := model.Session{ID: "abcdef123456", ShortID: "abcdef", Project: "myapp", PID: 42}

	snap := buildProviderSnapshot(s)

	if snap.PID != 42 || snap.ShortID != "abcdef" || snap.Project != "myapp" {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
}

func TestBuildProviderSnapshot_fallsBackToIDPrefix(t *testing.T) {
	// ShortID empty — should truncate ID to 6 chars
	s := model.Session{ID: "abcdef123456", ShortID: "", Project: "proj", PID: 7}

	snap := buildProviderSnapshot(s)

	if snap.ShortID != "abcdef" {
		t.Fatalf("expected ShortID 'abcdef', got %q", snap.ShortID)
	}
}

func TestBuildProviderSnapshot_shortIDShorterThanSix(t *testing.T) {
	// ID shorter than 6 chars — should use full ID, not empty string
	s := model.Session{ID: "abc", ShortID: "", Project: "proj", PID: 7}

	snap := buildProviderSnapshot(s)

	if snap.ShortID != "abc" {
		t.Fatalf("expected ShortID 'abc', got %q", snap.ShortID)
	}
}

// --- currentPIDSet ---

func TestCurrentPIDSet_excludesZeroPID(t *testing.T) {
	sessions := []model.Session{
		{PID: 0, ID: "aaa"},
		{PID: 5, ID: "bbb"},
	}

	set := currentPIDSet(sessions)

	if set[0] {
		t.Fatal("PID 0 should not be in set")
	}
	if !set[5] {
		t.Fatal("PID 5 should be in set")
	}
}

// --- detectGoneSnapshots ---

func TestDetectGoneSnapshots_reportsGonePID(t *testing.T) {
	prev := []providerSessionSnapshot{{PID: 100, ShortID: "abc123", Project: "myapp"}}
	current := map[int]bool{200: true}

	gone := detectGoneSnapshots(prev, current)

	if len(gone) != 1 || gone[0].PID != 100 {
		t.Fatalf("expected 1 gone snapshot with PID 100, got %v", gone)
	}
}

func TestDetectGoneSnapshots_ignoresActivePID(t *testing.T) {
	prev := []providerSessionSnapshot{{PID: 100, ShortID: "abc123", Project: "myapp"}}
	current := map[int]bool{100: true}

	gone := detectGoneSnapshots(prev, current)

	if len(gone) != 0 {
		t.Fatalf("expected no gone snapshots, got %v", gone)
	}
}

func TestDetectGoneSnapshots_emptyPrev(t *testing.T) {
	gone := detectGoneSnapshots(nil, map[int]bool{100: true})

	if len(gone) != 0 {
		t.Fatalf("expected no gone snapshots, got %v", gone)
	}
}

func TestDetectGoneSnapshots_allGone(t *testing.T) {
	prev := []providerSessionSnapshot{
		{PID: 1, ShortID: "aaa", Project: "p1"},
		{PID: 2, ShortID: "bbb", Project: "p2"},
	}

	gone := detectGoneSnapshots(prev, map[int]bool{})

	if len(gone) != 2 {
		t.Fatalf("expected 2 gone snapshots, got %v", gone)
	}
}

func TestDetectGoneSnapshots_partiallyGone(t *testing.T) {
	prev := []providerSessionSnapshot{
		{PID: 1, ShortID: "aaa", Project: "p1"},
		{PID: 2, ShortID: "bbb", Project: "p2"},
		{PID: 3, ShortID: "ccc", Project: "p3"},
	}

	gone := detectGoneSnapshots(prev, map[int]bool{2: true})

	if len(gone) != 2 {
		t.Fatalf("expected 2 gone snapshots, got %v", gone)
	}
	for _, g := range gone {
		if g.PID == 2 {
			t.Fatalf("PID 2 should not be in gone list")
		}
	}
}

// --- myTurnSegment ---

func TestMyTurnSegment(t *testing.T) {
	other := claude.TurnSession{Item: turn.Item{Class: turn.NoCard}}
	mine := claude.TurnSession{Item: turn.Item{Class: turn.Mine}}

	if got := myTurnSegment([]claude.TurnSession{other}); got != "" {
		t.Errorf("no waiting session: %q", got)
	}
	if got := myTurnSegment([]claude.TurnSession{mine, other, mine}); got != "  #[fg=yellow]\u270b 2#[fg=default]" {
		t.Errorf("segment = %q", got)
	}
}

// --- goneProjectMap ---

func TestGoneProjectMap(t *testing.T) {
	scans := 0
	scan := func() ([]model.Session, error) {
		scans++
		return []model.Session{{ID: "b", Project: "proj"}}, nil
	}
	current := map[string]bool{"a": true}

	goneProjectMap(nil, current, scan)
	goneProjectMap([]string{"a"}, current, scan)
	if scans != 0 {
		t.Fatalf("scanned %d times with nothing gone", scans)
	}
	if got := goneProjectMap([]string{"a", "b"}, current, scan); scans != 1 || got["b"] != "proj" {
		t.Errorf("scans %d, map %v", scans, got)
	}
}

// --- countAllActiveProcesses ---

type statusProvider struct {
	provider.Provider
	name   string
	active int
	calls  *int
}

func (p statusProvider) Name() string    { return p.name }
func (p statusProvider) Available() bool { return true }
func (p statusProvider) GetStatus(context.Context) (*provider.ProviderStatus, error) {
	*p.calls++
	return &provider.ProviderStatus{ActiveCount: p.active}, nil
}

func TestCountAllActiveProcesses_reusesClaudeList(t *testing.T) {
	var claudeCalls, otherCalls int
	app := &App{Registry: provider.NewRegistry(
		statusProvider{name: "claude", active: 99, calls: &claudeCalls},
		statusProvider{name: "codex", active: 2, calls: &otherCalls},
	)}

	if got := countAllActiveProcesses(app, 3); got != 5 || claudeCalls != 0 || otherCalls != 1 {
		t.Errorf("count %d, claude calls %d, other calls %d", got, claudeCalls, otherCalls)
	}
}
