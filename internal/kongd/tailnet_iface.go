//go:build !ios && !android

package kongd

import (
	"context"
	"kong/internal/kongproto"
)

type tailnetBackend interface {
	Apply(context.Context, kongproto.ServerSettings) error
	Login(context.Context) (string, error)
	Logout(context.Context) error
	Rename(context.Context, string) error
	Close()
	Authorize(context.Context, string) (kongproto.Principal, error)
	DiscoverPeers(context.Context) ([]kongproto.DiscoveredHost, error)
	RequestToken(ctx context.Context, addrs []string) (string, error)
	RefreshAddresses() error
}
