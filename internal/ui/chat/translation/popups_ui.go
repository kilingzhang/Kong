package translation

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/prefs"
	"kong/internal/translate"
	"kong/internal/ui/kit"
)

// ItemOverlay returns the active translation overlay for item when translation is enabled.
func (ctrl *Controller) ItemOverlay(item ItemSnapshot) *agentproto.TurnItemOverlay {
	if ctrl == nil || ctrl.host == nil || item.ExtensionOverlays == nil {
		return nil
	}
	tp := ctrl.PrefsForServer(item.ServerID)
	if !tp.Enabled {
		return nil
	}
	return item.ExtensionOverlays[PluginID]
}

// PersistedUserOverlay returns any stored user_translation overlay even when currently disabled.
func PersistedUserOverlay(item ItemSnapshot) *agentproto.TurnItemOverlay {
	if item.ExtensionOverlays == nil {
		return nil
	}
	ov := item.ExtensionOverlays[PluginID]
	if ov == nil || ov.OriginalText == "" {
		return nil
	}
	return ov
}

// UserBubbleDisplayText picks the primary user bubble text honoring original-text preservation.
func (ctrl *Controller) UserBubbleDisplayText(item ItemSnapshot) string {
	ov := PersistedUserOverlay(item)
	if ov == nil {
		return citation.RestoreInPrompt(item.Text)
	}
	if ctrl != nil && ctrl.host != nil {
		if tp := ctrl.PrefsForServer(item.ServerID); tp.Enabled && tp.ReadingMode == prefs.TranslationModeEnglish {
			return citation.RestoreInPrompt(item.Text)
		}
	}
	return citation.RestoreInPrompt(ov.OriginalText)
}

// PendingRequestDisplaySummary resolves primary display question/reason prose for compact
// previews (sidebar triage and mobile pulse cards), honoring translation reading mode.
func PendingRequestDisplaySummary(enabled bool, readingMode string, req agentproto.PendingRequest) (question, reason string) {
	if len(req.Questions) > 0 {
		question = strings.TrimSpace(req.Questions[0].Question)
	}
	reason = strings.TrimSpace(req.Reason)
	if !enabled || readingMode == prefs.TranslationModeEnglish || len(req.ExtensionOverlays) == 0 {
		return question, reason
	}
	ov := req.ExtensionOverlays[PluginID]
	if ov == nil || ov.Status != "ready" {
		return question, reason
	}
	if len(ov.Questions) > 0 {
		if zh := strings.TrimSpace(ov.Questions[0].Question); zh != "" {
			question = zh
		}
	}
	if zhReason := strings.TrimSpace(ov.Reason); zhReason != "" {
		reason = zhReason
	}
	return question, reason
}

func isListMarkerOnlyLine(s string) bool {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return true
	}
	switch trimmed {
	case "-", "*", "+":
		return true
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if c >= '0' && c <= '9' {
			continue
		}
		return i > 0 && (c == '.' || c == ')') && i == len(trimmed)-1
	}
	return false
}

// StripPromptReferencesForSubtext strips embedded citation and reference markers before rendering subtext.
func (ctrl *Controller) StripPromptReferencesForSubtext(raw string) string {
	text := citation.RestoreInPrompt(raw)
	if open := strings.LastIndex(text, "\n\n<"+citation.ProviderTag+">"); open >= 0 {
		text = text[:open]
	}
	var refs []TextSpan
	if ctrl != nil && ctrl.host != nil {
		refs = ctrl.host.PromptReferenceSpans(text)
	}
	if len(refs) == 0 {
		return strings.TrimSpace(text)
	}
	hadRefOnLine := make(map[int]bool)
	var b strings.Builder
	b.Grow(len(text))
	cursor := 0
	lineIdx := 0
	for _, ref := range refs {
		seg := text[cursor:ref.Start]
		lineIdx += strings.Count(seg, "\n")
		b.WriteString(seg)
		hadRefOnLine[lineIdx] = true
		cursor = ref.End
	}
	b.WriteString(text[cursor:])

	lines := strings.Split(b.String(), "\n")
	kept := make([]string, 0, len(lines))
	for i, line := range lines {
		if hadRefOnLine[i] && isListMarkerOnlyLine(line) {
			continue
		}
		kept = append(kept, strings.TrimRight(line, " \t\r"))
	}
	out := strings.TrimSpace(strings.Join(kept, "\n"))
	for strings.Contains(out, "\n\n\n") {
		out = strings.ReplaceAll(out, "\n\n\n", "\n\n")
	}
	return out
}

