package genui

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"

	"kong/internal/agentsvc/mcpapp"
)

//go:embed assets/card.css assets/bridge.js assets/shell.js assets/mcp-shell.js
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

// ValidateFragment reports why a fragment cannot be shown as a card: it is
// empty, larger than MaxFragmentBytes, or a whole document rather than a
// fragment.
func ValidateFragment(fragment string) error {
	if len(fragment) > MaxFragmentBytes {
		return ErrFragmentTooLarge
	}
	if strings.TrimSpace(fragment) == "" {
		return ErrFragmentUndefined
	}
	if documentTagRE.MatchString(fragment[:min(len(fragment), documentTagScanBytes)]) {
		return ErrFragmentDocument
	}
	return nil
}

// DocumentOptions are how a card's document follows Kong: its title, the
// app's appearance rather than the system's, and its text size.
type DocumentOptions struct {
	// Title names the card and its page.
	Title string
	// Dark shows the card in Kong's dark appearance.
	Dark bool
	// FontSize is the card's base text size in CSS pixels; 0 keeps the
	// base styles' DefaultFontSize.
	FontSize int
}

const (
	// DefaultFontSize is the base text size of a card's styles in CSS pixels.
	DefaultFontSize = 15
	minFontSize     = 11
	maxFontSize     = 24
)

