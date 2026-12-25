package nodebridge

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// Files reads the files of other computers for players and web views, and may
// keep them on this device's disk. Every reader of the network is given what
// road makes of it, which measures the line.
type Files interface {
	ReadFile(ctx context.Context, ask kongrpc.FileAsk, dst io.Writer, road func(io.Writer) io.Writer) (kongrpc.FileSent, error)
	// ReadVideoPiece reads a piece of a video's lighter version.
	ReadVideoPiece(ctx context.Context, node, path, part string, dst io.Writer, road func(io.Writer) io.Writer) error
}

// mediaProxyInstance is the local address that players of this device read the
// files of other computers from: /m/<token>/<name>?node_id&path for a file as
// it is, and /l/<token>/<node>/<path>/<part> for the lighter version of a
// video, whose playlists name their pieces relative to themselves.
type mediaProxyInstance struct {
	ln        net.Listener
	srv       *http.Server
	addr      string
	token     string
	transport kongrpc.ClientTransportCache
	files     Files
	seen      seenVersions
}

// MediaStreamURL returns an on-demand local HTTP Range URL for streaming a
// media file stored on any node in the mesh through the single Gateway connection.
func (b *Bridge) MediaStreamURL(gateway GatewayProvider, files Files, nodeID, remotePath string) string {
	pth := strings.TrimSpace(remotePath)
	media := b.mediaProxy(gateway, files, pth)
	if media == nil {
		return ""
	}
	baseName := filepath.Base(pth)
	if baseName == "" || baseName == "." || baseName == "/" {
		baseName = "media.bin"
	}
	q := url.Values{}
	if norm := normalizeNodeTarget(nodeID); norm != "" {
		q.Set("node_id", norm)
	}
	q.Set("path", pth)
	return "http://" + media.addr + "/m/" + media.token + "/" + url.PathEscape(baseName) + "?" + q.Encode()
}

// LightVideoURL returns the local address of the lighter version of a video
// (kongproto.FSVideoPath).
func (b *Bridge) LightVideoURL(gateway GatewayProvider, files Files, nodeID, remotePath string) string {
	pth := strings.TrimSpace(remotePath)
	media := b.mediaProxy(gateway, files, pth)
	if media == nil {
		return ""
	}
	name := base64.RawURLEncoding.EncodeToString
	return "http://" + media.addr + "/l/" + media.token + "/n" + name([]byte(normalizeNodeTarget(nodeID))) + "/" +
		name([]byte(pth)) + "/" + kongproto.VideoMasterPart
}

func (b *Bridge) mediaProxy(gateway GatewayProvider, files Files, pth string) *mediaProxyInstance {
	if pth == "" || gateway == nil || gateway() == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.media != nil {
		return b.media
	}
	var rawTok [24]byte
	if _, err := rand.Read(rawTok[:]); err != nil {
		return nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil
	}
	media := &mediaProxyInstance{ln: ln, addr: ln.Addr().String(), token: hex.EncodeToString(rawTok[:]), files: files}
	mux := http.NewServeMux()
	mux.HandleFunc("/m/"+media.token+"/", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		pth := strings.TrimSpace(q.Get("path"))
		if pth == "" {
			http.Error(w, "path is required", http.StatusBadRequest)
			return
		}
		b.serveMedia(media, gateway, w, r, normalizeNodeTarget(q.Get("node_id")), pth)
	})
	mux.HandleFunc("/l/"+media.token+"/{node}/{path}/{part}", func(w http.ResponseWriter, r *http.Request) {
		node, nodeErr := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(r.PathValue("node"), "n"))
		pth, pathErr := base64.RawURLEncoding.DecodeString(r.PathValue("path"))
		if nodeErr != nil || pathErr != nil {
			http.NotFound(w, r)
			return
		}
		b.serveLight(media, gateway, w, r, normalizeNodeTarget(string(node)), string(pth), r.PathValue("part"))
	})
	media.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	b.media = media
	go func() { _ = media.srv.Serve(ln) }()
	return media
}

