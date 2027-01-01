package chat

import (
	"strings"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	approvalsui "kong/internal/ui/chat/approvals"
	companionui "kong/internal/ui/chat/companion"
	toolcards "kong/internal/ui/chat/toolcards"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
)

func IsInternalSchedulerHandoffPrompt(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	return ResourceDiagnosticPromptIncident(trimmed) != "" || kit.IsSchedulerHandoffPromptPrefix(trimmed)
}

// TranslationItemSnapshot builds a translation snapshot from an agent render item.
func TranslationItemSnapshot(it *agentchat.RenderItem) translationui.ItemSnapshot {
	if it == nil {
		return translationui.ItemSnapshot{}
	}
	return translationui.ItemSnapshot{
		Key: agentchat.ItemKey(it), ID: it.ID, Kind: it.Kind, Status: it.Status,
		Text: it.Text, Completed: it.Completed, ExtensionOverlays: it.ExtensionOverlays,
	}
}

// translationPrefsForBlock returns the device settings that govern blockID.
func (a *Controller) translationPrefsForBlock(blockID string) prefs.TranslationPluginPreferences {
	if a == nil || a.Host == nil {
		return prefs.DefaultTranslationPluginPreferences()
	}
	return a.Host.Translation().PrefsForServer(a.Host.BlockWorkspaceServerIDByID(blockID))
}

// TranslationSnapshotForBlock stamps an item snapshot with the server that
// hosts the block so per-device translation settings resolve correctly.
func (a *Controller) TranslationSnapshotForBlock(blockID string, it *agentchat.RenderItem) translationui.ItemSnapshot {
	snap := TranslationItemSnapshot(it)
	if a != nil && a.Host != nil {
		snap.ServerID = a.Host.BlockWorkspaceServerIDByID(blockID)
	}
	return snap
}

// ResolvePendingRequestItemFallback merges fallback item metadata into a pending request.
func ResolvePendingRequestItemFallback(sv *SessionView, req agentproto.PendingRequest) agentproto.PendingRequest {
	if sv == nil || req.ItemID == "" {
		return req
	}
	it := sv.ItemByID[req.ItemID]
	if it == nil {
		for i := len(sv.Items) - 1; i >= 0; i-- {
			if sv.Items[i] != nil && sv.Items[i].ID == req.ItemID {
				it = sv.Items[i]
				break
			}
		}
	}
	if it == nil {
		return req
	}
	return approvalsui.MergePendingRequestItemFallback(req, it.Changes, it.Command, it.Cwd)
}

// asks is what the agent waits for, for the cards that ask it.
func (cp chatPane) asks() approvalsui.DeckRenderArgs {
	return approvalsui.DeckRenderArgs{
		Palette: cp.P, Tones: cp.Tones, Tx: cp.Tx, BlockID: cp.Blk.ID, SessionID: cp.sid,
		PendingRequests: func() []agentproto.PendingRequest {
			if cp.Sv == nil {
				return nil
			}
			return cp.Sv.PendingRequests
		},
		Draft: cp.Pv.ReqDeck.ApprovalDraft,
	}
}

// ToToolCardItem maps a chat render item into a toolcards.Item snapshot.
func ToToolCardItem(it *agentchat.RenderItem) toolcards.Item {
	if it == nil {
		return toolcards.Item{}
	}
	return toolcards.Item{
		ItemKey:            agentchat.ItemKey(it),
		ID:                 it.ID,
		TurnID:             it.TurnID,
		Kind:               it.Kind,
		Source:             it.Source,
		Text:               it.Text,
		Command:            it.Command,
		Cwd:                it.Cwd,
		Output:             it.Output,
		ExitCode:           it.ExitCode,
		Actions:            it.Actions,
		Changes:            it.Changes,
		Query:              it.Query,
		Status:             it.Status,
		Completed:          it.Completed,
		Media:              it.Media,
		Subagents:          it.Subagents,
		SchedulerEvent:     it.SchedulerEvent,
		ApprovalOutcome:    it.ApprovalOutcome,
		HandlerAttribution: it.HandlerAttribution,
		DetailTruncated:    it.DetailMeta.DetailTruncated,
		FoundCount:         it.DetailMeta.FoundCount,
	}
}

// stepCards is what the card of a step keeps in its chat.
type stepCards struct {
	look
	pv   *PaneView
	sv   *SessionView
	item *AgentRenderItem
}

