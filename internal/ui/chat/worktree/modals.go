package worktree

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

// SessionNeedsOrphanConfirm reports whether deleting sessionID leaves its worktree unreferenced.
func (ctrl *Controller) SessionNeedsOrphanConfirm(sessionID string) bool {
	if ctrl == nil {
		return false
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return false
	}
	sess, ok := ctrl.host.FindSessionAny(sid)
	if !ok || strings.TrimSpace(sess.WorktreePath) == "" || sess.IsHiddenChild() {
		return false
	}
	resolved := ctrl.ResolvedSettingsForProject(sess.ProjectID)
	if resolved.Cleanup.WorktreeOnDelete {
		return false
	}
	wtClean := kit.CleanRemoteOrLocalPath(sess.WorktreePath)
	active, archived := ctrl.host.AllSessions()
	for _, s := range active {
		if s.ID == sid || s.IsHiddenChild() || strings.TrimSpace(s.WorktreePath) == "" {
			continue
		}
		if kit.CleanRemoteOrLocalPath(s.WorktreePath) == wtClean {
			return false
		}
	}
	for _, s := range archived {
		if s.ID == sid || s.IsHiddenChild() || strings.TrimSpace(s.WorktreePath) == "" {
			continue
		}
		if kit.CleanRemoteOrLocalPath(s.WorktreePath) == wtClean {
			return false
		}
	}
	return true
}

// SessionNeedsOrphanConfirmForArchive reports whether archiving sessionID leaves its worktree unreferenced by active sessions.
func (ctrl *Controller) SessionNeedsOrphanConfirmForArchive(sessionID string) bool {
	if ctrl == nil {
		return false
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return false
	}
	return len(ctrl.orphanWorktreesForArchiveBatch([]string{sid})) > 0
}

func (ctrl *Controller) orphanWorktreesForArchiveBatch(targetIDs []string) []OrphanWorktreeTarget {
	if ctrl == nil || len(targetIDs) == 0 {
		return nil
	}
	batchSet := make(map[string]bool, len(targetIDs))
	for _, id := range targetIDs {
		if id != "" {
			batchSet[id] = true
		}
	}
	active, _ := ctrl.host.AllSessions()
	byID := make(map[string]agentproto.Session, len(active))
	outsideWT := make(map[string]bool)
	for _, s := range active {
		byID[s.ID] = s
		if s.IsHiddenChild() || strings.TrimSpace(s.WorktreePath) == "" || batchSet[s.ID] {
			continue
		}
		outsideWT[kit.CleanRemoteOrLocalPath(s.WorktreePath)] = true
	}
	seenWT := make(map[string]bool)
	var out []OrphanWorktreeTarget
	for _, id := range targetIDs {
		sess, ok := byID[id]
		if !ok {
			sess, ok = ctrl.host.FindSession(id)
		}
		if !ok || sess.IsHiddenChild() || strings.TrimSpace(sess.WorktreePath) == "" {
			continue
		}
		resolved := ctrl.ResolvedSettingsForProject(sess.ProjectID)
		if resolved.Cleanup.WorktreeOnDelete {
			continue
		}
		wtClean := kit.CleanRemoteOrLocalPath(sess.WorktreePath)
		if seenWT[wtClean] || outsideWT[wtClean] {
			continue
		}
		seenWT[wtClean] = true
		projRoot := ""
		if proj, okProj := ctrl.host.FindProject(sess.ProjectID); okProj {
			projRoot = proj.RootPath
		}
		out = append(out, OrphanWorktreeTarget{
			SessionID:    sess.ID,
			ProjectID:    sess.ProjectID,
			ProjectRoot:  projRoot,
			WorktreePath: sess.WorktreePath,
			Branch:       sess.Branch,
		})
	}
	return out
}

// RequestArchiveWithCheck archives sessionID directly or prompts when grouped children or orphan worktrees apply.
func (ctrl *Controller) RequestArchiveWithCheck(sessionID string) {
	if ctrl == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	active, _ := ctrl.host.AllSessions()
	targetIDs := agentproto.ResolveSessionFamilyArchiveIDs(active, ctrl.host.SidebarSessionGroups(), sid)
	if len(targetIDs) == 0 {
		targetIDs = []string{sid}
	}
	childCount := len(targetIDs) - 1
	runningCount := 0
	if childCount > 0 {
		byID := make(map[string]agentproto.Session, len(active))
		for _, s := range active {
			byID[s.ID] = s
		}
		for _, id := range targetIDs[1:] {
			if s, ok := byID[id]; ok && (s.HasActiveWork() || s.AwaitingInput || s.PendingCount > 0) {
				runningCount++
			}
		}
	}
	orphanWTs := ctrl.orphanWorktreesForArchiveBatch(targetIDs)
	if childCount == 0 && len(orphanWTs) == 0 {
		ctrl.host.ArchiveSession(sid)
		return
	}
	var firstWT OrphanWorktreeTarget
	if len(orphanWTs) > 0 {
		firstWT = orphanWTs[0]
	}
	st := ctrl.host.OrphanConfirm()
	*st = OrphanConfirm{
		Open:            true,
		Action:          "archive",
		SessionID:       sid,
		SessionIDs:      targetIDs,
		ChildCount:      childCount,
		RunningCount:    runningCount,
		ProjectID:       firstWT.ProjectID,
		ProjectRoot:     firstWT.ProjectRoot,
		WorktreePath:    firstWT.WorktreePath,
		Branch:          firstWT.Branch,
		OrphanWorktrees: orphanWTs,
	}
	ctrl.host.InvalidateAllWindows()
}

