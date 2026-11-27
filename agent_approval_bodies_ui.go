package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"strconv"
	"strings"

	"kong/internal/pathfmt"
)

func agentReqScrollbarStyle(tones agentTones) ui.ScrollbarStyle {
	return ui.ScrollbarStyle{
		TrackWidth: 8,
		ThumbWidth: 4,
		Radius:     2,
		MinLength:  20,
		Thumb:      tones.Tertiary.Alpha(0.46),
		Hover:      tones.Secondary.Alpha(0.72),
		Active:     tones.Secondary.Alpha(0.92),
	}
}

func (a *app) renderAgentPendingRequestCard(
	c *ui.Context, rc agentReqRenderCtx, queueLen int, closing bool,
) {
	t, p, tones, tx, blk, pv, req :=
		rc.Theme, rc.Palette, rc.Tones, rc.Tx, rc.Block, rc.Pane, rc.Req
	surf := a.agentSurfaces(t, p)
	rc.Surface = surf

	hdrTitle := tx.AgentReqCommandTitle()
	switch req.Kind {
	case agentsvc.PendingRequestCommandExecution:
		hdrTitle = tx.AgentReqCommandTitle()
	case agentsvc.PendingRequestFileChange:
		hdrTitle = tx.AgentReqFileChangeTitle()
	case agentsvc.PendingRequestPermissions:
		hdrTitle = tx.AgentReqPermissionsTitle()
	case agentsvc.PendingRequestUserInput:
		hdrTitle = tx.AgentReqUserInputTitle()
	case agentsvc.PendingRequestMcpElicitation:
		hdrTitle = tx.AgentReqMcpTitle()
	case agentsvc.PendingRequestDynamicToolCall:
		hdrTitle = tx.AgentReqDynamicToolTitle()
	}

	trayBg := p.Text.Alpha(0.024)
	if t.Dark {
		trayBg = ui.RGB(255, 255, 255).Alpha(0.032)
	}

	var activeQHeader string
	showQStep := false
	qStepCur, qStepTotal := 1, 0
	if req.Kind == agentsvc.PendingRequestUserInput && len(req.Questions) > 0 {
		qIdx := pv.reqDeck.reqQuestionIdx
		if qIdx < 0 {
			qIdx = 0
		} else if qIdx >= len(req.Questions) {
			qIdx = len(req.Questions) - 1
		}
		activeQHeader = strings.TrimSpace(req.Questions[qIdx].Header)
		if len(req.Questions) > 1 {
			showQStep = true
			qStepCur = qIdx + 1
			qStepTotal = len(req.Questions)
		}
	}

	rightReserve := float32(0)
	if queueLen > 1 {
		rightReserve += 64
	}
	if showQStep {
		rightReserve += 68
	}

	submitting := closing || pv.reqDeck.reqSubmitting || (a.agent.reqInFlight != nil && a.agent.reqInFlight[req.ID])
	sessionID := firstNonEmpty(req.SessionID, blk.SessionID)
	rc.Submitting = submitting
	rc.SessionID = sessionID

	card := ui.Column(c.Key("req-card-" + req.ID)).FillWidth().MinWidth(0).
		Focusable().Role(ui.RoleRegion).Label(hdrTitle)
	card.Draw(func(pt *ui.Painter, r ui.Rect) {
		drawTrayPixelBackgroundAndHeader(pt, r, trayBg, 34, rightReserve, t.Dark, p)
	})

	card.Children(func() {
		// Header strip with crisp integer-snapped Cosmic Pixel beacon.
		hdr := ui.Row(c.Key("req-card-hdr-"+req.ID)).FillWidth().Padding(10, 14, 5, 14).Gap(6).
			Wrap().AlignItems(ui.Center)
		hdr.Children(func() {
			ui.Row(c.Key("req-card-title-" + req.ID)).Gap(7).AlignItems(ui.Center).Grow(1).Shrink(1).MinWidth(120).Children(func() {
				renderPixelPendingBeacon(c, 14, t.Dark, p)
				ui.Text(c, hdrTitle).FontSize(12.5).FontWeight(600).TextColor(p.Text.Alpha(0.90)).
					SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			})
			hasSubagent := req.SubagentSessionID != "" || strings.TrimSpace(req.SubagentTitle) != ""
			hasBadges := hasSubagent ||
				(req.Kind == agentsvc.PendingRequestMcpElicitation && strings.TrimSpace(req.ServerName) != "") ||
				(req.Kind == agentsvc.PendingRequestDynamicToolCall && strings.TrimSpace(req.ToolNamespace) != "") ||
				activeQHeader != "" || req.ForwardedToDispatcher || showQStep || queueLen > 1
			if hasBadges {
				ui.Row(c.Key("req-card-badges-" + req.ID)).Gap(6).AlignItems(ui.Center).Wrap().Shrink(0).Children(func() {
					if hasSubagent {
						subTitle := firstNonEmpty(strings.TrimSpace(req.SubagentTitle), tx.AgentSubagentLabel())
						badgeText := tx.AgentSubagentAttributionBadge(subTitle)
						if req.SubagentSessionID != "" {
							btn := ui.ButtonBase(c.Key("req-subagent-badge-"+req.ID)).Height(20).Padding(0, 7).
								Radius(99).Center().Label(badgeText).Tooltip(tx.AgentSubagentOpenHint()).
								Background(p.Accent.Alpha(0.12)).Border(0.5, p.Accent.Alpha(0.28))
							if btn.Hovered() {
								btn.Background(p.Accent.Alpha(0.20))
							}
							btn.Children(func() {
								ui.Text(c, badgeText).FontSize(10.5).FontWeight(500).TextColor(p.Accent).SingleLine()
							})
							btn.OnClick(func() {
								a.agentOpenSubagentPane(req.SubagentSessionID, blk.ID)
								c.Services().Invalidate()
							})
						} else {
							agentReqPillBadge(c, p.Accent.Alpha(0.12), p.Accent.Alpha(0.28), p.Accent, badgeText, false)
						}
					}
					if req.Kind == agentsvc.PendingRequestMcpElicitation && strings.TrimSpace(req.ServerName) != "" {
						agentReqPillBadge(c, surf.SegmentTrackBg, tones.CardBorder, tones.Secondary, req.ServerName, false)
					}
					if req.Kind == agentsvc.PendingRequestDynamicToolCall && strings.TrimSpace(req.ToolNamespace) != "" {
						agentReqPillBadge(c, surf.SegmentTrackBg, tones.CardBorder, tones.Secondary, req.ToolNamespace, false)
					}
					if activeQHeader != "" {
						agentReqPillBadge(c, p.AccentContainer, p.Accent.Alpha(0.24), p.AccentOnContainer, activeQHeader, false)
					}
					if req.ForwardedToDispatcher {
						agentReqPillBadge(c, p.InfoContainer, p.Info.Alpha(0.28), p.InfoOnContainer, tx.AgentReqForwardedDispatcher(), false)
					}
					if showQStep {
						agentReqPillBadge(c, surf.SegmentTrackBg, tones.CardBorder, tones.Secondary,
							tx.AgentReqQueueBadge(qStepCur, qStepTotal), true)
					}
					if queueLen > 1 {
						agentReqPillBadge(c, surf.SegmentTrackBg, tones.CardBorder, tones.Secondary, tx.AgentReqQueueBadge(1, queueLen), true)
					}
				})
			}
		})

		switch req.Kind {
		case agentsvc.PendingRequestCommandExecution:
			a.renderAgentCommandApprovalBody(c, rc)
		case agentsvc.PendingRequestFileChange:
			a.renderAgentFileChangeApprovalBody(c, rc)
		case agentsvc.PendingRequestPermissions:
			a.renderAgentPermissionsApprovalBody(c, rc)
		case agentsvc.PendingRequestUserInput:
			a.renderAgentUserInputBody(c, rc)
		case agentsvc.PendingRequestMcpElicitation:
			a.renderAgentMcpElicitationBody(c, rc)
		case agentsvc.PendingRequestDynamicToolCall:
			a.renderAgentDynamicToolCallBody(c, rc)
		}

		ui.Box(c).Height(0.5).FillWidth().Background(tones.CardBorder)
	})
}

