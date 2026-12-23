package approvals

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

type mcpTextFieldOpts struct {
	Field      agentproto.ElicitationField
	FieldLabel string
	Vals       []string
	Valid      bool
	ErrMsg     string
}

func (ctrl *Controller) renderMcpURLRow(c *ui.Context, rc reqRenderCtx) {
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
		ui.Text(c, rawURL).Font(ctrl.host.MonoFontFamily()).FontSize(ctrl.host.ScaledCardMonoFont(kit.FontCaption)).TextColor(p.Text).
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
		if openBtn.Pressed() && !disableMotion && !kit.UsesTouchControls(c) {
			openBtn.Scale(0.96, 0.96)
		}
		openBtn.Children(func() {
			ui.Text(c, tx.AgentReqOpenURL()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
			kit.ExternalOpenIcon.StandardView(c, tones.Secondary).Shrink(0)
		})
		openBtn.OnClick(func() {
			ctrl.host.OpenInternalBrowserURL(rc.BlockID, rc.SessionID, rawURL)
		})
	})
}

type mcpFieldDisplayMeta struct {
	Idx          int
	Field        agentproto.ElicitationField
	LabelPrimary string
	LabelRail    string
	DescPrimary  string
	DescRail     string
}

func (ctrl *Controller) renderMcpField(c *ui.Context, rc reqRenderCtx, fieldIdx int, field agentproto.ElicitationField) {
	p, tones, tx, draft, req := rc.Palette, rc.Tones, rc.Tx, rc.Draft, rc.Req
	titlePrimary, titleRail, descPrimary, descRail := ctrl.translatedFieldDisplay(rc.TransView, fieldIdx, field)
	fieldLabelSource := kit.FirstNonEmptyString(titlePrimary, strings.TrimSpace(field.Title), field.Name)
	fieldLabel := cleanAgentLabel(fieldLabelSource)
	vals := draft.answersFor(field.Name)
	valid, errMsg := validateMcpField(tx, field, vals)
	meta := mcpFieldDisplayMeta{
		Idx:          fieldIdx,
		Field:        field,
		LabelPrimary: fieldLabelSource,
		LabelRail:    titleRail,
		DescPrimary:  descPrimary,
		DescRail:     descRail,
	}

	ui.Column(c.Key("mcp-field-" + req.ID + "-" + field.Name)).FillWidth().Gap(5).MinWidth(0).Children(func() {
		if field.Type == "boolean" {
			ctrl.renderMcpBooleanField(c, rc, meta, fieldLabel, vals)
			return
		}
		ui.Column(c.Key("mcp-field-hdr-wrap-" + req.ID + "-" + field.Name)).FillWidth().Gap(2).MinWidth(0).Children(func() {
			ui.Row(c.Key("mcp-field-hdr-" + req.ID + "-" + field.Name)).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().MinWidth(0).Children(func() {
				if md, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
					BlockID: rc.BlockID, Source: fieldLabelSource, Style: AgentMarkdownPreviewStyle,
					Tone: p.Text, ToneOverride: true, MaxLines: 1,
				}); ok {
					md.Shrink(1).MinWidth(0)
				} else {
					ui.Text(c, fieldLabel).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				}
				if field.Required {
					kit.AgentReqPillBadge(c, p.Accent.Alpha(0.10), p.Accent.Alpha(0.24), p.Accent, tx.AgentReqRequiredBadge(), false)
				}
				if hint := formatMcpRangeFloatHint(tx, field.MinValue, field.MaxValue); hint != "" {
					ui.Text(c, hint).FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine().Shrink(0)
				} else if hint := formatMcpRangeIntHint(tx, field.MinItems, field.MaxItems); hint != "" {
					ui.Text(c, hint).FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine().Shrink(0)
				}
			})
			if titleRail != "" {
				ctrl.renderBilingualSubtextRail(c, translatedMarkdownBlockOpts{
					Theme: rc.Theme, Palette: p, Tones: tones,
					BlockID: rc.BlockID, RailZh: titleRail, RailStyle: AgentMarkdownCardStyle, MaxLines: 2,
				}, "mcp-field-title-tr-"+req.ID+"-"+field.Name)
			}
		})

		if strings.TrimSpace(descPrimary) != "" {
			ctrl.renderTranslatedTextBlock(c, translatedMarkdownBlockOpts{
				Theme:       rc.Theme,
				Palette:     p,
				Tones:       tones,
				BlockID:     rc.BlockID,
				Key:         "mcp-field-desc-" + req.ID + "-" + field.Name,
				Primary:     descPrimary,
				RailZh:      descRail,
				Style:       AgentMarkdownCardStyle,
				RailStyle:   AgentMarkdownCardStyle,
				PrimaryTone: tones.Secondary,
				PrimarySize: 11.5,
			})
		}

		switch {
		case field.Type == "string" && len(field.Options) > 0:
			ctrl.renderMcpOptionField(c, rc, fieldIdx, field, vals)
		case field.Type == "array" && len(field.Options) > 0:
			ctrl.renderMcpArrayField(c, rc, fieldIdx, field, vals)
		default:
			ctrl.renderMcpTextField(c, rc, mcpTextFieldOpts{
				Field:      field,
				FieldLabel: fieldLabel,
				Vals:       vals,
				Valid:      valid,
				ErrMsg:     errMsg,
			})
		}
	})
}

