package main

import (
	"context"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
	"path/filepath"
	"strings"
	"time"
)

type lastWorktreeChoice struct {
	Path   string
	Branch string
}

type worktreeUIActionHooks struct {
	onCancel         func(sessionID string)
	onWorkLocally    func(sessionID string)
	onRetry          func(sessionID string)
	onContinue       func(sessionID string)
	onOpenTerminal   func(terminalID string)
	onCheckoutPR     func(ref string)
	onReuseWorktree  func(wtPath, branch string)
	onDeleteSession  func(sessionID string)
	onRemoveWorktree func(wtPath string, force bool)
	onSettingsSaved  func(next agentsvc.WorktreeSettings)
	onRunCleanupNow  func(projectID string) agentsvc.WorktreeCleanupReport
}

type agentOrphanWorktreeConfirm struct {
	open         bool
	action       string // "archive" or "delete"
	sessionID    string
	projectID    string
	projectRoot  string
	worktreePath string
	branch       string
	busy         bool
}

func sidebarSessionWorktreeLabel(sess agentsvc.Session) string {
	wt := strings.TrimSpace(sess.WorktreePath)
	if wt == "" {
		return ""
	}
	base := filepath.Base(wt)
	br := strings.TrimSpace(sess.Branch)
	if br != "" {
		return base + " · " + br
	}
	return base
}

func (a *app) sessionNeedsOrphanWorktreeConfirm(sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return false
	}
	sess, ok := a.agentFindSessionAny(sid)
	if !ok || strings.TrimSpace(sess.WorktreePath) == "" || sess.IsHiddenChild() {
		return false
	}
	resolved := a.resolvedWorktreeSettingsForProject(sess.ProjectID)
	if resolved.Cleanup.WorktreeOnDelete {
		return false
	}
	wtClean := filepath.Clean(strings.TrimSpace(sess.WorktreePath))
	for _, s := range a.agent.index.Sessions {
		if s.ID == sid || s.IsHiddenChild() || strings.TrimSpace(s.WorktreePath) == "" {
			continue
		}
		if filepath.Clean(strings.TrimSpace(s.WorktreePath)) == wtClean {
			return false
		}
	}
	for _, s := range a.agent.index.ArchivedSessions {
		if s.ID == sid || s.IsHiddenChild() || strings.TrimSpace(s.WorktreePath) == "" {
			continue
		}
		if filepath.Clean(strings.TrimSpace(s.WorktreePath)) == wtClean {
			return false
		}
	}
	return true
}

func (a *app) sessionNeedsOrphanWorktreeConfirmForArchive(sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return false
	}
	sess, ok := a.agentFindSession(sid)
	if !ok || strings.TrimSpace(sess.WorktreePath) == "" || sess.IsHiddenChild() {
		return false
	}
	resolved := a.resolvedWorktreeSettingsForProject(sess.ProjectID)
	if resolved.Cleanup.WorktreeOnDelete {
		return false
	}
	wtClean := filepath.Clean(strings.TrimSpace(sess.WorktreePath))
	for _, s := range a.agent.index.Sessions {
		if s.ID == sid || s.IsHiddenChild() || strings.TrimSpace(s.WorktreePath) == "" {
			continue
		}
		if filepath.Clean(strings.TrimSpace(s.WorktreePath)) == wtClean {
			return false
		}
	}
	return true
}

func (a *app) requestArchiveSessionWithWorktreeCheck(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	if !a.sessionNeedsOrphanWorktreeConfirmForArchive(sid) {
		a.agentArchiveSession(sid)
		return
	}
	sess, _ := a.agentFindSession(sid)
	projRoot := ""
	if proj, ok := a.agentFindProject(sess.ProjectID); ok {
		projRoot = proj.RootPath
	}
	a.agent.mediaModals.orphanWTConfirm = agentOrphanWorktreeConfirm{
		open:         true,
		action:       "archive",
		sessionID:    sid,
		projectID:    sess.ProjectID,
		projectRoot:  projRoot,
		worktreePath: sess.WorktreePath,
		branch:       sess.Branch,
	}
	a.invalidateAllWindows()
}

