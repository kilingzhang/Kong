package approvals

import (
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/labelmotion"
	"kong/internal/ui/kit"
	"kong/locales"
)

type userInputCardArgs struct {
	t             *ui.Theme
	p             kit.Palette
	tones         kit.AgentTones
	tx            locales.Messages
	blockID       string
	sessionID     string
	draft         DraftState
	st            *DeckState
	req           agentproto.PendingRequest
	disableMotion bool
	closing       bool
}

type userInputQuestionCtx struct {
	t             *ui.Theme
	p             kit.Palette
	tones         kit.AgentTones
	tx            locales.Messages
	blockID       string
	draft         DraftState
	st            *DeckState
	req           agentproto.PendingRequest
	q             agentproto.PendingQuestion
	selected      []string
	qIdx          int
	qProg         float32
	qSlideX       float32
	submit        func(skip bool)
	canSubmit     bool
	lastQuestion  bool
	submitting    bool
	disableMotion bool
}

// RenderDockedUserInput docks the active user-input question card or MCP elicitation card
// directly above the composer so it stays anchored without scrolling away in the transcript.
func (ctrl *Controller) RenderDockedUserInput(c *ui.Context, args DeckRenderArgs) {
	if ctrl == nil || ctrl.host == nil || args.BlockID == "" {
		return
	}
	t, p, tones, tx := args.Theme, args.Palette, args.Tones, args.Tx
	disableMotion := ctrl.host.MotionDisabled(c) || c.Instant()
	var activeReq agentproto.PendingRequest
	hasUserInput := false
	queueLen := 0
	if len(args.PendingRequests) > 0 {
		topReq := ctrl.host.ResolvePendingRequestFallback(args.SessionID, args.PendingRequests[0])
		if IsDockedInteractiveRequest(topReq) {
			activeReq = topReq
			hasUserInput = true
			queueLen = len(args.PendingRequests)
		}
	}

	st := ctrl.host.DeckState(args.BlockID, true)
	if st == nil {
		return
	}

	if !hasUserInput {
		if disableMotion || st.uiSnap.ID == "" {
			st.userInputAnim.seenClosed = true
			st.uiSnap = agentproto.PendingRequest{}
			st.uiSnapQueueLen = 0
			st.userInputAnim.animatingOut = false
			st.userInputAnim.openPrimed = false
			st.userInputAnim.lastH = 0
			st.setDockedCardBounds(ui.Rect{})
			return
		}
		st.userInputAnim.animatingOut = true
		deck := ui.Column(c.Key("user-input-deck-" + args.BlockID)).FillWidth().MinWidth(0).Shrink(0)
		prog := ctrl.host.Progress(deck, "user-input-deck-"+args.BlockID, false, c)
		var inner ui.Element
		deck.Children(func() {
			inner = ui.Column(c.Key("user-input-deck-inner-" + args.BlockID)).FillWidth().MinWidth(0).Shrink(0)
			inner.Children(func() {
				if st.uiSnap.Kind == agentproto.PendingRequestMcpElicitation {
					ctrl.renderMcpElicitationCard(c, mcpCardArgs{
						t: t, p: p, tones: tones, tx: tx,
						blockID: args.BlockID, sessionID: args.SessionID, draft: args.Draft, st: st,
						req: st.uiSnap, queueLen: st.uiSnapQueueLen, disableMotion: true, closing: true,
					})
					return
				}
				ctrl.renderUserInputCard(c, userInputCardArgs{
					t: t, p: p, tones: tones, tx: tx,
					blockID: args.BlockID, sessionID: args.SessionID, draft: args.Draft, st: st,
					req: st.uiSnap, disableMotion: true, closing: true,
				})
			})
		})
		targetH := inner.LayoutBounds().H
		if targetH <= 0 {
			targetH = st.userInputAnim.lastH
		}
		if prog <= 0.005 {
			deck.ClipY().Height(0).Opacity(0).IgnoreInput(true)
			st.userInputAnim.seenClosed = true
			st.uiSnap = agentproto.PendingRequest{}
			st.uiSnapQueueLen = 0
			st.userInputAnim.animatingOut = false
			st.userInputAnim.openPrimed = false
			st.userInputAnim.lastH = 0
			st.setDockedCardBounds(ui.Rect{})
			st.primaryBtnBounds = ui.Rect{}
			c.Invalidate()
			return
		}
		deck.ClipY().Height(max(0, prog) * targetH).Opacity(max(0, min(1, prog))).IgnoreInput(true)
		return
	}

	if args.Draft.activeID() != activeReq.ID {
		args.Draft.resetForRequest(activeReq.ID, ctrl.host.RequestInFlight(activeReq.ID))
		seedMcpFormDefaults(activeReq, args.Draft)
	}
	st.userInputAnim.animatingOut = false
	st.uiSnap = agentproto.ClonePendingRequest(activeReq)
	st.uiSnapQueueLen = queueLen

	deck := ui.Column(c.Key("user-input-deck-" + args.BlockID)).FillWidth().MinWidth(0).Shrink(0)
	deck.Draw(func(_ *ui.Painter, r ui.Rect) {
		if st != nil {
			st.setDockedCardBounds(r)
		}
	})
	var prog float32
	if disableMotion {
		st.userInputAnim.openPrimed = true
		prog = deck.Jump("user-input-deck-"+args.BlockID, 1)
	} else if st.userInputAnim.seenClosed && !st.userInputAnim.openPrimed {
		st.userInputAnim.openPrimed = true
		deck.Jump("user-input-deck-"+args.BlockID, 0)
		prog = 0
		c.Invalidate()
	} else {
		st.userInputAnim.openPrimed = true
		prog = ctrl.host.Progress(deck, "user-input-deck-"+args.BlockID, true, c)
	}

	var inner ui.Element
	deck.Children(func() {
		inner = ui.Column(c.Key("user-input-deck-inner-" + args.BlockID)).FillWidth().MinWidth(0).Shrink(0)
		inner.Children(func() {
			if activeReq.Kind == agentproto.PendingRequestMcpElicitation {
				ctrl.renderMcpElicitationCard(c, mcpCardArgs{
					t: t, p: p, tones: tones, tx: tx,
					blockID: args.BlockID, sessionID: args.SessionID, draft: args.Draft, st: st,
					req: activeReq, queueLen: queueLen, disableMotion: disableMotion,
				})
				return
			}
			ctrl.renderUserInputCard(c, userInputCardArgs{
				t: t, p: p, tones: tones, tx: tx,
				blockID: args.BlockID, sessionID: args.SessionID, draft: args.Draft, st: st,
				req: activeReq, disableMotion: disableMotion,
			})
		})
	})

	if ih := inner.LayoutBounds().H; ih > 0 {
		st.userInputAnim.lastH = ih
	}
	if !disableMotion && prog < 0.999 {
		targetH := inner.LayoutBounds().H
		if targetH <= 0 {
			targetH = st.userInputAnim.lastH
		}
		deck.ClipY().Height(max(0, prog) * targetH).Opacity(max(0, min(1, prog)))
	}
}

