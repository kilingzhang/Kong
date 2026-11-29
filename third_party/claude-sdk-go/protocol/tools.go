package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// ContentBlock represents one element in an assistant message's `content` array.
type ContentBlock struct {
	Type      string          `json:"type"`
	ID        string          `json:"id,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
	Text      string          `json:"text,omitempty"`
	Thinking  string          `json:"thinking,omitempty"`
}

// ToolResultBlock represents a tool result content block inside a `user` frame.
type ToolResultBlock struct {
	Type      string          `json:"type"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// IsToolResultBlockType reports whether blockType is a tool result block emitted by Claude CLI.
func IsToolResultBlockType(blockType string) bool {
	switch strings.TrimSpace(blockType) {
	case "tool_result",
		"mcp_tool_result",
		"web_search_tool_result",
		"web_fetch_tool_result",
		"code_execution_tool_result",
		"bash_code_execution_tool_result",
		"text_editor_code_execution_tool_result",
		"advisor_tool_result",
		"tool_search_tool_result":
		return true
	default:
		return false
	}
}

// IsToolResultContentError reports whether a structured tool result payload encodes a typed error object.
func IsToolResultContentError(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	var obj struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(trimmed, &obj) != nil {
		return false
	}
	switch obj.Type {
	case "advisor_tool_result_error",
		"bash_code_execution_tool_result_error",
		"code_execution_tool_result_error",
		"text_editor_code_execution_tool_result_error",
		"tool_search_tool_result_error",
		"web_fetch_tool_result_error",
		"web_search_tool_result_error":
		return true
	default:
		return false
	}
}

// ExtractToolContentText decodes readable text from a tool_result `content` string or block array.
func ExtractToolContentText(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return s
		}
	}
	if trimmed[0] == '[' {
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(trimmed, &parts) == nil {
			var lines []string
			for _, p := range parts {
				if p.Text != "" {
					lines = append(lines, p.Text)
				}
			}
			return strings.Join(lines, "\n")
		}
	}
	return string(trimmed)
}

// ParseToolUseResultIO extracts `stdout`, `stderr`, and `exitCode`/`exit_code` from `tool_use_result`.
func ParseToolUseResultIO(raw json.RawMessage) (stdout, stderr string, exitCode *int32) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", "", nil
	}
	var obj struct {
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
		ExitCode *int32 `json:"exitCode"`
		ExitSnk  *int32 `json:"exit_code"`
	}
	if json.Unmarshal(trimmed, &obj) != nil {
		return "", "", nil
	}
	ec := obj.ExitCode
	if ec == nil {
		ec = obj.ExitSnk
	}
	return obj.Stdout, obj.Stderr, ec
}

// FileEditChange describes one file mutation inferred from a Claude Edit/Write/MultiEdit/NotebookEdit tool call.
type FileEditChange struct {
	Path      string
	Kind      string
	Additions int
	Deletions int
	Diff      string
}

// ExtractToolFileChanges derives file path, change kind, and line counts from a file-editing tool input.
func ExtractToolFileChanges(toolName string, rawInput json.RawMessage) []FileEditChange {
	if len(rawInput) == 0 {
		return nil
	}
	var in struct {
		FilePath     string `json:"file_path"`
		Path         string `json:"path"`
		NotebookPath string `json:"notebook_path"`
		OldString    string `json:"old_string"`
		NewString    string `json:"new_string"`
		Content      string `json:"content"`
	}
	if json.Unmarshal(rawInput, &in) != nil {
		return nil
	}
	target := strings.TrimSpace(in.FilePath)
	if target == "" {
		target = strings.TrimSpace(in.Path)
	}
	if target == "" {
		target = strings.TrimSpace(in.NotebookPath)
	}
	if target == "" {
		return nil
	}
	kind := "update"
	if strings.EqualFold(toolName, "Write") {
		kind = "add"
	}
	additions := 0
	deletions := 0
	if in.NewString != "" {
		additions = strings.Count(in.NewString, "\n") + 1
	} else if in.Content != "" && kind == "add" {
		additions = strings.Count(in.Content, "\n") + 1
	}
	if in.OldString != "" {
		deletions = strings.Count(in.OldString, "\n") + 1
	}
	return []FileEditChange{{
		Path:      target,
		Kind:      kind,
		Additions: additions,
		Deletions: deletions,
	}}
}

// CountUnifiedDiffLines counts added and deleted lines across unified diff hunks (excluding headers).
func CountUnifiedDiffLines(diff string) (additions, deletions int) {
	for _, ln := range strings.Split(diff, "\n") {
		if strings.HasPrefix(ln, "+++") || strings.HasPrefix(ln, "---") || strings.HasPrefix(ln, "@@") {
			continue
		}
		if strings.HasPrefix(ln, "+") {
			additions++
		} else if strings.HasPrefix(ln, "-") {
			deletions++
		}
	}
	return additions, deletions
}

