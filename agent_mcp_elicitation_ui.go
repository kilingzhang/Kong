package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"strconv"
	"strings"
	"time"
)

func (a *app) renderAgentUserInputBody(c *ui.Context, rc agentReqRenderCtx) {
	p, tones, surf, tx, pv, st, req, sessionID, submitting, disableMotion :=
		rc.Palette, rc.Tones, rc.Surface, rc.Tx, rc.Pane, rc.Deck, rc.Req, rc.SessionID, rc.Submitting, rc.DisableMotion
	dark := c.Theme().Dark
	if st.lastQReqID != req.ID {
		st.lastQReqID = req.ID
		st.lastQIdx = pv.reqDeck.reqQuestionIdx
		st.qSwitchAt = time.Time{}
	} else if st.lastQIdx != pv.reqDeck.reqQuestionIdx {
		st.lastQIdx = pv.reqDeck.reqQuestionIdx
		if !disableMotion {
			st.qSwitchAt = c.Now()
		} else {
			st.qSwitchAt = time.Time{}
		}
	}

	qAlpha := float32(1)
	if !disableMotion && !st.qSwitchAt.IsZero() {
		raw := float32(c.Now().Sub(st.qSwitchAt).Seconds() / 0.14)
		if raw >= 1 {
			st.qSwitchAt = time.Time{}
		} else {
			if raw < 0 {
				raw = 0
			}
			inv := 1 - raw
			qAlpha = 1 - inv*inv*inv
			c.AnimationFrame()
		}
	}

	ui.Column(c.Key("req-ui-body")).FillWidth().Padding(5, 14, 10, 14).Gap(8).MinWidth(0).Children(func() {
		if len(req.Questions) > 0 {
			q := req.Questions[pv.reqDeck.reqQuestionIdx]
			if pv.reqDeck.reqDraftAnswers == nil {
				pv.reqDeck.reqDraftAnswers = make(map[string][]string)
			}
			if pv.reqDeck.reqOtherSelected == nil {
				pv.reqDeck.reqOtherSelected = make(map[string]bool)
			}
			if pv.reqDeck.reqOtherText == nil {
				pv.reqDeck.reqOtherText = make(map[string]string)
			}

			qCol := ui.Column(c.Key("req-q-panel-" + strconv.Itoa(pv.reqDeck.reqQuestionIdx))).FillWidth().Gap(7).MinWidth(0)
			if qAlpha < 0.999 {
				qCol.Opacity(qAlpha)
			}
			qCol.Children(func() {
				question := strings.TrimSpace(q.Question)
				if question != "" || q.Optional {
					ui.Row(c.Key("req-q-title-row-" + req.ID + "-" + q.ID)).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().MinWidth(0).Children(func() {
						if question != "" {
							ui.Text(c, question).FontSize(13).FontWeight(500).TextColor(p.Text).Shrink(1).MinWidth(0)
						}
						if q.Optional {
							kit.AgentReqPillBadge(c, p.SurfaceSubtle, tones.CardBorder, tones.Secondary, tx.AgentReqOptionalBadge(), false)
						}
					})
				}

				if len(q.Options) > 0 || q.IsOther {
					a.renderAgentUserInputOptionsList(c, rc)
				}

				if pv.reqDeck.reqOtherSelected[q.ID] || len(q.Options) == 0 {
					ph := tx.AgentReqOtherPlaceholder()
					if q.IsSecret {
						ph = tx.AgentReqSecretPlaceholder()
					}
					val := pv.reqDeck.reqOtherText[q.ID]
					inputBox := ui.Row(c.Key("q-other-box-"+q.ID)).FillWidth().Padding(6, 9).Radius(8).
						AlignItems(ui.Center).MinWidth(0)
					agentTrayFieldSurface(inputBox, dark, p, tones, false, false)
					inputBox.Children(func() {
						in := ui.TextInputBase(c.Key("q-other-in"), &val).
							Bind(&st.otherInputHandle).
							FillWidth().MinWidth(0).
							FontSize(13).TextColor(p.Text).
							Placeholder(ph).PlaceholderColor(tones.Tertiary).
							Label(ph)
						if q.IsSecret {
							in.Password()
						}
						if st.wantFocusOther {
							st.wantFocusOther = false
							st.otherInputHandle.Focus(c)
						}
						if in.Focused() {
							inputBox.Border(1, surf.ComposerFocusEdge)
						}
						in.OnChange(func() {
							pv.reqDeck.reqOtherText[q.ID] = val
						})
						in.OnSubmit(func() {
							pv.reqDeck.reqOtherText[q.ID] = val
							if submitting {
								return
							}
							if pv.reqDeck.reqQuestionIdx < len(req.Questions)-1 {
								pv.reqDeck.reqQuestionIdx++
								return
							}
							answers := buildAgentUserInputAnswers(req, pv)
							st.triggerBurst(c, disableMotion)
							a.agentRespondRequest(sessionID, req.ID, agentproto.RequestDecision{
								Action:             "accept",
								Answers:            answers,
								HandlerAttribution: "user",
							})
						})
						in.OnTextKey(func(k ui.TextKey) bool {
							if k.Key == ui.KeyEscape {
								pv.compFocus.composerHandle.Focus(c)
								return true
							}
							return false
						})
					})
				}
			})
		}

		a.renderAgentUserInputFooter(c, rc)
	})
}

