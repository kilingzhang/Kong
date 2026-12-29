package chat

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
	T                 *ui.Theme
	P                 kit.Palette
	Tones             kit.AgentTones
	Surf              kit.AgentSurfaceSpec
	Tx                locales.Messages
	Blk               *kit.UIBlock
	Pv                *PaneView
	Sv                *SessionView
	Proj              agentproto.Project
	HasProj           bool
	effEngine         string
	EffModel          string
	ShownEffort       string
	effSandbox        string
	ultraPromptMode   string
	ultraActive       bool
	Running           bool
	isDraft           bool
	DisableMotion     bool
	hasPendingReq     bool
	vpFlags           composerViewportFlags
	barHeight         float32
	iconTarget        float32
	compactBtnSize    float32
	availAboveKB      float32
	look              composerLook
	hive              composerHive
	flow              composerFlow
	composerMorph     float32
	cardRadius        float32
	offeredSuggestion string
	basePlaceholder   string
	placeholderText   string
	ref               AgentSessionReference
	local             *agentComposerSmartLocal
	fireSend          func(string)
	fireWithMode      func(string, bool)
	fireAlternate     func(string)
}

func (a *Controller) applyComposerSendFeedback(c *ui.Context, fc *composerRenderCtx, card ui.Element) {
	t, p, pv := fc.T, fc.P, fc.Pv
	if fc.DisableMotion || !a.Host.IsOverdriveMotion(c) {
		if fc.DisableMotion && !pv.LastSendAt.IsZero() {
			pv.LastSendAt = time.Time{}
		}
		return
	}
	if !pv.LastSendAt.IsZero() {
		raw := c.Now().Sub(pv.LastSendAt).Seconds() / 0.22
		if raw >= 0 && raw < 1 {
			primary, secondary, tertiary := kit.PixelAccents(t.Dark, p)
			u := float32(1 - math.Pow(1-raw, 3))
			fade := float32(1 - raw)
			energy := a.Host.HD2DEnergyScale(c)
			if dx, dy, active := kit.HD2DMicroShakeOffset(c.Now(), pv.LastSendAt, 1.15, fc.DisableMotion); active {
				card.Translate(dx, dy)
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
			pv.LastSendAt = time.Time{}
		}
	}
}

func (a *Controller) renderComposerAttachButton(c *ui.Context, fc *composerRenderCtx, size float32) {
	p, tones, surf, tx, blk, pv := fc.P, fc.Tones, fc.Surf, fc.Tx, fc.Blk, fc.Pv
	attachR, icon := float32(7), kit.AgentPaperclipIcon
	if fc.vpFlags.compactCapsuleInline || fc.look == composerLookPill {
		attachR = size / 2
	}
	if fc.look == composerLookPill {
		icon = kit.NewTabIcon
	}
	attachBtn := ui.ButtonBase(c.Key("attach-btn-"+blk.ID)).
		Size(size, size).Radius(attachR).Center().Shrink(0).
		Label(tx.AgentAttachFiles()).Tooltip(tx.AgentAttachFiles())
	if attachBtn.Pressed() {
		attachBtn.Background(p.Pressed)
	} else if attachBtn.Hovered() {
		attachBtn.Background(surf.RowHover)
	}
	kit.ApplyHoverColorTransition(c, attachBtn)
	kit.ApplyTouchPressScale(c, attachBtn, 0.94, fc.DisableMotion)
	attachCol := tones.Secondary
	if len(pv.Media) > 0 || len(pv.Attachments) > 0 {
		attachCol = p.Accent
	}
	attachBtn.Children(func() {
		icon.StandardView(c, attachCol)
	})
	a.Host.BindPlatformAttachmentPicker(c, p, attachBtn, blk.ID)
}

func (a *Controller) renderComposerTouchPlusButton(c *ui.Context, fc *composerRenderCtx, size float32) {
	p, tones, surf, tx, blk, pv := fc.P, fc.Tones, fc.Surf, fc.Tx, fc.Blk, fc.Pv
	if !a.Host.UseTouchUI(c) {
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
	kit.ApplyTouchPressScale(c, plusBtn, 0.92, fc.DisableMotion)
	plusBtn.Children(func() {
		kit.NewTabIcon.StandardView(c, tones.Secondary)
	})
	insertTrigger := func(ch string) {
		prefix := ""
		if pv.Draft != "" && !strings.HasSuffix(pv.Draft, " ") && !strings.HasSuffix(pv.Draft, "\n") {
			prefix = " "
		}
		pos := utf8.RuneCountInString(pv.Draft)
		pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: pos, End: pos, Text: prefix + ch}
		pv.CompFocus.ComposerFocused = true
		pv.CompFocus.ComposerHandle.Focus(c)
		a.Host.InvalidateAllWindows()
	}
	if kit.IsPhoneWorkspace(c) {
		plusOpen := ui.Local(c.Root(), composerPlusOpenKey{blockID: blk.ID}, func() bool { return false })
		kit.BindTouchClick(c, plusBtn, func() {
			a.Host.TouchHapticSelection(c)
			*plusOpen = !*plusOpen
		})
		kit.PhonePopoverOrSheet(c, plusBtn, kit.PhonePopoverSheetOpts{Key: "composer-plus-sheet-" + blk.ID, Open: plusOpen, Title: tx.AgentComposerActionsLabel(),
			SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder}, func(_ ui.Element, _ bool) {
			type plusSheetAction struct {
				Key   string
				badge string
				Label string
				run   func()
			}
			acts := []plusSheetAction{
				{Key: "mention", badge: "@", Label: tx.AgentComposerMentionFile(), run: func() { insertTrigger("@") }},
				{Key: "task", badge: "#", Label: tx.AgentComposerMentionTask(), run: func() { insertTrigger("#") }},
				{Key: "skill", badge: "$", Label: tx.AgentComposerUseSkill(), run: func() { insertTrigger("$") }},
				{Key: "slash", badge: "/", Label: tx.AgentComposerSlashCommand(), run: func() { insertTrigger("/") }},
			}
			ui.Column(c).FillWidth().Gap(4).Padding(4, 0, 8, 0).Children(func() {
				for _, act := range acts {
					item := act
					row := ui.ButtonBase(c.Key("composer-plus-act-"+blk.ID+"-"+item.Key)).
						FillWidth().Height(48).Padding(0, 14).Radius(12).Gap(12).
						AlignItems(ui.Center).Justify(ui.Start).
						Background(p.SurfaceSubtle).Border(0.5, p.Border).
						Label(item.Label)
					if row.Pressed() {
						row.Background(p.Pressed)
					}
					kit.ApplyTouchPressScale(c, row, 0.97, fc.DisableMotion)
					row.Children(func() {
						ui.Box(c).Size(28, 28).Radius(8).Center().Shrink(0).
							Background(p.Accent.Alpha(0.12)).Children(func() {
							ui.Text(c, item.badge).Font(a.Host.MonoFontFamily()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Accent).SingleLine()
						})
						ui.Text(c, item.Label).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Grow(1).MinWidth(0)
					})
					row.OnClick(func() {
						a.Host.TouchHapticSelection(c)
						*plusOpen = false
						item.run()
					})
				}
			})
		})
	} else {
		plusBtn.Menu(func(menu *ui.Menu) {
			if !a.Host.IsDesktopPlatform() {
				if menu.Item(tx.AgentAttachPhotos()).Chosen() {
					a.Host.AgentPickImages(blk.ID, false)
				}
				if menu.Item(tx.AgentAttachTakePhoto()).Chosen() {
					a.Host.AgentPickImages(blk.ID, true)
				}
				if menu.Item(tx.AgentAttachFiles()).Chosen() {
					a.AgentOpenAttachmentPicker(blk.ID)
				}
			} else if menu.Item(tx.AgentAttachFiles()).Chosen() {
				a.AgentOpenAttachmentPicker(blk.ID)
			}
			menu.Separator()
			if menu.Item("@  " + tx.AgentComposerMentionFile()).Chosen() {
				insertTrigger("@")
			}
			if menu.Item("#  " + tx.AgentComposerMentionTask()).Chosen() {
				insertTrigger("#")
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

// renderComposerSuggestionAccept draws the button that takes the suggestion
// into the field. It is hitHeight tall for a finger, and looks as tall as
// chipHeight.
func (a *Controller) renderComposerSuggestionAccept(c *ui.Context, fc *composerRenderCtx, chipHeight, hitHeight float32) {
	p, tones, surf, tx, blk, pv := fc.P, fc.Tones, fc.Surf, fc.Tx, fc.Blk, fc.Pv
	touchSug := kit.UsesTouchControls(c)
	pillPadX := float32(7)
	pillRadius := float32(6)
	pillFontSize := kit.FontCaption
	pillBg := surf.SegmentTrackBg
	pillBorder := tones.CardBorder
	pillTextCol := tones.Secondary
	if touchSug {
		pillPadX = 10
		pillRadius = chipHeight / 2
		pillFontSize = kit.FontLabel
		pillBg = p.Accent.Alpha(0.11)
		pillBorder = p.Accent.Alpha(0.24)
		pillTextCol = p.Accent
	}
	acceptBtn := ui.ButtonBase(c.Key("composer-accept-suggestion-" + blk.ID)).
		Height(max(chipHeight, hitHeight)).Radius(pillRadius).Center().Shrink(0).
		Label(tx.AgentPromptSuggestionAcceptAction())
	if !touchSug {
		acceptBtn.Tooltip(tx.AgentPromptSuggestionAcceptHint())
	}
	if acceptBtn.Pressed() {
		pillBg = p.Pressed
	} else if kit.TouchHover(c, acceptBtn) {
		pillBg = surf.RowHover
	}
	kit.ApplyTouchPressScale(c, acceptBtn, 0.96, fc.DisableMotion)
	acceptBtn.Children(func() {
		chip := ui.Row(c.Key("chip")).Height(chipHeight).Padding(0, pillPadX).Radius(pillRadius).Center().Shrink(0).
			Border(0.75, pillBorder).Background(pillBg)
		kit.ApplyHoverColorTransition(c, chip)
		chip.Children(func() {
			pillLabel := tx.AgentPromptSuggestionTabPill()
			if touchSug {
				pillLabel = tx.AgentPromptSuggestionTouchPill()
			}
			ui.Text(c, pillLabel).FontSize(pillFontSize).FontWeight(kit.WeightMedium).TextColor(pillTextCol).SingleLine()
		})
	})
	suggested := fc.offeredSuggestion
	kit.BindTouchClick(c, acceptBtn, func() {
		a.Host.TouchHapticSelection(c)
		pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: suggested}
		pv.CompFocus.ComposerHandle.Focus(c)
		a.Host.InvalidateAllWindows()
	})
}

// composerSuggestionChipHeight is how tall the suggestion buttons look next to
// buttons of actionHeight.
func composerSuggestionChipHeight(c *ui.Context, actionHeight float32) float32 {
	if kit.UsesTouchControls(c) {
		return max(26, min(actionHeight-4, float32(30)))
	}
	return 22
}

func (a *Controller) renderComposerSuggestionChips(c *ui.Context, fc *composerRenderCtx, actionHeight float32) {
	p, tones, surf, tx, blk, sv := fc.P, fc.Tones, fc.Surf, fc.Tx, fc.Blk, fc.Sv
	pillH := composerSuggestionChipHeight(c, actionHeight)
	a.renderComposerSuggestionAccept(c, fc, pillH, pillH)
	if kit.UsesTouchControls(c) && sv != nil && sv.PromptSuggestion != nil && blk != nil && blk.SessionID != "" {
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
		kit.ApplyHoverColorTransition(c, dismissBtn)
		kit.ApplyTouchPressScale(c, dismissBtn, 0.92, fc.DisableMotion)
		dismissBtn.Children(func() { kit.CloseIcon.StandardView(c, tones.Secondary) })
		kit.BindTouchClick(c, dismissBtn, func() {
			a.Host.TouchHapticLight(c)
			a.agentDismissPromptSuggestion(sessID, turnID)
			a.Host.InvalidateAllWindows()
		})
	}
}

// chatMenu attaches the menu of the chat to a button of the message box. It is
// nil where the box has none to show, and while the user types.
func (fc *composerRenderCtx) chatMenu(a *Controller) composerChatMenu {
	if fc.takesOver() || fc.look == composerLookPill || a.Host.Viewport().KeyboardOpen {
		return nil
	}
	return a.Host.PhoneChatMenu(fc.Blk)
}

type composerChatMenu func(c *ui.Context, p kit.Palette, btn ui.Element)

// renderComposerChatMenu draws the button for what can be done with the chat.
// It has the place of Send while there is nothing to send.
func (a *Controller) renderComposerChatMenu(c *ui.Context, fc *composerRenderCtx, size float32, attach composerChatMenu) {
	label := fc.Tx.LayoutPaneActions()
	btn := ui.ButtonBase(c.Key("composer-chat-menu-"+fc.Blk.ID)).Size(size, size).Radius(size / 2).Center().Shrink(0).
		Role(ui.RoleButton).Label(label).Tooltip(label)
	btn.Children(func() {
		side := min(size, float32(36))
		vis := ui.Box(c).Size(side, side).Radius(side / 2).Center()
		if btn.Pressed() {
			vis.Background(fc.P.Pressed)
		} else if kit.TouchHover(c, btn) {
			vis.Background(fc.Surf.RowHover)
		}
		kit.ApplyTouchPressScaleTarget(c, btn, vis, 0.9, fc.DisableMotion)
		vis.Children(func() { (kit.IconRef{Symbol: "ellipsis"}).StandardView(c, fc.Tones.Secondary) })
	})
	attach(c, fc.P, btn)
}

func (a *Controller) renderComposerPrimaryAction(c *ui.Context, fc *composerRenderCtx, actionHeight float32, showSuggestionButtons, popupOpenNow bool) {
	p, tones, surf, tx, blk, pv, sv := fc.P, fc.Tones, fc.Surf, fc.Tx, fc.Blk, fc.Pv, fc.Sv
	hasContent := agentHasSendableContent(pv)
	menu := fc.chatMenu(a)
	if menu != nil && (hasContent || fc.Running) {
		a.renderComposerChatMenu(c, fc, actionHeight, menu)
	}
	if fc.Running && !fc.takesOver() {
		a.renderAgentRunningActionCluster(c, agentRunningClusterArgs{
			P: p, Tx: tx, Blk: blk, Pv: pv, local: fc.local,
			actionSize: actionHeight, hasContent: hasContent, DisableMotion: fc.DisableMotion,
			fireWithMode: fc.fireWithMode,
		})
		return
	}
	if showSuggestionButtons && fc.offeredSuggestion != "" && !popupOpenNow {
		a.renderComposerSuggestionChips(c, fc, actionHeight)
	}
	canResume, resumeTurn := false, false
	if !fc.isDraft && !fc.takesOver() {
		canResume, resumeTurn, _ = a.AgentSessionResumeState(blk, sv)
	}
	composerEngine := a.effectivePaneEngine(blk, pv)
	composerSID := a.paneExecutionServerID(blk, pv)
	sendBlockReason := a.Host.AntigravitySendBlockReason(tx, composerSID, composerEngine, fc.EffModel)
	_, isSideChatDraft := companionui.ParseSideChatCommand(pv.Draft)
	blockedByProvider := sendBlockReason != "" && !isSideChatDraft

	resourcePaused := false
	if blk != nil && blk.SessionID != "" {
		resourceSession, _ := a.AgentFindSession(blk.SessionID)
		resourcePaused = resourceSession.ResourcePaused()
	}
	showContinue := canResume && (!hasContent || resourcePaused)
	var btnEnabled bool
	btnLabel := tx.AgentSend()
	btnTooltip := tx.AgentSend() + agentComposerSubmitHint(c)
	if showContinue {
		btnEnabled = (resourcePaused || !blockedByProvider) && !pv.Creating.CreatingSession && (sv == nil || (!sv.Hydration.Hydrating && sv.RewindInFlight == 0 && len(sv.Sched.QueueOpInFlight) == 0))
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
		btnEnabled = hasContent && !pv.Creating.CreatingSession && !blockedByProvider && !resourcePaused
		if blockedByProvider {
			btnTooltip = sendBlockReason
		}
	}
	if fc.hive.on {
		btnEnabled, btnTooltip = a.hiveReady(fc, pv.Draft), tx.AgentSend()+agentComposerSubmitHint(c)
	} else if fc.flow.on {
		btnEnabled, btnLabel = a.flowReady(fc, pv.Draft) && !blockedByProvider, tx.FlowStart()
		if !blockedByProvider {
			btnTooltip = tx.FlowStart() + agentComposerSubmitHint(c)
		}
	}
	if menu != nil && !hasContent && !showContinue {
		a.renderComposerChatMenu(c, fc, actionHeight, menu)
		return
	}
	fg := surf.SendDisabledFg
	if btnEnabled {
		fg = p.AccentOnSolid
	}
	sendBtn := ui.ButtonBase(c.Key("composer-send-"+blk.ID)).Size(actionHeight, actionHeight).Radius(actionHeight / 2).
		Center().Shrink(0).Label(btnLabel).
		Tooltip(btnTooltip).Disabled(!btnEnabled)
	visualSize := actionHeight
	if (fc.vpFlags.compactCapsuleInline || a.Host.UseTouchUI(c)) && actionHeight > 36 {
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
	if fc.DisableMotion {
		sendReady = sendBtn.Jump("send-ready", kit.BoolToFloat(btnEnabled))
	} else {
		sendReady = sendBtn.AnimateTo("send-ready", kit.BoolToFloat(btnEnabled), ui.Animation{Duration: 150 * time.Millisecond, Ease: kit.MotionEaseOut})
	}
	liveBg := surf.SendDisabledBg.Mix(activeBg, sendReady)
	renderSendIcon := func() {
		if showContinue {
			kit.ApplyIconSwapTransition(c, kit.PlayIcon.StandardView(c, fg)).Translate(0.5, 0)
		} else {
			kit.ApplyIconSwapTransition(c, kit.AgentSendIcon.StandardView(c, fg))
		}
	}
	sendBtn.Children(func() {
		circle := ui.Box(c).Size(visualSize, visualSize).Radius(visualSize / 2).Center().Background(liveBg)
		if !btnEnabled {
			if a.Host.Material() == 0 {
				circle.Border(0.5, tones.CardBorder)
			}
		} else {
			circle.InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.28))
			kit.ApplyInteractivePressScaleTarget(c, sendBtn, circle, 0.94, 0.92, fc.DisableMotion)
			if !sendBtn.Pressed() && !fc.DisableMotion && !pv.LastSendAt.IsZero() {
				ms := c.Now().Sub(pv.LastSendAt).Seconds() * 1000
				if ms >= 0 && ms < 210 {
					u := kit.MotionEaseBackOut(float32(ms / 210))
					sc := 0.93 + 0.07*u
					circle.Scale(sc, sc)
					c.AnimationFrame()
				}
			}
		}
		circle.Children(renderSendIcon)
	})
	continuePrompt := tx.AgentContinuePrompt()
	triggerSend := func() {
		if !btnEnabled {
			return
		}
		a.Host.TouchHapticMedium(c)
		if showContinue {
			if !fc.DisableMotion {
				pv.LastSendAt = c.Now()
			} else {
				pv.LastSendAt = time.Time{}
			}
			a.agentResumeSession(blk.ID, continuePrompt)
			return
		}
		if pv.TransUI.Busy && !fc.takesOver() {
			return
		}
		fc.fireSend(pv.Draft)
	}
	kit.BindTouchClickEnabled(c, sendBtn, btnEnabled, triggerSend)
}

func (a *Controller) configureComposerTextAreaSizing(c *ui.Context, fc *composerRenderCtx, inSlot, in ui.Element) {
	pv := fc.Pv
	if fc.isDraft {
		if fc.vpFlags.shortKB {
			in.Lines(1, 3).MinHeight(26)
		} else {
			in.Lines(2, 7).MinHeight(kit.WorkspaceControlSize(c, 46))
		}
		pv.Cosmos.ObserveDraft(c.Now(), len(pv.Draft), fc.DisableMotion || a.Host.Viewport().KeyboardOpen)
		return
	}
	if fc.vpFlags.compactCapsuleInline {
		in.Lines(1, 1).MinHeight(fc.compactBtnSize)
		return
	}
	if fc.look == composerLookPill {
		lines := 8
		if a.Host.Viewport().KeyboardOpen && fc.availAboveKB < 370 {
			lines = 3
		}
		shown := 1
		if fc.offeredSuggestion != "" && pv.Draft == "" {
			_, line := c.MeasureText(0, ui.Span{Text: "A", Size: a.Host.ContentFontSize()})
			shown = max(1, min(lines, int(math.Round(float64(a.composerSuggestionHeight(c, fc, inSlot)/line)))))
		}
		in.Lines(shown, lines)
		return
	}
	if a.Host.Viewport().DockedComposer && a.Host.Viewport().IsCompactOrShort() {
		if pv.CompFocus.ComposerExpanded {
			switch {
			case fc.vpFlags.shortKB:
				in.Lines(3, 5).MinHeight(52)
			case a.Host.Viewport().KeyboardOpen && fc.availAboveKB < 370:
				in.Lines(5, 7).MinHeight(96)
			case a.Host.Viewport().KeyboardOpen:
				in.Lines(6, 9).MinHeight(118)
			default:
				in.Lines(6, 12).MinHeight(120)
			}
		} else {
			var baseMinH float32
			var maxLines int
			switch {
			case fc.vpFlags.shortKB && ((fc.Sv != nil && (len(fc.Sv.Sched.QueuedTurns) > 0 || len(fc.Sv.Sched.PendingSystemEvents) > 0)) || fc.hasPendingReq):
				baseMinH, maxLines = 22, 1
			case fc.vpFlags.shortKB || (a.Host.Viewport().KeyboardOpen && fc.availAboveKB < 220):
				baseMinH, maxLines = 24, 2
			case a.Host.Viewport().IsShort():
				baseMinH, maxLines = 26, 3
			case a.Host.Viewport().KeyboardOpen && fc.availAboveKB < 370:
				baseMinH, maxLines = 26, 3
			case a.Host.Viewport().KeyboardOpen:
				baseMinH, maxLines = 26, 4
			default:
				baseMinH, maxLines = 28, 5
			}
			if fc.offeredSuggestion != "" && pv.Draft == "" {
				phH := a.composerSuggestionHeight(c, fc, inSlot)
				maxPhH := float32(66)
				if fc.vpFlags.shortKB || a.Host.Viewport().KeyboardOpen {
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

// composerSuggestionHeight is how tall the offered suggestion is in the field.
func (a *Controller) composerSuggestionHeight(c *ui.Context, fc *composerRenderCtx, inSlot ui.Element) float32 {
	estW := inSlot.LayoutBounds().W
	if estW < 120 {
		winW, _ := c.Size()
		estW = max(200, winW-48)
	}
	type measureKey struct{ blockID string }
	type measured struct {
		text     string
		wBucket  int
		fontSize float32
		h        float32
	}
	fontSz := a.Host.ContentFontSize()
	wBucket := int(estW + 0.5)
	m := ui.Local(c.Root(), measureKey{blockID: fc.Blk.ID}, func() measured { return measured{} })
	if m.text != fc.offeredSuggestion || m.wBucket != wBucket || m.fontSize != fontSz {
		if m.text != fc.offeredSuggestion {
			c.AnimationFrame() // its button takes room from the field in this frame
		}
		_, h := c.MeasureText(estW, ui.Span{Text: fc.offeredSuggestion, Size: fontSz})
		*m = measured{text: fc.offeredSuggestion, wBucket: wBucket, fontSize: fontSz, h: h}
	}
	return m.h
}

func (a *Controller) applyComposerPointerAndFocusGlow(c *ui.Context, fc *composerRenderCtx, inputBody, card, in ui.Element) {
	t, p, pv := fc.T, fc.P, fc.Pv
	composerCursor := ui.CursorDefault
	if kit.EffectiveNoHover(c) || !inputBody.Hovered() {
		pv.CompFocus.composerPtrOver = false
		pv.CompFocus.composerPtrSettled = false
	} else if !pv.CompFocus.composerPtrSettled {
		px, py, ok := inputBody.PointerPosition()
		now := c.Now()
		if !pv.CompFocus.composerPtrOver {
			pv.CompFocus.composerPtrOver = true
			pv.CompFocus.composerPtrX = px
			pv.CompFocus.composerPtrY = py
			pv.CompFocus.composerPtrMovedAt = now
			c.After(composerCursorDwell)
		} else {
			dx := px - pv.CompFocus.composerPtrX
			dy := py - pv.CompFocus.composerPtrY
			if ok && dx*dx+dy*dy > 3.5*3.5 {
				pv.CompFocus.composerPtrX = px
				pv.CompFocus.composerPtrY = py
				pv.CompFocus.composerPtrMovedAt = now
				c.After(composerCursorDwell)
			} else if elapsed := now.Sub(pv.CompFocus.composerPtrMovedAt); elapsed >= composerCursorDwell {
				pv.CompFocus.composerPtrSettled = true
			} else {
				c.After(composerCursorDwell - elapsed)
			}
		}
	}
	if in.Pressed() {
		pv.CompFocus.composerPtrSettled = true
	}
	if pv.CompFocus.composerPtrSettled {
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
		borderW := float32(1)
		borderCol := p.Accent.Alpha(0.68)
		if focusStrength > 0.05 {
			borderCol = p.Accent.Alpha(0.88)
		}
		card.Border(borderW, borderCol)
	} else if fc.hive.on {
		card.Border(1, p.Accent.Alpha(.4+.25*focusStrength))
	} else {
		kit.ApplyHD2DCrystalRim(card, t.Dark, c.Preferences().HighContrast, p, fc.cardRadius, focusStrength)
		// Border width participates in layout. Keep it fixed across focus
		// states so a focused side composer cannot grow taller than the main
		// composer; focus remains visible through color, rim, and glow.
		card.BorderWidth(1, 1, 1, 1)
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
			glowAlpha := kit.MapBoolFloat(t.Dark, 0.08, 0.045) * glowStrength
			pt.Clip(r, cardRadius, func() {
				kit.DrawHD2DGlow(pt, r.X+22, r.Y+16, 42, primary, glowAlpha)
				kit.DrawHD2DGlow(pt, r.X+r.W-24, r.Y+r.H-16, 42, tertiary, glowAlpha)
				if fc.vpFlags.dragOver || fc.ultraActive {
					inset := ui.Rect{X: r.X + 4, Y: r.Y + 4, W: max(0, r.W-8), H: max(0, r.H-8)}
					kit.DrawPixelCornerBrackets(pt, inset, 6, 1, tertiary.Alpha(0.24*glowStrength))
				}
			})
		})
	}
}

func (a *Controller) handleComposerTextKey(
	c *ui.Context, fc *composerRenderCtx, k ui.TextKey, popupOpen bool,
	trig AgentComposerTrigger, trigItems []AgentComposerPopupItem,
) bool {
	tx, blk, pv, sv := fc.Tx, fc.Blk, fc.Pv, fc.Sv
	if a.Host.Voice().BlocksSubmission(blk.ID) {
		if k.Key == ui.KeyEscape {
			if a.Host.Voice().IsDictating(blk.ID) {
				a.Host.Voice().CancelVoiceDictation(blk.ID)
			} else {
				a.Host.Voice().CancelVoiceRecord(blk.ID)
			}
			return true
		}
		if agentComposerSubmitKey(k, fc.vpFlags.touchTargets) || AgentComposerAlternateSubmitKey(k, fc.vpFlags.touchTargets) {
			if a.Host.Voice().DictationPhase(blk.ID) == voiceui.PhaseRecording {
				a.Host.Voice().FinishVoiceDictation(blk.ID)
			} else if a.Host.Voice().VoiceIsRecording(blk.ID) {
				a.Host.Voice().FinishVoiceRecord(blk.ID)
			}
			return true
		}
		return true
	}
	if k.Key == ui.KeyEscape {
		if popupOpen {
			fc.local.dismiss(trig)
			pv.TriggerUI.ComposerTriggerKind = ""
			pv.TriggerUI.composerTriggerIdx = 0
			pv.TriggerUI.composerTriggerShown = ""
			return true
		}
		if pv.SkillCard.Open {
			pv.SkillCard.closeAtPointer()
			fc.local.skillCardHovered = false
			return true
		}
		if fc.hive.on {
			return a.handleComposerHiveKey(fc, k)
		}
		if fc.flow.on {
			return a.handleComposerFlowKey(fc, k)
		}
		if k.Mods == 0 && !fc.Running && fc.offeredSuggestion != "" && k.Text() == "" && sv != nil && sv.PromptSuggestion != nil {
			a.agentDismissPromptSuggestion(blk.SessionID, sv.PromptSuggestion.TurnID)
			k.SetText("")
			return true
		}
		if k.Mods == 0 && !fc.Running && strings.TrimSpace(k.Text()) == "" && kit.IsDraftSideChatBlock(blk) && a.Host.IsUntouchedDraftSideChat(blk) {
			if a.Host.CloseRightPanelSubBlock(blk.ID) {
				return true
			}
		}
		return false
	}
	if popupOpen && k.Mods == 0 {
		switch k.Key {
		case ui.KeyUp:
			if len(trigItems) > 0 {
				pv.TriggerUI.composerTriggerIdx = (pv.TriggerUI.composerTriggerIdx - 1 + len(trigItems)) % len(trigItems)
			}
			return true
		case ui.KeyDown:
			if len(trigItems) > 0 {
				pv.TriggerUI.composerTriggerIdx = (pv.TriggerUI.composerTriggerIdx + 1) % len(trigItems)
			}
			return true
		case ui.KeyTab, ui.KeyEnter:
			if fc.vpFlags.touchTargets && k.Key == ui.KeyEnter {
				return false
			}
			if len(trigItems) > 0 {
				chosen := trigItems[pv.TriggerUI.composerTriggerIdx]
				if cmd, ok := agentBuiltinSlashCommand(string(chosen.SlashID)); ok && !cmd.takesArgument {
					k.SetText("")
					pv.Draft = ""
				}
				a.acceptAgentComposerPopupItem(c, AgentComposerTriggerArgs{
					Blk: blk, Pv: pv, Proj: fc.Proj,
					EffModel: fc.EffModel, ShownEffort: fc.ShownEffort, effSandbox: fc.effSandbox,
					Trig: trig, Item: chosen, fromKey: true,
				})
			}
			return true
		}
	}
	if !popupOpen && k.Key == ui.KeyTab && k.Mods == 0 && fc.offeredSuggestion != "" && k.Text() == "" {
		pv.TriggerUI.PendingTextReplace = nil
		k.SetText(fc.offeredSuggestion)
		pv.Draft = fc.offeredSuggestion
		return true
	}
	if fc.hive.on {
		return a.handleComposerHiveKey(fc, k)
	}
	if fc.flow.on {
		return a.handleComposerFlowKey(fc, k)
	}
	composerEngine := a.effectivePaneEngine(blk, pv)
	composerSID := a.paneExecutionServerID(blk, pv)
	composerSendBlockReason := a.Host.AntigravitySendBlockReason(tx, composerSID, composerEngine, fc.EffModel)
	if AgentComposerAlternateSubmitKey(k, fc.vpFlags.touchTargets) {
		if fc.hasPendingReq {
			return false
		}
		text := k.Text()
		hasContent := AgentHasSendableComposerContent(text, pv)
		if pv.Creating.CreatingSession || pv.TransUI.Busy {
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
		if fc.Running && !fc.isDraft {
			fc.fireAlternate(text)
		} else {
			fc.fireSend(text)
		}
		return true
	}
	if agentComposerSubmitKey(k, fc.vpFlags.touchTargets) {
		text := k.Text()
		hasContent := AgentHasSendableComposerContent(text, pv)
		if !hasContent || pv.Creating.CreatingSession || pv.TransUI.Busy {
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

// padComposerBody gives the text and the buttons of the message box their room.
func (a *Controller) padComposerBody(c *ui.Context, fc *composerRenderCtx, body ui.Element) {
	top, right, bottom, left, gap := float32(26), float32(14), float32(22), float32(14), float32(10)
	switch vp := a.Host.Viewport(); {
	case fc.look == composerLookPill:
		top, right, bottom, left, gap = composerPillPad, composerPillPad, composerPillPad, composerPillPad, 6
	case fc.vpFlags.shortKB:
		top, right, bottom, left, gap = 6, 10, 4, 10, 2
	case fc.vpFlags.compactKB:
		top, right, bottom, left, gap = 8, 12, 6, 12, 3
	case !fc.isDraft && vp.DockedComposer && vp.IsCompactOrShort():
		m := fc.composerMorph
		top, right, bottom, left, gap = 4+6*m, 4+8*m, 4+4*m, 4+8*m, 4*m
	case fc.vpFlags.touchTargets:
		top, right, bottom, left, gap = 10, 12, 8, 12, 4
	case fc.hasPendingReq:
		top, bottom, gap = 12, 10, 6
	case fc.Sv != nil && (len(fc.Sv.Sched.QueuedTurns) > 0 || len(fc.Sv.Sched.PendingSystemEvents) > 0):
		top, bottom, gap = 14, 14, 8
	}
	// The row of people takes the room above the text.
	hive := kit.BoolToFloat(fc.hive.on)
	if fc.DisableMotion {
		hive = body.Jump("hive", hive)
	} else {
		hive = body.AnimateTo("hive", hive, kit.MotionDisclosureAnimForMode(kit.MotionContextMode(c)))
	}
	top += (min(top, 11) - top) * hive
	body.Padding(top, right, bottom, left).Gap(gap)
}

func (a *Controller) renderAgentUnifiedComposerCardContents(
	c *ui.Context, fc *composerRenderCtx, card ui.Element, fileDragOver bool,
) (AgentComposerTrigger, []AgentComposerPopupItem) {
	t, p, tones, surf, tx := fc.T, fc.P, fc.Tones, fc.Surf, fc.Tx
	blk, pv, sv, proj := fc.Blk, fc.Pv, fc.Sv, fc.Proj
	effModel, shownEffort := fc.EffModel, fc.ShownEffort
	running, isDraft, disableMotion := fc.Running, fc.isDraft, fc.DisableMotion
	shortKB := fc.vpFlags.shortKB

	deckArgs := AgentComposerDeckArgs{
		T: t, P: p, Tones: tones, Surf: surf, Tx: tx,
		Blk: blk, Pv: pv, Sv: sv, ProjectRoot: proj.RootPath,
		EffModel: effModel, ShownEffort: shownEffort,
		Running: running, DisableMotion: disableMotion,
	}
	if !a.isBotChatBlock(blk) { // a bot asks in the chat
		a.Host.Approvals().RenderPendingRequestDeck(c, a.approvalDeckArgs(deckArgs))
	}
	a.renderAgentPendingSystemEventsDeck(c, deckArgs)
	a.renderAgentQueuedTurnsDeck(c, deckArgs)
	a.renderComposerHiveTeam(c, fc)

	inputBody := ui.Column(c.Key("composer-body-" + blk.ID)).FillWidth().MinWidth(0).Role(ui.RoleNone)
	a.padComposerBody(c, fc, inputBody)
	inputBody.ObserveInput(func(ev ui.InputEvent) {
		if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
			pv.CompFocus.composerPtrSettled = true
		}
	})
	if !a.Host.UseTouchUI(c) {
		inputBody.OnClick(func() {
			pv.CompFocus.composerPtrSettled = true
			pv.CompFocus.ComposerHandle.Focus(c)
		})
	}
	ref, sessionDropped := ui.Drop[AgentSessionReference](inputBody)
	_, sessionOver := ui.DragOver[AgentSessionReference](inputBody)
	dragOver := fileDragOver || sessionOver
	var trig AgentComposerTrigger
	var trigItems []AgentComposerPopupItem
	inputBody.Children(func() {
		if dragOver {
			renderAgentComposerDropOverlay(c, p, surf, tx, sessionOver)
		}
		a.renderAgentComposerChips(c, deckArgs)
		a.renderAgentComposerVoiceAndModalityNotices(c, p, surf, tx, blk, pv, effModel)
		a.renderComposerHiveNote(c, fc)
		a.renderComposerFlowNote(c, fc)

		fc.offeredSuggestion = a.agentOfferedPromptSuggestion(blk, pv, sv, running || fc.takesOver() || fc.answers(), isDraft)
		fc.basePlaceholder = tx.AgentComposerPlaceholder()
		if blk != nil && blk.SessionID != "" {
			if sess, ok := a.AgentFindSession(blk.SessionID); ok && sess.IsSideChat() {
				fc.basePlaceholder = tx.AgentSideChatComposerPlaceholder()
			} else if ok && sess.IsBotChat() {
				fc.basePlaceholder = botChatPlaceholder(tx, sess)
			}
		} else if kit.IsDraftSideChatBlock(blk) {
			fc.basePlaceholder = tx.AgentSideChatComposerPlaceholder()
		}
		if fc.hive.on {
			fc.basePlaceholder = a.Host.HiveStart().HivePlaceholder(tx, fc.hive.at)
		} else if fc.flow.on {
			fc.basePlaceholder = a.flowPlaceholder(fc)
		} else if fc.answers() {
			fc.basePlaceholder = fc.flow.ask.Placeholder
		} else if words := a.talkPlaceholder(tx, blk); words != "" {
			fc.basePlaceholder = words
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
		if !fc.vpFlags.compactCapsuleInline && fc.look == composerLookCard {
			a.renderComposerToolbarRow(c, fc, popupOpen)
		}
	})
	return trig, trigItems
}
