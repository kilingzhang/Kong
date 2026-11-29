package main

import (
	"context"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/cosmos"
	creationui "kong/internal/ui/creation"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

func (a *app) currentWorkspaceNavEntry() (workspaceNavEntry, bool) {
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		return workspaceNavEntry{}, false
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk != nil && blk.Kind == blockKindRightPanel {
		if scBlk := a.wsCtrl().ActiveRightPanelSideChatBlock(blk); scBlk != nil && scBlk.SessionID != "" {
			blk = scBlk
		}
	}
	if blk != nil && blk.Kind == blockKindFilePreview && blk.FilePath != "" {
		entry := workspaceNavEntry{
			WindowID:          win.ID,
			Kind:              "file",
			FilePath:          blk.FilePath,
			FileServerID:      kit.ServerIDForBlock(blk),
			TurnDiffSessionID: blk.TurnDiffSessionID,
		}
		if snap, ok := a.explorer().PreviewSnapshot(blk.ID); ok {
			entry.FileProjectRoot = snap.ProjectRoot
			entry.TargetLine = snap.TargetLine
			entry.TargetEndLine = snap.TargetEndLine
			entry.TargetCol = snap.TargetCol
		}
		return entry, true
	}
	if blk == nil || blk.Kind != blockKindAgentChat || (a.wsCtrl().IsCompanionBlock(blk) && blk.SessionID == "") {
		blk = a.focusedWorkspaceChat(win)
	}
	if blk == nil {
		blk = a.primaryChatBlockInWindow(win)
	}
	blockID := ""
	if blk != nil {
		blockID = blk.ID
	}
	if blk != nil && blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok {
			if sess.IsHiddenChild() {
				blockID = ""
				rootID := a.companion().RootCompanionParentID(sess.ID)
				if parent := a.chatBlockForSessionInWindow(win, rootID); parent != nil {
					blockID = parent.ID
				}
			}
			return workspaceNavEntry{
				WindowID:  win.ID,
				BlockID:   blockID,
				Kind:      "session",
				SessionID: sess.ID,
				ProjectID: sess.ProjectID,
			}, true
		}
	}
	if proj, ok := a.agentPaneProject(blk); ok {
		return workspaceNavEntry{
			WindowID:  win.ID,
			BlockID:   blockID,
			Kind:      "draft",
			ProjectID: proj.ID,
		}, true
	}
	return workspaceNavEntry{}, false
}

func (a *app) navEntryValid(e workspaceNavEntry) bool {
	switch e.Kind {
	case "session":
		sess, ok := a.agentFindSession(e.SessionID)
		if !ok || !sess.IsHiddenChild() {
			return ok
		}
		parent, ok := a.agentFindSession(a.companion().RootCompanionParentID(sess.ID))
		return ok && !parent.IsHiddenChild() && parent.ArchivedAt == nil
	case "draft":
		_, ok := a.agentFindProject(e.ProjectID)
		return ok
	case "file":
		if e.TurnDiffSessionID != "" {
			_, ok := a.agentFindSession(e.TurnDiffSessionID)
			return ok
		}
		return e.FilePath != ""
	default:
		return false
	}
}

func navEntriesEqual(a, b workspaceNavEntry) bool {
	return a == b
}

func (a *app) recordWorkspaceNav() {
	if a.agent.paletteNav.navApplying {
		return
	}
	entry, ok := a.currentWorkspaceNavEntry()
	if !ok {
		return
	}
	if a.agent.paletteNav.navIndex >= 0 && a.agent.paletteNav.navIndex < len(a.agent.paletteNav.navHistory) {
		if navEntriesEqual(a.agent.paletteNav.navHistory[a.agent.paletteNav.navIndex], entry) {
			return
		}
		a.agent.paletteNav.navHistory = a.agent.paletteNav.navHistory[:a.agent.paletteNav.navIndex+1]
	} else {
		a.agent.paletteNav.navHistory = nil
		a.agent.paletteNav.navIndex = -1
	}
	a.agent.paletteNav.navHistory = append(a.agent.paletteNav.navHistory, entry)
	const maxNavHistory = 64
	if len(a.agent.paletteNav.navHistory) > maxNavHistory {
		drop := len(a.agent.paletteNav.navHistory) - maxNavHistory
		a.agent.paletteNav.navHistory = append([]workspaceNavEntry(nil), a.agent.paletteNav.navHistory[drop:]...)
	}
	a.agent.paletteNav.navIndex = len(a.agent.paletteNav.navHistory) - 1
}