// ExtractTodosMarkdown renders Claude's `TodoWrite` tool input as a markdown checklist.
func ExtractTodosMarkdown(rawInput json.RawMessage) string {
	var in struct {
		Todos []struct {
			Content string `json:"content"`
			Status  string `json:"status"`
		} `json:"todos"`
	}
	if json.Unmarshal(rawInput, &in) != nil || len(in.Todos) == 0 {
		return ""
	}
	var b strings.Builder
	for _, td := range in.Todos {
		c := strings.TrimSpace(td.Content)
		if c == "" {
			continue
		}
		mark := "[ ]"
		switch strings.ToLower(strings.TrimSpace(td.Status)) {
		case "completed", "done":
			mark = "[x]"
		case "in_progress":
			mark = "[-]"
		}
		b.WriteString("- ")
		b.WriteString(mark)
		b.WriteByte(' ')
		b.WriteString(c)
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}

// TaskChecklistItem represents a single task tracked across TaskCreate/TaskUpdate/TaskList calls.
type TaskChecklistItem struct {
	ID      string
	Subject string
	Status  string
}

// TaskChecklistState accumulates TaskCreate/TaskUpdate/TaskList tool updates for one session.
// Callers must synchronize concurrent access.
type TaskChecklistState struct {
	items map[string]*TaskChecklistItem
	order []string
}

func (s *TaskChecklistState) upsert(id, subject, status string) {
	id = strings.TrimSpace(id)
	subject = strings.TrimSpace(subject)
	status = strings.ToLower(strings.TrimSpace(status))
	if id == "" {
		id = fmt.Sprintf("%d", len(s.order)+1)
	}
	if status == "deleted" {
		delete(s.items, id)
		return
	}
	item, exists := s.items[id]
	if !exists {
		item = &TaskChecklistItem{ID: id}
		s.items[id] = item
		s.order = append(s.order, id)
	}
	if subject != "" {
		item.Subject = subject
	}
	if status != "" {
		item.Status = status
	} else if item.Status == "" {
		item.Status = "pending"
	}
}

// Apply merges a TaskCreate, TaskUpdate, or TaskList completion into the cumulative checklist
// and returns the formatted markdown checklist.
func (s *TaskChecklistState) Apply(toolLower string, rawInput, rawToolUseResult json.RawMessage) string {
	if s.items == nil {
		s.items = make(map[string]*TaskChecklistItem)
	}
	switch strings.ToLower(strings.TrimSpace(toolLower)) {
	case "taskcreate":
		var in struct {
			Subject string `json:"subject"`
			Status  string `json:"status"`
		}
		_ = json.Unmarshal(rawInput, &in)
		var res struct {
			Task *struct {
				ID      string `json:"id"`
				Subject string `json:"subject"`
				Status  string `json:"status"`
			} `json:"task"`
		}
		_ = json.Unmarshal(rawToolUseResult, &res)
		id, subj, st := "", in.Subject, in.Status
		if res.Task != nil {
			id = res.Task.ID
			if res.Task.Subject != "" {
				subj = res.Task.Subject
			}
			if res.Task.Status != "" {
				st = res.Task.Status
			}
		}
		if strings.TrimSpace(subj) != "" {
			s.upsert(id, subj, st)
		}
	case "taskupdate":
		var in struct {
			TaskID  string `json:"taskId"`
			Subject string `json:"subject"`
			Status  string `json:"status"`
		}
		if json.Unmarshal(rawInput, &in) == nil && strings.TrimSpace(in.TaskID) != "" {
			s.upsert(in.TaskID, in.Subject, in.Status)
		}
	case "tasklist":
		var res struct {
			Tasks []struct {
				ID      string `json:"id"`
				Subject string `json:"subject"`
				Status  string `json:"status"`
			} `json:"tasks"`
		}
		if json.Unmarshal(rawToolUseResult, &res) == nil && len(res.Tasks) > 0 {
			for _, t := range res.Tasks {
				s.upsert(t.ID, t.Subject, t.Status)
			}
		}
	}

	var b strings.Builder
	for _, id := range s.order {
		item := s.items[id]
		if item == nil {
			continue
		}
		lbl := strings.TrimSpace(item.Subject)
		if lbl == "" {
			lbl = "Task #" + item.ID
		}
		mark := "[ ]"
		switch item.Status {
		case "completed", "done":
			mark = "[x]"
		case "in_progress":
			mark = "[-]"
		}
		b.WriteString("- ")
		b.WriteString(mark)
		b.WriteByte(' ')
		b.WriteString(lbl)
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}

// IsExternalMCPAuthCandidate reports whether an MCP server entry represents a user-configured
// external MCP server (skipping built-in connectors like `"claude.ai "` and `"kong"`).
func IsExternalMCPAuthCandidate(name, scope string) bool {
	n := strings.TrimSpace(name)
	if n == "" || strings.EqualFold(n, "kong") {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(scope), "claudeai") {
		return false
	}
	if strings.HasPrefix(strings.ToLower(n), "claude.ai ") {
		return false
	}
	return true
}
