package chat

// SetWorkSessionPreview keeps one Bot work session attached while the user
// reads its live detail in the Bot's profile sidebar. An empty ID releases it.
func (a *Controller) SetWorkSessionPreview(sessionID string) {
	if a == nil || a.workPreviewSession == sessionID {
		return
	}
	a.workPreviewSession = sessionID
	clear(a.workPreviewPanes)
	if a.gwMgr != nil {
		a.SyncAgentAttachments()
	}
}

// workPreviewDesired is the session the Bot sidebar keeps live, if it exists.
func (a *Controller) workPreviewDesired() map[string]struct{} {
	if a == nil || a.workPreviewSession == "" {
		return nil
	}
	if _, ok := a.AgentFindSession(a.workPreviewSession); !ok {
		return nil
	}
	return map[string]struct{}{a.workPreviewSession: {}}
}
