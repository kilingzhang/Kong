package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/voice"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	mobileComposerMorphDuration = 220 * time.Millisecond
	mobileFloatingMergeDuration = 240 * time.Millisecond
	mobileFloatingPillH         = float32(40)
)

type mobileComposerPressHoldState struct {
	wasExpanded  bool
	holding      bool
	justReleased bool
}

// mobileComposerCompactResting reports whether the phone docked composer should
// collapse into a sleek single-line capsule (saving both toolbar & context rows
// while reading) and morph smoothly into the full expanded bay upon focus,
// typing, attachments, voice recording/dictation, or pending approval/queue decks.
func (a *app) mobileComposerCompactResting(
	c *ui.Context,
	group ui.Element,
	blk *UIBlock,
	pv *agentPaneView,
	sv *agentSessionView,
	isDraft bool,
) bool {
	if a == nil || c == nil || blk == nil || pv == nil {
		return false
	}
	if isDraft || !a.viewport.DockedComposer || !a.viewport.IsCompactOrShort() {
		return false
	}
	hold := ui.Local(c.Root(), "mobile-composer-press-hold-"+blk.ID, func() mobileComposerPressHoldState {
		return mobileComposerPressHoldState{}
	})
	group.ObserveInput(func(ev ui.InputEvent) {
		switch ev.Kind {
		case ui.InputPointerDown:
			if hold.wasExpanded {
				hold.holding = true
				hold.justReleased = false
			}
		case ui.InputPointerUp:
			if hold.holding {
				hold.holding = false
				hold.justReleased = true
			}
		}
	})
	keepExpanded := func() bool {
		hold.wasExpanded = true
		return false
	}
	if pv.compFocus.composerFocused || a.viewport.KeyboardOpen || pv.compFocus.composerExpanded ||
		pv.pickerUI.modelPickerOpen || pv.reqDeck.contextPopoverOpen || pv.reqDeck.reviewPopoverOpen || pv.skillCard.open ||
		*ui.Local(c.Root(), kit.PhoneActionSheetOpenKey{Key: "attach-picker-sheet-" + blk.ID}, func() bool { return false }) ||
		kit.PhoneSheetActive(c, "attach-picker-sheet-"+blk.ID) ||
		*ui.Local(c.Root(), "composer-plus-open-"+blk.ID, func() bool { return false }) ||
		kit.PhoneSheetActive(c, "composer-plus-sheet-"+blk.ID) ||
		kit.PhoneSheetActive(c, "composer-skill-sheet-"+blk.ID) ||
		kit.PhoneSheetActive(c, "model-effort-sheet-"+blk.ID) ||
		kit.PhoneSheetActive(c, "context-ring-sheet-"+blk.ID) ||
		*ui.Local(c.Root(), agentBottomSheetOpenKey{"sandbox-sheet", &pv.pickerUI.sandboxOverride}, func() bool { return false }) ||
		kit.PhoneSheetActive(c, fmt.Sprintf("sandbox-sheet-%p", &pv.pickerUI.sandboxOverride)) ||
		*ui.Local(c.Root(), agentBottomSheetOpenKey{"bottom-project-sheet", &pv.projectPickerVal}, func() bool { return false }) ||
		kit.PhoneSheetActive(c, fmt.Sprintf("bottom-proj-sheet-%p", &pv.projectPickerVal)) {
		return keepExpanded()
	}
	if strings.TrimSpace(pv.draft) != "" {
		return keepExpanded()
	}
	if len(pv.media) > 0 || len(pv.attachments) > 0 || len(pv.selectedSkills) > 0 || len(pv.mentions) > 0 {
		return keepExpanded()
	}
	if a.voice().VoiceIsRecording(blk.ID) {
		return keepExpanded()
	}
	if sv != nil && (len(sv.PendingRequests) > 0 || len(sv.Sched.QueuedTurns) > 0) {
		return keepExpanded()
	}
	if pv.triggerUI.composerTriggerKind != "" {
		return keepExpanded()
	}
	// Preserve the expanded composer through a pointer press/release cycle inside
	// the composer group (e.g. tapping Sandbox/Project/Model in the bottom strip
	// blurs the text input on PointerDown before OnClick fires on PointerUp).
	if hold.wasExpanded && (hold.holding || hold.justReleased) {
		if hold.justReleased {
			hold.justReleased = false
			c.Invalidate()
		}
		return keepExpanded()
	}
	hold.wasExpanded = false
	hold.holding = false
	hold.justReleased = false
	return true
}

