package sessionsearch

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

var (
	envContextRE      = regexp.MustCompile(`(?is)<environment_context>.*?</environment_context>`)
	agentsBlockRE     = regexp.MustCompile(`(?is)# AGENTS\.md instructions for [^\n]*\n.*?</INSTRUCTIONS>`)
	instructionTagsRE = regexp.MustCompile(`(?is)</?(?:INSTRUCTIONS|user_instructions|multi_agent_mode|skills_instructions)>`)
)

type rolloutParseState struct {
	currentTurnID string
	turnSeq       map[string]int
	localSeq      int
}

func parseRolloutFile(path string, offset int64, compressed bool, outline *Outline, state *rolloutParseState) (int64, error) {
	if outline == nil {
		return offset, errors.New("nil outline")
	}
	f, err := os.Open(path)
	if err != nil {
		return offset, err
	}
	defer f.Close()

	var reader io.Reader = f
	if compressed {
		zr, zerr := zstd.NewReader(f, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true))
		if zerr != nil {
			return offset, zerr
		}
		defer zr.Close()
		reader = zr
		offset = 0
	} else if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return offset, err
		}
	}

	if state == nil {
		state = &rolloutParseState{}
	}
	if state.turnSeq == nil {
		state.turnSeq = make(map[string]int)
	}
	br := bufio.NewReaderSize(reader, 64*1024)
	started := time.Now()
	lines := 0
	for {
		raw, readErr := br.ReadBytes('\n')
		if len(raw) == 0 && readErr != nil {
			break
		}
		complete := len(raw) > 0 && raw[len(raw)-1] == '\n'
		if complete {
			processRolloutLine(raw, state, outline)
			if !compressed {
				offset += int64(len(raw))
			}
		}
		lines++
		if readErr != nil {
			break
		}
		if !compressed && lines%128 == 0 && time.Since(started) >= workerSlice {
			break
		}
	}
	return offset, nil
}

func processRolloutLine(raw []byte, state *rolloutParseState, outline *Outline) {
	if state == nil || outline == nil {
		return
	}
	if !bytes.Contains(raw, []byte(`"response_item"`)) && !bytes.Contains(raw, []byte(`"turn_context"`)) {
		return
	}
	var env struct {
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return
	}
	switch env.Type {
	case "turn_context":
		var tc struct {
			TurnID string `json:"turn_id"`
		}
		if json.Unmarshal(env.Payload, &tc) == nil {
			state.currentTurnID = strings.TrimSpace(tc.TurnID)
			if state.currentTurnID != "" {
				state.turnSeq[state.currentTurnID] = 0
			}
		}
	case "response_item":
		var item struct {
			Type    string          `json:"type"`
			Role    string          `json:"role"`
			Phase   string          `json:"phase"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(env.Payload, &item) != nil || item.Type != "message" {
			return
		}
		text := rolloutMessageText(item.Content)
		if strings.TrimSpace(text) == "" {
			return
		}
		switch strings.ToLower(strings.TrimSpace(item.Role)) {
		case "user":
			cleaned := CleanUserPrompt(text)
			if cleaned == "" {
				return
			}
			turnID := state.currentTurnID
			if turnID == "" {
				state.localSeq++
				turnID = fmt.Sprintf("local-%d", state.localSeq)
				state.turnSeq[turnID] = 1
			} else {
				n := state.turnSeq[turnID]
				state.turnSeq[turnID] = n + 1
				if n > 0 {
					turnID = fmt.Sprintf("%s~%d", turnID, n+1)
				}
			}
			*outline = MergeTurn(*outline, BuildTurn(turnID, cleaned, ""))
		case "assistant":
			phase := strings.ToLower(strings.TrimSpace(item.Phase))
			if phase != "" && phase != "final_answer" {
				return
			}
			*outline = MergeReply(*outline, state.currentTurnID, text)
		}
	}
}

func rolloutMessageText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var b strings.Builder
		for _, part := range parts {
			if strings.TrimSpace(part.Text) == "" {
				continue
			}
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(part.Text)
		}
		return b.String()
	}
	return ""
}

// CleanUserPrompt removes Codex-injected context so an outline keeps the
// request the user actually typed.
func CleanUserPrompt(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	text = envContextRE.ReplaceAllString(text, " ")
	text = agentsBlockRE.ReplaceAllString(text, " ")
	text = instructionTagsRE.ReplaceAllString(text, " ")
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	lower := strings.ToLower(text)
	if strings.HasPrefix(lower, "# agents.md instructions for ") ||
		strings.HasPrefix(lower, "# global codex instructions") ||
		strings.HasPrefix(lower, "you are codex,") && len(text) > 1200 {
		return ""
	}
	cleaned := Normalize(text)
	if IsFiller(cleaned) {
		return ""
	}
	return cleaned
}
