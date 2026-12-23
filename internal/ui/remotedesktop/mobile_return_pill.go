package remotedesktop

import (
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

type rdMobileReturnPillArgs struct {
	p         kit.Palette
	ch        rdChromePalette
	tx        locales.Messages
	dockMode  rdMobileDockMode
	isAppMode bool
	safeTop   float32
	safeRight float32
	safeLeft  float32
	letterY   float32
}

type rdReplyPulseKey struct{}

type rdReplyPulseState struct {
	started time.Time
	notice  string
}

func rdMobileReturnPillTop(st *remoteDesktopState, args rdMobileReturnPillArgs) float32 {
	var pillTop float32
	if args.isAppMode {
		pillTop = max(float32(10), args.safeTop+6)
	} else {
		switch args.dockMode {
		case rdDockLeft:
			pillTop = max(float32(10), args.safeTop+6)
		case rdDockTop:
			barTop := max(float32(10), args.safeTop+6)
			if args.letterY-barTop >= 88 {
				barTop = args.safeTop + (args.letterY-args.safeTop-68)/2
			}
			pillTop = barTop + 72
		default:
			if st != nil && st.menusA.mobileToolbarExpanded {
				pillTop = max(float32(80), args.safeTop+76)
			} else {
				pillTop = max(float32(46), args.safeTop+44)
			}
		}
	}
	if st != nil && st.status.ScreenLocked {
		pillTop = max(pillTop, max(float32(106), args.safeTop+100))
	}
	return pillTop
}

func (r *Controller) renderMobileReturnToChatPill(c *ui.Context, args rdMobileReturnPillArgs) {
	st := r.remoteDesktopState()
	if !st.open || st.appLib.miniMonitor.active || st.appLib.appModeHome || st.appShot.appShotCropping {
		return
	}
	if st.menusA.mobileSheetOpen || st.unlockUI.unlockModalOpen {
		return
	}

	noticeLbl, _, hasReply := r.host.ActiveSessionReplyNotice(args.tx)
	pillTop := rdMobileReturnPillTop(st, args)
	animatePulse := !r.host.MotionDisabled(c) && !kit.MotionContextDisabled(c)

	ui.Row(c.Key("rd-mobile-return-pill-row")).Absolute().PassThrough().
		Top(pillTop).Left(max(12, args.safeLeft+12)).Right(max(12, args.safeRight+12)).
		Justify(ui.Center).Children(func() {
		if hasReply {
			pillText := kit.FirstNonEmptyString(strings.TrimSpace(noticeLbl), args.tx.MobileRDReturnAgentReplied())
			btn := ui.ButtonBase(c.Key("rd-mobile-return-pill")).Height(34).Radius(17).
				Center().Label(pillText)
			pulseSt := ui.Local(c.Root(), rdReplyPulseKey{}, func() rdReplyPulseState {
				return rdReplyPulseState{started: c.Now(), notice: pillText}
			})
			if pulseSt.started.IsZero() || pulseSt.notice != pillText {
				pulseSt.started = c.Now()
				pulseSt.notice = pillText
			}
			btn.Children(func() {
				vis := ui.Row(c).FillHeight().Padding(0, 12, 0, 10).Radius(17).Gap(6).AlignItems(ui.Center).
					Border(1, args.ch.emeraldRim).Shadow(0, 6, 20, 0, ui.RGBA(0, 0, 0, 0.42))
				if kit.MobileGlassContextActive(c) {
					vis.Material(glass.Glass{
						Style:       glass.Regular,
						Tint:        ui.RGBA(14, 24, 22, 0.68),
						Interactive: true,
					})
				} else {
					vis.Background(ui.RGBA(14, 24, 22, 0.92))
				}
				kit.ApplyTouchPressScaleTarget(c, btn, vis, 0.94, !animatePulse)
				vis.Children(func() {
					dot := ui.Box(c.Key("rd-return-reply-dot")).Size(14, 14).Shrink(0)
					dot.Draw(func(pt *ui.Painter, rect ui.Rect) {
						cx := rect.X + rect.W/2
						cy := rect.Y + rect.H/2
						ringR := float32(5.5)
						ringAlpha := float32(0.32)
						if animatePulse {
							elapsed := pt.Now().Sub(pulseSt.started).Seconds()
							if elapsed >= 0 && elapsed < 3.0 {
								wave := float32(0.5 - 0.5*math.Cos(elapsed*math.Pi*1.4))
								ringR = 4.5 + 2.5*wave
								ringAlpha = 0.42 - 0.24*wave
								pt.AnimationFrame()
							}
						}
						pt.Fill(ui.Rect{X: cx - ringR, Y: cy - ringR, W: ringR * 2, H: ringR * 2}, args.ch.emerald.Alpha(ringAlpha), ringR)
						pt.Fill(ui.Rect{X: cx - 3.5, Y: cy - 3.5, W: 7, H: 7}, args.ch.emerald, 3.5)
					})
					ui.Text(c, pillText).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(ui.Hex("#FFFFFF")).
						SingleLine().MaxWidth(260).Ellipsis("…")
					kit.ChevronRightIcon.StandardView(c, args.ch.emerald)
				})
			})
			btn.OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				r.enterRDFloatingPiP(st)
			})
			return
		}

		pillText := args.tx.MobileRDReturnBackToPiP()
		btn := ui.ButtonBase(c.Key("rd-mobile-return-pill")).Height(28).Padding(0, 10).Radius(14).
			Center().Background(ui.RGBA(20, 23, 32, 0.76)).Border(0.5, ui.RGBA(255, 255, 255, 0.16)).
			Shadow(0, 4, 14, 0, ui.RGBA(0, 0, 0, 0.38)).Label(pillText)
		btn.Children(func() {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				kit.RDPiPIcon.StandardView(c, args.ch.fgMuted)
				ui.Text(c, pillText).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(args.ch.fgPrimary).SingleLine()
			})
		})
		btn.OnClick(func() {
			kit.PlayTouchHapticSelection(c)
			r.enterRDFloatingPiP(st)
		})
	})
}
