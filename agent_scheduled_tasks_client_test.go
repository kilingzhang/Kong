package main

func (a *app) refreshAllScheduledTasksAsync() {
	for _, sid := range a.scheduledTasks().ServerIDs() {
		a.scheduledTasks().RefreshForServerAsync(sid)
	}
}