func (a *app) renderAgentCommandApprovalBody(c *ui.Context, rc agentReqRenderCtx) {
	dark, p, tones, tx, st, req := rc.dark(), rc.Palette, rc.Tones, rc.Tx, rc.Deck, rc.Req
	monoFont := a.monoFontFamily()
	monoSmall := a.scaledCardMonoFont(10.5)
	monoReg := a.scaledCardMonoFont(11)
	monoCode := a.scaledCardMonoFont(12)
	ui.Column(c.Key("req-cmd-body")).FillWidth().Padding(5, 14, 10, 14).Gap(7).MinWidth(0).Children(func() {
		if reason := strings.TrimSpace(req.Reason); reason != "" {
			if approvalTextNeedsSpecialRender(reason) {
				a.renderApprovalText(c, p, tones, tx, approvalTextRenderOpts{
					Key: "req-cmd-reason-" + req.ID, Text: reason, FontSize: a.scaledDocFont(12), TextColor: tones.Secondary,
				}).FillWidth()
			} else {
				ui.Text(c, reason).FontSize(a.scaledDocFont(12)).TextColor(tones.Secondary).FillWidth().MinWidth(0)
			}
		}

		if strings.TrimSpace(req.Cwd) != "" || req.NetworkHost != "" || req.NetworkProtocol != "" {
			ui.Row(c.Key("req-cmd-meta")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
				if strings.TrimSpace(req.Cwd) != "" {
					cwdRow := ui.Row(c.Key("req-cmd-cwd")).Padding(3, 7).Radius(5).Gap(5).AlignItems(ui.Center).
						MaxWidthPercent(100).MinWidth(0)
					agentTrayFieldSurface(cwdRow, dark, p, tones, false, false)
					cwdRow.Children(func() {
						agentFolderIcon.standardView(c, tones.Secondary).Shrink(0)
						ui.Text(c, pathfmt.ShortenHome(strings.TrimSpace(req.Cwd))).Font(monoFont).FontSize(monoReg).
							TextColor(tones.Secondary).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
					})
				}
				if req.NetworkHost != "" || req.NetworkProtocol != "" {
					netLabel := req.NetworkHost
					if req.NetworkProtocol != "" && req.NetworkHost != "" {
						netLabel = req.NetworkProtocol + " · " + req.NetworkHost
					} else if req.NetworkProtocol != "" {
						netLabel = req.NetworkProtocol
					}
					ui.Row(c.Key("req-cmd-net")).Padding(3, 7).Radius(5).Gap(4).AlignItems(ui.Center).
						Background(p.AccentContainer).Border(0.5, p.Accent.Alpha(0.24)).Shrink(0).Children(func() {
						globeIcon.standardView(c, p.AccentOnContainer).Shrink(0)
						ui.Text(c, netLabel).Font(monoFont).FontSize(monoSmall).FontWeight(500).
							TextColor(p.AccentOnContainer).SingleLine()
					})
				}
			})
		}

		cmdText := strings.TrimSpace(req.Command)
		if cmdText != "" {
			sc := ui.Scroll(c.Key("cmd-scroll-"+req.ID)).FillWidth().MaxHeight(108).
				TrackScroll(st.scrollForCommand(req.ID)).ScrollbarAxes(false, true).
				ScrollbarStyle(agentReqScrollbarStyle(tones)).MinWidth(0)
			agentPixelBracketSurface(sc, dark, p, tones, false)
			sc.Children(func() {
				ui.Row(c).FillWidth().Padding(8, 10).Gap(7).AlignItems(ui.Start).MinWidth(0).Children(func() {
					ui.Text(c, "$").Font(monoFont).FontSize(monoCode).FontWeight(700).
						TextColor(p.Accent).SingleLine().Shrink(0)
					a.renderApprovalText(c, p, tones, tx, approvalTextRenderOpts{
						Key: "req-cmd-text-" + req.ID, Text: cmdText, Font: monoFont, FontSize: monoCode, TextColor: p.Text,
					})
				})
			})
		}

		hasExecRule := req.AllowSessionScope && len(req.ExecpolicyAmendment) > 0
		hasNetRule := req.AllowSessionScope && !hasExecRule && req.NetworkPolicyAmendment != nil && strings.TrimSpace(req.NetworkPolicyAmendment.Host) != ""
		ruleAction := ""
		if hasExecRule || hasNetRule {
			ruleText := ""
			if hasExecRule {
				ruleAction = "acceptWithExecpolicyAmendment"
				ruleText = strings.Join(req.ExecpolicyAmendment, " ")
			} else {
				ruleAction = "applyNetworkPolicyAmendment"
				act := firstNonEmpty(strings.TrimSpace(req.NetworkPolicyAmendment.Action), "allow")
				ruleText = act + " " + strings.TrimSpace(req.NetworkPolicyAmendment.Host)
			}
			ruleRow := ui.Row(c.Key("req-cmd-rule-"+req.ID)).FillWidth().Padding(5, 8).Radius(7).Gap(6).
				AlignItems(ui.Center).MinWidth(0)
			agentTrayFieldSurface(ruleRow, dark, p, tones, false, false)
			ruleRow.Children(func() {
				agentReqPillBadge(c, p.AccentContainer, p.Accent.Alpha(0.24), p.AccentOnContainer, tx.AgentReqSuggestedRule(), false)
				ui.Text(c, ruleText).Font(monoFont).FontSize(monoReg).TextColor(p.Text).
					SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
			})
		}

		if req.AllowSessionScope && strings.TrimSpace(req.SessionScopeWarning) != "" {
			renderAgentSessionScopeWarningRow(c, p, "req-cmd-warn-"+req.ID, strings.TrimSpace(req.SessionScopeWarning))
		}

		a.renderAgentApproveDeclineFooter(c, rc, agentApproveDeclineOpts{
			Prefix:         "cmd",
			SessionID:      rc.SessionID,
			ReqID:          req.ID,
			AllowSession:   req.AllowSessionScope,
			SessionWarning: req.SessionScopeWarning,
			RuleAction:     ruleAction,
		})
	})
}

