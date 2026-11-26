package archlint

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDriverBypassAndLegacyProviderRPCRules(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel, src string) {
		t.Helper()
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("go.mod", "module kong\n\ngo 1.24\n")
	mustWrite("internal/agentsvc/bad_bypass.go", `package agentsvc

func badRoute() bool {
	return isSharedCodexDriver(nil)
}

func isSharedCodexDriver(_ any) bool { return false }
`)
	mustWrite("internal/kongd/bad_rpc.go", `package kongd

func badDispatch(m string) string {
	switch m {
	case "codex.status":
		return "codex_status_changed"
	default:
		return "provider.status"
	}
}
`)

	viols, err := CheckRepo(Options{RootDir: root})
	if err != nil {
		t.Fatalf("CheckRepo: %v", err)
	}
	var gotBypass, gotRPC, gotEvent bool
	for _, v := range viols {
		if v.Code != CodeDriverBypass {
			continue
		}
		switch v.File {
		case "internal/agentsvc/bad_bypass.go":
			gotBypass = true
		case "internal/kongd/bad_rpc.go":
			if v.Line == 5 {
				gotRPC = true
			}
			if v.Line == 6 {
				gotEvent = true
			}
		}
	}
	if !gotBypass || !gotRPC || !gotEvent {
		t.Fatalf("expected driver bypass + legacy RPC + legacy event violations, got bypass=%v rpc=%v event=%v (all=%+v)", gotBypass, gotRPC, gotEvent, viols)
	}
}