// cardsOf is what the card of item keeps in this chat.
func (cp chatPane) cardsOf(item *AgentRenderItem) stepCards {
	return stepCards{cp.look, cp.Pv, cp.Sv, item}
}

// IsToolFullExpanded reports whether all of the card shows.
func (c stepCards) IsToolFullExpanded(itemKey, itemID string) bool {
	full := c.sv.Disclosures.ExpandedToolFull
	return (itemKey != "" && full[itemKey]) || (itemID != "" && full[itemID])
}

// SetToolFullExpanded shows all of the card, or its beginning.
func (c stepCards) SetToolFullExpanded(itemKey, itemID string, expanded bool) {
	c.sv.setToolFullExpanded(&AgentRenderItem{UIKey: itemKey, ID: itemID}, expanded)
}

// IsToolExpanded reports whether the card shows beneath its step.
func (c stepCards) IsToolExpanded(itemKey, itemID string) bool {
	open := c.sv.Disclosures.ExpandedTools
	return (itemKey != "" && open[itemKey]) || (itemID != "" && open[itemID])
}

// SetToolExpanded shows the card beneath its step, or only the step.
func (c stepCards) SetToolExpanded(itemKey, itemID string, expanded bool) {
	c.sv.setToolExpanded(&AgentRenderItem{UIKey: itemKey, ID: itemID}, expanded)
}

// ToolCard is where the card is scrolled to, and that it was just copied.
func (c stepCards) ToolCard(itemKey string) *toolcards.CardState {
	return c.sv.toolCard(c.pv.boxScrollKey(itemKey))
}

// PullItemDetail loads all that the step holds.
func (c stepCards) PullItemDetail(sessionID, turnID, itemID string) {
	c.item.DetailMeta.DetailError = false
	c.AgentPullItemDetail(sessionID, turnID, itemID)
}

// RenderItemPullStatus says that the rest of the step is being loaded.
func (c stepCards) RenderItemPullStatus(args toolcards.PullStatusArgs) {
	c.pullStatus(args.SessionID, c.sv, c.item)
}

// IsMergedGoalCompleted reports whether the card of the goal already says that
// itemID completed it.
func (c stepCards) IsMergedGoalCompleted(blockID, itemID string) bool {
	var sess agentproto.Session
	if blk := c.Host.EnsureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
		sess, _ = c.AgentFindSession(blk.SessionID)
	}
	merged, _ := AgentMergedGoalCompletedEvent(c.sv, c.EffectiveSessionGoal(c.sv, sess))
	return merged != nil && (merged == c.item || (merged.ID != "" && merged.ID == itemID))
}

// ToCompanionRenderItem maps an agentchat render item into companionui.RenderItem.
func ToCompanionRenderItem(it *agentchat.RenderItem) *companionui.RenderItem {
	if it == nil {
		return nil
	}
	return &companionui.RenderItem{
		ItemKey:       agentchat.ItemKey(it),
		ID:            it.ID,
		TurnID:        it.TurnID,
		Source:        it.Source,
		Text:          it.Text,
		Query:         it.Query,
		Output:        it.Output,
		Cwd:           it.Cwd,
		Status:        it.Status,
		StartedAtMs:   it.StartedAtMs,
		CompletedAtMs: it.CompletedAtMs,
		SentAtMs:      it.SentAtMs,
		DurationMs:    it.DurationMs,
		Subagents:     it.Subagents,
		SystemEvents:  it.SystemEvents,
	}
}

// ToCompanionRenderItems converts a slice of render items into companionui.RenderItems.
func ToCompanionRenderItems(items []*agentchat.RenderItem) []*companionui.RenderItem {
	out := make([]*companionui.RenderItem, len(items))
	for i, it := range items {
		out[i] = ToCompanionRenderItem(it)
	}
	return out
}

// SessionOverlayTarget implements translation overlay lookup against a SessionView.
type SessionOverlayTarget struct {
	Sv     *SessionView
	sessID string
}

// NewSessionOverlayTarget returns an overlay target for sv and sessionID.
func NewSessionOverlayTarget(sv *SessionView, sessionID string) *SessionOverlayTarget {
	return &SessionOverlayTarget{Sv: sv, sessID: sessionID}
}

// SessionID returns the session id for this overlay target.
func (t *SessionOverlayTarget) SessionID() string { return t.sessID }

