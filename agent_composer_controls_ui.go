package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	companionui "kong/internal/ui/chat/companion"
	voiceui "kong/internal/ui/chat/voice"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

type composerViewportFlags struct {
	touchTargets         bool
	shortKB              bool
	compactKB            bool
	compactCapsuleInline bool
	sessionDropped       bool
	dragOver             bool
}

type composerRenderCtx struct {
	t                 *ui.Theme
	p                 kit.Palette
	tones             agentTones
	surf              kit.AgentSurfaceSpec
	tx                locales.Messages
	blk               *UIBlock
	pv                *agentPaneView
	sv                *agentSessionView
	proj              agentproto.Project
	hasProj           bool
	effEngine         string
	effModel          string
	shownEffort       string
	effSandbox        string
	ultraPromptMode   string
	ultraActive       bool
	running           bool
	isDraft           bool
	sideChatWidth     float32
	disableMotion     bool
	hasPendingReq     bool
	vpFlags           composerViewportFlags
	barHeight         float32
	iconTarget        float32
	compactBtnSize    float32
	availAboveKB      float32
	composerMorph     float32
	cardRadius        float32
	offeredSuggestion string
	basePlaceholder   string
	placeholderText   string
	ref               agentSessionReference
	local             *agentComposerSmartLocal
	fireSend          func(string)
	fireWithMode      func(string, bool)
	fireAlternate     func(string)
	onInterrupt       func()
}

func (a *app) applyComposerSendFeedback(c *ui.Context, fc *composerRenderCtx, card ui.Element) {
	t, p, pv := fc.t, fc.p, fc.pv
	if !fc.disableMotion && !pv.lastSendAt.IsZero() {
		raw := c.Now().Sub(pv.lastSendAt).Seconds() / 0.22
		if raw >= 0 && raw < 1 {
			primary, secondary, tertiary := kit.PixelAccents(t.Dark, p)
			u := float32(1 - math.Pow(1-raw, 3))
			fade := float32(1 - raw)
			energy := a.hd2dEnergyScale(c)
			if a.isOverdriveMotion(c) {
				if dx, dy, active := kit.HD2DMicroShakeOffset(c.Now(), pv.lastSendAt, 1.15, fc.disableMotion); active {
					card.Translate(dx, dy)
				}
			}
			c.AnimationFrame()
			card.DrawOver(func(pt *ui.Painter, r ui.Rect) {
				ox := r.X + r.W - 29
				oy := r.Y + r.H - 22
				kit.DrawHD2DShockwaveBurst(pt, ox, oy, float32(raw), max(0.88, energy*0.86), t.Dark, p)
				launchSparks := [6]struct {
					dx, dy, sz float32
					col        ui.Color
				}{
					{-10, -32, 2.5, primary},
					{-3, -42, 3.0, tertiary},
					{4, -38, 2.5, secondary},
					{-16, -26, 2.0, tertiary},
					{11, -30, 2.0, primary},
					{0, -48, 2.0, tertiary.Mix(ui.Hex("#ffffff"), 0.35)},
				}
				for _, sp := range launchSparks {
					x := float32(math.Round(float64(ox+sp.dx*u))) - sp.sz*0.5
					y := float32(math.Round(float64(oy+sp.dy*u))) - sp.sz*0.5
					pt.Fill(ui.Rect{X: x, Y: y, W: sp.sz, H: sp.sz}, sp.col.Alpha(0.92*fade), 0)
				}
			})
		} else {
			pv.lastSendAt = time.Time{}
		}
	} else if fc.disableMotion && !pv.lastSendAt.IsZero() {
		pv.lastSendAt = time.Time{}
	}
}

func (a *app) renderComposerAttachButton(c *ui.Context, fc *composerRenderCtx, size float32) {
	p, tones, surf, tx, blk, pv := fc.p, fc.tones, fc.surf, fc.tx, fc.blk, fc.pv
	attachR := float32(7)
	if fc.vpFlags.compactCapsuleInline {
		attachR = size / 2
	}
	attachBtn := ui.ButtonBase(c.Key("attach-btn-"+blk.ID)).
		Size(size, size).Radius(attachR).Center().Shrink(0).
		Label(tx.AgentAttachFiles()).Tooltip(tx.AgentAttachFiles())
	if attachBtn.Pressed() {
		attachBtn.Background(p.Pressed)
		if !fc.disableMotion {
			attachBtn.Scale(0.96, 0.96)
		}
	} else if attachBtn.Hovered() {
		attachBtn.Background(surf.RowHover)
	}
	attachCol := tones.Secondary
	if len(pv.media) > 0 || len(pv.attachments) > 0 {
		attachCol = p.Accent
	}
	attachBtn.Children(func() {
		agentPaperclipIcon.StandardView(c, attachCol)
	})
	a.bindPlatformAttachmentPicker(c, p, attachBtn, blk.ID)
}

