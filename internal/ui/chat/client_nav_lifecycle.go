package chat

import (
	"context"
	"github.com/egoist/mygo"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/cosmos"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

func (a *Controller) CurrentWorkspaceNavEntry() (WorkspaceNavEntry, bool) {
	wl := a.Host.EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		return WorkspaceNavEntry{}, false
	}
	if win.Side() == kit.WindowKindTasks {
		return WorkspaceNavEntry{Kind: "tasks", IssueID: a.Host.ShownIssue()}, true
	}
	if win.Side() == kit.WindowKindSchedules {
		return WorkspaceNavEntry{Kind: "schedules"}, true
	}
	if win.Side() == kit.WindowKindWorkflows {
		return WorkspaceNavEntry{Kind: "workflows", Flow: a.Host.ShownFlow()}, true
	}
	if chat := wl.BotChatBlock(); win.IsBots() && (chat == nil || chat.SessionID == "") {
		return WorkspaceNavEntry{}, false // a new bot that is not made yet
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk != nil && blk.Kind == kit.BlockKindRightPanel {
		if sub := a.Host.ActiveRightPanelSubBlock(blk); sub != nil && (sub.Kind == kit.BlockKindFilePreview || (sub.Kind == kit.BlockKindAgentChat && sub.SessionID != "")) {
			blk = sub
		}
	}
	if blk != nil && blk.Kind == kit.BlockKindFilePreview && blk.FilePath != "" {
		entry := WorkspaceNavEntry{
			WindowID:          win.ID,
			Kind:              "file",
			FilePath:          blk.FilePath,
			FileServerID:      kit.ServerIDForBlock(blk),
			TurnDiffSessionID: blk.TurnDiffSessionID,
		}
		if snap, ok := a.Host.PreviewSnapshot(blk.ID); ok {
			entry.FileProjectRoot = snap.ProjectRoot
			entry.TargetLine = snap.TargetLine
			entry.TargetEndLine = snap.TargetEndLine
			entry.TargetCol = snap.TargetCol
		}
		return entry, true
	}
	if blk == nil || blk.Kind != kit.BlockKindAgentChat || (a.Host.IsCompanionBlock(blk) && blk.SessionID == "") {
		blk = a.focusedWorkspaceChat(win)
	}
	if blk == nil {
		blk = a.PrimaryChatBlockInWindow(win)
	}
	blockID := ""
	if blk != nil {
		blockID = blk.ID
	}
	if blk != nil && blk.SessionID != "" {
		if sess, ok := a.AgentFindSession(blk.SessionID); ok {
			if sess.IsHiddenChild() {
				blockID = ""
				rootID := a.Host.Companion().RootCompanionParentID(sess.ID)
				if parent := a.ChatBlockForSessionInWindow(win, rootID); parent != nil {
					blockID = parent.ID
				}
			}
			return WorkspaceNavEntry{
				WindowID:  win.ID,
				BlockID:   blockID,
				Kind:      "session",
				SessionID: sess.ID,
				ProjectID: sess.ProjectID,
			}, true
		}
	}
	if proj, ok := a.AgentPaneProject(blk); ok {
		return WorkspaceNavEntry{
			WindowID:  win.ID,
			BlockID:   blockID,
			Kind:      "draft",
			ProjectID: proj.ID,
		}, true
	}
	return WorkspaceNavEntry{}, false
}

func (a *Controller) navEntryValid(e WorkspaceNavEntry) bool {
	switch e.Kind {
	case "session":
		sess, ok := a.AgentFindSession(e.SessionID)
		if !ok || !sess.IsHiddenChild() {
			return ok
		}
		parent, ok := a.AgentFindSession(a.Host.Companion().RootCompanionParentID(sess.ID))
		return ok && !parent.IsHiddenChild() && parent.ArchivedAt == nil
	case "draft":
		_, ok := a.AgentFindProject(e.ProjectID)
		return ok
	case "file":
		if e.TurnDiffSessionID != "" {
			_, ok := a.AgentFindSession(e.TurnDiffSessionID)
			return ok
		}
		return e.FilePath != ""
	case "tasks":
		_, ok := a.Host.Issues().Get(e.IssueID)
		return ok || e.IssueID == ""
	case "schedules", "workflows":
		return true
	default:
		return false
	}
}

func navEntriesEqual(a, b WorkspaceNavEntry) bool {
	return a == b
}

func (a *Controller) RecordWorkspaceNav() {
	if a.State.PaletteNav.navApplying {
		return
	}
	entry, ok := a.CurrentWorkspaceNavEntry()
	if !ok {
		return
	}
	if a.State.PaletteNav.NavIndex >= 0 && a.State.PaletteNav.NavIndex < len(a.State.PaletteNav.NavHistory) {
		if navEntriesEqual(a.State.PaletteNav.NavHistory[a.State.PaletteNav.NavIndex], entry) {
			return
		}
		a.State.PaletteNav.NavHistory = a.State.PaletteNav.NavHistory[:a.State.PaletteNav.NavIndex+1]
	} else {
		a.State.PaletteNav.NavHistory = nil
		a.State.PaletteNav.NavIndex = -1
	}
	a.State.PaletteNav.NavHistory = append(a.State.PaletteNav.NavHistory, entry)
	const maxNavHistory = 64
	if len(a.State.PaletteNav.NavHistory) > maxNavHistory {
		drop := len(a.State.PaletteNav.NavHistory) - maxNavHistory
		a.State.PaletteNav.NavHistory = append([]WorkspaceNavEntry(nil), a.State.PaletteNav.NavHistory[drop:]...)
	}
	a.State.PaletteNav.NavIndex = len(a.State.PaletteNav.NavHistory) - 1
}

// AmendWorkspaceNav names again the place the history is at, for a page that
// settled by itself on what it shows: the place is the same, so nothing is
// added, and going back to it later finds what the page showed.
func (a *Controller) AmendWorkspaceNav() {
	nav := &a.State.PaletteNav
	entry, ok := a.CurrentWorkspaceNavEntry()
	if nav.navApplying || !ok || nav.NavIndex < 0 || nav.NavIndex >= len(nav.NavHistory) {
		return
	}
	if nav.NavHistory[nav.NavIndex].Kind == entry.Kind {
		nav.NavHistory[nav.NavIndex] = entry
	}
}

func (a *Controller) pruneWorkspaceNavHistory() {
	if len(a.State.PaletteNav.NavHistory) == 0 {
		a.State.PaletteNav.NavIndex = -1
		return
	}
	filtered := make([]WorkspaceNavEntry, 0, len(a.State.PaletteNav.NavHistory))
	newIdx := -1
	for i, e := range a.State.PaletteNav.NavHistory {
		if !a.navEntryValid(e) {
			continue
		}
		if len(filtered) > 0 && navEntriesEqual(filtered[len(filtered)-1], e) {
			if i == a.State.PaletteNav.NavIndex {
				newIdx = len(filtered) - 1
			}
			continue
		}
		filtered = append(filtered, e)
		if i <= a.State.PaletteNav.NavIndex {
			newIdx = len(filtered) - 1
		}
	}
	a.State.PaletteNav.NavHistory = filtered
	if len(filtered) == 0 {
		a.State.PaletteNav.NavIndex = -1
		return
	}
	if newIdx < 0 {
		newIdx = 0
	}
	a.State.PaletteNav.NavIndex = newIdx
}

func (a *Controller) CanNavigateHistory(dir int) bool {
	if dir < 0 {
		return a.State.PaletteNav.NavIndex > 0
	}
	if dir > 0 {
		return a.State.PaletteNav.NavIndex >= 0 && a.State.PaletteNav.NavIndex+1 < len(a.State.PaletteNav.NavHistory)
	}
	return false
}

func (a *Controller) NavigateHistory(dir int) bool {
	if dir < 0 {
		return a.jumpToNavHistory(a.State.PaletteNav.NavIndex - 1)
	}
	if dir > 0 {
		return a.jumpToNavHistory(a.State.PaletteNav.NavIndex + 1)
	}
	return false
}

func (a *Controller) jumpToNavHistory(idx int) bool {
	if idx < 0 || idx >= len(a.State.PaletteNav.NavHistory) || idx == a.State.PaletteNav.NavIndex {
		return false
	}
	target := a.State.PaletteNav.NavHistory[idx]
	if !a.navEntryValid(target) {
		a.pruneWorkspaceNavHistory()
		return false
	}
	a.State.PaletteNav.NavIndex = idx
	a.ApplyNavEntry(target)
	return true
}

func (a *Controller) ApplyNavEntry(e WorkspaceNavEntry) {
	a.State.PaletteNav.navApplying = true
	defer func() { a.State.PaletteNav.navApplying = false }()

	if e.Kind == "tasks" {
		a.Host.ShowTasksPage(e.IssueID)
		return
	}
	if e.Kind == "schedules" {
		a.Host.ShowSchedulesPage()
		return
	}
	if e.Kind == "workflows" {
		a.Host.ShowWorkflowsPage(e.Flow)
		return
	}
	wl := a.Host.EnsureLayout()
	if e.WindowID != "" {
		for _, w := range wl.Windows {
			if w.ID == e.WindowID && w.HasSessions() {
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
		a.BindWorkspaceSession(e.SessionID, e.BlockID)
	case "draft":
		a.agentEnsureProjectRevealed(e.ProjectID)
		_, blk := a.workspaceChatTarget(e.BlockID)
		if blk != nil {
			pv := a.State.EnsurePaneView(blk.ID)
			a.pinOtherUnboundPaneProjects(blk.ID)
			a.SwitchChatBlockToDraft(blk, e.ProjectID)
			pv.TargetProjectID = e.ProjectID
			a.State.SidebarSearch.SelectedProjectID = e.ProjectID
			a.SyncAgentAttachments()
			a.Host.InvalidateAllWindows()
		}
	case "file":
		if e.TurnDiffSessionID != "" {
			diff := ""
			if sv := a.State.Sessions[e.TurnDiffSessionID]; sv != nil {
				diff = sv.TurnDiff
			}
			a.Host.OpenFilePreviewFromBlock("", e.FileProjectRoot, kit.FilePreviewTarget{
				ServerID:          e.FileServerID,
				Path:              a.Host.Msg().AgentTurnDiffTitle(),
				Diff:              diff,
				DiffKind:          "update",
				PreferDiff:        true,
				TurnDiffSessionID: e.TurnDiffSessionID,
			})
			return
		}
		a.Host.OpenFilePreviewFromBlock("", e.FileProjectRoot, kit.FilePreviewTarget{
			ServerID: e.FileServerID,
			Path:     e.FilePath,
			Line:     e.TargetLine,
			EndLine:  e.TargetEndLine,
			Col:      e.TargetCol,
		})
	}
}

func IsUntouchedEmptySession(s agentproto.Session) bool {
	return strings.TrimSpace(s.ActiveNativeThreadID()) == "" &&
		strings.TrimSpace(s.Title) == "" &&
		(s.Status == "" || s.Status == "idle") &&
		s.PinnedAt == nil &&
		s.SettledAt == nil &&
		s.ArchivedAt == nil &&
		strings.TrimSpace(s.LastError) == "" &&
		s.SidebarGroupParentID() == ""
}

func derivePromptSessionTitle(prompt string) string {
	const maxRunes = 44
	firstLine := ""
	for _, line := range strings.Split(AgentSessionTitleText(prompt), "\n") {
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

// agentPromptTitleText removes the $skill tokens a user wrote from the
// prompt a placeholder session title is derived from: the title names the
// task, not the skill that was attached to it.
func (a *Controller) agentPromptTitleText(blk *kit.UIBlock, pv *PaneView, prompt, projectID, engine string) string {
	if a == nil || prompt == "" || !strings.ContainsRune(prompt, '$') {
		return prompt
	}
	tokens := agentchat.ScanSkillTokens(prompt, a.paneSkills(blk, pv, projectID, engine))
	if len(tokens) == 0 {
		return prompt
	}
	runes := []rune(prompt)
	var out strings.Builder
	cursor := 0
	for _, tok := range tokens {
		if tok.Start < cursor || tok.End > len(runes) {
			continue
		}
		out.WriteString(string(runes[cursor:tok.Start]))
		cursor = tok.End
	}
	out.WriteString(string(runes[cursor:]))
	return collapseTitleSpaces(out.String())
}

// collapseTitleSpaces turns the runs of spaces a removed $skill token leaves
// behind into single spaces, so the title reads as one sentence.
func collapseTitleSpaces(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	pending := false
	for _, r := range s {
		if r == ' ' || r == '\t' {
			pending = true
			continue
		}
		if pending && out.Len() > 0 {
			out.WriteByte(' ')
		}
		pending = false
		out.WriteRune(r)
	}
	return out.String()
}

func (a *Controller) AgentCreateSession(projectID, bindBlockID string) {
	a.startDraft(projectID, bindBlockID, paneAbout{})
}

// StartIssueChat opens a new chat that works on a task from its first message
// on: in tabBlockID, the block of a Right Panel tab, or for "" where new chats
// open. first is what its message box holds, and send sends that at once. With
// workflow the first message starts a Workflow.
func (a *Controller) StartIssueChat(ref agentproto.IssueRef, projectID, tabBlockID, first string, send, workflow bool) {
	blk := a.Host.EnsureLayout().Blocks[tabBlockID]
	if blk != nil {
		pv := a.State.EnsurePaneView(blk.ID)
		a.leaveFlow(blk, pv)
		pv.paneAbout = paneAbout{Issue: &ref, ApartDraft: true}
		a.SwitchChatBlockToDraft(blk, projectID)
		pv.TargetProjectID = projectID
		pv.CompFocus.ComposerHandle.Focus()
		a.Host.InvalidateAllWindows()
	} else if blk = a.startDraft(projectID, "", paneAbout{Issue: &ref, ApartDraft: true}); blk == nil {
		return
	}
	pv := a.State.EnsurePaneView(blk.ID)
	if pv.Flow = (FlowDraft{}); workflow {
		a.putFlowOn(blk, pv)
	}
	if first == "" {
		return
	}
	a.State.EnsurePaneView(blk.ID).Draft = first
	if send {
		a.AgentSubmitOrSteer(blk.ID, first)
	}
}

// StartFlowChat opens a new chat whose first message starts a Workflow.
func (a *Controller) StartFlowChat(projectID string, pick agentchat.FlowPick) {
	if blk := a.startDraft(projectID, "", paneAbout{}); blk != nil {
		pv := a.State.EnsurePaneView(blk.ID)
		pv.Flow.Pick = pick
		a.putFlowOn(blk, pv)
	}
}

// startDraft opens a new chat for what it is about, and returns its pane, or nil
// when none opens.
func (a *Controller) startDraft(projectID, bindBlockID string, about paneAbout) *kit.UIBlock {
	if projectID == "" {
		return nil
	}
	if projectID == a.Host.CreationVirtualProjectID() {
		if bindBlockID != "" {
			if wl := a.Host.EnsureLayout(); wl != nil {
				if win := wl.ActiveWindow(); win != nil {
					win.FocusedBlockID = bindBlockID
				}
			}
		}
		a.Host.OpenCreationSession(true)
		return nil
	}
	if _, ok := a.AgentFindProject(projectID); !ok {
		return nil
	}
	a.agentEnsureProjectRevealed(projectID)

	wl := a.Host.EnsureLayout()
	if wl.WindowContainingBlock(bindBlockID).Side() != "" {
		bindBlockID = "" // a session never takes the place of a bot's chat or of the tasks
	}
	var win *kit.WorkspaceWindow
	var blk *kit.UIBlock
	if bindBlockID != "" {
		blk = wl.Blocks[bindBlockID]
		if blk == nil {
			return nil
		}
		win = wl.WindowContainingBlock(bindBlockID)
		if win != nil {
			wl.ActiveWindowID = win.ID
		} else {
			win = wl.ActiveWindow()
		}
		if win != nil {
			win.FocusedBlockID = blk.ID
			if win.ZoomedBlockID != "" && win.ZoomedBlockID != blk.ID {
				win.ZoomedBlockID = ""
			}
		}
	} else {
		win, blk = a.EnsureChatTargetInActiveWindow()
		if blk == nil {
			return nil
		}
	}

	// Preserve existing unbound panes' target projects before updating the global default.
	a.pinOtherUnboundPaneProjects(blk.ID)
	pv := a.State.EnsurePaneView(blk.ID)
	a.leaveTalk(blk, pv)
	a.leaveFlow(blk, pv)
	pv.paneAbout = paneAbout{ApartDraft: about.ApartDraft}
	a.SwitchChatBlockToDraft(blk, projectID)
	pv.paneAbout = about
	pv.PickerUI.ModelOverride = ""
	pv.PickerUI.EffortOverride = ""
	pv.PendingOrchestrationID = ""
	pv.Flow = FlowDraft{} // a new chat is an ordinary one
	pv.Cosmos = cosmos.DirectorState{}
	pv.EmptyFluid = kit.PixelFluidState{}
	pv.TargetProjectID = projectID
	a.State.SidebarSearch.SelectedProjectID = projectID
	a.State.SidebarSearch.SelectedProjectAuto = false
	a.Host.EnterPhoneThreadView()
	a.RecordWorkspaceNav()
	a.SyncAgentAttachments()
	pv.CompFocus.ComposerHandle.Focus()
	a.Host.InvalidateAllWindows()
	return blk
}

func (a *Controller) AgentRenameSession(sessionID, title string) {
	sid, _ := kit.SplitServerEntityID(sessionID)
	a.gwMgr.EnsureServerReadyForAction(sid)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx := context.Background()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.session.rename", map[string]any{
			"session_id": sessionID,
			"title":      title,
		}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.Host.QueueErrorToast(err)
				return
			}
			a.gwMgr.RecordMutationAgentIndex(sid, out.Index)
			a.Host.InvalidateAllWindows()
		})
	})
}

