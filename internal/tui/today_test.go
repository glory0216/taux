package tui

import (
	"testing"
	"time"

	"github.com/glory0216/taux/internal/model"
	"github.com/glory0216/taux/internal/stats"
)

func TestTodayStatsOffTheUILoop(t *testing.T) {
	m := testModel()
	calls := 0
	m.todayTokens = func(string) stats.TodayTokens {
		calls++
		return stats.TodayTokens{IOTokens: 7}
	}
	m.sessionList = []model.Session{{ID: "a", LastActive: time.Now(), MessageCount: 3}}
	agg := &model.AggregatedStats{}

	_, cmd := m.Update(statsMsg{agg: agg})
	if calls != 0 || cmd == nil {
		t.Fatalf("statsMsg: %d calls in Update", calls)
	}
	// One run at a time, also when the session list arrives meanwhile.
	if m.supplementToday() != nil {
		t.Error("second run started")
	}
	m.Update(sessionListMsg{sessionList: m.sessionList})
	if calls != 0 {
		t.Fatalf("sessionListMsg: %d calls in Update", calls)
	}

	msg := cmd()
	if agg.TodayTokens != 0 {
		t.Error("shared stats changed by the command")
	}
	m.Update(msg)
	if calls != 1 || agg.TodayTokens != 7 || agg.TodaySessions != 1 || agg.TodayMessages != 3 {
		t.Errorf("calls %d, agg %+v", calls, agg)
	}
}
