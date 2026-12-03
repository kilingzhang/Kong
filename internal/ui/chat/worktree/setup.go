package worktree

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

// RenderComposerReposControl draws the multi-repo worktree selection chip and popover.
func (ctrl *Controller) RenderComposerReposControl(c *ui.Context, vc PopoverCtrlArgs) {
	if ctrl == nil {
		return
	}
	p, tones, surf, tx, blockID, ps, proj, isGitContainer, metaCtrlH :=
		vc.Palette, vc.Tones, vc.Surface, vc.Tx, vc.BlockID, vc.Picker, vc.Project, vc.IsGitContainer, vc.MetaCtrlH
	if ps == nil || blockID == "" || len(proj.TrackedRepos) < 2 {
		return
	}
	if ps.Mode != agentproto.WorkspaceStrategyWorktree {
		return
	}

	if len(ps.SelectedRepos) == 0 {
		if remembered := ctrl.host.SelectedRepos(proj.ID); len(remembered) > 0 {
			ps.SelectedRepos = append([]string(nil), remembered...)
		} else {
			ps.SelectedRepos = append([]string(nil), proj.TrackedRepos...)
		}
	}

	selSet := make(map[string]bool, len(ps.SelectedRepos))
	for _, r := range ps.SelectedRepos {
		selSet[r] = true
	}

	chipLabel := tx.WtReposAllSelected()
	if len(ps.SelectedRepos) < len(proj.TrackedRepos) {
		chipLabel = tx.WtReposLabelFmt(strconv.Itoa(len(ps.SelectedRepos)))
	}

	var reposBtn ui.Element
	ui.Row(c.Key("composer-wt-repos-wrap-" + blockID)).Gap(6).AlignItems(ui.Center).Children(func() {
		reposBtn = ui.ButtonBase(c.Key("composer-wt-repos-btn-"+blockID)).
			Height(metaCtrlH).Padding(0, 8).Radius(6).Gap(4).AlignItems(ui.Center).
			Label(chipLabel).AccessSelected(ps.ReposMenuOpen)
		if ps.ReposMenuOpen {
			reposBtn.Background(surf.RowSelected)
		} else if reposBtn.Hovered() {
			reposBtn.Background(surf.RowHover)
		} else {
			reposBtn.Background(surf.SegmentTrackBg)
		}
		reposBtn.Children(func() {
			ui.Text(c, chipLabel).FontSize(12).TextColor(p.Text).SingleLine()
			kit.ChevronUpDown.StandardView(c, tones.Tertiary).Shrink(0)
		})
		reposBtn.OnClick(func() {
			ps.ReposMenuOpen = !ps.ReposMenuOpen
			if ps.ReposMenuOpen {
				ps.ModeMenuOpen = false
				ps.BaseMenuOpen = false
			}
		})

		if !isGitContainer {
			baseBox := ui.Row(c.Key("composer-wt-container-base-"+blockID)).
				Height(metaCtrlH).Width(150).Padding(0, 8).Radius(6).AlignItems(ui.Center).
				Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder)
			baseBox.Children(func() {
				ui.TextInputBase(c.Key("composer-wt-container-base-in-"+blockID), &ps.BaseBranch).
					FillWidth().FontSize(12).TextColor(p.Text).
					Placeholder(tx.WtReposBaseInputPlaceholder()).PlaceholderColor(tones.Tertiary).
					Label(tx.WtReposBaseInputPlaceholder())
			})
		}
	})

	if ps.ReposMenuOpen || kit.PhoneSheetShown(c, "composer-wt-repos-menu-"+blockID) {
		kit.AnchoredPopover(c, "composer-wt-repos-menu-"+blockID, reposBtn, &ps.ReposMenuOpen, 280, surf, func() {
			ui.Text(c, tx.WtReposMenuTitle()).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).Padding(2, 6)
			if len(proj.TrackedRepos) > 8 {
				sBox := ui.Row(c).FillWidth().Padding(4, 8).Radius(7).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder)
				sBox.Children(func() {
					ui.TextInputBase(c.Key("wt-repos-search-"+blockID), &ps.ReposQuery).
						FillWidth().FontSize(12).TextColor(p.Text).
						Placeholder(tx.WtReposSearchPlaceholder()).PlaceholderColor(tones.Tertiary).
						Label(tx.WtReposSearchPlaceholder())
				})
			}
			ql := strings.ToLower(strings.TrimSpace(ps.ReposQuery))
			for _, repoPath := range proj.TrackedRepos {
				rp := repoPath
				name := filepath.Base(rp)
				if ql != "" && !strings.Contains(strings.ToLower(name), ql) && !strings.Contains(strings.ToLower(rp), ql) {
					continue
				}
				checked := selSet[rp]
				row := ui.ButtonBase(c.Key("wt-repo-opt-"+blockID+"-"+name)).
					FillWidth().Padding(5, 8).Radius(6).Gap(8).AlignItems(ui.Center).
					Label(name).AccessSelected(checked)
				if row.Hovered() {
					row.Background(surf.RowHover)
				}
				row.Children(func() {
					chk := ui.Box(c).Size(14, 14).Radius(4).Center().Shrink(0)
					if checked {
						chk.Background(p.Accent).Children(func() { kit.CheckIcon.StandardView(c, p.AccentOnSolid) })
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
						return
					}
					ps.SelectedRepos = next
					ctrl.host.SetSelectedRepos(proj.ID, append([]string(nil), next...))
				})
			}
		})
	}
}