func (a *app) pruneWorkspaceNavHistory() {
	if len(a.agent.paletteNav.navHistory) == 0 {
		a.agent.paletteNav.navIndex = -1
		return
	}
	filtered := make([]workspaceNavEntry, 0, len(a.agent.paletteNav.navHistory))
	newIdx := -1
	for i, e := range a.agent.paletteNav.navHistory {
		if !a.navEntryValid(e) {
			continue
		}
		if len(filtered) > 0 && navEntriesEqual(filtered[len(filtered)-1], e) {
			if i == a.agent.paletteNav.navIndex {
				newIdx = len(filtered) - 1
			}
			continue
		}
		filtered = append(filtered, e)
		if i <= a.agent.paletteNav.navIndex {
			newIdx = len(filtered) - 1
		}
	}
	a.agent.paletteNav.navHistory = filtered
	if len(filtered) == 0 {
		a.agent.paletteNav.navIndex = -1
		return
	}
	if newIdx < 0 {
		newIdx = 0
	}
	a.agent.paletteNav.navIndex = newIdx
}

func (a *app) canNavigateHistory(dir int) bool {
	if dir < 0 {
		return a.agent.paletteNav.navIndex > 0
	}
	if dir > 0 {
		return a.agent.paletteNav.navIndex >= 0 && a.agent.paletteNav.navIndex+1 < len(a.agent.paletteNav.navHistory)
	}
	return false
}

func (a *app) navigateHistory(dir int) bool {
	if dir < 0 {
		return a.jumpToNavHistory(a.agent.paletteNav.navIndex - 1)
	}
	if dir > 0 {
		return a.jumpToNavHistory(a.agent.paletteNav.navIndex + 1)
	}
	return false
}

func (a *app) jumpToNavHistory(idx int) bool {
	if idx < 0 || idx >= len(a.agent.paletteNav.navHistory) || idx == a.agent.paletteNav.navIndex {
		return false
	}
	target := a.agent.paletteNav.navHistory[idx]
	if !a.navEntryValid(target) {
		a.pruneWorkspaceNavHistory()
		return false
	}
	a.agent.paletteNav.navIndex = idx
	a.applyNavEntry(target)
	return true
}

func (a *app) applyNavEntry(e workspaceNavEntry) {
	a.agent.paletteNav.navApplying = true
	defer func() { a.agent.paletteNav.navApplying = false }()

	wl := a.wsCtrl().EnsureLayout()
	if e.WindowID != "" {
		for _, w := range wl.Windows {
			if w.ID == e.WindowID {
				wl.ActiveWindowID = w.ID
				break
			}
		}
	}
	win := wl.ActiveWindow()
	if win == nil {
		return
	}

	switch e.Kind {
	case "session":
		a.agentEnsureProjectRevealed(e.ProjectID)
		a.bindWorkspaceSession(e.SessionID, e.BlockID)
	case "draft":
		a.agentEnsureProjectRevealed(e.ProjectID)
		_, blk := a.workspaceChatTarget(e.BlockID)
		if blk != nil {
			pv := a.agent.ensurePaneView(blk.ID)
			a.pinOtherUnboundPaneProjects(blk.ID)
			a.switchChatBlockToDraft(blk, e.ProjectID)
			pv.targetProjectID = e.ProjectID
			a.agent.sidebarSearch.SelectedProjectID = e.ProjectID
			a.syncAgentAttachments()
			a.invalidateAllWindows()
		}
	case "file":
		if e.TurnDiffSessionID != "" {
			diff := ""
			if sv := a.agent.sessions[e.TurnDiffSessionID]; sv != nil {
				diff = sv.TurnDiff
			}
			a.explorer().OpenFilePreviewFromBlock("", e.FileProjectRoot, kit.FilePreviewTarget{
				ServerID:          e.FileServerID,
				Path:              a.msg().AgentTurnDiffTitle(),
				Diff:              diff,
				DiffKind:          "update",
				PreferDiff:        true,
				TurnDiffSessionID: e.TurnDiffSessionID,
			})
			return
		}
		a.explorer().OpenFilePreviewFromBlock("", e.FileProjectRoot, kit.FilePreviewTarget{
			ServerID: e.FileServerID,
			Path:     e.FilePath,
			Line:     e.TargetLine,
			EndLine:  e.TargetEndLine,
			Col:      e.TargetCol,
		})
	}
}

