package kongproto

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func propHexGen(n int) *rapid.Generator[string] {
	return rapid.StringOfN(rapid.RuneFrom([]rune("0123456789abcdef")), n, n, -1)
}

func propMixedCaseHexGen(n int) *rapid.Generator[string] {
	return rapid.StringOfN(rapid.RuneFrom([]rune("0123456789abcdefABCDEF")), n, n, -1)
}

func propPadGen() *rapid.Generator[string] {
	return rapid.SampledFrom([]string{"", "", " ", "\t", "  ", "\n"})
}

func propDNSLabelGen() *rapid.Generator[string] {
	return rapid.StringMatching(`[a-z][a-z0-9]{0,7}`)
}

func propHostGen() *rapid.Generator[string] {
	return rapid.OneOf(
		rapid.Map(rapid.SliceOfN(propDNSLabelGen(), 1, 3), func(p []string) string { return strings.Join(p, ".") }),
		rapid.Map(rapid.SliceOfN(rapid.IntRange(1, 254), 4, 4), func(o []int) string {
			return fmt.Sprintf("%d.%d.%d.%d", o[0], o[1], o[2], o[3])
		}),
		rapid.SampledFrom([]string{"localhost", "mac.tail1234.ts.net", "100.64.0.3", "[::1]", "[fd7a:115c:a1e0::1]", "studio.local"}),
	)
}

// A socket path survives the unix:// endpoint encoding for every path the
// daemon can produce, including spaces, percent signs and non-ASCII names.
func TestProp_UnixEndpointRoundTrip(t *testing.T) {
	segment := rapid.StringOfN(rapid.RuneFrom([]rune("abcXYZ019 %#?&+=~.-_éß中")), 1, 12, -1)
	rapid.Check(t, func(t *rapid.T) {
		parts := rapid.SliceOfN(segment, 1, 5).Draw(t, "parts")
		sock := "/" + strings.Join(parts, "/")
		endpoint := UnixEndpoint(sock)
		if !strings.HasPrefix(endpoint, "unix://") {
			t.Fatalf("UnixEndpoint(%q) = %q", sock, endpoint)
		}
		if strings.ContainsAny(strings.TrimPrefix(endpoint, "unix://"), " ?#") {
			t.Fatalf("UnixEndpoint(%q) = %q leaves URL metacharacters unescaped", sock, endpoint)
		}
		got, err := ParseUnixEndpoint(endpoint)
		if err != nil || got != filepath.Clean(sock) {
			t.Fatalf("ParseUnixEndpoint(UnixEndpoint(%q)) = (%q, %v)", sock, got, err)
		}
		if UnixEndpoint(got) != endpoint {
			t.Fatalf("re-encoding %q gives %q, want %q", got, UnixEndpoint(got), endpoint)
		}
	})
}

