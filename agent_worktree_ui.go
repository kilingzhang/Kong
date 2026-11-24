package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/locales"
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
	a.agent.orphanWTConfirm = agentOrphanWorktreeConfirm{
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
		if a.agent.worktreeActionHooks != nil && a.agent.worktreeActionHooks.onDeleteSession != nil {
			a.agent.worktreeActionHooks.onDeleteSession(sid)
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
	a.agent.orphanWTConfirm = agentOrphanWorktreeConfirm{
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

func renderWorktreeActionButton(
	c *ui.Context, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	key, label string, primary, danger, disabled, disableMotion bool,
	onClick func(),
) ui.Element {
	btn := agentReqActionButton(c, p, tones, surf, key, label, primary, danger, disabled, disableMotion, onClick)
	fg := p.Text
	if primary {
		fg = p.AccentOnSolid
	} else if danger {
		fg = p.Danger
	}
	if disabled {
		fg = tones.Tertiary
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
	})
	return btn
}

func (a *app) renderOrphanWorktreeDeleteModal(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec, tx locales.Messages,
) {
	st := &a.agent.orphanWTConfirm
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
				renderWorktreeActionButton(c, p, tones, surf, "orphan-wt-cancel", tx.AgentReqCancel(), false, false, st.busy, disableMotion, func() {
					st.open = false
				})
				runSessionAction := func(targetSID, act string) {
					if act == "archive" {
						a.agentArchiveSession(targetSID)
						return
					}
					if a.agent.worktreeActionHooks != nil && a.agent.worktreeActionHooks.onDeleteSession != nil {
						a.agent.worktreeActionHooks.onDeleteSession(targetSID)
					} else {
						a.agentDeleteSessionWithResult(targetSID, nil)
					}
				}
				renderWorktreeActionButton(c, p, tones, surf, "orphan-wt-keep", tx.WtOrphanDeleteKeep(), false, false, st.busy, disableMotion, func() {
					targetSID := st.sessionID
					act := st.action
					st.open = false
					runSessionAction(targetSID, act)
				})
				renderWorktreeActionButton(c, p, tones, surf, "orphan-wt-delete", tx.WtOrphanDeleteConfirm(), false, true, st.busy, disableMotion, func() {
					targetSID := st.sessionID
					targetWT := st.worktreePath
					targetRoot := st.projectRoot
					act := st.action
					st.open = false
					runSessionAction(targetSID, act)
					a.agentRemoveWorktree(targetWT, targetRoot, true)
				})
			})
		})
	})
}

