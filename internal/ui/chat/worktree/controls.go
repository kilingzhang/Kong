package worktree

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func (ctrl *Controller) renderLockedWorktreeChip(args ControlsArgs, boundSess agentproto.Session) {
	c := ui.Current()
	p := args.Palette
	tx := args.Tx
	blockID := args.BlockID
	currentBranch := live.Of(args.CurrentBranch)
	metaCtrlH := live.Of(args.MetaCtrlH)
	iconOnlyBranch := args.IconOnlyBranch
	wtBranch := live.Of(func() string {
		wtBranch := strings.TrimSpace(boundSess.Branch)
		if wtBranch == "" {
			wtBranch = currentBranch()
		}
		if wtBranch == "" {
			wtBranch = kit.RemotePathBase(boundSess.WorktreePath)
		}
		return wtBranch
	})
	pillLabel := live.Of(func() string { return tx.WtModeExistingFmt(wtBranch()) })
	lockedBtn := ui.ButtonBase().Key("composer-wt-locked-"+blockID).
		Style(s.Height(metaCtrlH), s.Padding(0, 6), s.Radius(6), s.Gap(4), s.Align(s.Center), s.MinWidth(0), s.Shrink(1)).
		Label(pillLabel).Tooltip(tx.WtModeLockedTooltipFmt(boundSess.WorktreePath))
	lockedBtn.Style(s.Hover(s.Background(p.Hover)))
	lockedBtn.Style(s.Pressed(s.Background(p.Pressed)))
	lockedBtn.Children(func() {
		kit.AgentBranchIcon.StandardView(p.Accent).Style(s.NoShrink(true))
		if !iconOnlyBranch {
			ui.Text(pillLabel).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(170), s.MinWidth(0))
		}
	})
	lockedBtn.OnClick(func() {
		c.WriteClipboard(boundSess.WorktreePath)
		ctrl.host.QueueToast("info", tx.WtCopyPath(), "")
	})
}

func (ctrl *Controller) renderLockedBranchChip(args ControlsArgs) {
	p := args.Palette
	tones := args.Tones
	tx := args.Tx
	blockID := args.BlockID
	currentBranch := live.Of(args.CurrentBranch)
	metaCtrlH := live.Of(args.MetaCtrlH)
	branchMaxW := live.Of(func() float32 {
		if args.CompactDocked() || args.SideChatRow {
			return 62
		}
		return 150
	})
	branchPadX := live.Of(func() float32 {
		if args.CompactDocked() || args.SideChatRow {
			return 3
		}
		return 4
	})
	branchGap := live.Of(func() float32 {
		if args.CompactDocked() || args.SideChatRow {
			return 2
		}
		return 3
	})
	btn := ui.ButtonBase().Key("composer-branch-"+blockID).Style(s.Height(metaCtrlH), s.Align(s.Center), s.MinWidth(0)).
		Label(currentBranch).Tooltip(live.Of(func() string { return tx.AgentGitBranchTooltip(currentBranch()) }))
	btn.Style(s.Hover(s.Background(p.Hover)))
	btn.Style(s.Pressed(s.Background(p.Pressed)))
	btn.OnClick(func() {
		kit.PlayTouchHapticSelection()
		ctrl.host.OpenBranchesPopover(blockID)
	})
	btn.Style(live.Style(func() s.Attr {
		if args.compactFlag() {
			return s.NoShrink(true)
		}
		return s.Shrink(1)
	}))
	btn.Style(live.Style(func() s.Attr { return s.Padding(0, branchPadX()) }), s.Radius(6), s.Gap(branchGap)).Children(func() {
		kit.AgentBranchIcon.StandardView(tones.Secondary).Style(s.NoShrink(true))
		if !args.IconOnlyBranch {
			ui.Text(currentBranch).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary), s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(branchMaxW), s.MinWidth(0))
		}
	})
}

func (args ControlsArgs) compactFlag() bool {
	return args.CompactDocked() || args.SideChatRow
}