// BuildDocument wraps an HTML fragment in the card's shell and document.
// The fragment is the unit an agent writes: markup without a doctype,
// <html>, <head> or <body>, at most MaxFragmentBytes.
func BuildDocument(fragment string, opts DocumentOptions) (*Document, error) {
	if err := ValidateFragment(fragment); err != nil {
		return nil, err
	}
	id, err := newCardID()
	if err != nil {
		return nil, err
	}
	return &Document{
		ID:    id,
		Title: opts.Title,
		Shell: buildShell(buildFrame(fragment, opts), opts.Title, opts.Dark),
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
func buildFrame(fragment string, opts DocumentOptions) string {
	css, _ := assets.ReadFile("assets/card.css")
	bridge, _ := assets.ReadFile("assets/bridge.js")
	scheme := "light"
	if opts.Dark {
		scheme = "dark"
	}
	title := opts.Title
	style := "color-scheme:" + scheme
	if opts.FontSize > 0 {
		style += fmt.Sprintf(";--font-size-base:%dpx", max(minFontSize, min(maxFontSize, opts.FontSize)))
	}
	var b strings.Builder
	b.Grow(len(fragment) + len(css) + len(bridge) + 1024)
	fmt.Fprintf(&b, "<!doctype html>\n<html lang=\"en\" data-kong-card style=\"%s\">\n<head>\n", style)
	b.WriteString("<meta charset=\"utf-8\">\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	b.WriteString("<meta name=\"referrer\" content=\"no-referrer\">\n")
	fmt.Fprintf(&b, "<meta http-equiv=\"Content-Security-Policy\" content=\"%s\">\n", html.EscapeString(frameCSP))
	fmt.Fprintf(&b, "<title>%s</title>\n", html.EscapeString(title))
	b.WriteString("<style>\n")
	b.Write(css)
	b.WriteString("\n</style>\n</head>\n<body>\n")
	fmt.Fprintf(&b, "<script type=\"application/json\" id=\"kong-card-globals\">{\"theme\":%q,\"widgetState\":null,\"statePersistence\":\"none\"}</script>\n", scheme)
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
func buildShell(frame, title string, dark bool) string {
	shell, _ := assets.ReadFile("assets/shell.js")
	escapedTitle := html.EscapeString(title)
	scheme := "light"
	if dark {
		scheme = "dark"
	}
	var b strings.Builder
	b.Grow(len(frame) + len(shell) + 1024)
	b.WriteString("<!doctype html>\n<html lang=\"en\" data-kong-card-shell>\n<head>\n")
	b.WriteString("<meta charset=\"utf-8\">\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	b.WriteString("<meta name=\"referrer\" content=\"no-referrer\">\n")
	fmt.Fprintf(&b, "<meta http-equiv=\"Content-Security-Policy\" content=\"%s\">\n", html.EscapeString(shellCSP))
	fmt.Fprintf(&b, "<title>%s</title>\n", escapedTitle)
	fmt.Fprintf(&b, "<style>html,body{margin:0;overflow:hidden;background:transparent}html{color-scheme:%s}iframe{display:block;width:100%%;height:0;border:0;color-scheme:%s}</style>\n", scheme, scheme)
	b.WriteString("</head>\n<body>\n")
	fmt.Fprintf(&b, "<iframe id=\"kong-card-frame\" sandbox=\"allow-scripts allow-forms\" referrerpolicy=\"no-referrer\" title=\"%s\" data-srcdoc=\"%s\"></iframe>\n", escapedTitle, html.EscapeString(frame))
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

// McpAppShellOptions builds the page of an MCP App card: the app's own
// document in a sandboxed frame, bound to the host by proof.
type McpAppShellOptions struct {
	// AppHTML is the app document as the provider stored it.
	AppHTML string
	// Title names the card and its page.
	Title string
	// Proof authenticates the document handshake with the app frame.
	Proof string
	// Allow is the frame's permissions policy, from what the app declared.
	Allow string
	// Dark makes the frame follow Kong's dark theme instead of the system
	// appearance the web view reports.
	Dark bool
}

// BuildMcpAppShell wraps an MCP App document in the card shell. The app
// document must already carry its CSP and the host document bootstrap; the
// shell only adds the frame and the host bridge.
func BuildMcpAppShell(opts McpAppShellOptions) (*Document, error) {
	if strings.TrimSpace(opts.AppHTML) == "" {
		return nil, ErrFragmentUndefined
	}
	if len(opts.AppHTML) > mcpapp.MaxHTMLBytes {
		return nil, ErrFragmentTooLarge
	}
	if strings.TrimSpace(opts.Proof) == "" {
		return nil, errors.New("genui: mcp app proof is required")
	}
	id, err := newCardID()
	if err != nil {
		return nil, err
	}
	return &Document{
		ID:    id,
		Title: opts.Title,
		Shell: buildMcpShell(opts),
	}, nil
}

// buildMcpShell assembles the page holding an MCP App frame. Unlike a
// fragment card the frame document is a whole HTML document, and the shell
// script speaks the MCP Apps document handshake instead of the card bridge.
func buildMcpShell(opts McpAppShellOptions) string {
	script, _ := assets.ReadFile("assets/mcp-shell.js")
	escapedTitle := html.EscapeString(opts.Title)
	proofJSON, _ := json.Marshal(opts.Proof)
	proofJSON = []byte(strings.ReplaceAll(string(proofJSON), "<", "\\u003c"))
	scheme := "light"
	if opts.Dark {
		scheme = "dark"
	}
	script = []byte(strings.ReplaceAll(string(script), "%PROOF%", string(proofJSON)))
	script = []byte(strings.ReplaceAll(string(script), "%DEFAULT_HEIGHT%", strconv.Itoa(mcpapp.DefaultHeight)))
	script = []byte(strings.ReplaceAll(string(script), "%THEME%", strconv.Quote(scheme)))
	allow := ""
	if strings.TrimSpace(opts.Allow) != "" {
		allow = fmt.Sprintf(" allow=\"%s\"", html.EscapeString(opts.Allow))
	}
	var b strings.Builder
	b.Grow(len(opts.AppHTML) + len(script) + 1024)
	b.WriteString("<!doctype html>\n<html lang=\"en\" data-kong-card-shell data-kong-mcp-app>\n<head>\n")
	b.WriteString("<meta charset=\"utf-8\">\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	b.WriteString("<meta name=\"referrer\" content=\"no-referrer\">\n")
	fmt.Fprintf(&b, "<meta http-equiv=\"Content-Security-Policy\" content=\"%s\">\n", html.EscapeString(shellCSP))
	fmt.Fprintf(&b, "<title>%s</title>\n", escapedTitle)
	fmt.Fprintf(&b, "<style>html,body{margin:0;overflow:hidden;background:transparent}html{color-scheme:%s}iframe{display:block;width:100%%;height:%dpx;border:0;color-scheme:%s}</style>\n", scheme, mcpapp.DefaultHeight, scheme)
	b.WriteString("</head>\n<body>\n")
	fmt.Fprintf(&b, "<iframe id=\"kong-card-frame\" sandbox=\"allow-scripts allow-forms\"%s referrerpolicy=\"no-referrer\" title=\"%s\" data-srcdoc=\"%s\"></iframe>\n", allow, escapedTitle, html.EscapeString(opts.AppHTML))
	b.WriteString("<script>\n")
	b.Write(script)
	b.WriteString("\n</script>\n</body>\n</html>\n")
	return b.String()
}
