package approvals

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (ctrl *Controller) renderUserInputBody(c *ui.Context, rc reqRenderCtx) {
	p, tones, surf, tx, draft, st, req, sessionID, submitting, disableMotion :=
		rc.Palette, rc.Tones, rc.Surface, rc.Tx, rc.Draft, rc.Deck, rc.Req, rc.SessionID, rc.Submitting, rc.DisableMotion
	dark := c.Theme().Dark
	if st.lastQReqID != req.ID {
		st.lastQReqID = req.ID
		st.lastQIdx = draft.questionIdx()
		st.qSwitchAt = time.Time{}
	} else if st.lastQIdx != draft.questionIdx() {
		st.lastQIdx = draft.questionIdx()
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
			qIdx := draft.clampQuestionIdx(len(req.Questions))
			q := req.Questions[qIdx]
			draft.ensureDraftAnswers()
			draft.ensureOtherSelected()
			draft.ensureOtherText()

			qCol := ui.Column(c.Key("req-q-panel-" + strconv.Itoa(qIdx))).FillWidth().Gap(7).MinWidth(0)
			if qAlpha < 0.999 {
				qCol.Opacity(qAlpha)
			}
			qCol.Children(func() {
				_, _, qPrimary, qRail := ctrl.translatedQuestionDisplay(rc.TransView, qIdx, q)
				if qPrimary != "" || q.Optional {
					ui.Column(c.Key("req-q-title-wrap-" + req.ID + "-" + q.ID)).FillWidth().Gap(3).MinWidth(0).Children(func() {
						ui.Row(c.Key("req-q-title-row-" + req.ID + "-" + q.ID)).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().MinWidth(0).Children(func() {
							if qPrimary != "" {
								if md, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
									BlockID: rc.BlockID, Source: qPrimary, Style: AgentMarkdownChatStyle,
								}); ok {
									md.Grow(1).Shrink(1).MinWidth(0)
								} else {
									ui.Text(c, cleanAgentLabel(qPrimary)).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).Shrink(1).MinWidth(0)
								}
							}
							if q.Optional {
								kit.AgentReqPillBadge(c, p.SurfaceSubtle, tones.CardBorder, tones.Secondary, tx.AgentReqOptionalBadge(), false)
							}
						})
						if qRail != "" {
							ctrl.renderTranslatedTextBlock(c, translatedMarkdownBlockOpts{
								Theme:     rc.Theme,
								Palette:   p,
								Tones:     tones,
								BlockID:   rc.BlockID,
								Key:       "req-q-title-tr-" + req.ID + "-" + q.ID,
								RailZh:    qRail,
								Style:     AgentMarkdownChatStyle,
								RailStyle: AgentMarkdownChatStyle,
							})
						}
					})
				}

				if len(q.Options) > 0 || q.AllowsTypedAnswer() {
					ctrl.renderUserInputOptionsList(c, rc)
				}

				if draft.otherSelected(q.ID) || len(q.Options) == 0 {
					ph := tx.AgentReqOtherPlaceholder()
					if q.IsSecret {
						ph = tx.AgentReqSecretPlaceholder()
					}
					val := draft.otherText(q.ID)
					inputBox := ui.Row(c.Key("q-other-box-"+q.ID)).FillWidth().Padding(6, 9).Radius(8).
						AlignItems(ui.Center).MinWidth(0)
					kit.AgentTrayFieldSurface(inputBox, dark, p, tones, false, false)
					inputBox.Children(func() {
						in := ui.TextInputBase(c.Key("q-other-in"), &val).
							Bind(&st.otherInputHandle).
							FillWidth().MinWidth(0).
							FontSize(kit.FontBody).TextColor(p.Text).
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
							draft.setOtherText(q.ID, val)
						})
						in.OnSubmit(func() {
							draft.setOtherText(q.ID, val)
							if submitting {
								return
							}
							if draft.questionIdx() < len(req.Questions)-1 {
								draft.setQuestionIdx(draft.questionIdx() + 1)
								return
							}
							answers := BuildUserInputAnswers(req, draft)
							st.triggerBurst(c, disableMotion)
							ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
								Action:             "accept",
								Answers:            answers,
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
				}
			})
		}

		ctrl.renderUserInputFooter(c, rc)
	})
}

