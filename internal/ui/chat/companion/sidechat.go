package companion

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode"

	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/locales"
)

// ParseSideChatCommand recognizes /btw at the start of a message, case-insensitively,
// while preserving multi-line prompts.
func ParseSideChatCommand(text string) (string, bool) {
	isSpace := func(r rune) bool { return r == '\ufeff' || (r != '\u0085' && unicode.IsSpace(r)) }
	text = strings.TrimFunc(text, isSpace)
	command, prompt := text, ""
	if end := strings.IndexFunc(text, isSpace); end >= 0 {
		command, prompt = text[:end], strings.TrimFunc(text[end:], isSpace)
	}
	lower := strings.ToLower(command)
	if len(command) != len(lower) || lower != "/btw" {
		return "", false
	}
	return prompt, true
}

// SideChatsFor returns active sidechats opened beside parentID sorted by creation time.
func (ctrl *Controller) SideChatsFor(parentID string) []agentproto.Session {
	if ctrl == nil || parentID == "" {
		return nil
	}
	var chats []agentproto.Session
	for _, sess := range ctrl.host.AllSessions() {
		if sess.IsSideChat() && sess.Lineage.ParentSessionID == parentID && sess.ArchivedAt == nil {
			chats = append(chats, sess)
		}
	}
	slices.SortStableFunc(chats, func(left, right agentproto.Session) int {
		switch {
		case left.CreatedAt < right.CreatedAt:
			return -1
		case left.CreatedAt > right.CreatedAt:
			return 1
		default:
			return strings.Compare(left.ID, right.ID)
		}
	})
	return chats
}

// SideChatDisabledReasonForSession returns a localized reason why parent cannot open a sidechat, or "".
func (ctrl *Controller) SideChatDisabledReasonForSession(tx locales.Messages, sess agentproto.Session, hasSession bool) string {
	if !hasSession || sess.ID == "" {
		return tx.AgentSideChatNeedsParentMessage()
	}
	if sess.IsHiddenChild() {
		return tx.AgentSideChatCannotNest()
	}
	if sess.ArchivedAt != nil {
		return tx.AgentSideChatParentMissing()
	}
	hasActivity := sess.ActiveNativeThreadID() != "" || sess.MessageCount > 0 || sess.Status == "running"
	if !hasActivity && ctrl != nil {
		snap := ctrl.host.SessionViewSnapshot(sess.ID)
		if snap.HasItems || snap.ActiveTurnID != "" || snap.Status == "running" {
			hasActivity = true
		}
	}
	if !hasActivity {
		return tx.AgentSideChatNeedsParentMessage()
	}
	return ""
}

// DraftSideChatPreviewSession builds a synthetic Session describing an unsent draft sidechat block.
func (ctrl *Controller) DraftSideChatPreviewSession(blockID string) (agentproto.Session, bool) {
	if ctrl == nil || blockID == "" {
		return agentproto.Session{}, false
	}
	blk, ok := ctrl.host.FindBlockIncludingHidden(blockID)
	if !ok || !blk.IsDraftSideChat {
		return agentproto.Session{}, false
	}
	parent, ok := ctrl.host.FindSession(blk.OwnerSessionID)
	if !ok {
		return agentproto.Session{}, false
	}
	sel, sandbox := ctrl.host.SessionShownSelection(parent)
	sel.ID, sel.ServerID, sel.DeviceRequirements = agentproto.ProfileSlotInherit, "", nil
	engine, model, effort, paneSandbox := ctrl.host.PanePickerOverrides(blockID)
	if engine != "" && agentproto.NormalizeEngine(engine) != agentproto.EngineForProfile(sel) {
		engine = agentproto.NormalizeEngine(engine)
		drv, inst := agentproto.DriverAndInstanceForEngine(engine)
		sel = agentproto.ExecutionProfile{ID: sel.ID, Driver: drv, ProviderInstanceID: inst}
	}
	if model != "" {
		sel.Model = model
	}
	if effort != "" {
		sel.Effort = effort
	}
	if paneSandbox != "" {
		sandbox = paneSandbox
	}
	if sandbox == "" {
		sandbox = agentproto.RuntimeModeFullAccess
	}
	return agentproto.Session{
		ProjectID:     parent.ProjectID,
		RuntimeMode:   sandbox,
		UserSelection: sel,
		Lineage: agentproto.SessionLineage{
			Kind:            agentproto.LineageKindSideChatFleeting,
			ParentSessionID: parent.ID,
		},
		SideChat: &agentproto.SideChatState{},
	}, true
}

