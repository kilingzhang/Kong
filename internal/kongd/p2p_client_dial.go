package kongd

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/irohp2p"
	"kong/internal/kongd/p2p"
)

const (
	// IrohP2PDialTimeout covers cold-start Iroh endpoint bind, relay connect on
	// high-latency cellular networks, QUIC handshake, WS upgrade, and bootstrap.
	IrohP2PDialTimeout       = 25 * time.Second
	p2pNetworkNotifyCooldown = 15 * time.Second
)

var (
	sharedIrohClientMu               sync.Mutex
	sharedIrohClientInitMu           sync.Mutex
	sharedIrohClientEP               irohp2p.Endpoint
	sharedIrohClientInfo             irohp2p.EndpointInfo
	sharedIrohClientSecretKeyHex     string
	sharedIrohClientRelayURL         string
	sharedIrohClientProxyURL         string
	sharedIrohClientReprobeAt            time.Time
	sharedIrohClientLastNetworkNotifyAt  time.Time
	sharedIrohClientReprobing            atomic.Bool
	sharedIrohClientDisableDiscovery     bool
	sharedIrohClientDisableDefaultRelays bool
)

// LoadOrCreateClientIrohSecretKey loads an existing persistent 32-byte Ed25519
// seed (reusing the local daemon's server/iroh-secret.key when present so a
// desktop node has one symmetric Ed25519 identity for both client and server),
// or generates and saves iroh-client-secret.key inside dir.
func LoadOrCreateClientIrohSecretKey(dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", fmt.Errorf("iroh client key dir is empty")
	}
	candidates := []string{
		filepath.Join(dir, "server", "iroh-secret.key"),
		filepath.Join(dir, "iroh-secret.key"),
		filepath.Join(dir, "iroh-client-secret.key"),
	}
	for _, p := range candidates {
		if raw, err := os.ReadFile(p); err == nil {
			trimmed := strings.ToLower(strings.TrimSpace(string(raw)))
			if decoded, dErr := hex.DecodeString(trimmed); dErr == nil && len(decoded) == 32 {
				return trimmed, nil
			}
		}
	}
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return "", err
	}
	encoded := hex.EncodeToString(key[:])
	target := filepath.Join(dir, "iroh-client-secret.key")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	if err := writeFileAtomic(target, []byte(encoded+"\n"), 0600); err != nil {
		return "", err
	}
	return encoded, nil
}

// SetSharedIrohClientSecretKey configures a persistent 32-byte Ed25519 secret
// key (64 hex chars) for the process-wide client Iroh endpoint so peers can
// cryptographically identify this device across reconnects and LAN upgrades.
func SetSharedIrohClientSecretKey(secretHex string) {
	trimmed := strings.ToLower(strings.TrimSpace(secretHex))
	sharedIrohClientMu.Lock()
	if sharedIrohClientSecretKeyHex == trimmed {
		sharedIrohClientMu.Unlock()
		return
	}
	sharedIrohClientSecretKeyHex = trimmed
	old := sharedIrohClientEP
	sharedIrohClientEP = nil
	sharedIrohClientInfo = irohp2p.EndpointInfo{}
	sharedIrohClientMu.Unlock()
	if old != nil {
		_ = old.Close()
	}
}

// AddSharedIrohPeerAddr injects freshly discovered LAN/direct or relay
// coordinates into the live shared client Iroh endpoint's in-memory lookup
// without tearing down existing connections.
func AddSharedIrohPeerAddr(peer irohp2p.PeerAddr) {
	peer.EndpointID = strings.ToLower(strings.TrimSpace(peer.EndpointID))
	if !IsIrohEndpointID(peer.EndpointID) {
		return
	}
	sharedIrohClientMu.Lock()
	ep := sharedIrohClientEP
	sharedIrohClientMu.Unlock()
	if ep != nil {
		_ = ep.AddPeerAddr(peer)
	}
}

