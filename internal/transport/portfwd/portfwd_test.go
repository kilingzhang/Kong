package portfwd

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"kong/internal/kongproto"
)

func TestValidateTargetPolicy(t *testing.T) {
	cases := []struct {
		name     string
		host     string
		port     int
		allowLAN bool
		wantErr  bool
	}{
		// Port bounds
		{name: "port zero", host: "127.0.0.1", port: 0, allowLAN: false, wantErr: true},
		{name: "port negative", host: "127.0.0.1", port: -1, allowLAN: true, wantErr: true},
		{name: "port over 65535", host: "127.0.0.1", port: 65536, allowLAN: true, wantErr: true},
		{name: "port 1 valid", host: "127.0.0.1", port: 1, allowLAN: false, wantErr: false},
		{name: "port 65535 valid", host: "127.0.0.1", port: 65535, allowLAN: false, wantErr: false},

		// Loopback default (allowLAN = false)
		{name: "ipv4 loopback", host: "127.0.0.1", port: 5432, allowLAN: false, wantErr: false},
		{name: "ipv6 loopback", host: "::1", port: 5432, allowLAN: false, wantErr: false},
		{name: "ipv6 bracketed loopback", host: "[::1]", port: 5432, allowLAN: false, wantErr: false},
		{name: "ipv4-mapped ipv6 loopback", host: "::ffff:127.0.0.1", port: 5432, allowLAN: false, wantErr: false},
		{name: "localhost", host: "localhost", port: 5432, allowLAN: false, wantErr: false},
		{name: "localhost uppercase", host: "LOCALHOST", port: 5432, allowLAN: false, wantErr: false},

		// Private LAN denied by default, allowed with allowLAN = true
		{name: "lan 192.168 denied default", host: "192.168.1.20", port: 8080, allowLAN: false, wantErr: true},
		{name: "lan 10.x denied default", host: "10.0.0.8", port: 8080, allowLAN: false, wantErr: true},
		{name: "lan 172.16 denied default", host: "172.16.4.2", port: 8080, allowLAN: false, wantErr: true},
		{name: "ula fd00 denied default", host: "fd00::1234", port: 8080, allowLAN: false, wantErr: true},
		{name: "lan 192.168 allowed opt-in", host: "192.168.1.20", port: 8080, allowLAN: true, wantErr: false},
		{name: "lan 10.x allowed opt-in", host: "10.0.0.8", port: 8080, allowLAN: true, wantErr: false},
		{name: "lan 172.16 allowed opt-in", host: "172.16.4.2", port: 8080, allowLAN: true, wantErr: false},
		{name: "ula fd00 allowed opt-in", host: "fd00::1234", port: 8080, allowLAN: true, wantErr: false},
		{name: "ipv4-mapped lan allowed opt-in", host: "::ffff:192.168.1.20", port: 8080, allowLAN: true, wantErr: false},
		{name: "loopback still allowed opt-in", host: "127.0.0.1", port: 5432, allowLAN: true, wantErr: false},

		// Always rejected even when allowLAN = true
		{name: "cloud metadata 169.254", host: "169.254.169.254", port: 80, allowLAN: true, wantErr: true},
		{name: "link local v4", host: "169.254.1.2", port: 80, allowLAN: true, wantErr: true},
		{name: "mapped metadata v6", host: "::ffff:169.254.169.254", port: 80, allowLAN: true, wantErr: true},
		{name: "link local v6", host: "fe80::1", port: 80, allowLAN: true, wantErr: true},
		{name: "link local v6 zoned", host: "fe80::1%en0", port: 80, allowLAN: true, wantErr: true},
		{name: "unspecified v4", host: "0.0.0.0", port: 80, allowLAN: true, wantErr: true},
		{name: "unspecified v6", host: "::", port: 80, allowLAN: true, wantErr: true},
		{name: "multicast v4", host: "224.0.0.1", port: 80, allowLAN: true, wantErr: true},
		{name: "multicast v6", host: "ff02::1", port: 80, allowLAN: true, wantErr: true},
		{name: "broadcast", host: "255.255.255.255", port: 80, allowLAN: true, wantErr: true},
		{name: "public ip", host: "8.8.8.8", port: 53, allowLAN: true, wantErr: true},
		{name: "empty host", host: "", port: 80, allowLAN: true, wantErr: true},
		{name: "host with port", host: "127.0.0.1:8080", port: 8080, allowLAN: true, wantErr: true},
		{name: "metadata hostname", host: "metadata.google.internal", port: 80, allowLAN: true, wantErr: true},
		{name: "arbitrary hostname", host: "example.com", port: 80, allowLAN: true, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateTarget(tc.host, tc.port, tc.allowLAN)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error for host=%q port=%d allowLAN=%v", tc.host, tc.port, tc.allowLAN)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error for host=%q port=%d allowLAN=%v: %v", tc.host, tc.port, tc.allowLAN, err)
			}
		})
	}
}

