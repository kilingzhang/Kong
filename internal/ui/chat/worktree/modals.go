package worktree

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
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
	wtClean := filepath.Clean(strings.TrimSpace(sess.WorktreePath))
	active, archived := ctrl.host.AllSessions()
	for _, s := range active {
		if s.ID == sid || s.IsHiddenChild() || strings.TrimSpace(s.WorktreePath) == "" {
			continue
		}
		if filepath.Clean(strings.TrimSpace(s.WorktreePath)) == wtClean {
			return false
		}
	}
	for _, s := range archived {
		if s.ID == sid || s.IsHiddenChild() || strings.TrimSpace(s.WorktreePath) == "" {
			continue
		}
		if filepath.Clean(strings.TrimSpace(s.WorktreePath)) == wtClean {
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
	sess, ok := ctrl.host.FindSession(sid)
	if !ok || strings.TrimSpace(sess.WorktreePath) == "" || sess.IsHiddenChild() {
		return false
	}
	resolved := ctrl.ResolvedSettingsForProject(sess.ProjectID)
	if resolved.Cleanup.WorktreeOnDelete {
		return false
	}
	wtClean := filepath.Clean(strings.TrimSpace(sess.WorktreePath))
	active, _ := ctrl.host.AllSessions()
	for _, s := range active {
		if s.ID == sid || s.IsHiddenChild() || strings.TrimSpace(s.WorktreePath) == "" {
			continue
		}
		if filepath.Clean(strings.TrimSpace(s.WorktreePath)) == wtClean {
			return false
		}
	}
	return true
}

// RequestArchiveWithCheck archives sessionID directly or prompts before removing an orphan worktree.
func (ctrl *Controller) RequestArchiveWithCheck(sessionID string) {
	if ctrl == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	if !ctrl.SessionNeedsOrphanConfirmForArchive(sid) {
		ctrl.host.ArchiveSession(sid)
		return
	}
	sess, _ := ctrl.host.FindSession(sid)
	projRoot := ""
	if proj, ok := ctrl.host.FindProject(sess.ProjectID); ok {
		projRoot = proj.RootPath
	}
	st := ctrl.host.OrphanConfirm()
	*st = OrphanConfirm{
		Open:         true,
		Action:       "archive",
		SessionID:    sid,
		ProjectID:    sess.ProjectID,
		ProjectRoot:  projRoot,
		WorktreePath: sess.WorktreePath,
		Branch:       sess.Branch,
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
		ui.Text(c, o.Label).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
	})
	return btn
}

// RenderOrphanDeleteModal draws the confirmation modal when archiving/deleting the last occupant of a worktree.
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
	ds := ctrl.host.DraftState()
	disableMotion := ctrl.host.MotionDisabled(c)
	ui.DialogBase(c.Key("orphan-wt-del-modal"), &st.Open, func(backdrop, panel ui.Element) {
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
		panel.Children(func() {
			ui.Text(c, tx.WtOrphanDeleteTitle()).FontSize(15).FontWeight(600).TextColor(p.Text)
			ui.Text(c, tx.WtOrphanDeleteBodyFmt(pathfmt.ShortenHomeInText(st.WorktreePath))).
				FontSize(12.5).TextColor(tones.Secondary)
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
						srvID := ctrl.orphanRemovalServerID(targetSID)
						st.Open = false
						runSessionAction(targetSID, act)
						ctrl.RemoveWorktree(srvID, targetWT, targetRoot, true)
					},
				})
			})
		})
	})
}

// orphanRemovalServerID resolves the server that owns a confirmed session's worktree.
func (ctrl *Controller) orphanRemovalServerID(sessionID string) string {
	srvID, _ := ctrl.host.SplitServerEntityID(sessionID)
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
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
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
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var out struct {
			PRNumber     int    `json:"pr_number"`
			Branch       string `json:"branch"`
			WorktreePath string `json:"worktree_path"`
		}
		err := ctrl.host.CallAgentRPCWithGeneration(ctx, serverID, "fs.git.checkout_pr", map[string]any{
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

// RebindSession rebinds a session and its pane picker to an existing worktree path and branch.
func (ctrl *Controller) RebindSession(blockID, serverID, sessionID, wtPath, branch string) {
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
		if serverID != "" {
			srvID = serverID
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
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
