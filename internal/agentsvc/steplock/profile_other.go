//go:build !darwin && !ios && !android

package steplock

// Ready reports whether this computer can hold an agent in the lock.
func Ready() bool { return false }

// Wrap returns the command that runs an agent in the lock.
func (l Lock) Wrap(Agent, string, []string) (string, []string, error) { return "", nil, ErrNoLock }
