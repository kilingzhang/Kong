package main

import (
	"context"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/transport/p2p"
	"time"
)

type srvConfirmDialogState struct {
	confirmOpen      bool
	confirmTitle     string
	confirmDetail    string
	confirmLabel     string
	confirmAction    func()
	confirmCancel    ui.Handle
	restartRequested bool
	busy             bool
	stopping         bool
	refreshing       bool
}

type srvSettingsSyncState struct {
	draft             kongproto.ServerSettings
	draftReady        bool
	settingsDirty     bool
	settingsQueued    bool
	settingsInFlight  *kongproto.ServerSettings
	clientQueued      bool
	clientInFlight    *prefs.ServerClientPreferences
	clientSynced      prefs.ServerClientPreferences
	clientSyncedKnown bool
}

type srvPairingModalState struct {
	infoOpen            bool
	pairOpen            bool
	pairTargetServerID  string
	pairing             kongproto.PairingInfo
	qr                  *ui.Bitmap
	pairedConfirmClient string
	pairCopyTokenUntil  time.Time
	pairCopyPINUntil    time.Time
	pairTickStop        chan struct{}
	copiedUntil         time.Time
	relayCopiedUntil    time.Time
}

type srvP2PDiagState struct {
	p2pProbing           bool
	p2pProbe             p2p.ProbeResult
	p2pDiagOpen          bool
	p2pDiagCopiedUntil   time.Time
	p2pBypassCopiedUntil time.Time
	p2pDiagScroll        ui.ScrollState
	p2pDiagManageRelays  bool
	p2pRelayEditorOpen   bool
	p2pRelayEditID       string
	p2pRelayDraftName    string
	p2pRelayDraftURL     string
	p2pRelayDraftToken   string
	p2pRelayDraftErr     string
	p2pRelayTesting      bool
	p2pRelayTestResult   *p2p.RelayProbeResult
	p2pRelaysCopiedUntil time.Time
	remoteP2PProbes      map[string]p2p.ProbeResult
	remoteP2PProbing     map[string]bool
}

type srvTailscaleSignInState struct {
	tagsInput         string
	tagsInputErr      string
	signInOpen        bool
	signInHostname    string
	signInTags        string
	signInTagInput    string
	signInControlURL  string
	signInAuthKeyOpen bool
	signInAuthKey     string
	signInErrKind     string
	signInCancel      context.CancelFunc
	signingIn         bool
	signingOut        bool
	pendingAuthURL    string
	browserOpenFailed bool
	openExternalURL   func(string) error
}

type srvConnLifecycleState struct {
	adopted         bool
	resumed         bool
	networkObserved bool
	stopRequested   bool
	lost            bool
	pollFailures    int
	ensureScheduled bool
	superviseTimer  *time.Timer
}

type srvDomainUpdateState struct {
	// Graceful server updates: the app bundle's server domain is compared with
	// the running server's, so a UI-only update keeps the server running while
	// a server change restarts it when idle (or after the user confirms).
	localDomain      string
	localDomainReady bool
	runningDomain    string
	updatePending    bool
	updatePrompted   bool
	updatePromptOpen bool
	updateManual     bool
	updateRestarting bool
	updateRestartAt  time.Time
}
