package servercli

import (
	"strings"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// TestMeshDoctorAttributesAStall checks that a stall on a phone, journaled
// only on the phone and uploaded to a computer, is printed with its device
// pair, method and path, and that each pair shows its live link and what
// its journal counted.
func TestMeshDoctorAttributesAStall(t *testing.T) {
	now := time.Date(2026, 12, 8, 14, 0, 0, 0, time.Local)
	at := func(ago time.Duration) int64 { return now.Add(-ago).UnixMilli() }
	studio := meshComputerReport{
		HostID: "host-studio",
		Label:  "Studio",
		Stats: &kongrpc.MeshLinksStatsOutput{
			IngressHostID: "host-studio",
			IngressLabel:  "Studio",
			Peers: []kongrpc.MeshPeerLinkStats{
				{ID: "rec-mb", HostID: "host-mb", DeviceKey: "keymacbook", Label: "MacBook", Online: true,
					Link: kongrpc.MeshLinkStats{Connected: true, PathKind: "relay", RTTMs: 180, LossPermille: 13}},
				{ID: "client:phone", DeviceKey: "keyphone", Label: "iPhone", Online: true,
					Link: kongrpc.MeshLinkStats{Connected: true, PathKind: "tailnet", RTTMs: 45}},
			},
		},
		Journal: &kongproto.MeshLinksJournalOutput{
			Self: kongproto.MeshJournal{
				Device: "keystudio", Label: "Studio", Kind: "computer",
				Links: []kongproto.LinkJournalEntry{
					{AtMs: at(3 * time.Hour), Device: "keymacbook", Event: "down", Reason: "idle timeout"},
					{AtMs: at(20 * time.Minute), Count: 2, LastAtMs: at(10 * time.Minute), Device: "keymacbook", Event: "down", Reason: "idle timeout"},
					{AtMs: at(9 * time.Minute), Device: "keymacbook", Event: "up", State: "up", Path: "relay"},
					{AtMs: at(8 * time.Minute), Device: "host-mb", Event: "flood_detected", Reason: "breaker_open", Method: "fs.list"},
				},
				Requests: []kongproto.RequestJournalEntry{
					{AtMs: at(5 * time.Minute), Device: "keymacbook", Method: "fs.list", Lane: "normal", DurationMs: 10000, DeadlineMs: 10000, Outcome: "deadline_exceeded", Path: "relay"},
				},
			},
			Phones: []kongproto.MeshJournal{{
				Device: "keyphone", Label: "iPhone", Kind: "phone", UploadedAtMs: at(time.Minute),
				Links: []kongproto.LinkJournalEntry{
					{AtMs: at(30 * time.Minute), Device: "keystudio", Event: "up", State: "up", Path: "tailnet", RTTMs: 45},
				},
				Requests: []kongproto.RequestJournalEntry{
					{AtMs: at(2 * time.Minute), Device: "keystudio", Method: "session.list", Lane: "normal", DurationMs: 4200, DeadlineMs: 10000, Outcome: "ok", Path: "tailnet"},
				},
			}},
		},
	}
	offline := meshComputerReport{HostID: "host-old", Label: "Old Mac", Error: "offline"}

	var b strings.Builder
	writeMeshDoctor(&b, []meshComputerReport{studio, offline}, now, time.Hour)
	out := b.String()
	t.Log("\n" + out)
	for _, want := range []string{
		"↔ MacBook",
		"relay",
		"180 ms",
		"loss  1.3%",
		"drops 2, hung 1, floods 1",
		"Kong mesh doctor, last 1h\n",
		"iPhone (phone, journal from 1m ago, via Studio)",
		"↔ Studio",
		"slow 1",
		"Old Mac: not read (offline)",
		"iPhone → Studio  session.list (normal)  4.2s of 10s  ok  tailnet",
		"Studio → MacBook  fs.list (normal)  10s of 10s  deadline_exceeded  relay",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor output lacks %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "session.list") > strings.Index(out, "fs.list (normal)") {
		t.Errorf("stalls are not newest first:\n%s", out)
	}
}
