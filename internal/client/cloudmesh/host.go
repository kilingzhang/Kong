package cloudmesh

import (
	"context"
	"flag"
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
	PutNodeCard(ctx context.Context, entry applecloud.CloudNodeEntry) error
	WatchNetwork(ctx context.Context) iter.Seq2[string, error]
}

// CloudRegistryHost is a computer of this iCloud account, found in its zone.
type CloudRegistryHost struct {
	HostID          string
	Label           string
	Endpoints       []string
	IrohRelayURLs   []string
	IrohDirectAddrs []string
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
	UpdateMobileIngressFromBootstrapStore()
	TriggerMobileAutoConnectIfNeeded()
	InvalidateAllWindows()
}

// IsGoTestProcess reports whether the current process is running under `go test`.
func IsGoTestProcess() bool {
	if flag.Lookup("test.v") != nil {
		return true
	}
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
