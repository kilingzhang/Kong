//go:build (kong_core || kong_no_tailscale) && !ios && !android

package kongd

import (
	"context"
	"errors"
	"net/http"
)

type tailnetStub struct{}

func newTailnetService(*Server) tailnetBackend { return &tailnetStub{} }
func tailscaleSupportedOnBuild() bool          { return false }

func (*tailnetStub) Apply(context.Context, ServerSettings) error { return nil }
func (*tailnetStub) Login(context.Context) (string, error) {
	return "", errors.New("tailnet service is only available in kong")
}
func (*tailnetStub) Logout(context.Context) error { return nil }
func (*tailnetStub) Rename(context.Context, string) error {
	return errors.New("tailnet service is only available in kong")
}
func (*tailnetStub) Close() {}
func (*tailnetStub) Authorize(context.Context, string) (Principal, error) {
	return Principal{}, errors.New("tailnet service is only available in kong")
}
func (*tailnetStub) DiscoverPeers(context.Context) ([]DiscoveredHost, error) { return nil, nil }
func (*tailnetStub) RefreshAddresses() error                                 { return nil }

func AuthorizeHostTailscaledTCP(context.Context, *Server, string) (Principal, error) {
	return Principal{}, errors.New("tailnet service is only available in kong")
}

func AuthorizeTailnetServeUnix(context.Context, *Server, *http.Request, Principal) (Principal, error) {
	return Principal{}, errors.New("tailnet service is only available in kong")
}
