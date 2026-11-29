//go:build windows

package claude

type noopDescendantTracker struct{}

var sharedDescendantTracker = &noopDescendantTracker{}

func (*noopDescendantTracker) MarkWorking(int)   {}
func (*noopDescendantTracker) MarkSettled(int)   {}
func (*noopDescendantTracker) CleanupOnExit(int) {}
