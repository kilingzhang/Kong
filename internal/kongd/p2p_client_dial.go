package kongd

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"kong/internal/irohp2p"
	"kong/internal/kongd/p2p"
)

const (
	// IrohP2PDialTimeout covers cold-start Iroh endpoint bind, relay connect on
	// high-latency cellular networks, QUIC handshake, WS upgrade, and bootstrap.
	IrohP2PDialTimeout = 25 * time.Second
)

var (
	sharedIrohClientMu               sync.Mutex
	sharedIrohClientInitMu           sync.Mutex
	sharedIrohClientEP               irohp2p.Endpoint
	sharedIrohClientInfo             irohp2p.EndpointInfo
	sharedIrohClientRelayURL         string
	sharedIrohClientDisableDiscovery bool
)

// SetSharedIrohClientConfig updates the optional custom iroh-relay URL(s) and
// public discovery privacy toggle used by the shared client Iroh endpoint.
func SetSharedIrohClientConfig(rawURL string, disablePublicDiscovery bool) {
	trimmed := strings.TrimSpace(rawURL)
	sharedIrohClientMu.Lock()
	if sharedIrohClientRelayURL == trimmed && sharedIrohClientDisableDiscovery == disablePublicDiscovery {
		sharedIrohClientMu.Unlock()
		return
	}
	sharedIrohClientRelayURL = trimmed
	sharedIrohClientDisableDiscovery = disablePublicDiscovery
	old := sharedIrohClientEP
	sharedIrohClientEP = nil
	sharedIrohClientInfo = irohp2p.EndpointInfo{}
	sharedIrohClientMu.Unlock()
	if old != nil {
		_ = old.Close()
	}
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
	disableDisc := sharedIrohClientDisableDiscovery
	sharedIrohClientMu.Unlock()

	if existingEP != nil {
		if live, err := existingEP.Info(); err == nil && live.EndpointID != "" {
			sharedIrohClientMu.Lock()
			if sharedIrohClientEP == existingEP {
				sharedIrohClientInfo = live
			}
			sharedIrohClientMu.Unlock()
			return existingEP, live, nil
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
	disableDisc = sharedIrohClientDisableDiscovery
	sharedIrohClientMu.Unlock()

	if existingEP != nil {
		if live, err := existingEP.Info(); err == nil && live.EndpointID != "" {
			sharedIrohClientMu.Lock()
			if sharedIrohClientEP == existingEP {
				sharedIrohClientInfo = live
			}
			sharedIrohClientMu.Unlock()
			return existingEP, live, nil
		}
		// Endpoint was closed or invalidated (e.g. after iOS background suspension); drop and recreate it.
		sharedIrohClientMu.Lock()
		if sharedIrohClientEP == existingEP {
			sharedIrohClientEP = nil
			sharedIrohClientInfo = irohp2p.EndpointInfo{}
		}
		relayURL = sharedIrohClientRelayURL
		disableDisc = sharedIrohClientDisableDiscovery
		sharedIrohClientMu.Unlock()
		_ = existingEP.Close()
		_ = existingInfo
	}

	ep, err := irohp2p.NewEndpoint()
	if err != nil {
		return nil, irohp2p.EndpointInfo{}, err
	}
	startCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	info, err := ep.Start(startCtx, irohp2p.EndpointConfig{
		RelayURL:         relayURL,
		DisableDiscovery: disableDisc,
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
	sharedIrohClientMu.Unlock()
	return ep, info, nil
}

// NotifyIrohClientNetworkChanged informs the shared client Iroh endpoint (if active)
// that OS network interfaces changed so it immediately re-probes direct & relay paths.
func NotifyIrohClientNetworkChanged() {
	sharedIrohClientMu.Lock()
	ep := sharedIrohClientEP
	sharedIrohClientMu.Unlock()
	if ep != nil {
		_ = ep.NetworkChanged()
	}
}

// CloseSharedIrohClientEndpoint shuts down the lazy shared client Iroh endpoint.
func CloseSharedIrohClientEndpoint() {
	sharedIrohClientMu.Lock()
	ep := sharedIrohClientEP
	sharedIrohClientEP = nil
	sharedIrohClientInfo = irohp2p.EndpointInfo{}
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
