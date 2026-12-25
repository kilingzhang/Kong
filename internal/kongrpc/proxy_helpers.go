package kongrpc

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// PageReplyBudget is how long a page or a local program on another computer may
// take until its reply starts: as long as a browser waits. A development server
// can take minutes for its first page.
const PageReplyBudget = 5 * time.Minute

// ClientTransportCache caches a single keep-alive *http.Transport bound to the
// current *Client, closing idle connections whenever the client swaps or closes.
type ClientTransportCache struct {
	mu  sync.Mutex
	cli *Client
	tr  *http.Transport
}

// Get returns a cached *http.Transport dialing through cli.DialRaw, creating
// a fresh transport if cli changed.
func (c *ClientTransportCache) Get(cli *Client, maxIdle, maxConns int) *http.Transport {
	c.mu.Lock()
	if c.tr != nil && c.cli == cli {
		tr := c.tr
		c.mu.Unlock()
		return tr
	}
	old := c.tr
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return cli.DialRaw(ctx)
		},
		MaxIdleConns:          maxIdle,
		MaxIdleConnsPerHost:   maxIdle,
		MaxConnsPerHost:       maxConns,
		IdleConnTimeout:       30 * time.Second,
		ResponseHeaderTimeout: PageReplyBudget,
		DisableCompression:    true,
	}
	c.cli = cli
	c.tr = tr
	c.mu.Unlock()
	if old != nil {
		old.CloseIdleConnections()
	}
	return tr
}

// Close releases any cached idle connections.
func (c *ClientTransportCache) Close() {
	c.mu.Lock()
	tr := c.tr
	c.tr = nil
	c.cli = nil
	c.mu.Unlock()
	if tr != nil {
		tr.CloseIdleConnections()
	}
}

// RawWebSocketProxyOptions configures ProxyRawWebSocket for hijacked HTTP->WS tunneling.
type RawWebSocketProxyOptions struct {
	Dial           func(context.Context) (net.Conn, error)
	DialTimeout    time.Duration
	DialErrMsg     string
	UpstreamHost   string
	UpstreamPath   string
	RawQuery       string
	PrepareHeaders func(http.Header)
	// RelayHandshake reads the upstream HTTP 101/error response before hijacking the client.
	RelayHandshake bool
	// OnHandshakeResponse runs with the upstream HTTP status code when RelayHandshake is set.
	OnHandshakeResponse func(statusCode int)
}

// ProxyRawWebSocket hijacks an incoming HTTP WebSocket upgrade request and pipes
// full-duplex bytes between the client and the upstream connection.
func ProxyRawWebSocket(w http.ResponseWriter, r *http.Request, opts RawWebSocketProxyOptions) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "websocket hijack unsupported", http.StatusInternalServerError)
		return
	}
	timeout := opts.DialTimeout
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	dCtx, cancel := context.WithTimeout(r.Context(), timeout)
	upConn, err := opts.Dial(dCtx)
	cancel()
	if err != nil {
		msg := opts.DialErrMsg
		if msg == "" {
			msg = "upstream websocket dial failed"
		}
		http.Error(w, msg, http.StatusBadGateway)
		return
	}

	if opts.RelayHandshake {
		defer upConn.Close()
		reqTarget := opts.UpstreamPath
		if opts.RawQuery != "" {
			reqTarget += "?" + opts.RawQuery
		}
		outHdr := r.Header.Clone()
		if opts.PrepareHeaders != nil {
			opts.PrepareHeaders(outHdr)
		}
		var reqBuf strings.Builder
		reqBuf.WriteString("GET " + reqTarget + " HTTP/1.1\r\n")
		host := opts.UpstreamHost
		if host == "" {
			host = "localhost"
		}
		reqBuf.WriteString("Host: " + host + "\r\n")
		for k, vals := range outHdr {
			if strings.EqualFold(k, "Host") {
				continue
			}
			for _, v := range vals {
				reqBuf.WriteString(k + ": " + v + "\r\n")
			}
		}
		reqBuf.WriteString("\r\n")
		if _, err := io.WriteString(upConn, reqBuf.String()); err != nil {
			http.Error(w, "upstream handshake write failed", http.StatusBadGateway)
			return
		}

		upReader := bufio.NewReader(upConn)
		resp, err := http.ReadResponse(upReader, r)
		if err != nil {
			http.Error(w, "upstream handshake read failed", http.StatusBadGateway)
			return
		}
		if opts.OnHandshakeResponse != nil {
			opts.OnHandshakeResponse(resp.StatusCode)
		}
		if resp.StatusCode != http.StatusSwitchingProtocols {
			for k, vals := range resp.Header {
				for _, v := range vals {
					w.Header().Add(k, v)
				}
			}
			w.WriteHeader(resp.StatusCode)
			if resp.Body != nil {
				_, _ = io.Copy(w, resp.Body)
				_ = resp.Body.Close()
			}
			return
		}

		clientConn, clientRW, err := hj.Hijack()
		if err != nil {
			return
		}
		defer clientConn.Close()

		var respBuf strings.Builder
		respBuf.WriteString(fmt.Sprintf("HTTP/%d.%d %s\r\n", resp.ProtoMajor, resp.ProtoMinor, resp.Status))
		for k, vals := range resp.Header {
			for _, v := range vals {
				respBuf.WriteString(k + ": " + v + "\r\n")
			}
		}
		respBuf.WriteString("\r\n")
		if _, err := io.WriteString(clientConn, respBuf.String()); err != nil {
			return
		}

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = io.Copy(clientConn, upReader)
			if tc, ok := clientConn.(*net.TCPConn); ok {
				_ = tc.CloseWrite()
			}
		}()
		go func() {
			defer wg.Done()
			if clientRW != nil && clientRW.Reader.Buffered() > 0 {
				_, _ = io.CopyN(upConn, clientRW.Reader, int64(clientRW.Reader.Buffered()))
			}
			_, _ = io.Copy(upConn, clientConn)
			if tc, ok := upConn.(*net.TCPConn); ok {
				_ = tc.CloseWrite()
			}
		}()
		wg.Wait()
		return
	}

	clientConn, clientBuf, err := hj.Hijack()
	if err != nil {
		_ = upConn.Close()
		return
	}
	outReq := r.Clone(r.Context())
	outReq.URL.Path = opts.UpstreamPath
	outReq.URL.RawPath = ""
	outReq.URL.RawQuery = opts.RawQuery
	if opts.UpstreamHost != "" {
		outReq.Host = opts.UpstreamHost
	}
	if opts.PrepareHeaders != nil {
		opts.PrepareHeaders(outReq.Header)
	}
	if err := outReq.Write(upConn); err != nil {
		_ = upConn.Close()
		_ = clientConn.Close()
		return
	}
	if clientBuf != nil && clientBuf.Reader.Buffered() > 0 {
		buf := make([]byte, clientBuf.Reader.Buffered())
		if n, _ := clientBuf.Read(buf); n > 0 {
			_, _ = upConn.Write(buf[:n])
		}
	}

	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upConn, clientConn)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(clientConn, upConn)
		done <- struct{}{}
	}()
	<-done
	_ = upConn.Close()
	_ = clientConn.Close()
}
