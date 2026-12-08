//go:build darwin && !ios

package kongd

import (
	"kong/internal/kongproto"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestResourceUIUsesOnlyConnectedLocalWindowPeers(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "kong-peer-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	ln, err := net.Listen("unix", filepath.Join(dir, "peer.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	client, err := net.Dial("unix", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	p := identifyConn(conn, "unix")
	info := &kongproto.ClientSelfInfo{Kind: "app", Actions: []string{"open_main_window"}}
	remotePID := 123
	server := &Server{clients: map[string]*clientState{
		"desktop": newTestConn("desktop", p, info).cl,
		"offline": newClientState("offline", p, info, nil),
		"cli":     newTestConn("cli", p, &kongproto.ClientSelfInfo{Kind: "app"}).cl,
		"remote":  newTestConn("remote", kongproto.Principal{Kind: "anonymous", Transport: "tcp", PID: &remotePID}, info).cl,
	}}
	if got := server.localResourceUIPIDs(); !slices.Equal(got, []int{os.Getpid()}) {
		t.Fatalf("connected desktop PIDs = %v, want only %d", got, os.Getpid())
	}
}
