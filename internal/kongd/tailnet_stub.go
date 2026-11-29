//go:build (kong_core || kong_no_tailscale) && !ios && !android

package kongd

import (
	"context"
	"errors"
	"kong/internal/kongrpc"
	"net/http"
)

type tailnetStub struct{}

func newTailnetService(*Server) tailnetBackend { return &tailnetStub{} }
func tailscaleSupportedOnBuild() bool          { return false }

func (*tailnetStub) Apply(context.Context, kongrpc.ServerSettings) error { return nil }
func (*tailnetStub) Login(context.Context) (string, error) {
	return "", errors.New("tailnet service is only available in kong")
}
func (*tailnetStub) Logout(context.Context) error { return nil }
func (*tailnetStub) Rename(context.Context, string) error {
	return errors.New("tailnet service is only available in kong")
}
func (*tailnetStub) Close() {}
func (*tailnetStub) Authorize(context.Context, string) (kongrpc.Principal, error) {
	return kongrpc.Principal{}, errors.New("tailnet service is only available in kong")
}
func (*tailnetStub) DiscoverPeers(context.Context) ([]kongrpc.DiscoveredHost, error) { return nil, nil }
func (*tailnetStub) RefreshAddresses() error                                         { return nil }

func AuthorizeHostTailscaledTCP(context.Context, *Server, string) (kongrpc.Principal, error) {
	return kongrpc.Principal{}, errors.New("tailnet service is only available in kong")
}

func AuthorizeTailnetServeUnix(context.Context, *Server, *http.Request, kongrpc.Principal) (kongrpc.Principal, error) {
	return kongrpc.Principal{}, errors.New("tailnet service is only available in kong")
}
