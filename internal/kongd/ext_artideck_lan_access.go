//go:build !ios && !android

package kongd

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

const (
	artideckLANGrantParam = "kong_artideck_access"
	artideckLANCookie     = "kong_artideck_lan"
	artideckLANGrantTTL   = 10 * time.Minute
	artideckLANSessionTTL = 8 * time.Hour
	artideckLANMaxGrants  = 256
)

type artideckLANGrant struct {
	target    string
	expiresAt time.Time
}

type artideckLANSession struct {
	token     string
	expiresAt time.Time
}

type artideckLANAuth struct {
	mu       sync.Mutex
	grants   map[string]artideckLANGrant
	sessions map[string]time.Time
	content  map[string]artideckLANContent
}

func (a *artideckLANAuth) issue(target string, now time.Time) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.grants == nil {
		a.grants = make(map[string]artideckLANGrant)
	}
	for key, grant := range a.grants {
		if !now.Before(grant.expiresAt) {
			delete(a.grants, key)
		}
	}
	if len(a.grants) >= artideckLANMaxGrants {
		return "", errors.New("too many unused Artideck links")
	}
	token := randomHex(32)
	a.grants[token] = artideckLANGrant{target: target, expiresAt: now.Add(artideckLANGrantTTL)}
	return token, nil
}

func (a *artideckLANAuth) redeem(token string, now time.Time) (string, artideckLANSession) {
	a.mu.Lock()
	defer a.mu.Unlock()
	grant, ok := a.grants[token]
	delete(a.grants, token)
	if !ok || !now.Before(grant.expiresAt) {
		return "", artideckLANSession{}
	}
	if a.sessions == nil {
		a.sessions = make(map[string]time.Time)
	}
	for key, expiration := range a.sessions {
		if !now.Before(expiration) {
			delete(a.sessions, key)
		}
	}
	session := artideckLANSession{token: randomHex(32), expiresAt: now.Add(artideckLANSessionTTL)}
	a.sessions[session.token] = session.expiresAt
	return grant.target, session
}

