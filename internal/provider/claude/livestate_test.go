package claude

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func writeState(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadLiveStates(t *testing.T) {
	dir := t.TempDir()
	alive, other := os.Getpid(), os.Getppid()
	const dead = 2147483000

	// Same session twice: the file with a tmux location wins over a newer one.
	writeState(t, dir, "a.json", fmt.Sprintf(`{"pid":%d,"sessionId":"dup","status":"idle","tmux":"work:@17.%%29","statusUpdatedAt":1000}`, alive))
	writeState(t, dir, "b.json", fmt.Sprintf(`{"pid":%d,"sessionId":"dup","status":"busy","statusUpdatedAt":9000}`, other))
	writeState(t, dir, "c.json", fmt.Sprintf(`{"pid":%d,"sessionId":"gone","status":"idle"}`, dead))
	writeState(t, dir, "d.json", fmt.Sprintf(`{"pid":%d,"sessionId":"bare"}`, alive))
	writeState(t, dir, "e.json", fmt.Sprintf(`{"pid":%d,"sessionId":"badpane","tmux":"work:@1.%%2;kill-server"}`, alive))
	writeState(t, dir, "f.json", `{not json`)
	writeState(t, dir, "g.json", `{"status":"idle"}`)
	writeState(t, dir, "h.json", fmt.Sprintf(`{"pid":%d,"sessionId":"../x"}`, alive))
	writeState(t, dir, "i.key", `secret`)

	got := LoadLiveStates(dir)
	if len(got) != 3 || got[0].SessionID != "badpane" || got[1].SessionID != "bare" || got[2].SessionID != "dup" {
		t.Fatalf("states = %+v", got)
	}
	if got[0].PaneID != "" || got[0].WindowID != "" || got[0].TmuxSession != "" {
		t.Errorf("bad pane id accepted: %+v", got[0])
	}
	if got[1].Status != "" || !got[1].StatusUpdatedAt.IsZero() {
		t.Errorf("missing fields = %+v", got[1])
	}
	d := got[2]
	if d.PID != alive || d.TmuxSession != "work" || d.WindowID != "@17" || d.PaneID != "%29" || d.StatusUpdatedAt.UnixMilli() != 1000 {
		t.Errorf("dup = %+v", d)
	}
}

func TestPreferStateNewest(t *testing.T) {
	dir := t.TempDir()
	writeState(t, dir, "a.json", fmt.Sprintf(`{"pid":%d,"sessionId":"s","status":"idle","statusUpdatedAt":1000}`, os.Getpid()))
	writeState(t, dir, "b.json", fmt.Sprintf(`{"pid":%d,"sessionId":"s","status":"busy","statusUpdatedAt":2000}`, os.Getppid()))
	got := LoadLiveStates(dir)
	if len(got) != 1 || got[0].Status != "busy" {
		t.Fatalf("states = %+v", got)
	}
}