// RenderUserSubtext renders the dimmed secondary translated line beneath a user bubble.
func (ctrl *Controller) RenderUserSubtext(c *ui.Context, tertiary ui.Color, prefix string, item ItemSnapshot, sidebarPreview bool) {
	if sidebarPreview || ctrl == nil || ctrl.host == nil {
		return
	}
	ov := ctrl.ItemOverlay(item)
	tp := ctrl.PrefsForServer(item.ServerID)
	if ov == nil || ov.OriginalText == "" || tp.ReadingMode == prefs.TranslationModeEnglish {
		return
	}
	sent := ctrl.StripPromptReferencesForSubtext(item.Text)
	orig := ctrl.StripPromptReferencesForSubtext(ov.OriginalText)
	if sent == "" || sent == orig {
		return
	}
	ui.Text(c, prefix+" · "+sent).FontSize(11.5).LineHeight(1.45).TextColor(tertiary)
}

// AssistantDisplayTextForRender resolves primary markdown text for assistant/commentary items.
func (ctrl *Controller) AssistantDisplayTextForRender(item ItemSnapshot) string {
	ov := ctrl.ItemOverlay(item)
	if ov == nil || ctrl == nil || ctrl.host == nil {
		return item.Text
	}
	tp := ctrl.PrefsForServer(item.ServerID)
	mode := tp.ReadingMode
	if mode == prefs.TranslationModeChinese && (ov.Status == "ready" || ov.Status == "translating") && strings.TrimSpace(ov.Translated) != "" {
		return ov.Translated
	}
	if tp.LearningEnabled && len(ov.Phrases) > 0 && mode != prefs.TranslationModeChinese {
		cacheKey := item.Key
		ctrl.Mu.Lock()
		if ent, ok := ctrl.HighlightCache[cacheKey]; ok &&
			ent.TextLen == len(item.Text) && ent.UpdatedAtMs == ov.UpdatedAtMs && ent.PhraseCount == len(ov.Phrases) {
			ctrl.Mu.Unlock()
			return ent.Highlighted
		}
		ctrl.Mu.Unlock()

		phrases := make([]translate.Phrase, 0, len(ov.Phrases))
		for _, p := range ov.Phrases {
			phrases = append(phrases, translate.Phrase{
				Expression: p.Expression,
				Meaning:    p.Meaning,
				Example:    p.Example,
			})
		}
		highlighted := translate.HighlightExpressions(item.Text, phrases)
		ctrl.Mu.Lock()
		if ctrl.HighlightCache == nil || len(ctrl.HighlightCache) > 256 {
			ctrl.HighlightCache = make(map[string]HighlightCacheEntry)
		}
		ctrl.HighlightCache[cacheKey] = HighlightCacheEntry{
			TextLen:     len(item.Text),
			UpdatedAtMs: ov.UpdatedAtMs,
			PhraseCount: len(ov.Phrases),
			Highlighted: highlighted,
		}
		ctrl.Mu.Unlock()
		return highlighted
	}
	return item.Text
}

