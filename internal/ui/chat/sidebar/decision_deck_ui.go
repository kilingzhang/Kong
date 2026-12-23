package sidebar

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type decisionDeckRenderCtx struct {
	t            *ui.Theme
	p            kit.Palette
	tones        kit.AgentTones
	sideTones    kit.AgentSidebarTones
	surf         kit.AgentSurfaceSpec
	statusColors kit.SidebarSessionColors
	m            kit.UIMetrics
	tx           locales.Messages
	queue        []agentproto.Session
	curIdx       int
	sess         agentproto.Session
	proj         agentproto.Project
	hasProj      bool
	prev         SessionPreview
	touch        bool
}

// RenderDecisionDeckOverlay draws the centered Decision Deck overlay above the main workspace.
func (s *Controller) RenderDecisionDeckOverlay(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics) {
	tx := s.h.Tx(c)
	tones := kit.AgentChatTones(s.h.Material(), t, p)
	surf := s.h.AgentSurfaces(t, p)

	ui.DialogBase(c.Key("decision-deck"), &s.palette.DecisionDeck.Open, func(backdrop, panel ui.Element) {
		touch := s.h.UseTouchUI(c)
		sheet, sheetMaxH := s.h.ConfigureAdaptiveDialog(c, backdrop, panel, 520)
		backdrop.Background(ui.RGBA(0, 0, 0, 0.38))
		if !sheet {
			vp := s.h.Viewport()
			backdrop.Justify(ui.Start).
				Padding(max(float32(60), vp.SafeTop+18), max(float32(16), vp.SafeRight+8), max(float32(16), vp.SafeBottom+8), max(float32(16), vp.SafeLeft+8))
		}
		panel.Column().Clip().Background(surf.PopoverBg).Label(tx.DecisionDeckTitle())
		if !sheet {
			panel.Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.34))
		} else {
			panel.Shadow(0, -4, 20, 0, ui.RGBA(0, 0, 0, 0.24))
		}
		s.h.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{
			Sheet: sheet, BorderColor: surf.PopoverBorder, DesktopRadius: 14,
		})

		if !s.palette.DecisionDeck.Open {
			kit.ClearPhoneModalUnderlayProgress(c, "dlg:decision-deck")
			return
		}
		if s.h.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
			Key: "decision-deck", Sheet: sheet, Open: &s.palette.DecisionDeck.Open, OnDismiss: s.CloseDecisionDeck,
			BaseAlpha: 0.38, BorderColor: surf.PopoverBorder, DragHeaderHeight: 52, TrackUnderlay: true,
		}) {
			return
		}

		queue := s.decisionDeckQueue()
		curIdx := s.syncDecisionDeckSelection(queue)
		dc := decisionDeckRenderCtx{
			t:            t,
			p:            p,
			tones:        tones,
			sideTones:    kit.AgentSidebarTextTones(t, p),
			surf:         surf,
			statusColors: kit.SidebarSessionStatusColors(t.Dark),
			m:            m,
			tx:           tx,
			queue:        queue,
			curIdx:       curIdx,
			touch:        touch,
		}
		if curIdx >= 0 && curIdx < len(queue) {
			dc.sess = queue[curIdx]
			dc.proj, dc.hasProj = s.h.FindProject(dc.sess.ProjectID)
			dc.prev = s.h.SessionPreviewInfo(dc.sess.ID)
		}

		panel.Children(func() {
			s.renderDecisionDeckHeader(c, dc)
			ui.Box(c).Height(0.5).FillWidth().Background(surf.PopoverBorder).Shrink(0)
			if len(dc.queue) == 0 {
				s.renderDecisionDeckAllClear(c, dc)
				c.OnWindowShortcut(0, ui.KeyEscape, func() { s.CloseDecisionDeck() })
				return
			}
			body := ui.Scroll(c.Key("decision-deck-scroll")).FillWidth().Shrink(1).TrackScroll(&s.palette.DecisionDeck.Scroll)
			if sheet && sheetMaxH > 0 {
				body.MaxHeight(sheetMaxH)
			} else {
				body.MaxHeight(520)
			}
			inputFocused := false
			body.Children(func() {
				inputFocused = s.renderDecisionDeckCardBody(c, dc)
			})
			if !dc.touch {
				s.renderDecisionDeckShortcutFooter(c, dc)
			}
			s.bindDecisionDeckShortcuts(c, dc, inputFocused)
		})
	})
}

