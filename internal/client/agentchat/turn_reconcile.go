package agentchat

import (
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/citation"
)

// StaleThought describes a thought item that a later completed item overtook
// while the view still reported the thought as running.
type StaleThought struct {
	ItemID     string
	TurnID     string
	NextKind   string
	DurationMs int64
}

// ReconcileTurnOpts supplies optional hooks when reconciling a completed turn's items.
type ReconcileTurnOpts struct {
	NormalizeUserText     func(string) string
	NextOptimisticID      func() string
	OnCompactionCompleted func(*SessionCore, *RenderItem)
}

// IsModelStepKind reports item kinds that begin a new model step. At that point
// every tool call of the previous step has returned, so a still-running command
// from that step is a background PTY session yielded to the model.
func IsModelStepKind(kind string) bool {
	switch kind {
	case "thought", "assistant", "commentary", "plan":
		return true
	}
	return false
}

// TextLooksTruncated reports whether s carries a server/preview truncation marker.
func TextLooksTruncated(s string) bool {
	return strings.HasSuffix(s, "\n…") || strings.Contains(s, "\n…\n") || strings.Contains(s, "… [truncated]")
}

// ShouldPreferIncomingText decides whether incoming text should replace cur
// during hydrate or turn reconciliation without clobbering full text with truncated previews.
func ShouldPreferIncomingText(cur, incoming string) bool {
	if strings.TrimSpace(incoming) == "" {
		return false
	}
	if strings.TrimSpace(cur) == "" {
		return true
	}
	if TextLooksTruncated(incoming) && len(cur) > len(incoming) {
		return false
	}
	return len(incoming) >= len(cur)
}

// KeepLoaded gives it, a step that arrived closed, what held already loaded of
// that step.
func (it *RenderItem) KeepLoaded(held *RenderItem) {
	it.Text, it.ThoughtSummary, it.ThoughtText = held.Text, held.ThoughtSummary, held.ThoughtText
	it.Command, it.Query, it.Output = held.Command, held.Query, held.Output
	if len(held.Actions) > 0 {
		it.Actions = slices.Clone(held.Actions)
	}
	if len(held.Changes) > 0 {
		it.Changes = slices.Clone(held.Changes)
	}
	if len(held.Media) > 0 {
		it.Media = CloneMedia(held.Media)
	}
	it.DetailMeta.DetailTruncated = false
	it.DetailMeta.HasDetail = it.DetailMeta.HasDetail || held.DetailMeta.HasDetail
}

// HasProviderCitationTag reports whether text carries the provider wire citation block.
func HasProviderCitationTag(text string) bool {
	return strings.Contains(text, "<"+citation.ProviderTag+">")
}

// PreferIncomingUserText keeps the restored composer form over the provider's
// expanded <assistant_citations> wire form during hydrate and reconciliation.
func PreferIncomingUserText(cur, incoming string) bool {
	curProvider := HasProviderCitationTag(cur)
	incomingProvider := HasProviderCitationTag(incoming)
	if curProvider != incomingProvider {
		return !incomingProvider
	}
	return ShouldPreferIncomingText(cur, incoming)
}

// ApplyPendingItemApproval attaches a locally resolved approval decision waiting
// for item reconciliation and consumes the pending entry.
func ApplyPendingItemApproval(sv *SessionCore, ri *RenderItem) {
	if sv == nil || ri == nil || ri.ID == "" || len(sv.PendingItemApprovals) == 0 {
		return
	}
	pend, ok := sv.PendingItemApprovals[ri.ID]
	if !ok {
		return
	}
	if ri.ApprovalOutcome == "" && pend.Outcome != "" {
		ri.ApprovalOutcome = pend.Outcome
	}
	if ri.HandlerAttribution == "" && pend.Attribution != "" {
		ri.HandlerAttribution = pend.Attribution
	}
	delete(sv.PendingItemApprovals, ri.ID)
}

// ItemBackgroundRunning reports an active subagent or background PTY command
// that outlived its tool step.
func ItemBackgroundRunning(it *RenderItem) bool {
	if it == nil {
		return false
	}
	if it.Kind == "subagent" {
		return agentproto.IsSubagentActiveStatus(it.Status)
	}
	return it.Background && isRunningCommand(it)
}