// RenderHoverActionButton renders the on-demand Translate hover button on untranslated items.
func (ctrl *Controller) RenderHoverActionButton(c *ui.Context, opts HoverBtnOpts) {
	if ctrl == nil || ctrl.host == nil {
		return
	}
	tp := ctrl.PrefsForSession(opts.SessionID)
	item := opts.Item
	if !tp.Enabled || !item.Completed || item.Status == "running" {
		return
	}
	if item.Kind != "assistant" && item.Kind != "commentary" {
		return
	}
	if ctrl.ItemOverlay(item) != nil {
		return
	}
	if opts.SessionID == "" || !ctrl.EnabledFor(opts.SessionID, opts.Engine) || !translate.ShouldTranslateReply(item.Text) {
		return
	}
	_, btnH := ctrl.host.TurnFooterActionSize(c)
	btn := ui.ButtonBase(c.Key("tr-hist-btn-"+item.Key)).Height(btnH).Padding(0, 7).Radius(btnH / 2).Center().
		Label(opts.Tx.ChatTransActionTranslate()).Tooltip(opts.Tx.ChatTransActionTranslate())
	ctrl.host.StyleTurnGhostAction(c, btn, opts.P, false, opts.DisableMotion)
	fg := opts.Secondary
	if kit.TouchHover(c, btn) || btn.Pressed() {
		fg = opts.P.Text
	}
	btn.Children(func() {
		ui.Text(c, opts.Tx.ChatTransActionTranslate()).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
	})
	btn.OnClick(func() {
		ctrl.RequestItemTranslation(opts.SessionID, opts.Engine, item.ID, item.Text, false)
	})
}

// RenderAssistantOverlay renders translation progress/stop, error/retry, or vocabulary expressions.
func (ctrl *Controller) RenderAssistantOverlay(c *ui.Context, opts AssistantOverlayOpts) {
	if ctrl == nil || ctrl.host == nil {
		return
	}
	tp := ctrl.PrefsForSession(opts.SessionID)
	item := opts.Item
	if !tp.Enabled || !item.Completed || item.Status == "running" {
		return
	}
	if item.Kind != "assistant" && item.Kind != "commentary" {
		return
	}
	ov := ctrl.ItemOverlay(item)
	if ov == nil {
		return
	}
	if ov.Status == "translating" {
		if tp.ReadingMode != prefs.TranslationModeEnglish {
			ui.Row(c.Key("tr-loading-"+item.Key)).FillWidth().Padding(6, 0, 2, 0).Gap(6).AlignItems(ui.Center).Children(func() {
				kit.RenderPixelOrbitSpinner(c, 11, opts.T.Dark, opts.P, opts.DisableMotion)
				ui.Text(c, opts.Tx.ChatTransTranslating()).FontSize(11.5).TextColor(opts.Tertiary).SingleLine().Grow(1).MinWidth(0)
				_, btnH := ctrl.host.TurnFooterActionSize(c)
				stopBtn := ui.ButtonBase(c.Key("tr-stop-"+item.Key)).Height(btnH).Padding(0, 8).Radius(btnH / 2).Center().
					Label(opts.Tx.AgentStop()).Tooltip(opts.Tx.AgentStop())
				ctrl.host.StyleTurnGhostAction(c, stopBtn, opts.P, false, opts.DisableMotion)
				stopFg := opts.Tertiary
				if kit.TouchHover(c, stopBtn) || stopBtn.Pressed() {
					stopFg = opts.P.Text
				}
				stopBtn.Children(func() {
					ui.Text(c, opts.Tx.AgentStop()).FontSize(11).FontWeight(500).TextColor(stopFg).SingleLine()
				})
				stopBtn.OnClick(func() {
					ctrl.StopItemTranslation(opts.SessionID, item.ID)
				})
			})
		}
		return
	}
	if ov.Status == "error" {
		ui.Row(c.Key("tr-err-"+item.Key)).FillWidth().Margin(6, 0, 4, 0).Padding(8, 10).Radius(10).
			Background(opts.P.Danger.Alpha(0.08)).Border(0.5, opts.P.Danger.Alpha(0.25)).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Text(c, opts.Tx.ChatTransInputFailedFmt(ov.Error)).FontSize(kit.FontLabel).TextColor(opts.P.Danger).Grow(1).MinWidth(120).Selectable()
			retryBtn := ui.ButtonBase(c.Key("tr-retry-"+item.Key)).Height(24).Padding(0, 9).Radius(6).Center().
				Background(opts.P.SurfaceRaised).Border(0.5, opts.CardBorder).Label(opts.Tx.ChatTransRetry())
			retryBtn.Children(func() {
				ui.Text(c, opts.Tx.ChatTransRetry()).FontSize(kit.FontCaption).TextColor(opts.P.Text).SingleLine()
			})
			retryBtn.OnClick(func() {
				ctrl.RequestItemTranslation(opts.SessionID, opts.EffEngine, item.ID, item.Text, true)
			})
		})
		return
	}
	if ov.Status == "ready" && tp.LearningEnabled && len(ov.Phrases) > 0 {
		ctrl.renderExpressionsCard(c, ExpressionsCardOpts{
			T:          opts.T,
			P:          opts.P,
			Secondary:  opts.Secondary,
			Tertiary:   opts.Tertiary,
			CardBg:     opts.CardBg,
			CardBorder: opts.CardBorder,
			Tx:         opts.Tx,
			Pane:       opts.Pane,
			ItemKey:    item.Key,
			ServerID:   item.ServerID,
			Phrases:    ov.Phrases,
		})
	}
}