func (a *app) agentRemoveWorktree(wtPath, projectRoot string, force bool) {
	if a.agent.worktreeActionHooks != nil && a.agent.worktreeActionHooks.onRemoveWorktree != nil {
		a.agent.worktreeActionHooks.onRemoveWorktree(wtPath, force)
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
	if a.agent.worktreeActionHooks != nil && a.agent.worktreeActionHooks.onCheckoutPR != nil {
		a.agent.worktreeActionHooks.onCheckoutPR(prRef)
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
				cur.wsCheckoutBusy = false
				if err != nil {
					cur.wsBranchesErr = err.Error()
				} else {
					cur.wsBranchesErr = ""
					cur.wsBranchQuery = ""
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
	if a.agent.worktreeActionHooks != nil && a.agent.worktreeActionHooks.onReuseWorktree != nil {
		a.agent.worktreeActionHooks.onReuseWorktree(wtPath, branch)
		return
	}
	if pv := a.agent.panes[blockID]; pv != nil {
		pv.wtMode = agentsvc.WorkspaceStrategyExistingWorktree
		pv.wtExistingPath = wtPath
		pv.wtExistingBranch = branch
		pv.wsBranchHold = branch
		pv.wsBranchHoldUntil = time.Now().Add(4 * time.Second)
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
	if a.agent.lastWorktreeByProject == nil {
		a.agent.lastWorktreeByProject = make(map[string]lastWorktreeChoice)
	}
	a.agent.lastWorktreeByProject[pid] = lastWorktreeChoice{
		Path:   p,
		Branch: strings.TrimSpace(branch),
	}
}

func (a *app) lastWorktreeForProject(projectID string) (lastWorktreeChoice, bool) {
	if a == nil || a.agent.lastWorktreeByProject == nil {
		return lastWorktreeChoice{}, false
	}
	ch, ok := a.agent.lastWorktreeByProject[strings.TrimSpace(projectID)]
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
	if a.agent.worktreeSetupBySession == nil {
		a.agent.worktreeSetupBySession = make(map[string]*agentsvc.WorktreeSetupSnapshot)
	}
	if snap == nil {
		delete(a.agent.worktreeSetupBySession, sid)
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
	a.agent.worktreeSetupBySession[sid] = &cp
	if cp.WorktreePath != "" {
		if sess, ok := a.agentFindSession(sid); ok {
			a.recordLastWorktreeForProject(sess.ProjectID, cp.WorktreePath, cp.Branch)
		}
	}
}

func (a *app) agentWorktreeSetupSnapshot(sessionID string) *agentsvc.WorktreeSetupSnapshot {
	if a == nil || a.agent.worktreeSetupBySession == nil {
		return nil
	}
	return a.agent.worktreeSetupBySession[strings.TrimSpace(sessionID)]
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
	mode := strings.TrimSpace(pv.wtMode)
	if mode == "" {
		mode = agentsvc.WorkspaceStrategyLocal
	}
	switch mode {
	case agentsvc.WorkspaceStrategyWorktree:
		startRemote := resolved.NewWorktreesStartFromOrigin
		if pv.wtStartFromRemote != nil {
			startRemote = *pv.wtStartFromRemote
		}
		return agentsvc.WorkspaceStrategy{
			Type:            agentsvc.WorkspaceStrategyWorktree,
			BaseRef:         strings.TrimSpace(pv.wtBaseBranch),
			StartFromOrigin: startRemote,
			Repositories:    append([]string(nil), pv.wtSelectedRepos...),
		}
	case agentsvc.WorkspaceStrategyExistingWorktree:
		return agentsvc.WorkspaceStrategy{
			Type:         agentsvc.WorkspaceStrategyExistingWorktree,
			WorktreePath: strings.TrimSpace(pv.wtExistingPath),
			Branch:       strings.TrimSpace(pv.wtExistingBranch),
		}
	default:
		return agentsvc.WorkspaceStrategy{Type: agentsvc.WorkspaceStrategyLocal}
	}
}

func (a *app) renderComposerWorktreeControls(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, proj agentsvc.Project, currentBranch string,
	metaCtrlH float32, compactDocked, sideChatRow, iconOnlyBranch bool, availableWidth float32,
) {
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
			pv.wtCompactNarrow = true
		} else if availableWidth > 660 {
			pv.wtCompactNarrow = false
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
		if pv.wtCompactNarrow || compactDocked {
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
	ui.Row(c.Key("composer-wt-strip-"+blk.ID)).Gap(4).AlignItems(ui.Center).MinWidth(0).Shrink(1).Children(func() {
		// Workspace mode button
		modeBtn = ui.ButtonBase(c.Key("composer-wt-mode-"+blk.ID)).
			Height(metaCtrlH).Padding(0, 6).Radius(6).Gap(4).AlignItems(ui.Center).MinWidth(0).Shrink(1).
			Label(modeLabel).AccessSelected(pv.wtModeMenuOpen || modeAccent)
		if modeBtn.Pressed() {
			modeBtn.Background(p.Pressed)
		} else if pv.wtModeMenuOpen {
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
			pv.wtModeMenuOpen = !pv.wtModeMenuOpen
			if pv.wtModeMenuOpen {
				pv.wtBaseMenuOpen = false
				pv.wtReposMenuOpen = false
			}
		})

		// Base branch chip (shown beside mode button when in New worktree mode and not collapsed narrow)
		if strat.Type == agentsvc.WorkspaceStrategyWorktree && !pv.wtCompactNarrow && !compactDocked {
			baseLabel := tx.WtBaseFromFmt(baseBranch)
			if strat.StartFromOrigin {
				baseLabel = tx.WtBaseFromRemoteFmt(baseBranch)
			}
			baseBtn = ui.ButtonBase(c.Key("composer-wt-base-"+blk.ID)).
				Height(metaCtrlH).Padding(0, 6).Radius(6).Gap(4).AlignItems(ui.Center).MinWidth(0).Shrink(1).
				Label(baseLabel).AccessSelected(pv.wtBaseMenuOpen)
			hasBaseBtn = true
			if baseBtn.Pressed() {
				baseBtn.Background(p.Pressed)
			} else if pv.wtBaseMenuOpen {
				baseBtn.Background(surf.RowSelected)
			} else if baseBtn.Hovered() {
				baseBtn.Background(surf.RowHover)
			}
			baseBtn.Children(func() {
				ui.Text(c, baseLabel).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…").MaxWidth(160).MinWidth(0)
				chevronUpDown.standardView(c, tones.Tertiary).Shrink(0)
			})
			baseBtn.OnClick(func() {
				pv.wtBaseMenuOpen = !pv.wtBaseMenuOpen
				if pv.wtBaseMenuOpen {
					pv.wtModeMenuOpen = false
					pv.wtReposMenuOpen = false
					if len(pv.wsBranches) == 0 && proj.RootPath != "" {
						a.loadWorkspacePopoverBranches(blk.ID, pv, a.blockWorkspaceServerID(blk), proj.RootPath)
					}
				}
			})
		}
		if strat.Type == agentsvc.WorkspaceStrategyWorktree && len(proj.TrackedRepos) >= 2 {
			isGitContainer := strings.TrimSpace(currentBranch) != ""
			a.renderComposerWorktreeReposControl(c, t, p, tones, surf, tx, blk, pv, proj, isGitContainer, metaCtrlH)
		}
	})

	// Floating anchored workspace mode popover
	if pv.wtModeMenuOpen {
		prevWT, hasPrev := a.lastWorktreeForProject(proj.ID)
		renderTDAnchoredPopover(c, "composer-wt-mode-menu-"+blk.ID, modeBtn, &pv.wtModeMenuOpen, 260, surf, func() {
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
				pv.wtMode = agentsvc.WorkspaceStrategyLocal
				pv.wtModeMenuOpen = false
			})
			renderOpt("wt-opt-new-"+blk.ID, tx.WtModeNew(), strat.Type == agentsvc.WorkspaceStrategyWorktree, func() {
				pv.wtMode = agentsvc.WorkspaceStrategyWorktree
				if pv.wtBaseBranch == "" && currentBranch != "" {
					pv.wtBaseBranch = currentBranch
				}
				pv.wtModeMenuOpen = false
			})
			if hasPrev {
				br := prevWT.Branch
				if br == "" {
					br = filepath.Base(prevWT.Path)
				}
				renderOpt("wt-opt-prev-"+blk.ID, tx.WtModePreviousFmt(br), strat.Type == agentsvc.WorkspaceStrategyExistingWorktree && strat.WorktreePath == prevWT.Path, func() {
					pv.wtMode = agentsvc.WorkspaceStrategyExistingWorktree
					pv.wtExistingPath = prevWT.Path
					pv.wtExistingBranch = prevWT.Branch
					pv.wtModeMenuOpen = false
				})
			}
		})
	}

	// Floating anchored base branch + Start from remote popover
	if pv.wtBaseMenuOpen && hasBaseBtn {
		renderTDAnchoredPopover(c, "composer-wt-base-menu-"+blk.ID, baseBtn, &pv.wtBaseMenuOpen, 270, surf, func() {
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
				pv.wtStartFromRemote = &next
			})

			ui.Box(c).FillWidth().Height(1).Background(surf.PopoverBorder.Alpha(0.6))

			// Local branch candidates
			branches := make([]string, 0, len(pv.wsBranches)+1)
			seen := map[string]bool{}
			if currentBranch != "" {
				branches = append(branches, currentBranch)
				seen[currentBranch] = true
			}
			for _, b := range pv.wsBranches {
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
					pv.wtBaseBranch = name
					pv.wtBaseMenuOpen = false
				})
			}
		})
	}
}

