package devices

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

// RenderConnectionsMonitorDialog renders the on-demand Connections Monitor
// dialog: one link per device, its path, delay, loss, and traffic.
func (d *Controller) RenderConnectionsMonitorDialog(p kit.Palette) {
	tx := d.host.Tx()
	t := kit.Theme()
	_, cardColor, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)

	dismiss := func() { d.CloseConnectionsMonitor() }
	scrimAlpha := float32(.30)
	shadowAlpha := float32(.26)
	borderAlpha := float32(.13)
	if t.Dark {
		scrimAlpha = .58
		shadowAlpha = .54
		borderAlpha = .18
	}
	kit.Dialog(live.Field(func() *bool { return &d.ConnMonitor.Open }), kit.DialogOpts{
		Key:   "connections-monitor-dialog",
		Width: 660, Radius: 14, Top: 18, Side: 0, Bottom: 0, Gap: 12,
		Ground: popupColor, Edge: style.Palette.Text.Alpha(borderAlpha), Shade: scrimAlpha, Shadow: style.BoxShadow{X: 0, Y: 20, Blur: 52, Spread: 0, Color: style.Hex("#000000").Alpha(shadowAlpha)},
		Shut: dismiss,
	}, func(_ ui.Element, room kit.DialogRoom) {
		ui.Shortcut(0, ui.KeyEscape, dismiss)
		agg := live.Of(func() connMonitorAggregate { return d.computeConnMonitorAggregate(tx) })
		live.View(func() {
			d.renderConnMonitorHeader(p, tx, live.Read(func() bool { return agg().anyOnline }), dismiss)
			d.renderConnMonitorSummaryStrip(p, tx, cardColor, live.Read(agg))
		})
		scrollMaxH := live.Of(func() float32 {
			if room.Height() > 0 {
				return min(float32(518), max(float32(180), room.Height()-92))
			}
			return 518
		})
		d.renderConnMonitorBody(p, tx, cardColor, scrollMaxH)
	})

}

func (d *Controller) renderConnMonitorHeader(p kit.Palette, tx locales.Messages, anyOnline bool, dismiss func()) {
	disableMotion := kit.MotionContextDisabled()
	ui.Row().Style(style.Width(style.Fill), style.Padding(0, 18), style.Align(style.Center), style.Gap(8), style.NoShrink(true)).Children(func() {
		dotCol := p.Muted
		if anyOnline {
			dotCol = p.Success
		}
		kit.RenderPixelStateDot(8, dotCol, dotCol.Mix(style.Hex("#ffffff"), .28), anyOnline, disableMotion).Style(style.NoShrink(true))
		ui.Text(tx.ConnMonitorTitle()).Style(style.FontSize(kit.FontHeading), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text), style.SingleLine(true), style.NoShrink(true))
		ui.Spacer()

		// Keep the button enabled while a fetch is in flight. Disabling it
		// drops the hover state and makes its background flash on every
		// automatic poll. RefreshConnectionsMonitorOnce already ignores
		// overlapping calls.
		kit.SettingsButton("conn-monitor-refresh", p, tx.ConnMonitorRefresh()).
			OnClick(d.RefreshConnectionsMonitorOnce)
		kit.SettingsButton("conn-monitor-check-network", p, tx.DevicesCheckNetwork()).
			OnClick(func() {
				d.CloseConnectionsMonitor()
				d.OpenNetworkCheck()
			})
		kit.SettingsPrimaryButton("conn-monitor-done", p, tx.DevicesDone()).
			OnClick(dismiss)
	})
}

