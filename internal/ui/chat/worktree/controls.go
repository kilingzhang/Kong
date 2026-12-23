package worktree

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

func (ctrl *Controller) renderLockedWorktreeChip(c *ui.Context, args ControlsArgs, boundSess agentproto.Session) {
	p, tx, blockID, currentBranch, metaCtrlH, iconOnlyBranch :=
		args.Palette, args.Tx, args.BlockID, args.CurrentBranch, args.MetaCtrlH, args.IconOnlyBranch
	wtBranch := strings.TrimSpace(boundSess.Branch)
	if wtBranch == "" {
		wtBranch = currentBranch
	}
	if wtBranch == "" {
		wtBranch = kit.RemotePathBase(boundSess.WorktreePath)
	}
	pillLabel := tx.WtModeExistingFmt(wtBranch)
	lockedBtn := ui.ButtonBase(c.Key("composer-wt-locked-"+blockID)).
		Height(metaCtrlH).Padding(0, 6).Radius(6).Gap(4).AlignItems(ui.Center).MinWidth(0).Shrink(1).
		Label(pillLabel).Tooltip(tx.WtModeLockedTooltipFmt(boundSess.WorktreePath))
	if lockedBtn.Pressed() {
		lockedBtn.Background(p.Pressed)
	} else if lockedBtn.Hovered() {
		lockedBtn.Background(p.Hover)
	}
	lockedBtn.Children(func() {
		kit.AgentBranchIcon.StandardView(c, p.Accent).Shrink(0)
		if !iconOnlyBranch {
			ui.Text(c, pillLabel).FontSize(kit.FontLabel).TextColor(p.Text).SingleLine().Ellipsis("…").MaxWidth(170).MinWidth(0)
		}
	})
	lockedBtn.OnClick(func() {
		c.Services().WriteClipboard(boundSess.WorktreePath)
		ctrl.host.QueueToast("info", tx.WtCopyPath(), "")
	})
}

func (ctrl *Controller) renderLockedBranchChip(c *ui.Context, args ControlsArgs) {
	p, tones, tx, blockID, currentBranch, metaCtrlH :=
		args.Palette, args.Tones, args.Tx, args.BlockID, args.CurrentBranch, args.MetaCtrlH
	branchMaxW := float32(150)
	branchPadX := float32(4)
	branchGap := float32(3)
	if args.CompactDocked || args.SideChatRow {
		branchMaxW = 62
		branchPadX = 3
		branchGap = 2
	}
	btn := ui.ButtonBase(c.Key("composer-branch-" + blockID)).Height(metaCtrlH).AlignItems(ui.Center).MinWidth(0).
		Label(currentBranch).Tooltip(tx.AgentGitBranchTooltip(currentBranch))
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if btn.Hovered() {
		btn.Background(p.Hover)
	}
	btn.OnClick(func() {
		ctrl.host.TouchHapticSelection(c)
		ctrl.host.OpenBranchesPopover(c, blockID)
	})
	if args.compactFlag() {
		btn.Shrink(0)
	} else {
		btn.Shrink(1)
	}
	btn.Padding(0, branchPadX).Radius(6).Gap(branchGap).Children(func() {
		kit.AgentBranchIcon.StandardView(c, tones.Secondary).Shrink(0)
		if !args.IconOnlyBranch {
			ui.Text(c, currentBranch).FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine().Ellipsis("…").MaxWidth(branchMaxW).MinWidth(0)
		}
	})
}

func (args ControlsArgs) compactFlag() bool {
	return args.CompactDocked || args.SideChatRow
}

// RenderComposerControls draws the composer worktree/branch selector strip and popovers.
func (ctrl *Controller) RenderComposerControls(c *ui.Context, args ControlsArgs) {
	if ctrl == nil {
		return
	}
	p, tones, surf, tx := args.Palette, args.Tones, args.Surface, args.Tx
	blockID, ps, proj, currentBranch := args.BlockID, args.Picker, args.Project, args.CurrentBranch
	metaCtrlH, availableWidth := args.MetaCtrlH, args.AvailableWidth
	if ps == nil || blockID == "" {
		return
	}

	ps.UseProject(proj.ID)

	var boundSess agentproto.Session
	hasBound := false
	isLocked := false
	if args.SessionID != "" {
		if sess, ok := ctrl.host.FindSession(args.SessionID); ok {
			boundSess = sess
			hasBound = true
			if sess.MessageCount > 0 || strings.TrimSpace(sess.ActiveNativeThreadID()) != "" ||
				sess.Status == "running" || strings.TrimSpace(sess.WorktreePath) != "" ||
				ctrl.SetupSnapshot(sess.ID) != nil {
				isLocked = true
			}
		}
	}

	if isLocked && hasBound && strings.TrimSpace(boundSess.WorktreePath) != "" {
		ctrl.renderLockedWorktreeChip(c, args, boundSess)
		return
	}
	if isLocked {
		ctrl.renderLockedBranchChip(c, args)
		return
	}

	if availableWidth > 0 {
		if availableWidth < 600 {
			ps.CompactNarrow = true
		} else if availableWidth > 660 {
			ps.CompactNarrow = false
		}
	}

	resolved := ctrl.ResolvedSettingsForProject(proj.ID)
	strat := ps.EffectiveStrategy(resolved)
	baseBranch := strat.BaseRef
	if baseBranch == "" {
		baseBranch = strings.TrimSpace(currentBranch)
	}
	if baseBranch == "" {
		baseBranch = "main"
	}

	asNew := *ps
	asNew.Mode = agentproto.WorkspaceStrategyWorktree
	picker := basePicker{
		ControlsArgs: args, ctrl: ctrl, strat: strat, base: baseBranch,
		fromRemote: asNew.EffectiveStrategy(resolved).StartFromOrigin,
		sheet:      kit.IsPhoneWorkspace(c), motionOff: ctrl.host.MotionDisabled(c),
	}
	ui.Row(c.Key("composer-wt-strip-" + blockID)).Gap(4).AlignItems(ui.Center).MinWidth(0).Shrink(1).Children(func() {
		picker.renderChip(c)
		if strat.Type == agentproto.WorkspaceStrategyWorktree && len(proj.TrackedRepos) >= 2 {
			ctrl.RenderComposerReposControl(c, PopoverCtrlArgs{
				Palette: p, Tones: tones, Surface: surf, Tx: tx, BlockID: blockID, Picker: ps,
				Project: proj, IsGitContainer: strings.TrimSpace(currentBranch) != "", MetaCtrlH: metaCtrlH,
			})
		}
	})
}