// SideChatDisabledReason checks whether blockID is eligible to spawn a sidechat.
func (ctrl *Controller) SideChatDisabledReason(tx locales.Messages, blockID string) string {
	if ctrl == nil || blockID == "" {
		return tx.AgentSideChatNeedsParentMessage()
	}
	blk, ok := ctrl.host.BlockByID(blockID)
	if !ok {
		blk, ok = ctrl.host.FindBlockIncludingHidden(blockID)
	}
	if ok && blk.IsDraftSideChat {
		return tx.AgentSideChatCannotNest()
	}
	if !ok || blk.SessionID == "" {
		return tx.AgentSideChatNeedsParentMessage()
	}
	parent, found := ctrl.host.FindSession(blk.SessionID)
	return ctrl.SideChatDisabledReasonForSession(tx, parent, found)
}

// StartSideChat opens a sidechat from UI controls without altering the parent composer draft.
func (ctrl *Controller) StartSideChat(parentBlockID, prompt string) {
	ctrl.StartSideChatInternal(parentBlockID, "", prompt, false, nil)
}

// StartSideChatFromComposer opens a sidechat from a /btw composer submission.
func (ctrl *Controller) StartSideChatFromComposer(parentBlockID, rawCommand, prompt string) {
	ctrl.StartSideChatInternal(parentBlockID, rawCommand, prompt, true, nil)
}

// StartSideChatInternal validates parent readiness and either opens a blank draft tab or creates a sidechat session.
func (ctrl *Controller) StartSideChatInternal(parentBlockID, rawCommand, prompt string, fromComposer bool, onAccepted func()) {
	if ctrl == nil {
		return
	}
	blk, ok := ctrl.host.BlockByID(parentBlockID)
	if !ok {
		return
	}
	parentSessionID := blk.SessionID
	restoreComposerDraft := func() {
		if fromComposer {
			ctrl.host.RestoreComposerSideChatDraft(parentBlockID, rawCommand)
		}
	}
	tx := ctrl.host.Msg()
	if reason := ctrl.SideChatDisabledReason(tx, parentBlockID); reason != "" {
		restoreComposerDraft()
		ctrl.host.ActionBlockedToast(tx.AgentSideChatFleeting(), reason)
		ctrl.host.InvalidateAllWindows()
		return
	}
	parent, ok := ctrl.host.FindSession(parentSessionID)
	if !ok {
		restoreComposerDraft()
		return
	}
	payload, hasPayload := ctrl.host.PrepareComposerSideChatStart(parentBlockID, prompt, fromComposer)
	effectivePrompt := prompt
	if hasPayload {
		effectivePrompt = payload.Prompt
	}
	hasInput := strings.TrimSpace(effectivePrompt) != "" ||
		len(payload.Attachments) > 0 || len(payload.Media) > 0 ||
		len(payload.Skills) > 0 || len(payload.Mentions) > 0
	if !hasInput {
		if surfID := ctrl.host.OpenRightPanelSurface(parentBlockID, ""); surfID == "" {
			restoreComposerDraft()
			return
		}
		if onAccepted != nil {
			onAccepted()
		}
		if fromComposer {
			ctrl.host.ConsumeComposerSideChatDraft(parentBlockID, rawCommand, payload)
		}
		ctrl.host.InvalidateAllWindows()
		return
	}
	ctrl.dispatchSideChatStart(sideChatStartInput{
		parentBlockID:   parentBlockID,
		parentSessionID: parentSessionID,
		rawCommand:      rawCommand,
		prompt:          effectivePrompt,
		fromComposer:    fromComposer,
		hasInput:        hasInput,
		parent:          parent,
		payload:         payload,
		onAccepted:      onAccepted,
		restoreDraft:    restoreComposerDraft,
	})
}

