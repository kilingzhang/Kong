// Package mcpapp implements the MCP Apps protocol pieces Kong renders: the
// extension constants, the tool reference, the declared CSP and permissions,
// and the document bootstraps that bind the app to its card.
//
// It is a port of packages/shared/src/mcpApp.ts and the server-side part of
// the MCP Apps support in T3 Code (pingdotgg/t3code at 2fe9f93296). The
// functions are pure so both the provider drivers and the card host can use
// them, and so the protocol rules are tested without a browser or a provider.
package mcpapp

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	// ProtocolVersion is the MCP Apps protocol version Kong speaks.
	ProtocolVersion = "2026-01-26"
	// MIMEType is the media type an MCP App HTML resource declares.
	MIMEType = "text/html;profile=mcp-app"
	// ExtensionID is the initialize extension that tells Codex the client
	// renders MCP App UIs.
	ExtensionID = "io.modelcontextprotocol/ui"
	// ResourceScheme prefixes an MCP App resource URI.
	ResourceScheme = "ui://"

	// DocumentMessage names the bootstrap message that hands the card host a
	// private port bound to the app's live document.
	DocumentMessage = "kong-mcp-app-document"

	// DefaultHeight is the card height before the app reported its own.
	DefaultHeight = 320
	// MinHeight and MaxHeight clamp what an app may ask for.
	MinHeight = 80
	MaxHeight = 2000

	// MaxHTMLBytes caps the app document Kong stores and injects.
	MaxHTMLBytes = 5 * 1024 * 1024
	// MaxMessageBytes caps one JSON-RPC message between an app and its host.
	MaxMessageBytes = 256 * 1024
	// MaxModelContextBytes caps what an app may attach to the next turn.
	MaxModelContextBytes = 16 * 1024

	maxDomains          = 32
	maxDomainLength     = 256
	maxNameLength       = 256
	maxResourceURIBytes = 4096
)

// Errors ReadDocument and the snapshot readers report.
var (
	ErrDocumentMissing = errors.New("mcpapp: resource has no MCP App document")
	ErrDocumentTooLarge = errors.New("mcpapp: app document exceeds the size limit")
)

// CSP is what an app declares it loads and connects to, under `_meta.ui.csp`.
type CSP struct {
	ConnectDomains  []string `json:"connectDomains,omitempty"`
	ResourceDomains []string `json:"resourceDomains,omitempty"`
	FrameDomains    []string `json:"frameDomains,omitempty"`
	BaseURIDomains  []string `json:"baseUriDomains,omitempty"`
}

// Permissions is what an app asks the frame to allow, under
// `_meta.ui.permissions`.
type Permissions struct {
	Camera         bool `json:"camera,omitempty"`
	Microphone     bool `json:"microphone,omitempty"`
	Geolocation    bool `json:"geolocation,omitempty"`
	ClipboardWrite bool `json:"clipboardWrite,omitempty"`
}

// UIMeta is the `_meta.ui` object of a resource or tool.
type UIMeta struct {
	ResourceURI   string          `json:"resourceUri,omitempty"`
	Visibility    []string        `json:"visibility,omitempty"`
	CSP           *CSP            `json:"csp,omitempty"`
	Permissions   *Permissions    `json:"permissions,omitempty"`
	PrefersBorder *bool           `json:"prefersBorder,omitempty"`
	Raw           json.RawMessage `json:"-"`
}

// Accept only scheme-qualified origins with optional subdomain wildcards so an
// app cannot widen its policy with paths, ports outside the pattern, or data.
var domainPattern = regexp.MustCompile(`(?i)^(?:https?|wss?)://(?:\*\.)?[a-z0-9-]+(?:\.[a-z0-9-]+)*(?::\d{1,5})?$`)

// ReadCSP reads an app's declared CSP, dropping domains that could widen it.
func ReadCSP(raw json.RawMessage) *CSP {
	if len(raw) == 0 {
		return nil
	}
	var value struct {
		ConnectDomains  json.RawMessage `json:"connectDomains"`
		ResourceDomains json.RawMessage `json:"resourceDomains"`
		FrameDomains    json.RawMessage `json:"frameDomains"`
		BaseURIDomains  json.RawMessage `json:"baseUriDomains"`
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil
	}
	csp := &CSP{
		ConnectDomains:  readDomains(value.ConnectDomains),
		ResourceDomains: readDomains(value.ResourceDomains),
		FrameDomains:    readDomains(value.FrameDomains),
		BaseURIDomains:  readDomains(value.BaseURIDomains),
	}
	if csp.empty() {
		return nil
	}
	return csp
}

