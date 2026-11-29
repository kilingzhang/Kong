//go:build !ios && !android

package kongrpc

import (
	"context"
	"strings"
)

func resolveClientEndpoint(opts ClientOptions) (string, Config, error) {
	resolved, err := ResolveConfig(opts.Config)
	if err != nil {
		return "", Config{}, err
	}
	endpoint := strings.TrimSpace(opts.Endpoint)
	if endpoint == "" {
		endpoint = strings.TrimSpace(opts.Config.Endpoint)
	}
	if endpoint == "" {
		endpoint = resolved.Endpoint
	}
	return endpoint, resolved, nil
}

func prepareClientConnection(ctx context.Context, opts ClientOptions) (string, bool, error) {
	endpoint, resolved, err := resolveClientEndpoint(opts)
	if err != nil {
		return "", false, err
	}
	if opts.AutoStart && strings.HasPrefix(endpoint, "unix://") && opts.CustomDial == nil {
		res, err := Start(ctx, resolved)
		return endpoint, res.Adopted, err
	}
	return endpoint, false, nil
}
