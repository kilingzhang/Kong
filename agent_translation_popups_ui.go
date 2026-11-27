package main

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentsvc"
	"kong/internal/translate"
	"kong/internal/workbench"
	"kong/locales"
	"strconv"
	"strings"
	"time"
)

func (a *app) translationSideOrbVisible(blk *UIBlock, pv *agentPaneView) bool {
	if a == nil || blk == nil || pv == nil || !a.prefs.Translation.Enabled {
		return false
	}
	if blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok && (sess.IsProviderNativeSubagent() || sess.IsSwarmChild()) {
			return false
		}
	}
	return true
}

func translationSideOrbSize(c *ui.Context) float32 {
	if usesTouchControls(c) {
		return 42
	}
	return 36
}

// renderTranslationSideOrb renders the floating circular translation orb docked along
// the right edge of the chat pane, expanding a compact popover panel on click so no
// permanent toolbar clutter sits above the composer.
func (a *app) renderTranslationSideOrb(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages, blk *UIBlock, pv *agentPaneView, effEngine string, bottomOffset float32) {
	if !a.translationSideOrbVisible(blk, pv) {
		return
	}
	sessID := blk.SessionID
	active := a.translationEnabledFor(sessID, effEngine)
	scopeSrc := a.translationScopeSource(sessID, effEngine)
	agentLabel := translationEngineDisplayLabel(effEngine)
	modeLbl := translationReadingModeLabel(tx, a.prefs.Translation.ReadingMode)
	disableMotion := a.agentMotionDisabled(c)

	orbSize := translationSideOrbSize(c)
	if bottomOffset < 6 {
		bottomOffset = 6
	}
	rightInset := float32(18)
	if a.viewport.DockedComposer && a.viewport.IsCompact() {
		rightInset = 12
	}

	stateWord := tx.ChatTransOff()
	if active {
		stateWord = tx.ChatTransOn()
	}
	scopeTag := agentLabel
	if scopeSrc == "session" {
		scopeTag = tx.ChatTransScopeSession()
	}
	orbTip := tx.ChatTransLabel() + ": " + stateWord + " · " + scopeTag + " · " + modeLbl

	// Floating circular side orb button
	orb := ui.ButtonBase(c.Key("trans-orb-"+blk.ID)).
		Absolute().Right(rightInset).Bottom(bottomOffset).ZIndex(27).
		Size(orbSize, orbSize).Radius(orbSize / 2).Center().
		Label(orbTip).Tooltip(orbTip)
	orb.KeepFocus()
	usedGlass := a.applyMobileFloatingPillGlass(c, orb, p, orbSize/2, true, orb.Hovered(), orb.Pressed())
	if pv.transUI.transErr != "" {
		orb.Border(1, p.Danger.Alpha(0.65))
	} else if active {
		orb.Border(0.75, p.Accent.Alpha(mapBoolFloat(t.Dark, 0.50, 0.42)))
	}
	if !usedGlass {
		orb.Shadow(0, 4, 14, 0, ui.RGBA(0, 0, 0, mapBoolFloat(t.Dark, 0.34, 0.12)))
	}
	if orb.Pressed() && !disableMotion {
		orb.Scale(0.93, 0.93)
	}
	orb.Children(func() {
		if pv.transUI.transBusy {
			renderPixelOrbitSpinner(c, 15, t.Dark, p, disableMotion)
		} else {
			fg := tones.Secondary
			if active {
				fg = p.Accent
			}
			globeIcon.standardView(c, fg)
		}
		// Compact status indicator dot on top-right edge of the orb
		if pv.transUI.transErr != "" || active {
			dotCol := p.Accent
			if pv.transUI.transErr != "" {
				dotCol = p.Danger
			}
			ui.Box(c).Absolute().Top(3).Right(3).Size(7, 7).Radius(3.5).
				Background(dotCol).Border(1, p.SurfaceRaised).IgnoreInput(true)
		}
	})
	orb.OnClick(func() {
		a.touchHapticLight(c)
		pv.transUI.transScopeMenuOpen = !pv.transUI.transScopeMenuOpen
		a.invalidateAllWindows()
	})

	// Expanded floating popover card anchored above the side orb
	if pv.transUI.transScopeMenuOpen {
		ui.Overlay(c, func() {
			pop := ui.Column(c.Key("trans-orb-popover-"+blk.ID)).
				Role(ui.RolePopup).Label(tx.ExtTransName()).
				Width(276).MaxWidthPercent(92).Padding(12, 14).Radius(14).Gap(10).
				AttachTo(orb, ui.AnchorTopEnd, ui.AnchorBottomEnd).
				Margin(0, 0, 10, 0).AttachEdgeMargin(10)
			a.applyPillSurfaceSolid(pop, c, p, 14, false, false)
			pop.Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, mapBoolFloat(t.Dark, 0.38, 0.14)))
			pop.Children(func() {
				// Header: plugin name + unambiguous current-session status
				ui.Column(c.Key("trans-pop-hdr-" + blk.ID)).FillWidth().Gap(3).Children(func() {
					ui.Text(c, tx.ExtTransName()).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
					statusDotCol := tones.Tertiary.Alpha(0.55)
					statusTextCol := tones.Tertiary
					statusText := tx.ChatTransStatusSessionOff()
					if active {
						statusDotCol = p.Accent
						statusTextCol = tones.Secondary
						statusText = tx.ChatTransStatusSessionOnFmt(modeLbl)
					}
					ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Size(6, 6).Radius(3).Background(statusDotCol).Shrink(0)
						ui.Text(c, statusText).FontSize(11).FontWeight(mapBoolInt(active, 500, 400)).TextColor(statusTextCol).SingleLine().Ellipsis("…")
					})
				})

				ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder.Alpha(0.75))

				// Reading Mode 3-way segmented selector (softly dimmed when current session is off)
				modeBar := ui.Row(c.Key("trans-pop-modes-"+blk.ID)).FillWidth().Padding(2).Radius(8).
					Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder.Alpha(0.6)).Gap(2)
				if !active {
					modeBar.Opacity(0.45)
				}
				modeBar.Children(func() {
					modes := []struct {
						val   string
						label string
					}{
						{translationModeBilingual, tx.ExtTransModeBilingual()},
						{translationModeChinese, tx.ExtTransModeChinese()},
						{translationModeEnglish, tx.ExtTransModeEnglish()},
					}
					for _, m := range modes {
						modeVal := m.val
						selected := a.prefs.Translation.ReadingMode == modeVal
						seg := ui.ButtonBase(c.Key("trans-mode-" + modeVal + "-" + blk.ID)).
							Grow(1).Height(24).Radius(6).Center().Label(m.label)
						fg := tones.Secondary
						if selected {
							seg.Background(p.SurfaceRaised).Border(0.5, tones.CardBorder)
							fg = p.Text
						}
						seg.Children(func() {
							ui.Text(c, m.label).FontSize(11).FontWeight(mapBoolInt(selected, 600, 400)).TextColor(fg).SingleLine()
						})
						seg.OnClick(func() {
							a.prefs.Translation.ReadingMode = modeVal
							a.prefs.Translation.normalize()
							a.preferencesChanged()
							a.invalidateAllWindows()
						})
					}
				})

				// Toggle switch rows: each switch states its exact scope explicitly.
				ui.Column(c.Key("trans-pop-switches-" + blk.ID)).FillWidth().Gap(9).Children(func() {
					agentOnVal := a.translationAgentEnabled(effEngine)
					if sessID != "" {
						activeVal := active
						sessLbl := tx.ChatTransSessionToggleLabel()
						ui.Row(c.Key("trans-session-row-" + blk.ID)).FillWidth().MinHeight(24).Gap(10).
							AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
							ui.Text(c, sessLbl).FontSize(12).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							toggleSw := settingsSwitchKeyed(c.Key("trans-toggle-"+blk.ID), &activeVal).
								Label(sessLbl).Shrink(0)
							toggleSw.OnChange(func() {
								if activeVal == a.translationAgentEnabled(effEngine) {
									a.clearTranslationSessionOverride(sessID)
								} else {
									a.setTranslationSessionOverride(sessID, activeVal)
								}
							})
						})
					}

					agLbl := tx.ChatTransScopeAgentDefaultFmt(agentLabel)
					ui.Row(c.Key("trans-scope-agent-row-" + blk.ID)).FillWidth().MinHeight(24).Gap(10).
						AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
						ui.Text(c, agLbl).FontSize(12).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						agSw := settingsSwitchKeyed(c.Key("trans-scope-agent-"+blk.ID), &agentOnVal).
							Label(agLbl).Shrink(0)
						agSw.OnChange(func() {
							a.setTranslationAgentOverride(effEngine, agentOnVal)
							if sessID != "" && a.translationScopeSource(sessID, effEngine) == "session" && a.translationEnabledFor(sessID, effEngine) == agentOnVal {
								a.clearTranslationSessionOverride(sessID)
							}
						})
					})

					learnVal := a.prefs.Translation.LearningEnabled
					ui.Row(c.Key("trans-learn-row-" + blk.ID)).FillWidth().MinHeight(24).Gap(10).
						AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
						ui.Text(c, tx.ExtTransLearningLabel()).FontSize(12).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						learnSw := settingsSwitchKeyed(c.Key("trans-learn-"+blk.ID), &learnVal).
							Label(tx.ExtTransLearningLabel()).Shrink(0)
						learnSw.OnChange(func() {
							a.prefs.Translation.LearningEnabled = learnVal
							a.preferencesChanged()
							a.invalidateAllWindows()
						})
					})
				})

				ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder.Alpha(0.65))

				// Footer: quiet Settings shortcut row
				setBtn := ui.ButtonBase(c.Key("trans-settings-"+blk.ID)).
					FillWidth().Height(26).Padding(0, 4).Radius(7).
					Justify(ui.Start).AlignItems(ui.Center).Gap(6).Label(tx.ChatTransSettings())
				setFg := tones.Secondary
				if touchHover(c, setBtn) || setBtn.Pressed() {
					setBtn.Background(p.SurfaceSubtle)
					setFg = p.Text
				}
				setBtn.Children(func() {
					settingsIcon.standardView(c, setFg)
					ui.Text(c, tx.ChatTransSettings()).FontSize(12).TextColor(setFg).SingleLine()
				})
				setBtn.OnClick(func() {
					pv.transUI.transScopeMenuOpen = false
					a.openSettingsCategory("tools")
				})
			})
			if pop.OverlayShortcut(0, ui.KeyEscape) || (pop.PressedOutside() && !orb.Hovered() && !orb.Pressed()) {
				pv.transUI.transScopeMenuOpen = false
				a.invalidateAllWindows()
			}
		})
	}
}

