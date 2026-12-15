//go:build !ios && !android

package apphub

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
)

// The official MCP Registry lists servers anyone published. Kong shows who did.
const registryURL = "https://registry.modelcontextprotocol.io"

type registryServer struct {
	Name        string `json:"name"` // such as app.linear/linear: the publisher's domain, reversed
	Title       string `json:"title"`
	Description string `json:"description"`
	WebsiteURL  string `json:"websiteUrl"`
	Remotes     []struct {
		Type      string          `json:"type"`
		URL       string          `json:"url"`
		Headers   []any           `json:"headers"`
		Variables json.RawMessage `json:"variables"`
	} `json:"remotes"`
}

// Search finds apps to add: Kong's own list first, then the registry. The
// own list is returned even when the registry does not answer.
func (h *Hub) Search(ctx context.Context, query string) ([]agentproto.BotAppEntry, error) {
	query = strings.Join(strings.Fields(query), " ")
	out := searchCatalog(query)
	if query == "" {
		return out, nil
	}
	found, err := h.registry(ctx, "/v0.1/servers?"+url.Values{"search": {query}, "version": {"latest"}, "limit": {"50"}}.Encode())
	if err != nil {
		return out, err
	}
	for _, e := range found {
		if !slices.ContainsFunc(catalog, func(c entry) bool { return sameServer(c.URL, e.URL) }) {
			out = append(out, e)
		}
	}
	return out, nil
}

// lookUp returns one app of the registry by name.
func (h *Hub) lookUp(ctx context.Context, name string) (agentproto.BotAppEntry, error) {
	found, err := h.registry(ctx, "/v0.1/servers?"+url.Values{"search": {name}, "version": {"latest"}, "limit": {"50"}}.Encode())
	if err != nil {
		return agentproto.BotAppEntry{}, err
	}
	i := slices.IndexFunc(found, func(e agentproto.BotAppEntry) bool { return e.ID == name })
	if i < 0 {
		return agentproto.BotAppEntry{}, agentproto.ErrBotAppNotFound
	}
	return found[i], nil
}

func (h *Hub) registry(ctx context.Context, path string) ([]agentproto.BotAppEntry, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	base := h.opts.RegistryURL
	if base == "" {
		base = registryURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return nil, err
	}
	resp, err := h.opts.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the app registry answered %s", resp.Status)
	}
	var page struct {
		Servers []struct {
			Server registryServer `json:"server"`
		} `json:"servers"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&page); err != nil {
		return nil, err
	}
	var out []agentproto.BotAppEntry
	for _, s := range page.Servers {
		if e, ok := s.Server.entry(); ok {
			out = append(out, e)
		}
	}
	return out, nil
}

// entry keeps servers Kong can reach as they are: over HTTPS, with no key to
// put into the address or a header by hand.
func (s registryServer) entry() (agentproto.BotAppEntry, bool) {
	for _, r := range s.Remotes {
		if len(r.Headers) > 0 || strings.ContainsAny(r.URL, "{}") || !strings.HasPrefix(r.URL, "https://") {
			continue
		}
		e := agentproto.BotAppEntry{ID: s.Name, Name: s.Title, Description: s.Description, URL: r.URL, Website: s.WebsiteURL, Publisher: publisher(s.Name)}
		if e.Name == "" {
			_, e.Name, _ = strings.Cut(s.Name, "/")
		}
		return e, s.Name != ""
	}
	return agentproto.BotAppEntry{}, false
}

// publisher turns a reversed domain, such as app.linear/linear, into linear.app.
func publisher(name string) string {
	ns, _, _ := strings.Cut(name, "/")
	parts := strings.Split(ns, ".")
	slices.Reverse(parts)
	return strings.Join(parts, ".")
}

func sameServer(a, b string) bool {
	return strings.EqualFold(strings.TrimRight(a, "/"), strings.TrimRight(b, "/"))
}