func (a *app) renderAgentUserInputOptionsList(c *ui.Context, rc agentReqRenderCtx) {
	p, tones, surf, tx, pv, st, req, submitting, disableMotion :=
		rc.Palette, rc.Tones, rc.Surface, rc.Tx, rc.Pane, rc.Deck, rc.Req, rc.Submitting, rc.DisableMotion
	dark := c.Theme().Dark
	q := req.Questions[pv.reqDeck.reqQuestionIdx]
	selectedAns := pv.reqDeck.reqDraftAnswers[q.ID]
	otherSelected := pv.reqDeck.reqOtherSelected[q.ID] || len(q.Options) == 0
	sc := ui.Scroll(c.Key("q-opts-scroll-"+q.ID)).FillWidth().MaxHeight(200).
		TrackScroll(st.scrollForQuestions(req.ID+"-"+q.ID)).ScrollbarAxes(false, true).
		ScrollbarStyle(agentReqScrollbarStyle(tones)).MinWidth(0)
	sc.Children(func() {
		ui.Column(c.Key("req-q-opts")).FillWidth().Gap(5).MinWidth(0).Children(func() {
			renderOptionRow := func(key string, num int, title, desc string, selected bool, onPick func()) {
				rowBtn := ui.ButtonBase(c.Key(key)).FillWidth().
					Padding(7, 9).Radius(8).Gap(8).AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).
					Label(title).AccessSelected(selected).Disabled(submitting)
				if selected {
					rowBtn.Background(surf.RowSelected).Border(1, p.Accent.Alpha(0.55))
				} else {
					agentTrayFieldSurface(rowBtn, dark, p, tones, rowBtn.Hovered(), rowBtn.Pressed())
				}
				if !submitting && rowBtn.Pressed() && !disableMotion {
					rowBtn.Scale(0.96, 0.96)
				}
				rowBtn.Children(func() {
					numBox := ui.Box(c).Size(19, 19).Radius(5).Center().Shrink(0)
					if selected {
						numBox.Background(p.Accent).Children(func() {
							ui.Text(c, strconv.Itoa(num)).FontSize(10.5).FontWeight(600).
								FontFeatures("tnum").TextColor(p.AccentOnSolid).SingleLine()
						})
					} else {
						numBox.Background(p.Canvas).Border(0.5, tones.CardBorder).Children(func() {
							ui.Text(c, strconv.Itoa(num)).FontSize(10.5).FontWeight(600).
								FontFeatures("tnum").TextColor(tones.Secondary).SingleLine()
						})
					}
					ui.Column(c.Key(key + "-txt")).Grow(1).Shrink(1).Gap(2).MinWidth(0).Children(func() {
						ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(p.Text).FillWidth().MinWidth(0)
						if strings.TrimSpace(desc) != "" {
							ui.Text(c, strings.TrimSpace(desc)).FontSize(11).TextColor(tones.Secondary).FillWidth().MinWidth(0)
						}
					})
					if selected {
						kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
					}
				})
				rowBtn.OnClick(onPick)
			}

			for i, opt := range q.Options {
				idx := i
				choice := opt
				isSel := !otherSelected && len(selectedAns) > 0 && selectedAns[0] == choice.Label
				descText := strings.TrimSpace(choice.Description)
				if prev := strings.TrimSpace(choice.Preview); prev != "" {
					if descText != "" {
						descText += "\n" + prev
					} else {
						descText = prev
					}
				}
				renderOptionRow("q-opt-"+strconv.Itoa(idx), idx+1, choice.Label, descText, isSel, func() {
					pv.reqDeck.reqOtherSelected[q.ID] = false
					if isSel && q.Optional {
						pv.reqDeck.reqDraftAnswers[q.ID] = nil
					} else {
						pv.reqDeck.reqDraftAnswers[q.ID] = []string{choice.Label}
					}
				})
			}

			if q.IsOther && len(q.Options) > 0 {
				renderOptionRow("q-other-opt", len(q.Options)+1, tx.AgentReqOtherOption(), "", otherSelected, func() {
					pv.reqDeck.reqOtherSelected[q.ID] = true
					pv.reqDeck.reqDraftAnswers[q.ID] = nil
					st.wantFocusOther = true
				})
			}
		})
	})
}