// Host IDs ("hostid:" + 32 hex) and Iroh endpoint IDs (64 hex) map to p2p://
// and relay:// endpoints and back without loss, whatever case or padding the
// caller used, and the two identifier kinds are never confused.
func TestProp_P2PAndRelayEndpointRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		hostHex := propHexGen(32).Draw(t, "hostHex")
		hostID := "hostid:" + hostHex
		pad := propPadGen().Draw(t, "pad")
		slash := rapid.SampledFrom([]string{"", "/", "//"}).Draw(t, "slash")

		for _, form := range []string{hostID, hostHex} {
			p2p := FormatP2PEndpoint(pad + form + pad)
			if p2p != "p2p://"+hostHex {
				t.Fatalf("FormatP2PEndpoint(%q) = %q", form, p2p)
			}
			irohID, legacy, ok := ParseP2PTarget(pad + p2p + slash + pad)
			if !ok || irohID != "" || legacy != hostID {
				t.Fatalf("ParseP2PTarget(%q) = (%q, %q, %v), want legacy %q", p2p, irohID, legacy, ok, hostID)
			}
			if got, ok := ParseP2PEndpoint(p2p); !ok || got != hostID {
				t.Fatalf("ParseP2PEndpoint(%q) = (%q, %v)", p2p, got, ok)
			}
			relay := FormatRelayEndpoint(pad + form + pad)
			if got, ok := ParseRelayEndpoint(pad + relay + slash + pad); !ok || got != hostID {
				t.Fatalf("ParseRelayEndpoint(%q) = (%q, %v), want %q", relay, got, ok, hostID)
			}
			if _, ok := ParseRelayEndpoint(p2p); ok {
				t.Fatalf("ParseRelayEndpoint accepted the p2p endpoint %q", p2p)
			}
			if _, ok := ParseP2PEndpoint(relay); ok {
				t.Fatalf("ParseP2PEndpoint accepted the relay endpoint %q", relay)
			}
		}

		iroh := propMixedCaseHexGen(64).Draw(t, "iroh")
		want := strings.ToLower(iroh)
		for _, ep := range []string{FormatIrohP2PEndpoint(pad + iroh + pad), FormatP2PEndpoint(pad + iroh + pad)} {
			if ep != "p2p://"+want {
				t.Fatalf("formatting Iroh id %q gave %q", iroh, ep)
			}
			irohID, legacy, ok := ParseP2PTarget(ep + slash)
			if !ok || irohID != want || legacy != "" {
				t.Fatalf("ParseP2PTarget(%q) = (%q, %q, %v), want Iroh id %q", ep, irohID, legacy, ok, want)
			}
		}
		if FormatIrohP2PEndpoint(hostID) != "" || FormatIrohP2PEndpoint(hostHex) != "" {
			t.Fatalf("FormatIrohP2PEndpoint accepted the host id %q", hostID)
		}
	})
}

type propEndpointParts struct {
	scheme   string
	userinfo string
	host     string
	port     string
	path     string
	query    string
	fragment string
}

func (p propEndpointParts) String() string {
	var b strings.Builder
	b.WriteString(p.scheme + "://")
	if p.userinfo != "" {
		b.WriteString(p.userinfo + "@")
	}
	b.WriteString(p.host)
	if p.port != "" {
		b.WriteString(":" + p.port)
	}
	b.WriteString(p.path)
	if p.query != "" {
		b.WriteString("?" + p.query)
	}
	if p.fragment != "" {
		b.WriteString("#" + p.fragment)
	}
	return b.String()
}

// A network endpoint is accepted exactly when it is a bare origin on one of
// the five supported schemes: no credentials, no path beyond "/", no query and
// no fragment. Whatever is accepted is reported as encrypted only for TLS
// schemes, so a plaintext address can never be shown or treated as secure.
func TestProp_RemoteEndpointValidationAndEncryption(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		parts := propEndpointParts{
			scheme:   rapid.SampledFrom([]string{"https", "wss", "http", "ws", "tcp", "https", "ftp", "file", "ssh", "unix", "javascript"}).Draw(t, "scheme"),
			userinfo: rapid.SampledFrom([]string{"", "", "", "user", "user:pw", "trusted.example"}).Draw(t, "userinfo"),
			host:     propHostGen().Draw(t, "host"),
			port:     rapid.SampledFrom([]string{"", "443", "8421", "80"}).Draw(t, "port"),
			path:     rapid.SampledFrom([]string{"", "", "/", "/api", "/a/b", "//"}).Draw(t, "path"),
			query:    rapid.SampledFrom([]string{"", "", "", "token=1", "x"}).Draw(t, "query"),
			fragment: rapid.SampledFrom([]string{"", "", "", "frag"}).Draw(t, "fragment"),
		}
		endpoint := parts.String()
		supported := slices.Contains([]string{"https", "wss", "http", "ws", "tcp"}, parts.scheme)
		wantValid := supported && parts.userinfo == "" && (parts.path == "" || parts.path == "/") &&
			parts.query == "" && parts.fragment == ""
		err := ValidateRemoteEndpoint(endpoint)
		if (err == nil) != wantValid {
			t.Fatalf("ValidateRemoteEndpoint(%q) = %v, want valid=%v", endpoint, err, wantValid)
		}
		if err != nil {
			return
		}
		wantEncrypted := parts.scheme == "https" || parts.scheme == "wss"
		for _, form := range []string{endpoint, strings.ToUpper(parts.scheme) + endpoint[len(parts.scheme):], " " + endpoint + "\n"} {
			if got := EndpointCarriesEncryption(form); got != wantEncrypted {
				t.Fatalf("EndpointCarriesEncryption(%q) = %v, want %v", form, got, wantEncrypted)
			}
		}
		u, pErr := url.Parse(endpoint)
		if pErr != nil || u.User != nil || u.Hostname() == "" {
			t.Fatalf("accepted endpoint %q does not parse as a plain origin: %v", endpoint, pErr)
		}
	})
}

