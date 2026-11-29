package main

import (
	"kong/internal/agentproto"
	"path/filepath"
	"strconv"
	"strings"

	"kong/locales"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

func renderSessionActionPopoverFrame(
	c *ui.Context, t *ui.Theme, surf kit.AgentSurfaceSpec, panel ui.Element,
	width float32, title string, anchor ui.Element,
) {
	shadowCol := ui.RGBA(0, 0, 0, 0.16)
	if t.Dark {
		shadowCol = ui.RGBA(0, 0, 0, 0.34)
	}
	panel.Column().
		Width(width).MaxWidthPercent(94).
		Margin(0, 0, 6, 0).Padding(12, 12, 12, 12).Gap(10).Radius(16).Clip().
		Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
		Shadow(0, 12, 34, 0, shadowCol).AttachEdgeMargin(10).
		AttachTo(anchor, ui.AnchorTopStart, ui.AnchorBottomStart).
		Label(title)
	panel.Draw(func(pt *ui.Painter, r ui.Rect) {
		if t.Dark {
			pt.Fill(ui.Rect{X: r.X + 12, Y: r.Y + 0.5, W: max(r.W-24, 0), H: 0.9}, ui.RGBA(255, 255, 255, 0.14), 0.45)
		} else {
			pt.Fill(ui.Rect{X: r.X + 12, Y: r.Y + 0.5, W: max(r.W-24, 0), H: 0.9}, ui.RGBA(255, 255, 255, 0.85), 0.45)
		}
	})
}

func (a *app) renderAgentReviewPopover(
	c *ui.Context, args agentComposerDeckArgs, anchor ui.Element,
) {
	t, p, tx, pv, sess := args.t, args.p, args.tx, args.pv, args.sess
	if pv == nil || (!pv.reqDeck.reviewPopoverOpen && !kit.IsPhoneWorkspace(c)) {
		return
	}
	surf := a.agentSurfaces(t, p)
	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{Key: "review-sheet-" + sess.ID, Open: &pv.reqDeck.reviewPopoverOpen, Title: tx.AgentReviewTitle(),
		SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder, OnOpenSheet: func() { pv.compFocus.composerFocused = false }}, func(panel ui.Element, sheet bool) {
		c.OnWindowShortcut(0, ui.KeyEscape, func() {
			pv.reqDeck.reviewPopoverOpen = false
		})
		if !sheet {
			renderSessionActionPopoverFrame(c, t, surf, panel, 360, tx.AgentReviewTitle(), anchor)
		}
		ui.Row(c.Key("review-pop-hdr")).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			agentReviewIcon.StandardView(c, p.Accent).Shrink(0)
			ui.Text(c, tx.AgentReviewTitle()).FontSize(14).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine()
		})
		a.renderAgentReviewTargetChips(c, surf, args, sheet)
		a.renderAgentReviewBody(c, surf, args)
	})
}

func (a *app) renderAgentReviewTargetChips(c *ui.Context, surf kit.AgentSurfaceSpec, args agentComposerDeckArgs, sheet bool) {
	p, tones, tx, pv := args.p, args.tones, args.tx, args.pv
	disableMotion := a.agentMotionDisabled(c)
	targets := []struct {
		kind  string
		label string
	}{
		{"uncommittedChanges", tx.AgentReviewUncommitted()},
		{"baseBranch", tx.AgentReviewBaseBranch()},
		{"commit", tx.AgentReviewCommit()},
		{"custom", tx.AgentReviewCustom()},
	}
	if pv.reqDeck.reviewTargetKind == "" {
		pv.reqDeck.reviewTargetKind = "uncommittedChanges"
	}
	tgtH := float32(24)
	if sheet || a.useTouchUI(c) {
		tgtH = 38
	}
	ui.Row(c.Key("review-targets")).FillWidth().Wrap().Gap(6).Children(func() {
		for _, opt := range targets {
			selected := pv.reqDeck.reviewTargetKind == opt.kind
			btn := ui.ButtonBase(c.Key("review-tgt-"+opt.kind)).Height(tgtH).Padding(0, 12).Radius(9).
				Center().Label(opt.label).AccessSelected(selected)
			if selected {
				btn.Background(surf.SegmentActiveBg).Border(0.5, p.Accent.Alpha(0.38))
			} else if btn.Pressed() {
				btn.Background(p.Pressed).Border(0.5, surf.PopoverBorder)
			} else if kit.TouchHover(c, btn) {
				btn.Background(surf.RowHover).Border(0.5, surf.PopoverBorder)
			} else {
				btn.Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder)
			}
			kit.ApplyTouchPressScale(c, btn, 0.95, disableMotion)
			fg := tones.Secondary
			if selected {
				fg = p.Accent
			}
			btn.Children(func() {
				ui.Text(c, opt.label).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
			})
			kind := opt.kind
			btn.OnClick(func() {
				a.touchHapticSelection(c)
				pv.reqDeck.reviewTargetKind = kind
			})
		}
	})
}

