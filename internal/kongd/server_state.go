//go:build !ios && !android

package kongd

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"net/http"
	"sync"
	"time"
)

type networkTransportRuntime struct {
	tailnet         tailnetBackend
	direct          *directListenerService
	p2p             *p2pListenerService
	relay           *relayClientManager
	liveActivity    *liveActivityPusher
	mdns            *mdnsResponder
	pairing         *pairingService
	hosts           *hostStore
	peerHub         *peerHub
	deviceTickets   *deviceHubTicketStore
	loopbackTickets *loopbackTicketStore
	loopbackHTTP    *http.Transport
	deviceHubHTTP   *http.Transport
}

type meshOptOutState struct {
	icloudOptOutMu     sync.Mutex
	icloudOptOutLoaded bool
	icloudOptOut       map[string]bool
	tsOptOutMu         sync.Mutex
	tsOptOutLoaded     bool
	tsOptOut           map[string]bool
}

type meshSyncState struct {
	device                  deviceInventoryState
	meshBackend             meshRegistrarBackend
	meshRegistrar           *meshRegistrar
	tailscaleMesh           *tailscaleMeshSync
	lastNodeCardDigest      string
	lastNodeCardUpdatedMs   int64
	lastNodeCardHeartbeatMs int64
	meshSecretMu            sync.Mutex
}

type configDocStore struct {
	configMu              sync.Mutex
	meshProfileLoaded     bool
	nodeConfigLoaded      bool
	nodeSecretsLoaded     bool
	nodeSecrets           nodeSecretsFile
	workspaceLayoutLoaded bool
	workspaceLayout       kongproto.WorkspaceLayoutDocument
	onMeshProfileUpdated  func(kongproto.MeshProfile)
}

type agentSubscriptionState struct {
	agentSubMu        sync.RWMutex
	agentSubs         map[string]map[*controlConn]struct{}
	connSubs          map[*controlConn]map[string]struct{}
	swarmDeltaMu      sync.Mutex
	swarmDeltaDigests map[string][32]byte
	lastWireIndex     agentproto.IndexSnapshot
	lastWireMaxRev    uint64
	hasLastWireIndex  bool
	deltaRing         indexDeltaRing
}

type serverLifecycleState struct {
	stopping               bool
	shutdownCh             chan struct{}
	stopOnce               sync.Once
	sawClient              bool
	emptySince             time.Time
	listenStartedAt        time.Time
	exitEmptyOverrides     exitEmptyTiming
	stopReason             string
	presenceState          kongproto.NodePresenceState
	presenceChangedMs      int64
	artideckUpdateRequests chan struct{}
	artideckIdleSignals    chan struct{}
	artideckUpdateContext  context.Context
	artideckUpdateCancel   context.CancelFunc
}