func (s *Controller) renderDecisionDeckHeader(c *ui.Context, dc decisionDeckRenderCtx) {
	tx, p, tones, surf := dc.tx, dc.p, dc.tones, dc.surf
	ui.Row(c.Key("decision-deck-hdr")).FillWidth().Height(46).Padding(0, 14).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tx.DecisionDeckTitle()).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Shrink(0)
		if len(dc.queue) > 0 {
			ui.Box(c).Padding(2, 7).Radius(99).
				Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).Shrink(0).Children(func() {
				ui.Text(c, tx.DecisionDeckCounter(dc.curIdx+1, len(dc.queue))).
					FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).FontFeatures("tnum").TextColor(tones.Secondary).SingleLine()
			})
		}
		ui.Spacer(c)
		if len(dc.queue) > 1 {
			prevBtn := ui.ButtonBase(c.Key("decision-deck-prev")).Size(26, 26).Radius(6).Center().Shrink(0).
				Label(tx.DecisionDeckPrev()).Tooltip(tx.DecisionDeckPrev())
			if prevBtn.Pressed() {
				prevBtn.Background(p.Pressed)
			} else if prevBtn.Hovered() {
				prevBtn.Background(p.Hover)
			}
			prevBtn.Children(func() {
				kit.BackIcon.DrawView(c, 12, tones.Secondary, 0, true)
			})
			prevBtn.OnClick(func() { s.stepDecisionDeck(dc.queue, -1) })

			nextBtn := ui.ButtonBase(c.Key("decision-deck-next")).Size(26, 26).Radius(6).Center().Shrink(0).
				Label(tx.DecisionDeckNext()).Tooltip(tx.DecisionDeckNext())
			if nextBtn.Pressed() {
				nextBtn.Background(p.Pressed)
			} else if nextBtn.Hovered() {
				nextBtn.Background(p.Hover)
			}
			nextBtn.Children(func() {
				kit.ForwardIcon.DrawView(c, 12, tones.Secondary, 0, true)
			})
			nextBtn.OnClick(func() { s.stepDecisionDeck(dc.queue, 1) })
		}
		if len(dc.queue) > 0 {
			openBtn := ui.ButtonBase(c.Key("decision-deck-open-session")).Height(26).Padding(0, 9).Radius(6).Center().Shrink(0).
				Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).Label(tx.DecisionDeckOpenSession())
			if openBtn.Pressed() {
				openBtn.Background(p.Pressed)
			} else if openBtn.Hovered() {
				openBtn.Background(p.Hover)
			}
			openBtn.Children(func() {
				ui.Text(c, tx.DecisionDeckOpenSession()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
			})
			openBtn.OnClick(func() {
				s.h.SetCompactSidebarOpen(false)
				s.h.EnterPhoneThreadView()
				s.h.BindActivePaneToSession(dc.sess.ID)
				s.CloseDecisionDeck()
			})
		}
		closeBtn := ui.ButtonBase(c.Key("decision-deck-close")).Size(26, 26).Radius(6).Center().Shrink(0).
			Label(tx.UsageClose()).Tooltip(tx.UsageClose())
		if closeBtn.Pressed() {
			closeBtn.Background(p.Pressed)
		} else if closeBtn.Hovered() {
			closeBtn.Background(p.Hover)
		}
		closeBtn.Children(func() {
			kit.CloseIcon.StandardView(c, tones.Secondary)
		})
		closeBtn.OnClick(func() { s.CloseDecisionDeck() })
	})
}

func (s *Controller) renderDecisionDeckAllClear(c *ui.Context, dc decisionDeckRenderCtx) {
	tx, p, tones := dc.tx, dc.p, dc.tones
	ui.Column(c.Key("decision-deck-empty")).FillWidth().Padding(28, 20).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(36, 36).Radius(18).Center().Background(dc.statusColors.Completed.Alpha(0.14)).Children(func() {
			kit.AgentSettleCheckIcon.DrawView(c, 18, dc.statusColors.Completed, 0, true)
		})
		ui.Text(c, tx.DecisionDeckAllClear()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
		ui.Text(c, tx.DecisionDeckAllClearHint()).FontSize(kit.FontBody).TextColor(tones.Secondary)
		decisionDeckActionBtn(c, p, deckActionBtnSpec{
			key: "decision-deck-done", label: tx.DecisionDeckDone(),
			fg: ui.RGBA(255, 255, 255, 1), bg: p.Accent,
			run: func() { s.CloseDecisionDeck() },
		})
	})
}

