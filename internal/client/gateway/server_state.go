package gateway

import (
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"sync/atomic"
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
	// Supervise keeps trying to reach the local server while it is
	// disconnected and the user did not stop it.
	Supervise *kongrpc.Scheduled
	ConnEpoch atomic.Uint64
}
