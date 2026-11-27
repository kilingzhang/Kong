package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/workbench"
	"kong/locales"
	"strings"
	"time"
	"unicode/utf8"
)

func (a *app) renderComposerToolbarRow(c *ui.Context, fc *composerRenderCtx, popupOpen bool) {
	t, p, tones, surf, tx, blk, pv := fc.t, fc.p, fc.tones, fc.surf, fc.tx, fc.blk, fc.pv
	barOpacity := float32(1)
	barShownH := fc.barHeight
	if !fc.isDraft && a.viewport.DockedComposer && a.viewport.IsCompactOrShort() && fc.composerMorph < 0.999 {
		barShownH = max(1, fc.barHeight*fc.composerMorph)
		barOpacity = max(float32(0), min(float32(1), (fc.composerMorph-0.35)/0.65))
	}
	barRow := ui.Row(c.Key("composer-bar-" + blk.ID)).FillWidth().Height(barShownH).Shrink(0).Gap(6).
		AlignItems(ui.Center).MinWidth(0).Clip()
	if barOpacity < 0.999 {
		barRow.Opacity(barOpacity)
	}
	barRow.Children(func() {
		if a.agentVoiceIsDictating(blk.ID) {
			a.renderMobileDictationToolbar(c, t, p, surf, tones, tx, blk, fc.barHeight, fc.disableMotion)
			return
		}
		if a.agentVoiceIsRecording(blk.ID) {
			a.renderAgentVoiceRecordingBar(c, p, surf, tones, tx, blk, fc.barHeight, fc.disableMotion)
			return
		}

		a.renderComposerTouchPlusButton(c, fc, fc.iconTarget)
		a.renderComposerAttachButton(c, fc, fc.iconTarget)

		showExpandToggle := !fc.isDraft && a.viewport.DockedComposer && a.viewport.IsCompactOrShort() &&
			(pv.compFocus.composerExpanded || strings.Count(pv.draft, "\n") >= 2 || utf8.RuneCountInString(pv.draft) >= 72)
		if showExpandToggle {
			expLabel := tx.AgentComposerExpandInput()
			if pv.compFocus.composerExpanded {
				expLabel = tx.AgentComposerCollapseInput()
			}
			expBtn := ui.ButtonBase(c.Key("composer-expand-"+blk.ID)).
				Size(fc.iconTarget, fc.iconTarget).Radius(7).Center().Shrink(0).
				Label(expLabel).Tooltip(expLabel)
			expBtn.KeepFocus()
			if expBtn.Pressed() {
				expBtn.Background(p.Pressed)
			} else if pv.compFocus.composerExpanded {
				expBtn.Background(p.Accent.Alpha(0.14))
			} else if expBtn.Hovered() {
				expBtn.Background(surf.RowHover)
			}
			expCol := tones.Secondary
			if pv.compFocus.composerExpanded {
				expCol = p.Accent
			}
			expBtn.Children(func() {
				if pv.compFocus.composerExpanded {
					unzoomIcon.standardView(c, expCol)
				} else {
					zoomIcon.standardView(c, expCol)
				}
			})
			expBtn.OnClick(func() {
				a.touchHapticSelection(c)
				pv.compFocus.composerExpanded = !pv.compFocus.composerExpanded
				if pv.compFocus.composerExpanded {
					if qst := a.getAgentQueueDeckState(blk.ID, false); qst != nil {
						qst.mobileExpanded = false
					}
				}
			})
		}

		if agentVoiceSupported() || a.agentVoiceDictationSupported() {
			voiceLbl := tx.AgentVoiceRecord()
			if !a.isDesktopPlatform() {
				voiceLbl = a.agentMobileVoiceLabel(tx)
			}
			voiceBtn := ui.ButtonBase(c.Key("voice-btn-"+blk.ID)).
				Size(fc.iconTarget, fc.iconTarget).Radius(7).Center().Shrink(0).
				Label(voiceLbl).Tooltip(voiceLbl)
			if voiceBtn.Pressed() {
				voiceBtn.Background(p.Pressed)
				if !fc.disableMotion {
					voiceBtn.Scale(0.96, 0.96)
				}
			} else if voiceBtn.Hovered() {
				voiceBtn.Background(surf.RowHover)
			}
			voiceBtn.Children(func() {
				agentMicIcon.standardView(c, tones.Secondary)
			})
			voiceBtn.OnClick(func() {
				if !a.isDesktopPlatform() {
					a.touchHapticSelection(c)
					a.agentToggleMobileVoice(blk.ID)
				} else {
					a.agentToggleVoiceRecord(blk.ID)
				}
			})
		}

		ui.Box(c).Grow(1).MinWidth(4)

		if fc.vpFlags.shortKB {
			hideKB := ui.ButtonBase(c.Key("composer-dismiss-kb-"+blk.ID)).
				Size(fc.iconTarget, fc.iconTarget).Radius(8).Center().Shrink(0).
				Background(p.SurfaceSubtle).
				Label(tx.AgentHideKeyboard()).Tooltip(tx.AgentHideKeyboard())
			if hideKB.Pressed() {
				hideKB.Background(p.Pressed)
			}
			hideKB.Children(func() {
				renderAgentDisclosureChevron(c, 12, 1, 90, tones.Secondary)
			})
			hideKB.OnClick(func() {
				a.touchHapticLight(c)
				a.blurFocusedInputs(c)
			})
		}

		a.renderComposerPrimaryAction(c, fc, fc.barHeight, true, popupOpen)
	})
}