func (d *Controller) renderConnMonitorSummaryStrip(p kit.Palette, tx locales.Messages, cardColor style.Color, agg connMonitorAggregate) {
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
		ui.Column().Style(style.Width(style.Fill), style.Padding(0, 18), style.Gap(6), style.NoShrink(true)).Children(func() {
			renderConnSummaryCard(p, cardColor, tx.ConnMonitorSummaryTopology(), topoVal, topoColor, false)
			ui.Row().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
				renderConnSummaryCard(p, cardColor, tx.ConnMonitorSummarySpeed(), speedVal, p.Text, true)
				renderConnSummaryCard(p, cardColor, tx.ConnMonitorSummaryTraffic(), trafficVal, p.Text, true)
			})
		})
		return
	}
	ui.Row().Style(style.Width(style.Fill), style.Padding(0, 18), style.Gap(8), style.NoShrink(true)).Children(func() {
		renderConnSummaryCard(p, cardColor, tx.ConnMonitorSummaryTopology(), topoVal, topoColor, true)
		renderConnSummaryCard(p, cardColor, tx.ConnMonitorSummarySpeed(), speedVal, p.Text, true)
		renderConnSummaryCard(p, cardColor, tx.ConnMonitorSummaryTraffic(), trafficVal, p.Text, true)
	})
}

func renderConnSummaryCard(p kit.Palette, cardColor style.Color, title, value string, valColor style.Color, grow bool) {
	box := ui.Column().Style(style.Padding(9, 11), style.Radius(8), style.Background(cardColor), style.BorderWidth(1), style.BorderColor(p.Border), style.Gap(3))
	if grow {
		box.Style(style.Grow(1), style.MinWidth(0))
	} else {
		box.Style(style.Width(style.Fill))
	}
	box.Children(func() {
		ui.Text(title).Style(style.FontSize(kit.FontCaption), style.FontWeight(kit.WeightMedium), style.TextColor(p.Muted), style.SingleLine(true), style.Ellipsis("…"))
		ui.Text(value).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightStrong), style.FontFeatures("tnum"), style.TextColor(valColor), style.SingleLine(true), style.Ellipsis("…"))
	})
}

func (d *Controller) renderConnMonitorBody(p kit.Palette, tx locales.Messages, cardColor style.Color, scrollMaxH func() float32) {
	peers := live.Of(func() []kongrpc.MeshPeerLinkStats {
		return sortedConnMonitorPeers(d.ConnMonitor.Snapshot.Peers, d.ConnMonitor.FocusHostID)
	})
	hasContent := live.Of(func() bool {
		return d.ConnMonitor.IngressLink.Connected || len(peers()) > 0 || len(d.ConnMonitor.MediaLinks) > 0
	})

	scroll := ui.ScrollView().Key("conn-monitor-scroll").TrackScroll(&d.ConnMonitor.Scroll).Style(style.Width(style.Fill), style.MaxHeight(scrollMaxH)).ScrollbarInsets(style.Pad(0, 2, 12, 0))
	scroll.Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Gap(10), style.Padding(0, 18, 18, 18)).Children(func() {
			live.Show(func() bool { return d.ConnMonitor.Err != "" }, func() {
				live.View(func() {
					kit.ServerErrorRow("conn-monitor-err", p, tx, live.Read(func() string { return d.ConnMonitor.Err }), func() {
						d.ConnMonitor.Err = ""
						d.host.InvalidateAllWindows()
					})
				})
			})
			live.Show(func() bool { return !hasContent() }, func() {
				d.renderConnMonitorEmptyState(p, tx, cardColor)
			}, func() {
				if live.Read(func() bool { return d.ConnMonitor.IngressLink.Connected }) {
					d.renderConnIngressCard(p, tx, cardColor)
				}
				mediaByPeer := live.Of(func() map[string][]MediaLinkInfo { return indexMediaLinksByPeer(d.ConnMonitor.MediaLinks) })
				matchedMediaKeys := make(map[string]bool)
				for _, peer := range live.Read(peers) {
					matchedMedia := live.Of(func() []MediaLinkInfo { return matchingPeerMediaLinks(peer, d.ConnMonitor.MediaLinks, mediaByPeer()) })
					live.Sync(func() {
						for _, ml := range matchedMedia() {
							matchedMediaKeys[ml.Key] = true
						}
					})
					live.View(func() {
						d.renderConnPeerCard(p, tx, cardColor, peer, live.Read(matchedMedia))
					})
				}
				for _, ml := range live.Read(func() []MediaLinkInfo { return d.ConnMonitor.MediaLinks }) {
					if !matchedMediaKeys[ml.Key] {
						d.renderConnOrphanMediaCard(p, tx, cardColor, ml)
					}
				}
			})
		})
	})
}

