package kongrpc

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/kongproto"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPairingBundleEncodeParseAndMultiEndpointExchange(t *testing.T) {
	nonce := strings.Repeat("a", 64)
	credential := strings.Repeat("b", 64)
	fp := "sha256:" + strings.Repeat("f", 64)

	dead := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close()

	live := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.RequestURI() != "/api/pair/exchange" {
			http.NotFound(w, r)
			return
		}
		var in struct {
			Token string `json:"token"`
			PIN   string `json:"pin"`
			Label string `json:"label"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		if in.Token != nonce && in.PIN != "123456" {
			http.Error(w, "invalid or expired", http.StatusForbidden)
			return
		}
		if in.Label != "Kong Mobile" {
			t.Errorf("label = %q", in.Label)
		}
		_ = json.NewEncoder(w).Encode(kongproto.PairExchangeResult{
			Token: credential,
			Host: kongproto.HostCard{
				HostID:         "host-studio-1",
				Label:          "Studio Mac",
				Endpoints:      []string{"https://192.168.1.10:8421", "https://studio.tail.ts.net"},
				TLSFingerprint: fp,
			},
		})
	}))
	defer live.Close()

	bundle := kongproto.PairingBundle{
		Version:   2,
		HostID:    "host-studio-1",
		Label:     "Studio Mac",
		Endpoints: []string{deadURL, live.URL},
		TLSFP:     strings.ToUpper(fp),
		Token:     nonce,
	}
	code, err := EncodePairingCode(bundle)
	if err != nil {
		t.Fatalf("EncodePairingCode: %v", err)
	}
	if !strings.HasPrefix(code, "kong://pair?b=") {
		t.Fatalf("unexpected pairing code format: %q", code)
	}
	parsed, err := ParsePairingCode(code)
	if err != nil {
		t.Fatalf("ParsePairingCode(deep link): %v", err)
	}
	if parsed.HostID != "host-studio-1" || parsed.TLSFP != fp || len(parsed.Endpoints) != 2 {
		t.Fatalf("unexpected parsed bundle: %+v", parsed)
	}
	bare := strings.TrimPrefix(code, "kong://pair?b=")
	parsedBare, err := ParsePairingCode("  " + bare + "\n")
	if err != nil || parsedBare.Token != nonce {
		t.Fatalf("ParsePairingCode(bare): parsed=%+v err=%v", parsedBare, err)
	}

	// Dead first endpoint + live second endpoint should succeed cleanly and return enriched HostRecord.
	rec, err := exchangePairingBundleWithClient(context.Background(), parsed, "Kong Mobile", nil, live.Client())
	if err != nil {
		t.Fatalf("exchangePairingBundleWithClient: %v", err)
	}
	if rec.HostID != "host-studio-1" || rec.Label != "Studio Mac" || rec.Token != credential || rec.TLSFingerprint != fp {
		t.Fatalf("unexpected exchanged HostRecord: %+v", rec)
	}
	if len(rec.Endpoints) < 2 || rec.Endpoints[0] != "https://192.168.1.10:8421" {
		t.Fatalf("expected server HostCard endpoints preserved LAN-first, got %v", rec.Endpoints)
	}

	// Wrong token rejects cleanly with ErrPairingRejected.
	bad := parsed
	bad.Token = strings.Repeat("c", 64)
	if _, err := exchangePairingBundleWithClient(context.Background(), bad, "Kong Mobile", nil, live.Client()); !errors.Is(err, ErrPairingRejected) {
		t.Fatalf("expected ErrPairingRejected, got %v", err)
	}

	// PIN exchange succeeds as well.
	pinRec, err := exchangePairingPINWithClient(context.Background(), live.URL, fp, "123456", "Kong Mobile", nil, live.Client())
	if err != nil || pinRec.Token != credential || pinRec.HostID != "host-studio-1" {
		t.Fatalf("exchangePairingPINWithClient: rec=%+v err=%v", pinRec, err)
	}
}

func TestParsePairingCodeAndValidateRemoteEndpointRejections(t *testing.T) {
	for _, bad := range []string{
		"",
		"https://host/#pair=" + strings.Repeat("a", 64),
		"kong://pair?url=https://host/#pair=" + strings.Repeat("a", 64),
		"kong://pair?b=not-valid-base64",
	} {
		if _, err := ParsePairingCode(bad); !errors.Is(err, ErrInvalidPairing) {
			t.Errorf("ParsePairingCode(%q) = %v, want ErrInvalidPairing", bad, err)
		}
	}
	nonce := strings.Repeat("a", 64)
	for _, endpoint := range []string{"", "unix:///path", "ssh://host", "https://host/#pair=" + nonce} {
		if err := kongproto.ValidateRemoteEndpoint(endpoint); !errors.Is(err, kongproto.ErrInvalidRemoteEndpoint) {
			t.Errorf("direct endpoint %s error = %v", endpoint, err)
		}
	}
	for _, endpoint := range []string{"https://host", "wss://host", "http://host", "ws://host", "tcp://host:8080"} {
		if err := kongproto.ValidateRemoteEndpoint(endpoint); err != nil {
			t.Errorf("direct endpoint %s error = %v", endpoint, err)
		}
	}
}

func TestApplyHostsPairMetadataPinsIdentityAndFiltersEndpoints(t *testing.T) {
	rec, err := applyHostsPairMetadata(kongproto.HostRecord{
		HostID: "hostid:target",
		Endpoints: []string{
			"https://192.168.1.10:8421",
			"https://target.tail.ts.net",
			"p2p://target",
		},
	}, kongproto.HostsPairInput{
		HostID:              "hostid:target",
		Source:              "lan",
		TransportSelections: []string{"lan"},
		RegistryManaged:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !rec.RegistryManaged || rec.Source != "lan" ||
		!slices.Equal(rec.TransportSelections, []string{"lan"}) ||
		!slices.Equal(rec.Endpoints, []string{"https://192.168.1.10:8421"}) {
		t.Fatalf("paired metadata = %+v", rec)
	}

	if _, err := applyHostsPairMetadata(kongproto.HostRecord{HostID: "hostid:other"}, kongproto.HostsPairInput{
		HostID: "hostid:target",
	}); err == nil {
		t.Fatal("expected mismatched paired host identity to be rejected")
	}
}

func TestExchangePairingBundleEarlyWinSkipsSlowEndpoint(t *testing.T) {
	nonce := strings.Repeat("d", 64)
	credential := strings.Repeat("e", 64)
	fp := "sha256:" + strings.Repeat("1", 64)

	fast := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(kongproto.PairExchangeResult{
			Token: credential,
			Host: kongproto.HostCard{
				HostID:         "host-early",
				Label:          "Fast Host",
				Endpoints:      []string{"https://192.168.1.50:8421"},
				TLSFingerprint: fp,
			},
		})
	}))
	defer fast.Close()

	var slowHits atomic.Int32
	slow := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slowHits.Add(1)
		time.Sleep(2 * time.Second)
	}))
	defer slow.Close()

	start := time.Now()
	rec, err := exchangePairingBundleWithClient(context.Background(), kongproto.PairingBundle{
		Version:   2,
		HostID:    "host-early",
		Label:     "Fast Host",
		Endpoints: []string{fast.URL, slow.URL},
		TLSFP:     fp,
		Token:     nonce,
	}, "Kong Mobile", nil, fast.Client())
	if err != nil {
		t.Fatalf("exchangePairingBundleWithClient: %v", err)
	}
	if time.Since(start) > 180*time.Millisecond {
		t.Fatalf("expected early win faster than stagger, took %v", time.Since(start))
	}
	if rec.Token != credential || slowHits.Load() != 0 {
		t.Fatalf("expected fast token and zero slow endpoint dials, got token=%q slowHits=%d", rec.Token, slowHits.Load())
	}
}
