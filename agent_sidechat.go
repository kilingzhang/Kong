package main

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"

	"kong/internal/agentsvc"
	"kong/locales"
)

type agentSideChatDeleteConfirm struct {
	open      bool
	sessionID string
	title     string
}

// parseCodexSideChatCommand recognizes /btw at the start of a message,
// case-insensitively, and keeps a multi-line prompt.
func parseAgentSideChatCommand(text string) (string, bool) {
	// Match ECMAScript's trim and whitespace character class.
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

// codexSideChatsFor returns the live side chats opened beside parentID.
func (a *app) agentSideChatsFor(parentID string) []agentsvc.Session {
	if parentID == "" {
		return nil
	}
	var chats []agentsvc.Session
	for _, sess := range a.agent.index.Sessions {
		if sess.IsSideChat() && sess.Lineage.ParentSessionID == parentID && sess.ArchivedAt == nil {
			chats = append(chats, sess)
		}
	}
	slices.SortStableFunc(chats, func(left, right agentsvc.Session) int {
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

func (a *app) agentSideChatDisabledReasonForSession(tx locales.Messages, sess agentsvc.Session, hasSession bool) string {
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
	if !hasActivity {
		if sv := a.agent.sessions[sess.ID]; sv != nil && (len(sv.items) > 0 || sv.activeTurnID != "" || sv.status == "running") {
			hasActivity = true
		}
	}
	if !hasActivity {
		return tx.AgentSideChatNeedsParentMessage()
	}
	return ""
}

func isDraftSideChatBlock(blk *UIBlock) bool {
	return blk != nil && blk.Kind == blockKindAgentChat && blk.Companion && blk.SessionID == "" && blk.OwnerSessionID != ""
}

func (a *app) draftSideChatPreviewSession(blk *UIBlock, pv *agentPaneView) (agentsvc.Session, bool) {
	if a == nil || !isDraftSideChatBlock(blk) {
		return agentsvc.Session{}, false
	}
	parent, ok := a.agentFindSession(blk.OwnerSessionID)
	if !ok {
		return agentsvc.Session{}, false
	}
	sel := parent.UserSelection
	sel.ID = agentsvc.ProfileSlotInherit
	sandbox := parent.RuntimeMode
	if pv != nil {
		if pv.pickerUI.modelOverride != "" {
			sel.Model = pv.pickerUI.modelOverride
		}
		if pv.pickerUI.effortOverride != "" {
			sel.Effort = pv.pickerUI.effortOverride
		}
		if pv.pickerUI.sandboxOverride != "" {
			sandbox = pv.pickerUI.sandboxOverride
		}
	}
	if sandbox == "" {
		sandbox = agentsvc.RuntimeModeFullAccess
	}
	return agentsvc.Session{
		ProjectID:     parent.ProjectID,
		RuntimeMode:   sandbox,
		UserSelection: sel,
		Lineage: agentsvc.SessionLineage{
			Kind:            agentsvc.LineageKindSideChatFleeting,
			ParentSessionID: parent.ID,
		},
		SideChat: &agentsvc.SideChatState{},
	}, true
}

func (a *app) findBlockIncludingHidden(blockID string) *UIBlock {
	if a == nil || blockID == "" {
		return nil
	}
	if a.layout != nil {
		if blk := a.layout.Blocks[blockID]; blk != nil {
			return blk
		}
	}
	for _, hidden := range a.paneMaps.hiddenRightPanels {
		if hidden == nil {
			continue
		}
		if hidden.Block != nil && hidden.Block.ID == blockID {
			return hidden.Block
		}
		if sub := hidden.SubBlocks[blockID]; sub != nil {
			return sub
		}
	}
	for _, stash := range a.term.sessionLayouts {
		if stash != nil && stash.Blocks[blockID] != nil {
			return stash.Blocks[blockID]
		}
	}
	return nil
}

func (a *app) agentSideChatDisabledReason(tx locales.Messages, blk *UIBlock) string {
	if isDraftSideChatBlock(blk) {
		return tx.AgentSideChatCannotNest()
	}
	if blk == nil || blk.SessionID == "" {
		return tx.AgentSideChatNeedsParentMessage()
	}
	parent, ok := a.agentFindSession(blk.SessionID)
	return a.agentSideChatDisabledReasonForSession(tx, parent, ok)
}

// codexStartSideChat opens a side chat from a UI control without altering or
// rejecting based on the parent composer's draft or attachments.
func (a *app) agentStartSideChat(parentBlockID, prompt string) {
	a.agentStartSideChatInternal(parentBlockID, "", prompt, false, nil)
}

// codexStartSideChatFromComposer opens a side chat from a /btw
// submission in the parent composer. It forwards any attached files, media,
// skills, mentions, and inline citations, and preserves the user's draft and
// composer context whenever creation is blocked or fails.
func (a *app) agentStartSideChatFromComposer(parentBlockID, rawCommand, prompt string) {
	a.agentStartSideChatInternal(parentBlockID, rawCommand, prompt, true, nil)
}

func (a *app) agentStartSideChatInternal(parentBlockID, rawCommand, prompt string, fromComposer bool, onAccepted func()) {
	wl := a.ensureLayout()
	blk := wl.Blocks[parentBlockID]
	if blk == nil {
		return
	}
	pv := a.agent.ensurePaneView(parentBlockID)
	parentSessionID := blk.SessionID
	stillOnParent := func() bool {
		current := wl.Blocks[parentBlockID]
		return current != nil && current.SessionID == parentSessionID && a.agent.panes[parentBlockID] == pv
	}
	restoreComposerDraft := func() {
		if !fromComposer || !stillOnParent() || strings.TrimSpace(rawCommand) == "" || pv.draft != "" {
			return
		}
		pv.draft = rawCommand
		pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: rawCommand}
		a.syncComposerDraftForPane(wl.Blocks[parentBlockID], pv)
		a.flushComposerDraftsNow()
	}
	tx := a.msg()
	if reason := a.agentSideChatDisabledReason(tx, blk); reason != "" {
		restoreComposerDraft()
		a.actionBlockedToast(tx.AgentSideChatFleeting(), reason)
		a.invalidateAllWindows()
		return
	}
	parent, ok := a.agentFindSession(blk.SessionID)
	if !ok {
		restoreComposerDraft()
		return
	}
	var (
		atts         []string
		media        []agentsvc.MediaInput
		skills       []agentsvc.SkillInput
		origMentions []agentsvc.MentionInput
		mentions     []agentsvc.MentionInput
	)
	if fromComposer {
		atts = cloneAgentStrings(pv.attachments)
		media = cloneAgentMedia(pv.media)
		skills = a.agentResolveSubmissionSkills(blk, pv, prompt, pv.selectedSkills)
		origMentions = cloneAgentMentions(pv.mentions)
		mergedMentions := origMentions
		if proj, ok := a.agentPaneProject(blk); ok {
			mergedMentions = agentMergeTypedFileMentions(prompt, proj.RootPath, mergedMentions)
		}
		mentions = agentPruneMentions(prompt, mergedMentions)
		if strings.TrimSpace(prompt) == "" && len(media) == 0 && len(atts) == 0 && len(skills) > 0 {
			prompt = agentPrepareSubmitText(pv, "")
		}
	}
	hasInput := strings.TrimSpace(prompt) != "" || len(atts) > 0 || len(media) > 0 || len(skills) > 0 || len(mentions) > 0
	if !hasInput {
		// Opening an empty fleeting side chat (e.g. bare /btw) opens a draft tab
		// without creating a real backend session until the first message is sent.
		if surfID := a.openRightPanelSurface(parentBlockID, rpKindSideChat, ""); surfID == "" {
			restoreComposerDraft()
			return
		}
		if onAccepted != nil {
			onAccepted()
		}
		if fromComposer && stillOnParent() && pv.draft == rawCommand {
			pv.draft = ""
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			pv.resetComposerTransientState()
			a.syncComposerDraftForPane(wl.Blocks[parentBlockID], pv)
			a.flushComposerDraftsNow()
		}
		a.invalidateAllWindows()
		return
	}
	key := agentPendingOpKey(agentPendingSideChat, parent.ID)
	if !a.beginAgentPendingOp(key, agentSideChatOpTimeout, "") {
		restoreComposerDraft()
		return
	}
	model, effort, sandbox, serviceTier := a.agentResolvePaneTurnOptions(blk, pv)
	opts := agentsvc.CreateSideChatOptions{
		ParentSessionID: parent.ID,
		Model:           model,
		ReasoningEffort: effort,
		RuntimeMode:     sandbox,
	}
	sid, _ := splitServerEntityID(parent.ID)
	recordOpenFailure := func(stage, sessionID string, err error) {
		if !a.diag.enabled.Load() {
			return
		}
		fields := diagnosticErrorFields(err)
		fields["stage"] = stage
		fields["server_id"] = sid
		fields["parent_session_id"] = parent.ID
		if sessionID != "" {
			fields["session_id"] = sessionID
		}
		a.recordDiag("agent", "sidechat.open_failed", fields)
	}
	startFinished := func(sess agentsvc.Session, err error) {
		a.finishAgentPendingOp(key)
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				recordOpenFailure("first_turn", sess.ID, err)
				a.agentDiscardUnusedSideChat(sess.ID)
				a.queueErrorToast(err)
			}
			restoreComposerDraft()
			a.invalidateAllWindows()
			return
		}
		if stillOnParent() {
			a.agentOpenSideChatPane(sess.ID, parentBlockID)
			if onAccepted != nil {
				onAccepted()
			}
			if fromComposer && pv.draft == rawCommand {
				pv.draft = ""
				pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
				if slices.Equal(pv.attachments, atts) {
					pv.attachments = nil
				}
				if slices.Equal(pv.media, media) {
					pv.media = nil
				}
				if slices.Equal(pv.selectedSkills, skills) {
					pv.selectedSkills = nil
				}
				if slices.Equal(pv.mentions, origMentions) {
					pv.mentions = nil
				}
				pv.resetComposerTransientState()
				a.syncComposerDraftForPane(wl.Blocks[parentBlockID], pv)
				a.flushComposerDraftsNow()
			}
		} else if !hasInput {
			recordOpenFailure("parent_view_changed", sess.ID, nil)
			a.agentDiscardUnusedSideChat(sess.ID)
		}
		a.invalidateAllWindows()
	}
	apply := func(sess agentsvc.Session, snap *agentsvc.IndexSnapshot) {
		a.recordMutationAgentIndex(sid, snap)
		if sess.ID != "" {
			a.inheritTranslationSessionOverride(parentSessionID, sess.ID)
		}
		if !hasInput {
			startFinished(sess, nil)
			return
		}
		startTurn := func(sendPrompt string) {
			a.submitAgentTurn(agentTurnSubmitRequest{
				SessionID: sess.ID, Prompt: sendPrompt,
				Model: model, Effort: effort, SandboxMode: sandbox, ServiceTier: serviceTier,
				Attachments: atts, Media: media, Skills: skills, Mentions: mentions,
				OnStart: func(err error) {
					startFinished(sess, err)
				},
			})
		}
		if sess.ID != "" && a.translationEnabledFor(sess.ID, sess.EffectiveEngine()) {
			in := chatBeforeSendInput{
				ServerID:  sid,
				SessionID: sess.ID,
				Engine:    sess.EffectiveEngine(),
				Prompt:    prompt,
			}
			run := func() {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				res, err := a.runChatBeforeSendTranslation(ctx, in)
				a.postTranslationUIUpdate(func() {
					if err != nil {
						startFinished(sess, err)
						return
					}
					a.recordPendingUserTranslation(sess.ID, "", res.SentPrompt, res.UserOverlay, res.ExtraContext)
					startTurn(res.SentPrompt)
				})
			}
			if a.winLifecycle.runtimeReady {
				go run()
			} else {
				run()
			}
			return
		}
		startTurn(prompt)
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentSideChatOpTimeout)
		defer cancel()
		var out struct {
			Session agentsvc.Session        `json:"session"`
			Index   *agentsvc.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.sidechat.create", opts, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				recordOpenFailure("connection_changed", out.Session.ID, err)
				a.finishAgentPendingOp(key)
				return
			}
			if err != nil {
				recordOpenFailure("create", "", err)
				a.finishAgentPendingOp(key)
				restoreComposerDraft()
				a.queueErrorToast(err)
				a.invalidateAllWindows()
				return
			}
			apply(out.Session, out.Index)
		})
	})
}

