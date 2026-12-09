package appleshare

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

// A proxy or VPN can accept a connection for a Mac that never answers. The
// caller's deadline has to end the wait for the greeting.
func TestDialStopsAtDeadlineWhenServerStaysSilent(t *testing.T) {
	ln := listenLoopback(t)
	release := make(chan struct{})
	defer close(release)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		<-release
		_ = conn.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Dial(ctx, Options{Addr: ln.Addr().String()})
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrNoAnswer) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Dial err = %v, want ErrNoAnswer after the deadline", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Dial ignored the context deadline while waiting for the greeting")
	}
}

// Screen Sharing being off is a refused connection on a direct path, and an
// accepted then reset one through a proxy or VPN.
func TestDialReportsNoAnswerWhenScreenSharingIsOff(t *testing.T) {
	closed := listenLoopback(t)
	refusedAddr := closed.Addr().String()
	_ = closed.Close()

	resetting := listenLoopback(t)
	go func() {
		conn, err := resetting.Accept()
		if err != nil {
			return
		}
		_ = conn.(*net.TCPConn).SetLinger(0)
		_ = conn.Close()
	}()

	for name, addr := range map[string]string{"refused": refusedAddr, "reset": resetting.Addr().String()} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_, err := Dial(ctx, Options{Addr: addr})
		cancel()
		if !errors.Is(err, ErrNoAnswer) {
			t.Errorf("%s: Dial err = %v, want ErrNoAnswer", name, err)
		}
	}
}

func listenLoopback(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln
}
