//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// What a chat shows before a step is opened is a small part of what its turns
// hold. Command outputs, thoughts, tool results and diffs are most of a chat's
// size and stay closed until someone looks. So a page of turns carries closed
// steps, and what they hold loads when their turn is opened.

const (
	// closedText is the longest text of a closed step: a command line, a
	// search, a short result.
	closedText = 256
	// closedThought is how much of a thought its row and previews need.
	closedThought = 160
	// closedChanges is how many files a closed step names.
	closedChanges = 8
	// closedNotice is the longest body of a notice, which shows a few lines.
	closedNotice = 4 << 10
	// closedCall is the longest call to one of Kong's own tools, or result
	// of one, that travels as it is.
	closedCall = 1 << 10
)

// FoldTurns returns turns with their finished steps closed: what a step holds
// is left out, and DetailTruncated says that it can be loaded. The turns given
// are left as they are, since they may be cached.
func FoldTurns(turns []agentproto.HydrateTurn) []agentproto.HydrateTurn {
	out := turns
	for i := range turns {
		from, to := lastThoughts(turns[i].Items)
		var items []agentproto.TurnItem
		for j, it := range turns[i].Items {
			if j >= from && j < to {
				continue
			}
			closed, changed := foldStep(it)
			if !changed {
				continue
			}
			if items == nil {
				items = slices.Clone(turns[i].Items)
			}
			items[j] = closed
		}
		if items == nil {
			continue
		}
		if &out[0] == &turns[0] {
			out = slices.Clone(turns)
		}
		out[i].Items = items
	}
	return out
}

// lastThoughts is the range of a turn's latest thoughts, empty once the agent
// has written something after them. They show without being opened: while the
// agent works, and in place of an answer that never came.
func lastThoughts(items []agentproto.TurnItem) (from, to int) {
	for i := len(items) - 1; i >= 0; i-- {
		switch it := items[i]; it.Kind {
		case "thought":
			if it.ThoughtSummary == "" && it.ThoughtText == "" {
				continue
			}
			if to == 0 {
				to = i + 1
			}
			from = i
			continue
		case "assistant", "commentary", "plan":
			if strings.TrimSpace(it.Text) != "" {
				return from, to
			}
		}
		if to > 0 {
			break
		}
	}
	return from, to
}

// foldStep closes one step. changed is false for one that travels whole.
func foldStep(it agentproto.TurnItem) (closed agentproto.TurnItem, changed bool) {
	f := stepFolder{it: it}
	switch {
	case it.Status == "running":
	case it.Kind == "user", it.Kind == "assistant", it.Kind == "commentary", it.Kind == "plan":
		// The app loads the rest of what it cannot show in full by itself.
		f.inlineMedia()
	case showsUnopened(it):
	case it.Kind == agentproto.TurnItemKindNotification:
		f.text(&f.it.Text, closedText)
		f.text(&f.it.Output, closedNotice)
	case it.Kind == "mcp_tool" && labelsFromCall(it):
		f.inlineMedia()
		f.call(&f.it.Query)
		f.call(&f.it.Text)
		f.call(&f.it.Output)
	default:
		f.inlineMedia()
		f.step()
	}
	if f.cut {
		f.it.HasDetail, f.it.DetailTruncated = true, true
	}
	return f.it, f.cut
}

// showsUnopened reports an entry that shows what it holds without anyone
// opening it: everything but the agent's steps, and of those the pictures,
// a review's outcome, and what the person ran themselves.
func showsUnopened(it agentproto.TurnItem) bool {
	switch it.Kind {
	case "command":
		return it.Source == "user_shell" || it.Source == "userShell"
	case "thought", "file_change", "mcp_tool", "web_search", "review_entered",
		"hook", "hook_prompt", "tool_output", "unknown_item", agentproto.TurnItemKindNotification:
		return false
	}
	return true
}

// labelsFromCall reports a tool whose row, or the card drawn in its place, is
// made from its arguments and its result: Kong's own tools, the ones that
// render a page, and MCP apps.
func labelsFromCall(it agentproto.TurnItem) bool {
	name := strings.ToLower(it.ToolServer + "/" + it.ToolName)
	return it.McpApp != nil || strings.TrimSpace(it.ToolServer) == "" ||
		strings.Contains(name, "kong") || strings.HasSuffix(name, "html_render")
}

// stepFolder closes the step it holds and notes whether anything was cut.
type stepFolder struct {
	it  agentproto.TurnItem
	cut bool
}

// inlineMedia drops pictures that are written into the step itself.
func (f *stepFolder) inlineMedia() {
	inline := func(m agentproto.MediaInput) bool {
		return len(m.URL) > 1024 && strings.HasPrefix(strings.ToLower(strings.TrimSpace(m.URL[:64])), "data:")
	}
	if !slices.ContainsFunc(f.it.Media, inline) {
		return
	}
	f.it.Media = slices.Clone(f.it.Media)
	for i := range f.it.Media {
		if inline(f.it.Media[i]) {
			f.it.Media[i].URL = ""
		}
	}
	f.cut = true
}

