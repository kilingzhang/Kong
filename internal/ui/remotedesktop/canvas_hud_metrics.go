package remotedesktop

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	return fmt.Sprintf("%02d:%02d:%02d", totalSec/3600, totalSec%3600/60, totalSec%60)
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
	duration    string
	routeLbl    string
	routeCol    s.Color
	codec       string
	resFull     string
	resTier     string
	fps         int
	fpsText     string
	fpsCol      s.Color
	rttCompact  string
	rttExpanded string
	rttCol      s.Color
	frmMs       float64
	frmCompact  string
	frmExpanded string
	frmCol      s.Color
	lossCompact string
	lossCol     s.Color
}

func (r *Controller) computeRDHUDMetrics(ch rdChromePalette, st *remoteDesktopState) rdHUDComputedMetrics {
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

// rdHUDRow is a line of figures.
type rdHUDRow struct {
	at          int
	left, right string
	lCol, rCol  s.Color
}

func rdHUDRows(rows ...rdHUDRow) []rdHUDRow {
	for i := range rows {
		rows[i].at = i
	}
	return rows
}

func (r *Controller) compactHUDRows(ch rdChromePalette, st *remoteDesktopState) []rdHUDRow {
	m := r.computeRDHUDMetrics(ch, st)
	if m.fps <= 0 {
		m.fpsText = "0 fps"
	}
	return rdHUDRows(
		rdHUDRow{left: m.duration, lCol: ch.fgMuted},
		rdHUDRow{left: m.routeLbl, lCol: m.routeCol},
		rdHUDRow{left: m.fpsText, lCol: m.fpsCol},
		rdHUDRow{left: formatRDCompactBitrate(st.viewportHUD.bitrateBps), lCol: ch.fgPrimary},
		rdHUDRow{left: m.rttCompact, lCol: m.rttCol},
		rdHUDRow{left: m.frmCompact, lCol: m.frmCol},
		rdHUDRow{left: m.lossCompact, lCol: m.lossCol},
		rdHUDRow{left: m.resTier, lCol: ch.fgMuted},
	)
}

func (r *Controller) hudRows(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) (head, body []rdHUDRow) {
	m, v := r.computeRDHUDMetrics(ch, st), &st.viewportHUD
	head = rdHUDRows(
		rdHUDRow{left: m.duration, lCol: ch.fgMuted, right: tx.RemoteDesktopHUDCompact() + " ▴", rCol: ch.info},
		rdHUDRow{left: m.routeLbl, lCol: m.routeCol, right: m.codec, rCol: ch.fgPrimary},
		rdHUDRow{left: m.resFull, lCol: ch.fgMuted, right: m.fpsText, rCol: m.fpsCol},
	)
	figure := func(label, value string, col s.Color) {
		body = append(body, rdHUDRow{left: label, lCol: ch.fgMuted, right: value, rCol: col})
	}
	// stage is a part of the figure above it.
	stage := func(label string, a, b, c float64) {
		body = append(body, rdHUDRow{left: label, lCol: ch.fgFaint, right: fmt.Sprintf("%.1f / %.1f / %.1f ms", a, b, c), rCol: ch.fgMuted})
	}
	lnk := v.link
	halfRTT := lnk.halfRTTMs
	if halfRTT <= 0 {
		if v.rttUs > 0 {
			halfRTT = float64(v.rttUs) / 2000.0
		} else if v.rttMs > 0 {
			halfRTT = float64(v.rttMs) / 2.0
		}
	}
	decRnd := lnk.decodeRenderMs
	if decRnd <= 0 && v.decodeMs > 0 {
		decRnd = v.decodeMs
	}
	decode := "—"
	if v.decodeMs > 0 {
		decode = fmt.Sprintf("%.1f ms", v.decodeMs)
	}
	figure(tx.RemoteDesktopDebugRTT(), m.rttExpanded, m.rttCol)
	figure(tx.RemoteDesktopDebugDecode(), decode, ch.fgPrimary)
	figure(tx.RemoteDesktopHUDFrameLatency(), m.frmExpanded, m.frmCol)
	stage(tx.RemoteDesktopHUDStageSend(), lnk.capDelayMs, lnk.encodeDelayMs, lnk.pacerDelayMs)
	stage(tx.RemoteDesktopHUDStageRecv(), halfRTT, lnk.assemblyDelayMs, decRnd)
	figure(tx.RemoteDesktopHUDLoss(), fmt.Sprintf("%.1f%% → %.1f%%", max(0.0, lnk.rawLossPct), max(0.0, lnk.effectiveLossPct)), m.lossCol)
	figure(tx.RemoteDesktopHUDFEC(), fmt.Sprintf("+%.1f%% · %d/%d", max(0.0, lnk.fecOverheadPct), lnk.fecRecoveredPkts, lnk.nackRecoveredPkts), ch.fgPrimary)
	figure(tx.RemoteDesktopHUDAdaptive(), formatRDAdaptiveTarget(lnk), ch.fgPrimary)
	figure(tx.RemoteDesktopDebugBitrate(), formatRDBitrate(v.bitrateBps), ch.fgPrimary)
	if v.txBytes > 0 || v.rxBytes > 0 {
		figure(tx.RemoteDesktopDebugTraffic(), "↑ "+kit.FormatBytesIEC(v.txBytes)+" / ↓ "+kit.FormatBytesIEC(v.rxBytes), ch.fgPrimary)
	}
	scale := tx.RemoteDesktopFitWindow()
	if st.zoom > 1.01 {
		scale = strconv.Itoa(int(st.zoom*100+0.5)) + "%"
		if v.scaleActual {
			scale = "1:1 · " + scale
		}
	}
	figure(tx.RemoteDesktopDebugScale(), scale, ch.fgPrimary)
	if st.leaseID != "" {
		figure(tx.RemoteDesktopDebugInput(), tx.RemoteDesktopControlling(), ch.emerald)
	} else {
		figure(tx.RemoteDesktopDebugInput(), tx.RemoteDesktopWatching(), ch.info)
	}
	if v.frameDecoded > 0 || v.frameDrops > 0 || v.stutters > 0 {
		count := func(label string, n int64, bad s.Color) {
			if n <= 0 {
				bad = ch.fgPrimary
			}
			figure(label, strconv.FormatInt(n, 10), bad)
		}
		count(tx.RemoteDesktopDebugFrames(), v.frameDecoded, ch.fgPrimary)
		count(tx.RemoteDesktopDebugDropped(), v.frameDrops, ch.amber)
		count(tx.RemoteDesktopDebugStutters(), v.stutters, ch.danger)
	}
	return head, rdHUDRows(body...)
}

// rdHUDPanel is the panel of figures in the corner of the picture. A press
// shows more of them, or less.
func rdHUDPanel(st *remoteDesktopState, phone bool, tip, next string, look s.Attr) ui.Element {
	top := float32(10)
	if phone {
		top = 60
	}
	return ui.ButtonBase().Key("rd-debug-hud").Label(tip).Tooltip(tip).Style(s.Position(s.Absolute), s.Top(top), s.Right(10), s.Direction(s.Vertical), s.Justify(s.Start),
		s.Padding(8, 10), s.Radius(10), rdRim(s.RGBA(255, 255, 255, 0.14)), s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, 0.52)}),
		s.FontSize(kit.FontCaption), s.FontFeatures("tnum"), look).
		OnClick(func() { st.viewportHUD.hudMode = next })
}

