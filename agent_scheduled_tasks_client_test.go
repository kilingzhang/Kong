package main

func (a *app) refreshAllScheduledTasksAsync() {
	for _, sid := range a.scheduledTasksServerIDs() {
		a.refreshScheduledTasksForServerAsync(sid)
	}
}
