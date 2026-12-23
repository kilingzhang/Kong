package agentchat

import (
	"kong/internal/agentproto"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// CountPendingApprovals counts pending requests that require explicit approval
// (excluding interactive user_input questionnaires).
func CountPendingApprovals(reqs []agentproto.PendingRequest) int {
	n := 0
	for _, r := range reqs {
		if !agentproto.PendingRequestIsUserInput(r) {
			n++
		}
	}
	return n
}

// HoldsUpTurn reports whether a turn cannot go on until one of the requests
// is answered. A bot's card holds nothing up.
func HoldsUpTurn(reqs []agentproto.PendingRequest) bool {
	return slices.ContainsFunc(reqs, func(r agentproto.PendingRequest) bool { return !r.Parked })
}

// RedirectableApprovals returns the approval cards of sessionID that a message
// sent now declines. Questions, a bot's cards, and a subagent's cards stay.
func RedirectableApprovals(sessionID string, reqs []agentproto.PendingRequest) []string {
	var ids []string
	for _, r := range reqs {
		if !r.Parked && !agentproto.PendingRequestIsUserInput(r) && (r.SubagentSessionID == "" || r.SubagentSessionID == sessionID) {
			ids = append(ids, r.ID)
		}
	}
	return ids
}

// SortPendingRequests orders pending requests deterministically by creation
// timestamp, breaking ties by request ID.
func SortPendingRequests(reqs []agentproto.PendingRequest) {
	sort.SliceStable(reqs, func(i, j int) bool {
		if reqs[i].CreatedAt != reqs[j].CreatedAt {
			return reqs[i].CreatedAt < reqs[j].CreatedAt
		}
		return reqs[i].ID < reqs[j].ID
	})
}

// NormalizeGoalUserPromptDisplay converts the server-expanded /goal start prompt
// back into the user's concise "/goal <objective>" form so both live reconciliation
// and post-restart history hydration render cleanly without leaking internal prompts.
func NormalizeGoalUserPromptDisplay(text string) string {
	trimmed := strings.TrimSpace(text)
	for _, prefix := range []string{
		"Active goal set. Begin working toward the objective and call goal_complete({summary, evidence}) once verified:",
		"This thread's goal is already set. Do not call create_goal. Start working on it now:",
	} {
		if strings.HasPrefix(trimmed, prefix) {
			obj := strings.TrimSpace(strings.TrimPrefix(trimmed, prefix))
			if obj != "" {
				return "/goal " + obj
			}
		}
	}
	return text
}

// PruneMentions keeps only mentions still referenced in prompt (or all mentions
// when prompt is empty) and deduplicates by (path, name).
func PruneMentions(prompt string, mentions []agentproto.MentionInput) []agentproto.MentionInput {
	if len(mentions) == 0 {
		return nil
	}
	promptEmpty := strings.TrimSpace(prompt) == ""
	out := make([]agentproto.MentionInput, 0, len(mentions))
	seen := make(map[string]struct{}, len(mentions))
	for _, m := range mentions {
		name := strings.TrimSpace(m.Name)
		mpath := strings.TrimSpace(m.Path)
		if name == "" && mpath == "" {
			continue
		}
		matched := promptEmpty ||
			(mpath != "" && strings.Contains(prompt, "@"+mpath)) ||
			(name != "" && strings.Contains(prompt, "@"+name))
		if !matched {
			continue
		}
		key := mpath + "\x00" + name
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, agentproto.MentionInput{Name: name, Path: mpath})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// CleanSkills trims and deduplicates selected skills by (path, name).
func CleanSkills(skills []agentproto.SkillInput) []agentproto.SkillInput {
	if len(skills) == 0 {
		return nil
	}
	out := make([]agentproto.SkillInput, 0, len(skills))
	seen := make(map[string]struct{}, len(skills))
	for _, sk := range skills {
		name := strings.TrimSpace(sk.Name)
		skPath := strings.TrimSpace(sk.Path)
		if name == "" && skPath == "" {
			continue
		}
		key := skPath + "\x00" + name
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, agentproto.SkillInput{Name: name, Path: skPath})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ParseReconnectProgress parses transient provider reconnect banners such as
// "Reconnecting... 2/5 (network reset)" into structured retry counts and detail.
func ParseReconnectProgress(msg string) (attempt, max int, detail string, isReconnect bool) {
	trimmed := strings.TrimSpace(msg)
	if len(trimmed) < len("reconnecting") || !strings.EqualFold(trimmed[:len("reconnecting")], "reconnecting") {
		return 0, 0, "", false
	}
	rest := strings.TrimSpace(trimmed[len("reconnecting"):])
	rest = strings.TrimLeft(rest, ".…:- \t")
	cand := rest
	if strings.HasPrefix(cand, "(") {
		cand = strings.TrimSpace(cand[1:])
	}
	if slash := strings.IndexByte(cand, '/'); slash > 0 {
		aStr := cand[:slash]
		after := cand[slash+1:]
		end := 0
		for end < len(after) && after[end] >= '0' && after[end] <= '9' {
			end++
		}
		if end > 0 {
			aVal, errA := strconv.Atoi(aStr)
			mVal, errM := strconv.Atoi(after[:end])
			if errA == nil && errM == nil && aVal > 0 && mVal > 0 {
				tail := strings.TrimSpace(after[end:])
				tail = strings.TrimLeft(tail, ").…:- \t")
				return aVal, mVal, tail, true
			}
		}
	}
	return 0, 0, rest, true
}
