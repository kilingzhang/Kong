package meshconn

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"

	"kong/internal/kongproto"
	"kong/internal/transport/p2p"
)

// ValidateIrohRelayURL validates and normalizes a single custom iroh-relay HTTPS/HTTP URL.
func ValidateIrohRelayURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("iroh relay URL is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u == nil || u.Hostname() == "" || u.Fragment != "" {
		return "", errors.New("iroh relay URL must be a valid https:// or http:// URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", errors.New("iroh relay URL scheme must be https or http")
	}
	u.Scheme = scheme
	return u.String(), nil
}

func stableCustomRelayID(rawURL string) string {
	key := normalizeRelayHostKey(rawURL)
	sum := sha256.Sum256([]byte(key))
	return "relay-" + hex.EncodeToString(sum[:6])
}

// ParseLegacyIrohRelayCSV parses a comma/semicolon/whitespace-separated relay URL
// string into enabled CustomIrohRelay entries.
func ParseLegacyIrohRelayCSV(raw string) ([]kongproto.CustomIrohRelay, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	fields := strings.FieldsFunc(trimmed, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	out := make([]kongproto.CustomIrohRelay, 0, len(fields))
	seen := make(map[string]struct{}, len(fields))
	for _, field := range fields {
		norm, err := ValidateIrohRelayURL(field)
		if err != nil {
			return nil, err
		}
		key := normalizeRelayHostKey(norm)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, kongproto.CustomIrohRelay{
			ID:      stableCustomRelayID(norm),
			URL:     norm,
			Enabled: true,
		})
	}
	return out, nil
}

// NormalizeCustomIrohRelays validates, deduplicates, and canonicalizes a user's
// custom Iroh relay list, falling back to legacyCSV when relays is empty.
// It returns the normalized list and the comma-separated CSV of enabled relay URLs.
func NormalizeCustomIrohRelays(relays []kongproto.CustomIrohRelay, legacyCSV string) ([]kongproto.CustomIrohRelay, string, error) {
	if len(relays) == 0 {
		parsed, err := ParseLegacyIrohRelayCSV(legacyCSV)
		if err != nil {
			return nil, "", err
		}
		return parsed, enabledRelaysCSV(parsed), nil
	}

	out := make([]kongproto.CustomIrohRelay, 0, len(relays))
	seen := make(map[string]struct{}, len(relays))
	for _, item := range relays {
		normURL, err := ValidateIrohRelayURL(item.URL)
		if err != nil {
			return nil, "", err
		}
		key := normalizeRelayHostKey(normURL)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		id := strings.TrimSpace(item.ID)
		if id == "" {
			id = stableCustomRelayID(normURL)
		}
		name := strings.TrimSpace(item.Name)
		token := strings.TrimSpace(item.Token)
		out = append(out, kongproto.CustomIrohRelay{
			ID:      id,
			Name:    name,
			URL:     normURL,
			Token:   token,
			Enabled: item.Enabled,
		})
	}
	return out, enabledRelaysCSV(out), nil
}

func enabledRelaysCSV(relays []kongproto.CustomIrohRelay) string {
	var urls []string
	for _, r := range relays {
		if r.Enabled && strings.TrimSpace(r.URL) != "" {
			urls = append(urls, strings.TrimSpace(r.URL))
		}
	}
	return strings.Join(urls, ", ")
}

// EffectiveIrohRelayCSV returns the comma-separated active relay URLs (without
// auth tokens) derived from structured custom relays, falling back to legacyCSV.
func EffectiveIrohRelayCSV(relays []kongproto.CustomIrohRelay, legacyCSV string) string {
	if len(relays) > 0 {
		return enabledRelaysCSV(relays)
	}
	return strings.TrimSpace(legacyCSV)
}

// EffectiveIrohRelayDialCSV returns the internal relay configuration string for
// irohp2p, attaching optional per-relay ?token= parameters so iroh-relay 1.5
// shared_token authentication works without exposing secrets in public URLs.
func EffectiveIrohRelayDialCSV(relays []kongproto.CustomIrohRelay, legacyCSV string) string {
	if len(relays) == 0 {
		return strings.TrimSpace(legacyCSV)
	}
	var urls []string
	for _, r := range relays {
		if !r.Enabled || strings.TrimSpace(r.URL) == "" {
			continue
		}
		urls = append(urls, attachRelayAuthToken(r.URL, r.Token))
	}
	return strings.Join(urls, ", ")
}

