package remotedesktop

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func formatRDBitrate(bps float64) string {
	if bps <= 0 {
		return "—"
	}
	if bps >= 1_000_000 {
		return fmt.Sprintf("%.1f Mbps", bps/1_000_000)
	}
	return fmt.Sprintf("%.0f kbps", bps/1_000)
}

func formatRDCompactBitrate(bps float64) string {
	if bps <= 0 {
		return "— Kbps"
	}
	if bps >= 1_000_000 {
		return fmt.Sprintf("%.1f Mbps", bps/1_000_000)
	}
	return fmt.Sprintf("%.0f Kbps", bps/1_000)
}

func formatRDSessionDuration(connectedAt time.Time) string {
	if connectedAt.IsZero() {
		return "00:00:00"
	}
	d := time.Since(connectedAt)
	if d < 0 {
		d = 0
	}
	totalSec := int64(d.Seconds())
	h := totalSec / 3600
	m := (totalSec % 3600) / 60
	s := totalSec % 60
	return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
}

func formatRDResolutionTier(w, h int) string {
	if w <= 0 || h <= 0 {
		return "—"
	}
	switch {
	case w >= 3840 && h >= 2160 && w <= 4096 && h <= 2400:
		return "4K"
	case w == 2560 && (h == 1440 || h == 1600):
		return "2K"
	case w == 1920 && (h == 1080 || h == 1200):
		return "1080P"
	default:
		return fmt.Sprintf("%dx%d", w, h)
	}
}

func formatRDAdaptiveTarget(lnk rdHUDLinkTelemetry) string {
	if lnk.targetBitrateBps <= 0 && lnk.targetFPS <= 0 && lnk.targetScale <= 0 {
		return "—"
	}
	bpsStr := formatRDBitrate(float64(lnk.targetBitrateBps))
	fpsVal := lnk.targetFPS
	scalePct := int(lnk.targetScale*100 + 0.5)
	if scalePct <= 0 {
		scalePct = 100
	}
	out := fmt.Sprintf("%s · %dfps · %d%%", bpsStr, fpsVal, scalePct)
	if lnk.congestionState != "" && lnk.congestionState != "normal" {
		out += " · " + lnk.congestionState
	}
	return out
}

type rdHUDComputedMetrics struct {
	topOff      float32
	duration    string
	routeLbl    string
	routeCol    ui.Color
	codec       string
	resFull     string
	resTier     string
	fps         int
	fpsText     string
	fpsCol      ui.Color
	rttCompact  string
	rttExpanded string
	rttCol      ui.Color
	frmMs       float64
	frmCompact  string
	frmExpanded string
	frmCol      ui.Color
	lossCompact string
	lossCol     ui.Color
}

