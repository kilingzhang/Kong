package genui

import (
	"errors"
	"html"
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
		`sandbox="allow-scripts"`,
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
