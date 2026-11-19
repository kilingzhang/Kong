package main

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/locales"
)

type jsonlPreviewData struct {
	Events    []jsonlEvent
	Truncated bool
}
type jsonlEvent struct {
	Index  int
	Time   string
	Kind   string
	Title  string
	Text   string
	Detail string
	Tokens int
}
type jsonlUIState struct {
	Filter   int
	Expanded map[int]bool
	List     ui.ListState
}

// parseJSONLPreview bounds work by non-empty input lines, including malformed records.
func parseJSONLPreview(text string) *jsonlPreviewData {
	data := &jsonlPreviewData{}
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

func jsonlParseEvent(obj map[string]any) jsonlEvent {
	typ := jsonlString(obj["type"])
	body := obj
	if m := jsonlObject(obj["message"]); m != nil {
		body = m
	} else if m := jsonlObject(obj["payload"]); m != nil {
		body = m
	}
	kind := jsonlString(jsonlFirst(body["role"], body["type"], obj["role"], typ))
	ev := jsonlEvent{Kind: kind, Time: jsonlTime(jsonlFirst(obj["timestamp"], obj["time"], obj["ts"], body["timestamp"]))}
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

func jsonlRoleLabel(tx locales.Messages, kind string) string {
	switch kind {
	case "user":
		return tx.FilePreviewJSONLRoleUser()
	case "assistant":
		return tx.FilePreviewJSONLRoleAssistant()
	case "tool":
		return tx.FilePreviewJSONLRoleTool()
	case "system":
		return tx.FilePreviewJSONLRoleSystem()
	case "error":
		return tx.FilePreviewJSONLRoleError()
	default:
		return tx.FilePreviewJSONLRoleEvent()
	}
}

func (a *app) renderJSONLPreviewView(c *ui.Context, p uiPalette, tx locales.Messages, blockID string, data *jsonlPreviewData, state *jsonlUIState) {
	if state == nil {
		return
	}
	if state.Expanded == nil {
		state.Expanded = make(map[int]bool)
	}
	var events []jsonlEvent
	if data != nil {
		for _, ev := range data.Events {
			if state.Filter == 0 || state.Filter == 1 && (ev.Kind == "user" || ev.Kind == "assistant" || ev.Kind == "system") || state.Filter == 2 && ev.Kind == "tool" || state.Filter == 3 && ev.Kind == "error" {
				events = append(events, ev)
			}
		}
	}
	ui.Column(c.Key("fp-jsonl-" + blockID)).Fill().MinHeight(0).MinWidth(0).Children(func() {
		ui.Row(c).FillWidth().Padding(8, 13).Children(func() {
			labels := []string{tx.FilePreviewJSONLFilterAll(), tx.FilePreviewJSONLFilterMessages(), tx.FilePreviewJSONLFilterTools(), tx.FilePreviewJSONLFilterErrors()}
			items := make([]filePreviewSegItem, len(labels))
			for i, label := range labels {
				items[i] = filePreviewSegItem{key: "fp-jsonl-filter-" + blockID + strconv.Itoa(i), label: label, active: state.Filter == i, onClick: func() { state.Filter = i; state.List = ui.ListState{} }}
			}
			renderFilePreviewModeSeg(c, p, "fp-jsonl-filters-"+blockID, items)
		})
		if len(events) == 0 {
			a.renderFilePreviewEmptyCard(c, p, tx, fileDocIcon, tx.FilePreviewJSONLEmpty(), "", nil)
			return
		}
		state.List.Label = func(i int) string {
			ev := events[i]
			if ev.Title != "" {
				return ev.Title
			}
			return jsonlRoleLabel(tx, ev.Kind)
		}
		ui.List(c.Key("fp-jsonl-list-"+blockID), &state.List, len(events)).Grow(1).MinHeight(0).MinWidth(0).
			ItemKey(func(i int) any { return events[i].Index }).Rows(func(row ui.ListRow) {
			rc := row.Context
			ev := events[row.Index]
			tone := p.Muted
			switch ev.Kind {
			case "user":
				tone = p.Accent
			case "assistant":
				tone = p.Info
			case "tool":
				tone = p.Success
			case "error":
				tone = p.Danger
			}
			roleLabel := jsonlRoleLabel(tx, ev.Kind)
			title := ev.Title
			if title == roleLabel && ev.Kind != "tool" && ev.Kind != "event" {
				title = ""
			}
			eventRow := ui.Column(rc).FillWidth().MinWidth(0).Padding(0, 13, 8, 13).Children(func() {
				btn := ui.Column(rc.Key("fp-jsonl-event-"+strconv.Itoa(ev.Index))).FillWidth().MinWidth(0).Padding(10, 13).Radius(8).Background(p.SurfaceSubtle).Border(0.5, p.Border)
				btn.Children(func() {
					ui.Column(rc).FillWidth().MinWidth(0).Gap(5).Children(func() {
						ui.Row(rc).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
							if ev.Time != "" {
								ui.Text(rc, ev.Time).Font(a.monoFontFamily()).FontSize(10.5).TextColor(p.Tertiary).SingleLine()
							}
							renderToolCardBadge(rc, tone.Alpha(0.10), tone.Alpha(0.22), tone, roleLabel, false)
							if title != "" {
								ui.Text(rc, title).Font(a.uiFontFamily()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0)
							}
							ui.Box(rc).Grow(1)
							if ev.Tokens > 0 {
								ui.Text(rc, strconv.Itoa(ev.Tokens)).Font(a.monoFontFamily()).FontSize(10.5).TextColor(p.Tertiary).SingleLine()
							}
							if ev.Detail != "" {
								chev := "›"
								if state.Expanded[ev.Index] {
									chev = "⌄"
								}
								ui.Text(rc, chev).FontSize(12).TextColor(p.Tertiary).SingleLine()
							}
						})
						if ev.Text != "" {
							text := ui.Text(rc, ev.Text).Font(a.uiFontFamily()).FontSize(12).LineHeight(1.45).TextColor(p.Muted).MinWidth(0)
							if !state.Expanded[ev.Index] {
								text.MaxLines(2).Ellipsis("…")
							}
						}
					})
				})
				if state.Expanded[ev.Index] && ev.Detail != "" {
					ui.Column(rc).FillWidth().MinWidth(0).Gap(4).Children(func() {
						ui.Text(rc, "JSON").Font(a.monoFontFamily()).FontSize(9.5).TextColor(p.Tertiary).SingleLine()
						ui.Scroll(rc.Key("fp-jsonl-detail-" + strconv.Itoa(ev.Index))).FillWidth().MaxHeight(300).Children(func() {
							ui.Box(rc).FillWidth().MinWidth(0).Padding(12).Radius(8).Background(p.SurfaceRaised).Border(0.5, p.Border).Children(func() {
								ui.Text(rc, ev.Detail).Font(a.monoFontFamily()).FontSize(11).LineHeight(1.5).TextColor(p.Text).MinWidth(0)
							})
						})
					})
				}
			})
			if eventRow.RowClicked() {
				state.Expanded[ev.Index] = !state.Expanded[ev.Index]
			}
		})
		ui.Text(c, tx.FilePreviewJSONLEvents(len(events))).Font(a.uiFontFamily()).FontSize(10.5).TextColor(p.Tertiary).Padding(5, 13)
	})
}
