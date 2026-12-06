package devices

import (
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

type connMonitorAggregate struct {
	directCount  int
	relayedCount int
	anyOnline    bool
	totalTx      uint64
	totalRx      uint64
	txBps        float64
	rxBps        float64
}

// RenderConnectionsMonitorDialog renders the on-demand dual-line Connections Monitor dialog.
func (d *Controller) RenderConnectionsMonitorDialog(c *ui.Context, p kit.Palette) {
	if !d.ConnMonitor.Open {
		return
	}
	tx := d.host.Tx(c)
	t := c.Theme()
	_, cardColor, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)

	dismiss := func() { d.CloseConnectionsMonitor() }
	ui.DialogBase(c.Key("connections-monitor-dialog"), &d.ConnMonitor.Open, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, bodyMaxH := d.host.ConfigureAdaptiveDialog(c, backdrop, panel, 660)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(12).Clip()
		d.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{
			Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 14, TopPad: 18, HorizPad: 0, BottomPad: 0,
		})
		if d.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
			Key: "connections-monitor-dialog", Sheet: sheet, Open: &d.ConnMonitor.Open, OnDismiss: dismiss, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha),
		}) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, dismiss)
			agg := d.computeConnMonitorAggregate(tx)
			d.renderConnMonitorHeader(c, p, tx, agg.anyOnline, dismiss)
			d.renderConnMonitorSummaryStrip(c, p, tx, cardColor, agg)
			scrollMaxH := float32(518)
			if bodyMaxH > 0 {
				scrollMaxH = min(float32(518), max(float32(180), bodyMaxH-92))
			}
			d.renderConnMonitorBody(c, p, tx, cardColor, scrollMaxH)
		})
	})
}

func (d *Controller) renderConnMonitorHeader(c *ui.Context, p kit.Palette, tx locales.Messages, anyOnline bool, dismiss func()) {
	disableMotion := d.host.MotionDisabled(c)
	ui.Row(c).FillWidth().Padding(0, 18).AlignItems(ui.Center).Gap(8).Shrink(0).Children(func() {
		dotCol := p.Muted
		if anyOnline {
			dotCol = p.Success
		}
		kit.RenderPixelStateDot(c, 8, dotCol, dotCol.Mix(ui.Hex("#ffffff"), .28), anyOnline, disableMotion).Shrink(0)
		ui.Text(c, tx.ConnMonitorTitle()).FontSize(15.5).FontWeight(650).TextColor(p.Text).SingleLine().Shrink(0)
		ui.Spacer(c)

		// Keep the button enabled while a fetch is in flight. Disabling it
		// drops the hover state and makes its background flash on every
		// automatic poll. RefreshConnectionsMonitorOnce already ignores
		// overlapping calls.
		kit.SettingsButton(c, "conn-monitor-refresh", p, tx.ConnMonitorRefresh()).
			OnClick(d.RefreshConnectionsMonitorOnce)
		kit.SettingsButton(c, "conn-monitor-p2p-diag", p, tx.ConnMonitorOpenP2PDiag()).
			OnClick(func() {
				d.CloseConnectionsMonitor()
				d.OpenP2PDiagnostics()
			})
		kit.SettingsPrimaryButton(c, "conn-monitor-done", p, tx.PairModalDone()).
			OnClick(dismiss)
	})
}