func (a *app) renderAgentUserInputFooter(c *ui.Context, rc agentReqRenderCtx) {
	p, tones, surf, tx, pv, st, req, sessionID, submitting, disableMotion :=
		rc.Palette, rc.Tones, rc.Surface, rc.Tx, rc.Pane, rc.Deck, rc.Req, rc.SessionID, rc.Submitting, rc.DisableMotion
	dark := c.Theme().Dark
	ui.Row(c.Key("req-q-actions")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
		cancelBtn := agentReqGhostButton(c, agentReqButtonOpts{
			Palette: p, Surface: surf,
			Key: "q-cancel", Label: tx.AgentReqCancel(),
			Disabled: submitting, DisableMotion: disableMotion,
			OnClick: func() {
				a.agentRespondRequest(sessionID, req.ID, agentproto.RequestDecision{
					Action:             "cancel",
					HandlerAttribution: "user",
				})
			},
		}).Margin(0, 0, 0, -7)
		cancelBtn.Children(func() {
			ui.Text(c, tx.AgentReqCancel()).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine()
			agentRenderKeycap(c, dark, p, tones, "Esc", false)
		})

		ui.Row(c.Key("req-q-nav")).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			if len(req.Questions) > 1 {
				prevDisabled := submitting || pv.reqDeck.reqQuestionIdx <= 0
				prevBtn := agentReqActionButton(c, agentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf,
					Key: "q-prev", Label: tx.AgentReqPrev(),
					Disabled: prevDisabled, DisableMotion: disableMotion,
					OnClick: func() {
						if pv.reqDeck.reqQuestionIdx > 0 {
							pv.reqDeck.reqQuestionIdx--
						}
					},
				})
				prevBtn.Children(func() {
					fg := p.Text
					if prevDisabled {
						fg = tones.Secondary.Alpha(0.62)
					}
					kit.BackIcon.StandardView(c, fg).Shrink(0)
					ui.Text(c, tx.AgentReqPrev()).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
				})
			}

			if len(req.Questions) > 1 && pv.reqDeck.reqQuestionIdx < len(req.Questions)-1 {
				nextBtn := agentReqActionButton(c, agentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf,
					Key: "q-next", Label: tx.AgentReqNext(),
					Primary: true, Disabled: submitting, DisableMotion: disableMotion,
					OnClick: func() {
						if pv.reqDeck.reqQuestionIdx < len(req.Questions)-1 {
							pv.reqDeck.reqQuestionIdx++
						}
					},
				})
				nextBtn.Children(func() {
					ui.Text(c, tx.AgentReqNext()).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
					kit.ForwardIcon.StandardView(c, p.AccentOnSolid).Shrink(0)
				})
			} else {
				subBtn := agentReqActionButton(c, agentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf,
					Key: "q-submit", Label: tx.AgentReqSubmit(),
					Primary: true, Disabled: submitting, DisableMotion: disableMotion,
					OnClick: func() {
						answers := buildAgentUserInputAnswers(req, pv)
						st.triggerBurst(c, disableMotion)
						a.agentRespondRequest(sessionID, req.ID, agentproto.RequestDecision{
							Action:             "accept",
							Answers:            answers,
							HandlerAttribution: "user",
						})
					},
				})
				subBtn.Draw(func(_ *ui.Painter, r ui.Rect) {
					if st != nil && !st.anim.animatingOut {
						st.primaryBtnBounds = r
					}
				})
				subBtn.Children(func() {
					ui.Text(c, tx.AgentReqSubmit()).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
					agentRenderKeycap(c, dark, p, tones, "↩", true)
				})
			}
		})
	})
}

