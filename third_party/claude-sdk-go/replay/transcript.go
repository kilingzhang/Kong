package replay

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// Entry represents a single line inside a recorded `claude_transcript.ndjson` fixture.
type Entry struct {
	Type     string          `json:"type"`
	Provider string          `json:"provider,omitempty"`
	Protocol string          `json:"protocol,omitempty"`
	Version  string          `json:"version,omitempty"`
	Scenario string          `json:"scenario,omitempty"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
	Label    string          `json:"label,omitempty"`
	Frame    json.RawMessage `json:"frame,omitempty"`
	Status   string          `json:"status,omitempty"`
}

// Metadata describes top-level scenario configuration recorded in `transcript_start`.
type Metadata struct {
	Prompts                  []string `json:"prompts"`
	Model                    string   `json:"model"`
	NativeSessionID          string   `json:"nativeSessionId"`
	QueryMode                string   `json:"queryMode"`
	PermissionMode           string   `json:"permissionMode"`
	EnablePermissionCallback bool     `json:"enablePermissionCallback"`
}

// Transcript holds a parsed `claude_transcript.ndjson` fixture.
type Transcript struct {
	Scenario string
	Version  string
	Metadata Metadata
	Entries  []Entry
}

// Segment groups one process lifetime between `query.open` and `runtime_exit`.
type Segment struct {
	OpenOptions json.RawMessage
	Entries     []Entry
	ExitStatus  string
}

// ForkAction describes a recorded `session.fork` step between live segments.
type ForkAction struct {
	SourceSessionID string
	UpToMessageID   string
	ForkedSessionID string
}

// Step represents either opening/running a session Segment or performing a ForkAction.
type Step struct {
	Kind    string // "segment" | "fork"
	Segment *Segment
	Fork    *ForkAction
}

// Plan orders all segments and session forks in a Transcript.
type Plan struct {
	Transcript Transcript
	Steps      []Step
}

// PromptOffer captures a recorded outgoing user message expectation (`prompt.offer`).
type PromptOffer struct {
	RecordedUUID string
	PromptText   string
}

// PromptAction summarizes a prompt/steer step inside a Segment and its expected turn outcomes.
type PromptAction struct {
	Offer        PromptOffer
	ResultCount  int
	HasInterrupt bool
	IsSteer      bool
	SawStarted   bool
}

// RecordedPermission captures the permission response observed for an approval prompt.
type RecordedPermission struct {
	ToolName string
	Behavior string
}

// LoadTranscript parses a `claude_transcript.ndjson` file from disk.
func LoadTranscript(path string) (Transcript, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Transcript{}, err
	}
	var out Transcript
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var e Entry
		if err := json.Unmarshal(line, &e); err != nil {
			return Transcript{}, fmt.Errorf("decode replay line: %w", err)
		}
		if e.Type == "transcript_start" {
			out.Scenario = e.Scenario
			out.Version = e.Version
			if len(e.Metadata) > 0 {
				_ = json.Unmarshal(e.Metadata, &out.Metadata)
			}
			continue
		}
		out.Entries = append(out.Entries, e)
	}
	if err := sc.Err(); err != nil {
		return Transcript{}, err
	}
	return out, nil
}

// FrameType returns the top-level JSON `"type"` field of a recorded frame, or `""`.
func FrameType(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var head struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &head) != nil {
		return ""
	}
	return head.Type
}

// BuildPlan partitions Transcript entries into sequential segments and fork steps.
func BuildPlan(tr Transcript) Plan {
	var plan Plan
	plan.Transcript = tr
	var cur *Segment
	for i := 0; i < len(tr.Entries); i++ {
		e := tr.Entries[i]
		ft := FrameType(e.Frame)
		switch {
		case e.Type == "expect_outbound" && ft == "session.fork":
			var req struct {
				SessionID string `json:"sessionId"`
				Options   struct {
					UpToMessageID string `json:"upToMessageId"`
				} `json:"options"`
			}
			_ = json.Unmarshal(e.Frame, &req)
			forkedID := ""
			if i+1 < len(tr.Entries) && tr.Entries[i+1].Type == "emit_inbound" && FrameType(tr.Entries[i+1].Frame) == "session.forked" {
				var rep struct {
					SessionID string `json:"sessionId"`
				}
				_ = json.Unmarshal(tr.Entries[i+1].Frame, &rep)
				forkedID = strings.TrimSpace(rep.SessionID)
				i++
			}
			plan.Steps = append(plan.Steps, Step{
				Kind: "fork",
				Fork: &ForkAction{
					SourceSessionID: strings.TrimSpace(req.SessionID),
					UpToMessageID:   strings.TrimSpace(req.Options.UpToMessageID),
					ForkedSessionID: forkedID,
				},
			})
		case e.Type == "expect_outbound" && ft == "query.open":
			if cur != nil {
				plan.Steps = append(plan.Steps, Step{Kind: "segment", Segment: cur})
			}
			var openFrame struct {
				Options json.RawMessage `json:"options"`
			}
			_ = json.Unmarshal(e.Frame, &openFrame)
			cur = &Segment{OpenOptions: openFrame.Options}
		case e.Type == "runtime_exit":
			if cur != nil {
				cur.ExitStatus = e.Status
				plan.Steps = append(plan.Steps, Step{Kind: "segment", Segment: cur})
				cur = nil
			}
		default:
			if cur != nil {
				cur.Entries = append(cur.Entries, e)
			}
		}
	}
	if cur != nil {
		plan.Steps = append(plan.Steps, Step{Kind: "segment", Segment: cur})
	}
	return plan
}

// ParsePromptOffer extracts the recorded user UUID and prompt text from a `prompt.offer` frame.
func ParsePromptOffer(raw json.RawMessage) PromptOffer {
	var f struct {
		Message struct {
			UUID    string `json:"uuid"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		} `json:"message"`
	}
	_ = json.Unmarshal(raw, &f)
	text := ""
	if len(f.Message.Message.Content) > 0 {
		if err := json.Unmarshal(f.Message.Message.Content, &text); err != nil {
			var parts []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			}
			if json.Unmarshal(f.Message.Message.Content, &parts) == nil {
				var lines []string
				for _, p := range parts {
					if p.Text != "" {
						lines = append(lines, p.Text)
					}
				}
				text = strings.Join(lines, "\n")
			}
		}
	}
	if strings.TrimSpace(text) == "" {
		text = "replay prompt"
	}
	return PromptOffer{
		RecordedUUID: strings.TrimSpace(f.Message.UUID),
		PromptText:   text,
	}
}

