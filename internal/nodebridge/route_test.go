package nodebridge_test

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/nodebridge"
)

// routeThroughB starts this computer's server A and another one, B, and
// returns a Route to B through A.
func routeThroughB(t *testing.T) *nodebridge.Route {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, cliA, _ := startBridgeTestKongd(t, true)
	_, cliB, devB := startBridgeTestKongd(t, true)
	if _, err := cliA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{Host: kongproto.HostRecord{
		ID: "host:target-b", Label: "Target B", Endpoints: []string{devB.endpoint},
		IrohDirectAddrs: devB.directAddrs,
	}}); err != nil {
		t.Fatal(err)
	}
	codeB, err := cliB.DevicesCode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cliA.DevicesJoin(ctx, kongproto.DevicesJoinInput{Link: codeB.Link}); err != nil {
		t.Fatal(err)
	}
	route, err := nodebridge.NewRoute(func() *kongrpc.Client { return cliA }, "host:target-b")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(route.Close)
	for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if err = route.Sync(ctx); err == nil {
			return route
		}
		if time.Now().After(deadline) {
			t.Fatalf("B never answered: %v", err)
		}
	}
}

func get(t *testing.T, client *http.Client, rawURL string) (string, error) {
	t.Helper()
	res, err := client.Get(rawURL)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	return string(body), err
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestRouteProxiesAndForwardsThroughTheOtherComputer(t *testing.T) {
	route := routeThroughB(t)
	page := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "from B") })
	secure := httptest.NewTLSServer(page)
	defer secure.Close()
	plain := httptest.NewServer(page)
	defer plain.Close()

	address, user, password := route.Proxy()
	throughProxy := func(userinfo *url.Userinfo) *http.Client {
		return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
			Proxy:           http.ProxyURL(&url.URL{Scheme: "http", Host: address, User: userinfo}),
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		}}
	}
	if body, err := get(t, throughProxy(url.UserPassword(user, password)), secure.URL); err != nil || body != "from B" {
		t.Fatalf("through the proxy = (%q, %v)", body, err)
	}
	if _, err := get(t, throughProxy(nil), secure.URL); err == nil {
		t.Fatal("the proxy served a caller without its password")
	}

	// A port this computer answers on is left to it, also when it listens on
	// every address.
	wildcard, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer wildcard.Close()
	taken := plain.Listener.Addr().(*net.TCPAddr).Port
	for _, port := range []int{taken, wildcard.Addr().(*net.TCPAddr).Port} {
		if err := route.Forward(port); !errors.Is(err, nodebridge.ErrPortInUse) {
			t.Fatalf("forwarding port %d in use here: %v", port, err)
		}
		if slices.Contains(route.Forwarded(), port) {
			t.Fatalf("port %d forwarded", port)
		}
	}

	// A free port reaches the other computer on both loopback addresses.
	local := freePort(t)
	route.MapForwardedPorts(func(int) int { return taken })
	if err := route.Forward(local); err != nil {
		t.Fatal(err)
	}
	direct := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	for _, host := range []string{"127.0.0.1", "[::1]"} {
		if body, err := get(t, direct, "http://"+host+":"+strconv.Itoa(local)); err != nil || body != "from B" {
			t.Fatalf("forwarded %s = (%q, %v)", host, body, err)
		}
	}
	if err := route.Sync(context.Background()); err != nil || !slices.Contains(route.Forwarded(), local) {
		t.Fatalf("a port a page asked for was dropped: %v, %v", route.Forwarded(), err)
	}

	route.Close()
	if _, err := get(t, direct, "http://127.0.0.1:"+strconv.Itoa(local)); err == nil {
		t.Fatal("the forward outlived the route")
	}
}

func TestRouteSaysAPortItMayNotOpenIsReserved(t *testing.T) {
	if runtime.GOOS != "darwin" || os.Geteuid() == 0 {
		t.Skip("needs a system that keeps low ports from ordinary users")
	}
	route, err := nodebridge.NewRoute(func() *kongrpc.Client { return nil }, "host:target")
	if err != nil {
		t.Fatal(err)
	}
	defer route.Close()
	if err := route.Forward(81); !errors.Is(err, nodebridge.ErrPortReserved) {
		t.Fatalf("Forward(81) = %v, want ErrPortReserved", err)
	}
}