func (a *app) renderComposerTouchPlusButton(c *ui.Context, fc *composerRenderCtx, size float32) {
	p, tones, surf, tx, blk, pv := fc.p, fc.tones, fc.surf, fc.tx, fc.blk, fc.pv
	if !a.wsCtrl().UseTouchUI(c) {
		return
	}
	plusBtn := ui.ButtonBase(c.Key("composer-plus-"+blk.ID)).
		Size(size, size).Radius(size / 2).Center().Shrink(0).
		Label(tx.AgentComposerActionsLabel()).Tooltip(tx.AgentComposerActionsLabel())
	if !fc.vpFlags.compactCapsuleInline {
		plusBtn.Radius(7)
	}
	if plusBtn.Pressed() {
		plusBtn.Background(p.Pressed)
	} else if kit.TouchHover(c, plusBtn) {
		plusBtn.Background(surf.RowHover)
	}
	kit.ApplyTouchPressScale(c, plusBtn, 0.92, fc.disableMotion)
	plusBtn.Children(func() {
		kit.NewTabIcon.StandardView(c, tones.Secondary)
	})
	insertTrigger := func(ch string) {
		prefix := ""
		if pv.draft != "" && !strings.HasSuffix(pv.draft, " ") && !strings.HasSuffix(pv.draft, "\n") {
			prefix = " "
		}
		pos := utf8.RuneCountInString(pv.draft)
		pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: pos, End: pos, Text: prefix + ch}
		pv.compFocus.composerFocused = true
		pv.compFocus.composerHandle.Focus(c)
		a.invalidateAllWindows()
	}
	if kit.IsPhoneWorkspace(c) {
		plusOpen := ui.Local(c.Root(), "composer-plus-open-"+blk.ID, func() bool { return false })
		plusBtn.OnClick(func() {
			a.wsCtrl().TouchHapticSelection(c)
			*plusOpen = !*plusOpen
		})
		kit.PhonePopoverOrSheet(c, plusBtn, kit.PhonePopoverSheetOpts{Key: "composer-plus-sheet-" + blk.ID, Open: plusOpen, Title: tx.AgentComposerActionsLabel(),
			SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder}, func(_ ui.Element, _ bool) {
			type plusSheetAction struct {
				key   string
				badge string
				label string
				run   func()
			}
			acts := []plusSheetAction{
				{key: "mention", badge: "@", label: tx.AgentComposerMentionFile(), run: func() { insertTrigger("@") }},
				{key: "skill", badge: "$", label: tx.AgentComposerUseSkill(), run: func() { insertTrigger("$") }},
				{key: "slash", badge: "/", label: tx.AgentComposerSlashCommand(), run: func() { insertTrigger("/") }},
			}
			ui.Column(c).FillWidth().Gap(4).Padding(4, 0, 8, 0).Children(func() {
				for _, act := range acts {
					item := act
					row := ui.ButtonBase(c.Key("composer-plus-act-"+blk.ID+"-"+item.key)).
						FillWidth().Height(48).Padding(0, 14).Radius(12).Gap(12).
						AlignItems(ui.Center).Justify(ui.Start).
						Background(p.SurfaceSubtle).Border(0.5, p.Border).
						Label(item.label)
					if row.Pressed() {
						row.Background(p.Pressed)
					}
					kit.ApplyTouchPressScale(c, row, 0.97, fc.disableMotion)
					row.Children(func() {
						ui.Box(c).Size(28, 28).Radius(8).Center().Shrink(0).
							Background(p.Accent.Alpha(0.12)).Children(func() {
							ui.Text(c, item.badge).Font(a.monoFontFamily()).FontSize(13).FontWeight(700).TextColor(p.Accent).SingleLine()
						})
						ui.Text(c, item.label).FontSize(14).FontWeight(500).TextColor(p.Text).SingleLine().Grow(1).MinWidth(0)
					})
					row.OnClick(func() {
						a.wsCtrl().TouchHapticSelection(c)
						*plusOpen = false
						item.run()
					})
				}
			})
		})
	} else {
		plusBtn.Menu(func(menu *ui.Menu) {
			if !a.wsCtrl().IsDesktopPlatform() {
				if menu.Item(tx.AgentAttachPhotos()).Chosen() {
					a.agentPickImages(blk.ID, false)
				}
				if menu.Item(tx.AgentAttachTakePhoto()).Chosen() {
					a.agentPickImages(blk.ID, true)
				}
				if menu.Item(tx.AgentAttachFiles()).Chosen() {
					a.agentOpenAttachmentPicker(blk.ID)
				}
			} else if menu.Item(tx.AgentAttachFiles()).Chosen() {
				a.agentOpenAttachmentPicker(blk.ID)
			}
			menu.Separator()
			if menu.Item("@  " + tx.AgentComposerMentionFile()).Chosen() {
				insertTrigger("@")
			}
			if menu.Item("$  " + tx.AgentComposerUseSkill()).Chosen() {
				insertTrigger("$")
			}
			if menu.Item("/  " + tx.AgentComposerSlashCommand()).Chosen() {
				insertTrigger("/")
			}
		})
	}
}