func (a *artideckLANAuth) session(r *http.Request) artideckLANSession {
	ck, err := r.Cookie(artideckLANCookie)
	if err != nil {
		return artideckLANSession{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return artideckLANSession{token: ck.Value, expiresAt: a.sessions[ck.Value]}
}

func (b *artideckLANBinding) redeemGrant(w http.ResponseWriter, r *http.Request, token string) {
	if r.Method != http.MethodGet || !artideckLANNavigation(r) {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	target, session := b.auth.redeem(token, time.Now())
	if target == "" {
		http.Error(w, artideckLANMessages(r).ExtArtideckLANLinkInvalid(), http.StatusForbidden)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: artideckLANCookie, Value: session.token, Path: "/", Expires: session.expiresAt,
		HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func artideckLANNavigation(r *http.Request) bool {
	mode, dest := r.Header.Get("Sec-Fetch-Mode"), r.Header.Get("Sec-Fetch-Dest")
	return (mode == "" || mode == "navigate") && (dest == "" || dest == "document")
}

func (m *ExtensionManager) issueArtideckLANLink(ctx context.Context, in kongrpc.ArtideckLANLinkInput, local bool) (kongrpc.ArtideckLANLinkOutput, error) {
	var out kongrpc.ArtideckLANLinkOutput
	release := m.acquirePluginUseRLock("artideck")
	defer release()
	m.mu.RLock()
	b, rec := m.artideck.lan.binding, m.index.Items["artideck"]
	m.mu.RUnlock()
	if rec.ArtideckLAN == nil || !rec.ArtideckLAN.Enabled {
		return out, nil
	}
	if b == nil || !isManagedArtideck(rec) {
		return out, errors.New("Artideck LAN access is not ready")
	}
	if err := m.prepareArtideckSidebarHome(ctx, rec); err != nil {
		return out, err
	}
	target := &url.URL{Path: "/"}
	if ref := strings.Trim(strings.TrimSpace(in.Subpath), "/"); ref != "" {
		var err error
		target, err = m.artideckLANArtifactTarget(ctx, b, in, ref, local)
		if err != nil {
			return out, err
		}
	} else {
		m.registerArtideckLANLibraryProjects(ctx, b)
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.artideck.lan.binding != b {
		return out, errors.New("the Artideck network changed; open a new link")
	}
	token, err := b.auth.issue(target.RequestURI(), time.Now())
	if err != nil {
		return out, err
	}
	query := target.Query()
	query.Set(artideckLANGrantParam, token)
	target.Scheme, target.Host, target.RawQuery = "http", b.hub.Addr, query.Encode()
	return kongrpc.ArtideckLANLinkOutput{URL: target.String()}, nil
}

func (m *ExtensionManager) artideckLANArtifactTarget(ctx context.Context, b *artideckLANBinding, in kongrpc.ArtideckLANLinkInput, ref string, local bool) (*url.URL, error) {
	if kind, _, ok := kongproto.ParseArtideckArtifactPath("/" + ref); !ok || kind == "library" {
		return nil, errors.New("invalid Artideck artifact reference")
	}
	scope, allowed := m.resolveArtideckPreview(kongrpc.PluginIssueViewTicketInput{
		SessionID: in.SessionID, ProjectRoot: in.ProjectRoot, RouteKind: "hub", Subpath: ref,
	}, local)
	if !allowed {
		return nil, errors.New("the artifact project is not available for LAN access")
	}
	root := artideckLANCanonicalRoot(scope.root)
	serverDir := filepath.Join(m.pluginDataDir("artideck"), "server")
	source := m.artideckLANSources()[root]
	if m.artideckLANSourceAllowed(b, source) && !artideckManagedProjectRegistered(serverDir, root) {
		if err := m.registerArtideckHubProject(ctx, root); err != nil {
			return nil, err
		}
	}
	up, err := m.managedArtideckLANUpstream()
	if err != nil {
		return nil, err
	}
	items, err := m.refreshArtideckLANCatalog(ctx, b, up)
	if err != nil {
		return nil, err
	}
	query := artideckLANViewQuery(in.ViewQuery)
	canonical := b.catalog.find(up, "/"+ref)
	if canonical.Root == root && m.artideckLANSourceAllowed(b, canonical.source) {
		return &url.URL{Path: canonical.Path, RawQuery: query}, nil
	}
	for _, item := range items {
		if item.Root == root && (item.Kind+"/"+item.Slug == ref || item.Kind+"/"+item.Slug == scope.artifact) {
			return &url.URL{Path: item.Path, RawQuery: query}, nil
		}
	}
	// A same-user browser open can supply just the canonical Hub address.
	if local && m.artideckLANSourceAllowed(b, canonical.source) {
		return &url.URL{Path: canonical.Path, RawQuery: query}, nil
	}
	return nil, errors.New("the Artideck artifact could not be found in an available project")
}

func (m *ExtensionManager) registerArtideckLANLibraryProjects(ctx context.Context, b *artideckLANBinding) {
	serverDir := filepath.Join(m.pluginDataDir("artideck"), "server")
	mounted := make(map[string]bool)
	for _, root := range artideckManagedProjectDirs(serverDir) {
		mounted[artideckLANCanonicalRoot(root)] = true
	}
	for root, source := range m.artideckLANSources() {
		if ctx.Err() != nil {
			return
		}
		if mounted[root] || !m.artideckLANSourceAllowed(b, source) {
			continue
		}
		dir := filepath.Join(root, pathfmt.ArtideckWorkspaceDotDir(root), "artifacts")
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			_ = m.registerArtideckHubProject(ctx, root)
		}
	}
}

// Sandboxed slides and HTML frames have an opaque origin and cannot send the
// browser cookie. Their path carries a capability for that artifact's files.
type artideckLANContent struct {
	upstream artideckLANUpstream
	artifact artideckLANArtifact
	base     string
	until    time.Time
}

const artideckLANContentPath = "/_artideck_content/"

func (a *artideckLANAuth) contentURL(session artideckLANSession, entry artideckLANContent) string {
	digest := hmac.New(sha256.New, []byte(session.token))
	_, _ = digest.Write([]byte(entry.base))
	token := hex.EncodeToString(digest.Sum(nil))
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.content == nil {
		a.content = make(map[string]artideckLANContent)
	}
	if _, ok := a.content[token]; !ok {
		now := time.Now()
		for key, item := range a.content {
			if !now.Before(item.until) {
				delete(a.content, key)
			}
		}
		a.content[token] = entry
	}
	return artideckLANContentPath + token + entry.base
}

func (a *artideckLANAuth) contentAccess(token string) artideckLANContent {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.content[token]
}
