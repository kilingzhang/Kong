package gateway

import (
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"sync/atomic"
	"time"
)

type SrvOpState struct {
	RestartRequested bool
	Busy             bool
	Stopping         bool
	Refreshing       bool
}

type SrvSettingsSyncState struct {
	Draft             kongproto.ServerSettings
	DraftReady        bool
	SettingsDirty     bool
	SettingsQueued    bool
	SettingsInFlight  *kongproto.ServerSettings
	ClientQueued      bool
	ClientInFlight    *prefs.ServerClientPreferences
	ClientSynced      prefs.ServerClientPreferences
	ClientSyncedKnown bool
}

type SrvConnLifecycleState struct {
	Adopted         bool
	Resumed         bool
	NetworkObserved bool
	StopRequested   bool
	Lost            bool
	PollFailures    int
	EnsureScheduled bool
	SuperviseTimer  *time.Timer
	ConnEpoch       atomic.Uint64
}