const AgentTitleRegenToastID = "codex-title-regen"

// handleCodexTitleEvent reports the outcome of a title regeneration the user
// asked for, so a failure or a no-op does not look like nothing happened.
func (a *Controller) HandleAgentTitleEvent(ev agentproto.TitleEvent) {
	apply := func() {
		if ev.Kind != agentproto.TitleEventSingle {
			return
		}
		a.Host.CloseToastID(AgentTitleRegenToastID)
		switch ev.Status {
		case agentproto.TitleStatusFailed:
			a.Host.QueueToast("error", a.Host.Msg().NotifStatusError(), ev.Error)
		case agentproto.TitleStatusUnchanged:
			a.Host.QueueToast("info", a.Host.Msg().AgentTitleUnchangedToast(), "")
		}
	}
	if a.Host.RuntimeReady() {
		mygo.RunOnMain(apply)
	} else {
		apply()
	}
}

// codexTitleRegenBlockedReason says why Regenerate Title cannot run right now;
// an empty reason means the action is available.
func AgentTitleRegenBlockedReason(tx locales.Messages, sess agentproto.Session, turnRunning bool) string {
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

func (a *Controller) AgentRegenerateSessionTitle(sessionID string) {
	if sessionID == "" {
		return
	}
	// The sample can take a while to start, so confirm the click right away.
	a.Host.QueueToastID(AgentTitleRegenToastID, "info", a.Host.Msg().AgentRegeneratingTitle(), "", 60*time.Second)
	sid, _ := kit.SplitServerEntityID(sessionID)
	a.gwMgr.EnsureServerReadyForAction(sid)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx := context.Background()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.session.regenerate_title", map[string]any{
			"session_id": sessionID,
		}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.Host.CloseToastID(AgentTitleRegenToastID)
				a.Host.QueueErrorToast(err)
				return
			}
			a.gwMgr.RecordMutationAgentIndex(sid, out.Index)
			a.Host.InvalidateAllWindows()
		})
	})
}

