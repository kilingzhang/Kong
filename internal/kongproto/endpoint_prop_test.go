package kongproto

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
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

// A device key maps to its p2p:// endpoint and back without loss, whatever
// case or padding the caller used, and nothing but a device key is accepted
// as one: a host id, a short id or a path never names a device.
func TestProp_DeviceEndpointRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		key := propMixedCaseHexGen(64).Draw(t, "key")
		want := strings.ToLower(key)
		pad := propPadGen().Draw(t, "pad")
		slash := rapid.SampledFrom([]string{"", "/", "//"}).Draw(t, "slash")

		ep := FormatIrohP2PEndpoint(pad + key + pad)
		if ep != "p2p://"+want {
			t.Fatalf("FormatIrohP2PEndpoint(%q) = %q", key, ep)
		}
		if got, ok := ParseP2PEndpoint(pad + ep + slash + pad); !ok || got != want {
			t.Fatalf("ParseP2PEndpoint(%q) = (%q, %v), want %q", ep, got, ok, want)
		}
		if err := ValidateRemoteEndpoint(ep); err != nil {
			t.Fatalf("ValidateRemoteEndpoint(%q): %v", ep, err)
		}

		hostHex := propHexGen(32).Draw(t, "hostHex")
		for _, bad := range []string{
			"p2p://hostid:" + hostHex, "p2p://" + hostHex, "p2p://" + want + "/x", "p2p://" + want[:63],
			"https://10.0.0.8:8421", "relay://" + want, "ssh://" + want, "",
		} {
			if got, ok := ParseP2PEndpoint(bad); ok {
				t.Fatalf("ParseP2PEndpoint(%q) accepted %q", bad, got)
			}
			if ValidateRemoteEndpoint(bad) == nil {
				t.Fatalf("ValidateRemoteEndpoint accepted %q", bad)
			}
		}
		if FormatIrohP2PEndpoint("hostid:"+hostHex) != "" || FormatIrohP2PEndpoint(hostHex) != "" {
			t.Fatalf("FormatIrohP2PEndpoint accepted the host id %q", hostHex)
		}
	})
}

// Whatever string is parsed, a device endpoint yields exactly the 64 hex
// digits it names and formats back to the same canonical endpoint.
func FuzzParseDeviceEndpoint(f *testing.F) {
	for _, seed := range []string{
		"p2p://" + strings.Repeat("ab", 32), " P2P://x ", "p2p://hostid:0123456789abcdef", "relay://hostid:abc",
		"unix:///tmp/kong.sock", "ssh://host", "https://a.example", "p2p://", "p2p:// x", "\x00", "",
	} {
		f.Add(seed)
	}
	key := regexp.MustCompile(`^[0-9a-f]{64}$`)
	f.Fuzz(func(t *testing.T, endpoint string) {
		got, ok := ParseP2PEndpoint(endpoint)
		if !ok {
			if got != "" {
				t.Fatalf("rejected endpoint %q still returned %q", endpoint, got)
			}
			return
		}
		if !key.MatchString(got) {
			t.Fatalf("ParseP2PEndpoint(%q) = %q is not a device key", endpoint, got)
		}
		if FormatIrohP2PEndpoint(got) != "p2p://"+got {
			t.Fatalf("device key %q does not format back", got)
		}
	})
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