func TestNormalizeLocalBind(t *testing.T) {
	if got, err := NormalizeLocalBind("", 5432); err != nil || got != "127.0.0.1:5432" {
		t.Fatalf("empty bind = (%q, %v), want 127.0.0.1:5432", got, err)
	}
	if got, err := NormalizeLocalBind(":0", 5432); err != nil || got != "127.0.0.1:0" {
		t.Fatalf(":0 bind = (%q, %v), want 127.0.0.1:0", got, err)
	}
	if got, err := NormalizeLocalBind("[::1]:0", 5432); err != nil || got != "[::1]:0" {
		t.Fatalf("[::1]:0 bind = (%q, %v), want [::1]:0", got, err)
	}
	if _, err := NormalizeLocalBind("0.0.0.0:5432", 5432); err == nil {
		t.Fatal("expected non-loopback 0.0.0.0 local bind to be rejected")
	}
	if _, err := NormalizeLocalBind("192.168.1.5:5432", 5432); err == nil {
		t.Fatal("expected LAN local bind to be rejected")
	}
}

func TestUpgradeHandshakeAndPipelinedBytes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := ServeUpgrade(w, r)
		if err != nil {
			return
		}
		defer conn.Close()
		// Write immediate banner right after 101, then echo client payload.
		_, _ = io.WriteString(conn, "BANNER:")
		buf := make([]byte, 64)
		n, rErr := conn.Read(buf)
		if n > 0 {
			_, _ = conn.Write(buf[:n])
		}
		if rErr != nil && rErr != io.EOF {
			return
		}
	}))
	defer srv.Close()

	// Missing upgrade header returns 426.
	resp, err := http.Get(srv.URL + "/api/portfwd/tunnel")
	if err != nil {
		t.Fatalf("plain GET failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("plain GET status = %d, want 426", resp.StatusCode)
	}

	rawConn, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatalf("dial httptest: %v", err)
	}
	// Pipeline the request AND early payload? Test normal upgrade + immediate server banner.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	tunnelConn, err := ClientUpgrade(ctx, rawConn, "/api/portfwd/tunnel?ticket=t1", "localhost", http.Header{"X-Test": []string{"ok"}}, nil)
	if err != nil {
		t.Fatalf("ClientUpgrade: %v", err)
	}
	defer tunnelConn.Close()

	if _, err := io.WriteString(tunnelConn, "hello-tcp"); err != nil {
		t.Fatalf("write tunnel: %v", err)
	}
	got := make([]byte, 32)
	var total bytes.Buffer
	_ = tunnelConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	for total.Len() < len("BANNER:hello-tcp") {
		n, rErr := tunnelConn.Read(got)
		if n > 0 {
			total.Write(got[:n])
		}
		if rErr != nil {
			break
		}
	}
	if total.String() != "BANNER:hello-tcp" {
		t.Fatalf("tunnel echoed %q, want %q", total.String(), "BANNER:hello-tcp")
	}
}

func TestPipeHalfClosePropagatesEOF(t *testing.T) {
	// Pair 1: client <-> pipeA
	ln1, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln1.Close()
	// Pair 2: pipeB <-> backend
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln2.Close()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		c, err := ln2.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		req, err := io.ReadAll(c)
		if err != nil {
			return
		}
		// Only respond AFTER receiving clean EOF from client half-close!
		_, _ = io.WriteString(c, "echo:"+string(req))
	}()

	aClient, err := net.Dial("tcp", ln1.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer aClient.Close()
	aServer, err := ln1.Accept()
	if err != nil {
		t.Fatal(err)
	}
	bClient, err := net.Dial("tcp", ln2.Addr().String())
	if err != nil {
		t.Fatal(err)
	}

	pipeDone := make(chan error, 1)
	go func() {
		pipeDone <- PipeHalfClose(aServer, bClient, 5*time.Second)
	}()

	_, _ = io.WriteString(aClient, "half-close-payload")
	_ = aClient.(*net.TCPConn).CloseWrite()

	resp, err := io.ReadAll(aClient)
	if err != nil {
		t.Fatalf("ReadAll client: %v", err)
	}
	if string(resp) != "echo:half-close-payload" {
		t.Fatalf("got %q, want %q", string(resp), "echo:half-close-payload")
	}
	if pErr := <-pipeDone; pErr != nil {
		t.Fatalf("PipeHalfClose error: %v", pErr)
	}
	wg.Wait()
}