func (a *app) renderAgentReviewBody(c *ui.Context, surf kit.AgentSurfaceSpec, args agentComposerDeckArgs) {
	t, p, tones, m, tx, pv, sess := args.t, args.p, args.tones, args.m, args.tx, args.pv, args.sess
	disableMotion := a.agentMotionDisabled(c)
	reviewKey := agentPendingOpKey(agentPendingReview, sess.ID)
	reviewPending := a.agentPendingOpActive(c, reviewKey)
	submitReview := func() {
		if reviewPending {
			return
		}
		var opts agentproto.ReviewStartOptions
		opts.TargetKind = pv.reqDeck.reviewTargetKind
		switch pv.reqDeck.reviewTargetKind {
		case "baseBranch":
			opts.Branch = strings.TrimSpace(pv.reqDeck.reviewBranch)
			if opts.Branch == "" {
				return
			}
		case "commit":
			opts.CommitSHA = strings.TrimSpace(pv.reqDeck.reviewCommitSHA)
			if opts.CommitSHA == "" {
				return
			}
		case "custom":
			opts.Instructions = strings.TrimSpace(pv.reqDeck.reviewInstructions)
			if opts.Instructions == "" {
				return
			}
		}
		pv.reqDeck.reviewError = ""
		a.agentStartReview(sess.ID, opts, func(err error) {
			if err != nil {
				// Keep the popover open with the reason where the user acted,
				// instead of closing it and leaving the error at the transcript
				// end, which may be far above or below the current scroll.
				pv.reqDeck.reviewError = err.Error()
				a.invalidateAllWindows()
				return
			}
			pv.reqDeck.reviewPopoverOpen = false
			a.invalidateAllWindows()
		})
	}

	var fieldPtr *string
	var ph, keyID string
	switch pv.reqDeck.reviewTargetKind {
	case "baseBranch":
		if strings.TrimSpace(pv.reqDeck.reviewBranch) == "" {
			if proj, ok := a.agentFindProject(sess.ProjectID); ok && strings.TrimSpace(proj.RootPath) != "" {
				sid, _ := splitServerEntityID(proj.ID)
				if sum, _, _ := a.agentGitSummaryForServer(normalizeServerID(sid), proj.RootPath, "", false); strings.TrimSpace(sum.DefaultBranch) != "" {
					pv.reqDeck.reviewBranch = strings.TrimSpace(sum.DefaultBranch)
				}
			}
			if strings.TrimSpace(pv.reqDeck.reviewBranch) == "" {
				pv.reqDeck.reviewBranch = "main"
			}
		}
		fieldPtr, ph, keyID = &pv.reqDeck.reviewBranch, tx.AgentReviewBranchPlaceholder(), "review-branch-in"
	case "commit":
		fieldPtr, ph, keyID = &pv.reqDeck.reviewCommitSHA, tx.AgentReviewCommitPlaceholder(), "review-commit-in"
	case "custom":
		fieldPtr, ph, keyID = &pv.reqDeck.reviewInstructions, tx.AgentReviewPromptPlaceholder(), "review-custom-in"
	}
	if fieldPtr != nil {
		inBox := kit.ApplyCollapseTransition(c, ui.Row(c.Key("review-in-box")).FillWidth().Padding(6, 9).Radius(8).
			AlignItems(ui.Center).MinWidth(0))
		agentTrayFieldSurface(inBox, t.Dark, p, tones, false, false)
		inBox.Children(func() {
			in := ui.TextInputBase(c.Key(keyID), fieldPtr).FillWidth().MinWidth(0).
				FontSize(max(12, m.FontSize-0.5)).TextColor(p.Text).
				Placeholder(ph).PlaceholderColor(tones.Tertiary).Label(ph)
			if autoFocus := ui.Local(in, "review-in-autofocus", func() bool { return false }); !*autoFocus {
				*autoFocus = true
				in.Focus()
			}
			if in.Focused() {
				inBox.Border(1, surf.ComposerFocusEdge)
			}
			in.OnSubmit(submitReview)
			in.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEscape {
					pv.reqDeck.reviewPopoverOpen = false
					return true
				}
				return false
			})
		})
	}

	canStart := pv.reqDeck.reviewTargetKind == "uncommittedChanges" ||
		(pv.reqDeck.reviewTargetKind == "baseBranch" && strings.TrimSpace(pv.reqDeck.reviewBranch) != "") ||
		(pv.reqDeck.reviewTargetKind == "commit" && strings.TrimSpace(pv.reqDeck.reviewCommitSHA) != "") ||
		(pv.reqDeck.reviewTargetKind == "custom" && strings.TrimSpace(pv.reqDeck.reviewInstructions) != "")

	if pv.reqDeck.reviewError != "" && !reviewPending {
		ui.Row(c.Key("review-pop-error")).FillWidth().Padding(6, 9).Radius(8).Gap(8).AlignItems(ui.Center).
			Background(p.DangerContainer.Alpha(0.72)).Border(0.5, p.Danger.Alpha(0.30)).Children(func() {
			kit.StatusErrorIcon.StandardView(c, p.Danger).Shrink(0)
			ui.Text(c, pathfmt.ShortenHomeInText(pv.reqDeck.reviewError)).FontSize(11.5).TextColor(p.DangerOnContainer).Grow(1).MinWidth(0).Selectable()
		})
	}

	ui.Row(c.Key("review-pop-actions")).FillWidth().Justify(ui.End).Gap(6).Children(func() {
		cancelBtn := agentReqGhostButton(c, agentReqButtonOpts{
			Palette: p, Surface: surf,
			Key: "review-start-cancel", Label: tx.AgentReqCancel(),
			DisableMotion: disableMotion,
			OnClick: func() {
				pv.reqDeck.reviewPopoverOpen = false
			},
		})
		cancelBtn.Children(func() {
			ui.Text(c, tx.AgentReqCancel()).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine()
		})
		startLabel := tx.AgentReviewStartAction()
		if reviewPending {
			startLabel = tx.AgentReviewStartingAction()
		}
		startBtn := agentReqActionButton(c, agentReqButtonOpts{
			Palette: p, Tones: tones, Surface: surf,
			Key: "review-start-submit", Label: startLabel,
			Primary: !reviewPending, Disabled: !canStart || reviewPending,
			DisableMotion: disableMotion, OnClick: submitReview,
		})
		startBtn.Children(func() {
			if reviewPending {
				kit.RenderPixelOrbitSpinner(c, 11, t.Dark, p, disableMotion)
				ui.Text(c, startLabel).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine()
				return
			}
			ui.Text(c, startLabel).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
		})
	})
}