// SetSharedIrohClientOptions updates the optional custom iroh-relay URL(s),
// public discovery privacy toggle, and default-relay merge setting used by the
// shared client Iroh endpoint.
func SetSharedIrohClientOptions(rawURL string, disablePublicDiscovery bool, disableDefaultRelays bool) {
	trimmed := strings.TrimSpace(rawURL)
	sharedIrohClientMu.Lock()
	if sharedIrohClientRelayURL == trimmed &&
		sharedIrohClientDisableDiscovery == disablePublicDiscovery &&
		sharedIrohClientDisableDefaultRelays == disableDefaultRelays {
		sharedIrohClientMu.Unlock()
		return
	}
	sharedIrohClientRelayURL = trimmed
	sharedIrohClientDisableDiscovery = disablePublicDiscovery
	sharedIrohClientDisableDefaultRelays = disableDefaultRelays
	sharedIrohClientProxyURL = ""
	sharedIrohClientReprobeAt = time.Time{}
	old := sharedIrohClientEP
	sharedIrohClientEP = nil
	sharedIrohClientInfo = irohp2p.EndpointInfo{}
	sharedIrohClientMu.Unlock()
	if old != nil {
		_ = old.Close()
	}
}

// SetSharedIrohClientConfig updates the optional custom iroh-relay URL(s) and
// public discovery privacy toggle used by the shared client Iroh endpoint.
func SetSharedIrohClientConfig(rawURL string, disablePublicDiscovery bool) {
	sharedIrohClientMu.Lock()
	disableDef := sharedIrohClientDisableDefaultRelays
	sharedIrohClientMu.Unlock()
	SetSharedIrohClientOptions(rawURL, disablePublicDiscovery, disableDef)
}

// SetSharedIrohClientRelayURL updates the optional custom iroh-relay URL used by
// the shared client Iroh endpoint while preserving the current discovery setting.
func SetSharedIrohClientRelayURL(rawURL string) {
	sharedIrohClientMu.Lock()
	disableDisc := sharedIrohClientDisableDiscovery
	sharedIrohClientMu.Unlock()
	SetSharedIrohClientConfig(rawURL, disableDisc)
}

// SharedIrohClientStatus returns the cached status of the process-wide client Iroh
// endpoint without starting one if it has not been lazily initialized yet.
func SharedIrohClientStatus() (irohp2p.EndpointInfo, bool) {
	sharedIrohClientMu.Lock()
	ep := sharedIrohClientEP
	info := sharedIrohClientInfo
	sharedIrohClientMu.Unlock()
	if ep == nil {
		return irohp2p.EndpointInfo{}, false
	}
	if live, err := ep.Info(); err == nil && live.EndpointID != "" {
		sharedIrohClientMu.Lock()
		if sharedIrohClientEP == ep {
			sharedIrohClientInfo = live
		}
		sharedIrohClientMu.Unlock()
		return live, true
	}
	return info, true
}