func (a *app) renderComposerSuggestionChips(c *ui.Context, fc *composerRenderCtx, actionHeight float32) {
	p, tones, surf, tx, blk, pv, sv := fc.p, fc.tones, fc.surf, fc.tx, fc.blk, fc.pv, fc.sv
	touchSug := kit.UsesTouchControls(c)
	pillH := float32(22)
	pillPadX := float32(7)
	pillRadius := float32(6)
	pillFontSize := float32(11)
	pillBg := surf.SegmentTrackBg
	pillBorder := tones.CardBorder
	pillTextCol := tones.Secondary
	if touchSug {
		pillH = max(26, min(actionHeight-4, float32(30)))
		pillPadX = 10
		pillRadius = pillH / 2
		pillFontSize = 12
		pillBg = p.Accent.Alpha(0.11)
		pillBorder = p.Accent.Alpha(0.24)
		pillTextCol = p.Accent
	}
	acceptBtn := ui.ButtonBase(c.Key("composer-accept-suggestion-"+blk.ID)).
		Height(pillH).Padding(0, pillPadX).Radius(pillRadius).Center().Shrink(0).
		Border(0.75, pillBorder).Background(pillBg).
		Label(tx.AgentPromptSuggestionAcceptAction()).
		Tooltip(tx.AgentPromptSuggestionAcceptHint())
	if acceptBtn.Pressed() {
		acceptBtn.Background(p.Pressed)
	} else if kit.TouchHover(c, acceptBtn) {
		acceptBtn.Background(surf.RowHover)
	}
	kit.ApplyTouchPressScale(c, acceptBtn, 0.96, fc.disableMotion)
	acceptBtn.Children(func() {
		pillLabel := tx.AgentPromptSuggestionTabPill()
		if touchSug {
			pillLabel = tx.AgentPromptSuggestionTouchPill()
		}
		ui.Text(c, pillLabel).FontSize(pillFontSize).FontWeight(500).TextColor(pillTextCol).SingleLine()
	})
	suggested := fc.offeredSuggestion
	acceptBtn.OnClick(func() {
		a.wsCtrl().TouchHapticSelection(c)
		pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: suggested}
		pv.compFocus.composerHandle.Focus(c)
		a.invalidateAllWindows()
	})
	if touchSug && sv != nil && sv.PromptSuggestion != nil && blk != nil && blk.SessionID != "" {
		sessID := blk.SessionID
		turnID := sv.PromptSuggestion.TurnID
		dismissBtn := ui.ButtonBase(c.Key("composer-dismiss-suggestion-"+blk.ID)).
			Size(pillH, pillH).Radius(pillH/2).Center().Shrink(0).
			Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).
			Label(tx.NotifDismiss()).Tooltip(tx.NotifDismiss())
		if dismissBtn.Pressed() {
			dismissBtn.Background(p.Pressed)
		} else if kit.TouchHover(c, dismissBtn) {
			dismissBtn.Background(surf.RowHover)
		}
		kit.ApplyTouchPressScale(c, dismissBtn, 0.92, fc.disableMotion)
		dismissBtn.Children(func() { kit.CloseIcon.StandardView(c, tones.Secondary) })
		dismissBtn.OnClick(func() {
			a.wsCtrl().TouchHapticLight(c)
			a.agentDismissPromptSuggestion(sessID, turnID)
			a.invalidateAllWindows()
		})
	}
}