func (ctrl *Controller) renderUserInputCardHeader(c *ui.Context, qc *userInputQuestionCtx) {
	p, tones, tx, draft, st := qc.p, qc.tones, qc.tx, qc.draft, qc.st
	req, q, qIdx := qc.req, qc.q, qc.qIdx
	submitting, lastQuestion, disableMotion := qc.submitting, qc.lastQuestion, qc.disableMotion
	multi := QuestionMultiSelect(draft, q)
	hdr := ui.Row(c.Key("inline-q-hdr-"+req.ID)).FillWidth().MinHeight(32).
		Padding(4, 8, 4, 8).Gap(6).AlignItems(ui.Center).MinWidth(0)
	hdr.Children(func() {
		kit.InfoIcon.StandardView(c, tones.Secondary).Shrink(0)
		ui.Text(c, tx.AgentAskingQuestions(len(req.Questions))).FontSize(14).TextColor(p.Text).
			Grow(1).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
		if req.SubagentSessionID != "" || strings.TrimSpace(req.SubagentTitle) != "" {
			subTitle := kit.FirstNonEmptyString(strings.TrimSpace(req.SubagentTitle), tx.AgentSubagentLabel())
			badgeText := tx.AgentSubagentAttributionBadge(subTitle)
			if req.SubagentSessionID != "" {
				btn := ui.ButtonBase(c.Key("inline-q-subagent-"+req.ID)).Height(20).Padding(0, 7).
					Radius(99).Center().Label(cleanAgentLabel(badgeText)).Tooltip(tx.AgentSubagentOpenHint()).
					Background(p.Accent.Alpha(0.12)).Border(0.5, p.Accent.Alpha(0.28))
				if btn.Hovered() {
					btn.Background(p.Accent.Alpha(0.20))
				}
				btn.Children(func() {
					ctrl.renderAgentPillContent(c, qc.blockID, badgeText, p.Accent, false)
				})
				btn.OnClick(func() {
					ctrl.host.OpenSubagentPane(req.SubagentSessionID, qc.blockID)
					c.Services().Invalidate()
				})
			} else {
				ctrl.renderAgentPillBadge(c, agentPillBadgeOpts{
					BlockID: qc.blockID, Key: "inline-q-subagent-" + req.ID, Source: badgeText,
					Bg: p.Accent.Alpha(0.12), Border: p.Accent.Alpha(0.28), Fg: p.Accent,
				})
			}
		}
		if len(q.Options) > 1 {
			pillH := float32(20)
			if ctrl.host.UseTouchUI(c) {
				pillH = 34
			}
			pill := ui.ButtonBase(c.Key("inline-q-multi-"+req.ID+"-"+q.ID)).Height(pillH).Padding(0, 10).
				Radius(pillH / 2).Center().Label(tx.AgentMultiSelect()).Disabled(submitting)
			if multi {
				pill.Background(p.Accent.Alpha(0.16)).Border(0.5, p.Accent.Alpha(0.42))
			} else if pill.Pressed() {
				pill.Background(p.Pressed)
			} else if kit.TouchHover(c, pill) {
				pill.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, pill, 0.95, disableMotion)
			pill.Children(func() {
				color := tones.Secondary
				if multi {
					color = p.Accent
				}
				ui.Text(c, tx.AgentMultiSelect()).FontSize(11.5).FontWeight(500).TextColor(color).SingleLine()
			})
			pill.OnClick(func() {
				ctrl.host.TouchHapticSelection(c)
				next := !multi
				draft.setMultiSelect(q.ID, next)
				if !next {
					if sel := draft.answersFor(q.ID); len(sel) > 1 {
						draft.setAnswers(q.ID, sel[:1])
					}
				}
				st.cancelQuestionAdvance()
			})
		}
		if len(req.Questions) > 1 {
			navSz := float32(20)
			if ctrl.host.UseTouchUI(c) {
				navSz = 36
			}
			prev := ui.ButtonBase(c.Key("inline-q-prev-"+req.ID)).Size(navSz, navSz).Radius(7).Center().
				Label(tx.AgentReqPrev()).Disabled(submitting || qIdx == 0)
			if prev.Pressed() {
				prev.Background(p.Pressed)
			} else if kit.TouchHover(c, prev) {
				prev.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, prev, 0.92, disableMotion)
			prev.Children(func() {
				kit.RenderDisclosureChevron(c, 12, 1, 180, tones.Secondary)
			})
			prev.OnClick(func() {
				ctrl.host.TouchHapticSelection(c)
				st.cancelQuestionAdvance()
				if draft.questionIdx() > 0 {
					draft.setQuestionIdx(draft.questionIdx() - 1)
				}
			})
			kit.ApplyNumericRollTransition(c, ui.Text(c, tx.AgentReqQueueBadge(qIdx+1, len(req.Questions))).FontSize(12).
				TextColor(tones.Secondary).FontFeatures("tnum").SingleLine().Shrink(0), false)
			next := ui.ButtonBase(c.Key("inline-q-next-"+req.ID)).Size(navSz, navSz).Radius(7).Center().
				Label(tx.AgentReqNext()).Disabled(submitting || lastQuestion)
			if next.Pressed() {
				next.Background(p.Pressed)
			} else if kit.TouchHover(c, next) {
				next.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, next, 0.92, disableMotion)
			next.Children(func() {
				kit.RenderDisclosureChevron(c, 12, 1, 0, tones.Secondary)
			})
			next.OnClick(func() {
				ctrl.host.TouchHapticSelection(c)
				st.cancelQuestionAdvance()
				if draft.questionIdx() < len(req.Questions)-1 {
					draft.setQuestionIdx(draft.questionIdx() + 1)
				}
			})
		}
	})
}

