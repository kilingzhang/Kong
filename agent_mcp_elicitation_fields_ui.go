package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"strconv"
	"strings"
)

func (a *app) renderAgentMcpURLRow(c *ui.Context, rc agentReqRenderCtx) {
	p, tones, tx, req, disableMotion :=
		rc.Palette, rc.Tones, rc.Tx, rc.Req, rc.DisableMotion
	rawURL := strings.TrimSpace(req.ElicitationURL)
	if rawURL == "" {
		return
	}
	urlRow := ui.Row(c.Key("req-mcp-url-row")).FillWidth().Padding(6, 8, 6, 10).Gap(8).Radius(8).
		Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).AlignItems(ui.Center).MinWidth(0)
	urlRow.Children(func() {
		kit.GlobeIcon.StandardView(c, tones.Secondary).Shrink(0)
		ui.Text(c, rawURL).Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(11)).TextColor(p.Text).
			SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
		openBtn := ui.ButtonBase(c.Key("mcp-open-url")).Height(24).Padding(0, 8).Radius(6).
			Gap(4).Center().Shrink(0).Label(tx.AgentReqOpenURL())
		bg := p.Canvas.Mix(p.Text, 0.04)
		if openBtn.Pressed() {
			bg = p.Pressed
		} else if kit.TouchHover(c, openBtn) {
			bg = p.Hover
		}
		openBtn.Background(bg).Border(0.5, tones.CardBorder)
		if openBtn.Pressed() && !disableMotion {
			openBtn.Scale(0.96, 0.96)
		}
		openBtn.Children(func() {
			ui.Text(c, tx.AgentReqOpenURL()).FontSize(11).FontWeight(500).TextColor(p.Text).SingleLine()
			kit.ExternalOpenIcon.StandardView(c, tones.Secondary).Shrink(0)
		})
		openBtn.OnClick(func() {
			a.agentOpenExternalURL(rawURL)
		})
	})
}

func (a *app) renderAgentMcpField(c *ui.Context, rc agentReqRenderCtx, field agentproto.ElicitationField) {
	p, tones, tx, pv, req := rc.Palette, rc.Tones, rc.Tx, rc.Pane, rc.Req
	fieldLabel := kit.FirstNonEmptyString(strings.TrimSpace(field.Title), field.Name)
	vals := pv.reqDeck.reqDraftAnswers[field.Name]
	valid, errMsg := validateAgentMcpField(tx, field, vals)

	ui.Column(c.Key("mcp-field-" + req.ID + "-" + field.Name)).FillWidth().Gap(5).MinWidth(0).Children(func() {
		if field.Type == "boolean" {
			a.renderAgentMcpBooleanField(c, rc, field, fieldLabel, vals)
			return
		}
		ui.Row(c.Key("mcp-field-hdr-" + req.ID + "-" + field.Name)).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().MinWidth(0).Children(func() {
			ui.Text(c, fieldLabel).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			if field.Required {
				kit.AgentReqPillBadge(c, p.Accent.Alpha(0.10), p.Accent.Alpha(0.24), p.Accent, tx.AgentReqRequiredBadge(), false)
			}
			if hint := formatMcpRangeFloatHint(tx, field.MinValue, field.MaxValue); hint != "" {
				ui.Text(c, hint).FontSize(11).TextColor(tones.Tertiary).SingleLine().Shrink(0)
			} else if hint := formatMcpRangeIntHint(tx, field.MinItems, field.MaxItems); hint != "" {
				ui.Text(c, hint).FontSize(11).TextColor(tones.Tertiary).SingleLine().Shrink(0)
			}
		})

		if strings.TrimSpace(field.Description) != "" {
			ui.Text(c, strings.TrimSpace(field.Description)).FontSize(11.5).TextColor(tones.Secondary).FillWidth().MinWidth(0)
		}

		switch {
		case field.Type == "string" && len(field.Options) > 0:
			a.renderAgentMcpOptionField(c, rc, field, vals)
		case field.Type == "array" && len(field.Options) > 0:
			a.renderAgentMcpArrayField(c, rc, field, vals)
		default:
			a.renderAgentMcpTextField(c, rc, field, fieldLabel, vals, valid, errMsg)
		}
	})
}

