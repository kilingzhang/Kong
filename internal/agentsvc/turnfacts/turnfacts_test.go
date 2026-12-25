//go:build !ios && !android

package turnfacts

import "testing"

func TestCheckCommandFindsChecks(t *testing.T) {
	for cmd, want := range map[string]string{
		"go test ./...":                          "go test ./...",
		`/bin/zsh -lc 'go test ./internal/...'`:  "go test ./internal/...",
		`bash -c "cd web && pnpm run test:unit"`: "cd web && pnpm run test:unit",
		"CI=1 go vet ./...":                      "go vet ./...",
		"./script/test.sh ./internal/room":       "./script/test.sh ./internal/room",
		"cargo clippy --all-targets":             "cargo clippy --all-targets",
		"python -m pytest -q":                    "python -m pytest -q",
		"rtk go test ./text":                     "go test ./text",
		"gofmt -w a.go && rtk go vet ./text":     "go vet ./text",
		"timeout 120 go test ./...":              "go test ./...",
		"env -i CI=1 time go test ./...":         "go test ./...",
		"go test ./a && go vet ./a":              "go test ./a && go vet ./a",
		"go test -run 'A|B' ./x":                 "go test -run 'A|B' ./x",
		"go test ./... 2>&1":                     "go test ./... 2>&1",
		"go test ./...;":                         "go test ./...",
		"go test ./... && echo ok":               "go test ./...",
		"set -o pipefail; go test ./... | tail":  "go test ./...",
		"rtk read go.mod":                        "",
		"pwd && rtk rg --files -g '*.go'":        "",
		"ls -la":                                 "",
		"git status":                             "",
		"cat go.mod | grep test":                 "",
		`/bin/zsh -lc "rg -n 'go test' docs"`:    "",
		"npx eslint src":                         "npx eslint src",
		"swift build -c release":                 "swift build -c release",
	} {
		if got, clear := CheckCommand(cmd); got != want || !clear {
			t.Errorf("CheckCommand(%q) = %q, %v; want %q", cmd, got, clear, want)
		}
	}
	// These may hide a failing check.
	for cmd, want := range map[string]string{
		"go test ./... | tail -20":      "go test ./...",
		"go test ./... 2>&1 | tail -20": "go test ./... 2>&1",
		"go test ./... || true":         "go test ./...",
		"go test ./...; echo done":      "go test ./...",
		"go test ./a\ngo test ./b":      "go test ./a && go test ./b",
	} {
		if got, clear := CheckCommand(cmd); got != want || clear {
			t.Errorf("CheckCommand(%q) = %q, %v; want %q, unclear", cmd, got, clear, want)
		}
	}
}
