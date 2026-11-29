//go:build ios || android

package kongrpc

import (
	"context"
	"errors"
	"strings"
)

func resolveClientEndpoint(opts ClientOptions) (string, Config, error) {
	endpoint := strings.TrimSpace(opts.Endpoint)
	if endpoint == "" {
		endpoint = strings.TrimSpace(opts.Config.Endpoint)
	}
	if opts.AutoStart {
		return "", Config{}, errors.New("starting a local Kong server is unavailable on mobile")
	}
	if err := ValidateRemoteEndpoint(endpoint); err != nil {
		return "", Config{}, err
	}
	return endpoint, opts.Config, nil
}

func prepareClientConnection(_ context.Context, opts ClientOptions) (string, bool, error) {
	endpoint, _, err := resolveClientEndpoint(opts)
	return endpoint, false, err
}