func (a *app) renderComposerWorktreeReposControl(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, proj agentsvc.Project, isGitContainer bool, metaCtrlH float32,
) {
	if pv == nil || blk == nil || len(proj.TrackedRepos) < 2 {
		return
	}
	if pv.wtMode != agentsvc.WorkspaceStrategyWorktree {
		return
	}

	// Initialize selection from remembered per-project choice, defaulting to all tracked repos.
	if len(pv.wtSelectedRepos) == 0 {
		if a.agent.selectedReposByProject != nil && len(a.agent.selectedReposByProject[proj.ID]) > 0 {
			pv.wtSelectedRepos = append([]string(nil), a.agent.selectedReposByProject[proj.ID]...)
		} else {
			pv.wtSelectedRepos = append([]string(nil), proj.TrackedRepos...)
		}
	}

	selSet := make(map[string]bool, len(pv.wtSelectedRepos))
	for _, r := range pv.wtSelectedRepos {
		selSet[r] = true
	}

	chipLabel := tx.WtReposAllSelected()
	if len(pv.wtSelectedRepos) < len(proj.TrackedRepos) {
		chipLabel = tx.WtReposLabelFmt(strconv.Itoa(len(pv.wtSelectedRepos)))
	}

	var reposBtn ui.Element
	ui.Row(c.Key("composer-wt-repos-wrap-"+blk.ID)).Gap(6).AlignItems(ui.Center).Children(func() {
		reposBtn = ui.ButtonBase(c.Key("composer-wt-repos-btn-"+blk.ID)).
			Height(metaCtrlH).Padding(0, 8).Radius(6).Gap(4).AlignItems(ui.Center).
			Label(chipLabel).AccessSelected(pv.wtReposMenuOpen)
		if pv.wtReposMenuOpen {
			reposBtn.Background(surf.RowSelected)
		} else if reposBtn.Hovered() {
			reposBtn.Background(surf.RowHover)
		} else {
			reposBtn.Background(surf.SegmentTrackBg)
		}
		reposBtn.Children(func() {
			ui.Text(c, chipLabel).FontSize(12).TextColor(p.Text).SingleLine()
			chevronUpDown.standardView(c, tones.Tertiary).Shrink(0)
		})
		reposBtn.OnClick(func() {
			pv.wtReposMenuOpen = !pv.wtReposMenuOpen
			if pv.wtReposMenuOpen {
				pv.wtModeMenuOpen = false
				pv.wtBaseMenuOpen = false
			}
		})

		// Plain container project (not itself a Git repo) gets a freeform base branch input.
		if !isGitContainer {
			baseBox := ui.Row(c.Key("composer-wt-container-base-"+blk.ID)).
				Height(metaCtrlH).Width(150).Padding(0, 8).Radius(6).AlignItems(ui.Center).
				Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder)
			baseBox.Children(func() {
				ui.TextInputBase(c.Key("composer-wt-container-base-in-"+blk.ID), &pv.wtBaseBranch).
					FillWidth().FontSize(12).TextColor(p.Text).
					Placeholder(tx.WtReposBaseInputPlaceholder()).PlaceholderColor(tones.Tertiary).
					Label(tx.WtReposBaseInputPlaceholder())
			})
		}
	})

	if pv.wtReposMenuOpen {
		renderTDAnchoredPopover(c, "composer-wt-repos-menu-"+blk.ID, reposBtn, &pv.wtReposMenuOpen, 280, surf, func() {
			ui.Text(c, tx.WtReposMenuTitle()).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).Padding(2, 6)
			if len(proj.TrackedRepos) > 8 {
				sBox := ui.Row(c).FillWidth().Padding(4, 8).Radius(7).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder)
				sBox.Children(func() {
					ui.TextInputBase(c.Key("wt-repos-search-"+blk.ID), &pv.wtReposQuery).
						FillWidth().FontSize(12).TextColor(p.Text).
						Placeholder(tx.WtReposSearchPlaceholder()).PlaceholderColor(tones.Tertiary).
						Label(tx.WtReposSearchPlaceholder())
				})
			}
			ql := strings.ToLower(strings.TrimSpace(pv.wtReposQuery))
			for _, repoPath := range proj.TrackedRepos {
				rp := repoPath
				name := filepath.Base(rp)
				if ql != "" && !strings.Contains(strings.ToLower(name), ql) && !strings.Contains(strings.ToLower(rp), ql) {
					continue
				}
				checked := selSet[rp]
				row := ui.ButtonBase(c.Key("wt-repo-opt-"+blk.ID+"-"+name)).
					FillWidth().Padding(5, 8).Radius(6).Gap(8).AlignItems(ui.Center).
					Label(name).AccessSelected(checked)
				if row.Hovered() {
					row.Background(surf.RowHover)
				}
				row.Children(func() {
					chk := ui.Box(c).Size(14, 14).Radius(4).Center().Shrink(0)
					if checked {
						chk.Background(p.Accent).Children(func() { checkIcon.standardView(c, p.AccentOnSolid) })
					} else {
						chk.Border(1, surf.PopoverBorder)
					}
					ui.Text(c, name).FontSize(12.5).TextColor(p.Text).Grow(1).SingleLine().Ellipsis("…")
				})
				row.OnClick(func() {
					next := make([]string, 0, len(proj.TrackedRepos))
					for _, cand := range proj.TrackedRepos {
						if cand == rp {
							if !checked {
								next = append(next, cand)
							}
						} else if selSet[cand] {
							next = append(next, cand)
						}
					}
					if len(next) == 0 {
						return // keep at least 1 repository selected
					}
					pv.wtSelectedRepos = next
					if a.agent.selectedReposByProject == nil {
						a.agent.selectedReposByProject = make(map[string][]string)
					}
					a.agent.selectedReposByProject[proj.ID] = append([]string(nil), next...)
				})
			}
		})
	}
}