func (s *Controller) renderDecisionDeckCardBody(c *ui.Context, dc decisionDeckRenderCtx) bool {
	tx, tones, sess, prev := dc.tx, dc.tones, dc.sess, dc.prev
	title := s.h.SessionTitleText(sess.Title)
	if title == "" {
		title = tx.AgentUntitledSession()
	}
	projectName := tx.AgentProjectFolder()
	if dc.hasProj {
		projectName = kit.ProjectDisplayName(tx, dc.proj)
	}
	projBranch := ""
	if strings.TrimSpace(sess.WorktreePath) == "" && strings.TrimSpace(sess.Branch) == "" && dc.hasProj && strings.TrimSpace(dc.proj.RootPath) != "" {
		projBranch, _ = s.h.CachedGitBranchForProject(dc.proj)
	}
	checkout := kit.ResolveSessionCheckoutDisplay(sess, projBranch)
	effEngine := s.effectiveSessionEngine(sess)
	engineLabel := s.h.EngineDisplayLabel(tx, effEngine)

	inputFocused := false
	ui.Column(c.Key("decision-deck-body-"+sess.ID)).FillWidth().Padding(16, 16, 18, 16).Gap(12).MinWidth(0).Children(func() {
		ui.Column(c).Gap(5).MinWidth(0).Children(func() {
			s.h.RenderSessionTitleMarkdown(c, SessionTitleMarkdownOpts{
				Theme: dc.t, Session: sess, Source: title,
				FontSize: kit.FontHeading, FontWeight: kit.WeightStrong, MaxLines: 2, TextColor: dc.p.Text,
			}).
				MinWidth(0)
			ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().MinWidth(0).Children(func() {
				if dc.hasProj {
					ui.Text(c, projectName).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine()
				}
				if checkout.Label != "" || checkout.IsWorktree {
					kit.RenderSessionCheckoutTag(c, kit.SessionCheckoutTagOpts{
						Dark:          dc.t.Dark,
						Palette:       dc.p,
						Display:       checkout,
						FontSize:      12,
						IconSize:      11,
						BadgeFontSize: 10,
						PillHeight:    16,
						LabelColor:    tones.Tertiary,
						Shrink:        2,
						Tooltip:       kit.SessionCheckoutTooltip(tx, checkout),
					})
				}
				kit.EngineBrandIcon(effEngine).DrawView(c, 13, kit.EngineBrandColor(effEngine, dc.t.Dark, tones.Secondary, false, false), 0, false).
					Shrink(0).Label(engineLabel).Tooltip(engineLabel)
			})
		})

		ui.Box(c).Height(0.5).FillWidth().Background(dc.surf.PopoverBorder)

		switch prev.StatusKind {
		case "pending":
			inputFocused = s.renderDecisionDeckPendingSection(c, dc)
		case "error", "stalled":
			s.renderDecisionDeckErrorSection(c, dc)
		default:
			inputFocused = s.renderDecisionDeckReviewSection(c, dc)
		}
	})
	return inputFocused
}