func (a *app) renderComposerInputRow(
	c *ui.Context, fc *composerRenderCtx, inputBody, card ui.Element,
) (bool, agentComposerTrigger, []agentComposerPopupItem) {
	t, p, tones, surf, tx, blk, pv := fc.t, fc.p, fc.tones, fc.surf, fc.tx, fc.blk, fc.pv
	compactBtnSize := fc.compactBtnSize
	var popupOpen bool
	var trig agentComposerTrigger
	var trigItems []agentComposerPopupItem
	voiceDictating := a.agentVoiceIsDictating(blk.ID)
	voiceLocked := a.agentVoiceBlocksSubmission(blk.ID)
	inputRowGap := float32(6)
	if fc.vpFlags.compactCapsuleInline {
		inputRowGap = 2
	}
	inputRow := ui.Row(c.Key("composer-input-row-" + blk.ID)).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(inputRowGap)
	inputRow.Children(func() {
		if fc.vpFlags.compactCapsuleInline && voiceDictating {
			a.renderMobileDictationToolbar(c, t, p, surf, tones, tx, blk, compactBtnSize, fc.disableMotion)
			return
		}
		if fc.vpFlags.compactCapsuleInline {
			a.renderComposerAttachButton(c, fc, compactBtnSize)
		}
		if r := pv.triggerUI.pendingTextReplace; r != nil && r.HasPre && pv.draft == r.PostText {
			pv.draft = r.PreText
		}
		inSlot := ui.Row(c.Key("composer-in-slot-" + blk.ID)).Grow(1).MinWidth(0).AlignItems(ui.Center).Clip()
		if fc.vpFlags.compactCapsuleInline {
			inSlot.Height(compactBtnSize)
		}
		inSlot.Children(func() {
			inPlaceholder := fc.placeholderText
			if fc.vpFlags.compactCapsuleInline {
				inPlaceholder = ""
			}
			in := ui.TextAreaBase(c.Key("composer-in-"+blk.ID), &pv.draft).
				Bind(&pv.compFocus.composerHandle).
				FocusBind(&pv.compFocus.composerFocused, true).
				ReadOnly(voiceLocked).
				Grow(1).MinWidth(0).
				FontSize(a.contentFontSize()).TextColor(p.Text).
				Placeholder(inPlaceholder).PlaceholderColor(tones.Tertiary).
				Label(fc.basePlaceholder)
			if r := pv.triggerUI.pendingTextReplace; r != nil {
				pv.triggerUI.pendingTextReplace = nil
				in.ReplaceText(r.Start, r.End, r.Text)
				fc.offeredSuggestion = a.agentOfferedPromptSuggestion(blk, pv, fc.sv, fc.running, fc.isDraft)
			}
			if !voiceLocked && (in.Focused() || pv.triggerUI.composerSelTracked) {
				anchor, caret := in.TextAnchorCaret()
				start := min(anchor, caret)
				end := max(anchor, caret)
				nRunes := utf8.RuneCountInString(pv.draft)
				pv.triggerUI.composerSelStart = max(0, min(start, nRunes))
				pv.triggerUI.composerSelEnd = max(pv.triggerUI.composerSelStart, min(end, nRunes))
				if in.Focused() {
					pv.triggerUI.composerSelTracked = true
				}
			}
			if fc.vpFlags.sessionDropped {
				_, caret := in.TextAnchorCaret()
				insertAgentSessionReference(in, pv.draft, caret, fc.ref)
				pv.compFocus.composerHandle.Focus(c)
			}
			chips := a.renderAgentComposerCitations(c, t, p, tx, blk, pv, inSlot, in)
			citationDraft := pv.draft
			in.OnPaste(a.handleAgentComposerPaste(c, blk))
			a.configureComposerTextAreaSizing(c, fc, inSlot, in)

			if fc.vpFlags.compactCapsuleInline && pv.draft == "" {
				phSize := min(a.contentFontSize(), float32(15))
				ui.Row(c.Key("composer-compact-ph-" + blk.ID)).Absolute().Fill().
					AlignItems(ui.Center).IgnoreInput(true).Children(func() {
					ui.Text(c, fc.placeholderText).FontSize(phSize).TextColor(tones.Tertiary).
						SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				})
			}

			a.applyComposerPointerAndFocusGlow(c, fc, inputBody, card, in)

			if !voiceLocked {
				trig, trigItems = a.syncAgentComposerTrigger(blk, pv, fc.proj, fc.hasProj, fc.effModel, fc.shownEffort, tx, fc.local, in)
				popupOpen = trig.kind != ""
				a.renderAgentComposerSkillPreview(c, t, p, tones, tx, blk, pv, fc.proj, fc.hasProj, in, inSlot, popupOpen, fc.local)
			}

			in.OnTextKey(func(k ui.TextKey) bool {
				if len(chips) > 0 && handleComposerCitationKey(k, citationDraft, chips) {
					return true
				}
				return a.handleComposerTextKey(c, fc, k, popupOpen, trig, trigItems)
			})
		})

		if fc.vpFlags.compactCapsuleInline {
			if agentVoiceSupported() || a.agentVoiceDictationSupported() {
				voiceLbl := tx.AgentVoiceRecord()
				if !a.isDesktopPlatform() {
					voiceLbl = a.agentMobileVoiceLabel(tx)
				}
				voiceBtn := ui.ButtonBase(c.Key("voice-btn-"+blk.ID)).
					Size(compactBtnSize, compactBtnSize).Radius(compactBtnSize / 2).Center().Shrink(0).
					Label(voiceLbl).Tooltip(voiceLbl)
				if voiceBtn.Pressed() {
					voiceBtn.Background(p.Pressed)
				}
				applyTouchPressScale(c, voiceBtn, 0.92, fc.disableMotion)
				voiceBtn.Children(func() {
					agentMicIcon.standardView(c, tones.Secondary)
				})
				voiceBtn.OnClick(func() {
					a.touchHapticSelection(c)
					if !a.isDesktopPlatform() {
						a.agentToggleMobileVoice(blk.ID)
					} else {
						a.agentToggleVoiceRecord(blk.ID)
					}
				})
			}
			a.renderComposerPrimaryAction(c, fc, compactBtnSize, false, popupOpen)
		}
	})
	return popupOpen, trig, trigItems
}