func mapBoolInt(b bool, tVal, fVal int) int {
	if b {
		return tVal
	}
	return fVal
}

func (a *app) itemTranslationOverlay(item *agentRenderItem) *agentsvc.TurnItemOverlay {
	if a == nil || item == nil || !a.prefs.Translation.Enabled || item.ExtensionOverlays == nil {
		return nil
	}
	return item.ExtensionOverlays[translationPluginID]
}

// persistedUserTranslationOverlay returns a stored user_translation overlay even when
// the translation plugin is currently disabled or MeshProfile has not finished loading,
// so historical user bubbles never hide what the user actually wrote behind English text.
func persistedUserTranslationOverlay(item *agentRenderItem) *agentsvc.TurnItemOverlay {
	if item == nil || item.ExtensionOverlays == nil {
		return nil
	}
	ov := item.ExtensionOverlays[translationPluginID]
	if ov == nil || ov.OriginalText == "" {
		return nil
	}
	return ov
}

// userBubbleDisplayText returns the primary text to show in a user bubble:
// original Chinese in Bilingual/Chinese mode (or whenever translation is disabled),
// or translated English when translation is enabled in English-only mode.
func (a *app) userBubbleDisplayText(item *agentRenderItem) string {
	if item == nil {
		return ""
	}
	ov := persistedUserTranslationOverlay(item)
	if ov == nil {
		return restoreAssistantCitationsInPrompt(item.Text)
	}
	if a != nil && a.prefs.Translation.Enabled && a.prefs.Translation.ReadingMode == translationModeEnglish {
		return restoreAssistantCitationsInPrompt(item.Text)
	}
	return restoreAssistantCitationsInPrompt(ov.OriginalText)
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

// stripPromptReferencesForSubtext removes embedded citation cards and session
// reference chips (already rendered as rich cards above) so the plain-text
// translation subtext never dumps raw kong-citation:// or <session_reference> payloads.
func stripPromptReferencesForSubtext(raw string) string {
	text := restoreAssistantCitationsInPrompt(raw)
	if open := strings.LastIndex(text, "\n\n<"+assistantCitationProviderTag+">"); open >= 0 {
		text = text[:open]
	}
	refs := collectAgentPromptReferences(text)
	if len(refs) == 0 {
		return strings.TrimSpace(text)
	}
	hadRefOnLine := make(map[int]bool)
	var b strings.Builder
	b.Grow(len(text))
	cursor := 0
	lineIdx := 0
	for _, ref := range refs {
		seg := text[cursor:ref.start]
		lineIdx += strings.Count(seg, "\n")
		b.WriteString(seg)
		hadRefOnLine[lineIdx] = true
		cursor = ref.end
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

// renderUserTranslationSubtext renders the dimmed English prompt line beneath a
// translated user message when reading in Bilingual or Chinese mode.
func (a *app) renderUserTranslationSubtext(c *ui.Context, tones agentTones, tx locales.Messages, item *agentRenderItem, sidebarPreview bool) {
	if sidebarPreview || item == nil {
		return
	}
	ov := a.itemTranslationOverlay(item)
	if ov == nil || ov.OriginalText == "" || a.prefs.Translation.ReadingMode == translationModeEnglish {
		return
	}
	sent := stripPromptReferencesForSubtext(item.Text)
	orig := stripPromptReferencesForSubtext(ov.OriginalText)
	if sent == "" || sent == orig {
		return
	}
	ui.Text(c, tx.ChatTransEnglishPrefix()+" · "+sent).FontSize(11.5).LineHeight(1.45).TextColor(tones.Tertiary)
}

// assistantDisplayTextForRender computes the primary Markdown text for an assistant or
// commentary item according to the active reading mode and optional expression highlighting.
func (a *app) assistantDisplayTextForRender(item *agentRenderItem) string {
	if item == nil {
		return ""
	}
	ov := a.itemTranslationOverlay(item)
	if ov == nil {
		return item.Text
	}
	mode := a.prefs.Translation.ReadingMode
	if mode == translationModeChinese && (ov.Status == "ready" || ov.Status == "translating") && strings.TrimSpace(ov.Translated) != "" {
		return ov.Translated
	}
	if a.prefs.Translation.LearningEnabled && len(ov.Phrases) > 0 && mode != translationModeChinese {
		cacheKey := agentItemKey(item)
		a.subsystems.translation.mu.Lock()
		if ent, ok := a.subsystems.translation.highlightCache[cacheKey]; ok &&
			ent.textLen == len(item.Text) && ent.updatedAtMs == ov.UpdatedAtMs && ent.phraseCount == len(ov.Phrases) {
			a.subsystems.translation.mu.Unlock()
			return ent.highlighted
		}
		a.subsystems.translation.mu.Unlock()

		phrases := make([]translate.Phrase, 0, len(ov.Phrases))
		for _, p := range ov.Phrases {
			phrases = append(phrases, translate.Phrase{
				Expression: p.Expression,
				Meaning:    p.Meaning,
				Example:    p.Example,
			})
		}
		highlighted := translate.HighlightExpressions(item.Text, phrases)
		a.subsystems.translation.mu.Lock()
		if a.subsystems.translation.highlightCache == nil {
			a.subsystems.translation.highlightCache = make(map[string]translationHighlightCacheEntry)
		}
		if len(a.subsystems.translation.highlightCache) > 256 {
			a.subsystems.translation.highlightCache = make(map[string]translationHighlightCacheEntry)
		}
		a.subsystems.translation.highlightCache[cacheKey] = translationHighlightCacheEntry{
			textLen:     len(item.Text),
			updatedAtMs: ov.UpdatedAtMs,
			phraseCount: len(ov.Phrases),
			highlighted: highlighted,
		}
		a.subsystems.translation.mu.Unlock()
		return highlighted
	}
	return item.Text
}

// renderHoverTranslateActionButton renders an on-demand Translate ghost action inside
// the message hover action bar for untranslated historical assistant/commentary items.
func (a *app) renderHoverTranslateActionButton(
	c *ui.Context,
	tones agentTones,
	p uiPalette,
	tx locales.Messages,
	sessID, engine string,
	sv *agentSessionView,
	item *agentRenderItem,
	disableMotion bool,
) {
	if a == nil || item == nil || !a.prefs.Translation.Enabled || !item.Completed || item.Status == "running" {
		return
	}
	if item.Kind != "assistant" && item.Kind != "commentary" {
		return
	}
	if a.itemTranslationOverlay(item) != nil {
		return
	}
	if sessID == "" || !a.translationEnabledFor(sessID, engine) || !translate.ShouldTranslateReply(item.Text) {
		return
	}
	itemKey := agentItemKey(item)
	_, btnH := turnFooterActionSize(c)
	btn := ui.ButtonBase(c.Key("tr-hist-btn-"+itemKey)).Height(btnH).Padding(0, 7).Radius(btnH / 2).Center().
		Label(tx.ChatTransActionTranslate()).Tooltip(tx.ChatTransActionTranslate())
	styleTurnGhostAction(c, btn, p, false, disableMotion)
	fg := tones.Secondary
	if touchHover(c, btn) || btn.Pressed() {
		fg = p.Text
	}
	btn.Children(func() {
		ui.Text(c, tx.ChatTransActionTranslate()).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
	})
	btn.OnClick(func() {
		a.requestItemTranslation(sessID, engine, sv, item, false)
	})
}

// renderAssistantTranslationOverlay renders the non-polluting translation section,
// loading/error retry controls, and collapsible expressions card beneath an assistant
// or commentary message.
func (a *app) renderAssistantTranslationOverlay(
	c *ui.Context,
	t *ui.Theme,
	p uiPalette,
	tones agentTones,
	tx locales.Messages,
	pv *agentPaneView,
	blockID string,
	sv *agentSessionView,
	item *agentRenderItem,
	mdOpts *markdown.Options,
) {
	if a == nil || item == nil || !a.prefs.Translation.Enabled || !item.Completed || item.Status == "running" {
		return
	}
	if item.Kind != "assistant" && item.Kind != "commentary" {
		return
	}
	sessID := ""
	engine := ""
	if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
		sessID = blk.SessionID
		engine = a.effectivePaneEngine(blk, pv)
	}
	itemKey := agentItemKey(item)
	ov := a.itemTranslationOverlay(item)
	mode := a.prefs.Translation.ReadingMode

	if ov == nil {
		return
	}

	if ov.Status == "translating" {
		if mode != translationModeEnglish {
			streamText := strings.TrimSpace(ov.ReadingText)
			if streamText == "" {
				streamText = strings.TrimSpace(ov.Translated)
			}
			if streamText != "" && mode == translationModeBilingual {
				ui.Column(c.Key("tr-stream-"+itemKey)).FillWidth().MinWidth(0).Padding(8, 0, 2, 0).Gap(6).Children(func() {
					ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder.Alpha(0.55))
					ui.Text(c, tx.ChatTransTranslationHeading()).FontSize(11.5).FontWeight(500).TextColor(tones.Tertiary).SingleLine()
					workbench.RenderMarkdown(c, streamText, mdOpts, true)
				})
			}
			ui.Row(c.Key("tr-loading-"+itemKey)).FillWidth().Padding(6, 0, 2, 0).Gap(6).AlignItems(ui.Center).Children(func() {
				renderPixelOrbitSpinner(c, 11, t.Dark, p, a.motion == int(motionOff) || c.Preferences().ReduceMotion)
				ui.Text(c, tx.ChatTransTranslating()).FontSize(11.5).TextColor(tones.Tertiary).SingleLine().Grow(1).MinWidth(0)
				_, btnH := turnFooterActionSize(c)
				stopBtn := ui.ButtonBase(c.Key("tr-stop-"+itemKey)).Height(btnH).Padding(0, 8).Radius(btnH / 2).Center().
					Label(tx.AgentStop()).Tooltip(tx.AgentStop())
				styleTurnGhostAction(c, stopBtn, p, false, a.motion == int(motionOff) || c.Preferences().ReduceMotion)
				stopFg := tones.Tertiary
				if touchHover(c, stopBtn) || stopBtn.Pressed() {
					stopFg = p.Text
				}
				stopBtn.Children(func() {
					ui.Text(c, tx.AgentStop()).FontSize(11).FontWeight(500).TextColor(stopFg).SingleLine()
				})
				stopBtn.OnClick(func() {
					a.stopItemTranslation(sessID, item)
				})
			})
		}
		return
	}

	if ov.Status == "error" {
		ui.Row(c.Key("tr-err-"+itemKey)).FillWidth().Margin(6, 0, 4, 0).Padding(8, 10).Radius(10).
			Background(p.Danger.Alpha(0.08)).Border(0.5, p.Danger.Alpha(0.25)).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Text(c, tx.ChatTransInputFailedFmt(ov.Error)).FontSize(11.5).TextColor(p.Danger).Grow(1).MinWidth(120).Selectable()
			retryBtn := ui.ButtonBase(c.Key("tr-retry-"+itemKey)).Height(24).Padding(0, 9).Radius(6).Center().
				Background(p.SurfaceRaised).Border(0.5, tones.CardBorder).Label(tx.ChatTransRetry())
			retryBtn.Children(func() {
				ui.Text(c, tx.ChatTransRetry()).FontSize(11).TextColor(p.Text).SingleLine()
			})
			retryBtn.OnClick(func() {
				a.requestItemTranslation(sessID, engine, sv, item, true)
			})
		})
		return
	}

	if ov.Status == "ready" && mode == translationModeBilingual {
		bodyText := strings.TrimSpace(ov.ReadingText)
		if bodyText == "" {
			bodyText = strings.TrimSpace(ov.Translated)
		}
		if bodyText != "" {
			trCol := ui.Column(c.Key("tr-bilingual-"+itemKey)).FillWidth().MinWidth(0).Padding(8, 0, 2, 0).Gap(6)
			trCol.Children(func() {
				ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder.Alpha(0.55))
				ui.Text(c, tx.ChatTransTranslationHeading()).FontSize(11.5).FontWeight(500).TextColor(tones.Tertiary).SingleLine()
				trMdEl := workbench.RenderMarkdown(c, bodyText, mdOpts, false)
				if pv != nil && item.Kind == "assistant" {
					if pv.citations.citationMessageIDs == nil {
						pv.citations.citationMessageIDs = make(map[uint64]string)
					}
					pv.citations.citationMessageIDs[trMdEl.ID()] = item.ID
					if pv.citations.citationMessageElementIDs == nil {
						pv.citations.citationMessageElementIDs = make(map[string][]uint64)
					}
					pv.citations.citationMessageElementIDs[item.ID] = append(pv.citations.citationMessageElementIDs[item.ID], trMdEl.ID())
					a.renderAgentCitationHighlight(c, p, pv, item.ID, trMdEl.ID(), trCol)
				}
			})
		}
	}

	if ov.Status == "ready" && a.prefs.Translation.LearningEnabled && len(ov.Phrases) > 0 {
		a.renderTranslationExpressionsCard(c, t, p, tones, tx, pv, itemKey, ov.Phrases)
	}
}

