//go:build !ios && !android

package kongd

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	HeaderLoginUser      = "X-Kong-Login-User"
	HeaderLoginDisplay   = "X-Kong-Login-Display"
	HeaderLoginTimestamp = "X-Kong-Login-Timestamp"
	HeaderLoginSignature = "X-Kong-Login-Signature"

	EnvLoginServerSecret = "KONG_LOGIN_SERVER_SECRET"
	loginServerMaxSkew   = 60 * time.Second
)

func computeLoginServerMAC(secret, method, host, requestURI, user, display, ts string) []byte {
	mac := hmac.New(sha256.New, []byte(secret))
	payload := strings.Join([]string{
		strings.ToUpper(strings.TrimSpace(method)),
		strings.TrimSpace(host),
		requestURI,
		user,
		display,
		ts,
	}, "\n")
	_, _ = mac.Write([]byte(payload))
	return mac.Sum(nil)
}

// SignLoginServerHeaders attaches authenticated login-server identity headers
// (and an HMAC-SHA256 signature when secret is non-empty) to an upstream request.
func SignLoginServerHeaders(h http.Header, method, host, requestURI, user, display, secret string, now time.Time) {
	h.Del(HeaderLoginUser)
	h.Del(HeaderLoginDisplay)
	h.Del(HeaderLoginTimestamp)
	h.Del(HeaderLoginSignature)

	user = strings.TrimSpace(user)
	display = strings.TrimSpace(display)
	ts := strconv.FormatInt(now.UTC().Unix(), 10)

	h.Set(HeaderLoginUser, user)
	if display != "" {
		h.Set(HeaderLoginDisplay, display)
	}
	h.Set(HeaderLoginTimestamp, ts)
	if strings.TrimSpace(secret) != "" {
		sig := hex.EncodeToString(computeLoginServerMAC(secret, method, host, requestURI, user, display, ts))
		h.Set(HeaderLoginSignature, sig)
	}
}

// VerifyLoginServerRequest validates a request arriving on a `login-server://` listener.
// On Unix sockets (`login-server-unix`), the peer must be same-UID; if secret is non-empty, HMAC is also verified.
// On TCP (`login-server-tcp`), a non-empty secret and valid HMAC-SHA256 signature within +-60s are mandatory.
func VerifyLoginServerRequest(r *http.Request, connPeer Principal, transport, secret string, now time.Time) (Principal, error) {
	isUnix := transport == "login-server-unix"
	if isUnix {
		if connPeer.Kind != "peer" || connPeer.UID == nil || *connPeer.UID != os.Getuid() {
			return Principal{}, errors.New("login-server unix listener requires a same-user peer.")
		}
	} else if strings.TrimSpace(secret) == "" {
		return Principal{}, errors.New("login-server tcp listener requires a shared HMAC secret.")
	}

	user := strings.TrimSpace(r.Header.Get(HeaderLoginUser))
	display := strings.TrimSpace(r.Header.Get(HeaderLoginDisplay))
	tsRaw := strings.TrimSpace(r.Header.Get(HeaderLoginTimestamp))
	sigHex := strings.TrimSpace(r.Header.Get(HeaderLoginSignature))

	if user == "" {
		return Principal{}, errors.New("missing authenticated login user")
	}

	if strings.TrimSpace(secret) != "" || tsRaw != "" {
		tsUnix, err := strconv.ParseInt(tsRaw, 10, 64)
		if err != nil {
			return Principal{}, errors.New("invalid login-server timestamp")
		}
		reqTime := time.Unix(tsUnix, 0)
		skew := now.Sub(reqTime)
		if skew < -loginServerMaxSkew || skew > loginServerMaxSkew {
			return Principal{}, errors.New("login-server signature expired")
		}
	}

	if strings.TrimSpace(secret) != "" {
		gotSig, err := hex.DecodeString(sigHex)
		if err != nil || len(gotSig) != sha256.Size {
			return Principal{}, errors.New("invalid login-server signature")
		}
		wantSig := computeLoginServerMAC(secret, r.Method, r.Host, r.URL.RequestURI(), user, display, tsRaw)
		if subtle.ConstantTimeCompare(gotSig, wantSig) != 1 {
			return Principal{}, errors.New("login-server signature verification failed")
		}
	}

	if display == "" {
		display = user
	}
	return Principal{
		Kind:       "login_server",
		Admission:  AdmissionLoginServer,
		Transport:  "login-server",
		Path:       "login-server",
		Display:    display,
		RemoteAddr: r.RemoteAddr,
		LoginUser:  user,
	}, nil
}