func (r *Controller) computeRDHUDMetrics(ch rdChromePalette, st *remoteDesktopState, mobile bool) rdHUDComputedMetrics {
	topOff := float32(10)
	if mobile {
		topOff = 60
	}
	routeLbl := r.remoteDesktopHUDTransportLabel()
	routeCol := ch.fgPrimary
	switch routeLbl {
	case "QUIC P2P", "QUIC Tailscale":
		routeCol = ch.emerald
		if st.viewportHUD.hasRTT && st.viewportHUD.rttUs >= 120_000 {
			routeCol = ch.amber
		}
	case "QUIC Relay":
		routeCol = ch.amber
	}
	codec := strings.ToUpper(string(st.codec))
	if codec == "" {
		codec = "—"
	}
	if st.avDisplay.hdrEnabled && st.codec == kongproto.RemoteHostCodecHEVC {
		codec += " HDR"
	} else if st.avDisplay.chroma444Enabled && st.codec == kongproto.RemoteHostCodecHEVC {
		codec += " 4:4:4"
	}
	resFull := "—"
	if st.decoder.frameW > 0 && st.decoder.frameH > 0 {
		resFull = fmt.Sprintf("%dx%d", st.decoder.frameW, st.decoder.frameH)
	}
	fps := int(st.viewportHUD.shownFPS + 0.5)
	if fps <= 0 {
		fps = st.decoder.measuredFPS
	}
	if fps <= 0 {
		fps = st.decoder.streamFPS
	}
	fpsText, fpsCol := "— fps", ch.fgMuted
	if fps > 0 {
		fpsText = fmt.Sprintf("%d fps", fps)
		fpsCol = ch.fgPrimary
		if fps < 20 {
			fpsCol = ch.amber
		}
	}
	rttCompact, rttExpanded, rttCol := "— ms", "—", ch.fgPrimary
	if st.viewportHUD.hasRTT {
		rttMsFloat := float64(st.viewportHUD.rttUs) / 1000.0
		rttRounded := (st.viewportHUD.rttUs + 500) / 1000
		rttCompact = fmt.Sprintf("%d ms", rttRounded)
		if rttMsFloat < 0.1 {
			rttExpanded = "< 0.1 ms"
		} else if rttMsFloat < 10.0 {
			rttExpanded = fmt.Sprintf("%.1f ms", rttMsFloat)
		} else {
			rttExpanded = rttCompact
		}
		if rttMsFloat >= 100 {
			rttCol = ch.danger
		} else if rttMsFloat >= 45 {
			rttCol = ch.amber
		}
	} else if st.viewportHUD.rttMs > 0 {
		rttCompact = fmt.Sprintf("%d ms", st.viewportHUD.rttMs)
		rttExpanded = rttCompact
		if st.viewportHUD.rttMs >= 100 {
			rttCol = ch.danger
		} else if st.viewportHUD.rttMs >= 45 {
			rttCol = ch.amber
		}
	} else {
		rttCol = ch.fgMuted
	}
	frmMs := st.viewportHUD.effectiveFrameLatencyMs()
	frmCompact, frmExpanded, frmCol := "— ms frm.", "—", ch.fgMuted
	if frmMs > 0 {
		frmCompact = fmt.Sprintf("%d ms frm.", int(frmMs+0.5))
		frmExpanded = fmt.Sprintf("%.1f ms", frmMs)
		frmCol = ch.fgPrimary
		if frmMs >= 120 {
			frmCol = ch.danger
		} else if frmMs >= 60 {
			frmCol = ch.amber
		}
	}
	effLoss := max(0.0, st.viewportHUD.link.effectiveLossPct)
	lossCol := ch.fgPrimary
	if effLoss > 2.0 {
		lossCol = ch.danger
	} else if effLoss > 0.5 {
		lossCol = ch.amber
	}
	return rdHUDComputedMetrics{
		topOff:      topOff,
		duration:    formatRDSessionDuration(st.viewportHUD.streamConnectedAt),
		routeLbl:    routeLbl,
		routeCol:    routeCol,
		codec:       codec,
		resFull:     resFull,
		resTier:     formatRDResolutionTier(st.decoder.frameW, st.decoder.frameH),
		fps:         fps,
		fpsText:     fpsText,
		fpsCol:      fpsCol,
		rttCompact:  rttCompact,
		rttExpanded: rttExpanded,
		rttCol:      rttCol,
		frmMs:       frmMs,
		frmCompact:  frmCompact,
		frmExpanded: frmExpanded,
		frmCol:      frmCol,
		lossCompact: fmt.Sprintf("%.1f%% loss", effLoss),
		lossCol:     lossCol,
	}
}

func (r *Controller) renderRDCompactHUD(c *ui.Context, ch rdChromePalette, tx locales.Messages, mobile bool) {
	st := r.remoteDesktopState()
	m := r.computeRDHUDMetrics(ch, st, mobile)
	fpsText := m.fpsText
	if m.fps <= 0 {
		fpsText = "0 fps"
	}
	lines := []struct {
		text string
		col  ui.Color
	}{
		{m.duration, ch.fgMuted},
		{m.routeLbl, m.routeCol},
		{fpsText, m.fpsCol},
		{formatRDCompactBitrate(st.viewportHUD.bitrateBps), ch.fgPrimary},
		{m.rttCompact, m.rttCol},
		{m.frmCompact, m.frmCol},
		{m.lossCompact, m.lossCol},
		{m.resTier, ch.fgMuted},
	}
	btn := ui.ButtonBase(c.Key("rd-debug-hud")).Column().Absolute().Top(m.topOff).Right(10).Width(136).
		Padding(8, 10).Gap(2).Radius(10).AlignItems(ui.Start).
		Background(ui.RGBA(17, 24, 34, 0.86)).Border(0.5, ui.RGBA(255, 255, 255, 0.14)).
		Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.52)).
		Label(tx.RemoteDesktopHUDExpandTip()).Tooltip(tx.RemoteDesktopHUDExpandTip())
	btn.Children(func() {
		for _, ln := range lines {
			ui.Text(c, ln.text).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).FontFeatures("tnum").TextColor(ln.col).SingleLine()
		}
	})
	btn.OnClick(func() {
		st.viewportHUD.hudMode = rdHUDModeExpanded
		r.host.InvalidateAllWindows()
	})
}