func (a *app) renderTranslationExpressionsCard(
	c *ui.Context,
	t *ui.Theme,
	p uiPalette,
	tones agentTones,
	tx locales.Messages,
	pv *agentPaneView,
	itemKey string,
	phrases []agentsvc.TranslationPhrase,
) {
	expanded := a.prefs.Translation.LearningExpanded
	if pv != nil && pv.transUI.transExprExpanded != nil {
		if v, ok := pv.transUI.transExprExpanded[itemKey]; ok {
			expanded = v
		}
	}
	hdr := tx.ChatTransExpressionsFmt(strconv.Itoa(len(phrases)))
	cardBg := tones.CardBg.Alpha(mapBoolFloat(t.Dark, 0.72, 0.56))
	ui.Column(c.Key("tr-expr-"+itemKey)).FillWidth().MinWidth(0).Padding(10, 0, 6, 0).Gap(6).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			toggleBtn := ui.ButtonBase(c.Key("tr-expr-toggle-"+itemKey)).
				Height(22).Padding(0, 6, 0, 0).Radius(6).Gap(4).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Label(hdr)
			hdrCol := tones.Secondary
			if toggleBtn.Pressed() {
				toggleBtn.Background(p.Pressed)
				hdrCol = p.Text
			} else if touchHover(c, toggleBtn) {
				toggleBtn.Background(p.Hover)
				hdrCol = p.Text
			}
			rot := float32(0)
			if expanded {
				rot = 90
			}
			toggleBtn.Children(func() {
				ui.Text(c, hdr).FontSize(12).FontWeight(500).TextColor(hdrCol).SingleLine()
				renderAgentDisclosureChevron(c, 10, 0.78, rot, hdrCol)
			})
			toggleBtn.OnClick(func() {
				if pv != nil {
					if pv.transUI.transExprExpanded == nil {
						pv.transUI.transExprExpanded = make(map[string]bool)
					}
					pv.transUI.transExprExpanded[itemKey] = !expanded
				}
				a.invalidateAllWindows()
			})
		})

		if !expanded {
			ui.Row(c.Key("tr-expr-summary-" + itemKey)).FillWidth().MinWidth(0).Wrap().Gap(5).AlignItems(ui.Center).Children(func() {
				for idx, ph := range phrases {
					if idx > 0 {
						ui.Text(c, "·").FontSize(12).TextColor(tones.Tertiary).SingleLine()
					}
					ui.Text(c, ph.Expression).FontSize(12).FontWeight(500).LineHeight(1.45).TextColor(p.Accent)
				}
			})
		} else {
			ui.Column(c.Key("tr-expr-list-"+itemKey)).FillWidth().MinWidth(0).Padding(10, 14).Radius(10).
				Background(cardBg).Border(0.5, tones.CardBorder.Alpha(0.75)).Gap(9).Children(func() {
				for idx, ph := range phrases {
					if idx > 0 {
						ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder.Alpha(0.55))
					}
					ui.Column(c.Key("tr-expr-row-" + itemKey + "-" + strconv.Itoa(idx))).FillWidth().MinWidth(0).Gap(3).Children(func() {
						ui.Row(c).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, ph.Expression).FontSize(12.5).FontWeight(600).LineHeight(1.4).TextColor(p.Accent)
							ui.Text(c, "·").FontSize(12).TextColor(tones.Tertiary).SingleLine()
							ui.Text(c, ph.Meaning).FontSize(12).LineHeight(1.45).TextColor(tones.Secondary)
						})
						ui.Text(c, ph.Example).FontSize(12).LineHeight(1.48).TextColor(tones.Tertiary).Selectable()
					})
				}
			})
		}
	})
}

