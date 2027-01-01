package worktree

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// RenderComposerReposControl draws the multi-repo worktree selection chip and popover.
func (ctrl *Controller) RenderComposerReposControl(vc PopoverCtrlArgs) {
	if ctrl == nil {
		return
	}
	p := vc.Palette
	tones := vc.Tones
	surf := vc.Surface
	tx := vc.Tx
	blockID := vc.BlockID
	ps := vc.Picker
	proj := vc.Project
	isGitContainer := live.Of(vc.IsGitContainer)
	metaCtrlH := live.Of(vc.MetaCtrlH)
	if ps == nil || blockID == "" || len(proj.TrackedRepos) < 2 {
		return
	}
	live.Show(func() bool { return ps.Mode == agentproto.WorkspaceStrategyWorktree }, func() {

		live.Sync(func() {
			if len(ps.SelectedRepos) == 0 {
				if remembered := ctrl.host.SelectedRepos(proj.ID); len(remembered) > 0 {
					ps.SelectedRepos = append([]string(nil), remembered...)
				} else {
					ps.SelectedRepos = append([]string(nil), proj.TrackedRepos...)
				}
			}
		})

		selSet := live.Of(func() map[string]bool {
			selSet := make(map[string]bool, len(ps.SelectedRepos))
			for _, r := range ps.SelectedRepos {
				selSet[r] = true
			}
			return selSet
		})

		chipLabel := live.Of(func() string {
			if len(ps.SelectedRepos) < len(proj.TrackedRepos) {
				return tx.WtReposLabelFmt(strconv.Itoa(len(ps.SelectedRepos)))
			}
			return tx.WtReposAllSelected()
		})

		var reposBtn ui.Element
		ui.Row().Key("composer-wt-repos-wrap-"+blockID).Style(s.Gap(6), s.Align(s.Center)).Children(func() {
			reposBtn = ui.ButtonBase().Key("composer-wt-repos-btn-"+blockID).
				Style(s.Height(metaCtrlH), s.Padding(0, 8), s.Radius(6), s.Gap(4), s.Align(s.Center)).
				Label(chipLabel).AccessSelected(live.Of(func() bool { return ps.ReposMenuOpen }))
			reposBtn.Style(s.When(live.Of(func() bool { return ps.ReposMenuOpen }), s.Background(surf.RowSelected)))
			reposBtn.Style(s.When(live.Of(func() bool { return !ps.ReposMenuOpen }), s.Background(surf.SegmentTrackBg)))
			reposBtn.Style(s.When(live.Of(func() bool { return !ps.ReposMenuOpen }), s.Hover(s.Background(surf.RowHover))))
			reposBtn.Children(func() {
				ui.Text(chipLabel).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Text), s.SingleLine(true))
			})
			reposBtn.OnClick(func() {
				ps.ReposMenuOpen = !ps.ReposMenuOpen
				if ps.ReposMenuOpen {
					ps.BaseMenuOpen = false
				}
			})

			live.Show(func() bool { return !isGitContainer() }, func() {
				baseBox := ui.Row().Key("composer-wt-container-base-"+blockID).
					Style(s.Height(metaCtrlH), s.Width(150), s.Padding(0, 8), s.Radius(6), s.Align(s.Center), s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(surf.PopoverBorder))
				baseBox.Children(func() {
					kit.AsTyped(ui.TextInputBase(live.Field(func() *string { return &ps.BaseBranch }))).
						Placeholder(tx.WtReposBaseInputPlaceholder()).Key("composer-wt-container-base-in-"+blockID).
						Style(s.Width(s.Fill), s.FontSize(kit.FontLabel), s.TextColor(p.Text), s.PlaceholderColor(tones.Tertiary)).
						Label(tx.WtReposBaseInputPlaceholder())
				})
			})
		})

		kit.AnchoredPopover("composer-wt-repos-menu-"+blockID, reposBtn, live.Field(func() *bool { return &ps.ReposMenuOpen }), 280, surf, func() {
			live.View(func() {
				ui.Text(tx.WtReposMenuTitle()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(tones.Tertiary), s.Padding(2, 6))
				if len(proj.TrackedRepos) > 8 {
					sBox := ui.Row().Style(s.Width(s.Fill), s.Padding(4, 8), s.Radius(7), s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(surf.PopoverBorder))
					sBox.Children(func() {
						ui.TextInputBase(live.Field(func() *string { return &ps.ReposQuery })).
							Placeholder(tx.WtReposSearchPlaceholder()).Key("wt-repos-search-"+blockID).
							Style(s.Width(s.Fill), s.FontSize(kit.FontLabel), s.TextColor(p.Text), s.PlaceholderColor(tones.Tertiary)).
							Label(tx.WtReposSearchPlaceholder())
					})
				}
				ql := live.Of(func() string { return strings.ToLower(strings.TrimSpace(ps.ReposQuery)) })
				for _, repoPath := range proj.TrackedRepos {
					rp := repoPath
					name := kit.RemotePathBase(rp)
					if live.Read(func() bool {
						return ql() != "" && !strings.Contains(strings.ToLower(name), ql()) && !strings.Contains(strings.ToLower(rp), ql())
					}) {
						continue
					}
					checked := live.Of(func() bool { return selSet()[rp] })
					row := ui.ButtonBase().Key("wt-repo-opt-"+blockID+"-"+name).
						Style(s.Width(s.Fill), s.Padding(5, 8), s.Radius(6), s.Gap(8), s.Align(s.Center)).
						Label(name).AccessSelected(checked)
					row.Style(s.Hover(s.Background(surf.RowHover)))
					row.Children(func() {
						chk := ui.Box().Style(s.Width(14), s.Height(14), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
						if live.Read(checked) {
							chk.Style(s.Background(p.Accent)).Children(func() { kit.CheckIcon.StandardView(p.AccentOnSolid) })
						} else {
							chk.Style(s.BorderWidth(1), s.BorderColor(surf.PopoverBorder))
						}
						ui.Text(name).Style(s.FontSize(kit.FontBody), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true), s.Ellipsis("…"))
					})
					row.OnClick(func() {
						next := make([]string, 0, len(proj.TrackedRepos))
						for _, cand := range proj.TrackedRepos {
							if cand == rp {
								if !checked() {
									next = append(next, cand)
								}
							} else if selSet()[cand] {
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
		})
	})
}

// RenderRepoSwitcher draws repository selector chips for multi-repo worktree sessions.
func (ctrl *Controller) RenderRepoSwitcher(vc PopoverCtrlArgs) {
	p, tones, surf, tx, blockID, ps, repoPaths :=
		vc.Palette, vc.Tones, vc.Surface, vc.Tx, vc.BlockID, vc.Picker, vc.RepoPaths
	if ps == nil || blockID == "" || len(repoPaths) < 2 {
		return
	}
	live.Sync(func() {
		if ps.ActiveRepoPath == "" {
			ps.ActiveRepoPath = repoPaths[0]
		}
	})
	ui.Row().Key("wt-repo-switcher-"+blockID).Style(s.Gap(4), s.Align(s.Center), s.Wrap(true)).Children(func() {
		ui.Text(tx.WtRepoSwitcherLabel()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(tones.Tertiary), s.Padding(0, 4, 0, 0))
		for _, rp := range repoPaths {
			target := rp
			name := kit.RemotePathBase(target)
			sel := live.Of(func() bool { return ps.ActiveRepoPath == target })
			btn := ui.ButtonBase().Key("wt-repo-sw-"+blockID+"-"+name).
				Style(s.Height(24), s.Padding(0, 8), s.Radius(6), s.Align(s.Center)).
				Label(name).AccessSelected(sel)
			btn.Style(s.When(sel, s.Background(p.AccentContainer), s.BorderWidth(1), s.BorderColor(p.Accent)))
			btn.Style(s.When(live.Of(func() bool { return !sel() }), s.Background(surf.SegmentTrackBg)))
			btn.Style(s.When(live.Of(func() bool { return !sel() }), s.Hover(s.Background(surf.RowHover))))
			fg := live.Of(func() s.Color {
				if sel() {
					return p.Accent
				}
				return tones.Secondary
			})
			btn.Children(func() {
				ui.Text(name).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(fg), s.SingleLine(true))
			})
			btn.OnClick(func() {
				ps.ActiveRepoPath = target
			})
		}
	})
}

// RenderSetupCard draws the multi-stage worktree provisioning progress card.
func (ctrl *Controller) RenderSetupCard(args SetupCardArgs) {
	if ctrl == nil {
		return
	}
	p := args.Palette
	tones := args.Tones
	surf := args.Surface
	tx := args.Tx
	blockID := args.BlockID
	ps := live.Of(args.Picker)
	sess := live.Of(args.Session)
	snap := live.Of(args.Snap)
	live.Show(func() bool { return snap() != nil }, func() {
		setupTermID := live.Of(func() string {
			if snap().SetupScript != nil {
				return strings.TrimSpace(snap().SetupScript.TerminalID)
			}
			return ""
		})
		running := live.Of(func() bool { return snap().Phase == agentproto.WorktreeSetupPhaseRunning })
		failed := live.Of(func() bool { return snap().Phase == agentproto.WorktreeSetupPhaseFailed })
		done := live.Of(func() bool { return snap().Phase == agentproto.WorktreeSetupPhaseDone })
		detailsOpen := live.Of(func() bool { return ps() != nil && ps().SetupDetailsOpen })

		renderGhostLink := func(key, label string, danger bool, onClick func()) {
			btn := ui.ButtonBase().Key(key).Style(s.Padding(3, 7), s.Radius(6), s.Gap(4), s.Align(s.Center)).Label(label)
			btnOver := kit.Over(btn)
			btn.Style(s.Hover(s.Background(surf.RowHover)))
			btn.Style(s.Pressed(s.Background(p.Pressed)))
			fg := live.Of(func() s.Color {
				switch {
				case danger:
					return p.Danger.Alpha(0.85)
				case btnOver():
					return p.Text
				}
				return tones.Tertiary
			})
			btn.Children(func() {
				ui.Text(label).Style(s.FontSize(kit.FontLabel), s.TextColor(fg), s.SingleLine(true))
			})
			btn.OnClick(onClick)
		}

		renderDetailsDL := func() {
			live.Show(detailsOpen, func() {
				br := live.Of(func() string {
					br := strings.TrimSpace(snap().Branch)
					if br == "" {
						br = strings.TrimSpace(sess().Branch)
					}
					return br
				})
				wtPath := live.Of(func() string {
					wtPath := strings.TrimSpace(snap().WorktreePath)
					if wtPath == "" {
						wtPath = strings.TrimSpace(sess().WorktreePath)
					}
					return wtPath
				})
				ui.Column().Key("wt-setup-details-dl-"+sess().ID).Style(s.Width(s.Fill), s.Padding(4, 0, 2, 22), s.Gap(3)).Children(func() {
					addKV := func(k, v string) {
						if strings.TrimSpace(v) == "" {
							return
						}
						ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
							ui.Text(k).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary), s.Width(48), s.SingleLine(true))
							ui.Text(v).Style(live.Style(func() s.Attr { return s.Font(ctrl.host.MonoFontFamily()) }), s.FontSize(kit.FontLabel), s.TextColor(tones.Tertiary), s.Grow(1), s.SingleLine(true), s.Ellipsis("…"))
						})
					}
					live.View(func() {
						addKV(tx.WtSetupDetailBranch(), live.Read(br))
						addKV(tx.WtSetupDetailBase(), live.Read(func() string { return snap().BaseRef }))
						addKV(tx.WtSetupDetailPath(), live.Read(func() string { return pathfmt.ShortenHomeInText(wtPath()) }))
					})
					live.Show(func() bool { return snap().SetupScript != nil }, func() {
						live.View(func() {
							addKV(tx.WtSetupDetailScript(), live.Read(func() string { return snap().SetupScript.Command }))
						})
					})
				})
			})
		}

		ui.Column().Key("wt-setup-card-"+sess().ID).Style(s.Width(s.Fill), s.Padding(4, 2), s.Gap(5)).Children(func() {
			ctrl.renderSetupTimelineBody(args)

			ui.Row().Style(s.Width(s.Fill), s.Padding(0, 0, 0, 15), s.Gap(4), s.Align(s.Center), s.Wrap(true)).Children(func() {
				detLabel := live.Of(func() string {
					if detailsOpen() {
						return tx.WtSetupActionHideDetails()
					}
					return tx.WtSetupActionDetails()
				})
				live.View(func() {
					renderGhostLink(live.Read(func() string { return "wt-setup-done-det-" + sess().ID }), live.Read(detLabel), false, func() {
						if ps() != nil {
							ps().SetupDetailsOpen = !ps().SetupDetailsOpen
						}
					})
				})
				live.Show(func() bool { return setupTermID() != "" }, func() {
					termKey := live.Of(func() string {
						if done() {
							return "wt-setup-done-term-" + sess().ID
						}
						return "wt-setup-term-" + sess().ID
					})
					live.View(func() {
						renderGhostLink(live.Read(termKey), tx.WtSetupActionOpenTerminal(), false, func() {
							ctrl.OpenSetupTerminal(setupTermID())
						})
					})
				})
				live.Show(failed, func() {
					live.View(func() {
						renderGhostLink(live.Read(func() string { return "wt-setup-retry-" + sess().ID }), tx.WtSetupActionRetry(), false, func() {
							ctrl.RetrySetup(sess().ID)
						})
						renderGhostLink(live.Read(func() string { return "wt-setup-continue-" + sess().ID }), tx.WtSetupActionStartAnyway(), false, func() {
							ctrl.ContinueSetup(sess().ID)
						})
					})
				})
				live.Show(func() bool { return running() || failed() }, func() {
					live.View(func() {
						renderGhostLink(live.Read(func() string { return "wt-setup-local-" + sess().ID }), tx.WtSetupActionWorkLocally(), false, func() {
							ctrl.WorkLocallyFromSetup(sess().ID)
						})
					})
					live.Show(func() bool { return snap().Cancellable || failed() }, func() {
						live.View(func() {
							renderGhostLink(live.Read(func() string { return "wt-setup-cancel-" + sess().ID }), tx.WtSetupActionCancel(), true, func() {
								ctrl.CancelSetup(blockID, sess().ID)
							})
						})
					})
				})
			})

			renderDetailsDL()
		})
	})
}