func (a *app) requestDeleteSessionWithWorktreeCheck(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	deleteDirectly := func() {
		if a.agent.wtPrefsA.worktreeActionHooks != nil && a.agent.wtPrefsA.worktreeActionHooks.onDeleteSession != nil {
			a.agent.wtPrefsA.worktreeActionHooks.onDeleteSession(sid)
			return
		}
		a.agentDeleteSessionWithResult(sid, nil)
	}

	if !a.sessionNeedsOrphanWorktreeConfirm(sid) {
		deleteDirectly()
		return
	}
	sess, _ := a.agentFindSessionAny(sid)
	projRoot := ""
	if proj, ok := a.agentFindProject(sess.ProjectID); ok {
		projRoot = proj.RootPath
	}
	a.agent.mediaModals.orphanWTConfirm = agentOrphanWorktreeConfirm{
		open:         true,
		action:       "delete",
		sessionID:    sid,
		projectID:    sess.ProjectID,
		projectRoot:  projRoot,
		worktreePath: sess.WorktreePath,
		branch:       sess.Branch,
	}
	a.invalidateAllWindows()
}

func renderWorktreeActionButton(c *ui.Context, o agentReqButtonOpts) ui.Element {
	btn := agentReqActionButton(c, o)
	fg := o.Palette.Text
	if o.Primary {
		fg = o.Palette.AccentOnSolid
	} else if o.Danger {
		fg = o.Palette.Danger
	}
	if o.Disabled {
		fg = o.Tones.Tertiary
	}
	btn.Children(func() {
		ui.Text(c, o.Label).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
	})
	return btn
}

func (a *app) renderOrphanWorktreeDeleteModal(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec, tx locales.Messages,
) {
	st := &a.agent.mediaModals.orphanWTConfirm
	if !st.open {
		return
	}
	disableMotion := a.agentMotionDisabled(c)
	ui.DialogBase(c.Key("orphan-wt-del-modal"), &st.open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.36))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 420)
		panel.Column().Gap(12).Background(surf.PopoverBg).
			Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.32)).Clip().Label(tx.WtOrphanDeleteTitle())
		a.styleAdaptiveDialogPanel(c, panel, sheet, surf.PopoverBorder, 16, 18, 18, 18)
		panel.Children(func() {
			ui.Text(c, tx.WtOrphanDeleteTitle()).FontSize(15).FontWeight(600).TextColor(p.Text)
			ui.Text(c, tx.WtOrphanDeleteBodyFmt(displayHomeText(st.worktreePath))).
				FontSize(12.5).TextColor(tones.Secondary)
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				renderWorktreeActionButton(c, agentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf, Key: "orphan-wt-cancel",
					Label: tx.AgentReqCancel(), Disabled: st.busy, DisableMotion: disableMotion,
					OnClick: func() { st.open = false },
				})
				runSessionAction := func(targetSID, act string) {
					if act == "archive" {
						a.agentArchiveSession(targetSID)
						return
					}
					if a.agent.wtPrefsA.worktreeActionHooks != nil && a.agent.wtPrefsA.worktreeActionHooks.onDeleteSession != nil {
						a.agent.wtPrefsA.worktreeActionHooks.onDeleteSession(targetSID)
					} else {
						a.agentDeleteSessionWithResult(targetSID, nil)
					}
				}
				renderWorktreeActionButton(c, agentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf, Key: "orphan-wt-keep",
					Label: tx.WtOrphanDeleteKeep(), Disabled: st.busy, DisableMotion: disableMotion,
					OnClick: func() {
						targetSID := st.sessionID
						act := st.action
						st.open = false
						runSessionAction(targetSID, act)
					},
				})
				renderWorktreeActionButton(c, agentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf, Key: "orphan-wt-delete",
					Label: tx.WtOrphanDeleteConfirm(), Danger: true, Disabled: st.busy, DisableMotion: disableMotion,
					OnClick: func() {
						targetSID := st.sessionID
						targetWT := st.worktreePath
						targetRoot := st.projectRoot
						act := st.action
						st.open = false
						runSessionAction(targetSID, act)
						a.agentRemoveWorktree(targetWT, targetRoot, true)
					},
				})
			})
		})
	})
}