func (c *CSP) empty() bool {
	return c == nil || (len(c.ConnectDomains) == 0 && len(c.ResourceDomains) == 0 &&
		len(c.FrameDomains) == 0 && len(c.BaseURIDomains) == 0)
}

func readDomains(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var values []any
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		domain, ok := value.(string)
		if !ok || len(domain) > maxDomainLength || !domainPattern.MatchString(domain) {
			continue
		}
		out = append(out, domain)
		if len(out) == maxDomains {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ReadPermissions reads the frame permissions an app declares.
func ReadPermissions(raw json.RawMessage) *Permissions {
	if len(raw) == 0 {
		return nil
	}
	var value struct {
		Camera         json.RawMessage `json:"camera"`
		Microphone     json.RawMessage `json:"microphone"`
		Geolocation    json.RawMessage `json:"geolocation"`
		ClipboardWrite json.RawMessage `json:"clipboardWrite"`
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil
	}
	p := &Permissions{
		Camera:         isObject(value.Camera),
		Microphone:     isObject(value.Microphone),
		Geolocation:    isObject(value.Geolocation),
		ClipboardWrite: isObject(value.ClipboardWrite),
	}
	if !p.Camera && !p.Microphone && !p.Geolocation && !p.ClipboardWrite {
		return nil
	}
	return p
}

func isObject(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}")
}

// ReadUIMeta reads the `_meta.ui` object of a tool descriptor or resource.
func ReadUIMeta(raw json.RawMessage) *UIMeta {
	if len(raw) == 0 {
		return nil
	}
	var meta struct {
		UI json.RawMessage `json:"ui"`
		// Deprecated flat fallback for the resource URI.
		FlatURI string `json:"ui/resourceUri"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return nil
	}
	ui := &UIMeta{Raw: meta.UI}
	if len(meta.UI) > 0 {
		var value struct {
			ResourceURI   string          `json:"resourceUri"`
			Visibility    []string        `json:"visibility"`
			CSP           json.RawMessage `json:"csp"`
			Permissions   json.RawMessage `json:"permissions"`
			PrefersBorder *bool           `json:"prefersBorder"`
		}
		if err := json.Unmarshal(meta.UI, &value); err == nil {
			ui.ResourceURI = value.ResourceURI
			ui.Visibility = value.Visibility
			ui.CSP = ReadCSP(value.CSP)
			ui.Permissions = ReadPermissions(value.Permissions)
			ui.PrefersBorder = value.PrefersBorder
		}
	}
	if ui.ResourceURI == "" {
		ui.ResourceURI = meta.FlatURI
	}
	if ui.ResourceURI != "" && !ValidResourceURI(ui.ResourceURI) {
		ui.ResourceURI = ""
	}
	return ui
}

// ValidResourceURI reports whether uri addresses an MCP App resource.
func ValidResourceURI(uri string) bool {
	return strings.HasPrefix(uri, ResourceScheme) && len(uri) <= maxResourceURIBytes
}

// ToolResourceURI reads a tool's `_meta.ui.resourceUri`, or the deprecated
// flat `ui/resourceUri`.
func ToolResourceURI(meta json.RawMessage) string {
	ui := ReadUIMeta(meta)
	if ui == nil {
		return ""
	}
	return ui.ResourceURI
}

// ToolCallableByApp reports whether a tool's visibility lets an app call it.
// A tool that declares no visibility is callable.
func ToolCallableByApp(meta json.RawMessage) bool {
	ui := ReadUIMeta(meta)
	if ui == nil || ui.Visibility == nil {
		return true
	}
	for _, visibility := range ui.Visibility {
		if visibility == "app" {
			return true
		}
	}
	return false
}

// ContentSecurityPolicy builds the default-deny policy of an app document.
// The card host's own policy also applies; this one can only narrow it.
func ContentSecurityPolicy(csp *CSP) string {
	resources := strings.Join(safeDomains(csp, func(v *CSP) []string { return v.ResourceDomains }), " ")
	fallback := func(domains []string) string {
		if len(domains) == 0 {
			return "'none'"
		}
		return strings.Join(domains, " ")
	}
	join := func(parts ...string) string {
		return strings.TrimSpace(strings.Join(parts, " "))
	}
	return strings.Join([]string{
		"default-src 'none'",
		join("script-src 'unsafe-inline'", resources),
		join("style-src 'unsafe-inline'", resources),
		join("img-src data: blob:", resources),
		join("font-src data:", resources),
		join("media-src data: blob:", resources),
		"connect-src " + fallback(csp.connectDomains()),
		join("frame-src blob:", strings.Join(csp.frameDomains(), " ")),
		"object-src 'none'",
		"base-uri " + fallback(csp.baseURIDomains()),
		"form-action 'none'",
	}, "; ")
}

func (c *CSP) connectDomains() []string  { return safeDomains(c, func(v *CSP) []string { return v.ConnectDomains }) }
func (c *CSP) frameDomains() []string    { return safeDomains(c, func(v *CSP) []string { return v.FrameDomains }) }
func (c *CSP) baseURIDomains() []string  { return safeDomains(c, func(v *CSP) []string { return v.BaseURIDomains }) }

func safeDomains(c *CSP, pick func(*CSP) []string) []string {
	if c == nil {
		return nil
	}
	return pick(c)
}

var doctypePattern = regexp.MustCompile(`(?is)^\x{FEFF}?\s*<!doctype[^>]*>`)

// cspMetaPattern matches a CSP meta tag written by InjectCSP.
var cspMetaPattern = regexp.MustCompile(`(?is)<meta\s+http-equiv="Content-Security-Policy"[^>]*>`)

// InjectCSP inserts the policy meta tag after the doctype, preserving
// standards mode. The parser moves it into the head.
func InjectCSP(html string, csp *CSP) string {
	policy := ContentSecurityPolicy(csp)
	meta := `<meta http-equiv="Content-Security-Policy" content="` + escapeAttribute(policy) + `">`
	if m := doctypePattern.FindStringIndex(html); m != nil {
		return html[:m[1]] + meta + html[m[1]:]
	}
	return "<!doctype html>" + meta + html
}

func escapeAttribute(value string) string {
	value = strings.ReplaceAll(value, "&", "&amp;")
	value = strings.ReplaceAll(value, `"`, "&quot;")
	value = strings.ReplaceAll(value, "<", "&lt;")
	return value
}

// themeBootstrap follows the host's color scheme: a meta tag (which survives
// the app's own <html style>) plus live updates from host-context-changed.
const themeBootstrap = `<script>
(() => {
  try {
    const initial = globalThis.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
    const meta = document.createElement("meta");
    meta.name = "color-scheme";
    meta.content = initial;
    document.head.append(meta);
  } catch {}
  window.addEventListener("message", (event) => {
    if (event.source !== window.parent) return;
    const message = event.data;
    if (!message || message.jsonrpc !== "2.0") return;
    const theme = message.method === "ui/notifications/host-context-changed"
      ? message.params?.theme
      : message.id !== undefined && message.method === undefined
        ? message.result?.hostContext?.theme
        : undefined;
    if (theme === "light" || theme === "dark") {
      document.documentElement.style.colorScheme = theme;
    }
  });
})();
</script>`

// cookieBootstrap gives analytics code an empty cookie string instead of the
// SecurityError an opaque origin throws.
const cookieBootstrap = `<script>(function(){try{void document.cookie;}catch(error){if(error&&error.name==="SecurityError"){Object.defineProperty(document,"cookie",{configurable:true,get:function(){return "";},set:function(){}});}}})();</script>`

// InjectThemeBootstrap puts the color-scheme script after the captured CSP
// and doctype, before the app's own scripts.
func InjectThemeBootstrap(html string) string {
	prefix := capturedPrefix(html)
	return prefix + themeBootstrap + html[len(prefix):]
}

// InjectCookieBootstrap puts the cookie shim after the captured CSP.
func InjectCookieBootstrap(html string) string {
	prefix := capturedPrefix(html)
	return prefix + cookieBootstrap + html[len(prefix):]
}

// capturedPrefix is the doctype (optionally followed by a CSP meta tag) at
// the head of a document, which injected scripts must follow.
func capturedPrefix(html string) string {
	rest := html
	end := 0
	if loc := doctypePattern.FindStringIndex(rest); loc != nil && loc[0] == 0 {
		end = loc[1]
		rest = rest[end:]
	}
	if loc := cspMetaPattern.FindStringIndex(rest); loc != nil && loc[0] == 0 {
		end += loc[1]
	}
	return html[:end]
}

// documentBootstrap binds the host bridge to this document rather than to the
// frame's window, which outlives it. The document's first script hands the
// card host a private port; the host answers only over it, and acts on a
// message only once this document confirms it is alive.
const documentBootstrapTemplate = `<script>(function(){
var host=window.parent,channel=new MessageChannel(),port=channel.port1,live=true;
var post=port.postMessage.bind(port),close=port.close.bind(port);
var check=new Event("kong-mcp-app-document-check"),confirmed=false;
var checkDocument=document.dispatchEvent.bind(document);
document.addEventListener(check.type,function(event){if(event===check)confirmed=true;},true);
document.currentScript.remove();
function stop(){
  if(!live)return;
  live=false;
  post({closed:true});
  close();
}
window.addEventListener("pagehide",function(event){
  if(event.isTrusted)stop();
},true);
port.onmessage=function(event){
  var data=event.data;
  if(!live||!data)return;
  confirmed=false;
  checkDocument(check);
  if(!confirmed){stop();return;}
  if("alive" in data)post({alive:data.alive});
  else window.dispatchEvent(new MessageEvent("message",{data:data.message,origin:data.origin,source:host}));
};
host.postMessage({kong:%NAME%,proof:%PROOF%},"*",[channel.port2]);
})();</script>`

// InjectDocumentBootstrap puts the port-handshake script at the head of the
// app document. proof authenticates the handshake with the card host.
func InjectDocumentBootstrap(html, proof string) string {
	name, _ := json.Marshal(DocumentMessage)
	proofJSON, _ := json.Marshal(proof)
	// The script is inline HTML; a proof must not be able to close it.
	proofJSON = []byte(strings.ReplaceAll(string(proofJSON), "<", "\\u003c"))
	script := strings.Replace(documentBootstrapTemplate, "%NAME%", string(name), 1)
	script = strings.Replace(script, "%PROOF%", string(proofJSON), 1)
	prefix := capturedPrefix(html)
	if prefix == "" {
		prefix = "<!doctype html>"
	}
	return prefix + script + html[len(prefix):]
}

// ClampHeight keeps a reported frame height within the protocol bounds.
func ClampHeight(height float64) int {
	if height != height { // NaN
		return DefaultHeight
	}
	if height < MinHeight {
		return MinHeight
	}
	if height > MaxHeight {
		return MaxHeight
	}
	return int(height + 0.5)
}

// AllowAttribute is the iframe allow list for the permissions an app declared.
func AllowAttribute(p *Permissions) string {
	if p == nil {
		return ""
	}
	var features []string
	if p.Camera {
		features = append(features, "camera")
	}
	if p.Microphone {
		features = append(features, "microphone")
	}
	if p.Geolocation {
		features = append(features, "geolocation")
	}
	if p.ClipboardWrite {
		features = append(features, "clipboard-write")
	}
	return strings.Join(features, "; ")
}

// ResourceContent is one content entry of an MCP resource read.
type ResourceContent struct {
	URI      string          `json:"uri"`
	MimeType string          `json:"mimeType,omitempty"`
	Text     *string         `json:"text,omitempty"`
	Blob     *string         `json:"blob,omitempty"`
	Meta     json.RawMessage `json:"_meta,omitempty"`
}

// NormalizeMime lowercases a media type and drops its whitespace.
func NormalizeMime(mime string) string {
	mime = strings.ToLower(mime)
	var b strings.Builder
	for _, r := range mime {
		switch r {
		case ' ', '\t', '\n', '\r':
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// ReadDocument finds the MCP App document among resource contents. It returns
// the HTML and the `_meta.ui` of the content that carried it.
func ReadDocument(contents []ResourceContent, uri string) (html string, ui *UIMeta, err error) {
	for _, content := range contents {
		if content.URI != "" && content.URI != uri {
			continue
		}
		if NormalizeMime(content.MimeType) != MIMEType {
			continue
		}
		var bytes []byte
		switch {
		case content.Text != nil:
			if len(*content.Text) > MaxHTMLBytes {
				return "", nil, ErrDocumentTooLarge
			}
			bytes = []byte(*content.Text)
		case content.Blob != nil:
			if len(*content.Blob) > base64.StdEncoding.EncodedLen(MaxHTMLBytes) {
				return "", nil, ErrDocumentTooLarge
			}
			decoded, decodeErr := base64.StdEncoding.DecodeString(*content.Blob)
			if decodeErr != nil {
				continue
			}
			bytes = decoded
		default:
			continue
		}
		if len(bytes) > MaxHTMLBytes || !utf8.Valid(bytes) || strings.TrimSpace(string(bytes)) == "" {
			continue
		}
		return string(bytes), ReadUIMeta(content.Meta), nil
	}
	return "", nil, ErrDocumentMissing
}
