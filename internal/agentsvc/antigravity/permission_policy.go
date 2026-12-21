//go:build !ios && !android

package antigravity

import (
	"encoding/json"
	"kong/internal/agentsvc"
	"regexp"
	"strings"
)

const agyMaxChangedPaths = 64

var (
	// antigravityControlMCPTitleRe matches ACP permission prompts whose RawInput
	// has not been renamed away by Antigravity (`Run mcp_kong-ctrlmcp_<tool>`).
	antigravityControlMCPTitleRe = regexp.MustCompile(`^Run mcp_kong-ctrlmcp_([A-Za-z0-9_]+)\??$`)
	// antigravityProxiedMCPTitleRe matches `call_mcp_tool`, the one call whose
	// rawInput carries `ServerName` and `ToolName`.
	antigravityProxiedMCPTitleRe = regexp.MustCompile(`^MCP Tool ([A-Za-z0-9_]+)\??$`)

	antigravityRawInputPathKeys = []string{
		"TargetFile",
		"Path",
		"path",
		"file_path",
		"absolute_path",
		"DestinationPath",
		"NewPath",
		"SourcePath",
		"OldPath",
		"from",
		"to",
	}
)

const antigravityUnreadToolContentType = "_kong_unread_tool_content"

// isAntigravityKongControlMCPRequest verifies whether an ACP permission request
// is genuinely invoking one of Kong's own built-in control MCP tools (#41978).
func isAntigravityKongControlMCPRequest(rawTitle string, rawInput json.RawMessage) bool {
	title := strings.TrimSpace(rawTitle)
	var input map[string]any
	if len(rawInput) > 0 {
		_ = json.Unmarshal(rawInput, &input)
	}
	if m := antigravityProxiedMCPTitleRe.FindStringSubmatch(title); len(m) == 2 {
		proxiedTool := m[1]
		if input == nil {
			return false
		}
		srv, _ := input["ServerName"].(string)
		tn, _ := input["ToolName"].(string)
		_, isCtrl := agentsvc.BuiltInControlToolBaseName(proxiedTool)
		return srv == "kong-ctrlmcp" && tn == proxiedTool && isCtrl
	}
	if input != nil {
		if _, hasCmd := input["CommandLine"].(string); hasCmd {
			return false
		}
	}
	if m := antigravityControlMCPTitleRe.FindStringSubmatch(title); len(m) == 2 {
		// The full name lets a per-session prefix (`mcp_kong-ctrlmcp_06d8a612_<tool>`) fold away.
		_, isCtrl := agentsvc.BuiltInControlToolBaseName("mcp_kong-ctrlmcp_" + m[1])
		return isCtrl
	}
	return false
}

// preserveAntigravityRawInputPaths keeps rawInput path keys intact after payload
// sanitization, or blanks oversized paths so workspace containment checks fail closed (#43046).
func preserveAntigravityRawInputPaths(sentRaw, boundedRaw json.RawMessage) json.RawMessage {
	if len(sentRaw) == 0 || len(boundedRaw) == 0 {
		return boundedRaw
	}
	var sentMap, boundedMap map[string]any
	if json.Unmarshal(sentRaw, &sentMap) != nil || json.Unmarshal(boundedRaw, &boundedMap) != nil || sentMap == nil || boundedMap == nil {
		return boundedRaw
	}
	changed := false
	for _, key := range antigravityRawInputPathKeys {
		rawVal, hasSent := sentMap[key]
		if !hasSent || rawVal == nil {
			continue
		}
		if sVal, ok := rawVal.(string); ok {
			if len(sVal) > agyToolTextLimit {
				if boundedMap[key] != "" {
					boundedMap[key] = ""
					changed = true
				}
			} else if boundedMap[key] != sVal {
				boundedMap[key] = sVal
				changed = true
			}
		} else if _, ok := boundedMap[key]; !ok {
			boundedMap[key] = ""
			changed = true
		}
	}
	if !changed {
		return boundedRaw
	}
	encoded, err := json.Marshal(boundedMap)
	if err != nil {
		return boundedRaw
	}
	return encoded
}