func (s *Controller) renderDecisionDeckPendingSection(c *ui.Context, dc decisionDeckRenderCtx) bool {
	t, p, surf, tx, prev, sess := dc.t, dc.p, dc.surf, dc.tx, dc.prev, dc.sess
	tones, statusColors := dc.tones, dc.statusColors
	dd := &s.palette.DecisionDeck
	inputFocused := false

	pendingTitle := kit.FirstNonEmptyString(prev.StatusTitle, tx.SidebarPreviewPending())
	pendingColor := statusColors.Pending
	if !prev.CanQuickApprove {
		pendingColor = statusColors.AwaitingInput
	}
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
		ui.Text(c, pendingTitle).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(pendingColor).SingleLine()
		if prev.RiskLevel != "" {
			renderApprovalRiskPill(c, t, p, tx, prev.RiskLevel, prev.RiskReason)
		}
	})

	if prev.Snippet != "" {
		ui.Box(c.Key("deck-pending-cmd-"+sess.ID)).FillWidth().Padding(10, 12).Radius(8).
			Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).Children(func() {
			s.renderSessionPreviewSnippet(c, t, sess, prev, previewSnippetOpts{maxLines: 5, fontSize: kit.FontBody, lineHeight: 1.45}, p.Text)
		})
	}

	if prev.CanQuickApprove {
		ui.Row(c.Key("deck-steer-wrap-"+sess.ID)).FillWidth().Height(34).Padding(0, 10).Radius(8).
			Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).AlignItems(ui.Center).Children(func() {
			in := ui.TextInputBase(c.Key("deck-steer-input-"+sess.ID), &dd.SteerDraft).
				Bind(&dd.SteerHandle).
				Grow(1).MinWidth(0).FontSize(kit.FontBody).TextColor(p.Text).
				PlaceholderColor(tones.Tertiary).
				Placeholder(tx.DecisionDeckSteerPlaceholder()).
				Label(tx.DecisionDeckSteerPlaceholder())
			inputFocused = in.Focused()
			in.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEscape {
					s.CloseDecisionDeck()
					return true
				}
				if k.Key == ui.KeyEnter && k.Mods == 0 && strings.TrimSpace(k.Text()) != "" {
					note := strings.TrimSpace(k.Text())
					k.SetText("")
					dd.SteerDraft = ""
					s.h.RespondPendingQuick(QuickRespondRequest{
						SessionID: sess.ID,
						RequestID: prev.PendingRequestID,
						Action:    "decline",
						SteerNote: note,
					})
					return true
				}
				return false
			})
		})

		denyLabel := tx.DecisionDeckDeny()
		if strings.TrimSpace(dd.SteerDraft) != "" {
			denyLabel = tx.DecisionDeckDenySteer()
		}
		ui.Row(c.Key("deck-pending-actions-" + sess.ID)).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			decisionDeckActionBtn(c, p, deckActionBtnSpec{
				key: "deck-allow-" + sess.ID, label: tx.DecisionDeckAllow(),
				fg: ui.RGBA(255, 255, 255, 1), bg: p.Accent,
				run: func() {
					s.h.RespondPendingQuick(QuickRespondRequest{
						SessionID: sess.ID,
						RequestID: prev.PendingRequestID,
						Action:    "accept",
					})
				},
			})
			if prev.CanRememberRule && prev.PendingRulePattern != "" {
				decisionDeckActionBtn(c, p, deckActionBtnSpec{
					key:    "deck-allow-remember-" + sess.ID,
					label:  tx.DecisionDeckAllowRememberPattern(prev.PendingRulePattern),
					fg:     p.Text,
					bg:     surf.SegmentTrackBg,
					border: surf.PopoverBorder,
					run: func() {
						s.h.RespondPendingQuick(QuickRespondRequest{
							SessionID:          sess.ID,
							RequestID:          prev.PendingRequestID,
							Action:             "accept",
							RememberForProject: true,
							RulePattern:        prev.PendingRulePattern,
						})
					},
				})
			}
			decisionDeckActionBtn(c, p, deckActionBtnSpec{
				key: "deck-deny-" + sess.ID, label: denyLabel,
				fg: statusColors.Failed, bg: surf.SegmentTrackBg, border: statusColors.Failed.Alpha(0.32),
				run: func() {
					note := strings.TrimSpace(dd.SteerDraft)
					dd.SteerDraft = ""
					s.h.RespondPendingQuick(QuickRespondRequest{
						SessionID: sess.ID,
						RequestID: prev.PendingRequestID,
						Action:    "decline",
						SteerNote: note,
					})
				},
			})
		})
	} else {
		ui.Column(c).Gap(8).MinWidth(0).Children(func() {
			ui.Text(c, tx.DecisionDeckWaitingInputHint()).FontSize(kit.FontBody).LineHeight(1.4).TextColor(tones.Secondary).MinWidth(0)
			decisionDeckActionBtn(c, p, deckActionBtnSpec{
				key: "deck-open-answer-" + sess.ID, label: tx.DecisionDeckOpenSession(),
				fg: ui.RGBA(255, 255, 255, 1), bg: p.Accent,
				run: func() {
					s.h.BindActivePaneToSession(sess.ID)
					s.CloseDecisionDeck()
				},
			})
		})
	}

	if dc.hasProj && len(dc.proj.ApprovalRules) > 0 {
		s.renderDecisionDeckProjectRulesStrip(c, dc)
	}
	return inputFocused
}

