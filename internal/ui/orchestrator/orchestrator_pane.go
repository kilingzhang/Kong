package orchestrator

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// RenderTopStrip renders the compact status strip at the top of an Orchestrator-enabled chat pane.
func (ctrl *Controller) RenderTopStrip(c *ui.Context, args TopStripArgs) {
	if ctrl == nil || ctrl.host == nil || args.Orc == nil || !args.Orc.Enabled {
		return
	}
	p, tx, blkID, sessID, orc := args.Palette, args.Tx, args.BlockID, args.SessionID, args.Orc
	running := IsSessionRunning(args.ViewStatus, args.SessStatus)
	phase := strings.ToLower(strings.TrimSpace(orc.Phase))
	pTone := phaseTone(p, phase)
	stripBorder := pTone.Alpha(0.32)
	badgeBg := pTone.Alpha(0.12)
	if !running {
		pTone = p.Muted
		stripBorder = p.Border
		badgeBg = p.Text.Alpha(0.06)
	}
	phaseLabel := SessionStatusLabel(tx, args.ViewStatus, args.SessStatus, args.HasItemsOrEvents, args.MessageCount, orc)

	var roleSummary string
	if running {
		activeRoleLabel := tx.SchedOrcPlannerLabel()
		activeSlot := orc.PlannerSlot
		if phase == "execute" {
			activeRoleLabel = tx.SchedOrcExecutorLabel()
			activeSlot = orc.ExecutorSlot
		}
		activeModel, activeEffort := ctrl.host.SlotProfileDetail(tx, activeSlot)
		roleSummary = activeRoleLabel + " · " + activeModel
		if activeEffort != "" {
			roleSummary += " · " + activeEffort
		}
	} else {
		plannerModel, _ := ctrl.host.SlotProfileDetail(tx, orc.PlannerSlot)
		executorModel, _ := ctrl.host.SlotProfileDetail(tx, orc.ExecutorSlot)
		roleSummary = tx.SchedOrcRoleSummaryFmt(plannerModel, executorModel)
	}

	rowH := kit.NoticeRowHeight(c)
	strip := ui.Row(c.Key("orc-top-strip-"+blkID)).FillWidth().MinHeight(rowH).
		Padding(4, 6, 4, 10).Gap(8).AlignItems(ui.Center)
	style := kit.ApplyNoticeSurface(strip, c, kit.NoticeSurfaceOpts{
		Palette:    p,
		CardBorder: stripBorder,
		BaseBg:     p.SurfaceRaised,
		Tone:       kit.NoticeToneNeutral,
		Radius:     rowH / 2,
	})
	planIcon := ctrl.host.PlanRunIcon()
	strip.Children(func() {
		ui.Row(c.Key("orc-strip-phase-"+blkID)).Padding(2, 8).Radius(10).Gap(5).Shrink(0).
			Background(badgeBg).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Background(pTone).Shrink(0)
			ui.Text(c, phaseLabel).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(pTone).SingleLine()
		})

		ui.Text(c, roleSummary).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(style.Text).
			SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

		if running && phase == "execute" {
			stepsLabel := tx.SchedOrcStepsFmt(orc.InvocationsSinceHandoff)
			ui.Box(c.Key("orc-strip-steps-"+blkID)).Padding(2, 7).Radius(10).Shrink(0).
				Background(p.Hover).Children(func() {
				ui.Text(c, stepsLabel).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine()
			})
		}

		kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
			Palette:       p,
			CardBorder:    stripBorder,
			Key:           "orc-strip-open-" + blkID,
			Label:         tx.SchedOrcOpenPaneAction(),
			Tooltip:       tx.SchedOrcPaneTitle(),
			Variant:       kit.NoticeActionNeutral,
			LeadingIcon:   &planIcon,
			DisableMotion: c.Preferences().ReduceMotion,
			OnClick: func() {
				ctrl.host.EnsureOrchestratorSplitOpen(blkID, sessID)
				c.Services().Invalidate()
			},
		})
	})
}

