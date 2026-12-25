//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
)

// conditionalMethodPrefixes are served only when the host has the matching
// capability (desktop sharing backend, resource protection).
var conditionalMethodPrefixes = []string{"remotehost.", "portfwd.", "mesh.wol.wake", "resource.protection."}

func TestEveryDeclaredMethodIsServed(t *testing.T) {
	dir, sock := shortTempDir(t)
	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: dir, SocketPath: sock, DisableMCPHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(cfg, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if st, pErr := daemonctl.ProbeStatus(ctx, cfg.SocketPath); pErr == nil && st.Running {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	served := map[string]bool{}
	for _, m := range srv.servedMethods() {
		served[m.Name] = true
	}
	for _, m := range kongproto.Methods() {
		if served[m.Name] {
			continue
		}
		conditional := false
		for _, p := range conditionalMethodPrefixes {
			conditional = conditional || strings.HasPrefix(m.Name, p)
		}
		if !conditional {
			t.Errorf("%q is declared but no handler or router serves it; delete the entry or bind a handler", m.Name)
		}
	}

	// A prefix router answers for every method under its prefix, so being
	// served does not prove that a case handles the method. The payload is a
	// JSON string, which no handler accepts, and the context is already over:
	// nothing gets to do its work.
	over, stop := context.WithCancel(ctx)
	stop()
	local := kongproto.Principal{Transport: "internal"}
	caller := newTestConn("method-table", local, nil).cl
	for _, m := range srv.servedMethods() {
		srv.mu.Lock()
		_, registered := srv.goMethods[m.Name]
		srv.mu.Unlock()
		if registered || builtinMethods[m.Name] {
			continue
		}
		if _, apiErr := srv.dispatchMethod(over, caller, local, m.Name, json.RawMessage(`"no handler takes this"`)); apiErr != nil && apiErr.Code == kongproto.ErrCodeMethodNotFound {
			t.Errorf("%q reaches its router but no case handles it: %s", m.Name, apiErr.Message)
		}
	}

	docs := srv.allMethodDocs()
	if len(docs) != len(served) {
		t.Fatalf("help lists %d methods, server serves %d", len(docs), len(served))
	}
	if _, apiErr := srv.dispatchMethod(ctx, nil, kongproto.Principal{}, "no.such.method", nil); apiErr == nil || apiErr.Code != kongproto.ErrCodeMethodNotFound {
		t.Fatalf("undeclared method dispatch = %+v, want method_not_found", apiErr)
	}
}
