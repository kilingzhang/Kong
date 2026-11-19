//go:build !ios && !android

package kongd

import "context"

type tailnetBackend interface {
	Apply(context.Context, ServerSettings) error
	Login(context.Context) (string, error)
	Logout(context.Context) error
	Rename(context.Context, string) error
	Close()
	Authorize(context.Context, string) (Principal, error)
	DiscoverPeers(context.Context) ([]DiscoveredHost, error)
	RefreshAddresses() error
}