// RecomputeBackgroundRunningTools rebuilds the Background flag and the index of
// commands awaiting a model step from chronological item order after hydration.
func RecomputeBackgroundRunningTools(sv *SessionCore) {
	if sv == nil {
		return
	}
	sv.pendingBackgroundCommands = pendingBackgroundCommands{}
	seenModel := make(map[string]bool)
	for i := len(sv.Items) - 1; i >= 0; i-- {
		it := sv.Items[i]
		if it == nil {
			continue
		}
		if IsModelStepKind(it.Kind) {
			seenModel[it.TurnID] = true
			continue
		}
		if isRunningCommand(it) {
			if seenModel[it.TurnID] {
				it.Background = true
			}
			sv.UpdatePendingBackgroundCommand(it)
		}
	}
}

// SettleOvertakenThoughts completes thought items overtaken by a later completed
// step, repairing lost item_completed notifications without prematurely closing live thoughts.
func SettleOvertakenThoughts(sv *SessionCore, now time.Time) []StaleThought {
	if sv == nil || len(sv.Items) < 2 {
		return nil
	}
	var settled []StaleThought
	completedLater := false
	nextKind := ""
	var nextAt int64
	for i := len(sv.Items) - 1; i >= 0; i-- {
		it := sv.Items[i]
		if it == nil || it.Kind == "user" {
			// A mid-turn steer may land while the model is still thinking.
			continue
		}
		stepAt := it.StartedAtMs
		if stepAt <= 0 {
			stepAt = it.SentAtMs
		}
		if it.Kind == "thought" && !it.Completed && completedLater {
			it.Completed = true
			if it.Status == "" || it.Status == "running" {
				it.Status = "completed"
			}
			if it.DurationMs <= 0 && stepAt > 0 && nextAt > stepAt && nextAt <= now.UnixMilli() {
				it.DurationMs = nextAt - stepAt
			}
			settled = append(settled, StaleThought{
				ItemID:     it.ID,
				TurnID:     it.TurnID,
				NextKind:   nextKind,
				DurationMs: it.DurationMs,
			})
		} else if it.Completed && it.Status != "running" {
			completedLater = true
		}
		nextKind = it.Kind
		nextAt = stepAt
	}
	return settled
}

func sessionEngine(sess agentproto.Session) string {
	engine := agentproto.EngineForProfile(sess.UserSelection)
	if th, ok := sess.ActiveThread(); ok {
		if strings.TrimSpace(th.ProviderInstanceID) != "" {
			engine = agentproto.NormalizeEngine(th.ProviderInstanceID)
		} else if strings.TrimSpace(th.Driver) != "" {
			engine = agentproto.NormalizeEngine(th.Driver)
		}
	}
	return engine
}

// SessionUsesModelStepBackgroundPromotion reports whether moving to a new model step
// implicitly promotes still-running commands to background (true for PTY engines like Codex).
func SessionUsesModelStepBackgroundPromotion(sess agentproto.Session) bool {
	return agentproto.DefaultCapabilitiesForEngine(sessionEngine(sess)).PreserveBackgroundOnIdle
}

// FinalizeStaleTurnItemsForSession settles unfinished items when sess is no longer
// running, preserving background commands only when the engine and session state warrant it.
// When sess is still running, it settles leftover items from inactive historical turns.
func FinalizeStaleTurnItemsForSession(sv *SessionCore, sess agentproto.Session) bool {
	caps := agentproto.DefaultCapabilitiesForEngine(sessionEngine(sess))
	if sess.Status == "running" {
		activeTurnID := ""
		if sv != nil {
			activeTurnID = sv.ActiveTurnID
		}
		preserveSubagents := caps.PreserveBackgroundOnIdle || sess.BackgroundTaskCount > 0 || sess.BackgroundWakeupPending
		return FinalizeInactiveTurnItems(sv, activeTurnID, caps.PreserveBackgroundOnIdle, preserveSubagents)
	}
	preserveBg := true
	if sess.Status == "idle" &&
		!caps.PreserveBackgroundOnIdle &&
		sess.BackgroundTaskCount == 0 && !sess.BackgroundWakeupPending {
		preserveBg = false
	}
	return FinalizeStaleTurnItemsWithBg(sv, sess.Status, preserveBg)
}