// CollectExpectedPermBehaviors extracts all recorded expected behaviors (`allow`/`deny`) in order.
func CollectExpectedPermBehaviors(tr Transcript) []string {
	var out []string
	for _, e := range tr.Entries {
		if e.Type == "expect_outbound" && FrameType(e.Frame) == "permission.response" {
			var f struct {
				Result struct {
					Behavior string `json:"behavior"`
				} `json:"result"`
			}
			if json.Unmarshal(e.Frame, &f) == nil {
				out = append(out, strings.ToLower(strings.TrimSpace(f.Result.Behavior)))
			}
		}
	}
	return out
}

// SegmentSessionID determines the native session ID associated with a Segment.
func SegmentSessionID(seg *Segment, fallback string) string {
	if seg != nil {
		var opts struct {
			SessionID string `json:"sessionId"`
			Resume    string `json:"resume"`
		}
		if len(seg.OpenOptions) > 0 && json.Unmarshal(seg.OpenOptions, &opts) == nil {
			if s := strings.TrimSpace(opts.SessionID); s != "" {
				return s
			}
			if s := strings.TrimSpace(opts.Resume); s != "" {
				return s
			}
		}
		for _, e := range seg.Entries {
			if e.Type == "emit_inbound" {
				var head struct {
					SessionID string `json:"session_id"`
				}
				if json.Unmarshal(e.Frame, &head) == nil && strings.TrimSpace(head.SessionID) != "" {
					return strings.TrimSpace(head.SessionID)
				}
			}
		}
	}
	if strings.TrimSpace(fallback) != "" {
		return strings.TrimSpace(fallback)
	}
	return "replay-session-1"
}

// SegmentPermissionMode returns the Claude CLI `--permission-mode` recorded on seg or metadata.
func SegmentPermissionMode(seg *Segment, meta Metadata) string {
	permMode := strings.TrimSpace(meta.PermissionMode)
	if seg != nil {
		var opts struct {
			PermissionMode string `json:"permissionMode"`
		}
		if len(seg.OpenOptions) > 0 && json.Unmarshal(seg.OpenOptions, &opts) == nil && strings.TrimSpace(opts.PermissionMode) != "" {
			permMode = strings.TrimSpace(opts.PermissionMode)
		}
	}
	return permMode
}

// SegmentActions derives ordered prompt/steer/interrupt expectations for driving seg.
func SegmentActions(seg *Segment) []PromptAction {
	if seg == nil {
		return nil
	}
	var actions []PromptAction
	for _, e := range seg.Entries {
		ft := FrameType(e.Frame)
		switch {
		case e.Type == "expect_outbound" && ft == "prompt.offer":
			isSteer := len(actions) > 0 && actions[len(actions)-1].ResultCount == 0 && !actions[len(actions)-1].HasInterrupt
			actions = append(actions, PromptAction{
				Offer:   ParsePromptOffer(e.Frame),
				IsSteer: isSteer,
			})
		case e.Type == "expect_outbound" && ft == "query.interrupt":
			if len(actions) > 0 {
				actions[len(actions)-1].HasInterrupt = true
			}
		case e.Type == "emit_inbound" && ft == "command_lifecycle":
			if len(actions) > 0 {
				var lc struct {
					CommandUUID string `json:"command_uuid"`
					State       string `json:"state"`
				}
				if json.Unmarshal(e.Frame, &lc) == nil &&
					strings.EqualFold(strings.TrimSpace(lc.State), "started") &&
					strings.TrimSpace(lc.CommandUUID) == actions[len(actions)-1].Offer.RecordedUUID {
					actions[len(actions)-1].SawStarted = true
				}
			}
		case e.Type == "emit_inbound" && ft == "result":
			if len(actions) > 0 {
				cur := &actions[len(actions)-1]
				var rf struct {
					TerminalReason string `json:"terminal_reason"`
					Origin         *struct {
						Kind string `json:"kind"`
					} `json:"origin"`
				}
				_ = json.Unmarshal(e.Frame, &rf)
				trReason := strings.ToLower(strings.TrimSpace(rf.TerminalReason))
				if cur.IsSteer && (trReason == "aborted_streaming" || trReason == "aborted_tools") {
					continue
				}
				if !cur.SawStarted && rf.Origin != nil && strings.TrimSpace(rf.Origin.Kind) != "" && cur.Offer.RecordedUUID != "" {
					continue
				}
				cur.ResultCount++
			}
		}
	}
	return actions
}

// RedactTranscript rewrites literal sensitive strings (e.g. local workspace paths) inside raw JSON.
func RedactTranscript(raw []byte, replacements map[string]string) json.RawMessage {
	if len(replacements) == 0 {
		return append(json.RawMessage(nil), raw...)
	}
	s := string(raw)
	for oldVal, newVal := range replacements {
		if oldVal != "" && newVal != "" && oldVal != newVal {
			s = strings.ReplaceAll(s, oldVal, newVal)
		}
	}
	return json.RawMessage(s)
}