func (ctrl *Controller) renderMcpBooleanField(c *ui.Context, rc reqRenderCtx, meta mcpFieldDisplayMeta, fieldLabel string, vals []string) {
	field := meta.Field
	fieldLabelSource := meta.LabelPrimary
	dark, p, tones, surf, tx, draft, req, submitting, disableMotion :=
		rc.dark(), rc.Palette, rc.Tones, rc.Surface, rc.Tx, rc.Draft, rc.Req, rc.Submitting, rc.DisableMotion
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
	if !submitting && toggleBtn.Pressed() && !disableMotion && !kit.UsesTouchControls(c) {
		toggleBtn.Scale(0.99, 0.99)
	}
	toggleBtn.Children(func() {
		ui.Column(c.Key("mcp-bool-info-" + req.ID + "-" + field.Name)).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c.Key("mcp-bool-title-" + req.ID + "-" + field.Name)).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().MinWidth(0).Children(func() {
				if md, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
					BlockID: rc.BlockID, Source: fieldLabelSource, Style: AgentMarkdownPreviewStyle,
					Tone: p.Text, ToneOverride: true, MaxLines: 1,
				}); ok {
					md.Shrink(1).MinWidth(0)
				} else {
					ui.Text(c, fieldLabel).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				}
				if field.Required {
					kit.AgentReqPillBadge(c, p.Accent.Alpha(0.10), p.Accent.Alpha(0.24), p.Accent, tx.AgentReqRequiredBadge(), false)
				}
			})
			if desc := strings.TrimSpace(meta.DescPrimary); desc != "" {
				ctrl.renderTranslatedTextBlock(c, translatedMarkdownBlockOpts{
					Theme:       rc.Theme,
					Palette:     p,
					Tones:       tones,
					BlockID:     rc.BlockID,
					Key:         "mcp-bool-desc-" + req.ID + "-" + field.Name,
					Primary:     desc,
					RailZh:      meta.DescRail,
					Style:       AgentMarkdownCardStyle,
					RailStyle:   AgentMarkdownCardStyle,
					PrimaryTone: tones.Secondary,
					PrimarySize: 11.5,
				})
			}
			if meta.LabelRail != "" {
				ctrl.renderBilingualSubtextRail(c, translatedMarkdownBlockOpts{
					Theme: rc.Theme, Palette: p, Tones: tones,
					BlockID: rc.BlockID, RailZh: meta.LabelRail, RailStyle: AgentMarkdownCardStyle, MaxLines: 2,
				}, "mcp-bool-title-tr-"+req.ID+"-"+field.Name)
			}
		})
		ui.Row(c.Key("mcp-bool-right-" + req.ID + "-" + field.Name)).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Text(c, stateText).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(stateColor).SingleLine()
			ui.Row(c.Key("mcp-bool-track-"+req.ID+"-"+field.Name)).Size(36, 18).Radius(9).Padding(2).
				Background(trackBg).AlignItems(ui.Center).Justify(knobJustify).Shrink(0).Children(func() {
				ui.Box(c).Size(14, 14).Radius(7).Background(ui.Hex("#ffffff"))
			})
		})
	})
	toggleBtn.OnClick(func() {
		if checked {
			draft.setAnswers(field.Name, []string{"false"})
		} else {
			draft.setAnswers(field.Name, []string{"true"})
		}
	})
}