func (d *Controller) renderConnMonitorSummaryStrip(c *ui.Context, p kit.Palette, tx locales.Messages, cardColor ui.Color, agg connMonitorAggregate) {
	topoVal := tx.ConnMonitorSummaryOffline()
	topoColor := p.Muted
	switch {
	case agg.directCount > 0 && agg.relayedCount > 0:
		topoVal = tx.ConnMonitorSummaryDirectFmt(agg.directCount) + " · " + tx.ConnMonitorSummaryRelayedFmt(agg.relayedCount)
		topoColor = p.Warning
	case agg.directCount > 0:
		topoVal = tx.ConnMonitorSummaryDirectFmt(agg.directCount)
		topoColor = p.Success
	case agg.relayedCount > 0:
		topoVal = tx.ConnMonitorSummaryRelayedFmt(agg.relayedCount)
		topoColor = p.Warning
	}
	speedVal := fmt.Sprintf("↑ %s  ↓ %s", kit.FormatBytesRate(agg.txBps), kit.FormatBytesRate(agg.rxBps))
	trafficVal := fmt.Sprintf("↑ %s  ↓ %s", kit.FormatBytesIEC(agg.totalTx), kit.FormatBytesIEC(agg.totalRx))

	if !d.host.IsDesktopPlatform() {
		ui.Column(c).FillWidth().Padding(0, 18).Gap(6).Shrink(0).Children(func() {
			renderConnSummaryCard(c, p, cardColor, tx.ConnMonitorSummaryTopology(), topoVal, topoColor, false)
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				renderConnSummaryCard(c, p, cardColor, tx.ConnMonitorSummarySpeed(), speedVal, p.Text, true)
				renderConnSummaryCard(c, p, cardColor, tx.ConnMonitorSummaryTraffic(), trafficVal, p.Text, true)
			})
		})
		return
	}
	ui.Row(c).FillWidth().Padding(0, 18).Gap(8).Shrink(0).Children(func() {
		renderConnSummaryCard(c, p, cardColor, tx.ConnMonitorSummaryTopology(), topoVal, topoColor, true)
		renderConnSummaryCard(c, p, cardColor, tx.ConnMonitorSummarySpeed(), speedVal, p.Text, true)
		renderConnSummaryCard(c, p, cardColor, tx.ConnMonitorSummaryTraffic(), trafficVal, p.Text, true)
	})
}

func renderConnSummaryCard(c *ui.Context, p kit.Palette, cardColor ui.Color, title, value string, valColor ui.Color, grow bool) {
	box := ui.Column(c).Padding(9, 11).Radius(8).Background(cardColor).Border(1, p.Border).Gap(3)
	if grow {
		box.Grow(1).MinWidth(0)
	} else {
		box.FillWidth()
	}
	box.Children(func() {
		ui.Text(c, title).FontSize(10.5).FontWeight(500).TextColor(p.Muted).SingleLine().Ellipsis("…")
		ui.Text(c, value).FontSize(12.5).FontWeight(600).FontFeatures("tnum").TextColor(valColor).SingleLine().Ellipsis("…")
	})
}

func (d *Controller) renderConnMonitorBody(c *ui.Context, p kit.Palette, tx locales.Messages, cardColor ui.Color, scrollMaxH float32) {
	peers := sortedConnMonitorPeers(d.ConnMonitor.Snapshot.Peers, d.ConnMonitor.FocusHostID)
	hasContent := d.ConnMonitor.IngressLink.Connected || len(peers) > 0 || len(d.ConnMonitor.MediaLinks) > 0

	scroll := ui.Scroll(c.Key("conn-monitor-scroll")).Vertical().TrackScroll(&d.ConnMonitor.Scroll).FillWidth().MaxHeight(scrollMaxH).ScrollbarInsets(0, 2, 12, 0)
	scroll.Children(func() {
		ui.Column(c).FillWidth().Gap(10).Padding(0, 18, 18, 18).Children(func() {
			if d.ConnMonitor.Err != "" {
				kit.ServerErrorRow(c, "conn-monitor-err", p, tx, d.ConnMonitor.Err, func() {
					d.ConnMonitor.Err = ""
					d.host.InvalidateAllWindows()
				})
			}
			if !hasContent {
				d.renderConnMonitorEmptyState(c, p, tx, cardColor)
				return
			}
			if d.ConnMonitor.IngressLink.Connected {
				d.renderConnIngressCard(c, p, tx, cardColor)
			}
			mediaByPeer := indexMediaLinksByPeer(d.ConnMonitor.MediaLinks)
			matchedMediaKeys := make(map[string]bool)
			for _, peer := range peers {
				matchedMedia := matchingPeerMediaLinks(peer, d.ConnMonitor.MediaLinks, mediaByPeer)
				for _, ml := range matchedMedia {
					matchedMediaKeys[ml.Key] = true
				}
				d.renderConnPeerCard(c, p, tx, cardColor, peer, matchedMedia)
			}
			for _, ml := range d.ConnMonitor.MediaLinks {
				if !matchedMediaKeys[ml.Key] {
					d.renderConnOrphanMediaCard(c, p, tx, cardColor, ml)
				}
			}
		})
	})
}