func (a *app) renderComposerPrimaryAction(c *ui.Context, fc *composerRenderCtx, actionHeight float32, showSuggestionButtons, popupOpenNow bool) {
	p, tones, surf, tx, blk, pv, sv := fc.p, fc.tones, fc.surf, fc.tx, fc.blk, fc.pv, fc.sv
	hasContent := agentHasSendableContent(pv)
	if fc.running {
		a.renderAgentRunningActionCluster(c, agentRunningClusterArgs{
			p: p, tx: tx, blk: blk, pv: pv, local: fc.local,
			actionSize: actionHeight, hasContent: hasContent, disableMotion: fc.disableMotion,
			fireWithMode: fc.fireWithMode, onInterrupt: fc.onInterrupt,
		})
		return
	}
	if showSuggestionButtons && fc.offeredSuggestion != "" && !popupOpenNow {
		a.renderComposerSuggestionChips(c, fc, actionHeight)
	}
	canResume, resumeTurn := false, false
	if !fc.isDraft {
		canResume, resumeTurn, _ = a.agentSessionResumeState(blk, sv)
	}
	composerEngine := a.effectivePaneEngine(blk, pv)
	composerSID := a.blockWorkspaceServerID(blk)
	if composerSID == localServerID && fc.hasProj && fc.proj.ID != "" {
		composerSID, _ = splitServerEntityID(fc.proj.ID)
	}
	sendBlockReason := a.settingsCtrl().AntigravitySendBlockReason(tx, composerSID, composerEngine, fc.effModel)
	_, isSideChatDraft := companionui.ParseSideChatCommand(pv.draft)
	blockedByProvider := sendBlockReason != "" && !isSideChatDraft

	resourcePaused := false
	if blk != nil && blk.SessionID != "" {
		resourceSession, _ := a.agentFindSession(blk.SessionID)
		resourcePaused = resourceSession.ResourcePaused()
	}
	showContinue := canResume && (!hasContent || resourcePaused)
	var btnEnabled bool
	btnLabel := tx.AgentSend()
	btnTooltip := tx.AgentSend() + agentComposerSubmitHint(c)
	if showContinue {
		btnEnabled = (resourcePaused || !blockedByProvider) && !pv.creating.creatingSession && (sv == nil || (!sv.Hydration.Hydrating && sv.RewindInFlight == 0 && len(sv.Sched.QueueOpInFlight) == 0))
		btnLabel = tx.AgentContinue()
		if resourcePaused {
			btnTooltip = tx.ResourceLimitResume()
		} else if blockedByProvider {
			btnTooltip = sendBlockReason
		} else if resumeTurn {
			btnTooltip = tx.AgentContinueTooltip()
		} else {
			btnTooltip = tx.AgentResumeQueueTooltip()
		}
	} else {
		btnEnabled = hasContent && !pv.creating.creatingSession && !blockedByProvider && !resourcePaused
		if blockedByProvider {
			btnTooltip = sendBlockReason
		}
	}
	fg := surf.SendDisabledFg
	if btnEnabled {
		fg = p.AccentOnSolid
	}
	sendBtn := ui.ButtonBase(c.Key("composer-send-"+blk.ID)).Size(actionHeight, actionHeight).Radius(actionHeight / 2).
		Center().Shrink(0).Label(btnLabel).
		Tooltip(btnTooltip).Disabled(!btnEnabled)
	visualSize := actionHeight
	if (fc.vpFlags.compactCapsuleInline || a.wsCtrl().UseTouchUI(c)) && actionHeight > 36 {
		visualSize = 36
	}
	activeBg := p.Accent
	if btnEnabled {
		if sendBtn.Pressed() {
			activeBg = p.Accent.Alpha(0.85)
		} else if sendBtn.Hovered() {
			activeBg = p.Accent.Alpha(0.92)
		}
	}
	var sendReady float32
	if fc.disableMotion {
		sendReady = sendBtn.Jump("send-ready", kit.BoolToFloat(btnEnabled))
	} else {
		sendReady = sendBtn.AnimateTo("send-ready", kit.BoolToFloat(btnEnabled), ui.Animation{Duration: 150 * time.Millisecond, Ease: kit.MotionEaseOut})
	}
	liveBg := surf.SendDisabledBg.Mix(activeBg, sendReady)
	if btnEnabled {
		kit.ApplyInteractivePressScale(c, sendBtn, 0.94, 0.92, fc.disableMotion)
	}
	if btnEnabled && !sendBtn.Pressed() && !fc.disableMotion && !pv.lastSendAt.IsZero() {
		ms := c.Now().Sub(pv.lastSendAt).Seconds() * 1000
		if ms >= 0 && ms < 210 {
			u := kit.MotionEaseBackOut(float32(ms / 210))
			sc := 0.93 + 0.07*u
			sendBtn.Scale(sc, sc)
			c.AnimationFrame()
		}
	}
	renderSendIcon := func() {
		if showContinue {
			kit.ApplyIconSwapTransition(c, agentPlayIcon.StandardView(c, fg)).Translate(0.5, 0)
		} else {
			kit.ApplyIconSwapTransition(c, agentSendIcon.StandardView(c, fg))
		}
	}
	if visualSize < actionHeight {
		sendBtn.Children(func() {
			circle := ui.Box(c).Size(visualSize, visualSize).Radius(visualSize / 2).Center().Background(liveBg)
			if !btnEnabled {
				if a.material == 0 {
					circle.Border(0.5, tones.CardBorder)
				}
			} else {
				circle.InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.28))
			}
			circle.Children(renderSendIcon)
		})
	} else {
		sendBtn.Background(liveBg)
		if !btnEnabled {
			if a.material == 0 {
				sendBtn.Border(0.5, tones.CardBorder)
			}
		} else {
			sendBtn.InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.28))
		}
		sendBtn.Children(renderSendIcon)
	}
	continuePrompt := tx.AgentContinuePrompt()
	sendBtn.OnClick(func() {
		if !btnEnabled {
			return
		}
		a.wsCtrl().TouchHapticMedium(c)
		if showContinue {
			if !fc.disableMotion {
				pv.lastSendAt = c.Now()
			} else {
				pv.lastSendAt = time.Time{}
			}
			a.agentResumeSession(blk.ID, continuePrompt)
			return
		}
		if pv.transUI.Busy {
			return
		}
		fc.fireSend(pv.draft)
	})
}