// RenderRepoSwitcher draws repository selector chips for multi-repo worktree sessions.
func (ctrl *Controller) RenderRepoSwitcher(c *ui.Context, vc PopoverCtrlArgs) {
	p, tones, surf, tx, blockID, ps, repoPaths :=
		vc.Palette, vc.Tones, vc.Surface, vc.Tx, vc.BlockID, vc.Picker, vc.RepoPaths
	if ps == nil || blockID == "" || len(repoPaths) < 2 {
		return
	}
	if ps.ActiveRepoPath == "" {
		ps.ActiveRepoPath = repoPaths[0]
	}
	ui.Row(c.Key("wt-repo-switcher-" + blockID)).Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
		ui.Text(c, tx.WtRepoSwitcherLabel()).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).Padding(0, 4, 0, 0)
		for _, rp := range repoPaths {
			target := rp
			name := filepath.Base(target)
			sel := ps.ActiveRepoPath == target
			btn := ui.ButtonBase(c.Key("wt-repo-sw-"+blockID+"-"+name)).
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
				ps.ActiveRepoPath = target
			})
		}
	})
}

// RenderSetupCard draws the multi-stage worktree provisioning progress card.
func (ctrl *Controller) RenderSetupCard(c *ui.Context, args SetupCardArgs) {
	if ctrl == nil {
		return
	}
	p, tones, surf, tx, blockID, ps, sess, snap :=
		args.Palette, args.Tones, args.Surface, args.Tx, args.BlockID, args.Picker, args.Session, args.Snap
	if snap == nil {
		return
	}
	elapsed := FormatElapsed(snap.StartedAtMs, snap.EndedAtMs, c.Now())
	setupTermID := ""
	scriptName := ""
	if snap.SetupScript != nil {
		setupTermID = strings.TrimSpace(snap.SetupScript.TerminalID)
		scriptName = strings.TrimSpace(snap.SetupScript.Name)
	}
	running := snap.Phase == agentproto.WorktreeSetupPhaseRunning
	failed := snap.Phase == agentproto.WorktreeSetupPhaseFailed
	done := snap.Phase == agentproto.WorktreeSetupPhaseDone
	detailsOpen := ps != nil && ps.SetupDetailsOpen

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
					ui.Text(c, v).Font(ctrl.host.MonoFontFamily()).FontSize(11.5).TextColor(tones.Tertiary).Grow(1).SingleLine().Ellipsis("…")
				})
			}
			addKV(tx.WtSetupDetailBranch(), br)
			addKV(tx.WtSetupDetailBase(), snap.BaseRef)
			addKV(tx.WtSetupDetailPath(), pathfmt.ShortenHomeInText(wtPath))
			if snap.SetupScript != nil {
				addKV(tx.WtSetupDetailScript(), snap.SetupScript.Command)
			}
		})
	}

	ui.Column(c.Key("wt-setup-card-"+sess.ID)).FillWidth().Padding(4, 2).Gap(5).Children(func() {
		ctrl.renderSetupTimelineBody(c, args, elapsed, scriptName)

		ui.Row(c).FillWidth().Padding(0, 0, 0, 15).Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
			detLabel := tx.WtSetupActionDetails()
			if detailsOpen {
				detLabel = tx.WtSetupActionHideDetails()
			}
			renderGhostLink("wt-setup-done-det-"+sess.ID, detLabel, false, func() {
				if ps != nil {
					ps.SetupDetailsOpen = !ps.SetupDetailsOpen
				}
			})
			if setupTermID != "" {
				termKey := "wt-setup-term-" + sess.ID
				if done {
					termKey = "wt-setup-done-term-" + sess.ID
				}
				renderGhostLink(termKey, tx.WtSetupActionOpenTerminal(), false, func() {
					ctrl.OpenSetupTerminal(setupTermID)
				})
			}
			if failed {
				renderGhostLink("wt-setup-retry-"+sess.ID, tx.WtSetupActionRetry(), false, func() {
					ctrl.RetrySetup(sess.ID)
				})
				renderGhostLink("wt-setup-continue-"+sess.ID, tx.WtSetupActionStartAnyway(), false, func() {
					ctrl.ContinueSetup(sess.ID)
				})
			}
			if running || failed {
				renderGhostLink("wt-setup-local-"+sess.ID, tx.WtSetupActionWorkLocally(), false, func() {
					ctrl.WorkLocallyFromSetup(sess.ID)
				})
				if snap.Cancellable || failed {
					renderGhostLink("wt-setup-cancel-"+sess.ID, tx.WtSetupActionCancel(), true, func() {
						ctrl.CancelSetup(blockID, sess.ID)
					})
				}
			}
		})

		renderDetailsDL()
	})
}