func (d *Controller) renderConnMonitorEmptyState(c *ui.Context, p kit.Palette, tx locales.Messages, cardColor ui.Color) {
	ui.Column(c).FillWidth().Padding(24, 18).Radius(10).Background(cardColor).Border(1, p.Border).AlignItems(ui.Center).Gap(8).Children(func() {
		kit.NetworkLinksIcon.View(c, 22, p.Muted)
		ui.Text(c, tx.ConnMonitorEmptyTitle()).FontSize(13.5).FontWeight(600).TextColor(p.Text).SingleLine()
		ui.Text(c, tx.ConnMonitorEmptyDetail()).FontSize(12).TextColor(p.Muted)
	})
}

func (d *Controller) renderConnIngressCard(c *ui.Context, p kit.Palette, tx locales.Messages, cardColor ui.Color) {
	ing := d.ConnMonitor.IngressLink
	label := kit.FirstDisplayHostLabel(
		d.host.IngressGatewayDisplayLabel(),
		d.ConnMonitor.Snapshot.IngressLabel,
	)
	if label == "" {
		label = tx.DevicesPairedUnnamed()
	}
	rate := d.ConnMonitor.Rates.Latest("ingress")
	pts := d.ConnMonitor.Rates.History("ingress")

	ui.Column(c.Key("conn-ingress-card")).FillWidth().Padding(11, 13).Radius(10).
		Background(cardColor).Border(1, p.Border).Gap(8).Children(func() {
		subnetRoutes := d.host.LocalServerSnapshot().Status.Network.SubnetRoutes
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			dotColor := p.Success
			if _, isRelay := connDirBadge(tx, ing, subnetRoutes); isRelay {
				dotColor = p.Warning
			}
			ui.Box(c).Size(7, 7).Radius(4).Background(dotColor).Shrink(0)
			ui.Text(c, tx.ConnMonitorIngressTitle()+": "+label).FontSize(13).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			if ing.RTTMs > 0 {
				renderConnMetaPill(c, p, fmt.Sprintf("%d ms", ing.RTTMs), p.Text.Alpha(.06), p.Text.Alpha(.09), p.Muted)
			}
			if ing.ConnectedAtMs > 0 {
				up := kit.FormatUptimeAt(time.UnixMilli(ing.ConnectedAtMs), time.Now())
				ui.Text(c, up).FontSize(11).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Shrink(0)
			}
		})
		d.renderConnDirectionRow(c, p, tx, "→", tx.ConnMonitorDirOutbound(), ing, rate)
		renderConnCardTrafficFooter(c, p, tx, connTrafficFooterSpec{
			Pts:       pts,
			TxBps:     rate.TxBps,
			RxBps:     rate.RxBps,
			TotalTx:   ing.TxBytes,
			TotalRx:   ing.RxBytes,
			TechItems: connDirTechItems(tx, ing),
		})
	})
}