func (a *app) configureComposerTextAreaSizing(c *ui.Context, fc *composerRenderCtx, inSlot, in ui.Element) {
	pv := fc.pv
	if fc.isDraft {
		if fc.vpFlags.shortKB {
			in.Lines(1, 3).MinHeight(26)
		} else {
			in.Lines(2, 7).MinHeight(kit.WorkspaceControlSize(c, 46))
		}
		pv.cosmos.ObserveDraft(c.Now(), len(pv.draft), fc.disableMotion)
		return
	}
	if fc.vpFlags.compactCapsuleInline {
		in.Lines(1, 1).MinHeight(fc.compactBtnSize)
		return
	}
	if a.viewport.DockedComposer && a.viewport.IsCompactOrShort() {
		if pv.compFocus.composerExpanded {
			switch {
			case fc.vpFlags.shortKB:
				in.Lines(3, 5).MinHeight(52)
			case a.viewport.KeyboardOpen && fc.availAboveKB < 370:
				in.Lines(5, 7).MinHeight(96)
			case a.viewport.KeyboardOpen:
				in.Lines(6, 9).MinHeight(118)
			default:
				in.Lines(6, 12).MinHeight(120)
			}
		} else {
			var baseMinH float32
			var maxLines int
			switch {
			case fc.vpFlags.shortKB && ((fc.sv != nil && len(fc.sv.Sched.QueuedTurns) > 0) || fc.hasPendingReq):
				baseMinH, maxLines = 22, 1
			case fc.vpFlags.shortKB || (a.viewport.KeyboardOpen && fc.availAboveKB < 220):
				baseMinH, maxLines = 24, 2
			case a.viewport.IsShort():
				baseMinH, maxLines = 26, 3
			case a.viewport.KeyboardOpen && fc.availAboveKB < 370:
				baseMinH, maxLines = 26, 3
			case a.viewport.KeyboardOpen:
				baseMinH, maxLines = 26, 4
			default:
				baseMinH, maxLines = 28, 5
			}
			if fc.offeredSuggestion != "" && pv.draft == "" {
				estW := inSlot.LayoutBounds().W
				if estW < 120 {
					winW, _ := c.Size()
					estW = max(200, winW-48)
				}
				_, phH := c.MeasureText(estW, ui.Span{Text: fc.offeredSuggestion, Size: a.contentFontSize()})
				maxPhH := float32(66)
				if fc.vpFlags.shortKB || a.viewport.KeyboardOpen {
					maxPhH = 50
				}
				baseMinH = max(baseMinH, min(phH+8, maxPhH))
			}
			in.Lines(1, maxLines).MinHeight(baseMinH)
		}
		return
	}
	in.Lines(1, 8).MinHeight(kit.WorkspaceControlSize(c, 34))
}

