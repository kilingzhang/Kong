package relay

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
)

// Kind identifies whether a configured relay URL targets a Kong self-hosted relay
// (`kong relay serve`) or a standard RFC 5766 TURN server.
type Kind string

const (
	KindNone      Kind = ""
	KindKongRelay Kind = "kong-relay"
	KindTURN      Kind = "turn"
)

// Config holds parsed coordinates and credentials for an optional relay server.
type Config struct {
	Kind           Kind
	RawURL         string
	Host           string // host:port
	Hostname       string
	Token          string // kong-relay bearer secret
	Username       string // TURN username
	Password       string // TURN password
	TLSFingerprint string // optional sha256:<64-hex> for self-signed kong-relay TLS
	UseTLS         bool
}

// ParseURL parses an optional user-configured relay URL:
//   - kong-relay://<token>@<host>:<port>[?fp=sha256:...&insecure=1]
//   - https://<token>@<host>:<port>[?fp=sha256:...]
//   - http://<token>@<host>:<port>
//   - turn://<user>:<pass>@<host>:<port>
//   - turns://<user>:<pass>@<host>:<port>
func ParseURL(raw string) (Config, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return Config{Kind: KindNone}, nil
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" {
		return Config{}, fmt.Errorf("invalid relay URL %q", raw)
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	q := u.Query()
	fp := strings.ToLower(strings.TrimSpace(q.Get("fp")))
	if fp != "" {
		if !strings.HasPrefix(fp, "sha256:") || len(strings.TrimPrefix(fp, "sha256:")) != 64 {
			return Config{}, errors.New("relay URL fp query must be sha256:<64-hex>")
		}
		if _, err := hex.DecodeString(strings.TrimPrefix(fp, "sha256:")); err != nil {
			return Config{}, errors.New("relay URL fp query has invalid hex")
		}
	}

	switch scheme {
	case "kong-relay", "https", "http":
		useTLS := scheme != "http"
		if q.Get("insecure") == "1" || strings.EqualFold(q.Get("insecure"), "true") {
			useTLS = false
		}
		hostPort := u.Host
		if _, _, sErr := net.SplitHostPort(hostPort); sErr != nil {
			if useTLS {
				hostPort = net.JoinHostPort(u.Hostname(), "8443")
			} else {
				hostPort = net.JoinHostPort(u.Hostname(), "80")
			}
		}
		tok := ""
		if u.User != nil {
			tok = u.User.Username()
			if pw, ok := u.User.Password(); ok && pw != "" && tok == "" {
				tok = pw
			}
		}
		if tok == "" {
			tok = strings.TrimSpace(q.Get("token"))
		}
		return Config{
			Kind:           KindKongRelay,
			RawURL:         s,
			Host:           hostPort,
			Hostname:       u.Hostname(),
			Token:          tok,
			TLSFingerprint: fp,
			UseTLS:         useTLS,
		}, nil

	case "turn", "turns":
		useTLS := scheme == "turns"
		hostPort := u.Host
		if _, _, sErr := net.SplitHostPort(hostPort); sErr != nil {
			if useTLS {
				hostPort = net.JoinHostPort(u.Hostname(), "5349")
			} else {
				hostPort = net.JoinHostPort(u.Hostname(), "3478")
			}
		}
		var user, pass string
		if u.User != nil {
			user = u.User.Username()
			pass, _ = u.User.Password()
		}
		return Config{
			Kind:     KindTURN,
			RawURL:   s,
			Host:     hostPort,
			Hostname: u.Hostname(),
			Username: user,
			Password: pass,
			UseTLS:   useTLS,
		}, nil

	default:
		return Config{}, fmt.Errorf("unsupported relay URL scheme %q", u.Scheme)
	}
}

// FormatKongRelayURL renders a single shareable relay URL suitable for pasting into Kong Settings.
func FormatKongRelayURL(hostPort, token, tlsFingerprint string, useTLS bool) string {
	u := &url.URL{
		Scheme: "kong-relay",
		Host:   hostPort,
	}
	if strings.TrimSpace(token) != "" {
		u.User = url.User(strings.TrimSpace(token))
	}
	q := u.Query()
	if strings.TrimSpace(tlsFingerprint) != "" && useTLS {
		q.Set("fp", strings.ToLower(strings.TrimSpace(tlsFingerprint)))
	}
	if !useTLS {
		q.Set("insecure", "1")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// TLSConfig builds a client TLS config honoring either system roots or an explicit SPKI pin.
func (c Config) TLSConfig() *tls.Config {
	cfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		ServerName: c.Hostname,
	}
	if c.TLSFingerprint == "" {
		return cfg
	}
	wantFP := c.TLSFingerprint
	serverName := c.Hostname
	cfg.InsecureSkipVerify = true
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 {
			return errors.New("relay presented no TLS certificate")
		}
		leaf := cs.PeerCertificates[0]
		now := time.Now()
		if now.Before(leaf.NotBefore) || now.After(leaf.NotAfter) {
			return errors.New("relay TLS certificate expired or not yet valid")
		}
		sum := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
		gotFP := "sha256:" + hex.EncodeToString(sum[:])
		if gotFP == wantFP {
			return nil
		}
		opts := x509.VerifyOptions{
			DNSName:       serverName,
			CurrentTime:   now,
			Intermediates: x509.NewCertPool(),
		}
		for _, ic := range cs.PeerCertificates[1:] {
			opts.Intermediates.AddCert(ic)
		}
		if _, err := leaf.Verify(opts); err == nil {
			return nil
		}
		return fmt.Errorf("relay TLS fingerprint mismatch (got %s, want %s)", gotFP, wantFP)
	}
	return cfg
}
