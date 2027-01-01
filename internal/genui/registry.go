package genui

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/protocol"
)

const (
	// maxCardBodyBytes caps what a card page may post to the host.
	maxCardBodyBytes = 8 << 10
	// maxMCPBodyBytes caps one MCP Apps frame plus its envelope. The protocol
	// limit is 256 KiB per message; the rest leaves room for the envelope.
	maxMCPBodyBytes = 320 << 10
	// maxCards caps the documents kept for serving; the least recently
	// added leave first.
	maxCards = 64
	// maxCardHeight is the tallest a card may ask its web view to grow.
	maxCardHeight = 10000
)

// Handlers receive what a card's page reports, on the goroutine serving
// the scheme request.
type Handlers struct {
	// Height is called when the card measured its content, in points.
	Height func(height int)
	// Open is called when the card asked to open a web link.
	Open func(href string)
	// FollowUp is called when the card asked to send a message.
	FollowUp func(prompt, title string)
	// MCP runs one MCP App host event and returns the frames to hand back.
	MCP MCPHandler
}

// Card stands for a document served by a Registry. Close it when its web
// view goes, so the document stops being served.
type Card struct {
	registry *Registry
	id       string
}

// ID names the card in its URLs.
func (c *Card) ID() string { return c.id }

// URL is the address a web view loads to show the card.
func (c *Card) URL() string { return Scheme + "://card/" + c.id + "/shell" }

// Close stops serving the card.
func (c *Card) Close() error {
	if c.registry != nil {
		c.registry.Remove(c.id)
	}
	return nil
}

// Registry serves card pages over the kong-card scheme and routes what
// they post back to the card's handlers. Default serves the cards of the
// app; a Registry of your own serves tests.
type Registry struct {
	mu    sync.Mutex
	cards map[string]*cardEntry
	order []string
}

type cardEntry struct {
	doc      *Document
	caller   any
	handlers Handlers
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{cards: map[string]*cardEntry{}}
}

// Default is the registry the kong-card scheme serves.
var Default = NewRegistry()

func init() {
	_ = protocol.HandleFunc(Scheme, Default.ServeHTTP)
}

// Add starts serving doc and returns its card. The first request of the
// card's shell binds it to the page that asked, and only that page may
// post to it.
func (r *Registry) Add(doc *Document, handlers Handlers) *Card {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.cards[doc.ID]; !ok {
		r.order = append(r.order, doc.ID)
	}
	r.cards[doc.ID] = &cardEntry{doc: doc, handlers: handlers}
	for len(r.order) > maxCards {
		oldest := r.order[0]
		r.order = r.order[1:]
		delete(r.cards, oldest)
	}
	return &Card{registry: r, id: doc.ID}
}

// Remove stops serving a card.
func (r *Registry) Remove(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.cards[id]; !ok {
		return
	}
	delete(r.cards, id)
	for i, existing := range r.order {
		if existing == id {
			r.order = append(r.order[:i], r.order[i+1:]...)
			break
		}
	}
}

// ServeHTTP serves a card page and what it reports.
func (r *Registry) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	var caller any
	if page := mygo.CallerPage(req.Context()); page != nil {
		caller = page
	}
	r.serve(w, req, caller)
}