// FinalizeInactiveTurnItems settles unfinished items belonging to inactive or
// settled historical turns while leaving activeTurnID untouched.
func FinalizeInactiveTurnItems(sv *SessionCore, activeTurnID string, preserveCompletedCommands, preserveCompletedSubagents bool) bool {
	if sv == nil {
		return false
	}
	changed := false
	activeID := strings.TrimSpace(activeTurnID)
	for _, it := range sv.Items {
		if it == nil || it.Completed {
			continue
		}
		tid := strings.TrimSpace(it.TurnID)
		if tid == "" || tid == activeID {
			continue
		}
		turnStatus := strings.ToLower(strings.TrimSpace(sv.TurnStatus[tid]))
		switch turnStatus {
		case "completed", "interrupted", "failed", "error":
		case "":
			if activeID == "" {
				continue
			}
		default:
			continue
		}
		if turnStatus == "completed" || turnStatus == "" {
			if it.Kind == "subagent" && preserveCompletedSubagents && ItemBackgroundRunning(it) {
				continue
			}
			if it.Kind == "command" && preserveCompletedCommands && ItemBackgroundRunning(it) {
				continue
			}
		}
		itemStatus := "completed"
		if turnStatus == "interrupted" {
			itemStatus = "interrupted"
		} else if (turnStatus == "failed" || turnStatus == "error") && it.Kind == "compaction" {
			itemStatus = "failed"
		}
		it.Completed = true
		it.Background = false
		if it.Status == "" || it.Status == "running" || it.Status == "inProgress" {
			it.Status = itemStatus
		}
		sv.UpdatePendingBackgroundCommand(it)
		if len(sv.Diag.StaleTools) > 0 {
			delete(sv.Diag.StaleTools, it.ID)
		}
		changed = true
	}
	return changed
}

// FinalizeStaleTurnItemsWithBg settles unfinished turn items for a non-running session status.
func FinalizeStaleTurnItemsWithBg(sv *SessionCore, sessionStatus string, preserveBackgroundOnIdle bool) bool {
	if sv == nil || sessionStatus == "" || sessionStatus == "running" {
		return false
	}
	changed := false
	if sv.ActiveTurnID != "" {
		sv.ActiveTurnID = ""
		changed = true
	}
	itemStatus := "completed"
	if sessionStatus == "interrupted" {
		if !sv.Interrupted {
			sv.Interrupted = true
			changed = true
		}
		itemStatus = "interrupted"
	}
	for _, it := range sv.Items {
		if it == nil || it.Completed {
			continue
		}
		if sessionStatus == "idle" && preserveBackgroundOnIdle && ItemBackgroundRunning(it) {
			continue
		}
		it.Completed = true
		it.Background = false
		if it.Status == "" || it.Status == "running" {
			it.Status = itemStatus
		}
		sv.UpdatePendingBackgroundCommand(it)
		if len(sv.Diag.StaleTools) > 0 {
			delete(sv.Diag.StaleTools, it.ID)
		}
		changed = true
	}
	return changed
}

// ClearSessionRetry clears any transient reconnect/retry banner state on sv.
func ClearSessionRetry(sv *SessionCore) {
	if sv == nil {
		return
	}
	sv.Hydration.RetryNotice = ""
	sv.Hydration.RetryAttempt = 0
	sv.Hydration.RetryMax = 0
}

