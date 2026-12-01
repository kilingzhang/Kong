//go:build !ios && !android

package antigravity

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	agyMaxSwarmWorkers        = 64
	agyTranscriptTailByteCap  = 512 * 1024
)

var (
	agySwarmWorkerRoleRe     = regexp.MustCompile(`^Swarm Worker \((.+)\)$`)
	agySubagentErrorNoticeRe = regexp.MustCompile(`^The subagent [^\r\n]+? with id "([A-Za-z0-9-]{1,64})" encountered an error and has either stopped or failed to start execution:`)
)

// AntigravityInboxChildReport summarizes whether a child conversation has reported back to
// the parent inbox via send_message, a system idle notice (#45102), or a system error notice (#45769).
type AntigravityInboxChildReport struct {
	Reported bool
	Errored  bool
}

// AntigravitySwarmMember describes a worker entry persisted under .system_generated/swarm/members.json.
type AntigravitySwarmMember struct {
	Name           string
	ConversationID string
	Role           string
	Killed         bool
	Parked         bool
}

// AntigravitySwarmWorkerSpec describes an expected worker launch parsed from swarm action="add" arguments.
type AntigravitySwarmWorkerSpec struct {
	Role   string
	Prompt string
}

// AntigravityBrainRootFromDBPath resolves (<profileRoot>, <conversationID>, true) from an Antigravity SQLite DB path.
func AntigravityBrainRootFromDBPath(dbPath string) (string, string, bool) {
	cleaned := filepath.Clean(strings.TrimSpace(dbPath))
	if cleaned == "" || cleaned == "." {
		return "", "", false
	}
	convDir := filepath.Dir(cleaned)
	if filepath.Base(convDir) != "conversations" {
		return "", "", false
	}
	base := filepath.Base(cleaned)
	if !strings.HasSuffix(base, ".db") {
		return "", "", false
	}
	convID := strings.TrimSuffix(base, ".db")
	if !agySafeConvIDRe.MatchString(convID) {
		return "", "", false
	}
	return filepath.Dir(convDir), convID, true
}

// InspectAntigravityParentInboxReports reads <profileRoot>/brain/<rootID>/.system_generated/inbox/<rootID>.json
// and indexes child conversations that reported via send_message, a system "has gone idle" notice
// (naming the child in sourceMetadata.conversationId, #45102), or a system error notice with no
// sourceMetadata (naming the child in content, #45769).
func InspectAntigravityParentInboxReports(dbPath string) map[string]AntigravityInboxChildReport {
	profileRoot, rootID, ok := AntigravityBrainRootFromDBPath(dbPath)
	if !ok {
		return nil
	}
	inboxPath := filepath.Join(profileRoot, "brain", rootID, ".system_generated", "inbox", rootID+".json")
	info, err := os.Stat(inboxPath)
	if err != nil || info.IsDir() || info.Size() > agyMaxInvokeStepBytes {
		return nil
	}
	raw, err := os.ReadFile(inboxPath)
	if err != nil {
		return nil
	}
	var messages []struct {
		Sender         string `json:"sender"`
		Content        string `json:"content"`
		SourceMetadata *struct {
			ConversationID string `json:"conversationId"`
		} `json:"sourceMetadata"`
	}
	if json.Unmarshal(raw, &messages) != nil || len(messages) == 0 {
		return nil
	}
	out := make(map[string]AntigravityInboxChildReport, len(messages))
	for _, msg := range messages {
		sender := strings.TrimSpace(msg.Sender)
		if sender == "" {
			continue
		}
		if sender != "system" {
			if agySafeConvIDRe.MatchString(sender) {
				cur := out[sender]
				cur.Reported = true
				out[sender] = cur
			}
			continue
		}
		if msg.SourceMetadata != nil {
			if cid := strings.TrimSpace(msg.SourceMetadata.ConversationID); agySafeConvIDRe.MatchString(cid) {
				cur := out[cid]
				cur.Reported = true
				out[cid] = cur
				continue
			}
		}
		if m := agySubagentErrorNoticeRe.FindStringSubmatch(strings.TrimSpace(msg.Content)); len(m) == 2 {
			cid := strings.TrimSpace(m[1])
			if agySafeConvIDRe.MatchString(cid) {
				out[cid] = AntigravityInboxChildReport{Reported: true, Errored: true}
			}
		}
	}
	return out
}

