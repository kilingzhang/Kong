//go:build !ios && !android

package kongd

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/portfwd"
)

// browseEcho dials host:port through cli and returns what the echo server
// said. The first of its two bytes goes along with the request.
func browseEcho(ctx context.Context, cli *kongrpc.Client, node, host string, port int) (string, error) {
	conn, err := cli.DialBrowse(ctx, node, host, port, []byte("h"))
	if err != nil {
		return "", err
	}
	defer conn.Close()
	_, _ = io.WriteString(conn, "i")
	if cw, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
	got, err := io.ReadAll(conn)
	return string(got), err
}

func TestBrowseTunnelReachesWhatTheHostReaches(t *testing.T) {
	srv, _ := newPortfwdTestServer(t, daemonctl.Config{})
	echoPort, _ := startEchoTCPServer(t)
	uid := os.Getuid()
	local := kongproto.Principal{Kind: kongproto.PrincipalKindLocal, Transport: "unix", UID: &uid}
	principal := local
	handler := srv.buildServerHTTPHandler()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := local
		if r.URL.Path == portfwd.BrowsePath {
			p = principal
		}
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKeyPrincipal{}, p)))
	}))
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Endpoint: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close(context.Background())

	// Names resolve on the host, including the *.localhost ones.
	for _, host := range []string{"127.0.0.1", "localhost", "app.localhost"} {
		if got, err := browseEcho(ctx, cli, "", host, echoPort); err != nil || got != "echo:hi" {
			t.Fatalf("%s = (%q, %v)", host, got, err)
		}
	}

	// Cloud metadata and kongd's own ports stay out of reach, also by name.
	if _, err := browseEcho(ctx, cli, "", "169.254.169.254", 80); err == nil {
		t.Fatal("reached cloud metadata")
	}
	own := ts.Listener.Addr().(*net.TCPAddr).Port
	srv.mu.Lock()
	srv.listeners = append(srv.listeners, kongproto.ListenerInfo{Addresses: []string{fmt.Sprintf("127.0.0.1:%d", own)}})
	srv.mu.Unlock()
	for _, host := range []string{"127.0.0.1", "localhost"} {
		if _, err := browseEcho(ctx, cli, "", host, own); err == nil {
			t.Fatalf("reached kong's own port through %s", host)
		}
	}

	principal = kongproto.Principal{Kind: "stranger"}
	if _, err := browseEcho(ctx, cli, "", "127.0.0.1", echoPort); err == nil {
		t.Fatal("a stranger browsed through the host")
	}
}

// TestBrowseThroughAnotherComputer takes the path the app takes: its own
// server forwards to the computer the session runs on.
func TestBrowseThroughAnotherComputer(t *testing.T) {
	if !isAllowedMeshProxyPath(portfwd.BrowsePath) {
		t.Fatal("the mesh proxy does not forward browsing")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	srvA, dirA, _ := startLinkedTestServer(t, daemonctl.Config{})
	srvB, _, cardB := startLinkedTestServer(t, daemonctl.Config{})
	connectUnix := func(dir string) *kongrpc.Client {
		sock := filepath.Join(dir, "s.sock")
		cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
			Config:   daemonctl.Config{StateDir: dir, SocketPath: sock, Endpoint: "unix://" + sock},
			Endpoint: "unix://" + sock,
		})
		if err != nil {
			t.Fatalf("connect %s: %v", dir, err)
		}
		t.Cleanup(func() { cli.Close(context.Background()) })
		return cli
	}
	app := connectUnix(dirA)
	makeTestDevices(t, srvA, srvB)
	if _, err := app.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{Host: kongproto.HostRecord{
		ID: "host:node-b", Label: "Node B", Endpoints: []string{deviceEndpoint(cardB)},
		Card: &cardB,
	}}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(40 * time.Millisecond) {
		if _, ok := srvA.transports.peerHub.PeerClient("host:node-b"); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("A did not connect to B")
		}
	}

	echoPort, _ := startEchoTCPServer(t)
	if got, err := browseEcho(ctx, app, "host:node-b", "localhost", echoPort); err != nil || got != "echo:hi" {
		t.Fatalf("browse through B = (%q, %v)", got, err)
	}
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedPort := closed.Addr().(*net.TCPAddr).Port
	_ = closed.Close()
	for node, want := range map[string]portfwd.BrowseReason{"host:node-b": portfwd.BrowseRefused, "host:gone": portfwd.BrowseOffline} {
		if _, err := browseEcho(ctx, app, node, "127.0.0.1", closedPort); portfwd.BrowseReasonOf(err) != want {
			t.Fatalf("%s: reason %q (%v), want %q", node, portfwd.BrowseReasonOf(err), err, want)
		}
	}
	ports, err := app.ListeningPorts(ctx, "host:node-b")
	if err != nil || !slices.Contains(ports, echoPort) {
		t.Fatalf("listening ports of B = (%v, %v), want %d among them", ports, err, echoPort)
	}
}