func isUntouchedEmptySession(s agentproto.Session) bool {
	return strings.TrimSpace(s.ActiveNativeThreadID()) == "" &&
		strings.TrimSpace(s.Title) == "" &&
		(s.Status == "" || s.Status == "idle") &&
		s.PinnedAt == nil &&
		s.SettledAt == nil &&
		s.ArchivedAt == nil &&
		strings.TrimSpace(s.LastError) == ""
}

func derivePromptSessionTitle(prompt string) string {
	const maxRunes = 44
	firstLine := ""
	for _, line := range strings.Split(agentSessionTitleText(prompt), "\n") {
		if trimmed := strings.TrimSpace(strings.TrimSuffix(line, "\r")); trimmed != "" {
			firstLine = trimmed
			break
		}
	}
	if firstLine == "" {
		return ""
	}
	if utf8.RuneCountInString(firstLine) <= maxRunes {
		return firstLine
	}
	runes := []rune(firstLine)
	return strings.TrimSpace(string(runes[:maxRunes-1])) + "…"
}

func (a *app) agentCreateSession(projectID, bindBlockID string) {
	if projectID == "" {
		return
	}
	if projectID == creationui.VirtualProjectID {
		if bindBlockID != "" {
			if wl := a.wsCtrl().EnsureLayout(); wl != nil {
				if win := wl.ActiveWindow(); win != nil {
					win.FocusedBlockID = bindBlockID
				}
			}
		}
		a.creation.OpenSession(true)
		return
	}
	if _, ok := a.agentFindProject(projectID); !ok {
		return
	}
	a.agentEnsureProjectRevealed(projectID)

	wl := a.wsCtrl().EnsureLayout()
	var win *WorkspaceWindow
	var blk *UIBlock
	if bindBlockID != "" {
		blk = wl.Blocks[bindBlockID]
		if blk == nil {
			return
		}
		win = wl.WindowContainingBlock(bindBlockID)
		if win != nil {
			wl.ActiveWindowID = win.ID
		} else {
			win = wl.ActiveWindow()
		}
		if blk.Kind == blockKindFilePreview {
			blk.Kind = blockKindAgentChat
			blk.FilePath = ""
			a.explorer().DestroyFilePreviewPane(blk.ID)
		}
		if win != nil {
			win.FocusedBlockID = blk.ID
			if win.ZoomedBlockID != "" && win.ZoomedBlockID != blk.ID {
				win.ZoomedBlockID = ""
			}
		}
	} else {
		win, blk = a.ensureChatTargetInActiveWindow()
		if blk == nil {
			return
		}
	}

	// Preserve existing unbound panes' target projects before updating the global default.
	a.pinOtherUnboundPaneProjects(blk.ID)
	a.switchChatBlockToDraft(blk, projectID)
	pv := a.agent.ensurePaneView(blk.ID)
	pv.pickerUI.modelOverride = ""
	pv.pickerUI.effortOverride = ""
	pv.pendingOrchestrationID = ""
	pv.cosmos = cosmos.DirectorState{}
	pv.emptyFluid = kit.PixelFluidState{}
	pv.targetProjectID = projectID
	a.agent.sidebarSearch.SelectedProjectID = projectID
	a.agent.sidebarSearch.SelectedProjectAuto = false
	a.wsCtrl().EnterPhoneThreadView()
	a.recordWorkspaceNav()
	a.syncAgentAttachments()
	pv.compFocus.composerHandle.Focus()
	a.invalidateAllWindows()
}

func (a *app) agentRenameSession(sessionID, title string) {
	sid, _ := splitServerEntityID(sessionID)
	a.gwMgr().EnsureServerReadyForAction(sid)
	gen := a.gwMgr().ServerGenFor(sid)
	a.gwMgr().RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.gwMgr().CallAgentRPC(ctx, sid, "agent.session.rename", map[string]any{
			"session_id": sessionID,
			"title":      title,
		}, &out)
		a.agentRunMain(func() {
			if a.gwMgr().ServerGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.shell().QueueErrorToast(err)
				return
			}
			a.gwMgr().RecordMutationAgentIndex(sid, out.Index)
			a.invalidateAllWindows()
		})
	})
}