// No string is reported as encrypted unless it names an encrypted transport.
func FuzzEndpointClassification(f *testing.F) {
	for _, seed := range []string{
		"https://10.0.0.8:8421", "wss://mac.tail.ts.net", "http://10.0.0.8", "ws://x", "tcp://1.2.3.4:5",
		"p2p://hostid:0123456789abcdef", "relay://hostid:abc", "unix:///tmp/kong.sock", "ssh://host",
		"https://user@evil.example", "https://a.example/path?x#y", " HTTPS://A ", "p2p://", "relay:// x", "\x00", "",
	} {
		f.Add(seed)
	}
	encrypted := []string{"wss://", "https://", "p2p://", "relay://", "ssh://", "unix://", "tailscale://", "tsnet://"}
	transports := []string{"local", "ssh", "p2p", "relay", "tailscale", "https", "lan", "tcp"}
	f.Fuzz(func(t *testing.T, endpoint string) {
		lower := strings.ToLower(strings.TrimSpace(endpoint))
		hasEncryptedScheme := slices.ContainsFunc(encrypted, func(prefix string) bool { return strings.HasPrefix(lower, prefix) })
		if got := EndpointCarriesEncryption(endpoint); got != hasEncryptedScheme {
			t.Fatalf("EndpointCarriesEncryption(%q) = %v", endpoint, got)
		}
		transport := TransportForEndpoint(endpoint)
		if !slices.Contains(transports, transport) {
			t.Fatalf("TransportForEndpoint(%q) = %q, not a known transport", endpoint, transport)
		}
		if got := NormalizeTransportSelections([]string{transport}); len(got) != 1 || got[0] != transport {
			t.Fatalf("transport %q of %q is not a selectable transport: %v", transport, endpoint, got)
		}
		if ValidateRemoteEndpoint(endpoint) == nil {
			_, _, isP2P := ParseP2PTarget(endpoint)
			_, isRelay := ParseRelayEndpoint(endpoint)
			if !isP2P && !isRelay {
				if u, err := url.Parse(endpoint); err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Hostname() == "" {
					t.Fatalf("accepted endpoint %q is not a bare origin", endpoint)
				}
			}
		}
		_ = SortEndpointsByPreference([]string{endpoint, "https://10.0.0.1"})
	})
}