func (ctrl *Controller) renderExpressionsCard(c *ui.Context, opts ExpressionsCardOpts) {
	tp := ctrl.PrefsForServer(opts.ServerID)
	expanded := tp.LearningExpanded
	if opts.Pane != nil && opts.Pane.ExprExpanded != nil {
		if v, ok := opts.Pane.ExprExpanded[opts.ItemKey]; ok {
			expanded = v
		}
	}
	hdr := opts.Tx.ChatTransExpressionsFmt(strconv.Itoa(len(opts.Phrases)))
	cardBg := opts.CardBg.Alpha(kit.MapBoolFloat(opts.T.Dark, 0.72, 0.56))
	ui.Column(c.Key("tr-expr-"+opts.ItemKey)).FillWidth().MinWidth(0).Padding(10, 0, 6, 0).Gap(6).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			toggleBtn := ui.ButtonBase(c.Key("tr-expr-toggle-"+opts.ItemKey)).
				Height(22).Padding(0, 6, 0, 0).Radius(6).Gap(4).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Label(hdr)
			hdrCol := opts.Secondary
			if toggleBtn.Pressed() {
				toggleBtn.Background(opts.P.Pressed)
				hdrCol = opts.P.Text
			} else if kit.TouchHover(c, toggleBtn) {
				toggleBtn.Background(opts.P.Hover)
				hdrCol = opts.P.Text
			}
			rot := float32(0)
			if expanded {
				rot = 90
			}
			toggleBtn.Children(func() {
				ui.Text(c, hdr).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(hdrCol).SingleLine()
				kit.RenderDisclosureChevron(c, 10, 0.78, rot, hdrCol)
			})
			toggleBtn.OnClick(func() {
				if opts.Pane != nil {
					if opts.Pane.ExprExpanded == nil {
						opts.Pane.ExprExpanded = make(map[string]bool)
					}
					opts.Pane.ExprExpanded[opts.ItemKey] = !expanded
				}
				ctrl.host.InvalidateAllWindows()
			})
		})

		if !expanded {
			ui.Row(c.Key("tr-expr-summary-" + opts.ItemKey)).FillWidth().MinWidth(0).Wrap().Gap(5).AlignItems(ui.Center).Children(func() {
				for idx, ph := range opts.Phrases {
					if idx > 0 {
						ui.Text(c, "·").FontSize(kit.FontLabel).TextColor(opts.Tertiary).SingleLine()
					}
					ui.Text(c, ph.Expression).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).LineHeight(1.45).TextColor(opts.P.Accent)
				}
			})
		} else {
			ui.Column(c.Key("tr-expr-list-"+opts.ItemKey)).FillWidth().MinWidth(0).Padding(10, 14).Radius(10).
				Background(cardBg).Border(0.5, opts.CardBorder.Alpha(0.75)).Gap(9).Children(func() {
				for idx, ph := range opts.Phrases {
					if idx > 0 {
						ui.Box(c).FillWidth().Height(0.5).Background(opts.CardBorder.Alpha(0.55))
					}
					ui.Column(c.Key("tr-expr-row-" + opts.ItemKey + "-" + strconv.Itoa(idx))).FillWidth().MinWidth(0).Gap(3).Children(func() {
						ui.Row(c).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, ph.Expression).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).LineHeight(1.4).TextColor(opts.P.Accent)
							ui.Text(c, "·").FontSize(kit.FontLabel).TextColor(opts.Tertiary).SingleLine()
							ui.Text(c, ph.Meaning).FontSize(kit.FontLabel).LineHeight(1.45).TextColor(opts.Secondary)
						})
						ui.Text(c, ph.Example).FontSize(kit.FontLabel).LineHeight(1.48).TextColor(opts.Tertiary).Selectable()
					})
				}
			})
		}
	})
}