// SharedIrohClientEndpoint lazily initializes and returns a process-wide client
// Iroh endpoint so repeated P2P dials reuse a warm home relay and QAD state.
func SharedIrohClientEndpoint(ctx context.Context) (irohp2p.Endpoint, irohp2p.EndpointInfo, error) {
	sharedIrohClientMu.Lock()
	existingEP := sharedIrohClientEP
	existingInfo := sharedIrohClientInfo
	relayURL := sharedIrohClientRelayURL
	existingProxy := sharedIrohClientProxyURL
	lastReprobe := sharedIrohClientReprobeAt
	disableDisc := sharedIrohClientDisableDiscovery
	sharedIrohClientMu.Unlock()

	if existingEP != nil {
		if live, err := existingEP.Info(); err == nil && live.EndpointID != "" {
			sharedIrohClientMu.Lock()
			if sharedIrohClientEP == existingEP {
				sharedIrohClientInfo = live
			}
			sharedIrohClientMu.Unlock()
			if live.RelayConnected || time.Since(lastReprobe) < 15*time.Second {
				return existingEP, live, nil
			}
		}
	}

	// Serialize cold-start endpoint creation so concurrent P2P dials share a single
	// IrohLib.Endpoint bind instead of racing and discarding duplicate endpoints.
	sharedIrohClientInitMu.Lock()
	defer sharedIrohClientInitMu.Unlock()

	sharedIrohClientMu.Lock()
	existingEP = sharedIrohClientEP
	existingInfo = sharedIrohClientInfo
	relayURL = sharedIrohClientRelayURL
	existingProxy = sharedIrohClientProxyURL
	lastReprobe = sharedIrohClientReprobeAt
	disableDisc = sharedIrohClientDisableDiscovery
	disableDefRelays := sharedIrohClientDisableDefaultRelays
	sharedIrohClientMu.Unlock()

	chosenProxy := resolveAdaptiveIrohProxy(ctx, relayURL, disableDefRelays)

	if existingEP != nil {
		if live, err := existingEP.Info(); err == nil && live.EndpointID != "" {
			if live.RelayConnected || chosenProxy == existingProxy {
				if !live.RelayConnected {
					_ = existingEP.NetworkChanged()
				}
				sharedIrohClientMu.Lock()
				if sharedIrohClientEP == existingEP {
					sharedIrohClientInfo = live
					sharedIrohClientReprobeAt = time.Now()
				}
				sharedIrohClientMu.Unlock()
				return existingEP, live, nil
			}
		}
		// Endpoint was closed/invalidated (e.g. after iOS background suspension) or
		// disconnected from its relay while a better direct/proxy route is available.
		sharedIrohClientMu.Lock()
		if sharedIrohClientEP == existingEP {
			sharedIrohClientEP = nil
			sharedIrohClientInfo = irohp2p.EndpointInfo{}
			sharedIrohClientProxyURL = ""
		}
		relayURL = sharedIrohClientRelayURL
		disableDisc = sharedIrohClientDisableDiscovery
		disableDefRelays = sharedIrohClientDisableDefaultRelays
		sharedIrohClientMu.Unlock()
		_ = existingEP.Close()
		_ = existingInfo
		_ = lastReprobe
	}

	sharedIrohClientMu.Lock()
	secretHex := sharedIrohClientSecretKeyHex
	sharedIrohClientMu.Unlock()

	ep, err := irohp2p.NewEndpoint()
	if err != nil {
		return nil, irohp2p.EndpointInfo{}, err
	}
	startCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	info, err := ep.Start(startCtx, irohp2p.EndpointConfig{
		SecretKeyHex:         secretHex,
		RelayURL:             relayURL,
		ProxyURL:             chosenProxy,
		DisableDefaultRelays: disableDefRelays,
		DisableDiscovery:     disableDisc,
	})
	cancel()
	if err != nil {
		_ = ep.Close()
		return nil, irohp2p.EndpointInfo{}, err
	}

	sharedIrohClientMu.Lock()
	if sharedIrohClientEP != nil {
		existing, existingInfo := sharedIrohClientEP, sharedIrohClientInfo
		sharedIrohClientMu.Unlock()
		_ = ep.Close()
		return existing, existingInfo, nil
	}
	sharedIrohClientEP = ep
	sharedIrohClientInfo = info
	sharedIrohClientProxyURL = chosenProxy
	sharedIrohClientReprobeAt = time.Now()
	sharedIrohClientMu.Unlock()
	return ep, info, nil
}