// SortEndpointsByPreference keeps every distinct non-empty endpoint exactly
// once, orders them by transport rank, keeps the caller's order inside one
// rank, and is idempotent.
func TestProp_SortEndpointsByPreferenceIsStablePermutation(t *testing.T) {
	endpointGen := rapid.OneOf(
		rapid.Custom(func(t *rapid.T) string {
			scheme := rapid.SampledFrom([]string{"https", "wss", "tcp", "http"}).Draw(t, "scheme")
			return scheme + "://" + propHostGen().Draw(t, "host") + ":8421"
		}),
		rapid.Map(propHexGen(8), func(h string) string { return "p2p://hostid:" + h }),
		rapid.Map(propHexGen(8), func(h string) string { return "relay://hostid:" + h }),
		rapid.SampledFrom([]string{"unix:///tmp/kong.sock", "ssh://build-box", "", "  ", "tailnet://node"}),
	)
	rapid.Check(t, func(t *rapid.T) {
		raw := rapid.SliceOfN(endpointGen, 0, 12).Draw(t, "endpoints")
		padded := make([]string, len(raw))
		for i, ep := range raw {
			padded[i] = propPadGen().Draw(t, "pad") + ep
		}
		got := SortEndpointsByPreference(padded)

		var want []string
		for _, ep := range raw {
			ep = strings.TrimSpace(ep)
			if ep != "" && !slices.Contains(want, ep) {
				want = append(want, ep)
			}
		}
		rank := func(ep string) int {
			return slices.Index([]string{"local", "lan", "tailscale", "p2p", "https", "tcp", "relay", "ssh"}, TransportForEndpoint(ep))
		}
		sort.SliceStable(want, func(i, j int) bool { return rank(want[i]) < rank(want[j]) })
		if !slices.Equal(got, want) {
			t.Fatalf("SortEndpointsByPreference(%q)\n got  %q\n want %q", padded, got, want)
		}
		if again := SortEndpointsByPreference(got); !slices.Equal(again, got) {
			t.Fatalf("sorting twice changed the order: %q -> %q", got, again)
		}
		selected := EndpointsForTransports(got, []string{"lan", "p2p"})
		for _, ep := range selected {
			if tr := TransportForEndpoint(ep); tr != "lan" && tr != "p2p" {
				t.Fatalf("EndpointsForTransports returned %q (%s) outside the selection", ep, tr)
			}
		}
		if len(EndpointsForTransports(got, nil)) != 0 {
			t.Fatal("an empty transport selection must select nothing")
		}
	})
}

// Domain: every string accepted as a transport selection, in every casing and
// padding the settings UI and stored profiles use (8 names x 4 spellings), plus
// the names TransportForEndpoint can return. Selection and classification use
// one vocabulary, and normalising is idempotent and order preserving.
func TestProof_TransportVocabularyIsClosed(t *testing.T) {
	names := []string{"lan", "tailscale", "p2p", "relay", "ssh", "https", "tcp", "local"}
	var spelled []string
	for _, name := range names {
		spelled = append(spelled, name, strings.ToUpper(name), " "+name+" ", strings.ToUpper(name[:1])+name[1:])
	}
	got := NormalizeTransportSelections(spelled)
	if !slices.Equal(got, names) {
		t.Fatalf("NormalizeTransportSelections(%q) = %q, want %q", spelled, got, names)
	}
	if again := NormalizeTransportSelections(got); !slices.Equal(again, got) {
		t.Fatalf("normalising twice changed the selection: %q", again)
	}
	if out := NormalizeTransportSelections([]string{"", "wifi", "tailnet", "http", "icloud"}); len(out) != 0 {
		t.Fatalf("unknown transports survived normalisation: %q", out)
	}
	ranks := map[int]string{}
	for _, name := range names {
		r := transportPreferenceRank(name)
		if other, dup := ranks[r]; dup || r < 0 || r > 7 {
			t.Fatalf("transport %q has rank %d shared with %q or out of range", name, r, other)
		}
		ranks[r] = name
	}
	if transportPreferenceRank("wifi") != 8 {
		t.Fatal("unknown transports must rank after every known one")
	}
}