func formatMcpNumber(v float64) string {
	if !math.IsNaN(v) && !math.IsInf(v, 0) && v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

func formatMcpRangeFloatHint(tx locales.Messages, minPtr, maxPtr *float64) string {
	switch {
	case minPtr != nil && maxPtr != nil:
		return tx.AgentReqRangeMinMax(formatMcpNumber(*minPtr), formatMcpNumber(*maxPtr))
	case minPtr != nil:
		return tx.AgentReqRangeMin(formatMcpNumber(*minPtr))
	case maxPtr != nil:
		return tx.AgentReqRangeMax(formatMcpNumber(*maxPtr))
	default:
		return ""
	}
}

func formatMcpRangeIntHint(tx locales.Messages, minPtr, maxPtr *int) string {
	var minF, maxF *float64
	if minPtr != nil {
		v := float64(*minPtr)
		minF = &v
	}
	if maxPtr != nil {
		v := float64(*maxPtr)
		maxF = &v
	}
	return formatMcpRangeFloatHint(tx, minF, maxF)
}

func seedAgentMcpFormDefaults(req agentproto.PendingRequest, pv *agentPaneView) {
	if pv == nil || req.Kind != agentproto.PendingRequestMcpElicitation || len(req.ElicitationFields) == 0 {
		return
	}
	if pv.reqDeck.reqDraftAnswers == nil {
		pv.reqDeck.reqDraftAnswers = make(map[string][]string, len(req.ElicitationFields))
	}
	if pv.reqDeck.reqOtherSelected == nil {
		pv.reqDeck.reqOtherSelected = make(map[string]bool)
	}
	seedKey := "__mcp_seeded_" + req.ID
	if pv.reqDeck.reqOtherSelected[seedKey] {
		return
	}
	pv.reqDeck.reqOtherSelected[seedKey] = true
	for _, f := range req.ElicitationFields {
		if existing := pv.reqDeck.reqDraftAnswers[f.Name]; len(existing) > 0 {
			continue
		}
		if len(f.Default) > 0 {
			pv.reqDeck.reqDraftAnswers[f.Name] = append([]string(nil), f.Default...)
		} else if f.Type == "boolean" {
			pv.reqDeck.reqDraftAnswers[f.Name] = []string{"false"}
		}
	}
}

func validateAgentMcpField(tx locales.Messages, f agentproto.ElicitationField, vals []string) (bool, string) {
	switch f.Type {
	case "boolean":
		if len(vals) > 0 {
			s := strings.TrimSpace(vals[0])
			if strings.EqualFold(s, "true") || strings.EqualFold(s, "false") || s == "1" || s == "0" {
				return true, ""
			}
		}
		return !f.Required, ""
	case "integer":
		raw := ""
		if len(vals) > 0 {
			raw = strings.TrimSpace(vals[0])
		}
		if raw == "" {
			return !f.Required, ""
		}
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return false, tx.AgentReqInvalidNumber()
		}
		fv := float64(n)
		if (f.MinValue != nil && fv < *f.MinValue) || (f.MaxValue != nil && fv > *f.MaxValue) {
			return false, formatMcpRangeFloatHint(tx, f.MinValue, f.MaxValue)
		}
		return true, ""
	case "number":
		raw := ""
		if len(vals) > 0 {
			raw = strings.TrimSpace(vals[0])
		}
		if raw == "" {
			return !f.Required, ""
		}
		fv, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(fv) || math.IsInf(fv, 0) {
			return false, tx.AgentReqInvalidNumber()
		}
		if (f.MinValue != nil && fv < *f.MinValue) || (f.MaxValue != nil && fv > *f.MaxValue) {
			return false, formatMcpRangeFloatHint(tx, f.MinValue, f.MaxValue)
		}
		return true, ""
	case "array":
		count := 0
		if len(f.Options) == 0 && len(vals) == 1 && strings.Contains(vals[0], ",") {
			for _, part := range strings.Split(vals[0], ",") {
				if strings.TrimSpace(part) != "" {
					count++
				}
			}
		} else {
			for _, v := range vals {
				if strings.TrimSpace(v) != "" {
					count++
				}
			}
		}
		if count == 0 {
			if f.Required || (f.MinItems != nil && *f.MinItems > 0) {
				return false, ""
			}
			return true, ""
		}
		if (f.MinItems != nil && count < *f.MinItems) || (f.MaxItems != nil && count > *f.MaxItems) {
			return false, formatMcpRangeIntHint(tx, f.MinItems, f.MaxItems)
		}
		return true, ""
	default:
		raw := ""
		if len(vals) > 0 {
			raw = vals[0]
			if !f.IsSecret {
				raw = strings.TrimSpace(raw)
			}
		}
		if raw == "" {
			return !f.Required, ""
		}
		ln := len([]rune(raw))
		if (f.MinLength != nil && ln < *f.MinLength) || (f.MaxLength != nil && ln > *f.MaxLength) {
			return false, formatMcpRangeIntHint(tx, f.MinLength, f.MaxLength)
		}
		return true, ""
	}
}

