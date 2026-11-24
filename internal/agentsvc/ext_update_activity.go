//go:build !ios && !android

package agentsvc

// HasPendingExtensionFeedback reports whether a plugin has review feedback
// awaiting delivery to an agent turn.
func (s *Service) HasPendingExtensionFeedback(pluginID string) bool {
	if s.extInbox == nil {
		return false
	}
	s.extInbox.mu.Lock()
	defer s.extInbox.mu.Unlock()
	for _, items := range s.extInbox.bySess {
		for _, item := range items {
			if item.PluginID == pluginID && item.ConsumedAtMs == nil && !item.DeferUntilSubmit {
				return true
			}
		}
	}
	return false
}