// A pairing proof names its device key only for the purpose and challenge it
// was signed for. Any other purpose, challenge, key or signature yields no key.
func TestProp_PairingDeviceProofBindsPurposeChallengeAndKey(t *testing.T) {
	purposes := []PairingProofPurpose{PairingProofExchange, PairingProofConnection}
	rapid.Check(t, func(t *rapid.T) {
		seed := rapid.SliceOfN(rapid.Byte(), ed25519.SeedSize, ed25519.SeedSize).Draw(t, "seed")
		key := ed25519.NewKeyFromSeed(seed)
		purpose := rapid.SampledFrom(purposes).Draw(t, "purpose")
		challenge := rapid.StringMatching(`[A-Za-z0-9_\-]{1,40}`).Draw(t, "challenge")
		pad := propPadGen().Draw(t, "pad")

		proof := SignPairingDevice(key, purpose, pad+challenge+pad)
		if proof == nil {
			t.Fatalf("SignPairingDevice(%q) returned nil", challenge)
		}
		wantKey := base64.RawURLEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
		if got := proof.VerifiedKey(purpose, challenge); got != wantKey {
			t.Fatalf("VerifiedKey = %q, want %q", got, wantKey)
		}

		parsed := ParsePairingDeviceHeader(proof.HeaderValue())
		if parsed == nil || parsed.VerifiedKey(purpose, challenge) != wantKey {
			t.Fatalf("proof did not survive the header round trip: %+v", parsed)
		}
		if parsed.HeaderValue() != proof.HeaderValue() {
			t.Fatal("header value is not stable across a round trip")
		}

		for _, other := range purposes {
			if other != purpose && proof.VerifiedKey(other, challenge) != "" {
				t.Fatalf("proof for %q verified for purpose %q", purpose, other)
			}
		}
		otherChallenge := rapid.StringMatching(`[A-Za-z0-9_\-]{1,40}`).Draw(t, "otherChallenge")
		if otherChallenge != challenge && proof.VerifiedKey(purpose, otherChallenge) != "" {
			t.Fatalf("proof for challenge %q verified for %q", challenge, otherChallenge)
		}
		if proof.VerifiedKey(purpose, "") != "" || proof.VerifiedKey(purpose, " \t") != "" {
			t.Fatal("proof verified for an empty challenge")
		}

		flip := rapid.IntRange(0, ed25519.PublicKeySize+ed25519.SignatureSize-1).Draw(t, "flip")
		bit := byte(1) << rapid.IntRange(0, 7).Draw(t, "bit")
		tampered := &PairingDeviceProof{PublicKey: slices.Clone(proof.PublicKey), Signature: slices.Clone(proof.Signature)}
		if flip < ed25519.PublicKeySize {
			tampered.PublicKey[flip] ^= bit
		} else {
			tampered.Signature[flip-ed25519.PublicKeySize] ^= bit
		}
		if got := tampered.VerifiedKey(purpose, challenge); got != "" {
			t.Fatalf("tampered proof (byte %d) still verified as %q", flip, got)
		}
		if SignPairingDevice(key, purpose, pad) != nil || SignPairingDevice(key[:31], purpose, challenge) != nil {
			t.Fatal("signing must refuse an empty challenge or a short key")
		}
	})
}

// Header values come straight from an HTTP request. Parsing never panics and
// yields a proof only for exactly 96 bytes of unpadded base64url, which then
// re-encodes to the same header.
func FuzzParsePairingDeviceHeader(f *testing.F) {
	key := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	f.Add(SignPairingDevice(key, PairingProofExchange, "challenge").HeaderValue())
	f.Add("")
	f.Add(strings.Repeat("A", 128))
	f.Add(strings.Repeat("A", 127) + "=")
	f.Add(strings.Repeat("A", 126) + "\r\n")
	f.Add(strings.Repeat("+", 128))
	f.Fuzz(func(t *testing.T, value string) {
		proof := ParsePairingDeviceHeader(value)
		if proof == nil {
			return
		}
		if len(proof.PublicKey) != ed25519.PublicKeySize || len(proof.Signature) != ed25519.SignatureSize {
			t.Fatalf("parsed proof has sizes %d/%d", len(proof.PublicKey), len(proof.Signature))
		}
		if proof.HeaderValue() != value {
			t.Fatalf("header %q re-encodes to %q", value, proof.HeaderValue())
		}
		_ = proof.VerifiedKey(PairingProofConnection, "challenge")
	})
}