// LoginServerGatewayOptions configures the `kong login-server` reverse proxy gateway.
type LoginServerGatewayOptions struct {
	// UpstreamEndpoint is the kongd login-server endpoint (`unix:///path/to.sock` or `tcp://127.0.0.1:port`).
	UpstreamEndpoint string
	// Secret is the shared HMAC-SHA256 key when signing upstream requests.
	Secret string
	// Authenticate optionally validates incoming requests directly (used by tests or custom embedders).
	Authenticate func(r *http.Request) (user, display string, ok bool)
	// StaticTokens maps bearer/cookie tokens to login usernames (`token -> user`).
	StaticTokens map[string]string
	// TrustedUserHeader reads an upstream SSO proxy's authenticated user header (e.g. `X-Forwarded-Email`).
	TrustedUserHeader string
	// TrustedDisplayHeader optionally reads a display name header (e.g. `X-Forwarded-Preferred-Username`).
	TrustedDisplayHeader string
}

// NewLoginServerGateway builds an HTTP & WebSocket reverse proxy that authenticates
// callers, strips spoofable headers, signs `X-Kong-Login-*` headers, and forwards
// both HTTP and upgraded WebSocket streams to a `kongd` `login-server://` listener.
func NewLoginServerGateway(opts LoginServerGatewayOptions) (http.Handler, error) {
	dialUpstream, upstreamHost, err := parseLoginServerUpstream(opts.UpstreamEndpoint)
	if err != nil {
		return nil, err
	}

	authRequest := func(r *http.Request) (string, string, bool) {
		if opts.Authenticate != nil {
			return opts.Authenticate(r)
		}
		if len(opts.StaticTokens) > 0 {
			tok, _ := extractBearerOrSessionCookie(r)
			if tok != "" {
				for candidateTok, user := range opts.StaticTokens {
					if subtle.ConstantTimeCompare([]byte(tok), []byte(candidateTok)) == 1 && strings.TrimSpace(user) != "" {
						return strings.TrimSpace(user), strings.TrimSpace(user), true
					}
				}
			}
		}
		if hdr := strings.TrimSpace(opts.TrustedUserHeader); hdr != "" {
			if u := strings.TrimSpace(r.Header.Get(hdr)); u != "" {
				disp := u
				if dh := strings.TrimSpace(opts.TrustedDisplayHeader); dh != "" {
					if d := strings.TrimSpace(r.Header.Get(dh)); d != "" {
						disp = d
					}
				}
				return u, disp, true
			}
		}
		return "", "", false
	}

	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialUpstream(ctx)
		},
		MaxIdleConns:    32,
		IdleConnTimeout: 60 * time.Second,
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, display, ok := authRequest(r)
		if !ok || strings.TrimSpace(user) == "" {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}

		isWSUpgrade := headerContainsToken(r.Header, "Connection", "upgrade") &&
			strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket")
		if isWSUpgrade {
			proxyLoginServerUpgrade(w, r, dialUpstream, upstreamHost, user, display, opts.Secret)
			return
		}

		outReq := r.Clone(r.Context())
		outReq.RequestURI = ""
		outReq.URL.Scheme = "http"
		outReq.URL.Host = upstreamHost
		if outReq.Host == "" {
			outReq.Host = upstreamHost
		}
		SignLoginServerHeaders(outReq.Header, outReq.Method, outReq.Host, r.URL.RequestURI(), user, display, opts.Secret, time.Now())

		resp, err := transport.RoundTrip(outReq)
		if err != nil {
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()

		for k, vals := range resp.Header {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}), nil
}