// FindExistingReconcileTurnItem locates a matching render item (by ID or optimistic
// user match) when reconciling completed turn items into sv.
func FindExistingReconcileTurnItem(sv *SessionCore, turnID string, ti agentproto.TurnItem) (int, *RenderItem) {
	if ti.ID != "" {
		if existing := sv.LookupRenderItem(turnID, ti.ID); existing != nil {
			for idx, it := range sv.Items {
				if it == existing {
					return idx, existing
				}
			}
		}
	}
	if ti.Kind != "user" {
		return -1, nil
	}
	tiTrim := strings.TrimSpace(ti.Text)
	for idx, it := range sv.Items {
		if it == nil || it.Kind != "user" {
			continue
		}
		if DifferentClientMessages(it.ClientMessageID, ti.ClientMessageID) {
			continue
		}
		sameMessage := SameClientMessage(it.ClientMessageID, ti.ClientMessageID)
		if !sameMessage && it.TurnID != turnID && !(it.Optimistic && it.TurnID == "") {
			continue
		}
		if !sameMessage && (it.Phase == "steer") != (ti.Phase == "steer") && !(it.Optimistic && ti.Phase == "") {
			continue
		}
		if sameMessage || it.Optimistic || (tiTrim != "" && strings.TrimSpace(it.Text) == tiTrim) {
			if it.Optimistic && ti.ID != "" && sv.LookupRenderItem(turnID, ti.ID) == nil {
				_ = ItemKey(it)
				sv.UnindexRenderItemID(it.TurnID, it.ID)
				it.ID = ti.ID
				it.TurnID = turnID
				it.Optimistic = false
				sv.IndexRenderItem(it)
			}
			return idx, it
		}
	}
	return -1, nil
}

// IsRestrictedAnswerItem reports an item that replaces an answer the provider's safety
// moderation hid or blocked. The provider leaves the raw answer on the wire, so such an
// item must never hold the text that streamed before the restriction arrived.
func IsRestrictedAnswerItem(ri *RenderItem) bool {
	if ri == nil {
		return false
	}
	return agentproto.IsRestrictedAnswer(agentproto.TurnItem{Kind: ri.Kind, Source: ri.Source})
}

// RestrictAnswerItem turns existing into the notification that incoming describes and drops
// every trace of the answer it streamed or rendered before the provider restricted it.
func RestrictAnswerItem(existing *RenderItem, incoming agentproto.TurnItem) {
	if existing == nil {
		return
	}
	existing.Kind = agentproto.TurnItemKindNotification
	existing.Source = incoming.Source
	existing.Phase = ""
	existing.Text = ""
	existing.ThoughtSummary = ""
	existing.ThoughtText = ""
	existing.Output = ""
	existing.Query = ""
	existing.Citations = nil
	existing.Status = agentproto.SubagentStatusCompleted
	existing.Completed = true
	existing.Background = false
	existing.DetailMeta.DetailTruncated = false
	existing.DetailMeta.HasDetail = false
	existing.DetailMeta.DetailLoading = false
	existing.DetailMeta.DetailError = false
	if incoming.StartedAtMs > 0 {
		existing.StartedAtMs = incoming.StartedAtMs
	}
	if incoming.CompletedAtMs > 0 {
		existing.CompletedAtMs = incoming.CompletedAtMs
	}
	if incoming.DurationMs > 0 {
		existing.DurationMs = incoming.DurationMs
	}
}