func (ctrl *Controller) renderSetupTimelineBody(c *ui.Context, args SetupCardArgs, elapsed, scriptName string) {
	p, tones, tx, sess, snap := args.Palette, args.Tones, args.Tx, args.Session, args.Snap
	running := snap.Phase == agentproto.WorktreeSetupPhaseRunning
	failed := snap.Phase == agentproto.WorktreeSetupPhaseFailed
	done := snap.Phase == agentproto.WorktreeSetupPhaseDone
	if done {
		br := strings.TrimSpace(snap.Branch)
		if br == "" {
			br = strings.TrimSpace(sess.Branch)
		}
		summary := tx.WtSetupDoneSummaryFmt(br, elapsed)
		ui.Row(c.Key("wt-setup-done-bar-" + sess.ID)).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			kit.CheckIcon.StandardView(c, tones.Tertiary).Shrink(0)
			ui.Text(c, summary).FontSize(13).TextColor(tones.Secondary).Grow(1).SingleLine().Ellipsis("…")
		})
		return
	}
	headerTitle := tx.WtSetupTitlePreparing()
	headerColor := tones.Secondary
	if failed {
		headerTitle = tx.WtSetupTitleFailed()
		headerColor = p.Danger
	} else if snap.Phase == agentproto.WorktreeSetupPhaseCancelled {
		headerTitle = tx.WtSetupTitleCancelled()
		headerColor = tones.Tertiary
	}
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, headerTitle).FontSize(13).FontWeight(500).TextColor(headerColor).Grow(1).SingleLine()
		ui.Text(c, elapsed).Font(ctrl.host.MonoFontFamily()).FontSize(11.5).TextColor(tones.Tertiary).SingleLine()
	})

	ui.Column(c).FillWidth().Gap(3).Children(func() {
		for _, st := range snap.Stages {
			stage := st
			isPending := stage.Status == agentproto.WorktreeSetupStatusPending
			isSkipped := stage.Status == agentproto.WorktreeSetupStatusSkipped
			stageLabel := SetupStageLabel(tx, stage.ID)
			if stage.ID == agentproto.WorktreeSetupStageSetupScript && scriptName != "" {
				stageLabel = scriptName
			}
			labelCol := tones.Secondary
			if stage.Status == agentproto.WorktreeSetupStatusFailed {
				labelCol = p.Danger
			} else if isPending {
				labelCol = tones.Tertiary.Alpha(0.45)
			} else if stage.Status == agentproto.WorktreeSetupStatusRunning {
				labelCol = p.Text
			}

			ui.Row(c.Key("wt-stage-" + sess.ID + "-" + stage.ID)).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(14, 14).Center().Shrink(0).Children(func() {
					switch stage.Status {
					case agentproto.WorktreeSetupStatusDone:
						kit.CheckIcon.StandardView(c, tones.Tertiary)
					case agentproto.WorktreeSetupStatusFailed:
						kit.StatusErrorIcon.StandardView(c, p.Danger)
					case agentproto.WorktreeSetupStatusRunning:
						ui.Box(c).Size(6, 6).Radius(3).Background(p.Accent)
					case agentproto.WorktreeSetupStatusSkipped:
						ui.Box(c).Size(6, 1.5).Radius(1).Background(tones.Tertiary.Alpha(0.5))
					default:
						ui.Box(c).Size(5, 5).Radius(3).Border(1, tones.Tertiary.Alpha(0.35))
					}
				})
				ui.Text(c, stageLabel).FontSize(12.5).TextColor(labelCol).Grow(1).SingleLine().Ellipsis("…")
				if stage.ID == agentproto.WorktreeSetupStageCheckout && stage.Status == agentproto.WorktreeSetupStatusRunning && stage.Percent != nil && *stage.Percent > 0 {
					ui.Text(c, tx.WtSetupPercentFmt(strconv.Itoa(*stage.Percent))).
						Font(ctrl.host.MonoFontFamily()).FontSize(11.5).TextColor(tones.Tertiary).SingleLine()
				} else if stage.Detail != "" {
					ui.Text(c, stage.Detail).FontSize(11.5).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
				}
				if !isPending && !isSkipped && stage.StartedAtMs > 0 {
					endMs := stage.EndedAtMs
					if endMs <= 0 && !running {
						endMs = snap.EndedAtMs
					}
					ui.Text(c, FormatElapsed(stage.StartedAtMs, endMs, c.Now())).
						Font(ctrl.host.MonoFontFamily()).FontSize(11.5).TextColor(tones.Tertiary).SingleLine()
				}
			})

			if stage.ID == agentproto.WorktreeSetupStageSetupScript && len(stage.Tail) > 0 &&
				(stage.Status == agentproto.WorktreeSetupStatusFailed || stage.Status == agentproto.WorktreeSetupStatusRunning) {
				tailBorder := tones.CardBorder
				tailText := tones.Secondary
				if stage.Status == agentproto.WorktreeSetupStatusFailed {
					tailBorder = p.Danger.Alpha(0.28)
					tailText = p.Danger
				}
				ui.Column(c.Key("wt-setup-tail-"+sess.ID)).FillWidth().Margin(2, 0, 2, 22).
					Padding(6, 10).Radius(7).Gap(2).Background(p.SurfaceSubtle).Border(0.5, tailBorder).
					Children(func() {
						for i, line := range stage.Tail {
							ui.Text(c.Key(fmt.Sprintf("wt-tail-%s-%d", sess.ID, i)), line).
								Font(ctrl.host.MonoFontFamily()).FontSize(11.5).TextColor(tailText).SingleLine().Ellipsis("…")
						}
					})
			}
		}
	})

	if snap.Error != "" {
		ui.Text(c, pathfmt.ShortenHomeInText(snap.Error)).FontSize(12).TextColor(p.Danger).Padding(2, 0, 0, 22).Selectable()
	}
}

