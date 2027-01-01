package approvals

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

type reqRenderCtx struct {
	Theme         *ui.Theme
	Palette       kit.Palette
	Tones         kit.AgentTones
	Surface       kit.AgentSurfaceSpec
	Tx            locales.Messages
	BlockID       string
	Draft         DraftState
	Deck          *DeckState
	Req           agentproto.PendingRequest
	SessionID     string
	TransView     reqTranslationView
	Submitting    bool
	DisableMotion bool
}

func cleanAgentLabel(source string) string {
	return strings.TrimSpace(agentproto.CleanSubagentResultPreview(citation.PromptDisplayText(source), 0))
}

// subagentAttributionBadge labels a request with the subagent that raised it.
// A stored subagent title can be a placeholder derived from a prompt, so it
// gets the same display cleanup as any other prompt excerpt.
func subagentAttributionBadge(tx locales.Messages, subagentTitle string) string {
	subTitle := kit.FirstNonEmptyString(strings.TrimSpace(citation.PromptDisplayText(subagentTitle)), tx.AgentSubagentLabel())
	return tx.AgentSubagentAttributionBadge(subTitle)
}

func (ctrl *Controller) renderAgentPillContent(c *ui.Context, blockID, source string, fg ui.Color, tnum bool) {
	if md, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
		BlockID: blockID, Source: source, Style: AgentMarkdownPreviewStyle,
		Tone: fg, ToneOverride: true, MaxLines: 1,
	}); ok {
		md.Shrink(1).MinWidth(0)
		return
	}
	txt := ui.Text(c, cleanAgentLabel(source)).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
	if tnum {
		txt.FontFeatures("tnum")
	}
}

type agentPillBadgeOpts struct {
	BlockID string
	Key     string
	Source  string
	Bg      ui.Color
	Border  ui.Color
	Fg      ui.Color
	Tnum    bool
}

func (ctrl *Controller) renderAgentPillBadge(c *ui.Context, opts agentPillBadgeOpts) {
	box := ui.Box(c.Key(opts.Key)).Padding(2, 7).Radius(5).Background(opts.Bg).Shrink(0)
	if opts.Border.A > 0 {
		box.Border(0.5, opts.Border)
	}
	box.Children(func() {
		ctrl.renderAgentPillContent(c, opts.BlockID, opts.Source, opts.Fg, opts.Tnum)
	})
}

// renderApprovalReason renders the natural-language reason attached to an
// approval request as agent prose. Command text, paths, and JSON keep their
// dedicated monospace renderers.
func (ctrl *Controller) renderApprovalReason(c *ui.Context, rc reqRenderCtx, key string, size float32) {
	reasonPrimary, reasonRail := ctrl.translatedReasonDisplay(rc.TransView, rc.Req)
	if reasonPrimary == "" {
		return
	}
	if kit.ApprovalTextNeedsSpecialRender(reasonPrimary) {
		ui.Column(c.Key(key + "-both")).FillWidth().MinWidth(0).Children(func() {
			kit.RenderApprovalText(c, rc.Palette, rc.Tones, rc.Tx, kit.ApprovalTextRenderOpts{
				Key: key, Text: reasonPrimary, FontSize: size, TextColor: rc.Tones.Secondary,
			}).FillWidth()
			ctrl.renderBilingualSubtextRail(c, translatedMarkdownBlockOpts{
				Theme: rc.Theme, Palette: rc.Palette, Tones: rc.Tones,
				BlockID: rc.BlockID, RailZh: reasonRail, RailGap: 4, RailStyle: AgentMarkdownCardStyle,
			}, key+"-zh")
		})
		return
	}
	ctrl.renderTranslatedTextBlock(c, translatedMarkdownBlockOpts{
		Theme:       rc.Theme,
		Palette:     rc.Palette,
		Tones:       rc.Tones,
		BlockID:     rc.BlockID,
		Key:         key,
		Primary:     reasonPrimary,
		RailZh:      reasonRail,
		Style:       AgentMarkdownCardStyle,
		RailStyle:   AgentMarkdownCardStyle,
		PrimaryTone: rc.Tones.Secondary,
		PrimarySize: size,
	})
}

func (rc reqRenderCtx) dark() bool {
	return rc.Theme != nil && rc.Theme.Dark
}