func (ctrl *Controller) renderDisabledCard(c *ui.Context, p kit.Palette, blkID, sessID string) {
	tx := ctrl.host.Messages()
	ui.Column(c.Key("orc-pane-off-wrap-" + blkID)).Fill().Padding(16).Children(func() {
		ui.Column(c.Key("orc-pane-off-"+blkID)).FillWidth().Padding(16).Radius(10).Gap(10).
			Background(p.SurfaceSubtle).Border(0.5, p.Border).AlignItems(ui.Start).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ctrl.host.PlanRunIcon().StandardView(c, p.Muted)
				ui.Text(c, tx.SchedOrcCapsuleLabel()).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text)
			})
			ui.Text(c, tx.SchedOrcInactiveNotice()).FontSize(kit.FontLabel).TextColor(p.Muted)
			enableBtn := ui.ButtonBase(c.Key("orc-pane-enable-"+blkID)).
				Height(28).Padding(0, 12).Radius(6).Center().Label(tx.SchedOrcEnableAction())
			if enableBtn.Pressed() {
				enableBtn.Background(p.Accent.Alpha(0.85))
			} else if enableBtn.Hovered() {
				enableBtn.Background(p.Accent.Alpha(0.92))
			} else {
				enableBtn.Background(p.Accent)
			}
			enableBtn.Children(func() {
				ui.Text(c, tx.SchedOrcEnableAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(ui.RGB(255, 255, 255)).SingleLine()
			})
			enableBtn.OnClick(func() {
				ctrl.host.TriggerOrchestratorEnable(sessID, agentproto.ProfileSlotPlanner, agentproto.ProfileSlotExecutor)
				c.Services().Invalidate()
			})
		})
	})
}

func (ctrl *Controller) renderPaneHeader(c *ui.Context, args PaneBlockArgs) {
	p, blkID, orc, st := args.Palette, args.BlockID, args.Orc, args.State
	tx := ctrl.host.Messages()
	running := IsSessionRunning(args.ViewStatus, args.SessStatus)
	completedRound := !running && HasCompletedRound(args.HasItemsOrEvents, args.MessageCount, orc)
	phase := strings.ToLower(strings.TrimSpace(orc.Phase))
	pTone := phaseTone(p, phase)
	statusBadgeBg := pTone.Alpha(0.14)
	if !running {
		pTone = p.Muted
		statusBadgeBg = p.Text.Alpha(0.06)
	}
	stageIdx := phaseStageIndex(phase)
	plannerModel, _ := ctrl.host.SlotProfileDetail(tx, orc.PlannerSlot)
	executorModel, _ := ctrl.host.SlotProfileDetail(tx, orc.ExecutorSlot)

	ui.Column(c.Key("orc-pane-header-"+blkID)).FillWidth().Padding(12, 14, 10, 14).Gap(10).Shrink(0).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Row(c).Padding(2, 8).Radius(5).Gap(5).Shrink(0).
				Background(statusBadgeBg).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(pTone).Shrink(0)
				ui.Text(c, SessionStatusLabel(tx, args.ViewStatus, args.SessStatus, args.HasItemsOrEvents, args.MessageCount, orc)).
					FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(pTone).SingleLine()
			})
			ui.Text(c, SessionStatusSummary(tx, args.ViewStatus, args.SessStatus, args.HasItemsOrEvents, args.MessageCount, orc)).
				FontSize(kit.FontLabel).TextColor(p.Text).Grow(1).MinWidth(0)
		})

		stages := []struct {
			num   string
			stage string
			role  string
			model string
		}{
			{"1", tx.SchedOrcStagePlanShort(), tx.SchedOrcPlannerLabel(), plannerModel},
			{"2", tx.SchedOrcStageExecuteShort(), tx.SchedOrcExecutorLabel(), executorModel},
			{"3", tx.SchedOrcStageReviewShort(), tx.SchedOrcPlannerLabel(), plannerModel},
		}
		ui.Row(c.Key("orc-pane-steps-rail-" + blkID)).FillWidth().Gap(6).AlignItems(ui.Stretch).Children(func() {
			for i, stg := range stages {
				isActive := running && i == stageIdx
				isDone := (running && i < stageIdx) || (completedRound && (i == 0 || strings.TrimSpace(orc.ActivePlan) != ""))
				chipBg := p.SurfaceSubtle
				chipBorder := p.Border
				badgeBg := p.Hover
				badgeFg := p.Muted
				titleFg := p.Muted
				weight := kit.WeightMedium
				if isActive {
					chipBg = pTone.Alpha(0.10)
					chipBorder = pTone.Alpha(0.48)
					badgeBg = pTone
					badgeFg = ui.RGB(255, 255, 255)
					titleFg = p.Text
					weight = kit.WeightStrong
				} else if isDone {
					chipBg = p.Success.Alpha(0.06)
					chipBorder = p.Success.Alpha(0.28)
					badgeBg = p.Success.Alpha(0.18)
					badgeFg = p.Success
					titleFg = p.Text
				}
				ui.Column(c.Key(fmt.Sprintf("orc-stage-%s-%d", blkID, i))).
					Grow(1).MinWidth(0).Padding(7, 8).Radius(8).Gap(3).
					Background(chipBg).Border(0.5, chipBorder).Children(func() {
					ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Size(15, 15).Radius(7.5).Background(badgeBg).Center().Shrink(0).Children(func() {
							ui.Text(c, stg.num).FontSize(kit.FontMicro).FontWeight(kit.WeightStrong).TextColor(badgeFg).SingleLine()
						})
						ui.Text(c, stg.stage).FontSize(kit.FontLabel).FontWeight(weight).TextColor(titleFg).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					})
					ui.Text(c, stg.role+" · "+stg.model).FontSize(kit.FontMicro).TextColor(p.Muted).SingleLine().Ellipsis("…")
				})
			}
		})

		if running && orc.ConsecutiveCmdFailures > 0 {
			ui.Box(c).Padding(3, 8).Radius(5).Background(p.Warning.Alpha(0.14)).Children(func() {
				ui.Text(c, tx.SchedOrcFailuresFmt(orc.ConsecutiveCmdFailures)).
					FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Warning).SingleLine()
			})
		}
		if running {
			if notice := HumanizeSoftGateNotice(tx, args.SoftGateNotice); notice != "" {
				ui.Row(c.Key("orc-pane-softgate-"+blkID)).FillWidth().Padding(6, 8).Radius(6).Gap(6).
					Background(p.Warning.Alpha(0.10)).Border(0.5, p.Warning.Alpha(0.32)).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(6, 6).Radius(3).Background(p.Warning).Shrink(0)
					ui.Text(c, notice).FontSize(kit.FontCaption).TextColor(p.Text).Grow(1).MinWidth(0)
				})
			}
		}

		eventsTabLabel := tx.SchedOrcEventsSection()
		if len(args.SchedulerEvents) > 0 {
			eventsTabLabel = tx.SchedOrcEventsTabCountFmt(len(args.SchedulerEvents))
		}
		tabs := []string{tx.SchedOrcPlanSection(), eventsTabLabel}
		ui.Row(c.Key("orc-pane-tabs-"+blkID)).FillWidth().Padding(2).Radius(7).Gap(2).
			Background(p.Text.Alpha(0.04)).Border(0.5, p.Border).Children(func() {
			for idx, tabLabel := range tabs {
				tabIdx := idx
				selected := st.ActiveTab == tabIdx
				btn := ui.ButtonBase(c.Key(fmt.Sprintf("orc-tab-%s-%d", blkID, tabIdx))).
					Grow(1).MinWidth(0).Height(25).Radius(5).Center().Label(tabLabel)
				fg := p.Muted
				weight := kit.WeightMedium
				if selected {
					btn.Background(p.SurfaceSubtle).Border(0.5, p.Border)
					fg = p.Text
					weight = kit.WeightStrong
				} else if btn.Hovered() {
					btn.Background(p.Hover)
					fg = p.Text
				}
				btn.Children(func() {
					ui.Text(c, tabLabel).FontSize(kit.FontLabel).FontWeight(weight).TextColor(fg).SingleLine().Ellipsis("…")
				})
				btn.OnClick(func() {
					st.ActiveTab = tabIdx
					st.Scroll.Y = 0
					c.Services().Invalidate()
				})
			}
		})
	})
}

