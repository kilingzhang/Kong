//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

var artideckSidebarHomeAction = kongrpc.ExtensionSidebarAction{
	ID: "home", Label: "Artideck", Icon: "artideck", RouteKind: "hub",
}

func extensionSidebarActions(rec kongrpc.ExtensionRecord, manifest *kongrpc.ExtensionManifest) []kongrpc.ExtensionSidebarAction {
	if manifest == nil {
		return nil
	}
	if manifest.UI != nil && len(manifest.UI.SidebarActions) > 0 {
		return manifest.UI.SidebarActions
	}
	// Older official Artideck bundles did not declare the home action.
	if rec.ID == "artideck" && rec.Source == "official_catalog" {
		return []kongrpc.ExtensionSidebarAction{artideckSidebarHomeAction}
	}
	return nil
}

func (m *ExtensionManager) issueSidebarViewTicket(ctx context.Context, in kongrpc.PluginIssueViewTicketInput, principal kongproto.Principal) (kongrpc.PluginIssueViewTicketOutput, *kongproto.APIError) {
	var empty kongrpc.PluginIssueViewTicketOutput
	if !sameUserManagement(principal) && principal.Transport != "internal" {
		return empty, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Extension homepages require a local Kong session.")
	}
	if in.ProjectRoot != "" || in.SessionID != "" || in.RouteKind != "" || in.Subpath != "" {
		return empty, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "A sidebar action cannot override the declared page or workspace.")
	}
	id := agentproto.CanonicalArtideckPluginID(in.PluginID)
	if id == "artideck" {
		if err := m.nodeProbe.lifecycleMu.LockContext(ctx); err != nil {
			return empty, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, err.Error())
		}
		defer m.nodeProbe.lifecycleMu.Unlock()
		release := m.acquirePluginUseRLock(id)
		defer release()
	}
	resolve := func() (kongrpc.ExtensionSidebarAction, kongrpc.ExtensionRecord, *kongproto.APIError) {
		rec := m.index.Items[id]
		manifest := m.manifests[id]
		if !rec.Enabled || !slices.Contains(rec.GrantedPermissions, kongrpc.ExtPermServiceLocalHTTP) {
			return kongrpc.ExtensionSidebarAction{}, rec, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "The extension is inactive or has not been granted local HTTP access.")
		}
		for _, action := range extensionSidebarActions(rec, manifest) {
			if action.ID == in.SidebarActionID {
				if id != "artideck" && !hasExtensionSocketRoute(manifest, id, action.RouteKind) {
					return kongrpc.ExtensionSidebarAction{}, rec, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "The extension has no local service for this sidebar action.")
				}
				return action, rec, nil
			}
		}
		return kongrpc.ExtensionSidebarAction{}, rec, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "The extension has not registered this sidebar action.")
	}
	if id == "artideck" {
		m.mu.RLock()
		_, rec, apiErr := resolve()
		m.mu.RUnlock()
		if apiErr != nil {
			return empty, apiErr
		}
		if err := m.prepareArtideckSidebarHome(ctx, rec); err != nil {
			return empty, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, err.Error())
		}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	action, _, apiErr := resolve()
	if apiErr != nil {
		return empty, apiErr
	}
	in.RouteKind, in.Subpath = action.RouteKind, action.Subpath
	return m.issueViewTicket(id, in, principal), nil
}

func (m *ExtensionManager) prepareArtideckSidebarHome(ctx context.Context, rec kongrpc.ExtensionRecord) error {
	m.artideck.previewMu.Lock()
	defer m.artideck.previewMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	running := m.artideckPreviewRunning(ctx, "")
	serverDir := filepath.Join(m.pluginDataDir("artideck"), "server")
	if running && len(artideckManagedProjectDirs(serverDir)) > 0 {
		return nil
	}
	// Artideck serves its global library from a mounted project. Supply a private
	// empty workspace when there is no mount and omit it from the library lists.
	bootstrap := m.artideckHomepageBootstrapDir()
	if err := os.MkdirAll(filepath.Join(bootstrap, ".artideck", "artifacts"), 0700); err != nil {
		return fmt.Errorf("create the Artideck homepage bootstrap directory: %w", err)
	}
	if running {
		return m.registerArtideckHubProject(ctx, bootstrap)
	}
	node, _, available := m.ProbeNodeRuntime(ctx)
	if !available {
		return errors.New("Node.js is unavailable for the Artideck homepage")
	}
	bundle := m.currentBundleDir("artideck")
	appDir := filepath.Join(bundle, "skills", "artifacts", "app")
	if !fileExists(filepath.Join(appDir, "cli.cjs")) && !slices.Contains(rec.GrantedPermissions, kongrpc.ExtPermNetworkNPMRegistry) {
		return errors.New("the Artideck launcher requires permission to access the npm registry")
	}
	cmd := exec.CommandContext(ctx, node, filepath.Join(appDir, "ryugi.cjs"), "start", "--background", "--no-open", "--host", "127.0.0.1")
	daemonctl.HideCmdWindow(cmd)
	cmd.Dir = bootstrap
	cmd.Env = m.isolatedExtensionEnv("artideck", bundle, node, "", bootstrap, "timeline_card_only")
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("start the Artideck homepage: %w", err)
	}
	if !m.artideckPreviewRunning(ctx, "") {
		return errors.New("the Artideck homepage hub did not become available")
	}
	return nil
}