type approveDeclineOpts struct {
	Prefix         string
	SessionID      string
	ReqID          string
	AllowSession   bool
	SessionWarning string
	RuleAction     string
}

// RequestTitle is what a request is about in a few words.
func RequestTitle(tx locales.Messages, req agentproto.PendingRequest) string {
	if title, ok := controlMCPConfirmationTitle(tx, req); ok {
		return title
	}
	switch req.Kind {
	case agentproto.PendingRequestFileChange:
		return tx.AgentReqFileChangeTitle()
	case agentproto.PendingRequestPermissions:
		return tx.AgentReqPermissionsTitle()
	case agentproto.PendingRequestUserInput:
		return tx.AgentReqUserInputTitle()
	case agentproto.PendingRequestDynamicToolCall:
		return tx.AgentReqDynamicToolTitle()
	case agentproto.PendingRequestMcpElicitation:
		if req.ToolName != "" {
			return tx.AgentReqToolTitle()
		}
	}
	return tx.AgentReqCommandTitle()
}

func (ctrl *Controller) renderPendingRequestCard(
	c *ui.Context, rc reqRenderCtx, queueLen int, closing bool,
) {
	t, p, tones, tx, req := rc.Theme, rc.Palette, rc.Tones, rc.Tx, rc.Req
	surf := ctrl.host.Surfaces(t, p)
	rc.Surface = surf

	hdrTitle := RequestTitle(tx, req)

	trayBg := p.Text.Alpha(0.024)
	if t.Dark {
		trayBg = ui.RGB(255, 255, 255).Alpha(0.032)
	}

	var activeQHeader string
	showQStep := false
	qStepCur, qStepTotal := 1, 0
	if req.Kind == agentproto.PendingRequestUserInput && len(req.Questions) > 0 {
		qIdx := rc.Draft.clampQuestionIdx(len(req.Questions))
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

	submitting := closing || rc.Draft.submitting() || ctrl.host.RequestInFlight(req.ID)
	sessionID := kit.FirstNonEmptyString(req.SessionID, rc.SessionID)
	rc.Submitting = submitting
	rc.SessionID = sessionID
	rc.TransView = ctrl.resolveRequestTranslation(sessionID, req, !closing)

	if req.Kind == agentproto.PendingRequestUserInput && len(req.Questions) > 0 {
		qIdx := rc.Draft.clampQuestionIdx(len(req.Questions))
		hdrP, hdrRail, _, _ := ctrl.translatedQuestionDisplay(rc.TransView, qIdx, req.Questions[qIdx])
		if hdrRail != "" {
			activeQHeader = hdrRail
		} else {
			activeQHeader = hdrP
		}
	}

	card := ui.Column(c.Key("req-card-" + req.ID)).FillWidth().MinWidth(0).
		Focusable().Role(ui.RoleRegion).Label(hdrTitle)
	card.Draw(func(pt *ui.Painter, r ui.Rect) {
		kit.DrawTrayPixelBackgroundAndHeader(pt, r, trayBg, 34, rightReserve, t.Dark, p)
	})

	card.Children(func() {
		hdr := ui.Row(c.Key("req-card-hdr-"+req.ID)).FillWidth().Padding(10, 14, 5, 14).Gap(6).
			Wrap().AlignItems(ui.Center)
		hdr.Children(func() {
			ui.Row(c.Key("req-card-title-" + req.ID)).Gap(7).AlignItems(ui.Center).Grow(1).Shrink(1).MinWidth(120).Children(func() {
				kit.RenderPixelPendingBeacon(c, 14, kit.WaitingColor(t.Dark))
				ui.Text(c, hdrTitle).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text.Alpha(0.90)).
					SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			})
			hasSubagent := req.SubagentSessionID != "" || strings.TrimSpace(req.SubagentTitle) != ""
			hasBadges := hasSubagent ||
				(req.Kind == agentproto.PendingRequestDynamicToolCall && strings.TrimSpace(req.ToolNamespace) != "") ||
				activeQHeader != "" || req.ForwardedToDispatcher || showQStep || queueLen > 1
			if hasBadges {
				ui.Row(c.Key("req-card-badges-" + req.ID)).Gap(6).AlignItems(ui.Center).Wrap().Shrink(0).Children(func() {
					if hasSubagent {
						badgeText := subagentAttributionBadge(tx, req.SubagentTitle)
						if req.SubagentSessionID != "" {
							btn := ui.ButtonBase(c.Key("req-subagent-badge-"+req.ID)).Height(20).Padding(0, 7).
								Radius(99).Center().Label(cleanAgentLabel(badgeText)).Tooltip(tx.AgentSubagentOpenHint()).
								Background(p.Accent.Alpha(0.12)).Border(0.5, p.Accent.Alpha(0.28))
							if btn.Hovered() {
								btn.Background(p.Accent.Alpha(0.20))
							}
							btn.Children(func() {
								ctrl.renderAgentPillContent(c, rc.BlockID, badgeText, p.Accent, false)
							})
							btn.OnClick(func() {
								ctrl.host.OpenSubagentPane(req.SubagentSessionID, rc.BlockID)
								c.Services().Invalidate()
							})
						} else {
							ctrl.renderAgentPillBadge(c, agentPillBadgeOpts{
								BlockID: rc.BlockID, Key: "req-subagent-badge-" + req.ID, Source: badgeText,
								Bg: p.Accent.Alpha(0.12), Border: p.Accent.Alpha(0.28), Fg: p.Accent,
							})
						}
					}
					if req.Kind == agentproto.PendingRequestDynamicToolCall && strings.TrimSpace(req.ToolNamespace) != "" {
						kit.AgentReqPillBadge(c, surf.SegmentTrackBg, tones.CardBorder, tones.Secondary, req.ToolNamespace, false)
					}
					if activeQHeader != "" {
						ctrl.renderAgentPillBadge(c, agentPillBadgeOpts{
							BlockID: rc.BlockID, Key: "req-q-header-badge-" + req.ID, Source: activeQHeader,
							Bg: p.AccentContainer, Border: p.Accent.Alpha(0.24), Fg: p.AccentOnContainer,
						})
					}
					if req.ForwardedToDispatcher {
						kit.AgentReqPillBadge(c, p.InfoContainer, p.Info.Alpha(0.28), p.InfoOnContainer, tx.AgentReqForwardedDispatcher(), false)
					}
					if showQStep {
						kit.AgentReqPillBadge(c, surf.SegmentTrackBg, tones.CardBorder, tones.Secondary,
							tx.AgentReqQueueBadge(qStepCur, qStepTotal), true)
					}
					if queueLen > 1 {
						kit.AgentReqPillBadge(c, surf.SegmentTrackBg, tones.CardBorder, tones.Secondary, tx.AgentReqQueueBadge(1, queueLen), true)
					}
				})
			}
		})

		switch {
		case isControlMCPConfirmation(req):
			ctrl.renderControlMCPConfirmBody(c, rc)
		case req.Kind == agentproto.PendingRequestCommandExecution:
			ctrl.renderCommandApprovalBody(c, rc)
		case req.Kind == agentproto.PendingRequestFileChange:
			ctrl.renderFileChangeApprovalBody(c, rc)
		case req.Kind == agentproto.PendingRequestPermissions:
			ctrl.renderPermissionsApprovalBody(c, rc)
		case req.Kind == agentproto.PendingRequestUserInput:
			ctrl.renderUserInputBody(c, rc)
		case req.Kind == agentproto.PendingRequestDynamicToolCall:
			ctrl.renderDynamicToolCallBody(c, rc)
		}

		ui.Box(c).Height(0.5).FillWidth().Background(tones.CardBorder)
	})
}