func (ctrl *Controller) renderUserInputCardOptionsList(c *ui.Context, qc *userInputQuestionCtx) {
	p, tones, tx, draft, st := qc.p, qc.tones, qc.tx, qc.draft, qc.st
	req, q, selected, qIdx := qc.req, qc.q, qc.selected, qc.qIdx
	qProg, qSlideX, submitting, disableMotion := qc.qProg, qc.qSlideX, qc.submitting, qc.disableMotion
	multi := QuestionMultiSelect(draft, q)
	otherSelected := draft.otherSelected(q.ID)
	question := strings.TrimSpace(q.Question)
	if question != "" || q.Optional {
		qRow := ui.Row(c.Key("inline-q-question-row-"+req.ID+"-"+q.ID)).FillWidth().
			Padding(2, 8, 2, 8).Gap(6).AlignItems(ui.Center).Wrap().MinWidth(0)
		if qProg < 0.999 {
			qRow.Opacity(qProg).Translate(qSlideX, 0)
		}
		qRow.Children(func() {
			if question != "" {
				if md, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
					BlockID: qc.blockID, Source: question, Style: AgentMarkdownChatStyle,
				}); ok {
					md.Grow(1).Shrink(1).MinWidth(0)
				} else {
					ui.Text(c, question).FontSize(14).TextColor(p.Text).Shrink(1).MinWidth(0)
				}
			}
			if q.Optional {
				kit.AgentReqPillBadge(c, p.SurfaceSubtle, tones.CardBorder, tones.Secondary, tx.AgentReqOptionalBadge(), false)
			}
		})
	}

	rowH := ctrl.host.TouchControlSize(c, 28)
	if multi && rowH < 32 {
		rowH = 32
	}
	monoFont := ctrl.host.MonoFontFamily()
	for i, opt := range q.Options {
		idx := i
		choice := opt
		sel := slices.Contains(selected, choice.Label)
		if !multi {
			sel = sel && !otherSelected
		}
		row := ui.ButtonBase(c.Key("inline-q-opt-"+req.ID+"-"+q.ID+"-"+strconv.Itoa(idx))).
			FillWidth().MinHeight(rowH).Padding(6, 10, 6, 8).Radius(10).Gap(8).
			AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).Label(cleanAgentLabel(choice.Label)).Disabled(submitting)
		if row.Pressed() {
			row.Background(p.Pressed)
		} else if sel {
			row.Background(p.Hover).Border(0.75, tones.CardBorder)
		} else if kit.TouchHover(c, row) {
			row.Background(p.Hover)
		}
		kit.ApplyTouchPressScale(c, row, 0.98, disableMotion)
		if qProg < 0.999 {
			row.Opacity(qProg).Translate(qSlideX, 0)
		}
		row.Children(func() {
			if multi {
				box := ui.Box(c).Size(16, 16).Radius(3).Center().Shrink(0)
				if sel {
					box.Background(p.Accent)
					box.Children(func() {
						kit.CheckIcon.StandardView(c, p.AccentOnSolid)
					})
				} else {
					box.Border(1, tones.Tertiary.Alpha(0.55))
				}
			} else {
				badge := ui.Box(c).Size(18, 18).Radius(4).Background(tones.CardBorder).Center().Shrink(0)
				badge.Children(func() {
					ui.Text(c, strconv.Itoa(idx+1)).Font(monoFont).FontSize(11.5).
						TextColor(tones.Secondary).SingleLine()
				})
			}
			labelColor := tones.Secondary
			if sel {
				labelColor = p.Text
			}
			ui.Column(c.Key("inline-q-opt-text-" + req.ID + "-" + q.ID + "-" + strconv.Itoa(idx))).
				Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
				if md, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
					BlockID: qc.blockID, Source: choice.Label, Style: AgentMarkdownChatStyle,
					Tone: labelColor, ToneOverride: true, MaxLines: 3,
				}); ok {
					md.FillWidth().MinWidth(0)
				} else {
					ui.Text(c, choice.Label).FontSize(14).TextColor(labelColor).
						FillWidth().MinWidth(0).MaxLines(3).Ellipsis("…")
				}
				if desc := strings.TrimSpace(choice.Description); desc != "" {
					if md, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
						BlockID: qc.blockID, Source: desc, Style: AgentMarkdownCardStyle,
						Tone: tones.Tertiary, ToneOverride: true, MaxLines: 2,
					}); ok {
						md.FillWidth().MinWidth(0)
					} else {
						ui.Text(c, desc).FontSize(12).TextColor(tones.Tertiary).
							FillWidth().MinWidth(0).MaxLines(2).Ellipsis("…")
					}
				}
				if prev := strings.TrimSpace(choice.Preview); prev != "" {
					ui.Box(c).FillWidth().Padding(4, 7).Margin(2, 0, 0, 0).Radius(6).
						Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).Children(func() {
						ui.Text(c, prev).Font(monoFont).FontSize(11).TextColor(tones.Secondary).
							FillWidth().MinWidth(0).MaxLines(4).Ellipsis("…")
					})
				}
			})
		})
		row.OnClick(func() {
			ctrl.host.TouchHapticSelection(c)
			mods := row.ClickModifiers()
			multiToggle := multi || mods&ui.Cmd != 0
			st.cancelQuestionAdvance()
			if multiToggle {
				draft.setMultiSelect(q.ID, true)
				cur := append([]string(nil), draft.answersFor(q.ID)...)
				if slices.Contains(cur, choice.Label) {
					cur = slices.DeleteFunc(cur, func(v string) bool { return v == choice.Label })
				} else {
					cur = append(cur, choice.Label)
				}
				draft.setAnswers(q.ID, cur)
			} else {
				wasSelected := !otherSelected && slices.Contains(draft.answersFor(q.ID), choice.Label)
				draft.setOtherSelected(q.ID, false)
				if wasSelected && q.Optional {
					draft.setAnswers(q.ID, nil)
				} else {
					draft.setAnswers(q.ID, []string{choice.Label})
					st.scheduleQuestionAdvance(c, draft, req, qIdx, disableMotion)
				}
			}
			st.qFocusReqID = req.ID
			st.qFocusIdx = idx
		})
	}
}

