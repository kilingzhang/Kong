package main

import (
	"net"
	"net/url"
	"testing"
	"time"

	"kong/internal/kongd"
)

func TestExtViewBridgeCloseServerPluginKeepsOtherHosts(t *testing.T) {
	var bridge extViewBridge
	t.Cleanup(func() { bridge.ClosePlugin("") })
	open := func(serverID string) string {
		t.Helper()
		rawURL, err := bridge.ensureOriginURL(func(string) *kongd.Client { return nil },
			serverID, kongd.PluginIssueViewTicketInput{PluginID: "ryugi", ProjectRoot: "/project", RouteKind: "hub", Subpath: "/document/test"}, kongd.PluginIssueViewTicketOutput{Ticket: "test-ticket"})
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(rawURL)
		if err != nil {
			t.Fatal(err)
		}
		return u.Host
	}
	local := open(localServerID)
	remote := open("remote-host")

	bridge.CloseServerPlugin(localServerID, "ryugi")
	if conn, err := net.DialTimeout("tcp", local, time.Second); err == nil {
		conn.Close()
		t.Fatal("local extension origin is still listening")
	}
	conn, err := net.DialTimeout("tcp", remote, time.Second)
	if err != nil {
		t.Fatalf("remote extension origin closed with local one: %v", err)
	}
	conn.Close()
}