func isAgentMcpFormValid(tx locales.Messages, req agentproto.PendingRequest, pv *agentPaneView) bool {
	if len(req.ElicitationFields) == 0 {
		return true
	}
	var answers map[string][]string
	if pv != nil {
		answers = pv.reqDeck.reqDraftAnswers
	}
	for _, f := range req.ElicitationFields {
		vals := answers[f.Name]
		if len(vals) == 0 && len(f.Default) > 0 && (pv == nil || pv.reqDeck.reqOtherSelected == nil || !pv.reqDeck.reqOtherSelected["__mcp_seeded_"+req.ID]) {
			vals = f.Default
		} else if len(vals) == 0 && f.Type == "boolean" && (pv == nil || pv.reqDeck.reqOtherSelected == nil || !pv.reqDeck.reqOtherSelected["__mcp_seeded_"+req.ID]) {
			vals = []string{"false"}
		}
		if ok, _ := validateAgentMcpField(tx, f, vals); !ok {
			return false
		}
	}
	return true
}

func buildAgentMcpFormAnswers(req agentproto.PendingRequest, pv *agentPaneView) map[string][]string {
	out := make(map[string][]string, len(req.ElicitationFields))
	var draft map[string][]string
	if pv != nil {
		draft = pv.reqDeck.reqDraftAnswers
	}
	for _, f := range req.ElicitationFields {
		vals := draft[f.Name]
		switch f.Type {
		case "boolean":
			if len(vals) == 0 {
				if len(f.Default) > 0 {
					vals = f.Default
				} else {
					vals = []string{"false"}
				}
			}
			s := strings.TrimSpace(vals[0])
			if strings.EqualFold(s, "true") || s == "1" {
				out[f.Name] = []string{"true"}
			} else {
				out[f.Name] = []string{"false"}
			}
		case "array":
			var items []string
			if len(f.Options) == 0 && len(vals) == 1 && strings.Contains(vals[0], ",") {
				for _, part := range strings.Split(vals[0], ",") {
					if trimmed := strings.TrimSpace(part); trimmed != "" {
						items = append(items, trimmed)
					}
				}
			} else {
				for _, v := range vals {
					if strings.TrimSpace(v) != "" {
						items = append(items, v)
					}
				}
			}
			if len(items) > 0 || f.Required {
				if items == nil {
					items = []string{}
				}
				out[f.Name] = items
			}
		default:
			raw := ""
			if len(vals) > 0 {
				raw = vals[0]
				if !f.IsSecret {
					raw = strings.TrimSpace(raw)
				}
			}
			if raw != "" || f.Required {
				out[f.Name] = []string{raw}
			}
		}
	}
	return out
}

type agentMcpCardArgs struct {
	t             *ui.Theme
	p             kit.Palette
	tones         agentTones
	tx            locales.Messages
	blk           *UIBlock
	pv            *agentPaneView
	st            *agentDeckUIState
	req           agentproto.PendingRequest
	queueLen      int
	disableMotion bool
	closing       bool
}