// RequestDeleteSideChat opens the delete confirmation dialog for sess.
func (ctrl *Controller) RequestDeleteSideChat(sess agentproto.Session) {
	if ctrl == nil || sess.ID == "" {
		return
	}
	tx := ctrl.host.Msg()
	title := citation.PromptDisplayText(sess.Title)
	if title == "" {
		title = tx.AgentSideChatFleeting()
	}
	st := ctrl.host.SideChatDeleteConfirm()
	*st = SideChatDeleteConfirm{
		Open:      true,
		SessionID: sess.ID,
		Title:     title,
	}
	ctrl.host.InvalidateAllWindows()
}

// RootCompanionParentID walks up ParentSessionID to find the top-level owner session.
func (ctrl *Controller) RootCompanionParentID(sessionID string) string {
	cur := strings.TrimSpace(sessionID)
	if ctrl == nil {
		return cur
	}
	for depth := 0; depth < 8 && cur != ""; depth++ {
		sess, ok := ctrl.host.FindSession(cur)
		if !ok || !sess.IsHiddenChild() || strings.TrimSpace(sess.Lineage.ParentSessionID) == "" {
			break
		}
		cur = sess.Lineage.ParentSessionID
	}
	return cur
}

// ResolveSubagentSession locates an active subagent session by Kong session ID or provider thread ID.
func (ctrl *Controller) ResolveSubagentSession(sessionID, threadID string) (agentproto.Session, bool) {
	if ctrl == nil {
		return agentproto.Session{}, false
	}
	sid := strings.TrimSpace(sessionID)
	tid := strings.TrimSpace(threadID)
	if sid != "" {
		if sess, ok := ctrl.host.FindSession(sid); ok && sess.IsSubagent() {
			return sess, true
		}
	}
	if tid != "" {
		for _, sess := range ctrl.host.AllSessions() {
			subID := ""
			if sess.ProviderSubagent != nil {
				subID = sess.ProviderSubagent.SubagentID
			}
			if sess.IsSubagent() && sess.ArchivedAt == nil && (sess.ActiveNativeThreadID() == tid || subID == "codex:"+tid || subID == "antigravity:"+tid || strings.HasSuffix(subID, ":"+tid)) {
				return sess, true
			}
		}
	}
	return agentproto.Session{}, false
}

// IsOwnedCompanionChatBlock reports whether blockID is a companion chat split owned by rootParentID.
func (ctrl *Controller) IsOwnedCompanionChatBlock(blockID, rootParentID string) bool {
	if ctrl == nil || blockID == "" || rootParentID == "" {
		return false
	}
	blk, ok := ctrl.host.BlockByID(blockID)
	if !ok || !blk.KindIsAgentChat {
		return false
	}
	if ownerSess, _, comp, _ := ctrl.host.BlockOwnerSlot(blockID); comp && ownerSess == rootParentID {
		return true
	}
	if side, ok := ctrl.host.FindSession(blk.SessionID); ok && side.IsHiddenChild() && side.ArchivedAt == nil {
		return ctrl.RootCompanionParentID(side.ID) == rootParentID
	}
	for _, tabID := range blk.SideChatTabs {
		if side, ok := ctrl.host.FindSession(tabID); ok && side.IsHiddenChild() && side.ArchivedAt == nil && ctrl.RootCompanionParentID(side.ID) == rootParentID {
			return true
		}
	}
	return false
}

// FindCompanionSplitInWindow returns the block ID of an existing companion chat split in windowID.
func (ctrl *Controller) FindCompanionSplitInWindow(windowID, excludeBlockID, rootParentID string) string {
	if ctrl == nil || windowID == "" || rootParentID == "" {
		return ""
	}
	for _, id := range ctrl.layoutWindowLeafIDs(windowID) {
		if id == excludeBlockID {
			continue
		}
		if ctrl.IsOwnedCompanionChatBlock(id, rootParentID) {
			return id
		}
	}
	return ""
}

