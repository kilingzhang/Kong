//go:build ios || android

package daemonctl

import (
	"context"
	"errors"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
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
	dir, err := pathfmt.DefaultStateDir()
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

func Status(context.Context, Config) (kongproto.ServerStatus, error) {
	return kongproto.ServerStatus{}, errLocalDaemonUnavailable
}

func Stop(context.Context, Config, StopOptions) error {
	return errLocalDaemonUnavailable
}
