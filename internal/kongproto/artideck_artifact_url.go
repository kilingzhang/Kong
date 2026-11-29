package kongproto

import (
	"net/url"
	"strings"
)

// ParseArtideckArtifactURL recognizes legacy links to Artideck's loopback Hub.
// The Hub key and any other query values stay out of the artifact route.
func ParseArtideckArtifactURL(raw string) (kind, slug string, ok bool) {
	return ParseArtideckArtifactURLInternal(raw, false)
}

func ParseArtideckArtifactURLInternal(raw string, allowCustomPort bool) (kind, slug string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "http" || u.User != nil {
		return "", "", false
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
	default:
		return "", "", false
	}
	switch u.Port() {
	case "":
		return "", "", false
	case "27319", "27320", "27321":
	default:
		if !allowCustomPort {
			return "", "", false
		}
	}
	if u.Path == "" || u.Path == "/" {
		return "library", "library", true
	}
	kind, slug, ok = strings.Cut(strings.TrimSuffix(strings.TrimPrefix(u.Path, "/"), "/"), "/")
	if !ok || slug == "" || slug == "." || slug == ".." {
		return "", "", false
	}
	switch kind {
	case "artboard", "document", "whiteboard", "html", "slides", "verify", "storyboard", "preview":
	default:
		return "", "", false
	}
	for _, char := range slug {
		if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' ||
			char >= '0' && char <= '9' || char == '-' || char == '_' || char == '.') {
			return "", "", false
		}
	}
	return kind, slug, true
}