func renderAgentSessionScopeWarningRow(c *ui.Context, p uiPalette, key, warning string) {
	ui.Row(c.Key(key)).FillWidth().Padding(6, 9).Radius(7).Gap(7).AlignItems(ui.Start).MinWidth(0).
		Background(p.WarningContainer).Border(0.5, p.Warning.Alpha(0.32)).Children(func() {
		infoIcon.standardView(c, p.WarningOnContainer).Margin(1, 0, 0, 0).Shrink(0)
		ui.Text(c, warning).FontSize(11.5).TextColor(p.WarningOnContainer).Grow(1).MinWidth(0).Selectable()
	})
}

func (a *app) renderAgentApproveDeclineFooter(c *ui.Context, rc agentReqRenderCtx, opts agentApproveDeclineOpts) {
	p, tones, surf, tx, st, submitting, disableMotion :=
		rc.Palette, rc.Tones, rc.Surface, rc.Tx, rc.Deck, rc.Submitting, rc.DisableMotion
	prefix, sessionID, reqID, allowSession, sessionWarning, ruleAction :=
		opts.Prefix, opts.SessionID, opts.ReqID, opts.AllowSession, opts.SessionWarning, opts.RuleAction
	dark := c.Theme().Dark
	ui.Row(c.Key("req-" + prefix + "-actions")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
		decBtn := agentReqActionButton(c, agentReqButtonOpts{
			Palette: p, Tones: tones, Surface: surf,
			Key: prefix + "-decline", Label: tx.AgentReqDecline(),
			Danger: true, Disabled: submitting, DisableMotion: disableMotion,
			OnClick: func() {
				a.agentRespondRequest(sessionID, reqID, agentsvc.RequestDecision{
					Action:             "decline",
					HandlerAttribution: "user",
				})
			},
		}).Margin(0, 0, 0, -7)
		decBtn.Children(func() {
			fg := tones.Secondary
			if !submitting && (decBtn.Hovered() || decBtn.Pressed()) {
				fg = p.DangerOnContainer
			}
			ui.Text(c, tx.AgentReqDecline()).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
			agentRenderKeycap(c, dark, p, tones, "Esc", false)
		})

		ui.Box(c).Grow(1).MinWidth(4)

		ui.Row(c.Key("req-" + prefix + "-allow-group")).Wrap().Gap(6).AlignItems(ui.Center).Justify(ui.End).Shrink(1).MinWidth(0).Children(func() {
			if allowSession && ruleAction != "" {
				ruleBtn := agentReqActionButton(c, agentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf,
					Key: prefix + "-allow-rule", Label: tx.AgentReqAllowAlwaysRule(),
					Disabled: submitting, DisableMotion: disableMotion,
					OnClick: func() {
						a.agentRespondRequest(sessionID, reqID, agentsvc.RequestDecision{
							Action:             ruleAction,
							GrantScope:         "session",
							HandlerAttribution: "user",
						})
					},
				})
				ruleBtn.Children(func() {
					ui.Text(c, tx.AgentReqAllowAlwaysRule()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
				})
			}

			if allowSession {
				sessBtn := agentReqActionButton(c, agentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf,
					Key: prefix + "-allow-session", Label: tx.AgentReqAllowSession(),
					Disabled: submitting, DisableMotion: disableMotion,
					OnClick: func() {
						a.agentRespondRequest(sessionID, reqID, agentsvc.RequestDecision{
							Action:             "acceptForSession",
							GrantScope:         "session",
							HandlerAttribution: "user",
						})
					},
				})
				if w := strings.TrimSpace(sessionWarning); w != "" {
					sessBtn.Tooltip(w)
				}
				sessBtn.Children(func() {
					ui.Text(c, tx.AgentReqAllowSession()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
				})
			}

			allowBtn := agentReqActionButton(c, agentReqButtonOpts{
				Palette: p, Tones: tones, Surface: surf,
				Key: prefix + "-allow-once", Label: tx.AgentReqAllowOnce(),
				Primary: true, Disabled: submitting, DisableMotion: disableMotion,
				OnClick: func() {
					st.triggerBurst(c, disableMotion)
					a.agentRespondRequest(sessionID, reqID, agentsvc.RequestDecision{
						Action:             "accept",
						HandlerAttribution: "user",
					})
				},
			})
			allowBtn.Draw(func(_ *ui.Painter, r ui.Rect) {
				if st != nil && !st.anim.animatingOut {
					st.primaryBtnBounds = r
				}
			})
			allowBtn.Children(func() {
				ui.Text(c, tx.AgentReqAllowOnce()).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
				agentRenderKeycap(c, dark, p, tones, "↩", true)
			})
		})
	})
}