func (ctrl *Controller) layoutWindowLeafIDs(windowID string) []string {
	for _, blk := range ctrl.host.AllLayoutBlocks() {
		wID, leafIDs, ok := ctrl.host.WindowContainingBlock(blk.ID)
		if ok && wID == windowID {
			return leafIDs
		}
	}
	return nil
}

// OpenCompanionChatSplit opens a new 62:38 companion chat split beside rootBlockID.
func (ctrl *Controller) OpenCompanionChatSplit(parentWinID, rootBlockID, rootSessionID, childSessionID string) string {
	if ctrl == nil || parentWinID == "" || rootBlockID == "" || childSessionID == "" {
		return ""
	}
	ctrl.host.SetActiveWindowID(parentWinID)
	newID, ok := ctrl.host.SplitCompanionChatRight(parentWinID, rootBlockID, rootSessionID, childSessionID)
	if !ok || newID == "" {
		return ""
	}
	return ctrl.ActivateSideChatTab(parentWinID, newID, childSessionID)
}

// OpenSideChatPane opens or focuses sideChatID inside the parent's Right Panel tab strip.
func (ctrl *Controller) OpenSideChatPane(sideChatID, parentBlockID string) string {
	if ctrl == nil || sideChatID == "" {
		return ""
	}
	if winID, rpBlkID, surfID, subBlkID, found := ctrl.host.FindRightPanelSideChat(sideChatID); found {
		if !ctrl.host.ActivateRightPanelSideChat(winID, rpBlkID, surfID, subBlkID) {
			return ""
		}
		return subBlkID
	}
	parentWinID, _, ok := ctrl.host.WindowContainingBlock(parentBlockID)
	if !ok {
		return ""
	}
	parent, ok := ctrl.host.BlockByID(parentBlockID)
	if !ok || parent.SessionID == "" {
		return ""
	}
	if side, found := ctrl.host.FindSession(sideChatID); found && (!side.IsSideChat() || side.Lineage.ParentSessionID != parent.SessionID || side.ArchivedAt != nil) {
		return ""
	}
	ctrl.host.SetActiveWindowID(parentWinID)
	if surfID := ctrl.host.OpenRightPanelSurface(parentBlockID, sideChatID); surfID == "" {
		return ""
	}
	if _, _, _, subBlkID, found := ctrl.host.FindRightPanelSideChat(sideChatID); found {
		return subBlkID
	}
	return ""
}

// OpenSubagentPane opens or focuses a subagent thread in the root parent's right-hand companion split.
func (ctrl *Controller) OpenSubagentPane(sessionOrThreadID, preferredParentBlockID string) string {
	if ctrl == nil {
		return ""
	}
	sub, ok := ctrl.ResolveSubagentSession(sessionOrThreadID, sessionOrThreadID)
	if !ok || sub.ArchivedAt != nil {
		return ""
	}
	return ctrl.openBeside(sub.ID, ctrl.RootCompanionParentID(sub.ID), preferredParentBlockID)
}

// OpenHelperPane opens a chat that works for another one beside that chat, or
// goes to it where it is open already.
func (ctrl *Controller) OpenHelperPane(helperID, chatID, preferredParentBlockID string) string {
	if ctrl == nil {
		return ""
	}
	if sess, ok := ctrl.host.FindSession(helperID); !ok || sess.ArchivedAt != nil {
		return ""
	}
	return ctrl.openBeside(helperID, chatID, preferredParentBlockID)
}