func (ctrl *Controller) renderCommandApprovalBody(c *ui.Context, rc reqRenderCtx) {
	dark, p, tones, tx, req := rc.dark(), rc.Palette, rc.Tones, rc.Tx, rc.Req
	monoFont := ctrl.host.MonoFontFamily()
	monoReg := ctrl.host.ScaledCardMonoFont(kit.FontCaption)
	ui.Column(c.Key("req-cmd-body")).FillWidth().Padding(5, 14, 10, 14).Gap(7).MinWidth(0).Children(func() {
		ctrl.renderApprovalReason(c, rc, "req-cmd-reason-"+req.ID, ctrl.host.ScaledDocFont(kit.FontLabel))

		ctrl.renderCommandDetails(c, rc)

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
				act := kit.FirstNonEmptyString(strings.TrimSpace(req.NetworkPolicyAmendment.Action), "allow")
				ruleText = act + " " + strings.TrimSpace(req.NetworkPolicyAmendment.Host)
			}
			ruleRow := ui.Row(c.Key("req-cmd-rule-"+req.ID)).FillWidth().Padding(5, 8).Radius(7).Gap(6).
				AlignItems(ui.Center).MinWidth(0)
			kit.AgentTrayFieldSurface(ruleRow, dark, p, tones, false, false)
			ruleRow.Children(func() {
				kit.AgentReqPillBadge(c, p.AccentContainer, p.Accent.Alpha(0.24), p.AccentOnContainer, tx.AgentReqSuggestedRule(), false)
				ui.Text(c, ruleText).Font(monoFont).FontSize(monoReg).TextColor(p.Text).
					SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
			})
		}

		if len(req.PushHooks) > 0 {
			renderSessionScopeWarningRow(c, p, "req-cmd-push-hooks-"+req.ID, tx.AgentReqPushHooksWarningFmt(strings.Join(req.PushHooks, ", ")))
		}
		if req.AllowSessionScope && strings.TrimSpace(req.SessionScopeWarning) != "" {
			renderSessionScopeWarningRow(c, p, "req-cmd-warn-"+req.ID, strings.TrimSpace(req.SessionScopeWarning))
		}

		ctrl.renderApproveDeclineFooter(c, rc, approveDeclineOpts{
			Prefix:         "cmd",
			SessionID:      rc.SessionID,
			ReqID:          req.ID,
			AllowSession:   req.AllowSessionScope,
			SessionWarning: req.SessionScopeWarning,
			RuleAction:     ruleAction,
		})
	})
}

