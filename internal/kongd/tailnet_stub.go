//go:build (kong_core || kong_no_tailscale) && !ios && !android

package kongd

import (
	"context"
	"errors"
	"kong/internal/kongproto"
	"net/http"
)

type tailnetStub struct{}

func newTailnetService(*Server) tailnetBackend { return &tailnetStub{} }
func tailscaleSupportedOnBuild() bool          { return false }

func (*tailnetStub) Apply(context.Context, kongproto.ServerSettings) error { return nil }
func (*tailnetStub) Login(context.Context) (string, error) {
	return "", errors.New("tailnet service is only available in kong")
}
func (*tailnetStub) Logout(context.Context) error { return nil }
func (*tailnetStub) Rename(context.Context, string) error {
	return errors.New("tailnet service is only available in kong")
}
func (*tailnetStub) Close() {}
func (*tailnetStub) Authorize(context.Context, string) (kongproto.Principal, error) {
	return kongproto.Principal{}, errors.New("tailnet service is only available in kong")
}
func (*tailnetStub) DiscoverPeers(context.Context) ([]kongproto.DiscoveredHost, error) {
	return nil, nil
}
func (*tailnetStub) RefreshAddresses() error          { return nil }
func (*tailnetStub) RefreshStatusOnce(context.Context) {}
func (*tailnetStub) PeerLinkInfo([]string) tailnetPeerLinkInfo {
	return tailnetPeerLinkInfo{}
}

func AuthorizeHostTailscaledTCP(context.Context, *Server, string) (kongproto.Principal, error) {
	return kongproto.Principal{}, errors.New("tailnet service is only available in kong")
}

func AuthorizeTailnetServeUnix(context.Context, *Server, *http.Request, kongproto.Principal) (kongproto.Principal, error) {
	return kongproto.Principal{}, errors.New("tailnet service is only available in kong")
}