// RenderSelectionPopupWith renders the floating selection-translation popover or adaptive sheet.
func (ctrl *Controller) RenderSelectionPopupWith(c *ui.Context, host ui.Element, opts SelectionPopupWithOpts) {
	pop := opts.Pop
	if pop == nil || ctrl == nil || ctrl.host == nil {
		return
	}
	bg := opts.P.SurfaceRaised
	bg.A = 255
	dirBadge := "EN → 中文"
	if pop.Direction == "zh_to_en" {
		dirBadge = "中文 → EN"
	}
	renderBody := func() {
		ctrl.renderSelectionPopupHeader(c, opts, dirBadge)
		ui.Row(c.Key("sel-tr-src-"+opts.KeyID)).FillWidth().Padding(6, 8).Radius(7).
			Background(opts.P.SurfaceSubtle).Border(0.5, opts.CardBorder.Alpha(0.75)).Gap(7).AlignItems(ui.Stretch).Children(func() {
			ui.Box(c).Width(2).Radius(1).Background(opts.P.Accent.Alpha(0.45)).Shrink(0)
			ui.Text(c, pop.SourceText).FontSize(kit.FontLabel).LineHeight(1.4).TextColor(opts.Secondary).
				MaxLines(3).Ellipsis("…").Grow(1).MinWidth(0)
		})
		ctrl.renderSelectionPopupBody(c, opts)
	}

	if ctrl.host.UseAdaptiveSheetViewport() {
		dialogOpen := true
		ui.DialogBase(c.Key("sel-tr-dialog-"+opts.KeyID), &dialogOpen, func(backdrop, panel ui.Element) {
			backdrop.Background(ui.RGBA(0, 0, 0, 0.36))
			sheet, _ := ctrl.host.ConfigureAdaptiveDialog(c, backdrop, panel, 420)
			card := panel.Column().Role(ui.RolePopup).Label(opts.Tx.ExtTransName()).
				Gap(8).Background(bg).Shadow(0, 5, 18, 0, ui.RGBA(0, 0, 0, 0.22)).Clip()
			ctrl.host.StyleAdaptiveDialogPanel(c, card, sheet, opts.PopoverBorder)
			if ctrl.host.BindAdaptiveSheetGesture(c, backdrop, card, "sel-tr-dialog-"+opts.KeyID, sheet, opts.Dismiss, opts.PopoverBorder) {
				return
			}
			card.Children(renderBody)
			c.OnWindowShortcut(0, ui.KeyEscape, opts.Dismiss)
		})
		if !dialogOpen {
			opts.Dismiss()
		}
		return
	}

	bounds := host.Bounds()
	anchor := pop.Anchor
	if anchor.W <= 0 || anchor.H <= 0 {
		anchor = bounds
	}
	marker := ui.Box(c.Key("sel-tr-anchor-"+opts.KeyID)).
		Size(max(1, anchor.W), max(1, anchor.H)).Absolute().
		Left(anchor.X - bounds.X).Top(anchor.Y - bounds.Y).IgnoreInput(true)

	ui.Overlay(c, func() {
		card := ui.Column(c.Key("sel-tr-popover-"+opts.KeyID)).
			Role(ui.RolePopup).Label(opts.Tx.ExtTransName()).
			Width(400).MaxWidthPercent(92).
			Padding(12).Radius(12).Gap(8).
			Background(bg).Border(0.5, opts.PopoverBorder).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, kit.MapBoolFloat(opts.T.Dark, 0.38, 0.16))).
			AttachTo(marker, ui.AnchorBottomStart, ui.AnchorTopStart).Margin(6, 0).AttachEdgeMargin(10)
		card.Children(renderBody)
		if card.OverlayShortcut(0, ui.KeyEscape) || card.PressedOutside() {
			opts.Dismiss()
		}
	})
}