const agentTitleRegenToastID = "codex-title-regen"

// handleCodexTitleEvent reports the outcome of a title regeneration the user
// asked for, so a failure or a no-op does not look like nothing happened.
func (a *app) handleAgentTitleEvent(ev agentproto.TitleEvent) {
	apply := func() {
		if ev.Kind != agentproto.TitleEventSingle {
			return
		}
		a.shell().CloseToastID(agentTitleRegenToastID)
		switch ev.Status {
		case agentproto.TitleStatusFailed:
			a.shell().QueueToast("error", a.msg().NotifStatusError(), ev.Error)
		case agentproto.TitleStatusUnchanged:
			a.shell().QueueToast("info", a.msg().AgentTitleUnchangedToast(), "")
		}
	}
	if a.winLifecycle.runtimeReady {
		mygo.RunOnMain(apply)
	} else {
		apply()
	}
}

// codexTitleRegenBlockedReason says why Regenerate Title cannot run right now;
// an empty reason means the action is available.
func agentTitleRegenBlockedReason(tx locales.Messages, sess agentproto.Session, turnRunning bool) string {
	switch {
	case sess.TitlePending:
		return tx.AgentTitleRegenBlockedPending()
	case turnRunning:
		return tx.AgentTitleRegenBlockedRunning()
	case sess.ArchivedAt != nil:
		return tx.AgentTitleRegenBlockedArchived()
	case sess.IsCreation():
		return tx.AgentTitleRegenBlockedCreation()
	case strings.TrimSpace(sess.ActiveNativeThreadID()) == "":
		return tx.AgentTitleRegenBlockedNoThread()
	}
	return ""
}

func (a *app) agentRegenerateSessionTitle(sessionID string) {
	if sessionID == "" {
		return
	}
	// The sample can take a while to start, so confirm the click right away.
	a.shell().QueueToastID(agentTitleRegenToastID, "info", a.msg().AgentRegeneratingTitle(), "", 60*time.Second)
	sid, _ := splitServerEntityID(sessionID)
	a.gwMgr().EnsureServerReadyForAction(sid)
	gen := a.gwMgr().ServerGenFor(sid)
	a.gwMgr().RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.gwMgr().CallAgentRPC(ctx, sid, "agent.session.regenerate_title", map[string]any{
			"session_id": sessionID,
		}, &out)
		a.agentRunMain(func() {
			if a.gwMgr().ServerGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.shell().CloseToastID(agentTitleRegenToastID)
				a.shell().QueueErrorToast(err)
				return
			}
			a.gwMgr().RecordMutationAgentIndex(sid, out.Index)
			a.invalidateAllWindows()
		})
	})
}

func (a *app) agentArchiveSession(sessionID string) {
	a.voice().StopAllAudioAndRecording()
	sid, _ := splitServerEntityID(sessionID)
	a.gwMgr().EnsureServerReadyForAction(sid)
	gen := a.gwMgr().ServerGenFor(sid)
	a.gwMgr().RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.gwMgr().CallAgentRPC(ctx, sid, "agent.session.archive", map[string]any{"session_id": sessionID}, &out)
		a.agentRunMain(func() {
			if a.gwMgr().ServerGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.shell().QueueErrorToast(err)
				return
			}
			a.agentCleanupSessionPastedImages(sessionID)
			a.deletePersistedSessionDrafts(sessionID)
			a.closeTerminalsForSession(sessionID)
			a.gwMgr().RecordMutationAgentIndex(sid, out.Index)
			a.pruneStaleBlockSessions()
			a.syncAgentAttachments()
			a.invalidateAllWindows()
		})
	})
}

