package nodebridge_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/nodebridge"
)

// ask sends a request the way a page would: to addr, under the name host.
func ask(t *testing.T, method, addr, path, host string, headers map[string]string) (int, string) {
	t.Helper()
	var sent io.Reader
	if method == http.MethodPost {
		sent = strings.NewReader("{}")
	}
	req, err := http.NewRequest(method, "http://"+addr+path, sent)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestDeviceViewerAnswersOnlyItsOwnPage(t *testing.T) {
	_, cli, _ := startBridgeTestKongd(t, false)
	var b nodebridge.Bridge
	t.Cleanup(b.CloseAll)
	events := 0
	b.ConfigureDeviceViewer("<html>viewer</html>", func(string, nodebridge.DeviceViewerEvent) { events++ })
	viewer, err := b.EnsureDeviceViewerURL(func() *kongrpc.Client { return cli }, nodebridge.DeviceViewerParams{DeviceID: "SIM-1", Platform: kongproto.PlatformIOS})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(viewer)
	if err != nil {
		t.Fatal(err)
	}
	const event = "/_kong/event"
	hub := kongproto.HubRoutePrefix + "/vendor/serve-sim/helper/ws?device=SIM-1"
	upgrade := func(origin string) map[string]string {
		return map[string]string{"Origin": origin, "Connection": "Upgrade", "Upgrade": "websocket", "Sec-WebSocket-Version": "13", "Sec-WebSocket-Key": "dGhlIHNhbXBsZSBub25jZQ=="}
	}

	if code, _ := ask(t, http.MethodGet, u.Host, "/viewer", u.Host, map[string]string{"Sec-Fetch-Site": "none"}); code != http.StatusOK {
		t.Fatalf("the viewer itself: %d", code)
	}
	if code, _ := ask(t, http.MethodPost, u.Host, event, u.Host, map[string]string{"Origin": "http://" + u.Host, "Sec-Fetch-Site": "same-origin"}); code != http.StatusNoContent || events != 1 {
		t.Fatalf("the viewer's own event: %d, %d events", code, events)
	}
	if code, _ := ask(t, http.MethodGet, u.Host, hub, u.Host, upgrade("http://"+u.Host)); code == http.StatusForbidden {
		t.Fatal("the viewer's own socket was refused")
	}

	rebound := "evil.example:" + u.Port()
	for name, c := range map[string]struct {
		method, path, host string
		headers            map[string]string
	}{
		"event of a foreign page":           {http.MethodPost, event, u.Host, map[string]string{"Origin": "https://evil.example"}},
		"event of a page on another port":   {http.MethodPost, event, u.Host, map[string]string{"Origin": "http://localhost:1"}},
		"event of a page without an origin": {http.MethodPost, event, u.Host, map[string]string{"Origin": "null"}},
		"socket of a foreign page":          {http.MethodGet, hub, u.Host, upgrade("https://evil.example")},
		"socket under a borrowed name":      {http.MethodGet, hub, rebound, upgrade("http://" + rebound)},
		"read under a borrowed name":        {http.MethodGet, "/viewer", rebound, nil},
		"picture in a foreign page":         {http.MethodGet, hub, u.Host, map[string]string{"Sec-Fetch-Site": "cross-site"}},
		"picture in a page on another port": {http.MethodGet, hub, u.Host, map[string]string{"Sec-Fetch-Site": "same-site"}},
	} {
		if code, _ := ask(t, c.method, u.Host, c.path, c.host, c.headers); code != http.StatusForbidden {
			t.Errorf("%s: got %d, want 403", name, code)
		}
	}
	if events != 1 {
		t.Errorf("a refused page still reported an event: %d", events)
	}
}

func TestPreviewPortRefusesABorrowedName(t *testing.T) {
	_, cli, _ := startBridgeTestKongd(t, false)
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "app origin="+r.Header.Get("Origin"))
	}))
	defer app.Close()
	au, err := url.Parse(app.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(au.Port())
	if err != nil {
		t.Fatal(err)
	}
	var b nodebridge.Bridge
	t.Cleanup(b.CloseAll)
	preview, err := b.EnsureLoopbackPortURL(func() *kongrpc.Client { return cli }, "", port, "/")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(preview)
	if err != nil {
		t.Fatal(err)
	}

	for _, host := range []string{u.Host, "localhost:" + u.Port(), "shop.localhost:" + u.Port(), "[::1]:" + u.Port()} {
		if code, body := ask(t, http.MethodGet, u.Host, "/", host, nil); code != http.StatusOK || !strings.HasPrefix(body, "app") {
			t.Errorf("%s: %d %q", host, code, body)
		}
	}
	// The app decides about foreign pages itself, so it has to hear of them.
	if code, body := ask(t, http.MethodGet, u.Host, "/", u.Host, map[string]string{"Origin": "https://evil.example"}); code != http.StatusOK || body != "app origin=https://evil.example" {
		t.Errorf("the page's origin did not reach the app: %d %q", code, body)
	}
	for _, host := range []string{"evil.example:" + u.Port(), "localhost.evil.example:" + u.Port(), "127.0.0.1.evil.example"} {
		if code, _ := ask(t, http.MethodGet, u.Host, "/", host, nil); code != http.StatusForbidden {
			t.Errorf("%s: got %d, want 403", host, code)
		}
	}
}