func (a *app) renderAgentMcpBooleanField(c *ui.Context, rc agentReqRenderCtx, field agentproto.ElicitationField, fieldLabel string, vals []string) {
	dark, p, tones, surf, tx, pv, req, submitting, disableMotion :=
		rc.dark(), rc.Palette, rc.Tones, rc.Surface, rc.Tx, rc.Pane, rc.Req, rc.Submitting, rc.DisableMotion
	checked := len(vals) > 0 && (strings.EqualFold(strings.TrimSpace(vals[0]), "true") || vals[0] == "1")
	stateText := tx.AgentReqBoolFalse()
	stateColor := tones.Secondary
	trackBg := p.Text.Alpha(0.16)
	if dark {
		trackBg = ui.RGB(255, 255, 255).Alpha(0.20)
	}
	knobJustify := ui.Start
	if checked {
		stateText = tx.AgentReqBoolTrue()
		stateColor = p.Accent
		trackBg = p.Accent
		knobJustify = ui.End
	}
	toggleBtn := ui.ButtonBase(c.Key("mcp-bool-"+req.ID+"-"+field.Name)).FillWidth().MinHeight(40).
		Padding(8, 12).Radius(8).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).MinWidth(0).
		Disabled(submitting).Label(fieldLabel + ": " + stateText).AccessSelected(checked)
	if checked {
		toggleBtn.Background(p.Accent.Alpha(0.06)).Border(0.75, p.Accent.Alpha(0.32))
	} else if toggleBtn.Pressed() {
		toggleBtn.Background(p.Pressed).Border(0.5, tones.CardBorder)
	} else if kit.TouchHover(c, toggleBtn) {
		toggleBtn.Background(surf.RowHover).Border(0.5, tones.CardBorder)
	} else {
		toggleBtn.Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder)
	}
	if !submitting && toggleBtn.Pressed() && !disableMotion {
		toggleBtn.Scale(0.99, 0.99)
	}
	toggleBtn.Children(func() {
		ui.Column(c.Key("mcp-bool-info-" + req.ID + "-" + field.Name)).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c.Key("mcp-bool-title-" + req.ID + "-" + field.Name)).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().MinWidth(0).Children(func() {
				ui.Text(c, fieldLabel).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				if field.Required {
					kit.AgentReqPillBadge(c, p.Accent.Alpha(0.10), p.Accent.Alpha(0.24), p.Accent, tx.AgentReqRequiredBadge(), false)
				}
			})
			if desc := strings.TrimSpace(field.Description); desc != "" {
				ui.Text(c, desc).FontSize(11.5).TextColor(tones.Secondary).FillWidth().MinWidth(0)
			}
		})
		ui.Row(c.Key("mcp-bool-right-" + req.ID + "-" + field.Name)).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Text(c, stateText).FontSize(11.5).FontWeight(500).TextColor(stateColor).SingleLine()
			ui.Row(c.Key("mcp-bool-track-"+req.ID+"-"+field.Name)).Size(36, 18).Radius(9).Padding(2).
				Background(trackBg).AlignItems(ui.Center).Justify(knobJustify).Shrink(0).Children(func() {
				ui.Box(c).Size(14, 14).Radius(7).Background(ui.Hex("#ffffff"))
			})
		})
	})
	toggleBtn.OnClick(func() {
		if pv.reqDeck.reqDraftAnswers == nil {
			pv.reqDeck.reqDraftAnswers = make(map[string][]string)
		}
		if checked {
			pv.reqDeck.reqDraftAnswers[field.Name] = []string{"false"}
		} else {
			pv.reqDeck.reqDraftAnswers[field.Name] = []string{"true"}
		}
	})
}

