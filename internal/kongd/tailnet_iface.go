//go:build !ios && !android

package kongd

import "context"
import "kong/internal/kongrpc"

type tailnetBackend interface {
	Apply(context.Context, kongrpc.ServerSettings) error
	Login(context.Context) (string, error)
	Logout(context.Context) error
	Rename(context.Context, string) error
	Close()
	Authorize(context.Context, string) (kongrpc.Principal, error)
	DiscoverPeers(context.Context) ([]kongrpc.DiscoveredHost, error)
	RefreshAddresses() error
}