// MergeCompletedTurnItem merges authoritative fields from ti into existing in place.
func MergeCompletedTurnItem(sv *SessionCore, ev agentproto.SessionEvent, ti agentproto.TurnItem, existing *RenderItem) {
	if agentproto.IsRestrictedAnswer(ti) {
		mergeRestrictedAnswerItem(sv, ev, ti, existing)
		return
	}
	if existing.TurnID == "" {
		existing.TurnID = ev.TurnID
		sv.IndexRenderItem(existing)
	}
	if existing.Phase == "" && ti.Phase != "" {
		existing.Phase = ti.Phase
	}
	if existing.Source == "" && ti.Source != "" {
		existing.Source = ti.Source
	}
	if existing.ProcessID == "" && ti.ProcessID != "" {
		existing.ProcessID = ti.ProcessID
	}
	if ti.Kind == "commentary" && existing.Kind == "assistant" {
		existing.Kind = "commentary"
	}
	preferIncoming := ShouldPreferIncomingText(existing.Text, ti.Text)
	if ti.Kind == "user" {
		preferIncoming = PreferIncomingUserText(existing.Text, ti.Text)
	}
	if preferIncoming {
		existing.Text = ti.Text
	}
	if ShouldPreferIncomingText(existing.ThoughtSummary, ti.ThoughtSummary) {
		existing.ThoughtSummary = ti.ThoughtSummary
	}
	if ShouldPreferIncomingText(existing.ThoughtText, ti.ThoughtText) {
		existing.ThoughtText = ti.ThoughtText
	}
	mergeCompletedTurnToolMeta(existing, ti)
	if ti.Status == "failed" || ti.Status == "interrupted" || ti.Status == "completed" {
		if ti.Status == "failed" || ti.Status == "interrupted" {
			if existing.Status == "" || existing.Status == "running" || existing.Status == "completed" {
				existing.Status = ti.Status
			}
		} else if existing.Status == "" || existing.Status == "running" {
			existing.Status = "completed"
		}
		existing.Completed = true
		existing.Background = false
		if len(sv.Diag.StaleTools) > 0 {
			delete(sv.Diag.StaleTools, existing.ID)
		}
	}
	if ti.Kind == "subagent" {
		if ti.Text != "" {
			existing.Text = ti.Text
		}
		if ti.StartedAtMs > 0 {
			existing.StartedAtMs = ti.StartedAtMs
		}
		if ti.CompletedAtMs > 0 {
			existing.CompletedAtMs = ti.CompletedAtMs
		}
		if ti.DurationMs > 0 {
			existing.DurationMs = ti.DurationMs
		}
		if ti.Status != "" {
			existing.Status = ti.Status
			existing.Completed = agentproto.IsSubagentSettledStatus(ti.Status)
		}
	}
	mergeCompletedTurnAttachments(existing, ti)
	ApplyPendingItemApproval(sv, existing)
	sv.UpdatePendingBackgroundCommand(existing)
}

// mergeRestrictedAnswerItem turns existing into the notification a restricted answer
// completes as. It merges identity only: the generic merge would copy the raw answer text
// that the provider still sends on the wire.
func mergeRestrictedAnswerItem(sv *SessionCore, ev agentproto.SessionEvent, ti agentproto.TurnItem, existing *RenderItem) {
	RestrictAnswerItem(existing, ti)
	if existing.TurnID == "" {
		existing.TurnID = ev.TurnID
		sv.IndexRenderItem(existing)
	}
	if existing.ProcessID == "" && ti.ProcessID != "" {
		existing.ProcessID = ti.ProcessID
	}
	if len(sv.Diag.StaleTools) > 0 {
		delete(sv.Diag.StaleTools, existing.ID)
	}
}

func mergeCompletedTurnToolMeta(existing *RenderItem, ti agentproto.TurnItem) {
	if existing.Command == "" && ti.Command != "" {
		existing.Command = agentproto.UnwrapShellCommand(ti.Command)
	}
	if existing.Cwd == "" && ti.Cwd != "" {
		existing.Cwd = ti.Cwd
	}
	if existing.Output == "" && ti.Output != "" {
		existing.Output = ti.Output
	}
	if existing.ExitCode == nil && ti.ExitCode != nil {
		v := *ti.ExitCode
		existing.ExitCode = &v
	}
	if len(existing.Actions) == 0 && len(ti.Actions) > 0 {
		acts := append([]agentproto.CommandActionMeta(nil), ti.Actions...)
		for k := range acts {
			if acts[k].Command != "" {
				acts[k].Command = agentproto.UnwrapShellCommand(acts[k].Command)
			}
		}
		existing.Actions = acts
	}
	if len(existing.Changes) == 0 && len(ti.Changes) > 0 {
		existing.Changes = append([]agentproto.FileChangeMeta(nil), ti.Changes...)
	}
	if existing.ToolServer == "" && ti.ToolServer != "" {
		existing.ToolServer = ti.ToolServer
	}
	if existing.ToolName == "" && ti.ToolName != "" {
		existing.ToolName = ti.ToolName
	}
	if existing.McpApp == nil && ti.McpApp != nil {
		existing.McpApp = ti.McpApp.Clone()
	} else if existing.McpApp != nil && ti.McpApp != nil && !existing.McpApp.Snapshot && ti.McpApp.Snapshot {
		existing.McpApp.Snapshot = true
	}
	if existing.Query == "" && ti.Query != "" {
		existing.Query = ti.Query
	}
	if existing.StartedAtMs <= 0 && ti.StartedAtMs > 0 {
		existing.StartedAtMs = ti.StartedAtMs
	}
	if existing.CompletedAtMs <= 0 && ti.CompletedAtMs > 0 {
		existing.CompletedAtMs = ti.CompletedAtMs
	}
	if existing.DurationMs <= 0 && ti.DurationMs > 0 {
		existing.DurationMs = ti.DurationMs
	}
	if existing.DetailMeta.CompactedFromTokens <= 0 && ti.CompactedFromTokens > 0 {
		existing.DetailMeta.CompactedFromTokens = ti.CompactedFromTokens
	}
	if existing.Status != "failed" && existing.Status != "interrupted" &&
		existing.DetailMeta.CompactedToTokens <= 0 && ti.CompactedToTokens > 0 {
		existing.DetailMeta.CompactedToTokens = ti.CompactedToTokens
	}
}

