package companion

import (
	"strings"

	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"

	"github.com/egoist/mygo/style"
)

// FormatSubagentDisplayTitle formats a human-friendly title for a subagent item or session.
func FormatSubagentDisplayTitle(meta agentproto.SubagentStateMeta, sess *agentproto.Session) string {
	agentPath := meta.AgentPath
	role := meta.Role
	title := citation.PromptDisplayText(meta.Title)
	threadID := meta.ThreadID
	if sess != nil {
		if agentPath == "" && sess.ProviderSubagent != nil {
			agentPath = sess.ProviderSubagent.AgentPath
		}
		if role == "" && sess.ProviderSubagent != nil {
			role = sess.ProviderSubagent.Role
		}
		if title == "" {
			title = citation.PromptDisplayText(sess.Title)
		}
		if threadID == "" {
			threadID = sess.ActiveNativeThreadID()
		}
	}
	return agentproto.FormatSubagentDisplayTitle(agentPath, role, title, threadID)
}

func isGenericSubagentRoleTitle(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "explore", "root", "subagent", "general-purpose", "general purpose", "general", "agent", "worker":
		return true
	}
	return false
}

// FormatSubagentTimelineTitle extracts a specific task label for timeline rows
// (falling back to prompt preview when Title is a generic role like "Explore"),
// along with an optional secondary role badge when distinct.
func FormatSubagentTimelineTitle(meta agentproto.SubagentStateMeta, sess *agentproto.Session, it *RenderItem) (title, roleTag string) {
	rawTitle := strings.TrimSpace(citation.PromptDisplayText(meta.Title))
	rawRole := strings.TrimSpace(meta.Role)
	promptSource := strings.TrimSpace(meta.Message)
	if sess != nil {
		if rawTitle == "" {
			rawTitle = citation.PromptDisplayText(sess.Title)
		}
		if sess.ProviderSubagent != nil {
			if rawRole == "" {
				rawRole = strings.TrimSpace(sess.ProviderSubagent.Role)
			}
			if promptSource == "" {
				promptSource = strings.TrimSpace(sess.ProviderSubagent.Prompt)
			}
		}
	}
	if promptSource == "" && it != nil {
		promptSource = strings.TrimSpace(it.Text)
	}
	promptSource = citation.PromptDisplayText(promptSource)

	switch {
	case rawTitle != "" && !isGenericSubagentRoleTitle(rawTitle) && !agentproto.IsRootAgentPath(rawTitle):
		title = rawTitle
	case sess != nil && strings.TrimSpace(sess.Title) != "" && !isGenericSubagentRoleTitle(sess.Title) && !agentproto.IsRootAgentPath(sess.Title):
		title = citation.PromptDisplayText(sess.Title)
	default:
		if clean := agentproto.CleanSubagentResultPreview(promptSource, 96); clean != "" {
			title = SubagentMiddleTruncate(clean, 56)
		} else {
			title = FormatSubagentDisplayTitle(meta, sess)
		}
	}

	if rawRole != "" && !agentproto.IsRootAgentPath(rawRole) {
		formattedRole := agentproto.FormatSubagentDisplayTitle("", rawRole, "", "")
		if formattedRole != "" && !strings.EqualFold(formattedRole, "root") && !strings.EqualFold(formattedRole, "subagent") {
			roleTag = formattedRole
		}
	} else if isGenericSubagentRoleTitle(rawTitle) && rawTitle != "" && !strings.EqualFold(rawTitle, "root") && !strings.EqualFold(rawTitle, "subagent") {
		roleTag = rawTitle
	}
	if roleTag != "" && strings.EqualFold(roleTag, title) {
		roleTag = ""
	}
	return title, roleTag
}

// FormatSubagentSessionTitle formats a display title directly from a subagent Session.
func FormatSubagentSessionTitle(sess agentproto.Session) string {
	var agentPath, role string
	if sess.ProviderSubagent != nil {
		agentPath = sess.ProviderSubagent.AgentPath
		role = sess.ProviderSubagent.Role
	}
	return agentproto.FormatSubagentDisplayTitle(agentPath, role, citation.PromptDisplayText(sess.Title), sess.ActiveNativeThreadID())
}

// SubagentMiddleTruncate trims raw to maxRunes while keeping both ends readable.
func SubagentMiddleTruncate(raw string, maxRunes int) string {
	s := strings.TrimSpace(raw)
	if s == "" || maxRunes <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 5 {
		return string(runes[:maxRunes])
	}
	head := (maxRunes - 3) / 2
	tail := maxRunes - 3 - head
	return strings.TrimSpace(string(runes[:head])) + "..." + strings.TrimSpace(string(runes[len(runes)-tail:]))
}

// SubagentEffectiveStatus resolves the current status across item metadata and linked child session.
func SubagentEffectiveStatus(it *RenderItem, meta agentproto.SubagentStateMeta, sess *agentproto.Session) string {
	if sess != nil && sess.ProviderSubagent != nil && sess.ProviderSubagent.Status != "" {
		st := sess.ProviderSubagent.Status
		if agentproto.IsSubagentSettledStatus(st) || meta.Status == "" || agentproto.IsSubagentActiveStatus(st) {
			return st
		}
	}
	if meta.Status != "" {
		return meta.Status
	}
	if it != nil && it.Status != "" {
		return it.Status
	}
	return agentproto.SubagentStatusCompleted
}

