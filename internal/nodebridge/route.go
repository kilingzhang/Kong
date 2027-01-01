package nodebridge

// A Route sends what the pages of one session computer load through that
// computer. A local HTTP proxy takes their connections, and because the web
// engine connects to localhost itself, listeners on this computer's localhost
// forward the ports the other one serves.

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/kongrpc"
	"kong/internal/transport/portfwd"
)

// ErrPortInUse means this computer already answers on a port a Route would
// forward, so localhost cannot reach the other computer's.
var ErrPortInUse = errors.New("port is in use on this computer")

// ErrPortReserved means this computer doesn't let Kong open a port, which
// macOS does for the ones below 1024.
var ErrPortReserved = errors.New("port is reserved on this computer")

const (
	routeProxyUser = "kong"
	// routeMaxForwards caps the localhost ports a Route listens on.
	routeMaxForwards = 100
	routeDialTimeout = 15 * time.Second
	// The web engine speaks within a millisecond of being connected, unless it
	// opened the connection ahead of need.
	firstWordsWait = 30 * time.Millisecond
	firstWordsMax  = 16 << 10
)

// Route is the live path to one computer. Close releases every listener.
type Route struct {
	gateway GatewayProvider
	nodeID  string
	door    *door

	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	forwards map[int][]net.Listener
	// asked are ports a page asked for by address, forwarded while the
	// Route lives even when the other computer's list lacks them.
	asked map[int]bool
	// failures is why the last connection to an address failed, by failureKey.
	failures map[string]routeFailure
	// remotePort maps a forwarded port to the other computer's, which is the
	// same one but in tests, where both computers are this one.
	remotePort func(int) int
}

// door is the local HTTP proxy the pages of one computer go through. The web
// engine keeps a computer's sign-ins with the address and the password of their
// proxy for as long as the app runs, so the door stays from one Route to the
// computer to the next, and lets nobody through in between.
type door struct {
	address, password string
	route             atomic.Pointer[Route]
}

var doors struct {
	sync.Mutex
	to map[string]*door
}

// doorTo opens the door to nodeID, or finds the one there is.
func doorTo(nodeID string) (*door, error) {
	doors.Lock()
	defer doors.Unlock()
	if d := doors.to[nodeID]; d != nil {
		return d, nil
	}
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	d := &door{address: ln.Addr().String(), password: hex.EncodeToString(raw[:])}
	proxy := &http.Server{Handler: d, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = proxy.Serve(ln) }()
	if doors.to == nil {
		doors.to = map[string]*door{}
	}
	doors.to[nodeID] = d
	return d, nil
}

// NewRoute starts a Route to nodeID through the gateway.
func NewRoute(gateway GatewayProvider, nodeID string) (*Route, error) {
	r := &Route{
		gateway:  gateway,
		nodeID:   normalizeNodeTarget(nodeID),
		forwards: map[int][]net.Listener{},
		asked:    map[int]bool{},
		failures: map[string]routeFailure{},
	}
	var err error
	if r.door, err = doorTo(r.nodeID); err != nil {
		return nil, err
	}
	r.ctx, r.cancel = context.WithCancel(context.Background())
	r.door.route.Store(r)
	return r, nil
}

// Proxy returns the local HTTP proxy and the credentials it requires.
func (r *Route) Proxy() (address, username, password string) {
	return r.door.address, routeProxyUser, r.door.password
}

func (r *Route) target() (*kongrpc.Client, string, error) {
	cli := r.gateway()
	if cli == nil {
		return nil, "", kongrpc.ErrNotConnected
	}
	if isLocalToGateway(cli, r.nodeID) {
		return cli, "", nil
	}
	return cli, r.nodeID, nil
}

// carry connects a page's conn to host:port on the other computer, until
// either closes or the Route does. What the page says first goes along with the
// request for the connection: sent once that stands, it cost every connection
// another trip.
func (r *Route) carry(conn net.Conn, key, host string, port int) {
	if r.failedJustNow(key) {
		_ = conn.Close()
		return
	}
	first, err := firstWords(conn)
	if err != nil {
		_ = conn.Close()
		return
	}
	upstream, err := r.dial(host, port, first)
	if err != nil {
		r.noteFailure(key, err)
		_ = conn.Close()
		return
	}
	upstream = &answerConn{Conn: upstream, note: func(err error) { r.noteFailure(key, err) }}
	stop := context.AfterFunc(r.ctx, func() {
		_ = conn.Close()
		_ = upstream.Close()
	})
	defer stop()
	_ = portfwd.PipeHalfClose(conn, upstream, portfwd.BrowseIdleTimeout)
}

// firstWords returns what the page says at once, nothing when it stays silent
// for now, and an error when it is gone already.
func firstWords(conn net.Conn) ([]byte, error) {
	buf := make([]byte, firstWordsMax)
	_ = conn.SetReadDeadline(time.Now().Add(firstWordsWait))
	n, err := conn.Read(buf)
	_ = conn.SetReadDeadline(time.Time{})
	if n > 0 || errors.Is(err, os.ErrDeadlineExceeded) {
		return buf[:n], nil
	}
	return nil, err
}