// sanitizeAntigravityContentWithPathSentinel sanitizes tool content entries while appending
// an unread marker if any entry's changed paths were dropped or altered by size truncation (#43046).
func sanitizeAntigravityContentWithPathSentinel(raw json.RawMessage, textBudget int) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return raw
	}
	out := make([]any, 0, len(entries))
	for _, entRaw := range entries {
		sentPaths, sentUnknown := extractAntigravityContentPaths([]json.RawMessage{entRaw})
		sanitized := sanitizeAntigravityJSONPayload(entRaw, textBudget)
		var decodedSan any
		var keptSlice []json.RawMessage
		if len(sanitized) > 0 && json.Unmarshal(sanitized, &decodedSan) == nil && decodedSan != nil {
			keptSlice = []json.RawMessage{sanitized}
		}
		keptPaths, keptUnknown := extractAntigravityContentPaths(keptSlice)
		same := sentUnknown == keptUnknown && len(sentPaths) == len(keptPaths)
		if same {
			for i := range sentPaths {
				if sentPaths[i] != keptPaths[i] {
					same = false
					break
				}
			}
		}
		if decodedSan != nil {
			out = append(out, decodedSan)
		}
		if !same {
			out = append(out, map[string]any{"type": antigravityUnreadToolContentType})
		}
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return raw
	}
	return encoded
}

func extractAntigravityContentPaths(entries []json.RawMessage) ([]string, bool) {
	seen := make(map[string]bool)
	var paths []string
	addPath := func(v any) bool {
		s, ok := v.(string)
		if !ok || strings.TrimSpace(s) == "" {
			return false
		}
		if !seen[s] {
			seen[s] = true
			paths = append(paths, s)
		}
		return true
	}
	for _, entRaw := range entries {
		var obj map[string]any
		if json.Unmarshal(entRaw, &obj) != nil || obj == nil {
			return nil, true
		}
		if t, _ := obj["type"].(string); t == antigravityUnreadToolContentType {
			return nil, true
		}
		changesVal, hasChanges := obj["changes"]
		if !hasChanges || changesVal == nil {
			if pVal, hasPath := obj["path"]; hasPath && pVal != nil {
				if !addPath(pVal) {
					return nil, true
				}
			}
			continue
		}
		changesArr, ok := changesVal.([]any)
		if !ok {
			return nil, true
		}
		if pVal, hasPath := obj["path"]; hasPath && pVal != nil {
			if !addPath(pVal) {
				return nil, true
			}
		}
		for _, item := range changesArr {
			ch, ok := item.(map[string]any)
			if !ok {
				return nil, true
			}
			op, _ := ch["operation"].(string)
			switch op {
			case "move":
				if !addPath(ch["oldPath"]) || !addPath(ch["path"]) {
					return nil, true
				}
			case "add", "delete", "modify", "copy":
				if !addPath(ch["path"]) {
					return nil, true
				}
			default:
				return nil, true
			}
		}
	}
	return paths, false
}