// openBeside opens the chat childID in the split beside the chat rootID, as a
// tab when the split is there.
func (ctrl *Controller) openBeside(childID, rootID, preferredParentBlockID string) string {
	for _, blk := range ctrl.host.AllLayoutBlocks() {
		if blk.SessionID == childID || slices.Contains(blk.SideChatTabs, childID) {
			if winID, _, found := ctrl.host.WindowContainingBlock(blk.ID); found {
				return ctrl.ActivateSideChatTab(winID, blk.ID, childID)
			}
		}
	}
	if rootID == "" {
		return ""
	}
	var parentWinID, rootBlockID string
	if preferredParentBlockID != "" {
		if winID, _, found := ctrl.host.WindowContainingBlock(preferredParentBlockID); found {
			parentWinID = winID
			if b, ok := ctrl.host.BlockByID(preferredParentBlockID); ok && b.SessionID == rootID {
				rootBlockID = b.ID
			} else {
				rootBlockID = ctrl.host.ChatBlockForSessionInWindow(winID, rootID)
			}
		}
	}
	if parentWinID == "" {
		parentWinID = ctrl.host.ActiveWindowID()
		if parentWinID != "" {
			rootBlockID = ctrl.host.ChatBlockForSessionInWindow(parentWinID, rootID)
		}
	}
	if rootBlockID == "" {
		rootBlockID = ctrl.host.BindWorkspaceChat(rootID, preferredParentBlockID)
		if rootBlockID != "" {
			parentWinID, _, _ = ctrl.host.WindowContainingBlock(rootBlockID)
		}
	}
	if parentWinID == "" || rootBlockID == "" {
		return ""
	}
	// What works for a chat that is itself beside another one joins it there.
	if owner, _, beside, _ := ctrl.host.BlockOwnerSlot(rootBlockID); beside && owner != "" && owner != rootID {
		if id := ctrl.host.ChatBlockForSessionInWindow(parentWinID, owner); id != "" {
			rootID, rootBlockID = owner, id
		}
	}
	if existingID := ctrl.FindCompanionSplitInWindow(parentWinID, rootBlockID, rootID); existingID != "" {
		existing, _ := ctrl.host.BlockByID(existingID)
		ctrl.host.MarkCompanionBlockOwner(existingID, rootID, rootBlockID)
		tabs := slices.Clone(existing.SideChatTabs)
		if len(tabs) == 0 && existing.SessionID != "" {
			tabs = []string{existing.SessionID}
		}
		if !slices.Contains(tabs, childID) {
			tabs = append(tabs, childID)
		}
		ctrl.host.SetBlockSideChatTabs(existingID, tabs)
		return ctrl.ActivateSideChatTab(parentWinID, existingID, childID)
	}
	return ctrl.OpenCompanionChatSplit(parentWinID, rootBlockID, rootID, childID)
}

// ActivateSideChatTab focuses blockID, switches its displayed companion session if needed, and focuses composer.
func (ctrl *Controller) ActivateSideChatTab(winID, blockID, sessionID string) string {
	if ctrl == nil || !ctrl.host.FocusWorkspaceBlock(winID, blockID) {
		return ""
	}
	blk, ok := ctrl.host.BlockByID(blockID)
	if ok && blk.SessionID != sessionID {
		ctrl.host.SwitchBlockSession(blockID, sessionID)
	}
	ctrl.host.SyncAgentAttachments()
	ctrl.host.ClearWindowZoom(winID)
	if sess, ok := ctrl.host.FindSession(sessionID); !ok || !sess.IsProviderNativeSubagent() {
		ctrl.host.FocusPaneComposer(blockID)
	}
	ctrl.host.InvalidateAllWindows()
	return blockID
}

// CloseSideChatPaneBlock closes a standalone companion split block and syncs workspace state.
func (ctrl *Controller) CloseSideChatPaneBlock(blockID string) bool {
	if ctrl == nil || blockID == "" {
		return false
	}
	winID, _, ok := ctrl.host.WindowContainingBlock(blockID)
	if !ok {
		return false
	}
	prevWin := ctrl.host.ActiveWindowID()
	ctrl.host.SetActiveWindowID(winID)
	closed := ctrl.host.CloseBlockWithReplacement(winID, blockID)
	if prevWin != winID {
		ctrl.host.SetActiveWindowID(prevWin)
	}
	if closed {
		ctrl.host.SyncAgentAttachments()
		ctrl.host.InvalidateAllWindows()
	}
	return closed
}