func (a *app) renderWorktreeRepoSwitcher(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, repoPaths []string,
) {
	if pv == nil || blk == nil || len(repoPaths) < 2 {
		return
	}
	if pv.wtActiveRepoPath == "" {
		pv.wtActiveRepoPath = repoPaths[0]
	}
	ui.Row(c.Key("wt-repo-switcher-"+blk.ID)).Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
		ui.Text(c, tx.WtRepoSwitcherLabel()).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).Padding(0, 4, 0, 0)
		for _, rp := range repoPaths {
			target := rp
			name := filepath.Base(target)
			sel := pv.wtActiveRepoPath == target
			btn := ui.ButtonBase(c.Key("wt-repo-sw-"+blk.ID+"-"+name)).
				Height(24).Padding(0, 8).Radius(6).AlignItems(ui.Center).
				Label(name).AccessSelected(sel)
			if sel {
				btn.Background(p.AccentContainer).Border(1, p.Accent)
			} else if btn.Hovered() {
				btn.Background(surf.RowHover)
			} else {
				btn.Background(surf.SegmentTrackBg)
			}
			fg := tones.Secondary
			if sel {
				fg = p.Accent
			}
			btn.Children(func() {
				ui.Text(c, name).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine()
			})
			btn.OnClick(func() {
				pv.wtActiveRepoPath = target
			})
		}
	})
}

