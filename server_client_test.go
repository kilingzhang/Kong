package main

func (a *app) updateServerClientPreferences() {
	a.server.LastErrScope = serverErrScopeClient
	desired := a.prefs.Server
	if a.server.PrefsSync.ClientSyncedKnown && desired == a.server.PrefsSync.ClientSynced {
		a.server.PrefsSync.ClientQueued = false
		return
	}
	if pending := a.server.PrefsSync.ClientInFlight; pending != nil && *pending == desired {
		return
	}
	a.server.PrefsSync.ClientQueued = true
	a.preferencesChanged()
	a.gwMgr().FlushServerEdits()
}
