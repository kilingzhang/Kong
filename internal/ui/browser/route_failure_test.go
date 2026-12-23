package browser

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo"

	"kong/internal/transport/portfwd"
	"kong/locales"
)

func TestFailedPageSaysWhichStepFailed(t *testing.T) {
	const site = "keel.example.com"
	for reason, want := range map[portfwd.BrowseReason]string{
		portfwd.BrowseOffline:  "Can't reach Studio.",
		portfwd.BrowseTimeout:  "Studio couldn't reach keel.example.com: it took too long to answer.",
		portfwd.BrowseRefused:  "Studio couldn't reach keel.example.com: the connection was refused.",
		portfwd.BrowseNotFound: "Studio couldn't find keel.example.com.",
		portfwd.BrowseProxy:    "Studio couldn't reach keel.example.com through its proxy.",
		portfwd.BrowseBlocked:  "Kong doesn't open keel.example.com through another computer.",
		portfwd.BrowseNoAnswer: "Studio connected to keel.example.com, but the connection closed before the site answered.",
		portfwd.BrowseFailed:   "Couldn't load keel.example.com through Studio.",
		"from a newer Kong":    "Couldn't load keel.example.com through Studio.",
	} {
		c, host := newRouteController()
		page := openRouted(t, c, host, "https://"+site+"/")
		host.tunnels[0].failure = &portfwd.BrowseError{Reason: reason, Err: errors.New("dial tcp: detail")}
		c.loadFailed(page, &mygo.LoadError{Code: -1005, Description: "The network connection was lost.", URL: "https://" + site + "/"})
		if got := page.errorText(locales.In("en")); !strings.HasPrefix(got, want) {
			t.Errorf("%s = %q, want %q", reason, got, want)
		}
		if got := page.errorText(locales.In("zh-Hans")); strings.ContainsAny(got, "{}") || strings.Contains(got, "network") {
			t.Errorf("%s in Chinese = %q", reason, got)
		}
		if page.errorDetail() != "dial tcp: detail" || page.Loading {
			t.Errorf("%s: detail %q, loading %v", reason, page.errorDetail(), page.Loading)
		}
		if len(host.diags) != 1 || host.diags[0]["reason"] != string(reason) || host.diags[0]["through"] != "host:mac" {
			t.Errorf("%s logged %v", reason, host.diags)
		}
		for _, v := range host.diags[0] {
			if s, ok := v.(string); ok && strings.Contains(s, site) {
				t.Errorf("the log names the site: %v", host.diags[0])
			}
		}
		if reason == portfwd.BrowseTimeout {
			for _, dark := range []bool{false, true} {
				tester := renderRoutePanel(c, page, dark)
				tester.Frame()
				saveRender(t, tester, map[bool]string{false: "route-site-timeout-light.png", true: "route-site-timeout-dark.png"}[dark])
				if !tester.HasText(want) || !tester.HasText("Retry") {
					t.Errorf("not drawn; texts=%v", tester.Texts())
				}
			}
		}
		c.Reload(page)
		host.settle(t, func() bool { return !page.routePending })
		if got := page.errorText(locales.In("en")); got != "" {
			t.Errorf("%s: retry left %q", reason, got)
		}
	}
}

func TestFailureTheRouteIsNotToBlameForKeepsTheEngineText(t *testing.T) {
	c, host := newRouteController()
	page := openRouted(t, c, host, "https://example.com/")
	c.loadFailed(page, &mygo.LoadError{Code: -1202, Description: "The certificate is invalid.", URL: "https://example.com/"})
	if got := page.errorText(locales.In("en")); got != "The certificate is invalid." {
		t.Fatalf("message = %q", got)
	}
	if _, ok := host.diags[0]["reason"]; ok {
		t.Fatalf("logged a route reason: %v", host.diags)
	}
}