func (s *Controller) renderDecisionDeckProjectRulesStrip(c *ui.Context, dc decisionDeckRenderCtx) {
	tx, p, surf, tones := dc.tx, dc.p, dc.surf, dc.tones
	dd := &s.palette.DecisionDeck
	rules := dc.proj.ApprovalRules
	ui.Column(c.Key("deck-rules-strip")).FillWidth().Padding(8, 10).Radius(8).
		Background(surf.SegmentTrackBg.Alpha(0.7)).Border(0.5, surf.PopoverBorder).Gap(6).Children(func() {
		toggle := ui.ButtonBase(c.Key("deck-rules-toggle")).FillWidth().Height(22).Gap(6).
			AlignItems(ui.Center).Label(tx.DecisionDeckRulesCount(len(rules)))
		deg := float32(0)
		if dd.RulesExpanded {
			deg = 90
		}
		toggle.Children(func() {
			kit.RenderAgentTraceChevron(c, deg, tones.Secondary)
			ui.Text(c, tx.DecisionDeckRulesCount(len(rules))).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).
				TextColor(tones.Secondary).SingleLine().Grow(1).MinWidth(0)
		})
		toggle.OnClick(func() { dd.RulesExpanded = !dd.RulesExpanded })

		if dd.RulesExpanded {
			for i := range rules {
				rule := rules[i]
				ui.Row(c.Key("deck-rule-"+rule.ID)).FillWidth().Padding(4, 6).Radius(6).
					Gap(8).AlignItems(ui.Center).Background(surf.PopoverBg).Border(0.5, surf.PopoverBorder).Children(func() {
					ui.Text(c, rule.Pattern).FontSize(kit.FontLabel).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					rev := ui.ButtonBase(c.Key("deck-rule-revoke-"+rule.ID)).Height(20).Padding(0, 7).Radius(5).Center().
						Label(tx.DecisionDeckRuleRevoke()).Tooltip(tx.DecisionDeckRuleRevoke())
					if rev.Pressed() {
						rev.Background(p.Pressed)
					} else if rev.Hovered() {
						rev.Background(p.Hover)
					}
					rev.Children(func() {
						ui.Text(c, tx.DecisionDeckRuleRevoke()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).
							TextColor(dc.statusColors.Failed).SingleLine()
					})
					rev.OnClick(func() {
						s.h.RemoveProjectApprovalRule(dc.proj.ID, rule.ID)
					})
				})
			}
		}
	})
}