func formatWorktreeElapsed(startedAtMs, finishedAtMs int64, now time.Time) string {
	if startedAtMs <= 0 {
		return "0s"
	}
	endMs := finishedAtMs
	if endMs <= 0 {
		endMs = now.UnixMilli()
	}
	d := time.Duration(max(int64(0), endMs-startedAtMs)) * time.Millisecond
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	mins := int(d / time.Minute)
	secs := int((d % time.Minute) / time.Second)
	return fmt.Sprintf("%dm%ds", mins, secs)
}

func worktreeSetupStageLabel(tx locales.Messages, stageID string) string {
	switch stageID {
	case agentsvc.WorktreeSetupStageFetch:
		return tx.WtSetupStageFetch()
	case agentsvc.WorktreeSetupStageCheckout:
		return tx.WtSetupStageCheckout()
	case agentsvc.WorktreeSetupStageSubmodules:
		return tx.WtSetupStageSubmodules()
	case agentsvc.WorktreeSetupStageSetupScript:
		return tx.WtSetupStageScript()
	case agentsvc.WorktreeSetupStageAgent:
		return tx.WtSetupStageAgent()
	default:
		return stageID
	}
}

func (a *app) renderWorktreeSetupCard(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, sess agentsvc.Session, snap *agentsvc.WorktreeSetupSnapshot,
) {
	if snap == nil {
		return
	}
	elapsed := formatWorktreeElapsed(snap.StartedAtMs, snap.EndedAtMs, c.Now())
	setupTermID := ""
	scriptName := ""
	if snap.SetupScript != nil {
		setupTermID = strings.TrimSpace(snap.SetupScript.TerminalID)
		scriptName = strings.TrimSpace(snap.SetupScript.Name)
	}
	running := snap.Phase == agentsvc.WorktreeSetupPhaseRunning
	failed := snap.Phase == agentsvc.WorktreeSetupPhaseFailed
	done := snap.Phase == agentsvc.WorktreeSetupPhaseDone
	detailsOpen := pv != nil && pv.wtSetupDetailsOpen

	renderGhostLink := func(key, label string, danger bool, onClick func()) {
		btn := ui.ButtonBase(c.Key(key)).Padding(3, 7).Radius(6).Gap(4).AlignItems(ui.Center).Label(label)
		if btn.Pressed() {
			btn.Background(p.Pressed)
		} else if btn.Hovered() {
			btn.Background(surf.RowHover)
		}
		fg := tones.Tertiary
		if danger {
			fg = p.Danger.Alpha(0.85)
		} else if btn.Hovered() {
			fg = p.Text
		}
		btn.Children(func() {
			ui.Text(c, label).FontSize(12).TextColor(fg).SingleLine()
		})
		btn.OnClick(onClick)
	}

	renderDetailsDL := func() {
		if !detailsOpen {
			return
		}
		br := strings.TrimSpace(snap.Branch)
		if br == "" {
			br = strings.TrimSpace(sess.Branch)
		}
		wtPath := strings.TrimSpace(snap.WorktreePath)
		if wtPath == "" {
			wtPath = strings.TrimSpace(sess.WorktreePath)
		}
		ui.Column(c.Key("wt-setup-details-dl-"+sess.ID)).FillWidth().Padding(4, 0, 2, 22).Gap(3).Children(func() {
			addKV := func(k, v string) {
				if strings.TrimSpace(v) == "" {
					return
				}
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Text(c, k).FontSize(11.5).TextColor(tones.Secondary).Width(48).SingleLine()
					ui.Text(c, v).Font(a.monoFontFamily()).FontSize(11.5).TextColor(tones.Tertiary).Grow(1).SingleLine().Ellipsis("…")
				})
			}
			addKV(tx.WtSetupDetailBranch(), br)
			addKV(tx.WtSetupDetailBase(), snap.BaseRef)
			addKV(tx.WtSetupDetailPath(), displayHomeText(wtPath))
			if snap.SetupScript != nil {
				addKV(tx.WtSetupDetailScript(), snap.SetupScript.Command)
			}
		})
	}

	// T3 Code WorkLog-style borderless timeline block (quiet, calm, no heavy outer box).
	ui.Column(c.Key("wt-setup-card-"+sess.ID)).FillWidth().Padding(4, 2).Gap(5).Children(func() {
		if done {
			// Auto-collapsed single quiet WorkLog summary row (exact T3 Code CollapsedSummaryRow pattern).
			br := strings.TrimSpace(snap.Branch)
			if br == "" {
				br = strings.TrimSpace(sess.Branch)
			}
			summary := tx.WtSetupDoneSummaryFmt(br, elapsed)
			ui.Row(c.Key("wt-setup-done-bar-"+sess.ID)).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				checkIcon.standardView(c, tones.Tertiary).Shrink(0)
				ui.Text(c, summary).FontSize(13).TextColor(tones.Secondary).Grow(1).SingleLine().Ellipsis("…")
			})
		} else {
			// Quiet status header when failed/cancelled, or subtle preparing status while running.
			headerTitle := tx.WtSetupTitlePreparing()
			headerColor := tones.Secondary
			if failed {
				headerTitle = tx.WtSetupTitleFailed()
				headerColor = p.Danger
			} else if snap.Phase == agentsvc.WorktreeSetupPhaseCancelled {
				headerTitle = tx.WtSetupTitleCancelled()
				headerColor = tones.Tertiary
			}
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, headerTitle).FontSize(13).FontWeight(500).TextColor(headerColor).Grow(1).SingleLine()
				ui.Text(c, elapsed).Font(a.monoFontFamily()).FontSize(11.5).TextColor(tones.Tertiary).SingleLine()
			})

			// 5-stage quiet WorkLog rows
			ui.Column(c).FillWidth().Gap(3).Children(func() {
				for _, st := range snap.Stages {
					stage := st
					isPending := stage.Status == agentsvc.WorktreeSetupStatusPending
					isSkipped := stage.Status == agentsvc.WorktreeSetupStatusSkipped
					stageLabel := worktreeSetupStageLabel(tx, stage.ID)
					if stage.ID == agentsvc.WorktreeSetupStageSetupScript && scriptName != "" {
						stageLabel = scriptName
					}
					labelCol := tones.Secondary
					if stage.Status == agentsvc.WorktreeSetupStatusFailed {
						labelCol = p.Danger
					} else if isPending {
						labelCol = tones.Tertiary.Alpha(0.45)
					} else if stage.Status == agentsvc.WorktreeSetupStatusRunning {
						labelCol = p.Text
					}

					ui.Row(c.Key("wt-stage-"+sess.ID+"-"+stage.ID)).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Size(14, 14).Center().Shrink(0).Children(func() {
							switch stage.Status {
							case agentsvc.WorktreeSetupStatusDone:
								checkIcon.standardView(c, tones.Tertiary)
							case agentsvc.WorktreeSetupStatusFailed:
								statusErrorIcon.standardView(c, p.Danger)
							case agentsvc.WorktreeSetupStatusRunning:
								ui.Box(c).Size(6, 6).Radius(3).Background(p.Accent)
							case agentsvc.WorktreeSetupStatusSkipped:
								ui.Box(c).Size(6, 1.5).Radius(1).Background(tones.Tertiary.Alpha(0.5))
							default:
								ui.Box(c).Size(5, 5).Radius(3).Border(1, tones.Tertiary.Alpha(0.35))
							}
						})
						ui.Text(c, stageLabel).FontSize(12.5).TextColor(labelCol).Grow(1).SingleLine().Ellipsis("…")
						if stage.ID == agentsvc.WorktreeSetupStageCheckout && stage.Status == agentsvc.WorktreeSetupStatusRunning && stage.Percent != nil && *stage.Percent > 0 {
							ui.Text(c, tx.WtSetupPercentFmt(strconv.Itoa(*stage.Percent))).
								Font(a.monoFontFamily()).FontSize(11.5).TextColor(tones.Tertiary).SingleLine()
						} else if stage.Detail != "" {
							ui.Text(c, stage.Detail).FontSize(11.5).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
						}
						if !isPending && !isSkipped && stage.StartedAtMs > 0 {
							endMs := stage.EndedAtMs
							if endMs <= 0 && !running {
								endMs = snap.EndedAtMs
							}
							ui.Text(c, formatWorktreeElapsed(stage.StartedAtMs, endMs, c.Now())).
								Font(a.monoFontFamily()).FontSize(11.5).TextColor(tones.Tertiary).SingleLine()
						}
					})

					// Indented compact 4-line monospace tail right under setup-script row (only while running with output or failed)
					if stage.ID == agentsvc.WorktreeSetupStageSetupScript && len(stage.Tail) > 0 &&
						(stage.Status == agentsvc.WorktreeSetupStatusFailed || stage.Status == agentsvc.WorktreeSetupStatusRunning) {
						tailBorder := tones.CardBorder
						tailText := tones.Secondary
						if stage.Status == agentsvc.WorktreeSetupStatusFailed {
							tailBorder = p.Danger.Alpha(0.28)
							tailText = p.Danger
						}
						ui.Column(c.Key("wt-setup-tail-"+sess.ID)).FillWidth().Margin(2, 0, 2, 22).
							Padding(6, 10).Radius(7).Gap(2).Background(p.SurfaceSubtle).Border(0.5, tailBorder).
							Children(func() {
								for i, line := range stage.Tail {
									ui.Text(c.Key(fmt.Sprintf("wt-tail-%s-%d", sess.ID, i)), line).
										Font(a.monoFontFamily()).FontSize(11.5).TextColor(tailText).SingleLine().Ellipsis("…")
								}
							})
					}
				}
			})

			if snap.Error != "" {
				ui.Text(c, displayHomeText(snap.Error)).FontSize(12).TextColor(p.Danger).Padding(2, 0, 0, 22).Selectable()
			}
		}

		// Quiet ghost-muted inline action bar (matches T3 Code WorktreeSetupCard footer)
		ui.Row(c).FillWidth().Padding(0, 0, 0, 15).Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
			detLabel := tx.WtSetupActionDetails()
			if detailsOpen {
				detLabel = tx.WtSetupActionHideDetails()
			}
			renderGhostLink("wt-setup-done-det-"+sess.ID, detLabel, false, func() {
				if pv != nil {
					pv.wtSetupDetailsOpen = !pv.wtSetupDetailsOpen
				}
			})
			if setupTermID != "" {
				termKey := "wt-setup-term-" + sess.ID
				if done {
					termKey = "wt-setup-done-term-" + sess.ID
				}
				renderGhostLink(termKey, tx.WtSetupActionOpenTerminal(), false, func() {
					a.agentOpenSetupTerminal(setupTermID)
				})
			}
			if failed {
				renderGhostLink("wt-setup-retry-"+sess.ID, tx.WtSetupActionRetry(), false, func() {
					a.agentRetryWorktreeSetup(sess.ID)
				})
				renderGhostLink("wt-setup-continue-"+sess.ID, tx.WtSetupActionStartAnyway(), false, func() {
					a.agentContinueWorktreeSetup(sess.ID)
				})
			}
			if running || failed {
				renderGhostLink("wt-setup-local-"+sess.ID, tx.WtSetupActionWorkLocally(), false, func() {
					a.agentWorkLocallyFromSetup(sess.ID)
				})
				if snap.Cancellable || failed {
					renderGhostLink("wt-setup-cancel-"+sess.ID, tx.WtSetupActionCancel(), true, func() {
						a.agentCancelWorktreeSetup(blk.ID, sess.ID)
					})
				}
			}
		})

		renderDetailsDL()
	})
}