func (a *app) renderAgentUnifiedComposer(c *ui.Context, args agentUnifiedComposerArgs) {
	t, p, tones, tx := args.t, args.p, args.tones, args.tx
	blk, pv, proj, hasProj := args.blk, args.pv, args.proj, args.hasProj
	effModel, shownEffort, effSandbox := args.effModel, args.shownEffort, args.effSandbox
	running, isDraft, sideChatWidth := args.running, args.isDraft, args.sideChatWidth
	onSubmit, onInterrupt := args.onSubmit, args.onInterrupt
	disableMotion := a.agentMotionDisabled(c)
	touchTargets := usesTouchControls(c)
	shortKB := a.viewport.DockedComposer && a.viewport.IsShort() && a.viewport.KeyboardOpen
	compactKB := a.viewport.DockedComposer && a.viewport.IsCompact() && a.viewport.KeyboardOpen
	barHeight := workspaceControlSize(c, 30)
	iconTarget := workspaceControlSize(c, 28)
	if shortKB {
		barHeight, iconTarget = 36, 36
	} else if compactKB {
		barHeight, iconTarget = 40, 40
	}
	if !pv.compFocus.composerFocused && strings.TrimSpace(pv.draft) == "" {
		pv.compFocus.composerExpanded = false
	}
	_, winH := c.Size()
	availAboveKB := max(float32(0), winH-a.viewport.SafeTop-a.viewport.SafeBottom-44)
	surf := a.agentSurfaces(t, p)
	var sv *agentSessionView
	if blk != nil && blk.SessionID != "" {
		sv = a.agent.sessions[blk.SessionID]
	}
	fireSend := func(text string) {
		if !disableMotion {
			pv.lastSendAt = c.Now()
		} else {
			pv.lastSendAt = time.Time{}
		}
		onSubmit(text)
	}
	fireWithMode := func(text string, steerNow bool) {
		if !disableMotion {
			pv.lastSendAt = c.Now()
		} else {
			pv.lastSendAt = time.Time{}
		}
		a.agentSubmitOrSteerMode(blk.ID, agentPrepareSubmitText(pv, text), steerNow)
	}
	fireAlternate := func(text string) {
		fireWithMode(text, !a.defaultFollowUpSteer())
	}
	hasPendingReq := sv != nil && len(sv.pendingRequests) > 0
	if !isDraft && !hasPendingReq && !a.agent.paletteNav.paletteOpen && !c.FocusTakesText() &&
		blk != nil && sv != nil && len(sv.schedUI.queuedTurns) > 0 {
		if win := a.ensureLayout().activeWindow(); win != nil && win.FocusedBlockID == blk.ID {
			steerFirst := func() { a.agentSteerFirstQueuedTurn(blk.ID) }
			c.OnWindowShortcut(ui.Cmd, ui.KeyEnter, steerFirst)
			if ui.Cmd != ui.Super {
				c.OnWindowShortcut(ui.Super, ui.KeyEnter, steerFirst)
			}
		}
	}
	groupGap := float32(7)
	if a.viewport.DockedComposer && a.viewport.KeyboardOpen {
		groupGap = 4
	}
	group := ui.Column(c.Key("composer-group-" + blk.ID)).FillWidth().Gap(groupGap).MinWidth(0)
	if sv != nil && len(sv.pendingRequests) > 0 {
		group.Draw(func(_ *ui.Painter, r ui.Rect) {
			if st := getAgentDeckUIState(a, blk.ID, false); st != nil {
				st.lastGroupBounds = r
			}
		})
	}
	a.drawAgentApprovalSparkBurst(c, t, p, blk.ID, group, disableMotion)
	effEngine := a.effectivePaneEngine(blk, pv)
	ultraPromptMode := "none"
	ultraActive := false
	if effEngine == agentsvc.EngineClaude {
		ultraPromptMode = readPromptUltrathink(pv.draft)
		ultraActive = strings.EqualFold(strings.TrimSpace(shownEffort), "ultrathink") || ultraPromptMode != "none"
	}
	fc := &composerRenderCtx{
		t: t, p: p, tones: tones, surf: surf, tx: tx,
		blk: blk, pv: pv, sv: sv, proj: proj, hasProj: hasProj,
		effEngine: effEngine, effModel: effModel, shownEffort: shownEffort, effSandbox: effSandbox,
		ultraPromptMode: ultraPromptMode, ultraActive: ultraActive,
		running: running, isDraft: isDraft, sideChatWidth: sideChatWidth,
		disableMotion: disableMotion, hasPendingReq: hasPendingReq,
		vpFlags: composerViewportFlags{
			touchTargets: touchTargets, shortKB: shortKB, compactKB: compactKB,
		},
		barHeight: barHeight, iconTarget: iconTarget, availAboveKB: availAboveKB,
		fireSend: fireSend, fireWithMode: fireWithMode, fireAlternate: fireAlternate, onInterrupt: onInterrupt,
	}
	group.Children(func() {
		var fileDragOver bool
		compactResting := a.mobileComposerCompactResting(c, group, blk, pv, sv, isDraft)
		card := workbench.ComposerCard(c.Key("composer-card-"+blk.ID), workbench.ComposerStyle{
			Radius: 16, Background: surf.PopoverBg, BorderWidth: 0.75, BorderColor: tones.CardBorder,
			ShadowY: 4, ShadowBlur: 18, ShadowColor: ui.RGBA(0, 0, 0, .07),
		}, func(card ui.Element) {
			fc.local = ui.Local(card, "composer-smart-state", func() agentComposerSmartLocal { return agentComposerSmartLocal{} })
			fileDragOver = a.handleAgentComposerDrop(c, blk.ID, card)
		})
		fc.composerMorph = 1
		fc.cardRadius = 16
		if !isDraft && a.viewport.DockedComposer && a.viewport.IsCompactOrShort() {
			fc.composerMorph = a.mobileComposerMorphProgress(c, card, compactResting, disableMotion)
			fc.cardRadius = a.applyMobileComposerCardChrome(c, t, card, surf, tones, fc.composerMorph)
		}
		a.applyComposerSendFeedback(c, fc, card)
		fc.vpFlags.compactCapsuleInline = compactResting && fc.composerMorph < 0.35

		var trig agentComposerTrigger
		var trigItems []agentComposerPopupItem
		card.Children(func() {
			a.renderAgentPendingRequestDeck(c, t, p, tones, tx, blk, pv, sv)
			a.renderAgentQueuedTurnsDeck(c, t, p, tones, surf, tx, blk, pv, sv, proj.RootPath, running, disableMotion)

			inputBody := ui.Column(c.Key("composer-body-"+blk.ID)).FillWidth().MinWidth(0).
				Padding(26, 14, 22, 14).Gap(10).Role(ui.RoleNone)
			if shortKB {
				inputBody.Padding(6, 10, 4, 10).Gap(2)
			} else if compactKB {
				inputBody.Padding(8, 12, 6, 12).Gap(3)
			} else if !isDraft && a.viewport.DockedComposer && a.viewport.IsCompactOrShort() {
				inputBody.Padding(4+6*fc.composerMorph, 4+8*fc.composerMorph, 4+4*fc.composerMorph, 4+8*fc.composerMorph).Gap(4 * fc.composerMorph)
			} else if touchTargets {
				inputBody.Padding(10, 12, 8, 12).Gap(4)
			}
			inputBody.ObserveInput(func(ev ui.InputEvent) {
				if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
					pv.compFocus.composerPtrSettled = true
				}
			})
			inputBody.OnClick(func() {
				pv.compFocus.composerPtrSettled = true
				pv.compFocus.composerHandle.Focus(c)
			})
			ref, sessionDropped := ui.Drop[agentSessionReference](inputBody)
			_, sessionOver := ui.DragOver[agentSessionReference](inputBody)
			dragOver := fileDragOver || sessionOver
			inputBody.Children(func() {
				if dragOver {
					renderAgentComposerDropOverlay(c, p, surf, tx, sessionOver)
				}
				a.renderAgentComposerChips(c, p, tones, surf, tx, blk, pv, proj.RootPath)
				a.renderAgentComposerVoiceAndModalityNotices(c, p, surf, tx, blk, pv, effModel)

				fc.offeredSuggestion = a.agentOfferedPromptSuggestion(blk, pv, sv, running, isDraft)
				fc.basePlaceholder = tx.AgentComposerPlaceholder()
				if blk != nil && blk.SessionID != "" {
					if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.IsSideChat() {
						fc.basePlaceholder = tx.AgentSideChatComposerPlaceholder()
					}
				} else if isDraftSideChatBlock(blk) {
					fc.basePlaceholder = tx.AgentSideChatComposerPlaceholder()
				}
				fc.placeholderText = fc.basePlaceholder
				if fc.offeredSuggestion != "" {
					fc.placeholderText = fc.offeredSuggestion
				}
				compactBtnSize := workspaceControlSize(c, 36)
				if shortKB {
					compactBtnSize = 36
				}
				fc.compactBtnSize = compactBtnSize
				fc.vpFlags.sessionDropped = sessionDropped
				fc.vpFlags.dragOver = dragOver
				fc.ref = ref
				var popupOpen bool
				popupOpen, trig, trigItems = a.renderComposerInputRow(c, fc, inputBody, card)
				if !fc.vpFlags.compactCapsuleInline {
					a.renderComposerToolbarRow(c, fc, popupOpen)
				}
			})
		})

		a.renderAgentComposerTriggerPopup(c, card, agentComposerTriggerPopupArgs{t: t, p: p, tones: tones, tx: tx, blk: blk, pv: pv, proj: proj, effModel: effModel, shownEffort: shownEffort, effSandbox: effSandbox, local: fc.local, trig: trig, items: trigItems})
		if !isDraft && blk != nil && blk.SessionID != "" {
			if sess, ok := a.agentFindSession(blk.SessionID); ok && agentSupportsNativeReview(sess.EffectiveEngine()) {
				a.renderAgentReviewPopover(c, t, p, tones, uiMetrics(a.density == 1), tx, pv, sess, card)
			}
		}
		if !shortKB && !fc.vpFlags.compactCapsuleInline {
			ctxMorph := ui.Column(c.Key("composer-ctx-morph-" + blk.ID)).FillWidth()
			if !isDraft && a.viewport.DockedComposer && a.viewport.IsCompactOrShort() && fc.composerMorph < 0.999 {
				stripAlpha := max(float32(0), min(float32(1), (fc.composerMorph-0.35)/0.65))
				stripH := max(float32(1), (a.composerMetaControlHeight(c)+6)*fc.composerMorph)
				ctxMorph.Height(stripH).Opacity(stripAlpha).Clip()
			}
			ctxMorph.Children(func() {
				a.renderAgentBottomContextStrip(c, agentBottomContextStripArgs{t: t, p: p, tones: tones, tx: tx, blk: blk, pv: pv, sv: sv, proj: proj, hasProj: hasProj, effModel: effModel, shownEffort: shownEffort, effSandbox: effSandbox, sideChatWidth: sideChatWidth})
			})
		}
		a.renderAgentCitationCommentEditor(c, t, p, tones, tx, blk, pv, group, fireSend)
		a.syncComposerDraftForPane(blk, pv)
	})
}

