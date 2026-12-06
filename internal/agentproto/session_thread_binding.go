package agentproto

import "strings"

// DropProviderThreadByNativeID removes every binding whose NativeThreadID matches nativeThreadID
// (e.g. a forked thread ID the provider never persisted). When the active binding is removed, the
// most recent remaining binding becomes active. It reports whether any binding was removed.
func (s *Session) DropProviderThreadByNativeID(nativeThreadID string) bool {
	want := strings.TrimSpace(nativeThreadID)
	if want == "" {
		return false
	}
	filtered := make([]ProviderThreadBinding, 0, len(s.ProviderThreads))
	dropped := false
	droppedActive := false
	for _, pt := range s.ProviderThreads {
		if strings.TrimSpace(pt.NativeThreadID) == want {
			dropped = true
			if pt.Ref == s.ActiveThreadRef {
				droppedActive = true
			}
			continue
		}
		filtered = append(filtered, pt)
	}
	if !dropped {
		return false
	}
	s.ProviderThreads = filtered
	if droppedActive {
		s.ActiveThreadRef = ""
		if len(s.ProviderThreads) > 0 {
			s.ActiveThreadRef = s.ProviderThreads[len(s.ProviderThreads)-1].Ref
		}
	}
	return true
}
