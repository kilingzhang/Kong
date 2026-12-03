package worktree

import (
	"path/filepath"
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
		wtBranch = filepath.Base(boundSess.WorktreePath)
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
			ui.Text(c, pillLabel).FontSize(12).TextColor(p.Text).SingleLine().Ellipsis("…").MaxWidth(170).MinWidth(0)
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
			ui.Text(c, currentBranch).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…").MaxWidth(branchMaxW).MinWidth(0)
		}
	})
}

func (args ControlsArgs) compactFlag() bool {
	return args.CompactDocked || args.SideChatRow
}

func (ctrl *Controller) renderWorktreeModePopover(c *ui.Context, modeBtn ui.Element, args ControlsArgs, strat agentproto.WorkspaceStrategy) {
	p, tones, surf, tx, blockID, ps, proj, currentBranch :=
		args.Palette, args.Tones, args.Surface, args.Tx, args.BlockID, args.Picker, args.Project, args.CurrentBranch
	prevWT, hasPrev := ctrl.LastForProject(proj.ID)
	kit.AnchoredPopover(c, "composer-wt-mode-menu-"+blockID, modeBtn, &ps.ModeMenuOpen, 260, surf, func() {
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
					kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
				}
			})
			row.OnClick(onPick)
		}
		renderOpt("wt-opt-local-"+blockID, tx.WtModeLocal(), strat.Type == agentproto.WorkspaceStrategyLocal, func() {
			ps.Mode = agentproto.WorkspaceStrategyLocal
			ps.ModeMenuOpen = false
		})
		renderOpt("wt-opt-new-"+blockID, tx.WtModeNew(), strat.Type == agentproto.WorkspaceStrategyWorktree, func() {
			ps.Mode = agentproto.WorkspaceStrategyWorktree
			if ps.BaseBranch == "" && currentBranch != "" {
				ps.BaseBranch = currentBranch
			}
			ps.ModeMenuOpen = false
		})
		if hasPrev {
			br := prevWT.Branch
			if br == "" {
				br = filepath.Base(prevWT.Path)
			}
			renderOpt("wt-opt-prev-"+blockID, tx.WtModePreviousFmt(br), strat.Type == agentproto.WorkspaceStrategyExistingWorktree && strat.WorktreePath == prevWT.Path, func() {
				ps.Mode = agentproto.WorkspaceStrategyExistingWorktree
				ps.ExistingPath = prevWT.Path
				ps.ExistingBranch = prevWT.Branch
				ps.ModeMenuOpen = false
			})
		}
	})
}

func (ctrl *Controller) renderWorktreeBasePopover(c *ui.Context, baseBtn ui.Element, args ControlsArgs, strat agentproto.WorkspaceStrategy, baseBranch string) {
	p, tones, surf, tx, blockID, ps, currentBranch :=
		args.Palette, args.Tones, args.Surface, args.Tx, args.BlockID, args.Picker, args.CurrentBranch
	kit.AnchoredPopover(c, "composer-wt-base-menu-"+blockID, baseBtn, &ps.BaseMenuOpen, 270, surf, func() {
		remoteRow := ui.ButtonBase(c.Key("wt-base-remote-toggle-"+blockID)).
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
			ps.StartFromRemote = &next
		})

		ui.Box(c).FillWidth().Height(1).Background(surf.PopoverBorder.Alpha(0.6))

		localBranches := ctrl.host.PaneLocalBranches(blockID)
		branches := make([]string, 0, len(localBranches)+1)
		seen := map[string]bool{}
		if currentBranch != "" {
			branches = append(branches, currentBranch)
			seen[currentBranch] = true
		}
		for _, name := range localBranches {
			if strings.TrimSpace(name) == "" || seen[name] {
				continue
			}
			seen[name] = true
			branches = append(branches, name)
		}
		for _, br := range branches {
			name := br
			sel := name == baseBranch
			row := ui.ButtonBase(c.Key("wt-base-opt-"+blockID+"-"+name)).
				FillWidth().Padding(5, 8).Radius(6).Gap(6).AlignItems(ui.Center).
				Label(name).AccessSelected(sel)
			if sel {
				row.Background(surf.RowSelected)
			} else if row.Hovered() {
				row.Background(surf.RowHover)
			}
			row.Children(func() {
				kit.AgentBranchIcon.StandardView(c, tones.Secondary).Shrink(0)
				ui.Text(c, name).FontSize(12.5).TextColor(p.Text).Grow(1).SingleLine().Ellipsis("…")
				if sel {
					kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
				}
			})
			row.OnClick(func() {
				ps.BaseBranch = name
				ps.BaseMenuOpen = false
			})
		}
	})
}