func (a *app) renderAgentMcpElicitationCard(c *ui.Context, args agentMcpCardArgs) {
	t, p, tones, tx, blk, pv, st, req, queueLen, disableMotion, closing :=
		args.t, args.p, args.tones, args.tx, args.blk, args.pv, args.st, args.req, args.queueLen, args.disableMotion, args.closing
	surf := a.agentSurfaces(t, p)
	sessionID := kit.FirstNonEmptyString(req.SessionID, blk.SessionID)
	submitting := closing || pv.reqDeck.reqSubmitting || (a.agent.reqInFlight != nil && a.agent.reqInFlight[req.ID])
	rc := agentReqRenderCtx{
		Theme:         t,
		Palette:       p,
		Tones:         tones,
		Surface:       surf,
		Tx:            tx,
		Block:         blk,
		Pane:          pv,
		Deck:          st,
		Req:           req,
		SessionID:     sessionID,
		Submitting:    submitting,
		DisableMotion: disableMotion,
	}

	isForm := len(req.ElicitationFields) > 0
	if isForm {
		seedAgentMcpFormDefaults(req, pv)
	}
	formValid := !isForm || isAgentMcpFormValid(tx, req, pv)

	card := ui.Column(c.Key("inline-mcp-elicit-"+req.ID)).FillWidth().MinWidth(0).
		Padding(12, 14, 12, 14).Gap(10).Radius(16).
		Background(surf.PopoverBg).Border(0.75, tones.CardBorder).
		Shadow(0, 4, 18, 0, ui.RGBA(0, 0, 0, .07)).
		Focusable().Role(ui.RoleRegion).Label(tx.AgentReqMcpTitle())
	card.Children(func() {
		a.renderAgentMcpElicitationHeader(c, rc, queueLen)
		if isForm {
			ui.Box(c).Height(0.5).FillWidth().Background(tones.CardBorder)
			scrollMaxH := float32(340)
			if _, winH := c.Size(); winH > 0 {
				scrollMaxH = min(340, max(210, winH*0.46))
			}
			if a.viewport.DockedComposer && a.viewport.IsCompactOrShort() {
				scrollMaxH = 180
				if a.viewport.KeyboardOpen {
					scrollMaxH = 132
				}
			}
			sc := ui.Scroll(c.Key("mcp-form-scroll-"+req.ID)).FillWidth().MaxHeight(scrollMaxH).
				TrackScroll(st.scrollForQuestions(req.ID+"-mcp")).ScrollbarAxes(false, true).
				ScrollbarStyle(agentReqScrollbarStyle(tones)).MinWidth(0)
			sc.Children(func() {
				ui.Column(c.Key("mcp-form-fields-"+req.ID)).FillWidth().Gap(12).Padding(2, 8, 4, 0).MinWidth(0).Children(func() {
					for _, f := range req.ElicitationFields {
						a.renderAgentMcpField(c, rc, f)
					}
				})
			})
		}
		ui.Box(c).Height(0.5).FillWidth().Background(tones.CardBorder)
		a.renderAgentMcpElicitationFooter(c, rc, isForm, formValid, closing)
	})
	if !closing {
		a.bindAgentPendingRequestShortcuts(c, blk, pv, st, req, card, false)
	}
}