func (ctrl *Controller) renderSelectionPopupHeader(c *ui.Context, opts SelectionPopupWithOpts, dirBadge string) {
	p, tx, keyID, pop := opts.P, opts.Tx, opts.KeyID, opts.Pop
	ui.Row(c.Key("sel-tr-hdr-" + keyID)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		kit.GlobeIcon.StandardView(c, p.Accent)
		ui.Text(c, tx.ExtTransName()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
		ui.Box(c).Padding(1, 6).Radius(5).Background(p.Accent.Alpha(0.12)).Shrink(0).Children(func() {
			ui.Text(c, dirBadge).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
		})
		ui.Box(c).Grow(1)
		speakText := pop.SourceText
		speakLang := "en-US"
		if pop.Direction == "zh_to_en" {
			if pop.Loading {
				speakText = ""
			} else {
				speakText = pop.Translation
			}
		}
		if ctrl.host.IsTextSpeakable(speakText) {
			speaking := ctrl.host.IsSpeakingText(speakText)
			speakTip := tx.ChatSelectionSpeak()
			speakBg, speakBorder, speakFg := p.SurfaceSubtle, opts.CardBorder, opts.Secondary
			if speaking {
				speakTip = tx.ChatSelectionStopSpeakingTip()
				speakBg, speakBorder, speakFg = p.AccentContainer, p.Accent.Alpha(0.30), p.AccentOnContainer
			}
			speakBtn := ui.ButtonBase(c.Key("sel-tr-speak-"+keyID)).
				Size(24, 24).Radius(6).Center().Shrink(0).
				Background(speakBg).Border(0.5, speakBorder).
				Label(speakTip).Tooltip(speakTip)
			if !speaking {
				if speakBtn.Pressed() {
					speakBtn.Background(p.Pressed)
				} else if speakBtn.Hovered() {
					speakBtn.Background(p.Hover)
				}
			}
			speakBtn.Children(func() {
				if speaking {
					kit.SpeakerMutedIcon.StandardView(c, speakFg)
				} else {
					kit.SpeakerLoudIcon.StandardView(c, speakFg)
				}
			})
			speakBtn.OnClick(func() { ctrl.host.ToggleSpeakText(c, speakText, speakLang) })
		}
		if !pop.Loading && pop.Translation != "" {
			copied := !pop.CopiedUntil.IsZero() && c.Now().Before(pop.CopiedUntil)
			copyLbl := tx.ServerCopy()
			if copied {
				copyLbl = tx.ServerCopied()
			}
			copyBtn := ui.ButtonBase(c.Key("sel-tr-copy-"+keyID)).
				Height(24).Padding(0, 8).Radius(6).Gap(4).Center().Shrink(0).
				Background(p.SurfaceSubtle).Border(0.5, opts.CardBorder).
				Label(copyLbl).Tooltip(copyLbl)
			copyBtn.Children(func() {
				if copied {
					kit.CheckIcon.StandardView(c, p.Accent)
				} else {
					kit.CopyIcon.StandardView(c, opts.Secondary)
				}
				ui.Text(c, copyLbl).FontSize(kit.FontCaption).TextColor(opts.Secondary).SingleLine()
			})
			copyBtn.OnClick(func() {
				c.Services().WriteClipboard(pop.Translation)
				pop.CopiedUntil = c.Now().Add(1800 * time.Millisecond)
				ctrl.host.InvalidateAllWindows()
			})
		}
		closeBtn := ui.ButtonBase(c.Key("sel-tr-close-"+keyID)).
			Size(24, 24).Radius(6).Center().Shrink(0).
			Label(tx.UsageClose()).Tooltip(tx.UsageClose())
		if closeBtn.Pressed() {
			closeBtn.Background(p.Pressed)
		} else if closeBtn.Hovered() {
			closeBtn.Background(p.Hover)
		}
		closeBtn.Children(func() { kit.CloseIcon.StandardView(c, opts.Secondary) })
		closeBtn.OnClick(opts.Dismiss)
	})
}

