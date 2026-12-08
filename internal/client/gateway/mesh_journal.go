package gateway

import (
	"context"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/meshjournal"
)

const (
	// phoneJournalSize is how many link events and request records the
	// phone keeps of each.
	phoneJournalSize = 1000
	// journalUploadTimeout bounds one upload.
	journalUploadTimeout = 15 * time.Second
)

var (
	// journalUploadSettle lets a burst of entries end before the upload.
	journalUploadSettle = 5 * time.Second
	// journalUploadSpacing is the least time between two uploads.
	journalUploadSpacing = 30 * time.Second
)

// phoneJournal returns the phone's link and request journal. The first call
// starts journaling its links' events.
func (g *Manager) phoneJournal() *meshjournal.Journal {
	g.journalOnce.Do(func() {
		j := meshjournal.New(phoneJournalSize)
		meshconn.SetClientLinkEvents(func(ev meshconn.LinkEvent) {
			if meshjournal.Journaled(ev) {
				j.AddLink(meshjournal.LinkEntry(ev))
			}
		})
		g.journal = j
	})
	return g.journal
}

// recordPhoneRequest journals a slow or unanswered request of the phone to
// device. The uploads themselves are left out, so a session that cannot
// upload does not keep journaling its own failed uploads.
func (g *Manager) recordPhoneRequest(device string, rec kongrpc.RequestRecord) {
	if rec.Method == journalUploadMethod {
		return
	}
	g.phoneJournal().AddRequest(rec.Entry(device))
}

const journalUploadMethod = "mesh.journal.upload"

// journalFlood journals a flood_detected alarm of the phone's requests to
// device.
func (g *Manager) journalFlood(device string, rec kongrpc.FloodRecord) {
	if rec.Node != "" {
		device = rec.Node
	}
	g.phoneJournal().AddLink(kongproto.LinkJournalEntry{
		AtMs: rec.At.UnixMilli(), Device: device, Event: "flood_detected", Reason: rec.Reason, Method: rec.Method,
	})
}

// uploadJournal keeps the computer's copy of the phone's journal current
// while the session lasts: once at the start, then after new entries
// settle. Each upload carries the whole journal and replaces the previous
// one, so a lost upload costs nothing but its wait for the next.
func (g *Manager) uploadJournal(ctx context.Context, cli *kongrpc.Client, labelOf func(context.Context) string) {
	j := g.phoneJournal()
	label := labelOf(ctx)
	var last time.Time
	for {
		changed := j.Changed()
		if wait := journalUploadSpacing - time.Since(last); !last.IsZero() && wait > 0 {
			if !sleepCtx(ctx, wait) {
				return
			}
		}
		links, requests := j.Snapshot()
		self, _ := meshconn.ClientLinkStatus()
		upCtx, cancel := context.WithTimeout(ctx, journalUploadTimeout)
		_ = cli.Call(upCtx, journalUploadMethod, kongproto.MeshJournalUploadInput{Journal: kongproto.MeshJournal{
			Device:   self.EndpointID,
			Label:    label,
			Kind:     kongproto.DeviceKindPhone,
			Links:    links,
			Requests: requests,
		}}, nil)
		cancel()
		last = time.Now()
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
		if !sleepCtx(ctx, journalUploadSettle) {
			return
		}
	}
}

// sleepCtx waits d or until ctx ends, reporting whether d passed.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
