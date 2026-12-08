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
		"rpc_path":            kongproto.RPCPathPrefix + "<method>",
		"events_path":         kongproto.EventsPath,
		"api_min_revision":    kongproto.MinAPIRevision,
		"api_server_revision": kongproto.CurrentAPIRevision,
		"methods":             s.allMethodDocs(),
	}
}

func (s *Server) renderLLMsTxt() string {
	var b strings.Builder
	b.WriteString("# Kong Server API Reference\n\n")
	fmt.Fprintf(&b, "- Requests: `POST %s<method>` with the params as JSON; the reply is the result as JSON, or an error object with `code`, `message` and `status`. Header `%s` names the mesh node.\n", kongproto.RPCPathPrefix, kongproto.HeaderNode)
	fmt.Fprintf(&b, "- Events: `POST %s` with `{\"client_id\": ...}`; the reply streams one JSON value per line, a welcome first.\n\n", kongproto.EventsPath)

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
