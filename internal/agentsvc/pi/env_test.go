//go:build !ios && !android

package pi

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestPiListModelsSpawnsWithMergedRuntimePath(t *testing.T) {
	fake := &fakePiRPCServer{}
	drv := NewDriver(Options{
		ResolveExecutablePath: func(context.Context) string { return "/opt/pi/bin/pi" },
		RuntimePath:           func(context.Context) string { return "/opt/node/bin:/usr/bin:/bin" },
		TransportFactory:      fake.factory,
	})
	defer drv.Close()

	models, err := drv.ListModels(context.Background(), "pi:default")
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if len(models) != 2 {
		t.Fatalf("ListModels returned %d models, want 2", len(models))
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.spawns) != 1 {
		t.Fatalf("spawn count = %d, want 1", len(fake.spawns))
	}
	if !slices.Contains(fake.spawns[0].Env, "PATH=/opt/node/bin:/usr/bin:/bin") {
		t.Fatalf("spawn env = %v, want merged runtime PATH", fake.spawns[0].Env)
	}
}

func TestPiSpawnEnvMergesExtraEnv(t *testing.T) {
	drv := NewDriver(Options{
		RuntimePath: func(context.Context) string { return "/merged/bin:/usr/bin:/bin" },
	})
	env := drv.spawnEnv(context.Background(), map[string]string{
		"PATH":      "/session/bin:/usr/bin:/bin",
		"KONG_TEST": "1",
	})

	pathEntries := 0
	for _, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			pathEntries++
			if kv != "PATH=/session/bin:/usr/bin:/bin" {
				t.Fatalf("PATH entry = %q, want session override", kv)
			}
		}
	}
	if pathEntries != 1 {
		t.Fatalf("PATH entry count = %d, want 1", pathEntries)
	}
	if !slices.Contains(env, "KONG_TEST=1") {
		t.Fatalf("spawn env = %v, want KONG_TEST=1", env)
	}
}

func TestSpawnProcessPipesResolvesShebangFromEnvPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shebang execution test requires Unix")
	}
	t.Setenv("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")

	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}

	interp := filepath.Join(binDir, "kongtestinterp")
	if err := os.WriteFile(interp, []byte("#!/bin/sh\nscript=\"$1\"\nshift\nexec /bin/sh \"$script\" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	piScript := filepath.Join(root, "fake-pi")
	if err := os.WriteFile(piScript, []byte("#!/usr/bin/env kongtestinterp\nprintf '%s' \"$PATH\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	wantPath := binDir + ":/usr/bin:/bin"
	pipes, err := spawnProcessPipes(SpawnSpec{
		ExecutablePath: piScript,
		Env:            []string{"PATH=" + wantPath},
	})
	if err != nil {
		t.Fatalf("spawnProcessPipes: %v", err)
	}
	out, err := io.ReadAll(pipes.Stdout)
	if err != nil {
		t.Fatalf("read stdout: %v", err)
	}
	if err := pipes.Wait(); err != nil {
		t.Fatalf("wait: %v", err)
	}
	if got := string(out); got != wantPath {
		t.Fatalf("child PATH = %q, want %q", got, wantPath)
	}
}