func (ctrl *Controller) renderUserInputCardOtherField(c *ui.Context, qc *userInputQuestionCtx) {
	p, tones, tx, draft, st := qc.p, qc.tones, qc.tx, qc.draft, qc.st
	req, q, qProg, qSlideX, submit := qc.req, qc.q, qc.qProg, qc.qSlideX, qc.submit
	multi := QuestionMultiSelect(draft, q)
	otherSelected := draft.otherSelected(q.ID)
	if q.IsOther || q.IsSecret || len(q.Options) == 0 {
		otherH := float32(28)
		if multi {
			otherH = 32
		}
		otherRow := ui.Row(c.Key("inline-q-other-row-"+req.ID+"-"+q.ID)).FillWidth().MinHeight(otherH).
			Padding(4, 8, 4, 6).Radius(8).Gap(8).AlignItems(ui.Center).MinWidth(0)
		if otherSelected {
			otherRow.Background(p.Hover).Border(0.75, tones.CardBorder)
		} else if otherRow.Hovered() {
			otherRow.Background(p.Hover)
		}
		if qProg < 0.999 {
			otherRow.Opacity(qProg).Translate(qSlideX, 0)
		}
		otherRow.Children(func() {
			if q.IsSecret && len(q.Options) == 0 {
				ui.Box(c).Size(16, 16).Center().Shrink(0).Children(func() {
					ctrl.host.ShieldReadIcon().StandardView(c, tones.Secondary)
				})
			} else {
				ui.Box(c).Size(16, 16).Center().Shrink(0).Children(func() {
					ctrl.host.SquarePenIcon().StandardView(c, tones.Secondary)
				})
			}
			val := draft.otherText(q.ID)
			placeholder := tx.AgentOtherAnswer()
			if q.IsSecret {
				placeholder = tx.AgentReqSecretPlaceholder()
			}
			in := ui.TextInputBase(c.Key("inline-q-other-"+req.ID+"-"+q.ID), &val).
				Bind(&st.otherInputHandle).Grow(1).MinWidth(0).FontSize(14).TextColor(p.Text).
				Placeholder(placeholder).PlaceholderColor(tones.Tertiary).
				Label(placeholder)
			if q.IsSecret {
				in.Password()
			}
			if st.wantFocusOther {
				st.wantFocusOther = false
				st.otherInputHandle.Focus(c)
			}
			in.OnChange(func() {
				draft.setOtherText(q.ID, val)
				if strings.TrimSpace(val) != "" {
					draft.setOtherSelected(q.ID, true)
					if !multi {
						draft.setAnswers(q.ID, nil)
					}
				}
			})
			in.OnSubmit(func() {
				draft.setOtherText(q.ID, val)
				if strings.TrimSpace(val) != "" {
					draft.setOtherSelected(q.ID, true)
					if !multi {
						draft.setAnswers(q.ID, nil)
					}
				}
				submit(false)
			})
		})
	}
}