func (m *ExtensionManager) artideckHomepageBootstrapDir() string {
	return filepath.Join(m.pluginDataDir("artideck"), "homepage-bootstrap")
}

func (m *ExtensionManager) registerArtideckHubProject(ctx context.Context, project string) error {
	hub, _, _, err := m.readArtideckServerInfo("")
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]string{"dir": project})
	target := hub.ResolveReference(&url.URL{Path: "/api/hub/projects", RawQuery: hub.RawQuery})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	client := *m.rtHooks.httpObserveCl
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("register the Artideck homepage bootstrap project: %w", err)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("register the Artideck homepage bootstrap project: HTTP %d", response.StatusCode)
	}
	return nil
}

func (m *ExtensionManager) filterArtideckHomeProjects(resp *http.Response) error {
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		return nil
	}
	bootstrap, err := filepath.EvalSymlinks(m.artideckHomepageBootstrapDir())
	if err != nil {
		return nil
	}
	const maxResponseBytes = 16 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	_ = resp.Body.Close()
	if err != nil {
		return err
	}
	if len(raw) > maxResponseBytes {
		return errors.New("Artideck homepage response is too large")
	}
	var doc map[string]json.RawMessage
	var projects []json.RawMessage
	if json.Unmarshal(raw, &doc) == nil && json.Unmarshal(doc["projects"], &projects) == nil {
		count := len(projects)
		projects = slices.DeleteFunc(projects, func(raw json.RawMessage) bool {
			var project struct{ Dir string }
			return json.Unmarshal(raw, &project) == nil && project.Dir == bootstrap
		})
		if len(projects) != count {
			doc["projects"], _ = json.Marshal(projects)
			raw, err = json.Marshal(doc)
			if err != nil {
				return err
			}
			resp.Header.Del("ETag")
		}
	}
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	resp.ContentLength = int64(len(raw))
	resp.Header.Set("Content-Length", strconv.Itoa(len(raw)))
	return nil
}

func hasExtensionSocketRoute(manifest *kongrpc.ExtensionManifest, id, route string) bool {
	return manifest != nil && manifest.Service != nil && manifest.Service.Mode == "managed_unix" &&
		manifest.Service.ProxyRoutes[route] == "/ext/"+id+"/"+route+"/"
}

func (m *ExtensionManager) newExtensionSocketTransport() *http.Transport {
	return &http.Transport{
		DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(address)
			route, id, valid := strings.Cut(host, ".")
			if err != nil || !valid || (route != "hub" && route != "board") || !kongrpc.ExtIDPattern.MatchString(id) {
				return nil, errors.New("invalid extension socket route")
			}
			dialer := net.Dialer{Timeout: 2 * time.Second}
			socket := filepath.Join(m.pluginRuntimeSocketDir(id), route+".sock")
			info, err := os.Lstat(socket)
			if err != nil {
				return nil, err
			}
			if info.Mode()&os.ModeSocket == 0 {
				return nil, errors.New("the extension service path is not a Unix socket")
			}
			return dialer.DialContext(ctx, "unix", socket)
		},
		MaxIdleConns:          8,
		IdleConnTimeout:       30 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
}

func (m *ExtensionManager) proxyExtensionSocket(w http.ResponseWriter, r *http.Request, id, routeKind, restPath string) {
	m.mu.RLock()
	rec, manifest := m.index.Items[id], m.manifests[id]
	allowed := rec.Enabled && slices.Contains(rec.GrantedPermissions, kongrpc.ExtPermServiceLocalHTTP) &&
		hasExtensionSocketRoute(manifest, id, routeKind)
	m.mu.RUnlock()
	if !allowed {
		http.NotFound(w, r)
		return
	}
	proxy := httputil.ReverseProxy{
		Transport: m.extensionSocketTransport,
		Rewrite: func(req *httputil.ProxyRequest) {
			req.Out.URL.Scheme = "http"
			req.Out.URL.Host = routeKind + "." + id
			req.Out.Host = "localhost"
			req.Out.URL.Path = restPath
			req.Out.URL.RawPath = ""
			query := req.Out.URL.Query()
			query.Del("kong_ext_ticket")
			query.Del("project")
			req.Out.URL.RawQuery = query.Encode()
			for _, header := range []string{
				"Authorization", "Cookie", "X-Kong-Ext-Ticket", "X-Kong-Ext-Hub-Origin", "X-Kong-Ext-Board-Origin",
			} {
				req.Out.Header.Del(header)
			}
		},
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	proxy.ServeHTTP(w, r)
}
