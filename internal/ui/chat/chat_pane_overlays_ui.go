package chat

import (
	"github.com/egoist/mygo/ui"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"math"
	"time"
)

func (a *Controller) renderDesktopChatFloatingPills(
	c *ui.Context, timelineWrap ui.Element, rc *chatPaneRenderCtx,
	showJump bool, pendingLabel, noticeText string,
) {
	t, p, tones, tx := rc.T, rc.P, rc.Tones, rc.Tx
	blk, pv, sess, lane := rc.Blk, rc.Pv, rc.Sess, rc.lane
	effComposerH, colMaxW := rc.effComposerH, rc.ColMaxW
	jumpProg := a.Host.AgentProgress(timelineWrap, "jump-pill", showJump, c)
	jumpSize := kit.WorkspaceControlSize(c, 32)
	if showJump || jumpProg > 0.01 {
		disableMotion := a.Host.AgentMotionDisabled(c)
		jumpBottom := effComposerH + 16
		liveStreamPill := pv.Creating.streamingActive
		pillH := jumpSize
		jp := ui.ButtonBase(c.Key("jump-latest-"+blk.ID)).
			Absolute().Bottom(jumpBottom).ZIndex(10).
			Center().
			TranslatePercent(-50, 0).Translate(0, (1-jumpProg)*16).
			Opacity(jumpProg).IgnoreInput(!showJump).
			Label(tx.AgentJumpToLatest())
		if lane.OffCenter() && lane.Width > 0 {
			jp.Left(lane.Left + lane.Width/2)
		} else {
			jp.LeftPercent(50)
		}
		jp.KeepFocus()
		if liveStreamPill {
			jp.Height(pillH).MinWidth(pillH).Padding(0, 13).Radius(pillH / 2).Gap(7)
		} else {
			jp.Size(jumpSize, jumpSize).Radius(jumpSize / 2)
		}
		if !disableMotion {
			jp.Transition(ui.ElementTransition{Width: true, Colors: true, Duration: 175 * time.Millisecond, Ease: kit.MotionEaseOut})
		}
		kit.ApplyPillSurfaceSolid(jp, c, p, pillH/2, jp.Hovered(), jp.Pressed(), a.Host.Material() == 0)
		if liveStreamPill {
			jp.Border(0.75, p.Accent.Alpha(kit.MapBoolFloat(t.Dark, 0.45, 0.35)))
		}
		var pressScale float32 = 1
		pressTarget := float32(1)
		if jp.Pressed() {
			pressTarget = 0.94
		}
		if disableMotion {
			pressScale = jp.Jump("pill-press", pressTarget)
		} else {
			anim := kit.MotionPressReleaseAnim(kit.MotionMode(a.Host.Motion()))
			if jp.Pressed() {
				anim = kit.MotionPressDownAnim(kit.MotionMode(a.Host.Motion()))
			}
			pressScale = jp.AnimateTo("pill-press", pressTarget, anim)
		}
		jumpScale := float32(1)
		if !disableMotion && jumpProg < 0.999 {
			jumpScale = 0.92 + 0.08*jumpProg
		}
		if scale := pressScale * jumpScale; scale != 1 && !(kit.UsesTouchControls(c) && pressScale < 1) {
			jp.Scale(scale, scale)
		}
		jp.Children(func() {
			if liveStreamPill {
				kit.RenderSessionLoadingSprite(c, sess.ID, 12, t.Dark, p, a.Host.AgentMotionDisabled(c))
				ui.Text(c, tx.AgentStreamingLivePill()).FontSize(12).FontWeight(600).TextColor(p.Text).SingleLine()
			}
			ui.Box(c).Size(15, 15).Center().Rotate(90).Children(func() {
				kit.AgentChevronRight.StandardView(c, p.Text)
			})
		})
		glideAnim := a.Host.AgentScrollGlideAnim()
		jp.OnClick(func() {
			a.Host.TouchHapticLight(c)
			pv.Creating.PinnedBottom = true
			pv.ScrollAnchor.HoldScrollFrames = 0
			if disableMotion {
				pv.Scroll.Y = math.MaxFloat32
			} else {
				pv.Scroll.ScrollTo(0, math.MaxFloat32, glideAnim)
			}
		})
	}

	// A slow fork, rewind, review, or compaction keeps a non-blocking chip
	// just above the composer: the action usually starts from a message
	// footer or the composer itself, so the status stays inside the
	// reader's visual path instead of pulling attention to the top of the
	// chat. A failure briefly replaces the spinner with its summary in the
	// same spot, so the result lands where the pending state was watched.
	// The chip stays visible after its trigger scrolls out of view, stacks
	// above the jump pill, and never takes input. Dialogs and popovers that
	// show their own progress suppress it.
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
	chipProg := a.Host.AgentProgress(timelineWrap, "pending-chip", chipLabel != "", c)
	if chipLabel != "" || (pv.Creating.pendingChipLabel != "" && chipProg > 0.01) {
		chipBottom := effComposerH + 16 + (jumpSize+8)*jumpProg
		chip := ui.Row(c.Key("pending-chip-"+blk.ID)).
			Absolute().Bottom(chipBottom).ZIndex(9).
			Height(28).Padding(0, 12).Gap(7).
			AlignItems(ui.Center).Justify(ui.Center).
			MaxWidth(colMaxW).
			TranslatePercent(-50, 0).Translate(0, (1-chipProg)*5).
			Opacity(chipProg).IgnoreInput(true)
		if !a.Host.AgentMotionDisabled(c) {
			chip.Transition(ui.ElementTransition{Width: true, Colors: true, Duration: 175 * time.Millisecond, Ease: kit.MotionEaseOut})
		}
		if lane.OffCenter() && lane.Width > 0 {
			chip.Left(lane.Left + lane.Width/2)
		} else {
			chip.LeftPercent(50)
		}
		kit.ApplyPillSurfaceSolid(chip, c, p, 14, false, false, a.Host.Material() == 0)
		if pv.Creating.pendingChipError {
			chip.Border(0.5, p.Danger.Alpha(0.32))
		}
		chip.Children(func() {
			if pv.Creating.pendingChipError {
				tone := kit.ResolvePillTone("error", p)
				kit.RenderPillStatusGlyph(c, "pending-chip-glyph-"+blk.ID, tone.GlyphKind, tone.IndicatorColor, t.Dark, p, a.Host.AgentMotionDisabled(c))
				ui.Text(c, pv.Creating.pendingChipLabel).FontSize(11.5).FontWeight(500).TextColor(tone.TitleColor).
					MaxWidth(max(float32(80), colMaxW-52)).SingleLine().Ellipsis("…")
				return
			}
			kit.RenderPixelOrbitSpinner(c, 11, t.Dark, p, a.Host.AgentMotionDisabled(c))
			ui.Text(c, pv.Creating.pendingChipLabel).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
		})
	} else if pv.Creating.pendingChipLabel != "" {
		pv.Creating.pendingChipLabel = ""
		pv.Creating.pendingChipError = false
	}
}

