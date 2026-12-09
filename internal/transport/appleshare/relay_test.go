package appleshare

import (
	"bytes"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

func freeUDPPort(t *testing.T) int {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).Port
}

// The relay carries the session both ways and media both ways, and media
// reaches the viewer while the session is idle.
func TestRelayCarriesSessionAndMedia(t *testing.T) {
	screen, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer screen.Close()
	// The Mac's media socket, which the viewer's punch must reach.
	macVideo, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer macVideo.Close()
	ports := RelayPorts{
		Target:    screen.Addr().String(),
		AudioPort: freeUDPPort(t),
		VideoPort: freeUDPPort(t),
	}

	viewerEnd, macEnd := net.Pipe()
	defer viewerEnd.Close()
	served := make(chan error, 1)
	go func() { served <- ServeRelay(macEnd, ports) }()

	rc, err := openRelay(viewerEnd)
	if err != nil {
		t.Fatalf("openRelay: %v", err)
	}
	sc, err := screen.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer sc.Close()
	if from := sc.RemoteAddr().(*net.TCPAddr).IP; !from.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Fatalf("relay connected from %v, want 127.0.0.1", from)
	}

	// Session bytes, Mac to viewer and back.
	if _, err := sc.Write([]byte(protocolVersion889)); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(protocolVersion889))
	if _, err := io.ReadFull(rc, got); err != nil || string(got) != protocolVersion889 {
		t.Fatalf("viewer read %q, %v", got, err)
	}
	if _, err := rc.Write([]byte(protocolVersion889)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(sc, got); err != nil || string(got) != protocolVersion889 {
		t.Fatalf("Mac read %q, %v", got, err)
	}

	// The session reader keeps reading, as Run does; media passes meanwhile.
	go func() { _, _ = io.Copy(io.Discard, rc) }()
	media := rc.openMedia()
	defer media.close()
	macPort := macVideo.LocalAddr().(*net.UDPAddr).Port
	media.write(true, macPort, []byte("punch"))

	buf := make([]byte, 64)
	_ = macVideo.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, from, err := macVideo.ReadFromUDP(buf)
	if err != nil || string(buf[:n]) != "punch" {
		t.Fatalf("Mac media got %q, %v", buf[:n], err)
	}
	if from.Port != ports.VideoPort {
		t.Fatalf("punch came from port %d, want the relay's video port %d", from.Port, ports.VideoPort)
	}
	// macOS answers on 5901 of the session's address: here 127.0.0.1.
	if _, err := macVideo.WriteToUDP([]byte("picture"), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: ports.VideoPort}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		n, err = media.read(true, buf)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("video never reached the viewer")
	}
	if err != nil || !bytes.Equal(buf[:n], []byte("picture")) {
		t.Fatalf("viewer media got %q, %v", buf[:n], err)
	}

	_ = rc.Close()
	select {
	case <-served:
	case <-time.After(2 * time.Second):
		t.Fatal("relay kept running after the viewer left")
	}
}

func TestRelayReportsScreenSharingOff(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := ln.Addr().String()
	_ = ln.Close()

	viewerEnd, macEnd := net.Pipe()
	defer viewerEnd.Close()
	go func() {
		_ = ServeRelay(macEnd, RelayPorts{Target: closed, AudioPort: freeUDPPort(t), VideoPort: freeUDPPort(t)})
	}()
	if _, err := openRelay(viewerEnd); !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("openRelay = %v, want ErrNoAnswer", err)
	}
}

// Closing a media path wakes its readers, so a media session can stop.
func TestRelayMediaCloseWakesReader(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	rc := &relayConn{conn: a}
	m := rc.openMedia()
	errc := make(chan error, 1)
	go func() {
		_, err := m.read(false, make([]byte, 8))
		errc <- err
	}()
	m.close()
	select {
	case err := <-errc:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("read = %v, want net.ErrClosed", err)
		}
	case <-time.After(time.Second):
		t.Fatal("reader stayed blocked")
	}
	if rc.sink.Load() != nil {
		t.Fatal("closed media path still receives frames")
	}
}
