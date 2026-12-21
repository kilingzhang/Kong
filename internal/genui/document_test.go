package genui

import (
	"errors"
	"html"
	"kong/internal/agentsvc/mcpapp"
	"strings"
	"testing"
)

func TestBuildDocumentWrapsFragment(t *testing.T) {
	doc, err := BuildDocument("<div class=\"viz-stat\">42</div>", DocumentOptions{Title: "Revenue <Report> & \"More\""})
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
		if _, err := BuildDocument(fragment, DocumentOptions{}); !errors.Is(err, ErrFragmentDocument) {
			t.Errorf("BuildDocument(%q) = %v", fragment, err)
		}
	}
}

func TestBuildDocumentAllowsTagNamesInText(t *testing.T) {
	if _, err := BuildDocument("<p>Write &lt;body&gt; in HTML.</p>", DocumentOptions{}); err != nil {
		t.Fatalf("escaped tags were rejected: %v", err)
	}
}

func TestBuildDocumentRejectsEmptyAndOversize(t *testing.T) {
	if _, err := BuildDocument("  \n", DocumentOptions{}); !errors.Is(err, ErrFragmentUndefined) {
		t.Errorf("empty fragment = %v", err)
	}
	if _, err := BuildDocument(strings.Repeat("a", MaxFragmentBytes+1), DocumentOptions{}); !errors.Is(err, ErrFragmentTooLarge) {
		t.Errorf("oversize fragment = %v", err)
	}
}

func TestBuildDocumentSetsColorScheme(t *testing.T) {
	dark, err := BuildDocument("<p>42</p>", DocumentOptions{Title: "Dark", Dark: true})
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
	light, err := BuildDocument("<p>42</p>", DocumentOptions{Title: "Light", Dark: false})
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

// A card's base text follows Kong's chat text size, within readable bounds,
// so a larger text setting also enlarges cards on a phone.
func TestBuildDocumentFollowsFontSize(t *testing.T) {
	for _, tc := range []struct {
		size int
		want string
	}{
		{0, `style="color-scheme:light"`},
		{17, `style="color-scheme:light;--font-size-base:17px"`},
		{4, `style="color-scheme:light;--font-size-base:11px"`},
		{60, `style="color-scheme:light;--font-size-base:24px"`},
	} {
		doc, err := BuildDocument("<p>42</p>", DocumentOptions{FontSize: tc.size})
		if err != nil {
			t.Fatal(err)
		}
		frame := html.UnescapeString(attributeValue(t, doc.Shell, "data-srcdoc"))
		if !strings.Contains(frame, tc.want) {
			t.Errorf("font size %d: frame misses %s", tc.size, tc.want)
		}
	}
}

// The shell sizes the frame from the height the card reports. If the card
// measured the document element, its scroll height would include the frame
// viewport and the frame could grow but never shrink.
func TestBuildDocumentMeasuresBodyHeight(t *testing.T) {
	doc, err := BuildDocument("<p>42</p>", DocumentOptions{Title: "Height"})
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

// A card is read on a phone about 340px wide: the frame keeps a fragment's
// outer blocks and media inside the card, and puts tables into a box that
// scrolls sideways, rather than letting the card grow wider than the screen
// or crushing table words into letters. preview_html's WebKit checks the
// layout; this keeps the rules from being dropped.
func TestBuildDocumentKeepsWideContentInsideTheCard(t *testing.T) {
	doc, err := BuildDocument("<table><tr><td>42</td></tr></table>", DocumentOptions{Title: "Width"})
	if err != nil {
		t.Fatal(err)
	}
	frame := html.UnescapeString(attributeValue(t, doc.Shell, "data-srcdoc"))
	for _, want := range []string{
		"body > * {\n  max-width: 100%;\n  box-sizing: border-box;",
		"table {\n  overflow-wrap: normal;",
		".table-responsive { overflow-x: auto; }",
		`box.className = "table-responsive";`,
		"new MutationObserver(",
	} {
		if !strings.Contains(frame, want) {
			t.Errorf("card frame misses %q", want)
		}
	}
	// The tables wrap before the card reports it is ready, so the first
	// height the host sees is the final layout's.
	if strings.Index(frame, "fitTables(document.body)") > strings.Index(frame, `postMessage({ type: "kong-card-ready" }`) {
		t.Error("tables must be fitted before the card reports ready")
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

// Kong frames a card: the page pads its content to line up with the title
// Kong draws above it, lets a top-level .bleed block reach the edges, and
// drops its own spacing for a fragment that pads its one outer block, so
// older cards and other apps' fragments do not get the room twice.
func TestBuildDocumentOwnsTheInnerSpacing(t *testing.T) {
	doc, err := BuildDocument("<p>42</p>", DocumentOptions{Title: "Spacing"})
	if err != nil {
		t.Fatal(err)
	}
	frame := html.UnescapeString(attributeValue(t, doc.Shell, "data-srcdoc"))
	for _, want := range []string{
		"--card-gutter: 14px;",
		"padding: var(--card-gutter);",
		"body > .bleed {",
		`:root[data-gutter="self"] body {`,
		`root.dataset.gutter = "self"`,
		"fitNavs();",
		".nav[data-more=\"end\"]",
	} {
		if !strings.Contains(frame, want) {
			t.Errorf("card frame misses %q", want)
		}
	}
	// The spacing is settled before the card reports ready, so the first
	// height the host sees already includes it.
	if strings.Index(frame, "fitGutter();\n    fitNavs();\n    fitTables(document.body)") < 0 {
		t.Error("the gutter must be settled before the card reports ready")
	}
}

// Plain elements look like Kong with no class set, at zero specificity so
// any rule a fragment writes wins.
func TestBuildDocumentStylesPlainElements(t *testing.T) {
	doc, err := BuildDocument("<button>Go</button>", DocumentOptions{Title: "Plain"})
	if err != nil {
		t.Fatal(err)
	}
	frame := html.UnescapeString(attributeValue(t, doc.Shell, "data-srcdoc"))
	for _, want := range []string{
		`:where(button, input[type="button"], input[type="submit"], input[type="reset"]) {`,
		":where(tr + tr, thead + tbody > tr:first-child) > :where(th, td) {",
		":where(:not(pre) > code) {",
		"body > :where(p, h1, h2, h3, h4,",
	} {
		if !strings.Contains(frame, want) {
			t.Errorf("card frame misses %q", want)
		}
	}
	// Controls keep the browser's line height: a fragment that sized its
	// own buttons must not grow them.
	start := strings.Index(frame, `:where(button, input[type="button"]`)
	end := strings.Index(frame[start:], "}")
	if block := frame[start : start+end]; strings.Contains(block, "font: inherit") {
		t.Error("plain buttons must inherit the font family only, not the line height")
	}
}