func (a *app) agentOpenSetupTerminal(terminalID string) {
	tid := strings.TrimSpace(terminalID)
	if tid == "" {
		return
	}
	if a.agent.worktreeActionHooks != nil && a.agent.worktreeActionHooks.onOpenTerminal != nil {
		a.agent.worktreeActionHooks.onOpenTerminal(tid)
		return
	}
	a.activateOrOpenTerminalByID(tid)
}

func (a *app) activateOrOpenTerminalByID(terminalID string) {
	wl := a.ensureLayout()
	for _, b := range wl.Blocks {
		if b != nil && b.Kind == blockKindTerminal && b.TerminalID == terminalID {
			if win := wl.windowContainingBlock(b.ID); win != nil {
				wl.ActiveWindowID = win.ID
				win.FocusedBlockID = b.ID
			}
			a.invalidateAllWindows()
			return
		}
	}
	win := wl.activeWindow()
	if win == nil {
		return
	}
	anchorID := win.FocusedBlockID
	if anchorID == "" {
		return
	}
	newID := wl.splitBlockSideWithPercent(anchorID, "down", blockKindTerminal, goldenSplitPct)
	if newID == "" {
		return
	}
	if termBlk := wl.Blocks[newID]; termBlk != nil {
		termBlk.TerminalID = terminalID
		win.FocusedBlockID = termBlk.ID
		v := a.ensureTerminalViewStruct(termBlk.ID)
		v.pendingFocus = true
		a.invalidateAllWindows()
	}
}