func (ctrl *Controller) renderSetupTimelineBody(args SetupCardArgs) {
	p := args.Palette
	tones := args.Tones
	tx := args.Tx
	sess := live.Of(args.Session)
	snap := live.Of(args.Snap)
	running := live.Of(func() bool { return snap().Phase == agentproto.WorktreeSetupPhaseRunning })
	failed := live.Of(func() bool { return snap().Phase == agentproto.WorktreeSetupPhaseFailed })
	done := live.Of(func() bool { return snap().Phase == agentproto.WorktreeSetupPhaseDone })
	now := live.Every(time.Second, running)
	elapsed := live.Of(func() string { return FormatElapsed(snap().StartedAtMs, snap().EndedAtMs, now()) })
	scriptName := live.Of(func() string {
		if snap().SetupScript != nil {
			return strings.TrimSpace(snap().SetupScript.Name)
		}
		return ""
	})
	live.Show(done, func() {
		br := live.Of(func() string {
			br := strings.TrimSpace(snap().Branch)
			if br == "" {
				br = strings.TrimSpace(sess().Branch)
			}
			return br
		})
		summary := live.Of(func() string { return tx.WtSetupDoneSummaryFmt(br(), elapsed()) })
		ui.Row().Key("wt-setup-done-bar-"+sess().ID).Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			kit.CheckIcon.StandardView(tones.Tertiary).Style(s.NoShrink(true))
			ui.Text(summary).Style(s.FontSize(kit.FontBody), s.TextColor(tones.Secondary), s.Grow(1), s.SingleLine(true), s.Ellipsis("…"))
		})
	}, func() {
		headerTitle := live.Of(func() string {
			switch {
			case failed():
				return tx.WtSetupTitleFailed()
			case snap().Phase == agentproto.WorktreeSetupPhaseCancelled:
				return tx.WtSetupTitleCancelled()
			}
			return tx.WtSetupTitlePreparing()
		})
		headerColor := live.Of(func() s.Color {
			switch {
			case failed():
				return p.Danger
			case snap().Phase == agentproto.WorktreeSetupPhaseCancelled:
				return tones.Tertiary
			}
			return tones.Secondary
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(headerTitle).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(headerColor), s.Grow(1), s.SingleLine(true))
			ui.Text(elapsed).Style(live.Style(func() s.Attr { return s.Font(ctrl.host.MonoFontFamily()) }), s.FontSize(kit.FontLabel), s.TextColor(tones.Tertiary), s.SingleLine(true))
		})

		ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
			live.View(func() {
				for _, st := range live.Read(func() []agentproto.WorktreeSetupStage { return snap().Stages }) {
					stage := st
					isPending := stage.Status == agentproto.WorktreeSetupStatusPending
					isSkipped := stage.Status == agentproto.WorktreeSetupStatusSkipped
					stageLabel := live.Of(func() string {
						if stage.ID == agentproto.WorktreeSetupStageSetupScript && scriptName() != "" {
							return scriptName()
						}
						return SetupStageLabel(tx, stage.ID)
					})
					labelCol := tones.Secondary
					if stage.Status == agentproto.WorktreeSetupStatusFailed {
						labelCol = p.Danger
					} else if isPending {
						labelCol = tones.Tertiary.Alpha(0.45)
					} else if stage.Status == agentproto.WorktreeSetupStatusRunning {
						labelCol = p.Text
					}

					ui.Row().Key("wt-stage-"+sess().ID+"-"+stage.ID).Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Box().Style(s.Width(14), s.Height(14), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
							switch stage.Status {
							case agentproto.WorktreeSetupStatusDone:
								kit.CheckIcon.StandardView(tones.Tertiary)
							case agentproto.WorktreeSetupStatusFailed:
								kit.StatusErrorIcon.StandardView(p.Danger)
							case agentproto.WorktreeSetupStatusRunning:
								kit.RenderStatusDot(6, p.Accent)
							case agentproto.WorktreeSetupStatusSkipped:
								ui.Box().Style(s.Width(6), s.Height(1.5), s.Radius(1), s.Background(tones.Tertiary.Alpha(0.5)))
							default:
								kit.RenderStatusDot(6, tones.Tertiary.Alpha(0.35))
							}
						})
						ui.Text(stageLabel).Style(s.FontSize(kit.FontBody), s.TextColor(labelCol), s.Grow(1), s.SingleLine(true), s.Ellipsis("…"))
						if stage.ID == agentproto.WorktreeSetupStageCheckout && stage.Status == agentproto.WorktreeSetupStatusRunning && stage.Percent != nil && *stage.Percent > 0 {
							ui.Text(tx.WtSetupPercentFmt(strconv.Itoa(*stage.Percent))).
								Style(live.Style(func() s.Attr { return s.Font(ctrl.host.MonoFontFamily()) }), s.FontSize(kit.FontLabel), s.TextColor(tones.Tertiary), s.SingleLine(true))
						} else if stage.Detail != "" {
							ui.Text(stage.Detail).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Tertiary), s.SingleLine(true), s.Ellipsis("…"))
						}
						if !isPending && !isSkipped && stage.StartedAtMs > 0 {
							endMs := live.Of(func() int64 {
								endMs := stage.EndedAtMs
								if endMs <= 0 && !running() {
									endMs = snap().EndedAtMs
								}
								return endMs
							})
							ui.Text(live.Of(func() string { return FormatElapsed(stage.StartedAtMs, endMs(), now()) })).
								Style(live.Style(func() s.Attr { return s.Font(ctrl.host.MonoFontFamily()) }), s.FontSize(kit.FontLabel), s.TextColor(tones.Tertiary), s.SingleLine(true))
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
						ui.Column().Key("wt-setup-tail-"+sess().ID).Style(s.Margin(2, 0, 2, 22), s.Padding(6, 10), s.Radius(7), s.Gap(2), s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(tailBorder)).
							Children(func() {
								for i, line := range stage.Tail {
									live.View(func() {
										ui.Text(line).Key(fmt.Sprintf("wt-tail-%s-%d", sess().ID, i)).
											Style(live.Style(func() s.Attr { return s.Font(ctrl.host.MonoFontFamily()) }), s.FontSize(kit.FontLabel), s.TextColor(tailText), s.SingleLine(true), s.Ellipsis("…"))
									})
								}
							})
					}
				}
			})
		})

		if live.Read(func() bool { return snap().Error != "" }) {
			ui.Text(live.Of(func() string { return pathfmt.ShortenHomeInText(snap().Error) })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Danger), s.Padding(2, 0, 0, 22)).Selectable()
		}
	})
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
		ctx := context.Background()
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
		ctx := context.Background()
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
		ctx := context.Background()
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
		ctx := context.Background()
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
		ctx := context.Background()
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
		ctx := context.Background()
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
