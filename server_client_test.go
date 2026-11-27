package main

func (a *app) updateServerClientPreferences() {
	a.server.lastErrScope = serverErrScopeClient
	desired := a.prefs.Server
	if a.server.prefsSync.clientSyncedKnown && desired == a.server.prefsSync.clientSynced {
		a.server.prefsSync.clientQueued = false
		return
	}
	if pending := a.server.prefsSync.clientInFlight; pending != nil && *pending == desired {
		return
	}
	a.server.prefsSync.clientQueued = true
	a.preferencesChanged()
	a.flushServerEdits()
}