func (f *stepFolder) text(s *string, limit int) {
	if len(*s) > limit {
		*s, f.cut = truncateUTF8Bytes(*s, limit), true
	}
}

// result drops a result longer than a closed step carries. Half of one says
// nothing, and a short one is often all there is to see.
func (f *stepFolder) result(s *string) {
	if len(*s) > closedText {
		*s, f.cut = "", true
	}
}

// call shortens JSON that a row's label is read from, so that it still parses.
func (f *stepFolder) call(s *string) {
	if len(*s) > closedCall {
		*s, f.cut = shortJSON(*s), true
	}
}

func (f *stepFolder) step() {
	it := &f.it
	if it.Kind == "command" && len(it.Output) > closedText && !it.DetailTruncated {
		it.FoundCount = agentproto.FoundCount(it.Actions, it.Output)
	}
	f.result(&it.Output)
	f.text(&it.Text, closedText)
	f.text(&it.Command, closedText)
	f.text(&it.Query, closedText)
	f.thought()
	if slices.ContainsFunc(it.Actions, func(a agentproto.CommandActionMeta) bool { return len(a.Command) > closedText }) {
		it.Actions = slices.Clone(it.Actions)
		for i := range it.Actions {
			f.text(&it.Actions[i].Command, closedText)
		}
	}
	f.changes()
}

// thought keeps the beginning of a thought: its row stands only for a thought
// that says something, and previews show a line of it.
func (f *stepFolder) thought() {
	it := &f.it
	if it.ThoughtSummary == "" {
		f.text(&it.ThoughtText, closedThought)
		return
	}
	f.text(&it.ThoughtSummary, closedThought)
	if it.ThoughtText != "" {
		it.ThoughtText, f.cut = "", true
	}
}

// changes leaves the diffs out and keeps how many lines they changed.
func (f *stepFolder) changes() {
	it := &f.it
	hasDiff := func(ch agentproto.FileChangeMeta) bool { return ch.Diff != "" }
	if len(it.Changes) <= closedChanges && !slices.ContainsFunc(it.Changes, hasDiff) {
		return
	}
	f.cut = true
	it.Changes = slices.Clone(it.Changes)
	for i := range it.Changes {
		ch := &it.Changes[i]
		if ch.Additions == 0 && ch.Deletions == 0 {
			ch.Additions, ch.Deletions = countDiffLines(ch.Diff)
		}
		ch.Diff = ""
	}
	if len(it.Changes) > closedChanges {
		last := &it.Changes[closedChanges-1]
		for _, ch := range it.Changes[closedChanges:] {
			last.Additions += ch.Additions
			last.Deletions += ch.Deletions
		}
		it.Changes = it.Changes[:closedChanges]
	}
}

// shortJSON shortens a JSON object to what a label reads from it: short texts,
// numbers, and how long a list is. It is empty for anything else.
func shortJSON(raw string) string {
	var call map[string]any
	if json.Unmarshal([]byte(raw), &call) != nil {
		return ""
	}
	if inner, ok := toolResultText(call); ok {
		call = nil
		if json.Unmarshal([]byte(inner), &call) != nil {
			return ""
		}
	}
	for key, value := range call {
		call[key] = shortValue(value)
	}
	short, err := json.Marshal(call)
	if err != nil || len(short) > 4*closedCall {
		return ""
	}
	return string(short)
}

func shortValue(value any) any {
	switch v := value.(type) {
	case string:
		return truncateUTF8Bytes(v, closedText)
	case []any:
		list := make([]any, len(v))
		for i := range v {
			list[i] = shortEntry(v[i])
		}
		return list
	case map[string]any:
		for key, field := range v {
			switch text := field.(type) {
			case string:
				v[key] = truncateUTF8Bytes(text, closedText)
			case []any, map[string]any:
				delete(v, key)
			}
		}
	}
	return value
}

// shortEntry keeps of a list's entry what names it.
func shortEntry(entry any) any {
	switch v := entry.(type) {
	case string:
		return truncateUTF8Bytes(v, closedText)
	case map[string]any:
		short := map[string]any{}
		for _, key := range []string{"id", "name"} {
			if text, ok := v[key].(string); ok {
				short[key] = truncateUTF8Bytes(text, closedText)
			}
		}
		return short
	}
	return struct{}{}
}

// toolResultText returns the text of an MCP result that is wrapped in its
// content list.
func toolResultText(result map[string]any) (string, bool) {
	content, _ := result["content"].([]any)
	if len(content) == 0 {
		return "", false
	}
	first, _ := content[0].(map[string]any)
	text, ok := first["text"].(string)
	return text, ok
}
