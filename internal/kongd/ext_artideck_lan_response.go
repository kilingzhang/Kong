//go:build !ios && !android

package kongd

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var artideckLANContentNamespace = regexp.MustCompile(`^[a-zA-Z0-9_-]{32}$`)

func (p artideckLANProxy) rewriteResponse(resp *http.Response) error {
	h := resp.Header
	h.Del("Set-Cookie")
	h.Del("Service-Worker-Allowed")
	h.Del("Access-Control-Allow-Credentials")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	pubHub, pubBoard := "http://"+p.binding.hub.Addr, "http://"+p.binding.board.Addr
	if p.board {
		h.Add("Content-Security-Policy", "frame-ancestors "+pubHub)
	} else if p.route.content.base != "" {
		// Direct navigation to a content URL must also leave it sandboxed.
		h.Add("Content-Security-Policy", "sandbox allow-scripts allow-downloads; frame-ancestors "+pubHub)
	} else {
		for _, name := range []string{"Access-Control-Allow-Origin", "Access-Control-Allow-Methods", "Access-Control-Allow-Headers"} {
			h.Del(name)
		}
	}
	for i, value := range h.Values("Content-Security-Policy") {
		h["Content-Security-Policy"][i] = p.replaceLocalOrigins(value)
	}
	if err := p.rewriteLocation(h); err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK || resp.Request.Method != http.MethodGet || p.route.artifact.Path == "" {
		return nil
	}
	ct := h.Get("Content-Type")
	switch {
	case strings.HasPrefix(ct, "application/json") && p.rewritesMetadata():
		return p.rewriteMetadata(resp)
	case strings.HasPrefix(ct, "text/html") && !p.board && p.route.content.base == "":
		h.Add("Content-Security-Policy", "frame-ancestors 'self'; connect-src 'self' "+pubBoard+" ws://"+p.binding.hub.Addr)
		return rewriteArtideckLANBody(resp, func(raw []byte) ([]byte, error) {
			page := p.replaceLocalOrigins(string(raw))
			page = strings.Replace(page, "<head>", `<head><script src="`+artideckLANScriptPath+`"></script>`, 1)
			return []byte(page), nil
		})
	case p.route.content.base != "" && isCompressibleExtContentType(ct):
		return rewriteArtideckLANBody(resp, func(raw []byte) ([]byte, error) {
			base := p.route.content.base
			prefix := p.route.contentPrefix()
			replace := strings.NewReplacer(base, prefix+base, p.route.content.runtimeBase(), prefix+p.route.content.runtimeBase())
			return []byte(replace.Replace(string(raw))), nil
		})
	default:
		return nil
	}
}

func (p artideckLANProxy) rewritesMetadata() bool {
	item := p.route.artifact
	ref := item.Kind + "/" + item.Slug
	return p.route.path == "/api/artifacts/"+ref || p.route.path == "/api/preview/"+ref || p.route.path == "/api/"+ref+"/state"
}

func (p artideckLANProxy) rewriteMetadata(resp *http.Response) error {
	return rewriteArtideckLANBody(resp, func(raw []byte) ([]byte, error) {
		var doc map[string]json.RawMessage
		if json.Unmarshal(raw, &doc) != nil {
			return raw, nil // For example, a native state snapshot can be binary.
		}
		var base string
		if json.Unmarshal(doc["contentBase"], &base) == nil && p.validContentBase(base) {
			doc["contentBase"], _ = json.Marshal(p.binding.auth.contentURL(p.session, artideckLANContent{
				upstream: p.up, artifact: p.route.artifact, base: base, until: p.session.expiresAt,
			}))
		}
		if _, ok := doc["boardPort"]; ok && p.up.board != "" {
			_, port, _ := net.SplitHostPort(p.binding.board.Addr)
			doc["boardPort"] = json.RawMessage(port)
		}
		return json.Marshal(doc)
	})
}

func (p artideckLANProxy) validContentBase(base string) bool {
	content, ok := strings.CutPrefix(base, "/c/")
	namespace, ref, _ := strings.Cut(content, "/")
	return ok && artideckLANContentNamespace.MatchString(namespace) &&
		ref == p.route.artifact.Kind+"/"+p.route.artifact.Slug+"/"
}

func (p artideckLANProxy) replaceLocalOrigins(value string) string {
	for _, binding := range [][2]string{{p.up.hub, p.binding.hub.Addr}, {p.up.board, p.binding.board.Addr}} {
		if binding[0] == "" {
			continue
		}
		for _, scheme := range []string{"http://", "ws://"} {
			value = strings.ReplaceAll(value, scheme+binding[0], scheme+binding[1])
			value = strings.ReplaceAll(value, scheme+strings.Replace(binding[0], "127.0.0.1:", "localhost:", 1), scheme+binding[1])
		}
	}
	return value
}

func (p artideckLANProxy) rewriteLocation(h http.Header) error {
	if location := h.Get("Location"); location != "" {
		u, err := url.Parse(p.replaceLocalOrigins(location))
		if err != nil || u.User != nil || u.Opaque != "" || (u.Scheme != "" || u.Host != "") &&
			(u.Scheme != "http" || u.Host != p.binding.hub.Addr && u.Host != p.binding.board.Addr) {
			return errors.New("unexpected Artideck redirect")
		}
		q := u.Query()
		q.Del("key")
		u.RawQuery = q.Encode()
		if p.route.content.base != "" && strings.HasPrefix(u.Path, "/c/") {
			u.Path = p.route.contentPrefix() + u.Path
			u.RawPath = ""
		}
		h.Set("Location", u.String())
	}
	return nil
}

func rewriteArtideckLANBody(resp *http.Response, rewrite func([]byte) ([]byte, error)) error {
	const maxResponse = 32 << 20
	if resp.Header.Get("Content-Encoding") != "" {
		return errors.New("unexpected Artideck response encoding")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	_ = resp.Body.Close()
	if err != nil {
		return err
	}
	if len(raw) > maxResponse {
		return errors.New("Artideck browser response is too large")
	}
	raw, err = rewrite(raw)
	if err != nil {
		return err
	}
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	resp.ContentLength = int64(len(raw))
	for _, name := range []string{"ETag", "Content-MD5", "Accept-Ranges"} {
		resp.Header.Del(name)
	}
	resp.Header.Set("Content-Length", strconv.Itoa(len(raw)))
	return nil
}