func (a *app) agentRequestDeleteSideChat(sess agentsvc.Session) {
	if sess.ID == "" {
		return
	}
	title := strings.TrimSpace(sess.Title)
	if title == "" {
		if sess.IsRetainedSideChat() {
			title = a.msg().AgentSideChatBranch()
		} else {
			title = a.msg().AgentSideChatFleeting()
		}
	}
	a.agent.mediaModals.sideChatDeleteConfirm = agentSideChatDeleteConfirm{
		open:      true,
		sessionID: sess.ID,
		title:     title,
	}
	a.invalidateAllWindows()
}

// codexRootCompanionParentID walks up ParentSessionID through side chats and
// subagents to find the top-level parent session that owns the companion split.
func (a *app) agentRootCompanionParentID(sessionID string) string {
	cur := strings.TrimSpace(sessionID)
	for depth := 0; depth < 8 && cur != ""; depth++ {
		sess, ok := a.agentFindSession(cur)
		if !ok || !sess.IsHiddenChild() || strings.TrimSpace(sess.Lineage.ParentSessionID) == "" {
			break
		}
		cur = sess.Lineage.ParentSessionID
	}
	return cur
}

// codexSubagentsFor returns active child subagent sessions owned by parentID ordered by creation time.
func (a *app) agentSubagentsFor(parentID string) []agentsvc.Session {
	if parentID == "" {
		return nil
	}
	var subs []agentsvc.Session
	for _, sess := range a.agent.index.Sessions {
		if sess.IsSubagent() && sess.ArchivedAt == nil && sess.Lineage.ParentSessionID == parentID {
			subs = append(subs, sess)
		}
	}
	slices.SortStableFunc(subs, func(left, right agentsvc.Session) int {
		switch {
		case left.CreatedAt < right.CreatedAt:
			return -1
		case left.CreatedAt > right.CreatedAt:
			return 1
		default:
			return strings.Compare(left.ID, right.ID)
		}
	})
	return subs
}