func (a *app) renderAgentMcpElicitationHeader(c *ui.Context, rc agentReqRenderCtx, queueLen int) {
	p, tones, tx, blk, req := rc.Palette, rc.Tones, rc.Tx, rc.Block, rc.Req
	hasSubagent := req.SubagentSessionID != "" || strings.TrimSpace(req.SubagentTitle) != ""
	serverName := strings.TrimSpace(req.ServerName)
	reason := strings.TrimSpace(req.Reason)
	rawURL := strings.TrimSpace(req.ElicitationURL)

	ui.Column(c.Key("req-mcp-hdr-block-" + req.ID)).FillWidth().Gap(5).MinWidth(0).Children(func() {
		ui.Row(c.Key("req-mcp-hdr-" + req.ID)).FillWidth().MinHeight(24).Gap(8).AlignItems(ui.Center).Wrap().MinWidth(0).Children(func() {
			ui.Row(c.Key("req-mcp-title-" + req.ID)).Gap(7).AlignItems(ui.Center).Grow(1).Shrink(1).MinWidth(120).Children(func() {
				agentMcpIcon.StandardView(c, p.Accent).Shrink(0)
				ui.Text(c, tx.AgentReqMcpTitle()).FontSize(14).FontWeight(600).TextColor(p.Text).
					SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			})
			if hasSubagent || serverName != "" || req.ForwardedToDispatcher || queueLen > 1 {
				ui.Row(c.Key("req-mcp-badges-" + req.ID)).Gap(6).AlignItems(ui.Center).Wrap().Shrink(0).Children(func() {
					if hasSubagent {
						subTitle := firstNonEmptyString(strings.TrimSpace(req.SubagentTitle), tx.AgentSubagentLabel())
						badgeText := tx.AgentSubagentAttributionBadge(subTitle)
						if req.SubagentSessionID != "" {
							btn := ui.ButtonBase(c.Key("inline-mcp-subagent-"+req.ID)).Height(20).Padding(0, 7).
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
							kit.AgentReqPillBadge(c, p.Accent.Alpha(0.12), p.Accent.Alpha(0.28), p.Accent, badgeText, false)
						}
					}
					if serverName != "" {
						ui.Box(c).Padding(2, 8).Radius(6).Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).Shrink(0).Children(func() {
							ui.Text(c, serverName).FontSize(11).FontWeight(500).TextColor(tones.Secondary).SingleLine()
						})
					}
					if req.ForwardedToDispatcher {
						kit.AgentReqPillBadge(c, p.InfoContainer, p.Info.Alpha(0.28), p.InfoOnContainer, tx.AgentReqForwardedDispatcher(), false)
					}
					if queueLen > 1 {
						kit.AgentReqPillBadge(c, rc.Surface.SegmentTrackBg, tones.CardBorder, tones.Secondary, tx.AgentReqQueueBadge(1, queueLen), true)
					}
				})
			}
		})
		if reason != "" {
			ui.Text(c, reason).FontSize(12.5).TextColor(tones.Secondary).FillWidth().MinWidth(0)
		}
		if rawURL != "" {
			a.renderAgentMcpURLRow(c, rc)
		}
	})
}