// TestPageAnswersGoAheadUntilTheyAreLarge: a page is looked at while it loads,
// a download is not.
func TestPageAnswersGoAheadUntilTheyAreLarge(t *testing.T) {
	near, far := net.Pipe()
	defer near.Close()
	defer far.Close()
	go func() { _, _ = io.Copy(io.Discard, far) }()
	var lanes []kongproto.Lane
	c := &pageConn{Conn: near, setLane: func(lane kongproto.Lane) { lanes = append(lanes, lane) }}
	write := func(n int) {
		t.Helper()
		if _, err := c.Write(make([]byte, n)); err != nil {
			t.Fatal(err)
		}
	}
	for range 5 {
		write(20 << 10)
	}
	c.wrote = time.Now().Add(-2 * pageQuiet)
	write(1 << 10)
	if want := []kongproto.Lane{kongproto.LaneNormal, kongproto.LaneBulk, kongproto.LaneNormal}; !slices.Equal(lanes, want) {
		t.Fatalf("lanes %v, want %v", lanes, want)
	}
}

func TestListeningPortParsers(t *testing.T) {
	lsof := "p10\ncnode\nn*:3000\nn127.0.0.1:5173\nn[::1]:8080\nn192.168.1.4:9000\nn*:80\np11\ncKong\nn*:8421\n"
	if got := parseLsofListeners(lsof); !slices.Equal(got, []int{3000, 5173, 8080}) {
		t.Errorf("lsof = %v", got)
	}
	netstat := "  Proto  Local Address  Foreign Address  State\r\n" +
		"  TCP    0.0.0.0:3000      0.0.0.0:0        LISTENING\r\n" +
		"  TCP    127.0.0.1:5173    0.0.0.0:0        侦听\r\n" +
		"  TCP    [::1]:8080        [::]:0           LISTENING\r\n" +
		"  TCP    10.0.0.4:9000     0.0.0.0:0        LISTENING\r\n" +
		"  TCP    127.0.0.1:6000    127.0.0.1:5000   ESTABLISHED\r\n"
	if got := parseNetstatListeners(netstat); !slices.Equal(got, []int{3000, 5173, 8080}) {
		t.Errorf("netstat = %v", got)
	}
	proc := "  sl  local_address rem_address   st\n" +
		"   0: 00000000:0BB8 00000000:0000 0A\n" +
		"   1: 0100007F:1435 00000000:0000 0A\n" +
		"   2: 0401A8C0:2328 00000000:0000 0A\n" +
		"   3: 00000000000000000000000001000000:1F90 00000000000000000000000000000000:0000 0A\n" +
		"   4: 0100007F:1770 0100007F:1388 01\n"
	if got := parseProcNetListeners(proc); !slices.Equal(got, []int{3000, 5173, 8080}) {
		t.Errorf("proc = %v", got)
	}
}
