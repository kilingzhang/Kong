//go:build !ios && !android

package kongd

import (
	"net/http"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"kong/internal/kongproto"
)

type artideckLANRoute struct {
	path         string
	artifact     artideckLANArtifact
	content      artideckLANContent
	contentToken string
}

func artideckLANRead(r *http.Request) bool {
	return r.Method == http.MethodGet || r.Method == http.MethodHead
}

func artideckLANValidPath(r *http.Request) bool {
	p := r.URL.Path
	clean := path.Clean(p)
	return strings.HasPrefix(p, "/") && (p == clean || p == clean+"/") &&
		!strings.ContainsAny(p, "\\%\x00") && !strings.Contains(strings.ToLower(r.URL.EscapedPath()), "%2f")
}

func (m *ExtensionManager) artideckLANHubRoute(r *http.Request, b *artideckLANBinding, up artideckLANUpstream) artideckLANRoute {
	p := r.URL.Path
	if strings.HasPrefix(p, artideckLANContentPath) && artideckLANRead(r) {
		return m.artideckLANContentRoute(r, b, up)
	}
	if rest, ok := strings.CutPrefix(p, "/api/"); ok {
		return m.artideckLANAPIRoute(r, b, up, rest)
	}
	if !artideckLANRead(r) {
		return artideckLANRoute{}
	}
	if ref := strings.TrimPrefix(p, "/embed"); ref != p {
		// The viewer builds its inner frame URL from the directory slug and
		// carries the parent page's canonical route in at.
		item := m.artideckLANArtifactAt(r, b, up, r.URL.Query().Get("at"))
		if item.Path != "" && ref == "/"+item.Kind+"/"+item.Slug {
			return artideckLANRoute{path: "/embed" + item.Path, artifact: item}
		}
	}
	if item := m.artideckLANArtifactAt(r, b, up, p); item.Path != "" {
		return artideckLANRoute{path: p, artifact: item}
	}
	if strings.Count(p, "/") == 1 && slices.Contains([]string{".js", ".css", ".png", ".svg", ".ico", ".woff", ".woff2", ".ttf", ".otf", ".wasm", ".webmanifest"}, path.Ext(p)) &&
		fileExists(filepath.Join(m.currentBundleDir("artideck"), "kong", "runtime", "dist", "viewer", p[1:])) {
		return artideckLANRoute{path: p}
	}
	return artideckLANRoute{}
}

func (m *ExtensionManager) artideckLANAPIRoute(r *http.Request, b *artideckLANBinding, up artideckLANUpstream, rest string) artideckLANRoute {
	if preview, ok := strings.CutPrefix(rest, "thumbnail/"); ok && artideckLANRead(r) {
		ref, svg := strings.CutSuffix(preview, ".svg")
		if item := m.artideckLANArtifactAt(r, b, up, "/"+ref); svg && item.Path != "" {
			return artideckLANRoute{path: r.URL.Path, artifact: item}
		}
		return artideckLANRoute{}
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 3 {
		return artideckLANRoute{}
	}
	item := m.artideckLANArtifactAt(r, b, up, r.URL.Query().Get("at"))
	if item.Path == "" {
		return artideckLANRoute{}
	}
	if len(parts) == 3 && artideckLANRead(r) && (parts[0] == "artifacts" || parts[0] == "preview") {
		if item.Kind != parts[1] || item.Slug != parts[2] {
			item = b.catalog.related(up, item.Root, parts[1], parts[2])
		}
		if item.Path != "" {
			return artideckLANRoute{path: r.URL.Path, artifact: item}
		}
		return artideckLANRoute{}
	}
	if parts[0] == "whiteboard" && item.Kind == "document" && artideckLANRead(r) {
		item = b.catalog.related(up, item.Root, parts[0], parts[1])
	}
	if item.Kind == parts[0] && item.Slug == parts[1] && artideckLANArtifactOperation(r, item.Kind, parts[2:]) {
		return artideckLANRoute{path: r.URL.Path, artifact: item}
	}
	return artideckLANRoute{}
}

func artideckLANArtifactOperation(r *http.Request, kind string, op []string) bool {
	if r.Method == http.MethodPost && len(op) == 1 {
		if op[0] == "comments" {
			return slices.Contains([]string{"document", "slides", "artboard", "whiteboard", "verify", "storyboard", "report"}, kind)
		}
		switch kind {
		case "document":
			return op[0] == "update"
		case "slides":
			return slices.Contains([]string{"notes", "structure", "sheet"}, op[0])
		case "whiteboard":
			return slices.Contains([]string{"scene", "pages", "render"}, op[0])
		case "report":
			return op[0] == "refresh"
		}
		return false
	}
	if !artideckLANRead(r) {
		return false
	}
	switch op[0] {
	case "state", "comments", "notes", "structure", "scene", "pages", "geometry", "render", "view", "sound", "history", "file", "files", "assets", "export":
		return true
	default:
		return false
	}
}

func (m *ExtensionManager) artideckLANBoardRoute(r *http.Request, b *artideckLANBinding, up artideckLANUpstream) artideckLANRoute {
	p := r.URL.Path
	if !artideckLANRead(r) || up.board == "" {
		return artideckLANRoute{}
	}
	if strings.HasPrefix(p, "/c/runtime/") {
		return artideckLANRoute{path: p}
	}
	rest, ok := strings.CutPrefix(p, "/c/artboard/")
	id, _, file := strings.Cut(rest, "/")
	if !ok || !file {
		return artideckLANRoute{}
	}
	if item := m.artideckLANArtifactAt(r, b, up, "/artboard/"+id); item.Path != "" {
		return artideckLANRoute{path: p, artifact: item}
	}
	return artideckLANRoute{}
}

func (m *ExtensionManager) artideckLANContentRoute(r *http.Request, b *artideckLANBinding, up artideckLANUpstream) artideckLANRoute {
	rest := strings.TrimPrefix(r.URL.Path, artideckLANContentPath)
	token, target, ok := strings.Cut(rest, "/")
	if !ok || len(token) != 64 {
		return artideckLANRoute{}
	}
	content := b.auth.contentAccess(token)
	if up != content.upstream || !time.Now().Before(content.until) || !m.artideckLANSourceAllowed(b, content.artifact.source) {
		return artideckLANRoute{}
	}
	item := b.catalog.find(up, content.artifact.Path)
	if item.Root != content.artifact.Root || item.Slug != content.artifact.Slug {
		return artideckLANRoute{}
	}
	p := "/" + target
	if !strings.HasPrefix(p, content.base) && !strings.HasPrefix(p, content.runtimeBase()) {
		return artideckLANRoute{}
	}
	return artideckLANRoute{path: p, artifact: item, content: content, contentToken: token}
}

func (r artideckLANRoute) contentPrefix() string {
	return artideckLANContentPath + r.contentToken
}

func (c artideckLANContent) runtimeBase() string {
	rest := strings.TrimPrefix(c.base, "/c/")
	ns, _, _ := strings.Cut(rest, "/")
	return "/c/" + ns + "/runtime/"
}

func (c *artideckLANCatalog) related(up artideckLANUpstream, root, kind, slug string) artideckLANArtifact {
	if _, _, ok := kongproto.ParseArtideckArtifactPath("/" + kind + "/" + slug); !ok {
		return artideckLANArtifact{}
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.upstream == up {
		for _, item := range c.byPath {
			if item.Root == root && item.Kind == kind && item.Slug == slug {
				return item
			}
		}
	}
	return artideckLANArtifact{}
}