func mergeCompletedTurnAttachments(existing *RenderItem, ti agentproto.TurnItem) {
	if len(existing.Attachments) == 0 && len(ti.Attachments) > 0 {
		existing.Attachments = CloneStrings(ti.Attachments)
	}
	if len(existing.Media) == 0 && len(ti.Media) > 0 {
		existing.Media = CloneMedia(ti.Media)
	}
	if len(existing.Skills) == 0 && len(ti.Skills) > 0 {
		existing.Skills = CloneSkills(ti.Skills)
	}
	if len(existing.Mentions) == 0 && len(ti.Mentions) > 0 {
		existing.Mentions = CloneMentions(ti.Mentions)
	}
	if existing.Citations == nil && ti.Citations != nil {
		existing.Citations = CloneCitations(ti.Citations)
	}
	if len(ti.Subagents) > 0 {
		existing.Subagents = CloneSubagents(ti.Subagents)
	}
	if len(ti.SystemEvents) > 0 {
		existing.SystemEvents = agentproto.ClonePendingSystemEventSlice(ti.SystemEvents)
	}
	if ti.AnsweredInput != nil {
		if existing.AnsweredInput == nil {
			existing.AnsweredInput = CloneAnsweredInputRecord(ti.AnsweredInput)
		} else if len(ti.AnsweredInput.ExtensionOverlays) > 0 {
			if existing.AnsweredInput.ExtensionOverlays == nil {
				existing.AnsweredInput.ExtensionOverlays = make(map[string]*agentproto.TurnItemOverlay, len(ti.AnsweredInput.ExtensionOverlays))
			}
			for k, ov := range ti.AnsweredInput.ExtensionOverlays {
				if ov != nil {
					existing.AnsweredInput.ExtensionOverlays[k] = ov.Clone()
				}
			}
		}
	}
	if len(ti.ExtensionOverlays) > 0 {
		if existing.ExtensionOverlays == nil {
			existing.ExtensionOverlays = make(map[string]*agentproto.TurnItemOverlay, len(ti.ExtensionOverlays))
		}
		for k, ov := range ti.ExtensionOverlays {
			if ov != nil {
				existing.ExtensionOverlays[k] = ov.Clone()
			}
		}
	}
}

type reconcileTurnCtx struct {
	ev           agentproto.SessionEvent
	items        []agentproto.TurnItem
	minInsertIdx int
	turnStartMs  int64
	opts         ReconcileTurnOpts
}