// FindByID locates extension overlays for itemID.
func (t *SessionOverlayTarget) FindByID(itemID string) (*map[string]*agentproto.TurnItemOverlay, bool) {
	if target := t.Sv.LookupRenderItem("", itemID); target != nil {
		return &target.ExtensionOverlays, true
	}
	for _, it := range t.Sv.Items {
		if it != nil && it.ID == itemID {
			return &it.ExtensionOverlays, true
		}
	}
	return nil, false
}

// BumpContentSeq increments the underlying SessionView content sequence.
func (t *SessionOverlayTarget) BumpContentSeq() {
	if t != nil && t.Sv != nil {
		t.Sv.ContentSeq++
	}
}

func applyOverlayToMap(dst *map[string]*agentproto.TurnItemOverlay, pid string, ov *agentproto.TurnItemOverlay) bool {
	if dst == nil || ov == nil {
		return false
	}
	if *dst != nil {
		if cur := (*dst)[pid]; cur != nil && cur.UpdatedAtMs > 0 && ov.UpdatedAtMs > 0 && cur.UpdatedAtMs > ov.UpdatedAtMs {
			return false
		}
	}
	if strings.EqualFold(strings.TrimSpace(ov.Status), "canceled") {
		if *dst == nil || (*dst)[pid] == nil {
			return false
		}
		delete(*dst, pid)
		if len(*dst) == 0 {
			*dst = nil
		}
		return true
	}
	if *dst == nil {
		*dst = make(map[string]*agentproto.TurnItemOverlay, 1)
	}
	(*dst)[pid] = ov.Clone()
	return true
}

// ApplyRequestExtensionOverlay applies ov under pid onto matching PendingRequests,
// Disclosures.AnsweredUserInputs, and answered_input RenderItems in sv.
func ApplyRequestExtensionOverlay(sv *SessionView, requestID, pid string, ov *agentproto.TurnItemOverlay) bool {
	if sv == nil || strings.TrimSpace(requestID) == "" || ov == nil {
		return false
	}
	if strings.TrimSpace(pid) == "" {
		pid = translationui.PluginID
	}
	changed := false
	for i := range sv.PendingRequests {
		if sv.PendingRequests[i].ID == requestID {
			if applyOverlayToMap(&sv.PendingRequests[i].ExtensionOverlays, pid, ov) {
				changed = true
			}
		}
	}
	if sv.Disclosures.AnsweredUserInputs != nil {
		if rec, ok := sv.Disclosures.AnsweredUserInputs[requestID]; ok {
			if applyOverlayToMap(&rec.ExtensionOverlays, pid, ov) {
				sv.Disclosures.AnsweredUserInputs[requestID] = rec
				changed = true
			}
		}
	}
	ansItemID := agentproto.AnsweredInputTurnItemID(requestID)
	for _, it := range sv.Items {
		if it == nil || (it.ID != ansItemID && (it.AnsweredInput == nil || it.AnsweredInput.ID != requestID)) {
			continue
		}
		if applyOverlayToMap(&it.ExtensionOverlays, pid, ov) {
			changed = true
		}
		if it.AnsweredInput != nil {
			if applyOverlayToMap(&it.AnsweredInput.ExtensionOverlays, pid, ov) {
				changed = true
			}
		}
	}
	return changed
}

// ApplyRequestOverlay updates matching pending requests and answered cards in sv.
func (t *SessionOverlayTarget) ApplyRequestOverlay(requestID, pluginID string, ov *agentproto.TurnItemOverlay) bool {
	if t == nil || t.Sv == nil {
		return false
	}
	return ApplyRequestExtensionOverlay(t.Sv, requestID, pluginID, ov)
}

// FindAndNormalizeUser matches a user item and normalizes its displayed text when needed.
func (t *SessionOverlayTarget) FindAndNormalizeUser(want, rawWant, orig, rawOrig string) (*map[string]*agentproto.TurnItemOverlay, bool) {
	for i := len(t.Sv.Items) - 1; i >= 0; i-- {
		it := t.Sv.Items[i]
		if it == nil || it.Kind != "user" {
			continue
		}
		cur := strings.TrimSpace(it.Text)
		if cur == want || cur == rawWant || (orig != "" && cur == orig) || (rawOrig != "" && cur == rawOrig) {
			if want != "" && cur != want {
				it.Text = want
			}
			return &it.ExtensionOverlays, true
		}
	}
	return nil, false
}