// IrohRelayDialConfig resolves the relay CSV and default-relay flag for an
// endpoint. A non-empty fixedURL pins this machine to exactly that home relay
// and always disables the default relay map so Iroh cannot benchmark another
// node first. Pinning a disabled custom relay falls back to automatic selection.
func IrohRelayDialConfig(relays []kongproto.CustomIrohRelay, legacyCSV, fixedURL string, disableDefaults bool) (csv string, disable bool) {
	fixed := strings.TrimSpace(fixedURL)
	if fixed == "" {
		return EffectiveIrohRelayDialCSV(relays, legacyCSV), disableDefaults
	}
	if match, ok := MatchCustomIrohRelay(fixed, relays); ok {
		if !match.Enabled {
			return EffectiveIrohRelayDialCSV(relays, legacyCSV), disableDefaults
		}
		return attachRelayAuthToken(match.URL, match.Token), true
	}
	if normalized, err := ValidateIrohRelayURL(fixed); err == nil {
		return normalized, true
	}
	return EffectiveIrohRelayDialCSV(relays, legacyCSV), disableDefaults
}

func attachRelayAuthToken(rawURL, token string) string {
	trimmed := strings.TrimSpace(rawURL)
	tok := strings.TrimSpace(token)
	if trimmed == "" || tok == "" {
		return trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil || u == nil {
		return trimmed
	}
	q := u.Query()
	q.Set("token", tok)
	u.RawQuery = q.Encode()
	return u.String()
}

// splitRelayAuthToken separates an optional ?token= query parameter from a
// relay URL, returning the redacted public URL and the extracted token.
func splitRelayAuthToken(rawURL string) (cleanURL string, token string) {
	trimmed := strings.TrimSpace(rawURL)
	u, err := url.Parse(trimmed)
	if err != nil || u == nil {
		return trimmed, ""
	}
	q := u.Query()
	tok := strings.TrimSpace(q.Get("token"))
	if tok == "" {
		return trimmed, ""
	}
	q.Del("token")
	u.RawQuery = q.Encode()
	return u.String(), tok
}

// MatchCustomIrohRelay looks up rawURL in relays by normalized scheme+host+port+path.
func MatchCustomIrohRelay(rawURL string, relays []kongproto.CustomIrohRelay) (kongproto.CustomIrohRelay, bool) {
	key := normalizeRelayHostKey(rawURL)
	if key == "" {
		return kongproto.CustomIrohRelay{}, false
	}
	for _, r := range relays {
		if normalizeRelayHostKey(r.URL) == key {
			return r, true
		}
	}
	return kongproto.CustomIrohRelay{}, false
}

// FormatIrohRelayHost returns a compact host[:port] label for a relay URL.
func FormatIrohRelayHost(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	if u, err := url.Parse(trimmed); err == nil && u.Hostname() != "" {
		host := strings.TrimSuffix(u.Hostname(), ".")
		if port := u.Port(); port != "" && !((u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80")) {
			return host + ":" + port
		}
		return host
	}
	return strings.TrimSuffix(trimmed, ".")
}

// FormatIrohRelayLabel returns the user's friendly alias if rawURL matches a named
// custom relay, or falls back to the relay's compact host label.
func FormatIrohRelayLabel(rawURL string, relays []kongproto.CustomIrohRelay) string {
	if match, ok := MatchCustomIrohRelay(rawURL, relays); ok && strings.TrimSpace(match.Name) != "" {
		return strings.TrimSpace(match.Name)
	}
	return FormatIrohRelayHost(rawURL)
}

// ProbeSingleIrohRelay runs an on-demand reachability & latency probe against one
// candidate relay URL (e.g. from the "Test Connection" button when adding a node).
func ProbeSingleIrohRelay(ctx context.Context, rawURL string) p2p.RelayProbeResult {
	return ProbeSingleIrohRelayWithToken(ctx, rawURL, "")
}

// ProbeSingleIrohRelayWithToken probes one candidate relay URL, attaching an
// optional Bearer token when testing an access.shared_token-protected relay.
func ProbeSingleIrohRelayWithToken(ctx context.Context, rawURL, token string) p2p.RelayProbeResult {
	norm, err := ValidateIrohRelayURL(rawURL)
	if err != nil {
		return p2p.RelayProbeResult{
			URL:   strings.TrimSpace(rawURL),
			Error: err.Error(),
		}
	}
	target := attachRelayAuthToken(norm, token)
	results := ProbeIrohRelaysDetailed(ctx, []string{target}, "", nil)
	if len(results) == 0 {
		return p2p.RelayProbeResult{
			URL:   norm,
			Error: "probe failed",
		}
	}
	return results[0]
}