func (ctrl *Controller) renderMcpOptionField(c *ui.Context, rc reqRenderCtx, fieldIdx int, field agentproto.ElicitationField, vals []string) {
	p, tones, surf, draft, req, submitting, disableMotion :=
		rc.Palette, rc.Tones, rc.Surface, rc.Draft, rc.Req, rc.Submitting, rc.DisableMotion
	cur := ""
	if len(vals) > 0 {
		cur = vals[0]
	}
	ui.Row(c.Key("mcp-opts-" + req.ID + "-" + field.Name)).FillWidth().Wrap().Gap(6).MinWidth(0).Children(func() {
		for idx, opt := range field.Options {
			choice := opt
			optPrimary, optRail := ctrl.translatedFieldOptionDisplay(rc.TransView, fieldIdx, field.Name, idx, choice.Label)
			choiceLabel := cleanAgentLabel(optPrimary)
			selected := cur == choice.Value
			optBtn := ui.ButtonBase(c.Key("mcp-opt-"+req.ID+"-"+field.Name+"-"+strconv.Itoa(idx))).
				MinHeight(30).Padding(5, 12).Radius(8).Gap(6).AlignItems(ui.Center).
				Label(choiceLabel).AccessSelected(selected).Disabled(submitting)
			weight := kit.WeightMedium
			if selected {
				weight = kit.WeightStrong
				optBtn.Background(p.Accent.Alpha(0.11)).Border(1, p.Accent.Alpha(0.56))
			} else if optBtn.Pressed() {
				optBtn.Background(p.Pressed).Border(0.5, tones.CardBorder)
			} else if kit.TouchHover(c, optBtn) {
				optBtn.Background(surf.RowHover).Border(0.5, tones.CardBorder)
			} else {
				optBtn.Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder)
			}
			if !submitting && optBtn.Pressed() && !disableMotion && !kit.UsesTouchControls(c) {
				optBtn.Scale(0.96, 0.96)
			}
			optBtn.Children(func() {
				if selected {
					kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
				}
				ui.Column(c).MinWidth(0).Shrink(1).Gap(1).Children(func() {
					if md, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
						BlockID: rc.BlockID, Source: optPrimary, Style: AgentMarkdownPreviewStyle,
						Tone: p.Text, ToneOverride: true, MaxLines: 1,
					}); ok {
						md.Shrink(1).MinWidth(0)
					} else {
						ui.Text(c, choiceLabel).FontSize(kit.FontBody).FontWeight(weight).TextColor(p.Text).SingleLine()
					}
					if optRail != "" {
						ui.Text(c, cleanAgentLabel(optRail)).FontSize(kit.FontCaption).TextColor(tones.Secondary).SingleLine()
					}
				})
			})
			optBtn.OnClick(func() {
				if selected && !field.Required {
					draft.deleteAnswers(field.Name)
				} else {
					draft.setAnswers(field.Name, []string{choice.Value})
				}
			})
		}
	})
}