// renderCommandDetails shows where a command runs and the command itself.
func (ctrl *Controller) renderCommandDetails(c *ui.Context, rc reqRenderCtx) {
	dark, p, tones, tx, st, req := rc.dark(), rc.Palette, rc.Tones, rc.Tx, rc.Deck, rc.Req
	monoFont := ctrl.host.MonoFontFamily()
	monoSmall := ctrl.host.ScaledCardMonoFont(kit.FontCaption)
	monoReg := ctrl.host.ScaledCardMonoFont(kit.FontCaption)
	monoCode := ctrl.host.ScaledCardMonoFont(kit.FontLabel)
	if strings.TrimSpace(req.Cwd) != "" || req.NetworkHost != "" || req.NetworkProtocol != "" {
		ui.Row(c.Key("req-cmd-meta")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
			if strings.TrimSpace(req.Cwd) != "" {
				cwdRow := ui.Row(c.Key("req-cmd-cwd")).Padding(3, 7).Radius(5).Gap(5).AlignItems(ui.Center).
					MaxWidthPercent(100).MinWidth(0)
				kit.AgentTrayFieldSurface(cwdRow, dark, p, tones, false, false)
				cwdRow.Children(func() {
					ctrl.host.FolderIcon().StandardView(c, tones.Secondary).Shrink(0)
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
					kit.GlobeIcon.StandardView(c, p.AccentOnContainer).Shrink(0)
					ui.Text(c, netLabel).Font(monoFont).FontSize(monoSmall).FontWeight(kit.WeightMedium).
						TextColor(p.AccentOnContainer).SingleLine()
				})
			}
		})
	}

	cmdText := strings.TrimSpace(req.Command)
	if cmdText != "" {
		sc := ui.Scroll(c.Key("cmd-scroll-"+req.ID)).FillWidth().MaxHeight(108).
			TrackScroll(st.scrollForCommand(req.ID)).ScrollbarAxes(false, true).
			ScrollbarStyle(kit.AgentReqScrollbarStyle(tones)).MinWidth(0)
		kit.AgentPixelBracketSurface(sc, dark, p, tones, false)
		sc.Children(func() {
			ui.Row(c).FillWidth().Padding(8, 10).Gap(7).AlignItems(ui.Start).MinWidth(0).Children(func() {
				ui.Text(c, "$").Font(monoFont).FontSize(monoCode).FontWeight(kit.WeightStrong).
					TextColor(p.Accent).SingleLine().Shrink(0)
				kit.RenderApprovalText(c, p, tones, tx, kit.ApprovalTextRenderOpts{
					Key: "req-cmd-text-" + req.ID, Text: cmdText, Font: monoFont, FontSize: monoCode, TextColor: p.Text,
				})
			})
		})
	}
}