// mobileComposerMorphProgress returns 0 in resting single-line capsule mode and
// 1 in full expanded multi-row mode, animating smoothly over 220ms (or snapping
// immediately when motion is disabled).
func (a *app) mobileComposerMorphProgress(c *ui.Context, host ui.Element, compactResting, disableMotion bool) float32 {
	target := float32(1)
	if compactResting {
		target = 0
	}
	if disableMotion || c.Instant() {
		return host.Jump("mobile-composer-morph", target)
	}
	mode := kit.MotionMode(a.motion)
	anim := ui.Animation{Duration: mobileComposerMorphDuration, Ease: kit.MotionEaseOut}
	switch mode {
	case kit.MotionNatural:
		anim = ui.Animation{Spring: ui.SpringOptions{Duration: 260 * time.Millisecond, Bounce: 0.06, Precision: 0.001}}
	case kit.MotionOverdrive:
		anim = ui.Animation{Spring: ui.SpringOptions{Duration: 200 * time.Millisecond, Bounce: 0.14, Precision: 0.001}}
	}
	return host.AnimateTo("mobile-composer-morph", target, anim)
}

// applyMobileComposerCardChrome applies the animated capsule radius (26pt full
// pill at rest -> 16pt expanded card) and Liquid Glass (or crisp solid fallback)
// surface with soft floating elevation to the phone docked composer card.
func (a *app) applyMobileComposerCardChrome(
	c *ui.Context,
	t *ui.Theme,
	card ui.Element,
	surf kit.AgentSurfaceSpec,
	tones agentTones,
	morph float32,
) float32 {
	radius := 16 + 10*(1-morph)
	card.Radius(radius)
	// The docked phone composer occupies its own Column row below timelineWrap
	// over a solid opaque canvas, so nothing scrolls behind it. Using a crisp
	// opaque raised surface avoids a full-width backdrop-blur pass every frame
	// during chat scrolling while preserving the pill radius and elevation.
	bg := surf.PopoverBg
	bg.A = 255
	card.Background(bg).NoShadow()
	if kit.MobileLiquidGlassActive(c, a.wsCtrl().IsDesktopPlatform(), a.material == 0) {
		shadowAlpha := float32(0.06)
		if t.Dark {
			shadowAlpha = 0.22
		}
		card.Shadow(0, 2, 10, 0, ui.RGBA(0, 0, 0, shadowAlpha))
	} else {
		shadowAlpha := float32(0.05)
		if t.Dark {
			shadowAlpha = 0.16
		}
		card.Shadow(0, 2, 8, 0, ui.RGBA(0, 0, 0, shadowAlpha))
	}
	card.Border(0.75, tones.CardBorder)
	return radius
}

func (a *app) activeSubagentCountForSession(sessID string) int {
	if a == nil || sessID == "" {
		return 0
	}
	count := 0
	for _, s := range a.agent.index.Sessions {
		if s.ArchivedAt != nil || !s.IsSubagent() {
			continue
		}
		if s.Lineage.ParentSessionID == sessID && (s.Status == "running" || s.HasActiveWork()) {
			count++
		}
	}
	return count
}

func (a *app) mobileFloatingBottomInset() float32 {
	if a.viewport.KeyboardOpen {
		return 6
	}
	return 10
}

// mobileFloatingBottomClearance returns extra bottom scroll padding needed so
// the last timeline item stays unobstructed whenever a persistent floating
// status pill (slow op/error notice or active subagents) or translation orb is
// visible while pinned at the bottom.
func (a *app) mobileFloatingBottomClearance(
	c *ui.Context,
	tx locales.Messages,
	blk *UIBlock,
	pv *agentPaneView,
	_ *agentSessionView,
	sessID string,
) float32 {
	if !a.viewport.DockedComposer || pv == nil {
		return 0
	}
	var hasChip, hasSubagents bool
	if sessID != "" {
		hasChip = a.agentPendingOverlayLabel(c, tx, pv, sessID) != "" || a.agentActionNoticeActive(c, sessID) != ""
		hasSubagents = a.activeSubagentCountForSession(sessID) > 0
	}
	sidForOrb := ""
	if blk != nil {
		sidForOrb = blk.SessionID
	}
	hasOrb := a.translation().SideOrbVisible(sidForOrb, pv != nil) && !(a.viewport.IsShort() && a.viewport.KeyboardOpen)
	if !hasChip && !hasSubagents && !hasOrb {
		return 0
	}
	var clearH float32
	if hasChip || hasSubagents {
		clearH = mobileFloatingPillH + a.mobileFloatingBottomInset() + 8
	}
	if hasOrb {
		clearH = max(clearH, translationui.SideOrbSize(c)+a.mobileFloatingBottomInset()+4)
	}
	return clearH
}

