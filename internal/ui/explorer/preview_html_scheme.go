package explorer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/protocol"

	"kong/internal/client/previewfs"
)

// htmlPreviewScheme serves local and remote HTML files along with their
// relative assets (CSS, scripts, ES modules, fetch data, images) to a local
// WebView. Using a custom URL scheme gives both local and remote previews a
// proper isolated origin rooted at the workspace (so ../ and fetch() work),
// bypasses WebRoute's localhost content rules and proxy, and preserves
// Untrusted security.
const htmlPreviewScheme = "kong-file"

type htmlPreviewFileProxy func(ctx context.Context, w http.ResponseWriter, r *http.Request, serverID, filePath string) error

type htmlPreviewRegistry struct {
	mu     sync.RWMutex
	mounts map[string]*htmlPreviewMount
}

func newHTMLPreviewRegistry() *htmlPreviewRegistry {
	return &htmlPreviewRegistry{mounts: make(map[string]*htmlPreviewMount)}
}

var defaultHTMLPreviewRegistry = newHTMLPreviewRegistry()

func init() {
	_ = protocol.HandleFunc(htmlPreviewScheme, defaultHTMLPreviewRegistry.ServeHTTP)
}

// htmlPreviewMount serves files under rootDir (from local disk or serverID)
// to one bound WebView page at kong-file://<token>/<relative-path>.
type htmlPreviewMount struct {
	registry *htmlPreviewRegistry
	token    string
	serverID string
	local    bool
	rootDir  string
	entryRel string
	entryURL string
	caller   any
	proxy    htmlPreviewFileProxy
}

// Mount registers a new isolated origin for an HTML file and returns its mount
// handle. Close must be called when the WebView or preview is released.
func (r *htmlPreviewRegistry) Mount(serverID string, local bool, rootDir, entryRel string, caller any, proxy htmlPreviewFileProxy) *htmlPreviewMount {
	if r == nil || strings.TrimSpace(rootDir) == "" || strings.TrimSpace(entryRel) == "" || proxy == nil {
		return nil
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil
	}
	token := hex.EncodeToString(raw[:])
	u := url.URL{
		Scheme: htmlPreviewScheme,
		Host:   token,
		Path:   "/" + strings.TrimPrefix(entryRel, "/"),
	}
	m := &htmlPreviewMount{
		registry: r,
		token:    token,
		serverID: serverID,
		local:    local,
		rootDir:  rootDir,
		entryRel: entryRel,
		entryURL: u.String(),
		caller:   caller,
		proxy:    proxy,
	}
	r.mu.Lock()
	r.mounts[token] = m
	r.mu.Unlock()
	return m
}

func (r *htmlPreviewRegistry) remove(token string) {
	if r == nil || token == "" {
		return
	}
	r.mu.Lock()
	delete(r.mounts, token)
	r.mu.Unlock()
}

func (r *htmlPreviewRegistry) lookup(token string) *htmlPreviewMount {
	if r == nil || token == "" {
		return nil
	}
	r.mu.RLock()
	m := r.mounts[token]
	r.mu.RUnlock()
	return m
}

// ServeHTTP handles kong-file:// scheme requests.
func (r *htmlPreviewRegistry) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	var caller any
	if page := mygo.CallerPage(req.Context()); page != nil {
		caller = page
	}
	r.serve(w, req, caller)
}

func (r *htmlPreviewRegistry) serve(w http.ResponseWriter, req *http.Request, caller any) {
	if req == nil || req.URL == nil {
		http.NotFound(w, req)
		return
	}
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	m := r.lookup(strings.ToLower(req.URL.Host))
	if m == nil || caller == nil || m.caller != caller {
		http.NotFound(w, req)
		return
	}
	if serveAssetViewer(w, req) {
		return
	}
	targetPath, ok := m.ResolveURLPath(req.URL.Path)
	if !ok {
		http.NotFound(w, req)
		return
	}

	// Strip conditional cache headers so reloads always fetch updated CSS/JS/HTML.
	fwdReq := req.Clone(req.Context())
	fwdReq.Header.Del("If-None-Match")
	fwdReq.Header.Del("If-Modified-Since")

	rw := &htmlPreviewResponseWriter{
		ResponseWriter: w,
		filePath:       targetPath,
	}
	_ = m.proxy(req.Context(), rw, fwdReq, m.serverID, targetPath)
}

// serveLocalHTMLFile serves a regular file from this machine's disk for local
// HTML previews mounted on kong-file://.
func serveLocalHTMLFile(_ context.Context, w http.ResponseWriter, r *http.Request, _, localPath string) error {
	clean := filepath.Clean(localPath)
	f, err := os.Open(clean)
	if err != nil {
		if os.IsNotExist(err) {
			http.NotFound(w, r)
			return err
		}
		http.Error(w, err.Error(), http.StatusForbidden)
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return err
	}
	if ct := webAssetContentType(clean); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	http.ServeContent(w, r, st.Name(), st.ModTime(), f)
	return nil
}

// URL returns the kong-file:// URL of the mounted entry HTML document.
func (m *htmlPreviewMount) URL() string {
	if m == nil {
		return ""
	}
	return m.entryURL
}

// Close removes the mount from its registry so it stops serving files.
func (m *htmlPreviewMount) Close() {
	if m == nil || m.registry == nil {
		return
	}
	m.registry.remove(m.token)
}

// Matches reports whether m already serves the same HTML entry for caller.
func (m *htmlPreviewMount) Matches(serverID string, local bool, rootDir, entryRel string, caller any) bool {
	return m != nil &&
		m.serverID == serverID &&
		m.local == local &&
		m.rootDir == rootDir &&
		m.entryRel == entryRel &&
		m.caller == caller
}

