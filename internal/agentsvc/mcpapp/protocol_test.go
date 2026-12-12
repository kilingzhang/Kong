package mcpapp

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestReadCSPKeepsOnlySchemeQualifiedDomains(t *testing.T) {
	raw := json.RawMessage(`{
		"connectDomains": ["https://api.weather.test", "*.example.com", "https://*.example.com:8443", "http://ok.test", "wss://socket.test", "javascript:alert(1)", "https://bad.test/path", 42],
		"resourceDomains": ["https://cdn.weather.test"],
		"frameDomains": [],
		"baseUriDomains": ["https://weather.test"]
	}`)
	csp := ReadCSP(raw)
	if csp == nil {
		t.Fatal("expected a CSP")
	}
	want := []string{"https://api.weather.test", "https://*.example.com:8443", "http://ok.test", "wss://socket.test"}
	if len(csp.ConnectDomains) != len(want) {
		t.Fatalf("connect domains = %v, want %v", csp.ConnectDomains, want)
	}
	for i, domain := range want {
		if csp.ConnectDomains[i] != domain {
			t.Fatalf("connect domain %d = %q, want %q", i, csp.ConnectDomains[i], domain)
		}
	}
	if len(csp.FrameDomains) != 0 {
		t.Fatalf("empty frame domains should stay empty, got %v", csp.FrameDomains)
	}
	if got := ReadCSP(json.RawMessage(`{"connectDomains":["https://bad.test/path"]}`)); got != nil {
		t.Fatalf("a policy with no valid domains should read as nil, got %+v", got)
	}
}

func TestContentSecurityPolicy(t *testing.T) {
	policy := ContentSecurityPolicy(nil)
	for _, want := range []string{
		"default-src 'none'",
		"connect-src 'none'",
		"frame-src blob:",
		"base-uri 'none'",
		"form-action 'none'",
		"object-src 'none'",
	} {
		if !strings.Contains(policy, want) {
			t.Fatalf("default policy %q missing %q", policy, want)
		}
	}
	csp := &CSP{
		ConnectDomains:  []string{"https://api.weather.test"},
		ResourceDomains: []string{"https://cdn.weather.test"},
		FrameDomains:    []string{"https://frame.weather.test"},
		BaseURIDomains:  []string{"https://weather.test"},
	}
	policy = ContentSecurityPolicy(csp)
	for _, want := range []string{
		"script-src 'unsafe-inline' https://cdn.weather.test",
		"connect-src https://api.weather.test",
		"frame-src blob: https://frame.weather.test",
		"base-uri https://weather.test",
	} {
		if !strings.Contains(policy, want) {
			t.Fatalf("policy %q missing %q", policy, want)
		}
	}
}

func TestInjectCSPSitsAfterDoctype(t *testing.T) {
	html := "<!DOCTYPE html>\n<html><head></head><body>app</body></html>"
	got := InjectCSP(html, &CSP{ConnectDomains: []string{"https://api.test"}})
	if !strings.HasPrefix(got, "<!DOCTYPE html><meta http-equiv=\"Content-Security-Policy\" content=\"") {
		t.Fatalf("meta tag should follow the doctype:\n%s", got)
	}
	if !strings.Contains(got, "connect-src https://api.test") {
		t.Fatalf("policy missing connect domain:\n%s", got)
	}

	got = InjectCSP("<div>fragment</div>", nil)
	if !strings.HasPrefix(got, "<!doctype html><meta http-equiv=\"Content-Security-Policy\"") {
		t.Fatalf("a document without a doctype should get one:\n%s", got)
	}
}

func TestInjectThemeBootstrapFollowsCapturedPrefix(t *testing.T) {
	html := InjectCSP("<!doctype html><html><head><title>x</title></head><body></body></html>", nil)
	got := InjectThemeBootstrap(html)
	cspAt := strings.Index(got, `http-equiv="Content-Security-Policy"`)
	themeAt := strings.Index(got, `color-scheme`)
	if cspAt < 0 || themeAt < 0 || themeAt < cspAt {
		t.Fatalf("theme bootstrap should follow the CSP meta tag:\n%s", got)
	}
	if !strings.Contains(got, "ui/notifications/host-context-changed") {
		t.Fatal("theme bootstrap should listen for host context changes")
	}
}

func TestInjectCookieBootstrapFollowsCapturedPrefix(t *testing.T) {
	got := InjectCookieBootstrap(`<meta http-equiv="Content-Security-Policy" content="default-src 'none'"><p>x</p>`)
	if !strings.HasPrefix(got, `<meta http-equiv="Content-Security-Policy" content="default-src 'none'"><script>`) {
		t.Fatalf("cookie bootstrap should follow the CSP meta tag:\n%s", got)
	}
	if !strings.Contains(got, `document,"cookie"`) {
		t.Fatal("cookie bootstrap missing")
	}
}