func (a *app) applyComposerPointerAndFocusGlow(c *ui.Context, fc *composerRenderCtx, inputBody, card, in ui.Element) {
	t, p, pv := fc.t, fc.p, fc.pv
	composerCursor := ui.CursorDefault
	if kit.EffectiveNoHover(c) || !inputBody.Hovered() {
		pv.compFocus.composerPtrOver = false
		pv.compFocus.composerPtrSettled = false
	} else if !pv.compFocus.composerPtrSettled {
		px, py, ok := inputBody.PointerPosition()
		now := c.Now()
		if !pv.compFocus.composerPtrOver {
			pv.compFocus.composerPtrOver = true
			pv.compFocus.composerPtrX = px
			pv.compFocus.composerPtrY = py
			pv.compFocus.composerPtrMovedAt = now
			c.After(composerCursorDwell)
		} else {
			dx := px - pv.compFocus.composerPtrX
			dy := py - pv.compFocus.composerPtrY
			if ok && dx*dx+dy*dy > 3.5*3.5 {
				pv.compFocus.composerPtrX = px
				pv.compFocus.composerPtrY = py
				pv.compFocus.composerPtrMovedAt = now
				c.After(composerCursorDwell)
			} else if elapsed := now.Sub(pv.compFocus.composerPtrMovedAt); elapsed >= composerCursorDwell {
				pv.compFocus.composerPtrSettled = true
			} else {
				c.After(composerCursorDwell - elapsed)
			}
		}
	}
	if in.Pressed() {
		pv.compFocus.composerPtrSettled = true
	}
	if pv.compFocus.composerPtrSettled {
		composerCursor = ui.CursorText
	}
	inputBody.Cursor(composerCursor)
	in.Cursor(composerCursor)

	focusStrength := float32(0)
	if fc.vpFlags.dragOver {
		focusStrength = 1.0
		if in.Focused() {
			inputBody.KeepFocus()
		}
	} else if in.Focused() {
		focusStrength = 0.68
		inputBody.KeepFocus()
	}
	if fc.ultraActive {
		borderW := float32(1.25)
		borderCol := p.Accent.Alpha(0.68)
		if focusStrength > 0.05 {
			borderCol = p.Accent.Alpha(0.88)
		}
		card.Border(borderW, borderCol)
	} else {
		kit.ApplyHD2DCrystalRim(card, t.Dark, c.Preferences().HighContrast, p, fc.cardRadius, focusStrength)
	}
	if (focusStrength > 0 || fc.ultraActive) && !c.Preferences().HighContrast {
		glowStrength := focusStrength
		if glowStrength < 0.42 && fc.ultraActive {
			glowStrength = 0.42
		}
		primary, _, tertiary := kit.PixelAccents(t.Dark, p)
		if fc.ultraActive {
			primary = p.Accent
			tertiary = p.Accent
		}
		cardRadius := fc.cardRadius
		card.Draw(func(pt *ui.Painter, r ui.Rect) {
			glowAlpha := kit.MapBoolFloat(t.Dark, 0.14, 0.08) * glowStrength
			pt.Clip(r, cardRadius, func() {
				kit.DrawHD2DGlow(pt, r.X+22, r.Y+16, 46, primary, glowAlpha)
				kit.DrawHD2DGlow(pt, r.X+r.W-24, r.Y+r.H-16, 46, tertiary, glowAlpha)
				inset := ui.Rect{X: r.X + 4, Y: r.Y + 4, W: max(0, r.W-8), H: max(0, r.H-8)}
				kit.DrawPixelCornerBrackets(pt, inset, 6, 1, tertiary.Alpha(0.28*glowStrength))
			})
		})
	}
}