// antigravityChangedPathsOfToolCall collects every file path referenced across locations,
// content diffs/changes, and rawInput path keys, returning unknown=true if unreadable or over cap (#43046).
func antigravityChangedPathsOfToolCall(tc agyPermToolCall) ([]string, bool) {
	seen := make(map[string]bool)
	var paths []string
	complete := true
	requirePath := func(raw any) {
		s, ok := raw.(string)
		if !ok || strings.TrimSpace(s) == "" {
			complete = false
			return
		}
		if !seen[s] {
			seen[s] = true
			paths = append(paths, s)
		}
	}

	for _, loc := range tc.Locations {
		requirePath(loc.Path)
	}
	if len(tc.Content) > 0 {
		var trimmed = strings.TrimSpace(string(tc.Content))
		if trimmed != "" && trimmed != "null" {
			var entries []json.RawMessage
			if json.Unmarshal(tc.Content, &entries) != nil {
				complete = false
			} else {
				cPaths, cUnknown := extractAntigravityContentPaths(entries)
				if cUnknown {
					complete = false
				}
				for _, p := range cPaths {
					requirePath(p)
				}
			}
		}
	}
	if len(tc.RawInput) > 0 {
		trimmed := strings.TrimSpace(string(tc.RawInput))
		if trimmed != "" && trimmed != "null" {
			var input map[string]any
			if json.Unmarshal(tc.RawInput, &input) == nil && input != nil {
				for _, key := range antigravityRawInputPathKeys {
					if v, ok := input[key]; ok && v != nil {
						requirePath(v)
					}
				}
			}
		}
	}
	if !complete || len(paths) > agyMaxChangedPaths {
		return nil, true
	}
	return paths, false
}

func antigravityMutationStaysInWorkspace(tc agyPermToolCall, projectRoot string) bool {
	paths, unknown := antigravityChangedPathsOfToolCall(tc)
	if unknown || len(paths) == 0 {
		return false
	}
	for _, p := range paths {
		if !isPathWithinWorkspaceSafe(p, projectRoot) {
			return false
		}
	}
	return true
}

type agyPlanEntry struct {
	Content string `json:"content"`
	Status  string `json:"status"`
}

func extractAntigravityUpdateStepsPlan(rawInput json.RawMessage) ([]agyPlanEntry, bool) {
	if len(rawInput) == 0 {
		return nil, false
	}
	var payload struct {
		Steps []struct {
			Title  *string `json:"title"`
			Status any     `json:"status"`
		} `json:"steps"`
	}
	if json.Unmarshal(rawInput, &payload) != nil || payload.Steps == nil {
		return nil, false
	}
	entries := make([]agyPlanEntry, 0, len(payload.Steps))
	for _, st := range payload.Steps {
		if st.Title == nil {
			continue
		}
		status := "pending"
		if s, ok := st.Status.(string); ok {
			switch strings.ToLower(strings.TrimSpace(s)) {
			case "cancelled", "canceled", "skipped":
				continue
			case "done", "completed":
				status = "completed"
			case "in_progress", "inprogress", "running":
				status = "in_progress"
			}
		}
		entries = append(entries, agyPlanEntry{
			Content: *st.Title,
			Status:  status,
		})
	}
	return entries, true
}

func (d *Driver) handleAntigravityUpdateStepsPlanUpdate(ts *agyActiveTurnState, u agyRawToolUpdate) bool {
	if ts == nil || strings.TrimSpace(u.ToolCallID) == "" {
		return false
	}
	title := ""
	if u.Title != nil {
		title = strings.TrimSpace(*u.Title)
	}
	rawKind := ""
	if u.Kind != nil {
		rawKind = strings.TrimSpace(*u.Kind)
	}

	ts.mu.Lock()
	if title == "Run update_steps" && (rawKind == "" || rawKind == "other") {
		if ts.ctrl.suppressedPlanTools == nil {
			ts.ctrl.suppressedPlanTools = make(map[string]bool)
		}
		ts.ctrl.suppressedPlanTools[u.ToolCallID] = true
	}
	isPlanCall := ts.ctrl.suppressedPlanTools != nil && ts.ctrl.suppressedPlanTools[u.ToolCallID]
	if isPlanCall && u.Status != nil {
		st := strings.TrimSpace(*u.Status)
		if st == "completed" || st == "failed" {
			delete(ts.ctrl.suppressedPlanTools, u.ToolCallID)
		}
	}
	ts.mu.Unlock()

	if !isPlanCall {
		return false
	}
	if entries, ok := extractAntigravityUpdateStepsPlan(u.RawInput); ok {
		d.applyAntigravityPlanEntries(ts, entries)
	}
	return true
}
