//go:build !ios && !android

package kongd

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"kong/internal/devicesvc"
)

const (
	deviceHubTicketTTL     = 10 * time.Minute
	deviceHubCookieName    = "kong_device_hub_ticket"
	mjpegStillFrameDelay   = 100 * time.Millisecond
	mjpegMaxHeaderBytes    = 16 * 1024
	mjpegMaxPartBytes      = 16 * 1024 * 1024
)

var (
	deviceHubAllowedGET = []*regexp.Regexp{
		regexp.MustCompile(`^/api/devices$`),
		regexp.MustCompile(`^/vendor/serve-sim/api$`),
		regexp.MustCompile(`^/vendor/serve-sim/api/screenshot$`),
		regexp.MustCompile(`^/vendor/serve-sim/api/event-log(/events)?$`),
		regexp.MustCompile(`^/vendor/serve-sim/helper/[^/]+/(stream\.mjpeg|stream\.avcc|config|health|ax|foreground)$`),
		regexp.MustCompile(`^/vendor/serve-sim/helper/[^/]+/panel/(1|3)/stream\.avcc$`),
		regexp.MustCompile(`^/vendor/serve-sim/helper/[^/]+/webrtc/(offer|close)$`),
		regexp.MustCompile(`^/vendor/serve-sim/appstate$`),
		regexp.MustCompile(`^/vendor/serve-emu/api$`),
		regexp.MustCompile(`^/vendor/serve-emu/api/(devices|screenshot|stream-mode|stream-settings|accessibility|fold)$`),
		regexp.MustCompile(`^/vendor/serve-emu/health$`),
	}
	deviceHubAllowedMutable = []*regexp.Regexp{
		regexp.MustCompile(`^/vendor/serve-sim/api/screenshot$`),
		regexp.MustCompile(`^/vendor/serve-sim/helper/[^/]+/webrtc/(offer|close)$`),
		regexp.MustCompile(`^/vendor/serve-emu/webrtc/(offer|close)$`),
		regexp.MustCompile(`^/vendor/serve-emu/api/(screenshot|stream-mode|stream-settings|fold)$`),
	}
	deviceHubAllowedWS = []*regexp.Regexp{
		regexp.MustCompile(`^/api/devices/ws$`),
		regexp.MustCompile(`^/vendor/serve-sim/helper/ws$`),
		regexp.MustCompile(`^/vendor/serve-emu/ws$`),
	}
	reMJPEGContentLength = regexp.MustCompile(`(?im)^content-length:\s*(\d+)\s*$`)
)

type deviceHubTicketStore struct {
	mu      sync.Mutex
	tickets map[string]time.Time
}

func newDeviceHubTicketStore() *deviceHubTicketStore {
	return &deviceHubTicketStore{tickets: make(map[string]time.Time)}
}

func (ts *deviceHubTicketStore) issue() devicesvc.HubTicketOutput {
	var buf [24]byte
	_, _ = rand.Read(buf[:])
	tok := hex.EncodeToString(buf[:])
	exp := time.Now().Add(deviceHubTicketTTL)
	ts.mu.Lock()
	now := time.Now()
	for k, v := range ts.tickets {
		if now.After(v) {
			delete(ts.tickets, k)
		}
	}
	ts.tickets[tok] = exp
	ts.mu.Unlock()
	return devicesvc.HubTicketOutput{
		Ticket:      tok,
		ExpiresAtMs: exp.UnixMilli(),
		HubBasePath: devicesvc.HubRoutePrefix,
	}
}

func (ts *deviceHubTicketStore) validate(tok string) bool {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return false
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	exp, ok := ts.tickets[tok]
	if !ok {
		return false
	}
	if time.Now().After(exp) {
		delete(ts.tickets, tok)
		return false
	}
	return true
}

func matchAnyRegexp(patterns []*regexp.Regexp, path string) bool {
	for _, p := range patterns {
		if p.MatchString(path) {
			return true
		}
	}
	return false
}

