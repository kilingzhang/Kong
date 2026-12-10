package protocol

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

var (
	vtControlRE         = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	dangerousRmPrefixRE = regexp.MustCompile(`(?i)^Dangerous rm(?:dir)?\b`)
	dangerousRemovalRE  = regexp.MustCompile(`(?i)\bdangerous removal\b`)
)

// CanUseToolRequest decodes a `can_use_tool` control_request payload from Claude CLI.
type CanUseToolRequest struct {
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
	// AutoModeUnchecked marks an ask for a call that auto mode could not safety-check
	// (SDK 0.3.341+, Claude Code 2.1.339+). It was not judged unsafe, and an allow
	// covers this one call only.
	AutoModeUnchecked bool `json:"auto_mode_unchecked,omitempty"`
}

// AllowCoversSingleCall reports whether an allow must stay scoped to this one call, so
// the host must not offer or send a standing permission rule with it.
func (p CanUseToolRequest) AllowCoversSingleCall() bool {
	return p.SuppressAlwaysAllowRule || p.AutoModeUnchecked
}

// EffectiveDecisionReason returns the sanitized decision_reason / decisionReason string.
func (p CanUseToolRequest) EffectiveDecisionReason() string {
	raw := strings.TrimSpace(p.DecisionReason)
	if raw == "" {
		raw = strings.TrimSpace(p.DecisionReasonCamel)
	}
	return strings.TrimSpace(vtControlRE.ReplaceAllString(raw, ""))
}

// EffectiveSuggestions returns permission_suggestions or falls back to suggestions.
func (p CanUseToolRequest) EffectiveSuggestions() []map[string]any {
	if len(p.PermissionSuggestions) > 0 {
		return p.PermissionSuggestions
	}
	return p.Suggestions
}

// PermissionDecision represents a user's or host's decision for a tool permission prompt.
type PermissionDecision struct {
	Action     string
	GrantScope string
	Answers    map[string][]string
}

// SingleCall narrows an allow to this one call: a session-scoped action or grant becomes a
// plain accept, so the response cannot carry a standing permission rule.
func (d PermissionDecision) SingleCall() PermissionDecision {
	action := strings.ToLower(strings.TrimSpace(d.Action))
	switch action {
	case "acceptforsession", "accept_for_session", "allow_session":
		action = "accept"
	}
	return PermissionDecision{Action: action, Answers: d.Answers}
}

// IsDangerousRemovalDecisionReason checks if the CLI flagged a dangerous rm/rmdir command.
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

// BuildPermissionResponse converts a PermissionDecision into Claude Code's PermissionResult
// wire payload, supporting session-scoped rules, feedback/reason messages, and cancel interrupts.
func BuildPermissionResponse(
	toolName string,
	toolUseID string,
	updatedInput map[string]any,
	suggestions []map[string]any,
	dec PermissionDecision,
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
		resp["updatedPermissions"] = ToSessionPermissionUpdates(toolName, suggestions)
	}
	return resp
}

// ToSessionPermissionUpdates converts tool permission suggestions into session-scoped updates.
func ToSessionPermissionUpdates(toolName string, suggestions []map[string]any) []map[string]any {
	return ToSessionPermissionUpdatesFiltered(toolName, suggestions, false)
}

// ToSessionPermissionUpdatesFiltered converts permission suggestions into session-scoped updates,
// optionally stripping `setMode` suggestions so persistent permission modes remain unchanged.
func ToSessionPermissionUpdatesFiltered(toolName string, suggestions []map[string]any, stripSetMode bool) []map[string]any {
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

// ExtractStructuredPatchDiff formats unified diff hunks from `tool_use_result.structuredPatch`.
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

// AskUserQuestionOption represents one selectable option in AskUserQuestion.
type AskUserQuestionOption struct {
	Label       string
	Description string
	Preview     string
}

// AskUserQuestion represents a decoded prompt item from Claude's AskUserQuestion tool.
type AskUserQuestion struct {
	ID            string
	Header        string
	Question      string
	IsMultiSelect bool
	Options       []AskUserQuestionOption
}

// ParseAskUserQuestions decodes Claude's AskUserQuestion tool input, keying questions by
// exact question text and preserving option previews.
func ParseAskUserQuestions(rawInput json.RawMessage) []AskUserQuestion {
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
	out := make([]AskUserQuestion, 0, len(parsed.Questions))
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
		opts := make([]AskUserQuestionOption, 0, len(q.Options))
		for _, o := range q.Options {
			label := strings.TrimSpace(o.Label)
			if label == "" {
				continue
			}
			desc := o.Description
			if strings.TrimSpace(desc) == "" {
				desc = label
			}
			opts = append(opts, AskUserQuestionOption{
				Label:       label,
				Description: desc,
				Preview:     o.Preview,
			})
		}
		out = append(out, AskUserQuestion{
			ID:            id,
			Header:        header,
			Question:      questionText,
			IsMultiSelect: q.MultiSelect,
			Options:       opts,
		})
	}
	return out
}