// PruneSideChatTabs removes archived/deleted companion tabs and returns true when none remain.
func (ctrl *Controller) PruneSideChatTabs(blockID string) bool {
	if ctrl == nil || blockID == "" {
		return false
	}
	blk, ok := ctrl.host.BlockByID(blockID)
	if !ok || len(blk.SideChatTabs) == 0 {
		return false
	}
	index := slices.Index(blk.SideChatTabs, blk.SessionID)
	kept := slices.DeleteFunc(slices.Clone(blk.SideChatTabs), func(id string) bool {
		sess, found := ctrl.host.FindSession(id)
		return !found || sess.ArchivedAt != nil || !agentproto.WorksForChat(&sess)
	})
	if len(kept) == len(blk.SideChatTabs) {
		return false
	}
	ctrl.host.SetBlockSideChatTabs(blockID, kept)
	if len(kept) == 0 {
		return true
	}
	if !slices.Contains(kept, blk.SessionID) {
		ctrl.host.ResetAndSwitchBlockSession(blockID, kept[min(max(0, index), len(kept)-1)])
		ctrl.host.SyncAgentAttachments()
	}
	return false
}

// FocusSessionBlock focuses an existing pane or binds the active pane to sessionID.
func (ctrl *Controller) FocusSessionBlock(sessionID string) {
	if ctrl == nil || sessionID == "" {
		return
	}
	ctrl.host.BindActivePaneToSession(sessionID)
}

// DiscardUnusedSideChat cleans up a fleeting sidechat that closed before receiving any response.
func (ctrl *Controller) DiscardUnusedSideChat(sessionID string) {
	if ctrl == nil || sessionID == "" {
		return
	}
	sid, _ := ctrl.host.SplitServerEntityID(sessionID)
	gen := ctrl.host.ServerGenFor(sid)
	ctrl.host.RunAgentRPC(func() {
		ctx := context.Background()
		var out struct {
			Index   *agentproto.IndexSnapshot `json:"index,omitempty"`
			Deleted bool                      `json:"deleted"`
		}
		err := ctrl.host.CallAgentRPC(ctx, sid, "agent.sidechat.close", map[string]any{"session_id": sessionID}, &out)
		ctrl.host.RunMain(func() {
			if ctrl.host.ServerGenFor(sid) != gen || err != nil {
				return
			}
			ctrl.host.ApplySideChatClose(sid, sessionID, out.Index, out.Deleted)
		})
	})
}