// serve is ServeHTTP with the identity of the page that asked, nil when
// no page did.
func (r *Registry) serve(w http.ResponseWriter, req *http.Request, caller any) {
	if req.URL.Host != "card" || (req.Method != http.MethodGet && req.Method != http.MethodPost) {
		http.NotFound(w, req)
		return
	}
	id, action, ok := splitCardPath(req.URL.Path)
	if !ok {
		http.NotFound(w, req)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if req.Method == http.MethodGet && action == "shell" {
		r.serveShell(w, id, caller)
		return
	}
	if req.Method != http.MethodPost {
		http.NotFound(w, req)
		return
	}
	entry, ok := r.bind(id, caller)
	if !ok {
		http.NotFound(w, req)
		return
	}
	switch action {
	case "height":
		serveHeight(w, req, entry.handlers.Height)
	case "open-external":
		serveOpen(w, req, entry.handlers.Open)
	case "follow-up":
		serveFollowUp(w, req, entry.handlers.FollowUp)
	case "mcp":
		serveMCP(w, req, entry.handlers.MCP)
	default:
		http.NotFound(w, req)
	}
}

func splitCardPath(p string) (id, action string, ok bool) {
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

func (r *Registry) serveShell(w http.ResponseWriter, id string, caller any) {
	r.mu.Lock()
	entry, ok := r.cards[id]
	if ok && entry.caller == nil {
		entry.caller = caller
	}
	if ok && entry.caller != caller {
		ok = false
	}
	shell := ""
	if ok {
		shell = entry.doc.Shell
	}
	r.mu.Unlock()
	if !ok || caller == nil {
		http.NotFound(w, nil)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(shell))
}

// bind returns the entry of a card, once the page it belongs to asks.
func (r *Registry) bind(id string, caller any) (*cardEntry, bool) {
	if caller == nil {
		return nil, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.cards[id]
	if !ok || entry.caller != caller {
		return nil, false
	}
	return entry, true
}

func serveHeight(w http.ResponseWriter, req *http.Request, handler func(int)) {
	var body struct {
		Height float64 `json:"height"`
	}
	if !decodeCardBody(w, req, &body) {
		return
	}
	height := int(body.Height)
	if height < 0 {
		height = 0
	}
	if height > maxCardHeight {
		height = maxCardHeight
	}
	if handler != nil {
		handler(height)
	}
	w.WriteHeader(http.StatusNoContent)
}

func serveOpen(w http.ResponseWriter, req *http.Request, handler func(string)) {
	var body struct {
		Href string `json:"href"`
	}
	if !decodeCardBody(w, req, &body) {
		return
	}
	href := strings.TrimSpace(body.Href)
	u, err := url.Parse(href)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		http.Error(w, "only https links open", http.StatusBadRequest)
		return
	}
	if handler != nil {
		handler(href)
	}
	w.WriteHeader(http.StatusNoContent)
}

func serveFollowUp(w http.ResponseWriter, req *http.Request, handler func(string, string)) {
	var body struct {
		Prompt string `json:"prompt"`
		Title  string `json:"title"`
	}
	if !decodeCardBody(w, req, &body) {
		return
	}
	if strings.TrimSpace(body.Prompt) == "" {
		http.Error(w, "empty message", http.StatusBadRequest)
		return
	}
	if handler != nil {
		handler(body.Prompt, body.Title)
	}
	w.WriteHeader(http.StatusNoContent)
}

var errCardBodyTooLarge = errors.New("genui: card request body too large")

// serveMCP runs one MCP Apps host event. The page receives the JSON-RPC
// frames to deliver to the app, in order.
func serveMCP(w http.ResponseWriter, req *http.Request, handler MCPHandler) {
	if handler == nil {
		http.NotFound(w, nil)
		return
	}
	body := http.MaxBytesReader(w, req.Body, maxMCPBodyBytes)
	var ev MCPEvent
	if err := json.NewDecoder(body).Decode(&ev); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, errCardBodyTooLarge.Error(), http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid card request", http.StatusBadRequest)
		return
	}
	messages := handler(req.Context(), ev)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(MCPResponse{Messages: messages})
}

// decodeCardBody reads a card's JSON request body and answers the request
// itself when the body is not one.
func decodeCardBody(w http.ResponseWriter, req *http.Request, dst any) bool {
	body := http.MaxBytesReader(w, req.Body, maxCardBodyBytes)
	err := json.NewDecoder(body).Decode(dst)
	if err == nil {
		return true
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		http.Error(w, errCardBodyTooLarge.Error(), http.StatusRequestEntityTooLarge)
		return false
	}
	http.Error(w, "invalid card request", http.StatusBadRequest)
	return false
}
