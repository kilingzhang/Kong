package genui

import (
	"errors"
	"html"
	"kong/internal/agentsvc/mcpapp"
	"strings"
	"testing"
)

func TestBuildDocumentWrapsFragment(t *testing.T) {
	doc, err := BuildDocument("<div class=\"viz-stat\">42</div>", "Revenue <Report> & \"More\"")
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.ID) != 24 {
		t.Errorf("id = %q", doc.ID)
	}
	if got, want := doc.URL(), Scheme+"://card/"+doc.ID+"/shell"; got != want {
		t.Errorf("URL = %q, want %q", got, want)
	}
	shell := doc.Shell
	for _, want := range []string{
		`sandbox="allow-scripts allow-forms"`,
		`data-srcdoc="`,
		`id="kong-card-frame"`,
		`kong-card-initialize`,
		// The shell must size the frame itself: the host sizes the outer
		// card, and a frame left at its default height paints nothing.
		`frame.style.height`,
		`Revenue &lt;Report&gt; &amp; &#34;More&#34;`,
	} {
		if !strings.Contains(shell, want) {
			t.Errorf("shell misses %q", want)
		}
	}
	readableShell := html.UnescapeString(shell)
	for _, want := range []string{
		`frame-src 'self'`,
		`connect-src 'self' blob: data:`,
	} {
		if !strings.Contains(readableShell, want) {
			t.Errorf("shell policy misses %q", want)
		}
	}
	fragmentDoc := html.UnescapeString(attributeValue(t, shell, "data-srcdoc"))
	for _, want := range []string{
		`<div class="viz-stat">42</div>`,
		`--font-size-base`,
		`window.openai`,
		`Content-Security-Policy`,
		`frame-src &#39;none&#39;`,
	} {
		if !strings.Contains(fragmentDoc, want) {
			t.Errorf("frame misses %q", want)
		}
	}
	if strings.Contains(shell, "</script><div") {
		t.Error("the fragment broke out of its attribute")
	}
}

func attributeValue(t *testing.T, tag, name string) string {
	t.Helper()
	at := strings.Index(tag, name+`="`)
	if at < 0 {
		t.Fatalf("attribute %q not found", name)
	}
	rest := tag[at+len(name)+2:]
	end := strings.Index(rest, `"`)
	if end < 0 {
		t.Fatalf("attribute %q is not closed", name)
	}
	return rest[:end]
}

func TestBuildDocumentRejectsDocuments(t *testing.T) {
	for _, fragment := range []string{
		"<!doctype html><p>x</p>",
		"<html><body>x</body></html>",
		"<head><title>x</title></head>",
		"<body class=\"x\">y</body>",
	} {
		if _, err := BuildDocument(fragment, ""); !errors.Is(err, ErrFragmentDocument) {
			t.Errorf("BuildDocument(%q) = %v", fragment, err)
		}
	}
}

func TestBuildDocumentAllowsTagNamesInText(t *testing.T) {
	if _, err := BuildDocument("<p>Write &lt;body&gt; in HTML.</p>", ""); err != nil {
		t.Fatalf("escaped tags were rejected: %v", err)
	}
}

func TestBuildDocumentRejectsEmptyAndOversize(t *testing.T) {
	if _, err := BuildDocument("  \n", ""); !errors.Is(err, ErrFragmentUndefined) {
		t.Errorf("empty fragment = %v", err)
	}
	if _, err := BuildDocument(strings.Repeat("a", MaxFragmentBytes+1), ""); !errors.Is(err, ErrFragmentTooLarge) {
		t.Errorf("oversize fragment = %v", err)
	}
}