func (d *Controller) renderConnMonitorEmptyState(p kit.Palette, tx locales.Messages, cardColor style.Color) {
	ui.Column().Style(style.Width(style.Fill), style.Padding(24, 18), style.Radius(10), style.Background(cardColor), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center), style.Gap(8)).Children(func() {
		kit.RenderEmptyMark(p)
		ui.Text(tx.ConnMonitorEmptyTitle()).Style(style.FontSize(kit.FontReading), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text), style.SingleLine(true))
		ui.Text(tx.ConnMonitorEmptyDetail()).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted))
	})
}

func (d *Controller) renderConnIngressCard(p kit.Palette, tx locales.Messages, cardColor style.Color) {
	ing := live.Of(func() kongrpc.MeshLinkStats { return d.ConnMonitor.IngressLink })
	label := live.Of(func() string {
		label := kit.FirstDisplayHostLabel(
			d.host.IngressGatewayDisplayLabel(),
			d.ConnMonitor.Snapshot.IngressLabel,
		)
		if label == "" {
			label = tx.DevicesUnnamed()
		}
		return label
	})
	rate := live.Of(func() ConnRatePoint { return d.ConnMonitor.Rates.Latest("ingress") })
	pts := live.Of(func() []ConnRatePoint { return d.ConnMonitor.Rates.History("ingress") })

	ui.Column().Key("conn-ingress-card").Style(style.Width(style.Fill), style.Padding(11, 13), style.Radius(10), style.Background(cardColor), style.BorderWidth(1), style.BorderColor(p.Border), style.Gap(8)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
			dotColor := live.Of(func() style.Color {
				dotColor := p.Success
				if _, isRelay := connLinkBadge(tx, ing()); isRelay {
					dotColor = p.Warning
				}
				return dotColor
			})
			kit.RenderStatusDot(7, dotColor)
			ui.Text(live.Of(func() string { return tx.ConnMonitorIngressTitle() + ": " + label() })).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
			live.Show(func() bool { return ing().RTTMs > 0 }, func() {
				live.View(func() {
					renderConnMetaPill(p, live.Read(func() string { return fmt.Sprintf("%d ms", ing().RTTMs) }), p.Text.Alpha(.06), p.Text.Alpha(.09), p.Muted)
				})
			})
			live.Show(func() bool { return ing().ConnectedAtMs > 0 }, func() {
				up := live.Of(func() string { return kit.FormatUptimeAt(time.UnixMilli(ing().ConnectedAtMs), time.Now()) })
				ui.Text(up).Style(style.FontSize(kit.FontCaption), style.FontFeatures("tnum"), style.TextColor(p.Muted), style.SingleLine(true), style.NoShrink(true))
			})
		})
		live.View(func() {
			d.renderConnLinkRow(p, tx, live.Read(ing), live.Read(rate))
			renderConnCardTrafficFooter(p, tx, live.Read(func() connTrafficFooterSpec {
				return connTrafficFooterSpec{
					Pts:       pts(),
					TotalTx:   ing().TxBytes,
					TotalRx:   ing().RxBytes,
					TechItems: connLinkTechItems(tx, ing()),
				}
			}))
		})
	})
}