func (r *Controller) renderRDDebugHUD(c *ui.Context, ch rdChromePalette, tx locales.Messages, mobile bool) {
	st := r.remoteDesktopState()
	m := r.computeRDHUDMetrics(ch, st, mobile)
	decodeText := "—"
	if st.viewportHUD.decodeMs > 0 {
		decodeText = fmt.Sprintf("%.1f ms", st.viewportHUD.decodeMs)
	}
	bitrateText := formatRDBitrate(st.viewportHUD.bitrateBps)
	scaleLbl := tx.RemoteDesktopFitWindow()
	if st.zoom > 1.01 {
		pct := strconv.Itoa(int(st.zoom*100 + 0.5))
		if st.viewportHUD.scaleActual {
			scaleLbl = "1:1 · " + pct + "%"
		} else {
			scaleLbl = pct + "%"
		}
	}
	inputLbl, inputCol := tx.RemoteDesktopWatching(), ch.info
	if st.leaseID != "" {
		inputLbl, inputCol = tx.RemoteDesktopControlling(), ch.emerald
	}
	lnk := st.viewportHUD.link
	halfRTT := lnk.halfRTTMs
	if halfRTT <= 0 {
		if st.viewportHUD.rttUs > 0 {
			halfRTT = float64(st.viewportHUD.rttUs) / 2000.0
		} else if st.viewportHUD.rttMs > 0 {
			halfRTT = float64(st.viewportHUD.rttMs) / 2.0
		}
	}
	decRnd := lnk.decodeRenderMs
	if decRnd <= 0 && st.viewportHUD.decodeMs > 0 {
		decRnd = st.viewportHUD.decodeMs
	}

	hud := ui.ButtonBase(c.Key("rd-debug-hud")).Column().Absolute().Top(m.topOff).Right(10).Width(272).
		Padding(8, 10).Gap(3).Radius(10).AlignItems(ui.Stretch).
		Background(ui.RGBA(0, 0, 0, 0.84)).Border(0.5, ui.RGBA(255, 255, 255, 0.14)).
		Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.52)).
		Label(tx.RemoteDesktopHUDCollapseTip()).Tooltip(tx.RemoteDesktopHUDCollapseTip())
	hud.Children(func() {
		pair := func(left string, leftCol ui.Color, right string, rightCol ui.Color) {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, left).Grow(1).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(leftCol).SingleLine().Ellipsis("…")
				ui.Text(c, right).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).FontFeatures("tnum").TextColor(rightCol).SingleLine()
			})
		}
		pair(m.duration, ch.fgMuted, tx.RemoteDesktopHUDCompact()+" ▴", ch.info)
		pair(m.routeLbl, m.routeCol, m.codec, ch.fgPrimary)
		pair(m.resFull, ch.fgMuted, m.fpsText, m.fpsCol)
		ui.Box(c).FillWidth().Height(0.5).Margin(2, 0).Background(ui.RGBA(255, 255, 255, 0.12))
		pair(tx.RemoteDesktopDebugRTT(), ch.fgMuted, m.rttExpanded, m.rttCol)
		pair(tx.RemoteDesktopDebugDecode(), ch.fgMuted, decodeText, ch.fgPrimary)
		pair(tx.RemoteDesktopHUDFrameLatency(), ch.fgMuted, m.frmExpanded, m.frmCol)
		pair(tx.RemoteDesktopHUDStageSend(), ch.fgFaint, fmt.Sprintf("%.1f / %.1f / %.1f ms", lnk.capDelayMs, lnk.encodeDelayMs, lnk.pacerDelayMs), ch.fgMuted)
		pair(tx.RemoteDesktopHUDStageRecv(), ch.fgFaint, fmt.Sprintf("%.1f / %.1f / %.1f ms", halfRTT, lnk.assemblyDelayMs, decRnd), ch.fgMuted)
		pair(tx.RemoteDesktopHUDLoss(), ch.fgMuted, fmt.Sprintf("%.1f%% → %.1f%%", max(0.0, lnk.rawLossPct), max(0.0, lnk.effectiveLossPct)), m.lossCol)
		pair(tx.RemoteDesktopHUDFEC(), ch.fgMuted, fmt.Sprintf("+%.1f%% · %d/%d", max(0.0, lnk.fecOverheadPct), lnk.fecRecoveredPkts, lnk.nackRecoveredPkts), ch.fgPrimary)
		pair(tx.RemoteDesktopHUDAdaptive(), ch.fgMuted, formatRDAdaptiveTarget(lnk), ch.fgPrimary)
		pair(tx.RemoteDesktopDebugBitrate(), ch.fgMuted, bitrateText, ch.fgPrimary)
		if st.viewportHUD.txBytes > 0 || st.viewportHUD.rxBytes > 0 {
			pair(tx.RemoteDesktopDebugTraffic(), ch.fgMuted,
				"↑ "+kit.FormatBytesIEC(st.viewportHUD.txBytes)+" / ↓ "+kit.FormatBytesIEC(st.viewportHUD.rxBytes), ch.fgPrimary)
		}
		pair(tx.RemoteDesktopDebugScale(), ch.fgMuted, scaleLbl, ch.fgPrimary)
		pair(tx.RemoteDesktopDebugInput(), ch.fgMuted, inputLbl, inputCol)
		if st.viewportHUD.frameDecoded > 0 || st.viewportHUD.frameDrops > 0 || st.viewportHUD.stutters > 0 {
			dropCol := ch.fgPrimary
			if st.viewportHUD.frameDrops > 0 {
				dropCol = ch.amber
			}
			stutterCol := ch.fgPrimary
			if st.viewportHUD.stutters > 0 {
				stutterCol = ch.danger
			}
			pair(tx.RemoteDesktopDebugFrames(), ch.fgMuted, strconv.FormatInt(st.viewportHUD.frameDecoded, 10), ch.fgPrimary)
			pair(tx.RemoteDesktopDebugDropped(), ch.fgMuted, strconv.FormatInt(st.viewportHUD.frameDrops, 10), dropCol)
			pair(tx.RemoteDesktopDebugStutters(), ch.fgMuted, strconv.FormatInt(st.viewportHUD.stutters, 10), stutterCol)
		}
		if len(st.viewportHUD.stutterTimeline) > 0 {
			renderRDHUDStutterChart(c, ch, st.viewportHUD.stutterTimeline)
		}
	})
	hud.OnClick(func() {
		st.viewportHUD.hudMode = rdHUDModeCompact
		r.host.InvalidateAllWindows()
	})
}