func (b *Bridge) serveMedia(media *mediaProxyInstance, gateway GatewayProvider, w http.ResponseWriter, r *http.Request, node, pth string) {
	road := func(dst io.Writer) io.Writer {
		return &meteredWriter{to: dst, meter: &b.lines, node: node, last: time.Now()}
	}
	seen := &media.seen
	reached := func(at int64) { b.lines.reached(node, pth, at) }
	answered, err := serveFile(w, r, kongrpc.FileAsk{Node: node, Path: pth}, seen, reached, func(ask kongrpc.FileAsk, dst io.Writer) (kongrpc.FileSent, error) {
		return media.files.ReadFile(r.Context(), ask, dst, road)
	})
	switch {
	case err != nil:
		// A player must not take a part for the whole.
		panic(http.ErrAbortHandler)
	case !answered:
		b.forwardMedia(media, gateway(), w, r, node, pth, "")
	}
}

func (b *Bridge) serveLight(media *mediaProxyInstance, gateway GatewayProvider, w http.ResponseWriter, r *http.Request, node, pth, part string) {
	if !strings.HasSuffix(part, kongproto.VideoPieceExt) || r.Method != http.MethodGet || r.Header.Get("Range") != "" {
		b.forwardMedia(media, gateway(), w, r, node, pth, part)
		return
	}
	out := &lateHeader{w: w, contentType: "video/mp2t"}
	err := media.files.ReadVideoPiece(r.Context(), node, pth, part, out, func(dst io.Writer) io.Writer {
		return &meteredWriter{to: dst, meter: &b.lines, node: node, last: time.Now()}
	})
	switch {
	case err == nil:
	case out.begun:
		panic(http.ErrAbortHandler)
	default:
		refuse(w, err)
	}
}

// lateHeader starts its reply with the first bytes, so that a failure before
// them can still say so.
type lateHeader struct {
	w           http.ResponseWriter
	contentType string
	begun       bool
}

func (l *lateHeader) Write(p []byte) (int, error) {
	if !l.begun {
		l.begun = true
		l.w.Header().Set("Content-Type", l.contentType)
	}
	return l.w.Write(p)
}

// forwardMedia sends a player's request on to the computer that has the file,
// and measures how fast the answer comes. part names a part of the lighter
// version, "" the file itself.
func (b *Bridge) forwardMedia(media *mediaProxyInstance, cli *kongrpc.Client, w http.ResponseWriter, r *http.Request, nodeID, pth, part string) {
	if cli == nil {
		http.Error(w, "gateway disconnected", http.StatusBadGateway)
		return
	}
	route, q := "/api/fs/download", url.Values{"path": {pth}}
	if part != "" {
		route = kongproto.FSVideoPath
		q.Set("part", part)
		if part == kongproto.VideoMasterPart {
			q.Set("line", strconv.Itoa(b.lines.progress(nodeID, pth).Bps))
		}
	}
	rp := &httputil.ReverseProxy{
		Transport: media.transport.Get(cli, 8, 0),
		Director: func(req *http.Request) {
			req.URL.Scheme = "http"
			req.URL.Host = "localhost"
			req.Host = "localhost"
			req.URL.Path = upstreamPathForClient(cli, nodeID, route)
			req.URL.RawPath = ""
			req.URL.RawQuery = q.Encode()
			cli.PrepareNodeHTTPRequest(req)
		},
		ModifyResponse: func(resp *http.Response) error {
			from := int64(0)
			if rest, ok := strings.CutPrefix(resp.Header.Get("Content-Range"), "bytes "); ok {
				start, _, _ := strings.Cut(rest, "-")
				from, _ = strconv.ParseInt(start, 10, 64)
			}
			resp.Body = &meteredBody{ReadCloser: resp.Body, meter: &b.lines, node: nodeID, path: pth, at: from, whole: part == ""}
			return nil
		},
	}
	rp.ServeHTTP(w, r)
}