// RequestDeleteWithCheck deletes sessionID directly or prompts before removing an orphan worktree.
func (ctrl *Controller) RequestDeleteWithCheck(sessionID string) {
	if ctrl == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	ds := ctrl.host.DraftState()
	deleteDirectly := func() {
		if ds != nil && ds.ActionHooks != nil && ds.ActionHooks.OnDeleteSession != nil {
			ds.ActionHooks.OnDeleteSession(sid)
			return
		}
		ctrl.host.DeleteSession(sid)
	}

	if !ctrl.SessionNeedsOrphanConfirm(sid) {
		deleteDirectly()
		return
	}
	sess, _ := ctrl.host.FindSessionAny(sid)
	projRoot := ""
	if proj, ok := ctrl.host.FindProject(sess.ProjectID); ok {
		projRoot = proj.RootPath
	}
	st := ctrl.host.OrphanConfirm()
	*st = OrphanConfirm{
		Open:         true,
		Action:       "delete",
		SessionID:    sid,
		ProjectID:    sess.ProjectID,
		ProjectRoot:  projRoot,
		WorktreePath: sess.WorktreePath,
		Branch:       sess.Branch,
	}
	ctrl.host.InvalidateAllWindows()
}

func renderActionButton(c *ui.Context, o kit.AgentReqButtonOpts) ui.Element {
	btn := kit.AgentReqActionButton(c, o)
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
		ui.Text(c, o.Label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
	})
	return btn
}

// RenderOrphanDeleteModal draws the confirmation modal when archiving/deleting a session family or last worktree occupant.
func (ctrl *Controller) RenderOrphanDeleteModal(
	c *ui.Context, _ *ui.Theme, p kit.Palette, tones kit.AgentTones, surf kit.AgentSurfaceSpec, tx locales.Messages,
) {
	if ctrl == nil {
		return
	}
	st := ctrl.host.OrphanConfirm()
	if st == nil || !st.Open {
		return
	}
	if st.Action == "archive" && st.ChildCount > 0 {
		ctrl.renderArchiveFamilyConfirmModal(c, p, tones, surf, tx, st)
		return
	}
	ds := ctrl.host.DraftState()
	disableMotion := ctrl.host.MotionDisabled(c)
	kit.DialogBase(c.Key("orphan-wt-del-modal"), &st.Open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.36))
		sheet := ctrl.host.ConfigureAdaptiveDialog(c, backdrop, panel, 420)
		panel.Column().Gap(12).Background(surf.PopoverBg).
			Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.32)).Clip().Label(tx.WtOrphanDeleteTitle())
		ctrl.host.StyleAdaptiveDialogPanel(c, panel, AdaptivePanelOpts{
			Sheet:         sheet,
			BorderColor:   surf.PopoverBorder,
			DesktopRadius: 16,
			TopPad:        18,
			HorizPad:      18,
			BottomPad:     18,
		})
		if ctrl.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
			Key: "orphan-wt-del", Sheet: sheet, Open: &st.Open, BaseAlpha: 0.36, BorderColor: surf.PopoverBorder,
		}) {
			return
		}
		panel.Children(func() {
			ui.Text(c, tx.WtOrphanDeleteTitle()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text)
			ui.Text(c, tx.WtOrphanDeleteBodyFmt(pathfmt.ShortenHomeInText(st.WorktreePath))).
				FontSize(kit.FontBody).TextColor(tones.Secondary)
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				renderActionButton(c, kit.AgentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf, Key: "orphan-wt-cancel",
					Label: tx.AgentReqCancel(), Disabled: st.Busy, DisableMotion: disableMotion,
					OnClick: func() { st.Open = false },
				})
				runSessionAction := func(targetSID, act string) {
					if act == "archive" {
						ctrl.host.ArchiveSession(targetSID)
						return
					}
					if ds != nil && ds.ActionHooks != nil && ds.ActionHooks.OnDeleteSession != nil {
						ds.ActionHooks.OnDeleteSession(targetSID)
					} else {
						ctrl.host.DeleteSession(targetSID)
					}
				}
				renderActionButton(c, kit.AgentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf, Key: "orphan-wt-keep",
					Label: tx.WtOrphanDeleteKeep(), Disabled: st.Busy, DisableMotion: disableMotion,
					OnClick: func() {
						targetSID := st.SessionID
						act := st.Action
						st.Open = false
						runSessionAction(targetSID, act)
					},
				})
				renderActionButton(c, kit.AgentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf, Key: "orphan-wt-delete",
					Label: tx.WtOrphanDeleteConfirm(), Danger: true, Disabled: st.Busy, DisableMotion: disableMotion,
					OnClick: func() {
						targetSID := st.SessionID
						targetWT := st.WorktreePath
						targetRoot := st.ProjectRoot
						act := st.Action
						srvID := ctrl.worktreeServerID(st.ProjectID)
						st.Open = false
						runSessionAction(targetSID, act)
						ctrl.RemoveWorktree(srvID, targetWT, targetRoot, true)
					},
				})
			})
		})
	})
}

