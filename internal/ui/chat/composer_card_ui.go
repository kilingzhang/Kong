package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/voice"
	voiceui "kong/internal/ui/chat/voice"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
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
	gap := a.composerRowGap(c)
	barRow := ui.Row(c.Key("composer-bar-" + blk.ID)).FillWidth().Height(barShownH).Shrink(0).Gap(gap).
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

		showExpandToggle := !fc.isDraft && a.Host.Viewport().DockedComposer && a.Host.Viewport().IsCompactOrShort() &&
			(pv.CompFocus.ComposerExpanded || fc.chatMenu(a) == nil) && // the menu has its room
			(pv.CompFocus.ComposerExpanded || strings.Count(pv.Draft, "\n") >= 2 || utf8.RuneCountInString(pv.Draft) >= 72)
		// On a computer the button records a file to attach.
		showVoice := a.composerRecords() && (!fc.hive.on || !a.Host.IsDesktopPlatform())
		icons := 2
		if fc.hive.on {
			icons = 0
		}
		for _, more := range []bool{showExpandToggle, showVoice, fc.vpFlags.shortKB} {
			if more {
				icons++
			}
		}
		fc.row = a.fitComposerRow(c, fc, barRow, gap, icons)
		roomy := a.composerRoomy(c)

		if fc.hive.on {
			a.renderComposerHiveNoFiles(c, fc)
		} else {
			a.renderComposerTouchPlusButton(c, fc, fc.iconTarget)
			if !fc.row.attachAway {
				a.renderComposerAttachButton(c, fc, fc.iconTarget)
			}
		}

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
			kit.ApplyHoverColorTransition(c, expBtn)
			kit.ApplyTouchPressScale(c, expBtn, 0.94, fc.DisableMotion)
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
						qst.collapse.collapsed = true
					}
				}
			})
		}

		if showVoice && !fc.row.voiceAway {
			voiceLbl := tx.AgentVoiceRecord()
			if !a.Host.IsDesktopPlatform() {
				voiceLbl = a.Host.Voice().MobileVoiceLabel(tx)
			}
			voiceBtn := ui.ButtonBase(c.Key("voice-btn-"+blk.ID)).
				Size(fc.iconTarget, fc.iconTarget).Radius(7).Center().Shrink(0).
				Label(voiceLbl).Tooltip(voiceLbl)
			if voiceBtn.Pressed() {
				voiceBtn.Background(p.Pressed)
			} else if voiceBtn.Hovered() {
				voiceBtn.Background(surf.RowHover)
			}
			kit.ApplyHoverColorTransition(c, voiceBtn)
			kit.ApplyTouchPressScale(c, voiceBtn, 0.94, fc.DisableMotion)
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

		if roomy {
			a.renderComposerHiveToggle(c, fc)
			a.renderComposerFlowToggle(c, fc)
		}
		if fc.hive.on {
			a.Host.HiveStart().RenderHiveWays(c, fc.hiveBox())
		}

		ui.Box(c).Grow(1).MinWidth(0)

		if !roomy && !fc.row.startersAway {
			// A phone has no room for the buttons a hive does not use, so what
			// is on the left moves. Here the toggle stays under the finger.
			// A Workflow that is on has the room of the hive's button, or its
			// name would be cut away.
			a.renderComposerFlowToggle(c, fc)
			if !fc.flow.on {
				a.renderComposerHiveToggle(c, fc)
			}
		}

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
	pill := fc.look == composerLookPill
	inputRow := ui.Row(c.Key("composer-input-row-" + blk.ID)).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(inputRowGap)
	if pill {
		inputRow.AlignItems(ui.End)
	}
	inputRow.Children(func() {
		if pill {
			if a.renderComposerPillVoice(c, fc) {
				return
			}
			a.renderComposerAttachButton(c, fc, composerPillSize(c))
		}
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
		var field ui.Element
		inSlot := ui.Row(c.Key("composer-in-slot-" + blk.ID)).Grow(1).MinWidth(0).AlignItems(ui.Center).Clip()
		if a.Host.UseTouchUI(c) {
			inSlot.OnClick(func() {
				pv.CompFocus.composerPtrSettled = true
				pv.CompFocus.ComposerHandle.Focus(c)
			})
		}
		if fc.vpFlags.compactCapsuleInline {
			inSlot.Height(compactBtnSize)
		} else if pill {
			inSlot.MinHeight(composerPillSize(c)).Padding(6, 0)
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
				fc.offeredSuggestion = a.agentOfferedPromptSuggestion(blk, pv, fc.Sv, fc.Running || fc.takesOver() || fc.answers(), fc.isDraft)
			}
			if !voiceLocked {
				pv.Format.typing.Space(in, &pv.Draft)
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
				phSize := min(a.Host.ContentFontSize(), kit.FontHeading)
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

			var tokenChips []agentComposerTokenChip
			var tokenChipArgs agentComposerTokenChipArgs
			tokenChipDraft := pv.Draft
			if !voiceLocked {
				tokenChipArgs = agentComposerTokenChipArgs{
					T: t, P: p, Tones: tones, Blk: blk, Pv: pv, Proj: fc.Proj, HasProj: fc.HasProj,
				}
				a.snapAgentComposerTokenChipSelection(in, tokenChipArgs)
				trig, trigItems = a.syncAgentComposerTrigger(in, AgentComposerTriggerArgs{
					Blk: blk, Pv: pv, Proj: fc.Proj, HasProj: fc.HasProj,
					EffModel: fc.EffModel, ShownEffort: fc.ShownEffort, Tx: tx, local: fc.local,
				})
				popupOpen = trig.Kind != ""
				tokenChipArgs.Trig = trig
				tokenChips = a.renderAgentComposerTokenChips(c, inSlot, in, tokenChipArgs)
				a.renderAgentComposerSkillPreview(c, in, inSlot, agentComposerSkillPreviewArgs{T: t, P: p, Tones: tones, Tx: tx, Blk: blk, Pv: pv, Proj: fc.Proj, HasProj: fc.HasProj, popupOpen: popupOpen, local: fc.local})
			}

			field = in
			a.formatComposer(c, fc, inSlot, in, chips, tokenChips)

			in.OnTextKey(func(k ui.TextKey) bool {
				if len(chips) > 0 && handleComposerCitationKey(k, citationDraft, chips) {
					return true
				}
				if len(tokenChips) > 0 && a.handleComposerTokenChipKey(k, tokenChipDraft, tokenChips, tokenChipArgs) {
					return true
				}
				if !voiceLocked && pv.Format.ink.Key(k) {
					return true
				}
				if a.handleComposerTextKey(c, fc, k, popupOpen, trig, trigItems) {
					return true
				}
				// Return sends on a keyboard, and breaks the line on a phone.
				return k.Key == ui.KeyEnter && (k.Mods == ui.Shift || k.Mods == 0 && fc.vpFlags.touchTargets) && kit.ContinueList(k)
			})
		})
		pv.Format.ink.Layer(c, field)

		if pill {
			a.renderComposerPillAction(c, fc, popupOpen)
		} else if fc.vpFlags.compactCapsuleInline {
			if voice.Supported() || a.Host.Voice().DictationSupported() {
				a.renderComposerMic(c, fc, compactBtnSize)
			}
			a.renderComposerPrimaryAction(c, fc, compactBtnSize, false, popupOpen)
		}
	})
	return popupOpen, trig, trigItems
}