func (a *Controller) AgentArchiveSession(sessionID string) {
	a.AgentArchiveSessions([]string{sessionID})
}

func (a *Controller) BindCreatedAgentSession(req AgentTurnSubmitRequest, bind AgentCreatedSessionBind) {
	projectID, blockID, prompt := req.ProjectID, req.BlockID, req.Prompt
	model, effort, sandboxMode := req.Model, req.Effort, req.SandboxMode
	atts, media, skills, mentions := req.Attachments, req.Media, req.Skills, req.Mentions
	sess, snap := bind.Session, bind.Index
	alreadyAttached, lastSeq, prebuiltOpt := bind.AlreadyAttached, bind.LastSeq, bind.PrebuiltOpt
	turnStarted, startedTurnID := bind.TurnStarted, bind.StartedTurnID
	var pv *PaneView
	var pendingDraft string
	var pendingAtts []string
	var pendingMedia []agentproto.MediaInput
	var pendingSkills []agentproto.SkillInput
	var pendingMentions []agentproto.MentionInput
	var pendingOrch string
	if blockID != "" {
		pv = a.State.EnsurePaneView(blockID)
		pendingDraft = pv.Draft
		pendingAtts = agentchat.CloneStrings(pv.Attachments)
		pendingMedia = agentchat.CloneMedia(pv.Media)
		pendingSkills = agentchat.CloneSkills(pv.SelectedSkills)
		pendingMentions = agentchat.CloneMentions(pv.Mentions)
		pendingOrch = pv.PendingOrchestrationID
		pv.PendingOrchestrationID = ""
	}
	ownerSID, _ := kit.SplitServerEntityID(sess.ID)
	a.gwMgr.RecordMutationAgentIndex(ownerSID, snap)
	a.State.SidebarSearch.SelectedProjectID = projectID
	a.State.SidebarSearch.SelectedProjectAuto = false
	a.gwMgr.SetRememberedNewSessionProjectID(projectID)
	a.agentEnsureProjectRevealed(projectID)
	sv := a.State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Hydration.NeedsHydrate = false
	catchUpCreatedReplay := false
	if alreadyAttached && a.gwMgr.HasControlBackendFor(ownerSID) {
		a.State.Attached[sess.ID] = true
		if (lastSeq > sv.LastSeq || ownerSID != gateway.LocalServerID) && !a.gwMgr.IsInlineTestGateway() {
			// Initial live events up to lastSeq (or emitted on a remote peer
			// before ingress peerHub registered trackRemoteAttach) may not have
			// reached sv yet; replay from sv.LastSeq instead of jumping past them.
			catchUpCreatedReplay = true
		} else if lastSeq > sv.LastSeq {
			sv.LastSeq = lastSeq
		}
	}
	if blockID != "" {
		if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil && blk.SessionID == "" {
			if pv != nil {
				pv.Draft = ""
				pv.Attachments = nil
				pv.Media = nil
				pv.SelectedSkills = nil
				pv.Mentions = nil
			}
			a.Host.PromoteDraftPanesToSession(blk, sess.ID)
			a.SwitchBlockSession(blk, sess.ID)
			pane := a.State.EnsurePaneView(blockID)
			pane.PickerUI.ModelOverride = model
			pane.PickerUI.EffortOverride = effort
			pane.PickerUI.SandboxOverride = sandboxMode
			pane.CompFocus.ComposerHandle.Focus()
			if win := a.Host.EnsureLayout().WindowContainingBlock(blockID); win != nil &&
				a.State.PaletteNav.NavIndex >= 0 && a.State.PaletteNav.NavIndex < len(a.State.PaletteNav.NavHistory) &&
				a.State.PaletteNav.NavHistory[a.State.PaletteNav.NavIndex].Kind == "draft" &&
				a.State.PaletteNav.NavHistory[a.State.PaletteNav.NavIndex].WindowID == win.ID &&
				a.State.PaletteNav.NavHistory[a.State.PaletteNav.NavIndex].BlockID == blockID {
				a.State.PaletteNav.NavHistory[a.State.PaletteNav.NavIndex] = WorkspaceNavEntry{
					WindowID:  win.ID,
					BlockID:   blockID,
					Kind:      "session",
					SessionID: sess.ID,
					ProjectID: projectID,
				}
			} else {
				a.RecordWorkspaceNav()
			}
		}
	} else {
		a.BindActivePaneToSession(sess.ID)
	}
	a.SyncAgentAttachments()
	if catchUpCreatedReplay && !sv.Hydration.AttachInFlight {
		a.AgentAttachSession(sess.ID, false)
	}
	startTurn := func() {
		a.SubmitAgentTurn(AgentTurnSubmitRequest{
			SessionID: sess.ID, BlockID: blockID, Prompt: prompt,
			Attachments: atts, Media: media, Skills: skills, Mentions: mentions, PrebuiltOpt: prebuiltOpt,
		})
	}
	if bind.Message != nil {
		a.showFlowStart(blockID, sess.ID, prebuiltOpt, *bind.Message)
	} else if turnStarted {
		if req.PrebuiltOpt == nil {
			req.PrebuiltOpt = prebuiltOpt
		}
		a.ApplyBoundAtomicTurnStart(sv, pv, req, startedTurnID)
	} else if pendingOrch == OrchestrationIDOrchestrator {
		sv.Orchestrator = &agentproto.OrchestratorState{
			Enabled:      true,
			Phase:        "plan",
			PlannerSlot:  agentproto.ProfileSlotPlanner,
			ExecutorSlot: agentproto.ProfileSlotExecutor,
		}
		if a.HasAttachedServerForSession(sess.ID) {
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
			pv.Draft = pendingDraft
		}
		if len(pendingAtts) > 0 {
			pv.Attachments = pendingAtts
		}
		if len(pendingMedia) > 0 {
			pv.Media = pendingMedia
		}
		if len(pendingSkills) > 0 {
			pv.SelectedSkills = pendingSkills
		}
		if len(pendingMentions) > 0 {
			pv.Mentions = pendingMentions
		}
		if blockID != "" {
			if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil && blk.SessionID == sess.ID {
				a.SavePersistedPaneDraft(blk, pv, "")
			}
		}
	}
}