func (ctrl *Controller) renderArchiveFamilyConfirmModal(
	c *ui.Context, p kit.Palette, tones kit.AgentTones, surf kit.AgentSurfaceSpec, tx locales.Messages, st *OrphanConfirm,
) {
	disableMotion := ctrl.host.MotionDisabled(c)
	title := tx.AgentArchiveFamilyTitle(st.ChildCount)
	body := tx.AgentArchiveFamilyDetail(st.ChildCount)
	if st.RunningCount > 0 {
		body = tx.AgentArchiveFamilyDetailRunning(st.ChildCount, st.RunningCount)
	}
	wtNote := ""
	if len(st.OrphanWorktrees) == 1 {
		wtNote = tx.AgentArchiveFamilyWorktreeNote(pathfmt.ShortenHomeInText(st.OrphanWorktrees[0].WorktreePath))
	} else if len(st.OrphanWorktrees) > 1 {
		wtNote = tx.AgentArchiveFamilyWorktreesNote(len(st.OrphanWorktrees))
	}
	targetIDs := st.SessionIDs
	if len(targetIDs) == 0 && st.SessionID != "" {
		targetIDs = []string{st.SessionID}
	}
	kit.DialogBase(c.Key("orphan-wt-del-modal"), &st.Open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.36))
		sheet := ctrl.host.ConfigureAdaptiveDialog(c, backdrop, panel, 440)
		panel.Column().Gap(12).Background(surf.PopoverBg).
			Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.32)).Clip().Label(title)
		ctrl.host.StyleAdaptiveDialogPanel(c, panel, AdaptivePanelOpts{
			Sheet:         sheet,
			BorderColor:   surf.PopoverBorder,
			DesktopRadius: 16,
			TopPad:        18,
			HorizPad:      18,
			BottomPad:     18,
		})
		if ctrl.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
			Key: "orphan-wt-del", Sheet: sheet, Open: &st.Open, BaseAlpha: 0.36, BorderColor: surf.PopoverBorder,
		}) {
			return
		}
		panel.Children(func() {
			ui.Text(c, title).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text)
			ui.Text(c, body).FontSize(kit.FontBody).TextColor(tones.Secondary)
			if wtNote != "" {
				ui.Text(c, wtNote).FontSize(kit.FontLabel).TextColor(tones.Tertiary)
			}
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				renderActionButton(c, kit.AgentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf, Key: "archive-fam-cancel",
					Label: tx.AgentReqCancel(), Disabled: st.Busy, DisableMotion: disableMotion,
					OnClick: func() { st.Open = false },
				})
				if len(st.OrphanWorktrees) == 0 {
					renderActionButton(c, kit.AgentReqButtonOpts{
						Palette: p, Tones: tones, Surface: surf, Key: "archive-fam-confirm",
						Label: tx.AgentArchiveFamilyConfirm(), Danger: true, Disabled: st.Busy, DisableMotion: disableMotion,
						OnClick: func() {
							ids := append([]string(nil), targetIDs...)
							st.Open = false
							ctrl.host.ArchiveSessions(ids)
						},
					})
					return
				}
				renderActionButton(c, kit.AgentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf, Key: "archive-fam-keep",
					Label: tx.AgentArchiveFamilyKeepWorktrees(), Disabled: st.Busy, DisableMotion: disableMotion,
					OnClick: func() {
						ids := append([]string(nil), targetIDs...)
						st.Open = false
						ctrl.host.ArchiveSessions(ids)
					},
				})
				renderActionButton(c, kit.AgentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf, Key: "archive-fam-delete-wt",
					Label: tx.AgentArchiveFamilyDeleteWorktrees(), Danger: true, Disabled: st.Busy, DisableMotion: disableMotion,
					OnClick: func() {
						ids := append([]string(nil), targetIDs...)
						wts := append([]OrphanWorktreeTarget(nil), st.OrphanWorktrees...)
						st.Open = false
						ctrl.host.ArchiveSessions(ids)
						for _, wt := range wts {
							ctrl.RemoveWorktree(ctrl.worktreeServerID(wt.ProjectID), wt.WorktreePath, wt.ProjectRoot, true)
						}
					},
				})
			})
		})
	})
}