func (d *Controller) renderConnPeerCard(c *ui.Context, p kit.Palette, tx locales.Messages, cardColor ui.Color, peer kongrpc.MeshPeerLinkStats, media []MediaLinkInfo) {
	focus := strings.ToLower(strings.TrimSpace(d.ConnMonitor.FocusHostID))
	focused := focus != "" && (strings.EqualFold(peer.ID, focus) || strings.EqualFold(peer.HostID, focus))
	borderColor := p.Border
	if focused {
		borderColor = p.Accent.Alpha(.50)
	}
	subnetRoutes := d.host.LocalServerSnapshot().Status.Network.SubnetRoutes
	dotColor, maxRTT, latestConnMs := connPeerHeaderStatus(p, tx, peer, subnetRoutes)
	ctrlTx, ctrlRx, sharedBidi := PeerEffectiveControlBytes(peer)
	peerTx, peerRx := ctrlTx, ctrlRx
	for _, ml := range media {
		peerTx += ml.TxBytes
		peerRx += ml.RxBytes
	}
	totalRate := d.ConnMonitor.Rates.Latest(peerTotalRateKey(peer.ID))
	pts := d.ConnMonitor.Rates.History(peerTotalRateKey(peer.ID))
	if totalRate.At.IsZero() {
		for _, ml := range media {
			totalRate.RxBps += ml.BitrateBps
		}
	}

	ui.Column(c.Key("conn-peer-card-"+peer.ID)).FillWidth().Padding(11, 13).Radius(10).
		Background(cardColor).Border(1, borderColor).Gap(8).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Box(c).Size(7, 7).Radius(4).Background(dotColor).Shrink(0)
			name := d.connMonitorPeerDisplayName(peer)
			ui.Text(c, name).FontSize(13).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			if maxRTT > 0 {
				renderConnMetaPill(c, p, fmt.Sprintf("%d ms", maxRTT), p.Text.Alpha(.06), p.Text.Alpha(.09), p.Muted)
			}
			if rec, ok := d.remoteHostRecordForPeer(peer); ok {
				conn, _ := d.host.RemoteConnSnapshot(rec.ID)
				d.renderRemoteRoutePolicyButton(c, p, tx, rec, conn, 20, "conn-monitor-route-policy")
			}
			if latestConnMs > 0 {
				up := kit.FormatUptimeAt(time.UnixMilli(latestConnMs), time.Now())
				ui.Text(c, up).FontSize(11).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Shrink(0)
			}
		})

		ui.Column(c).FillWidth().Gap(5).Children(func() {
			if sharedBidi {
				rate := d.ConnMonitor.Rates.Latest(peerDirRateKey(peer.ID, "bidi"))
				bidiDir := mergedSharedBidiDir(peer.Outbound, peer.Inbound, ctrlTx, ctrlRx)
				d.renderConnDirectionRow(c, p, tx, "⇄", tx.ConnMonitorDirBidirectional(), bidiDir, rate)
			} else {
				outRate := d.ConnMonitor.Rates.Latest(peerDirRateKey(peer.ID, "out"))
				inRate := d.ConnMonitor.Rates.Latest(peerDirRateKey(peer.ID, "in"))
				d.renderConnDirectionRow(c, p, tx, "→", tx.ConnMonitorDirOutbound(), peer.Outbound, outRate)
				d.renderConnDirectionRow(c, p, tx, "←", tx.ConnMonitorDirInbound(), peer.Inbound, inRate)
			}
			for _, ml := range media {
				mRate := d.ConnMonitor.Rates.Latest(mediaRateKey(ml))
				if mRate.RxBps == 0 && ml.BitrateBps > 0 {
					mRate.RxBps = ml.BitrateBps
				}
				d.renderConnMediaRow(c, p, tx, ml, mRate)
			}
		})

		renderConnCardTrafficFooter(c, p, tx, connTrafficFooterSpec{
			Pts:       pts,
			TxBps:     totalRate.TxBps,
			RxBps:     totalRate.RxBps,
			TotalTx:   peerTx,
			TotalRx:   peerRx,
			TechItems: connPeerTechItems(tx, peer, sharedBidi),
		})
		if peer.LastError != "" && !peer.Online {
			ui.Text(c, peer.LastError).FontSize(11).TextColor(p.Warning).SingleLine().Ellipsis("…")
		}
	})
}

func (d *Controller) connMonitorPeerDisplayName(peer kongrpc.MeshPeerLinkStats) string {
	var record kongproto.HostRecord
	if rec, ok := d.remoteHostRecordForPeer(peer); ok {
		record = rec
	}
	var cardLabel, cardHostname string
	if record.Card != nil {
		cardLabel = record.Card.Label
		cardHostname = record.Card.Capabilities.Hostname
	}
	name := kit.FirstDisplayHostLabel(record.Label, cardLabel, cardHostname, peer.Label)
	if name == "" {
		name = pathfmt.FirstNonEmptyString(peer.HostID, peer.ID)
	}
	return name
}

