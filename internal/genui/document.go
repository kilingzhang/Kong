package genui

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"regexp"
	"strings"
)

//go:embed assets/card.css assets/bridge.js assets/shell.js
var assets embed.FS

const (
	// MaxFragmentBytes is the largest fragment a card accepts, matching
	// the size limit fragments are written under.
	MaxFragmentBytes = 1 << 20

	// Scheme is the custom URL scheme card pages are served from.
	Scheme = "kong-card"
)

// Errors BuildDocument returns for fragments it will not show.
var (
	ErrFragmentTooLarge  = errors.New("genui: fragment exceeds the size limit")
	ErrFragmentDocument  = errors.New("genui: fragment is a whole document, not a fragment")
	ErrFragmentUndefined = errors.New("genui: fragment is empty")
)

var documentTagRE = regexp.MustCompile(`(?is)<\s*/?\s*(?:!doctype|html|head|body)(?:\s|>|/)`)

// documentTagScanBytes bounds the head of a fragment inspected for
// document-level tags; a fragment that opens with a doctype or <html> does
// so at its start.
const documentTagScanBytes = 64 << 10

// Document is a card's built page: the shell the web view loads, and the
// fragment document it holds.
type Document struct {
	// ID names the card in the kong-card scheme's URLs.
	ID string
	// Title names the card and its page.
	Title string
	// Shell is the page the web view loads.
	Shell string
}

// URL is the address the card's web view loads.
func (d *Document) URL() string {
	return Scheme + "://card/" + d.ID + "/shell"
}

// BuildDocument wraps an HTML fragment in the card's shell and document.
// The fragment is the unit an agent writes: markup without a doctype,
// <html>, <head> or <body>, at most MaxFragmentBytes.
func BuildDocument(fragment, title string) (*Document, error) {
	if len(fragment) > MaxFragmentBytes {
		return nil, ErrFragmentTooLarge
	}
	if strings.TrimSpace(fragment) == "" {
		return nil, ErrFragmentUndefined
	}
	if documentTagRE.MatchString(fragment[:min(len(fragment), documentTagScanBytes)]) {
		return nil, ErrFragmentDocument
	}
	id, err := newCardID()
	if err != nil {
		return nil, err
	}
	return &Document{
		ID:    id,
		Title: title,
		Shell: buildShell(buildFrame(fragment, title), title),
	}, nil
}

func newCardID() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("genui: card id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// buildFrame assembles the document the sandboxed frame shows: the card
// styles, the runtime, and the agent's fragment.
func buildFrame(fragment, title string) string {
	css, _ := assets.ReadFile("assets/card.css")
	bridge, _ := assets.ReadFile("assets/bridge.js")
	var b strings.Builder
	b.Grow(len(fragment) + len(css) + len(bridge) + 1024)
	b.WriteString("<!doctype html>\n<html lang=\"en\" data-kong-card>\n<head>\n")
	b.WriteString("<meta charset=\"utf-8\">\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	b.WriteString("<meta name=\"referrer\" content=\"no-referrer\">\n")
	fmt.Fprintf(&b, "<meta http-equiv=\"Content-Security-Policy\" content=\"%s\">\n", html.EscapeString(frameCSP))
	fmt.Fprintf(&b, "<title>%s</title>\n", html.EscapeString(title))
	b.WriteString("<style>\n")
	b.Write(css)
	b.WriteString("\n</style>\n</head>\n<body>\n")
	b.WriteString("<script type=\"application/json\" id=\"kong-card-globals\">{\"widgetState\":null,\"statePersistence\":\"none\"}</script>\n")
	b.WriteString("<script>\n")
	b.Write(bridge)
	b.WriteString("\n</script>\n")
	b.WriteString(fragment)
	b.WriteString("\n</body>\n</html>\n")
	return b.String()
}

// buildShell assembles the page the web view loads: a sandboxed frame with
// no origin of its own holding the card document, and the script relaying
// its measurements and requests to Go.
func buildShell(frame, title string) string {
	shell, _ := assets.ReadFile("assets/shell.js")
	escapedTitle := html.EscapeString(title)
	var b strings.Builder
	b.Grow(len(frame) + len(shell) + 1024)
	b.WriteString("<!doctype html>\n<html lang=\"en\" data-kong-card-shell>\n<head>\n")
	b.WriteString("<meta charset=\"utf-8\">\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	b.WriteString("<meta name=\"referrer\" content=\"no-referrer\">\n")
	fmt.Fprintf(&b, "<meta http-equiv=\"Content-Security-Policy\" content=\"%s\">\n", html.EscapeString(shellCSP))
	fmt.Fprintf(&b, "<title>%s</title>\n", escapedTitle)
	b.WriteString("<style>html,body{margin:0;background:transparent}iframe{display:block;width:100%;height:0;border:0}</style>\n")
	b.WriteString("</head>\n<body>\n")
	fmt.Fprintf(&b, "<iframe id=\"kong-card-frame\" sandbox=\"allow-scripts\" referrerpolicy=\"no-referrer\" title=\"%s\" data-srcdoc=\"%s\"></iframe>\n", escapedTitle, html.EscapeString(frame))
	b.WriteString("<script>\n")
	b.Write(shell)
	b.WriteString("\n</script>\n</body>\n</html>\n")
	return b.String()
}

// cdnHosts are the origins a fragment may load static resources from.
const cdnHosts = "https://cdnjs.cloudflare.com https://cdn.jsdelivr.net https://esm.sh " +
	"https://fonts.bunny.net https://fonts.googleapis.com https://fonts.gstatic.com https://unpkg.com"

// frameCSP is the policy of a card's own document: no network beyond
// static resources, no nested frames, no forms, no base URL.
var frameCSP = "default-src 'none'; " +
	"script-src 'unsafe-inline' 'unsafe-eval' 'wasm-unsafe-eval' blob: data: " + cdnHosts + "; " +
	"style-src 'unsafe-inline' " + cdnHosts + "; " +
	"img-src " + cdnHosts + " data: blob:; " +
	"font-src " + cdnHosts + " data:; " +
	"media-src " + cdnHosts + "; " +
	"worker-src blob:; " +
	"connect-src blob: data:; " +
	"frame-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'"

// shellCSP is the policy of the page holding the frame. A sandboxed srcdoc
// frame inherits its parent's policy, so this one allows everything the
// frame's own policy allows, plus the frame itself and the same-origin
// requests the shell makes to the kong-card scheme.
var shellCSP = strings.NewReplacer(
	"frame-src 'none'", "frame-src 'self'",
	"connect-src blob: data:", "connect-src 'self' blob: data:",
).Replace(frameCSP)