// codexResolveSubagentSession finds an active subagent session by session ID or thread ID.
func (a *app) agentResolveSubagentSession(sessionID, threadID string) (agentsvc.Session, bool) {
	sid := strings.TrimSpace(sessionID)
	tid := strings.TrimSpace(threadID)
	if sid != "" {
		if sess, ok := a.agentFindSession(sid); ok && sess.IsSubagent() {
			return sess, true
		}
	}
	if tid != "" {
		for _, sess := range a.agent.index.Sessions {
			subID := ""
			if sess.ProviderSubagent != nil {
				subID = sess.ProviderSubagent.SubagentID
			}
			if sess.IsSubagent() && sess.ArchivedAt == nil && (sess.ActiveNativeThreadID() == tid || subID == "codex:"+tid || subID == "antigravity:"+tid || strings.HasSuffix(subID, ":"+tid)) {
				return sess, true
			}
		}
	}
	return agentsvc.Session{}, false
}

func (a *app) isOwnedCompanionChatBlock(blk *UIBlock, rootParentID string) bool {
	if blk == nil || blk.Kind != blockKindAgentChat || rootParentID == "" {
		return false
	}
	if ownerSess, _, comp, _ := a.blockOwnerSlot(blk); comp && ownerSess == rootParentID {
		return true
	}
	if side, ok := a.agentFindSession(blk.SessionID); ok && side.IsHiddenChild() && side.ArchivedAt == nil {
		return a.agentRootCompanionParentID(side.ID) == rootParentID
	}
	for _, tabID := range blk.SideChatTabs {
		if side, ok := a.agentFindSession(tabID); ok && side.IsHiddenChild() && side.ArchivedAt == nil && a.agentRootCompanionParentID(side.ID) == rootParentID {
			return true
		}
	}
	return false
}

