//go:build !ios && !android

package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentsvc"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

// claudeGroupWatchScript mirrors T3 Code's CLAUDE_GROUP_WATCH_SCRIPT:
// a parent-owned pipe on fd 3 triggers process-group teardown (SIGTERM -> 5s -> SIGKILL) if
// kongd crashes or closes the pipe, preventing orphaned Claude/MCP child trees.
const claudeGroupWatchScript = `{ trap '' TERM; read -r _ <&3; kill -TERM 0; sleep 5; kill -KILL 0; } </dev/null >/dev/null 2>&1 &
cd -P -- "$1" || exit 125
shift
exec "$@" 3<&-`

// SpawnProcessGroup starts Claude in its own Unix process group (Setpgid: true) with a
// parent-death watchdog pipe (matching T3 Code's spawnClaudeProcessGroup) and returns a
// Kill function that tears down the full process tree (SIGTERM -> SIGKILL on -pgid).
func SpawnProcessGroup(_ context.Context, spec LaunchSpec) (ProcessPipes, error) {
	useWatchdog := runtime.GOOS != "windows"
	if useWatchdog {
		if _, err := os.Stat("/bin/sh"); err != nil {
			useWatchdog = false
		}
	}

	var (
		cmd        *exec.Cmd
		watchRead  *os.File
		watchWrite *os.File
	)
	if useWatchdog {
		var err error
		watchRead, watchWrite, err = os.Pipe()
		if err != nil {
			useWatchdog = false
		} else {
			cwd := strings.TrimSpace(spec.Dir)
			if cwd == "" {
				cwd = "."
			} else if !strings.HasPrefix(cwd, "/") && !strings.HasPrefix(cwd, "./") && !strings.HasPrefix(cwd, "../") {
				cwd = "./" + cwd
			}
			shArgs := make([]string, 0, len(spec.Args)+4)
			shArgs = append(shArgs, "-c", claudeGroupWatchScript, "kong-claude", cwd, spec.ExecutablePath)
			shArgs = append(shArgs, spec.Args...)
			cmd = exec.Command("/bin/sh", shArgs...)
			cmd.ExtraFiles = []*os.File{watchRead} // fd 3 in child
		}
	}
	if !useWatchdog {
		cmd = exec.Command(spec.ExecutablePath, spec.Args...)
		if strings.TrimSpace(spec.Dir) != "" {
			cmd.Dir = spec.Dir
		}
	}
	cmd.Env = spec.Env
	setProcessGroup(cmd)

	closeWatchPipes := func() {
		if watchRead != nil {
			_ = watchRead.Close()
			watchRead = nil
		}
		if watchWrite != nil {
			_ = watchWrite.Close()
			watchWrite = nil
		}
	}

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		closeWatchPipes()
		return ProcessPipes{}, err
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdinPipe.Close()
		closeWatchPipes()
		return ProcessPipes{}, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		closeWatchPipes()
		return ProcessPipes{}, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		_ = stderrPipe.Close()
		closeWatchPipes()
		return ProcessPipes{}, err
	}
	// Close child's read end in the parent so only the watchdog subshell holds fd 3 open.
	if watchRead != nil {
		_ = watchRead.Close()
		watchRead = nil
	}

	pid := cmd.Process.Pid
	var killOnce sync.Once
	killGroup := func() error {
		killOnce.Do(func() {
			if watchWrite != nil {
				_ = watchWrite.Close()
				watchWrite = nil
			}
			KillProcessGroupTree(pid)
		})
		return nil
	}
	waitFn := func() error {
		err := cmd.Wait()
		if watchWrite != nil {
			_ = watchWrite.Close()
			watchWrite = nil
		}
		return err
	}

	return ProcessPipes{
		PID:    pid,
		Stdin:  stdinPipe,
		Stdout: stdoutPipe,
		Stderr: stderrPipe,
		Wait:   waitFn,
		Kill:   killGroup,
	}, nil
}

