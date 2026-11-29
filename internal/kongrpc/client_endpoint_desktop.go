//go:build !ios && !android

package kongrpc

import (
	"context"
	"kong/internal/daemonctl"
	"strings"
)

func resolveClientEndpoint(opts ClientOptions) (string, daemonctl.Config, error) {
	resolved, err := daemonctl.ResolveConfig(opts.Config)
	if err != nil {
		return "", daemonctl.Config{}, err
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
		res, err := daemonctl.Start(ctx, resolved)
		return endpoint, res.Adopted, err
	}
	return endpoint, false, nil
}
