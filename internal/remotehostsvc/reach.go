//go:build !ios && !android

package remotehostsvc

import "context"

// reachService is a computer that keeps some windows from Kong itself, and lets
// a helper of Kong through (internal/remotehost/reach). Only Windows does.
type reachService interface {
	Reach(ctx context.Context) (ready, needed bool, err error)
	SetUpReach(ctx context.Context) error
}

// Reach tells whether the helper answers, and whether the screen shows
// something right now that nothing but the helper gets at. Where Kong gets
// everywhere by itself, it is ready.
func (b *backend) Reach(ctx context.Context) (ready, needed bool, err error) {
	if s, ok := b.service.(reachService); ok {
		return s.Reach(ctx)
	}
	return true, false, nil
}

// SetUpReach puts the helper in place. Windows may ask the person at the
// computer whether it may, and then this returns before the answer.
func (b *backend) SetUpReach(ctx context.Context) error {
	if s, ok := b.service.(reachService); ok {
		return s.SetUpReach(ctx)
	}
	return nil
}