type controlRequestEnvelope struct {
	Type      string          `json:"type"`
	RequestID string          `json:"request_id"`
	Request   json.RawMessage `json:"request"`
}

type controlResponsePayload struct {
	Subtype   string          `json:"subtype"` // "success" | "error"
	RequestID string          `json:"request_id"`
	Response  json.RawMessage `json:"response,omitempty"`
	Error     string          `json:"error,omitempty"`
}

type controlResponseEnvelope struct {
	Type     string                 `json:"type"`
	Response controlResponsePayload `json:"response"`
}

type canUseToolPayload struct {
	Subtype                 string           `json:"subtype"`
	ToolName                string           `json:"tool_name"`
	Input                   json.RawMessage  `json:"input"`
	ToolUseID               string           `json:"tool_use_id,omitempty"`
	DecisionReason          string           `json:"decision_reason,omitempty"`
	DecisionReasonCamel     string           `json:"decisionReason,omitempty"`
	MatchedAskRule          json.RawMessage  `json:"matched_ask_rule,omitempty"`
	PermissionSuggestions   []map[string]any `json:"permission_suggestions,omitempty"`
	Suggestions             []map[string]any `json:"suggestions,omitempty"`
	Title                   string           `json:"title,omitempty"`
	Description             string           `json:"description,omitempty"`
	SuppressAlwaysAllowRule bool             `json:"suppress_always_allow_rule,omitempty"`
}

func (p canUseToolPayload) effectiveDecisionReason() string {
	raw := strings.TrimSpace(p.DecisionReason)
	if raw == "" {
		raw = strings.TrimSpace(p.DecisionReasonCamel)
	}
	return strings.TrimSpace(vtControlRE.ReplaceAllString(raw, ""))
}

func (p canUseToolPayload) effectiveSuggestions() []map[string]any {
	if len(p.PermissionSuggestions) > 0 {
		return p.PermissionSuggestions
	}
	return p.Suggestions
}

// IsDangerousRemovalDecisionReason matches T3 Code's dangerous-rm safety guard in bypassPermissions mode.
func IsDangerousRemovalDecisionReason(reason string) bool {
	clean := strings.TrimSpace(vtControlRE.ReplaceAllString(reason, ""))
	if clean == "" {
		return false
	}
	return dangerousRmPrefixRE.MatchString(clean) ||
		dangerousRemovalRE.MatchString(clean) ||
		clean == "This shell -c script runs rm and could not be checked" ||
		clean == "A permission rule denies a command in this shell -c script"
}

// ParseExitPlanMode extracts the proposed plan markdown from Claude's ExitPlanMode tool input.
func ParseExitPlanMode(rawInput json.RawMessage) string {
	var parsed struct {
		Plan     string `json:"plan"`
		Markdown string `json:"markdown"`
		Content  string `json:"content"`
	}
	if json.Unmarshal(rawInput, &parsed) != nil {
		return ""
	}
	for _, s := range []string{parsed.Plan, parsed.Markdown, parsed.Content} {
		if t := strings.TrimSpace(s); t != "" {
			return t
		}
	}
	return ""
}