func (ctrl *Controller) renderUserInputCardFooter(c *ui.Context, qc *userInputQuestionCtx, closing bool) {
	t, p, tones, tx, st := qc.t, qc.p, qc.tones, qc.tx, qc.st
	req, submit := qc.req, qc.submit
	submitting, canSubmit, lastQuestion, disableMotion := qc.submitting, qc.canSubmit, qc.lastQuestion, qc.disableMotion
	btnH := ctrl.host.TouchControlSize(c, 28)
	footer := ui.Row(c.Key("inline-q-footer-"+req.ID)).FillWidth().Padding(4, 8, 0, 8).
		Gap(6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Wrap().MinWidth(0)
	footer.Children(func() {
		skip := ui.ButtonBase(c.Key("inline-q-skip-"+req.ID)).MinHeight(btnH).Padding(0, 12).Radius(8).
			Center().Label(tx.AgentSkip()).Disabled(submitting)
		if submitting {
			skip.Opacity(0.5)
		}
		if skip.Pressed() {
			skip.Background(p.Pressed)
		} else if kit.TouchHover(c, skip) {
			skip.Background(p.Hover)
		}
		kit.ApplyTouchPressScale(c, skip, 0.95, disableMotion)
		skip.Children(func() {
			ui.Text(c, tx.AgentSkip()).FontSize(14).TextColor(tones.Secondary).SingleLine()
		})
		skip.OnClick(func() {
			ctrl.host.TouchHapticLight(c)
			submit(true)
		})

		primaryLabel := tx.AgentContinue()
		if lastQuestion {
			primaryLabel = tx.AgentSubmit()
		}
		primary := ui.ButtonBase(c.Key("inline-q-submit-"+req.ID)).MinHeight(btnH).Padding(0, 14).Radius(8).
			Gap(5).Center().Label(primaryLabel).Disabled(submitting || !canSubmit)
		if primary.Pressed() && !submitting && canSubmit {
			primary.Background(p.Accent.Alpha(0.84))
		} else {
			primary.Background(p.Accent)
		}
		if submitting || !canSubmit {
			primary.Opacity(0.5)
		} else {
			kit.ApplyTouchPressScale(c, primary, 0.95, disableMotion)
		}
		primary.Draw(func(_ *ui.Painter, r ui.Rect) {
			if st != nil && !closing {
				st.primaryBtnBounds = r
			}
		})
		primary.Children(func() {
			ui.Text(c, primaryLabel).FontSize(14).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
			kit.AgentRenderKeycap(c, t.Dark, p, tones, "↩", true)
		})
		primary.OnClick(func() {
			ctrl.host.TouchHapticSuccess(c)
			submit(false)
		})
	})
}

func (ctrl *Controller) renderUserInputCard(c *ui.Context, args userInputCardArgs) {
	t, p, tones, tx, blockID, draft, st, req, disableMotion, closing :=
		args.t, args.p, args.tones, args.tx, args.blockID, args.draft, args.st, args.req, args.disableMotion, args.closing
	qIdx := draft.clampQuestionIdx(len(req.Questions))
	draft.ensureDraftAnswers()
	draft.ensureOtherSelected()
	draft.ensureOtherText()
	surf := ctrl.host.Surfaces(t, p)
	sessionID := kit.FirstNonEmptyString(req.SessionID, args.sessionID)
	submitting := closing || draft.submitting() || ctrl.host.RequestInFlight(req.ID)

	if !closing && !st.qAdvanceAt.IsZero() {
		if st.qAdvanceReqID != req.ID || st.qAdvanceFrom != qIdx {
			st.qAdvanceAt = time.Time{}
		} else if !c.Now().Before(st.qAdvanceAt) {
			st.qAdvanceAt = time.Time{}
			if qIdx < len(req.Questions)-1 {
				qIdx++
				draft.setQuestionIdx(qIdx)
				st.wantFocusOther = false
			}
		} else {
			c.After(st.qAdvanceAt.Sub(c.Now()))
		}
	}

	q := req.Questions[qIdx]
	lastQuestion := qIdx == len(req.Questions)-1
	if st.lastQReqID != req.ID {
		st.lastQReqID = req.ID
		st.lastQIdx = qIdx
		st.qStepDir = 1
		st.qSwitchAt = time.Time{}
	} else if st.lastQIdx != qIdx {
		if qIdx < st.lastQIdx {
			st.qStepDir = -1
		} else {
			st.qStepDir = 1
		}
		st.lastQIdx = qIdx
		if !disableMotion {
			st.qSwitchAt = c.Now()
		} else {
			st.qSwitchAt = time.Time{}
		}
	}
	qProg := float32(1)
	if !disableMotion && !st.qSwitchAt.IsZero() {
		raw := float32(c.Now().Sub(st.qSwitchAt).Seconds() / 0.2)
		if raw >= 1 {
			st.qSwitchAt = time.Time{}
		} else {
			qProg = labelmotion.MorphEase(raw)
			c.AnimationFrame()
		}
	}

	selected := draft.answersFor(q.ID)
	otherSelected := draft.otherSelected(q.ID)
	otherText := strings.TrimSpace(draft.otherText(q.ID))
	canSubmit := q.Optional || len(selected) > 0 || (otherSelected && otherText != "")

	submit := func(skip bool) {
		if submitting {
			return
		}
		st.cancelQuestionAdvance()
		if skip {
			ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
				Action:             "cancel",
				HandlerAttribution: "user",
			})
			return
		}
		if !q.IsSecret && draft.otherSelected(q.ID) {
			raw := draft.otherText(q.ID)
			if ctrl.host.TrySideChatFromOther(tx, blockID, raw, func() {
				if draft.otherText(q.ID) == raw {
					draft.deleteOtherText(q.ID)
				}
			}) {
				return
			}
		}
		if !lastQuestion {
			draft.setQuestionIdx(draft.questionIdx() + 1)
			st.wantFocusOther = false
			return
		}
		answers := BuildUserInputAnswers(req, draft)
		ctrl.host.RecordAnsweredUserInput(args.sessionID, req, answers, c.Now())
		st.triggerBurst(c, disableMotion)
		ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
			Action:             "accept",
			Answers:            answers,
			HandlerAttribution: "user",
		})
	}

	qSlideX := float32(10) * (1 - qProg)
	if st.qStepDir < 0 {
		qSlideX = -qSlideX
	}
	qc := &userInputQuestionCtx{
		t: t, p: p, tones: tones, tx: tx, blockID: blockID, draft: draft, st: st,
		req: req, q: q, selected: selected, qIdx: qIdx, qProg: qProg, qSlideX: qSlideX,
		submit: submit, canSubmit: canSubmit, lastQuestion: lastQuestion,
		submitting: submitting, disableMotion: disableMotion,
	}
	card := ui.Column(c.Key("inline-user-input-"+req.ID)).FillWidth().MinWidth(0).Gap(2).
		Padding(8, 6, 10, 6).Radius(16).
		Background(surf.PopoverBg).Border(0.75, tones.CardBorder).
		Shadow(0, 4, 18, 0, ui.RGBA(0, 0, 0, .07)).
		Focusable().Role(ui.RoleRegion).Label(tx.AgentAskingQuestions(len(req.Questions)))
	card.Children(func() {
		ctrl.renderUserInputCardHeader(c, qc)
		scrollMaxH := float32(240)
		vp := ctrl.host.Viewport()
		if vp.DockedComposer && vp.IsCompactOrShort() {
			// A docked phone composer gives the options about a third of
			// the usable height, so a typical three or four options show
			// without scrolling; the keyboard takes that room back.
			scrollMaxH = max(160, min(300, vp.UsableH*0.34))
			if vp.KeyboardOpen {
				scrollMaxH = 120
			}
		}
		qScroll := st.scrollForQuestions(req.ID + "-" + q.ID)
		ui.Box(c.Key("docked-q-scroll-wrap-" + req.ID + "-" + q.ID)).FillWidth().MinWidth(0).Children(func() {
			sc := ui.Scroll(c.Key("docked-q-scroll-"+req.ID+"-"+q.ID)).FillWidth().MaxHeight(scrollMaxH).
				TrackScroll(qScroll).ScrollbarAxes(false, true).
				ScrollbarStyle(kit.AgentReqScrollbarStyle(tones)).MinWidth(0)
			sc.Children(func() {
				ui.Column(c.Key("docked-q-body-" + req.ID + "-" + q.ID)).FillWidth().MinWidth(0).Gap(3).Children(func() {
					ctrl.renderUserInputCardOptionsList(c, qc)
					ctrl.renderUserInputCardOtherField(c, qc)
				})
			})
			// More options below the fold fade out at the bottom edge; a
			// touch scroll bar stays hidden until the list moves.
			if qScroll.MaxY > 1 && qScroll.Y < qScroll.MaxY-1 {
				ui.Box(c.Key("docked-q-scroll-fade-" + req.ID + "-" + q.ID)).Absolute().Left(0).Right(0).Bottom(0).
					Height(28).IgnoreInput(true).
					LinearGradient(ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
						{Color: surf.PopoverBg.Alpha(0), At: 0},
						{Color: surf.PopoverBg, At: 1},
					}})
			}
		})
		ctrl.renderUserInputCardFooter(c, qc, closing)
	})
	if !closing {
		ctrl.bindPendingRequestShortcuts(c, card, shortcutBindArgs{
			BlockID:   blockID,
			SessionID: args.sessionID,
			Draft:     draft,
			Deck:      st,
			Req:       req,
		})
	}
}

