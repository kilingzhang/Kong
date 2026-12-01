//go:build !ios && !android

package kongd

import (
	"strings"
	"testing"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/transport/netproxy"
)

func TestNodeConfigProxyValidationStatusAndSubprocessEnv(t *testing.T) {
	orig := netproxy.CurrentConfig()
	t.Cleanup(func() { netproxy.ApplyConfig(orig) })

	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir(), DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)

	// Invalid manual proxy URL is rejected.
	bad := srv.RedactedNodeConfig()
	bad.Proxy = kongproto.NodeProxyConfig{Mode: kongproto.ProxyModeManual, URL: "ftp://127.0.0.1:21"}
	if _, apiErr := srv.updateNodeConfig(t.Context(), bad); apiErr == nil {
		t.Fatal("expected invalid manual proxy URL to be rejected")
	}

	// Valid manual proxy URL is normalized, applied globally, reported in ServerStatus, and injected into subprocess envs.
	manual := srv.RedactedNodeConfig()
	manual.Proxy = kongproto.NodeProxyConfig{
		Mode:    kongproto.ProxyModeManual,
		URL:     "127.0.0.1:7890",
		NoProxy: "internal.example",
	}
	saved, apiErr := srv.updateNodeConfig(t.Context(), manual)
	if apiErr != nil {
		t.Fatalf("updateNodeConfig(manual): %v", apiErr)
	}
	if saved.Proxy.URL != "http://127.0.0.1:7890" {
		t.Fatalf("saved proxy URL = %q, want http://127.0.0.1:7890", saved.Proxy.URL)
	}

	srv.mu.Lock()
	st := srv.statusLocked(nil)
	srv.mu.Unlock()
	if st.Proxy == nil || !st.Proxy.Active || st.Proxy.Mode != kongproto.ProxyModeManual || st.Proxy.ProxyURL != "http://127.0.0.1:7890" {
		t.Fatalf("unexpected ServerStatus.Proxy: %+v", st.Proxy)
	}

	lookupEnv := func(env []string, key string) string {
		prefix := key + "="
		for _, kv := range env {
			if strings.HasPrefix(kv, prefix) {
				return strings.TrimPrefix(kv, prefix)
			}
		}
		return ""
	}
	extEnv := srv.extMgr.isolatedExtensionEnv("artideck", t.TempDir(), "/usr/bin/node", "", "", "timeline_card_only")
	if got := lookupEnv(extEnv, "HTTPS_PROXY"); got != "http://127.0.0.1:7890" {
		t.Fatalf("extension HTTPS_PROXY = %q, want http://127.0.0.1:7890", got)
	}
	if np := lookupEnv(extEnv, "NO_PROXY"); !strings.Contains(np, "internal.example") || !strings.Contains(np, "127.0.0.1") {
		t.Fatalf("extension NO_PROXY = %q", np)
	}
	agentEnv, _ := srv.agent.BuildBaseEnvironment(t.Context())
	if got := lookupEnv(agentEnv, "HTTPS_PROXY"); got != "http://127.0.0.1:7890" {
		t.Fatalf("agent HTTPS_PROXY = %q, want http://127.0.0.1:7890", got)
	}

	// Off mode strips proxy env from subprocesses and reports inactive.
	off := saved
	off.Proxy = kongproto.NodeProxyConfig{Mode: kongproto.ProxyModeOff}
	if _, apiErr := srv.updateNodeConfig(t.Context(), off); apiErr != nil {
		t.Fatalf("updateNodeConfig(off): %v", apiErr)
	}
	srv.mu.Lock()
	st = srv.statusLocked(nil)
	srv.mu.Unlock()
	if st.Proxy == nil || st.Proxy.Active || st.Proxy.Mode != kongproto.ProxyModeOff {
		t.Fatalf("unexpected off ServerStatus.Proxy: %+v", st.Proxy)
	}
	extEnvOff := srv.extMgr.isolatedExtensionEnv("artideck", t.TempDir(), "/usr/bin/node", "", "", "timeline_card_only")
	if got := lookupEnv(extEnvOff, "HTTPS_PROXY"); got != "" {
		t.Fatalf("off mode left extension HTTPS_PROXY=%q", got)
	}
}