func (a *app) handleComposerTextKey(
	c *ui.Context, fc *composerRenderCtx, k ui.TextKey, popupOpen bool,
	trig agentComposerTrigger, trigItems []agentComposerPopupItem,
) bool {
	tx, blk, pv, sv := fc.tx, fc.blk, fc.pv, fc.sv
	if a.voice().BlocksSubmission(blk.ID) {
		if k.Key == ui.KeyEscape {
			if a.voice().IsDictating(blk.ID) {
				a.voice().CancelVoiceDictation(blk.ID)
			} else {
				a.voice().CancelVoiceRecord(blk.ID)
			}
			return true
		}
		if agentComposerSubmitKey(k, fc.vpFlags.touchTargets) || agentComposerAlternateSubmitKey(k, fc.vpFlags.touchTargets) {
			if a.voice().DictationPhase(blk.ID) == voiceui.PhaseRecording {
				a.voice().FinishVoiceDictation(blk.ID)
			} else if a.voice().VoiceIsRecording(blk.ID) {
				a.voice().FinishVoiceRecord(blk.ID)
			}
			return true
		}
		return true
	}
	if k.Key == ui.KeyEscape {
		if popupOpen {
			fc.local.dismiss(trig)
			pv.triggerUI.composerTriggerKind = ""
			pv.triggerUI.composerTriggerIdx = 0
			pv.triggerUI.composerTriggerShown = ""
			return true
		}
		if pv.skillCard.open {
			pv.skillCard.closeAtPointer()
			fc.local.skillCardHovered = false
			return true
		}
		if fc.running && fc.onInterrupt != nil {
			if strings.TrimSpace(k.Text()) == "" {
				fc.onInterrupt()
			}
			return true
		}
		if k.Mods == 0 && !fc.running && fc.offeredSuggestion != "" && k.Text() == "" && sv != nil && sv.PromptSuggestion != nil {
			a.agentDismissPromptSuggestion(blk.SessionID, sv.PromptSuggestion.TurnID)
			k.SetText("")
			return true
		}
		if k.Mods == 0 && !fc.running && strings.TrimSpace(k.Text()) == "" && kit.IsDraftSideChatBlock(blk) && a.wsCtrl().IsUntouchedDraftSideChat(blk) {
			if rpID := a.wsCtrl().RightPanelOwningSubBlock(blk.ID); rpID != "" {
				if rp := a.wsCtrl().RightPanels[rpID]; rp != nil {
					for _, s := range rp.Surfaces {
						if s.SubBlockID == blk.ID {
							a.wsCtrl().CloseRightPanelSurface(rpID, rp, s.ID)
							return true
						}
					}
				}
			}
		}
		return false
	}
	if popupOpen && k.Mods == 0 {
		switch k.Key {
		case ui.KeyUp:
			if len(trigItems) > 0 {
				pv.triggerUI.composerTriggerIdx = (pv.triggerUI.composerTriggerIdx - 1 + len(trigItems)) % len(trigItems)
			}
			return true
		case ui.KeyDown:
			if len(trigItems) > 0 {
				pv.triggerUI.composerTriggerIdx = (pv.triggerUI.composerTriggerIdx + 1) % len(trigItems)
			}
			return true
		case ui.KeyTab, ui.KeyEnter:
			if fc.vpFlags.touchTargets && k.Key == ui.KeyEnter {
				return false
			}
			if len(trigItems) > 0 {
				chosen := trigItems[pv.triggerUI.composerTriggerIdx]
				if chosen.kind == "/" && chosen.providerSlash == "" && chosen.slashID != agentSlashBtw && chosen.slashID != agentSlashGoal && chosen.slashID != agentSlashOrchestrator && chosen.slashID != agentSlashOrc && chosen.slashID != agentSlashSwarm {
					k.SetText("")
					pv.draft = ""
				}
				a.acceptAgentComposerPopupItem(c, agentComposerTriggerArgs{
					blk: blk, pv: pv, proj: fc.proj,
					effModel: fc.effModel, shownEffort: fc.shownEffort, effSandbox: fc.effSandbox,
					trig: trig, item: chosen, fromKey: true,
				})
			}
			return true
		}
	}
	if !popupOpen && k.Key == ui.KeyTab && k.Mods == 0 && fc.offeredSuggestion != "" && k.Text() == "" {
		pv.triggerUI.pendingTextReplace = nil
		k.SetText(fc.offeredSuggestion)
		pv.draft = fc.offeredSuggestion
		return true
	}
	composerEngine := a.effectivePaneEngine(blk, pv)
	composerSID := a.blockWorkspaceServerID(blk)
	if composerSID == localServerID && fc.hasProj && fc.proj.ID != "" {
		composerSID, _ = splitServerEntityID(fc.proj.ID)
	}
	composerSendBlockReason := a.settingsCtrl().AntigravitySendBlockReason(tx, composerSID, composerEngine, fc.effModel)
	if agentComposerAlternateSubmitKey(k, fc.vpFlags.touchTargets) {
		if fc.hasPendingReq {
			return false
		}
		text := k.Text()
		hasContent := strings.TrimSpace(text) != "" || len(pv.media) > 0 || len(pv.attachments) > 0 || len(pv.selectedSkills) > 0 || len(pv.mentions) > 0
		if pv.creating.creatingSession || pv.transUI.Busy {
			return true
		}
		_, sideChat := companionui.ParseSideChatCommand(text)
		if composerSendBlockReason != "" && !sideChat {
			return true
		}
		if !hasContent {
			if !fc.isDraft && sv != nil && len(sv.Sched.QueuedTurns) > 0 {
				a.agentSteerFirstQueuedTurn(blk.ID)
			}
			return true
		}
		if fc.running && !fc.isDraft {
			fc.fireAlternate(text)
		} else {
			fc.fireSend(text)
		}
		return true
	}
	if agentComposerSubmitKey(k, fc.vpFlags.touchTargets) {
		text := k.Text()
		hasContent := strings.TrimSpace(text) != "" || len(pv.media) > 0 || len(pv.attachments) > 0 || len(pv.selectedSkills) > 0 || len(pv.mentions) > 0
		if !hasContent || pv.creating.creatingSession || pv.transUI.Busy {
			return true
		}
		_, sideChat := companionui.ParseSideChatCommand(text)
		if composerSendBlockReason != "" && !sideChat {
			return true
		}
		fc.fireSend(text)
		return true
	}
	return false
}