// BuildPermissionResponse converts a Kong RequestDecision into Claude Code's PermissionResult wire response,
// supporting acceptForSession updatedPermissions, decisionClassification, feedback, and cancel interrupt.
func BuildPermissionResponse(
	toolName string,
	toolUseID string,
	updatedInput map[string]any,
	suggestions []map[string]any,
	dec agentsvc.RequestDecision,
) map[string]any {
	action := strings.ToLower(strings.TrimSpace(dec.Action))
	scope := strings.ToLower(strings.TrimSpace(dec.GrantScope))
	acceptForSession := action == "acceptforsession" || action == "accept_for_session" || action == "allow_session" ||
		(scope == "session" && (action == "" || action == "accept" || action == "allow" || action == "approve"))

	if action == "deny" || action == "decline" || action == "reject" || action == "cancel" {
		feedback := ""
		if vals := dec.Answers["feedback"]; len(vals) > 0 {
			feedback = strings.TrimSpace(strings.Join(vals, "\n"))
		} else if vals := dec.Answers["reason"]; len(vals) > 0 {
			feedback = strings.TrimSpace(strings.Join(vals, "\n"))
		}
		msg := "User declined tool execution."
		if feedback != "" {
			msg = "The user declined this tool call and said:\n" + feedback
		} else if action == "cancel" {
			msg = "User cancelled tool execution."
		}
		resp := map[string]any{
			"behavior":               "deny",
			"message":                msg,
			"decisionClassification": "user_reject",
		}
		if toolUseID != "" {
			resp["toolUseID"] = toolUseID
		}
		if action == "cancel" {
			resp["interrupt"] = true
		}
		return resp
	}

	classification := "user_temporary"
	if acceptForSession {
		classification = "user_permanent"
	}
	resp := map[string]any{
		"behavior":               "allow",
		"updatedInput":           updatedInput,
		"decisionClassification": classification,
	}
	if toolUseID != "" {
		resp["toolUseID"] = toolUseID
	}
	if acceptForSession {
		resp["updatedPermissions"] = toSessionPermissionUpdates(toolName, suggestions)
	}
	return resp
}

func toSessionPermissionUpdates(toolName string, suggestions []map[string]any) []map[string]any {
	return toSessionPermissionUpdatesFiltered(toolName, suggestions, false)
}

func toSessionPermissionUpdatesFiltered(toolName string, suggestions []map[string]any, stripSetMode bool) []map[string]any {
	if len(suggestions) > 0 {
		out := make([]map[string]any, 0, len(suggestions))
		for _, sug := range suggestions {
			if stripSetMode {
				if t, ok := sug["type"].(string); ok && strings.EqualFold(strings.TrimSpace(t), "setMode") {
					continue
				}
			}
			cp := make(map[string]any, len(sug)+1)
			for k, v := range sug {
				cp[k] = v
			}
			cp["destination"] = "session"
			out = append(out, cp)
		}
		if len(out) > 0 {
			return out
		}
	}
	return []map[string]any{
		{
			"type":        "addRules",
			"rules":       []map[string]any{{"toolName": toolName}},
			"behavior":    "allow",
			"destination": "session",
		},
	}
}

