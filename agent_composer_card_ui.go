package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/client/voice"
	"kong/internal/pixelart"
	voiceui "kong/internal/ui/chat/voice"
	worktreeui "kong/internal/ui/chat/worktree"
	"kong/internal/ui/kit"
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
		if a.voice().IsDictating(blk.ID) {
			a.voice().RenderMobileDictationToolbar(c, voiceui.ToolbarArgs{Theme: t, Palette: p, Surf: surf, Tones: kit.AgentTones(tones), Tx: tx, BlockID: blk.ID, BarHeight: fc.barHeight, DisableMotion: fc.disableMotion})
			return
		}
		if a.voice().VoiceIsRecording(blk.ID) {
			a.renderAgentVoiceRecordingBar(c, agentComposerDeckArgs{p: p, surf: surf, tones: tones, tx: tx, blk: blk, barHeight: fc.barHeight, disableMotion: fc.disableMotion})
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
					kit.UnzoomIcon.StandardView(c, expCol)
				} else {
					kit.ZoomIcon.StandardView(c, expCol)
				}
			})
			expBtn.OnClick(func() {
				a.wsCtrl().TouchHapticSelection(c)
				pv.compFocus.composerExpanded = !pv.compFocus.composerExpanded
				if pv.compFocus.composerExpanded {
					if qst := a.getAgentQueueDeckState(blk.ID, false); qst != nil {
						qst.mobileExpanded = false
					}
				}
			})
		}

		if voice.Supported() || a.voice().DictationSupported() {
			voiceLbl := tx.AgentVoiceRecord()
			if !a.wsCtrl().IsDesktopPlatform() {
				voiceLbl = a.voice().MobileVoiceLabel(tx)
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
				agentMicIcon.StandardView(c, tones.Secondary)
			})
			voiceBtn.OnClick(func() {
				if !a.wsCtrl().IsDesktopPlatform() {
					a.wsCtrl().TouchHapticSelection(c)
					a.voice().ToggleMobileVoice(blk.ID)
				} else {
					a.voice().ToggleVoiceRecord(blk.ID)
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
				kit.RenderDisclosureChevron(c, 12, 1, 90, tones.Secondary)
			})
			hideKB.OnClick(func() {
				a.wsCtrl().TouchHapticLight(c)
				a.wsCtrl().BlurFocusedInputs(c)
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
	voiceDictating := a.voice().IsDictating(blk.ID)
	voiceLocked := a.voice().BlocksSubmission(blk.ID)
	inputRowGap := float32(6)
	if fc.vpFlags.compactCapsuleInline {
		inputRowGap = 2
	}
	inputRow := ui.Row(c.Key("composer-input-row-" + blk.ID)).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(inputRowGap)
	inputRow.Children(func() {
		if fc.vpFlags.compactCapsuleInline && voiceDictating {
			a.voice().RenderMobileDictationToolbar(c, voiceui.ToolbarArgs{Theme: t, Palette: p, Surf: surf, Tones: kit.AgentTones(tones), Tx: tx, BlockID: blk.ID, BarHeight: compactBtnSize, DisableMotion: fc.disableMotion})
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
			chips := a.renderAgentComposerCitations(c, inSlot, in, agentComposerDeckArgs{t: t, p: p, tx: tx, blk: blk, pv: pv})
			citationDraft := pv.draft
			in.OnPaste(a.handleAgentComposerPaste(c, blk))
			a.configureComposerTextAreaSizing(c, fc, inSlot, in)

			if fc.vpFlags.compactCapsuleInline && pv.draft == "" {
				phSize := min(a.contentFontSize(), float32(15))
				compactPh := fc.placeholderText
				if fc.offeredSuggestion == "" {
					compactPh = tx.AgentComposerCompactPlaceholder()
				}
				ui.Row(c.Key("composer-compact-ph-" + blk.ID)).Absolute().Fill().
					AlignItems(ui.Center).IgnoreInput(true).Children(func() {
					ui.Text(c, compactPh).FontSize(phSize).TextColor(tones.Tertiary).
						SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				})
			}

			a.applyComposerPointerAndFocusGlow(c, fc, inputBody, card, in)

			if !voiceLocked {
				trig, trigItems = a.syncAgentComposerTrigger(in, agentComposerTriggerArgs{
					blk: blk, pv: pv, proj: fc.proj, hasProj: fc.hasProj,
					effModel: fc.effModel, shownEffort: fc.shownEffort, tx: tx, local: fc.local,
				})
				popupOpen = trig.kind != ""
				a.renderAgentComposerSkillPreview(c, in, inSlot, agentComposerSkillPreviewArgs{t: t, p: p, tones: tones, tx: tx, blk: blk, pv: pv, proj: fc.proj, hasProj: fc.hasProj, popupOpen: popupOpen, local: fc.local})
			}

			in.OnTextKey(func(k ui.TextKey) bool {
				if len(chips) > 0 && handleComposerCitationKey(k, citationDraft, chips) {
					return true
				}
				return a.handleComposerTextKey(c, fc, k, popupOpen, trig, trigItems)
			})
		})

		if fc.vpFlags.compactCapsuleInline {
			if voice.Supported() || a.voice().DictationSupported() {
				voiceLbl := tx.AgentVoiceRecord()
				if !a.wsCtrl().IsDesktopPlatform() {
					voiceLbl = a.voice().MobileVoiceLabel(tx)
				}
				voiceBtn := ui.ButtonBase(c.Key("voice-btn-"+blk.ID)).
					Size(compactBtnSize, compactBtnSize).Radius(compactBtnSize / 2).Center().Shrink(0).
					Label(voiceLbl).Tooltip(voiceLbl)
				if voiceBtn.Pressed() {
					voiceBtn.Background(p.Pressed)
				}
				kit.ApplyTouchPressScale(c, voiceBtn, 0.92, fc.disableMotion)
				voiceBtn.Children(func() {
					agentMicIcon.StandardView(c, tones.Secondary)
				})
				voiceBtn.OnClick(func() {
					a.wsCtrl().TouchHapticSelection(c)
					if !a.wsCtrl().IsDesktopPlatform() {
						a.voice().ToggleMobileVoice(blk.ID)
					} else {
						a.voice().ToggleVoiceRecord(blk.ID)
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
	touchTargets := kit.UsesTouchControls(c)
	shortKB := a.viewport.DockedComposer && a.viewport.IsShort() && a.viewport.KeyboardOpen
	compactKB := a.viewport.DockedComposer && a.viewport.IsCompact() && a.viewport.KeyboardOpen
	barHeight := kit.WorkspaceControlSize(c, 30)
	iconTarget := kit.WorkspaceControlSize(c, 28)
	if shortKB {
		barHeight, iconTarget = 32, 34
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
		fireWithMode(text, !a.gwMgr().DefaultFollowUpSteer())
	}
	hasPendingReq := sv != nil && len(sv.PendingRequests) > 0
	if !isDraft && !hasPendingReq && !a.agent.paletteNav.PaletteOpen && !c.FocusTakesText() &&
		blk != nil && sv != nil && len(sv.Sched.QueuedTurns) > 0 {
		if win := a.wsCtrl().EnsureLayout().ActiveWindow(); win != nil && win.FocusedBlockID == blk.ID {
			steerFirst := func() { a.agentSteerFirstQueuedTurn(blk.ID) }
			c.OnWindowShortcut(ui.Cmd, ui.KeyEnter, steerFirst)
			if ui.Cmd != ui.Super {
				c.OnWindowShortcut(ui.Super, ui.KeyEnter, steerFirst)
			}
		}
	}
	groupGap := float32(7)
	if a.viewport.DockedComposer && (a.viewport.KeyboardOpen || a.viewport.IsCompactOrShort()) {
		groupGap = 4
	}
	group := ui.Column(c.Key("composer-group-" + blk.ID)).FillWidth().Gap(groupGap).MinWidth(0)
	if sv != nil && len(sv.PendingRequests) > 0 {
		group.Draw(func(_ *ui.Painter, r ui.Rect) {
			if st := getAgentDeckUIState(a, blk.ID, false); st != nil {
				if d := st.dockedCardBounds; d.W > 0 && d.H > 0 {
					minX := min(r.X, d.X)
					minY := min(r.Y, d.Y)
					maxX := max(r.X+r.W, d.X+d.W)
					maxY := max(r.Y+r.H, d.Y+d.H)
					r = ui.Rect{X: minX, Y: minY, W: maxX - minX, H: maxY - minY}
				}
				st.lastGroupBounds = r
			}
		})
	}
	a.approvals().DrawSparkBurst(c, t, p, blk.ID, group, disableMotion)
	effEngine := a.effectivePaneEngine(blk, pv)
	effSID := a.blockWorkspaceServerID(blk)
	if proj.ID != "" && (blk == nil || blk.SessionID == "" || effSID == localServerID) {
		effSID, _ = splitServerEntityID(proj.ID)
	}
	effCaps := a.settingsCtrl().ProviderCapabilitiesForServer(effSID, effEngine)
	ultraPromptMode := "none"
	ultraActive := false
	if effCaps.SupportsPromptUltrathink {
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
			trig, trigItems = a.renderAgentUnifiedComposerCardContents(c, fc, card, fileDragOver)
		})

		a.renderAgentComposerTriggerPopup(c, card, agentComposerTriggerPopupArgs{t: t, p: p, tones: tones, tx: tx, blk: blk, pv: pv, proj: proj, effModel: effModel, shownEffort: shownEffort, effSandbox: effSandbox, local: fc.local, trig: trig, items: trigItems})
		if !isDraft && blk != nil && blk.SessionID != "" {
			if sess, ok := a.agentFindSession(blk.SessionID); ok && a.settingsCtrl().SupportsNativeReviewForServer(effSID, sess.EffectiveEngine()) {
				a.renderAgentReviewPopover(c, agentComposerDeckArgs{
					t: t, p: p, tones: tones, m: kit.Metrics(a.density == 1), tx: tx, pv: pv, sess: sess,
				}, card)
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
		a.renderAgentCitationCommentEditor(c, agentComposerDeckArgs{
			t: t, p: p, tones: tones, tx: tx, blk: blk, pv: pv,
		}, group, fireSend)
		a.syncComposerDraftForPane(blk, pv)
	})
}

type composerModelEffortControlArgs struct {
	t             *ui.Theme
	p             kit.Palette
	tones         agentTones
	surf          kit.AgentSurfaceSpec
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
		for _, opt := range a.settingsCtrl().ModelSelectOptionsForEngine(tx, metaSID, effEngine) {
			if opt.Value == effModel {
				modelLabel = opt.Label
				break
			}
		}
	} else if !a.settingsCtrl().ProviderCapabilitiesForServer(metaSID, effEngine).SupportsDeveloperInstructions {
		if defMod, ok := a.settingsCtrl().ModelOptionForEngine(metaSID, effEngine, ""); ok && strings.TrimSpace(defMod.DisplayName) != "" {
			modelLabel = strings.TrimSpace(defMod.DisplayName)
		}
	}
	effortLabel := kit.AgentEffortLabel(tx, shownEffort)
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
	ultraActive := a.settingsCtrl().ProviderCapabilitiesForServer(metaSID, effEngine).SupportsPromptUltrathink && (strings.EqualFold(strings.TrimSpace(shownEffort), "ultrathink") || readPromptUltrathink(pv.draft) != "none")
	meBtn := ui.ButtonBase(c.Key("composer-model-effort-"+blk.ID)).
		Height(args.metaCtrlH).Padding(0, mePadX).Radius(6).Gap(meGap).MinWidth(kit.WorkspaceControlSize(c, 0)).Shrink(1).AlignItems(ui.Center)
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
			kit.AgentPlanRunIcon.StandardView(c, p.Accent).Shrink(0)
			ui.Text(c, tx.SchedOrcCapsuleLabel()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").MaxWidth(meMaxW).Shrink(1).MinWidth(0)
			kit.ChevronUpDown.StandardView(c, tones.Tertiary).Shrink(0)
			return
		}
		iconCol := tones.Secondary
		if ultraActive {
			iconCol = p.Accent
		}
		if args.isFast && a.settingsCtrl().ModelSupportsFastForEngine(metaSID, effEngine, effModel) {
			kit.AgentBoltIcon.StandardView(c, p.Accent).Shrink(0)
		} else {
			kit.EngineBrandIcon(effEngine).DrawView(c, 13, iconCol, 0, false).Shrink(0)
		}
		ui.Text(c, modelLabel).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").MaxWidth(meMaxW).Shrink(1).MinWidth(0)
		if effortLabel != "" && !compactSideChat {
			effCol := tones.Secondary
			if ultraActive {
				effCol = p.Accent
			}
			renderEffort := func() {
				ui.Text(c, "·").FontSize(12).TextColor(tones.Tertiary).SingleLine().Shrink(0)
				kit.RenderHD2DStaggeredText(c, pixelart.StaggeredTextSpec{Key: "composer-effort-lbl-" + blk.ID, PrevText: pv.prevRenderedEffort, Text: effortLabel, ChangedAt: pv.effortChangedAt, FontSize: 12, Weight: 400, Color: effCol, DisableMotion: disableMotion})
			}
			if sideChatRow {
				ui.Row(c.Key("composer-effort-group-" + blk.ID)).Gap(meGap).AlignItems(ui.Center).Shrink(0).Children(renderEffort)
			} else {
				renderEffort()
			}
		}
		kit.ChevronUpDown.StandardView(c, tones.Tertiary).Shrink(0)
	})
	meBtn.OnClick(func() {
		a.wsCtrl().TouchHapticSelection(c)
		pv.pickerUI.modelPickerOpen = !pv.pickerUI.modelPickerOpen
		pv.pickerUI.modelListOpen = orchActive && pv.pickerUI.modelPickerOpen
		pv.pickerUI.modelPickerQuery = ""
		if pv.pickerUI.modelPickerOpen {
			if kit.IsPhoneWorkspace(c) {
				a.wsCtrl().BlurFocusedInputs(c)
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
	a.renderAgentModelEffortPopover(c, meBtn, agentComposerDeckArgs{t: t, p: p, tones: tones, tx: tx, blk: blk, pv: pv, effModel: effModel, shownEffort: shownEffort})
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
	showFolderSelect := !isSideChat && (hasProj || len(a.agentUserProjects()) > 0 || a.gwMgr().HasRemoteHosts())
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
					availW := pv.tdLayout.ChatPaneBounds.W
					if sideChatWidth > 0 {
						availW = sideChatWidth
					}
					a.worktreeUI().RenderComposerControls(c, worktreeui.ControlsArgs{
						Theme: t, Palette: p, Tones: kit.AgentTones(tones), Surface: surf, Tx: tx,
						BlockID: blk.ID, SessionID: blk.SessionID, Picker: &pv.wtPicker,
						Project: proj, CurrentBranch: branch, MetaCtrlH: metaCtrlH,
						AvailableWidth: availW, CompactDocked: compactDocked,
						SideChatRow: sideChatRow, IconOnlyBranch: iconOnlyBranch,
					})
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
						kit.AgentBranchIcon.StandardView(c, tones.Secondary).Shrink(0)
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
			if a.viewport.KeyboardOpen || (!a.wsCtrl().IsDesktopPlatform() && pv.compFocus.composerFocused) {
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
					kit.RenderDisclosureChevron(c, 12, 1, 90, tones.Secondary)
				})
				hideKB.OnClick(func() {
					a.wsCtrl().BlurFocusedInputs(c)
				})
			}
		})
	}
	if a.viewport.DockedComposer && a.viewport.IsCompact() {
		metaScrollSt := ui.Local(c.Root(), "composer-meta-scroll-st-"+blk.ID, func() ui.ScrollState { return ui.ScrollState{} })
		ms := ui.ScrollHorizontal(c.Key("composer-meta-scroll-"+blk.ID)).FillWidth().
			TrackScroll(metaScrollSt).ScrollbarAxes(false, false)
		kit.ApplyHorizontalScrollFadeMask(ms, metaScrollSt)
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
	effortOptionsFn          func(engine, model string) []kit.SelectOption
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

func (a *app) renderAgentModelEffortPopover(c *ui.Context, anchor ui.Element, args agentComposerDeckArgs) {
	t, p, tones, tx, blk, pv, effModel, shownEffort :=
		args.t, args.p, args.tones, args.tx, args.blk, args.pv, args.effModel, args.shownEffort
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
	if a.settingsCtrl().ProviderCapabilitiesForServer(popSID, effEngine).SupportsPromptUltrathink {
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
			a.settingsCtrl().OpenDeviceSettingsForHost(popSID, "integrations")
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