func TestInjectDocumentBootstrapEscapesProof(t *testing.T) {
	got := InjectDocumentBootstrap("<!doctype html><html><body>app</body></html>", `p"<script>`)
	if !strings.Contains(got, `kong:"kong-mcp-app-document"`) {
		t.Fatalf("bootstrap should name the document message:\n%s", got)
	}
	if strings.Contains(got, `proof:"p"<script>"`) {
		t.Fatalf("proof must be escaped inside the inline script:\n%s", got)
	}
	if !strings.Contains(got, "proof:\"p\\\"\\u003cscript\\u003e\"") {
		t.Fatalf("escaped proof missing:\n%s", got)
	}
	if !strings.Contains(got, "new MessageChannel()") || !strings.Contains(got, "kong-mcp-app-document-check") {
		t.Fatal("document bootstrap should bind a port to the live document")
	}
}

func TestClampHeight(t *testing.T) {
	cases := []struct {
		in   float64
		want int
	}{
		{0, MinHeight},
		{79.4, MinHeight},
		{80, MinHeight},
		{320.6, 321},
		{2000, MaxHeight},
		{9000, MaxHeight},
	}
	for _, tc := range cases {
		if got := ClampHeight(tc.in); got != tc.want {
			t.Fatalf("ClampHeight(%v) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestToolResourceURIPrefersUIMeta(t *testing.T) {
	meta := json.RawMessage(`{"ui":{"resourceUri":"ui://weather/dashboard"},"ui/resourceUri":"ui://deprecated/x"}`)
	if got := ToolResourceURI(meta); got != "ui://weather/dashboard" {
		t.Fatalf("resource URI = %q", got)
	}
	meta = json.RawMessage(`{"ui/resourceUri":"ui://deprecated/x"}`)
	if got := ToolResourceURI(meta); got != "ui://deprecated/x" {
		t.Fatalf("deprecated resource URI = %q", got)
	}
	meta = json.RawMessage(`{"ui":{"resourceUri":"https://not-a-ui-resource"}}`)
	if got := ToolResourceURI(meta); got != "" {
		t.Fatalf("non ui:// URI should be rejected, got %q", got)
	}
}

func TestToolCallableByApp(t *testing.T) {
	cases := []struct {
		meta string
		want bool
	}{
		{`{}`, true},
		{`{"ui":{"visibility":["model","app"]}}`, true},
		{`{"ui":{"visibility":["app"]}}`, true},
		{`{"ui":{"visibility":["model"]}}`, false},
		{`{"ui":{"visibility":[]}}`, false},
	}
	for _, tc := range cases {
		if got := ToolCallableByApp(json.RawMessage(tc.meta)); got != tc.want {
			t.Fatalf("ToolCallableByApp(%s) = %v, want %v", tc.meta, got, tc.want)
		}
	}
}

func TestReadDocument(t *testing.T) {
	uri := "ui://weather/dashboard"
	text := "<!doctype html><html><body>sun</body></html>"
	contents := []ResourceContent{
		{URI: "ui://other", MimeType: MIMEType, Text: &text},
		{URI: uri, MimeType: "text/plain", Text: &text},
		{URI: uri, MimeType: "text/html; profile=mcp-app", Text: &text, Meta: json.RawMessage(`{"ui":{"csp":{"connectDomains":["https://api.weather.test"]},"prefersBorder":true}}`)},
	}
	html, ui, err := ReadDocument(contents, uri)
	if err != nil || html != text {
		t.Fatalf("ReadDocument = %q, %v", html, err)
	}
	if ui == nil || ui.CSP == nil || len(ui.CSP.ConnectDomains) != 1 || ui.PrefersBorder == nil || !*ui.PrefersBorder {
		t.Fatalf("ui meta = %+v", ui)
	}

	blob := base64.StdEncoding.EncodeToString([]byte(text))
	html, _, err = ReadDocument([]ResourceContent{{URI: uri, MimeType: MIMEType, Blob: &blob}}, uri)
	if err != nil || html != text {
		t.Fatalf("blob document = %q, %v", html, err)
	}

	if _, _, err := ReadDocument(nil, uri); err != ErrDocumentMissing {
		t.Fatalf("missing document error = %v", err)
	}
	huge := strings.Repeat("x", MaxHTMLBytes+1)
	if _, _, err := ReadDocument([]ResourceContent{{URI: uri, MimeType: MIMEType, Text: &huge}}, uri); err != ErrDocumentTooLarge {
		t.Fatalf("oversize document error = %v", err)
	}
}

func TestAllowAttribute(t *testing.T) {
	if got := AllowAttribute(nil); got != "" {
		t.Fatalf("nil permissions = %q", got)
	}
	p := &Permissions{Camera: true, ClipboardWrite: true}
	if got := AllowAttribute(p); got != "camera; clipboard-write" {
		t.Fatalf("allow = %q", got)
	}
}