// ExtractStructuredPatchDiff formats unified diff hunks from Claude's `tool_use_result.structuredPatch`.
func ExtractStructuredPatchDiff(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var doc struct {
		FilePath        string `json:"filePath"`
		StructuredPatch []struct {
			OldStart int      `json:"oldStart"`
			OldLines int      `json:"oldLines"`
			NewStart int      `json:"newStart"`
			NewLines int      `json:"newLines"`
			Lines    []string `json:"lines"`
		} `json:"structuredPatch"`
	}
	if json.Unmarshal(raw, &doc) != nil || len(doc.StructuredPatch) == 0 {
		return ""
	}
	var b strings.Builder
	for _, h := range doc.StructuredPatch {
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", h.OldStart, h.OldLines, h.NewStart, h.NewLines)
		for _, l := range h.Lines {
			b.WriteString(l)
			b.WriteByte('\n')
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// ParseToolResultNonExecutionKind extracts `tool_result_meta.non_execution_kind` (e.g. "user-rejected").
func ParseToolResultNonExecutionKind(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var doc struct {
		NonExecutionKind string `json:"non_execution_kind"`
	}
	if json.Unmarshal(raw, &doc) == nil {
		return strings.TrimSpace(doc.NonExecutionKind)
	}
	return ""
}

func extractFileChangesFromClaudeTool(toolName string, rawInput json.RawMessage) []agentsvc.FileChangeMeta {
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
	return []agentsvc.FileChangeMeta{{
		Path:      target,
		Kind:      kind,
		Additions: additions,
		Deletions: deletions,
	}}
}

func extractTodosMarkdown(rawInput json.RawMessage) string {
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

type settingsReadback struct {
	Effective struct {
		Model                 string `json:"model,omitempty"`
		EffortLevel           string `json:"effortLevel,omitempty"`
		ShowThinkingSummaries *bool  `json:"showThinkingSummaries,omitempty"`
	} `json:"effective"`
}

// SettingsReadbackMismatchError reports that `get_settings` readback after a hot-switch
// contradicted the requested model or effort level.
type SettingsReadbackMismatchError struct {
	Field    string
	Expected string
	Actual   string
}

func (e *SettingsReadbackMismatchError) Error() string {
	return fmt.Sprintf("claude get_settings readback mismatch for %s: expected %q, got %q", e.Field, e.Expected, e.Actual)
}

func isUnsupportedControlSubtypeErr(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "unsupported control request subtype") ||
		strings.Contains(lower, "unknown control request") ||
		strings.Contains(lower, "method not found")
}

func readBoundedNDJSONLine(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var buf []byte
	for {
		frag, isPrefix, err := r.ReadLine()
		if len(frag) > 0 {
			if len(buf)+len(frag) > maxBytes {
				return nil, errors.New("claude stream-json line exceeded 16 MiB limit")
			}
			buf = append(buf, frag...)
		}
		if !isPrefix || err != nil {
			return buf, err
		}
	}
}

type ringTailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func newRingTailBuffer(maxBytes int) *ringTailBuffer {
	if maxBytes <= 0 {
		maxBytes = 8192
	}
	return &ringTailBuffer{max: maxBytes}
}

func (b *ringTailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		b.buf = append([]byte(nil), b.buf[len(b.buf)-b.max:]...)
	}
	return len(p), nil
}

func (b *ringTailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.buf))
}

func formatBearerHeader(token string) string {
	t := strings.TrimSpace(token)
	if t == "" {
		return ""
	}
	if len(t) >= 7 && strings.EqualFold(t[:7], "Bearer ") {
		return t
	}
	return "Bearer " + t
}

// ParseAskUserQuestions decodes Claude's AskUserQuestion tool input into Kong PendingQuestions.
// Aligns with T3 Code claudeUserInputQuestions: keys questions by exact question text (matching
// Claude's updatedInput.answers Record<questionText, answer>) and preserves option.preview.
func ParseAskUserQuestions(rawInput json.RawMessage) []agentsvc.PendingQuestion {
	var parsed struct {
		Questions []struct {
			ID          string `json:"id"`
			Header      string `json:"header"`
			Question    string `json:"question"`
			MultiSelect bool   `json:"multiSelect"`
			Options     []struct {
				Label       string `json:"label"`
				Description string `json:"description"`
				Preview     string `json:"preview"`
			} `json:"options"`
		} `json:"questions"`
	}
	if json.Unmarshal(rawInput, &parsed) != nil {
		return nil
	}
	out := make([]agentsvc.PendingQuestion, 0, len(parsed.Questions))
	for i, q := range parsed.Questions {
		questionText := strings.TrimSpace(q.Question)
		if questionText == "" {
			continue
		}
		id := strings.TrimSpace(q.ID)
		if id == "" {
			id = questionText
		}
		header := strings.TrimSpace(q.Header)
		if header == "" {
			header = "Question " + strconv.Itoa(i+1)
		}
		opts := make([]agentsvc.PendingQuestionOption, 0, len(q.Options))
		for _, o := range q.Options {
			label := strings.TrimSpace(o.Label)
			if label == "" {
				continue
			}
			desc := o.Description
			if strings.TrimSpace(desc) == "" {
				desc = label
			}
			opts = append(opts, agentsvc.PendingQuestionOption{
				Label:       label,
				Description: desc,
				Preview:     o.Preview,
			})
		}
		out = append(out, agentsvc.PendingQuestion{
			ID:            id,
			Header:        header,
			Question:      questionText,
			IsMultiSelect: q.MultiSelect,
			Options:       opts,
		})
	}
	return out
}