func (a *app) renderAgentSessionNoticesBar(
	c *ui.Context, p kit.Palette, tones agentTones, surf kit.AgentSurfaceSpec, tx locales.Messages,
	sv *agentSessionView, sess agentproto.Session,
) {
	if sv == nil {
		return
	}
	warnings := a.visibleAgentSessionWarnings(sv.warnings)
	if strings.TrimSpace(sv.modelReroute) == "" && len(warnings) == 0 {
		return
	}
	ui.Column(c.Key("session-notices-" + sess.ID)).FillWidth().Gap(6).MinWidth(0).Children(func() {
		if reroute := strings.TrimSpace(sv.modelReroute); reroute != "" {
			bar := ui.Row(c.Key("reroute-banner-"+sess.ID)).FillWidth().Padding(7, 10).Gap(8).Radius(10).
				AlignItems(ui.Center).MinWidth(0).
				Background(p.InfoContainer.Alpha(0.75)).Border(0.5, p.Info.Alpha(0.28))
			bar.Children(func() {
				kit.InfoIcon.StandardView(c, p.Info).Shrink(0)
				ui.Text(c, tx.AgentModelReroutedFmt(reroute)).FontSize(12).FontWeight(500).
					TextColor(p.InfoOnContainer).Grow(1).MinWidth(0)
				dismissSz := float32(20)
				if a.useTouchUI(c) {
					dismissSz = 36
				}
				cls := ui.ButtonBase(c.Key("reroute-dismiss-"+sess.ID)).Size(dismissSz, dismissSz).Radius(6).Center().
					Shrink(0).Label(tx.AgentDismissNotice()).Tooltip(tx.AgentDismissNotice())
				if cls.Pressed() {
					cls.Background(p.Pressed)
				} else if kit.TouchHover(c, cls) {
					cls.Background(p.Hover)
				}
				kit.ApplyTouchPressScale(c, cls, 0.92, a.agentMotionDisabled(c))
				cls.Children(func() {
					kit.CloseIcon.StandardView(c, p.InfoOnContainer)
				})
				cls.OnClick(func() {
					a.touchHapticLight(c)
					sv.modelReroute = ""
					a.invalidateAllWindows()
				})
			})
		}
		for i, warn := range warnings {
			msg := strings.TrimSpace(warn)
			if msg == "" {
				continue
			}
			idx := i
			bar := ui.Row(c.Key("warning-banner-"+sess.ID+"-"+strconv.Itoa(idx))).FillWidth().Padding(7, 10).Gap(8).Radius(10).
				AlignItems(ui.Center).MinWidth(0).
				Background(p.WarningContainer.Alpha(0.72)).Border(0.5, p.Warning.Alpha(0.30))
			bar.Children(func() {
				kit.StatusErrorIcon.StandardView(c, p.Warning).Shrink(0)
				ui.Text(c, msg).FontSize(12).FontWeight(500).
					TextColor(p.WarningOnContainer).Grow(1).MinWidth(0)
				dismissSz := float32(20)
				if a.useTouchUI(c) {
					dismissSz = 36
				}
				cls := ui.ButtonBase(c.Key("warning-dismiss-"+sess.ID+"-"+strconv.Itoa(idx))).Size(dismissSz, dismissSz).Radius(6).Center().
					Shrink(0).Label(tx.AgentDismissNotice()).Tooltip(tx.AgentDismissNotice())
				if cls.Pressed() {
					cls.Background(p.Pressed)
				} else if kit.TouchHover(c, cls) {
					cls.Background(p.Hover)
				}
				kit.ApplyTouchPressScale(c, cls, 0.92, a.agentMotionDisabled(c))
				cls.Children(func() {
					kit.CloseIcon.StandardView(c, p.WarningOnContainer)
				})
				cls.OnClick(func() {
					a.touchHapticLight(c)
					a.agentDismissAgentWarning(sess.ID, msg)
				})
			})
		}
	})
	_ = surf
	_ = tones
}