func (a *app) renderAgentMcpElicitationFooter(c *ui.Context, rc agentReqRenderCtx, isForm, formValid, closing bool) {
	dark, p, tones, surf, tx, pv, st, req, sessionID, submitting, disableMotion :=
		rc.dark(), rc.Palette, rc.Tones, rc.Surface, rc.Tx, rc.Pane, rc.Deck, rc.Req, rc.SessionID, rc.Submitting, rc.DisableMotion
	primaryLabel := tx.AgentReqAllowOnce()
	if isForm {
		primaryLabel = tx.AgentReqSubmit()
	}
	btnH := a.touchControlSize(c, 28)
	ui.Row(c.Key("req-mcp-actions")).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
		if isForm {
			cancelBtn := ui.ButtonBase(c.Key("mcp-cancel")).Height(btnH).Padding(0, 10).Radius(8).
				Gap(5).Center().Shrink(0).Label(tx.AgentReqCancel()).Disabled(submitting)
			if !submitting {
				if cancelBtn.Pressed() {
					cancelBtn.Background(p.Pressed)
				} else if kit.TouchHover(c, cancelBtn) {
					cancelBtn.Background(p.Hover)
				}
				kit.ApplyTouchPressScale(c, cancelBtn, 0.95, disableMotion)
			}
			cancelBtn.Children(func() {
				ui.Text(c, tx.AgentReqCancel()).FontSize(12.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
				agentRenderKeycap(c, dark, p, tones, "Esc", false)
			})
			cancelBtn.OnClick(func() {
				if submitting {
					return
				}
				kit.PlayTouchHapticLight(c)
				a.agentRespondRequest(sessionID, req.ID, agentproto.RequestDecision{
					Action:             "cancel",
					HandlerAttribution: "user",
				})
			})
		} else {
			decBtn := ui.ButtonBase(c.Key("mcp-decline")).Height(btnH).Padding(0, 10).Radius(8).
				Gap(5).Center().Shrink(0).Label(tx.AgentReqDecline()).Disabled(submitting)
			if !submitting {
				if decBtn.Pressed() {
					decBtn.Background(p.DangerContainer)
				} else if kit.TouchHover(c, decBtn) {
					decBtn.Background(p.DangerContainer.Alpha(0.68))
				}
				kit.ApplyTouchPressScale(c, decBtn, 0.95, disableMotion)
			}
			decBtn.Children(func() {
				fg := tones.Secondary
				if !submitting && (decBtn.Hovered() || decBtn.Pressed()) {
					fg = p.DangerOnContainer
				}
				ui.Text(c, tx.AgentReqDecline()).FontSize(12.5).FontWeight(500).TextColor(fg).SingleLine()
				agentRenderKeycap(c, dark, p, tones, "Esc", false)
			})
			decBtn.OnClick(func() {
				if submitting {
					return
				}
				kit.PlayTouchHapticWarning(c)
				a.agentRespondRequest(sessionID, req.ID, agentproto.RequestDecision{
					Action:             "decline",
					HandlerAttribution: "user",
				})
			})
		}

		ui.Row(c.Key("req-mcp-right")).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			if !isForm && req.AllowSessionScope {
				sessBtn := ui.ButtonBase(c.Key("mcp-allow-session")).Height(btnH).Padding(0, 10).Radius(8).
					Center().Shrink(0).Label(tx.AgentReqAllowSession()).Disabled(submitting)
				bg := p.SurfaceSubtle
				if !submitting {
					if sessBtn.Pressed() {
						bg = p.Pressed
					} else if kit.TouchHover(c, sessBtn) {
						bg = surf.RowHover
					}
					kit.ApplyTouchPressScale(c, sessBtn, 0.96, disableMotion)
				}
				sessBtn.Background(bg).Border(0.5, tones.CardBorder)
				sessBtn.Children(func() {
					ui.Text(c, tx.AgentReqAllowSession()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
				})
				sessBtn.OnClick(func() {
					if submitting {
						return
					}
					kit.PlayTouchHapticSelection(c)
					st.triggerBurst(c, disableMotion)
					a.agentRespondRequest(sessionID, req.ID, agentproto.RequestDecision{
						Action:             "acceptForSession",
						HandlerAttribution: "user",
					})
				})
			}

			enabled := !submitting && formValid
			allowBtn := ui.ButtonBase(c.Key("mcp-allow")).Height(btnH).Padding(0, 14).Radius(8).
				Gap(6).Center().Shrink(0).Label(primaryLabel).Disabled(!enabled)
			labelColor := p.AccentOnSolid
			if !enabled {
				disBg := p.Text.Alpha(0.07)
				if dark {
					disBg = ui.RGB(255, 255, 255).Alpha(0.09)
				}
				allowBtn.Background(disBg).Border(0.5, tones.CardBorder.Alpha(0.6))
				labelColor = tones.Tertiary
			} else {
				allowBtn.InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.24))
				if allowBtn.Pressed() {
					allowBtn.Background(p.Accent.Alpha(0.84))
				} else if kit.TouchHover(c, allowBtn) {
					allowBtn.Background(p.Accent.Alpha(0.92))
				} else {
					allowBtn.Background(p.Accent)
				}
				if allowBtn.Pressed() && !disableMotion {
					allowBtn.Scale(0.96, 0.96)
				}
			}
			allowBtn.Draw(func(_ *ui.Painter, r ui.Rect) {
				if st != nil && !closing {
					st.primaryBtnBounds = r
				}
			})
			allowBtn.Children(func() {
				ui.Text(c, primaryLabel).FontSize(12.5).FontWeight(600).TextColor(labelColor).SingleLine()
				agentRenderReturnKeycap(c, dark, p, tones, enabled)
			})
			allowBtn.OnClick(func() {
				if !enabled {
					return
				}
				kit.PlayTouchHapticSuccess(c)
				var answers map[string][]string
				if isForm {
					answers = buildAgentMcpFormAnswers(req, pv)
				}
				st.triggerBurst(c, disableMotion)
				a.agentRespondRequest(sessionID, req.ID, agentproto.RequestDecision{
					Action:             "accept",
					Answers:            answers,
					HandlerAttribution: "user",
				})
			})
		})
	})
}