func renderSessionScopeWarningRow(c *ui.Context, p kit.Palette, key, warning string) {
	ui.Row(c.Key(key)).FillWidth().Padding(6, 9).Radius(7).Gap(7).AlignItems(ui.Start).MinWidth(0).
		Background(p.WarningContainer).Border(0.5, p.Warning.Alpha(0.32)).Children(func() {
		kit.InfoIcon.StandardView(c, p.WarningOnContainer).Margin(1, 0, 0, 0).Shrink(0)
		ui.Text(c, warning).FontSize(kit.FontLabel).TextColor(p.WarningOnContainer).Grow(1).MinWidth(0).Selectable()
	})
}

func (ctrl *Controller) renderApproveDeclineFooter(c *ui.Context, rc reqRenderCtx, opts approveDeclineOpts) {
	p, tones, surf, tx, st, submitting, disableMotion :=
		rc.Palette, rc.Tones, rc.Surface, rc.Tx, rc.Deck, rc.Submitting, rc.DisableMotion
	prefix, sessionID, reqID, allowSession, sessionWarning, ruleAction :=
		opts.Prefix, opts.SessionID, opts.ReqID, opts.AllowSession, opts.SessionWarning, opts.RuleAction
	dark := c.Theme().Dark
	ui.Row(c.Key("req-" + prefix + "-actions")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
		decBtn := kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
			Palette: p, Tones: tones, Surface: surf,
			Key: prefix + "-decline", Label: tx.AgentReqDecline(),
			Danger: true, Disabled: submitting, DisableMotion: disableMotion,
			OnClick: func() {
				ctrl.host.RespondRequest(sessionID, reqID, agentproto.RequestDecision{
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
			ui.Text(c, tx.AgentReqDecline()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
			kit.AgentRenderKeycap(c, dark, p, tones, "Esc", false)
		})

		ui.Box(c).Grow(1).MinWidth(4)

		ui.Row(c.Key("req-" + prefix + "-allow-group")).Wrap().Gap(6).AlignItems(ui.Center).Justify(ui.End).Shrink(1).MinWidth(0).Children(func() {
			if allowSession && ruleAction != "" {
				ruleBtn := kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf,
					Key: prefix + "-allow-rule", Label: tx.AgentReqAllowAlwaysRule(),
					Disabled: submitting, DisableMotion: disableMotion,
					OnClick: func() {
						ctrl.host.RespondRequest(sessionID, reqID, agentproto.RequestDecision{
							Action:             ruleAction,
							GrantScope:         "session",
							HandlerAttribution: "user",
						})
					},
				})
				ruleBtn.Children(func() {
					ui.Text(c, tx.AgentReqAllowAlwaysRule()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
				})
			}

			if allowSession {
				sessBtn := kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf,
					Key: prefix + "-allow-session", Label: tx.AgentReqAllowSession(),
					Disabled: submitting, DisableMotion: disableMotion,
					OnClick: func() {
						ctrl.host.RespondRequest(sessionID, reqID, agentproto.RequestDecision{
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
					ui.Text(c, tx.AgentReqAllowSession()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
				})
			}

			allowBtn := kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
				Palette: p, Tones: tones, Surface: surf,
				Key: prefix + "-allow-once", Label: tx.AgentReqAllowOnce(),
				Primary: true, Disabled: submitting, DisableMotion: disableMotion,
				OnClick: func() {
					st.triggerBurst(c, disableMotion)
					ctrl.host.RespondRequest(sessionID, reqID, agentproto.RequestDecision{
						Action:             "accept",
						HandlerAttribution: "user",
					})
				},
			})
			allowBtn.Draw(func(_ *ui.Painter, r ui.Rect) {
				if st != nil && !st.approvalAnim.animatingOut {
					st.primaryBtnBounds = r
				}
			})
			allowBtn.Children(func() {
				ui.Text(c, tx.AgentReqAllowOnce()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.AccentOnSolid).SingleLine()
				ctrl.renderReturnKeycap(c, rc)
			})
		})
	})
}

