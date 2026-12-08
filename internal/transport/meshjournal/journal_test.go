package meshjournal

import (
	"testing"
	"time"

	"kong/internal/kongproto"
)

func TestJournalKeepsTheNewestAndFoldsRepeats(t *testing.T) {
	j := New(3)
	j.AddLink(kongproto.LinkJournalEntry{AtMs: 1, Device: "a", Event: "up", Path: "direct"})
	for i := int64(2); i <= 5; i++ {
		j.AddLink(kongproto.LinkJournalEntry{AtMs: i, Device: "b", Event: "down", Reason: "dial: timeout"})
	}
	links, _ := j.Snapshot()
	if len(links) != 2 || links[1].Count != 4 || links[1].AtMs != 2 || links[1].LastAtMs != 5 {
		t.Fatalf("repeats not folded: %+v", links)
	}
	j.AddLink(kongproto.LinkJournalEntry{AtMs: 6, Device: "b", Event: "up", Path: "relay"})
	j.AddLink(kongproto.LinkJournalEntry{AtMs: 7, Device: "a", Event: "path_changed", Path: "tailnet"})
	links, _ = j.Snapshot()
	if len(links) != 3 || links[0].Device != "b" || links[0].Event != "down" || links[2].AtMs != 7 {
		t.Fatalf("ring did not keep the newest three in order: %+v", links)
	}

	changed := j.Changed()
	for i := int64(0); i < 5; i++ {
		j.AddRequest(kongproto.RequestJournalEntry{AtMs: i, Method: "m"})
	}
	select {
	case <-changed:
	default:
		t.Fatal("Changed was not closed by a new entry")
	}
	_, reqs := j.Snapshot()
	if len(reqs) != 3 || reqs[0].AtMs != 2 || reqs[2].AtMs != 4 {
		t.Fatalf("requests: %+v", reqs)
	}
}

func TestSlowRequest(t *testing.T) {
	cases := []struct {
		took, deadline time.Duration
		want           bool
	}{
		{time.Second, 0, false},
		{2100 * time.Millisecond, 0, true},
		{1500 * time.Millisecond, 2 * time.Second, true},
		{900 * time.Millisecond, 2 * time.Second, false},
	}
	for _, c := range cases {
		if got := SlowRequest(c.took, c.deadline); got != c.want {
			t.Errorf("SlowRequest(%v, %v) = %v, want %v", c.took, c.deadline, got, c.want)
		}
	}
}