func (d *Controller) renderConnPeerCard(p kit.Palette, tx locales.Messages, cardColor style.Color, peer kongrpc.MeshPeerLinkStats, media []MediaLinkInfo) {
	live.View(func() {
		focus := live.Of(func() string { return strings.ToLower(strings.TrimSpace(d.ConnMonitor.FocusHostID)) })
		focused := live.Of(func() bool {
			return focus() != "" && (strings.EqualFold(peer.ID, focus()) || strings.EqualFold(peer.HostID, focus()))
		})
		borderColor := live.Of(func() style.Color {
			if focused() {
				return p.Accent.Alpha(.50)
			}
			return p.Border
		})
		dotColor := live.Read(func() style.Color { return connPeerDotColor(p, tx, peer) })
		link := peer.Link
		var peerTx, peerRx uint64
		if link.Connected {
			peerTx, peerRx = link.TxBytes, link.RxBytes
		}
		for _, ml := range media {
			peerTx += ml.TxBytes
			peerRx += ml.RxBytes
		}
		pts := live.Of(func() []ConnRatePoint { return d.ConnMonitor.Rates.History(peerTotalRateKey(peer.ID)) })

		ui.Column().Key("conn-peer-card-"+peer.ID).Style(style.Width(style.Fill), style.Padding(11, 13), style.Radius(10), style.Background(cardColor), style.BorderWidth(1), style.BorderColor(borderColor), style.Gap(8)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
				kit.RenderStatusDot(7, dotColor)
				name := live.Of(func() string { return d.connMonitorPeerDisplayName(peer) })
				ui.Text(name).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
				if link.Connected && link.RTTMs > 0 {
					renderConnMetaPill(p, fmt.Sprintf("%d ms", link.RTTMs), p.Text.Alpha(.06), p.Text.Alpha(.09), p.Muted)
				}
				if link.Connected && link.ConnectedAtMs > 0 {
					up := kit.FormatUptimeAt(time.UnixMilli(link.ConnectedAtMs), time.Now())
					ui.Text(up).Style(style.FontSize(kit.FontCaption), style.FontFeatures("tnum"), style.TextColor(p.Muted), style.SingleLine(true), style.NoShrink(true))
				}
			})

			ui.Column().Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
				live.View(func() {
					d.renderConnLinkRow(p, tx, link, live.Read(func() ConnRatePoint { return d.ConnMonitor.Rates.Latest(peerLinkRateKey(peer.ID)) }))
				})
				for _, ml := range media {
					mRate := live.Of(func() ConnRatePoint {
						mRate := d.ConnMonitor.Rates.Latest(mediaRateKey(ml))
						if mRate.RxBps == 0 && ml.BitrateBps > 0 {
							mRate.RxBps = ml.BitrateBps
						}
						return mRate
					})
					live.View(func() {
						d.renderConnMediaRow(p, tx, ml, live.Read(mRate))
					})
				}
			})

			live.View(func() {
				renderConnCardTrafficFooter(p, tx, live.Read(func() connTrafficFooterSpec {
					return connTrafficFooterSpec{
						Pts:       pts(),
						TotalTx:   peerTx,
						TotalRx:   peerRx,
						TechItems: connLinkTechItems(tx, link),
					}
				}))
			})
			if peer.LastError != "" && !peer.Online {
				ui.Text(peer.LastError).Style(style.FontSize(kit.FontCaption), style.TextColor(p.Warning), style.SingleLine(true), style.Ellipsis("…"))
			}
		})
	})
}

