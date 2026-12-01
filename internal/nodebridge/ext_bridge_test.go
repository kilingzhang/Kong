package nodebridge_test

import (
	"fmt"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"kong/internal/kongrpc"
	"kong/internal/nodebridge"
)

func TestCloseExtServerPluginKeepsOtherHosts(t *testing.T) {
	var bridge nodebridge.Bridge
	t.Cleanup(func() { bridge.CloseExtPlugin("") })
	open := func(serverID string) string {
		t.Helper()
		rawURL, err := bridge.EnsureExtOriginURL(func(string) *kongrpc.Client { return nil },
			serverID, kongrpc.PluginIssueViewTicketInput{PluginID: "artideck", ProjectRoot: "/project", RouteKind: "hub", Subpath: "/document/test"}, kongrpc.PluginIssueViewTicketOutput{Ticket: "test-ticket"})
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(rawURL)
		if err != nil {
			t.Fatal(err)
		}
		return u.Host
	}
	local := open("local")
	remote := open("remote-host")

	bridge.CloseExtServerPlugin("local", "artideck")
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

func TestArtideckPreviewUsesResolvedTarget(t *testing.T) {
	var bridge nodebridge.Bridge
	t.Cleanup(func() { bridge.CloseExtPlugin("") })
	request := kongrpc.PluginIssueViewTicketInput{
		PluginID: "artideck", ProjectRoot: "/viewer", RouteKind: "hub", Subpath: "document/opaqueID",
	}
	ticket := kongrpc.PluginIssueViewTicketOutput{
		ProjectRoot: "/source", TargetPath: "/ext/artideck/hub/document/shared-plan", Ticket: "test-ticket",
	}
	rawURL, err := bridge.EnsureExtOriginURL(func(string) *kongrpc.Client { return nil }, "local", request, ticket)
	if err != nil {
		t.Fatal(err)
	}
	if u, err := url.Parse(rawURL); err != nil || u.Path != "/document/shared-plan" {
		t.Fatalf("preview opened %q instead of the document slug", rawURL)
	}
	if !bridge.HasExtInstance([3]string{"local", "artideck", "/source"}) {
		t.Fatal("preview did not use the source workspace's origin")
	}
}

func TestBrowserLocaleMappingAndPreloadScript(t *testing.T) {
	for _, tc := range []struct {
		in         string
		wantTag    string
		wantHeader string
		wantLangs  []string
	}{
		{"zh-Hans", "zh-CN", "zh-CN,zh;q=0.9,en;q=0.8", []string{"zh-CN", "zh"}},
		{"zh-CN", "zh-CN", "zh-CN,zh;q=0.9,en;q=0.8", []string{"zh-CN", "zh"}},
		{"zh", "zh-CN", "zh-CN,zh;q=0.9,en;q=0.8", []string{"zh-CN", "zh"}},
		{"en", "en-US", "en-US,en;q=0.9", []string{"en-US", "en"}},
		{"en-GB", "en-US", "en-US,en;q=0.9", []string{"en-US", "en"}},
		{"", "en-US", "en-US,en;q=0.9", []string{"en-US", "en"}},
	} {
		tag, header, langs := nodebridge.BrowserLocale(tc.in)
		if tag != tc.wantTag || header != tc.wantHeader || len(langs) != len(tc.wantLangs) {
			t.Fatalf("BrowserLocale(%q) = (%q, %q, %v), want (%q, %q, %v)",
				tc.in, tag, header, langs, tc.wantTag, tc.wantHeader, tc.wantLangs)
		}
		script := nodebridge.LocalePreloadScript(tc.in)
		if !strings.Contains(script, fmt.Sprintf("const lang = %q;", tc.wantTag)) {
			t.Fatalf("preload script for %q missing lang %q:\n%s", tc.in, tc.wantTag, script)
		}
		if !strings.Contains(script, "Navigator.prototype") || !strings.Contains(script, `"languages"`) {
			t.Fatalf("preload script for %q missing Navigator language override:\n%s", tc.in, script)
		}
		if !strings.Contains(script, "crypto.randomUUID") {
			t.Fatalf("preload script for %q missing crypto.randomUUID fallback:\n%s", tc.in, script)
		}
		if !strings.Contains(script, "[data-local-shell-bar]") {
			t.Fatalf("preload script for %q missing compact shell bar suppression:\n%s", tc.in, script)
		}
	}
}
