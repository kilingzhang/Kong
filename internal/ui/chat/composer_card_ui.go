package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/client/gateway"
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

func (a *Controller) renderComposerToolbarRow(c *ui.Context, fc *composerRenderCtx, popupOpen bool) {
	t, p, tones, surf, tx, blk, pv := fc.T, fc.P, fc.Tones, fc.Surf, fc.Tx, fc.Blk, fc.Pv
	barOpacity := float32(1)
	barShownH := fc.barHeight
	if !fc.isDraft && a.Host.Viewport().DockedComposer && a.Host.Viewport().IsCompactOrShort() && fc.composerMorph < 0.999 {
		barShownH = max(1, fc.barHeight*fc.composerMorph)
		barOpacity = max(float32(0), min(float32(1), (fc.composerMorph-0.35)/0.65))
	}
	barRow := ui.Row(c.Key("composer-bar-" + blk.ID)).FillWidth().Height(barShownH).Shrink(0).Gap(6).
		AlignItems(ui.Center).MinWidth(0).Clip()
	if barOpacity < 0.999 {
		barRow.Opacity(barOpacity)
	}
	barRow.Children(func() {
		if a.Host.Voice().IsDictating(blk.ID) {
			a.Host.Voice().RenderMobileDictationToolbar(c, voiceui.ToolbarArgs{Theme: t, Palette: p, Surf: surf, Tones: kit.AgentTones(tones), Tx: tx, BlockID: blk.ID, BarHeight: fc.barHeight, DisableMotion: fc.DisableMotion})
			return
		}
		if a.Host.Voice().VoiceIsRecording(blk.ID) {
			a.renderAgentVoiceRecordingBar(c, AgentComposerDeckArgs{P: p, Surf: surf, Tones: tones, Tx: tx, Blk: blk, barHeight: fc.barHeight, DisableMotion: fc.DisableMotion})
			return
		}

		a.renderComposerTouchPlusButton(c, fc, fc.iconTarget)
		a.renderComposerAttachButton(c, fc, fc.iconTarget)

		showExpandToggle := !fc.isDraft && a.Host.Viewport().DockedComposer && a.Host.Viewport().IsCompactOrShort() &&
			(pv.CompFocus.ComposerExpanded || strings.Count(pv.Draft, "\n") >= 2 || utf8.RuneCountInString(pv.Draft) >= 72)
		if showExpandToggle {
			expLabel := tx.AgentComposerExpandInput()
			if pv.CompFocus.ComposerExpanded {
				expLabel = tx.AgentComposerCollapseInput()
			}
			expBtn := ui.ButtonBase(c.Key("composer-expand-"+blk.ID)).
				Size(fc.iconTarget, fc.iconTarget).Radius(7).Center().Shrink(0).
				Label(expLabel).Tooltip(expLabel)
			expBtn.KeepFocus()
			if expBtn.Pressed() {
				expBtn.Background(p.Pressed)
			} else if pv.CompFocus.ComposerExpanded {
				expBtn.Background(p.Accent.Alpha(0.14))
			} else if expBtn.Hovered() {
				expBtn.Background(surf.RowHover)
			}
			expCol := tones.Secondary
			if pv.CompFocus.ComposerExpanded {
				expCol = p.Accent
			}
			expBtn.Children(func() {
				if pv.CompFocus.ComposerExpanded {
					kit.UnzoomIcon.StandardView(c, expCol)
				} else {
					kit.ZoomIcon.StandardView(c, expCol)
				}
			})
			kit.BindTouchClick(c, expBtn, func() {
				a.Host.TouchHapticSelection(c)
				pv.CompFocus.ComposerExpanded = !pv.CompFocus.ComposerExpanded
				if pv.CompFocus.ComposerExpanded {
					if qst := a.getAgentQueueDeckState(blk.ID, false); qst != nil {
						qst.mobileExpanded = false
					}
				}
			})
		}

		if voice.Supported() || a.Host.Voice().DictationSupported() {
			voiceLbl := tx.AgentVoiceRecord()
			if !a.Host.IsDesktopPlatform() {
				voiceLbl = a.Host.Voice().MobileVoiceLabel(tx)
			}
			voiceBtn := ui.ButtonBase(c.Key("voice-btn-"+blk.ID)).
				Size(fc.iconTarget, fc.iconTarget).Radius(7).Center().Shrink(0).
				Label(voiceLbl).Tooltip(voiceLbl)
			if voiceBtn.Pressed() {
				voiceBtn.Background(p.Pressed)
				if !fc.DisableMotion && !kit.UsesTouchControls(c) {
					voiceBtn.Scale(0.96, 0.96)
				}
			} else if voiceBtn.Hovered() {
				voiceBtn.Background(surf.RowHover)
			}
			voiceBtn.Children(func() {
				kit.MicIcon.StandardView(c, tones.Secondary)
			})
			kit.BindTouchClick(c, voiceBtn, func() {
				if !a.Host.IsDesktopPlatform() {
					a.Host.TouchHapticSelection(c)
					a.Host.Voice().ToggleMobileVoice(blk.ID)
				} else {
					a.Host.Voice().ToggleVoiceRecord(blk.ID)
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
			kit.BindTouchClick(c, hideKB, func() {
				a.Host.TouchHapticLight(c)
				a.Host.BlurFocusedInputs(c)
			})
		}

		a.renderComposerPrimaryAction(c, fc, fc.barHeight, true, popupOpen)
	})
}

func (a *Controller) renderComposerInputRow(
	c *ui.Context, fc *composerRenderCtx, inputBody, card ui.Element,
) (bool, AgentComposerTrigger, []AgentComposerPopupItem) {
	t, p, tones, surf, tx, blk, pv := fc.T, fc.P, fc.Tones, fc.Surf, fc.Tx, fc.Blk, fc.Pv
	compactBtnSize := fc.compactBtnSize
	var popupOpen bool
	var trig AgentComposerTrigger
	var trigItems []AgentComposerPopupItem
	voiceDictating := a.Host.Voice().IsDictating(blk.ID)
	voiceLocked := a.Host.Voice().BlocksSubmission(blk.ID)
	inputRowGap := float32(6)
	if fc.vpFlags.compactCapsuleInline {
		inputRowGap = 2
	}
	inputRow := ui.Row(c.Key("composer-input-row-" + blk.ID)).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(inputRowGap)
	if a.Host.UseTouchUI(c) {
		inputRow.OnClick(func() {
			pv.CompFocus.composerPtrSettled = true
			pv.CompFocus.ComposerHandle.Focus(c)
		})
	}
	inputRow.Children(func() {
		if fc.vpFlags.compactCapsuleInline && voiceDictating {
			a.Host.Voice().RenderMobileDictationToolbar(c, voiceui.ToolbarArgs{Theme: t, Palette: p, Surf: surf, Tones: kit.AgentTones(tones), Tx: tx, BlockID: blk.ID, BarHeight: compactBtnSize, DisableMotion: fc.DisableMotion})
			return
		}
		if fc.vpFlags.compactCapsuleInline {
			a.renderComposerAttachButton(c, fc, compactBtnSize)
		}
		if r := pv.TriggerUI.PendingTextReplace; r != nil && r.HasPre && pv.Draft == r.PostText {
			pv.Draft = r.PreText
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
			in := ui.TextAreaBase(c.Key("composer-in-"+blk.ID), &pv.Draft).
				Bind(&pv.CompFocus.ComposerHandle).
				FocusBind(&pv.CompFocus.ComposerFocused, true).
				ReadOnly(voiceLocked).
				Grow(1).MinWidth(0).
				FontSize(a.Host.ContentFontSize()).TextColor(p.Text).
				Placeholder(inPlaceholder).PlaceholderColor(tones.Tertiary).
				Label(fc.basePlaceholder)
			if r := pv.TriggerUI.PendingTextReplace; r != nil {
				pv.TriggerUI.PendingTextReplace = nil
				in.ReplaceText(r.Start, r.End, r.Text)
				fc.offeredSuggestion = a.agentOfferedPromptSuggestion(blk, pv, fc.Sv, fc.Running, fc.isDraft)
			}
			if !voiceLocked && (in.Focused() || pv.TriggerUI.ComposerSelTracked) {
				anchor, caret := in.TextAnchorCaret()
				start := min(anchor, caret)
				end := max(anchor, caret)
				nRunes := utf8.RuneCountInString(pv.Draft)
				pv.TriggerUI.ComposerSelStart = max(0, min(start, nRunes))
				pv.TriggerUI.ComposerSelEnd = max(pv.TriggerUI.ComposerSelStart, min(end, nRunes))
				if in.Focused() {
					pv.TriggerUI.ComposerSelTracked = true
				}
			}
			if fc.vpFlags.sessionDropped {
				_, caret := in.TextAnchorCaret()
				insertAgentSessionReference(in, pv.Draft, caret, fc.ref)
				pv.CompFocus.ComposerHandle.Focus(c)
			}
			chips := a.renderAgentComposerCitations(c, inSlot, in, AgentComposerDeckArgs{T: t, P: p, Tx: tx, Blk: blk, Pv: pv})
			citationDraft := pv.Draft
			in.OnPaste(a.handleAgentComposerPaste(c, blk))
			a.configureComposerTextAreaSizing(c, fc, inSlot, in)

			if fc.vpFlags.compactCapsuleInline && pv.Draft == "" {
				phSize := min(a.Host.ContentFontSize(), float32(15))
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
				trig, trigItems = a.syncAgentComposerTrigger(in, AgentComposerTriggerArgs{
					Blk: blk, Pv: pv, Proj: fc.Proj, HasProj: fc.HasProj,
					EffModel: fc.EffModel, ShownEffort: fc.ShownEffort, Tx: tx, local: fc.local,
				})
				popupOpen = trig.Kind != ""
				a.renderAgentComposerSkillPreview(c, in, inSlot, agentComposerSkillPreviewArgs{T: t, P: p, Tones: tones, Tx: tx, Blk: blk, Pv: pv, Proj: fc.Proj, HasProj: fc.HasProj, popupOpen: popupOpen, local: fc.local})
			}

			in.OnTextKey(func(k ui.TextKey) bool {
				if len(chips) > 0 && handleComposerCitationKey(k, citationDraft, chips) {
					return true
				}
				return a.handleComposerTextKey(c, fc, k, popupOpen, trig, trigItems)
			})
		})

		if fc.vpFlags.compactCapsuleInline {
			if voice.Supported() || a.Host.Voice().DictationSupported() {
				voiceLbl := tx.AgentVoiceRecord()
				if !a.Host.IsDesktopPlatform() {
					voiceLbl = a.Host.Voice().MobileVoiceLabel(tx)
				}
				voiceBtn := ui.ButtonBase(c.Key("voice-btn-"+blk.ID)).
					Size(compactBtnSize, compactBtnSize).Radius(compactBtnSize / 2).Center().Shrink(0).
					Label(voiceLbl).Tooltip(voiceLbl)
				if voiceBtn.Pressed() {
					voiceBtn.Background(p.Pressed)
				}
				kit.ApplyTouchPressScale(c, voiceBtn, 0.92, fc.DisableMotion)
				voiceBtn.Children(func() {
					kit.MicIcon.StandardView(c, tones.Secondary)
				})
				kit.BindTouchClick(c, voiceBtn, func() {
					a.Host.TouchHapticSelection(c)
					if !a.Host.IsDesktopPlatform() {
						a.Host.Voice().ToggleMobileVoice(blk.ID)
					} else {
						a.Host.Voice().ToggleVoiceRecord(blk.ID)
					}
				})
			}
			a.renderComposerPrimaryAction(c, fc, compactBtnSize, false, popupOpen)
		}
	})
	return popupOpen, trig, trigItems
}

func (a *Controller) RenderAgentUnifiedComposer(c *ui.Context, args AgentUnifiedComposerArgs) {
	t, p, tones, tx := args.T, args.P, args.Tones, args.Tx
	blk, pv, proj, hasProj := args.Blk, args.Pv, args.Proj, args.HasProj
	effModel, shownEffort, effSandbox := args.EffModel, args.ShownEffort, args.effSandbox
	running, isDraft := args.Running, args.IsDraft
	onSubmit, onInterrupt := args.OnSubmit, args.onInterrupt
	disableMotion := a.Host.AgentMotionDisabled(c)
	touchTargets := kit.UsesTouchControls(c)
	shortKB := a.Host.Viewport().DockedComposer && a.Host.Viewport().IsShort() && a.Host.Viewport().KeyboardOpen
	compactKB := a.Host.Viewport().DockedComposer && a.Host.Viewport().IsCompact() && a.Host.Viewport().KeyboardOpen
	barHeight := kit.WorkspaceControlSize(c, 30)
	iconTarget := kit.WorkspaceControlSize(c, 28)
	if shortKB {
		barHeight, iconTarget = 32, 34
	} else if compactKB {
		barHeight, iconTarget = 40, 40
	}
	if !pv.CompFocus.ComposerFocused && strings.TrimSpace(pv.Draft) == "" {
		pv.CompFocus.ComposerExpanded = false
	}
	_, winH := c.Size()
	availAboveKB := max(float32(0), winH-a.Host.Viewport().SafeTop-a.Host.Viewport().SafeBottom-44)
	surf := a.Host.AgentSurfaces(t, p)
	var sv *SessionView
	if blk != nil && blk.SessionID != "" {
		sv = a.State.Sessions[blk.SessionID]
	}
	fireSend := func(text string) {
		if !disableMotion {
			pv.LastSendAt = c.Now()
		} else {
			pv.LastSendAt = time.Time{}
		}
		onSubmit(text)
	}
	fireWithMode := func(text string, steerNow bool) {
		if !disableMotion {
			pv.LastSendAt = c.Now()
		} else {
			pv.LastSendAt = time.Time{}
		}
		a.AgentSubmitOrSteerMode(blk.ID, AgentPrepareSubmitText(pv, text), steerNow)
	}
	fireAlternate := func(text string) {
		fireWithMode(text, !a.gwMgr.DefaultFollowUpSteer())
	}
	hasPendingReq := sv != nil && len(sv.PendingRequests) > 0
	if !isDraft && !hasPendingReq && !a.State.PaletteNav.PaletteOpen && !c.FocusTakesText() &&
		blk != nil && sv != nil && len(sv.Sched.QueuedTurns) > 0 {
		if win := a.Host.EnsureLayout().ActiveWindow(); win != nil && win.FocusedBlockID == blk.ID {
			steerFirst := func() { a.agentSteerFirstQueuedTurn(blk.ID) }
			c.OnWindowShortcut(ui.Cmd, ui.KeyEnter, steerFirst)
			if ui.Cmd != ui.Super {
				c.OnWindowShortcut(ui.Super, ui.KeyEnter, steerFirst)
			}
		}
	}
	groupGap := float32(7)
	if a.Host.Viewport().DockedComposer && (a.Host.Viewport().KeyboardOpen || a.Host.Viewport().IsCompactOrShort()) {
		groupGap = 4
	}
	group := ui.Column(c.Key("composer-group-" + blk.ID)).FillWidth().Gap(groupGap).MinWidth(0)
	if sv != nil && len(sv.PendingRequests) > 0 {
		group.Draw(func(_ *ui.Painter, r ui.Rect) {
			if st := GetAgentDeckUIState(a, blk.ID, false); st != nil {
				if d := st.dockedCardBounds; d.W > 0 && d.H > 0 {
					minX := min(r.X, d.X)
					minY := min(r.Y, d.Y)
					maxX := max(r.X+r.W, d.X+d.W)
					maxY := max(r.Y+r.H, d.Y+d.H)
					r = ui.Rect{X: minX, Y: minY, W: maxX - minX, H: maxY - minY}
				}
				st.LastGroupBounds = r
			}
		})
	}
	a.Host.Approvals().DrawSparkBurst(c, t, p, blk.ID, group, disableMotion)
	effEngine := a.effectivePaneEngine(blk, pv)
	effSID := a.Host.BlockWorkspaceServerID(blk)
	if proj.ID != "" && (blk == nil || blk.SessionID == "" || effSID == gateway.LocalServerID) {
		effSID, _ = kit.SplitServerEntityID(proj.ID)
	}
	effCaps := a.Host.ProviderCapabilitiesForServer(effSID, effEngine)
	ultraPromptMode := "none"
	ultraActive := false
	if effCaps.SupportsPromptUltrathink {
		ultraPromptMode = pv.cachedPromptUltrathink()
		ultraActive = strings.EqualFold(strings.TrimSpace(shownEffort), "ultrathink") || ultraPromptMode != "none"
	}
	fc := &composerRenderCtx{
		T: t, P: p, Tones: tones, Surf: surf, Tx: tx,
		Blk: blk, Pv: pv, Sv: sv, Proj: proj, HasProj: hasProj,
		effEngine: effEngine, EffModel: effModel, ShownEffort: shownEffort, effSandbox: effSandbox,
		ultraPromptMode: ultraPromptMode, ultraActive: ultraActive,
		Running: running, isDraft: isDraft,
		DisableMotion: disableMotion, hasPendingReq: hasPendingReq,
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
		if !isDraft && a.Host.Viewport().DockedComposer && a.Host.Viewport().IsCompactOrShort() {
			fc.composerMorph = a.mobileComposerMorphProgress(c, card, compactResting, disableMotion)
			fc.cardRadius = a.applyMobileComposerCardChrome(c, t, card, surf, tones, fc.composerMorph)
		}
		a.applyComposerSendFeedback(c, fc, card)
		fc.vpFlags.compactCapsuleInline = compactResting && fc.composerMorph < 0.35

		var trig AgentComposerTrigger
		var trigItems []AgentComposerPopupItem
		card.Children(func() {
			trig, trigItems = a.renderAgentUnifiedComposerCardContents(c, fc, card, fileDragOver)
		})

		a.renderAgentComposerTriggerPopup(c, card, agentComposerTriggerPopupArgs{T: t, P: p, Tones: tones, Tx: tx, Blk: blk, Pv: pv, Proj: proj, EffModel: effModel, ShownEffort: shownEffort, effSandbox: effSandbox, local: fc.local, Trig: trig, items: trigItems})
		if !isDraft && blk != nil && blk.SessionID != "" {
			if sess, ok := a.AgentFindSession(blk.SessionID); ok && a.Host.SupportsNativeReviewForServer(effSID, sess.EffectiveEngine()) {
				a.renderAgentReviewPopover(c, AgentComposerDeckArgs{
					T: t, P: p, Tones: tones, M: kit.Metrics(a.Host.Density() == 1), Tx: tx, Pv: pv, Sess: sess,
				}, card)
			}
		}
		if !shortKB && !fc.vpFlags.compactCapsuleInline {
			ctxMorph := ui.Column(c.Key("composer-ctx-morph-" + blk.ID)).FillWidth()
			if !isDraft && a.Host.Viewport().DockedComposer && a.Host.Viewport().IsCompactOrShort() && fc.composerMorph < 0.999 {
				stripAlpha := max(float32(0), min(float32(1), (fc.composerMorph-0.35)/0.65))
				stripH := max(float32(1), (a.composerMetaControlHeight(c)+6)*fc.composerMorph)
				ctxMorph.Height(stripH).Opacity(stripAlpha).Clip()
			}
			ctxMorph.Children(func() {
				a.renderAgentBottomContextStrip(c, agentBottomContextStripArgs{
					T: t, P: p, Tones: tones, Tx: tx, Blk: blk, Pv: pv, Sv: sv, Proj: proj, HasProj: hasProj,
					EffModel: effModel, ShownEffort: shownEffort, effSandbox: effSandbox,
					columnWidth: args.columnWidth, sideChatRow: args.sideChatRow,
				})
			})
		}
		a.renderAgentCitationCommentEditor(c, AgentComposerDeckArgs{
			T: t, P: p, Tones: tones, Tx: tx, Blk: blk, Pv: pv,
		}, group, fireSend)
		a.SyncComposerDraftForPane(blk, pv)
	})
}

type composerModelEffortControlArgs struct {
	T             *ui.Theme
	P             kit.Palette
	Tones         kit.AgentTones
	Surf          kit.AgentSurfaceSpec
	Tx            locales.Messages
	Blk           *kit.UIBlock
	Pv            *PaneView
	Sv            *SessionView
	metaSID       string
	effEngine     string
	EffModel      string
	ShownEffort   string
	metaCtrlH     float32
	isFast        bool
	compactDocked bool
	compactSide   bool
	DisableMotion bool
}

func (a *Controller) renderComposerModelEffortControl(c *ui.Context, args composerModelEffortControlArgs) {
	t, p, tones, surf, tx := args.T, args.P, args.Tones, args.Surf, args.Tx
	blk, pv, sv, metaSID := args.Blk, args.Pv, args.Sv, args.metaSID
	effEngine, effModel, shownEffort := args.effEngine, args.EffModel, args.ShownEffort
	compactDocked, compactSideChat := args.compactDocked, args.compactSide
	desktopRow := !a.Host.Viewport().DockedComposer
	disableMotion := args.DisableMotion

	modelLabel := tx.AgentModelDefault()
	if effModel != "" {
		modelLabel = effModel
		for _, opt := range a.Host.ModelSelectOptionsForEngine(tx, metaSID, effEngine) {
			if opt.Value == effModel {
				modelLabel = opt.Label
				break
			}
		}
	} else if !a.Host.ProviderCapabilitiesForServer(metaSID, effEngine).SupportsDeveloperInstructions {
		if defMod, ok := a.Host.ModelOptionForEngine(metaSID, effEngine, ""); ok && strings.TrimSpace(defMod.DisplayName) != "" {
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
	curLoc := a.Host.EffectiveLocale(c)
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
		if a.Host.Viewport().KeyboardOpen {
			meMaxW = 112
		}
	}
	activeOrchID, _ := a.ActivePaneOrchestration(blk, pv, sv)
	orchActive := activeOrchID != ""
	ultraActive := a.Host.ProviderCapabilitiesForServer(metaSID, effEngine).SupportsPromptUltrathink && (strings.EqualFold(strings.TrimSpace(shownEffort), "ultrathink") || pv.cachedPromptUltrathink() != "none")
	meBtn := ui.ButtonBase(c.Key("composer-model-effort-"+blk.ID)).
		Height(args.metaCtrlH).Padding(0, mePadX).Radius(6).Gap(meGap).MinWidth(kit.WorkspaceControlSize(c, 0)).Shrink(1).AlignItems(ui.Center)
	if orchActive {
		combinedLabel = tx.SchedOrcCapsuleLabel()
	}
	meBtn.Label(combinedLabel).AccessSelected(pv.PickerUI.ModelPickerOpen || orchActive)
	if desktopRow {
		meBtn.Tooltip(combinedLabel)
	}
	if meBtn.Pressed() {
		meBtn.Background(p.Pressed)
		if !disableMotion && !kit.UsesTouchControls(c) {
			meBtn.Scale(0.98, 0.98)
		}
	} else if pv.PickerUI.ModelPickerOpen {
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
		if args.isFast && a.Host.ModelSupportsFastForEngine(metaSID, effEngine, effModel) {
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
			if desktopRow {
				ui.Row(c.Key("composer-effort-group-" + blk.ID)).Gap(meGap).AlignItems(ui.Center).Shrink(0).Children(renderEffort)
			} else {
				renderEffort()
			}
		}
		kit.ChevronUpDown.StandardView(c, tones.Tertiary).Shrink(0)
	})
	meBtn.OnClick(func() {
		a.Host.TouchHapticSelection(c)
		pv.PickerUI.ModelPickerOpen = !pv.PickerUI.ModelPickerOpen
		pv.PickerUI.ModelListOpen = orchActive && pv.PickerUI.ModelPickerOpen
		pv.PickerUI.ModelPickerQuery = ""
		if pv.PickerUI.ModelPickerOpen {
			if kit.IsPhoneWorkspace(c) {
				a.Host.BlurFocusedInputs(c)
			}
			if orchActive {
				pv.PickerUI.ModelPickerScope = ComposerScopeOrchestration
				pv.PickerUI.modelPickerFavOnly = false
			}
			pv.PickerUI.ModelPickerOpenedAt = c.Now()
			a.EnsureModelCatalogsForServerAsync(metaSID)
		} else {
			pv.PickerUI.ModelPickerOpenedAt = time.Time{}
		}
	})
	if !pv.PickerUI.ModelPickerOpen {
		pv.PickerUI.ModelPickerOpenedAt = time.Time{}
		if pv.PickerUI.ModelListOpen {
			pv.PickerUI.ModelListOpen = false
		}
		if pv.PickerUI.ModelPickerQuery != "" {
			pv.PickerUI.ModelPickerQuery = ""
		}
	}
	a.renderAgentModelEffortPopover(c, meBtn, AgentComposerDeckArgs{T: t, P: p, Tones: tones, Tx: tx, Blk: blk, Pv: pv, EffModel: effModel, ShownEffort: shownEffort})
}

func (a *Controller) renderAgentBottomContextStrip(c *ui.Context, args agentBottomContextStripArgs) {
	t, p, tones, tx := args.T, args.P, args.Tones, args.Tx
	blk, pv, sv, proj, hasProj := args.Blk, args.Pv, args.Sv, args.Proj, args.HasProj
	effModel, shownEffort, effSandbox := args.EffModel, args.ShownEffort, args.effSandbox
	columnWidth, sideChatRow := args.columnWidth, args.sideChatRow
	disableMotion := a.Host.AgentMotionDisabled(c)
	surf := a.Host.AgentSurfaces(t, p)
	isFast := a.AgentPaneFastMode(pv)
	branch, isRepo := a.AgentGitBranchForProject(proj)
	isSideChat := false
	if blk != nil && blk.SessionID != "" {
		if sess, ok := a.AgentFindSession(blk.SessionID); ok {
			isSideChat = sess.IsHiddenChild()
		}
	}
	showFolderSelect := !isSideChat && (hasProj || len(a.AgentUserProjects()) > 0 || a.gwMgr.HasRemoteHosts())
	showBranch := (isRepo && branch != "") || len(proj.TrackedRepos) >= 2
	// Reserve room for the model name before showing secondary labels in the side pane.
	compactSideChat := sideChatRow && columnWidth < 390
	iconOnlyBranch := sideChatRow && columnWidth < 280

	vp := a.Host.Viewport()
	compactDocked := vp.DockedComposer && vp.IsCompact()
	// In a tight desktop split, move the whole model/permissions/usage group,
	// rather than leaving an individual button on another row.
	const minSingleRowWidth = 420
	const minGroupWidth = 320
	stackGroups := !vp.DockedComposer && !sideChatRow && (showFolderSelect || showBranch) &&
		columnWidth > 0 && columnWidth < minSingleRowWidth
	// Below this width even one group may be too cramped. Keep its natural
	// control widths and let the viewport scroll instead of squeezing buttons.
	desktopOverflow := !vp.DockedComposer && columnWidth > 0 && columnWidth < minGroupWidth
	metaChildren := func() {
		metaCtrlH := a.composerMetaControlHeight(c)
		leftGap := float32(0)
		if compactDocked {
			leftGap = 2
		}
		leftMeta := ui.Row(c.Key("composer-meta-left-" + blk.ID)).Gap(leftGap).
			AlignItems(ui.Center).MinWidth(0).Shrink(1)
		if sideChatRow {
			leftMeta.Shrink(0)
		} else if !vp.DockedComposer && !stackGroups {
			leftMeta.Shrink(1.5)
		}
		leftMeta.Children(func() {
			if showFolderSelect {
				a.agentBottomProjectSelect(c.Key("composer-folder-"+blk.ID), t, p, tones, tx, &pv.ProjectPickerVal, proj)
			}
			if showBranch {
				if showFolderSelect && !compactDocked {
					ui.Text(c, "·").FontSize(12).TextColor(tones.Tertiary).SingleLine().Shrink(0)
				}
				canSwitchBranch := !isSideChat && !proj.IsCreation()
				if canSwitchBranch {
					availW := a.Host.TDChatPaneWidth(blk.ID)
					if sideChatRow {
						availW = columnWidth
					}
					a.Host.WorktreeUI().RenderComposerControls(c, worktreeui.ControlsArgs{
						Theme: t, Palette: p, Tones: kit.AgentTones(tones), Surface: surf, Tx: tx,
						BlockID: blk.ID, SessionID: blk.SessionID, Picker: &pv.WtPicker,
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
		rightMeta := ui.Row(c.Key("composer-meta-right-" + blk.ID)).Gap(rightGap).
			AlignItems(ui.Center).Justify(ui.End).MinWidth(0)
		if vp.DockedComposer {
			rightMeta.Shrink(0)
		} else if sideChatRow {
			rightMeta.Grow(1).Shrink(1)
		}
		rightMeta.Children(func() {
			// Show the remembered model even before the daemon's model list
			// loads, instead of falling back to "Default Model".
			effEngine := a.effectivePaneEngine(blk, pv)
			metaSID := a.Host.BlockWorkspaceServerID(blk)
			if proj.ID != "" && (blk == nil || blk.SessionID == "" || metaSID == gateway.LocalServerID) {
				metaSID, _ = kit.SplitServerEntityID(proj.ID)
			}
			a.renderComposerModelEffortControl(c, composerModelEffortControlArgs{
				T: t, P: p, Tones: tones, Surf: surf, Tx: tx,
				Blk: blk, Pv: pv, Sv: sv, metaSID: metaSID,
				effEngine: effEngine, EffModel: effModel, ShownEffort: shownEffort,
				metaCtrlH: metaCtrlH, isFast: isFast,
				compactDocked: compactDocked, compactSide: compactSideChat,
				DisableMotion: disableMotion,
			})

			sandbox := a.AgentSandboxSelect(c.Key("composer-sandbox-"+blk.ID), t, p, tones, tx, AgentSandboxSelectProps{
				ServerID:  metaSID,
				Engine:    effEngine,
				Cwd:       proj.RootPath,
				Selected:  &pv.PickerUI.SandboxOverride,
				Effective: effSandbox,
				IconOnly:  compactSideChat,
				OnSelect: func(string) {
					a.AgentRememberComposerSelection(blk, pv)
				},
			})
			if vp.DockedComposer {
				sandbox.Shrink(1)
			}
			a.renderAgentContextRingControl(c, agentContextRingArgs{T: t, P: p, Tones: tones, Tx: tx, Blk: blk, Pv: pv, Sv: sv, DisableMotion: disableMotion})
			if a.Host.Viewport().KeyboardOpen || (pv.CompFocus.ComposerFocused && (a.Host.UsesPhoneSessionRoot() || !a.Host.IsDesktopPlatform())) {
				kbH := metaCtrlH
				kbW := kbH
				if a.Host.Viewport().DockedComposer && a.Host.Viewport().IsCompact() {
					kbW = max(float32(36), kbH)
				}
				hideKB := ui.ButtonBase(c.Key("composer-dismiss-kb-"+blk.ID)).
					Size(kbW, kbH).Radius(8).Center().Shrink(0).
					Label(tx.AgentHideKeyboard()).Tooltip(tx.AgentHideKeyboard())
				if hideKB.Pressed() {
					hideKB.Background(p.Pressed)
				} else if hideKB.Hovered() {
					hideKB.Background(surf.RowHover)
				} else if a.Host.Viewport().DockedComposer && a.Host.Viewport().IsCompact() {
					hideKB.Background(p.SurfaceSubtle)
				}
				hideKB.Children(func() {
					kit.RenderDisclosureChevron(c, 12, 1, 90, tones.Secondary)
				})
				hideKB.OnClick(func() {
					a.Host.BlurFocusedInputs(c)
				})
			}
		})
	}
	renderMeta := func(row ui.Element) {
		row.Padding(0, 2)
		if stackGroups {
			row.Column().Gap(2).AlignItems(ui.Stretch)
		} else {
			row.Gap(6).Justify(ui.SpaceBetween).AlignItems(ui.Center)
		}
		row.Children(metaChildren)
	}
	if compactDocked || desktopOverflow {
		renderComposerMetaScroll(c, blk.ID, tones, compactDocked, renderMeta)
		return
	}
	renderMeta(ui.Row(c.Key("composer-meta-"+blk.ID)).FillWidth().MinWidth(0))
}

func renderComposerMetaScroll(c *ui.Context, blockID string, tones kit.AgentTones, compactDocked bool, renderMeta func(ui.Element)) {
	scroll := ui.ScrollHorizontal(c.Key("composer-meta-scroll-"+blockID)).FillWidth().MinWidth(0)
	if compactDocked {
		st := ui.Local(c.Root(), "composer-meta-scroll-st-"+blockID, func() ui.ScrollState { return ui.ScrollState{} })
		kit.ApplyHorizontalScrollFadeMask(scroll.TrackScroll(st).ScrollbarAxes(false, false), st)
	} else {
		style := kit.AgentReqScrollbarStyle(tones)
		scroll.ScrollbarStyle(style).KeepScrollbars(true).Padding(0, 0, style.TrackWidth)
	}
	scroll.Children(func() {
		renderMeta(ui.Row(c.Key("composer-meta-"+blockID)).MinWidthPercent(100))
	})
}

type ModelEffortPickerState struct {
	Open           *bool
	ListOpen       *bool
	Query          *string
	Scope          *string
	FavOnly        *bool
	Expanded       *bool
	OpenedAt       *time.Time
	StageChangedAt *time.Time
	EffortSlider   *AgentEffortSliderState
}

type ModelEffortPickerProps struct {
	KeyID                    string
	AttachFrom               ui.Anchor
	AttachTo                 ui.Anchor
	ServerID                 string
	Engine                   string
	CanSwitchEngine          bool
	Model                    string
	ShownEffort              string
	promptUltrathink         string
	FastMode                 bool
	HasOverride              bool
	State                    ModelEffortPickerState
	extraAgents              []ComposerAgentSpec
	orchestrations           []composerModelRowItem
	activeOrchestrationID    string
	onConfigureOrchestration func()
	agentModelsFn            func(engine string) []composerModelRowItem
	EffortOptionsFn          func(engine, model string) []kit.SelectOption
	RecEffortFn              func(engine, model string) string
	SupportsFastFn           func(engine, model string) bool
	ModelDisplayFn           func(engine, model string) string
	OnSelectModel            func(engine, model string, closePopover bool)
	OnSelectEffort           func(effort string)
	OnToggleFast             func(nextFast bool)
	ContextWindow            string
	AlwaysThinking           *bool
	Ultracode                bool
	ProviderInstanceID       string
	OnToggleContextWindow    func(next string)
	OnToggleAlwaysThinking   func(next *bool)
	OnToggleUltracode        func(next bool)
	OnSelectProviderInstance func(instID string)
	OnReset                  func()
}

func (a *Controller) renderAgentModelEffortPopover(c *ui.Context, anchor ui.Element, args AgentComposerDeckArgs) {
	t, p, tones, tx, blk, pv, effModel, shownEffort :=
		args.T, args.P, args.Tones, args.Tx, args.Blk, args.Pv, args.EffModel, args.ShownEffort
	effEngine := a.effectivePaneEngine(blk, pv)
	canSwitchEngine := a.CanSwitchPaneEngine(blk)
	popSID := a.Host.BlockWorkspaceServerID(blk)
	if proj, ok := a.AgentPaneProject(blk); ok && proj.ID != "" && (blk == nil || blk.SessionID == "" || popSID == gateway.LocalServerID) {
		popSID, _ = kit.SplitServerEntityID(proj.ID)
	}
	var sv *SessionView
	if blk != nil && blk.SessionID != "" {
		sv = a.State.Sessions[blk.SessionID]
	}
	activeOrchID, _ := a.ActivePaneOrchestration(blk, pv, sv)
	ctxWin, alwaysThink, ultra, provInstID := a.agentResolvePaneClaudeExtras(blk, pv)
	promptUltrathink := ""
	if a.Host.ProviderCapabilitiesForServer(popSID, effEngine).SupportsPromptUltrathink {
		promptUltrathink = pv.cachedPromptUltrathink()
	}

	a.RenderModelEffortPopoverCore(c, t, p, tones, tx, anchor, ModelEffortPickerProps{
		KeyID:                 blk.ID,
		AttachFrom:            ui.AnchorTopEnd,
		AttachTo:              ui.AnchorBottomEnd,
		ServerID:              popSID,
		Engine:                effEngine,
		CanSwitchEngine:       canSwitchEngine,
		Model:                 effModel,
		ShownEffort:           shownEffort,
		promptUltrathink:      promptUltrathink,
		FastMode:              a.AgentPaneFastMode(pv),
		ContextWindow:         ctxWin,
		AlwaysThinking:        alwaysThink,
		Ultracode:             ultra,
		ProviderInstanceID:    provInstID,
		HasOverride:           pv.PickerUI.EngineOverride != "" || pv.PickerUI.ModelOverride != "" || pv.PickerUI.EffortOverride != "" || pv.PickerUI.ContextWindowOverride != "" || pv.AlwaysThinkingOverride != nil || pv.UltracodeOverride != nil || pv.ProviderInstanceOverride != "",
		orchestrations:        a.availableComposerOrchestrations(tx),
		activeOrchestrationID: activeOrchID,
		onConfigureOrchestration: func() {
			a.Host.OpenDeviceSettingsForHost(popSID, "integrations")
		},
		State: ModelEffortPickerState{
			Open:           &pv.PickerUI.ModelPickerOpen,
			ListOpen:       &pv.PickerUI.ModelListOpen,
			Query:          &pv.PickerUI.ModelPickerQuery,
			Scope:          &pv.PickerUI.ModelPickerScope,
			FavOnly:        &pv.PickerUI.modelPickerFavOnly,
			Expanded:       &pv.PickerUI.modelPickerExpanded,
			OpenedAt:       &pv.PickerUI.ModelPickerOpenedAt,
			StageChangedAt: &pv.PickerUI.modelPickerStageChangedAt,
			EffortSlider:   &pv.EffortSlider,
		},
		OnSelectModel: func(engine, model string, closePopover bool) {
			a.SelectComposerEngineAndModel(tx, blk, pv, popSID, engine, model, closePopover)
		},
		OnSelectEffort: func(val string) {
			pv.PickerUI.EffortOverride = val
			a.AgentRememberComposerSelection(blk, pv)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		OnToggleFast: func(nextFast bool) {
			a.AgentSetPaneFastMode(pv, nextFast)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		OnToggleContextWindow: func(next string) {
			pv.PickerUI.ContextWindowOverride = next
			a.AgentRememberComposerSelection(blk, pv)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		OnToggleAlwaysThinking: func(next *bool) {
			pv.AlwaysThinkingOverride = next
			a.AgentRememberComposerSelection(blk, pv)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		OnToggleUltracode: func(next bool) {
			v := next
			pv.UltracodeOverride = &v
			a.AgentRememberComposerSelection(blk, pv)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		OnSelectProviderInstance: func(instID string) {
			pv.ProviderInstanceOverride = instID
			a.AgentRememberComposerSelection(blk, pv)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		OnReset: func() {
			pv.PickerUI.EngineOverride = ""
			pv.PickerUI.ModelOverride = ""
			pv.PickerUI.EffortOverride = ""
			pv.PickerUI.ContextWindowOverride = ""
			pv.AlwaysThinkingOverride = nil
			pv.UltracodeOverride = nil
			pv.ProviderInstanceOverride = ""
			a.AgentRememberComposerSelection(blk, pv)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
	})
}

func isPromptWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func (pv *PaneView) cachedPromptUltrathink() string {
	if pv == nil {
		return "none"
	}
	if pv.CompFocus.ultraCacheMode != "" && pv.CompFocus.ultraCacheDraft == pv.Draft {
		return pv.CompFocus.ultraCacheMode
	}
	mode := ReadPromptUltrathink(pv.Draft)
	pv.CompFocus.ultraCacheDraft = pv.Draft
	pv.CompFocus.ultraCacheMode = mode
	return mode
}

// readPromptUltrathink reports whether prompt activates Claude Ultrathink via a
// leading keyword ("prefix"), an in-body keyword ("body"), or not at all ("none").
func ReadPromptUltrathink(prompt string) string {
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