func (a *app) bindCreatedAgentSession(req agentTurnSubmitRequest, bind agentCreatedSessionBind) {
	projectID, blockID, prompt := req.ProjectID, req.BlockID, req.Prompt
	model, effort, sandboxMode, serviceTier := req.Model, req.Effort, req.SandboxMode, req.ServiceTier
	atts, media, skills, mentions := req.Attachments, req.Media, req.Skills, req.Mentions
	sess, snap := bind.Session, bind.Index
	alreadyAttached, lastSeq, prebuiltOpt := bind.AlreadyAttached, bind.LastSeq, bind.PrebuiltOpt
	turnStarted, startedTurnID := bind.TurnStarted, bind.StartedTurnID
	var pv *agentPaneView
	var pendingDraft string
	var pendingAtts []string
	var pendingMedia []agentproto.MediaInput
	var pendingSkills []agentproto.SkillInput
	var pendingMentions []agentproto.MentionInput
	var pendingOrch string
	if blockID != "" {
		pv = a.agent.ensurePaneView(blockID)
		pendingDraft = pv.draft
		pendingAtts = agentchat.CloneStrings(pv.attachments)
		pendingMedia = agentchat.CloneMedia(pv.media)
		pendingSkills = agentchat.CloneSkills(pv.selectedSkills)
		pendingMentions = agentchat.CloneMentions(pv.mentions)
		pendingOrch = pv.pendingOrchestrationID
		pv.pendingOrchestrationID = ""
	}
	projSID, _ := splitServerEntityID(projectID)
	a.gwMgr().RecordMutationAgentIndex(projSID, snap)
	a.agent.sidebarSearch.SelectedProjectID = projectID
	a.agent.sidebarSearch.SelectedProjectAuto = false
	a.gwMgr().SetRememberedNewSessionProjectID(projectID)
	a.agentEnsureProjectRevealed(projectID)
	sv := a.agent.ensureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Hydration.NeedsHydrate = false
	ownerSID, _ := splitServerEntityID(sess.ID)
	catchUpCreatedReplay := false
	if alreadyAttached && a.gwMgr().HasControlBackendFor(ownerSID) {
		a.agent.attached[sess.ID] = true
		if lastSeq > sv.LastSeq && !a.gwMgr().IsInlineTestGateway() {
			// Initial live events up to lastSeq have not reached sv yet;
			// replay from sv.LastSeq instead of jumping past them.
			catchUpCreatedReplay = true
		} else if lastSeq > sv.LastSeq {
			sv.LastSeq = lastSeq
		}
	} else if lastSeq > sv.LastSeq {
		sv.LastSeq = lastSeq
	}
	if blockID != "" {
		if blk := a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil && blk.SessionID == "" {
			if pv != nil {
				pv.draft = ""
				pv.attachments = nil
				pv.media = nil
				pv.selectedSkills = nil
				pv.mentions = nil
			}
			a.wsCtrl().PromoteDraftPanesToSession(blk, sess.ID)
			a.switchBlockSession(blk, sess.ID)
			pane := a.agent.ensurePaneView(blockID)
			pane.pickerUI.modelOverride = model
			pane.pickerUI.effortOverride = effort
			pane.pickerUI.sandboxOverride = sandboxMode
			pane.compFocus.composerHandle.Focus()
			if win := a.wsCtrl().EnsureLayout().WindowContainingBlock(blockID); win != nil &&
				a.agent.paletteNav.navIndex >= 0 && a.agent.paletteNav.navIndex < len(a.agent.paletteNav.navHistory) &&
				a.agent.paletteNav.navHistory[a.agent.paletteNav.navIndex].Kind == "draft" &&
				a.agent.paletteNav.navHistory[a.agent.paletteNav.navIndex].WindowID == win.ID &&
				a.agent.paletteNav.navHistory[a.agent.paletteNav.navIndex].BlockID == blockID {
				a.agent.paletteNav.navHistory[a.agent.paletteNav.navIndex] = workspaceNavEntry{
					WindowID:  win.ID,
					BlockID:   blockID,
					Kind:      "session",
					SessionID: sess.ID,
					ProjectID: projectID,
				}
			} else {
				a.recordWorkspaceNav()
			}
		}
	} else {
		a.bindActivePaneToSession(sess.ID)
	}
	a.syncAgentAttachments()
	if catchUpCreatedReplay && !sv.Hydration.AttachInFlight {
		a.agentAttachSession(sess.ID, false)
	}
	startTurn := func() {
		a.submitAgentTurn(agentTurnSubmitRequest{
			SessionID: sess.ID, BlockID: blockID, Prompt: prompt,
			Model: model, Effort: effort, SandboxMode: sandboxMode, ServiceTier: serviceTier,
			Attachments: atts, Media: media, Skills: skills, Mentions: mentions, PrebuiltOpt: prebuiltOpt,
		})
	}
	if turnStarted {
		if req.PrebuiltOpt == nil {
			req.PrebuiltOpt = prebuiltOpt
		}
		a.applyBoundAtomicTurnStart(sv, pv, req, startedTurnID)
	} else if pendingOrch == orchestrationIDOrchestrator {
		sv.Orchestrator = &agentproto.OrchestratorState{
			Enabled:      true,
			Phase:        "plan",
			PlannerSlot:  agentproto.ProfileSlotPlanner,
			ExecutorSlot: agentproto.ProfileSlotExecutor,
		}
		if a.hasAttachedServerForSession(sess.ID) {
			a.agentOrchestratorEnable(sess.ID, agentproto.ProfileSlotPlanner, agentproto.ProfileSlotExecutor, func(_ AgentOrchestratorStatusResult, _ error) {
				startTurn()
			})
		} else {
			startTurn()
		}
	} else {
		startTurn()
	}
	if pv != nil {
		if pendingDraft != "" {
			pv.draft = pendingDraft
		}
		if len(pendingAtts) > 0 {
			pv.attachments = pendingAtts
		}
		if len(pendingMedia) > 0 {
			pv.media = pendingMedia
		}
		if len(pendingSkills) > 0 {
			pv.selectedSkills = pendingSkills
		}
		if len(pendingMentions) > 0 {
			pv.mentions = pendingMentions
		}
		if blockID != "" {
			if blk := a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil && blk.SessionID == sess.ID {
				a.savePersistedPaneDraft(blk, pv, "")
			}
		}
	}
}

