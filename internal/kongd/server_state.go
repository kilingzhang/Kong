//go:build !ios && !android

package kongd

import (
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"net/http"
	"sync"
	"time"
)

type networkTransportRuntime struct {
	tailnet         tailnetBackend
	links           *linkService
	liveActivity    *liveActivityPusher
	mdns            *mdnsResponder
	hosts           *hostStore
	peerHub         *peerHub
	deviceTickets   *deviceHubTicketStore
	loopbackTickets *loopbackTicketStore
	loopbackHTTP    *http.Transport
	deviceHubHTTP   *http.Transport
	datagramPorts   *datagramPorts
	aiProxy         *aiProxyModule
	wsfs            *wsfsModule
	wsfsMounts      *runnerMountManager
	mountSetup      mountSetupWatch
}

type meshSyncState struct {
	device                  deviceInventoryState
	meshBackend             meshRegistrarBackend
	meshRegistrar           *meshRegistrar
	tailscaleMesh           *tailscaleMeshSync
	lastNodeCardDigest      string
	lastSentNodeCardDigest  string
	lastNodeCardUpdatedMs   int64
	lastNodeCardHeartbeatMs int64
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
	agentSubMu       sync.RWMutex
	agentSubs        map[string]map[*clientState]struct{}
	clientSubs       map[*clientState]map[string]struct{}
	lastWireIndex    agentproto.IndexSnapshot
	lastWireMaxRev   uint64
	hasLastWireIndex bool
	deltaRing        indexDeltaRing
	// rooms gathers room changes for agent_room_changed.
	rooms roomEvents
}

type serverLifecycleState struct {
	stopping           bool
	shutdownCh         chan struct{}
	stopOnce           sync.Once
	sawClient          bool
	emptySince         time.Time
	listenStartedAt    time.Time
	exitEmptyOverrides exitEmptyTiming
	stopReason         string
	presenceState      kongproto.NodePresenceState
	presenceChangedMs  int64
	// handedRemote holds, during a planned restart, the remote sessions each
	// client followed, taken before the peer hub stopped.
	handedRemote map[*clientState][]handedRemoteSession
}