// A TLS fingerprint normalises to "sha256:" plus 64 lowercase hex digits or is
// rejected; normalising is idempotent and ignores case and padding.
func TestProp_TLSFingerprintNormalization(t *testing.T) {
	canonical := regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	rapid.Check(t, func(t *rapid.T) {
		raw := rapid.OneOf(
			rapid.Map(propMixedCaseHexGen(64), func(h string) string { return "sha256:" + h }),
			rapid.Map(propMixedCaseHexGen(64), func(h string) string { return "SHA256:" + h }),
			rapid.Map(propMixedCaseHexGen(63), func(h string) string { return "sha256:" + h }),
			rapid.Map(propMixedCaseHexGen(64), func(h string) string { return "sha1:" + h }),
			rapid.Map(propMixedCaseHexGen(64), func(h string) string { return h }),
			rapid.StringN(0, 80, -1),
		).Draw(t, "raw")
		padded := propPadGen().Draw(t, "pad") + raw + propPadGen().Draw(t, "pad")
		got, ok := NormalizeTLSFingerprint(padded)
		if !ok {
			if got != "" {
				t.Fatalf("rejected fingerprint %q still returned %q", padded, got)
			}
			return
		}
		if got == "" {
			if strings.TrimSpace(padded) != "" {
				t.Fatalf("non-empty fingerprint %q normalised to empty", padded)
			}
			return
		}
		if !canonical.MatchString(got) {
			t.Fatalf("NormalizeTLSFingerprint(%q) = %q is not canonical", padded, got)
		}
		if !strings.EqualFold(got, strings.TrimSpace(padded)) {
			t.Fatalf("NormalizeTLSFingerprint(%q) = %q changed more than case and padding", padded, got)
		}
		if again, ok := NormalizeTLSFingerprint(got); !ok || again != got {
			t.Fatalf("normalising %q twice gave (%q, %v)", got, again, ok)
		}
	})
}

type propArtideckURL struct {
	scheme   string
	userinfo string
	host     string
	port     string
	path     string
	query    string
}

func (p propArtideckURL) String() string {
	s := p.scheme + "://"
	if p.userinfo != "" {
		s += p.userinfo + "@"
	}
	s += p.host
	if p.port != "" {
		s += ":" + p.port
	}
	s += p.path
	if p.query != "" {
		s += "?" + p.query
	}
	return s
}