// worktreeServerID is the server that has the worktrees of a project. The
// session in one may live on another (docs/specs/chat-home.md).
func (ctrl *Controller) worktreeServerID(projectID string) string {
	srvID, _ := ctrl.host.SplitServerEntityID(projectID)
	if strings.TrimSpace(srvID) == "" {
		return ctrl.host.LocalServerID()
	}
	return srvID
}

// RemoveWorktree deletes an orphan Git worktree directory on the server that owns it.
func (ctrl *Controller) RemoveWorktree(serverID, wtPath, projectRoot string, force bool) {
	if ctrl == nil {
		return
	}
	if ds := ctrl.host.DraftState(); ds != nil && ds.ActionHooks != nil && ds.ActionHooks.OnRemoveWorktree != nil {
		ds.ActionHooks.OnRemoveWorktree(wtPath, force)
		return
	}
	srvID := strings.TrimSpace(serverID)
	if srvID == "" {
		srvID = ctrl.host.LocalServerID()
	}
	go func() {
		ctx := context.Background()
		err := ctrl.host.CallAgentRPCWithGeneration(ctx, srvID, "worktree.remove", map[string]any{
			"worktree_path": wtPath,
			"project_root":  projectRoot,
			"force":         force,
		}, nil)
		if err != nil {
			ctrl.host.RunOnMain(func() {
				ctrl.host.QueueErrorToast(err)
				ctrl.host.InvalidateAllWindows()
			})
		}
	}()
}

// CheckoutPR checks out a pull request into a dedicated worktree via the server RPC.
func (ctrl *Controller) CheckoutPR(blockID, serverID, repoRoot, projectID, sessionID, prRef string) {
	if ctrl == nil {
		return
	}
	if ds := ctrl.host.DraftState(); ds != nil && ds.ActionHooks != nil && ds.ActionHooks.OnCheckoutPR != nil {
		ds.ActionHooks.OnCheckoutPR(prRef)
		return
	}
	go func() {
		ctx := context.Background()
		var out struct {
			PRNumber     int    `json:"pr_number"`
			Branch       string `json:"branch"`
			WorktreePath string `json:"worktree_path"`
		}
		err := ctrl.host.CallAgentRPCWithGeneration(ctx, serverID, "fs.git.checkout_pr", map[string]any{
			"server_id":       serverID, // the folder's computer, also for a chat elsewhere
			"path":            repoRoot,
			"pr_ref":          prRef,
			"create_worktree": true,
			"project_id":      projectID,
			"session_id":      sessionID,
		}, &out)
		ctrl.host.RunOnMain(func() {
			ctrl.host.OnCheckoutPRResult(blockID, projectID, out.Branch, out.WorktreePath, err)
			if err == nil && out.WorktreePath != "" {
				ctrl.RecordLastForProject(projectID, out.WorktreePath, out.Branch)
			}
			ctrl.host.InvalidateAllWindows()
		})
	}()
}

// RebindSession rebinds a session and its pane picker to an existing worktree
// path and branch. It asks the computer that has the chat, which may not be the
// one with the worktree.
func (ctrl *Controller) RebindSession(blockID, sessionID, wtPath, branch string) {
	if ctrl == nil {
		return
	}
	if ds := ctrl.host.DraftState(); ds != nil && ds.ActionHooks != nil && ds.ActionHooks.OnReuseWorktree != nil {
		ds.ActionHooks.OnReuseWorktree(wtPath, branch)
		return
	}
	ctrl.host.OnRebindPane(blockID, wtPath, branch)
	if sid := strings.TrimSpace(sessionID); sid != "" {
		srvID, rawSID := ctrl.host.SplitServerEntityID(sid)
		go func() {
			ctx := context.Background()
			err := ctrl.host.CallAgentRPCWithGeneration(ctx, srvID, "agent.worktree.rebind", map[string]any{
				"session_id":    rawSID,
				"worktree_path": wtPath,
				"branch":        branch,
			}, nil)
			if err != nil {
				ctrl.host.RunOnMain(func() {
					ctrl.host.QueueErrorToast(err)
					ctrl.host.InvalidateAllWindows()
				})
			}
		}()
	}
	ctrl.host.InvalidateAllWindows()
}