// RenderComposerControls draws the composer worktree/branch selector strip and popovers.
func (ctrl *Controller) RenderComposerControls(c *ui.Context, args ControlsArgs) {
	if ctrl == nil {
		return
	}
	p, tones, surf, tx := args.Palette, args.Tones, args.Surface, args.Tx
	blockID, ps, proj, currentBranch := args.BlockID, args.Picker, args.Project, args.CurrentBranch
	metaCtrlH, compactDocked, iconOnlyBranch, availableWidth := args.MetaCtrlH, args.CompactDocked, args.IconOnlyBranch, args.AvailableWidth
	if ps == nil || blockID == "" {
		return
	}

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

	modeLabel := tx.WtModeLocal()
	modeAccent := false
	switch strat.Type {
	case agentproto.WorkspaceStrategyWorktree:
		modeAccent = true
		if ps.CompactNarrow || compactDocked {
			modeLabel = tx.WtNewWorktreeSummaryFmt(baseBranch)
		} else {
			modeLabel = tx.WtModeNew()
		}
	case agentproto.WorkspaceStrategyExistingWorktree:
		modeAccent = true
		br := strat.Branch
		if br == "" {
			br = filepath.Base(strat.WorktreePath)
		}
		modeLabel = tx.WtModeExistingFmt(br)
	}

	var modeBtn, baseBtn ui.Element
	hasBaseBtn := false
	ui.Row(c.Key("composer-wt-strip-" + blockID)).Gap(4).AlignItems(ui.Center).MinWidth(0).Shrink(1).Children(func() {
		modeBtn = ui.ButtonBase(c.Key("composer-wt-mode-"+blockID)).
			Height(metaCtrlH).Padding(0, 6).Radius(6).Gap(4).AlignItems(ui.Center).MinWidth(0).Shrink(1).
			Label(modeLabel).AccessSelected(ps.ModeMenuOpen || modeAccent)
		if modeBtn.Pressed() {
			modeBtn.Background(p.Pressed)
		} else if ps.ModeMenuOpen {
			modeBtn.Background(surf.RowSelected)
		} else if modeBtn.Hovered() {
			modeBtn.Background(surf.RowHover)
		} else if modeAccent {
			modeBtn.Background(p.Accent.Alpha(0.10))
		}
		iconColor, textColor := tones.Secondary, tones.Secondary
		if modeAccent {
			iconColor, textColor = p.Accent, p.Text
		}
		modeBtn.Children(func() {
			kit.AgentBranchIcon.StandardView(c, iconColor).Shrink(0)
			if !iconOnlyBranch {
				ui.Text(c, modeLabel).FontSize(12).TextColor(textColor).SingleLine().Ellipsis("…").MaxWidth(180).MinWidth(0)
				kit.ChevronUpDown.StandardView(c, tones.Tertiary).Shrink(0)
			}
		})
		modeBtn.OnClick(func() {
			ps.ModeMenuOpen = !ps.ModeMenuOpen
			if ps.ModeMenuOpen {
				ps.BaseMenuOpen = false
				ps.ReposMenuOpen = false
			}
		})

		if strat.Type == agentproto.WorkspaceStrategyWorktree && !ps.CompactNarrow && !compactDocked {
			baseLabel := tx.WtBaseFromFmt(baseBranch)
			if strat.StartFromOrigin {
				baseLabel = tx.WtBaseFromRemoteFmt(baseBranch)
			}
			baseBtn = ui.ButtonBase(c.Key("composer-wt-base-"+blockID)).
				Height(metaCtrlH).Padding(0, 6).Radius(6).Gap(4).AlignItems(ui.Center).MinWidth(0).Shrink(1).
				Label(baseLabel).AccessSelected(ps.BaseMenuOpen)
			hasBaseBtn = true
			if baseBtn.Pressed() {
				baseBtn.Background(p.Pressed)
			} else if ps.BaseMenuOpen {
				baseBtn.Background(surf.RowSelected)
			} else if baseBtn.Hovered() {
				baseBtn.Background(surf.RowHover)
			}
			baseBtn.Children(func() {
				ui.Text(c, baseLabel).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…").MaxWidth(160).MinWidth(0)
				kit.ChevronUpDown.StandardView(c, tones.Tertiary).Shrink(0)
			})
			baseBtn.OnClick(func() {
				ps.BaseMenuOpen = !ps.BaseMenuOpen
				if ps.BaseMenuOpen {
					ps.ModeMenuOpen = false
					ps.ReposMenuOpen = false
					ctrl.host.LoadBranchesIfEmpty(blockID, proj.RootPath)
				}
			})
		}
		if strat.Type == agentproto.WorkspaceStrategyWorktree && len(proj.TrackedRepos) >= 2 {
			ctrl.RenderComposerReposControl(c, PopoverCtrlArgs{
				Palette: p, Tones: tones, Surface: surf, Tx: tx, BlockID: blockID, Picker: ps,
				Project: proj, IsGitContainer: strings.TrimSpace(currentBranch) != "", MetaCtrlH: metaCtrlH,
			})
		}
	})

	if ps.ModeMenuOpen || kit.PhoneSheetShown(c, "composer-wt-mode-menu-"+blockID) {
		ctrl.renderWorktreeModePopover(c, modeBtn, args, strat)
	}
	if (ps.BaseMenuOpen || kit.PhoneSheetShown(c, "composer-wt-base-menu-"+blockID)) && hasBaseBtn {
		ctrl.renderWorktreeBasePopover(c, baseBtn, args, strat, baseBranch)
	}
}