func (ctrl *Controller) renderHandoffLog(c *ui.Context, p kit.Palette, blkID string, events []agentproto.SchedulerEventMeta) {
	tx := ctrl.host.Messages()
	if len(events) == 0 {
		ui.Box(c.Key("orc-pane-events-empty-"+blkID)).FillWidth().Padding(16).Radius(8).
			Background(p.SurfaceSubtle).Border(0.5, p.Border).Children(func() {
			ui.Text(c, tx.SchedOrcEventsEmpty()).FontSize(kit.FontLabel).TextColor(p.Muted)
		})
		return
	}
	for i := len(events) - 1; i >= 0; i-- {
		ev := events[i]
		evTone := phaseTone(p, ev.ToPhase)
		if strings.EqualFold(ev.EventKind, "soft_gate") || strings.EqualFold(ev.EventKind, "two_failure_escalation") {
			evTone = p.Warning
		}
		transition := ""
		if !strings.EqualFold(ev.EventKind, "soft_gate") && strings.TrimSpace(ev.FromPhase) != "" && strings.TrimSpace(ev.ToPhase) != "" {
			transition = ShortPhaseName(tx, ev.FromPhase) + " → " + ShortPhaseName(tx, ev.ToPhase)
		}
		evCopy := ev
		evTitle, evDetail := ResolveSchedulerEventCopy(tx, &evCopy, ev.Title, ev.Detail)
		if evTitle == "" {
			evTitle = EventKindLabel(tx, ev.EventKind)
		}
		ts := ""
		if ev.CreatedAtMs > 0 {
			ts = time.UnixMilli(ev.CreatedAtMs).Format("15:04:05")
		}
		ui.Column(c.Key(fmt.Sprintf("orc-ev-%s-%d", blkID, i))).FillWidth().Padding(9, 12).Radius(8).Gap(4).
			Background(p.SurfaceSubtle).Border(0.5, p.Border).Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(evTone).Shrink(0)
				if ctrl.host != nil {
					ctrl.host.RenderAgentMarkdown(c, AgentMarkdownOpts{
						BlockID: blkID, Source: evTitle, Tone: p.Text, ToneOverride: true,
						MaxLines: 1, Title: true, FontSize: kit.FontLabel, FontWeight: kit.WeightMedium,
					}).Grow(1).MinWidth(0)
				} else {
					ui.Text(c, agentproto.CleanSubagentResultPreview(evTitle, 0)).
						FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				}
				if transition != "" {
					ui.Box(c).Padding(1, 6).Radius(4).Background(evTone.Alpha(0.12)).Shrink(0).Children(func() {
						ui.Text(c, transition).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(evTone).SingleLine()
					})
				}
				if ts != "" {
					ui.Text(c, ts).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine().Shrink(0)
				}
			})
			if evDetail != "" {
				ui.Column(c).FillWidth().MinWidth(0).Padding(0, 0, 0, 12).Children(func() {
					if ctrl.host == nil {
						ui.Text(c, agentproto.CleanSubagentResultPreview(evDetail, 0)).
							FontSize(kit.FontLabel).TextColor(p.Muted)
					} else {
						ctrl.host.RenderAgentMarkdown(c, AgentMarkdownOpts{
							BlockID: blkID, Source: evDetail, Tone: p.Muted,
						})
					}
				})
			}
		})
	}
}