// builtInTranslateSelectionAction registers the Phrase Translate plugin's
// on-demand "Translate" action into Kong's floating chat text-selection card.
func builtInTranslateSelectionAction(a *app, tx locales.Messages, _ *UIBlock, _ *agentPaneView, sel chatSelectionContext) *chatSelectionAction {
	if a == nil || !a.prefs.Translation.Enabled || strings.TrimSpace(sel.Text) == "" {
		return nil
	}
	label := tx.ChatTransActionTranslate()
	return &chatSelectionAction{
		ID:       "translate",
		PluginID: translationPluginID,
		Label:    label,
		Tooltip:  label,
		Icon:     &globeIcon,
		Accent:   false,
		Order:    20,
		OnInvoke: func(c *ui.Context, blk *UIBlock, pv *agentPaneView, sel chatSelectionContext) {
			anchor := sel.Bounds
			if pv != nil {
				chatCol := c.Resolve(pv.mdLayout.chatColHandle)
				if (anchor.W <= 0 || anchor.H <= 0) && chatCol.Valid() {
					if b, ok := chatCol.SelectionBounds(); ok {
						anchor = b
					}
				}
				a.clearCitationSelectionFor(pv)
				if chatCol.Valid() {
					chatCol.ClearSelection()
				}
				targetNodeID := a.selectionTranslationTargetNode(blk, pv, sel.SessionID)
				a.startSelectionTranslationForNode(targetNodeID, pv, sel.Text, anchor)
				c.Invalidate()
				return
			}
			if sel.Clear != nil {
				sel.Clear()
			}
			targetBlk := blk
			if targetBlk == nil {
				targetBlk = sel.OwnerChat
			}
			if targetBlk == nil && sel.BlockID != "" {
				targetBlk = a.ensureLayout().Blocks[sel.BlockID]
			}
			targetNodeID := a.selectionTranslationTargetNode(targetBlk, nil, sel.SessionID)
			a.startPanelSelectionTranslationForNode(targetNodeID, sel.BlockID, sel.Text, anchor)
			c.Invalidate()
		},
	}
}