// DetectGitPushRepoHooks inspects a shell command for `git push` (without `--no-verify`)
// and returns active hook names (such as "pre-push") configured for cwd.
func DetectGitPushRepoHooks(cwd, command string) []string {
	cmd := strings.TrimSpace(command)
	if cwd == "" || cmd == "" || !CommandInvokesGitPush(cmd) {
		return nil
	}
	gitDir := ResolveGitCommonDir(cwd)
	if gitDir == "" {
		return nil
	}
	hooksDir := ResolveGitHooksDir(cwd, gitDir)
	if hooksDir == "" {
		return nil
	}
	hookPath := filepath.Join(hooksDir, "pre-push")
	info, err := os.Stat(hookPath)
	if err != nil || info.IsDir() {
		return nil
	}
	if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
		return nil
	}
	return []string{"pre-push"}
}

// CommandInvokesGitPush reports whether a shell command invokes `git push` without `--no-verify`, `-n`, or `--dry-run`.
func CommandInvokesGitPush(cmd string) bool {
	tokens := strings.Fields(cmd)
	for i := 0; i < len(tokens); i++ {
		tok := strings.Trim(tokens[i], "\"'")
		base := strings.ToLower(filepath.Base(tok))
		if base != "git" && base != "git.exe" {
			continue
		}
		subIdx := i + 1
		for subIdx < len(tokens) && strings.HasPrefix(tokens[subIdx], "-") {
			flag := tokens[subIdx]
			if flag == "-C" || flag == "-c" || flag == "--git-dir" || flag == "--work-tree" {
				subIdx += 2
			} else {
				subIdx++
			}
		}
		if subIdx >= len(tokens) || tokens[subIdx] != "push" {
			continue
		}
		noVerify := false
		for j := subIdx + 1; j < len(tokens); j++ {
			arg := tokens[j]
			if arg == "&&" || arg == "||" || arg == ";" || arg == "|" {
				break
			}
			if arg == "--no-verify" || arg == "-n" || arg == "--dry-run" {
				noVerify = true
				break
			}
		}
		if !noVerify {
			return true
		}
	}
	return false
}

// ResolveGitCommonDir walks upward from cwd to locate the repository `.git` directory or shared commondir.
func ResolveGitCommonDir(cwd string) string {
	dir := filepath.Clean(strings.TrimSpace(cwd))
	for dir != "" && dir != filepath.Dir(dir) {
		dotGit := filepath.Join(dir, ".git")
		info, err := os.Stat(dotGit)
		if err == nil {
			if info.IsDir() {
				return dotGit
			}
			raw, rErr := os.ReadFile(dotGit)
			if rErr == nil {
				line := strings.TrimSpace(string(raw))
				if strings.HasPrefix(line, "gitdir:") {
					target := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
					if !filepath.IsAbs(target) {
						target = filepath.Join(dir, target)
					}
					target = filepath.Clean(target)
					if commonRaw, cErr := os.ReadFile(filepath.Join(target, "commondir")); cErr == nil {
						rel := strings.TrimSpace(string(commonRaw))
						if rel != "" {
							if !filepath.IsAbs(rel) {
								return filepath.Clean(filepath.Join(target, rel))
							}
							return filepath.Clean(rel)
						}
					}
					return target
				}
			}
		}
		dir = filepath.Dir(dir)
	}
	return ""
}

// ResolveGitHooksDir returns the effective git hooks directory, respecting `[core] hooksPath`.
func ResolveGitHooksDir(cwd, gitDir string) string {
	cfgPath := filepath.Join(gitDir, "config")
	if raw, err := os.ReadFile(cfgPath); err == nil {
		inCore := false
		for _, ln := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(ln)
			if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
				inCore = strings.EqualFold(trimmed, "[core]")
				continue
			}
			if !inCore {
				continue
			}
			k, v, ok := strings.Cut(trimmed, "=")
			if ok && strings.EqualFold(strings.TrimSpace(k), "hooksPath") {
				hp := strings.Trim(strings.TrimSpace(v), "\"'")
				if hp != "" {
					if !filepath.IsAbs(hp) {
						return filepath.Clean(filepath.Join(cwd, hp))
					}
					return filepath.Clean(hp)
				}
			}
		}
	}
	return filepath.Join(gitDir, "hooks")
}
