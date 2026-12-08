//go:build !ios && !android

package kongd

import (
	"fmt"
	"kong/internal/kongproto"
	"strings"
)

func (s *Server) allMethodDocs() []kongproto.MethodDoc {
	served := s.servedMethods()
	docs := make([]kongproto.MethodDoc, 0, len(served))
	for _, m := range served {
		docs = append(docs, kongproto.MethodDoc{
			Name:        m.Name,
			Description: m.Description,
			Ordered:     m.Ordered,
		})
	}
	return docs
}

func (s *Server) buildHelpObject() map[string]any {
	return map[string]any{
		"protocol":            kongproto.ControlProtocol,
		"api_min_revision":    kongproto.MinAPIRevision,
		"api_server_revision": kongproto.CurrentAPIRevision,
		"methods":             s.allMethodDocs(),
	}
}

func (s *Server) renderLLMsTxt() string {
	var b strings.Builder
	b.WriteString("# Kong Server API Reference\n\n")
	fmt.Fprintf(&b, "- Control WebSocket: `GET /api/control` (subprotocol `%s`, API revisions `%d..%d`)\n", kongproto.ControlProtocol, kongproto.MinAPIRevision, kongproto.CurrentAPIRevision)

	b.WriteString("## Control Methods\n\n")
	for _, m := range s.allMethodDocs() {
		ord := ""
		if m.Ordered {
			ord = " *(ordered)*"
		}
		fmt.Fprintf(&b, "### `%s`%s\n\n%s\n\n", m.Name, ord, m.Description)
	}
	return b.String()
}