func TestBuildDocumentThemedSetsColorScheme(t *testing.T) {
	dark, err := BuildDocumentThemed("<p>42</p>", "Dark", true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(dark.Shell, "html{color-scheme:dark}") || strings.Contains(dark.Shell, "color-scheme:light") {
		t.Fatalf("dark fragment shell does not carry the dark scheme: %s", dark.Shell)
	}
	darkFrame := html.UnescapeString(attributeValue(t, dark.Shell, "data-srcdoc"))
	if !strings.Contains(darkFrame, `style="color-scheme:dark"`) || !strings.Contains(darkFrame, `"theme":"dark"`) {
		t.Fatalf("dark fragment frame does not pin the dark theme")
	}
	light, err := BuildDocumentThemed("<p>42</p>", "Light", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(light.Shell, "html{color-scheme:light}") || strings.Contains(light.Shell, "color-scheme:dark") {
		t.Fatalf("light fragment shell does not carry the light scheme: %s", light.Shell)
	}
	lightFrame := html.UnescapeString(attributeValue(t, light.Shell, "data-srcdoc"))
	if !strings.Contains(lightFrame, `style="color-scheme:light"`) || !strings.Contains(lightFrame, `"theme":"light"`) {
		t.Fatalf("light fragment frame does not pin the light theme")
	}
	app, err := BuildMcpAppShell(McpAppShellOptions{AppHTML: "<!doctype html><p>app</p>", Title: "App", Proof: "p", Dark: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(app.Shell, "html{color-scheme:dark}") || strings.Contains(app.Shell, "color-scheme:light") {
		t.Fatalf("dark MCP app shell does not carry the dark scheme: %s", app.Shell)
	}
	if !strings.Contains(app.Shell, `const THEME = "dark";`) {
		t.Fatalf("dark MCP app shell does not inject the dark theme constant")
	}
}

// The shell sizes the frame from the height the card reports. If the card
// measured the document element, its scroll height would include the frame
// viewport and the frame could grow but never shrink.
func TestBuildDocumentMeasuresBodyHeight(t *testing.T) {
	doc, err := BuildDocument("<p>42</p>", "Height")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"html,body{margin:0;overflow:hidden;background:transparent}",
		"flushHeight",
		"kong-card-ready",
	} {
		if !strings.Contains(doc.Shell, want) {
			t.Errorf("card shell misses %q", want)
		}
	}
	frame := html.UnescapeString(attributeValue(t, doc.Shell, "data-srcdoc"))
	for _, want := range []string{
		"globalThis.innerWidth <= 0",
		"body.scrollHeight + mt",
		"rect.bottom + scrollY",
		"overflow-y: hidden;",
		"display: flow-root;",
		"kong-card-ready",
	} {
		if !strings.Contains(frame, want) {
			t.Errorf("card frame misses %q", want)
		}
	}
	if strings.Contains(frame, "documentElement?.scrollHeight") {
		t.Error("card frame measures the viewport through the document element")
	}
}

func TestBuildMcpAppShellEmbedsAppAndHandshake(t *testing.T) {
	app := `<!doctype html><html><body><p>It's an app</p></body></html>`
	doc, err := BuildMcpAppShell(McpAppShellOptions{
		AppHTML: app,
		Title:   "Weather <now>",
		Proof:   `p"<1`,
		Allow:   "camera; microphone",
	})
	if err != nil {
		t.Fatal(err)
	}
	shell := doc.Shell
	for _, want := range []string{
		`data-kong-mcp-app`,
		`sandbox="allow-scripts allow-forms"`,
		`allow="camera; microphone"`,
		`const PROOF = "p\"\u003c1";`,
		`const DEFAULT_HEIGHT = 320;`,
		`const THEME = "light";`,
		`flushHeight`,
		`kongMcpSetDisplayMode`,
		`mode === "fullscreen"`,
		`Weather &lt;now&gt;`,
	} {
		if !strings.Contains(shell, want) {
			t.Errorf("shell misses %q", want)
		}
	}
	if strings.Contains(shell, `%PROOF%`) || strings.Contains(shell, `%DEFAULT_HEIGHT%`) || strings.Contains(shell, `%THEME%`) {
		t.Error("shell keeps a placeholder")
	}
	// The app document rides in the frame's srcdoc attribute, escaped.
	if !strings.Contains(shell, "data-srcdoc=\"") || strings.Contains(shell, app) {
		t.Error("app document is not embedded as an escaped srcdoc")
	}
	if strings.Contains(shell, "It's an app") {
		t.Error("app document was not attribute-escaped")
	}
}

func TestBuildMcpAppShellRejectsBadInput(t *testing.T) {
	if _, err := BuildMcpAppShell(McpAppShellOptions{AppHTML: " ", Proof: "p"}); !errors.Is(err, ErrFragmentUndefined) {
		t.Errorf("empty app = %v", err)
	}
	if _, err := BuildMcpAppShell(McpAppShellOptions{AppHTML: strings.Repeat("a", mcpapp.MaxHTMLBytes+1), Proof: "p"}); !errors.Is(err, ErrFragmentTooLarge) {
		t.Errorf("oversize app = %v", err)
	}
	if _, err := BuildMcpAppShell(McpAppShellOptions{AppHTML: "<p>x</p>", Proof: " "}); err == nil {
		t.Error("missing proof was accepted")
	}
}
