package chat

import (
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	"kong/internal/pathfmt"
	approvalsui "kong/internal/ui/chat/approvals"
	companionui "kong/internal/ui/chat/companion"
	toolcards "kong/internal/ui/chat/toolcards"
	translationui "kong/internal/ui/chat/translation"
	voiceui "kong/internal/ui/chat/voice"
	"kong/internal/ui/kit"
	"kong/locales"

	"github.com/egoist/mygo/ui"
)

func IsInternalSchedulerHandoffPrompt(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	return ResourceDiagnosticPromptIncident(trimmed) != "" || kit.IsSchedulerHandoffPromptPrefix(trimmed)
}

type ScheduledPromptCardArgs struct {
	Tones       kit.AgentTones
	P           kit.Palette
	Tx          locales.Messages
	Sv          *SessionView
	Pv          *PaneView
	BlockID     string
	SessionID   string
	ProjectRoot string
	Item        *AgentRenderItem
	PaneW       float32
}

func (a *Controller) cacheAgentCodeLink(pv *PaneView, code, url string, ok bool) {
	if pv == nil {
		return
	}
	if pv.MdLayout.CodeLinkCache == nil {
		pv.MdLayout.CodeLinkCache = make(map[string]AgentCodeLinkCacheEntry, 64)
	}
	if len(pv.MdLayout.CodeLinkCache) >= 2048 {
		clear(pv.MdLayout.CodeLinkCache)
	}
	pv.MdLayout.CodeLinkCache[code] = AgentCodeLinkCacheEntry{Url: url, Ok: ok}
}

// InvalidateCodeLinkCachesForServer clears cached code-link lookups bound to serverID.
func (a *Controller) InvalidateCodeLinkCachesForServer(serverID string) {
	if a == nil || len(a.State.Panes) == 0 {
		return
	}
	sid := pathfmt.NormalizeServerID(serverID)
	var blocks map[string]*kit.UIBlock
	if wl := a.Host.WorkspaceLayout(); wl != nil {
		blocks = wl.Blocks
	}
	for blockID, pv := range a.State.Panes {
		if pv == nil || len(pv.MdLayout.CodeLinkCache) == 0 {
			continue
		}
		if pv.MdLayout.CodeLinkCacheServerID != "" {
			if pathfmt.NormalizeServerID(pv.MdLayout.CodeLinkCacheServerID) == sid {
				clear(pv.MdLayout.CodeLinkCache)
			}
			continue
		}
		if blocks != nil {
			if blk := blocks[blockID]; blk != nil && a.Host.BlockWorkspaceServerID(blk) == sid {
				clear(pv.MdLayout.CodeLinkCache)
			}
		}
	}
}

func builtInTranslateSelectionAction(a *Controller, tx locales.Messages, _ *kit.UIBlock, _ *PaneView, sel ChatSelectionContext) *ChatSelectionAction {
	if a == nil || !a.Host.Translation().PrefsForSession(sel.SessionID).Enabled || strings.TrimSpace(sel.Text) == "" {
		return nil
	}
	label := tx.ChatTransActionTranslate()
	return &ChatSelectionAction{
		ID:       "translate",
		PluginID: translationui.PluginID,
		Label:    label,
		Tooltip:  label,
		Icon:     &kit.GlobeIcon,
		Accent:   false,
		Order:    20,
		OnInvoke: func(c *ui.Context, blk *kit.UIBlock, pv *PaneView, sel ChatSelectionContext) {
			anchor := sel.Bounds
			if pv != nil {
				chatCol := c.Resolve(pv.MdLayout.ChatColHandle)
				if (anchor.W <= 0 || anchor.H <= 0) && chatCol.Valid() {
					if b, ok := chatCol.SelectionBounds(); ok {
						anchor = b
					}
				}
				a.ClearCitationSelectionFor(pv)
				if chatCol.Valid() {
					chatCol.ClearSelection()
				}
				targetNodeID := a.Host.SelectionTranslationTargetNode(blk, pv, sel.SessionID)
				a.Host.Translation().StartPaneSelection(targetNodeID, &pv.TransUI, sel.Text, anchor)
				c.Invalidate()
				return
			}
			if sel.Clear != nil {
				sel.Clear()
			}
			targetBlk := blk
			if targetBlk == nil {
				targetBlk = sel.OwnerChat
			}
			if targetBlk == nil && sel.BlockID != "" {
				targetBlk = a.Host.EnsureLayout().Blocks[sel.BlockID]
			}
			targetNodeID := a.Host.SelectionTranslationTargetNode(targetBlk, nil, sel.SessionID)
			if st := a.EnsurePanelSelection(sel.BlockID); st != nil {
				if st.TransPopup != nil {
					st.TransPopup.CancelStream()
				}
				st.TransReqSeq++
				a.Host.Translation().RunSelection(
					targetNodeID, sel.Text, anchor, st.TransReqSeq,
					func(pop *translationui.SelectionPopup) { st.TransPopup = pop },
					func() *translationui.SelectionPopup { return st.TransPopup },
				)
			}
			c.Invalidate()
		},
	}
}