func (r *Route) dial(host string, port int, first []byte) (net.Conn, error) {
	cli, node, err := r.target()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.ctx, routeDialTimeout)
	defer cancel()
	return cli.DialBrowse(ctx, node, host, port, first)
}

// ServeHTTP answers the web engine's CONNECT requests.
func (d *door) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte(routeProxyUser+":"+d.password))
	if subtle.ConstantTimeCompare([]byte(req.Header.Get("Proxy-Authorization")), []byte(want)) != 1 {
		w.Header().Set("Proxy-Authenticate", `Basic realm="kong"`)
		w.WriteHeader(http.StatusProxyAuthRequired)
		return
	}
	r := d.route.Load()
	if r == nil {
		http.Error(w, "no route", http.StatusServiceUnavailable)
		return
	}
	if req.Method != http.MethodConnect {
		http.Error(w, "only CONNECT is proxied", http.StatusMethodNotAllowed)
		return
	}
	host, portStr, err := net.SplitHostPort(req.Host)
	port, pErr := strconv.Atoi(portStr)
	if err != nil || pErr != nil {
		http.Error(w, "invalid CONNECT target", http.StatusBadRequest)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "proxy unavailable", http.StatusInternalServerError)
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	_ = conn.SetDeadline(time.Time{})
	// The page speaks only once it is told that the connection stands. One that
	// does not come about closes; TakeFailure then says why.
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		_ = conn.Close()
		return
	}
	r.carry(portfwd.NewBufferedConn(conn, rw.Reader), failureKey(host, portStr), host, port)
}

// Forward makes localhost:port here reach the other computer for as long as
// the Route lives.
func (r *Route) Forward(port int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.forwardLocked(port); err != nil {
		return err
	}
	r.asked[port] = true
	return nil
}

func (r *Route) forwardLocked(port int) error {
	if r.ctx.Err() != nil {
		return net.ErrClosed
	}
	if _, ok := r.forwards[port]; ok {
		return nil
	}
	listeners, err := listenLocalhost(port)
	if err != nil {
		return err
	}
	r.forwards[port] = listeners
	for _, ln := range listeners {
		go r.accept(ln, port)
	}
	return nil
}

// listenLocalhost listens on both loopback addresses of port. It refuses a
// port something here already answers on: binding beside a wildcard listener
// would quietly take over that program's localhost traffic.
func listenLocalhost(port int) ([]net.Listener, error) {
	p := strconv.Itoa(port)
	for _, host := range []string{"127.0.0.1", "::1"} {
		if conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, p), 200*time.Millisecond); err == nil {
			_ = conn.Close()
			return nil, ErrPortInUse
		}
	}
	v4, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", p))
	if errors.Is(err, os.ErrPermission) {
		return nil, ErrPortReserved
	}
	if err != nil {
		return nil, ErrPortInUse
	}
	v6, err := net.Listen("tcp6", net.JoinHostPort("::1", p))
	if err != nil {
		_ = v4.Close()
		return nil, ErrPortInUse
	}
	return []net.Listener{v4, v6}, nil
}

func (r *Route) accept(ln net.Listener, port int) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			remote := port
			if r.remotePort != nil {
				remote = r.remotePort(port)
			}
			r.carry(conn, failureKey("localhost", strconv.Itoa(port)), "localhost", remote)
		}()
	}
}

// Sync forwards the ports the other computer serves and drops the ones it
// stopped serving. Ports in use here are left alone.
func (r *Route) Sync(ctx context.Context) error {
	cli, node, err := r.target()
	if err != nil {
		return err
	}
	ports, err := cli.ListeningPorts(ctx, node)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	want := map[int]bool{}
	for _, port := range ports {
		want[port] = true
	}
	for port, listeners := range r.forwards {
		if !want[port] && !r.asked[port] {
			closeListeners(listeners)
			delete(r.forwards, port)
		}
	}
	for _, port := range ports {
		if len(r.forwards) >= routeMaxForwards {
			break
		}
		if err := r.forwardLocked(port); err != nil && !errors.Is(err, ErrPortInUse) {
			return err
		}
	}
	return nil
}

// Forwarded returns the localhost ports that reach the other computer, sorted.
func (r *Route) Forwarded() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	ports := make([]int, 0, len(r.forwards))
	for port := range r.forwards {
		ports = append(ports, port)
	}
	slices.Sort(ports)
	return ports
}

func closeListeners(listeners []net.Listener) {
	for _, ln := range listeners {
		_ = ln.Close()
	}
}

// Close stops the forwards and every connection through the Route, and shuts the
// door it had.
func (r *Route) Close() {
	r.cancel()
	r.door.route.CompareAndSwap(r, nil)
	r.mu.Lock()
	defer r.mu.Unlock()
	for port, listeners := range r.forwards {
		closeListeners(listeners)
		delete(r.forwards, port)
	}
}