// NotifyIrohClientNetworkChanged informs the shared client Iroh endpoint (if active)
// that OS network interfaces changed so it immediately re-probes direct & relay paths,
// and switches proxy vs direct automatically if a faster/reachable path appeared.
func NotifyIrohClientNetworkChanged() {
	now := time.Now()
	sharedIrohClientMu.Lock()
	ep := sharedIrohClientEP
	relayURL := sharedIrohClientRelayURL
	curProxy := sharedIrohClientProxyURL
	disableDefRelays := sharedIrohClientDisableDefaultRelays
	if ep == nil {
		sharedIrohClientMu.Unlock()
		return
	}
	if !sharedIrohClientLastNetworkNotifyAt.IsZero() && now.Sub(sharedIrohClientLastNetworkNotifyAt) < p2pNetworkNotifyCooldown {
		sharedIrohClientMu.Unlock()
		return
	}
	sharedIrohClientLastNetworkNotifyAt = now
	sharedIrohClientMu.Unlock()
	invalidateAdaptiveIrohProxyCache()
	_ = ep.NetworkChanged()
	if !sharedIrohClientReprobing.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer sharedIrohClientReprobing.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		nextProxy := resolveAdaptiveIrohProxy(ctx, relayURL, disableDefRelays)
		if nextProxy == curProxy {
			return
		}
		// Fault-radius isolation: never tear down a live shared endpoint while
		// its home relay is still healthy or direct peers are active; only
		// rotate the endpoint when the current relay actually lost connectivity.
		if live, err := ep.Info(); err == nil && live.RelayConnected {
			return
		}
		sharedIrohClientMu.Lock()
		if sharedIrohClientEP == ep && sharedIrohClientRelayURL == relayURL && sharedIrohClientProxyURL == curProxy {
			sharedIrohClientEP = nil
			sharedIrohClientInfo = irohp2p.EndpointInfo{}
			sharedIrohClientProxyURL = ""
			sharedIrohClientReprobeAt = time.Time{}
			sharedIrohClientMu.Unlock()
			_ = ep.Close()
			return
		}
		sharedIrohClientMu.Unlock()
	}()
}

// CloseSharedIrohClientEndpoint shuts down the lazy shared client Iroh endpoint.
func CloseSharedIrohClientEndpoint() {
	sharedIrohClientMu.Lock()
	ep := sharedIrohClientEP
	sharedIrohClientEP = nil
	sharedIrohClientInfo = irohp2p.EndpointInfo{}
	sharedIrohClientProxyURL = ""
	sharedIrohClientReprobeAt = time.Time{}
	sharedIrohClientMu.Unlock()
	if ep != nil {
		_ = ep.Close()
	}
}

// IrohDialOptions describes one target-specific Iroh hybrid P2P connection.
type IrohDialOptions struct {
	EndpointID  string
	RelayURL    string
	DirectAddrs []string
}

// DialIrohP2P connects to a remote Kong server over Iroh hybrid P2P (Ed25519-authenticated
// QUIC with instant relay fallback and automatic direct UDP hole-punching upgrade).
func DialIrohP2P(ctx context.Context, ep irohp2p.Endpoint, opts IrohDialOptions) (P2PDialResult, error) {
	targetID := strings.ToLower(strings.TrimSpace(opts.EndpointID))
	if !IsIrohEndpointID(targetID) {
		return P2PDialResult{}, fmt.Errorf("invalid iroh endpoint id %q", opts.EndpointID)
	}
	localID := ""
	if ep == nil {
		var info irohp2p.EndpointInfo
		var err error
		ep, info, err = SharedIrohClientEndpoint(ctx)
		if err != nil {
			return P2PDialResult{}, fmt.Errorf("initialize iroh P2P endpoint: %w", err)
		}
		localID = info.EndpointID
	} else if info, err := ep.Info(); err == nil {
		localID = info.EndpointID
	}

	conn, err := ep.Connect(ctx, irohp2p.PeerAddr{
		EndpointID:  targetID,
		RelayURL:    strings.TrimSpace(opts.RelayURL),
		DirectAddrs: opts.DirectAddrs,
	}, p2p.ALPN)
	if err != nil {
		return P2PDialResult{}, fmt.Errorf("iroh P2P connect: %w", err)
	}
	return P2PDialResult{
		IrohConn:     conn,
		IrohLocalID:  localID,
		IrohRemoteID: targetID,
		PathKind:     "p2p",
	}, nil
}
