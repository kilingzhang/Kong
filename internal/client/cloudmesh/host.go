package cloudmesh

import (
	"context"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"time"

	"kong/internal/applecloud"
	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

const (
	// CloudSyncTimeout caps a single iCloud discovery/account-status refresh cycle.
	// A cold cache must replay the zone's retained change history, which is mostly
	// empty time-slice pages and takes a few minutes on a phone; the cap is sized so
	// one such catch-up walk completes in a single cycle, while a warm sync still
	// finishes in a single page.
	CloudSyncTimeout = 300 * time.Second
	// EnvAllowIsolatedICloud enables real CloudKit access under isolated StateDirs when set to "1".
	EnvAllowIsolatedICloud = "KONG_ALLOW_ISOLATED_ICLOUD"
)

// PeerDiscoveryBackend abstracts CloudKit NodeCard storage and network change notifications.
type PeerDiscoveryBackend interface {
	Status(ctx context.Context) (applecloud.AccountStatus, error)
	DeviceName(ctx context.Context) (string, error)
	FetchNodeCards(ctx context.Context, excludeHostID string, forceRefresh bool) ([]applecloud.CloudNodeEntry, error)
	WatchNetwork(ctx context.Context) iter.Seq2[string, error]
}

// NetSnapshotProvider optionally supplies local network snapshots from the native cloud backend.
type NetSnapshotProvider interface {
	CurrentNetwork(ctx context.Context) (applecloud.LocalNetSnapshot, error)
}

// CloudRegistryHost represents a verified peer node discovered via iCloud.
type CloudRegistryHost struct {
	HostID          string
	Label           string
	Endpoints       []string
	TLSFingerprint  string
	IrohRelayURL    string
	IrohDirectAddrs []string
	Token           string
	RelayURL        string
	Card            kongproto.NodeCard
}

// Host supplies runtime/gateway/UI callbacks needed by Controller without pulling UI packages into L3.
type Host interface {
	WithE2E() bool
	IsDesktopBuild() bool
	IsDesktopPlatform() bool
	StateDir() string
	AllowQuit() bool
	BootstrapStore() *gateway.BootstrapGatewayStore
	LocalHostNodeCard() (hostID string, selfCard *kongproto.NodeCard)
	OnDidBecomeActive(fn func()) func()
	HasLocalControlBackend() bool
	ActiveKongdClient() *kongrpc.Client
	PostUIUpdate(fn func())
	OnConnectionWake(reason string)
	NotifyNetworkPathChanged()
	UpdateMobileConnectorFromBootstrapStore()
	TriggerMobileAutoConnectIfNeeded()
	InvalidateAllWindows()
	EffectiveRelayURL() string
	RelaySyncSnapshot() (draftReady, connected, busy bool, draftRelay, serverRelay string)
	SetDraftRelayURL(val string)
	ApplyServerSettings()
}

// IsGoTestProcess reports whether the current process is running under `go test`.
func IsGoTestProcess() bool {
	if len(os.Args) == 0 {
		return false
	}
	base := filepath.Base(os.Args[0])
	return strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe")
}

// ShouldDisableRealAppleCloudFor guards against touching real CloudKit from tests, E2E bundles, or isolated dirs.
func ShouldDisableRealAppleCloudFor(testBinary, e2eBuild, desktop bool, stateDir string) bool {
	if testBinary {
		return true
	}
	if strings.TrimSpace(os.Getenv(EnvAllowIsolatedICloud)) == "1" {
		return false
	}
	if e2eBuild || strings.TrimSpace(os.Getenv("MYGO_AUTOMATION")) != "" {
		return true
	}
	if !desktop {
		return false
	}
	if pathfmt.IsIsolatedStateDir(stateDir) {
		return true
	}
	if pref := strings.TrimSpace(os.Getenv("KONG_PREFERENCES_PATH")); pref != "" &&
		pathfmt.IsIsolatedStateDir(filepath.Dir(pref)) {
		return true
	}
	return false
}

// NormalizeCloudEndpoints deduplicates, trims, and sorts cloud endpoint candidates by preference.
func NormalizeCloudEndpoints(endpoints []string) []string {
	seen := make(map[string]struct{}, len(endpoints))
	out := make([]string, 0, len(endpoints))
	for _, ep := range endpoints {
		clean := strings.TrimSpace(ep)
		if clean == "" {
			continue
		}
		if _, dup := seen[clean]; !dup {
			seen[clean] = struct{}{}
			out = append(out, clean)
		}
	}
	return kongproto.SortEndpointsByPreference(out)
}