type answeredCardStyle struct {
	p           kit.Palette
	tones       kit.AgentTones
	tx          locales.Messages
	blockID     string
	dark        bool
	monoFont    string
	qFontSize   float32
	ansFontSize float32
	monoSize    float32
	cardBg      ui.Color
	headerBg    ui.Color
	sepCol      ui.Color
	chipBg      ui.Color
	chipBorder  ui.Color
	badgeBg     ui.Color
	badgeBorder ui.Color
	mutedChipBg ui.Color
}

func (ctrl *Controller) buildAnsweredCardStyle(c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages, blockID string) answeredCardStyle {
	dark := c.Theme().Dark
	st := answeredCardStyle{
		p:           p,
		tones:       tones,
		tx:          tx,
		blockID:     blockID,
		dark:        dark,
		monoFont:    ctrl.host.MonoFontFamily(),
		qFontSize:   ctrl.host.ScaledDocFont(13),
		ansFontSize: ctrl.host.ScaledDocFont(13),
		monoSize:    ctrl.host.ScaledCardMonoFont(11.5),
		sepCol:      tones.CardBorder.Alpha(0.75),
	}
	if dark {
		st.cardBg = p.SurfaceRaised.Alpha(0.56)
		st.headerBg = ui.RGBA(255, 255, 255, 0.025)
		st.chipBg = ui.RGBA(255, 255, 255, 0.065)
		st.chipBorder = ui.RGBA(255, 255, 255, 0.11)
		st.badgeBg = p.Accent.Alpha(0.14)
		st.badgeBorder = p.Accent.Alpha(0.24)
		st.mutedChipBg = ui.RGBA(255, 255, 255, 0.04)
	} else {
		st.cardBg = p.SurfaceRaised.Mix(p.Canvas, 0.58)
		st.headerBg = p.Text.Alpha(0.024)
		st.chipBg = p.SurfaceRaised
		st.chipBorder = p.Text.Alpha(0.11)
		st.badgeBg = p.Accent.Alpha(0.085)
		st.badgeBorder = p.Accent.Alpha(0.18)
		st.mutedChipBg = p.Text.Alpha(0.04)
	}
	return st
}