func rdHUDKey(row rdHUDRow) int { return row.at }

func (r *Controller) renderRDCompactHUD(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, phone bool) {
	look := s.Of(s.Width(136), s.Gap(2), s.Align(s.Start), s.Background(s.RGBA(17, 24, 34, 0.86)), s.FontWeight(kit.WeightMedium))
	rdHUDPanel(st, phone, tx.RemoteDesktopHUDExpandTip(), rdHUDModeExpanded, look).Children(func() {
		live.Each(func() []rdHUDRow { return r.compactHUDRows(ch, st) }, rdHUDKey, func(_ int, row func() rdHUDRow) {
			rdLabel(func() string { return row().left }).Style(s.TextColor(func() s.Color { return row().lCol }))
		})
	})
}

func (r *Controller) renderRDDebugHUD(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, phone bool) {
	head, body := live.Two(func() (_, _ []rdHUDRow) { return r.hudRows(ch, tx, st) })
	faint := s.RGBA(255, 255, 255, 0.12)
	look := s.Of(s.Width(272), s.Gap(3), s.Align(s.Stretch), s.Background(s.RGBA(0, 0, 0, 0.84)))
	rdHUDPanel(st, phone, tx.RemoteDesktopHUDCollapseTip(), rdHUDModeCompact, look).Children(func() {
		line := func(_ int, row func() rdHUDRow) {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				rdLabel(func() string { return row().left }).Style(s.Grow(1), s.TextColor(func() s.Color { return row().lCol }))
				rdLabel(func() string { return row().right }).Style(s.FontWeight(kit.WeightMedium), s.TextColor(func() s.Color { return row().rCol }))
			})
		}
		live.Each(head, rdHUDKey, line)
		ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Margin(2, 0), s.Background(faint))
		live.Each(body, rdHUDKey, line)
		live.Show(func() bool { return len(st.viewportHUD.stutterTimeline) > 0 }, func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Margin(3, 0, 2, 0), s.Background(faint))
			renderRDStutterChart(ch, st)
		})
	})
}

// renderRDStutterChart draws how long the newest pictures were on the screen,
// up to 200 ms, with a line where it begins to show.
func renderRDStutterChart(ch rdChromePalette, st *remoteDesktopState) {
	const most, bars, gap = 200.0, 40, float32(1.5)
	newest := func() []float64 {
		all := st.viewportHUD.stutterTimeline
		return all[max(0, len(all)-bars):]
	}
	chart := ui.Box().Key("rd-stutter-chart").Style(s.Width(s.Fill), s.Height(32))
	chart.Draw(func(pt *ui.Painter, at ui.Rect) {
		shown := newest()
		pt.Fill(ui.Rect{X: at.X, Y: at.Y + at.H*.75 - .5, W: at.W, H: .5}, s.RGBA(248, 113, 113, 0.35), 0)
		w := (at.W - gap*float32(len(shown)-1)) / float32(len(shown))
		for i, ms := range shown {
			h, col := at.H*float32(min(1, max(.08, ms/most))), ch.info.Alpha(0.85)
			if ms >= most/4 {
				col = ch.danger
			}
			pt.Fill(ui.Rect{X: at.X + float32(i)*(w+gap), Y: at.Y + at.H - h, W: w, H: h}, col, 1)
		}
	})
	ui.WatchFunc(live.Of(func() []float64 { return slices.Clone(newest()) }), func(_, _ []float64) { chart.Repaint() }, slices.Equal[[]float64])
}

// detailText is what stands in the way of control, in the user's words.
func (st *remoteDesktopState) detailText(tx locales.Messages) string {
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