type composerModelEffortControlArgs struct {
	t             *ui.Theme
	p             uiPalette
	tones         agentTones
	surf          agentSurfaceSpec
	tx            locales.Messages
	blk           *UIBlock
	pv            *agentPaneView
	sv            *agentSessionView
	metaSID       string
	effEngine     string
	effModel      string
	shownEffort   string
	metaCtrlH     float32
	isFast        bool
	compactDocked bool
	compactSide   bool
	sideChatRow   bool
	disableMotion bool
}

func (a *app) renderComposerModelEffortControl(c *ui.Context, args composerModelEffortControlArgs) {
	t, p, tones, surf, tx := args.t, args.p, args.tones, args.surf, args.tx
	blk, pv, sv, metaSID := args.blk, args.pv, args.sv, args.metaSID
	effEngine, effModel, shownEffort := args.effEngine, args.effModel, args.shownEffort
	compactDocked, compactSideChat, sideChatRow := args.compactDocked, args.compactSide, args.sideChatRow
	disableMotion := args.disableMotion

	modelLabel := tx.AgentModelDefault()
	if effModel != "" {
		modelLabel = effModel
		for _, opt := range a.modelSelectOptionsForEngine(tx, metaSID, effEngine) {
			if opt.Value == effModel {
				modelLabel = opt.Label
				break
			}
		}
	} else if effEngine == agentsvc.EngineAntigravity || effEngine == agentsvc.EngineClaude {
		if defMod, ok := a.modelOptionForEngine(metaSID, effEngine, ""); ok && strings.TrimSpace(defMod.DisplayName) != "" {
			modelLabel = strings.TrimSpace(defMod.DisplayName)
		}
	}
	effortLabel := agentEffortLabel(tx, shownEffort)
	combinedLabel := modelLabel
	if effortLabel != "" {
		combinedLabel = modelLabel + " · " + effortLabel
	}
	curSess := ""
	if blk != nil {
		curSess = blk.SessionID
	}
	curLoc := a.effectiveLocale(c)
	if pv.lastRenderedEffort == "" || pv.lastRenderedEffortSess != curSess || pv.lastRenderedEffortLoc != curLoc {
		pv.lastRenderedEffort = effortLabel
		pv.prevRenderedEffort = ""
		pv.effortChangedAt = time.Time{}
		pv.lastRenderedEffortSess = curSess
		pv.lastRenderedEffortLoc = curLoc
	} else if pv.lastRenderedEffort != effortLabel {
		if !disableMotion {
			pv.prevRenderedEffort = pv.lastRenderedEffort
			pv.effortChangedAt = c.Now()
		} else {
			pv.prevRenderedEffort = ""
			pv.effortChangedAt = time.Time{}
		}
		pv.lastRenderedEffort = effortLabel
	}

	mePadX := float32(7)
	meGap := float32(4)
	meMaxW := float32(260)
	if compactDocked || compactSideChat {
		mePadX = 4
		meGap = 3
	}
	if compactDocked {
		meMaxW = 128
		if a.viewport.KeyboardOpen {
			meMaxW = 112
		}
	}
	activeOrchID, _ := a.activePaneOrchestration(blk, pv, sv)
	orchActive := activeOrchID != ""
	ultraActive := effEngine == agentsvc.EngineClaude && (strings.EqualFold(strings.TrimSpace(shownEffort), "ultrathink") || readPromptUltrathink(pv.draft) != "none")
	meBtn := ui.ButtonBase(c.Key("composer-model-effort-"+blk.ID)).
		Height(args.metaCtrlH).Padding(0, mePadX).Radius(6).Gap(meGap).MinWidth(workspaceControlSize(c, 0)).Shrink(1).AlignItems(ui.Center)
	if orchActive {
		combinedLabel = tx.SchedOrcCapsuleLabel()
	}
	meBtn.Label(combinedLabel).AccessSelected(pv.pickerUI.modelPickerOpen || orchActive)
	if sideChatRow {
		meBtn.Tooltip(combinedLabel)
	}
	if meBtn.Pressed() {
		meBtn.Background(p.Pressed)
		if !disableMotion {
			meBtn.Scale(0.98, 0.98)
		}
	} else if pv.pickerUI.modelPickerOpen {
		meBtn.Background(surf.RowSelected)
	} else if meBtn.Hovered() {
		meBtn.Background(surf.RowHover)
	} else if orchActive {
		meBtn.Background(p.Accent.Alpha(0.10)).Border(1, p.Accent.Alpha(0.30))
	} else if ultraActive {
		meBtn.Background(p.AccentContainer.Alpha(0.75)).Border(0.75, p.Accent.Alpha(0.38))
	}
	meBtn.Children(func() {
		if orchActive {
			agentPlanRunIcon.standardView(c, p.Accent).Shrink(0)
			ui.Text(c, tx.SchedOrcCapsuleLabel()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").MaxWidth(meMaxW).Shrink(1).MinWidth(0)
			chevronUpDown.standardView(c, tones.Tertiary).Shrink(0)
			return
		}
		iconCol := tones.Secondary
		if ultraActive {
			iconCol = p.Accent
		}
		if args.isFast && a.modelSupportsFastForEngine(metaSID, effEngine, effModel) {
			agentBoltIcon.standardView(c, p.Accent).Shrink(0)
		} else {
			engineBrandIcon(effEngine).drawView(c, 13, iconCol, 0, false).Shrink(0)
		}
		ui.Text(c, modelLabel).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").MaxWidth(meMaxW).Shrink(1).MinWidth(0)
		if effortLabel != "" && !compactSideChat {
			effCol := tones.Secondary
			if ultraActive {
				effCol = p.Accent
			}
			renderEffort := func() {
				ui.Text(c, "·").FontSize(12).TextColor(tones.Tertiary).SingleLine().Shrink(0)
				renderHD2DStaggeredText(c, "composer-effort-lbl-"+blk.ID, pv.prevRenderedEffort, effortLabel, pv.effortChangedAt, 12, 400, effCol, 0, disableMotion)
			}
			if sideChatRow {
				ui.Row(c.Key("composer-effort-group-" + blk.ID)).Gap(meGap).AlignItems(ui.Center).Shrink(0).Children(renderEffort)
			} else {
				renderEffort()
			}
		}
		chevronUpDown.standardView(c, tones.Tertiary).Shrink(0)
	})
	meBtn.OnClick(func() {
		a.touchHapticSelection(c)
		pv.pickerUI.modelPickerOpen = !pv.pickerUI.modelPickerOpen
		pv.pickerUI.modelListOpen = orchActive && pv.pickerUI.modelPickerOpen
		pv.pickerUI.modelPickerQuery = ""
		if pv.pickerUI.modelPickerOpen {
			if isPhoneWorkspace(c) {
				a.blurFocusedInputs(c)
			}
			if orchActive {
				pv.pickerUI.modelPickerScope = composerScopeOrchestration
				pv.pickerUI.modelPickerFavOnly = false
			}
			pv.pickerUI.modelPickerOpenedAt = c.Now()
			a.ensureModelCatalogsForServerAsync(metaSID)
		} else {
			pv.pickerUI.modelPickerOpenedAt = time.Time{}
		}
	})
	if !pv.pickerUI.modelPickerOpen {
		pv.pickerUI.modelPickerOpenedAt = time.Time{}
		if pv.pickerUI.modelListOpen {
			pv.pickerUI.modelListOpen = false
		}
		if pv.pickerUI.modelPickerQuery != "" {
			pv.pickerUI.modelPickerQuery = ""
		}
	}
	a.renderAgentModelEffortPopover(c, t, p, tones, tx, blk, pv, meBtn, effModel, shownEffort)
}

func (a *app) renderAgentBottomContextStrip(c *ui.Context, args agentBottomContextStripArgs) {
	t, p, tones, tx := args.t, args.p, args.tones, args.tx
	blk, pv, sv, proj, hasProj := args.blk, args.pv, args.sv, args.proj, args.hasProj
	effModel, shownEffort, effSandbox, sideChatWidth := args.effModel, args.shownEffort, args.effSandbox, args.sideChatWidth
	disableMotion := a.agentMotionDisabled(c)
	surf := a.agentSurfaces(t, p)
	isFast := a.agentPaneFastMode(pv)
	branch, isRepo := a.agentGitBranchForProject(proj)
	isSideChat := false
	if blk != nil && blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok {
			isSideChat = sess.IsHiddenChild()
		}
	}
	showFolderSelect := !isSideChat && (hasProj || len(a.agentUserProjects()) > 0 || a.hasRemoteHosts())
	sideChatRow := sideChatWidth > 0
	// Reserve room for the model name before showing secondary labels in the side pane.
	compactSideChat := sideChatRow && sideChatWidth < 390
	iconOnlyBranch := sideChatRow && sideChatWidth < 280

	metaChildren := func() {
		compactDocked := a.viewport.DockedComposer && a.viewport.IsCompact()
		metaCtrlH := a.composerMetaControlHeight(c)
		leftGap := float32(0)
		if compactDocked {
			leftGap = 2
		}
		leftMeta := ui.Row(c.Key("composer-meta-left-" + blk.ID)).GapX(leftGap).GapY(2).
			AlignItems(ui.Center).MinWidth(0).Shrink(1)
		if sideChatRow {
			leftMeta.Shrink(0)
		} else if !a.viewport.DockedComposer {
			leftMeta.Wrap()
		}
		leftMeta.Children(func() {
			if showFolderSelect {
				a.agentBottomProjectSelect(c.Key("composer-folder-"+blk.ID), t, p, tones, tx, &pv.projectPickerVal, proj)
			}
			if (isRepo && branch != "") || len(proj.TrackedRepos) >= 2 {
				if showFolderSelect && !compactDocked {
					ui.Text(c, "·").FontSize(12).TextColor(tones.Tertiary).SingleLine().Shrink(0)
				}
				canSwitchBranch := !isSideChat && !proj.IsCreation()
				if canSwitchBranch {
					availW := pv.tdLayout.chatPaneBounds.W
					if sideChatWidth > 0 {
						availW = sideChatWidth
					}
					a.renderComposerWorktreeControls(c, composerWorktreeControlsArgs{t: t, p: p, tones: tones, surf: surf, tx: tx, blk: blk, pv: pv, proj: proj, currentBranch: branch, metaCtrlH: metaCtrlH, compactDocked: compactDocked, sideChatRow: sideChatRow, iconOnlyBranch: iconOnlyBranch, availableWidth: availW})
				} else {
					branchMaxW := float32(150)
					branchPadX := float32(4)
					branchGap := float32(3)
					branchEl := ui.Row(c.Key("composer-branch-" + blk.ID)).Height(metaCtrlH).AlignItems(ui.Center).MinWidth(0).
						Label(branch).Tooltip(tx.AgentGitBranchTooltip(branch))
					if compactDocked || sideChatRow {
						branchMaxW = 62
						branchPadX = 3
						branchGap = 2
						branchEl.Shrink(0)
					} else {
						branchEl.Shrink(1)
					}
					branchEl.Padding(0, branchPadX).Radius(6).Gap(branchGap).Children(func() {
						agentBranchIcon.standardView(c, tones.Secondary).Shrink(0)
						if !iconOnlyBranch {
							ui.Text(c, branch).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…").MaxWidth(branchMaxW).MinWidth(0)
						}
					})
				}
			}
		})

		rightGap := float32(4)
		if compactDocked {
			rightGap = 2
		}
		rightMeta := ui.Row(c.Key("composer-meta-right-" + blk.ID)).GapX(rightGap).GapY(2).
			AlignItems(ui.Center).Justify(ui.End).MinWidth(0)
		if a.viewport.DockedComposer {
			rightMeta.Shrink(0)
		} else {
			rightMeta.Grow(1).Shrink(1)
			if !sideChatRow {
				rightMeta.Wrap()
			}
		}
		rightMeta.Children(func() {
			// Show the remembered model even before the daemon's model list
			// loads, instead of falling back to "Default Model".
			effEngine := a.effectivePaneEngine(blk, pv)
			metaSID := a.blockWorkspaceServerID(blk)
			if proj.ID != "" && (blk == nil || blk.SessionID == "" || metaSID == localServerID) {
				metaSID, _ = splitServerEntityID(proj.ID)
			}
			a.renderComposerModelEffortControl(c, composerModelEffortControlArgs{
				t: t, p: p, tones: tones, surf: surf, tx: tx,
				blk: blk, pv: pv, sv: sv, metaSID: metaSID,
				effEngine: effEngine, effModel: effModel, shownEffort: shownEffort,
				metaCtrlH: metaCtrlH, isFast: isFast,
				compactDocked: compactDocked, compactSide: compactSideChat,
				sideChatRow: sideChatRow, disableMotion: disableMotion,
			})

			sandbox := a.agentSandboxSelect(c.Key("composer-sandbox-"+blk.ID), t, p, tones, tx, agentSandboxSelectProps{
				ServerID:  metaSID,
				Engine:    effEngine,
				Cwd:       proj.RootPath,
				Selected:  &pv.pickerUI.sandboxOverride,
				Effective: effSandbox,
				IconOnly:  compactSideChat,
				OnSelect: func(string) {
					a.agentRememberComposerSelection(blk, pv)
				},
			})
			if !sideChatRow {
				sandbox.Shrink(1)
			}
			a.renderAgentContextRingControl(c, agentContextRingArgs{t: t, p: p, tones: tones, tx: tx, blk: blk, pv: pv, sv: sv, disableMotion: disableMotion})
			if a.viewport.KeyboardOpen || (!a.isDesktopPlatform() && pv.compFocus.composerFocused) {
				kbH := metaCtrlH
				kbW := kbH
				if a.viewport.DockedComposer && a.viewport.IsCompact() {
					kbW = max(float32(36), kbH)
				}
				hideKB := ui.ButtonBase(c.Key("composer-dismiss-kb-"+blk.ID)).
					Size(kbW, kbH).Radius(8).Center().Shrink(0).
					Label(tx.AgentHideKeyboard()).Tooltip(tx.AgentHideKeyboard())
				if hideKB.Pressed() {
					hideKB.Background(p.Pressed)
				} else if hideKB.Hovered() {
					hideKB.Background(surf.RowHover)
				} else if a.viewport.DockedComposer && a.viewport.IsCompact() {
					hideKB.Background(p.SurfaceSubtle)
				}
				hideKB.Children(func() {
					renderAgentDisclosureChevron(c, 12, 1, 90, tones.Secondary)
				})
				hideKB.OnClick(func() {
					a.blurFocusedInputs(c)
				})
			}
		})
	}
	if a.viewport.DockedComposer && a.viewport.IsCompact() {
		metaScrollSt := ui.Local(c.Root(), "composer-meta-scroll-st-"+blk.ID, func() ui.ScrollState { return ui.ScrollState{} })
		ms := ui.ScrollHorizontal(c.Key("composer-meta-scroll-"+blk.ID)).FillWidth().
			TrackScroll(metaScrollSt).ScrollbarAxes(false, false)
		applyHorizontalScrollFadeMask(ms, metaScrollSt)
		ms.Children(func() {
			ui.Row(c.Key("composer-meta-"+blk.ID)).MinWidthPercent(100).Padding(0, 2).Gap(6).
				Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(metaChildren)
		})
		return
	}
	metaRow := ui.Row(c.Key("composer-meta-"+blk.ID)).FillWidth().Padding(0, 2).GapX(6).GapY(2).
		Justify(ui.SpaceBetween).AlignItems(ui.Center).MinWidth(0)
	if !a.viewport.DockedComposer && !sideChatRow {
		metaRow.Wrap()
	}
	metaRow.Children(metaChildren)
}