func (d *Controller) renderConnOrphanMediaCard(c *ui.Context, p kit.Palette, tx locales.Messages, cardColor ui.Color, ml MediaLinkInfo) {
	mRate := d.ConnMonitor.Rates.Latest(mediaRateKey(ml))
	if mRate.RxBps == 0 && ml.BitrateBps > 0 {
		mRate.RxBps = ml.BitrateBps
	}
	pts := d.ConnMonitor.Rates.History(mediaRateKey(ml))
	_, isRelay := kit.TransportPathBadge(tx, ml.TransportKind, ml.PathKind, "", "", true)
	dotColor := p.Success
	if isRelay {
		dotColor = p.Warning
	}
	title := kit.FirstDisplayHostLabel(ml.Label)
	if title == "" {
		title = kit.FirstNonEmptyString(ml.HostID, ml.RecordID, tx.ConnMonitorDirMedia())
	}
	ui.Column(c.Key("conn-media-card-"+ml.Key)).FillWidth().Padding(11, 13).Radius(10).
		Background(cardColor).Border(1, p.Border).Gap(8).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Box(c).Size(7, 7).Radius(4).Background(dotColor).Shrink(0)
			ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			if ml.RTTMs > 0 {
				renderConnMetaPill(c, p, fmt.Sprintf("%d ms", ml.RTTMs), p.Text.Alpha(.06), p.Text.Alpha(.09), p.Muted)
			}
		})
		d.renderConnMediaRow(c, p, tx, ml, mRate)
		renderConnCardTrafficFooter(c, p, tx, connTrafficFooterSpec{
			Pts:     pts,
			TxBps:   mRate.TxBps,
			RxBps:   mRate.RxBps,
			TotalTx: ml.TxBytes,
			TotalRx: ml.RxBytes,
		})
	})
}