// renderPermissionDetails shows the folders, hosts and system rights a request wants.
func (ctrl *Controller) renderPermissionDetails(c *ui.Context, rc reqRenderCtx) {
	p, tones, surf, req := rc.Palette, rc.Tones, rc.Surface, rc.Req
	renderPermChip := func(key string, ic kit.IconRef, icCol, bg, border, fg ui.Color, text string, mono bool) {
		box := ui.Row(c.Key(key)).Padding(3, 8).Radius(6).Gap(5).AlignItems(ui.Center).
			Background(bg).MaxWidthPercent(100).MinWidth(0)
		if border.A > 0 {
			box.Border(0.5, border)
		}
		box.Children(func() {
			ic.StandardView(c, icCol).Shrink(0)
			txt := ui.Text(c, text).FontSize(ctrl.host.ScaledCardMonoFont(kit.FontCaption)).FontWeight(kit.WeightMedium).TextColor(fg).
				SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			if mono {
				txt.Font(ctrl.host.MonoFontFamily())
			}
		})
	}
	if req.Permissions != nil {
		pm := req.Permissions
		if len(pm.ReadRoots) > 0 || len(pm.WriteRoots) > 0 || len(pm.NetworkHosts) > 0 || len(pm.MacOSSummary) > 0 {
			ui.Row(c.Key("req-perm-chips")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
				for i, root := range pm.ReadRoots {
					renderPermChip("perm-r-"+strconv.Itoa(i), kit.FileDocIcon, p.InfoOnContainer, p.InfoContainer, p.Info.Alpha(0.28), p.InfoOnContainer, pathfmt.ShortenHome(root), true)
				}
				for i, root := range pm.WriteRoots {
					renderPermChip("perm-w-"+strconv.Itoa(i), kit.DiffIcon, p.AccentOnContainer, p.AccentContainer, p.Accent.Alpha(0.26), p.AccentOnContainer, pathfmt.ShortenHome(root), true)
				}
				for i, host := range pm.NetworkHosts {
					renderPermChip("perm-n-"+strconv.Itoa(i), kit.GlobeIcon, p.AccentOnContainer, p.AccentContainer, p.Accent.Alpha(0.28), p.AccentOnContainer, host, true)
				}
				for i, note := range pm.MacOSSummary {
					renderPermChip("perm-m-"+strconv.Itoa(i), kit.InfoIcon, tones.Secondary, surf.SegmentTrackBg, tones.CardBorder, p.Text, note, false)
				}
			})
		}
	}
}