func builtInSpeakSelectionAction(a *Controller, tx locales.Messages, _ *kit.UIBlock, _ *PaneView, sel ChatSelectionContext) *ChatSelectionAction {
	if a == nil || !voiceui.HasSpeakableText(sel.Text) {
		return nil
	}
	if a.Host.Voice().IsSpeakingText(sel.Text) {
		lbl := tx.ChatSelectionStopSpeaking()
		return &ChatSelectionAction{
			ID:      "speak",
			Label:   lbl,
			Tooltip: tx.ChatSelectionStopSpeakingTip(),
			Icon:    &kit.SpeakerMutedIcon,
			Accent:  true,
			Order:   25,
			OnInvoke: func(c *ui.Context, _ *kit.UIBlock, _ *PaneView, _ ChatSelectionContext) {
				a.Host.Voice().StopSpeech(c)
			},
		}
	}
	lbl := tx.ChatSelectionSpeak()
	return &ChatSelectionAction{
		ID:      "speak",
		Label:   lbl,
		Tooltip: lbl,
		Icon:    &kit.SpeakerLoudIcon,
		Accent:  false,
		Order:   25,
		OnInvoke: func(c *ui.Context, _ *kit.UIBlock, _ *PaneView, selCtx ChatSelectionContext) {
			a.Host.Voice().ToggleSpeakText(c, selCtx.Text, "")
		},
	}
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

func (a *Controller) approvalDeckArgs(args AgentComposerDeckArgs) approvalsui.DeckRenderArgs {
	var blockID, sessionID string
	if args.Blk != nil {
		blockID = args.Blk.ID
		sessionID = args.Blk.SessionID
	}
	var pending []agentproto.PendingRequest
	if args.Sv != nil {
		pending = args.Sv.PendingRequests
	}
	var draft approvalsui.DraftState
	if args.Pv != nil {
		draft = args.Pv.ReqDeck.ApprovalDraft()
	}
	return approvalsui.DeckRenderArgs{
		Theme:           args.T,
		Palette:         args.P,
		Tones:           args.Tones,
		Tx:              args.Tx,
		BlockID:         blockID,
		SessionID:       sessionID,
		PendingRequests: pending,
		Draft:           draft,
		DisableMotion:   args.DisableMotion,
	}
}

// ToToolCardItem maps a chat render item into a toolcards.Item snapshot.
func ToToolCardItem(it *agentchat.RenderItem) *toolcards.Item {
	if it == nil {
		return nil
	}
	return &toolcards.Item{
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

// ToolCardSession implements toolcards.Session for a single chat session view and item.
type ToolCardSession struct {
	ctrl *Controller
	pv   *PaneView
	Sv   *SessionView
	Item *agentchat.RenderItem
}

// NewToolCardSession returns a *ToolCardSession for item as the pane pv draws it.
func NewToolCardSession(ctrl *Controller, pv *PaneView, sv *SessionView, item *agentchat.RenderItem) *ToolCardSession {
	return &ToolCardSession{ctrl: ctrl, pv: pv, Sv: sv, Item: item}
}

// IsToolFullExpanded reports whether tool details for itemKey or itemID are expanded.
func (s *ToolCardSession) IsToolFullExpanded(itemKey, itemID string) bool {
	if s == nil || s.Sv == nil || len(s.Sv.Disclosures.ExpandedToolFull) == 0 {
		return false
	}
	if itemKey != "" && s.Sv.Disclosures.ExpandedToolFull[itemKey] {
		return true
	}
	return itemID != "" && s.Sv.Disclosures.ExpandedToolFull[itemID]
}

// SetToolFullExpanded sets tool expansion state on the underlying session view.
func (s *ToolCardSession) SetToolFullExpanded(itemKey, itemID string, expanded bool) {
	if s == nil || s.Sv == nil {
		return
	}
	if s.Sv.Disclosures.ExpandedToolFull == nil {
		s.Sv.Disclosures.ExpandedToolFull = make(map[string]bool)
	}
	if expanded {
		if itemKey != "" {
			s.Sv.Disclosures.ExpandedToolFull[itemKey] = true
		}
		if itemID != "" {
			s.Sv.Disclosures.ExpandedToolFull[itemID] = true
		}
		return
	}
	if itemKey != "" {
		delete(s.Sv.Disclosures.ExpandedToolFull, itemKey)
	}
	if itemID != "" {
		delete(s.Sv.Disclosures.ExpandedToolFull, itemID)
	}
}

// IsToolExpanded reports whether a tool card row is expanded.
func (s *ToolCardSession) IsToolExpanded(itemKey, itemID string) bool {
	if s == nil || s.Sv == nil || len(s.Sv.Disclosures.ExpandedTools) == 0 {
		return false
	}
	if itemKey != "" && s.Sv.Disclosures.ExpandedTools[itemKey] {
		return true
	}
	return itemID != "" && s.Sv.Disclosures.ExpandedTools[itemID]
}

// SetToolExpanded updates collapsed/expanded state for a tool card row.
func (s *ToolCardSession) SetToolExpanded(itemKey, itemID string, expanded bool) {
	if s == nil || s.Sv == nil {
		return
	}
	if s.Sv.Disclosures.ExpandedTools == nil {
		s.Sv.Disclosures.ExpandedTools = make(map[string]bool)
	}
	if itemKey != "" {
		s.Sv.Disclosures.ExpandedTools[itemKey] = expanded
	}
	if itemID != "" {
		s.Sv.Disclosures.ExpandedTools[itemID] = expanded
	}
}

// ToolScrollState returns or allocates scroll state for key.
func (s *ToolCardSession) ToolScrollState(key string) *ui.ScrollState {
	return s.Sv.ToolScrollState(s.pv.boxScrollKey(key))
}

// PeekToolScrollState returns existing scroll state for key without allocating.
func (s *ToolCardSession) PeekToolScrollState(key string) *ui.ScrollState {
	if s == nil || s.Sv == nil || s.Sv.ToolScrolls == nil {
		return nil
	}
	return s.Sv.ToolScrolls[s.pv.boxScrollKey(key)]
}

// ToolCompactHeight returns cached compact height for key.
func (s *ToolCardSession) ToolCompactHeight(key string) float32 {
	if s == nil || s.Sv == nil || s.Sv.Disclosures.ToolCompactHeights == nil {
		return 0
	}
	return s.Sv.Disclosures.ToolCompactHeights[key]
}

// SetToolCompactHeight caches compact height for key.
func (s *ToolCardSession) SetToolCompactHeight(key string, h float32) {
	if s == nil || s.Sv == nil {
		return
	}
	if s.Sv.Disclosures.ToolCompactHeights == nil {
		s.Sv.Disclosures.ToolCompactHeights = make(map[string]float32)
	}
	s.Sv.Disclosures.ToolCompactHeights[key] = h
}

// CloseToolNavsForItem closes open navigation popovers for key.
func (s *ToolCardSession) CloseToolNavsForItem(key string) { s.Sv.CloseToolNavsForItem(key) }

// ToolNavOpenPtr returns the open-state pointer for navKey.
func (s *ToolCardSession) ToolNavOpenPtr(navKey string) *bool { return s.Sv.ToolNavOpenPtr(navKey) }

// ToggleToolNav toggles a tool card nav menu.
func (s *ToolCardSession) ToggleToolNav(navKey string) { s.Sv.ToggleToolNav(navKey) }

// ToolSectionOffset returns cached section scroll offset.
func (s *ToolCardSession) ToolSectionOffset(itemID string, idx int) float32 {
	return s.Sv.GetToolSectionOffset(itemID, idx)
}

// SetToolSectionOffsets stores section scroll offsets.
func (s *ToolCardSession) SetToolSectionOffsets(itemID string, offsets []float32) {
	s.Sv.SetToolSectionOffsets(itemID, offsets)
}

// CopiedToolState returns the last copied tool key and timestamp.
func (s *ToolCardSession) CopiedToolState() (string, time.Time) {
	if s == nil || s.Sv == nil {
		return "", time.Time{}
	}
	return s.Sv.Disclosures.CopiedToolKey, s.Sv.Disclosures.CopiedToolAt
}

// SetCopiedToolState stores the last copied tool key and timestamp.
func (s *ToolCardSession) SetCopiedToolState(key string, at time.Time) {
	if s == nil || s.Sv == nil {
		return
	}
	s.Sv.Disclosures.CopiedToolKey = key
	s.Sv.Disclosures.CopiedToolAt = at
}

// BumpDisclosureExpandSeq increments disclosure animation sequencing.
func (s *ToolCardSession) BumpDisclosureExpandSeq() {
	if s != nil && s.Sv != nil {
		s.Sv.Disclosures.DisclosureExpandSeq++
	}
}

// PullItemDetail triggers an asynchronous full-detail pull for a truncated item.
func (s *ToolCardSession) PullItemDetail(sessionID, turnID, itemID string) {
	if s == nil || s.ctrl == nil {
		return
	}
	if s.Item != nil {
		s.Item.DetailMeta.DetailError = false
	} else if s.Sv != nil {
		if target := s.Sv.LookupRenderItem(turnID, itemID); target != nil {
			target.DetailMeta.DetailError = false
		}
	}
	s.ctrl.AgentPullItemDetail(sessionID, turnID, itemID)
}

// RenderItemPullStatus renders inline pull-status progress for truncated items.
func (s *ToolCardSession) RenderItemPullStatus(c *ui.Context, args toolcards.PullStatusArgs) {
	if s == nil || s.ctrl == nil || s.Item == nil {
		return
	}
	s.ctrl.RenderAgentItemPullStatus(c, AgentItemPullStatusArgs{
		T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx,
		SessionID: args.SessionID, Sv: s.Sv, Item: s.Item, Key: args.Key,
	})
}

// IsMergedGoalCompleted reports whether itemID represents a merged goal-completed event.
func (s *ToolCardSession) IsMergedGoalCompleted(blockID, itemID string) bool {
	if s == nil || s.ctrl == nil || s.Sv == nil {
		return false
	}
	var sess agentproto.Session
	if blk := s.ctrl.Host.EnsureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
		sess, _ = s.ctrl.AgentFindSession(blk.SessionID)
	}
	mergedItem, _ := AgentMergedGoalCompletedEvent(s.Sv, s.ctrl.EffectiveSessionGoal(s.Sv, sess))
	return mergedItem != nil && ((s.Item != nil && mergedItem == s.Item) || (mergedItem.ID != "" && mergedItem.ID == itemID))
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
