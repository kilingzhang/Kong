//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

type artideckLANUpstream struct {
	hub, board, key string
	pid             int
}

func (m *ExtensionManager) managedArtideckLANUpstream() (artideckLANUpstream, error) {
	marker := filepath.Join(m.pluginDataDir("artideck"), "server", "server-info")
	hub, board, key, pid, err := parseArtideckServerInfoFile(marker)
	if err != nil || !isPIDAlive(pid) {
		return artideckLANUpstream{}, errors.New("managed Artideck Hub is unavailable")
	}
	hubAddr, boardAddr := artideckLANLoopbackAddr(hub), artideckLANLoopbackAddr(board)
	if hubAddr == "" || hubAddr == boardAddr {
		return artideckLANUpstream{}, errors.New("invalid managed Artideck Hub address")
	}
	return artideckLANUpstream{hub: hubAddr, board: boardAddr, key: key, pid: pid}, nil
}

func artideckLANLoopbackAddr(u *url.URL) string {
	if u == nil || u.Scheme != "http" || u.User != nil || (u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1") {
		return ""
	}
	p, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || p == 0 {
		return ""
	}
	return "127.0.0.1:" + strconv.FormatUint(p, 10)
}

// Artideck's index supplies the opaque browser address and the directory slug
// used by its APIs. Kong supplies the authorization for their source workspace.
type artideckLANArtifact struct {
	Kind  string `json:"type"`
	Slug  string `json:"id"`
	Path  string `json:"url"`
	Root  string `json:"project"`
	Title string `json:"title"`

	source artideckLANSource
}

type artideckLANSource struct {
	projectID string
	sessionID string // a registered session owns this worktree
	name      string
	root      string // path recorded in Kong
}

type artideckLANCatalog struct {
	mu       sync.RWMutex
	upstream artideckLANUpstream
	byPath   map[string]artideckLANArtifact
}

func (c *artideckLANCatalog) find(up artideckLANUpstream, path string) artideckLANArtifact {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.upstream != up {
		return artideckLANArtifact{}
	}
	return c.byPath[path]
}

func (m *ExtensionManager) artideckLANSources() map[string]artideckLANSource {
	sources := make(map[string]artideckLANSource)
	if m.agent == nil {
		return sources
	}
	snap := m.agent.Index()
	projects := make(map[string]artideckLANSource, len(snap.Projects))
	for _, p := range snap.Projects {
		source := artideckLANSource{projectID: p.ID, name: p.Name, root: p.RootPath}
		projects[p.ID] = source
		sources[artideckLANCanonicalRoot(p.RootPath)] = source
	}
	for _, s := range snap.Sessions {
		if parent, ok := projects[s.ProjectID]; ok && s.WorktreePath != "" {
			root := artideckLANCanonicalRoot(s.WorktreePath)
			if _, present := sources[root]; !present {
				sources[root] = artideckLANSource{projectID: s.ProjectID, sessionID: s.ID, name: parent.name, root: s.WorktreePath}
			}
		}
	}
	return sources
}

func artideckLANCanonicalRoot(root string) string {
	if root == "" {
		return ""
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		return real
	}
	return filepath.Clean(root)
}

func (m *ExtensionManager) artideckLANSourceAllowed(b *artideckLANBinding, source artideckLANSource) bool {
	if m.agent == nil || source.projectID == "" {
		return false
	}
	m.mu.RLock()
	record := m.index.Items["artideck"]
	ok := m.artideck.lan.binding == b && record.EffectiveEnabledForProject(source.projectID) &&
		slices.Contains(record.GrantedPermissions, kongrpc.ExtPermFSProjectDotDirPfx+".ryugi")
	m.mu.RUnlock()
	if !ok {
		return false
	}
	if source.sessionID != "" {
		session, project, found := m.agent.FindSession(source.sessionID)
		return found && project.ID == source.projectID && session.WorktreePath == source.root
	}
	project, found := m.agent.FindProject(source.projectID)
	return found && project.RootPath == source.root
}

func (m *ExtensionManager) refreshArtideckLANCatalog(ctx context.Context, b *artideckLANBinding, up artideckLANUpstream) ([]artideckLANArtifact, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, up.hubURL("/api/hub/artifacts").String(), nil)
	if err != nil {
		return nil, err
	}
	response, err := b.transport.RoundTrip(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	var feed struct {
		Artifacts []artideckLANArtifact `json:"artifacts"`
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 16<<20)).Decode(&feed) != nil {
		return nil, errors.New("could not read the managed Artideck library")
	}
	sources := m.artideckLANSources()
	index := make(map[string]artideckLANArtifact, len(feed.Artifacts))
	for _, artifact := range feed.Artifacts {
		kind, id, ok := kongproto.ParseArtideckArtifactPath(artifact.Path)
		if !ok || kind == "library" || kind != artifact.Kind || artifact.Path != "/"+kind+"/"+id {
			continue
		}
		if _, exists := index[artifact.Path]; exists {
			index[artifact.Path] = artideckLANArtifact{} // An address shared across mounts is ambiguous.
			continue
		}
		artifact.source = sources[artifact.Root]
		index[artifact.Path] = artifact
	}
	b.catalog.mu.Lock()
	b.catalog.upstream, b.catalog.byPath = up, index
	b.catalog.mu.Unlock()
	var visible []artideckLANArtifact
	for _, raw := range feed.Artifacts {
		item := index[raw.Path]
		if item.Root == raw.Root && item.Kind == raw.Kind && item.Slug == raw.Slug && m.artideckLANSourceAllowed(b, item.source) {
			visible = append(visible, item)
		}
	}
	return visible, nil
}

func (up artideckLANUpstream) hubURL(path string) *url.URL {
	u := &url.URL{Scheme: "http", Host: up.hub, Path: path}
	if up.key != "" {
		u.RawQuery = url.Values{"key": {up.key}}.Encode()
	}
	return u
}

func (m *ExtensionManager) artideckLANArtifactAt(r *http.Request, b *artideckLANBinding, up artideckLANUpstream, path string) artideckLANArtifact {
	for _, prefix := range []string{"/embed", "/preview"} {
		if strings.HasPrefix(path, prefix+"/") {
			path = path[len(prefix):]
			break
		}
	}
	kind, id, ok := kongproto.ParseArtideckArtifactPath(path)
	if !ok || kind == "library" || path != "/"+kind+"/"+id {
		return artideckLANArtifact{}
	}
	item := b.catalog.find(up, path)
	if item.Path == "" {
		if _, err := m.refreshArtideckLANCatalog(r.Context(), b, up); err != nil {
			return artideckLANArtifact{}
		}
		item = b.catalog.find(up, path)
	}
	if !m.artideckLANSourceAllowed(b, item.source) {
		return artideckLANArtifact{}
	}
	return item
}

func artideckLANViewQuery(raw string) string {
	input, _ := url.ParseQuery(raw)
	q := make(url.Values)
	for _, name := range []string{"page", "view", "focus"} {
		if value := input.Get(name); value != "" {
			q.Set(name, value)
		}
	}
	return q.Encode()
}

func artideckLANProjectHeader(root string) string {
	return strings.ReplaceAll(url.QueryEscape(root), "+", "%20")
}
