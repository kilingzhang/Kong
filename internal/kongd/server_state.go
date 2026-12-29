//go:build !ios && !android

package kongd

import (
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
}

type meshSyncState struct {
	device                  deviceInventoryState
	access                  systemAccessState
	openFiles               openFilesState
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
	agentSubMu sync.RWMutex
	agentSubs  map[string]map[*clientState]struct{}
	clientSubs map[*clientState]map[string]struct{}
	// index is this server's index as clients know it, under the server's
	// mutex. handedIndex is where the clients of the process before were.
	index       indexLog
	handedIndex indexSpan
	// rooms gathers room changes for agent_room_changed.
	rooms roomEvents
	// issues gathers task changes for agent_issue_changed.
	issues issueEvents
	// flows gathers the changes of Workflow runs for agent_flow_changed.
	flows flowEvents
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