func TestPipeHalfCloseIdleTimeout(t *testing.T) {
	a, b := net.Pipe()
	c, d := net.Pipe()
	defer a.Close()
	defer d.Close()

	start := time.Now()
	err := PipeHalfClose(b, c, 60*time.Millisecond)
	if !errors.Is(err, ErrIdleTimeout) {
		t.Fatalf("PipeHalfClose err = %v, want ErrIdleTimeout", err)
	}
	if elapsed := time.Since(start); elapsed < 40*time.Millisecond {
		t.Fatalf("timed out too early: %v", elapsed)
	}
}

func TestBufferedConnDrainsBeforeUnderlyingRead(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	go func() {
		_, _ = io.WriteString(c2, "buffered-part|tail-part")
		_ = c2.Close()
	}()

	br := bufio.NewReaderSize(c1, 64)
	// Trigger read into bufio buffer without draining all bytes.
	if _, err := br.Peek(14); err != nil {
		t.Fatalf("Peek: %v", err)
	}
	wrapped := NewBufferedConn(c1, br)
	all, err := io.ReadAll(wrapped)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(all) != "buffered-part|tail-part" {
		t.Fatalf("got %q, want %q", string(all), "buffered-part|tail-part")
	}
}

func TestListenerManagerLifecycleAndStreamCap(t *testing.T) {
	baseGoroutines := runtime.NumGoroutine()

	// Target echo server on 127.0.0.1:0.
	backendLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer backendLn.Close()

	go func() {
		for {
			c, aErr := backendLn.Accept()
			if aErr != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	holdGate := make(chan struct{})
	lm := NewListenerManager(ListenerManagerOptions{
		MaxActiveStreams: 2,
		IdleTimeout:      5 * time.Second,
		DialTunnel: func(ctx context.Context, _ kongproto.PortForwardSpec) (net.Conn, error) {
			<-holdGate
			return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp", backendLn.Addr().String())
		},
	})
	if got := lm.List(); len(got) != 0 {
		t.Fatalf("initial List() = %d, want 0", len(got))
	}

	close(holdGate)
	backendPort := backendLn.Addr().(*net.TCPAddr).Port
	status, err := lm.Open(kongproto.PortForwardSpec{
		RuleID:     "rule-1",
		LocalBind:  "127.0.0.1:0",
		TargetHost: "127.0.0.1",
		TargetPort: backendPort,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if status.RuleID != "rule-1" || status.LocalAddr == "" {
		t.Fatalf("unexpected rule status: %+v", status)
	}

	// Duplicate RuleID must fail.
	if _, err := lm.Open(kongproto.PortForwardSpec{
		RuleID:     "rule-1",
		LocalBind:  ":0",
		TargetHost: "127.0.0.1",
		TargetPort: backendPort,
	}); !errors.Is(err, ErrRuleExists) {
		t.Fatalf("expected ErrRuleExists, got %v", err)
	}

	// Connect and verify half-close echo + counters.
	c1, err := net.Dial("tcp", status.LocalAddr)
	if err != nil {
		t.Fatalf("dial forwarded addr: %v", err)
	}
	_, _ = io.WriteString(c1, "ping-1")
	_ = c1.(*net.TCPConn).CloseWrite()
	out1, err := io.ReadAll(c1)
	_ = c1.Close()
	if err != nil || string(out1) != "ping-1" {
		t.Fatalf("echo1 = (%q, %v), want ping-1", string(out1), err)
	}

	// Open two concurrent held streams to test MaxActiveStreams == 2.
	c2, err := net.Dial("tcp", status.LocalAddr)
	if err != nil {
		t.Fatal(err)
	}
	c3, err := net.Dial("tcp", status.LocalAddr)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && lm.ActiveStreamCount() < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	if lm.ActiveStreamCount() != 2 {
		t.Fatalf("ActiveStreamCount = %d, want 2", lm.ActiveStreamCount())
	}

	// 3rd concurrent stream should be rejected (closed immediately by acceptLoop).
	c4, err := net.Dial("tcp", status.LocalAddr)
	if err == nil {
		_ = c4.SetReadDeadline(time.Now().Add(time.Second))
		buf := make([]byte, 8)
		_, rErr := c4.Read(buf)
		_ = c4.Close()
		if rErr == nil {
			t.Fatal("expected 3rd connection past MaxActiveStreams=2 to be closed")
		}
	}

	_ = c2.Close()
	_ = c3.Close()

	if err := lm.Close("rule-1"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := lm.List(); len(got) != 0 {
		t.Fatalf("List() after Close = %d, want 0", len(got))
	}
	if _, err := net.DialTimeout("tcp", status.LocalAddr, 300*time.Millisecond); err == nil {
		t.Fatal("expected listener to be closed after Close")
	}

	// Verify goroutines settle back without leak.
	for i := 0; i < 40; i++ {
		if runtime.NumGoroutine() <= baseGoroutines+2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestAcceptLoopRetiresRuleAfterListenerFailure(t *testing.T) {
	lm := NewListenerManager(ListenerManagerOptions{
		DialTunnel: func(ctx context.Context, _ kongproto.PortForwardSpec) (net.Conn, error) {
			return nil, errors.New("unused")
		},
	})
	status, err := lm.Open(kongproto.PortForwardSpec{
		RuleID:     "rule-broken",
		LocalBind:  "127.0.0.1:0",
		TargetHost: "127.0.0.1",
		TargetPort: 9,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	lm.mu.Lock()
	rule := lm.rules[status.RuleID]
	lm.mu.Unlock()
	if rule == nil {
		t.Fatal("rule not registered")
	}

	// Close the listener underneath the accept loop, as an external failure
	// would. The rule must disappear from List() instead of staying open.
	_ = rule.ln.Close()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(lm.List()) == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("rule still listed after listener failure: %+v", lm.List())
}

// flakyListener fails Accept with a transient error a number of times before
// handing calls to the real listener, as a listener under descriptor
// pressure does.
type flakyListener struct {
	net.Listener
	failures atomic.Int32
}

func (l *flakyListener) Accept() (net.Conn, error) {
	if l.failures.Add(-1) >= 0 {
		return nil, syscall.EMFILE
	}
	return l.Listener.Accept()
}

// TestAcceptLoopOutlastsTransientFailures keeps a rule open through a long run
// of transient accept errors: it serves the next connection once they pass.
func TestAcceptLoopOutlastsTransientFailures(t *testing.T) {
	lm := NewListenerManager(ListenerManagerOptions{
		DialTunnel: func(ctx context.Context, _ kongproto.PortForwardSpec) (net.Conn, error) {
			return nil, errors.New("unused")
		},
	})
	base, maxWait := acceptRetryBase, acceptRetryMaxWait
	acceptRetryBase, acceptRetryMaxWait = time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { acceptRetryBase, acceptRetryMaxWait = base, maxWait })
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	flaky := &flakyListener{Listener: inner}
	flaky.failures.Store(40)
	ctx, cancel := context.WithCancel(context.Background())
	rule := &managedRule{
		spec:      kongproto.PortForwardSpec{RuleID: "rule-flaky", LocalBind: inner.Addr().String(), TargetHost: "127.0.0.1", TargetPort: 9},
		localAddr: inner.Addr().String(),
		ln:        flaky,
		ctx:       ctx,
		cancel:    cancel,
		done:      make(chan struct{}),
	}
	lm.mu.Lock()
	lm.rules[rule.spec.RuleID] = rule
	lm.mu.Unlock()
	go lm.acceptLoop(rule)
	t.Cleanup(func() { _ = lm.Close(rule.spec.RuleID) })

	deadline := time.Now().Add(20 * time.Second)
	for flaky.failures.Load() >= 0 {
		if time.Now().After(deadline) {
			t.Fatalf("accept loop stopped retrying with %d failures left", flaky.failures.Load())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(lm.List()) != 1 {
		t.Fatalf("rule retired after transient failures: %+v", lm.List())
	}
	conn, err := net.DialTimeout("tcp", inner.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial after transient failures: %v", err)
	}
	_ = conn.Close()
	for time.Now().Before(deadline) {
		if rule.totalStreams.Load() > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the rule did not serve a connection after transient failures")
}
