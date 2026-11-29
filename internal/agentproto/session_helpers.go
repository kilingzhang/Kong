package agentproto

// SessionHasActiveWork reports whether sess is actively executing or waiting on background work.
func SessionHasActiveWork(sess Session) bool {
	return sess.HasActiveWork()
}

// SessionHasActiveTurnStall reports whether sess has an active stalled turn without stalled background tasks.
func SessionHasActiveTurnStall(sess Session) bool {
	return !(sess.BackgroundTaskCount > 0 && sess.BackgroundTaskStalledSinceMs > 0) &&
		sess.HasActiveWork() &&
		sess.TurnStall != nil &&
		sess.TurnStall.SinceMs > 0
}

// BinaryPhaseActive reports whether a provider binary lifecycle phase represents an active operation.
func BinaryPhaseActive(phase string) bool {
	switch phase {
	case BinaryPhaseChecking,
		BinaryPhaseDownloading,
		BinaryPhaseExtracting,
		BinaryPhaseVerifying,
		BinaryPhaseUpdating,
		BinaryPhaseRemoving:
		return true
	default:
		return false
	}
}

// IsSecondaryOptionalCLIDriver reports whether driver is a secondary optional external CLI driver.
func IsSecondaryOptionalCLIDriver(driver string) bool {
	switch driver {
	case EnginePi, EngineOpenCode, EngineGrok, EngineCursor, EngineKimi:
		return true
	default:
		return false
	}
}
