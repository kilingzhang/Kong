//go:build ios || android

package kongrpc

import (
	"context"
	"errors"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"strings"
)

func resolveClientEndpoint(opts ClientOptions) (string, daemonctl.Config, error) {
	endpoint := strings.TrimSpace(opts.Endpoint)
	if endpoint == "" {
		endpoint = strings.TrimSpace(opts.Config.Endpoint)
	}
	if opts.AutoStart {
		return "", daemonctl.Config{}, errors.New("starting a local Kong server is unavailable on mobile")
	}
	if err := kongproto.ValidateRemoteEndpoint(endpoint); err != nil {
		return "", daemonctl.Config{}, err
	}
	return endpoint, opts.Config, nil
}

func prepareClientConnection(_ context.Context, opts ClientOptions) (string, bool, error) {
	endpoint, _, err := resolveClientEndpoint(opts)
	return endpoint, false, err
}
