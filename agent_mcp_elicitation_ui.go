package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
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
							agentReqPillBadge(c, p.SurfaceSubtle, tones.CardBorder, tones.Secondary, tx.AgentReqOptionalBadge(), false)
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
							a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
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
						checkIcon.standardView(c, p.Accent).Shrink(0)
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
				a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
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
					backIcon.standardView(c, fg).Shrink(0)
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
					forwardIcon.standardView(c, p.AccentOnSolid).Shrink(0)
				})
			} else {
				subBtn := agentReqActionButton(c, agentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf,
					Key: "q-submit", Label: tx.AgentReqSubmit(),
					Primary: true, Disabled: submitting, DisableMotion: disableMotion,
					OnClick: func() {
						answers := buildAgentUserInputAnswers(req, pv)
						st.triggerBurst(c, disableMotion)
						a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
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

func seedAgentMcpFormDefaults(req agentsvc.PendingRequest, pv *agentPaneView) {
	if pv == nil || req.Kind != agentsvc.PendingRequestMcpElicitation || len(req.ElicitationFields) == 0 {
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

func validateAgentMcpField(tx locales.Messages, f agentsvc.ElicitationField, vals []string) (bool, string) {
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

func isAgentMcpFormValid(tx locales.Messages, req agentsvc.PendingRequest, pv *agentPaneView) bool {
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

func buildAgentMcpFormAnswers(req agentsvc.PendingRequest, pv *agentPaneView) map[string][]string {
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

func (a *app) renderAgentMcpElicitationBody(c *ui.Context, rc agentReqRenderCtx) {
	tones, tx, pv, st, req := rc.Tones, rc.Tx, rc.Pane, rc.Deck, rc.Req
	isForm := len(req.ElicitationFields) > 0
	if isForm {
		seedAgentMcpFormDefaults(req, pv)
	}
	formValid := !isForm || isAgentMcpFormValid(tx, req, pv)

	ui.Column(c.Key("req-mcp-body")).FillWidth().Padding(5, 14, 10, 14).Gap(7).MinWidth(0).Children(func() {
		if strings.TrimSpace(req.Reason) != "" {
			ui.Text(c, strings.TrimSpace(req.Reason)).FontSize(12).TextColor(tones.Secondary).FillWidth().MinWidth(0)
		}
		a.renderAgentMcpURLRow(c, rc)
		if isForm {
			sc := ui.Scroll(c.Key("mcp-form-scroll-"+req.ID)).FillWidth().MaxHeight(232).
				TrackScroll(st.scrollForQuestions(req.ID+"-mcp")).ScrollbarAxes(false, true).
				ScrollbarStyle(agentReqScrollbarStyle(tones)).MinWidth(0)
			sc.Children(func() {
				ui.Column(c.Key("mcp-form-fields-"+req.ID)).FillWidth().Gap(9).Padding(0, 2, 0, 0).MinWidth(0).Children(func() {
					for _, f := range req.ElicitationFields {
						a.renderAgentMcpField(c, rc, f)
					}
				})
			})
		}
		a.renderAgentMcpElicitationFooter(c, rc, isForm, formValid)
	})
}

func (a *app) renderAgentMcpElicitationFooter(c *ui.Context, rc agentReqRenderCtx, isForm, formValid bool) {
	dark, p, tones, surf, tx, pv, st, req, sessionID, submitting, disableMotion :=
		rc.dark(), rc.Palette, rc.Tones, rc.Surface, rc.Tx, rc.Pane, rc.Deck, rc.Req, rc.SessionID, rc.Submitting, rc.DisableMotion
	primaryLabel := tx.AgentReqAllowOnce()
	if isForm {
		primaryLabel = tx.AgentReqSubmit()
	}
	ui.Row(c.Key("req-mcp-actions")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Row(c.Key("req-mcp-left")).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			decBtn := agentReqActionButton(c, agentReqButtonOpts{
				Palette: p, Tones: tones, Surface: surf,
				Key: "mcp-decline", Label: tx.AgentReqDecline(),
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

			cancelBtn := agentReqGhostButton(c, agentReqButtonOpts{
				Palette: p, Surface: surf,
				Key: "mcp-cancel", Label: tx.AgentReqCancel(),
				Disabled: submitting, DisableMotion: disableMotion,
				OnClick: func() {
					a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
						Action:             "cancel",
						HandlerAttribution: "user",
					})
				},
			})
			cancelBtn.Children(func() {
				ui.Text(c, tx.AgentReqCancel()).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine()
			})
		})

		ui.Box(c).Grow(1).MinWidth(4)

		if !isForm && req.AllowSessionScope {
			sessBtn := agentReqGhostButton(c, agentReqButtonOpts{
				Palette: p, Surface: surf,
				Key: "mcp-allow-session", Label: tx.AgentReqAllowSession(),
				Disabled: submitting, DisableMotion: disableMotion,
				OnClick: func() {
					st.triggerBurst(c, disableMotion)
					a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
						Action:             "acceptForSession",
						HandlerAttribution: "user",
					})
				},
			})
			sessBtn.Children(func() {
				ui.Text(c, tx.AgentReqAllowSession()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
			})
		}

		allowBtn := agentReqActionButton(c, agentReqButtonOpts{
			Palette: p, Tones: tones, Surface: surf,
			Key: "mcp-allow", Label: primaryLabel,
			Primary: true, Disabled: submitting || !formValid, DisableMotion: disableMotion,
			OnClick: func() {
				var answers map[string][]string
				if isForm {
					answers = buildAgentMcpFormAnswers(req, pv)
				}
				st.triggerBurst(c, disableMotion)
				a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
					Action:             "accept",
					Answers:            answers,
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
			ui.Text(c, primaryLabel).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
			agentRenderKeycap(c, dark, p, tones, "↩", true)
		})
	})
}
