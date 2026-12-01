package netproxy

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"kong/internal/kongproto"
)

func TestParseMacOSScutilProxyOutput(t *testing.T) {
	raw := `<dictionary> {
  ExceptionsList : <array> {
    0 : 10.0.0.0/8
    1 : localhost
    2 : *.internal.example
    3 : corp.example.com
  }
  ExcludeSimpleHostnames : 1
  HTTPEnable : 1
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7891
  HTTPSProxy : 127.0.0.1
  SOCKSEnable : 1
  SOCKSPort : 7892
  SOCKSProxy : 127.0.0.1
}`
	snap := parseMacOSScutilProxyOutput(raw)
	if snap.httpURL != "http://127.0.0.1:7890" {
		t.Fatalf("httpURL = %q, want http://127.0.0.1:7890", snap.httpURL)
	}
	if snap.httpsURL != "http://127.0.0.1:7891" {
		t.Fatalf("httpsURL = %q, want http://127.0.0.1:7891", snap.httpsURL)
	}
	if snap.socksURL != "socks5://127.0.0.1:7892" {
		t.Fatalf("socksURL = %q, want socks5://127.0.0.1:7892", snap.socksURL)
	}
	if !snap.excludeSimpleHostnames {
		t.Fatal("expected ExcludeSimpleHostnames=true")
	}
	wantEx := []string{"10.0.0.0/8", "localhost", "*.internal.example", "corp.example.com"}
	if !slices.Equal(snap.exceptions, wantEx) {
		t.Fatalf("exceptions = %v, want %v", snap.exceptions, wantEx)
	}
}

func TestParseWindowsProxySettings(t *testing.T) {
	snap := parseWindowsProxySettings("http=127.0.0.1:8080;https=127.0.0.1:8443;socks=127.0.0.1:1080", "localhost;*.corp.local;<local>")
	if snap.httpURL != "http://127.0.0.1:8080" || snap.httpsURL != "http://127.0.0.1:8443" || snap.socksURL != "socks5://127.0.0.1:1080" {
		t.Fatalf("unexpected windows snap: %+v", snap)
	}
	if !slices.Equal(snap.exceptions, []string{"localhost", "*.corp.local", "<local>"}) {
		t.Fatalf("exceptions = %v", snap.exceptions)
	}
	bare := parseWindowsProxySettings("127.0.0.1:7890", "")
	if bare.httpURL != "http://127.0.0.1:7890" || bare.httpsURL != "http://127.0.0.1:7890" {
		t.Fatalf("unexpected bare windows snap: %+v", bare)
	}
}

