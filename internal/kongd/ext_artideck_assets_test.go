//go:build !ios && !android

package kongd

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestArtideckWrapperSelectsNativeHook(t *testing.T) {
	for _, tc := range []struct {
		name       string
		shim       bool
		bundleHook bool
		wantHook   func(root string) string
	}{
		{
			name: "state-dir helper wins over the bundle hook", shim: true, bundleHook: true,
			wantHook: func(root string) string { return filepath.Join(root, "state", "bin", extArtideckHookHelperName) },
		},
		{
			name: "bundle hook", bundleHook: true,
			wantHook: func(root string) string {
				return filepath.Join(root, "bundle", filepath.FromSlash(artideckNativeHookPath))
			},
		},
		{name: "no hook leaves the variable unset"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			write := func(path, body string, mode os.FileMode) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), mode); err != nil {
					t.Fatal(err)
				}
			}
			bundleDir := filepath.Join(root, "bundle")
			projectDir := filepath.Join(root, "project")
			stateDir := filepath.Join(root, "state")
			wrapper := filepath.Join(bundleDir, "kong", "artideck-wrapper.sh")
			write(wrapper, RenderArtideckWrapperScript(), 0755)
			write(filepath.Join(bundleDir, "kong", "runtime-version"), "1.126.0\n", 0600)
			write(filepath.Join(bundleDir, "skills", "artifacts", "app", "ryugi.cjs"), "// launcher\n", 0600)
			write(filepath.Join(bundleDir, "skills", "artifacts", "app", "cli.cjs"), "// runtime\n", 0600)
			if tc.bundleHook {
				write(filepath.Join(bundleDir, filepath.FromSlash(artideckNativeHookPath)), "#!/bin/sh\nexit 0\n", 0755)
			}
			if tc.shim {
				write(filepath.Join(stateDir, "bin", extArtideckHookHelperName), "#!/bin/sh\nexit 0\n", 0755)
			}
			write(filepath.Join(projectDir, ".artideck", "artifacts", ".keep"), "", 0600)
			hookEnv := filepath.Join(root, "hook-env")
			node := filepath.Join(root, "node")
			write(node, "#!/bin/sh\nprintf '%s' \"${RYUGI_HOOK_BIN:-}\" > \""+hookEnv+"\"\n", 0755)

			cmd := exec.CommandContext(t.Context(), "/bin/sh", wrapper, "--version")
			cmd.Env = []string{
				"PATH=/usr/bin:/bin", "HOME=" + root, "KONG_EXT_DATA_DIR=" + filepath.Join(root, "data"),
				"KONG_EXT_NODE_BIN=" + node, "KONG_PROJECT_ROOT=" + projectDir,
			}
			if tc.shim {
				cmd.Env = append(cmd.Env, "KONG_STATE_DIR="+stateDir)
			}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("wrapper failed: %v\n%s", err, out)
			}
			got, err := os.ReadFile(hookEnv)
			if err != nil {
				t.Fatal(err)
			}
			want := ""
			if tc.wantHook != nil {
				want = tc.wantHook(root)
			}
			if string(got) != want {
				t.Fatalf("RYUGI_HOOK_BIN = %q, want %q", got, want)
			}
			gitignore, err := os.ReadFile(filepath.Join(projectDir, ".artideck", ".gitignore"))
			if err != nil || string(gitignore) != "*\n!.gitignore\n" {
				t.Fatalf("store .gitignore = %q, %v", gitignore, err)
			}
		})
	}
}