// renderMobileFloatingStatusCluster renders the floating control pills above
// the docked mobile composer (slow-op/error notices, active subagent count,
// and Jump-to-Latest — including the unified live-streaming Jump-to-Latest pill
// when scrolled up during a stream). Each pill renders its own rounded
// glass.Glass surface and capsule-shaped shadow so it works identically on iOS
// Metal and never leaves rectangular shadow artifacts.
type mobileFloatingStatusArgs struct {
	t            *ui.Theme
	p            kit.Palette
	tones        agentTones
	tx           locales.Messages
	blk          *UIBlock
	pv           *agentPaneView
	sessID       string
	lane         chatCanvasLane
	colMaxW      float32
	pendingLabel string
	noticeText   string
	showJump     bool
}

func (a *app) renderMobileFloatingStatusCluster(c *ui.Context, timelineWrap ui.Element, args mobileFloatingStatusArgs) {
	t, p, tx := args.t, args.p, args.tx
	blk, pv, sessID := args.blk, args.pv, args.sessID
	lane, colMaxW := args.lane, args.colMaxW
	showJump, pendingLabel, noticeText := args.showJump, args.pendingLabel, args.noticeText
	disableMotion := a.agentMotionDisabled(c)
	chipLabel := pendingLabel
	chipError := false
	if chipLabel == "" && noticeText != "" {
		chipLabel = noticeText
		chipError = true
	}
	if chipLabel != "" {
		pv.creating.pendingChipLabel = chipLabel
		pv.creating.pendingChipError = chipError
	}

	subagentCount := a.activeSubagentCountForSession(sessID)

	// Show a standalone status pill only for non-redundant floating badges
	// (slow-op/error notices or running subagents; queued turns already render
	// their own deck inside the docked composer, and Stop already lives in the
	// composer). When scrolled up during an active stream with no extra badges,
	// Jump-to-Latest itself carries the live-streaming spinner and label in one
	// clean capsule.
	hasAuxStatus := subagentCount > 0
	hasStatus := chipLabel != "" || hasAuxStatus

	jumpProg := a.agentProgress(timelineWrap, "jump-pill", showJump, c)
	statusProg := a.agentProgress(timelineWrap, "mobile-status-pill", hasStatus, c)
	if !showJump && jumpProg <= 0.01 && !hasStatus && statusProg <= 0.01 {
		if pv.creating.pendingChipLabel != "" {
			pv.creating.pendingChipLabel = ""
			pv.creating.pendingChipError = false
		}
		return
	}

	bottomInset := a.mobileFloatingBottomInset()
	const pillH = mobileFloatingPillH
	const gap = float32(8)

	clusterMaxW := max(float32(120), colMaxW-12)
	statusMaxW := max(float32(120), colMaxW-64)
	statusTextMaxW := max(float32(80), colMaxW-110)
	sidForOrb := ""
	if blk != nil {
		sidForOrb = blk.SessionID
	}
	if a.translation().SideOrbVisible(sidForOrb, pv != nil) {
		rightInset := float32(18)
		if a.viewport.IsCompact() {
			rightInset = 12
		}
		rightReserve := rightInset + translationui.SideOrbSize(c) + 10
		if availW := a.viewport.UsableW - 2*rightReserve; availW > 0 {
			clusterMaxW = min(clusterMaxW, max(float32(100), availW))
			statusMaxW = min(statusMaxW, clusterMaxW)
			statusTextMaxW = min(statusTextMaxW, max(float32(60), statusMaxW-44))
		}
	}

	clusterOpacity := max(jumpProg, statusProg)
	cluster := ui.Row(c.Key("mobile-float-cluster-"+blk.ID)).
		Absolute().Bottom(bottomInset).ZIndex(10).
		AlignItems(ui.Center).Justify(ui.Center).
		MaxWidth(clusterMaxW).
		TranslatePercent(-50, 0).Translate(0, (1-clusterOpacity)*12).
		Opacity(clusterOpacity).PassThrough()
	if lane.InsetEnd > 0 && lane.Width > 0 {
		cluster.Left(lane.Left + lane.Width/2)
	} else {
		cluster.LeftPercent(50)
	}

	renderStatusPill := func() {
		if !hasStatus && statusProg <= 0.01 {
			return
		}
		statusEl := ui.Row(c.Key("pending-chip-"+blk.ID)).
			Height(pillH).Padding(0, 12).Gap(7).Radius(pillH / 2).
			AlignItems(ui.Center).Justify(ui.Center).
			MaxWidth(statusMaxW).
			Opacity(statusProg).IgnoreInput(true)
		kit.ApplyMobileFloatingPillGlass(c, statusEl, kit.MobileFloatingPillOpts{Palette: p, Radius: pillH / 2, Interactive: false, Hovered: false, Pressed: false, Desktop: a.wsCtrl().IsDesktopPlatform(), GlassMaterial: a.material == 0})
		if pv.creating.pendingChipError && !hasAuxStatus {
			statusEl.Border(0.75, p.Danger.Alpha(0.45))
		}
		statusEl.Children(func() {
			if pv.creating.pendingChipError && !hasAuxStatus {
				tone := kit.ResolvePillTone("error", p)
				kit.RenderPillStatusGlyph(c, "pending-chip-glyph-"+blk.ID, tone.GlyphKind, tone.IndicatorColor, t.Dark, p, a.agentMotionDisabled(c))
				ui.Text(c, pv.creating.pendingChipLabel).FontSize(12).FontWeight(500).TextColor(tone.TitleColor).
					MaxWidth(statusTextMaxW).SingleLine().Ellipsis("…")
				return
			}
			hasPrev := false
			if chipLabel != "" || (!hasAuxStatus && pv.creating.pendingChipLabel != "") {
				kit.RenderPixelOrbitSpinner(c, 11, t.Dark, p, a.agentMotionDisabled(c))
				ui.Text(c, pv.creating.pendingChipLabel).FontSize(12).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
				hasPrev = true
			}
			if subagentCount > 0 {
				if hasPrev {
					ui.Box(c).Size(1, 14).Background(p.Border).Shrink(0)
				}
				ui.Row(c.Key("mobile-float-subagents-" + blk.ID)).AlignItems(ui.Center).Gap(4).Shrink(0).Children(func() {
					ui.Box(c).Size(6, 6).Radius(3).Background(p.Accent).Shrink(0)
					ui.Text(c, strconv.Itoa(subagentCount)).FontSize(11.5).FontWeight(600).FontFeatures("tnum").TextColor(p.Text).SingleLine()
				})
			}
		})
	}

	renderJumpPill := func() {
		if !showJump && jumpProg <= 0.01 {
			return
		}
		const jumpHitH = float32(44)
		liveStreamPill := pv.creating.streamingActive && !hasStatus && statusProg <= 0.01
		jp := ui.ButtonBase(c.Key("jump-latest-" + blk.ID)).
			Center().Shrink(0).
			Opacity(jumpProg).IgnoreInput(!showJump).KeepFocus().
			Label(tx.AgentJumpToLatest())
		if !disableMotion {
			jp.Transition(ui.ElementTransition{Width: true, Duration: 190 * time.Millisecond, Ease: kit.MotionEaseOut})
		}
		if liveStreamPill {
			jp.Height(jumpHitH).MinWidth(jumpHitH).Padding(0, 14).Radius(jumpHitH / 2).Gap(7)
		} else {
			jp.Size(jumpHitH, jumpHitH).Radius(jumpHitH / 2)
		}
		kit.ApplyMobileFloatingPillGlass(c, jp, kit.MobileFloatingPillOpts{Palette: p, Radius: jumpHitH / 2, Interactive: true, Hovered: jp.Hovered(), Pressed: jp.Pressed(), Desktop: a.wsCtrl().IsDesktopPlatform(), GlassMaterial: a.material == 0})
		kit.ApplyTouchPressScale(c, jp, 0.92, disableMotion)
		jp.Children(func() {
			if liveStreamPill {
				kit.RenderPixelOrbitSpinner(c, 11, t.Dark, p, a.agentMotionDisabled(c))
				ui.Text(c, tx.AgentStreamingLivePill()).FontSize(12).FontWeight(600).TextColor(p.Text).SingleLine()
			}
			ui.Box(c).Size(15, 15).Center().Rotate(90).Children(func() {
				agentChevronRight.StandardView(c, p.Text)
			})
		})
		glideAnim := a.agentScrollGlideAnim()
		jp.OnClick(func() {
			a.wsCtrl().TouchHapticLight(c)
			pv.creating.pinnedBottom = true
			pv.scrollAnchor.holdScrollFrames = 0
			if disableMotion {
				pv.scroll.Y = math.MaxFloat32
			} else {
				pv.scroll.ScrollTo(0, math.MaxFloat32, glideAnim)
			}
		})
	}

	cluster.Children(func() {
		ui.Row(c.Key("mobile-float-grp-" + blk.ID)).Gap(gap).AlignItems(ui.Center).PassThrough().Children(func() {
			renderStatusPill()
			renderJumpPill()
		})
	})

	if chipLabel == "" && statusProg <= 0.01 && pv.creating.pendingChipLabel != "" {
		pv.creating.pendingChipLabel = ""
		pv.creating.pendingChipError = false
	}
}