type modelEffortPickerState struct {
	open           *bool
	listOpen       *bool
	query          *string
	scope          *string
	favOnly        *bool
	expanded       *bool
	openedAt       *time.Time
	stageChangedAt *time.Time
	effortSlider   *agentEffortSliderState
}

type modelEffortPickerProps struct {
	keyID                    string
	attachFrom               ui.Anchor
	attachTo                 ui.Anchor
	serverID                 string
	engine                   string
	canSwitchEngine          bool
	model                    string
	shownEffort              string
	promptUltrathink         string
	fastMode                 bool
	hasOverride              bool
	state                    modelEffortPickerState
	extraAgents              []composerAgentSpec
	orchestrations           []composerModelRowItem
	activeOrchestrationID    string
	onConfigureOrchestration func()
	agentModelsFn            func(engine string) []composerModelRowItem
	effortOptionsFn          func(engine, model string) []selectOption
	recEffortFn              func(engine, model string) string
	supportsFastFn           func(engine, model string) bool
	modelDisplayFn           func(engine, model string) string
	onSelectModel            func(engine, model string, closePopover bool)
	onSelectEffort           func(effort string)
	onToggleFast             func(nextFast bool)
	contextWindow            string
	alwaysThinking           *bool
	ultracode                bool
	providerInstanceID       string
	onToggleContextWindow    func(next string)
	onToggleAlwaysThinking   func(next *bool)
	onToggleUltracode        func(next bool)
	onSelectProviderInstance func(instID string)
	onReset                  func()
}