// An Artideck link opens inside Kong only when it points at the loopback Hub
// on one of its three ports over plain http without credentials, and names a
// known artifact kind with a single safe slug. Look-alike hosts, other ports,
// other schemes, credentials and path tricks are all refused.
func TestProp_ArtideckArtifactURLAcceptsOnlyLoopbackHub(t *testing.T) {
	kinds := []string{"artboard", "document", "whiteboard", "html", "slides", "verify", "storyboard", "preview", "report"}
	slugPattern := regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	rapid.Check(t, func(t *rapid.T) {
		kind := rapid.SampledFrom(append(slices.Clone(kinds), "admin", "", "Document")).Draw(t, "kind")
		slug := rapid.SampledFrom([]string{"plan-1", "A_b.c", "x", "..", ".", "", "a/b", "a%2Fb", "a b", "é", "...", "a..b"}).Draw(t, "slug")
		u := propArtideckURL{
			scheme:   rapid.SampledFrom([]string{"http", "http", "http", "https", "file", "ws"}).Draw(t, "scheme"),
			userinfo: rapid.SampledFrom([]string{"", "", "", "localhost", "127.0.0.1:27319"}).Draw(t, "userinfo"),
			host:     rapid.SampledFrom([]string{"localhost", "127.0.0.1", "[::1]", "localhost.evil.example", "127.0.0.1.evil.example", "evil.example", "10.0.0.5", "LOCALHOST", "0.0.0.0"}).Draw(t, "host"),
			port:     rapid.SampledFrom([]string{"27319", "27320", "27321", "", "80", "27322", "8080"}).Draw(t, "port"),
			path:     "/" + kind + "/" + slug + rapid.SampledFrom([]string{"", "/"}).Draw(t, "trail"),
			query:    rapid.SampledFrom([]string{"", "key=secret"}).Draw(t, "query"),
		}
		raw := u.String()
		loopback := u.host == "localhost" || u.host == "127.0.0.1" || u.host == "[::1]"
		hubPort := u.port == "27319" || u.port == "27320" || u.port == "27321"
		safePath := slices.Contains(kinds, kind) && slugPattern.MatchString(slug) && slug != "." && slug != ".."
		want := u.scheme == "http" && u.userinfo == "" && loopback && hubPort && safePath

		gotKind, gotSlug, ok := ParseArtideckArtifactURL(" " + raw + " ")
		if ok != want {
			t.Fatalf("ParseArtideckArtifactURL(%q) ok=%v, want %v", raw, ok, want)
		}
		if ok && (gotKind != kind || gotSlug != slug) {
			t.Fatalf("ParseArtideckArtifactURL(%q) = (%q, %q), want (%q, %q)", raw, gotKind, gotSlug, kind, slug)
		}
		if !ok && (gotKind != "" || gotSlug != "") {
			t.Fatalf("refused link %q still returned (%q, %q)", raw, gotKind, gotSlug)
		}

		origin := "http://" + u.host
		if u.port != "" {
			origin += ":" + u.port
		}
		wantLAN := u.scheme == "http" && u.userinfo == "" && safePath
		if _, _, ok := ParseArtideckLANArtifactURL(raw, origin); ok != wantLAN {
			t.Fatalf("ParseArtideckLANArtifactURL(%q, %q) ok=%v, want %v", raw, origin, ok, wantLAN)
		}
		if _, _, ok := ParseArtideckLANArtifactURL(raw, ""); ok {
			t.Fatalf("a link was accepted without an announced origin: %q", raw)
		}
		if _, _, ok := ParseArtideckLANArtifactURL(raw, "http://10.9.9.9:27319"); ok {
			t.Fatalf("link %q was accepted for a different announced origin", raw)
		}
	})
}

func FuzzParseArtideckArtifactURL(f *testing.F) {
	for _, seed := range []string{
		"http://localhost:27319/document/plan", "http://127.0.0.1:27320/", "http://[::1]:27321/html/a.b/",
		"http://localhost:27319@evil.example/document/x", "http://evil.example#@localhost:27319/document/x",
		"http://localhost:27319/document/../../etc", "http://localhost:27319/document/%2e%2e", "http://localhost:27319\\@evil.example/document/x",
		"//localhost:27319/document/x", "http://localhost:27319/document/x?key=1#frag", "",
	} {
		f.Add(seed, "http://192.168.1.20:27319")
	}
	kinds := []string{"library", "artboard", "document", "whiteboard", "html", "slides", "verify", "storyboard", "preview", "report"}
	slugPattern := regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	check := func(t *testing.T, raw, kind, slug string) {
		if !slices.Contains(kinds, kind) || !slugPattern.MatchString(slug) || slug == "." || slug == ".." {
			t.Fatalf("link %q produced the unsafe route (%q, %q)", raw, kind, slug)
		}
	}
	f.Fuzz(func(t *testing.T, raw, origin string) {
		if kind, slug, ok := ParseArtideckArtifactURL(raw); ok {
			check(t, raw, kind, slug)
			u, err := url.Parse(strings.TrimSpace(raw))
			if err != nil || u.Scheme != "http" || u.User != nil {
				t.Fatalf("accepted %q which is not a plain http URL", raw)
			}
			if host := u.Hostname(); host != "localhost" && host != "127.0.0.1" && host != "::1" {
				t.Fatalf("accepted %q whose host %q is not loopback", raw, host)
			}
			if port := u.Port(); port != "27319" && port != "27320" && port != "27321" {
				t.Fatalf("accepted %q on port %q", raw, port)
			}
		}
		if kind, slug, ok := ParseArtideckLANArtifactURL(raw, origin); ok {
			check(t, raw, kind, slug)
			u, uErr := url.Parse(strings.TrimSpace(raw))
			o, oErr := url.Parse(origin)
			if uErr != nil || oErr != nil || origin == "" || o.Scheme != "http" || u.Scheme != "http" || u.Host != o.Host || u.User != nil {
				t.Fatalf("accepted %q outside the announced origin %q", raw, origin)
			}
		}
		if kind, slug, ok := ParseArtideckArtifactPath(raw); ok {
			check(t, raw, kind, slug)
		}
	})
}

