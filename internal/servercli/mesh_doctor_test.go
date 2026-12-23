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
					Link: kongrpc.MeshLinkStats{Connected: true, PathKind: "relay", RTTMs: 180, LossPermille: 13, Paths: []kongrpc.MeshPathStats{
						{Kind: "direct", Addr: "203.0.113.7:41641", RTTMs: 150, LossPermille: 120, Alive: true},
						{Kind: "direct", Addr: "192.168.1.20:41641", Alive: false},
						{Kind: "relay", Addr: "relay.example.net", RTTMs: 180, LossPermille: 13, Selected: true, Alive: true},
					}}},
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
					{AtMs: at(8 * time.Minute), Device: "host-mb", Event: "flood_detected", Method: "fs.list"},
					{AtMs: at(7 * time.Minute), Device: "keymacbook", Event: "paused", Reason: "deadline_exceeded", Method: "fs.list", PausedMs: 5000},
					{AtMs: at(6 * time.Minute), Device: "keymacbook", Event: "path_changed", Reason: "dead", Path: "relay"},
					{AtMs: at(5 * time.Minute), Count: 2, Device: "keymacbook", Event: "path_changed", Reason: "cheaper", Path: "direct"},
				},
				Requests: []kongproto.RequestJournalEntry{
					{AtMs: at(5 * time.Minute), Device: "keymacbook", Method: "fs.list", Lane: "normal", DurationMs: 10000, DeadlineMs: 10000, Outcome: "deadline_exceeded", Path: "relay", QueuedMs: 300, StreamWaitMs: 9700},
				},
			},
			Phones: []kongproto.MeshJournal{{
				Device: "keyphone", Label: "iPhone", Kind: "phone", UploadedAtMs: at(time.Minute),
				Links: []kongproto.LinkJournalEntry{
					{AtMs: at(30 * time.Minute), Device: "keystudio", Event: "up", State: "up", Path: "tailnet", RTTMs: 45},
				},
				Requests: []kongproto.RequestJournalEntry{
					{AtMs: at(2 * time.Minute), Device: "keystudio", Method: "session.list", Lane: "normal", DurationMs: 4200, DeadlineMs: 10000, Outcome: "ok", Path: "tailnet", ReplyStartMs: 3900, HandlerMs: 3600, ReplyBytes: 650 << 10},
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
		"* relay    relay.example.net",
		"  direct   203.0.113.7:41641                    150 ms  loss 12.0%",
		"  direct   192.168.1.20:41641                   silent",
		"drops 2, path changes 3 (cheaper 2, dead 1), hung 1, paused 1, floods 1",
		"Kong mesh doctor, last 1h\n",
		"iPhone (phone, journal from 1m ago, via Studio)",
		"↔ Studio",
		"slow 1",
		"Old Mac: not read (offline)",
		"iPhone → Studio  session.list (normal)  4.2s of 10s  ok  tailnet  (reply at 3.9s, handler 3.6s, 650 KB)",
		"Studio → MacBook  fs.list (normal)  10s of 10s  deadline_exceeded  relay  (queued 300ms, waited for a stream 9.7s, no reply)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor output lacks %q:\n%s", want, out)
		}
	}
	if !(strings.Index(out, "* relay") < strings.Index(out, "203.0.113.7") && strings.Index(out, "203.0.113.7") < strings.Index(out, "192.168.1.20")) {
		t.Errorf("paths are not the selected one, then live by delay, then silent:\n%s", out)
	}
	if strings.Index(out, "session.list") > strings.Index(out, "fs.list (normal)") {
		t.Errorf("stalls are not newest first:\n%s", out)
	}
}
