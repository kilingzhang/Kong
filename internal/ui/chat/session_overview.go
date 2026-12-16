package chat

// SetSessionOverviewActive makes active-shelf sessions visible to the live
// overview. It also updates subscriptions immediately so newly opened cards do
// not wait for another workspace layout change.
func (a *Controller) SetSessionOverviewActive(active bool) {
	if a == nil || a.sessionOverviewOpen == active {
		return
	}
	if active {
		clear(a.sessionOverviewPanes)
	}
	a.sessionOverviewOpen = active
	if a.gwMgr != nil {
		a.SyncAgentAttachments()
	}
}

// SessionOverviewActive reports whether the session overview is open.
func (a *Controller) SessionOverviewActive() bool {
	return a != nil && a.sessionOverviewOpen
}

func (a *Controller) sessionOverviewDesired() map[string]struct{} {
	if a == nil || !a.sessionOverviewOpen {
		return nil
	}
	var desired map[string]struct{}
	for _, sess := range a.State.Index.Sessions {
		if sess.ArchivedAt != nil || sess.SettledAt != nil || sess.IsHiddenChild() || a.hiddenSession(sess) ||
			IsUntouchedEmptySession(sess) {
			continue
		}
		if desired == nil {
			desired = make(map[string]struct{})
		}
		desired[sess.ID] = struct{}{}
	}
	return desired
}

func (a *Controller) syncSessionOverviewAttachments() {
	if a != nil && a.sessionOverviewOpen && a.gwMgr != nil {
		a.SyncAgentAttachments()
	}
}