func (ctrl *Controller) renderSelectionPopupBody(c *ui.Context, opts SelectionPopupWithOpts) {
	pop, p, tx, keyID := opts.Pop, opts.P, opts.Tx, opts.KeyID
	if pop.ErrText != "" && !pop.Loading {
		ui.Row(c.Key("sel-tr-err-" + keyID)).FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Text(c, pop.ErrText).FontSize(kit.FontLabel).TextColor(p.Danger).Grow(1).MinWidth(120).Selectable()
			retryBtn := ui.ButtonBase(c.Key("sel-tr-retry-"+keyID)).
				Height(24).Padding(0, 9).Radius(6).Center().Shrink(0).
				Background(p.SurfaceSubtle).Border(0.5, opts.CardBorder).Label(tx.ChatTransRetry())
			retryBtn.Children(func() {
				ui.Text(c, tx.ChatTransRetry()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
			})
			retryBtn.OnClick(opts.Retry)
		})
		return
	}
	if pop.Translation != "" {
		ui.Scroll(c.Key("sel-tr-scroll-" + keyID)).FillWidth().MinWidth(0).MaxHeight(320).Children(func() {
			ui.Column(c).FillWidth().MinWidth(0).Gap(8).Children(func() {
				ui.Text(c, pop.Translation).
					FontSize(ctrl.host.ContentFontSize()).LineHeight(ctrl.host.ProseLineHeight()).
					TextColor(p.Text).FillWidth().MinWidth(0).Selectable()
				if !pop.Loading && len(pop.Phrases) > 0 {
					cardBg := opts.CardBg.Alpha(kit.MapBoolFloat(opts.T.Dark, 0.72, 0.56))
					ui.Column(c.Key("sel-tr-phrases-"+keyID)).FillWidth().MinWidth(0).Margin(4, 0, 0, 0).Padding(9, 11).Radius(9).
						Background(cardBg).Border(0.5, opts.CardBorder.Alpha(0.75)).Gap(7).Children(func() {
						ui.Text(c, tx.ChatTransExpressionsFmt(strconv.Itoa(len(pop.Phrases)))).
							FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(opts.Secondary)
						for idx, ph := range pop.Phrases {
							if idx > 0 {
								ui.Box(c).FillWidth().Height(0.5).Background(opts.CardBorder.Alpha(0.55))
							}
							ui.Column(c.Key("sel-tr-ph-" + keyID + "-" + strconv.Itoa(idx))).FillWidth().MinWidth(0).Gap(2).Children(func() {
								ui.Row(c).FillWidth().Wrap().Gap(5).AlignItems(ui.Center).Children(func() {
									ui.Text(c, ph.Expression).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).LineHeight(1.4).TextColor(p.Accent)
									if strings.TrimSpace(ph.Meaning) != "" {
										ui.Text(c, "·").FontSize(kit.FontLabel).TextColor(opts.Tertiary).SingleLine()
										ui.Text(c, ph.Meaning).FontSize(kit.FontLabel).LineHeight(1.45).TextColor(opts.Secondary)
									}
								})
								if strings.TrimSpace(ph.Example) != "" {
									ui.Text(c, ph.Example).FontSize(kit.FontLabel).LineHeight(1.45).TextColor(opts.Tertiary).Selectable()
								}
							})
						}
					})
				}
			})
		})
	}
	if pop.Loading {
		ui.Row(c.Key("sel-tr-loading-"+keyID)).FillWidth().Padding(2, 0).Gap(8).AlignItems(ui.Center).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 13, opts.T.Dark, p, opts.DisableMotion)
			ui.Text(c, tx.ChatTransTranslating()).FontSize(kit.FontLabel).TextColor(opts.Secondary).SingleLine()
		})
	}
}
