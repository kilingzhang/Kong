package nodebridge

import (
	"testing"
	"time"
)

func TestLineIsMeasuredByTheWaitAlone(t *testing.T) {
	var m lineMeter
	now := time.Now().Add(-time.Minute)
	add := func(waited time.Duration, n int) {
		now = now.Add(waited)
		m.add("n", now, waited, n)
	}
	add(200*time.Millisecond, 20_000)
	if got := m.progress("n", "/a").Bps; got != 0 {
		t.Fatalf("too little came to tell, and it says %d", got)
	}
	for range 40 {
		add(100*time.Millisecond, 25_000)
	}
	if got := m.progress("n", "/a").Bps; got < 1_900_000 || got > 2_050_000 {
		t.Fatalf("a line of 2 Mbit/s measures %d", got)
	}
	// Two replies that come side by side share the line.
	for range 40 {
		add(100*time.Millisecond, 12_500)
		m.add("n", now, 100*time.Millisecond, 12_500)
	}
	if got := m.progress("n", "/a").Bps; got < 1_900_000 || got > 2_050_000 {
		t.Fatalf("a line of 2 Mbit/s with two replies on it measures %d", got)
	}
	// A line that gets slower is known to be soon.
	for range 80 {
		add(100*time.Millisecond, 5_000)
	}
	if got := m.progress("n", "/a").Bps; got > 700_000 {
		t.Fatalf("a line that fell to 0.4 Mbit/s still measures %d", got)
	}
	if got := m.progress("other", "/a").Bps; got != 0 {
		t.Fatalf("another computer's line measures %d", got)
	}
	m.reached("n", "/a", 77)
	if m.progress("n", "/a").Loaded != 77 || m.progress("n", "/b").Loaded != 0 {
		t.Fatal("what is loaded is that of another file")
	}
	m.lines["n"].last = time.Now().Add(-lineStale - time.Second)
	if got := m.progress("n", "/a").Bps; got != 0 {
		t.Fatalf("an old measure still counts: %d", got)
	}
}
