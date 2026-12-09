package appleshare

import (
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

// The Mac accepts the offer but its video never gets through, as behind a
// firewall or a proxy that drops UDP.
func TestHPGivesUpWhenNoVideoArrives(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	go func() { _, _ = io.Copy(io.Discard, server) }()

	s := &Session{w: newWire(client)}
	reasons := make(chan string, 1)
	s.OnHPStatus(func(st HPStatus) { reasons <- st.FallbackReason })

	c := newHPController(s)
	offer, _, err := buildMediaStreamOffer(1, false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	path, err := newUDPMedia(net.IPv4(127, 0, 0, 1), 9, 9)
	if err != nil {
		t.Fatal(err)
	}
	media, err := newHPMediaSession(path, 9, 9, offer, c)
	if err != nil {
		t.Fatal(err)
	}
	media.hasAnswer = true
	media.firstVideoWaitMs = time.Now().UnixMilli() - hpNoVideoWatchdogMs
	c.media, c.phase = media, hpPhaseActive
	media.start()

	select {
	case reason := <-reasons:
		if reason == "" {
			t.Fatal("gave up without a reason")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("never gave up on High-Performance")
	}
	deadline := time.Now().Add(time.Second)
	for !errors.Is(s.Err(), ErrNoHighPerformance) {
		if time.Now().After(deadline) {
			t.Fatalf("session error = %v, want ErrNoHighPerformance", s.Err())
		}
		time.Sleep(5 * time.Millisecond)
	}
}