func (ctrl *Controller) renderPermissionsApprovalBody(c *ui.Context, rc reqRenderCtx) {
	dark, p, tones, surf, tx, draft, st, req, sessionID, submitting, disableMotion :=
		rc.dark(), rc.Palette, rc.Tones, rc.Surface, rc.Tx, rc.Draft, rc.Deck, rc.Req, rc.SessionID, rc.Submitting, rc.DisableMotion
	ui.Column(c.Key("req-perm-body")).FillWidth().Padding(5, 14, 10, 14).Gap(8).MinWidth(0).Children(func() {
		ctrl.renderApprovalReason(c, rc, "req-perm-reason-"+req.ID, kit.FontLabel)

		ctrl.renderPermissionDetails(c, rc)

		ui.Row(c.Key("req-perm-footer")).FillWidth().Margin(3, 0, 0, 0).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
			decBtn := kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
				Palette: p, Tones: tones, Surface: surf,
				Key: "perm-decline", Label: tx.AgentReqDecline(),
				Danger: true, Disabled: submitting, DisableMotion: disableMotion,
				OnClick: func() {
					ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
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
				ui.Text(c, tx.AgentReqDecline()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
				kit.AgentRenderKeycap(c, dark, p, tones, "Esc", false)
			})

			ui.Box(c).Grow(1).MinWidth(4)

			ui.Row(c.Key("req-perm-allow-group")).Wrap().Gap(6).AlignItems(ui.Center).Justify(ui.End).Shrink(1).MinWidth(0).Children(func() {
				canSessionScope := req.AllowSessionScope
				if !canSessionScope {
					draft.setScopeSession(false)
				}
				if canSessionScope {
					scopeGroupH := float32(26)
					scopeBtnH := float32(22)
					if ctrl.host.UseTouchUI(c) {
						scopeGroupH = 40
						scopeBtnH = 36
					}
					scopeGroup := ui.Row(c.Key("perm-scope-group")).Height(scopeGroupH).Padding(2).Radius(9).Gap(2).AlignItems(ui.Center).Shrink(0)
					kit.AgentTrayFieldSurface(scopeGroup, dark, p, tones, false, false)
					scopeGroup.Children(func() {
						scopes := []struct {
							key      string
							label    string
							selected bool
							session  bool
						}{
							{key: "perm-scope-turn", label: tx.AgentReqScopeTurn(), selected: !draft.scopeSession(), session: false},
							{key: "perm-scope-session", label: tx.AgentReqScopeSession(), selected: draft.scopeSession(), session: true},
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
							} else if kit.TouchHover(c, btn) {
								btn.Background(surf.RowHover)
							}
							if !submitting {
								kit.ApplyTouchPressScale(c, btn, 0.95, disableMotion)
							}
							btn.Children(func() {
								fg := tones.Secondary
								if item.selected {
									fg = surf.SegmentActiveFg
								}
								ui.Text(c, item.label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
							})
							btn.OnClick(func() {
								ctrl.host.TouchHapticSelection(c)
								draft.setScopeSession(item.session)
							})
						}
					})
				}

				allowLabel := tx.AgentReqAllowOnce()
				if canSessionScope && draft.scopeSession() {
					allowLabel = tx.AgentReqAllowSession()
				}
				allowBtn := kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf,
					Key: "perm-allow", Label: allowLabel,
					Primary: true, Disabled: submitting, DisableMotion: disableMotion,
					OnClick: func() {
						scope := "turn"
						if canSessionScope && draft.scopeSession() {
							scope = "session"
						}
						st.triggerBurst(c, disableMotion)
						ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
							Action:             "accept",
							GrantScope:         scope,
							HandlerAttribution: "user",
						})
					},
				})
				allowBtn.Draw(func(_ *ui.Painter, r ui.Rect) {
					if st != nil && !st.approvalAnim.animatingOut {
						st.primaryBtnBounds = r
					}
				})
				allowBtn.Children(func() {
					ui.Text(c, allowLabel).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.AccentOnSolid).SingleLine()
					ctrl.renderReturnKeycap(c, rc)
				})
			})
		})
	})
}

// renderToolArguments shows what a tool call gets.
func (ctrl *Controller) renderToolArguments(c *ui.Context, rc reqRenderCtx) {
	dark, p, tones, tx, req := rc.dark(), rc.Palette, rc.Tones, rc.Tx, rc.Req
	monoFont := ctrl.host.MonoFontFamily()
	if argsText := strings.TrimSpace(req.ToolArguments); argsText != "" {
		argsBox := ui.Box(c.Key("req-dyntool-args-"+req.ID)).FillWidth().Padding(7, 10)
		kit.AgentPixelBracketSurface(argsBox, dark, p, tones, false)
		argsBox.Children(func() {
			kit.RenderApprovalText(c, p, tones, tx, kit.ApprovalTextRenderOpts{
				Key: "req-dyntool-args-text-" + req.ID, Text: argsText, Font: monoFont, FontSize: kit.FontLabel, TextColor: tones.Secondary,
			}).FillWidth()
		})
	}
}