func (a *app) agentRemoveWorktree(wtPath, projectRoot string, force bool) {
	if a.agent.wtPrefsA.worktreeActionHooks != nil && a.agent.wtPrefsA.worktreeActionHooks.onRemoveWorktree != nil {
		a.agent.wtPrefsA.worktreeActionHooks.onRemoveWorktree(wtPath, force)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, _, err := a.callAgentRPCWithGeneration(ctx, localServerID, "worktree.remove", map[string]any{
			"worktree_path": wtPath,
			"project_root":  projectRoot,
			"force":         force,
		}, nil)
		if err != nil {
			mygo.RunOnMain(func() {
				a.queueErrorToast(err)
				a.invalidateAllWindows()
			})
		}
	}()
}

func (a *app) agentCheckoutPRInWorktree(blockID, serverID, repoRoot, projectID, sessionID, prRef string) {
	if a.agent.wtPrefsA.worktreeActionHooks != nil && a.agent.wtPrefsA.worktreeActionHooks.onCheckoutPR != nil {
		a.agent.wtPrefsA.worktreeActionHooks.onCheckoutPR(prRef)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var out struct {
			PRNumber     int    `json:"pr_number"`
			Branch       string `json:"branch"`
			WorktreePath string `json:"worktree_path"`
		}
		_, _, err := a.callAgentRPCWithGeneration(ctx, serverID, "fs.git.checkout_pr", map[string]any{
			"path":            repoRoot,
			"pr_ref":          prRef,
			"create_worktree": true,
			"project_id":      projectID,
			"session_id":      sessionID,
		}, &out)
		mygo.RunOnMain(func() {
			if cur := a.agent.panes[blockID]; cur != nil {
				cur.wsGitA.wsCheckoutBusy = false
				if err != nil {
					cur.wsGitA.wsBranchesErr = err.Error()
				} else {
					cur.wsGitA.wsBranchesErr = ""
					cur.wsGitA.wsBranchQuery = ""
					cur.closeAllTDMenus()
					if out.WorktreePath != "" {
						a.recordLastWorktreeForProject(projectID, out.WorktreePath, out.Branch)
					}
					a.queueToast("success", a.msg().WorkspaceBranchSwitchedTitle(), out.Branch)
				}
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) agentRebindSessionToWorktree(blockID, serverID, sessionID, wtPath, branch string) {
	if a.agent.wtPrefsA.worktreeActionHooks != nil && a.agent.wtPrefsA.worktreeActionHooks.onReuseWorktree != nil {
		a.agent.wtPrefsA.worktreeActionHooks.onReuseWorktree(wtPath, branch)
		return
	}
	if pv := a.agent.panes[blockID]; pv != nil {
		pv.wtPicker.wtMode = agentsvc.WorkspaceStrategyExistingWorktree
		pv.wtPicker.wtExistingPath = wtPath
		pv.wtPicker.wtExistingBranch = branch
		pv.wsGitA.wsBranchHold = branch
		pv.wsGitA.wsBranchHoldUntil = time.Now().Add(4 * time.Second)
		pv.closeAllTDMenus()
	}
	if sid := strings.TrimSpace(sessionID); sid != "" {
		srvID, rawSID := splitServerEntityID(sid)
		if serverID != "" {
			srvID = serverID
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, _, err := a.callAgentRPCWithGeneration(ctx, srvID, "agent.worktree.rebind", map[string]any{
				"session_id":    rawSID,
				"worktree_path": wtPath,
				"branch":        branch,
			}, nil)
			if err != nil {
				mygo.RunOnMain(func() {
					a.queueErrorToast(err)
					a.invalidateAllWindows()
				})
			}
		}()
	}
	a.invalidateAllWindows()
}

func (a *app) recordLastWorktreeForProject(projectID, wtPath, branch string) {
	pid := strings.TrimSpace(projectID)
	p := strings.TrimSpace(wtPath)
	if pid == "" || p == "" {
		return
	}
	if a.agent.wtPrefsA.lastWorktreeByProject == nil {
		a.agent.wtPrefsA.lastWorktreeByProject = make(map[string]lastWorktreeChoice)
	}
	a.agent.wtPrefsA.lastWorktreeByProject[pid] = lastWorktreeChoice{
		Path:   p,
		Branch: strings.TrimSpace(branch),
	}
}

func (a *app) lastWorktreeForProject(projectID string) (lastWorktreeChoice, bool) {
	if a == nil || a.agent.wtPrefsA.lastWorktreeByProject == nil {
		return lastWorktreeChoice{}, false
	}
	ch, ok := a.agent.wtPrefsA.lastWorktreeByProject[strings.TrimSpace(projectID)]
	if !ok || strings.TrimSpace(ch.Path) == "" {
		return lastWorktreeChoice{}, false
	}
	return ch, true
}

func (a *app) setAgentWorktreeSetupSnapshot(sessionID string, snap *agentsvc.WorktreeSetupSnapshot) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	if a.agent.wtPrefsA.worktreeSetupBySession == nil {
		a.agent.wtPrefsA.worktreeSetupBySession = make(map[string]*agentsvc.WorktreeSetupSnapshot)
	}
	if snap == nil {
		delete(a.agent.wtPrefsA.worktreeSetupBySession, sid)
		return
	}
	cp := *snap
	cp.Stages = make([]agentsvc.WorktreeSetupStage, len(snap.Stages))
	for i, st := range snap.Stages {
		st.Tail = append([]string(nil), st.Tail...)
		if st.Percent != nil {
			v := *st.Percent
			st.Percent = &v
		}
		cp.Stages[i] = st
	}
	if snap.SetupScript != nil {
		sc := *snap.SetupScript
		cp.SetupScript = &sc
	}
	a.agent.wtPrefsA.worktreeSetupBySession[sid] = &cp
	if cp.WorktreePath != "" {
		if sess, ok := a.agentFindSession(sid); ok {
			a.recordLastWorktreeForProject(sess.ProjectID, cp.WorktreePath, cp.Branch)
		}
	}
}

func (a *app) agentWorktreeSetupSnapshot(sessionID string) *agentsvc.WorktreeSetupSnapshot {
	if a == nil || a.agent.wtPrefsA.worktreeSetupBySession == nil {
		return nil
	}
	return a.agent.wtPrefsA.worktreeSetupBySession[strings.TrimSpace(sessionID)]
}

func (a *app) resolvedWorktreeSettingsForProject(projectID string) agentsvc.ResolvedWorktreeSettings {
	sid, rawPID := splitServerEntityID(projectID)
	base := agentsvc.DefaultWorktreeSettings()
	if a != nil {
		base = a.currentWorktreeSettingsForServer(sid)
	}
	res := agentsvc.ResolvedWorktreeSettings{
		WorktreesDirectory:          base.WorktreesDirectory,
		FastCheckout:                base.FastCheckout,
		NewWorktreesStartFromOrigin: base.NewWorktreesStartFromOrigin,
		WorktreeSubmodules:          base.WorktreeSubmodules,
		BranchNamingMode:            base.BranchNamingMode,
		BranchNamePrefix:            base.BranchNamePrefix,
		BranchNameInstructions:      base.BranchNameInstructions,
		Cleanup:                     base.Cleanup,
	}
	if ov, ok := base.ProjectOverrides[rawPID]; ok {
		if ov.NewWorktreesStartFromOrigin != nil {
			res.NewWorktreesStartFromOrigin = *ov.NewWorktreesStartFromOrigin
		}
		if ov.WorktreeSubmodules != nil && *ov.WorktreeSubmodules != "" {
			res.WorktreeSubmodules = *ov.WorktreeSubmodules
		}
		if ov.BranchNamingMode != nil && *ov.BranchNamingMode != "" {
			res.BranchNamingMode = *ov.BranchNamingMode
		}
		if ov.BranchNamePrefix != nil {
			res.BranchNamePrefix = *ov.BranchNamePrefix
		}
		if ov.BranchNameInstructions != nil {
			res.BranchNameInstructions = *ov.BranchNameInstructions
		}
		switch ov.CleanupMode {
		case agentsvc.WorktreeCleanupModeOff:
			res.Cleanup = agentsvc.WorktreeCleanupRules{
				WorktreeKeepWhen: res.Cleanup.WorktreeKeepWhen,
			}
		case agentsvc.WorktreeCleanupModeCustom:
			if ov.Cleanup != nil {
				res.Cleanup = *ov.Cleanup
			}
		}
	}
	return res
}

func (pv *agentPaneView) effectiveWorktreeStrategy(resolved agentsvc.ResolvedWorktreeSettings) agentsvc.WorkspaceStrategy {
	if pv == nil {
		return agentsvc.WorkspaceStrategy{Type: agentsvc.WorkspaceStrategyLocal}
	}
	mode := strings.TrimSpace(pv.wtPicker.wtMode)
	if mode == "" {
		mode = agentsvc.WorkspaceStrategyLocal
	}
	switch mode {
	case agentsvc.WorkspaceStrategyWorktree:
		startRemote := resolved.NewWorktreesStartFromOrigin
		if pv.wtPicker.wtStartFromRemote != nil {
			startRemote = *pv.wtPicker.wtStartFromRemote
		}
		return agentsvc.WorkspaceStrategy{
			Type:            agentsvc.WorkspaceStrategyWorktree,
			BaseRef:         strings.TrimSpace(pv.wtPicker.wtBaseBranch),
			StartFromOrigin: startRemote,
			Repositories:    append([]string(nil), pv.wtPicker.wtSelectedRepos...),
		}
	case agentsvc.WorkspaceStrategyExistingWorktree:
		return agentsvc.WorkspaceStrategy{
			Type:         agentsvc.WorkspaceStrategyExistingWorktree,
			WorktreePath: strings.TrimSpace(pv.wtPicker.wtExistingPath),
			Branch:       strings.TrimSpace(pv.wtPicker.wtExistingBranch),
		}
	default:
		return agentsvc.WorkspaceStrategy{Type: agentsvc.WorkspaceStrategyLocal}
	}
}

type composerWorktreeControlsArgs struct {
	t              *ui.Theme
	p              uiPalette
	tones          agentTones
	surf           agentSurfaceSpec
	tx             locales.Messages
	blk            *UIBlock
	pv             *agentPaneView
	proj           agentsvc.Project
	currentBranch  string
	metaCtrlH      float32
	availableWidth float32
	compactDocked  bool
	sideChatRow    bool
	iconOnlyBranch bool
}

func (a *app) renderComposerWorktreeControls(c *ui.Context, args composerWorktreeControlsArgs) {
	p, tones, surf, tx := args.p, args.tones, args.surf, args.tx
	blk, pv, proj, currentBranch := args.blk, args.pv, args.proj, args.currentBranch
	metaCtrlH, compactDocked, sideChatRow, iconOnlyBranch, availableWidth := args.metaCtrlH, args.compactDocked, args.sideChatRow, args.iconOnlyBranch, args.availableWidth
	if pv == nil || blk == nil {
		return
	}
	// Check if bound to an already-launched session.
	var boundSess agentsvc.Session
	hasBound := false
	isLocked := false
	if blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok {
			boundSess = sess
			hasBound = true
			if sess.MessageCount > 0 || strings.TrimSpace(sess.ActiveNativeThreadID()) != "" ||
				sess.Status == "running" || strings.TrimSpace(sess.WorktreePath) != "" ||
				a.agentWorktreeSetupSnapshot(sess.ID) != nil {
				isLocked = true
			}
		}
	}

	// Already-started session bound to a worktree: render locked worktree pill with path tooltip + copy action.
	if isLocked && hasBound && strings.TrimSpace(boundSess.WorktreePath) != "" {
		wtBranch := strings.TrimSpace(boundSess.Branch)
		if wtBranch == "" {
			wtBranch = currentBranch
		}
		if wtBranch == "" {
			wtBranch = filepath.Base(boundSess.WorktreePath)
		}
		pillLabel := tx.WtModeExistingFmt(wtBranch)
		lockedBtn := ui.ButtonBase(c.Key("composer-wt-locked-"+blk.ID)).
			Height(metaCtrlH).Padding(0, 6).Radius(6).Gap(4).AlignItems(ui.Center).MinWidth(0).Shrink(1).
			Label(pillLabel).Tooltip(tx.WtModeLockedTooltipFmt(boundSess.WorktreePath))
		if lockedBtn.Pressed() {
			lockedBtn.Background(p.Pressed)
		} else if lockedBtn.Hovered() {
			lockedBtn.Background(p.Hover)
		}
		lockedBtn.Children(func() {
			agentBranchIcon.standardView(c, p.Accent).Shrink(0)
			if !iconOnlyBranch {
				ui.Text(c, pillLabel).FontSize(12).TextColor(p.Text).SingleLine().Ellipsis("…").MaxWidth(170).MinWidth(0)
			}
		})
		lockedBtn.OnClick(func() {
			c.Services().WriteClipboard(boundSess.WorktreePath)
			a.queueToast("info", tx.WtCopyPath(), "")
		})
		return
	}

	// Already-started local session: keep classic branch chip (upgraded in M3 Smart Branch Picker).
	if isLocked {
		branchMaxW := float32(150)
		branchPadX := float32(4)
		branchGap := float32(3)
		if compactDocked || sideChatRow {
			branchMaxW = 62
			branchPadX = 3
			branchGap = 2
		}
		btn := ui.ButtonBase(c.Key("composer-branch-" + blk.ID)).Height(metaCtrlH).AlignItems(ui.Center).MinWidth(0).
			Label(currentBranch).Tooltip(tx.AgentGitBranchTooltip(currentBranch))
		if btn.Pressed() {
			btn.Background(p.Pressed)
		} else if btn.Hovered() {
			btn.Background(p.Hover)
		}
		btn.OnClick(func() {
			a.touchHapticSelection(c)
			a.openAgentWorkspacePopover(c, blk.ID, "branches")
		})
		if compactDocked || sideChatRow {
			btn.Shrink(0)
		} else {
			btn.Shrink(1)
		}
		btn.Padding(0, branchPadX).Radius(6).Gap(branchGap).Children(func() {
			agentBranchIcon.standardView(c, tones.Secondary).Shrink(0)
			if !iconOnlyBranch {
				ui.Text(c, currentBranch).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…").MaxWidth(branchMaxW).MinWidth(0)
			}
		})
		return
	}

	// Narrow-width hysteresis collapse (< 600 collapse, > 660 expand) for New worktree + Base branch pair.
	if availableWidth > 0 {
		if availableWidth < 600 {
			pv.wtPicker.wtCompactNarrow = true
		} else if availableWidth > 660 {
			pv.wtPicker.wtCompactNarrow = false
		}
	}

	resolved := a.resolvedWorktreeSettingsForProject(proj.ID)
	strat := pv.effectiveWorktreeStrategy(resolved)
	baseBranch := strat.BaseRef
	if baseBranch == "" {
		baseBranch = strings.TrimSpace(currentBranch)
	}
	if baseBranch == "" {
		baseBranch = "main"
	}

	modeLabel := tx.WtModeLocal()
	modeAccent := false
	switch strat.Type {
	case agentsvc.WorkspaceStrategyWorktree:
		modeAccent = true
		if pv.wtPicker.wtCompactNarrow || compactDocked {
			modeLabel = tx.WtNewWorktreeSummaryFmt(baseBranch)
		} else {
			modeLabel = tx.WtModeNew()
		}
	case agentsvc.WorkspaceStrategyExistingWorktree:
		modeAccent = true
		br := strat.Branch
		if br == "" {
			br = filepath.Base(strat.WorktreePath)
		}
		modeLabel = tx.WtModeExistingFmt(br)
	}

	var modeBtn, baseBtn ui.Element
	hasBaseBtn := false
	ui.Row(c.Key("composer-wt-strip-" + blk.ID)).Gap(4).AlignItems(ui.Center).MinWidth(0).Shrink(1).Children(func() {
		// Workspace mode button
		modeBtn = ui.ButtonBase(c.Key("composer-wt-mode-"+blk.ID)).
			Height(metaCtrlH).Padding(0, 6).Radius(6).Gap(4).AlignItems(ui.Center).MinWidth(0).Shrink(1).
			Label(modeLabel).AccessSelected(pv.wtPicker.wtModeMenuOpen || modeAccent)
		if modeBtn.Pressed() {
			modeBtn.Background(p.Pressed)
		} else if pv.wtPicker.wtModeMenuOpen {
			modeBtn.Background(surf.RowSelected)
		} else if modeBtn.Hovered() {
			modeBtn.Background(surf.RowHover)
		} else if modeAccent {
			modeBtn.Background(p.Accent.Alpha(0.10))
		}
		iconColor := tones.Secondary
		textColor := tones.Secondary
		if modeAccent {
			iconColor = p.Accent
			textColor = p.Text
		}
		modeBtn.Children(func() {
			agentBranchIcon.standardView(c, iconColor).Shrink(0)
			if !iconOnlyBranch {
				ui.Text(c, modeLabel).FontSize(12).TextColor(textColor).SingleLine().Ellipsis("…").MaxWidth(180).MinWidth(0)
				chevronUpDown.standardView(c, tones.Tertiary).Shrink(0)
			}
		})
		modeBtn.OnClick(func() {
			pv.wtPicker.wtModeMenuOpen = !pv.wtPicker.wtModeMenuOpen
			if pv.wtPicker.wtModeMenuOpen {
				pv.wtPicker.wtBaseMenuOpen = false
				pv.wtPicker.wtReposMenuOpen = false
			}
		})

		// Base branch chip (shown beside mode button when in New worktree mode and not collapsed narrow)
		if strat.Type == agentsvc.WorkspaceStrategyWorktree && !pv.wtPicker.wtCompactNarrow && !compactDocked {
			baseLabel := tx.WtBaseFromFmt(baseBranch)
			if strat.StartFromOrigin {
				baseLabel = tx.WtBaseFromRemoteFmt(baseBranch)
			}
			baseBtn = ui.ButtonBase(c.Key("composer-wt-base-"+blk.ID)).
				Height(metaCtrlH).Padding(0, 6).Radius(6).Gap(4).AlignItems(ui.Center).MinWidth(0).Shrink(1).
				Label(baseLabel).AccessSelected(pv.wtPicker.wtBaseMenuOpen)
			hasBaseBtn = true
			if baseBtn.Pressed() {
				baseBtn.Background(p.Pressed)
			} else if pv.wtPicker.wtBaseMenuOpen {
				baseBtn.Background(surf.RowSelected)
			} else if baseBtn.Hovered() {
				baseBtn.Background(surf.RowHover)
			}
			baseBtn.Children(func() {
				ui.Text(c, baseLabel).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…").MaxWidth(160).MinWidth(0)
				chevronUpDown.standardView(c, tones.Tertiary).Shrink(0)
			})
			baseBtn.OnClick(func() {
				pv.wtPicker.wtBaseMenuOpen = !pv.wtPicker.wtBaseMenuOpen
				if pv.wtPicker.wtBaseMenuOpen {
					pv.wtPicker.wtModeMenuOpen = false
					pv.wtPicker.wtReposMenuOpen = false
					if len(pv.wsGitA.wsBranches) == 0 && proj.RootPath != "" {
						a.loadWorkspacePopoverBranches(blk.ID, pv, a.blockWorkspaceServerID(blk), proj.RootPath)
					}
				}
			})
		}
		if strat.Type == agentsvc.WorkspaceStrategyWorktree && len(proj.TrackedRepos) >= 2 {
			a.renderComposerWorktreeReposControl(c, worktreePopoverCtrlArgs{
				p: p, tones: tones, surf: surf, tx: tx, blk: blk, pv: pv,
				proj: proj, isGitContainer: strings.TrimSpace(currentBranch) != "", metaCtrlH: metaCtrlH,
			})
		}
	})

	// Floating anchored workspace mode popover
	if pv.wtPicker.wtModeMenuOpen {
		prevWT, hasPrev := a.lastWorktreeForProject(proj.ID)
		renderTDAnchoredPopover(c, "composer-wt-mode-menu-"+blk.ID, modeBtn, &pv.wtPicker.wtModeMenuOpen, 260, surf, func() {
			ui.Text(c, tx.WtModeMenuTitle()).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).Padding(2, 8, 4, 8)
			renderOpt := func(key, label string, selected bool, onPick func()) {
				row := ui.ButtonBase(c.Key(key)).FillWidth().Padding(6, 8).Radius(7).Gap(6).
					AlignItems(ui.Center).Label(label).AccessSelected(selected)
				if row.Pressed() {
					row.Background(p.Pressed)
				} else if selected {
					row.Background(surf.RowSelected)
				} else if row.Hovered() {
					row.Background(surf.RowHover)
				}
				row.Children(func() {
					ui.Text(c, label).FontSize(12.5).TextColor(p.Text).Grow(1).SingleLine().Ellipsis("…")
					if selected {
						checkIcon.standardView(c, p.Accent).Shrink(0)
					}
				})
				row.OnClick(onPick)
			}
			renderOpt("wt-opt-local-"+blk.ID, tx.WtModeLocal(), strat.Type == agentsvc.WorkspaceStrategyLocal, func() {
				pv.wtPicker.wtMode = agentsvc.WorkspaceStrategyLocal
				pv.wtPicker.wtModeMenuOpen = false
			})
			renderOpt("wt-opt-new-"+blk.ID, tx.WtModeNew(), strat.Type == agentsvc.WorkspaceStrategyWorktree, func() {
				pv.wtPicker.wtMode = agentsvc.WorkspaceStrategyWorktree
				if pv.wtPicker.wtBaseBranch == "" && currentBranch != "" {
					pv.wtPicker.wtBaseBranch = currentBranch
				}
				pv.wtPicker.wtModeMenuOpen = false
			})
			if hasPrev {
				br := prevWT.Branch
				if br == "" {
					br = filepath.Base(prevWT.Path)
				}
				renderOpt("wt-opt-prev-"+blk.ID, tx.WtModePreviousFmt(br), strat.Type == agentsvc.WorkspaceStrategyExistingWorktree && strat.WorktreePath == prevWT.Path, func() {
					pv.wtPicker.wtMode = agentsvc.WorkspaceStrategyExistingWorktree
					pv.wtPicker.wtExistingPath = prevWT.Path
					pv.wtPicker.wtExistingBranch = prevWT.Branch
					pv.wtPicker.wtModeMenuOpen = false
				})
			}
		})
	}

	// Floating anchored base branch + Start from remote popover
	if pv.wtPicker.wtBaseMenuOpen && hasBaseBtn {
		renderTDAnchoredPopover(c, "composer-wt-base-menu-"+blk.ID, baseBtn, &pv.wtPicker.wtBaseMenuOpen, 270, surf, func() {
			// Inline Start from remote toggle
			remoteRow := ui.ButtonBase(c.Key("wt-base-remote-toggle-"+blk.ID)).
				FillWidth().Padding(6, 8).Radius(7).Gap(8).AlignItems(ui.Center).
				Label(tx.WtStartFromRemote()).AccessSelected(strat.StartFromOrigin)
			if remoteRow.Hovered() {
				remoteRow.Background(surf.RowHover)
			}
			remoteRow.Children(func() {
				ui.Column(c).Grow(1).Gap(1).Children(func() {
					ui.Text(c, tx.WtStartFromRemote()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
					ui.Text(c, tx.WtStartFromRemoteDesc()).FontSize(11).TextColor(tones.Tertiary).SingleLine()
				})
				toggleColor := surf.SegmentTrackBg
				if strat.StartFromOrigin {
					toggleColor = p.Accent
				}
				ui.Box(c).Size(28, 16).Radius(8).Background(toggleColor).Padding(2).AlignItems(ui.Center).Children(func() {
					knob := ui.Box(c).Size(12, 12).Radius(6).Background(ui.RGB(255, 255, 255))
					if strat.StartFromOrigin {
						knob.Margin(0, 0, 0, 12)
					}
				})
			})
			remoteRow.OnClick(func() {
				next := !strat.StartFromOrigin
				pv.wtPicker.wtStartFromRemote = &next
			})

			ui.Box(c).FillWidth().Height(1).Background(surf.PopoverBorder.Alpha(0.6))

			// Local branch candidates
			branches := make([]string, 0, len(pv.wsGitA.wsBranches)+1)
			seen := map[string]bool{}
			if currentBranch != "" {
				branches = append(branches, currentBranch)
				seen[currentBranch] = true
			}
			for _, b := range pv.wsGitA.wsBranches {
				if b.Remote || strings.TrimSpace(b.Name) == "" || seen[b.Name] {
					continue
				}
				seen[b.Name] = true
				branches = append(branches, b.Name)
			}
			for _, br := range branches {
				name := br
				sel := name == baseBranch
				row := ui.ButtonBase(c.Key("wt-base-opt-"+blk.ID+"-"+name)).
					FillWidth().Padding(5, 8).Radius(6).Gap(6).AlignItems(ui.Center).
					Label(name).AccessSelected(sel)
				if sel {
					row.Background(surf.RowSelected)
				} else if row.Hovered() {
					row.Background(surf.RowHover)
				}
				row.Children(func() {
					agentBranchIcon.standardView(c, tones.Secondary).Shrink(0)
					ui.Text(c, name).FontSize(12.5).TextColor(p.Text).Grow(1).SingleLine().Ellipsis("…")
					if sel {
						checkIcon.standardView(c, p.Accent).Shrink(0)
					}
				})
				row.OnClick(func() {
					pv.wtPicker.wtBaseBranch = name
					pv.wtPicker.wtBaseMenuOpen = false
				})
			}
		})
	}
}