func (a *app) renderAgentUnifiedComposerCardContents(
	c *ui.Context, fc *composerRenderCtx, card ui.Element, fileDragOver bool,
) (agentComposerTrigger, []agentComposerPopupItem) {
	t, p, tones, surf, tx := fc.t, fc.p, fc.tones, fc.surf, fc.tx
	blk, pv, sv, proj := fc.blk, fc.pv, fc.sv, fc.proj
	effModel, shownEffort := fc.effModel, fc.shownEffort
	running, isDraft, disableMotion := fc.running, fc.isDraft, fc.disableMotion
	shortKB, compactKB, touchTargets := fc.vpFlags.shortKB, fc.vpFlags.compactKB, fc.vpFlags.touchTargets

	deckArgs := agentComposerDeckArgs{
		t: t, p: p, tones: tones, surf: surf, tx: tx, m: kit.Metrics(a.density == 1),
		blk: blk, pv: pv, sv: sv, projectRoot: proj.RootPath,
		effModel: effModel, shownEffort: shownEffort,
		running: running, disableMotion: disableMotion,
	}
	a.approvals().RenderPendingRequestDeck(c, a.approvalDeckArgs(deckArgs))
	a.renderAgentQueuedTurnsDeck(c, deckArgs)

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
	} else if fc.hasPendingReq {
		inputBody.Padding(12, 14, 10, 14).Gap(6)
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
	var trig agentComposerTrigger
	var trigItems []agentComposerPopupItem
	inputBody.Children(func() {
		if dragOver {
			renderAgentComposerDropOverlay(c, p, surf, tx, sessionOver)
		}
		a.renderAgentComposerChips(c, deckArgs)
		a.renderAgentComposerVoiceAndModalityNotices(c, p, surf, tx, blk, pv, effModel)

		fc.offeredSuggestion = a.agentOfferedPromptSuggestion(blk, pv, sv, running, isDraft)
		fc.basePlaceholder = tx.AgentComposerPlaceholder()
		if blk != nil && blk.SessionID != "" {
			if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.IsSideChat() {
				fc.basePlaceholder = tx.AgentSideChatComposerPlaceholder()
			}
		} else if kit.IsDraftSideChatBlock(blk) {
			fc.basePlaceholder = tx.AgentSideChatComposerPlaceholder()
		}
		fc.placeholderText = fc.basePlaceholder
		if fc.offeredSuggestion != "" {
			fc.placeholderText = fc.offeredSuggestion
		}
		compactBtnSize := kit.WorkspaceControlSize(c, 36)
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
	return trig, trigItems
}
