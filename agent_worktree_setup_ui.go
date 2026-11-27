package main

import (
	"context"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type worktreePopoverCtrlArgs struct {
	p              uiPalette
	tones          agentTones
	surf           agentSurfaceSpec
	tx             locales.Messages
	blk            *UIBlock
	pv             *agentPaneView
	proj           agentsvc.Project
	isGitContainer bool
	metaCtrlH      float32
	repoPaths      []string
}

func (a *app) renderComposerWorktreeReposControl(c *ui.Context, vc worktreePopoverCtrlArgs) {
	p, tones, surf, tx, blk, pv, proj, isGitContainer, metaCtrlH :=
		vc.p, vc.tones, vc.surf, vc.tx, vc.blk, vc.pv, vc.proj, vc.isGitContainer, vc.metaCtrlH
	if pv == nil || blk == nil || len(proj.TrackedRepos) < 2 {
		return
	}
	if pv.wtPicker.wtMode != agentsvc.WorkspaceStrategyWorktree {
		return
	}

	// Initialize selection from remembered per-project choice, defaulting to all tracked repos.
	if len(pv.wtPicker.wtSelectedRepos) == 0 {
		if a.agent.wtPrefsB.selectedReposByProject != nil && len(a.agent.wtPrefsB.selectedReposByProject[proj.ID]) > 0 {
			pv.wtPicker.wtSelectedRepos = append([]string(nil), a.agent.wtPrefsB.selectedReposByProject[proj.ID]...)
		} else {
			pv.wtPicker.wtSelectedRepos = append([]string(nil), proj.TrackedRepos...)
		}
	}

	selSet := make(map[string]bool, len(pv.wtPicker.wtSelectedRepos))
	for _, r := range pv.wtPicker.wtSelectedRepos {
		selSet[r] = true
	}

	chipLabel := tx.WtReposAllSelected()
	if len(pv.wtPicker.wtSelectedRepos) < len(proj.TrackedRepos) {
		chipLabel = tx.WtReposLabelFmt(strconv.Itoa(len(pv.wtPicker.wtSelectedRepos)))
	}

	var reposBtn ui.Element
	ui.Row(c.Key("composer-wt-repos-wrap-" + blk.ID)).Gap(6).AlignItems(ui.Center).Children(func() {
		reposBtn = ui.ButtonBase(c.Key("composer-wt-repos-btn-"+blk.ID)).
			Height(metaCtrlH).Padding(0, 8).Radius(6).Gap(4).AlignItems(ui.Center).
			Label(chipLabel).AccessSelected(pv.wtPicker.wtReposMenuOpen)
		if pv.wtPicker.wtReposMenuOpen {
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
			pv.wtPicker.wtReposMenuOpen = !pv.wtPicker.wtReposMenuOpen
			if pv.wtPicker.wtReposMenuOpen {
				pv.wtPicker.wtModeMenuOpen = false
				pv.wtPicker.wtBaseMenuOpen = false
			}
		})

		// Plain container project (not itself a Git repo) gets a freeform base branch input.
		if !isGitContainer {
			baseBox := ui.Row(c.Key("composer-wt-container-base-"+blk.ID)).
				Height(metaCtrlH).Width(150).Padding(0, 8).Radius(6).AlignItems(ui.Center).
				Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder)
			baseBox.Children(func() {
				ui.TextInputBase(c.Key("composer-wt-container-base-in-"+blk.ID), &pv.wtPicker.wtBaseBranch).
					FillWidth().FontSize(12).TextColor(p.Text).
					Placeholder(tx.WtReposBaseInputPlaceholder()).PlaceholderColor(tones.Tertiary).
					Label(tx.WtReposBaseInputPlaceholder())
			})
		}
	})

	if pv.wtPicker.wtReposMenuOpen {
		renderTDAnchoredPopover(c, "composer-wt-repos-menu-"+blk.ID, reposBtn, &pv.wtPicker.wtReposMenuOpen, 280, surf, func() {
			ui.Text(c, tx.WtReposMenuTitle()).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).Padding(2, 6)
			if len(proj.TrackedRepos) > 8 {
				sBox := ui.Row(c).FillWidth().Padding(4, 8).Radius(7).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder)
				sBox.Children(func() {
					ui.TextInputBase(c.Key("wt-repos-search-"+blk.ID), &pv.wtPicker.wtReposQuery).
						FillWidth().FontSize(12).TextColor(p.Text).
						Placeholder(tx.WtReposSearchPlaceholder()).PlaceholderColor(tones.Tertiary).
						Label(tx.WtReposSearchPlaceholder())
				})
			}
			ql := strings.ToLower(strings.TrimSpace(pv.wtPicker.wtReposQuery))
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
					pv.wtPicker.wtSelectedRepos = next
					if a.agent.wtPrefsB.selectedReposByProject == nil {
						a.agent.wtPrefsB.selectedReposByProject = make(map[string][]string)
					}
					a.agent.wtPrefsB.selectedReposByProject[proj.ID] = append([]string(nil), next...)
				})
			}
		})
	}
}