func (s *Server) handleDeviceHubHTTP(w http.ResponseWriter, r *http.Request) {
	if s.devices == nil || s.deviceTickets == nil {
		http.Error(w, "device service unavailable", http.StatusServiceUnavailable)
		return
	}
	hubPath := strings.TrimPrefix(r.URL.Path, devicesvc.HubRoutePrefix)
	if hubPath == "" {
		hubPath = "/"
	}
	isWS := strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
	readOnly := r.Method == http.MethodGet || r.Method == http.MethodHead

	if isWS {
		if !matchAnyRegexp(deviceHubAllowedWS, hubPath) {
			http.NotFound(w, r)
			return
		}
	} else {
		if !matchAnyRegexp(deviceHubAllowedGET, hubPath) && !matchAnyRegexp(deviceHubAllowedMutable, hubPath) {
			http.NotFound(w, r)
			return
		}
		if readOnly && !matchAnyRegexp(deviceHubAllowedGET, hubPath) {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !readOnly && !matchAnyRegexp(deviceHubAllowedMutable, hubPath) {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
	}

	// Authenticate strictly via device hub ticket (query, header, or scoped cookie).
	ticket := strings.TrimSpace(r.URL.Query().Get("kong_device_ticket"))
	if ticket == "" {
		ticket = strings.TrimSpace(r.Header.Get("X-Kong-Device-Ticket"))
	}
	if ticket == "" {
		if ck, err := r.Cookie(deviceHubCookieName); err == nil {
			ticket = strings.TrimSpace(ck.Value)
		}
	}
	if !s.deviceTickets.validate(ticket) {
		http.Error(w, "device hub ticket required or expired", http.StatusUnauthorized)
		return
	}
	if r.URL.Query().Get("kong_device_ticket") != "" {
		http.SetCookie(w, &http.Cookie{
			Name:     deviceHubCookieName,
			Value:    ticket,
			Path:     devicesvc.HubRoutePrefix + "/",
			HttpOnly: true,
			SameSite: http.SameSiteStrictMode,
		})
	}

	q := r.URL.Query()
	hostID := strings.TrimSpace(q.Get("hostId"))
	q.Del("kong_device_ticket")
	q.Del("hostId")

	ready := s.devices.CurrentReadiness(hostID)
	if ready == nil {
		http.Error(w, "Device hub is not running", http.StatusServiceUnavailable)
		return
	}

	// Intercept screenshot requests so Xcode 26 fallback applies identically to RPC/MCP calls.
	if devID := strings.TrimSpace(q.Get("device")); devID != "" &&
		(hubPath == "/vendor/serve-sim/api/screenshot" || hubPath == "/vendor/serve-emu/api/screenshot") {
		_, pngBytes, _, _, err := s.devices.ScreenshotRaw(r.Context(), devicesvc.ScreenshotInput{
			HostID:   ready.HostID,
			DeviceID: devID,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store, no-transform")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(pngBytes)
		return
	}

	upstreamURL, err := url.Parse(ready.HubOrigin)
	if err != nil {
		http.Error(w, "invalid device hub upstream", http.StatusBadGateway)
		return
	}
	if isWS {
		proxyRawWebSocket(w, r, upstreamURL, hubPath, q.Encode())
		return
	}

	// Stream MJPEG through still-frame repeater so static screens paint immediately in <img>.
	if strings.HasSuffix(hubPath, "/stream.mjpeg") {
		proxyMJPEGWithStillRepeat(w, r, upstreamURL, hubPath, q.Encode())
		return
	}

	rp := &httputil.ReverseProxy{
		FlushInterval: -1,
		Transport: &http.Transport{
			DisableCompression:    true,
			MaxIdleConns:          16,
			IdleConnTimeout:       30 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
		},
		Director: func(req *http.Request) {
			req.URL.Scheme = upstreamURL.Scheme
			req.URL.Host = upstreamURL.Host
			req.Host = upstreamURL.Host
			req.URL.Path = hubPath
			req.URL.RawPath = ""
			req.URL.RawQuery = q.Encode()
			for _, h := range []string{"Cookie", "Authorization", "X-Kong-Device-Ticket", "Accept-Encoding", "X-Forwarded-Proto"} {
				req.Header.Del(h)
			}
			// serve-emu refuses mutations whose Origin differs from the request origin.
			if req.Header.Get("Origin") != "" {
				req.Header.Set("Origin", upstreamURL.Scheme+"://"+upstreamURL.Host)
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Del("Set-Cookie")
			resp.Header.Set("Cache-Control", "no-store, no-transform")
			return nil
		},
	}
	rp.ServeHTTP(w, r)
}

func proxyRawWebSocket(w http.ResponseWriter, r *http.Request, upstreamURL *url.URL, hubPath, rawQuery string) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "websocket hijack unsupported", http.StatusInternalServerError)
		return
	}
	upConn, err := net.DialTimeout("tcp", upstreamURL.Host, 10*time.Second)
	if err != nil {
		http.Error(w, "failed to reach device hub websocket", http.StatusBadGateway)
		return
	}
	clientConn, clientBuf, err := hj.Hijack()
	if err != nil {
		_ = upConn.Close()
		return
	}

	outReq := r.Clone(r.Context())
	outReq.URL.Path = hubPath
	outReq.URL.RawPath = ""
	outReq.URL.RawQuery = rawQuery
	outReq.Host = upstreamURL.Host
	for _, h := range []string{"Cookie", "Authorization", "X-Kong-Device-Ticket", "X-Forwarded-Proto"} {
		outReq.Header.Del(h)
	}
	if outReq.Header.Get("Origin") != "" {
		outReq.Header.Set("Origin", upstreamURL.Scheme+"://"+upstreamURL.Host)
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

func proxyMJPEGWithStillRepeat(w http.ResponseWriter, r *http.Request, upstreamURL *url.URL, hubPath, rawQuery string) {
	target := upstreamURL.Scheme + "://" + upstreamURL.Host + hubPath
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, target, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	client := &http.Client{Transport: &http.Transport{DisableCompression: true}}
	resp, err := client.Do(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	ct := resp.Header.Get("Content-Type")
	if ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Cache-Control", "no-store, no-transform")
	w.WriteHeader(resp.StatusCode)
	flusher, _ := w.(http.Flusher)

	if !strings.HasPrefix(strings.ToLower(ct), "multipart/x-mixed-replace") {
		_, _ = io.Copy(w, resp.Body)
		return
	}

	// Read parts asynchronously so we can re-emit the last frame after 100ms of silence.
	type partMsg struct {
		data []byte
		err  error
	}
	ch := make(chan partMsg, 4)
	go func() {
		defer close(ch)
		br := bufio.NewReaderSize(resp.Body, 64*1024)
		for {
			part, pErr := readOneMJPEGPart(br)
			if len(part) > 0 {
				ch <- partMsg{data: part}
			}
			if pErr != nil {
				ch <- partMsg{err: pErr}
				return
			}
		}
	}()

	var lastPart []byte
	var timer *time.Timer
	var timerC <-chan time.Time
	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer = nil
			timerC = nil
		}
	}
	defer stopTimer()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-timerC:
			timer = nil
			timerC = nil
			if len(lastPart) > 0 {
				if _, wErr := w.Write(lastPart); wErr != nil {
					return
				}
				if flusher != nil {
					flusher.Flush()
				}
				lastPart = nil
			}
		case msg, ok := <-ch:
			stopTimer()
			if !ok {
				return
			}
			if len(msg.data) > 0 {
				if _, wErr := w.Write(msg.data); wErr != nil {
					return
				}
				if flusher != nil {
					flusher.Flush()
				}
				lastPart = msg.data
				timer = time.NewTimer(mjpegStillFrameDelay)
				timerC = timer.C
			}
			if msg.err != nil {
				return
			}
		}
	}
}

func readOneMJPEGPart(br *bufio.Reader) ([]byte, error) {
	var headerBuf bytes.Buffer
	for headerBuf.Len() <= mjpegMaxHeaderBytes {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			headerBuf.Write(line)
			if bytes.HasSuffix(headerBuf.Bytes(), []byte("\r\n\r\n")) {
				break
			}
		}
		if err != nil {
			return headerBuf.Bytes(), err
		}
	}
	headerBytes := headerBuf.Bytes()
	m := reMJPEGContentLength.FindSubmatch(headerBytes)
	if len(m) != 2 {
		// Unknown framing: pass chunk directly.
		rest := make([]byte, 32*1024)
		n, err := br.Read(rest)
		return append(headerBytes, rest[:n]...), err
	}
	length, err := strconv.Atoi(string(m[1]))
	if err != nil || length < 0 || length > mjpegMaxPartBytes {
		return headerBytes, nil
	}
	body := make([]byte, length+2) // body + trailing CRLF
	if _, err := io.ReadFull(br, body); err != nil {
		return append(headerBytes, body...), err
	}
	out := make([]byte, 0, len(headerBytes)+len(body))
	out = append(out, headerBytes...)
	out = append(out, body...)
	return out, nil
}