// RenderPaneBlock renders the dedicated right-hand Orchestrator split pane.
func (ctrl *Controller) RenderPaneBlock(c *ui.Context, args PaneBlockArgs) {
	if ctrl == nil || ctrl.host == nil {
		return
	}
	tx := ctrl.host.Messages()
	sessID := args.OwnerSessionID
	if sessID == "" {
		sessID = args.SessionID
	}
	if sessID == "" {
		ui.Column(c.Key("orc-pane-empty-" + args.BlockID)).Fill().Center().Padding(20).Children(func() {
			ui.Text(c, tx.SchedOrcInactiveNotice()).FontSize(kit.FontBody).TextColor(args.Palette.Muted)
		})
		return
	}

	if args.Orc == nil || !args.Orc.Enabled {
		ctrl.renderDisabledCard(c, args.Palette, args.BlockID, sessID)
		return
	}

	st := args.State
	if st == nil {
		st = &PaneUIState{}
	}

	ui.Column(c.Key("orc-pane-root-" + args.BlockID)).Fill().MinHeight(0).Children(func() {
		ctrl.renderPaneHeader(c, args)
		ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(args.Palette.Border)

		ui.Scroll(c.Key("orc-pane-scroll-" + args.BlockID)).Grow(1).MinHeight(0).FillWidth().TrackScroll(&st.Scroll).Children(func() {
			ui.Column(c.Key("orc-pane-body-"+args.BlockID)).FillWidth().Padding(14, 16, 24, 16).Gap(10).Children(func() {
				if st.ActiveTab == 0 {
					planText := strings.TrimSpace(args.Orc.ActivePlan)
					if planText == "" {
						ui.Column(c.Key("orc-pane-plan-empty-"+args.BlockID)).FillWidth().Padding(16).Radius(8).
							Background(args.Palette.SurfaceSubtle).Border(0.5, args.Palette.Border).Children(func() {
							ui.Text(c, tx.SchedOrcPlanEmpty()).FontSize(kit.FontLabel).TextColor(args.Palette.Muted)
						})
					} else if args.RenderPlan != nil {
						ui.Column(c.Key("orc-pane-plan-md-" + args.BlockID)).FillWidth().MinWidth(0).Children(func() {
							args.RenderPlan()
						})
					}
					return
				}

				ctrl.renderHandoffLog(c, args.Palette, args.BlockID, args.SchedulerEvents)
			})
		})
	})
}
