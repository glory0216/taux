package claude

import (
	"os"
	"sync"
	"time"

	"github.com/glory0216/taux/internal/turn"
)

// TurnSession is a live session together with what it is waiting for.
type TurnSession struct {
	State LiveState
	Item  turn.Item
}

// TurnReader classifies the live sessions. It rereads a log only when its
// size or modification time changed.
type TurnReader struct {
	dataDir string
	mu      sync.Mutex
	cache   map[string]cachedReport // session ID -> last report
}

type cachedReport struct {
	path     string
	size     int64
	modTime  time.Time
	report   string
	answered bool // the user typed something after the report
}

// NewTurnReader creates a reader for the Claude data directory.
func NewTurnReader(dataDir string) *TurnReader {
	return &TurnReader{dataDir: dataDir, cache: make(map[string]cachedReport)}
}

// Read returns every live session with its classification.
func (r *TurnReader) Read(labels turn.Labels, now time.Time) []TurnSession {
	r.mu.Lock()
	defer r.mu.Unlock()

	var result []TurnSession
	for _, state := range LoadLiveStates(LiveStateDir(r.dataDir)) {
		in := turn.Input{
			Status:     state.Status,
			WaitingFor: state.WaitingFor,
			StatusAt:   state.StatusUpdatedAt,
			Now:        now,
			Labels:     labels,
		}
		if state.Status != "busy" {
			in.Report, in.Answered = r.report(state.SessionID)
		}
		result = append(result, TurnSession{State: state, Item: turn.Classify(in)})
	}
	return result
}

func (r *TurnReader) report(sessionID string) (string, bool) {
	entry := r.cache[sessionID]
	if entry.path == "" {
		path, ok := SessionLogPath(r.dataDir, sessionID)
		if !ok {
			return "", false
		}
		entry.path = path
	}
	stat, err := os.Stat(entry.path)
	if err != nil {
		delete(r.cache, sessionID)
		return "", false
	}
	if stat.Size() != entry.size || !stat.ModTime().Equal(entry.modTime) {
		entry.size, entry.modTime = stat.Size(), stat.ModTime()
		entry.report, entry.answered = LastReport(entry.path)
		r.cache[sessionID] = entry
	}
	return entry.report, entry.answered
}
