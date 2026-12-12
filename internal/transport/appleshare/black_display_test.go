package appleshare

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"
)

func blackDisplaySession(t *testing.T) (*Session, net.Conn) {
	t.Helper()
	prev := blackDisplayWait
	blackDisplayWait = 10 * time.Millisecond
	t.Cleanup(func() { blackDisplayWait = prev })
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	s := &Session{w: newWire(client), fb: newFrame(100, 80), version: 889, done: make(chan struct{})}
	s.rememberDisplay("Kong", 50, 40, 2)
	return s, server
}

// macOS sometimes leaves a new virtual display black; the session asks for it
// again, which brings the picture back.
func TestBlackPictureAsksForTheDisplayAgain(t *testing.T) {
	s, server := blackDisplaySession(t)
	s.notifyFrame() // the Mac sent its picture, all black
	finished := make(chan struct{})
	go func() { defer close(finished); s.reviveBlackDisplay() }()
	defer func() { close(s.done); <-finished }()

	want := setDisplayConfiguration("Kong", 50, 40, 2)
	got := make([]byte, len(want))
	_ = server.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(server, got); err != nil {
		t.Fatalf("display not asked for again: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("message = %v, want %v", got, want)
	}
	// sendDisplayConfiguration follows the display request with a full frame
	// update; drain it so the background goroutine is not left blocked on the
	// unbuffered pipe when the test returns.
	update := make([]byte, len(framebufferUpdateRequest(false, 0, 0, 100, 80)))
	if _, err := io.ReadFull(server, update); err != nil {
		t.Fatalf("frame update request not sent: %v", err)
	}
}

func TestLitPictureLeavesTheDisplayAlone(t *testing.T) {
	s, server := blackDisplaySession(t)
	s.notifyFrame()
	s.fb.Pix[0] = 0x40
	finished := make(chan struct{})
	go func() { defer close(finished); s.reviveBlackDisplay() }()
	defer func() { close(s.done); <-finished }()
	expectNothingSent(t, server)
}

// Black only because the first picture has not arrived yet: asking again
// would make the Mac start over.
func TestPictureOnItsWayIsLeftToArrive(t *testing.T) {
	s, server := blackDisplaySession(t)
	finished := make(chan struct{})
	go func() { defer close(finished); s.reviveBlackDisplay() }()
	defer func() { close(s.done); <-finished }()
	expectNothingSent(t, server)
}

func expectNothingSent(t *testing.T, server net.Conn) {
	t.Helper()
	_ = server.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	if n, err := server.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("read %d bytes, err %v; want nothing sent", n, err)
	}
}