func (a *app) renderAgentModelEffortPopover(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, anchor ui.Element, effModel, shownEffort string,
) {
	effEngine := a.effectivePaneEngine(blk, pv)
	canSwitchEngine := a.canSwitchPaneEngine(blk)
	popSID := a.blockWorkspaceServerID(blk)
	if proj, ok := a.agentPaneProject(blk); ok && proj.ID != "" && (blk == nil || blk.SessionID == "" || popSID == localServerID) {
		popSID, _ = splitServerEntityID(proj.ID)
	}
	var sv *agentSessionView
	if blk != nil && blk.SessionID != "" {
		sv = a.agent.sessions[blk.SessionID]
	}
	activeOrchID, _ := a.activePaneOrchestration(blk, pv, sv)
	ctxWin, alwaysThink, ultra, provInstID := a.agentResolvePaneClaudeExtras(blk, pv)
	promptUltrathink := ""
	if effEngine == agentsvc.EngineClaude {
		promptUltrathink = readPromptUltrathink(pv.draft)
	}

	a.renderModelEffortPopoverCore(c, t, p, tones, tx, anchor, modelEffortPickerProps{
		keyID:                 blk.ID,
		attachFrom:            ui.AnchorTopEnd,
		attachTo:              ui.AnchorBottomEnd,
		serverID:              popSID,
		engine:                effEngine,
		canSwitchEngine:       canSwitchEngine,
		model:                 effModel,
		shownEffort:           shownEffort,
		promptUltrathink:      promptUltrathink,
		fastMode:              a.agentPaneFastMode(pv),
		contextWindow:         ctxWin,
		alwaysThinking:        alwaysThink,
		ultracode:             ultra,
		providerInstanceID:    provInstID,
		hasOverride:           pv.pickerUI.engineOverride != "" || pv.pickerUI.modelOverride != "" || pv.pickerUI.effortOverride != "" || pv.pickerUI.contextWindowOverride != "" || pv.alwaysThinkingOverride != nil || pv.ultracodeOverride != nil || pv.providerInstanceOverride != "",
		orchestrations:        a.availableComposerOrchestrations(tx),
		activeOrchestrationID: activeOrchID,
		onConfigureOrchestration: func() {
			a.openDeviceSettingsForHost(popSID, "integrations")
		},
		state: modelEffortPickerState{
			open:           &pv.pickerUI.modelPickerOpen,
			listOpen:       &pv.pickerUI.modelListOpen,
			query:          &pv.pickerUI.modelPickerQuery,
			scope:          &pv.pickerUI.modelPickerScope,
			favOnly:        &pv.pickerUI.modelPickerFavOnly,
			expanded:       &pv.pickerUI.modelPickerExpanded,
			openedAt:       &pv.pickerUI.modelPickerOpenedAt,
			stageChangedAt: &pv.pickerUI.modelPickerStageChangedAt,
			effortSlider:   &pv.effortSlider,
		},
		onSelectModel: func(engine, model string, closePopover bool) {
			a.selectComposerEngineAndModel(tx, blk, pv, popSID, engine, model, closePopover)
		},
		onSelectEffort: func(val string) {
			pv.pickerUI.effortOverride = val
			a.agentRememberComposerSelection(blk, pv)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		onToggleFast: func(nextFast bool) {
			a.agentSetPaneFastMode(pv, nextFast)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		onToggleContextWindow: func(next string) {
			pv.pickerUI.contextWindowOverride = next
			a.agentRememberComposerSelection(blk, pv)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		onToggleAlwaysThinking: func(next *bool) {
			pv.alwaysThinkingOverride = next
			a.agentRememberComposerSelection(blk, pv)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		onToggleUltracode: func(next bool) {
			v := next
			pv.ultracodeOverride = &v
			a.agentRememberComposerSelection(blk, pv)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		onSelectProviderInstance: func(instID string) {
			pv.providerInstanceOverride = instID
			a.agentRememberComposerSelection(blk, pv)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		onReset: func() {
			pv.pickerUI.engineOverride = ""
			pv.pickerUI.modelOverride = ""
			pv.pickerUI.effortOverride = ""
			pv.pickerUI.contextWindowOverride = ""
			pv.alwaysThinkingOverride = nil
			pv.ultracodeOverride = nil
			pv.providerInstanceOverride = ""
			a.agentRememberComposerSelection(blk, pv)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
	})
}

func isPromptWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

// readPromptUltrathink reports whether prompt activates Claude Ultrathink via a
// leading keyword ("prefix"), an in-body keyword ("body"), or not at all ("none").
func readPromptUltrathink(prompt string) string {
	const kw = "ultrathink"
	lower := strings.ToLower(prompt)
	searchFrom := 0
	sawPrefix := false
	for {
		rel := strings.Index(lower[searchFrom:], kw)
		if rel < 0 {
			break
		}
		start := searchFrom + rel
		end := start + len(kw)
		searchFrom = end
		if start > 0 && isPromptWordByte(lower[start-1]) {
			continue
		}
		if end < len(lower) && isPromptWordByte(lower[end]) {
			continue
		}
		if !sawPrefix && strings.TrimSpace(prompt[:start]) == "" {
			sawPrefix = true
			continue
		}
		return "body"
	}
	if sawPrefix {
		return "prefix"
	}
	return "none"
}
