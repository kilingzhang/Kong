package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDisplayHomePath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("home directory unavailable")
	}
	home = filepath.Clean(home)

	cases := []struct {
		name string
		in   string
		want string
	}{
		{"home itself", home, "~"},
		{"project inside home", filepath.Join(home, "Kong"), "~/Kong"},
		{
			"state dir socket",
			filepath.Join(home, "Library", "Application Support", "Kong", "server.sock"),
			"~/Library/Application Support/Kong/server.sock",
		},
		{"trailing separator", home + string(filepath.Separator), "~/"},
		{"outside home", "/opt/homebrew/bin/codex", "/opt/homebrew/bin/codex"},
		{"sibling sharing prefix", home + "-other/data", home + "-other/data"},
		{"relative path", "internal/main.go", "internal/main.go"},
		{"already abbreviated", "~/Kong", "~/Kong"},
		{"empty", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := displayHomePath(tc.in); got != tc.want {
				t.Fatalf("displayHomePath(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestDisplayHomeText(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("home directory unavailable")
	}
	home = filepath.Clean(home)
	socket := filepath.Join(home, "Library", "Application Support", "Kong", "server.sock")

	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			"embedded absolute path",
			"open " + socket + ": no such file",
			"open ~/Library/Application Support/Kong/server.sock: no such file",
		},
		{
			"bare home in prose",
			"workspace root is " + home + ".",
			"workspace root is ~.",
		},
		{
			"outside home untouched",
			"open /opt/homebrew/bin/codex: denied",
			"open /opt/homebrew/bin/codex: denied",
		},
		{
			"sibling sharing prefix untouched",
			filepath.Join(home+"-other", "data"),
			filepath.Join(home+"-other", "data"),
		},
		{"no paths", "build finished in 3s", "build finished in 3s"},
		{"empty", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := displayHomeText(tc.in); got != tc.want {
				t.Fatalf("displayHomeText(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestAgentRelPathShortensHomePathsOutsideProject(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("home directory unavailable")
	}
	projectRoot := filepath.Join(home, "Kong")
	outside := filepath.Join(home, "Library", "Application Support", "Kong", "server.sock")

	got := agentRelPath(projectRoot, outside)
	if got != "~/Library/Application Support/Kong/server.sock" {
		t.Fatalf("codexRelPath outside project = %q, want home-abbreviated path", got)
	}
	if strings.Contains(got, home) {
		t.Fatalf("codexRelPath leaked the full home path: %q", got)
	}
	if inside := agentRelPath(projectRoot, filepath.Join(projectRoot, "main.go")); inside != "main.go" {
		t.Fatalf("codexRelPath inside project = %q, want %q", inside, "main.go")
	}
}
