//go:build !ios && !android

// Package agentinspect implements the read-only perception surface exposed to
// the Creation Mode agent. Every command returns bounded, redacted metadata;
// it never writes to the store, never accepts raw SQL or arbitrary file paths,
// and never reads message bodies.
// Active spec: docs/specs/creation-and-observability.md
package agentinspect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"kong/internal/daemonctl"
	"kong/internal/workshopslot"
)

var ErrUsage = errors.New("invalid inspect usage")

const (
	maxLimit       = 200
	maxLogLines    = 1000
	maxLogBytes    = 2 << 20
	maxStoreBytes  = 4 << 20
	maxConfigBytes = 1 << 20
)

// Run dispatches `kong inspect [subject]`.
func Run(ctx context.Context, args []string) error {
	subject := "status"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		subject = strings.ToLower(strings.TrimSpace(args[0]))
		rest = args[1:]
	}
	switch subject {
	case "status":
		return runStatus(ctx, rest)
	case "config":
		return runConfig(rest)
	case "store":
		return runStore(rest)
	case "logs":
		return runLogs(ctx, rest)
	case "remotehost":
		return runRemoteHost(ctx, rest)
	case "help", "-h", "--help":
		printUsage(os.Stdout)
		return nil
	default:
		fmt.Fprintf(os.Stderr, "unknown inspect subject %q\n\n", subject)
		printUsage(os.Stderr)
		return ErrUsage
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Read-only Creation Mode perception")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  kong inspect status [--state-dir DIR]")
	fmt.Fprintln(w, "  kong inspect config [--state-dir DIR] [--key KEY|--category NAME|--search QUERY]")
	fmt.Fprintln(w, "  kong inspect store [--state-dir DIR] [--kind sessions|projects|schema] [--project ID] [--status S] [--limit N]")
	fmt.Fprintln(w, "  kong inspect logs [--state-dir DIR] [--source client|server|build|all] [--list|--tail N|--id ID]")
	fmt.Fprintln(w, "  kong inspect remotehost [--state-dir DIR] [--json]")
}

func resolveStateDir(explicit string) (daemonctl.Config, error) {
	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: explicit})
	if err != nil {
		return daemonctl.Config{}, err
	}
	if strings.TrimSpace(cfg.StateDir) == "" {
		return daemonctl.Config{}, errors.New("state directory unavailable")
	}
	return cfg, nil
}

func clampLimit(v int) int {
	if v <= 0 {
		return 50
	}
	if v > maxLimit {
		return maxLimit
	}
	return v
}

func writeJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func readJSONBounded(path string, maxBytes int64, dst any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() > maxBytes {
		return fmt.Errorf("%s is %d bytes, exceeds %d byte inspection cap", filepath.Base(path), info.Size(), maxBytes)
	}
	return json.NewDecoder(io.LimitReader(f, maxBytes)).Decode(dst)
}

func checkContext(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
		return nil
	}
}

func fileRelative(stateDir, path string) string {
	rel, err := filepath.Rel(stateDir, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return filepath.Base(path)
	}
	return filepath.ToSlash(rel)
}

func creationRoot(stateDir string) string {
	return workshopslot.RootDir(stateDir)
}