func insertCompletedTurnItem(sv *SessionCore, rc *reconcileTurnCtx, i int) {
	ti := rc.items[i]
	insIdx := -1
	for j := i + 1; j < len(rc.items); j++ {
		if laterIdx, later := FindExistingReconcileTurnItem(sv, rc.ev.TurnID, rc.items[j]); later != nil && laterIdx >= rc.minInsertIdx {
			insIdx = laterIdx
			break
		}
	}
	if insIdx < 0 {
		afterTurnIdx := -1
		for idx, it := range sv.Items {
			if it != nil && it.TurnID == rc.ev.TurnID {
				afterTurnIdx = idx + 1
			}
		}
		if afterTurnIdx >= 0 {
			insIdx = max(rc.minInsertIdx, afterTurnIdx)
		} else {
			insIdx = max(rc.minInsertIdx, len(sv.Items))
		}
	}
	if insIdx > len(sv.Items) {
		insIdx = len(sv.Items)
	}

	var exitCode *int32
	if ti.ExitCode != nil {
		v := *ti.ExitCode
		exitCode = &v
	}
	status := ti.Status
	isBackgroundCmd := false
	if rc.ev.Status == "completed" && ti.Kind == "command" && status == "running" {
		for j := i + 1; j < len(rc.items); j++ {
			if IsModelStepKind(rc.items[j].Kind) {
				isBackgroundCmd = true
				break
			}
		}
	}
	if ti.Kind == agentproto.TurnItemKindNotification {
		if status == "" || status == "running" {
			status = agentproto.SubagentStatusCompleted
		}
	} else if ti.Kind != "subagent" && !isBackgroundCmd && (status == "" || status == "running") {
		switch {
		case rc.ev.Status == "interrupted":
			status = "interrupted"
		case rc.ev.Status == "failed" && ti.Kind == "compaction":
			status = "failed"
		default:
			status = "completed"
		}
	} else if ti.Kind == "subagent" && status == "" {
		status = "completed"
	}
	acts := append([]agentproto.CommandActionMeta(nil), ti.Actions...)
	for k := range acts {
		if acts[k].Command != "" {
			acts[k].Command = agentproto.UnwrapShellCommand(acts[k].Command)
		}
	}
	id := ti.ID
	if id == "" && rc.opts.NextOptimisticID != nil {
		id = rc.opts.NextOptimisticID()
	}
	var sentAtMs int64
	if ti.Kind == "user" {
		sentAtMs = ti.StartedAtMs
		if sentAtMs <= 0 {
			sentAtMs = rc.turnStartMs
		}
	}
	ri := &RenderItem{
		ID:                 id,
		TurnID:             rc.ev.TurnID,
		Kind:               ti.Kind,
		Phase:              ti.Phase,
		Source:             ti.Source,
		ProcessID:          ti.ProcessID,
		Text:               ti.Text,
		ThoughtSummary:     ti.ThoughtSummary,
		ThoughtText:        ti.ThoughtText,
		Command:            agentproto.UnwrapShellCommand(ti.Command),
		Cwd:                ti.Cwd,
		Output:             ti.Output,
		ExitCode:           exitCode,
		Actions:            acts,
		Changes:            append([]agentproto.FileChangeMeta(nil), ti.Changes...),
		ToolServer:         ti.ToolServer,
		ToolName:           ti.ToolName,
		McpApp:             ti.McpApp.Clone(),
		Query:              ti.Query,
		Status:             status,
		Background:         isBackgroundCmd,
		StartedAtMs:        ti.StartedAtMs,
		CompletedAtMs:      ti.CompletedAtMs,
		DurationMs:         ti.DurationMs,
		SentAtMs:           sentAtMs,
		Completed:          status != "running" && !(ti.Kind == "subagent" && agentproto.IsSubagentActiveStatus(status)),
		Attachments:        CloneStrings(ti.Attachments),
		Media:              CloneMedia(ti.Media),
		Skills:             CloneSkills(ti.Skills),
		Mentions:           CloneMentions(ti.Mentions),
		Citations:          CloneCitations(ti.Citations),
		Subagents:          CloneSubagents(ti.Subagents),
		SystemEvents:       agentproto.ClonePendingSystemEventSlice(ti.SystemEvents),
		ApprovalOutcome:    ti.ApprovalOutcome,
		HandlerAttribution: ti.HandlerAttribution,
		AnsweredInput:      CloneAnsweredInputRecord(ti.AnsweredInput),
		ExtensionOverlays:  agentproto.CloneOverlayMap(ti.ExtensionOverlays),
		ClientMessageID:    ti.ClientMessageID,
		DetailMeta: RenderDetailMeta{
			CompactedFromTokens: ti.CompactedFromTokens,
			CompactedToTokens:   ti.CompactedToTokens,
			ScheduledTaskID:     ti.ScheduledTaskID,
			ScheduledTaskTitle:  ti.ScheduledTaskTitle,
			FreshContext:        ti.FreshContext,
		},
	}
	if agentproto.IsRestrictedAnswer(ti) {
		RestrictAnswerItem(ri, ti)
	}
	if ri.Kind == "compaction" && ri.Completed && rc.opts.OnCompactionCompleted != nil {
		rc.opts.OnCompactionCompleted(sv, ri)
	}
	ApplyPendingItemApproval(sv, ri)
	sv.Items = slices.Insert(sv.Items, insIdx, ri)
	sv.IndexRenderItem(ri)
	rc.minInsertIdx = insIdx + 1
}

