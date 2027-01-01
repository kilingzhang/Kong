package previewfmt

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

type JSONLData struct {
	Events    []JSONLEvent
	Truncated bool
}
type JSONLEvent struct {
	Index  int
	Time   string
	Kind   string
	Title  string
	Text   string
	Detail string
	Tokens int
}

type JSONLUIState struct {
	Filter   int
	Expanded map[int]bool
	Scroll   *ui.ScrollState
}

// ParseJSONL bounds work by non-empty input lines, including malformed records.
func ParseJSONL(text string) *JSONLData {
	data := &JSONLData{}
	count := 0
	for len(text) > 0 {
		line, rest, found := strings.Cut(text, "\n")
		text = rest
		line = strings.TrimSpace(strings.TrimPrefix(line, "\uFEFF"))
		if line != "" {
			count++
			if count > 2000 {
				data.Truncated = true
				break
			}
			var obj map[string]any
			if json.Unmarshal([]byte(line), &obj) == nil && obj != nil {
				ev := jsonlParseEvent(obj)
				ev.Index = count
				detail, _ := json.MarshalIndent(obj, "", "  ")
				ev.Detail = string(detail)
				data.Events = append(data.Events, ev)
			}
		}
		if !found {
			break
		}
	}
	return data
}

func jsonlString(v any) string         { s, _ := v.(string); return s }
func jsonlObject(v any) map[string]any { m, _ := v.(map[string]any); return m }
func jsonlFirst(values ...any) any {
	for _, v := range values {
		if v != nil && v != "" {
			return v
		}
	}
	return nil
}

func jsonlParseEvent(obj map[string]any) JSONLEvent {
	typ := jsonlString(obj["type"])
	body := obj
	if m := jsonlObject(obj["message"]); m != nil {
		body = m
	} else if m := jsonlObject(obj["payload"]); m != nil {
		body = m
	}
	kind := jsonlString(jsonlFirst(body["role"], body["type"], obj["role"], typ))
	ev := JSONLEvent{Kind: kind, Time: jsonlTime(jsonlFirst(obj["timestamp"], obj["time"], obj["ts"], body["timestamp"]))}
	ev.Title = jsonlString(jsonlFirst(body["name"], obj["name"], body["title"], obj["title"]))
	content := jsonlFirst(body["content"], body["text"], body["message"], obj["content"], obj["text"], obj["message"])
	if blocks, ok := content.([]any); ok {
		var parts []string
		for _, value := range blocks {
			b := jsonlObject(value)
			bt := jsonlString(b["type"])
			switch bt {
			case "tool_use", "tool_result", "function_call", "function_call_output":
				ev.Kind = "tool"
				if name := jsonlString(b["name"]); name != "" {
					ev.Title = name
				}
				payload := jsonlFirst(b["input"], b["arguments"], b["content"], b["output"])
				parts = append(parts, jsonlToolSummary(payload))
				if failed, _ := b["is_error"].(bool); failed {
					ev.Kind = "error"
				}
			default:
				if s := jsonlString(jsonlFirst(b["text"], b["thinking"])); s != "" {
					parts = append(parts, s)
				}
			}
		}
		ev.Text = strings.Join(parts, "\n")
	} else {
		ev.Text = jsonlContent(content)
	}
	switch ev.Kind {
	case "user_message":
		ev.Kind = "user"
	case "agent_message", "assistant_message":
		ev.Kind = "assistant"
	case "function_call", "function_call_output", "tool_use", "tool_result", "tool_call":
		ev.Kind = "tool"
	case "error", "failed", "turn_failed":
		ev.Kind = "error"
	case "user", "assistant", "system", "tool":
	default:
		ev.Kind = "event"
	}
	if ev.Kind == "tool" && ev.Text == "" {
		ev.Text = jsonlContent(jsonlFirst(body["arguments"], body["input"], body["output"]))
	}
	if ev.Kind == "error" && ev.Text == "" {
		ev.Text = jsonlContent(jsonlFirst(body["error"], obj["error"]))
	}
	if obj["error"] != nil || body["error"] != nil {
		ev.Kind = "error"
	}
	if ev.Title == "" && ev.Kind == "event" {
		ev.Title = jsonlString(jsonlFirst(body["type"], obj["event"], typ))
	}
	// Usage may be attached to a message, a record, or a Codex token_count payload.
	usage := jsonlObject(jsonlFirst(body["usage"], obj["usage"]))
	if usage == nil {
		usage = jsonlObject(jsonlObject(body["info"])["last_token_usage"])
	}
	if usage == nil {
		usage = jsonlObject(body["token_usage"])
	}
	ev.Tokens = jsonlTokens(usage)
	return ev
}

func jsonlContent(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// jsonlToolSummary turns a tool's arguments into one readable line for the
// timeline: the command, path, query or URL people scan for, then JSON.
func jsonlToolSummary(v any) string {
	if v == nil {
		return ""
	}
	if raw, ok := v.(string); ok {
		var obj map[string]any
		if json.Unmarshal([]byte(raw), &obj) == nil {
			return jsonlToolSummary(obj)
		}
		return jsonlTruncateText(raw, 500)
	}
	if obj, ok := v.(map[string]any); ok {
		for _, key := range []string{"command", "cmd", "path", "file_path", "query", "pattern", "url", "description", "prompt", "text"} {
			if value, exists := obj[key]; exists {
				if s, ok := value.(string); ok && strings.TrimSpace(s) != "" {
					return jsonlTruncateText(s, 500)
				}
			}
		}
	}
	return jsonlTruncateText(jsonlContent(v), 500)
}

func jsonlTruncateText(s string, limit int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit]) + "…"
}

func jsonlTokens(usage map[string]any) int {
	number := func(key string) int { n, _ := usage[key].(float64); return max(0, int(n)) }
	total := number("input_tokens") + number("output_tokens") + number("cached_tokens") + number("cache_read_input_tokens") + number("cache_creation_input_tokens")
	if _, ok := usage["input_tokens"]; !ok {
		total += number("prompt_tokens")
	}
	if _, ok := usage["output_tokens"]; !ok {
		total += number("completion_tokens")
	}
	total += number("cached_input_tokens")
	total += jsonlTokensCached(jsonlObject(usage["input_tokens_details"]))
	total += jsonlTokensCached(jsonlObject(usage["prompt_tokens_details"]))
	if total == 0 {
		total = number("total_tokens")
	}
	return total
}
func jsonlTokensCached(details map[string]any) int {
	n, _ := details["cached_tokens"].(float64)
	return max(0, int(n))
}

func jsonlTime(v any) string {
	if s, ok := v.(string); ok {
		if stamp, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return stamp.Format("15:04:05")
		}
		n, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return ""
		}
		v = n
	}
	if n, ok := v.(float64); ok {
		if n > 1e11 || n < -1e11 {
			n /= 1000
		}
		return time.Unix(int64(n), 0).UTC().Format("15:04:05")
	}
	return ""
}
