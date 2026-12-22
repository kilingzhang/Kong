package agentproto

import (
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

// ApprovalRiskLevel classifies the reversibility and impact of a pending approval request.
type ApprovalRiskLevel string

const (
	ApprovalRiskLow    ApprovalRiskLevel = "low"
	ApprovalRiskMedium ApprovalRiskLevel = "medium"
	ApprovalRiskHigh   ApprovalRiskLevel = "high"
)

// Structured risk reason codes carried in PendingRequestSummary.RiskReason.
const (
	RiskReasonReadOnly            = "read_only"
	RiskReasonLocalBuildTest      = "local_build_test"
	RiskReasonFileWrite           = "file_write"
	RiskReasonLocalCommand        = "local_command"
	RiskReasonDestructiveCommand  = "destructive_command"
	RiskReasonExternalPublish     = "external_publish"
	RiskReasonPrivilegeEscalation = "privilege_escalation"
	RiskReasonUserInput           = "user_input"
	RiskReasonConfirmTool         = "confirm_tool"
)

// Semantic urgency tiers stored in SessionTriageState.Tier.
const (
	TriageTierDecision = "decision"
	TriageTierReview   = "review"
	TriageTierFYI      = "fyi"
)

// ProjectApprovalRule represents a project-scoped remembered auto-approve rule.
type ProjectApprovalRule struct {
	ID        string             `json:"id"`
	Kind      PendingRequestKind `json:"kind"`
	Pattern   string             `json:"pattern"`
	Label     string             `json:"label,omitempty"`
	CreatedAt int64              `json:"created_at"`
}

// PendingRequestSummary carries a compact, runtime-only summary of a session's
// earliest open PendingRequest for index-backed triage cards without hydrating.
type PendingRequestSummary struct {
	ID              string             `json:"id"`
	Kind            PendingRequestKind `json:"kind"`
	Command         string             `json:"command,omitempty"`
	Reason          string             `json:"reason,omitempty"`
	ToolName        string             `json:"tool_name,omitempty"`
	ToolNamespace   string             `json:"tool_namespace,omitempty"`
	TargetPath      string             `json:"target_path,omitempty"`
	Cwd             string             `json:"cwd,omitempty"`
	RiskLevel       ApprovalRiskLevel  `json:"risk_level,omitempty"`
	RiskReason      string             `json:"risk_reason,omitempty"`
	RulePattern     string             `json:"rule_pattern,omitempty"`
	CanRememberRule bool               `json:"can_remember_rule,omitempty"`
	CanQuickApprove bool               `json:"can_quick_approve,omitempty"`
}

// SessionTriageState stores precomputed post-turn urgency, summary, and diff stats.
type SessionTriageState struct {
	Tier            string            `json:"tier,omitempty"` // "decision" | "review" | "fyi"
	Summary         string            `json:"summary,omitempty"`
	SummaryMarkdown string            `json:"summary_markdown,omitempty"` // Markdown source of the latest reply; empty when Summary is not a reply digest
	ChangedFiles    int               `json:"changed_files,omitempty"`
	AddedLines      int               `json:"added_lines,omitempty"`
	DeletedLines    int               `json:"deleted_lines,omitempty"`
	TestStatus      string            `json:"test_status,omitempty"` // "" | "passed" | "failed"
	PlanReady       bool              `json:"plan_ready,omitempty"`
	Source          string            `json:"source,omitempty"`      // "heuristic" | "systemone"
	TurnID          string            `json:"turn_id,omitempty"`
	UpdatedAtMs     int64             `json:"updated_at_ms,omitempty"`
}

// CloneProjectApprovalRules returns a shallow slice copy of rules (elements are value structs).
func CloneProjectApprovalRules(rules []ProjectApprovalRule) []ProjectApprovalRule {
	if len(rules) == 0 {
		return nil
	}
	return slices.Clone(rules)
}

// ClonePendingRequestSummary returns a copy of s or nil.
func ClonePendingRequestSummary(s *PendingRequestSummary) *PendingRequestSummary {
	if s == nil {
		return nil
	}
	cp := *s
	return &cp
}

// CloneSessionTriageState returns a deep copy of st or nil.
func CloneSessionTriageState(st *SessionTriageState) *SessionTriageState {
	if st == nil {
		return nil
	}
	cp := *st
	return &cp
}

func truncateUTF8Runes(raw string, maxRunes int) string {
	trimmed := strings.TrimSpace(raw)
	if maxRunes <= 0 || utf8.RuneCountInString(trimmed) <= maxRunes {
		return trimmed
	}
	var b strings.Builder
	n := 0
	for _, r := range trimmed {
		if n >= maxRunes {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

// ProjectTriageForWire returns a bounded wire-safe copy of st.
func ProjectTriageForWire(st *SessionTriageState) *SessionTriageState {
	if st == nil {
		return nil
	}
	cp := CloneSessionTriageState(st)
	if len(cp.Summary) > 360 {
		cp.Summary = TruncateWireUTF8Bytes(cp.Summary, 360)
	}
	if len(cp.SummaryMarkdown) > previewMarkdownWireMaxBytes {
		cp.SummaryMarkdown = TruncateWireUTF8Bytes(cp.SummaryMarkdown, previewMarkdownWireMaxBytes)
	}
	return cp
}

// ProjectPendingSummaryForWire returns a bounded wire-safe copy of sum.
func ProjectPendingSummaryForWire(sum *PendingRequestSummary) *PendingRequestSummary {
	if sum == nil {
		return nil
	}
	cp := *sum
	if len(cp.Command) > 240 {
		cp.Command = TruncateWireUTF8Bytes(cp.Command, 240)
	}
	if len(cp.Reason) > 240 {
		cp.Reason = TruncateWireUTF8Bytes(cp.Reason, 240)
	}
	if len(cp.TargetPath) > 200 {
		cp.TargetPath = TruncateWireUTF8Bytes(cp.TargetPath, 200)
	}
	if len(cp.Cwd) > 160 {
		cp.Cwd = TruncateWireUTF8Bytes(cp.Cwd, 160)
	}
	return &cp
}

// ClassifyApprovalRisk evaluates risk level, structured reason code, reusable rule pattern,
// and whether the request may be remembered as a project-level allowlist rule.
func ClassifyApprovalRisk(req PendingRequest) (level ApprovalRiskLevel, reasonCode, rulePattern string, canRemember bool) {
	switch req.Kind {
	case PendingRequestUserInput:
		return ApprovalRiskMedium, RiskReasonUserInput, "", false
	case PendingRequestPermissions:
		return ApprovalRiskHigh, RiskReasonPrivilegeEscalation, "", false
	case PendingRequestMcpElicitation:
		if len(req.ElicitationFields) > 0 {
			return ApprovalRiskMedium, RiskReasonUserInput, "", false
		}
		return classifyToolApprovalRisk(req)
	case PendingRequestFileChange:
		return ApprovalRiskMedium, RiskReasonFileWrite, "file_change:workspace", true
	case PendingRequestCommandExecution:
		return classifyCommandApprovalRisk(req.Command)
	default:
		if strings.EqualFold(strings.TrimSpace(req.ToolNamespace), "kong-ctrlmcp") {
			return ApprovalRiskHigh, RiskReasonConfirmTool, "", false
		}
		return classifyToolApprovalRisk(req)
	}
}

func classifyToolApprovalRisk(req PendingRequest) (ApprovalRiskLevel, string, string, bool) {
	if strings.EqualFold(strings.TrimSpace(req.ToolNamespace), "kong-ctrlmcp") {
		return ApprovalRiskHigh, RiskReasonConfirmTool, "", false
	}
	tool := strings.TrimSpace(req.ToolName)
	srv := strings.TrimSpace(req.ServerName)
	if tool == "" {
		return ApprovalRiskMedium, RiskReasonLocalCommand, "", false
	}
	lowTool := strings.ToLower(tool)
	pattern := "tool:" + lowTool
	if srv != "" {
		pattern = "tool:" + strings.ToLower(srv) + "/" + lowTool
	}
	for _, hint := range []string{"list", "read", "search", "status", "get", "inspect", "view"} {
		if strings.Contains(lowTool, hint) {
			return ApprovalRiskLow, RiskReasonReadOnly, pattern, true
		}
	}
	for _, highHint := range []string{"delete", "drop", "publish", "deploy", "destroy", "wipe"} {
		if strings.Contains(lowTool, highHint) {
			return ApprovalRiskHigh, RiskReasonDestructiveCommand, "", false
		}
	}
	return ApprovalRiskMedium, RiskReasonLocalCommand, pattern, true
}

func classifyCommandApprovalRisk(rawCommand string) (ApprovalRiskLevel, string, string, bool) {
	normalized := strings.Join(strings.Fields(strings.TrimSpace(rawCommand)), " ")
	if normalized == "" {
		return ApprovalRiskMedium, RiskReasonLocalCommand, "", false
	}
	low := strings.ToLower(normalized)

	for _, pat := range []string{
		"publish-release", "npm publish", "pnpm publish", "yarn publish",
		"twine upload", "cargo publish", "gh release", "docker push",
	} {
		if strings.Contains(low, pat) {
			return ApprovalRiskHigh, RiskReasonExternalPublish, "", false
		}
	}
	if strings.Contains(low, "git push") && (strings.Contains(low, "--force") || strings.Contains(low, " -f") || strings.Contains(low, "--delete")) {
		return ApprovalRiskHigh, RiskReasonDestructiveCommand, "", false
	}
	for _, pat := range []string{
		"rm -rf", "rm -fr", "rm -r ", "git reset --hard", "git clean -f",
		"drop table", "drop database", "truncate table", "mkfs", "dd if=",
		"chmod 777", "launchctl ", "kill -9", "pkill ", "| sh", "| bash", "| zsh",
		"kubectl delete", "terraform destroy",
	} {
		if strings.Contains(low, pat) {
			return ApprovalRiskHigh, RiskReasonDestructiveCommand, "", false
		}
	}
	if strings.HasPrefix(low, "sudo ") || strings.Contains(low, " sudo ") {
		return ApprovalRiskHigh, RiskReasonPrivilegeEscalation, "", false
	}

	prefix, hasShellChain, isArbitraryEval := extractCommandRulePrefix(normalized)
	// A line break separates commands as much as a semicolon does.
	hasShellChain = hasShellChain || strings.ContainsAny(strings.TrimSpace(rawCommand), "\r\n")
	if hasShellChain || isArbitraryEval {
		return ApprovalRiskMedium, RiskReasonLocalCommand, "", false
	}
	if prefix == "" {
		return ApprovalRiskMedium, RiskReasonLocalCommand, "", false
	}
	rulePattern := "cmd:" + strings.ToLower(prefix)
	lowPrefix := strings.ToLower(prefix)

	for _, ro := range []string{
		"ls", "cat", "head", "tail", "grep", "rg", "find", "fd",
		"pwd", "which", "wc", "stat", "du", "basename", "dirname", "realpath",
		"git status", "git diff", "git log", "git branch", "git show", "git ls-files", "git rev-parse",
		"jq", "echo",
	} {
		if lowPrefix == ro || strings.HasPrefix(lowPrefix, ro+" ") {
			if !readOnlyInvocation(normalized, ro) {
				return ApprovalRiskMedium, RiskReasonLocalCommand, "", false
			}
			return ApprovalRiskLow, RiskReasonReadOnly, rulePattern, true
		}
	}

	for _, bt := range []string{
		"go test", "go vet", "go build", "go run", "go tool mygo",
		"swift test", "swift build", "npm test", "npm run", "pnpm test", "pnpm run",
		"yarn test", "pytest", "cargo test", "cargo check", "codesign", "xcodebuild",
		"./script/archlint", "./script/test.sh", "script/archlint", "script/test.sh",
	} {
		if lowPrefix == bt || strings.HasPrefix(lowPrefix, bt+" ") {
			return ApprovalRiskLow, RiskReasonLocalBuildTest, rulePattern, true
		}
	}
	return ApprovalRiskMedium, RiskReasonLocalCommand, rulePattern, true
}

// readOnlyInvocation reports whether a command that reads by its name also
// only reads the way it is called: a variable set before it can make it run
// something else, and a few of them have flags that write or run.
func readOnlyInvocation(normalized, command string) bool {
	tokens := strings.Fields(normalized)
	if len(tokens) == 0 || tokens[0] == "env" || strings.Contains(tokens[0], "=") {
		return false
	}
	if dir, _ := path.Split(tokens[0]); dir != "" && !slices.Contains(systemCommandDirs, dir) {
		// A file called ls can be anything.
		return false
	}
	var flags []string
	switch command {
	case "find":
		flags = []string{"-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fprint0", "-fprintf", "-fls"}
	case "fd":
		flags = []string{"-x", "-X", "--exec", "--exec-batch"}
	case "rg":
		flags = []string{"--pre"}
	case "git branch":
		flags = []string{"-d", "-D", "-m", "-M", "-c", "-C", "-f", "-u", "--delete", "--move", "--copy", "--force", "--set-upstream-to", "--unset-upstream", "--edit-description"}
	case "git diff", "git log", "git show":
		flags = []string{"--output", "--ext-diff"}
	}
	for _, tok := range tokens[1:] {
		name, _, _ := strings.Cut(tok, "=")
		if slices.Contains(flags, name) {
			return false
		}
	}
	if command == "git branch" && !slices.Contains(tokens, "--list") && !slices.Contains(tokens, "-l") {
		// With a name it makes a branch.
		return !slices.ContainsFunc(tokens[2:], func(tok string) bool { return !strings.HasPrefix(tok, "-") })
	}
	return true
}

// systemCommandDirs hold the system's own commands.
var systemCommandDirs = []string{"/bin/", "/usr/bin/", "/usr/local/bin/", "/opt/homebrew/bin/"}

func extractCommandRulePrefix(normalized string) (prefix string, hasShellChain, isArbitraryEval bool) {
	for _, op := range []string{"&", "||", ";", "|", "$(", "`", ">", "<"} {
		if strings.Contains(normalized, op) {
			return "", true, false
		}
	}
	tokens := strings.Fields(normalized)
	i := 0
	for i < len(tokens) {
		tok := tokens[i]
		if tok == "env" {
			i++
			for i < len(tokens) && (tokens[i] == "-u" || strings.HasPrefix(tokens[i], "-")) {
				if tokens[i] == "-u" && i+1 < len(tokens) {
					i += 2
					continue
				}
				i++
			}
			continue
		}
		if strings.Contains(tok, "=") && !strings.HasPrefix(tok, "./") && !strings.HasPrefix(tok, "/") {
			eq := strings.IndexByte(tok, '=')
			if eq > 0 && !strings.ContainsAny(tok[:eq], "/-") {
				i++
				continue
			}
		}
		break
	}
	if i >= len(tokens) {
		return "", false, false
	}
	cmdTok := tokens[i]
	if strings.HasPrefix(cmdTok, "/") {
		cmdTok = filepath.Base(cmdTok)
	}
	lowCmd := strings.ToLower(cmdTok)
	switch lowCmd {
	case "sh", "bash", "zsh", "fish":
		for _, arg := range tokens[i+1:] {
			if arg == "-c" || arg == "-lc" {
				return "", false, true
			}
		}
	case "python", "python3", "node":
		for _, arg := range tokens[i+1:] {
			if arg == "-c" || arg == "-e" {
				return "", false, true
			}
		}
	case "osascript":
		for _, arg := range tokens[i+1:] {
			if arg == "-e" {
				return "", false, true
			}
		}
	}

	out := []string{cmdTok}
	if isMultiSubcommandBinary(lowCmd) && i+1 < len(tokens) {
		next := tokens[i+1]
		if !strings.HasPrefix(next, "-") {
			out = append(out, next)
			if lowCmd == "go" && strings.EqualFold(next, "tool") && i+2 < len(tokens) && !strings.HasPrefix(tokens[i+2], "-") {
				out = append(out, tokens[i+2])
				if strings.EqualFold(tokens[i+2], "mygo") && i+3 < len(tokens) && !strings.HasPrefix(tokens[i+3], "-") {
					out = append(out, tokens[i+3])
				}
			} else if lowCmd == "go" && strings.EqualFold(next, "run") && i+2 < len(tokens) && !strings.HasPrefix(tokens[i+2], "-") {
				out = append(out, tokens[i+2])
			}
		}
	}
	return strings.Join(out, " "), false, false
}

func isMultiSubcommandBinary(lowCmd string) bool {
	switch lowCmd {
	case "git", "go", "swift", "npm", "pnpm", "yarn", "cargo", "docker", "kubectl", "codesign", "xcodebuild", "gh", "kong", "mygo":
		return true
	default:
		return false
	}
}

// MatchesProjectApprovalRule reports whether rule applies cleanly to req while enforcing
// current high-risk and rememberability invariants.
func MatchesProjectApprovalRule(rule ProjectApprovalRule, req PendingRequest) bool {
	if rule.Kind == "" || strings.TrimSpace(rule.Pattern) == "" || rule.Kind != req.Kind {
		return false
	}
	level, _, pattern, canRemember := ClassifyApprovalRisk(req)
	if level == ApprovalRiskHigh || !canRemember || pattern == "" {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(rule.Pattern), strings.TrimSpace(pattern))
}

// PendingRequestIsUserInput reports whether req waits on structured user input
// (such as AskUserQuestion or an MCP elicitation form with fields) rather than a binary approval.
func PendingRequestIsUserInput(req PendingRequest) bool {
	return req.Kind == PendingRequestUserInput ||
		(req.Kind == PendingRequestMcpElicitation && len(req.ElicitationFields) > 0)
}

// PendingSummaryIsUserInput reports whether a compact pending summary waits on user input
// rather than a quick-approvable approval prompt.
func PendingSummaryIsUserInput(sum *PendingRequestSummary) bool {
	return sum != nil && (sum.Kind == PendingRequestUserInput || !sum.CanQuickApprove)
}

// SummarizePendingRequestForIndex converts a full PendingRequest into a bounded index summary.
func SummarizePendingRequestForIndex(req PendingRequest) *PendingRequestSummary {
	if strings.TrimSpace(req.ID) == "" {
		return nil
	}
	level, reasonCode, pattern, canRemember := ClassifyApprovalRisk(req)
	targetPath := ""
	if len(req.Changes) > 0 {
		targetPath = strings.TrimSpace(req.Changes[0].Path)
	}
	canQuick := !PendingRequestIsUserInput(req)
	reason := strings.TrimSpace(req.Reason)
	if reason == "" && len(req.Questions) > 0 {
		reason = strings.TrimSpace(req.Questions[0].Question)
	}
	if r := req.Card; r != nil {
		// A Bot's card allows one action, so project rules do not count.
		pattern, canRemember = "", false
		// Why a command should run says more than the card's question about it.
		if what := strings.TrimSpace(r.Title); what != "" && (r.Computer != nil || reason == "" || req.Kind != PendingRequestCommandExecution) {
			reason = what
		}
	}
	return ProjectPendingSummaryForWire(&PendingRequestSummary{
		ID:              req.ID,
		Kind:            req.Kind,
		Command:         truncateUTF8Runes(req.Command, 160),
		Reason:          truncateUTF8Runes(reason, 160),
		ToolName:        strings.TrimSpace(req.ToolName),
		ToolNamespace:   strings.TrimSpace(req.ToolNamespace),
		TargetPath:      targetPath,
		Cwd:             strings.TrimSpace(req.Cwd),
		RiskLevel:       level,
		RiskReason:      reasonCode,
		RulePattern:     pattern,
		CanRememberRule: canRemember,
		CanQuickApprove: canQuick,
	})
}

// ParseDiffLineStats counts changed files, added lines, and deleted lines from a unified git diff.
func ParseDiffLineStats(unifiedDiff string) (files, added, deleted int) {
	trimmed := strings.TrimSpace(unifiedDiff)
	if trimmed == "" {
		return 0, 0, 0
	}
	var plusFileHeaders int
	inHunk := false
	for _, line := range strings.Split(unifiedDiff, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			files++
			inHunk = false
		case !inHunk && strings.HasPrefix(line, "+++ "):
			plusFileHeaders++
		case strings.HasPrefix(line, "@@ "):
			inHunk = true
		case inHunk && strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
			added++
		case inHunk && strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
			deleted++
		}
	}
	if files == 0 && plusFileHeaders > 0 {
		files = plusFileHeaders
	}
	return files, added, deleted
}