// SubagentStatusLabel returns localized copy for a subagent status code.
func SubagentStatusLabel(tx locales.Messages, status string) string {
	switch status {
	case agentproto.SubagentStatusSpawning:
		return tx.AgentSubagentStatusSpawning()
	case agentproto.SubagentStatusRunning:
		return tx.AgentSubagentStatusRunning()
	case agentproto.SubagentStatusWaiting:
		return tx.AgentSubagentStatusWaiting()
	case agentproto.SubagentStatusFailed:
		return tx.AgentSubagentStatusFailed()
	case agentproto.SubagentStatusInterrupted:
		return tx.AgentSubagentStatusInterrupted()
	default:
		return tx.AgentSubagentStatusCompleted()
	}
}

// SubagentStatusTone picks the palette accent color for a subagent status code.
func SubagentStatusTone(p kit.Palette, tones kit.AgentTones, status string) style.Color {
	switch status {
	case agentproto.SubagentStatusSpawning, agentproto.SubagentStatusRunning:
		return p.Accent
	case agentproto.SubagentStatusWaiting:
		return p.Warning
	case agentproto.SubagentStatusCompleted:
		return p.Success
	case agentproto.SubagentStatusFailed:
		return p.Danger
	case agentproto.SubagentStatusInterrupted:
		return tones.Tertiary
	default:
		return tones.Secondary
	}
}

// SubagentTiming computes start/end timestamps, elapsed milliseconds, and active flag.
func SubagentTiming(nowMs int64, it *RenderItem, meta agentproto.SubagentStateMeta, sess *agentproto.Session, status string) (startMs, endMs, elapsedMs int64, active bool) {
	startMs = meta.StartedAtMs
	if startMs <= 0 && it != nil {
		startMs = it.StartedAtMs
	}
	if startMs <= 0 && sess != nil && sess.ProviderSubagent != nil && sess.ProviderSubagent.StartedAt != nil {
		startMs = *sess.ProviderSubagent.StartedAt
	}
	if startMs <= 0 && sess != nil {
		startMs = sess.CreatedAt
	}

	endMs = meta.CompletedAtMs
	if endMs <= 0 && it != nil {
		endMs = it.CompletedAtMs
	}
	if endMs <= 0 && sess != nil && sess.ProviderSubagent != nil && sess.ProviderSubagent.CompletedAt != nil {
		endMs = *sess.ProviderSubagent.CompletedAt
	}

	active = agentproto.IsSubagentActiveStatus(status)
	if active {
		if startMs > 0 && nowMs > startMs {
			elapsedMs = nowMs - startMs
		}
		return startMs, 0, elapsedMs, true
	}
	if it != nil && it.DurationMs > 0 {
		return startMs, endMs, it.DurationMs, false
	}
	if startMs > 0 && endMs > startMs {
		return startMs, endMs, endMs - startMs, false
	}
	return startMs, endMs, 0, false
}

// SubagentProviderIcon selects the brand icon matching a subagent's engine or model.
func SubagentProviderIcon(model, engine string) kit.IconRef {
	lowerModel := strings.ToLower(strings.TrimSpace(model))
	lowerEngine := strings.ToLower(strings.TrimSpace(engine))
	switch {
	case strings.Contains(lowerEngine, "antigravity"):
		return kit.AntigravityBrandIcon
	case strings.Contains(lowerModel, "claude"):
		return kit.ClaudeCodeBrandIcon
	case strings.Contains(lowerModel, "opencode"):
		return kit.OpenCodeBrandIcon
	default:
		return kit.CodexBrandIcon
	}
}

// renderHelperMark says who a helper is and how it stands: its character, or a
// dot for a workflow of an engine, which has no seed.
func renderHelperMark(p kit.Palette, tones kit.AgentTones, seed, status func() string, size float32) {
	live.From(seed, func(seed string) {
		if seed == "" {
			kit.RenderStatusDot(6, live.Of(func() style.Color { return SubagentStatusTone(p, tones, status()) }))
			return
		}
		kit.RenderHelperFace(seed, status, size)
	})
}

// helperSeedOf is the seed of a session that works for a chat, empty for a
// workflow of an engine.
func helperSeedOf(sess *agentproto.Session) string {
	if IsWorkflowSession(*sess) {
		return ""
	}
	return kit.HelperSeed(sess)
}

// SubagentMetaForItem resolves the subagent metadata and matching active child Session for it.
func (ctrl *Controller) SubagentMetaForItem(it *RenderItem) (agentproto.SubagentStateMeta, *agentproto.Session) {
	var meta agentproto.SubagentStateMeta
	if it != nil && len(it.Subagents) > 0 {
		meta = it.Subagents[0]
	}
	if ctrl != nil {
		if sess, ok := ctrl.ResolveSubagentSession(meta.SessionID, meta.ThreadID); ok {
			return meta, &sess
		}
	}
	return meta, nil
}

// SubagentEffectiveEngine infers the provider engine for a subagent item or linked Session.
func SubagentEffectiveEngine(meta agentproto.SubagentStateMeta, sess *agentproto.Session) string {
	if sess != nil {
		if eng := strings.TrimSpace(sess.EffectiveEngine()); eng != "" {
			return eng
		}
	}
	lowerID := strings.ToLower(strings.TrimSpace(meta.SubagentID))
	if strings.HasPrefix(lowerID, "antigravity:") || strings.HasPrefix(lowerID, "agy:") {
		return agentproto.EngineAntigravity
	}
	if strings.HasPrefix(lowerID, "claude:") || strings.HasPrefix(lowerID, "claudecode:") {
		return agentproto.EngineClaude
	}
	return agentproto.EngineCodex
}