func (d *Controller) remoteHostRecordForPeer(peer kongrpc.MeshPeerLinkStats) (kongproto.HostRecord, bool) {
	id := strings.TrimSpace(peer.ID)
	hostID := strings.TrimSpace(peer.HostID)
	for _, rec := range d.host.RemoteHostsSnapshot() {
		if id != "" && strings.EqualFold(rec.ID, id) {
			return rec, true
		}
		if hostID != "" && strings.EqualFold(strings.TrimSpace(rec.HostID), hostID) {
			return rec, true
		}
	}
	return kongproto.HostRecord{}, false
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

func (d *Controller) renderConnOrphanMediaCard(p kit.Palette, tx locales.Messages, cardColor style.Color, ml MediaLinkInfo) {
	mRate := live.Of(func() ConnRatePoint {
		mRate := d.ConnMonitor.Rates.Latest(mediaRateKey(ml))
		if mRate.RxBps == 0 && ml.BitrateBps > 0 {
			mRate.RxBps = ml.BitrateBps
		}
		return mRate
	})
	pts := live.Of(func() []ConnRatePoint { return d.ConnMonitor.Rates.History(mediaRateKey(ml)) })
	isRelay := live.Of(func() bool {
		_, isRelay := connMediaBadge(tx, ml)
		return isRelay
	})
	dotColor := live.Of(func() style.Color {
		if isRelay() {
			return p.Warning
		}
		return p.Success
	})
	title := kit.FirstDisplayHostLabel(ml.Label)
	if title == "" {
		title = kit.FirstNonEmptyString(ml.HostID, ml.RecordID, tx.ConnMonitorDirMedia())
	}
	ui.Column().Key("conn-media-card-"+ml.Key).Style(style.Width(style.Fill), style.Padding(11, 13), style.Radius(10), style.Background(cardColor), style.BorderWidth(1), style.BorderColor(p.Border), style.Gap(8)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
			kit.RenderStatusDot(7, dotColor)
			ui.Text(title).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
			if ml.RTTMs > 0 {
				renderConnMetaPill(p, fmt.Sprintf("%d ms", ml.RTTMs), p.Text.Alpha(.06), p.Text.Alpha(.09), p.Muted)
			}
		})
		live.View(func() {
			d.renderConnMediaRow(p, tx, ml, live.Read(mRate))
			renderConnCardTrafficFooter(p, tx, live.Read(func() connTrafficFooterSpec {
				return connTrafficFooterSpec{
					Pts:     pts(),
					TotalTx: ml.TxBytes,
					TotalRx: ml.RxBytes,
				}
			}))
		})
	})
}

// renderConnLinkRow renders the one link to a device: its path, where it
// runs, and its live speed.
func (d *Controller) renderConnLinkRow(p kit.Palette, tx locales.Messages, link kongrpc.MeshLinkStats, rate ConnRatePoint) {
	ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(7)).Children(func() {
		ui.Text("⇄").Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightStrong), style.TextColor(p.Muted), style.Width(14), style.NoShrink(true))
		ui.Text(tx.ConnMonitorDirLink()).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightMedium), style.TextColor(p.Muted), style.NoShrink(true))

		if !link.Connected {
			renderConnMetaPill(p, tx.ConnMonitorNotConnected(), p.Text.Alpha(.05), p.Text.Alpha(.08), p.Muted)
			ui.Spacer()
			return
		}
		badgeLbl, isRelay := live.Two(func() (string, bool) { return connLinkBadge(tx, link) })
		bg, bd, fg := live.Three(func() (style.Color, style.Color, style.Color) {
			bg, bd, fg := p.SuccessContainer, p.Success.Alpha(.24), p.SuccessOnContainer
			if isRelay() {
				bg, bd, fg = p.WarningContainer, p.Warning.Alpha(.24), p.WarningOnContainer
			}
			return bg, bd, fg
		})
		live.Show(func() bool { return badgeLbl() != "" }, func() {
			live.View(func() {
				renderConnMetaPill(p, live.Read(badgeLbl), live.Read(bg), live.Read(bd), live.Read(fg))
			})
		})

		live.View(func() {
			if ep := live.Read(func() string { return connLinkTargetSummary(tx, link) }); ep != "" {
				ui.Text(ep).Style(style.FontSize(kit.FontCaption), live.Style(func() style.Attr { return style.Font(d.host.MonoFontFamily()) }), style.FontFeatures("tnum"), style.TextColor(p.Tertiary), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
			} else {
				ui.Spacer()
			}
		})

		speed := fmt.Sprintf("↑%s ↓%s", kit.FormatBytesRate(rate.TxBps), kit.FormatBytesRate(rate.RxBps))
		ui.Text(speed).Style(style.FontSize(kit.FontCaption), style.FontWeight(kit.WeightMedium), style.FontFeatures("tnum"), style.TextColor(p.Text), style.SingleLine(true), style.NoShrink(true))
	})
}