func answeredRecordHasAnswer(rec AnsweredUserInput) bool {
	for _, q := range rec.Questions {
		if q.IsSecret || len(rec.Answers[q.ID]) > 0 {
			return true
		}
	}
	return false
}

func renderAnsweredInputHeader(c *ui.Context, st answeredCardStyle, id string, count int, hasAnswer bool) {
	hdr := ui.Row(c.Key("answered-input-hdr-"+id)).FillWidth().
		Padding(7, 13, 7, 13).Gap(6).AlignItems(ui.Center).
		Background(st.headerBg).MinWidth(0)
	hdr.Children(func() {
		if hasAnswer {
			kit.AgentMarkReadIcon.StandardView(c, st.tones.Secondary).Shrink(0)
		} else {
			kit.InfoIcon.StandardView(c, st.tones.Tertiary).Shrink(0)
		}
		ui.Text(c, st.tx.AgentAskedQuestions(count)).FontSize(12).FontWeight(500).
			TextColor(st.tones.Secondary).Grow(1).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
		if count > 0 && hasAnswer {
			ui.Box(c).Padding(1.5, 7).Radius(99).Shrink(0).
				Background(st.badgeBg).Border(0.5, st.badgeBorder).Children(func() {
				ui.Text(c, st.tx.AgentReqOutcomeAnswered()).FontSize(10.5).FontWeight(500).
					TextColor(st.p.Accent).SingleLine()
			})
		}
	})
}

func (ctrl *Controller) renderAnsweredInputAnswers(c *ui.Context, st answeredCardStyle, q agentproto.PendingQuestion, answers []string) {
	switch {
	case q.IsSecret:
		ui.Row(c).AlignSelf(ui.Start).Padding(5, 10, 5, 8).Radius(8).Gap(6).
			AlignItems(ui.Center).Background(st.mutedChipBg).Border(0.5, st.tones.CardBorder).Children(func() {
			ctrl.host.ShieldReadIcon().StandardView(c, st.tones.Secondary).Shrink(0)
			ui.Text(c, "••••••").Font(st.monoFont).FontSize(st.ansFontSize).TextColor(st.tones.Secondary).SingleLine()
		})
	case len(answers) == 0:
		ui.Row(c).AlignSelf(ui.Start).Padding(4, 9).Radius(8).
			AlignItems(ui.Center).Background(st.mutedChipBg).Border(0.5, st.tones.CardBorder).Children(func() {
			ui.Text(c, st.tx.AgentSkipped()).FontSize(st.qFontSize).TextColor(st.tones.Tertiary).SingleLine()
		})
	default:
		ui.Row(c).FillWidth().MinWidth(0).Wrap().Gap(6).Children(func() {
			for _, ans := range answers {
				chip := ui.Row(c).MaxWidthPercent(100).MinWidth(0).Padding(5, 11, 5, 8).Radius(8).Gap(6).
					AlignItems(ui.Start).Background(st.chipBg).Border(0.5, st.chipBorder)
				if !st.dark && !kit.UsesTouchControls(c) {
					chip.Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.04))
				}
				chip.Children(func() {
					ui.Box(c).Height(18).Center().Shrink(0).Children(func() {
						kit.AgentCheckIcon.StandardView(c, st.p.Accent)
					})
					if md, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
						BlockID: st.blockID, Source: ans, Style: AgentMarkdownCardStyle,
						Tone: st.p.Text, ToneOverride: true, MaxLines: 4,
					}); ok {
						md.Grow(1).Shrink(1).MinWidth(0)
					} else {
						ui.Text(c, ans).FontSize(st.ansFontSize).FontWeight(500).LineHeight(1.4).
							TextColor(st.p.Text).Shrink(1).MinWidth(0).MaxLines(4).Ellipsis("…")
					}
				})
			}
		})
		for _, ans := range answers {
			for _, opt := range q.Options {
				if opt.Label == ans && strings.TrimSpace(opt.Preview) != "" {
					ui.Box(c).FillWidth().Padding(6, 10).Margin(2, 0, 0, 0).Radius(8).
						Background(st.p.SurfaceSubtle).Border(0.5, st.tones.CardBorder).Children(func() {
						ui.Text(c, strings.TrimSpace(opt.Preview)).Font(st.monoFont).FontSize(st.monoSize).
							LineHeight(1.42).TextColor(st.tones.Secondary).FillWidth().MinWidth(0).MaxLines(4).Ellipsis("…")
					})
					break
				}
			}
		}
	}
}

