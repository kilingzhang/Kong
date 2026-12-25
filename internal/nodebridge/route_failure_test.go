package nodebridge_test

import (
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"kong/internal/transport/portfwd"
)

func TestRouteRemembersWhyASiteFailed(t *testing.T) {
	route := routeThroughB(t)
	address, user, password := route.Proxy()
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		Proxy:             http.ProxyURL(&url.URL{Scheme: "http", Host: address, User: url.UserPassword(user, password)}),
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: true},
		DisableKeepAlives: true,
	}}
	fails := func(rawURL string, want portfwd.BrowseReason) {
		t.Helper()
		if _, err := get(t, client, rawURL); err == nil {
			t.Fatalf("%s loaded", rawURL)
		}
		err := route.TakeFailure(rawURL)
		if got := portfwd.BrowseReasonOf(err); got != want {
			t.Fatalf("%s: reason %q (%v), want %q", rawURL, got, err, want)
		}
		if err := route.TakeFailure(rawURL); err != nil {
			t.Fatalf("%s: the failure was kept: %v", rawURL, err)
		}
	}

	fails(fmt.Sprintf("https://127.0.0.1:%d/page", freePort(t)), portfwd.BrowseRefused)
	fails("https://169.254.169.254/", portfwd.BrowseBlocked)

	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	go func() {
		for {
			conn, err := silent.Accept()
			if err != nil {
				return
			}
			_, _ = conn.Read(make([]byte, 1))
			_ = conn.Close()
		}
	}()
	fails("https://"+silent.Addr().String()+"/", portfwd.BrowseNoAnswer)

	// The web engine tries eight times in a row. Only the first is made, until
	// the page reports the failure or a moment has passed.
	port := freePort(t)
	site := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	rawURL := fmt.Sprintf("https://127.0.0.1:%d/", port)
	if _, err := get(t, client, rawURL); err == nil {
		t.Fatal("a closed port answered")
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	site.Listener = ln
	site.StartTLS()
	defer site.Close()
	for range 7 {
		if _, err := get(t, client, rawURL); err == nil {
			t.Fatal("the site was tried again at once")
		}
	}
	if got := portfwd.BrowseReasonOf(route.TakeFailure(rawURL)); got != portfwd.BrowseRefused {
		t.Fatalf("after eight tries: reason %q", got)
	}
	// A site that answers leaves nothing behind, in any spelling of localhost.
	if _, err := get(t, client, site.URL); err != nil {
		t.Fatal(err)
	}
	if err := route.TakeFailure(site.URL); err != nil {
		t.Fatalf("a page that loaded left %v", err)
	}
}