func (d *Controller) renderConnMediaRow(p kit.Palette, tx locales.Messages, ml MediaLinkInfo, rate ConnRatePoint) {
	ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(7)).Children(func() {
		ui.Text("▣").Style(style.FontSize(kit.FontCaption), style.TextColor(p.Accent), style.Width(14), style.NoShrink(true))
		ui.Text(tx.ConnMonitorDirMedia()).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightMedium), style.TextColor(p.Muted), style.NoShrink(true))

		badgeLbl, isRelay := live.Two(func() (string, bool) { return connMediaBadge(tx, ml) })
		bg, bd, fg := live.Three(func() (style.Color, style.Color, style.Color) {
			bg, bd, fg := p.SuccessContainer, p.Success.Alpha(.24), p.SuccessOnContainer
			if isRelay() {
				bg, bd, fg = p.WarningContainer, p.Warning.Alpha(.24), p.WarningOnContainer
			}
			return bg, bd, fg
		})
		live.Show(func() bool { return badgeLbl() != "" }, func() {
			live.View(func() {
				renderConnMetaPill(p, live.Read(badgeLbl), live.Read(bg), live.Read(bd), live.Read(fg))
			})
		})

		meta := formatMediaMetaSummary(ml)
		if meta != "" {
			ui.Text(meta).Style(style.FontSize(kit.FontCaption), style.FontFeatures("tnum"), style.TextColor(p.Tertiary), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…"))
		} else {
			ui.Spacer()
		}

		speed := fmt.Sprintf("↑%s ↓%s", kit.FormatBytesRate(rate.TxBps), kit.FormatBytesRate(rate.RxBps))
		ui.Text(speed).Style(style.FontSize(kit.FontCaption), style.FontWeight(kit.WeightMedium), style.FontFeatures("tnum"), style.TextColor(p.Text), style.SingleLine(true), style.NoShrink(true))
	})
}

type connTrafficFooterSpec struct {
	Pts       []ConnRatePoint
	TotalTx   uint64
	TotalRx   uint64
	TechItems []string
}

// renderConnCardTrafficFooter draws a card's speed history, then its
// technical details and total traffic on one line. The live speed is on the
// rows above it and is not repeated here.
func renderConnCardTrafficFooter(p kit.Palette, tx locales.Messages, spec connTrafficFooterSpec) {
	ui.Column().Style(style.Width(style.Fill), style.Gap(6), style.Padding(4, 0, 0, 0)).Children(func() {
		renderConnSparkline(p, spec.Pts)
		// The line keeps a fixed height and clips its details instead of
		// wrapping them: they appear and disappear as packet counters change,
		// and a wrap would change the card height and shift every card below.
		ui.Row().Style(style.Width(style.Fill), style.Height(21), style.Align(style.Center), style.Gap(12)).Children(func() {
			ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Align(style.Center), style.GapX(6), style.Overflow(style.ClipX)).Children(func() {
				for _, item := range spec.TechItems {
					ui.Box().Style(style.Padding(2, 7), style.Radius(4), style.Background(p.Text.Alpha(.045)), style.NoShrink(true)).Children(func() {
						ui.Text(item).Style(style.FontSize(kit.FontCaption), style.FontFeatures("tnum"), style.TextColor(p.Muted), style.SingleLine(true))
					})
				}
			})
			totStr := fmt.Sprintf("%s ↑%s ↓%s", tx.ConnMonitorTotalPrefix(), kit.FormatBytesIEC(spec.TotalTx), kit.FormatBytesIEC(spec.TotalRx))
			ui.Text(totStr).Style(style.FontSize(kit.FontCaption), style.FontFeatures("tnum"), style.TextColor(p.Muted), style.NoShrink(true), style.SingleLine(true))
		})
	})
}