func (s *Controller) renderDecisionDeckErrorSection(c *ui.Context, dc decisionDeckRenderCtx) {
	p, surf, tx, prev, sess := dc.p, dc.surf, dc.tx, dc.prev, dc.sess
	tone := dc.statusColors.Pending
	if prev.StatusKind == "error" {
		tone = dc.statusColors.Failed
	}
	ui.Column(c.Key("deck-diagnosis-"+sess.ID)).FillWidth().Padding(10, 12).Radius(8).
		Background(tone.Alpha(0.10)).Border(0.5, tone.Alpha(0.30)).Gap(5).Children(func() {
		ui.Text(c, kit.FirstNonEmptyString(prev.StatusTitle, tx.SidebarPreviewFailed())).
			FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(tone).SingleLine()
		if prev.Snippet != "" {
			s.renderSessionPreviewSnippet(c, dc.t, sess, prev, previewSnippetOpts{maxLines: 4, fontSize: kit.FontBody, lineHeight: 1.45}, p.Text)
		}
	})

	if prev.ChangedFiles > 0 || prev.AddedLines > 0 || prev.DeletedLines > 0 || prev.TestStatus != "" {
		renderTriageDiffTestChips(c, p, dc.sideTones, dc.statusColors, tx, prev)
	}

	dd := &s.palette.DecisionDeck
	alts := s.h.AlternateModelsForSession(sess)
	ui.Row(c.Key("deck-loop-actions-" + sess.ID)).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
		if prev.CanRetry {
			decisionDeckActionBtn(c, p, deckActionBtnSpec{
				key: "deck-retry-" + sess.ID, label: tx.DecisionDeckRetry(),
				fg: ui.RGBA(255, 255, 255, 1), bg: p.Accent,
				run: func() {
					dd.ModelPickerOpen = false
					s.h.RetrySessionQuick(sess.ID, "", "", "")
				},
			})
			if len(alts) > 0 {
				decisionDeckActionBtn(c, p, deckActionBtnSpec{
					key: "deck-switch-model-btn-" + sess.ID, label: tx.DecisionDeckSwitchModelRetry(),
					fg: p.Text, bg: surf.SegmentTrackBg, border: surf.PopoverBorder,
					run: func() { dd.ModelPickerOpen = !dd.ModelPickerOpen },
				})
			}
		}
		if prev.CanSettle {
			decisionDeckActionBtn(c, p, deckActionBtnSpec{
				key: "deck-settle-" + sess.ID, label: tx.DecisionDeckSettle(),
				fg: p.Text, bg: surf.SegmentTrackBg, border: surf.PopoverBorder,
				run: func() { s.h.SetSessionSettled(sess.ID, true) },
			})
		}
	})

	if dd.ModelPickerOpen && len(alts) > 0 {
		ui.Column(c.Key("deck-alt-models-"+sess.ID)).FillWidth().Padding(8).Radius(8).
			Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).Gap(4).Children(func() {
			for i := range alts {
				alt := alts[i]
				row := ui.ButtonBase(c.Key(fmt.Sprintf("deck-alt-%s-%d", sess.ID, i))).
					FillWidth().Height(28).Padding(0, 10).Radius(6).AlignItems(ui.Center).
					Label(alt.Label)
				if row.Pressed() {
					row.Background(p.Pressed)
				} else if row.Hovered() {
					row.Background(p.Hover)
				}
				row.Children(func() {
					kit.EngineBrandIcon(alt.Engine).StandardView(c, dc.tones.Secondary).Shrink(0)
					ui.Text(c, alt.Label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).
						Padding(0, 0, 0, 6).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				})
				row.OnClick(func() {
					dd.ModelPickerOpen = false
					s.h.RetrySessionQuick(sess.ID, alt.Engine, alt.Model, "")
				})
			}
		})
	}
}

func decisionDeckReviewStatus(tx locales.Messages, sess agentproto.Session, prev SessionPreview, statusColors kit.SidebarSessionColors) (string, ui.Color) {
	isPlanReady := prev.StatusKind == "plan_ready" || (prev.StatusKind == "" && kit.SessionHasPlanReady(sess))
	statusColor := statusColors.Completed
	if isPlanReady {
		statusColor = statusColors.PlanReady
	}
	if prev.StatusTitle != "" {
		return prev.StatusTitle, statusColor
	}
	switch {
	case isPlanReady:
		return tx.SidebarStatusPlanReady(), statusColor
	case sess.HasUnread:
		return tx.SidebarUnreadResult(), statusColor
	default:
		return tx.SidebarPreviewLatestReply(), statusColor
	}
}