func (a *app) applyBoundAtomicTurnStart(sv *agentSessionView, pv *agentPaneView, req agentTurnSubmitRequest, startedTurnID string) {
	sessID := ""
	if pv != nil && req.BlockID != "" {
		if blk := a.wsCtrl().EnsureLayout().Blocks[req.BlockID]; blk != nil {
			sessID = blk.SessionID
		}
	}
	if sessID == "" {
		for id, v := range a.agent.sessions {
			if v == sv {
				sessID = id
				break
			}
		}
	}
	sv.ClearTurnError()
	sv.Hydration.HydrateError = false
	sv.Hydration.HydrateAttempt = 0
	sv.Interrupted = false
	if startedTurnID != "" {
		hasServerUser := false
		for _, it := range sv.Items {
			if it != nil && it.Kind == "user" && !it.Optimistic {
				hasServerUser = true
				break
			}
		}
		if !hasServerUser {
			optItem := req.PrebuiltOpt
			if optItem == nil {
				cleanMedia, cleanAtts := agentNormalizeMediaAndAttachments(req.Media, req.Attachments)
				cleanSkills := agentchat.CleanSkills(req.Skills)
				cleanMentions := agentchat.PruneMentions(req.Prompt, req.Mentions)
				optItem = a.newOptimisticAgentUserItem(req.Prompt, strings.TrimSpace(req.Prompt), cleanAtts, cleanMedia, cleanSkills, cleanMentions)
			}
			optItem.TurnID = startedTurnID
			sv.Items = append(sv.Items, optItem)
			sv.IndexRenderItem(optItem)
			sv.ContentSeq++
		}
		if sv.ActiveTurnID == "" && !sv.isTurnSettled(startedTurnID) && (sv.Status == "" || sv.Status == "running") {
			sv.ActiveTurnID = startedTurnID
			if sess, ok := a.agentFindSession(sessID); sv.Status == "" && (!ok || sess.Status == "" || sess.Status == "running") {
				sv.Status = "running"
			}
		}
		if pv != nil {
			pv.creating.pinnedBottom = true
			pv.scrollAnchor.holdScrollFrames = 0
			pv.scroll.Y = math.MaxFloat32
		}
	} else {
		a.finishAgentGoalCommand(sessID, req.Prompt, sv)
	}
	a.invalidateAllWindows()
}