func renderRDHUDStutterChart(c *ui.Context, ch rdChromePalette, timeline []float64) {
	ui.Box(c).FillWidth().Height(0.5).Margin(3, 0, 2, 0).Background(ui.RGBA(255, 255, 255, 0.12))
	const chartH = float32(32)
	ui.Box(c.Key("rd-stutter-chart")).FillWidth().Height(chartH).Clip().Children(func() {
		// 50ms stutter threshold hairline at 25% height (50/200ms).
		ui.Box(c).Absolute().Left(0).Right(0).Bottom(chartH * 0.25).Height(0.5).
			Background(ui.RGBA(248, 113, 113, 0.35))
		ui.Row(c).Fill().Gap(1.5).AlignItems(ui.End).Children(func() {
			n := len(timeline)
			start := 0
			if n > 40 {
				start = n - 40
			}
			for i := start; i < n; i++ {
				ms := timeline[i]
				frac := float32(ms / 200.0)
				if frac < 0.08 {
					frac = 0.08
				}
				if frac > 1.0 {
					frac = 1.0
				}
				col := ch.info.Alpha(0.85)
				if ms >= 50.0 {
					col = ch.danger
				}
				ui.Box(c).Grow(1).Height(chartH * frac).Radius(1).Background(col)
			}
		})
	})
}

func (r *Controller) renderRDTouchGesturePill(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	bot := float32(16)
	if r.remoteDesktopIsAppMode(st) {
		bot = 52
	} else if st.zoom > 1.01 {
		bot = 64
	}
	lbl := tx.RemoteDesktopTouchModeAntiShort()
	tip := tx.RemoteDesktopTouchAntiDrag()
	active := !st.cursorClip.touch.isClassicDrag()
	if !active {
		lbl = tx.RemoteDesktopTouchModeClassicShort()
		tip = tx.RemoteDesktopTouchClassicDrag()
	}
	btn := ui.ButtonBase(c.Key("rd-touch-drag-toggle")).Absolute().Bottom(bot).Left(12).
		Height(32).Padding(0, 11).Radius(16).Center().
		Background(ui.RGBA(17, 24, 34, 0.84)).Border(0.5, ui.RGBA(255, 255, 255, 0.16)).
		Label(lbl).Tooltip(tip).AccessSelected(active)
	btn.Children(func() {
		ui.Text(c, lbl).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(ch.fgPrimary).SingleLine()
	})
	btn.OnClick(func() {
		r.remoteDesktopToggleTouchDragMode()
	})
}

func (r *Controller) remoteDesktopDetailText(tx locales.Messages) string {
	st := r.remoteDesktopState()
	switch st.detail {
	case "control_lease_conflict":
		return tx.RemoteDesktopLeaseConflict()
	case "accessibility_required":
		return tx.RemoteDesktopAccessibilityNeeded()
	case "needs_restart":
		return tx.RemoteDesktopNeedsRestart()
	case "window":
		return tx.RemoteDesktopReadOnly()
	case "privacy_escape":
		return tx.RemoteDesktopControlEndedThere()
	}
	return st.detail
}
