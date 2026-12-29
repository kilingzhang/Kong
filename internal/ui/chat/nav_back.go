package chat

// GoBackTo shows a place the user was at before. It reports whether that is
// still there.
func (a *Controller) GoBackTo(e WorkspaceNavEntry) bool {
	if !a.navEntryValid(e) {
		return false
	}
	a.ApplyNavEntry(e)
	a.RecordWorkspaceNav()
	return true
}