func parseLoginServerUpstream(raw string) (func(context.Context) (net.Conn, error), string, error) {
	ep := strings.TrimSpace(raw)
	if ep == "" {
		return nil, "", errors.New("upstream endpoint is required")
	}
	ep = strings.TrimPrefix(ep, "login-server://")
	switch {
	case strings.HasPrefix(ep, "unix://"):
		sockPath, err := ParseUnixEndpoint(ep)
		if err != nil {
			return nil, "", err
		}
		return func(ctx context.Context) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", sockPath)
		}, "localhost", nil
	case strings.HasPrefix(ep, "unix/"):
		sockPath := "/" + strings.TrimLeft(strings.TrimPrefix(ep, "unix/"), "/")
		return func(ctx context.Context) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", sockPath)
		}, "localhost", nil
	case strings.HasPrefix(ep, "/"):
		return func(ctx context.Context) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", ep)
		}, "localhost", nil
	default:
		addr := strings.TrimPrefix(ep, "tcp://")
		addr = strings.TrimPrefix(addr, "http://")
		if _, _, err := net.SplitHostPort(addr); err != nil {
			return nil, "", fmt.Errorf("invalid upstream address %q: %w", raw, err)
		}
		return func(ctx context.Context) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", addr)
		}, addr, nil
	}
}

func proxyLoginServerUpgrade(w http.ResponseWriter, r *http.Request, dialUpstream func(context.Context) (net.Conn, error), upstreamHost, user, display, secret string) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "websocket hijack unsupported", http.StatusInternalServerError)
		return
	}
	upConn, err := dialUpstream(r.Context())
	if err != nil {
		http.Error(w, "upstream unavailable", http.StatusBadGateway)
		return
	}

	outReq := r.Clone(r.Context())
	outReq.RequestURI = ""
	if outReq.Host == "" {
		outReq.Host = upstreamHost
	}
	SignLoginServerHeaders(outReq.Header, outReq.Method, outReq.Host, r.URL.RequestURI(), user, display, secret, time.Now())

	if err := outReq.Write(upConn); err != nil {
		_ = upConn.Close()
		http.Error(w, "upstream write failed", http.StatusBadGateway)
		return
	}

	upReader := bufio.NewReader(upConn)
	resp, err := http.ReadResponse(upReader, outReq)
	if err != nil {
		_ = upConn.Close()
		http.Error(w, "upstream handshake failed", http.StatusBadGateway)
		return
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		defer resp.Body.Close()
		defer upConn.Close()
		for k, vals := range resp.Header {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
		return
	}

	downConn, downBuf, err := hj.Hijack()
	if err != nil {
		_ = upConn.Close()
		return
	}
	defer downConn.Close()
	defer upConn.Close()

	// Forward the 101 Switching Protocols response headers to downstream client.
	var hdrBuf strings.Builder
	fmt.Fprintf(&hdrBuf, "HTTP/1.1 101 Switching Protocols\r\n")
	_ = resp.Header.Write(&hdrBuf)
	hdrBuf.WriteString("\r\n")
	if _, err := downConn.Write([]byte(hdrBuf.String())); err != nil {
		return
	}
	// Flush any buffered bytes read ahead from upstream or downstream.
	if upReader.Buffered() > 0 {
		peek, _ := upReader.Peek(upReader.Buffered())
		if len(peek) > 0 {
			_, _ = downConn.Write(peek)
			_, _ = upReader.Discard(len(peek))
		}
	}
	if downBuf != nil && downBuf.Reader.Buffered() > 0 {
		peek, _ := downBuf.Reader.Peek(downBuf.Reader.Buffered())
		if len(peek) > 0 {
			_, _ = upConn.Write(peek)
			_, _ = downBuf.Reader.Discard(len(peek))
		}
	}

	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upConn, downConn)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(downConn, upConn)
		done <- struct{}{}
	}()
	<-done
}