func (a *app) findCompanionSplitInWindow(win *WorkspaceWindow, excludeBlockID, rootParentID string) *UIBlock {
	if win == nil || rootParentID == "" {
		return nil
	}
	wl := a.ensureLayout()
	for _, id := range leafBlockIDsInWindow(win) {
		blk := wl.Blocks[id]
		if blk == nil || id == excludeBlockID {
			continue
		}
		if a.isOwnedCompanionChatBlock(blk, rootParentID) {
			return blk
		}
	}
	return nil
}

func (a *app) openCompanionChatSplit(parentWin *WorkspaceWindow, rootBlockID, rootSessionID, childSessionID string) string {
	if parentWin == nil || rootBlockID == "" || childSessionID == "" {
		return ""
	}
	wl := a.ensureLayout()
	wl.ActiveWindowID = parentWin.ID
	newID := wl.splitBlockSideWithPercent(rootBlockID, "right", blockKindAgentChat, 62)
	newBlk := wl.Blocks[newID]
	if newBlk == nil {
		return ""
	}
	newBlk.Companion = true
	a.setAuxiliaryBlockOwner(newBlk, rootSessionID, rootBlockID)
	newBlk.SideChatTabs = []string{childSessionID}
	return a.activateSideChatTab(parentWin, newBlk, childSessionID)
}