func claudeSettledBgTaskStopIDs(sv *agentSessionView) []string {
	if sv == nil {
		return nil
	}
	var ids []string
	seen := make(map[string]struct{})
	addID := func(raw string) {
		id := strings.TrimSpace(raw)
		if id == "" {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	for _, it := range sv.Items {
		if it == nil || it.Kind != "subagent" {
			continue
		}
		for _, sm := range it.Subagents {
			if agentproto.IsSubagentActiveStatus(sm.Status) && strings.HasPrefix(sm.SubagentID, "claude:") {
				addID(strings.TrimPrefix(sm.SubagentID, "claude:"))
			}
		}
	}
	const bgIDMarker = "background with ID:"
	commandMayBeBgRunning := func(it *agentRenderItem) bool {
		if it == nil || it.Kind != "command" {
			return false
		}
		if agentItemBackgroundRunning(it) {
			return true
		}
		if it.Completed || (it.Status != "" && it.Status != "running") {
			return false
		}
		return it.Background || strings.Contains(strings.ToLower(it.Output), strings.ToLower(bgIDMarker))
	}
	for i := len(sv.Items) - 1; i >= 0; i-- {
		it := sv.Items[i]
		if !commandMayBeBgRunning(it) || it.Output == "" {
			continue
		}
		if idx := strings.Index(strings.ToLower(it.Output), strings.ToLower(bgIDMarker)); idx >= 0 {
			rest := strings.TrimSpace(it.Output[idx+len(bgIDMarker):])
			if fields := strings.Fields(rest); len(fields) > 0 {
				tok := strings.TrimRight(fields[0], ".,)]\"'")
				addID(tok)
			}
		}
	}
	for i := len(sv.Items) - 1; i >= 0; i-- {
		it := sv.Items[i]
		if commandMayBeBgRunning(it) {
			addID(it.ID)
		}
	}
	return ids
}

func (a *app) agentInterruptTurn(sessionID string) {
	if sessionID == "" {
		return
	}
	sid, rawSessionID := splitServerEntityID(sessionID)
	gen := a.gwMgr().ServerGenFor(sid)
	var remoteBgTaskIDs []string
	var remoteBgDriver string
	if sid != localServerID && rawSessionID != "" {
		if sess, ok := a.agentFindSession(sessionID); ok && sess.BackgroundTaskCount > 0 &&
			a.settingsCtrl().ProviderCapabilitiesForServer(sid, sess.EffectiveEngine()).SupportsStopTask {
			if sv := a.agent.sessions[sessionID]; sv == nil || sv.ActiveTurnID == "" {
				remoteBgTaskIDs = claudeSettledBgTaskStopIDs(sv)
				remoteBgDriver = strings.TrimSpace(sess.EffectiveEngine())
			}
		}
	}
	a.gwMgr().RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		port := a.chatPort()
		err := port.InterruptTurn(ctx, sid, sessionID)
		if err == nil && len(remoteBgTaskIDs) > 0 {
			time.Sleep(120 * time.Millisecond)
			stillBgCh := make(chan bool, 1)
			a.agentRunMain(func() {
				stillBg := false
				if a.gwMgr().ServerGenFor(sid) == gen && a.gwMgr().HasControlBackendFor(sid) {
					if cur, ok := a.agentFindSession(sessionID); ok && cur.BackgroundTaskCount > 0 {
						stillBg = true
					}
				}
				stillBgCh <- stillBg
			})
			var stillBg bool
			select {
			case stillBg = <-stillBgCh:
			case <-time.After(1 * time.Second):
			}
			if stillBg {
				for _, tid := range remoteBgTaskIDs {
					stopCtx, stopCancel := context.WithTimeout(context.Background(), 6*time.Second)
					_ = port.StopTask(stopCtx, sid, remoteBgDriver, rawSessionID, tid)
					stopCancel()
				}
			}
		}
		a.agentRunMain(func() {
			if a.gwMgr().ServerGenFor(sid) != gen || err == nil {
				return
			}
			a.agent.ensureSessionView(sessionID).SetTurnError(err.Error(), "", "")
			a.showAgentActionFailure(sessionID, err.Error())
			a.invalidateAllWindows()
		})
	})
}

func (a *app) agentExtendTurnStall(sessionID string) {
	if sessionID == "" {
		return
	}
	sid, _ := splitServerEntityID(sessionID)
	gen := a.gwMgr().ServerGenFor(sid)
	a.gwMgr().RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := a.chatPort().ExtendTurnStall(ctx, sid, sessionID, 30*time.Minute)
		a.agentRunMain(func() {
			if a.gwMgr().ServerGenFor(sid) != gen || err == nil {
				return
			}
			a.showAgentActionFailure(sessionID, err.Error())
			a.invalidateAllWindows()
		})
	})
}

var (
	agentStreamReveal = &markdown.Reveal{
		Unit:    markdown.ByWord,
		CatchUp: 150 * time.Millisecond,
		Fade:    140 * time.Millisecond,
	}
	agentInstantReveal = &markdown.Reveal{
		Unit: markdown.AtOnce,
		Fade: -1,
	}
)
