package claude

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/glory0216/taux/internal/model"
)

// SessionState describes what a session is currently doing.
type SessionState string

const (
	StateWorking      SessionState = "working"       // Agent is processing
	StateWaitingInput SessionState = "waiting_input"  // Waiting for user input
	StateUnknown      SessionState = "unknown"
)

// DetectSessionState reads the tail of a JSONL file to determine if the
// session is waiting for user input. This is fast (~5KB read from end).
func DetectSessionState(sessionID, dataDir string) SessionState {
	path, ok := SessionLogPath(dataDir, sessionID)
	if !ok {
		return StateUnknown
	}
	return detectStateFromFile(path)
}

// StateOf is DetectSessionState, except that the status a live process reports
// about itself wins over the guess from the log. Load live once per pass with
// LiveStatesByID.
func StateOf(sessionID, dataDir string, live map[string]LiveState) SessionState {
	switch live[sessionID].Status {
	case "busy":
		return StateWorking
	case "idle", "waiting":
		return StateWaitingInput
	}
	return DetectSessionState(sessionID, dataDir)
}

// LiveStatesByID indexes the live state files under dataDir by session ID.
func LiveStatesByID(dataDir string) map[string]LiveState {
	result := make(map[string]LiveState)
	for _, state := range LoadLiveStates(LiveStateDir(dataDir)) {
		result[state.SessionID] = state
	}
	return result
}

// SessionLogPath finds the JSONL log of a session.
func SessionLogPath(dataDir, sessionID string) (string, bool) {
	pattern := filepath.Join(dataDir, "projects", "*", sessionID+".jsonl")
	matchList, err := filepath.Glob(pattern)
	if err != nil || len(matchList) == 0 {
		return "", false
	}
	return matchList[0], true
}

// tailSizeList are the windows read from the end of a log, tried in order
// until the wanted record is inside. Logs grow to hundreds of megabytes, and
// many records that are not messages can follow the last report.
var tailSizeList = []int64{64 << 10, 256 << 10, 1 << 20}

// scanTail passes the complete lines of growing tails of the file to scan until
// scan returns true. whole tells scan that the lines start at the file start.
func scanTail(path string, scan func(lineList []string, whole bool) bool) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	stat, err := f.Stat()
	if err != nil {
		return
	}

	for _, size := range tailSizeList {
		// One byte more than the window, so that dropping the first (partial)
		// line keeps a line that starts exactly at the window start.
		offset := max(stat.Size()-size-1, 0)
		buf, err := io.ReadAll(io.NewSectionReader(f, offset, stat.Size()-offset))
		if err != nil {
			return
		}
		lineList := strings.Split(string(buf), "\n")
		if offset > 0 {
			lineList = lineList[1:]
		}
		if scan(lineList, offset == 0) || offset == 0 {
			return
		}
	}
}

// parseMessageLine decodes a main-thread record; ok is false for blank,
// half-written and sidechain lines.
func parseMessageLine(line string) (rec model.JSONLRecord, ok bool) {
	line = strings.TrimSpace(line)
	if line == "" || json.Unmarshal([]byte(line), &rec) != nil {
		return rec, false
	}
	return rec, !rec.IsSidechain
}

func detectStateFromFile(path string) SessionState {
	state := StateUnknown
	scanTail(path, func(lineList []string, _ bool) bool {
		for i := len(lineList) - 1; i >= 0; i-- {
			rec, ok := parseMessageLine(lineList[i])
			if !ok {
				continue
			}

			if rec.Type == "assistant" && len(rec.Message) > 0 {
				var am model.AssistantMessage
				if err := json.Unmarshal(rec.Message, &am); err != nil {
					return true
				}
				if am.StopReason != nil && *am.StopReason == "end_turn" {
					state = StateWaitingInput
				} else {
					state = StateWorking
				}
				return true
			}

			if rec.Type == "user" || rec.Type == "result" {
				state = StateWorking
				return true
			}
		}
		return false
	})
	return state
}

// LastReport returns the text blocks of the last assistant message that has
// text, or "" if there is none within the last megabyte. answered tells whether
// the user typed a message after it.
func LastReport(path string) (report string, answered bool) {
	scanTail(path, func(lineList []string, whole bool) bool {
		// One message is written as one record per content block, so keep
		// collecting while the records carry the same message ID.
		var textList []string
		var messageID string
		complete := whole
		answered = false
		for i := len(lineList) - 1; i >= 0; i-- {
			rec, ok := parseMessageLine(lineList[i])
			if !ok || (rec.Type != "assistant" && rec.Type != "user") {
				continue
			}
			var msg struct {
				ID string `json:"id"`
				model.AssistantMessage
			}
			isReportPart := rec.Type == "assistant" && json.Unmarshal(rec.Message, &msg) == nil &&
				msg.Model != "<synthetic>"
			if len(textList) > 0 && (!isReportPart || msg.ID == "" || msg.ID != messageID) {
				complete = true
				break
			}
			if !isReportPart {
				answered = answered || (len(textList) == 0 && rec.Type == "user" && userTyped(lineList[i]))
				continue
			}
			var blockList []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			}
			if json.Unmarshal(msg.Content, &blockList) != nil {
				continue
			}
			for j := len(blockList) - 1; j >= 0; j-- {
				if blockList[j].Type == "text" && strings.TrimSpace(blockList[j].Text) != "" {
					textList = append(textList, blockList[j].Text)
					messageID = msg.ID
				}
			}
		}
		slices.Reverse(textList)
		report = strings.Join(textList, "\n")
		return len(textList) > 0 && complete
	})
	return report, answered
}

// userTyped reports whether a user record is a message the user wrote, not a
// tool result, a slash command and its output, or an interruption notice.
func userTyped(line string) bool {
	var rec struct {
		IsMeta bool `json:"isMeta"`
		Origin *struct {
			Kind string `json:"kind"`
		} `json:"origin"`
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(line)), &rec) != nil || rec.IsMeta ||
		(rec.Origin != nil && rec.Origin.Kind != "" && rec.Origin.Kind != "human") {
		return false
	}

	var text string
	if json.Unmarshal(rec.Message.Content, &text) != nil {
		var blockList []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(rec.Message.Content, &blockList) != nil {
			return false
		}
		for _, block := range blockList {
			if block.Type == "text" {
				text += block.Text
			}
		}
	}
	text = strings.TrimSpace(text)
	return text != "" && !strings.HasPrefix(text, "<") && !strings.HasPrefix(text, "[Request interrupted")
}