type agentFileChangeDiffPreview struct {
	ch        agentsvc.FileChangeSummary
	target    filePreviewTarget
	canOpen   bool
	rootFound string
	rel       string
}

func (a *app) renderAgentFileChangeApprovalBody(c *ui.Context, rc agentReqRenderCtx) {
	dark, p, tones, tx, blk, req :=
		rc.dark(), rc.Palette, rc.Tones, rc.Tx, rc.Block, rc.Req
	proj, _ := a.agentPaneProject(blk)
	previewRoot := proj.RootPath
	if previewRoot == "" {
		previewRoot = firstNonEmpty(req.GrantRoot, req.Cwd)
	}

	monoFont := a.monoFontFamily()
	monoMedium := a.scaledCardMonoFont(11.5)
	ui.Column(c.Key("req-fc-body")).FillWidth().Padding(5, 14, 10, 14).Gap(7).MinWidth(0).Children(func() {
		if reason := strings.TrimSpace(req.Reason); reason != "" {
			if approvalTextNeedsSpecialRender(reason) {
				a.renderApprovalText(c, p, tones, tx, approvalTextRenderOpts{
					Key: "req-fc-reason-" + req.ID, Text: reason, FontSize: a.scaledDocFont(12), TextColor: tones.Secondary,
				}).FillWidth()
			} else {
				ui.Text(c, reason).FontSize(a.scaledDocFont(12)).TextColor(tones.Secondary).FillWidth().MinWidth(0)
			}
		}

		if len(req.Changes) > 0 {
			diffPrev, hasDiffPreview := a.renderAgentFileChangeList(c, rc, previewRoot)
			if hasDiffPreview && len(req.Changes) <= 3 {
				a.renderAgentFileChangeMicroPreview(c, rc, diffPrev)
			}
		} else if strings.TrimSpace(req.GrantRoot) != "" {
			rootRow := ui.Row(c.Key("req-fc-grant-root")).FillWidth().Padding(6, 9).Radius(7).Gap(6).AlignItems(ui.Center).
				MinWidth(0)
			agentTrayFieldSurface(rootRow, dark, p, tones, false, false)
			rootRow.Children(func() {
				agentFolderIcon.standardView(c, tones.Secondary).Shrink(0)
				ui.Text(c, pathfmt.ShortenHome(strings.TrimSpace(req.GrantRoot))).Font(monoFont).FontSize(monoMedium).
					TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			})
		}

		allowSession := req.AllowSessionScope
		if allowSession && strings.TrimSpace(req.SessionScopeWarning) != "" {
			renderAgentSessionScopeWarningRow(c, p, "req-fc-warn-"+req.ID, strings.TrimSpace(req.SessionScopeWarning))
		}
		a.renderAgentApproveDeclineFooter(c, rc, agentApproveDeclineOpts{
			Prefix:         "fc",
			SessionID:      rc.SessionID,
			ReqID:          req.ID,
			AllowSession:   allowSession,
			SessionWarning: req.SessionScopeWarning,
		})
	})
}