func (s *Controller) renderDecisionDeckReviewSection(c *ui.Context, dc decisionDeckRenderCtx) bool {
	p, surf, tx, prev, sess := dc.p, dc.surf, dc.tx, dc.prev, dc.sess
	tones := dc.tones
	dd := &s.palette.DecisionDeck
	inputFocused := false

	statusTitle, statusColor := decisionDeckReviewStatus(tx, sess, prev, dc.statusColors)
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(statusColor).Shrink(0)
		ui.Text(c, statusTitle).
			FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(statusColor).SingleLine()
	})

	if prev.ChangedFiles > 0 || prev.AddedLines > 0 || prev.DeletedLines > 0 || prev.TestStatus != "" {
		renderTriageDiffTestChips(c, p, dc.sideTones, dc.statusColors, tx, prev)
	}
	if prev.Snippet != "" {
		ui.Box(c.Key("deck-review-summary-"+sess.ID)).FillWidth().Padding(10, 12).Radius(8).
			Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).Children(func() {
			s.renderSessionPreviewSnippet(c, dc.t, sess, prev, previewSnippetOpts{maxLines: 4, fontSize: kit.FontBody, lineHeight: 1.48}, p.Text)
		})
	}

	ui.Row(c.Key("deck-reply-bar-" + sess.ID)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).Height(34).Padding(0, 10).Radius(8).
			Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).AlignItems(ui.Center).Children(func() {
			in := ui.TextInputBase(c.Key("deck-reply-input-"+sess.ID), &dd.ReplyDraft).
				Bind(&dd.ReplyHandle).
				Grow(1).MinWidth(0).FontSize(kit.FontBody).TextColor(p.Text).
				PlaceholderColor(tones.Tertiary).
				Placeholder(tx.DecisionDeckReplyPlaceholder()).
				Label(tx.DecisionDeckReplyPlaceholder())
			inputFocused = in.Focused()
			in.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEscape {
					s.CloseDecisionDeck()
					return true
				}
				if k.Key == ui.KeyEnter && k.Mods == 0 && strings.TrimSpace(k.Text()) != "" {
					prompt := strings.TrimSpace(k.Text())
					k.SetText("")
					dd.ReplyDraft = ""
					s.h.SendQuickReply(sess.ID, prompt)
					return true
				}
				return false
			})
		})
		decisionDeckActionBtn(c, p, deckActionBtnSpec{
			key: "deck-send-reply-" + sess.ID, label: tx.DecisionDeckSendReply(),
			fg: ui.RGBA(255, 255, 255, 1), bg: p.Accent,
			run: func() {
				prompt := strings.TrimSpace(dd.ReplyDraft)
				if prompt == "" {
					return
				}
				dd.ReplyDraft = ""
				s.h.SendQuickReply(sess.ID, prompt)
			},
		})
	})

	ui.Row(c.Key("deck-review-actions-" + sess.ID)).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
		if prev.CanSettle {
			decisionDeckActionBtn(c, p, deckActionBtnSpec{
				key: "deck-settle-" + sess.ID, label: tx.DecisionDeckSettle(),
				fg: ui.RGBA(255, 255, 255, 1), bg: p.Accent,
				run: func() { s.h.SetSessionSettled(sess.ID, true) },
			})
		}
		if sess.HasUnread {
			decisionDeckActionBtn(c, p, deckActionBtnSpec{
				key: "deck-mark-read-" + sess.ID, label: tx.DecisionDeckMarkRead(),
				fg: p.Text, bg: surf.SegmentTrackBg, border: surf.PopoverBorder,
				run: func() { s.h.SetSessionUnread(sess.ID, false) },
			})
		}
	})
	return inputFocused
}

func (s *Controller) renderDecisionDeckShortcutFooter(c *ui.Context, dc decisionDeckRenderCtx) {
	tx, surf, tones := dc.tx, dc.surf, dc.tones
	prev, sess := dc.prev, dc.sess
	var hints []string
	if len(dc.queue) > 1 {
		hints = append(hints, "←/→ "+tx.DecisionDeckNext())
	}
	if prev.StatusKind == "pending" && prev.CanQuickApprove {
		hints = append(hints, "Y "+tx.DecisionDeckAllow())
		if prev.CanRememberRule && prev.PendingRulePattern != "" {
			hints = append(hints, "A "+tx.SidebarHoverAllowRemember())
		}
		hints = append(hints, "N "+tx.DecisionDeckDeny())
	} else if prev.StatusKind == "error" && prev.CanRetry {
		hints = append(hints, "R "+tx.DecisionDeckRetry())
	}
	if prev.CanSettle {
		hints = append(hints, "E "+tx.DecisionDeckSettle())
	}
	if sess.HasUnread && prev.StatusKind != "pending" {
		hints = append(hints, "S "+tx.DecisionDeckMarkRead())
	}
	hints = append(hints, "O "+tx.DecisionDeckOpenSession(), "Esc "+tx.UsageClose())

	ui.Box(c).Height(0.5).FillWidth().Background(surf.PopoverBorder).Shrink(0)
	ui.Row(c.Key("decision-deck-footer")).FillWidth().Padding(8, 14).Gap(6).Wrap().
		AlignItems(ui.Center).Children(func() {
		for _, hint := range hints {
			ui.Box(c).Padding(2, 6).Radius(5).
				Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).Shrink(0).Children(func() {
				ui.Text(c, hint).FontSize(kit.FontCaption).TextColor(tones.Secondary).SingleLine()
			})
		}
	})
}

