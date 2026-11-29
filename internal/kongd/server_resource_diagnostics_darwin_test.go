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
	active := &controlConn{}
	remotePID := 123
	server := &Server{clients: map[string]*clientState{
		"desktop": {Principal: p, Info: info, ActiveConn: active},
		"offline": {Principal: p, Info: info},
		"cli":     {Principal: p, Info: &kongproto.ClientSelfInfo{Kind: "app"}, ActiveConn: active},
		"remote":  {Principal: kongproto.Principal{Kind: "anonymous", Transport: "tcp", PID: &remotePID}, Info: info, ActiveConn: active},
	}}
	if got := server.localResourceUIPIDs(); !slices.Equal(got, []int{os.Getpid()}) {
		t.Fatalf("connected desktop PIDs = %v, want only %d", got, os.Getpid())
	}
}