func (a *Controller) ApplyBoundAtomicTurnStart(sv *SessionView, pv *PaneView, req AgentTurnSubmitRequest, startedTurnID string) {
	sessID := ""
	if pv != nil && req.BlockID != "" {
		if blk := a.Host.EnsureLayout().Blocks[req.BlockID]; blk != nil {
			sessID = blk.SessionID
		}
	}
	if sessID == "" {
		for id, v := range a.State.Sessions {
			if v == sv {
				sessID = id
				break
			}
		}
	}
	sv.ClearTurnError()
	sv.Hydration.HydrateError = false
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
				cleanMedia, cleanAtts := AgentCombinePromptAndExplicitMedia(req.Prompt, req.Media, req.Attachments)
				cleanSkills := agentchat.CleanSkills(req.Skills)
				cleanMentions := agentchat.PruneMentions(req.Prompt, req.Mentions)
				optItem = a.NewOptimisticAgentUserItem(req.Prompt, strings.TrimSpace(req.Prompt), cleanAtts, cleanMedia, cleanSkills, cleanMentions)
			}
			optItem.TurnID = startedTurnID
			insertIdx := len(sv.Items)
			for i, it := range sv.Items {
				if it != nil && it.TurnID == startedTurnID {
					insertIdx = i
					break
				}
			}
			if insertIdx < len(sv.Items) {
				sv.Items = append(sv.Items, nil)
				copy(sv.Items[insertIdx+1:], sv.Items[insertIdx:])
				sv.Items[insertIdx] = optItem
			} else {
				sv.Items = append(sv.Items, optItem)
			}
			sv.IndexRenderItem(optItem)
			sv.ContentSeq++
		}
		if sv.ActiveTurnID == "" && !sv.isTurnSettled(startedTurnID) && (sv.Status == "" || sv.Status == "running") {
			sv.ActiveTurnID = startedTurnID
			if sess, ok := a.AgentFindSession(sessID); sv.Status == "" && (!ok || sess.Status == "" || sess.Status == "running") {
				sv.Status = "running"
			}
		}
		if pv != nil {
			pinKey := ""
			for _, it := range sv.Items {
				if it != nil && it.Kind == "user" && (it.TurnID == startedTurnID || startedTurnID == "") {
					pinKey = agentchat.ItemKey(it)
				}
			}
			if pinKey != "" && req.BlockID != "" {
				a.armChatPanePinTop(req.BlockID, sessID, pinKey)
			} else {
				pv.Creating.PinnedBottom = true
				pv.ScrollAnchor.HoldScrollFrames = 0
				pv.Scroll.Y = math.MaxFloat32
			}
		}
	} else {
		a.finishAgentGoalCommand(sessID, req.Prompt, sv)
	}
	a.Host.InvalidateAllWindows()
}