func (ctrl *Controller) renderDynamicToolCallBody(c *ui.Context, rc reqRenderCtx) {
	dark, p, tones, surf, tx, draft, st, req, sessionID, submitting, disableMotion :=
		rc.dark(), rc.Palette, rc.Tones, rc.Surface, rc.Tx, rc.Draft, rc.Deck, rc.Req, rc.SessionID, rc.Submitting, rc.DisableMotion
	monoFont := ctrl.host.MonoFontFamily()
	isToolPermission := strings.HasPrefix(strings.TrimSpace(req.ToolName), "mcp__") || strings.TrimSpace(req.Reason) != ""
	ui.Column(c.Key("req-dyntool-body-"+req.ID)).FillWidth().Padding(8, 14, 10, 14).Gap(8).Children(func() {
		if strings.TrimSpace(req.ToolName) != "" {
			ui.Row(c.Key("req-dyntool-meta-" + req.ID)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				kit.ExtensionIcon.StandardView(c, p.Accent).Shrink(0)
				ui.Text(c, req.ToolName).Font(monoFont).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			})
		}
		ctrl.renderApprovalReason(c, rc, "req-dyntool-reason-"+req.ID, kit.FontLabel)
		ctrl.renderToolArguments(c, rc)

		if isToolPermission {
			if req.AllowSessionScope && strings.TrimSpace(req.SessionScopeWarning) != "" {
				renderSessionScopeWarningRow(c, p, "req-dyntool-warn-"+req.ID, strings.TrimSpace(req.SessionScopeWarning))
			}
			ctrl.renderApproveDeclineFooter(c, rc, approveDeclineOpts{
				Prefix:         "dyntool",
				SessionID:      sessionID,
				ReqID:          req.ID,
				AllowSession:   req.AllowSessionScope,
				SessionWarning: req.SessionScopeWarning,
			})
			return
		}

		val := ""
		if vals := draft.answersFor("output"); len(vals) > 0 {
			val = vals[0]
		}
		inputBox := ui.Row(c.Key("req-dyntool-in-box-"+req.ID)).FillWidth().Padding(6, 9).Radius(8).AlignItems(ui.Center).MinWidth(0)
		kit.AgentTrayFieldSurface(inputBox, dark, p, tones, false, false)
		inputBox.Children(func() {
			in := ui.TextInputBase(c.Key("req-dyntool-out-"+req.ID), &val).FillWidth().MinWidth(0).
				FontSize(kit.FontBody).TextColor(p.Text).
				Placeholder(tx.AgentReqDynamicToolOutputPlaceholder()).PlaceholderColor(tones.Tertiary).
				Label(tx.AgentReqDynamicToolTitle())
			if in.Focused() {
				inputBox.Border(1, surf.ComposerFocusEdge)
			}
			in.OnChange(func() {
				if val == "" {
					draft.deleteAnswers("output")
				} else {
					draft.setAnswers("output", []string{val})
				}
			})
			in.OnSubmit(func() {
				if submitting {
					return
				}
				if val == "" {
					draft.deleteAnswers("output")
				} else {
					draft.setAnswers("output", []string{val})
				}
				st.triggerBurst(c, disableMotion)
				ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
					Action:             "accept",
					Answers:            BuildDynamicToolAnswers(draft),
					HandlerAttribution: "user",
				})
			})
			in.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEscape {
					ctrl.host.FocusComposer(c, rc.BlockID)
					return true
				}
				return false
			})
		})

		ui.Row(c.Key("req-dyntool-actions-" + req.ID)).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
			decBtn := kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
				Palette: p, Tones: tones, Surface: surf,
				Key: "dyntool-decline-" + req.ID, Label: tx.AgentReqDecline(),
				Danger: true, Disabled: submitting, DisableMotion: disableMotion,
				OnClick: func() {
					ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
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
				ui.Text(c, tx.AgentReqDecline()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
				kit.AgentRenderKeycap(c, dark, p, tones, "Esc", false)
			})

			ui.Box(c).Grow(1).MinWidth(4)

			allowBtn := kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
				Palette: p, Tones: tones, Surface: surf,
				Key: "dyntool-allow-" + req.ID, Label: tx.AgentReqDynamicToolRunAllow(),
				Primary: true, Disabled: submitting, DisableMotion: disableMotion,
				OnClick: func() {
					st.triggerBurst(c, disableMotion)
					ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
						Action:             "accept",
						Answers:            BuildDynamicToolAnswers(draft),
						HandlerAttribution: "user",
					})
				},
			})
			allowBtn.Draw(func(_ *ui.Painter, r ui.Rect) {
				if st != nil && !st.approvalAnim.animatingOut {
					st.primaryBtnBounds = r
				}
			})
			allowBtn.Children(func() {
				ui.Text(c, tx.AgentReqDynamicToolRunAllow()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.AccentOnSolid).SingleLine()
				ctrl.renderReturnKeycap(c, rc)
			})
		})
	})
}