func (a *app) bindMobileAttachmentPickerSheet(c *ui.Context, p kit.Palette, btn ui.Element, blockID string) {
	tx := a.msg()
	photoIc := kit.FileImageIcon
	cameraIc := kit.RDCameraIcon
	fileIc := kit.FileDocIcon
	items := []kit.ActionSheetItem{
		{
			Label: tx.AgentAttachPhotos(),
			Icon:  &photoIc,
			Run:   func() { a.agentPickImages(blockID, false) },
		},
		{
			Label: tx.AgentAttachTakePhoto(),
			Icon:  &cameraIc,
			Run:   func() { a.agentPickImages(blockID, true) },
		},
		{
			Label: tx.AgentAttachChooseFiles(),
			Icon:  &fileIc,
			Run:   func() { a.agentOpenAttachmentPicker(blockID) },
		},
	}
	if voice.Supported() {
		voiceIc := kit.AudioWaveIcon
		items = append(items, kit.ActionSheetItem{
			Label:    tx.AgentVoiceAudioNote(),
			Subtitle: tx.AgentVoiceAudioNoteSubtitle(),
			Icon:     &voiceIc,
			Run:      func() { a.voice().ToggleVoiceRecord(blockID) },
		})
	}
	a.wsCtrl().AttachAdaptiveMenuButton(c, p, btn, "attach-picker-sheet-"+blockID, tx.AgentAttachFiles(), items)
}