func (ctrl *Controller) renderMcpArrayField(c *ui.Context, rc reqRenderCtx, fieldIdx int, field agentproto.ElicitationField, vals []string) {
	p, tones, surf, draft, req, submitting, disableMotion :=
		rc.Palette, rc.Tones, rc.Surface, rc.Draft, rc.Req, rc.Submitting, rc.DisableMotion
	ui.Row(c.Key("mcp-arr-" + req.ID + "-" + field.Name)).FillWidth().Wrap().Gap(6).MinWidth(0).Children(func() {
		for idx, opt := range field.Options {
			choice := opt
			optPrimary, optRail := ctrl.translatedFieldOptionDisplay(rc.TransView, fieldIdx, field.Name, idx, choice.Label)
			choiceLabel := cleanAgentLabel(optPrimary)
			selected := false
			for _, curVal := range vals {
				if curVal == choice.Value {
					selected = true
					break
				}
			}
			optBtn := ui.ButtonBase(c.Key("mcp-arr-opt-"+req.ID+"-"+field.Name+"-"+strconv.Itoa(idx))).
				MinHeight(30).Padding(5, 12).Radius(8).Gap(6).AlignItems(ui.Center).
				Label(choiceLabel).AccessSelected(selected).Disabled(submitting)
			weight := kit.WeightMedium
			if selected {
				weight = kit.WeightStrong
				optBtn.Background(p.Accent.Alpha(0.11)).Border(1, p.Accent.Alpha(0.56))
			} else if optBtn.Pressed() {
				optBtn.Background(p.Pressed).Border(0.5, tones.CardBorder)
			} else if kit.TouchHover(c, optBtn) {
				optBtn.Background(surf.RowHover).Border(0.5, tones.CardBorder)
			} else {
				optBtn.Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder)
			}
			if !submitting && optBtn.Pressed() && !disableMotion && !kit.UsesTouchControls(c) {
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
				ui.Column(c).MinWidth(0).Shrink(1).Gap(1).Children(func() {
					if md, ok := ctrl.renderAgentMarkdown(c, AgentMarkdownOpts{
						BlockID: rc.BlockID, Source: optPrimary, Style: AgentMarkdownPreviewStyle,
						Tone: p.Text, ToneOverride: true, MaxLines: 1,
					}); ok {
						md.Shrink(1).MinWidth(0)
					} else {
						ui.Text(c, choiceLabel).FontSize(kit.FontBody).FontWeight(weight).TextColor(p.Text).SingleLine()
					}
					if optRail != "" {
						ui.Text(c, cleanAgentLabel(optRail)).FontSize(kit.FontCaption).TextColor(tones.Secondary).SingleLine()
					}
				})
			})
			optBtn.OnClick(func() {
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
				draft.setAnswers(field.Name, next)
			})
		}
	})
}

func (ctrl *Controller) renderMcpTextField(c *ui.Context, rc reqRenderCtx, opts mcpTextFieldOpts) {
	dark, p, tones, surf, tx, draft, st, req, sessionID, submitting, disableMotion :=
		rc.dark(), rc.Palette, rc.Tones, rc.Surface, rc.Tx, rc.Draft, rc.Deck, rc.Req, rc.SessionID, rc.Submitting, rc.DisableMotion
	field, fieldLabel, vals, valid, errMsg := opts.Field, opts.FieldLabel, opts.Vals, opts.Valid, opts.ErrMsg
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
			FontSize(kit.FontBody).TextColor(p.Text).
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
			if val == "" {
				draft.deleteAnswers(field.Name)
			} else {
				draft.setAnswers(field.Name, []string{val})
			}
		})
		in.OnSubmit(func() {
			if val == "" {
				draft.deleteAnswers(field.Name)
			} else {
				draft.setAnswers(field.Name, []string{val})
			}
			if submitting || !isMcpFormValid(tx, req, draft) {
				return
			}
			st.triggerBurst(c, disableMotion)
			ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
				Action:             "accept",
				Answers:            buildMcpFormAnswers(req, draft),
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
	if !valid && errMsg != "" {
		ui.Text(c, errMsg).FontSize(kit.FontCaption).TextColor(p.Danger).FillWidth().MinWidth(0).Selectable()
	}
}