func (ctrl *Controller) renderAnsweredInputEntry(c *ui.Context, st answeredCardStyle, id string, idx int, multiQ bool, q agentproto.PendingQuestion, answers []string) {
	entry := ui.Column(c.Key("answered-input-entry-"+id+"-"+strconv.Itoa(idx))).
		FillWidth().Padding(10, 13, 11, 13).Gap(8).MinWidth(0)
	entry.Children(func() {
		header := strings.TrimSpace(q.Header)
		question := strings.TrimSpace(q.Question)
		renderQText := func() {
			if header != "" && header != question {
				if md, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
					BlockID: st.blockID, Source: header, Style: AgentMarkdownPreviewStyle,
					Tone: st.tones.Tertiary, ToneOverride: true, MaxLines: 1,
				}); ok {
					md.FillWidth().MinWidth(0)
				} else {
					ui.Text(c, header).FontSize(11).FontWeight(600).TextColor(st.tones.Tertiary).
						FillWidth().MinWidth(0).SingleLine().Ellipsis("…")
				}
			}
			if question != "" {
				if md, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
					BlockID: st.blockID, Source: question, Style: AgentMarkdownCardStyle,
					Tone: st.tones.Secondary, ToneOverride: true, MaxLines: 4,
				}); ok {
					md.FillWidth().MinWidth(0)
				} else {
					ui.Text(c, question).FontSize(st.qFontSize).LineHeight(1.48).TextColor(st.tones.Secondary).
						FillWidth().MinWidth(0).MaxLines(4).Ellipsis("…")
				}
			}
		}
		if multiQ {
			ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Start).Children(func() {
				ui.Box(c).Size(18, 18).Margin(1, 0, 0, 0).Radius(5).Center().Shrink(0).
					Background(st.mutedChipBg).Border(0.5, st.tones.CardBorder).Children(func() {
					ui.Text(c, strconv.Itoa(idx+1)).Font(st.monoFont).FontSize(10.5).FontWeight(600).
						TextColor(st.tones.Secondary).SingleLine()
				})
				ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(3).Children(renderQText)
			})
			ui.Column(c).FillWidth().MinWidth(0).Padding(0, 0, 0, 26).Gap(6).Children(func() {
				ctrl.renderAnsweredInputAnswers(c, st, q, answers)
			})
		} else {
			if header != "" || question != "" {
				ui.Column(c).FillWidth().MinWidth(0).Gap(3).Children(renderQText)
			}
			ctrl.renderAnsweredInputAnswers(c, st, q, answers)
		}
	})
}

// RenderAnsweredInputCard renders a single resolved user-input Q&A card inline in the timeline.
func (ctrl *Controller) RenderAnsweredInputCard(c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages, blockID, id string, rec AnsweredUserInput) {
	st := ctrl.buildAnsweredCardStyle(c, p, tones, tx, blockID)
	hasAnswer := answeredRecordHasAnswer(rec)
	multiQ := len(rec.Questions) > 1
	ui.Column(c.Key("answered-input-"+id)).FillWidth().MinWidth(0).Padding(4, 0, 4, 0).Children(func() {
		card := ui.Column(c).FillWidth().MinWidth(0).Radius(13).
			Border(0.5, tones.CardBorder).Background(st.cardBg).Clip()
		if !kit.UsesTouchControls(c) {
			if st.dark {
				card.InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.05)).
					Shadow(0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.16))
			} else {
				card.InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.72)).
					Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.035))
			}
		}
		card.Children(func() {
			renderAnsweredInputHeader(c, st, id, len(rec.Questions), hasAnswer)
			if len(rec.Questions) > 0 {
				ui.Box(c).Height(0.5).FillWidth().Background(st.sepCol)
			}
			for i, q := range rec.Questions {
				if i > 0 {
					ui.Box(c).FillWidth().Padding(0, 13).Children(func() {
						ui.Box(c).Height(0.5).FillWidth().Background(st.sepCol)
					})
				}
				ctrl.renderAnsweredInputEntry(c, st, id, i, multiQ, q, rec.Answers[q.ID])
			}
		})
	})
}

// RenderAnsweredUserInputs renders answered question cards scoped to turnID (or
// unscoped records with an empty TurnID when turnID is "") that were not already
// rendered inline inside a turn segment. Records scoped to another unloaded or
// truncated turn are skipped so they never stick to the bottom of the timeline.
type AnsweredUserInputsRenderOpts struct {
	Palette  kit.Palette
	Tones    kit.AgentTones
	Tx       locales.Messages
	BlockID  string
	Answered map[string]AnsweredUserInput
	TurnID   string
	Seen     map[string]bool
}

func (ctrl *Controller) RenderAnsweredUserInputs(c *ui.Context, opts AnsweredUserInputsRenderOpts) {
	p, tones, tx, blockID, answered, turnID, seen := opts.Palette, opts.Tones, opts.Tx, opts.BlockID, opts.Answered, opts.TurnID, opts.Seen
	if len(answered) == 0 {
		return
	}
	type record struct {
		id  string
		rec AnsweredUserInput
	}
	var records []record
	for id, rec := range answered {
		if seen[id] {
			continue
		}
		if rec.TurnID != turnID {
			continue
		}
		records = append(records, record{id: id, rec: rec})
	}
	if len(records) == 0 {
		return
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].rec.At.Before(records[j].rec.At)
	})
	for _, item := range records {
		seen[item.id] = true
		ctrl.RenderAnsweredInputCard(c, p, tones, tx, blockID, item.id, item.rec)
	}
}