// ReconcileTurnCompletedItems merges and inserts authoritative turn_completed items
// into sv in chronological order while preserving optimistic items and pending approvals.
func ReconcileTurnCompletedItems(sv *SessionCore, ev agentproto.SessionEvent, opts ReconcileTurnOpts) {
	if sv == nil || ev.TurnID == "" || len(ev.TurnItems) == 0 {
		return
	}
	filtered := make([]agentproto.TurnItem, 0, len(ev.TurnItems))
	for _, it := range ev.TurnItems {
		if agentproto.IsProviderRetryNotice(it) {
			continue
		}
		filtered = append(filtered, it)
	}
	if len(filtered) == 0 {
		return
	}
	ev.TurnItems = filtered
	if sv.ItemByID == nil {
		sv.ItemByID = make(map[string]*RenderItem, len(sv.Items)+len(ev.TurnItems))
	}
	if sv.ItemByTurnAndID == nil {
		sv.ItemByTurnAndID = make(map[string]*RenderItem, len(sv.Items)*2+len(ev.TurnItems)*2)
	}
	for _, it := range sv.Items {
		if it != nil {
			sv.IndexRenderItem(it)
		}
	}
	items := ev.TurnItems
	if ev.PromptDropped || len(ev.DiscardSteerIDs) > 0 || len(ev.DiscardItemIDs) > 0 {
		discard := make(map[string]bool, len(ev.DiscardSteerIDs)+len(ev.DiscardItemIDs))
		for _, id := range ev.DiscardSteerIDs {
			if clean := strings.TrimSpace(id); clean != "" {
				discard[clean] = true
			}
		}
		for _, id := range ev.DiscardItemIDs {
			if clean := strings.TrimSpace(id); clean != "" {
				discard[clean] = true
			}
		}
		filtered := make([]agentproto.TurnItem, 0, len(items))
		for _, item := range items {
			if item.ID != "" && discard[item.ID] {
				continue
			}
			if ev.PromptDropped && item.Kind == "user" && item.Phase != "steer" {
				continue
			}
			filtered = append(filtered, item)
		}
		items = filtered
	}
	if opts.NormalizeUserText != nil {
		cloned := false
		for i, item := range items {
			if item.Kind != "user" {
				continue
			}
			if text := opts.NormalizeUserText(item.Text); text != item.Text {
				if !cloned {
					items = slices.Clone(items)
					cloned = true
				}
				items[i].Text = text
			}
		}
	}

	var turnStartMs int64
	minInsertIdx := -1
	for idx, it := range sv.Items {
		if it != nil && it.TurnID == ev.TurnID {
			if minInsertIdx < 0 {
				minInsertIdx = idx
			}
			if it.Kind == "user" && it.SentAtMs > 0 && turnStartMs == 0 {
				turnStartMs = it.SentAtMs
			}
		}
	}
	if minInsertIdx < 0 {
		minInsertIdx = len(sv.Items)
	}

	rc := &reconcileTurnCtx{
		ev:           ev,
		items:        items,
		minInsertIdx: minInsertIdx,
		turnStartMs:  turnStartMs,
		opts:         opts,
	}
	for i, ti := range items {
		if idx, existing := FindExistingReconcileTurnItem(sv, ev.TurnID, ti); existing != nil {
			MergeCompletedTurnItem(sv, ev, ti, existing)
			if idx+1 > rc.minInsertIdx {
				rc.minInsertIdx = idx + 1
			}
			continue
		}
		insertCompletedTurnItem(sv, rc, i)
	}
}