func (a *Controller) renderChatPaneViewportOverlays(c *ui.Context, timelineWrap ui.Element, rc *chatPaneRenderCtx) {
	t, p, tones, tx := rc.T, rc.P, rc.Tones, rc.Tx
	blk, pv, lane := rc.Blk, rc.Pv, rc.lane
	effComposerH, colMaxW := rc.effComposerH, rc.ColMaxW
	if pv != nil {
		// Lightweight bottom feather scrim behind the floating desktop composer
		// (replaces the expensive full-viewport scroll.Masks CPU bitmap).
		if !a.Host.Viewport().DockedComposer && effComposerH > 20 {
			_, activeSurface, _, _ := a.Host.MainSurfaces(t, p)
			scrimCol := activeSurface
			if scrimCol.A == 0 {
				scrimCol = p.Canvas
			}
			if a.Host.Material() != 0 {
				scrimCol.A = 255
			}
			scrimH := min(effComposerH+6, max(float32(48), pv.ScrollAnchor.LastViewportH*0.5))
			fadeAt := min(float32(0.45), 34/max(scrimH, 34))
			ui.Box(c.Key("chat-composer-scrim-" + blk.ID)).
				Absolute().Left(0).Right(16).Bottom(0).Height(scrimH).ZIndex(1).
				IgnoreInput(true).
				LinearGradient(ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
					{Color: scrimCol.Alpha(0), At: 0},
					{Color: scrimCol, At: fadeAt},
					{Color: scrimCol, At: 1},
				}})
		}
		a.renderAgentTurnMinimap(c, agentTurnMinimapArgs{P: p, Tones: tones, Tx: tx, BlockID: blk.ID, Pv: pv, ColMaxW: colMaxW, lane: lane})
		if pv.Citations.citationPendingReveal != nil {
			cit := *pv.Citations.citationPendingReveal
			alt := pv.Citations.citationPendingRevealAlt
			if rect, ok := pv.MdLayout.itemBounds[cit.MessageID]; ok && rect.H > 0 {
				pv.Citations.citationPendingReveal = nil
				pv.Citations.citationPendingRevealAlt = nil
				a.agentScrollToCitation(c, pv, rect, cit, alt)
				c.Invalidate()
			}
		}
		a.reconcileAgentItemReveal(c, pv)
		a.renderCitationToolbar(c, timelineWrap, citationToolbarArgs{T: t, P: p, Tones: tones, Tx: tx, Blk: blk, Pv: pv})
		if a.Host.Viewport().DockedComposer {
			if blk != nil && pv != nil {
				hasOrbMsgs := (rc.Sv != nil && len(rc.Sv.Items) > 0) || rc.Sess.MessageCount > 0
				a.Host.Translation().RenderSideOrb(c, translationui.SideOrbOpts{
					T: t, P: p, Secondary: tones.Secondary, Tertiary: tones.Tertiary, CardBorder: tones.CardBorder,
					Tx: tx, BlockID: blk.ID, SessionID: blk.SessionID, EffEngine: a.effectivePaneEngine(blk, pv),
					Pane: &pv.TransUI, BottomOffset: a.mobileFloatingBottomInset(),
					HasMessages: hasOrbMsgs,
				})
			}
		}
	}
}