// RenderComposerControls draws the composer worktree/branch selector strip and popovers.
func (ctrl *Controller) RenderComposerControls(args ControlsArgs) {
	if ctrl == nil {
		return
	}
	p, tones, surf, tx := args.Palette, args.Tones, args.Surface, args.Tx
	blockID := args.BlockID
	ps := args.Picker
	proj := args.Project
	currentBranch := live.Of(args.CurrentBranch)
	metaCtrlH := live.Of(args.MetaCtrlH)
	availableWidth := live.Of(args.AvailableWidth)
	if ps == nil || blockID == "" {
		return
	}

	live.Sync(func() {
		ps.UseProject(proj.ID)
	})

	boundSess := live.Of(func() agentproto.Session {
		var boundSess agentproto.Session
		if args.SessionID != "" {
			if sess, ok := ctrl.host.FindSession(args.SessionID); ok {
				boundSess = sess
			}
		}
		return boundSess
	})
	hasBound := live.Of(func() bool {
		hasBound := false
		if args.SessionID != "" {
			if _, ok := ctrl.host.FindSession(args.SessionID); ok {
				hasBound = true
			}
		}
		return hasBound
	})
	isLocked := live.Of(func() bool {
		isLocked := false
		if args.SessionID != "" {
			if sess, ok := ctrl.host.FindSession(args.SessionID); ok {
				if sess.MessageCount > 0 || strings.TrimSpace(sess.ActiveNativeThreadID()) != "" ||
					sess.Status == "running" || strings.TrimSpace(sess.WorktreePath) != "" ||
					ctrl.SetupSnapshot(sess.ID) != nil {
					isLocked = true
				}
			}
		}
		return isLocked
	})

	live.Show(func() bool { return isLocked() && hasBound() && strings.TrimSpace(boundSess().WorktreePath) != "" }, func() {
		live.View(func() {
			ctrl.renderLockedWorktreeChip(args, live.Read(boundSess))
		})
	}, func() {
		if live.Read(isLocked) {
			ctrl.renderLockedBranchChip(args)
			return
		}

		live.Sync(func() {
			if availableWidth() > 0 {
				if availableWidth() < 600 {
					ps.CompactNarrow = true
				} else if availableWidth() > 660 {
					ps.CompactNarrow = false
				}
			}
		})

		resolved := live.Of(func() agentproto.ResolvedWorktreeSettings { return ctrl.ResolvedSettingsForProject(proj.ID) })
		strat := live.Of(func() agentproto.WorkspaceStrategy { return ps.EffectiveStrategy(resolved()) })
		baseBranch := live.Of(func() string {
			baseBranch := strat().BaseRef
			if baseBranch == "" {
				baseBranch = strings.TrimSpace(currentBranch())
			}
			if baseBranch == "" {
				baseBranch = "main"
			}
			return baseBranch
		})

		ui.Row().Key("composer-wt-strip-"+blockID).Style(s.Gap(4), s.Align(s.Center), s.MinWidth(0), s.Shrink(1)).Children(func() {
			live.View(func() {
				picker := live.Read(func() basePicker {
					asNew := *ps
					asNew.Mode = agentproto.WorkspaceStrategyWorktree
					return basePicker{
						ControlsArgs: args, ctrl: ctrl, strat: strat(), base: baseBranch(),
						fromRemote: asNew.EffectiveStrategy(resolved()).StartFromOrigin,
						sheet:      kit.IsPhoneWorkspace(), motionOff: kit.MotionContextDisabled(),
					}
				})
				picker.renderChip()
			})
			live.Show(func() bool {
				return strat().Type == agentproto.WorkspaceStrategyWorktree && len(proj.TrackedRepos) >= 2
			}, func() {
				ctrl.RenderComposerReposControl(PopoverCtrlArgs{
					Palette: p, Tones: tones, Surface: surf, Tx: tx, BlockID: blockID, Picker: ps,
					Project: proj, IsGitContainer: live.Of(func() bool { return strings.TrimSpace(currentBranch()) != "" }), MetaCtrlH: metaCtrlH,
				})
			})
		})
	})
}
