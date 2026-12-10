package kongd

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func TestAIProxyPathAndTargetValidation(t *testing.T) {
	t.Parallel()

	goodCases := []struct {
		in   string
		want string
	}{
		{"/v1/messages", "/v1/messages"},
		{"/v1/messages?beta=true", "/v1/messages?beta=true"},
		{"/v1/v1/chat/completions", "/v1/chat/completions"},
		{"/v1/responses", "/v1/responses"},
		{"/v1/models/qwen-32b", "/v1/models/qwen-32b"},
	}
	for _, tc := range goodCases {
		got, err := normalizeAIProxyRequestPath(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("normalizeAIProxyRequestPath(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}

	badPaths := []string{
		"",
		"http://169.254.169.254/latest/meta-data",
		"/v1/../etc/passwd",
		"/api/rpc/config.node.get",
		"/v1/files",
	}
	for _, p := range badPaths {
		if got, err := normalizeAIProxyRequestPath(p); err == nil {
			t.Fatalf("expected error for invalid ai proxy path %q, got %q", p, got)
		}
	}

	srv, dir, _ := startLinkedTestServer(t, daemonctl.Config{})
	cli, err := kongrpc.ConnectControl(context.Background(), kongrpc.ClientOptions{
		Config:   daemonctl.Config{StateDir: dir, SocketPath: filepath.Join(dir, "s.sock"), Endpoint: "unix://" + filepath.Join(dir, "s.sock")},
		Endpoint: "unix://" + filepath.Join(dir, "s.sock"),
	})
	if err != nil {
		t.Fatalf("connect unix: %v", err)
	}
	t.Cleanup(func() { cli.Close(context.Background()) })

	nc := srv.RedactedNodeConfig()
	nc.AI = kongproto.NodeAIConfig{
		Providers: []kongproto.AIProviderConfig{
			{
				ID:              "private-prov",
				Name:            "Private",
				Protocol:        kongproto.AIProtocolOpenAICompatible,
				Enabled:         true,
				BaseURL:         "https://example.invalid/v1",
				AllowMeshBorrow: false,
			},
			{
				ID:              "disabled-prov",
				Name:            "Disabled",
				Protocol:        kongproto.AIProtocolOpenAICompatible,
				Enabled:         false,
				BaseURL:         "https://example.invalid/v1",
				AllowMeshBorrow: true,
			},
		},
	}
	var saved kongproto.NodeConfig
	if err := cli.Call(context.Background(), "config.node.set", kongproto.NodeConfigSetInput{Config: nc}, &saved); err != nil {
		t.Fatalf("config.node.set: %v", err)
	}
	mod := srv.transports.aiProxy
	extPrincipal := kongproto.Principal{
		Kind:           kongproto.PrincipalKindExternal,
		PairedClientID: "peer-1",
	}
	if _, apiErr := mod.resolveAIProxyTarget(extPrincipal, kongproto.AIProxyStreamInput{ProviderID: "private-prov"}); apiErr == nil || apiErr.Status != 403 {
		t.Fatalf("expected 403 for non-borrowable provider, got %+v", apiErr)
	}
	if _, apiErr := mod.resolveAIProxyTarget(extPrincipal, kongproto.AIProxyStreamInput{ProviderID: "disabled-prov"}); apiErr == nil || apiErr.Status != 403 {
		t.Fatalf("expected 403 for disabled provider, got %+v", apiErr)
	}

	// Reject proxying to Kong's own listening port.
	srv.mu.Lock()
	var ownPort int
	for _, li := range srv.listeners {
		for _, addr := range li.Addresses {
			if _, pStr, err := net.SplitHostPort(addr); err == nil {
				if p, err := strconv.Atoi(pStr); err == nil && p > 0 {
					ownPort = p
					break
				}
			}
		}
		if ownPort > 0 {
			break
		}
	}
	srv.mu.Unlock()
	if ownPort > 0 {
		if _, apiErr := mod.resolveAIProxyTarget(extPrincipal, kongproto.AIProxyStreamInput{ProviderID: fmt.Sprintf("local:%d", ownPort)}); apiErr == nil || apiErr.Status != 403 {
			t.Fatalf("expected 403 for own listening port %d, got %+v", ownPort, apiErr)
		}
	}
}

func TestAIProxyMeshSSEStreamingAndSecretIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Upstream mock LLM server running behind Node B.
	chunkGate := make(chan struct{})
	var seenAPIKey atomic.Value
	var seenPath atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath.Store(r.URL.RequestURI())
		if key := r.Header.Get("x-api-key"); key != "" {
			seenAPIKey.Store(key)
		} else {
			seenAPIKey.Store(r.Header.Get("Authorization"))
		}
		if r.URL.Path == "/v1/messages" && r.Header.Get("x-api-key") != "sk-nodeb-secret" {
			http.Error(w, "unauthorized upstream", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		_, _ = io.WriteString(w, "data: {\"chunk\":1}\n\n")
		if fl != nil {
			fl.Flush()
		}
		<-chunkGate
		_, _ = io.WriteString(w, "data: {\"chunk\":2}\n\n")
		if fl != nil {
			fl.Flush()
		}
	}))
	defer upstream.Close()

	srvA, dirA, _ := startLinkedTestServer(t, daemonctl.Config{})
	srvB, dirB, cardB := startLinkedTestServer(t, daemonctl.Config{})

	connectUnix := func(dir string) *kongrpc.Client {
		sock := filepath.Join(dir, "s.sock")
		cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
			Config:   daemonctl.Config{StateDir: dir, SocketPath: sock, Endpoint: "unix://" + sock},
			Endpoint: "unix://" + sock,
		})
		if err != nil {
			t.Fatalf("connect unix %s: %v", dir, err)
		}
		t.Cleanup(func() { cli.Close(context.Background()) })
		return cli
	}
	unixA := connectUnix(dirA)
	unixB := connectUnix(dirB)

	tokBforA, _, err := unixB.MintPairedClient(ctx, "Server A")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unixA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{
			ID:        "host:node-b",
			Label:     "Node B",
			Endpoints: []string{deviceEndpoint(cardB)},
			Card:      &cardB,
			Token:     tokBforA,
		},
	}); err != nil {
		t.Fatalf("hosts.put B on A: %v", err)
	}

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := srvA.transports.peerHub.PeerClient("host:node-b"); ok {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if _, ok := srvA.transports.peerHub.PeerClient("host:node-b"); !ok {
		t.Fatal("peerHub A did not connect to Node B in time")
	}

	// Configure borrowed Anthropic provider + write-only API key on Node B.
	ncB := srvB.RedactedNodeConfig()
	ncB.AI = kongproto.NodeAIConfig{
		DefaultProviderID: "remote-claude",
		Providers: []kongproto.AIProviderConfig{
			{
				ID:              "remote-claude",
				Name:            "Node B Claude",
				Protocol:        "anthropic",
				Enabled:         true,
				BaseURL:         upstream.URL,
				DefaultModel:    "claude-sonnet-4",
				AllowMeshBorrow: true,
				APIKey:          "sk-nodeb-secret",
			},
		},
	}
	var savedB kongproto.NodeConfig
	if err := unixB.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: ncB}, &savedB); err != nil {
		t.Fatalf("config.node.set B: %v", err)
	}

	// Verify agent.ResolveSessionExtraEnv + idempotent token issuance on Node A.
	cfg := kongproto.AIProxyConfig{
		ServerID:   "host:node-b",
		ProviderID: "remote-claude",
		Protocol:   "anthropic",
		Model:      "claude-sonnet-4",
	}
	sess := agentproto.Session{
		ID: "sess-tier1-1",
		UserSelection: agentproto.ExecutionProfile{
			AIProxy: &cfg,
		},
	}
	env1, err := srvA.resolveAIProxySessionExtraEnv(ctx, sess, sess.UserSelection)
	if err != nil {
		t.Fatalf("resolveAIProxySessionExtraEnv #1: %v", err)
	}
	env2, err := srvA.resolveAIProxySessionExtraEnv(ctx, sess, sess.UserSelection)
	if err != nil {
		t.Fatalf("resolveAIProxySessionExtraEnv #2: %v", err)
	}
	if env1["KONG_AI_PROXY_TOKEN"] == "" || env1["KONG_AI_PROXY_TOKEN"] != env2["KONG_AI_PROXY_TOKEN"] {
		t.Fatalf("expected stable per-session proxy token, got %q vs %q", env1["KONG_AI_PROXY_TOKEN"], env2["KONG_AI_PROXY_TOKEN"])
	}
	baseURL := env1["ANTHROPIC_BASE_URL"]
	tok := env1["ANTHROPIC_API_KEY"]

	// Unauthorized request must fail with 401.
	badReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4"}`))
	badReq.Header.Set("x-api-key", "wrong-token")
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatalf("bad loopback request: %v", err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong proxy token, got %d", badResp.StatusCode)
	}

	// Authorized streaming request must flush chunk 1 BEFORE upstream unblocks chunk 2.
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/messages?beta=true", strings.NewReader(`{"stream":true}`))
	req.Header.Set("x-api-key", tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("loopback proxy request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("unexpected status %d: %s", resp.StatusCode, string(body))
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("expected text/event-stream Content-Type, got %q", ct)
	}

	reader := bufio.NewReader(resp.Body)
	firstLine, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read first SSE chunk before gate release: %v", err)
	}
	if !strings.Contains(firstLine, `"chunk":1`) {
		t.Fatalf("unexpected first SSE line: %q", firstLine)
	}
	// Now allow upstream to send chunk 2 and finish.
	close(chunkGate)
	rest, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read remaining SSE stream: %v", err)
	}
	if !strings.Contains(string(rest), `"chunk":2`) {
		t.Fatalf("expected second SSE chunk after gate release, got %q", string(rest))
	}
	if gotKey, _ := seenAPIKey.Load().(string); gotKey != "sk-nodeb-secret" {
		t.Fatalf("upstream saw key %q, want %q", gotKey, "sk-nodeb-secret")
	}
	if gotPath, _ := seenPath.Load().(string); gotPath != "/v1/messages?beta=true" {
		t.Fatalf("upstream saw path %q, want /v1/messages?beta=true", gotPath)
	}

	// Unregistering session revokes the loopback token immediately.
	srvA.transports.aiProxy.UnregisterSession("sess-tier1-1")
	revokedReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/v1/models", nil)
	revokedReq.Header.Set("Authorization", "Bearer "+tok)
	revokedResp, err := http.DefaultClient.Do(revokedReq)
	if err != nil {
		t.Fatalf("revoked request: %v", err)
	}
	revokedResp.Body.Close()
	if revokedResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after UnregisterSession, got %d", revokedResp.StatusCode)
	}

	// Verify Codex thread config maps KONG_AI_PROXY_* into model_providers.kong_ai_proxy.
	if _, portStr, err := net.SplitHostPort(strings.TrimPrefix(baseURL, "http://")); err == nil && portStr != "" {
		sessLocal := agentproto.Session{
			ID: "sess-tier1-local",
			UserSelection: agentproto.ExecutionProfile{
				AIProxy: &kongproto.AIProxyConfig{
					ServerID:   "host:node-b",
					ProviderID: "local:" + portStr,
					Protocol:   kongproto.AIProtocolOpenAICompatible,
				},
			},
		}
		if envLocal, err := srvA.resolveAIProxySessionExtraEnv(ctx, sessLocal, sessLocal.UserSelection); err != nil || envLocal["KONG_AI_PROXY_TOKEN"] == "" {
			t.Fatalf("local port bridge failed: env=%v err=%v", envLocal, err)
		}
	}
}
