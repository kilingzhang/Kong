//go:build !ios && !android

package servercli

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"kong/internal/daemonctl"
	"kong/internal/kongd"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/relay"
)

// ensureBundledNativeLib pins envName to a bundled library adjacent to the
// running binary (Contents/{Resources,Frameworks} on macOS or . / lib on Windows)
// when not already specified.
func ensureBundledNativeLib(envName, darwinLib, winLib string) {
	if strings.TrimSpace(os.Getenv(envName)) != "" {
		return
	}
	var libName string
	var subdirs []string
	switch runtime.GOOS {
	case "darwin":
		libName = darwinLib
		subdirs = []string{"Resources", "Frameworks"}
	case "windows":
		libName = winLib
		subdirs = []string{"", "lib"}
	default:
		return
	}
	if libName == "" {
		return
	}
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return
	}
	bases := []string{filepath.Dir(exe), filepath.Dir(filepath.Dir(exe))}
	if realExe, rErr := filepath.EvalSymlinks(exe); rErr == nil && realExe != exe {
		bases = append(bases, filepath.Dir(realExe), filepath.Dir(filepath.Dir(realExe)))
	}
	for _, base := range bases {
		for _, sub := range subdirs {
			cand := filepath.Join(base, sub, libName)
			if info, sErr := os.Stat(cand); sErr == nil && !info.IsDir() {
				_ = os.Setenv(envName, cand)
				return
			}
		}
	}
}

// ensureBundledIrohLib pins MYGO_NATIVE_IROHP2P to the enclosing app bundle's
// libIrohp2p.dylib when running from Contents/Helpers/kong (outside Contents/MacOS)
// so standalone CLI invocations on any machine find the signed library cleanly.
func ensureBundledIrohLib() {
	ensureBundledNativeLib("MYGO_NATIVE_IROHP2P", "libIrohp2p.dylib", "Irohp2p.dll")
}

// ensureBundledWinHostLib pins MYGO_NATIVE_WINHOST to Winhost.dll adjacent to
// Kong.exe or kong.exe on Windows.
func ensureBundledWinHostLib() {
	ensureBundledNativeLib("MYGO_NATIVE_WINHOST", "", "Winhost.dll")
}

type p2pClientDependencies struct {
	dial func(ctx context.Context, opts meshconn.IrohDialOptions) (meshconn.P2PDialResult, error)
}

func defaultP2PClientDependencies() p2pClientDependencies {
	return p2pClientDependencies{
		dial: func(ctx context.Context, opts meshconn.IrohDialOptions) (meshconn.P2PDialResult, error) {
			ensureBundledIrohLib()
			return meshconn.DialIrohP2P(ctx, nil, opts)
		},
	}
}

// configureP2PClientOptions attaches the Iroh hybrid P2P dialer for `p2p://<64-hex>`
// routes and the self-hosted Kong Relay TLS dialer for `relay://<host-id>` routes.
func configureP2PClientOptions(
	opts kongrpc.ClientOptions,
	localCfg daemonctl.Config,
	selector string,
	deps p2pClientDependencies,
) (kongrpc.ClientOptions, error) {
	if irohID, _, isP2P := kongproto.ParseP2PTarget(opts.Endpoint); isP2P {
		if irohID == "" {
			return kongrpc.ClientOptions{}, fmt.Errorf("P2P endpoint %q is not an Iroh endpoint ID; update Kong on the target host", opts.Endpoint)
		}
		irohRelayHint := strings.TrimSpace(opts.IrohRelayURL)
		irohDirectAddrs := append([]string(nil), opts.IrohDirectAddrs...)
		var p2pPolicy kongproto.HostP2PPolicy
		if rec, found, err := kongd.LookupHostRecord(localCfg.StateDir, selector); err == nil && found {
			if strings.TrimSpace(opts.BearerToken) == "" {
				opts.BearerToken = strings.TrimSpace(rec.Token)
			}
			if fp, ok := kongproto.NormalizeTLSFingerprint(rec.TLSFingerprint); ok && fp != "" {
				opts.TLSFingerprint = fp
			}
			if r := strings.TrimSpace(rec.IrohRelayURL); r != "" {
				irohRelayHint = r
			}
			if len(rec.IrohDirectAddrs) > 0 {
				irohDirectAddrs = append([]string(nil), rec.IrohDirectAddrs...)
			}
			p2pPolicy = kongproto.NormalizeHostP2PPolicy(rec.P2PPolicy)
		}
		relayOnly := p2pPolicy.RelayOnly()
		if relayOnly {
			if fixedRelay := strings.TrimSpace(p2pPolicy.RelayURL); fixedRelay != "" {
				irohRelayHint = fixedRelay
			}
			irohDirectAddrs = nil
		}
		opts.IrohRelayURL = irohRelayHint
		opts.IrohDirectAddrs = irohDirectAddrs
		dialFn := deps.dial
		if dialFn == nil {
			dialFn = defaultP2PClientDependencies().dial
		}
		opts.P2PDial = func(ctx context.Context) (meshconn.P2PDialResult, error) {
			return dialFn(ctx, meshconn.IrohDialOptions{
				EndpointID:  irohID,
				RelayURL:    irohRelayHint,
				DirectAddrs: irohDirectAddrs,
				RelayOnly:   relayOnly,
			})
		}
		return opts, nil
	}

	if relayHostID, isRelay := kongproto.ParseRelayEndpoint(opts.Endpoint); isRelay {
		rec, found, err := kongd.LookupHostRecord(localCfg.StateDir, selector)
		if err != nil || !found {
			return kongrpc.ClientOptions{}, fmt.Errorf("relay endpoint %q requires a saved host record with relay credentials", opts.Endpoint)
		}
		if strings.TrimSpace(opts.BearerToken) == "" {
			opts.BearerToken = strings.TrimSpace(rec.Token)
		}
		if fp, ok := kongproto.NormalizeTLSFingerprint(rec.TLSFingerprint); ok && fp != "" {
			opts.TLSFingerprint = fp
		}
		if strings.TrimSpace(rec.RelayURL) == "" {
			label := pathfmt.FirstNonEmptyString(pathfmt.DisplayHostLabel(rec.Label), rec.Label, rec.ID)
			return kongrpc.ClientOptions{}, fmt.Errorf("host %q has no relay_url credential configured", label)
		}
		cfg, pErr := relay.ParseURL(rec.RelayURL)
		if pErr != nil {
			label := pathfmt.FirstNonEmptyString(pathfmt.DisplayHostLabel(rec.Label), rec.Label, rec.ID)
			return kongrpc.ClientOptions{}, fmt.Errorf("parse relay_url for %q: %w", label, pErr)
		}
		targetHID := relayHostID
		if strings.TrimSpace(rec.HostID) != "" {
			targetHID = strings.TrimSpace(rec.HostID)
		}
		pinnedFP := opts.TLSFingerprint
		opts.P2PDial = func(ctx context.Context) (meshconn.P2PDialResult, error) {
			firstConn, dErr := kongrpc.DialKongRelayTLS(ctx, cfg, targetHID, pinnedFP)
			if dErr != nil {
				return meshconn.P2PDialResult{}, dErr
			}
			var mu sync.Mutex
			cached := firstConn
			return meshconn.P2PDialResult{
				PathKind: "relay",
				RawDial: func(sCtx context.Context) (net.Conn, error) {
					mu.Lock()
					if cached != nil {
						c := cached
						cached = nil
						mu.Unlock()
						return c, nil
					}
					mu.Unlock()
					return kongrpc.DialKongRelayTLS(sCtx, cfg, targetHID, pinnedFP)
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
		return opts, nil
	}

	return opts, nil
}