func (a *app) renderAgentFileChangeList(c *ui.Context, rc agentReqRenderCtx, previewRoot string) (agentFileChangeDiffPreview, bool) {
	p, tones, surf, tx, blk, st, req, disableMotion :=
		rc.Palette, rc.Tones, rc.Surface, rc.Tx, rc.Block, rc.Deck, rc.Req, rc.DisableMotion
	monoFont := a.monoFontFamily()
	monoSmall := a.scaledCardMonoFont(10.5)
	monoMedium := a.scaledCardMonoFont(11.5)
	var diffPrev agentFileChangeDiffPreview
	hasDiffPreview := false
	sc := ui.Scroll(c.Key("fc-scroll-"+req.ID)).FillWidth().MaxHeight(132).
		TrackScroll(st.scrollForChanges(req.ID)).ScrollbarAxes(false, true).
		ScrollbarStyle(agentReqScrollbarStyle(tones)).MinWidth(0)
	sc.Children(func() {
		ui.Column(c.Key("req-fc-list")).FillWidth().MinWidth(0).Children(func() {
			for i, ch := range req.Changes {
				idx := i
				rawPath := firstNonEmpty(ch.Path, ch.MovePath)
				targetRoot := previewRoot
				tgt, canOpen := makeFileChangePreviewTarget(ch, targetRoot)
				if !canOpen {
					if altRoot := firstNonEmpty(req.GrantRoot, req.Cwd); altRoot != "" && altRoot != targetRoot {
						if altTgt, altOK := makeFileChangePreviewTarget(ch, altRoot); altOK {
							tgt = altTgt
							targetRoot = altRoot
							canOpen = true
						}
					}
				}
				rel := firstNonEmpty(agentRelPath(targetRoot, rawPath), rawPath)
				if !hasDiffPreview && strings.TrimSpace(ch.Diff) != "" {
					hasDiffPreview = true
					diffPrev = agentFileChangeDiffPreview{
						ch:        ch,
						target:    tgt,
						canOpen:   canOpen,
						rootFound: targetRoot,
						rel:       rel,
					}
				}
				effAdd, effDel := effectiveFileChangeCounts(ch)
				if idx > 0 {
					ui.Box(c).Height(0.5).FillWidth().Background(tones.CardBorder.Alpha(0.6))
				}
				row := ui.Row(c.Key("req-fc-row-"+strconv.Itoa(idx))).FillWidth().Padding(2, 0).Gap(6).
					Wrap().AlignItems(ui.Center).Justify(ui.SpaceBetween).MinWidth(0)
				row.Children(func() {
					openBtn := ui.ButtonBase(c.Key("fc-file-"+strconv.Itoa(idx))).Height(a.touchControlSize(c, 24)).Padding(0, 6).Margin(0, 0, 0, -6).Radius(6).
						Gap(6).AlignItems(ui.Center).Justify(ui.Start).MinWidth(130).Grow(1).Shrink(1).
						Label(rel)
					if canOpen {
						if openBtn.Pressed() {
							openBtn.Background(p.Pressed)
						} else if touchHover(c, openBtn) {
							openBtn.Background(surf.RowHover)
						}
						applyTouchPressScale(c, openBtn, 0.98, disableMotion)
					}
					openBtn.OnClick(func() {
						a.touchHapticSelection(c)
						if canOpen {
							a.openFilePreviewFromBlock(blk.ID, targetRoot, tgt)
						} else {
							a.actionBlockedToast(tx.AgentOpenFileAction(), tx.AgentOpenFileBlocked())
						}
					})
					openBtn.Children(func() {
						switch ch.Kind {
						case "add":
							agentReqPillBadge(c, p.SuccessContainer, ui.Color{}, p.SuccessOnContainer, tx.AgentToolDiffAdded(), false)
						case "delete":
							agentReqPillBadge(c, p.DangerContainer, ui.Color{}, p.DangerOnContainer, tx.AgentToolDiffDeleted(), false)
						default:
							if ch.MovePath != "" {
								agentReqPillBadge(c, p.InfoContainer, ui.Color{}, p.InfoOnContainer, tx.AgentToolDiffMoved(), false)
							} else {
								agentDiffIcon.standardView(c, p.Info).Shrink(0)
							}
						}
						agentToolFileIcon(rawPath).standardView(c, tones.Secondary).Shrink(0)
						ui.Text(c, rel).Font(monoFont).FontSize(monoMedium).FontWeight(500).TextColor(p.Text).
							SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
						if effAdd > 0 {
							ui.Text(c, "+"+strconv.Itoa(effAdd)).Font(monoFont).FontSize(monoSmall).
								TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
						}
						if effDel > 0 {
							ui.Text(c, "-"+strconv.Itoa(effDel)).Font(monoFont).FontSize(monoSmall).
								TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
						}
					})

					if canOpen {
						diffBtn := ui.ButtonBase(c.Key("fc-view-diff-"+strconv.Itoa(idx))).Height(a.touchControlSize(c, 22)).Padding(0, 9).Margin(0, -7, 0, 0).Radius(7).
							Gap(4).Center().Shrink(0).Label(tx.AgentReqViewDiff())
						if diffBtn.Pressed() {
							diffBtn.Background(p.Pressed)
						} else if touchHover(c, diffBtn) {
							diffBtn.Background(surf.RowHover)
						}
						applyTouchPressScale(c, diffBtn, 0.95, disableMotion)
						diffBtn.Children(func() {
							ui.Text(c, tx.AgentReqViewDiff()).FontSize(11).FontWeight(500).TextColor(tones.Secondary).SingleLine()
							externalOpenIcon.standardView(c, tones.Tertiary).Shrink(0)
						})
						diffBtn.OnClick(func() {
							a.touchHapticSelection(c)
							a.openFilePreviewFromBlock(blk.ID, targetRoot, tgt)
						})
					}
				})
			}
		})
	})
	return diffPrev, hasDiffPreview
}