func (a *app) renderAgentMcpOptionField(c *ui.Context, rc agentReqRenderCtx, field agentproto.ElicitationField, vals []string) {
	p, tones, surf, pv, req, submitting, disableMotion :=
		rc.Palette, rc.Tones, rc.Surface, rc.Pane, rc.Req, rc.Submitting, rc.DisableMotion
	cur := ""
	if len(vals) > 0 {
		cur = vals[0]
	}
	ui.Row(c.Key("mcp-opts-" + req.ID + "-" + field.Name)).FillWidth().Wrap().Gap(6).MinWidth(0).Children(func() {
		for idx, opt := range field.Options {
			choice := opt
			selected := cur == choice.Value
			optBtn := ui.ButtonBase(c.Key("mcp-opt-"+req.ID+"-"+field.Name+"-"+strconv.Itoa(idx))).
				MinHeight(30).Padding(5, 12).Radius(8).Gap(6).AlignItems(ui.Center).
				Label(choice.Label).AccessSelected(selected).Disabled(submitting)
			weight := 500
			if selected {
				weight = 600
				optBtn.Background(p.Accent.Alpha(0.11)).Border(1, p.Accent.Alpha(0.56))
			} else if optBtn.Pressed() {
				optBtn.Background(p.Pressed).Border(0.5, tones.CardBorder)
			} else if kit.TouchHover(c, optBtn) {
				optBtn.Background(surf.RowHover).Border(0.5, tones.CardBorder)
			} else {
				optBtn.Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder)
			}
			if !submitting && optBtn.Pressed() && !disableMotion {
				optBtn.Scale(0.96, 0.96)
			}
			optBtn.Children(func() {
				if selected {
					kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
				}
				ui.Text(c, choice.Label).FontSize(12.5).FontWeight(weight).TextColor(p.Text).SingleLine()
			})
			optBtn.OnClick(func() {
				if pv.reqDeck.reqDraftAnswers == nil {
					pv.reqDeck.reqDraftAnswers = make(map[string][]string)
				}
				if selected && !field.Required {
					delete(pv.reqDeck.reqDraftAnswers, field.Name)
				} else {
					pv.reqDeck.reqDraftAnswers[field.Name] = []string{choice.Value}
				}
			})
		}
	})
}

func (a *app) renderAgentMcpArrayField(c *ui.Context, rc agentReqRenderCtx, field agentproto.ElicitationField, vals []string) {
	p, tones, surf, pv, req, submitting, disableMotion :=
		rc.Palette, rc.Tones, rc.Surface, rc.Pane, rc.Req, rc.Submitting, rc.DisableMotion
	ui.Row(c.Key("mcp-arr-" + req.ID + "-" + field.Name)).FillWidth().Wrap().Gap(6).MinWidth(0).Children(func() {
		for idx, opt := range field.Options {
			choice := opt
			selected := false
			for _, curVal := range vals {
				if curVal == choice.Value {
					selected = true
					break
				}
			}
			optBtn := ui.ButtonBase(c.Key("mcp-arr-opt-"+req.ID+"-"+field.Name+"-"+strconv.Itoa(idx))).
				MinHeight(30).Padding(5, 12).Radius(8).Gap(6).AlignItems(ui.Center).
				Label(choice.Label).AccessSelected(selected).Disabled(submitting)
			weight := 500
			if selected {
				weight = 600
				optBtn.Background(p.Accent.Alpha(0.11)).Border(1, p.Accent.Alpha(0.56))
			} else if optBtn.Pressed() {
				optBtn.Background(p.Pressed).Border(0.5, tones.CardBorder)
			} else if kit.TouchHover(c, optBtn) {
				optBtn.Background(surf.RowHover).Border(0.5, tones.CardBorder)
			} else {
				optBtn.Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder)
			}
			if !submitting && optBtn.Pressed() && !disableMotion {
				optBtn.Scale(0.96, 0.96)
			}
			optBtn.Children(func() {
				box := ui.Box(c).Size(14, 14).Radius(4).Center().Shrink(0)
				if selected {
					box.Background(p.Accent)
					box.Children(func() {
						kit.CheckIcon.StandardView(c, p.AccentOnSolid)
					})
				} else {
					box.Border(1, tones.Tertiary.Alpha(0.55))
				}
				ui.Text(c, choice.Label).FontSize(12.5).FontWeight(weight).TextColor(p.Text).SingleLine()
			})
			optBtn.OnClick(func() {
				if pv.reqDeck.reqDraftAnswers == nil {
					pv.reqDeck.reqDraftAnswers = make(map[string][]string)
				}
				selSet := make(map[string]bool, len(vals))
				for _, v := range vals {
					selSet[v] = true
				}
				if selected {
					delete(selSet, choice.Value)
				} else {
					selSet[choice.Value] = true
				}
				next := make([]string, 0, len(selSet))
				for _, o := range field.Options {
					if selSet[o.Value] {
						next = append(next, o.Value)
					}
				}
				pv.reqDeck.reqDraftAnswers[field.Name] = next
			})
		}
	})
}

