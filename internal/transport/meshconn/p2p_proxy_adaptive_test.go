package meshconn

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/transport/p2p"
)

func TestSelectFastestIrohProxyAdaptive(t *testing.T) {
	targets := []string{"https://relay.example.test/"}
	proxyA := "http://127.0.0.1:7890"
	proxyB := "http://127.0.0.1:7891"

	t.Run("proxy wins when significantly faster than direct", func(t *testing.T) {
		got := selectFastestIrohProxy(context.Background(), targets, []string{proxyA}, func(_ context.Context, _ []string, p string) (time.Duration, bool) {
			if p == "" {
				return 350 * time.Millisecond, true
			}
			return 45 * time.Millisecond, true
		})
		if got != proxyA {
			t.Fatalf("got %q, want %q", got, proxyA)
		}
	})

	t.Run("direct wins when faster than proxy", func(t *testing.T) {
		got := selectFastestIrohProxy(context.Background(), targets, []string{proxyA}, func(_ context.Context, _ []string, p string) (time.Duration, bool) {
			if p == "" {
				return 28 * time.Millisecond, true
			}
			return 180 * time.Millisecond, true
		})
		if got != "" {
			t.Fatalf("got %q, want direct (empty)", got)
		}
	})

	t.Run("direct wins on tie within bias", func(t *testing.T) {
		got := selectFastestIrohProxy(context.Background(), targets, []string{proxyA}, func(_ context.Context, _ []string, p string) (time.Duration, bool) {
			if p == "" {
				return 80 * time.Millisecond, true
			}
			return 72 * time.Millisecond, true
		})
		if got != "" {
			t.Fatalf("got %q, want direct (empty) on 8ms tie", got)
		}
	})

	t.Run("proxy wins when direct is unreachable", func(t *testing.T) {
		got := selectFastestIrohProxy(context.Background(), targets, []string{proxyA, proxyB}, func(_ context.Context, _ []string, p string) (time.Duration, bool) {
			switch p {
			case "":
				return 0, false
			case proxyA:
				return 240 * time.Millisecond, true
			case proxyB:
				return 90 * time.Millisecond, true
			default:
				return 0, false
			}
		})
		if got != proxyB {
			t.Fatalf("got %q, want fastest reachable proxy %q", got, proxyB)
		}
	})

	t.Run("direct wins when proxy is dead", func(t *testing.T) {
		got := selectFastestIrohProxy(context.Background(), targets, []string{proxyA}, func(_ context.Context, _ []string, p string) (time.Duration, bool) {
			if p == "" {
				return 110 * time.Millisecond, true
			}
			return 0, false
		})
		if got != "" {
			t.Fatalf("got %q, want direct (empty) when proxy fails", got)
		}
	})
}

func TestProbeIrohRelayPathDirectAndProxyHTTP(t *testing.T) {
	// Simulate a relay endpoint (returns 404 on HEAD / like n0 relays).
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer relay.Close()

	// Simulate an HTTP proxy that forwards requests cleanly with 204.
	fastProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer fastProxy.Close()

	// Simulate a broken proxy returning 502 Bad Gateway.
	brokenProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer brokenProxy.Close()

	if _, ok := probeIrohRelayPath(context.Background(), []string{relay.URL}, "", nil); !ok {
		t.Fatal("expected direct HEAD probe to succeed on 404")
	}
	if _, ok := probeIrohRelayPath(context.Background(), []string{relay.URL}, fastProxy.URL, nil); !ok {
		t.Fatal("expected healthy proxy HEAD probe to succeed")
	}
	if _, ok := probeIrohRelayPath(context.Background(), []string{relay.URL}, brokenProxy.URL, nil); ok {
		t.Fatal("expected 502 proxy response to be rejected as unhealthy")
	}
}

func TestSelectFastestIrohProxyEarlyCut(t *testing.T) {
	targets := []string{"https://relay.example.test/"}
	deadProxy := "http://127.0.0.1:7899"

	start := time.Now()
	got := selectFastestIrohProxy(context.Background(), targets, []string{deadProxy}, func(ctx context.Context, _ []string, p string) (time.Duration, bool) {
		if p == "" {
			return 15 * time.Millisecond, true
		}
		// Simulate a hung proxy that blocks until context cancellation.
		<-ctx.Done()
		return 0, false
	})
	elapsed := time.Since(start)
	if got != "" {
		t.Fatalf("got %q, want direct (empty)", got)
	}
	if elapsed > 600*time.Millisecond {
		t.Fatalf("early-cut took %v, expected < 600ms instead of full 2.5s timeout", elapsed)
	}
}

func TestParseIrohRelayProbeTargetsMergesCustomWithDefaults(t *testing.T) {
	custom := "https://relay-cn.example.com, https://aps1-1.relay.n0.iroh.link/"
	merged := ParseIrohRelayProbeTargets(custom, false)
	wantMerged := []string{
		"https://relay-cn.example.com",
		"https://aps1-1.relay.n0.iroh.link/",
		"https://usw1-1.relay.n0.iroh.link/",
		"https://use1-1.relay.n0.iroh.link/",
		"https://euc1-1.relay.n0.iroh.link/",
	}
	if !reflect.DeepEqual(merged, wantMerged) {
		t.Fatalf("merged targets = %v, want %v", merged, wantMerged)
	}

	onlyCustom := ParseIrohRelayProbeTargets(custom, true)
	wantOnly := []string{
		"https://relay-cn.example.com",
		"https://aps1-1.relay.n0.iroh.link/",
	}
	if !reflect.DeepEqual(onlyCustom, wantOnly) {
		t.Fatalf("custom-only targets = %v, want %v", onlyCustom, wantOnly)
	}
}