func (s *Controller) bindDecisionDeckShortcuts(c *ui.Context, dc decisionDeckRenderCtx, inputFocused bool) {
	c.OnWindowShortcut(0, ui.KeyEscape, func() { s.CloseDecisionDeck() })
	if inputFocused {
		return
	}
	dd := &s.palette.DecisionDeck
	prev, sess := dc.prev, dc.sess
	c.OnWindowShortcut(0, ui.KeyLeft, func() { s.stepDecisionDeck(dc.queue, -1) })
	c.OnWindowShortcut(0, ui.KeyK, func() { s.stepDecisionDeck(dc.queue, -1) })
	c.OnWindowShortcut(0, ui.KeyRight, func() { s.stepDecisionDeck(dc.queue, 1) })
	c.OnWindowShortcut(0, ui.KeyJ, func() { s.stepDecisionDeck(dc.queue, 1) })
	c.OnWindowShortcut(0, ui.KeyO, func() {
		s.h.SetCompactSidebarOpen(false)
		s.h.EnterPhoneThreadView()
		s.h.BindActivePaneToSession(sess.ID)
		s.CloseDecisionDeck()
	})
	if prev.StatusKind == "pending" && prev.CanQuickApprove {
		c.OnWindowShortcut(0, ui.KeyY, func() {
			s.h.RespondPendingQuick(QuickRespondRequest{
				SessionID: sess.ID, RequestID: prev.PendingRequestID, Action: "accept",
			})
		})
		if prev.CanRememberRule && prev.PendingRulePattern != "" {
			c.OnWindowShortcut(0, ui.KeyA, func() {
				s.h.RespondPendingQuick(QuickRespondRequest{
					SessionID: sess.ID, RequestID: prev.PendingRequestID, Action: "accept",
					RememberForProject: true, RulePattern: prev.PendingRulePattern,
				})
			})
		}
		c.OnWindowShortcut(0, ui.KeyN, func() {
			note := strings.TrimSpace(dd.SteerDraft)
			dd.SteerDraft = ""
			s.h.RespondPendingQuick(QuickRespondRequest{
				SessionID: sess.ID, RequestID: prev.PendingRequestID, Action: "decline", SteerNote: note,
			})
		})
	}
	if prev.StatusKind == "error" && prev.CanRetry {
		c.OnWindowShortcut(0, ui.KeyR, func() {
			dd.ModelPickerOpen = false
			s.h.RetrySessionQuick(sess.ID, "", "", "")
		})
	}
	if prev.CanSettle {
		c.OnWindowShortcut(0, ui.KeyE, func() { s.h.SetSessionSettled(sess.ID, true) })
	}
	if sess.HasUnread && prev.StatusKind != "pending" {
		c.OnWindowShortcut(0, ui.KeyS, func() { s.h.SetSessionUnread(sess.ID, false) })
	}
}

type deckActionBtnSpec struct {
	key    string
	label  string
	fg     ui.Color
	bg     ui.Color
	border ui.Color
	run    func()
}

func decisionDeckActionBtn(c *ui.Context, p kit.Palette, spec deckActionBtnSpec) {
	btn := ui.ButtonBase(c.Key(spec.key)).Height(30).Padding(0, 12).Radius(7).Center().Shrink(0).
		Background(spec.bg).Label(spec.label)
	if spec.border.A > 0 {
		btn.Border(0.5, spec.border)
	}
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if btn.Hovered() {
		if spec.bg == p.Accent {
			btn.Opacity(0.9)
		} else {
			btn.Background(p.Hover)
		}
	}
	btn.Children(func() {
		ui.Text(c, spec.label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(spec.fg).SingleLine()
	})
	btn.OnClick(spec.run)
}
