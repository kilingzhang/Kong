package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"

	"kong/internal/kongd"
	"kong/internal/kongd/relay"
)

var clientIrohKeyOnce sync.Once

func (a *app) ensureClientIrohIdentity() {
	clientIrohKeyOnce.Do(func() {
		dir := strings.TrimSpace(a.server.cfg.StateDir)
		if dir == "" {
			if p := strings.TrimSpace(preferencesPath()); p != "" {
				dir = filepath.Dir(p)
			}
		}
		if dir == "" {
			return
		}
		if secretHex, err := kongd.LoadOrCreateClientIrohSecretKey(dir); err == nil && secretHex != "" {
			kongd.SetSharedIrohClientSecretKey(secretHex)
		}
	})
}

// dialP2PHost establishes an Iroh hybrid P2P connection to a remote Kong server
// (`p2p://<64-hex-iroh-endpoint-id>`). Iroh connects immediately over encrypted
// relays and automatically upgrades to a direct UDP/QUIC path when possible.
func (a *app) dialP2PHost(ctx context.Context, rec kongd.HostRecord, ep string) (kongd.P2PDialResult, error) {
	if strings.TrimSpace(rec.Token) == "" {
		return kongd.P2PDialResult{}, errors.New("p2p connection requires a paired host token")
	}
	a.ensureClientIrohIdentity()
	irohID, _, ok := kongd.ParseP2PTarget(ep)
	if !ok || irohID == "" {
		return kongd.P2PDialResult{}, errors.New("remote host has not published an Iroh P2P endpoint yet; update Kong on that host")
	}
	return kongd.DialIrohP2P(ctx, nil, kongd.IrohDialOptions{
		EndpointID:  irohID,
		RelayURL:    strings.TrimSpace(rec.IrohRelayURL),
		DirectAddrs: append([]string(nil), rec.IrohDirectAddrs...),
	})
}

// dialKongRelayHost establishes only the explicitly selected logical relay route.
func (a *app) dialKongRelayHost(ctx context.Context, rec kongd.HostRecord, ep string) (kongd.P2PDialResult, error) {
	targetHID := strings.TrimSpace(rec.HostID)
	if parsedHID, ok := kongd.ParseRelayEndpoint(ep); ok && parsedHID != "" {
		targetHID = parsedHID
	}
	if targetHID == "" {
		return kongd.P2PDialResult{}, errors.New("relay endpoint missing host_id")
	}
	relayRaw := strings.TrimSpace(rec.RelayURL)
	if relayRaw == "" {
		return kongd.P2PDialResult{}, errors.New("relay connection requires a synced relay credential")
	}
	cfg, err := relay.ParseURL(relayRaw)
	if err != nil {
		return kongd.P2PDialResult{}, fmt.Errorf("parse relay credential: %w", err)
	}
	if cfg.Kind != relay.KindKongRelay {
		return kongd.P2PDialResult{}, errors.New("the advertised relay is not a Kong relay")
	}
	return dialKongRelayResult(ctx, cfg, targetHID, rec.TLSFingerprint)
}

func (a *app) hostTransportDialer(rec kongd.HostRecord, ep string) func(context.Context) (kongd.P2PDialResult, error) {
	switch kongd.TransportForEndpoint(ep) {
	case "p2p":
		return func(ctx context.Context) (kongd.P2PDialResult, error) {
			return a.dialP2PHost(ctx, rec, ep)
		}
	case "relay":
		return func(ctx context.Context) (kongd.P2PDialResult, error) {
			return a.dialKongRelayHost(ctx, rec, ep)
		}
	default:
		return nil
	}
}

func dialKongRelayResult(ctx context.Context, cfg relay.Config, targetHID, pinnedFP string) (kongd.P2PDialResult, error) {
	firstConn, err := kongd.DialKongRelayTLS(ctx, cfg, targetHID, pinnedFP)
	if err != nil {
		return kongd.P2PDialResult{}, err
	}
	var mu sync.Mutex
	cached := firstConn
	return kongd.P2PDialResult{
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
			return kongd.DialKongRelayTLS(dCtx, cfg, targetHID, pinnedFP)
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
