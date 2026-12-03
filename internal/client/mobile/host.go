package mobile

import (
	"context"
	"strings"
	"time"

	"kong/internal/kongrpc"
	"kong/locales"
)

const localServerID = "local"

// SessionActivityInfo captures normalized session state needed to rank and
// render iOS Live Activity snapshots without coupling to UI view structs.
type SessionActivityInfo struct {
	ID                string
	Title             string
	ProjectName       string
	Status            string
	HasActiveWork     bool
	SettledAtPresent  bool
	HasUnread         bool
	TurnStartedAtMs   int64
	UpdatedAtMs       int64
	PendingApprovals  int
	PendingUserInputs int
}

// MeshNodeSnapshot describes a single gateway or peer node seen by the client.
type MeshNodeSnapshot struct {
	ServerID  string
	HostID    string
	IsIngress bool
	Online    bool
	Connected bool
	HasClient bool
}

// MeshHostSnapshot describes a configured remote host entry.
type MeshHostSnapshot struct {
	ServerID string
	HostID   string
	Disabled bool
}

// MeshSnapshot summarizes active gateway and mesh connections for token routing.
type MeshSnapshot struct {
	IsInlineTestGateway bool
	ServerConnected     bool
	ServerStatusHostID  string
	GatewayConnected    bool
	GatewayHostID       string
	ActiveGatewayID     string
	Nodes               []MeshNodeSnapshot
	Hosts               []MeshHostSnapshot
}

// Host supplies platform, gateway, session, and UI-thread hooks required by
// mobile background keep-alive and Live Activity coordination.
type Host interface {
	IsDesktopPlatform() bool
	RuntimeReady() bool
	AllowQuit() bool
	ServerGen() uint64

	AgentStateDir() string
	CurrentLocale() string
	Msg() locales.Messages
	BackgroundKeepAliveEnabled() bool

	RecordDiag(category, event string, fields map[string]any)
	RunUI(fn func())
	InvalidateAllWindows()
	OnMobileCaptureEvent(event string, at time.Time)
	MarkVisibleActiveSessionRead()

	ActiveRemoteHostConnectionCount() int
	ActiveKongdClient() *kongrpc.Client
	TriggerCloudMeshSync()
	NotifyNetworkPathChanged()
	ProbeMobileIngressIfOffline()
	DrainMobileOutboxForAllConnected()
	ApplyFastResumedGateway(cli *kongrpc.Client, boot kongrpc.BootstrapOutput)
	NotifyMobileSessionLost(err error)
	ConnectServerAsync()

	IsLocalMachineNode(serverID string) bool
	ServerLabel(serverID string) string
	LiveActivityMeshSnapshot() MeshSnapshot
	HasControlBackendFor(serverID string) bool
	ServerClientFor(serverID string) *kongrpc.Client
	CallServerNode(ctx context.Context, serverID, method string, params, out any) (uint64, error)

	LiveActivitySessionsSnapshot() []SessionActivityInfo
	ResolveSessionID(rawID string) (string, bool)
	OpenSessionDeepLink(sessionID string)
}

func normalizeServerID(id string) string {
	s := strings.TrimSpace(id)
	if s == "" || strings.EqualFold(s, localServerID) {
		return localServerID
	}
	return s
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func truncateDiagError(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "…"
}
