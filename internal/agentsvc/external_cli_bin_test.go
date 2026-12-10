//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestExternalCLINPMUpdateUsesConfiguredRegistry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	const registry = "https://registry.example.test/npm"
	t.Setenv("KONG_NPM_REGISTRY_URL", registry)

	s := &Service{}
	spec, ok := externalCLISpecFor(agentproto.EnginePi)
	if !ok {
		t.Fatal("missing Pi spec")
	}

	prefix := t.TempDir()
	binDir := filepath.Join(prefix, "bin")
	pkgDir := filepath.Join(prefix, "lib", "node_modules", "@earendil-works", "pi-coding-agent", "dist")
	for _, dir := range []string{binDir, pkgDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(binDir, "npm"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	realPath := filepath.Join(pkgDir, "cli.js")
	if err := os.WriteFile(realPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	sv := agentproto.Semver{Major: 1, Minor: 8, Patch: 0, Raw: "1.8.0", Known: true}
	cand := s.populateExternalCLIOwnership(spec, realPath, realPath, sv, os.Environ(), binDir)

	if cand.Source != agentproto.BinarySourceNpm {
		t.Fatalf("source = %q, want npm", cand.Source)
	}
	registryArg := "--registry=" + registry
	if !slices.Contains(cand.UpdateArgs, registryArg) {
		t.Fatalf("update args missing %q: %v", registryArg, cand.UpdateArgs)
	}
	if !strings.Contains(cand.UpdateCommand, registryArg) {
		t.Fatalf("update command missing %q: %q", registryArg, cand.UpdateCommand)
	}
}

func TestExternalCLINPMInstallUsesConfiguredRegistry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	const registry = "https://registry.example.test/npm"
	t.Setenv("KONG_NPM_REGISTRY_URL", registry)

	s := &Service{}
	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "npm"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	binPath, args, desc, _, ok := s.resolveExternalCLIInstallCommand(agentproto.EnginePi, os.Environ(), binDir)
	if !ok {
		t.Fatal("expected an npm install command")
	}
	if !strings.HasSuffix(binPath, "npm") {
		t.Fatalf("install binary = %q, want npm", binPath)
	}
	registryArg := "--registry=" + registry
	if !slices.Contains(args, registryArg) {
		t.Fatalf("install args missing %q: %v", registryArg, args)
	}
	if !strings.Contains(desc, registryArg) {
		t.Fatalf("install description missing %q: %q", registryArg, desc)
	}
}