func (a *app) renderAgentMcpTextField(c *ui.Context, rc agentReqRenderCtx, field agentproto.ElicitationField, fieldLabel string, vals []string, valid bool, errMsg string) {
	dark, p, tones, surf, tx, pv, st, req, sessionID, submitting, disableMotion :=
		rc.dark(), rc.Palette, rc.Tones, rc.Surface, rc.Tx, rc.Pane, rc.Deck, rc.Req, rc.SessionID, rc.Submitting, rc.DisableMotion
	ph := tx.AgentReqFieldPlaceholder()
	if field.IsSecret {
		ph = tx.AgentReqSecretPlaceholder()
	} else if hint := formatMcpRangeFloatHint(tx, field.MinValue, field.MaxValue); hint != "" {
		ph = hint
	} else if strings.TrimSpace(field.Format) != "" {
		ph = strings.TrimSpace(field.Format)
	}
	val := ""
	if len(vals) > 0 {
		val = vals[0]
	}
	inBg := ui.RGB(255, 255, 255).Alpha(0.92)
	if dark {
		inBg = ui.RGB(255, 255, 255).Alpha(0.055)
	}
	inputBox := ui.Row(c.Key("mcp-in-box-"+req.ID+"-"+field.Name)).FillWidth().MinHeight(34).Padding(6, 10).Radius(8).
		Background(inBg).Border(0.75, tones.CardBorder).
		AlignItems(ui.Center).MinWidth(0)
	inputBox.Children(func() {
		in := ui.TextInputBase(c.Key("mcp-in-"+req.ID+"-"+field.Name), &val).
			FillWidth().MinWidth(0).
			FontSize(13).TextColor(p.Text).
			Placeholder(ph).PlaceholderColor(tones.Tertiary).
			Label(fieldLabel)
		if field.IsSecret {
			in.Password()
		}
		if !valid && errMsg != "" {
			inputBox.Border(1, p.Danger.Alpha(0.75))
		} else if in.Focused() {
			inputBox.Border(1, surf.ComposerFocusEdge)
		}
		in.OnChange(func() {
			if pv.reqDeck.reqDraftAnswers == nil {
				pv.reqDeck.reqDraftAnswers = make(map[string][]string)
			}
			if val == "" {
				delete(pv.reqDeck.reqDraftAnswers, field.Name)
			} else {
				pv.reqDeck.reqDraftAnswers[field.Name] = []string{val}
			}
		})
		in.OnSubmit(func() {
			if pv.reqDeck.reqDraftAnswers == nil {
				pv.reqDeck.reqDraftAnswers = make(map[string][]string)
			}
			if val == "" {
				delete(pv.reqDeck.reqDraftAnswers, field.Name)
			} else {
				pv.reqDeck.reqDraftAnswers[field.Name] = []string{val}
			}
			if submitting || !isAgentMcpFormValid(tx, req, pv) {
				return
			}
			st.triggerBurst(c, disableMotion)
			a.agentRespondRequest(sessionID, req.ID, agentproto.RequestDecision{
				Action:             "accept",
				Answers:            buildAgentMcpFormAnswers(req, pv),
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
	if !valid && errMsg != "" {
		ui.Text(c, errMsg).FontSize(11).TextColor(p.Danger).FillWidth().MinWidth(0).Selectable()
	}
}
