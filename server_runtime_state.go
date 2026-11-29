package main

import (
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"time"
)

type srvOpState struct {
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
