package appleshare

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"
)

// A request names the area the viewer wants. Narrowing it to what just changed
// freezes the rest of the screen, black if it was not painted yet.
func TestUpdateRequestCoversTheWholeScreen(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	s := &Session{w: newWire(client), fb: newFrame(100, 80)}

	go func() {
		// Padding, then one 4x2 Raw rectangle at (20,30).
		update := []byte{0, 0, 1, 0, 20, 0, 30, 0, 4, 0, 2, 0, 0, 0, 0}
		_, _ = server.Write(append(update, make([]byte, 4*2*4)...))
	}()
	done := make(chan error, 1)
	go func() { done <- s.readFramebufferUpdate() }()

	request := make([]byte, 10)
	if _, err := io.ReadFull(server, request); err != nil {
		t.Fatal(err)
	}
	if want := framebufferUpdateRequest(true, 0, 0, 100, 80); !bytes.Equal(request, want) {
		t.Fatalf("request = %v, want the whole screen %v", request, want)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// The next request leaves before this update is decoded, so the Mac prepares
// the next picture while this one is drawn: here it holds the rectangle back
// until the request arrives.
func TestNextUpdateIsRequestedBeforeDecoding(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	s := &Session{w: newWire(client), fb: newFrame(100, 80)}

	done := make(chan error, 1)
	go func() { done <- s.readFramebufferUpdate() }()
	if _, err := server.Write([]byte{0, 0, 1}); err != nil { // padding, then one rectangle
		t.Fatal(err)
	}
	request := make([]byte, 10)
	_ = server.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(server, request); err != nil {
		t.Fatalf("no request before the rectangle: %v", err)
	}
	if want := framebufferUpdateRequest(true, 0, 0, 100, 80); !bytes.Equal(request, want) {
		t.Fatalf("request = %v, want %v", request, want)
	}
	rect := []byte{0, 20, 0, 30, 0, 4, 0, 2, 0, 0, 0, 0}
	if _, err := server.Write(append(rect, make([]byte, 4*2*4)...)); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