func (d *Controller) renderConnDirectionRow(c *ui.Context, p kit.Palette, tx locales.Messages, arrow, label string, dir kongrpc.LinkDirectionStats, rate ConnRatePoint) {
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(7).Children(func() {
		ui.Text(c, arrow).FontSize(11.5).FontWeight(600).TextColor(p.Muted).Width(14).Shrink(0)
		ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(p.Muted).Shrink(0)

		if !dir.Connected {
			renderConnMetaPill(c, p, tx.ConnMonitorNotConnected(), p.Text.Alpha(.05), p.Text.Alpha(.08), p.Muted)
			ui.Spacer(c)
			return
		}
		subnetRoutes := d.host.LocalServerSnapshot().Status.Network.SubnetRoutes
		badgeLbl, isRelay := connDirBadge(tx, dir, subnetRoutes)
		bg, bd, fg := p.SuccessContainer, p.Success.Alpha(.24), p.SuccessOnContainer
		if isRelay {
			bg, bd, fg = p.WarningContainer, p.Warning.Alpha(.24), p.WarningOnContainer
		}
		renderConnMetaPill(c, p, badgeLbl, bg, bd, fg)

		if ep := connDirectionTargetSummary(tx, dir); ep != "" {
			ui.Text(c, ep).FontSize(10.5).Font(d.host.MonoFontFamily()).FontFeatures("tnum").
				TextColor(p.Tertiary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		} else {
			ui.Spacer(c)
		}

		speed := fmt.Sprintf("↑%s ↓%s", kit.FormatBytesRate(rate.TxBps), kit.FormatBytesRate(rate.RxBps))
		ui.Text(c, speed).FontSize(11).FontWeight(500).FontFeatures("tnum").TextColor(p.Text).SingleLine().Shrink(0)
	})
}

func (d *Controller) renderConnMediaRow(c *ui.Context, p kit.Palette, tx locales.Messages, ml MediaLinkInfo, rate ConnRatePoint) {
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(7).Children(func() {
		ui.Text(c, "▣").FontSize(11).TextColor(p.Accent).Width(14).Shrink(0)
		ui.Text(c, tx.ConnMonitorDirMedia()).FontSize(11.5).FontWeight(500).TextColor(p.Muted).Shrink(0)

		badgeLbl, isRelay := kit.TransportPathBadge(tx, ml.TransportKind, ml.PathKind, "", "", true)
		bg, bd, fg := p.SuccessContainer, p.Success.Alpha(.24), p.SuccessOnContainer
		if isRelay {
			bg, bd, fg = p.WarningContainer, p.Warning.Alpha(.24), p.WarningOnContainer
		}
		renderConnMetaPill(c, p, badgeLbl, bg, bd, fg)

		meta := formatMediaMetaSummary(ml)
		if meta != "" {
			ui.Text(c, meta).FontSize(10.5).FontFeatures("tnum").TextColor(p.Tertiary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		} else {
			ui.Spacer(c)
		}

		speed := fmt.Sprintf("↑%s ↓%s", kit.FormatBytesRate(rate.TxBps), kit.FormatBytesRate(rate.RxBps))
		ui.Text(c, speed).FontSize(11).FontWeight(500).FontFeatures("tnum").TextColor(p.Text).SingleLine().Shrink(0)
	})
}

type connTrafficFooterSpec struct {
	Pts       []ConnRatePoint
	TxBps     float64
	RxBps     float64
	TotalTx   uint64
	TotalRx   uint64
	TechItems []string
}

func renderConnCardTrafficFooter(c *ui.Context, p kit.Palette, tx locales.Messages, spec connTrafficFooterSpec) {
	ui.Column(c).FillWidth().Gap(6).Padding(4, 0, 0, 0).Children(func() {
		renderConnSparkline(c, p, spec.Pts)
		ui.Row(c).FillWidth().Height(15).Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(12).Children(func() {
			speedStr := fmt.Sprintf("↑ %s  ↓ %s", kit.FormatBytesRate(spec.TxBps), kit.FormatBytesRate(spec.RxBps))
			ui.Text(c, speedStr).FontSize(11).FontWeight(500).FontFeatures("tnum").TextColor(p.Text).
				Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			totStr := fmt.Sprintf("%s ↑%s ↓%s", tx.ConnMonitorTotalPrefix(), kit.FormatBytesIEC(spec.TotalTx), kit.FormatBytesIEC(spec.TotalRx))
			ui.Text(c, totStr).FontSize(11).FontFeatures("tnum").TextColor(p.Muted).Shrink(0).SingleLine()
		})
		// Reserve one fixed-height line for technical metadata. Items appear
		// and disappear as packet counters change; wrapping them used to
		// change the card height and shift every card below it.
		ui.Row(c).FillWidth().Height(21).AlignItems(ui.Center).GapX(6).ClipX().Children(func() {
			for _, item := range spec.TechItems {
				ui.Box(c).Padding(2, 7).Radius(4).Background(p.Text.Alpha(.045)).Shrink(0).Children(func() {
					ui.Text(c, item).FontSize(10.5).FontFeatures("tnum").TextColor(p.Muted).SingleLine()
				})
			}
		})
	})
}

func renderConnSparkline(c *ui.Context, p kit.Palette, pts []ConnRatePoint) {
	ui.Box(c).Height(22).FillWidth().Radius(5).Background(p.SurfaceSubtle).Padding(2, 4).Draw(func(pt *ui.Painter, r ui.Rect) {
		baseY := r.Y + r.H - 1
		pt.Line(r.X, baseY, r.X+r.W, baseY, 1, p.Border)
		if len(pts) == 0 || r.W <= 8 || r.H <= 4 {
			return
		}
		maxBps := 1024.0
		for _, ptSample := range pts {
			maxBps = max(maxBps, ptSample.TxBps, ptSample.RxBps)
		}
		slots := connRateHistoryMax
		slotW := r.W / float32(slots)
		barW := max(float32(1.5), (slotW-2)/2)
		usableH := r.H - 4
		startSlot := slots - len(pts)
		txCol := p.Success.Alpha(.85)
		rxCol := p.Accent.Alpha(.85)
		for i, s := range pts {
			x := r.X + float32(startSlot+i)*slotW + 1
			if s.TxBps > 0 {
				h := max(float32(2), min(usableH, float32(s.TxBps/maxBps)*usableH))
				pt.Fill(ui.Rect{X: x, Y: baseY - h, W: barW, H: h}, txCol, 1)
			}
			if s.RxBps > 0 {
				h := max(float32(2), min(usableH, float32(s.RxBps/maxBps)*usableH))
				pt.Fill(ui.Rect{X: x + barW + 1, Y: baseY - h, W: barW, H: h}, rxCol, 1)
			}
		}
	})
}

func renderConnMetaPill(c *ui.Context, _ kit.Palette, label string, bg, border, fg ui.Color) {
	ui.Box(c).Height(19).Padding(0, 6).Radius(5).Background(bg).Border(1, border).Center().Shrink(0).Children(func() {
		ui.Text(c, label).FontSize(10.5).FontWeight(550).FontFeatures("tnum").TextColor(fg).SingleLine()
	})
}

func (d *Controller) computeConnMonitorAggregate(tx locales.Messages) connMonitorAggregate {
	var agg connMonitorAggregate
	subnetRoutes := d.host.LocalServerSnapshot().Status.Network.SubnetRoutes
	if d.ConnMonitor.IngressLink.Connected {
		agg.anyOnline = true
		if _, isRelay := connDirBadge(tx, d.ConnMonitor.IngressLink, subnetRoutes); isRelay {
			agg.relayedCount++
		} else {
			agg.directCount++
		}
		agg.totalTx += d.ConnMonitor.IngressLink.TxBytes
		agg.totalRx += d.ConnMonitor.IngressLink.RxBytes
	}
	for _, peer := range d.ConnMonitor.Snapshot.Peers {
		dirs := []kongrpc.LinkDirectionStats{peer.Outbound}
		ctrlTx, ctrlRx, sharedBidi := PeerEffectiveControlBytes(peer)
		if !sharedBidi {
			dirs = append(dirs, peer.Inbound)
		}
		for _, dir := range dirs {
			if !dir.Connected {
				continue
			}
			agg.anyOnline = true
			if _, isRelay := connDirBadge(tx, dir, subnetRoutes); isRelay {
				agg.relayedCount++
			} else {
				agg.directCount++
			}
		}
		agg.totalTx += ctrlTx
		agg.totalRx += ctrlRx
	}
	for _, ml := range d.ConnMonitor.MediaLinks {
		agg.anyOnline = true
		agg.totalTx += ml.TxBytes
		agg.totalRx += ml.RxBytes
	}
	tot := d.ConnMonitor.Rates.Latest("__total__")
	agg.txBps = tot.TxBps
	agg.rxBps = tot.RxBps
	return agg
}

func remoteAddrInSubnetRoutes(raw string, subnetRoutes []string) bool {
	if len(subnetRoutes) == 0 {
		return false
	}
	addr := strings.TrimSpace(raw)
	if addr == "" {
		return false
	}
	host := addr
	if strings.Contains(addr, "://") {
		if u, err := url.Parse(addr); err == nil && u.Hostname() != "" {
			host = u.Hostname()
		}
	} else if h, _, err := net.SplitHostPort(addr); err == nil && h != "" {
		host = h
	}
	return kongproto.HostInSubnetRoutes(host, subnetRoutes)
}

func connDirBadge(tx locales.Messages, dir kongrpc.LinkDirectionStats, subnetRoutes []string) (string, bool) {
	if strings.EqualFold(strings.TrimSpace(dir.Transport), "lan") &&
		dir.RemoteAddr != "" &&
		remoteAddrInSubnetRoutes(dir.RemoteAddr, subnetRoutes) {
		return kit.TransportPathBadgeWithSubnet(tx, "tailscale", dir.PathKind, "", "", dir.Connected, true)
	}
	tsRelay, tsDirect := "", ""
	if strings.EqualFold(dir.Transport, "tailscale") {
		tsRelay = dir.RelayNode
		if dir.PathKind == "direct" {
			tsDirect = dir.RemoteAddr
			if tsDirect == "" {
				tsDirect = "tailscale"
			}
		}
	}
	return kit.TransportPathBadge(tx, dir.Transport, dir.PathKind, tsRelay, tsDirect, dir.Connected)
}

func connPeerHeaderStatus(p kit.Palette, tx locales.Messages, peer kongrpc.MeshPeerLinkStats, subnetRoutes []string) (ui.Color, int, int64) {
	anyOn := peer.Online || peer.Outbound.Connected || peer.Inbound.Connected
	if !anyOn {
		return p.Muted, 0, 0
	}
	allRelay := true
	anyConnected := false
	maxRTT := 0
	var earliestConn int64
	for _, dir := range []kongrpc.LinkDirectionStats{peer.Outbound, peer.Inbound} {
		if !dir.Connected {
			continue
		}
		anyConnected = true
		if _, isRelay := connDirBadge(tx, dir, subnetRoutes); !isRelay {
			allRelay = false
		}
		if dir.RTTMs > maxRTT {
			maxRTT = dir.RTTMs
		}
		if dir.ConnectedAtMs > 0 && (earliestConn == 0 || dir.ConnectedAtMs < earliestConn) {
			earliestConn = dir.ConnectedAtMs
		}
	}
	if anyConnected && allRelay {
		return p.Warning, maxRTT, earliestConn
	}
	return p.Success, maxRTT, earliestConn
}

func mergedSharedBidiDir(out, in kongrpc.LinkDirectionStats, txB, rxB uint64) kongrpc.LinkDirectionStats {
	merged := out
	if merged.PathKind == "" {
		merged.PathKind = in.PathKind
	}
	if merged.RelayNode == "" {
		merged.RelayNode = in.RelayNode
	}
	if merged.RemoteAddr == "" || (strings.HasPrefix(strings.ToLower(merged.RemoteAddr), "p2p://") &&
		in.RemoteAddr != "" && !strings.HasPrefix(strings.ToLower(in.RemoteAddr), "p2p://")) {
		merged.RemoteAddr = in.RemoteAddr
	}
	if merged.RTTMs == 0 {
		merged.RTTMs = in.RTTMs
	}
	merged.TxBytes = txB
	merged.RxBytes = rxB
	return merged
}

func connDirectionTargetSummary(tx locales.Messages, dir kongrpc.LinkDirectionStats) string {
	tr := strings.ToLower(strings.TrimSpace(dir.Transport))
	if tr == "tailscale" && strings.EqualFold(dir.PathKind, "relay") {
		// Badge already includes the DERP relay region.
		return ""
	}
	if tr == "relay" || (tr == "p2p" && strings.EqualFold(dir.PathKind, "relay") && dir.RelayNode != "") {
		return tx.ConnMonitorRelayViaFmt(dir.RelayNode)
	}
	addr := strings.TrimSpace(dir.RemoteAddr)
	if strings.HasPrefix(strings.ToLower(addr), "p2p://") {
		if len(addr) > 18 {
			return addr[:18] + "…"
		}
	}
	if kongproto.IsIrohEndpointID(addr) {
		return addr[:10] + "…" + addr[len(addr)-6:]
	}
	return addr
}

func connDirTechItems(tx locales.Messages, dir kongrpc.LinkDirectionStats) []string {
	var parts []string
	if dir.CurrentMTU > 0 {
		parts = append(parts, fmt.Sprintf("MTU %d", dir.CurrentMTU))
	}
	if dir.SentPackets > 10 && dir.LostPackets > 0 {
		pct := float64(dir.LostPackets) * 100 / float64(dir.SentPackets)
		parts = append(parts, tx.ConnMonitorLossFmt(fmt.Sprintf("%.1f", pct)))
	}
	if dir.Connected && !strings.EqualFold(dir.PathKind, "relay") && strings.TrimSpace(dir.RelayNode) != "" {
		tr := strings.ToLower(strings.TrimSpace(dir.Transport))
		switch tr {
		case "p2p":
			parts = append(parts, tx.ConnMonitorStandbyRelayFmt(dir.RelayNode))
		case "tailscale":
			parts = append(parts, tx.ConnMonitorStandbyDERPFmt(dir.RelayNode))
		}
	}
	return parts
}

func connPeerTechItems(tx locales.Messages, peer kongrpc.MeshPeerLinkStats, sharedBidi bool) []string {
	items := connDirTechItems(tx, peer.Outbound)
	if sharedBidi {
		return items
	}
	seen := make(map[string]bool, len(items))
	for _, it := range items {
		seen[it] = true
	}
	for _, it := range connDirTechItems(tx, peer.Inbound) {
		if !seen[it] {
			seen[it] = true
			items = append(items, it)
		}
	}
	return items
}

func formatMediaMetaSummary(ml MediaLinkInfo) string {
	var parts []string
	if ml.Codec != "" {
		parts = append(parts, strings.ToUpper(ml.Codec))
	}
	if ml.Width > 0 && ml.Height > 0 {
		parts = append(parts, fmt.Sprintf("%dx%d", ml.Width, ml.Height))
	}
	if ml.FPS > 0 {
		parts = append(parts, fmt.Sprintf("%dfps", ml.FPS))
	}
	return strings.Join(parts, " · ")
}

func indexMediaLinksByPeer(all []MediaLinkInfo) map[string][]MediaLinkInfo {
	if len(all) == 0 {
		return nil
	}
	idx := make(map[string][]MediaLinkInfo, len(all)*2)
	for _, ml := range all {
		for _, cand := range []string{ml.RecordID, ml.HostID} {
			if clean := strings.ToLower(strings.TrimSpace(cand)); clean != "" {
				idx[clean] = append(idx[clean], ml)
			}
		}
	}
	return idx
}