// ReadAntigravityExecutedModel returns the model named on the latest PLANNER_RESPONSE since the
// last USER_INPUT in <profileRoot>/brain/<convID>/.system_generated/logs/transcript.jsonl (#44189).
func ReadAntigravityExecutedModel(dbPath string) string {
	profileRoot, convID, ok := AntigravityBrainRootFromDBPath(dbPath)
	if !ok {
		return ""
	}
	transcriptPath := filepath.Join(profileRoot, "brain", convID, ".system_generated", "logs", "transcript.jsonl")
	f, err := os.Open(transcriptPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() || info.Size() <= 0 {
		return ""
	}
	start := max(int64(0), info.Size()-agyTranscriptTailByteCap)
	buf := make([]byte, info.Size()-start)
	n, err := f.ReadAt(buf, start)
	if n <= 0 {
		return ""
	}
	lines := strings.Split(string(buf[:n]), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var step struct {
			Type  string `json:"type"`
			Model string `json:"model"`
		}
		if json.Unmarshal([]byte(line), &step) != nil {
			continue
		}
		if step.Type == "USER_INPUT" {
			return ""
		}
		if step.Type == "PLANNER_RESPONSE" {
			if m := strings.TrimSpace(step.Model); m != "" {
				return m
			}
		}
	}
	return ""
}

// NormalizeAntigravityCatalogModelSlug strips trailing thinking-effort suffixes (such as
// `-minimal`, `-low`, `-medium`, `-high`, `-max`, `-xhigh`) for analytics/catalog grouping (#44212).
func NormalizeAntigravityCatalogModelSlug(modelID string) string {
	trimmed := strings.TrimSpace(modelID)
	lower := strings.ToLower(trimmed)
	for _, suf := range []string{"-minimal", "-low", "-medium", "-high", "-max", "-xhigh"} {
		if strings.HasSuffix(lower, suf) && len(trimmed) > len(suf) {
			return trimmed[:len(trimmed)-len(suf)]
		}
	}
	return trimmed
}

// InspectAntigravitySwarmMembers reads <profileRoot>/brain/<convID>/.system_generated/swarm/members.json
// and indexes active/killed/parked non-coordinator workers by child conversation ID.
func InspectAntigravitySwarmMembers(dbPath string) (map[string]AntigravitySwarmMember, error) {
	profileRoot, convID, ok := AntigravityBrainRootFromDBPath(dbPath)
	if !ok {
		return nil, nil
	}
	membersPath := filepath.Join(profileRoot, "brain", convID, ".system_generated", "swarm", "members.json")
	info, err := os.Stat(membersPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if info.Size() > agyMaxInvokeStepBytes {
		return nil, nil
	}
	raw, err := os.ReadFile(membersPath)
	if err != nil {
		return nil, err
	}
	var roster struct {
		Members map[string]struct {
			ConversationID string `json:"conversation_id"`
			Role           string `json:"role"`
			DesiredState   string `json:"desired_state"`
			Phase          string `json:"phase"`
			WakeMode       string `json:"wake_mode"`
		} `json:"members"`
	}
	if json.Unmarshal(raw, &roster) != nil || len(roster.Members) == 0 {
		return nil, nil
	}
	out := make(map[string]AntigravitySwarmMember, len(roster.Members))
	for name, m := range roster.Members {
		childID := strings.TrimSpace(m.ConversationID)
		if !agySafeConvIDRe.MatchString(childID) {
			continue
		}
		role := strings.TrimSpace(m.Role)
		if role == "" {
			role = "worker"
		}
		if role == "coordinator" {
			continue
		}
		killed := m.DesiredState == "KILLED" || m.Phase == "KILLED"
		parked := m.WakeMode == "mentions" || m.WakeMode == "anything"
		out[childID] = AntigravitySwarmMember{
			Name:           name,
			ConversationID: childID,
			Role:           role,
			Killed:         killed,
			Parked:         parked,
		}
	}
	return out, nil
}

// AntigravitySwarmLaunchesFromArgs parses native `swarm` action="add" arguments into per-worker role and prompt specs.
func AntigravitySwarmLaunchesFromArgs(rawInput []byte) []AntigravitySwarmWorkerSpec {
	if len(rawInput) == 0 {
		return nil
	}
	var args struct {
		Action string   `json:"action"`
		Name   string   `json:"name"`
		Role   string   `json:"role"`
		Brief  string   `json:"brief"`
		N      *float64 `json:"n"`
		Tasks  []string `json:"tasks"`
	}
	if json.Unmarshal(rawInput, &args) != nil {
		return nil
	}
	if !strings.EqualFold(strings.TrimSpace(args.Action), "add") {
		return nil
	}
	baseName := strings.TrimPrefix(strings.TrimSpace(args.Name), "@")
	brief := strings.TrimSpace(args.Brief)
	requested := 0
	if args.N != nil && !math.IsNaN(*args.N) && !math.IsInf(*args.N, 0) {
		requested = int(math.Trunc(*args.N))
	}
	count := min(max(len(args.Tasks), requested, 1), agyMaxSwarmWorkers)
	roleTrim := strings.TrimSpace(args.Role)
	roleSuffix := ""
	if roleTrim != "" && roleTrim != "worker" {
		roleSuffix = " (" + roleTrim + ")"
	}
	if count == 1 {
		var task string
		if len(args.Tasks) > 0 {
			task = strings.TrimSpace(args.Tasks[0])
		}
		prompt := brief
		switch {
		case brief != "" && task != "":
			prompt = brief + "\n\n" + task
		case prompt == "":
			prompt = task
		}
		role := "Swarm worker" + roleSuffix
		if baseName != "" {
			role = "@" + baseName + roleSuffix
		}
		return []AntigravitySwarmWorkerSpec{{Role: role, Prompt: prompt}}
	}
	out := make([]AntigravitySwarmWorkerSpec, 0, count)
	for i := 0; i < count; i++ {
		var task string
		if i < len(args.Tasks) {
			task = strings.TrimSpace(args.Tasks[i])
		}
		prompt := task
		switch {
		case brief != "" && task != "":
			prompt = brief + "\n\n" + task
		case prompt == "":
			prompt = brief
		}
		role := fmt.Sprintf("Swarm worker %d%s", i+1, roleSuffix)
		if baseName != "" {
			role = fmt.Sprintf("@%s-%d%s", baseName, i+1, roleSuffix)
		}
		out = append(out, AntigravitySwarmWorkerSpec{Role: role, Prompt: prompt})
	}
	return out
}

func antigravitySwarmRoleLabel(descriptorRole string) string {
	m := agySwarmWorkerRoleRe.FindStringSubmatch(strings.TrimSpace(descriptorRole))
	if len(m) == 2 && strings.TrimSpace(m[1]) != "" {
		return "@" + strings.TrimSpace(m[1])
	}
	return ""
}

type agySwarmLaunchMatch struct {
	isSwarm bool
	launch  AntigravitySubagentLaunch
}

func inspectDetachedSwarmLaunchFile(profileRoot, rootID, subDir, entName string, wanted map[string]bool) (agySwarmLaunchMatch, bool) {
	childID := strings.TrimSuffix(entName, ".json")
	if !agySafeConvIDRe.MatchString(childID) {
		return agySwarmLaunchMatch{}, false
	}
	inboxPath := filepath.Join(profileRoot, "brain", rootID, ".system_generated", "inbox", childID+".json")
	inboxRaw, err := os.ReadFile(inboxPath)
	if err != nil {
		return agySwarmLaunchMatch{}, false
	}
	var messages []struct {
		Sender         string `json:"sender"`
		Content        string `json:"content"`
		SourceMetadata *struct {
			Tool *struct {
				ConversationID string `json:"conversationId"`
				ToolCall       *struct {
					ID            string `json:"id"`
					Name          string `json:"name"`
					ArgumentsJSON string `json:"argumentsJson"`
				} `json:"toolCall"`
			} `json:"tool"`
		} `json:"sourceMetadata"`
	}
	if json.Unmarshal(inboxRaw, &messages) != nil {
		return agySwarmLaunchMatch{}, false
	}
	var launchTCID, launchName, launchArgs, launchContent string
	for _, msg := range messages {
		if msg.Sender != rootID || msg.SourceMetadata == nil || msg.SourceMetadata.Tool == nil || msg.SourceMetadata.Tool.ToolCall == nil {
			continue
		}
		tool := msg.SourceMetadata.Tool
		tc := tool.ToolCall
		if tool.ConversationID != "" && tool.ConversationID != rootID {
			continue
		}
		if (tc.Name == "invoke_subagent" || tc.Name == "swarm") && wanted[tc.ID] {
			launchTCID = tc.ID
			launchName = tc.Name
			launchArgs = tc.ArgumentsJSON
			launchContent = strings.TrimSpace(msg.Content)
			break
		}
	}
	if launchTCID == "" {
		return agySwarmLaunchMatch{}, false
	}
	subRaw, err := os.ReadFile(filepath.Join(subDir, entName))
	if err != nil {
		return agySwarmLaunchMatch{}, false
	}
	var subDoc struct {
		Descriptor *struct {
			Role string `json:"role"`
		} `json:"subagentDescriptor"`
	}
	if json.Unmarshal(subRaw, &subDoc) != nil {
		return agySwarmLaunchMatch{}, false
	}
	descRole := ""
	if subDoc.Descriptor != nil {
		descRole = strings.TrimSpace(subDoc.Descriptor.Role)
	}
	isSwarm := launchName == "swarm"
	role, prompt := resolveDetachedSwarmRolePrompt(isSwarm, launchArgs, launchContent, descRole)
	return agySwarmLaunchMatch{
		isSwarm: isSwarm,
		launch: AntigravitySubagentLaunch{
			ToolCallID:     launchTCID,
			ConversationID: childID,
			Role:           role,
			Prompt:         prompt,
		},
	}, true
}

func resolveDetachedSwarmRolePrompt(isSwarm bool, launchArgs, launchContent, descRole string) (string, string) {
	descLabel := antigravitySwarmRoleLabel(descRole)
	var role, prompt string
	if isSwarm {
		specs := AntigravitySwarmLaunchesFromArgs([]byte(launchArgs))
		for _, sp := range specs {
			if descLabel != "" && strings.HasPrefix(sp.Role, descLabel) {
				role = sp.Role
				prompt = sp.Prompt
				break
			}
		}
		if role == "" {
			if descLabel != "" {
				role = descLabel
				prompt = launchContent
				if prompt == "" && len(specs) > 0 {
					prompt = specs[0].Prompt
				}
			} else if len(specs) > 0 {
				role = specs[0].Role
				prompt = specs[0].Prompt
			}
		}
	} else if launchArgs != "" {
		var single struct {
			Role      string `json:"Role"`
			Prompt    string `json:"Prompt"`
			Subagents []struct {
				Role   string `json:"Role"`
				Prompt string `json:"Prompt"`
			} `json:"Subagents"`
		}
		if json.Unmarshal([]byte(launchArgs), &single) == nil {
			if len(single.Subagents) > 0 {
				role = single.Subagents[0].Role
				prompt = single.Subagents[0].Prompt
			} else {
				role = single.Role
				prompt = single.Prompt
			}
		}
	}
	if role == "" {
		role = firstNonEmptyTrimmed(descLabel, descRole)
	}
	if prompt == "" {
		prompt = launchContent
	}
	return role, prompt
}

// InspectAntigravityDetachedSwarmLaunches resolves invoke_subagent and swarm workers launched by toolCallIDs
// from <profileRoot>/brain/<convID>/.system_generated/{subagents,inbox}.
func InspectAntigravityDetachedSwarmLaunches(dbPath string, toolCallIDs []string) ([]AntigravitySubagentLaunch, error) {
	profileRoot, rootID, ok := AntigravityBrainRootFromDBPath(dbPath)
	if !ok || len(toolCallIDs) == 0 {
		return nil, nil
	}
	wanted := make(map[string]bool, len(toolCallIDs))
	for _, id := range toolCallIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			wanted[trimmed] = true
		}
	}
	if len(wanted) == 0 {
		return nil, nil
	}
	subDir := filepath.Join(profileRoot, "brain", rootID, ".system_generated", "subagents")
	entries, err := os.ReadDir(subDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	byTool := make(map[string][]agySwarmLaunchMatch)
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		if match, ok := inspectDetachedSwarmLaunchFile(profileRoot, rootID, subDir, ent.Name(), wanted); ok {
			tcID := match.launch.ToolCallID
			byTool[tcID] = append(byTool[tcID], match)
		}
	}
	var out []AntigravitySubagentLaunch
	for _, id := range toolCallIDs {
		matches := byTool[strings.TrimSpace(id)]
		if len(matches) == 0 {
			continue
		}
		if len(matches) == 1 {
			out = append(out, matches[0].launch)
			continue
		}
		allSwarm := true
		for _, m := range matches {
			if !m.isSwarm {
				allSwarm = false
				break
			}
		}
		if !allSwarm {
			continue
		}
		sort.SliceStable(matches, func(i, j int) bool {
			return compareNaturalStrings(matches[i].launch.Role, matches[j].launch.Role) < 0
		})
		for _, m := range matches {
			out = append(out, m.launch)
		}
	}
	return out, nil
}

func firstNonEmptyTrimmed(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func compareNaturalStrings(a, b string) int {
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		ad := a[i] >= '0' && a[i] <= '9'
		bd := b[j] >= '0' && b[j] <= '9'
		if ad && bd {
			iEnd, jEnd := i, j
			for iEnd < len(a) && a[iEnd] >= '0' && a[iEnd] <= '9' {
				iEnd++
			}
			for jEnd < len(b) && b[jEnd] >= '0' && b[jEnd] <= '9' {
				jEnd++
			}
			na, _ := strconv.Atoi(a[i:iEnd])
			nb, _ := strconv.Atoi(b[j:jEnd])
			if na != nb {
				if na < nb {
					return -1
				}
				return 1
			}
			i, j = iEnd, jEnd
			continue
		}
		if a[i] != b[j] {
			if a[i] < b[j] {
				return -1
			}
			return 1
		}
		i++
		j++
	}
	switch {
	case len(a) < len(b):
		return -1
	case len(a) > len(b):
		return 1
	default:
		return 0
	}
}