// renderAgentComposerSessionPopovers renders the review and hooks popovers
// anchored to the composer card when the session's engine supports them.
// deck names the composer's block, which must be set.
func (a *Controller) renderAgentComposerSessionPopovers(c *ui.Context, card ui.Element, deck AgentComposerDeckArgs, effSID string, isDraft bool) {
	var sess agentproto.Session
	found := false
	if deck.Blk.SessionID != "" {
		sess, found = a.AgentFindSession(deck.Blk.SessionID)
	}
	if !isDraft && found && a.paneSupports(deck.Blk, deck.Pv, sess.EffectiveEngine(), a.Host.SupportsNativeReviewForServer) {
		a.renderAgentReviewPopover(c, AgentComposerDeckArgs{
			T: deck.T, P: deck.P, Tones: deck.Tones, Tx: deck.Tx, Pv: deck.Pv, Sess: sess,
		}, card)
	}
	if a.paneSupports(deck.Blk, deck.Pv, deck.effEngine, a.Host.SupportsHooksForServer) {
		deck.Sess = sess
		a.renderAgentHooksPopover(c, deck, effSID, card)
	}
}

func (a *Controller) RenderAgentUnifiedComposer(c *ui.Context, args AgentUnifiedComposerArgs) {
	t, p, tones, tx := args.T, args.P, args.Tones, args.Tx
	blk, pv, proj, hasProj := args.Blk, args.Pv, args.Proj, args.HasProj
	inlineLegacyAgentComposerSkills(pv)
	effModel, shownEffort, effSandbox := args.EffModel, args.ShownEffort, args.effSandbox
	running, isDraft := args.Running, args.IsDraft
	onSubmit := args.OnSubmit
	disableMotion := a.Host.AgentMotionDisabled(c)
	touchTargets := kit.UsesTouchControls(c)
	shortKB := a.Host.Viewport().DockedComposer && a.Host.Viewport().IsShort() && a.Host.Viewport().KeyboardOpen
	compactKB := a.Host.Viewport().DockedComposer && a.Host.Viewport().IsCompact() && a.Host.Viewport().KeyboardOpen
	barHeight, iconTarget := composerButtonSizes(c, shortKB, compactKB)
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
	noteSend := func() {
		if pv.LastSendAt = (time.Time{}); !disableMotion {
			pv.LastSendAt = c.Now()
		}
	}
	fireSend := func(text string) {
		noteSend()
		onSubmit(text)
	}
	fireWithMode := func(text string, steerNow bool) {
		noteSend()
		a.AgentSubmitOrSteerMode(blk.ID, AgentPrepareSubmitText(pv, text), steerNow)
	}
	fireAlternate := func(text string) {
		fireWithMode(text, !a.gwMgr.DefaultFollowUpSteer())
	}
	hasPendingReq := sv != nil && agentchat.HoldsUpTurn(sv.PendingRequests)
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
		groupGap = 6
	}
	group := ui.Column(c.Key("composer-group-" + blk.ID)).FillWidth().Gap(groupGap).MinWidth(0)
	if hasPendingReq {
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
	effSID := a.paneExecutionServerID(blk, pv)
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
		barHeight: barHeight, iconTarget: iconTarget, availAboveKB: availAboveKB, look: a.composerLookOf(blk),
		fireSend: fireSend, fireWithMode: fireWithMode, fireAlternate: fireAlternate,
	}
	a.syncHive(fc)
	a.syncFlow(c, fc)
	a.syncAnswer(c, fc)
	group.Children(func() {
		var fileDragOver bool
		pill := fc.look == composerLookPill
		compactResting := !pill && !fc.takesOver() && a.mobileComposerCompactResting(c, group, blk, pv, sv, isDraft)
		cardBorderW := float32(0.75)
		cardShadowY := float32(6)
		cardShadowBlur := float32(24)
		cardShadowCol := ui.RGBA(15, 18, 30, .065)
		if t.Dark {
			cardShadowCol = ui.RGBA(0, 0, 0, .24)
		} else {
			cardBorderW = 0.5
		}
		card := workbench.ComposerCard(c.Key("composer-card-"+blk.ID), workbench.ComposerStyle{
			Radius: 18, Background: surf.PopoverBg, BorderWidth: cardBorderW, BorderColor: tones.CardBorder,
			ShadowY: cardShadowY, ShadowBlur: cardShadowBlur, ShadowColor: cardShadowCol,
		}, func(card ui.Element) {
			fc.local = ui.Local(card, "composer-smart-state", func() agentComposerSmartLocal { return agentComposerSmartLocal{} })
			fileDragOver = a.handleAgentComposerDrop(c, blk.ID, card)
		})
		kit.ApplyHoverColorTransition(c, card)
		if fc.hive.on && !disableMotion {
			card.Transition(kit.HiveBoxSource(c, blk.ID))
		}
		card.DrawOver(func(_ *ui.Painter, r ui.Rect) {
			pv.ComposerCardBounds = r
		})
		fc.composerMorph = 1
		fc.cardRadius = 18
		if pill {
			fc.cardRadius = composerPillRadius
			card.Radius(composerPillRadius)
		} else if !isDraft && a.Host.Viewport().DockedComposer && a.Host.Viewport().IsCompactOrShort() {
			fc.composerMorph = a.mobileComposerMorphProgress(c, card, compactResting, disableMotion)
			fc.cardRadius = a.applyMobileComposerCardChrome(c, t, p, card, surf, tones, fc.composerMorph)
		}
		a.applyComposerSendFeedback(c, fc, card)
		fc.vpFlags.compactCapsuleInline = compactResting && fc.composerMorph < 0.35

		var trig AgentComposerTrigger
		var trigItems []AgentComposerPopupItem
		card.Children(func() {
			trig, trigItems = a.renderAgentUnifiedComposerCardContents(c, fc, card, fileDragOver)
		})

		a.renderAgentComposerTriggerPopup(c, card, agentComposerTriggerPopupArgs{T: t, P: p, Tones: tones, Tx: tx, Blk: blk, Pv: pv, Proj: proj, EffModel: effModel, ShownEffort: shownEffort, effSandbox: effSandbox, local: fc.local, Trig: trig, items: trigItems})
		if blk != nil {
			a.renderAgentComposerSessionPopovers(c, card, AgentComposerDeckArgs{
				T: t, P: p, Tones: tones, Tx: tx, Blk: blk, BlockID: blk.ID, Pv: pv, ProjectRoot: proj.RootPath, effEngine: effEngine,
			}, effSID, isDraft)
		}
		// A bot chat is only a conversation: its model, folder, and
		// permissions are bot settings, so it shows no context strip.
		if pill && !shortKB && a.composerShowsHideKeyboard(pv) {
			ui.Row(c.Key("composer-bot-kb-" + blk.ID)).FillWidth().Justify(ui.End).Children(func() {
				compactDocked := a.Host.Viewport().DockedComposer && a.Host.Viewport().IsCompact()
				a.renderComposerHideKeyboard(c, composerHideKeyboardArgs{P: p, Tones: kit.AgentTones(tones), Surf: surf, Tx: tx, Blk: blk, Height: a.composerMetaControlHeight(c), CompactDocked: compactDocked})
			})
		} else if !pill && !shortKB && !fc.vpFlags.compactCapsuleInline {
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
					columnWidth: args.columnWidth, sideChatRow: args.sideChatRow, hive: fc.hive.on,
				})
			})
		}
		a.renderAgentCitationCommentEditor(c, AgentComposerDeckArgs{
			T: t, P: p, Tones: tones, Tx: tx, Blk: blk, Pv: pv,
		}, group, fireSend)
		a.SyncComposerDraftForPane(blk, pv)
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
