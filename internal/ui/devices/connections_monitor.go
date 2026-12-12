package devices

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

const (
	connRateHistoryMax      = 24
	connMonitorPollInterval = time.Second
)

// ConnRatePoint records one sampled upload/download transfer rate in bytes/sec.
type ConnRatePoint struct {
	TxBps float64
	RxBps float64
	At    time.Time
}

type connRateSeries struct {
	hasPrev uint8
	prevTx  uint64
	prevRx  uint64
	prevAt  time.Time
	points  []ConnRatePoint
}

// ConnRateTracker computes smoothed instantaneous bytes/sec deltas and retains
// up to connRateHistoryMax samples per link stream.
type ConnRateTracker struct {
	mu     sync.Mutex
	series map[string]*connRateSeries
}

// NewConnRateTracker allocates a rate tracker.
func NewConnRateTracker() *ConnRateTracker {
	return &ConnRateTracker{
		series: make(map[string]*connRateSeries),
	}
}

// Sample records cumulative tx/rx wire counters at timestamp at and returns the
// positive-delta transfer rate in bytes/sec. Reconnect counter resets clear the
// previous baseline safely without emitting negative rates or spikes.
func (t *ConnRateTracker) Sample(key string, txBytes, rxBytes uint64, at time.Time) (txBps, rxBps float64) {
	if t == nil {
		return 0, 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.series == nil {
		t.series = make(map[string]*connRateSeries)
	}
	s := t.series[key]
	if s == nil {
		s = &connRateSeries{}
		t.series[key] = s
	}
	if s.hasPrev == 0 {
		s.hasPrev = 1
		s.prevTx = txBytes
		s.prevRx = rxBytes
		s.prevAt = at
		return 0, 0
	}
	if txBytes < s.prevTx || rxBytes < s.prevRx {
		s.prevTx = txBytes
		s.prevRx = rxBytes
		s.prevAt = at
		s.points = appendConnRatePoint(s.points, ConnRatePoint{At: at})
		return 0, 0
	}
	dt := at.Sub(s.prevAt).Seconds()
	if dt <= 0 {
		if n := len(s.points); n > 0 {
			return s.points[n-1].TxBps, s.points[n-1].RxBps
		}
		return 0, 0
	}
	txBps = float64(txBytes-s.prevTx) / dt
	rxBps = float64(rxBytes-s.prevRx) / dt
	s.prevTx = txBytes
	s.prevRx = rxBytes
	s.prevAt = at
	s.points = appendConnRatePoint(s.points, ConnRatePoint{
		TxBps: txBps,
		RxBps: rxBps,
		At:    at,
	})
	return txBps, rxBps
}

func appendConnRatePoint(pts []ConnRatePoint, pt ConnRatePoint) []ConnRatePoint {
	pts = append(pts, pt)
	if len(pts) > connRateHistoryMax {
		drop := len(pts) - connRateHistoryMax
		copy(pts, pts[drop:])
		pts = pts[:connRateHistoryMax]
	}
	return pts
}

// History returns a chronological copy of recorded rate samples for key.
func (t *ConnRateTracker) History(key string) []ConnRatePoint {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.series[key]
	if s == nil || len(s.points) == 0 {
		return nil
	}
	out := make([]ConnRatePoint, len(s.points))
	copy(out, s.points)
	return out
}

// Latest returns the most recently sampled rate point for key.
func (t *ConnRateTracker) Latest(key string) ConnRatePoint {
	if t == nil {
		return ConnRatePoint{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.series[key]
	if s == nil || len(s.points) == 0 {
		return ConnRatePoint{}
	}
	return s.points[len(s.points)-1]
}

// Reset clears all tracked baselines and history samples.
func (t *ConnRateTracker) Reset() {
	if t == nil {
		return
	}
	t.mu.Lock()
	clear(t.series)
	t.mu.Unlock()
}

// ConnMonitorState holds state for the on-demand Connections Monitor dialog.
type ConnMonitorState struct {
	Open             bool
	Loading          bool
	OpenedInSettings uint8
	FocusHostID      string
	Err              string
	Snapshot         kongrpc.MeshLinksStatsOutput
	IngressLink      kongrpc.MeshLinkStats
	MediaLinks       []MediaLinkInfo
	Rates            *ConnRateTracker
	Scroll           ui.ScrollState
	// Gen invalidates callbacks from a previous open/close cycle.
	Gen uint64
	// Poll refreshes the monitor on the scheduler while it is open.
	Poll *kongrpc.Scheduled
}

func (d *Controller) ensureConnRates() *ConnRateTracker {
	if d.ConnMonitor.Rates == nil {
		d.ConnMonitor.Rates = NewConnRateTracker()
	}
	return d.ConnMonitor.Rates
}

// OpenConnectionsMonitor opens the monitor dialog in the main/mobile shell and starts 1s sampling.
func (d *Controller) OpenConnectionsMonitor(focusHostID string) {
	d.openConnectionsMonitor(focusHostID, 0)
}

// OpenConnectionsMonitorInSettings opens the monitor dialog anchored to the Settings window on desktop.
func (d *Controller) OpenConnectionsMonitorInSettings(focusHostID string) {
	inSettings := uint8(0)
	if d.host.IsDesktopPlatform() {
		inSettings = 1
	}
	d.openConnectionsMonitor(focusHostID, inSettings)
}

func (d *Controller) openConnectionsMonitor(focusHostID string, inSettings uint8) {
	d.ConnMonitor.Poll.Stop()
	d.ConnMonitor.Gen++
	d.ensureConnRates()
	d.ConnMonitor.Open = true
	d.ConnMonitor.OpenedInSettings = inSettings
	d.ConnMonitor.FocusHostID = strings.TrimSpace(focusHostID)
	d.ConnMonitor.Err = ""
	d.host.InvalidateAllWindows()
	d.RefreshConnectionsMonitorOnce()

	var job *kongrpc.Scheduled
	job = kongrpc.Schedule(kongrpc.Job{
		Feature: "devices.connections_monitor",
		Every:   connMonitorPollInterval,
		Run: func(context.Context) error {
			d.host.RunHubUIUpdate(func() {
				if !d.ConnMonitor.Open || d.ConnMonitor.Poll != job || d.ConnMonitor.Loading {
					return
				}
				d.RefreshConnectionsMonitorOnce()
			})
			return nil
		},
	})
	d.ConnMonitor.Poll = job
}

// CloseConnectionsMonitor closes the monitor dialog and stops its refresh.
func (d *Controller) CloseConnectionsMonitor() {
	d.ConnMonitor.Gen++
	d.ConnMonitor.Open = false
	d.ConnMonitor.Loading = false
	d.ConnMonitor.Poll.Stop()
	d.ConnMonitor.Poll = nil
	d.host.InvalidateAllWindows()
}

// RefreshConnectionsMonitorOnce fetches on-demand `mesh.links.stats` and local media/ingress counters.
func (d *Controller) RefreshConnectionsMonitorOnce() {
	if !d.ConnMonitor.Open || d.ConnMonitor.Loading {
		return
	}
	d.ConnMonitor.Loading = true
	gen := d.ConnMonitor.Gen

	go func() {
		ctx := context.Background()
		var out kongrpc.MeshLinksStatsOutput
		err := d.host.CallServerNode(ctx, kit.LocalServerID, "mesh.links.stats", struct{}{}, &out)

		ingress, _ := d.host.ActiveIngressLinkStats()
		media := d.host.ActiveMediaLinks()
		now := time.Now()

		d.host.RunHubUIUpdate(func() {
			if d.ConnMonitor.Gen != gen {
				// The dialog was closed or reopened; a newer cycle owns the
				// loading flag and state.
				return
			}
			d.ConnMonitor.Loading = false
			if !d.ConnMonitor.Open {
				return
			}
			d.ConnMonitor.IngressLink = ingress
			d.ConnMonitor.MediaLinks = media
			if err != nil {
				d.ConnMonitor.Err = err.Error()
			} else {
				d.ConnMonitor.Err = ""
				d.ConnMonitor.Snapshot = out
			}
			d.recordConnMonitorRates(now)
			d.host.InvalidateAllWindows()
		})
	}()
}

func (d *Controller) recordConnMonitorRates(at time.Time) {
	rates := d.ensureConnRates()
	var totalTx, totalRx uint64

	if d.ConnMonitor.IngressLink.Connected {
		ing := d.ConnMonitor.IngressLink
		rates.Sample("ingress", ing.TxBytes, ing.RxBytes, at)
		totalTx += ing.TxBytes
		totalRx += ing.RxBytes
	}

	mediaByPeer := make(map[string][]MediaLinkInfo)
	for _, ml := range d.ConnMonitor.MediaLinks {
		rates.Sample(mediaRateKey(ml), ml.TxBytes, ml.RxBytes, at)
		totalTx += ml.TxBytes
		totalRx += ml.RxBytes
		for _, cand := range []string{ml.RecordID, ml.HostID} {
			if clean := strings.ToLower(strings.TrimSpace(cand)); clean != "" {
				mediaByPeer[clean] = append(mediaByPeer[clean], ml)
			}
		}
	}

	for _, peer := range d.ConnMonitor.Snapshot.Peers {
		var linkTx, linkRx uint64
		if peer.Link.Connected {
			linkTx, linkRx = peer.Link.TxBytes, peer.Link.RxBytes
			rates.Sample(peerLinkRateKey(peer.ID), linkTx, linkRx, at)
		}
		totalTx += linkTx
		totalRx += linkRx

		peerTx, peerRx := linkTx, linkRx
		for _, ml := range matchingPeerMediaLinks(peer, d.ConnMonitor.MediaLinks, mediaByPeer) {
			peerTx += ml.TxBytes
			peerRx += ml.RxBytes
		}
		rates.Sample(peerTotalRateKey(peer.ID), peerTx, peerRx, at)
	}

	rates.Sample("__total__", totalTx, totalRx, at)
}

func sortedConnMonitorPeers(peers []kongrpc.MeshPeerLinkStats, focusHostID string) []kongrpc.MeshPeerLinkStats {
	out := make([]kongrpc.MeshPeerLinkStats, len(peers))
	copy(out, peers)
	focus := strings.ToLower(strings.TrimSpace(focusHostID))
	sort.SliceStable(out, func(i, j int) bool {
		aFocus := focus != "" && (strings.EqualFold(out[i].ID, focus) || strings.EqualFold(out[i].HostID, focus))
		bFocus := focus != "" && (strings.EqualFold(out[j].ID, focus) || strings.EqualFold(out[j].HostID, focus))
		if aFocus != bFocus {
			return aFocus
		}
		aLabel := strings.ToLower(kit.DisplayHostLabel(out[i].Label))
		bLabel := strings.ToLower(kit.DisplayHostLabel(out[j].Label))
		if aLabel != bLabel {
			return aLabel < bLabel
		}
		aID := strings.ToLower(kit.FirstNonEmptyString(out[i].HostID, out[i].ID))
		bID := strings.ToLower(kit.FirstNonEmptyString(out[j].HostID, out[j].ID))
		return aID < bID
	})
	return out
}

func matchingPeerMediaLinks(peer kongrpc.MeshPeerLinkStats, all []MediaLinkInfo, indexed map[string][]MediaLinkInfo) []MediaLinkInfo {
	if len(all) == 0 {
		return nil
	}
	seen := make(map[string]bool)
	var out []MediaLinkInfo
	appendUnique := func(list []MediaLinkInfo) {
		for _, ml := range list {
			if seen[ml.Key] {
				continue
			}
			seen[ml.Key] = true
			out = append(out, ml)
		}
	}
	if indexed != nil {
		if idKey := strings.ToLower(strings.TrimSpace(peer.ID)); idKey != "" {
			appendUnique(indexed[idKey])
		}
		if hidKey := strings.ToLower(strings.TrimSpace(peer.HostID)); hidKey != "" {
			appendUnique(indexed[hidKey])
		}
		return out
	}
	for _, ml := range all {
		if (peer.ID != "" && strings.EqualFold(ml.RecordID, peer.ID)) ||
			(peer.HostID != "" && strings.EqualFold(ml.HostID, peer.HostID)) {
			appendUnique([]MediaLinkInfo{ml})
		}
	}
	return out
}

func peerLinkRateKey(peerID string) string  { return "peer:" + peerID + ":link" }
func peerTotalRateKey(peerID string) string { return "peer:" + peerID + ":total" }
func mediaRateKey(ml MediaLinkInfo) string  { return "media:" + ml.Key }