// agentOpenSideChatPane opens or focuses a side chat inside the parent's Right Panel tab strip.
func (a *app) agentOpenSideChatPane(sideChatID, parentBlockID string) string {
	if sideChatID == "" {
		return ""
	}
	wl := a.ensureLayout()
	if win, rpBlk, rp, surf, subBlk := a.findRightPanelSideChat(sideChatID); win != nil && rpBlk != nil && rp != nil && surf != nil && subBlk != nil {
		wl.ActiveWindowID = win.ID
		if !wl.focusWorkspaceBlock(win, rpBlk.ID) {
			return ""
		}
		rp.activeSurfaceID = surf.ID
		if win.ZoomedBlockID != "" && win.ZoomedBlockID != rpBlk.ID {
			win.ZoomedBlockID = ""
		}
		a.agent.ensurePaneView(subBlk.ID).compFocus.composerHandle.Focus()
		a.recordWorkspaceNav()
		a.syncAgentAttachments()
		a.invalidateAllWindows()
		return subBlk.ID
	}
	parentWin := wl.windowContainingBlock(parentBlockID)
	if parentWin == nil {
		return ""
	}
	parent := wl.Blocks[parentBlockID]
	if parent == nil || parent.SessionID == "" {
		return ""
	}
	if side, found := a.agentFindSession(sideChatID); found && (!side.IsSideChat() || side.Lineage.ParentSessionID != parent.SessionID || side.ArchivedAt != nil) {
		return ""
	}
	wl.ActiveWindowID = parentWin.ID
	if surfID := a.openRightPanelSurface(parentBlockID, rpKindSideChat, sideChatID); surfID == "" {
		return ""
	}
	if _, _, _, _, subBlk := a.findRightPanelSideChat(sideChatID); subBlk != nil {
		return subBlk.ID
	}
	return ""
}

// codexOpenSubagentPane opens or focuses a subagent thread in the root parent's
// right-hand 62:38 companion split, sharing tabs with side chats cleanly.
func (a *app) agentOpenSubagentPane(sessionOrThreadID, preferredParentBlockID string) string {
	sub, ok := a.agentResolveSubagentSession(sessionOrThreadID, sessionOrThreadID)
	if !ok || sub.ArchivedAt != nil {
		return ""
	}
	wl := a.ensureLayout()
	for _, win := range wl.Windows {
		for _, id := range leafBlockIDsInWindow(win) {
			if blk := wl.Blocks[id]; blk != nil && (blk.SessionID == sub.ID || slices.Contains(blk.SideChatTabs, sub.ID)) {
				return a.activateSideChatTab(win, blk, sub.ID)
			}
		}
	}
	rootID := a.agentRootCompanionParentID(sub.ID)
	if rootID == "" {
		return ""
	}
	var parentWin *WorkspaceWindow
	var rootBlk *UIBlock
	if preferredParentBlockID != "" {
		if w := wl.windowContainingBlock(preferredParentBlockID); w != nil {
			parentWin = w
			if b := wl.Blocks[preferredParentBlockID]; b != nil && b.SessionID == rootID {
				rootBlk = b
			} else {
				rootBlk = a.chatBlockForSessionInWindow(w, rootID)
			}
		}
	}
	if parentWin == nil {
		parentWin = wl.activeWindow()
		if parentWin != nil {
			rootBlk = a.chatBlockForSessionInWindow(parentWin, rootID)
		}
	}
	if rootBlk == nil {
		rootBlk = a.bindWorkspaceChat(rootID, preferredParentBlockID)
		if rootBlk != nil {
			parentWin = wl.windowContainingBlock(rootBlk.ID)
		}
	}
	if parentWin == nil || rootBlk == nil {
		return ""
	}
	if blk := a.findCompanionSplitInWindow(parentWin, rootBlk.ID, rootID); blk != nil {
		blk.Companion = true
		a.setAuxiliaryBlockOwner(blk, rootID, rootBlk.ID)
		if len(blk.SideChatTabs) == 0 {
			blk.SideChatTabs = []string{blk.SessionID}
		}
		if !slices.Contains(blk.SideChatTabs, sub.ID) {
			blk.SideChatTabs = append(blk.SideChatTabs, sub.ID)
		}
		return a.activateSideChatTab(parentWin, blk, sub.ID)
	}
	return a.openCompanionChatSplit(parentWin, rootBlk.ID, rootID, sub.ID)
}