func (a *app) renderSelectionTranslationPopup(
	c *ui.Context,
	t *ui.Theme,
	p uiPalette,
	tones agentTones,
	tx locales.Messages,
	blk *UIBlock,
	pv *agentPaneView,
	host ui.Element,
) {
	if pv == nil || pv.transUI.transSelectionPopup == nil {
		return
	}
	pop := pv.transUI.transSelectionPopup
	a.renderSelectionTranslationPopupWith(
		c, t, p, tones, tx, blk.ID, pop, host,
		func() {
			pop.cancelStream()
			pv.transUI.transSelectionPopup = nil
			c.Invalidate()
		},
		func() {
			targetNodeID := pop.targetNodeID
			if targetNodeID == "" {
				targetNodeID = a.selectionTranslationTargetNode(blk, pv, "")
			}
			a.startSelectionTranslationForNode(targetNodeID, pv, pop.sourceText, pop.anchor)
		},
	)
}

func (a *app) renderSelectionTranslationPopupWith(
	c *ui.Context,
	t *ui.Theme,
	p uiPalette,
	tones agentTones,
	tx locales.Messages,
	keyID string,
	pop *agentTranslationSelectionPopup,
	host ui.Element,
	dismiss func(),
	retry func(),
) {
	if pop == nil {
		return
	}
	surf := a.agentSurfaces(t, p)
	bg := p.SurfaceRaised
	bg.A = 255
	disableMotion := a.agentMotionDisabled(c)
	dirBadge := "EN → 中文"
	if pop.direction == "zh_to_en" {
		dirBadge = "中文 → EN"
	}

	renderBody := func() {
		// Header: globe + plugin name + direction pill + Copy + Close
		ui.Row(c.Key("sel-tr-hdr-" + keyID)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			globeIcon.standardView(c, p.Accent)
			ui.Text(c, tx.ExtTransName()).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine()
			ui.Box(c).Padding(1, 6).Radius(5).Background(p.Accent.Alpha(0.12)).Shrink(0).Children(func() {
				ui.Text(c, dirBadge).FontSize(10.5).FontWeight(500).TextColor(p.Accent).SingleLine()
			})
			ui.Box(c).Grow(1)
			if !pop.loading && pop.translation != "" {
				copied := !pop.copiedUntil.IsZero() && c.Now().Before(pop.copiedUntil)
				copyLbl := tx.ServerCopy()
				if copied {
					copyLbl = tx.ServerCopied()
				}
				copyBtn := ui.ButtonBase(c.Key("sel-tr-copy-"+keyID)).
					Height(24).Padding(0, 8).Radius(6).Gap(4).Center().Shrink(0).
					Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).
					Label(copyLbl).Tooltip(copyLbl)
				copyBtn.Children(func() {
					if copied {
						checkIcon.standardView(c, p.Accent)
					} else {
						copyIcon.standardView(c, tones.Secondary)
					}
					ui.Text(c, copyLbl).FontSize(11).TextColor(tones.Secondary).SingleLine()
				})
				copyBtn.OnClick(func() {
					c.Services().WriteClipboard(pop.translation)
					pop.copiedUntil = c.Now().Add(1800 * time.Millisecond)
					a.invalidateAllWindows()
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
			closeBtn.Children(func() {
				closeIcon.standardView(c, tones.Secondary)
			})
			closeBtn.OnClick(dismiss)
		})

		// Selected source excerpt
		ui.Row(c.Key("sel-tr-src-"+keyID)).FillWidth().Padding(6, 8).Radius(7).
			Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder.Alpha(0.75)).Gap(7).AlignItems(ui.Stretch).Children(func() {
			ui.Box(c).Width(2).Radius(1).Background(p.Accent.Alpha(0.45)).Shrink(0)
			ui.Text(c, pop.sourceText).FontSize(12).LineHeight(1.4).TextColor(tones.Secondary).
				MaxLines(3).Ellipsis("…").Grow(1).MinWidth(0)
		})

		// Translation result / live streaming / error (scrollable for long selections)
		if pop.errText != "" && !pop.loading {
			ui.Row(c.Key("sel-tr-err-" + keyID)).FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, pop.errText).FontSize(11.5).TextColor(p.Danger).Grow(1).MinWidth(120).Selectable()
				retryBtn := ui.ButtonBase(c.Key("sel-tr-retry-"+keyID)).
					Height(24).Padding(0, 9).Radius(6).Center().Shrink(0).
					Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).Label(tx.ChatTransRetry())
				retryBtn.Children(func() {
					ui.Text(c, tx.ChatTransRetry()).FontSize(11).FontWeight(500).TextColor(p.Text).SingleLine()
				})
				retryBtn.OnClick(retry)
			})
		} else {
			if pop.translation != "" {
				ui.Scroll(c.Key("sel-tr-scroll-" + keyID)).FillWidth().MinWidth(0).MaxHeight(320).Children(func() {
					ui.Column(c).FillWidth().MinWidth(0).Gap(8).Children(func() {
						ui.Text(c, pop.translation).
							FontSize(a.contentFontSize()).LineHeight(a.proseLineHeight()).
							TextColor(p.Text).FillWidth().MinWidth(0).Selectable()
						if !pop.loading && len(pop.phrases) > 0 {
							cardBg := tones.CardBg.Alpha(mapBoolFloat(t.Dark, 0.72, 0.56))
							ui.Column(c.Key("sel-tr-phrases-"+keyID)).FillWidth().MinWidth(0).Margin(4, 0, 0, 0).Padding(9, 11).Radius(9).
								Background(cardBg).Border(0.5, tones.CardBorder.Alpha(0.75)).Gap(7).Children(func() {
								ui.Text(c, tx.ChatTransExpressionsFmt(strconv.Itoa(len(pop.phrases)))).
									FontSize(11.5).FontWeight(500).TextColor(tones.Secondary)
								for idx, ph := range pop.phrases {
									if idx > 0 {
										ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder.Alpha(0.55))
									}
									ui.Column(c.Key("sel-tr-ph-" + keyID + "-" + strconv.Itoa(idx))).FillWidth().MinWidth(0).Gap(2).Children(func() {
										ui.Row(c).FillWidth().Wrap().Gap(5).AlignItems(ui.Center).Children(func() {
											ui.Text(c, ph.Expression).FontSize(12).FontWeight(600).LineHeight(1.4).TextColor(p.Accent)
											if strings.TrimSpace(ph.Meaning) != "" {
												ui.Text(c, "·").FontSize(11.5).TextColor(tones.Tertiary).SingleLine()
												ui.Text(c, ph.Meaning).FontSize(11.5).LineHeight(1.45).TextColor(tones.Secondary)
											}
										})
										if strings.TrimSpace(ph.Example) != "" {
											ui.Text(c, ph.Example).FontSize(11.5).LineHeight(1.45).TextColor(tones.Tertiary).Selectable()
										}
									})
								}
							})
						}
					})
				})
			}
			if pop.loading {
				ui.Row(c.Key("sel-tr-loading-"+keyID)).FillWidth().Padding(2, 0).Gap(8).AlignItems(ui.Center).Children(func() {
					renderPixelOrbitSpinner(c, 13, t.Dark, p, disableMotion)
					ui.Text(c, tx.ChatTransTranslating()).FontSize(12).TextColor(tones.Secondary).SingleLine()
				})
			}
		}
	}

	if a.viewport.IsCompactOrShort() || a.viewport.KeyboardOpen {
		dialogOpen := true
		ui.DialogBase(c.Key("sel-tr-dialog-"+keyID), &dialogOpen, func(backdrop, panel ui.Element) {
			backdrop.Background(ui.RGBA(0, 0, 0, 0.36))
			sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 420)
			card := panel.Column().
				Role(ui.RolePopup).Label(tx.ExtTransName()).
				Gap(8).Background(bg).
				Shadow(0, 5, 18, 0, ui.RGBA(0, 0, 0, 0.22)).Clip()
			a.styleAdaptiveDialogPanel(c, card, sheet, surf.PopoverBorder, 12, 12, 12, 12)
			if a.bindAdaptiveSheetGesture(c, "sel-tr-dialog-"+keyID, sheet, nil, dismiss, backdrop, card, 0.36, surf.PopoverBorder) {
				return
			}
			card.Children(renderBody)
			c.OnWindowShortcut(0, ui.KeyEscape, dismiss)
		})
		if !dialogOpen {
			dismiss()
		}
		return
	}

	bounds := host.Bounds()
	anchor := pop.anchor
	if anchor.W <= 0 || anchor.H <= 0 {
		anchor = bounds
	}
	marker := ui.Box(c.Key("sel-tr-anchor-"+keyID)).
		Size(max(1, anchor.W), max(1, anchor.H)).Absolute().
		Left(anchor.X - bounds.X).Top(anchor.Y - bounds.Y).IgnoreInput(true)

	ui.Overlay(c, func() {
		card := ui.Column(c.Key("sel-tr-popover-"+keyID)).
			Role(ui.RolePopup).Label(tx.ExtTransName()).
			Width(400).MaxWidthPercent(92).
			Padding(12).Radius(12).Gap(8).
			Background(bg).Border(0.5, surf.PopoverBorder).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, mapBoolFloat(t.Dark, 0.38, 0.16))).
			AttachTo(marker, ui.AnchorBottomStart, ui.AnchorTopStart).Margin(6, 0).AttachEdgeMargin(10)
		card.Children(renderBody)
		if card.OverlayShortcut(0, ui.KeyEscape) || card.PressedOutside() {
			dismiss()
		}
	})
}