func (a *app) renderAgentFileChangeMicroPreview(c *ui.Context, rc agentReqRenderCtx, prev agentFileChangeDiffPreview) {
	dark, p, tones, tx, blk, req := rc.dark(), rc.Palette, rc.Tones, rc.Tx, rc.Block, rc.Req
	monoFont := a.monoFontFamily()
	monoTiny := a.scaledCardMonoFont(10)
	monoSmall := a.scaledCardMonoFont(10.5)
	monoMedium := a.scaledCardMonoFont(11.5)
	rows, _, _, _ := parseFileChangeDiffRows(agentsvc.FileChangeMeta{
		Path:     prev.ch.Path,
		Kind:     prev.ch.Kind,
		MovePath: prev.ch.MovePath,
		Diff:     prev.ch.Diff,
	})
	var microRows []agentDiffRow
	totalChanged := 0
	for _, r := range rows {
		if r.kind == "add" || r.kind == "del" {
			totalChanged++
			if len(microRows) < 4 {
				microRows = append(microRows, r)
			}
		}
	}
	if len(microRows) == 0 {
		for _, r := range rows {
			if r.kind == "ctx" {
				microRows = append(microRows, r)
				if len(microRows) >= 4 {
					break
				}
			}
		}
	}
	if len(microRows) == 0 {
		return
	}
	previewBox := ui.ButtonBase(c.Key("fc-micro-preview-"+req.ID)).FillWidth().Padding(6, 7).
		Column().Gap(3).AlignItems(ui.Stretch).Justify(ui.Start).MinWidth(0).
		Label(prev.rel + " — " + tx.AgentReqViewDiff())
	hovered := previewBox.Hovered()
	agentPixelBracketSurface(previewBox, dark, p, tones, hovered)
	previewBox.OnClick(func() {
		if prev.canOpen {
			a.openFilePreviewFromBlock(blk.ID, prev.rootFound, prev.target)
		} else {
			a.actionBlockedToast(tx.AgentReqViewDiff(), tx.AgentOpenFileBlocked())
		}
	})
	previewBox.Children(func() {
		ui.Column(c.Key("fc-micro-hunk-" + req.ID)).FillWidth().Gap(0).Clip().Radius(4).MinWidth(0).Children(func() {
			for idx, r := range microRows {
				ln := r.newLine
				sign := " "
				signCol := tones.Tertiary
				codeCol := tones.Secondary
				rowTint := ui.Color{}
				code := strings.TrimPrefix(r.raw, " ")
				switch r.kind {
				case "add":
					sign = "+"
					signCol = p.Success
					codeCol = p.Text
					rowTint = p.Success.Alpha(0.068)
					code = strings.TrimPrefix(r.raw, "+")
				case "del":
					ln = r.oldLine
					sign = "-"
					signCol = p.Danger
					codeCol = p.Text.Mix(p.Danger, 0.25)
					rowTint = p.Danger.Alpha(0.068)
					code = strings.TrimPrefix(r.raw, "-")
				}
				if code == "" {
					code = " "
				}
				lnText := ""
				if ln > 0 {
					lnText = strconv.Itoa(ln)
				}
				lineRow := ui.Row(c.Key("fc-micro-line-"+strconv.Itoa(idx))).FillWidth().Padding(2.2, 6).Gap(5).
					AlignItems(ui.Center).MinWidth(0)
				if rowTint.A > 0 {
					lineRow.Background(rowTint)
				}
				lineRow.Children(func() {
					ui.Row(c).Width(16).Shrink(0).Justify(ui.End).Children(func() {
						ui.Text(c, lnText).Font(monoFont).FontSize(monoTiny).
							TextColor(tones.Tertiary).FontFeatures("tnum").SingleLine()
					})
					ui.Row(c).Width(10).Shrink(0).Justify(ui.Center).Children(func() {
						ui.Text(c, sign).Font(monoFont).FontSize(monoMedium).FontWeight(600).
							TextColor(signCol).SingleLine()
					})
					ui.Text(c, code).Font(monoFont).FontSize(monoMedium).
						TextColor(codeCol).SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
				})
			}
		})
		if overflow := totalChanged - len(microRows); overflow > 0 {
			ui.Row(c.Key("fc-micro-more")).FillWidth().Padding(0, 6).Gap(5).AlignItems(ui.Center).MinWidth(0).Children(func() {
				ui.Box(c).Width(31).Height(1).Shrink(0)
				ui.Text(c, "… +"+strconv.Itoa(overflow)).Font(monoFont).FontSize(monoSmall).
					TextColor(tones.Tertiary).FontFeatures("tnum").SingleLine()
			})
		}
	})
}

