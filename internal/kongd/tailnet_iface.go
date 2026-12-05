//go:build !ios && !android

package kongd

import (
	"context"
	"kong/internal/kongproto"
)

type tailnetPeerLinkInfo struct {
	Found      bool
	Direct     bool
	DirectAddr string
	Relay      string
	RxBytes    int64
	TxBytes    int64
}

type tailnetBackend interface {
	Apply(context.Context, kongproto.ServerSettings) error
	Login(context.Context) (string, error)
	Logout(context.Context) error
	Rename(context.Context, string) error
	Close()
	Authorize(context.Context, string) (kongproto.Principal, error)
	DiscoverPeers(context.Context) ([]kongproto.DiscoveredHost, error)
	RefreshAddresses() error
	RefreshStatusOnce(context.Context)
	PeerLinkInfo([]string) tailnetPeerLinkInfo
}
