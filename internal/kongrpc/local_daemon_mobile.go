//go:build ios || android

package kongrpc

import (
	"context"
	"errors"
	"path/filepath"
)

type Config struct {
	StateDir   string
	SocketPath string
	Endpoint   string
	StageBin   bool
	KeepAlive  bool
}

func ResolveConfig(cfg Config) (Config, error) {
	if cfg.StateDir != "" {
		return cfg, nil
	}
	dir, err := DefaultStateDir()
	cfg.StateDir = dir
	return cfg, err
}

func (c Config) LogPath() string {
	return filepath.Join(c.StateDir, "server", "kongd.log")
}

type StopOptions struct {
	Force  bool
	Reason string
}

var errLocalDaemonUnavailable = errors.New("local Kong server is unavailable on mobile")

func Status(context.Context, Config) (ServerStatus, error) {
	return ServerStatus{}, errLocalDaemonUnavailable
}

func Stop(context.Context, Config, StopOptions) error {
	return errLocalDaemonUnavailable
}