func TestResolveRequestProxyModesAndBypass(t *testing.T) {
	sys := systemProxySnapshot{
		httpURL:                "http://127.0.0.1:7890",
		httpsURL:               "http://127.0.0.1:7890",
		exceptions:             []string{"*.bypass.example", "exact.example.com"},
		excludeSimpleHostnames: true,
	}
	envProxy := func(r *http.Request) (*url.URL, error) {
		return url.Parse("http://env-proxy:8080")
	}
	mustReq := func(raw string) *http.Request {
		req, err := http.NewRequest(http.MethodGet, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		return req
	}

	// System mode routes public HTTPS via OS proxy.
	u, err := resolveRequestProxy(mustReq("https://registry.npmjs.org/artideck/latest"), kongproto.NodeProxyConfig{Mode: kongproto.ProxyModeSystem}, sys, envProxy)
	if err != nil || u == nil || u.String() != "http://127.0.0.1:7890" {
		t.Fatalf("system public proxy = %v, %v", u, err)
	}
	// System mode honors OS ExceptionsList and ExcludeSimpleHostnames.
	for _, bypassed := range []string{
		"http://127.0.0.1:27319/api",
		"http://localhost:8080/",
		"http://192.168.1.50:27319/",
		"http://100.64.0.10:8080/",
		"https://dev.tail123.ts.net/",
		"https://sub.bypass.example/file",
		"https://exact.example.com/file",
		"http://intranet/status",
	} {
		if got, err := resolveRequestProxy(mustReq(bypassed), kongproto.NodeProxyConfig{Mode: kongproto.ProxyModeSystem}, sys, envProxy); err != nil || got != nil {
			t.Fatalf("expected bypass for %s, got %v, %v", bypassed, got, err)
		}
	}

	// System mode falls back to env proxy when no OS proxy is enabled.
	u, err = resolveRequestProxy(mustReq("https://api.github.com/repos/Innei/artideck"), kongproto.NodeProxyConfig{Mode: kongproto.ProxyModeSystem}, systemProxySnapshot{}, envProxy)
	if err != nil || u == nil || u.String() != "http://env-proxy:8080" {
		t.Fatalf("system env fallback = %v, %v", u, err)
	}

	// Off mode forces direct even when OS and env proxies exist.
	u, err = resolveRequestProxy(mustReq("https://registry.npmjs.org/artideck/latest"), kongproto.NodeProxyConfig{Mode: kongproto.ProxyModeOff}, sys, envProxy)
	if err != nil || u != nil {
		t.Fatalf("off mode = %v, %v, want nil", u, err)
	}

	// Manual mode uses custom URL (including socks5) and respects NoProxy.
	manual := kongproto.NodeProxyConfig{Mode: kongproto.ProxyModeManual, URL: "socks5://127.0.0.1:1080", NoProxy: "internal.corp, *.skip.test"}
	u, err = resolveRequestProxy(mustReq("https://registry.npmjs.org/artideck/latest"), manual, sys, envProxy)
	if err != nil || u == nil || u.String() != "socks5://127.0.0.1:1080" {
		t.Fatalf("manual proxy = %v, %v", u, err)
	}
	u, err = resolveRequestProxy(mustReq("https://api.skip.test/v1"), manual, sys, envProxy)
	if err != nil || u != nil {
		t.Fatalf("manual NoProxy = %v, %v, want nil", u, err)
	}
}

func TestApplySubprocessEnvWithModes(t *testing.T) {
	base := []string{"PATH=/usr/bin", "HTTP_PROXY=http://old:1", "https_proxy=http://old:2", "ALL_PROXY=socks5://old:3", "NO_PROXY=old"}
	sys := systemProxySnapshot{httpURL: "http://127.0.0.1:7890", httpsURL: "http://127.0.0.1:7890", exceptions: []string{"*.corp.example"}}

	lookup := func(env []string, key string) string {
		prefix := key + "="
		for _, kv := range env {
			if strings.HasPrefix(kv, prefix) {
				return strings.TrimPrefix(kv, prefix)
			}
		}
		return ""
	}

	// Off mode strips all proxy env vars.
	offEnv := applySubprocessEnvWith(base, kongproto.NodeProxyConfig{Mode: kongproto.ProxyModeOff}, sys)
	for _, k := range proxyEnvKeys {
		if got := lookup(offEnv, k); got != "" {
			t.Fatalf("off mode left %s=%q", k, got)
		}
	}

	// System mode injects detected OS proxy + merged NO_PROXY.
	sysEnv := applySubprocessEnvWith([]string{"PATH=/usr/bin"}, kongproto.NodeProxyConfig{Mode: kongproto.ProxyModeSystem}, sys)
	if got := lookup(sysEnv, "HTTPS_PROXY"); got != "http://127.0.0.1:7890" {
		t.Fatalf("system HTTPS_PROXY = %q", got)
	}
	if got := lookup(sysEnv, "http_proxy"); got != "http://127.0.0.1:7890" {
		t.Fatalf("system http_proxy = %q", got)
	}
	if np := lookup(sysEnv, "NO_PROXY"); !strings.Contains(np, "127.0.0.1") || !strings.Contains(np, ".corp.example") {
		t.Fatalf("system NO_PROXY = %q", np)
	}

	// Manual mode injects manual URL and user bypasses.
	manEnv := applySubprocessEnvWith(base, kongproto.NodeProxyConfig{Mode: kongproto.ProxyModeManual, URL: "socks5://127.0.0.1:1080", NoProxy: "foo.internal"}, sys)
	if got := lookup(manEnv, "ALL_PROXY"); got != "socks5://127.0.0.1:1080" {
		t.Fatalf("manual ALL_PROXY = %q", got)
	}
	if got := lookup(manEnv, "HTTP_PROXY"); got != "" {
		t.Fatalf("manual socks5 should not set HTTP_PROXY, got %q", got)
	}
	if np := lookup(manEnv, "NO_PROXY"); !strings.Contains(np, "foo.internal") || !strings.Contains(np, "localhost") {
		t.Fatalf("manual NO_PROXY = %q", np)
	}
}

func TestValidateManualURLAndRedaction(t *testing.T) {
	if got, err := ValidateManualURL("127.0.0.1:7890"); err != nil || got != "http://127.0.0.1:7890" {
		t.Fatalf("bare host:port = %q, %v", got, err)
	}
	if got, err := ValidateManualURL("socks5://127.0.0.1:1080"); err != nil || got != "socks5://127.0.0.1:1080" {
		t.Fatalf("socks5 = %q, %v", got, err)
	}
	if _, err := ValidateManualURL("ftp://127.0.0.1:21"); err == nil {
		t.Fatal("accepted unsupported ftp scheme")
	}
	if _, err := ValidateManualURL("http://127.0.0.1:99999"); err == nil {
		t.Fatal("accepted invalid port")
	}
	st := computeEffectiveStatus(kongproto.NodeProxyConfig{Mode: kongproto.ProxyModeManual, URL: "http://user:secret@127.0.0.1:7890"}, systemProxySnapshot{}, nil)
	if !st.Active || st.ProxyURL != "http://127.0.0.1:7890" {
		t.Fatalf("effective status did not redact credentials: %+v", st)
	}
}