// OpenSetupTerminal focuses or opens the terminal attached to a worktree setup script.
func (ctrl *Controller) OpenSetupTerminal(terminalID string) {
	if ctrl == nil {
		return
	}
	tid := strings.TrimSpace(terminalID)
	if tid == "" {
		return
	}
	if ds := ctrl.host.DraftState(); ds != nil && ds.ActionHooks != nil && ds.ActionHooks.OnOpenTerminal != nil {
		ds.ActionHooks.OnOpenTerminal(tid)
		return
	}
	ctrl.host.ActivateOrOpenTerminalByID(tid)
}

// CancelSetup cancels active worktree provisioning and restores the draft prompt if returned.
func (ctrl *Controller) CancelSetup(blockID, sessionID string) {
	if ctrl == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	if ds := ctrl.host.DraftState(); ds != nil && ds.ActionHooks != nil && ds.ActionHooks.OnCancel != nil {
		ds.ActionHooks.OnCancel(sid)
		return
	}
	serverID, rawSID := ctrl.host.SplitServerEntityID(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var res agentproto.CancelWorktreeSetupResult
		err := ctrl.host.CallAgentRPCWithGeneration(ctx, serverID, "agent.worktree.setup.cancel", map[string]any{
			"session_id": rawSID,
		}, &res)
		ctrl.host.RunOnMain(func() {
			if err != nil {
				ctrl.host.QueueErrorToast(err)
				return
			}
			ctrl.SetSetupSnapshot(sid, nil)
			ctrl.host.RestoreSetupDraft(blockID, res.RestoredPrompt, res.RestoredAttachments)
			ctrl.host.InvalidateAllWindows()
		})
	}()
}