func (a *app) activateSideChatTab(win *WorkspaceWindow, blk *UIBlock, sessionID string) string {
	if !a.ensureLayout().focusWorkspaceBlock(win, blk.ID) {
		return ""
	}
	if blk.SessionID != sessionID {
		a.switchBlockSession(blk, sessionID)
		a.syncAgentAttachments()
	}
	win.ZoomedBlockID = ""
	if sess, ok := a.agentFindSession(sessionID); !ok || !sess.IsProviderNativeSubagent() {
		a.agent.ensurePaneView(blk.ID).compFocus.composerHandle.Focus()
	}
	a.invalidateAllWindows()
	return blk.ID
}

func (a *app) closeSideChatPaneBlock(blk *UIBlock) bool {
	if blk == nil {
		return false
	}
	wl := a.ensureLayout()
	if win := wl.windowContainingBlock(blk.ID); win != nil {
		previousWindow := wl.ActiveWindowID
		wl.ActiveWindowID = win.ID
		closed := wl.closeBlockWithReplacement(blk.ID, true)
		if previousWindow != win.ID {
			wl.ActiveWindowID = previousWindow
		}
		if closed {
			a.syncAgentAttachments()
			a.invalidateAllWindows()
		}
		return closed
	}
	return false
}

// pruneSideChatTabs drops deleted or archived tabs and keeps the closest live tab selected.
func (a *app) pruneSideChatTabs(blk *UIBlock) bool {
	if len(blk.SideChatTabs) == 0 {
		return false
	}
	index := slices.Index(blk.SideChatTabs, blk.SessionID)
	kept := slices.DeleteFunc(slices.Clone(blk.SideChatTabs), func(id string) bool {
		sess, ok := a.agentFindSession(id)
		return !ok || sess.ArchivedAt != nil
	})
	if len(kept) == len(blk.SideChatTabs) {
		return false
	}
	blk.SideChatTabs = kept
	if len(kept) == 0 {
		return true
	}
	if !slices.Contains(kept, blk.SessionID) {
		blk.SessionID = ""
		a.switchBlockSession(blk, kept[min(max(0, index), len(kept)-1)])
	}
	return false
}

// codexFocusSessionBlock focuses an existing pane or opens the session in the
// active window.
func (a *app) agentFocusSessionBlock(sessionID string) {
	if sessionID == "" {
		return
	}
	a.bindActivePaneToSession(sessionID)
}

