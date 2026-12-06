package gateway

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/relay"
)

var clientIrohKeyOnce sync.Once

// EnsureClientIrohIdentity loads or generates the client's persisted Iroh secret
// key in stateDir once per process.
func EnsureClientIrohIdentity(stateDir string) {
	clientIrohKeyOnce.Do(func() {
		dir := strings.TrimSpace(stateDir)
		if dir == "" {
			return
		}
		if secretHex, err := meshconn.LoadOrCreateClientIrohSecretKey(dir); err == nil && secretHex != "" {
			meshconn.SetSharedIrohClientSecretKey(secretHex)
		}
	})
}

// DialP2PHost establishes an Iroh hybrid P2P connection to a remote Kong server
// (`p2p://<64-hex-iroh-endpoint-id>`). Iroh connects immediately over encrypted
// relays and automatically upgrades to a direct UDP/QUIC path when possible.
func DialP2PHost(ctx context.Context, stateDir string, rec kongproto.HostRecord, ep string) (meshconn.P2PDialResult, error) {
	if strings.TrimSpace(rec.Token) == "" {
		return meshconn.P2PDialResult{}, errors.New("p2p connection requires a paired host token")
	}
	EnsureClientIrohIdentity(stateDir)
	irohID, _, ok := kongproto.ParseP2PTarget(ep)
	if !ok || irohID == "" {
		return meshconn.P2PDialResult{}, errors.New("remote host has not published an Iroh P2P endpoint yet; update Kong on that host")
	}
	relayURL := strings.TrimSpace(rec.IrohRelayURL)
	directAddrs := append([]string(nil), rec.IrohDirectAddrs...)
	relayOnly := rec.P2PPolicy.RelayOnly()
	if relayOnly {
		if fixed := strings.TrimSpace(rec.P2PPolicy.RelayURL); fixed != "" {
			relayURL = fixed
		}
		directAddrs = nil
	}
	return meshconn.DialIrohP2P(ctx, nil, meshconn.IrohDialOptions{
		EndpointID:  irohID,
		RelayURL:    relayURL,
		DirectAddrs: directAddrs,
		RelayOnly:   relayOnly,
	})
}

// DialKongRelayHost establishes only the explicitly selected logical relay route.
func DialKongRelayHost(ctx context.Context, rec kongproto.HostRecord, ep string) (meshconn.P2PDialResult, error) {
	targetHID := strings.TrimSpace(rec.HostID)
	if parsedHID, ok := kongproto.ParseRelayEndpoint(ep); ok && parsedHID != "" {
		targetHID = parsedHID
	}
	if targetHID == "" {
		return meshconn.P2PDialResult{}, errors.New("relay endpoint missing host_id")
	}
	relayRaw := strings.TrimSpace(rec.RelayURL)
	if relayRaw == "" {
		return meshconn.P2PDialResult{}, errors.New("relay connection requires a synced relay credential")
	}
	cfg, err := relay.ParseURL(relayRaw)
	if err != nil {
		return meshconn.P2PDialResult{}, fmt.Errorf("parse relay credential: %w", err)
	}
	if cfg.Kind != relay.KindKongRelay {
		return meshconn.P2PDialResult{}, errors.New("the advertised relay is not a Kong relay")
	}
	return dialKongRelayResult(ctx, cfg, targetHID, rec.TLSFingerprint)
}

// HostTransportDialer returns a P2P or Kong relay dial closure for ep, or nil
// when ep uses direct HTTP/SSH transport.
func HostTransportDialer(stateDir string, rec kongproto.HostRecord, ep string) func(context.Context) (meshconn.P2PDialResult, error) {
	switch kongproto.TransportForEndpoint(ep) {
	case "p2p":
		return func(ctx context.Context) (meshconn.P2PDialResult, error) {
			return DialP2PHost(ctx, stateDir, rec, ep)
		}
	case "relay":
		return func(ctx context.Context) (meshconn.P2PDialResult, error) {
			return DialKongRelayHost(ctx, rec, ep)
		}
	default:
		return nil
	}
}

func dialKongRelayResult(ctx context.Context, cfg relay.Config, targetHID, pinnedFP string) (meshconn.P2PDialResult, error) {
	firstConn, err := kongrpc.DialKongRelayTLS(ctx, cfg, targetHID, pinnedFP)
	if err != nil {
		return meshconn.P2PDialResult{}, err
	}
	var mu sync.Mutex
	cached := firstConn
	return meshconn.P2PDialResult{
		PathKind: "relay",
		RawDial: func(dCtx context.Context) (net.Conn, error) {
			mu.Lock()
			if cached != nil {
				c := cached
				cached = nil
				mu.Unlock()
				return c, nil
			}
			mu.Unlock()
			return kongrpc.DialKongRelayTLS(dCtx, cfg, targetHID, pinnedFP)
		},
		CloseFn: func() {
			mu.Lock()
			if cached != nil {
				_ = cached.Close()
				cached = nil
			}
			mu.Unlock()
		},
	}, nil
}
