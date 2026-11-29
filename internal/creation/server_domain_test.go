package creation

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMatchesServerDomainCoversAllCmdKongDeps(t *testing.T) {
	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	cmd := exec.Command("go", "list", "-deps", "./cmd/kong")
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps ./cmd/kong: %v\n%s", err, string(out))
	}
	checked := 0
	for _, line := range strings.Split(string(out), "\n") {
		pkg := strings.TrimSpace(line)
		if !strings.HasPrefix(pkg, "kong/") {
			continue
		}
		rel := strings.TrimPrefix(pkg, "kong/")
		sample := rel + "/sample.go"
		if !MatchesServerDomain(sample) {
			t.Errorf("MatchesServerDomain(%q) = false, but %s is in ./cmd/kong dependency closure", sample, pkg)
		}
		checked++
	}
	if checked < 30 {
		t.Fatalf("expected >= 30 repo-local packages in ./cmd/kong closure, got %d", checked)
	}
	for _, uiOnly := range []string{
		"agent_ui.go",
		"locales/zh-Hans.json",
		"internal/client/gateway/client.go",
		"internal/client/agentchat/catalog.go",
		"internal/clientcache/cache.go",
		"internal/cosmos/canvas.go",
		"internal/extbridge/bridge.go",
		"internal/nodebridge/bridge.go",
	} {
		if MatchesServerDomain(uiOnly) {
			t.Errorf("MatchesServerDomain(%q) = true, want false for client/UI-only file", uiOnly)
		}
	}
}