func (a *app) visibleAgentSessionWarnings(warnings []string) []string {
	if !a.prefs.Interface.HideModelServiceTierWarnings {
		return warnings
	}
	return nil
}

func buildAgentDynamicToolAnswers(pv *agentPaneView) map[string][]string {
	if pv == nil || len(pv.reqDeck.reqDraftAnswers) == 0 {
		return nil
	}
	vals := pv.reqDeck.reqDraftAnswers["output"]
	if len(vals) == 0 || strings.TrimSpace(vals[0]) == "" {
		return nil
	}
	return map[string][]string{"output": {vals[0]}}
}

func (a *app) renderAgentDynamicToolCallBody(c *ui.Context, rc agentReqRenderCtx) {
	dark, p, tones, surf, tx, pv, st, req, sessionID, submitting, disableMotion :=
		rc.dark(), rc.Palette, rc.Tones, rc.Surface, rc.Tx, rc.Pane, rc.Deck, rc.Req, rc.SessionID, rc.Submitting, rc.DisableMotion
	monoFont := a.monoFontFamily()
	isToolPermission := strings.HasPrefix(strings.TrimSpace(req.ToolName), "mcp__") || strings.TrimSpace(req.Reason) != ""
	ui.Column(c.Key("req-dyntool-body-"+req.ID)).FillWidth().Padding(8, 14, 10, 14).Gap(8).Children(func() {
		if strings.TrimSpace(req.ToolName) != "" {
			ui.Row(c.Key("req-dyntool-meta-" + req.ID)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				agentMcpIcon.StandardView(c, p.Accent).Shrink(0)
				ui.Text(c, req.ToolName).Font(monoFont).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			})
		}
		if reason := strings.TrimSpace(req.Reason); reason != "" {
			if kit.ApprovalTextNeedsSpecialRender(reason) {
				kit.RenderApprovalText(c, p, tones, tx, kit.ApprovalTextRenderOpts{
					Key: "req-dyntool-reason-" + req.ID, Text: reason, FontSize: 12, TextColor: tones.Secondary,
				}).FillWidth()
			} else {
				ui.Text(c, reason).FontSize(12).TextColor(tones.Secondary).FillWidth().MinWidth(0)
			}
		}
		if argsText := strings.TrimSpace(req.ToolArguments); argsText != "" {
			argsBox := ui.Box(c.Key("req-dyntool-args-"+req.ID)).FillWidth().Padding(7, 10)
			agentPixelBracketSurface(argsBox, dark, p, tones, false)
			argsBox.Children(func() {
				kit.RenderApprovalText(c, p, tones, tx, kit.ApprovalTextRenderOpts{
					Key: "req-dyntool-args-text-" + req.ID, Text: argsText, Font: monoFont, FontSize: 11.5, TextColor: tones.Secondary,
				}).FillWidth()
			})
		}

		if isToolPermission {
			if req.AllowSessionScope && strings.TrimSpace(req.SessionScopeWarning) != "" {
				renderAgentSessionScopeWarningRow(c, p, "req-dyntool-warn-"+req.ID, strings.TrimSpace(req.SessionScopeWarning))
			}
			a.renderAgentApproveDeclineFooter(c, rc, agentApproveDeclineOpts{
				Prefix:         "dyntool",
				SessionID:      sessionID,
				ReqID:          req.ID,
				AllowSession:   req.AllowSessionScope,
				SessionWarning: req.SessionScopeWarning,
			})
			return
		}

		val := ""
		if pv != nil && pv.reqDeck.reqDraftAnswers != nil {
			if vals := pv.reqDeck.reqDraftAnswers["output"]; len(vals) > 0 {
				val = vals[0]
			}
		}
		inputBox := ui.Row(c.Key("req-dyntool-in-box-"+req.ID)).FillWidth().Padding(6, 9).Radius(8).AlignItems(ui.Center).MinWidth(0)
		agentTrayFieldSurface(inputBox, dark, p, tones, false, false)
		inputBox.Children(func() {
			in := ui.TextInputBase(c.Key("req-dyntool-out-"+req.ID), &val).FillWidth().MinWidth(0).
				FontSize(12.5).TextColor(p.Text).
				Placeholder(tx.AgentReqDynamicToolOutputPlaceholder()).PlaceholderColor(tones.Tertiary).
				Label(tx.AgentReqDynamicToolTitle())
			if in.Focused() {
				inputBox.Border(1, surf.ComposerFocusEdge)
			}
			in.OnChange(func() {
				if pv == nil {
					return
				}
				if pv.reqDeck.reqDraftAnswers == nil {
					pv.reqDeck.reqDraftAnswers = make(map[string][]string)
				}
				if val == "" {
					delete(pv.reqDeck.reqDraftAnswers, "output")
				} else {
					pv.reqDeck.reqDraftAnswers["output"] = []string{val}
				}
			})
			in.OnSubmit(func() {
				if submitting {
					return
				}
				if pv != nil {
					if pv.reqDeck.reqDraftAnswers == nil {
						pv.reqDeck.reqDraftAnswers = make(map[string][]string)
					}
					if val == "" {
						delete(pv.reqDeck.reqDraftAnswers, "output")
					} else {
						pv.reqDeck.reqDraftAnswers["output"] = []string{val}
					}
				}
				st.triggerBurst(c, disableMotion)
				a.agentRespondRequest(sessionID, req.ID, agentproto.RequestDecision{
					Action:             "accept",
					Answers:            buildAgentDynamicToolAnswers(pv),
					HandlerAttribution: "user",
				})
			})
			in.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEscape && pv != nil {
					pv.compFocus.composerHandle.Focus(c)
					return true
				}
				return false
			})
		})

		ui.Row(c.Key("req-dyntool-actions-" + req.ID)).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
			decBtn := agentReqActionButton(c, agentReqButtonOpts{
				Palette: p, Tones: tones, Surface: surf,
				Key: "dyntool-decline-" + req.ID, Label: tx.AgentReqDecline(),
				Danger: true, Disabled: submitting, DisableMotion: disableMotion,
				OnClick: func() {
					a.agentRespondRequest(sessionID, req.ID, agentproto.RequestDecision{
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

			allowBtn := agentReqActionButton(c, agentReqButtonOpts{
				Palette: p, Tones: tones, Surface: surf,
				Key: "dyntool-allow-" + req.ID, Label: tx.AgentReqDynamicToolRunAllow(),
				Primary: true, Disabled: submitting, DisableMotion: disableMotion,
				OnClick: func() {
					st.triggerBurst(c, disableMotion)
					a.agentRespondRequest(sessionID, req.ID, agentproto.RequestDecision{
						Action:             "accept",
						Answers:            buildAgentDynamicToolAnswers(pv),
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
				ui.Text(c, tx.AgentReqDynamicToolRunAllow()).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
				agentRenderKeycap(c, dark, p, tones, "↩", true)
			})
		})
	})
}

func agentTraceStepMonoTarget(projectRoot string, item *agentRenderItem) (string, bool) {
	switch item.Kind {
	case "image_gen":
		return kit.RelPath(projectRoot, item.Query), true
	case "hook_prompt":
		return strings.TrimSpace(item.Query), true
	case "hook":
		return strings.TrimSpace(item.Source), true
	case "tool_output":
		if strings.TrimSpace(item.ToolServer) != "" {
			return strings.TrimSpace(item.ToolServer), true
		}
		return "", true
	case "review_entered", "review_exited", "sleep", "unknown_item":
		return "", true
	default:
		return "", false
	}
}

func agentTraceStepLabel(tx locales.Messages, projectRoot string, item *agentRenderItem) (string, bool) {
	running := !item.Completed || item.Status == "running"
	switch item.Kind {
	case "review_entered":
		return tx.AgentStepReviewEntered(), true
	case "review_exited":
		return tx.AgentStepReviewExited(), true
	case "image_gen":
		if running {
			return tx.AgentStepImageGenRunning(), true
		}
		return tx.AgentStepImageGenDone(), true
	case "hook_prompt":
		return tx.AgentStepHookPrompt(), true
	case "hook":
		name := strings.TrimSpace(kit.FirstNonEmptyString(item.ToolName, item.Query))
		if running {
			if name != "" {
				return tx.AgentStepHookRunningFmt(name), true
			}
			return tx.AgentStepHookRunningDefault(), true
		}
		if name != "" {
			return tx.AgentStepHookDoneFmt(name), true
		}
		return tx.AgentStepHookDefault(), true
	case "sleep":
		durMs := item.DurationMs
		if durMs <= 0 && strings.TrimSpace(item.Query) != "" {
			if parsed, err := strconv.ParseInt(strings.TrimSpace(item.Query), 10, 64); err == nil {
				durMs = parsed
			}
		}
		return tx.AgentStepSleepFmt(formatDurationSeconds(durMs) + "s"), true
	case "tool_output":
		name := kit.FirstNonEmptyString(item.ToolName, "tool")
		return tx.AgentStepToolOutputFmt(name), true
	case "unknown_item":
		kind := kit.FirstNonEmptyString(item.ToolName, item.ID, "item")
		return tx.AgentStepUnknownFmt(kind), true
	default:
		return "", false
	}
}

func agentTraceStepHasDetail(item *agentRenderItem) (bool, bool) {
	switch item.Kind {
	case "image_gen":
		has := strings.TrimSpace(item.Query) != "" || strings.TrimSpace(item.Text) != "" ||
			strings.TrimSpace(item.Output) != "" || len(item.Media) > 0
		return has, true
	case "review_entered", "review_exited", "hook_prompt", "hook":
		return strings.TrimSpace(item.Text) != "" || strings.TrimSpace(item.Output) != "", true
	case "tool_output", "unknown_item":
		return strings.TrimSpace(item.Output) != "", true
	case "sleep":
		return false, true
	default:
		return false, false
	}
}

func agentTraceStepPreviewTarget(projectRoot string, item *agentRenderItem) (kit.FilePreviewTarget, bool, bool) {
	if item.Kind != "image_gen" {
		return kit.FilePreviewTarget{}, false, false
	}
	rawPath := strings.TrimSpace(item.Query)
	if rawPath == "" && len(item.Media) > 0 {
		rawPath = strings.TrimSpace(item.Media[0].Path)
	}
	if rawPath == "" {
		return kit.FilePreviewTarget{}, false, true
	}
	tgt, ok := kit.ParseFilePreviewTarget(rawPath, projectRoot)
	return tgt, ok, true
}

type agentTraceCardRenderCtx struct {
	palette     kit.Palette
	tones       agentTones
	cardPalette agentCardPalette
	tx          locales.Messages
	cardMdOpts  *markdown.Options
}

func (a *app) prepareAgentTraceStepCard(
	c *ui.Context, rc agentTraceCardRenderCtx, blockID, projectRoot string, item *agentRenderItem,
) (agentToolCardPrep, bool) {
	p, tones, ct, tx, cardMdOpts := rc.palette, rc.tones, rc.cardPalette, rc.tx, rc.cardMdOpts
	itemKey := agentItemKey(item)
	switch item.Kind {
	case "image_gen":
		rawPath := strings.TrimSpace(item.Query)
		if rawPath == "" && len(item.Media) > 0 {
			rawPath = strings.TrimSpace(item.Media[0].Path)
		}
		if rawPath != "" && !filepath.IsAbs(rawPath) && projectRoot != "" {
			rawPath = filepath.Join(projectRoot, rawPath)
		}
		tgt, canOpen := kit.ParseFilePreviewTarget(rawPath, projectRoot)
		var thumb *agentThumbEntry
		if canOpen {
			thumb = a.agentLoadImageThumbForBlock(blockID, tgt.Path)
		}
		var actions []agentToolCardAction
		rel := kit.FirstNonEmptyString(kit.RelPath(projectRoot, rawPath), rawPath)
		if canOpen {
			actions = append(actions, agentToolCardAction{
				kind:    "open",
				key:     "imggen-" + itemKey,
				label:   rel,
				tooltip: tx.FilePreviewOpenSplit(),
				onOpen: func() {
					a.explorer().OpenFilePreviewFromBlock(blockID, projectRoot, tgt)
					c.Services().Invalidate()
				},
			})
		}
		hasThumb := thumb != nil && thumb.ok && thumb.src != nil
		promptText := strings.TrimSpace(item.Text)
		outText := strings.TrimSpace(item.Output)
		if !hasThumb && !canOpen && promptText == "" && outText == "" {
			return agentToolCardPrep{}, true
		}
		renderBody := func(fullView bool) {
			rPad := float32(10)
			if fullView {
				rPad = 12
			}
			ui.Column(c.Key("imggen-body-"+itemKey)).Padding(8, rPad, 8, 9).Gap(6).FillWidth().MinWidth(0).Children(func() {
				if hasThumb {
					iw, ih := ui.ImageSize(thumb.src)
					dispW, dispH := kit.FitMediaBoxSize(iw, ih, 288, 160)
					renderThumbImg := func() {
						img := ui.Image(c, thumb.src).Radius(5).Fit(ui.Contain)
						if dispW > 0 && dispH > 0 {
							img.Width(dispW).MaxWidthPercent(100).MaxHeight(dispH).AspectRatio(iw / ih)
						} else {
							img.MaxWidthPercent(100).MaxHeight(160)
						}
					}
					if canOpen {
						picBtn := ui.ButtonBase(c.Key("imggen-thumb-" + itemKey)).Radius(6).Center().MinWidth(0).
							Label(tx.FilePreviewOpenSplit()).Tooltip(tx.FilePreviewOpenSplit())
						if picBtn.Hovered() {
							picBtn.Border(1, p.Accent)
						} else {
							picBtn.Border(0.5, ct.Sep)
						}
						picBtn.Children(renderThumbImg)
						picBtn.OnClick(func() {
							a.explorer().OpenFilePreviewFromBlock(blockID, projectRoot, tgt)
							c.Services().Invalidate()
						})
					} else {
						ui.Box(c).Radius(6).Border(0.5, ct.Sep).Center().Children(renderThumbImg)
					}
				} else if canOpen {
					btn := ui.ButtonBase(c.Key("imggen-open-"+itemKey)).Height(22).Padding(0, 6).Radius(5).
						Gap(5).AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).Label(rel)
					if btn.Hovered() {
						btn.Background(p.Hover)
					}
					btn.Children(func() {
						agentVisionIcon.StandardView(c, tones.Secondary).Shrink(0)
						ui.Text(c, rel).Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(11)).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
					})
					btn.OnClick(func() {
						a.explorer().OpenFilePreviewFromBlock(blockID, projectRoot, tgt)
						c.Services().Invalidate()
					})
				}
				if promptText != "" {
					ui.Text(c, promptText).FontSize(11.5).TextColor(tones.Secondary).FillWidth().MinWidth(0)
				}
				if outText != "" {
					outCol := tones.Secondary
					if item.Status == "failed" {
						outCol = p.Danger
					}
					ui.Text(c, outText).FontSize(11.5).TextColor(outCol).FillWidth().MinWidth(0)
				}
			})
		}
		return agentToolCardPrep{actions: actions, renderBody: renderBody}, true

	case "review_entered", "review_exited", "hook_prompt", "hook", "tool_output":
		return a.prepareAgentGenericCard(c, tones, cardMdOpts, item), true

	case "unknown_item":
		body := strings.TrimSpace(item.Output)
		if body == "" {
			return agentToolCardPrep{}, true
		}
		lines := kit.SplitLines(body)
		win := computeAgentLineWindow(len(lines), 6, 0, 1)
		hasMore := win.hiddenCount > 0
		monoFont := a.monoFontFamily()
		renderBody := func(fullView bool) {
			w := win
			if fullView {
				w = computeAgentLineWindow(len(lines), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
			}
			rPad := float32(10)
			if fullView {
				rPad = 12
			}
			ui.Column(c.Key("unknown-raw-"+itemKey)).Padding(7, rPad, 7, 9).Gap(2).FillWidth().MinWidth(0).Children(func() {
				for i := 0; i < w.headEnd; i++ {
					txt := ui.Text(c, lines[i]).Font(monoFont).FontSize(a.scaledCardMonoFont(11)).TextColor(tones.Secondary).FillWidth().MinWidth(0)
					if !fullView {
						txt.SingleLine().Ellipsis("…")
					}
				}
				if w.hiddenCount > 0 {
					ui.Text(c, "…").FontSize(11).TextColor(tones.Tertiary).SingleLine()
				}
			})
		}
		return agentToolCardPrep{hasMore: hasMore, hiddenLines: win.hiddenCount, renderBody: renderBody}, true

	default:
		return agentToolCardPrep{}, false
	}
}