func TestClassifyIrohDirectAddrsAndProbeWarnings(t *testing.T) {
	pub, fake := kongproto.ClassifyIrohDirectAddrs([]string{
		"192.168.31.241:56607",
		"10.0.0.231:62155",
		"100.64.0.4:56607",
		"198.18.0.1:56607",
	})
	if len(pub) != 0 || !fake {
		t.Fatalf("expected no public addrs and fakeIPTUN=true, got pub=%v fake=%t", pub, fake)
	}

	warnings := BuildP2PProbeWarnings([]kongproto.IrohRelayStatus{{URL: "https://usw1-1.relay.n0.iroh.link./", Connected: true}}, false, fake, []p2p.RelayProbeResult{
		{URL: "https://usw1-1.relay.n0.iroh.link/", Reachable: true, RTTMs: 480, ResolvedIP: "198.18.0.30", FakeIP: true},
	})
	wantWarnings := []string{p2p.WarnFakeIPTUNBlockingQAD, p2p.WarnHighRelayLatency}
	if !reflect.DeepEqual(warnings, wantWarnings) {
		t.Fatalf("warnings = %v, want %v", warnings, wantWarnings)
	}

	pub2, fake2 := kongproto.ClassifyIrohDirectAddrs([]string{
		"192.168.1.10:50000",
		"114.114.114.114:50000",
	})
	if !reflect.DeepEqual(pub2, []string{"114.114.114.114:50000"}) || fake2 {
		t.Fatalf("expected public addr without fakeIPTUN, got pub=%v fake=%t", pub2, fake2)
	}

	warningsOK := BuildP2PProbeWarnings([]kongproto.IrohRelayStatus{{URL: "https://relay-cn.example.com/", Connected: true}}, true, false, []p2p.RelayProbeResult{
		{URL: "https://relay-cn.example.com", Reachable: true, RTTMs: 28, ResolvedIP: "114.114.114.114"},
	})
	if len(warningsOK) != 0 {
		t.Fatalf("expected no warnings for healthy low-latency public P2P, got %v", warningsOK)
	}

	filtered := kongproto.FilterPublishableIrohDirectAddrs([]string{
		"127.0.0.1:53926",
		"[::1]:53926",
		"192.168.1.10:50000",
		"100.64.0.3:63253",
		"[::ffff:100.64.0.4]:63253",
		"169.254.10.2:50000",
		"[fe80::1]:50000",
		"198.18.0.1:50000",
		"203.0.113.30:12509",
		"198.19.0.5:50000",
		"0.0.0.0:50000",
		"224.0.0.1:50000",
	})
	wantFiltered := []string{"192.168.1.10:50000", "203.0.113.30:12509"}
	if !reflect.DeepEqual(filtered, wantFiltered) {
		t.Fatalf("FilterPublishableIrohDirectAddrs = %v, want %v", filtered, wantFiltered)
	}
	dialable := kongproto.FilterDialableIrohDirectAddrs([]string{
		"127.0.0.1:53926",
		"192.168.1.10:50000",
		"100.64.0.3:63253",
		"169.254.10.2:50000",
		"[fe80::1]:50000",
		"198.18.0.1:50000",
		"203.0.113.30:12509",
		"0.0.0.0:50000",
		"224.0.0.1:50000",
	})
	wantDialable := []string{"127.0.0.1:53926", "192.168.1.10:50000", "203.0.113.30:12509"}
	if !reflect.DeepEqual(dialable, wantDialable) {
		t.Fatalf("FilterDialableIrohDirectAddrs = %v, want %v", dialable, wantDialable)
	}
}

func TestProbeIrohRelaysDetailed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ping" {
			t.Errorf("unexpected probe path %q", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	probes := ProbeIrohRelaysDetailed(context.Background(), []string{srv.URL}, "", nil)
	if len(probes) != 1 || !probes[0].Reachable || probes[0].RTTMs <= 0 || probes[0].ResolvedIP == "" || probes[0].FakeIP {
		t.Fatalf("unexpected relay probe result: %+v", probes)
	}
}

func TestProbeIrohRelayPathSplitsQueryTokenIntoBearerAuth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead || r.URL.Path != "/ping" || r.URL.RawQuery != "" {
			t.Errorf("unexpected method/path/query: %s %s?%s", r.Method, r.URL.Path, r.URL.RawQuery)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer relay-secret-tok" {
			t.Errorf("Authorization = %q, want Bearer relay-secret-tok", got)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	if _, ok := probeIrohRelayPath(context.Background(), []string{srv.URL + "?token=relay-secret-tok"}, "", nil); !ok {
		t.Fatal("expected authenticated /ping relay path probe to succeed")
	}
}

func TestResolveAdaptiveIrohProxyUsesCacheBeforeDiscovery(t *testing.T) {
	InvalidateAdaptiveIrohProxyCache()
	defer InvalidateAdaptiveIrohProxyCache()

	relayURL := "https://custom-relay.example.test/"
	targets := ParseIrohRelayProbeTargets(relayURL, true)
	cacheKey := strings.Join(targets, "|") + "::" + strings.Join(discoverEnvIrohProxies(), "|")
	adaptiveIrohProxyCacheMu.Lock()
	adaptiveIrohProxyCache[cacheKey] = adaptiveIrohProxyCacheEntry{
		proxyURL:  "http://127.0.0.1:7890",
		expiresAt: time.Now().Add(time.Minute),
	}
	adaptiveIrohProxyCacheMu.Unlock()

	if got := ResolveAdaptiveIrohProxy(context.Background(), relayURL, true); got != "http://127.0.0.1:7890" {
		t.Fatalf("resolveAdaptiveIrohProxy = %q, want cached http://127.0.0.1:7890", got)
	}
}