func (a *app) renderWorktreeRepoSwitcher(c *ui.Context, vc worktreePopoverCtrlArgs) {
	p, tones, surf, tx, blk, pv, repoPaths := vc.p, vc.tones, vc.surf, vc.tx, vc.blk, vc.pv, vc.repoPaths
	if pv == nil || blk == nil || len(repoPaths) < 2 {
		return
	}
	if pv.wtPicker.wtActiveRepoPath == "" {
		pv.wtPicker.wtActiveRepoPath = repoPaths[0]
	}
	ui.Row(c.Key("wt-repo-switcher-" + blk.ID)).Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
		ui.Text(c, tx.WtRepoSwitcherLabel()).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).Padding(0, 4, 0, 0)
		for _, rp := range repoPaths {
			target := rp
			name := filepath.Base(target)
			sel := pv.wtPicker.wtActiveRepoPath == target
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
				pv.wtPicker.wtActiveRepoPath = target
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
	detailsOpen := pv != nil && pv.wtPicker.wtSetupDetailsOpen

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
			ui.Row(c.Key("wt-setup-done-bar-" + sess.ID)).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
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

					ui.Row(c.Key("wt-stage-" + sess.ID + "-" + stage.ID)).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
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
					pv.wtPicker.wtSetupDetailsOpen = !pv.wtPicker.wtSetupDetailsOpen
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
	if a.agent.wtPrefsA.worktreeActionHooks != nil && a.agent.wtPrefsA.worktreeActionHooks.onOpenTerminal != nil {
		a.agent.wtPrefsA.worktreeActionHooks.onOpenTerminal(tid)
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
	if a.agent.wtPrefsA.worktreeActionHooks != nil && a.agent.wtPrefsA.worktreeActionHooks.onCancel != nil {
		a.agent.wtPrefsA.worktreeActionHooks.onCancel(sid)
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
	if a.agent.wtPrefsA.worktreeActionHooks != nil && a.agent.wtPrefsA.worktreeActionHooks.onWorkLocally != nil {
		a.agent.wtPrefsA.worktreeActionHooks.onWorkLocally(sid)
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
	if a.agent.wtPrefsA.worktreeActionHooks != nil && a.agent.wtPrefsA.worktreeActionHooks.onRetry != nil {
		a.agent.wtPrefsA.worktreeActionHooks.onRetry(sid)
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
	if a.agent.wtPrefsA.worktreeActionHooks != nil && a.agent.wtPrefsA.worktreeActionHooks.onContinue != nil {
		a.agent.wtPrefsA.worktreeActionHooks.onContinue(sid)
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

func (a *app) agentFetchWorktreeSettingsForServer(serverID string, onDone func(agentsvc.WorktreeSettings, error)) {
	target := strings.TrimSpace(serverID)
	if target == "" {
		target = localServerID
	}
	if a.agent.wtPrefsB.wtSettingsLoading {
		return
	}
	a.agent.wtPrefsB.wtSettingsLoading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out agentsvc.WorktreeSettings
		_, _, err := a.callAgentRPCWithGeneration(ctx, target, "worktree.settings.get", nil, &out)
		mygo.RunOnMain(func() {
			a.agent.wtPrefsB.wtSettingsLoading = false
			if err == nil {
				cp := out
				if a.agent.wtPrefsA.worktreeSettingsByServer == nil {
					a.agent.wtPrefsA.worktreeSettingsByServer = make(map[string]*agentsvc.WorktreeSettings)
				}
				a.agent.wtPrefsA.worktreeSettingsByServer[target] = &cp
				if target == localServerID {
					localCopy := cp
					a.agent.wtPrefsA.worktreeSettings = &localCopy
				}
				if a.agent.wtPrefsA.wtSettingsTargetServerID == "" || a.agent.wtPrefsA.wtSettingsTargetServerID == target {
					a.agent.wtPrefsB.wtSettingsHydrated = true
					a.agent.wtPrefsA.wtSettingsDirDraft = cp.WorktreesDirectory
					a.agent.wtPrefsA.wtSettingsDirInited = true
					a.agent.wtPrefsA.wtSettingsPrefixDraft = cp.BranchNamePrefix
					a.agent.wtPrefsA.wtSettingsPrefixInited = true
					a.agent.wtPrefsA.wtSettingsInstrDraft = cp.BranchNameInstructions
					a.agent.wtPrefsA.wtSettingsInstrInited = true
				}
			}
			if onDone != nil {
				onDone(out, err)
			}
			a.invalidateAllWindows()
		})
	}()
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
				if a.agent.wtPrefsA.worktreeSettingsByServer == nil {
					a.agent.wtPrefsA.worktreeSettingsByServer = make(map[string]*agentsvc.WorktreeSettings)
				}
				a.agent.wtPrefsA.worktreeSettingsByServer[target] = &cp
				if target == localServerID {
					localCopy := cp
					a.agent.wtPrefsA.worktreeSettings = &localCopy
				}
			}
			if onDone != nil {
				onDone(out, err)
			}
			a.invalidateAllWindows()
		})
	}()
}