// WorkLocallyFromSetup abandons worktree setup and continues directly in the local repository.
func (ctrl *Controller) WorkLocallyFromSetup(sessionID string) {
	if ctrl == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	if ds := ctrl.host.DraftState(); ds != nil && ds.ActionHooks != nil && ds.ActionHooks.OnWorkLocally != nil {
		ds.ActionHooks.OnWorkLocally(sid)
		return
	}
	serverID, rawSID := ctrl.host.SplitServerEntityID(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		err := ctrl.host.CallAgentRPCWithGeneration(ctx, serverID, "agent.worktree.setup.work_locally", map[string]any{
			"session_id": rawSID,
		}, nil)
		ctrl.host.RunOnMain(func() {
			if err != nil {
				ctrl.host.QueueErrorToast(err)
				return
			}
			ctrl.SetSetupSnapshot(sid, nil)
			ctrl.host.InvalidateAllWindows()
		})
	}()
}

// RetrySetup retries a failed worktree setup pipeline.
func (ctrl *Controller) RetrySetup(sessionID string) {
	if ctrl == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	if ds := ctrl.host.DraftState(); ds != nil && ds.ActionHooks != nil && ds.ActionHooks.OnRetry != nil {
		ds.ActionHooks.OnRetry(sid)
		return
	}
	serverID, rawSID := ctrl.host.SplitServerEntityID(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err := ctrl.host.CallAgentRPCWithGeneration(ctx, serverID, "agent.worktree.setup.retry", map[string]any{
			"session_id": rawSID,
		}, nil)
		ctrl.host.RunOnMain(func() {
			if err != nil {
				ctrl.host.QueueErrorToast(err)
			}
			ctrl.host.InvalidateAllWindows()
		})
	}()
}

// ContinueSetup proceeds with session launch after a non-fatal setup script failure.
func (ctrl *Controller) ContinueSetup(sessionID string) {
	if ctrl == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	if ds := ctrl.host.DraftState(); ds != nil && ds.ActionHooks != nil && ds.ActionHooks.OnContinue != nil {
		ds.ActionHooks.OnContinue(sid)
		return
	}
	serverID, rawSID := ctrl.host.SplitServerEntityID(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err := ctrl.host.CallAgentRPCWithGeneration(ctx, serverID, "agent.worktree.setup.continue", map[string]any{
			"session_id": rawSID,
		}, nil)
		ctrl.host.RunOnMain(func() {
			if err != nil {
				ctrl.host.QueueErrorToast(err)
			}
			ctrl.host.InvalidateAllWindows()
		})
	}()
}

// FetchSettingsForServer loads worktree settings from serverID into DraftState.
func (ctrl *Controller) FetchSettingsForServer(serverID string, onDone func(agentproto.WorktreeSettings, error)) {
	if ctrl == nil {
		return
	}
	localID := ctrl.host.LocalServerID()
	target := strings.TrimSpace(serverID)
	if target == "" {
		target = localID
	}
	if ctrl.host.BeginSettingsFetch() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out agentproto.WorktreeSettings
		err := ctrl.host.CallAgentRPCWithGeneration(ctx, target, "worktree.settings.get", nil, &out)
		ctrl.host.RunOnMain(func() {
			ctrl.host.EndSettingsFetch()
			if err == nil {
				cp := out
				ds := ctrl.host.DraftState()
				if ds.SettingsByServer == nil {
					ds.SettingsByServer = make(map[string]*agentproto.WorktreeSettings)
				}
				ds.SettingsByServer[target] = &cp
				if target == localID {
					localCopy := cp
					ds.Settings = &localCopy
				}
				ctrl.host.SyncHydratedWorktreeDraft(target, cp)
			}
			if onDone != nil {
				onDone(out, err)
			}
			ctrl.host.InvalidateAllWindows()
		})
	}()
}

// UpdateSettingsForServer persists updated worktree settings to serverID.
func (ctrl *Controller) UpdateSettingsForServer(serverID string, next agentproto.WorktreeSettings, onDone func(agentproto.WorktreeSettings, error)) {
	if ctrl == nil {
		return
	}
	localID := ctrl.host.LocalServerID()
	target := strings.TrimSpace(serverID)
	if target == "" {
		target = localID
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out agentproto.WorktreeSettings
		err := ctrl.host.CallAgentRPCWithGeneration(ctx, target, "worktree.settings.update", map[string]any{
			"settings": next,
		}, &out)
		ctrl.host.RunOnMain(func() {
			if err == nil {
				cp := out
				ds := ctrl.host.DraftState()
				if ds.SettingsByServer == nil {
					ds.SettingsByServer = make(map[string]*agentproto.WorktreeSettings)
				}
				ds.SettingsByServer[target] = &cp
				if target == localID {
					localCopy := cp
					ds.Settings = &localCopy
				}
			}
			if onDone != nil {
				onDone(out, err)
			}
			ctrl.host.InvalidateAllWindows()
		})
	}()
}