// Only Google's own account verification page is ever handed to the browser.
func TestProp_AntigravityVerificationURLTrust(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		raw := rapid.OneOf(
			rapid.Custom(func(t *rapid.T) string {
				host := rapid.SampledFrom([]string{
					"accounts.google.com", "accounts.google.com", "accounts.google.com.evil.example", "accounts-google.com",
					"evil.example", "user@accounts.google.com", "accounts.google.com@evil.example", "accounts.google.com:8443", "ACCOUNTS.GOOGLE.COM",
				}).Draw(t, "host")
				scheme := rapid.SampledFrom([]string{"https", "https", "http", "javascript", "HTTPS"}).Draw(t, "scheme")
				path := rapid.SampledFrom([]string{"/signin/continue", "/v3/signin/continue", "/signin/continue/", "/v4/signin/continue", "/o/oauth2/auth", ""}).Draw(t, "path")
				query := rapid.SampledFrom([]string{"?sarp=1&scc=1", "?continue=https://evil.example", "", "?", "?a=1#frag", "?a b", "?a\\b", "?a\nb"}).Draw(t, "query")
				return scheme + "://" + host + path + query
			}),
			rapid.StringN(0, 60, -1),
		).Draw(t, "raw")
		got := ValidateAntigravityVerificationURL(propPadGen().Draw(t, "pad") + raw)
		if got == "" {
			return
		}
		if got != strings.TrimSpace(raw) {
			t.Fatalf("validated URL %q differs from the input %q", got, raw)
		}
		u, err := url.Parse(got)
		if err != nil {
			t.Fatalf("accepted %q which does not parse: %v", got, err)
		}
		if u.Scheme != "https" || u.Host != "accounts.google.com" || u.User != nil || u.Fragment != "" {
			t.Fatalf("accepted %q: scheme=%q host=%q user=%v fragment=%q", got, u.Scheme, u.Host, u.User, u.Fragment)
		}
		if u.Path != "/signin/continue" && u.Path != "/v3/signin/continue" {
			t.Fatalf("accepted %q with path %q", got, u.Path)
		}
		if u.RawQuery == "" || len(got) > 4096 {
			t.Fatalf("accepted %q without a query or above the length cap", got)
		}
		if ValidateAntigravityVerificationURL(got) != got {
			t.Fatalf("validation is not idempotent for %q", got)
		}
	})
}

func FuzzValidateAntigravityVerificationURL(f *testing.F) {
	for _, seed := range []string{
		"https://accounts.google.com/signin/continue?sarp=1&scc=1&plt=AKgnsb",
		"https://accounts.google.com/v3/signin/continue?x=1",
		"https://accounts.google.com.evil.example/signin/continue?x=1",
		"https://accounts.google.com/signin/continue?x=1\nLocation: evil",
		"https://accounts.google.com@evil.example/signin/continue?x=1",
		"https://accounts.google.com/signin/continue?\u2028",
		"",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		got := ValidateAntigravityVerificationURL(raw)
		if got == "" {
			return
		}
		u, err := url.Parse(got)
		if err != nil || u.Scheme != "https" || u.Host != "accounts.google.com" || u.User != nil {
			t.Fatalf("accepted %q (parse error %v)", got, err)
		}
		for _, r := range got {
			if r < 0x20 || r == 0x7f || r == ' ' {
				t.Fatalf("accepted %q containing control or space characters", got)
			}
		}
	})
}