// OwnsURL reports whether u targets this mount's origin.
func (m *htmlPreviewMount) OwnsURL(u *url.URL) bool {
	return m != nil && u != nil &&
		strings.EqualFold(u.Scheme, htmlPreviewScheme) &&
		strings.EqualFold(u.Host, m.token)
}

// ResolveURLPath maps a request URL path to a file path strictly inside
// m.rootDir, blocking null bytes, backslashes, and parent-directory escapes.
func (m *htmlPreviewMount) ResolveURLPath(urlPath string) (string, bool) {
	if m == nil || m.rootDir == "" {
		return "", false
	}
	if strings.ContainsRune(urlPath, '\x00') || strings.ContainsRune(urlPath, '\\') {
		return "", false
	}
	p := urlPath
	if strings.HasSuffix(p, "/") {
		p += "index.html"
	}
	cleaned := path.Clean("/" + p)
	rel := strings.TrimPrefix(cleaned, "/")
	if rel == "" || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	resolved := joinRemoteSlashRelative(m.rootDir, rel)
	gotRel, ok := previewfs.RemoteRelativeSlashPath(m.rootDir, resolved)
	if !ok || gotRel == "" || gotRel == "." {
		return "", false
	}
	return resolved, true
}

// resolveHTMLPreviewMount computes the confinement root directory and relative
// entry path for an HTML file. When targetPath lies inside projectRoot,
// projectRoot is used so relative links across workspace folders work while
// preventing escapes outside the workspace; otherwise the HTML file's parent
// directory is used.
func resolveHTMLPreviewMount(projectRoot, targetPath string) (rootDir, entryRel string, ok bool) {
	cleanTarget := strings.TrimSpace(targetPath)
	if cleanTarget == "" {
		return "", "", false
	}
	if cleanRoot := strings.TrimSpace(projectRoot); cleanRoot != "" {
		if rel, inside := previewfs.RemoteRelativeSlashPath(cleanRoot, cleanTarget); inside && rel != "" && rel != "." {
			return trimRemoteDirTrailingSlash(cleanRoot), rel, true
		}
	}
	dir := remotePathDir(cleanTarget)
	base := previewfs.RemotePathBase(cleanTarget)
	if dir == "" || base == "" || base == "." || base == "/" {
		return "", "", false
	}
	return dir, base, true
}

func isWindowsRemotePath(p string) bool {
	return strings.Contains(p, "\\") || (len(p) >= 2 && p[1] == ':')
}

func trimRemoteDirTrailingSlash(dir string) string {
	d := strings.TrimSpace(dir)
	if d == "" || d == "/" {
		return d
	}
	if isWindowsRemotePath(d) {
		trimmed := strings.TrimRight(d, "\\/")
		if len(trimmed) == 2 && trimmed[1] == ':' {
			return trimmed + "\\"
		}
		return trimmed
	}
	trimmed := strings.TrimRight(d, "/")
	if trimmed == "" {
		return "/"
	}
	return trimmed
}

func remotePathDir(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if isWindowsRemotePath(trimmed) {
		norm := strings.TrimRight(strings.ReplaceAll(trimmed, "\\", "/"), "/")
		idx := strings.LastIndexByte(norm, '/')
		if idx < 0 {
			return ""
		}
		dir := norm[:idx]
		if len(dir) == 2 && dir[1] == ':' {
			return dir + "\\"
		}
		return strings.ReplaceAll(dir, "/", "\\")
	}
	dir := path.Dir(strings.ReplaceAll(trimmed, "\\", "/"))
	if dir == "." {
		return ""
	}
	return dir
}

func joinRemoteSlashRelative(rootDir, relSlash string) string {
	if isWindowsRemotePath(rootDir) {
		base := strings.TrimRight(rootDir, "\\/")
		return base + "\\" + strings.ReplaceAll(relSlash, "/", "\\")
	}
	return path.Join(rootDir, relSlash)
}

type htmlPreviewResponseWriter struct {
	http.ResponseWriter
	filePath    string
	wroteHeader bool
}

func (w *htmlPreviewResponseWriter) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	hdr := w.Header()
	hdr.Set("Cache-Control", "no-store")
	if status >= 200 && status < 300 {
		if want := webAssetContentType(w.filePath); want != "" {
			cur := strings.ToLower(strings.TrimSpace(hdr.Get("Content-Type")))
			if cur == "" || strings.HasPrefix(cur, "application/octet-stream") || shouldEnforceWebContentType(w.filePath) {
				hdr.Set("Content-Type", want)
			}
		}
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *htmlPreviewResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(p)
}

func shouldEnforceWebContentType(filePath string) bool {
	switch strings.ToLower(path.Ext(strings.ReplaceAll(filePath, "\\", "/"))) {
	case ".html", ".htm", ".css", ".js", ".mjs", ".svg", ".json", ".wasm":
		return true
	default:
		return false
	}
}

func webAssetContentType(filePath string) string {
	ext := strings.ToLower(path.Ext(strings.ReplaceAll(filePath, "\\", "/")))
	switch ext {
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".json", ".map":
		return "application/json; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".avif":
		return "image/avif"
	case ".ico":
		return "image/x-icon"
	case ".wasm":
		return "application/wasm"
	case ".woff":
		return "font/woff"
	case ".woff2":
		return "font/woff2"
	case ".ttf":
		return "font/ttf"
	case ".otf":
		return "font/otf"
	case ".xml":
		return "application/xml; charset=utf-8"
	case ".txt", ".md":
		return "text/plain; charset=utf-8"
	}
	if ct := mime.TypeByExtension(ext); ct != "" {
		return ct
	}
	return ""
}