// PromoteSideChat detaches a sidechat into a standalone top-level session in place and opens it in the main pane.
func (ctrl *Controller) PromoteSideChat(sessionID string) {
	if ctrl == nil || sessionID == "" {
		return
	}
	opKey, ok := ctrl.host.BeginPendingAction("sidechat_promote", sessionID, 12*time.Second)
	if !ok {
		return
	}
	sid, _ := ctrl.host.SplitServerEntityID(sessionID)
	gen := ctrl.host.ServerGenFor(sid)
	ctrl.host.RunAgentRPC(func() {
		ctx := context.Background()
		var out struct {
			Session agentproto.Session        `json:"session"`
			Index   *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		err := ctrl.host.CallAgentRPC(ctx, sid, "agent.sidechat.promote", map[string]any{"session_id": sessionID}, &out)
		ctrl.host.RunMain(func() {
			ctrl.host.FinishPendingOp(opKey)
			if ctrl.host.ServerGenFor(sid) != gen {
				return
			}
			if err != nil {
				ctrl.host.QueueErrorToast(err)
				return
			}
			promotedID := out.Session.ID
			if promotedID == "" {
				promotedID = sessionID
			}
			rehydrate := out.Session.SideChat != nil && out.Session.SideChat.ForkedFromParent
			ctrl.host.ApplySideChatPromote(sid, promotedID, out.Index, rehydrate)
			ctrl.host.QueueToast("success", ctrl.host.Msg().AgentSideChatPromoteDone(), "")
		})
	})
}

// MergeBackSideChat stages the sidechat delta onto its parent session's next turn.
func (ctrl *Controller) MergeBackSideChat(sessionID string) {
	if ctrl == nil || sessionID == "" {
		return
	}
	opKey, ok := ctrl.host.BeginPendingAction("sidechat_merge_back", sessionID, 30*time.Second)
	if !ok {
		return
	}
	sid, _ := ctrl.host.SplitServerEntityID(sessionID)
	gen := ctrl.host.ServerGenFor(sid)
	ctrl.host.RunAgentRPC(func() {
		ctx := context.Background()
		var out struct {
			Session agentproto.Session        `json:"session"`
			Index   *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		err := ctrl.host.CallAgentRPC(ctx, sid, "agent.sidechat.merge_back", map[string]any{"session_id": sessionID}, &out)
		ctrl.host.RunMain(func() {
			ctrl.host.FinishPendingOp(opKey)
			if ctrl.host.ServerGenFor(sid) != gen {
				return
			}
			if err != nil {
				ctrl.host.QueueErrorToast(err)
				return
			}
			ctrl.host.RecordMutationAgentIndex(sid, out.Index)
			ctrl.host.InvalidateAllWindows()
			_ = out.Session
			ctrl.host.QueueToast("success", ctrl.host.Msg().AgentSideChatBringBackDone(), "")
		})
	})
}

// CancelMergeBackSideChat removes a queued merge-back from the parent session.
func (ctrl *Controller) CancelMergeBackSideChat(sessionID string) {
	if ctrl == nil || sessionID == "" {
		return
	}
	opKey, ok := ctrl.host.BeginPendingAction("sidechat_merge_back_cancel", sessionID, 12*time.Second)
	if !ok {
		return
	}
	sid, _ := ctrl.host.SplitServerEntityID(sessionID)
	gen := ctrl.host.ServerGenFor(sid)
	ctrl.host.RunAgentRPC(func() {
		ctx := context.Background()
		var out struct {
			Session agentproto.Session        `json:"session"`
			Index   *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		err := ctrl.host.CallAgentRPC(ctx, sid, "agent.sidechat.merge_back.cancel", map[string]any{"session_id": sessionID}, &out)
		ctrl.host.RunMain(func() {
			ctrl.host.FinishPendingOp(opKey)
			if ctrl.host.ServerGenFor(sid) != gen {
				return
			}
			if err != nil {
				ctrl.host.QueueErrorToast(err)
				return
			}
			ctrl.host.RecordMutationAgentIndex(sid, out.Index)
			ctrl.host.QueueToast("success", ctrl.host.Msg().AgentSideChatBringBackCanceled(), "")
			ctrl.host.InvalidateAllWindows()
		})
	})
}

// SideChatBlockFor returns the block ID currently displaying sessionID, including Right Panel tabs.
func (ctrl *Controller) SideChatBlockFor(sessionID string) string {
	if ctrl == nil || sessionID == "" {
		return ""
	}
	if _, _, _, subBlkID, found := ctrl.host.FindRightPanelSideChat(sessionID); found && subBlkID != "" {
		return subBlkID
	}
	for _, blk := range ctrl.host.AllLayoutBlocks() {
		if blk.SessionID == sessionID || slices.Contains(blk.SideChatTabs, sessionID) {
			return blk.ID
		}
	}
	return ""
}

// IsSessionBoundInWorkspace reports whether sessionID is open in any workspace leaf or companion tab.
func (ctrl *Controller) IsSessionBoundInWorkspace(sessionID string) bool {
	if ctrl == nil || sessionID == "" {
		return false
	}
	for _, blk := range ctrl.host.AllLayoutBlocks() {
		if _, _, found := ctrl.host.WindowContainingBlock(blk.ID); !found {
			continue
		}
		if blk.SessionID == sessionID || slices.Contains(blk.SideChatTabs, sessionID) {
			return true
		}
	}
	return false
}

// SubagentParentNavigate jumps to a subagent's parent pane (or companion split if parent is also a subagent).
func (ctrl *Controller) SubagentParentNavigate(parent agentproto.Session, blockID string) {
	if ctrl == nil || parent.ID == "" {
		return
	}
	if parent.IsSubagent() {
		ctrl.OpenSubagentPane(parent.ID, blockID)
		return
	}
	ctrl.FocusSessionBlock(parent.ID)
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
