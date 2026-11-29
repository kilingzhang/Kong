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
