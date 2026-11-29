package main

import (
	"kong/internal/agentproto"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func (a *app) renderComposerLockedWorktreeChip(c *ui.Context, args composerWorktreeControlsArgs, boundSess agentproto.Session) {
	p, tx, blk, currentBranch, metaCtrlH, iconOnlyBranch :=
		args.p, args.tx, args.blk, args.currentBranch, args.metaCtrlH, args.iconOnlyBranch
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
		kit.AgentBranchIcon.StandardView(c, p.Accent).Shrink(0)
		if !iconOnlyBranch {
			ui.Text(c, pillLabel).FontSize(12).TextColor(p.Text).SingleLine().Ellipsis("…").MaxWidth(170).MinWidth(0)
		}
	})
	lockedBtn.OnClick(func() {
		c.Services().WriteClipboard(boundSess.WorktreePath)
		a.shell().QueueToast("info", tx.WtCopyPath(), "")
	})
}

func (a *app) renderComposerLockedBranchChip(c *ui.Context, args composerWorktreeControlsArgs) {
	p, tones, tx, blk, currentBranch, metaCtrlH :=
		args.p, args.tones, args.tx, args.blk, args.currentBranch, args.metaCtrlH
	branchMaxW := float32(150)
	branchPadX := float32(4)
	branchGap := float32(3)
	if args.compactDocked || args.sideChatRow {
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
	if args.compactDocked || args.sideChatRow {
		btn.Shrink(0)
	} else {
		btn.Shrink(1)
	}
	btn.Padding(0, branchPadX).Radius(6).Gap(branchGap).Children(func() {
		kit.AgentBranchIcon.StandardView(c, tones.Secondary).Shrink(0)
		if !args.iconOnlyBranch {
			ui.Text(c, currentBranch).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…").MaxWidth(branchMaxW).MinWidth(0)
		}
	})
}

func (a *app) renderComposerWorktreeModePopover(c *ui.Context, modeBtn ui.Element, args composerWorktreeControlsArgs, strat agentproto.WorkspaceStrategy) {
	p, tones, surf, tx, blk, pv, proj, currentBranch :=
		args.p, args.tones, args.surf, args.tx, args.blk, args.pv, args.proj, args.currentBranch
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
					kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
				}
			})
			row.OnClick(onPick)
		}
		renderOpt("wt-opt-local-"+blk.ID, tx.WtModeLocal(), strat.Type == agentproto.WorkspaceStrategyLocal, func() {
			pv.wtPicker.wtMode = agentproto.WorkspaceStrategyLocal
			pv.wtPicker.wtModeMenuOpen = false
		})
		renderOpt("wt-opt-new-"+blk.ID, tx.WtModeNew(), strat.Type == agentproto.WorkspaceStrategyWorktree, func() {
			pv.wtPicker.wtMode = agentproto.WorkspaceStrategyWorktree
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
			renderOpt("wt-opt-prev-"+blk.ID, tx.WtModePreviousFmt(br), strat.Type == agentproto.WorkspaceStrategyExistingWorktree && strat.WorktreePath == prevWT.Path, func() {
				pv.wtPicker.wtMode = agentproto.WorkspaceStrategyExistingWorktree
				pv.wtPicker.wtExistingPath = prevWT.Path
				pv.wtPicker.wtExistingBranch = prevWT.Branch
				pv.wtPicker.wtModeMenuOpen = false
			})
		}
	})
}

func (a *app) renderComposerWorktreeBasePopover(c *ui.Context, baseBtn ui.Element, args composerWorktreeControlsArgs, strat agentproto.WorkspaceStrategy, baseBranch string) {
	p, tones, surf, tx, blk, pv, currentBranch :=
		args.p, args.tones, args.surf, args.tx, args.blk, args.pv, args.currentBranch
	renderTDAnchoredPopover(c, "composer-wt-base-menu-"+blk.ID, baseBtn, &pv.wtPicker.wtBaseMenuOpen, 270, surf, func() {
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
				kit.AgentBranchIcon.StandardView(c, tones.Secondary).Shrink(0)
				ui.Text(c, name).FontSize(12.5).TextColor(p.Text).Grow(1).SingleLine().Ellipsis("…")
				if sel {
					kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
				}
			})
			row.OnClick(func() {
				pv.wtPicker.wtBaseBranch = name
				pv.wtPicker.wtBaseMenuOpen = false
			})
		}
	})
}