// codexDiscardUnusedSideChat cleans up a creation that never opened a pane.
func (a *app) agentDiscardUnusedSideChat(sessionID string) {
	if sessionID == "" {
		return
	}
	sid, _ := splitServerEntityID(sessionID)
	apply := func(snap *agentsvc.IndexSnapshot, deleted bool) {
		if !deleted {
			return
		}
		a.agentCleanupSessionPastedImages(sessionID)
		a.closeTerminalsForSession(sessionID)
		a.closeInlineArtideckSession(sessionID)
		delete(a.agent.sessions, sessionID)
		a.recordMutationAgentIndex(sid, snap)
		a.pruneStaleBlockSessions()
		a.invalidateAllWindows()
	}
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out struct {
			Index   *agentsvc.IndexSnapshot `json:"index,omitempty"`
			Deleted bool                    `json:"deleted"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.sidechat.close", map[string]any{"session_id": sessionID}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen || err != nil {
				return
			}
			apply(out.Index, out.Deleted)
		})
	})
}

// codexPromoteSideChat turns a fleeting side chat into a kept branch in place.
func (a *app) agentPromoteSideChat(sessionID string) {
	if sessionID == "" {
		return
	}
	sid, _ := splitServerEntityID(sessionID)
	apply := func(sess agentsvc.Session, snap *agentsvc.IndexSnapshot) {
		a.recordMutationAgentIndex(sid, snap)
		a.invalidateAllWindows()
		_ = sess
	}
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out struct {
			Session agentsvc.Session        `json:"session"`
			Index   *agentsvc.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.sidechat.promote", map[string]any{"session_id": sessionID}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.queueErrorToast(err)
				return
			}
			apply(out.Session, out.Index)
		})
	})
}

// codexMergeBackSideChat queues the side chat's delta for the parent's next
// message.
func (a *app) agentMergeBackSideChat(sessionID string) {
	if sessionID == "" {
		return
	}
	sid, _ := splitServerEntityID(sessionID)
	apply := func(sess agentsvc.Session, snap *agentsvc.IndexSnapshot) {
		a.recordMutationAgentIndex(sid, snap)
		a.invalidateAllWindows()
		_ = sess
		a.queueToast("success", a.msg().AgentSideChatBringBackDone(), "")
	}
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var out struct {
			Session agentsvc.Session        `json:"session"`
			Index   *agentsvc.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.sidechat.merge_back", map[string]any{"session_id": sessionID}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.queueErrorToast(err)
				return
			}
			apply(out.Session, out.Index)
		})
	})
}

// agentSideChatBlockFor returns the pane with the session open, including Right Panel side chat tabs.
func (a *app) agentSideChatBlockFor(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	if _, _, _, _, subBlk := a.findRightPanelSideChat(sessionID); subBlk != nil {
		return subBlk.ID
	}
	wl := a.ensureLayout()
	for id, blk := range wl.Blocks {
		if blk != nil && (blk.SessionID == sessionID || slices.Contains(blk.SideChatTabs, sessionID)) {
			return id
		}
	}
	return ""
}

func (a *app) agentCreateSideChatAndStartTurn(blockID, prompt, model, effort, sandboxMode, serviceTier string, atts []string, media []agentsvc.MediaInput, skills []agentsvc.SkillInput, mentions []agentsvc.MentionInput) {
	blk := a.findBlockIncludingHidden(blockID)
	if !isDraftSideChatBlock(blk) {
		return
	}
	pv := a.agent.ensurePaneView(blockID)
	if pv.creating.creatingSession {
		return
	}
	tx := a.msg()
	parent, ok := a.agentFindSession(blk.OwnerSessionID)
	if !ok || parent.ArchivedAt != nil {
		cleanMedia, cleanAtts := agentNormalizeMediaAndAttachments(media, atts)
		restoreAgentFailedDraft(pv, a.userOriginalPromptForSent("", blockID, prompt), cleanAtts, cleanMedia, agentCleanSkills(skills), agentPruneMentions(prompt, mentions))
		a.actionBlockedToast(tx.AgentSideChatFleeting(), tx.AgentSideChatParentMissing())
		a.invalidateAllWindows()
		return
	}
	if reason := a.agentSideChatDisabledReasonForSession(tx, parent, true); reason != "" {
		cleanMedia, cleanAtts := agentNormalizeMediaAndAttachments(media, atts)
		restoreAgentFailedDraft(pv, a.userOriginalPromptForSent("", blockID, prompt), cleanAtts, cleanMedia, agentCleanSkills(skills), agentPruneMentions(prompt, mentions))
		a.actionBlockedToast(tx.AgentSideChatFleeting(), reason)
		a.invalidateAllWindows()
		return
	}
	cleanMedia, cleanAtts := agentNormalizeMediaAndAttachments(media, atts)
	cleanSkills := agentCleanSkills(skills)
	cleanMentions := agentPruneMentions(prompt, mentions)
	optItem := a.newOptimisticAgentUserItem(prompt, strings.TrimSpace(prompt), cleanAtts, cleanMedia, cleanSkills, cleanMentions)
	a.attachAndPersistPendingUserOverlay("", blockID, prompt, optItem)

	pv.creating.creatingSession = true
	pv.creating.creatingProjectID = parent.ProjectID
	pv.creating.creatingModel = model
	pv.creating.creatingEffort = effort
	pv.creating.creatingSandbox = sandboxMode
	pv.creating.creatingSessionView = &agentSessionView{
		status: "running",
		items:  []*agentRenderItem{optItem},
		hydration: agentSessionHydrateState{
			hydrated: true,
		},
	}
	pv.creating.creatingSessionView.indexRenderItem(optItem)
	pv.creating.pinnedBottom = true
	pv.scrollAnchor.holdScrollFrames = 0
	pv.scroll.Y = math.MaxFloat32
	a.invalidateAllWindows()

	opts := agentsvc.CreateSideChatOptions{
		ParentSessionID: parent.ID,
		Model:           model,
		ReasoningEffort: effort,
		RuntimeMode:     sandboxMode,
	}
	sid, _ := splitServerEntityID(parent.ID)
	failCreate := func(err error) {
		pv.creating.creatingSession = false
		pv.creating.creatingSessionView = nil
		restoreAgentFailedDraft(pv, a.userOriginalPromptForSent("", blockID, prompt), cleanAtts, cleanMedia, cleanSkills, cleanMentions)
		if err != nil {
			a.queueErrorToast(err)
		}
		a.invalidateAllWindows()
	}
	bindAndStart := func(sess agentsvc.Session, snap *agentsvc.IndexSnapshot) {
		a.recordMutationAgentIndex(sid, snap)
		if sess.ID != "" {
			a.inheritTranslationSessionOverride(parent.ID, sess.ID)
		}
		pv.creating.creatingSession = false
		pv.creating.creatingSessionView = nil
		liveBlk := a.findBlockIncludingHidden(blockID)
		if liveBlk == nil {
			a.agentDiscardUnusedSideChat(sess.ID)
			a.invalidateAllWindows()
			return
		}
		sv := a.agent.ensureSessionView(sess.ID)
		sv.hydration.hydrated = true
		sv.hydration.needsHydrate = false
		if liveBlk.SessionID == "" {
			liveBlk.SessionID = sess.ID
			if rpID := a.rightPanelOwningSubBlock(blockID); rpID != "" {
				if rp := a.paneMaps.rightPanels[rpID]; rp != nil {
					for _, s := range rp.surfaces {
						if s.SubBlockID == blockID && strings.TrimSpace(sess.Title) != "" {
							s.Title = strings.TrimSpace(sess.Title)
							break
						}
					}
				}
			}
			a.syncAgentAttachments()
			a.recordWorkspaceNav()
		}
		a.submitAgentTurn(agentTurnSubmitRequest{
			SessionID: sess.ID, BlockID: blockID, Prompt: prompt,
			Model: model, Effort: effort, SandboxMode: sandboxMode, ServiceTier: serviceTier,
			Attachments: atts, Media: media, Skills: skills, Mentions: mentions, PrebuiltOpt: optItem,
			OnStart: func(err error) {
				if err != nil && !errors.Is(err, context.Canceled) {
					if curBlk := a.findBlockIncludingHidden(blockID); curBlk != nil && curBlk.SessionID == sess.ID {
						curBlk.SessionID = ""
					}
					a.agentDiscardUnusedSideChat(sess.ID)
					a.invalidateAllWindows()
				}
			},
		})
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentSideChatOpTimeout)
		defer cancel()
		var out struct {
			Session agentsvc.Session        `json:"session"`
			Index   *agentsvc.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.sidechat.create", opts, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				failCreate(nil)
				return
			}
			if err != nil {
				failCreate(err)
				return
			}
			bindAndStart(out.Session, out.Index)
		})
	})
}