// MediaProgress is how a player's file arrives.
type MediaProgress struct {
	// Bps is what the line from the file's computer carries, in bits per
	// second: 0 while too little came to tell.
	Bps int
	// Loaded is up to which byte of the file the player has read.
	Loaded int64
}

// MediaProgress tells how a file of another computer arrives, as measured by
// the players that read from there lately.
func (b *Bridge) MediaProgress(nodeID, remotePath string) MediaProgress {
	return b.lines.progress(normalizeNodeTarget(nodeID), strings.TrimSpace(remotePath))
}

const (
	// A line is known once it was waited on for lineKnownAfter, or carried
	// lineKnownBytes.
	lineKnownAfter = time.Second
	lineKnownBytes = 1 << 20
	// lineMemory is how much waiting the measure looks back on.
	lineMemory = 4 * time.Second
	// lineStale is when what a line carried says nothing about it any more.
	lineStale = 10 * time.Minute
)

// lineMeter measures what the line from each computer carries. Only the time
// spent waiting for it counts: a player that has enough stops reading, and
// that says nothing about the line.
type lineMeter struct {
	mu     sync.Mutex
	lines  map[string]*lineSpeed
	path   string // the file read last, of node
	node   string
	loaded int64
}

type lineSpeed struct {
	waited time.Duration
	bytes  int64
	last   time.Time
}

// add counts n bytes that came at now after waiting for them. A player often
// waits for two replies at once, which is the same time spent.
func (m *lineMeter) add(node string, now time.Time, waited time.Duration, n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.lines[node]
	if l == nil || now.Sub(l.last) > lineStale {
		if m.lines == nil {
			m.lines = map[string]*lineSpeed{}
		}
		l = &lineSpeed{}
		m.lines[node] = l
	}
	if !l.last.IsZero() {
		waited = max(min(waited, now.Sub(l.last)), 0)
	}
	l.last = now
	l.waited += waited
	l.bytes += int64(n)
	for l.waited > lineMemory {
		l.waited, l.bytes = l.waited/2, l.bytes/2
	}
}

func (m *lineMeter) reached(node, path string, at int64) {
	m.mu.Lock()
	m.node, m.path, m.loaded = node, path, at
	m.mu.Unlock()
}

func (m *lineMeter) progress(node, path string) MediaProgress {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out MediaProgress
	if m.node == node && m.path == path {
		out.Loaded = m.loaded
	}
	l := m.lines[node]
	if l == nil || time.Since(l.last) > lineStale || l.waited < lineKnownAfter && l.bytes < lineKnownBytes {
		return out
	}
	out.Bps = int(float64(l.bytes) * 8 / max(l.waited, time.Millisecond).Seconds())
	return out
}

// meteredBody is a reply on its way to a player.
type meteredBody struct {
	io.ReadCloser
	meter      *lineMeter
	node, path string
	at         int64
	whole      bool // the file itself, not a part of its lighter version
}

func (b *meteredBody) Read(p []byte) (int, error) {
	start := time.Now()
	n, err := b.ReadCloser.Read(p)
	now := time.Now()
	b.meter.add(b.node, now, now.Sub(start), n)
	if b.at += int64(n); b.whole && n > 0 {
		b.meter.reached(b.node, b.path, b.at)
	}
	return n, err
}

// meteredWriter measures the line that what it is given came over: the time
// between two writes went into waiting for it.
type meteredWriter struct {
	to    io.Writer
	meter *lineMeter
	node  string
	last  time.Time
}

func (m *meteredWriter) Write(p []byte) (int, error) {
	now := time.Now()
	m.meter.add(m.node, now, now.Sub(m.last), len(p))
	n, err := m.to.Write(p)
	m.last = time.Now()
	return n, err
}