func (ctrl *Controller) renderUserInputOptionsList(c *ui.Context, rc reqRenderCtx) {
	p, tones, surf, tx, draft, st, req, submitting, disableMotion :=
		rc.Palette, rc.Tones, rc.Surface, rc.Tx, rc.Draft, rc.Deck, rc.Req, rc.Submitting, rc.DisableMotion
	dark := c.Theme().Dark
	qIdx := draft.clampQuestionIdx(len(req.Questions))
	q := req.Questions[qIdx]
	selectedAns := draft.answersFor(q.ID)
	otherSelected := draft.otherSelected(q.ID) || len(q.Options) == 0
	sc := ui.Scroll(c.Key("q-opts-scroll-"+q.ID)).FillWidth().MaxHeight(200).
		TrackScroll(st.scrollForQuestions(req.ID+"-"+q.ID)).ScrollbarAxes(false, true).
		ScrollbarStyle(kit.AgentReqScrollbarStyle(tones)).MinWidth(0)
	sc.Children(func() {
		ui.Column(c.Key("req-q-opts")).FillWidth().Gap(5).MinWidth(0).Children(func() {
			renderOptionRow := func(key string, num int, title, titleRail, desc, descRail, preview string, selected bool, onPick func()) {
				rowBtn := ui.ButtonBase(c.Key(key)).FillWidth().
					Padding(7, 9).Radius(8).Gap(8).AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).
					Label(title).AccessSelected(selected).Disabled(submitting)
				if selected {
					rowBtn.Background(surf.RowSelected).Border(1, p.Accent.Alpha(0.55))
				} else {
					kit.AgentTrayFieldSurface(rowBtn, dark, p, tones, rowBtn.Hovered(), rowBtn.Pressed())
				}
				if !submitting && rowBtn.Pressed() && !disableMotion && !kit.UsesTouchControls(c) {
					rowBtn.Scale(0.96, 0.96)
				}
				rowBtn.Children(func() {
					numBox := ui.Box(c).Size(19, 19).Radius(5).Center().Shrink(0)
					if selected {
						numBox.Background(p.Accent).Children(func() {
							ui.Text(c, strconv.Itoa(num)).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
								FontFeatures("tnum").TextColor(p.AccentOnSolid).SingleLine()
						})
					} else {
						numBox.Background(p.Canvas).Border(0.5, tones.CardBorder).Children(func() {
							ui.Text(c, strconv.Itoa(num)).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
								FontFeatures("tnum").TextColor(tones.Secondary).SingleLine()
						})
					}
					ui.Column(c.Key(key + "-txt")).Grow(1).Shrink(1).Gap(2).MinWidth(0).Children(func() {
						ctrl.renderTranslatedTextBlock(c, translatedMarkdownBlockOpts{
							Theme:       rc.Theme,
							Palette:     p,
							Tones:       tones,
							BlockID:     rc.BlockID,
							Key:         key + "-title",
							Primary:     title,
							RailZh:      titleRail,
							Style:       AgentMarkdownChatStyle,
							RailStyle:   AgentMarkdownCardStyle,
							PrimaryTone: p.Text,
							PrimarySize: 12.5,
							PrimaryWt:   500,
						})
						if strings.TrimSpace(desc) != "" {
							ctrl.renderTranslatedTextBlock(c, translatedMarkdownBlockOpts{
								Theme:       rc.Theme,
								Palette:     p,
								Tones:       tones,
								BlockID:     rc.BlockID,
								Key:         key + "-desc",
								Primary:     desc,
								RailZh:      descRail,
								Style:       AgentMarkdownCardStyle,
								RailStyle:   AgentMarkdownCardStyle,
								PrimaryTone: tones.Secondary,
								PrimarySize: 11,
							})
						}
						if prev := strings.TrimSpace(preview); prev != "" {
							ui.Text(c, prev).Font(ctrl.host.MonoFontFamily()).FontSize(ctrl.host.ScaledCardMonoFont(kit.FontCaption)).
								TextColor(tones.Secondary).FillWidth().MinWidth(0)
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
				labelPrimary, labelRail, descPrimary, descRail := ctrl.translatedOptionDisplay(rc.TransView, qIdx, q, idx, choice)
				renderOptionRow("q-opt-"+strconv.Itoa(idx), idx+1, labelPrimary, labelRail, descPrimary, descRail, choice.Preview, isSel, func() {
					draft.setOtherSelected(q.ID, false)
					if isSel && q.Optional {
						draft.setAnswers(q.ID, nil)
					} else {
						draft.setAnswers(q.ID, []string{choice.Label})
					}
				})
			}

			if q.AllowsTypedAnswer() && len(q.Options) > 0 {
				renderOptionRow("q-other-opt", len(q.Options)+1, tx.AgentReqOtherOption(), "", "", "", "", otherSelected, func() {
					draft.setOtherSelected(q.ID, true)
					draft.setAnswers(q.ID, nil)
					st.wantFocusOther = true
				})
			}
		})
	})
}

func (ctrl *Controller) renderUserInputFooter(c *ui.Context, rc reqRenderCtx) {
	p, tones, surf, tx, draft, st, req, sessionID, submitting, disableMotion :=
		rc.Palette, rc.Tones, rc.Surface, rc.Tx, rc.Draft, rc.Deck, rc.Req, rc.SessionID, rc.Submitting, rc.DisableMotion
	dark := c.Theme().Dark
	ui.Row(c.Key("req-q-actions")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
		cancelBtn := kit.AgentReqGhostButton(c, kit.AgentReqButtonOpts{
			Palette: p, Surface: surf,
			Key: "q-cancel", Label: tx.AgentReqCancel(),
			Disabled: submitting, DisableMotion: disableMotion,
			OnClick: func() {
				ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
					Action:             "cancel",
					HandlerAttribution: "user",
				})
			},
		}).Margin(0, 0, 0, -7)
		cancelBtn.Children(func() {
			ui.Text(c, tx.AgentReqCancel()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine()
			kit.AgentRenderKeycap(c, dark, p, tones, "Esc", false)
		})

		ui.Row(c.Key("req-q-nav")).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			if len(req.Questions) > 1 {
				prevDisabled := submitting || draft.questionIdx() <= 0
				prevBtn := kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf,
					Key: "q-prev", Label: tx.AgentReqPrev(),
					Disabled: prevDisabled, DisableMotion: disableMotion,
					OnClick: func() {
						if draft.questionIdx() > 0 {
							draft.setQuestionIdx(draft.questionIdx() - 1)
						}
					},
				})
				prevBtn.Children(func() {
					fg := p.Text
					if prevDisabled {
						fg = tones.Secondary.Alpha(0.62)
					}
					kit.BackIcon.StandardView(c, fg).Shrink(0)
					ui.Text(c, tx.AgentReqPrev()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
				})
			}

			if len(req.Questions) > 1 && draft.questionIdx() < len(req.Questions)-1 {
				nextBtn := kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf,
					Key: "q-next", Label: tx.AgentReqNext(),
					Primary: true, Disabled: submitting, DisableMotion: disableMotion,
					OnClick: func() {
						if draft.questionIdx() < len(req.Questions)-1 {
							draft.setQuestionIdx(draft.questionIdx() + 1)
						}
					},
				})
				nextBtn.Children(func() {
					ui.Text(c, tx.AgentReqNext()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.AccentOnSolid).SingleLine()
					kit.ForwardIcon.StandardView(c, p.AccentOnSolid).Shrink(0)
				})
			} else {
				subBtn := kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf,
					Key: "q-submit", Label: tx.AgentReqSubmit(),
					Primary: true, Disabled: submitting, DisableMotion: disableMotion,
					OnClick: func() {
						answers := BuildUserInputAnswers(req, draft)
						st.triggerBurst(c, disableMotion)
						ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
							Action:             "accept",
							Answers:            answers,
							HandlerAttribution: "user",
						})
					},
				})
				subBtn.Draw(func(_ *ui.Painter, r ui.Rect) {
					if st != nil && !st.approvalAnim.animatingOut {
						st.primaryBtnBounds = r
					}
				})
				subBtn.Children(func() {
					ui.Text(c, tx.AgentReqSubmit()).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
					kit.AgentRenderKeycap(c, dark, p, tones, "↩", true)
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

func seedMcpFormDefaults(req agentproto.PendingRequest, draft DraftState) {
	if req.Kind != agentproto.PendingRequestMcpElicitation || len(req.ElicitationFields) == 0 {
		return
	}
	seedKey := "__mcp_seeded_" + req.ID
	if draft.otherSelected(seedKey) {
		return
	}
	draft.setOtherSelected(seedKey, true)
	for _, f := range req.ElicitationFields {
		if existing := draft.answersFor(f.Name); len(existing) > 0 {
			continue
		}
		if len(f.Default) > 0 {
			draft.setAnswers(f.Name, append([]string(nil), f.Default...))
		} else if f.Type == "boolean" {
			draft.setAnswers(f.Name, []string{"false"})
		}
	}
}

func validateMcpField(tx locales.Messages, f agentproto.ElicitationField, vals []string) (bool, string) {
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

func isMcpFormValid(tx locales.Messages, req agentproto.PendingRequest, draft DraftState) bool {
	if len(req.ElicitationFields) == 0 {
		return true
	}
	seeded := draft.otherSelected("__mcp_seeded_" + req.ID)
	for _, f := range req.ElicitationFields {
		vals := draft.answersFor(f.Name)
		if len(vals) == 0 && !seeded {
			if len(f.Default) > 0 {
				vals = f.Default
			} else if f.Type == "boolean" {
				vals = []string{"false"}
			}
		}
		if ok, _ := validateMcpField(tx, f, vals); !ok {
			return false
		}
	}
	return true
}

func buildMcpFormAnswers(req agentproto.PendingRequest, draft DraftState) map[string][]string {
	out := make(map[string][]string, len(req.ElicitationFields))
	for _, f := range req.ElicitationFields {
		vals := draft.answersFor(f.Name)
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

type mcpCardArgs struct {
	t             *ui.Theme
	p             kit.Palette
	tones         kit.AgentTones
	tx            locales.Messages
	blockID       string
	sessionID     string
	draft         DraftState
	st            *DeckState
	req           agentproto.PendingRequest
	queueLen      int
	disableMotion bool
	closing       bool
}

func (ctrl *Controller) renderMcpElicitationCard(c *ui.Context, args mcpCardArgs) {
	t, p, tones, tx, blockID, draft, st, req, queueLen, disableMotion, closing :=
		args.t, args.p, args.tones, args.tx, args.blockID, args.draft, args.st, args.req, args.queueLen, args.disableMotion, args.closing
	surf := ctrl.host.Surfaces(t, p)
	sessionID := kit.FirstNonEmptyString(req.SessionID, args.sessionID)
	submitting := closing || draft.submitting() || ctrl.host.RequestInFlight(req.ID)
	rc := reqRenderCtx{
		Theme:         t,
		Palette:       p,
		Tones:         tones,
		Surface:       surf,
		Tx:            tx,
		BlockID:       blockID,
		Draft:         draft,
		Deck:          st,
		Req:           req,
		SessionID:     sessionID,
		TransView:     ctrl.resolveRequestTranslation(sessionID, req, !closing),
		Submitting:    submitting,
		DisableMotion: disableMotion,
	}

	isForm := len(req.ElicitationFields) > 0
	if isForm {
		seedMcpFormDefaults(req, draft)
	}
	formValid := !isForm || isMcpFormValid(tx, req, draft)

	card := ui.Column(c.Key("inline-mcp-elicit-"+req.ID)).FillWidth().MinWidth(0).
		Padding(12, 14, 12, 14).Gap(10).Radius(16).
		Background(surf.PopoverBg).Border(0.75, tones.CardBorder).
		Shadow(0, 4, 18, 0, ui.RGBA(0, 0, 0, .07)).
		Focusable().Role(ui.RoleRegion).Label(tx.AgentReqMcpTitle())
	card.Children(func() {
		ctrl.renderMcpElicitationHeader(c, rc, queueLen)
		if isForm {
			ui.Box(c).Height(0.5).FillWidth().Background(tones.CardBorder)
			scrollMaxH := float32(340)
			if _, winH := c.Size(); winH > 0 {
				scrollMaxH = min(340, max(210, winH*0.46))
			}
			vp := ctrl.host.Viewport()
			if vp.DockedComposer && vp.IsCompactOrShort() {
				scrollMaxH = 180
				if vp.KeyboardOpen {
					scrollMaxH = 132
				}
			}
			sc := ui.Scroll(c.Key("mcp-form-scroll-"+req.ID)).FillWidth().MaxHeight(scrollMaxH).
				TrackScroll(st.scrollForQuestions(req.ID+"-mcp")).ScrollbarAxes(false, true).
				ScrollbarStyle(kit.AgentReqScrollbarStyle(tones)).MinWidth(0)
			sc.Children(func() {
				ui.Column(c.Key("mcp-form-fields-"+req.ID)).FillWidth().Gap(12).Padding(2, 8, 4, 0).MinWidth(0).Children(func() {
					for fIdx, f := range req.ElicitationFields {
						ctrl.renderMcpField(c, rc, fIdx, f)
					}
				})
			})
		}
		ui.Box(c).Height(0.5).FillWidth().Background(tones.CardBorder)
		ctrl.renderMcpElicitationFooter(c, rc, isForm, formValid, closing)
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

func (ctrl *Controller) renderMcpElicitationHeader(c *ui.Context, rc reqRenderCtx, queueLen int) {
	p, tones, tx, req := rc.Palette, rc.Tones, rc.Tx, rc.Req
	hasSubagent := req.SubagentSessionID != "" || strings.TrimSpace(req.SubagentTitle) != ""
	serverName := strings.TrimSpace(req.ServerName)
	reason := strings.TrimSpace(req.Reason)
	rawURL := strings.TrimSpace(req.ElicitationURL)

	ui.Column(c.Key("req-mcp-hdr-block-" + req.ID)).FillWidth().Gap(5).MinWidth(0).Children(func() {
		ui.Row(c.Key("req-mcp-hdr-" + req.ID)).FillWidth().MinHeight(24).Gap(8).AlignItems(ui.Center).Wrap().MinWidth(0).Children(func() {
			ui.Row(c.Key("req-mcp-title-" + req.ID)).Gap(7).AlignItems(ui.Center).Grow(1).Shrink(1).MinWidth(120).Children(func() {
				kit.ExtensionIcon.StandardView(c, p.Accent).Shrink(0)
				ui.Text(c, tx.AgentReqMcpTitle()).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text).
					SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
				ctrl.renderRequestTranslationStatusPill(c, requestTranslationStatusPillOpts{
					Palette: p,
					Tones:   tones,
					Tx:      tx,
					Key:     "req-mcp-trans-" + req.ID,
					View:    rc.TransView,
					OnRetry: func() {
						if prov, ok := ctrl.host.(requestTranslationProvider); ok {
							prov.RequestPendingRequestTranslation(rc.SessionID, req, true)
						}
					},
				})
			})
			if hasSubagent || serverName != "" || req.ForwardedToDispatcher || queueLen > 1 {
				ui.Row(c.Key("req-mcp-badges-" + req.ID)).Gap(6).AlignItems(ui.Center).Wrap().Shrink(0).Children(func() {
					if hasSubagent {
						badgeText := subagentAttributionBadge(tx, req.SubagentTitle)
						if req.SubagentSessionID != "" {
							btn := ui.ButtonBase(c.Key("inline-mcp-subagent-"+req.ID)).Height(20).Padding(0, 7).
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
								BlockID: rc.BlockID, Key: "inline-mcp-subagent-" + req.ID, Source: badgeText,
								Bg: p.Accent.Alpha(0.12), Border: p.Accent.Alpha(0.28), Fg: p.Accent,
							})
						}
					}
					if serverName != "" {
						ui.Box(c).Padding(2, 8).Radius(6).Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).Shrink(0).Children(func() {
							ui.Text(c, serverName).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine()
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
			ctrl.renderApprovalReason(c, rc, "req-mcp-reason-"+req.ID, kit.FontBody)
		}
		if len(req.PushHooks) > 0 {
			renderSessionScopeWarningRow(c, p, "req-mcp-push-hooks-"+req.ID, tx.AgentReqPushHooksWarningFmt(strings.Join(req.PushHooks, ", ")))
		}
		if rawURL != "" {
			ctrl.renderMcpURLRow(c, rc)
		}
	})
}

func (ctrl *Controller) renderMcpElicitationFooter(c *ui.Context, rc reqRenderCtx, isForm, formValid, closing bool) {
	dark, p, tones, surf, tx, draft, st, req, sessionID, submitting, disableMotion :=
		rc.dark(), rc.Palette, rc.Tones, rc.Surface, rc.Tx, rc.Draft, rc.Deck, rc.Req, rc.SessionID, rc.Submitting, rc.DisableMotion
	primaryLabel := tx.AgentReqAllowOnce()
	if isForm {
		primaryLabel = tx.AgentReqSubmit()
	}
	btnH := ctrl.host.TouchControlSize(c, 28)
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
				ui.Text(c, tx.AgentReqCancel()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine()
				kit.AgentRenderKeycap(c, dark, p, tones, "Esc", false)
			})
			cancelBtn.OnClick(func() {
				if submitting {
					return
				}
				kit.PlayTouchHapticLight(c)
				ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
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
				ui.Text(c, tx.AgentReqDecline()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
				kit.AgentRenderKeycap(c, dark, p, tones, "Esc", false)
			})
			decBtn.OnClick(func() {
				if submitting {
					return
				}
				kit.PlayTouchHapticWarning(c)
				ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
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
					ui.Text(c, tx.AgentReqAllowSession()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
				})
				sessBtn.OnClick(func() {
					if submitting {
						return
					}
					kit.PlayTouchHapticSelection(c)
					st.triggerBurst(c, disableMotion)
					ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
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
				if allowBtn.Pressed() && !disableMotion && !kit.UsesTouchControls(c) {
					allowBtn.Scale(0.96, 0.96)
				}
			}
			allowBtn.Draw(func(_ *ui.Painter, r ui.Rect) {
				if st != nil && !closing {
					st.primaryBtnBounds = r
				}
			})
			allowBtn.Children(func() {
				ui.Text(c, primaryLabel).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(labelColor).SingleLine()
				kit.AgentRenderReturnKeycap(c, dark, p, tones, enabled)
			})
			allowBtn.OnClick(func() {
				if !enabled {
					return
				}
				kit.PlayTouchHapticSuccess(c)
				var answers map[string][]string
				if isForm {
					answers = buildMcpFormAnswers(req, draft)
				}
				st.triggerBurst(c, disableMotion)
				ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
					Action:             "accept",
					Answers:            answers,
					HandlerAttribution: "user",
				})
			})
		})
	})
}