func (a *app) renderAgentPermissionsApprovalBody(c *ui.Context, rc agentReqRenderCtx) {
	dark, p, tones, surf, tx, pv, st, req, sessionID, submitting, disableMotion :=
		rc.dark(), rc.Palette, rc.Tones, rc.Surface, rc.Tx, rc.Pane, rc.Deck, rc.Req, rc.SessionID, rc.Submitting, rc.DisableMotion
	renderPermChip := func(key string, ic iconRef, icCol, bg, border, fg ui.Color, text string, mono bool) {
		box := ui.Row(c.Key(key)).Padding(3, 8).Radius(6).Gap(5).AlignItems(ui.Center).
			Background(bg).MaxWidthPercent(100).MinWidth(0)
		if border.A > 0 {
			box.Border(0.5, border)
		}
		box.Children(func() {
			ic.standardView(c, icCol).Shrink(0)
			txt := ui.Text(c, text).FontSize(a.scaledCardMonoFont(11)).FontWeight(500).TextColor(fg).
				SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			if mono {
				txt.Font(a.monoFontFamily())
			}
		})
	}

	ui.Column(c.Key("req-perm-body")).FillWidth().Padding(5, 14, 10, 14).Gap(8).MinWidth(0).Children(func() {
		if reason := strings.TrimSpace(req.Reason); reason != "" {
			if approvalTextNeedsSpecialRender(reason) {
				a.renderApprovalText(c, p, tones, tx, approvalTextRenderOpts{
					Key: "req-perm-reason-" + req.ID, Text: reason, FontSize: 12, TextColor: tones.Secondary,
				}).FillWidth()
			} else {
				ui.Text(c, reason).FontSize(12).TextColor(tones.Secondary).FillWidth().MinWidth(0)
			}
		}

		if req.Permissions != nil {
			pm := req.Permissions
			if len(pm.ReadRoots) > 0 || len(pm.WriteRoots) > 0 || len(pm.NetworkHosts) > 0 || len(pm.MacOSSummary) > 0 {
				ui.Row(c.Key("req-perm-chips")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
					for i, root := range pm.ReadRoots {
						renderPermChip("perm-r-"+strconv.Itoa(i), fileDocIcon, p.InfoOnContainer, p.InfoContainer, p.Info.Alpha(0.28), p.InfoOnContainer, pathfmt.ShortenHome(root), true)
					}
					for i, root := range pm.WriteRoots {
						renderPermChip("perm-w-"+strconv.Itoa(i), agentDiffIcon, p.AccentOnContainer, p.AccentContainer, p.Accent.Alpha(0.26), p.AccentOnContainer, pathfmt.ShortenHome(root), true)
					}
					for i, host := range pm.NetworkHosts {
						renderPermChip("perm-n-"+strconv.Itoa(i), globeIcon, p.AccentOnContainer, p.AccentContainer, p.Accent.Alpha(0.28), p.AccentOnContainer, host, true)
					}
					for i, note := range pm.MacOSSummary {
						renderPermChip("perm-m-"+strconv.Itoa(i), infoIcon, tones.Secondary, surf.SegmentTrackBg, tones.CardBorder, p.Text, note, false)
					}
				})
			}
		}

		ui.Row(c.Key("req-perm-footer")).FillWidth().Margin(3, 0, 0, 0).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
			decBtn := agentReqActionButton(c, agentReqButtonOpts{
				Palette: p, Tones: tones, Surface: surf,
				Key: "perm-decline", Label: tx.AgentReqDecline(),
				Danger: true, Disabled: submitting, DisableMotion: disableMotion,
				OnClick: func() {
					a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
						Action:             "decline",
						HandlerAttribution: "user",
					})
				},
			}).Margin(0, 0, 0, -7)
			decBtn.Children(func() {
				fg := tones.Secondary
				if !submitting && (decBtn.Hovered() || decBtn.Pressed()) {
					fg = p.DangerOnContainer
				}
				ui.Text(c, tx.AgentReqDecline()).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
				agentRenderKeycap(c, dark, p, tones, "Esc", false)
			})

			ui.Box(c).Grow(1).MinWidth(4)

			ui.Row(c.Key("req-perm-allow-group")).Wrap().Gap(6).AlignItems(ui.Center).Justify(ui.End).Shrink(1).MinWidth(0).Children(func() {
				canSessionScope := req.AllowSessionScope
				if !canSessionScope {
					pv.reqDeck.reqScopeSession = false
				}
				if canSessionScope {
					scopeGroupH := float32(26)
					scopeBtnH := float32(22)
					if a.useTouchUI(c) {
						scopeGroupH = 40
						scopeBtnH = 36
					}
					scopeGroup := ui.Row(c.Key("perm-scope-group")).Height(scopeGroupH).Padding(2).Radius(9).Gap(2).AlignItems(ui.Center).Shrink(0)
					agentTrayFieldSurface(scopeGroup, dark, p, tones, false, false)
					scopeGroup.Children(func() {
						scopes := []struct {
							key      string
							label    string
							selected bool
							session  bool
						}{
							{key: "perm-scope-turn", label: tx.AgentReqScopeTurn(), selected: !pv.reqDeck.reqScopeSession, session: false},
							{key: "perm-scope-session", label: tx.AgentReqScopeSession(), selected: pv.reqDeck.reqScopeSession, session: true},
						}
						for _, sc := range scopes {
							item := sc
							btn := ui.ButtonBase(c.Key(item.key)).Height(scopeBtnH).Padding(0, 10).Radius(7).Center().
								Label(item.label).AccessSelected(item.selected).Disabled(submitting)
							if item.selected {
								if dark {
									btn.Background(ui.RGB(255, 255, 255).Alpha(0.14)).Border(0.5, ui.RGB(255, 255, 255).Alpha(0.16))
								} else {
									btn.Background(surf.SegmentActiveBg)
								}
							} else if btn.Pressed() {
								btn.Background(p.Pressed)
							} else if touchHover(c, btn) {
								btn.Background(surf.RowHover)
							}
							if !submitting {
								applyTouchPressScale(c, btn, 0.95, disableMotion)
							}
							btn.Children(func() {
								fg := tones.Secondary
								if item.selected {
									fg = surf.SegmentActiveFg
								}
								ui.Text(c, item.label).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine()
							})
							btn.OnClick(func() {
								a.touchHapticSelection(c)
								pv.reqDeck.reqScopeSession = item.session
							})
						}
					})
				}

				allowLabel := tx.AgentReqAllowOnce()
				if canSessionScope && pv.reqDeck.reqScopeSession {
					allowLabel = tx.AgentReqAllowSession()
				}
				allowBtn := agentReqActionButton(c, agentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf,
					Key: "perm-allow", Label: allowLabel,
					Primary: true, Disabled: submitting, DisableMotion: disableMotion,
					OnClick: func() {
						scope := "turn"
						if canSessionScope && pv.reqDeck.reqScopeSession {
							scope = "session"
						}
						st.triggerBurst(c, disableMotion)
						a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
							Action:             "accept",
							GrantScope:         scope,
							HandlerAttribution: "user",
						})
					},
				})
				allowBtn.Draw(func(_ *ui.Painter, r ui.Rect) {
					if st != nil && !st.anim.animatingOut {
						st.primaryBtnBounds = r
					}
				})
				allowBtn.Children(func() {
					ui.Text(c, allowLabel).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
					agentRenderKeycap(c, dark, p, tones, "↩", true)
				})
			})
		})
	})
}