func (a *app) agentCancelWorktreeSetup(blockID, sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	if a.agent.worktreeActionHooks != nil && a.agent.worktreeActionHooks.onCancel != nil {
		a.agent.worktreeActionHooks.onCancel(sid)
		return
	}
	serverID, rawSID := splitServerEntityID(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var res agentsvc.CancelWorktreeSetupResult
		_, _, err := a.callAgentRPCWithGeneration(ctx, serverID, "agent.worktree.setup.cancel", map[string]any{
			"session_id": rawSID,
		}, &res)
		mygo.RunOnMain(func() {
			if err != nil {
				a.queueErrorToast(err)
				return
			}
			a.setAgentWorktreeSetupSnapshot(sid, nil)
			if pv := a.agent.panes[blockID]; pv != nil && strings.TrimSpace(res.RestoredPrompt) != "" {
				pv.draft = res.RestoredPrompt
				pv.attachments = append([]string(nil), res.RestoredAttachments...)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) agentWorkLocallyFromSetup(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	if a.agent.worktreeActionHooks != nil && a.agent.worktreeActionHooks.onWorkLocally != nil {
		a.agent.worktreeActionHooks.onWorkLocally(sid)
		return
	}
	serverID, rawSID := splitServerEntityID(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, _, err := a.callAgentRPCWithGeneration(ctx, serverID, "agent.worktree.setup.work_locally", map[string]any{
			"session_id": rawSID,
		}, nil)
		mygo.RunOnMain(func() {
			if err != nil {
				a.queueErrorToast(err)
				return
			}
			a.setAgentWorktreeSetupSnapshot(sid, nil)
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) agentRetryWorktreeSetup(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	if a.agent.worktreeActionHooks != nil && a.agent.worktreeActionHooks.onRetry != nil {
		a.agent.worktreeActionHooks.onRetry(sid)
		return
	}
	serverID, rawSID := splitServerEntityID(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, _, err := a.callAgentRPCWithGeneration(ctx, serverID, "agent.worktree.setup.retry", map[string]any{
			"session_id": rawSID,
		}, nil)
		mygo.RunOnMain(func() {
			if err != nil {
				a.queueErrorToast(err)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) agentContinueWorktreeSetup(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	if a.agent.worktreeActionHooks != nil && a.agent.worktreeActionHooks.onContinue != nil {
		a.agent.worktreeActionHooks.onContinue(sid)
		return
	}
	serverID, rawSID := splitServerEntityID(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, _, err := a.callAgentRPCWithGeneration(ctx, serverID, "agent.worktree.setup.continue", map[string]any{
			"session_id": rawSID,
		}, nil)
		mygo.RunOnMain(func() {
			if err != nil {
				a.queueErrorToast(err)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) agentFetchWorktreeSettings(onDone func(agentsvc.WorktreeSettings, error)) {
	a.agentFetchWorktreeSettingsForServer(localServerID, onDone)
}

func (a *app) agentFetchWorktreeSettingsForServer(serverID string, onDone func(agentsvc.WorktreeSettings, error)) {
	target := strings.TrimSpace(serverID)
	if target == "" {
		target = localServerID
	}
	if a.agent.wtSettingsLoading {
		return
	}
	a.agent.wtSettingsLoading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out agentsvc.WorktreeSettings
		_, _, err := a.callAgentRPCWithGeneration(ctx, target, "worktree.settings.get", nil, &out)
		mygo.RunOnMain(func() {
			a.agent.wtSettingsLoading = false
			if err == nil {
				cp := out
				if a.agent.worktreeSettingsByServer == nil {
					a.agent.worktreeSettingsByServer = make(map[string]*agentsvc.WorktreeSettings)
				}
				a.agent.worktreeSettingsByServer[target] = &cp
				if target == localServerID {
					localCopy := cp
					a.agent.worktreeSettings = &localCopy
				}
				if a.agent.wtSettingsTargetServerID == "" || a.agent.wtSettingsTargetServerID == target {
					a.agent.wtSettingsHydrated = true
					a.agent.wtSettingsDirDraft = cp.WorktreesDirectory
					a.agent.wtSettingsDirInited = true
					a.agent.wtSettingsPrefixDraft = cp.BranchNamePrefix
					a.agent.wtSettingsPrefixInited = true
					a.agent.wtSettingsInstrDraft = cp.BranchNameInstructions
					a.agent.wtSettingsInstrInited = true
				}
			}
			if onDone != nil {
				onDone(out, err)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) agentUpdateWorktreeSettings(next agentsvc.WorktreeSettings, onDone func(agentsvc.WorktreeSettings, error)) {
	a.agentUpdateWorktreeSettingsForServer(localServerID, next, onDone)
}

func (a *app) agentUpdateWorktreeSettingsForServer(serverID string, next agentsvc.WorktreeSettings, onDone func(agentsvc.WorktreeSettings, error)) {
	target := strings.TrimSpace(serverID)
	if target == "" {
		target = localServerID
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out agentsvc.WorktreeSettings
		_, _, err := a.callAgentRPCWithGeneration(ctx, target, "worktree.settings.update", map[string]any{
			"settings": next,
		}, &out)
		mygo.RunOnMain(func() {
			if err == nil {
				cp := out
				if a.agent.worktreeSettingsByServer == nil {
					a.agent.worktreeSettingsByServer = make(map[string]*agentsvc.WorktreeSettings)
				}
				a.agent.worktreeSettingsByServer[target] = &cp
				if target == localServerID {
					localCopy := cp
					a.agent.worktreeSettings = &localCopy
				}
			}
			if onDone != nil {
				onDone(out, err)
			}
			a.invalidateAllWindows()
		})
	}()
}