func renderConnSparkline(p kit.Palette, pts []ConnRatePoint) {
	ui.Box().Style(style.Height(22), style.Width(style.Fill), style.Radius(5), style.Background(p.SurfaceSubtle), style.Padding(2, 4)).Draw(func(pt *ui.Painter, r ui.Rect) {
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

func renderConnMetaPill(_ kit.Palette, label string, bg, border, fg style.Color) {
	ui.Box().Style(style.Height(19), style.Padding(0, 6), style.Radius(5), style.Background(bg), style.BorderWidth(1), style.BorderColor(border), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
		ui.Text(label).Style(style.FontSize(kit.FontCaption), style.FontWeight(kit.WeightMedium), style.FontFeatures("tnum"), style.TextColor(fg), style.SingleLine(true))
	})
}

func (d *Controller) computeConnMonitorAggregate(tx locales.Messages) connMonitorAggregate {
	var agg connMonitorAggregate
	count := func(link kongrpc.MeshLinkStats) {
		if !link.Connected {
			return
		}
		agg.anyOnline = true
		if _, isRelay := connLinkBadge(tx, link); isRelay {
			agg.relayedCount++
		} else {
			agg.directCount++
		}
		agg.totalTx += link.TxBytes
		agg.totalRx += link.RxBytes
	}
	count(d.ConnMonitor.IngressLink)
	for _, peer := range d.ConnMonitor.Snapshot.Peers {
		count(peer.Link)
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

// connLinkBadge names the path a link runs on ("lan", "direct", "tailnet",
// "relay"), or its transport for an SSH or local connection, and reports
// whether it goes through a relay server.
func connLinkBadge(tx locales.Messages, link kongrpc.MeshLinkStats) (string, bool) {
	kind := link.PathKind
	if kind == "" {
		kind = link.Transport
	}
	return kit.TransportBadgeText(tx, kind), kit.IsRelayPath(link.PathKind)
}

func connMediaBadge(tx locales.Messages, ml MediaLinkInfo) (string, bool) {
	kind := ml.PathKind
	if kind == "" {
		kind = ml.TransportKind
	}
	return kit.TransportBadgeText(tx, kind), kit.IsRelayPath(ml.PathKind)
}

func connPeerDotColor(p kit.Palette, tx locales.Messages, peer kongrpc.MeshPeerLinkStats) style.Color {
	if !peer.Link.Connected {
		if peer.Online {
			return p.Success
		}
		return p.Muted
	}
	if _, isRelay := connLinkBadge(tx, peer.Link); isRelay {
		return p.Warning
	}
	return p.Success
}

// connLinkTargetSummary is where a link runs: the relay it goes through, or
// the remote address of its path.
func connLinkTargetSummary(tx locales.Messages, link kongrpc.MeshLinkStats) string {
	if kit.IsRelayPath(link.PathKind) && strings.TrimSpace(link.RelayNode) != "" {
		return tx.ConnMonitorRelayViaFmt(link.RelayNode)
	}
	addr := strings.TrimSpace(link.RemoteAddr)
	if strings.HasPrefix(strings.ToLower(addr), "p2p://") && len(addr) > 18 {
		return addr[:18] + "…"
	}
	if kongproto.IsIrohEndpointID(addr) {
		return addr[:10] + "…" + addr[len(addr)-6:]
	}
	return addr
}

func connLinkTechItems(tx locales.Messages, link kongrpc.MeshLinkStats) []string {
	var parts []string
	if link.CurrentMTU > 0 {
		parts = append(parts, fmt.Sprintf("MTU %d", link.CurrentMTU))
	}
	switch {
	case link.LossPermille > 0:
		parts = append(parts, tx.ConnMonitorLossFmt(fmt.Sprintf("%.1f", float64(link.LossPermille)/10)))
	case link.SentPackets > 10 && link.LostPackets > 0:
		pct := float64(link.LostPackets) * 100 / float64(link.SentPackets)
		parts = append(parts, tx.ConnMonitorLossFmt(fmt.Sprintf("%.1f", pct)))
	}
	if link.Connected && !kit.IsRelayPath(link.PathKind) && strings.TrimSpace(link.RelayNode) != "" {
		parts = append(parts, tx.ConnMonitorStandbyRelayFmt(link.RelayNode))
	}
	return parts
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
