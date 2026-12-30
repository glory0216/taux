package claude

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	reportRecord = `{"type":"assistant","message":{"id":"m2","stop_reason":"end_turn","content":[{"type":"text","text":"the report"}]}}`
	olderRecord  = `{"type":"assistant","message":{"id":"m1","stop_reason":"tool_use","content":[{"type":"text","text":"older"}]}}`
)

// writeLog writes a log with padding bytes of non-message records after the
// given records.
func writeLog(t *testing.T, padding int, recordList ...string) string {
	t.Helper()
	var b strings.Builder
	for _, record := range recordList {
		b.WriteString(record + "\n")
	}
	filler := fmt.Sprintf(`{"type":"attachment","data":%q}`, strings.Repeat("x", 1000)) + "\n"
	for n := 0; n < padding; n += len(filler) {
		b.WriteString(filler)
	}
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTailReads(t *testing.T) {
	for _, padding := range []int{5 << 10, 100 << 10, 600 << 10} {
		path := writeLog(t, padding, olderRecord, `{"type":"user","message":{}}`, reportRecord)
		if got := detectStateFromFile(path); got != StateWaitingInput {
			t.Errorf("padding %d: state = %q", padding, got)
		}
		if got := LastReport(path); got != "the report" {
			t.Errorf("padding %d: report = %q", padding, got)
		}
	}

	path := writeLog(t, 1100<<10, reportRecord)
	if got := detectStateFromFile(path); got != StateUnknown {
		t.Errorf("beyond 1MB: state = %q", got)
	}
	if got := LastReport(path); got != "" {
		t.Errorf("beyond 1MB: report = %q", got)
	}
}

func TestLastReportBlocks(t *testing.T) {
	path := writeLog(t, 0,
		olderRecord,
		`{"type":"assistant","message":{"id":"m2","content":[{"type":"text","text":"first"}]}}`,
		`{"type":"assistant","message":{"id":"m2","content":[{"type":"thinking","thinking":"hm"}]}}`,
		`{"type":"assistant","message":{"id":"m2","content":[{"type":"text","text":"second"}]}}`,
		`{"type":"assistant","message":{"id":"m3","content":[{"type":"tool_use","name":"Bash"}]}}`,
		`{"type":"assistant","isSidechain":true,"message":{"id":"m4","content":[{"type":"text","text":"side"}]}}`,
		`{"type":"assistant","message":{"id":"m5","model":"<synthetic>","content":[{"type":"text","text":"No response requested."}]}}`,
		`{"type":"assistant","message":{"id":"m6","content":[{"type":"text","te`,
	)
	if got := LastReport(path); got != "first\nsecond" {
		t.Errorf("report = %q", got)
	}
}

func TestStateOfPrefersLiveStatus(t *testing.T) {
	live := map[string]LiveState{"a": {Status: "busy"}, "b": {Status: "waiting"}, "c": {Status: "shell"}}
	dir := t.TempDir()
	for id, want := range map[string]SessionState{"a": StateWorking, "b": StateWaitingInput, "c": StateUnknown} {
		if got := StateOf(id, dir, live); got != want {
			t.Errorf("StateOf(%s) = %q, want %q", id, got, want)
		}
	}
}