func claudeSettledBgTaskStopIDs(sv *SessionView) []string {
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
	const bgIDMarker = agentchat.BackgroundCommandIDMarker
	commandMayBeBgRunning := func(it *AgentRenderItem) bool {
		if it == nil || it.Kind != "command" {
			return false
		}
		if agentchat.ItemBackgroundRunning(it) {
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

func (a *Controller) AgentInterruptTurn(sessionID string) {
	a.agentInterruptTurn(sessionID)
}

// agentInterruptTurn stops the active turn.
func (a *Controller) agentInterruptTurn(sessionID string) {
	if sessionID == "" {
		return
	}
	sid, rawSessionID := kit.SplitServerEntityID(sessionID)
	gen := a.gwMgr.ServerGenFor(sid)
	now := time.Now()
	escalateForce := false
	sv := a.State.Sessions[sessionID]
	sess, hasSess := a.AgentFindSession(sessionID)
	stillBusy := (sv != nil && (sv.Status == "running" || sv.ActiveTurnID != "")) || (hasSess && (sess.Status == "running" || sess.BackgroundTaskCount > 0))
	if a.lastInterruptAt == nil {
		a.lastInterruptAt = make(map[string]time.Time)
	}
	if prev, ok := a.lastInterruptAt[sessionID]; ok && !prev.IsZero() && now.Sub(prev) <= 5*time.Second && stillBusy {
		escalateForce = true
		delete(a.lastInterruptAt, sessionID)
	} else {
		a.lastInterruptAt[sessionID] = now
	}
	var remoteBgTaskIDs []string
	var remoteBgDriver string
	if !escalateForce && sid != gateway.LocalServerID && rawSessionID != "" {
		if hasSess && sess.BackgroundTaskCount > 0 &&
			a.Host.ProviderCapabilitiesForServer(sid, sess.EffectiveEngine()).SupportsStopTask {
			if sv == nil || sv.ActiveTurnID == "" {
				remoteBgTaskIDs = claudeSettledBgTaskStopIDs(sv)
				remoteBgDriver = strings.TrimSpace(sess.EffectiveEngine())
			}
		}
	}
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		port := a.chatPort()
		var err error
		if escalateForce {
			err = port.ForceStopSession(ctx, sid, sessionID)
		} else {
			err = port.InterruptTurn(ctx, sid, sessionID)
		}
		if err == nil && len(remoteBgTaskIDs) > 0 {
			time.Sleep(120 * time.Millisecond)
			stillBgCh := make(chan bool, 1)
			a.AgentRunMain(func() {
				stillBg := false
				if a.gwMgr.ServerGenFor(sid) == gen && a.gwMgr.HasControlBackendFor(sid) {
					if cur, ok := a.AgentFindSession(sessionID); ok && cur.BackgroundTaskCount > 0 {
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
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen || err == nil {
				return
			}
			a.State.EnsureSessionView(sessionID).SetTurnError(err.Error(), "", "")
			a.ShowAgentActionFailure(sessionID, err.Error())
			a.Host.InvalidateAllWindows()
		})
	})
}

func (a *Controller) agentExtendTurnStall(sessionID string, d time.Duration) {
	if sessionID == "" {
		return
	}
	sid, _ := kit.SplitServerEntityID(sessionID)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := a.chatPort().ExtendTurnStall(ctx, sid, sessionID, d)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen || err == nil {
				return
			}
			a.ShowAgentActionFailure(sessionID, err.Error())
			a.Host.InvalidateAllWindows()
		})
	})
}
