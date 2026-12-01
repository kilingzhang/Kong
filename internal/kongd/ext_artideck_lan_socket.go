//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/coder/websocket"
)

func (m *ExtensionManager) serveArtideckLANSocket(w http.ResponseWriter, r *http.Request, b *artideckLANBinding, up artideckLANUpstream, session artideckLANSession) {
	if r.Method != http.MethodGet || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		http.NotFound(w, r)
		return
	}
	item := m.artideckLANArtifactAt(r, b, up, r.URL.Query().Get("at"))
	if item.Path == "" {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithDeadline(r.Context(), session.expiresAt)
	defer cancel()
	target := up.hubURL("/ws")
	target.Scheme = "ws"
	q := target.Query()
	q.Set("at", item.Path) // The native Hub scopes WebSockets using the navigation address.
	target.RawQuery = q.Encode()
	client := &http.Client{
		Transport:     b.transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	dialCtx, endDial := context.WithTimeout(ctx, 5*time.Second)
	native, _, err := websocket.Dial(dialCtx, target.String(), &websocket.DialOptions{
		HTTPClient: client,
		HTTPHeader: http.Header{"Origin": {"http://" + up.hub}},
	})
	endDial()
	if err != nil {
		artideckLANUnavailable(w, r)
		return
	}
	defer native.CloseNow()
	browser, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer browser.CloseNow()
	for _, conn := range []*websocket.Conn{native, browser} {
		conn.SetReadLimit(16 << 20)
	}
	// Binding cancellation also closes these hijacked streams. Recheck project
	// access on each message, so a revoked workspace cannot keep using a socket.
	allowed := func() bool { return m.artideckLANSourceAllowed(b, item.source) }
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		defer cancel()
		copyArtideckLANMessages(ctx, browser, native, item, true, allowed)
	}()
	copyArtideckLANMessages(ctx, native, browser, item, false, allowed)
	cancel()
	<-stopped
}

func copyArtideckLANMessages(ctx context.Context, from, to *websocket.Conn, item artideckLANArtifact, outgoing bool, allowed func() bool) {
	ref := item.Kind + "/" + item.Slug
	for {
		kind, data, err := from.Read(ctx)
		if err != nil || !allowed() {
			return
		}
		if kind != websocket.MessageText || !artideckLANMessageAllowed(data, ref, outgoing) {
			continue
		}
		if err := to.Write(ctx, kind, data); err != nil {
			return
		}
	}
}

func artideckLANMessageAllowed(data []byte, ref string, outgoing bool) bool {
	var event struct {
		Type     string `json:"type"`
		Artifact string `json:"artifact"`
	}
	if json.Unmarshal(data, &event) != nil || event.Artifact != ref {
		return false
	}
	if outgoing {
		return slices.Contains([]string{"selection", "canvas-arrange", "slides-report", "whiteboard-update"}, event.Type)
	}
	return slices.Contains([]string{
		"change", "doc-comments", "doc-update", "doc-properties", "doc-status", "board-comments",
		"slides-comments", "storyboard-comments", "report-comments", "data-report-comments",
		"whiteboard-comments", "whiteboard-pages", "whiteboard-update", "arrange-result", "selection",
	}, event.Type)
}
