package chat

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/agentchat"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	mobileComposerMorphDuration = 220 * time.Millisecond
	mobileFloatingMergeDuration = 240 * time.Millisecond
	mobileFloatingPillH         = float32(40)
)

type mobileComposerPressHoldKey struct {
	blockID string
}

type composerPlusOpenKey struct {
	blockID string
}

type mobileComposerPressHoldState struct {
	wasExpanded  bool
	holding      bool
	justReleased bool
	initialized  bool
	lastCompact  bool
}

// mobileComposerCompactResting reports whether the phone docked composer should
// collapse into a sleek single-line capsule (saving both toolbar & context rows
// while reading) and morph smoothly into the full expanded bay upon focus,
// typing, attachments, voice recording/dictation, or pending approval/queue decks.
func (a *Controller) mobileComposerCompactResting(
	c *ui.Context,
	group ui.Element,
	blk *kit.UIBlock,
	pv *PaneView,
	sv *SessionView,
	isDraft bool,
) bool {
	if a == nil || c == nil || blk == nil || pv == nil {
		return false
	}
	if isDraft || !a.Host.Viewport().DockedComposer || !a.Host.Viewport().IsCompactOrShort() {
		return false
	}
	hold := ui.Local(c.Root(), mobileComposerPressHoldKey{blockID: blk.ID}, func() mobileComposerPressHoldState {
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
		hold.initialized = true
		hold.lastCompact = false
		return false
	}
	if pv.CompFocus.ComposerFocused || a.Host.Viewport().KeyboardOpen || pv.CompFocus.ComposerExpanded ||
		pv.PickerUI.ModelPickerOpen || pv.ReqDeck.ContextPopoverOpen || pv.ReqDeck.ReviewPopoverOpen || pv.ReqDeck.HooksPopoverOpen || pv.SkillCard.Open ||
		*ui.Local(c.Root(), kit.PhoneActionSheetOpenKey{Key: "attach-picker-sheet-" + blk.ID}, func() bool { return false }) ||
		kit.PhoneSheetActive(c, "attach-picker-sheet-"+blk.ID) ||
		kit.PhoneSheetActive(c, "hooks-sheet-"+blk.ID) ||
		*ui.Local(c.Root(), composerPlusOpenKey{blockID: blk.ID}, func() bool { return false }) ||
		kit.PhoneSheetActive(c, "composer-plus-sheet-"+blk.ID) ||
		kit.PhoneSheetActive(c, "composer-skill-sheet-"+blk.ID) ||
		kit.PhoneSheetActive(c, "model-effort-sheet-"+blk.ID) ||
		kit.PhoneSheetActive(c, "context-ring-sheet-"+blk.ID) ||
		*ui.Local(c.Root(), agentBottomSheetOpenKey{"sandbox-sheet", &pv.PickerUI.SandboxOverride}, func() bool { return false }) ||
		kit.PhoneSheetActive(c, fmt.Sprintf("sandbox-sheet-%p", &pv.PickerUI.SandboxOverride)) ||
		*ui.Local(c.Root(), agentBottomSheetOpenKey{"bottom-project-sheet", &pv.ProjectPickerVal}, func() bool { return false }) ||
		kit.PhoneSheetActive(c, fmt.Sprintf("bottom-proj-sheet-%p", &pv.ProjectPickerVal)) {
		return keepExpanded()
	}
	if strings.TrimSpace(pv.Draft) != "" {
		return keepExpanded()
	}
	if len(pv.Media) > 0 || len(pv.Attachments) > 0 || len(pv.SelectedSkills) > 0 || len(pv.Mentions) > 0 {
		return keepExpanded()
	}
	if a.Host.Voice().VoiceIsRecording(blk.ID) {
		return keepExpanded()
	}
	if sv != nil && (agentchat.HoldsUpTurn(sv.PendingRequests) || len(sv.Sched.QueuedTurns) > 0 || len(sv.Sched.PendingSystemEvents) > 0) {
		return keepExpanded()
	}
	if pv.TriggerUI.ComposerTriggerKind != "" {
		return keepExpanded()
	}
	if hold.initialized && (pv.Scroll.Scrolling() || pv.Scroll.Active() || pv.ScrollAnchor.ScrollMoving) {
		return hold.lastCompact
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
	hold.initialized = true
	hold.lastCompact = true
	return true
}

// mobileComposerMorphProgress returns 0 in resting single-line capsule mode and
// 1 in full expanded multi-row mode, animating smoothly over 220ms (or snapping
// immediately when motion is disabled).
func (a *Controller) mobileComposerMorphProgress(c *ui.Context, host ui.Element, compactResting, disableMotion bool) float32 {
	target := float32(1)
	if compactResting {
		target = 0
	}
	if disableMotion || c.Instant() {
		return host.Jump("mobile-composer-morph", target)
	}
	mode := kit.MotionMode(a.Host.Motion())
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
// applyMobileComposerCardChrome applies Liquid Frosted Glass to the phone
// docked composer capsule & expanded bay when Glass mode is active.
func (a *Controller) applyMobileComposerCardChrome(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	card ui.Element,
	surf kit.AgentSurfaceSpec,
	tones kit.AgentTones,
	morph float32,
) float32 {
	radius := 18 + 8*(1-morph)
	card.Radius(radius)
	if kit.ApplyMobileControlGlass(c, card, p, kit.MobileControlGlassOpts{Radius: radius, Interactive: false, Pressed: false, IsDesktop: a.Host.IsDesktopPlatform(), GlassMaterial: a.Host.Material() == 0}) {
		return radius
	}
	bg := surf.PopoverBg
	bg.A = 255
	card.Background(bg).Border(0.75, tones.CardBorder)
	shadowAlpha := float32(0.06)
	if t.Dark {
		shadowAlpha = 0.22
	}
	card.Shadow(0, 2, 10, 0, ui.RGBA(0, 0, 0, shadowAlpha))
	return radius
}

func (a *Controller) activeSubagentCountForSession(sessID string) int {
	if a == nil || sessID == "" {
		return 0
	}
	n := len(a.State.Index.Sessions)
	if n == 0 {
		return 0
	}
	if a.Host != nil && a.Host.RuntimeReady() {
		seq := a.IndexMutationSeq()
		cache := &a.State.StatCaches.derived
		if !cache.subagentCountsValid || cache.subagentCountsSeq != seq || cache.subagentCountsLen != n {
			if cache.subagentCounts == nil {
				cache.subagentCounts = make(map[string]int, 8)
			} else {
				clear(cache.subagentCounts)
			}
			for _, s := range a.State.Index.Sessions {
				if s.ArchivedAt != nil || !s.IsSubagent() {
					continue
				}
				if p := s.Lineage.ParentSessionID; p != "" && (s.Status == "running" || s.HasActiveWork()) {
					cache.subagentCounts[p]++
				}
			}
			cache.subagentCountsValid = true
			cache.subagentCountsSeq = seq
			cache.subagentCountsLen = n
		}
		return cache.subagentCounts[sessID]
	}
	count := 0
	for _, s := range a.State.Index.Sessions {
		if s.ArchivedAt != nil || !s.IsSubagent() {
			continue
		}
		if s.Lineage.ParentSessionID == sessID && (s.Status == "running" || s.HasActiveWork()) {
			count++
		}
	}
	return count
}

func (a *Controller) mobileFloatingBottomInset() float32 {
	if a.Host.Viewport().KeyboardOpen {
		return 6
	}
	return 10
}

// mobileFloatingBottomClearance returns extra bottom scroll padding needed so
// the last timeline item stays unobstructed whenever a persistent floating
// status pill (slow op/error notice or active subagents) or translation orb is
// visible while pinned at the bottom.
func (a *Controller) agentSessionHasMessages(sv *SessionView, sessID string) bool {
	if sv == nil && sessID != "" {
		sv = a.State.Sessions[sessID]
	}
	if sv != nil && len(sv.Items) > 0 {
		return true
	}
	if sessID != "" {
		if sess, ok := a.AgentFindSession(sessID); ok && sess.MessageCount > 0 {
			return true
		}
	}
	return false
}

func (a *Controller) mobileFloatingBottomClearance(
	c *ui.Context,
	tx locales.Messages,
	blk *kit.UIBlock,
	pv *PaneView,
	sv *SessionView,
	sessID string,
) float32 {
	if !a.Host.Viewport().DockedComposer || pv == nil {
		return 0
	}
	var hasChip, hasSubagents bool
	if sessID != "" {
		hasChip = a.agentPendingOverlayLabel(c, tx, pv, sessID) != "" || a.AgentActionNoticeActive(c, sessID) != ""
		hasSubagents = a.activeSubagentCountForSession(sessID) > 0
	}
	sidForOrb := ""
	if blk != nil {
		sidForOrb = blk.SessionID
	}
	hasMsgs := a.agentSessionHasMessages(sv, sessID)
	hasOrb := a.Host.Translation().SideOrbVisible(sidForOrb, pv != nil, hasMsgs) && !(a.Host.Viewport().IsShort() && a.Host.Viewport().KeyboardOpen)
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
	T            *ui.Theme
	P            kit.Palette
	Tones        kit.AgentTones
	Tx           locales.Messages
	Blk          *kit.UIBlock
	Pv           *PaneView
	sessID       string
	lane         kit.ChatCanvasLane
	ColMaxW      float32
	pendingLabel string
	noticeText   string
	showJump     bool
}

func (a *Controller) renderMobileFloatingStatusCluster(c *ui.Context, timelineWrap ui.Element, args mobileFloatingStatusArgs) {
	t, p, tx := args.T, args.P, args.Tx
	blk, pv, sessID := args.Blk, args.Pv, args.sessID
	lane, colMaxW := args.lane, args.ColMaxW
	showJump, pendingLabel, noticeText := args.showJump, args.pendingLabel, args.noticeText
	disableMotion := a.Host.AgentMotionDisabled(c)
	chipLabel := pendingLabel
	chipError := false
	if chipLabel == "" && noticeText != "" {
		chipLabel = noticeText
		chipError = true
	}
	if chipLabel != "" {
		pv.Creating.pendingChipLabel = chipLabel
		pv.Creating.pendingChipError = chipError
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

	jumpProg := a.Host.AgentProgress(timelineWrap, "jump-pill", showJump, c)
	statusProg := a.Host.AgentProgress(timelineWrap, "mobile-status-pill", hasStatus, c)
	if !showJump && jumpProg <= 0.01 && !hasStatus && statusProg <= 0.01 {
		if pv.Creating.pendingChipLabel != "" {
			pv.Creating.pendingChipLabel = ""
			pv.Creating.pendingChipError = false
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
	if a.Host.Translation().SideOrbVisible(sidForOrb, pv != nil, a.agentSessionHasMessages(nil, sessID)) {
		rightInset := float32(18)
		if a.Host.Viewport().IsCompact() {
			rightInset = 12
		}
		rightReserve := rightInset + translationui.SideOrbSize(c) + 10
		if availW := a.Host.Viewport().UsableW - 2*rightReserve; availW > 0 {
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
	if lane.OffCenter() && lane.Width > 0 {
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
		kit.ApplyMobileFloatingPillGlass(c, statusEl, kit.MobileFloatingPillOpts{Palette: p, Radius: pillH / 2, Interactive: false, Hovered: false, Pressed: false, Desktop: a.Host.IsDesktopPlatform(), GlassMaterial: a.Host.Material() == 0})
		if pv.Creating.pendingChipError && !hasAuxStatus {
			statusEl.Border(0.75, p.Danger.Alpha(0.45))
		}
		statusEl.Children(func() {
			if pv.Creating.pendingChipError && !hasAuxStatus {
				tone := kit.ResolvePillTone("error", p)
				kit.RenderPillStatusGlyph(c, "pending-chip-glyph-"+blk.ID, tone.GlyphKind, tone.IndicatorColor, t.Dark, p, a.Host.AgentMotionDisabled(c))
				ui.Text(c, pv.Creating.pendingChipLabel).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tone.TitleColor).
					MaxWidth(statusTextMaxW).SingleLine().Ellipsis("…")
				return
			}
			hasPrev := false
			if chipLabel != "" || (!hasAuxStatus && pv.Creating.pendingChipLabel != "") {
				kit.RenderPixelOrbitSpinner(c, 11, t.Dark, p, a.Host.AgentMotionDisabled(c))
				ui.Text(c, pv.Creating.pendingChipLabel).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…")
				hasPrev = true
			}
			if subagentCount > 0 {
				if hasPrev {
					ui.Box(c).Size(1, 14).Background(p.Border).Shrink(0)
				}
				ui.Row(c.Key("mobile-float-subagents-" + blk.ID)).AlignItems(ui.Center).Gap(4).Shrink(0).Children(func() {
					ui.Box(c).Size(6, 6).Radius(3).Background(p.Accent).Shrink(0)
					ui.Text(c, strconv.Itoa(subagentCount)).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).FontFeatures("tnum").TextColor(p.Text).SingleLine()
				})
			}
		})
	}

	renderJumpPill := func() {
		if !showJump && jumpProg <= 0.01 {
			return
		}
		const jumpHitH = float32(44)
		liveStreamPill := pv.Creating.streamingActive && !hasStatus && statusProg <= 0.01
		jp := ui.ButtonBase(c.Key("jump-latest-" + blk.ID)).
			Center().Shrink(0).
			Opacity(jumpProg).IgnoreInput(!showJump).KeepFocus().
			Label(tx.AgentJumpToLatest())
		if !disableMotion {
			jp.Transition(ui.ElementTransition{Width: true, Duration: 190 * time.Millisecond, Ease: kit.MotionEaseOut})
		}
		if liveStreamPill {
			jp.Height(jumpHitH).MinWidth(jumpHitH).Radius(jumpHitH / 2)
		} else {
			jp.Size(jumpHitH, jumpHitH).Radius(jumpHitH / 2)
		}
		jp.Children(func() {
			vis := ui.Row(c).FillHeight().Radius(jumpHitH / 2).Center()
			if liveStreamPill {
				vis.MinWidth(jumpHitH).Padding(0, 14).Gap(7)
			} else {
				vis.Size(jumpHitH, jumpHitH)
			}
			kit.ApplyMobileFloatingPillGlass(c, vis, kit.MobileFloatingPillOpts{Palette: p, Radius: jumpHitH / 2, Interactive: true, Hovered: jp.Hovered(), Pressed: jp.Pressed(), Desktop: a.Host.IsDesktopPlatform(), GlassMaterial: a.Host.Material() == 0})
			kit.ApplyTouchPressScaleTarget(c, jp, vis, 0.90, disableMotion)
			vis.Children(func() {
				if liveStreamPill {
					kit.RenderPixelOrbitSpinner(c, 11, t.Dark, p, a.Host.AgentMotionDisabled(c))
					ui.Text(c, tx.AgentStreamingLivePill()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
				}
				ui.Box(c).Size(15, 15).Center().Rotate(90).Children(func() {
					kit.AgentChevronRight.StandardView(c, p.Text)
				})
			})
		})
		glideAnim := a.Host.AgentScrollGlideAnim()
		kit.BindTouchClickEnabled(c, jp, showJump, func() {
			a.Host.TouchHapticLight(c)
			pv.ScrollAnchor.PinnedTopFollow = false
			pv.Creating.PinnedBottom = true
			pv.ScrollAnchor.HoldScrollFrames = 0
			if disableMotion {
				pv.Scroll.Y = math.MaxFloat32
			} else {
				pv.Scroll.ScrollTo(0, math.MaxFloat32, glideAnim)
			}
		})
	}

	cluster.Children(func() {
		ui.Row(c.Key("mobile-float-grp-" + blk.ID)).Gap(gap).AlignItems(ui.Center).PassThrough().Children(func() {
			renderStatusPill()
			renderJumpPill()
		})
	})

	if chipLabel == "" && statusProg <= 0.01 && pv.Creating.pendingChipLabel != "" {
		pv.Creating.pendingChipLabel = ""
		pv.Creating.pendingChipError = false
	}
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
func AgentComposerAlternateSubmitKey(k ui.TextKey, touchControls bool) bool {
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