func agentComposerSubmitKey(k ui.TextKey, touchControls bool) bool {
	if k.Key != ui.KeyEnter {
		return false
	}
	if touchControls {
		return k.Mods == ui.Cmd || k.Mods == ui.Super
	}
	return k.Mods == 0 || k.Mods == ui.Cmd || k.Mods == ui.Super
}

// agentComposerAlternateSubmitKey reports whether k requests the alternate
// running-turn follow-up mode (Steer when default is Queue, or Queue when
// default is Steer). On desktop, ⌘↩ / Super+↩ overrides plain ↩; on touch
// devices with a hardware keyboard (where ⌘↩ is primary submit), ⌘⇧↩, ⌘⌥↩,
// or Ctrl+↩ triggers the alternate mode.
func agentComposerAlternateSubmitKey(k ui.TextKey, touchControls bool) bool {
	if k.Key != ui.KeyEnter {
		return false
	}
	if !touchControls {
		return k.Mods == ui.Cmd || k.Mods == ui.Super
	}
	return k.Mods == (ui.Cmd|ui.Shift) ||
		k.Mods == (ui.Super|ui.Shift) ||
		k.Mods == (ui.Cmd|ui.Alt) ||
		k.Mods == (ui.Super|ui.Alt) ||
		(ui.Cmd != ui.Ctrl && k.Mods == ui.Ctrl)
}

func agentComposerSubmitHint(c *ui.Context) string {
	if kit.UsesTouchControls(c) {
		return " (⌘↩)"
	}
	return " (↩)"
}
