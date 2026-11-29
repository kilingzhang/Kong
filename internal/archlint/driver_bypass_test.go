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

func TestVendorSDKImportIsolationAndRetiredLifecycleFlags(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel, src string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("go.mod", "module kong\n\ngo 1.24\n")
	mustWrite("internal/agentsvc/bad_sdk.go", `package agentsvc
import _ "github.com/dominicnunez/codex-sdk-go/appserver/protocol"
var DriverManagedTurnLifecycle bool
func badLifecycle() bool {
	return DriverManagedTurnLifecycle
}
func badLegacyCall() {
	CodexBinaryStatus()
}
func CodexBinaryStatus() {}
`)
	mustWrite("internal/agentsvc/bad_sdk_test.go", `package agentsvc_test
import _ "github.com/dominicnunez/codex-sdk-go/appserver/protocol"
`)
	mustWrite("internal/agentsvc/codex/ok_sdk.go", `package codex
import _ "github.com/dominicnunez/codex-sdk-go/appserver/protocol"
func OkExport() {}
`)
	mustWrite("bad_fake_prod.go", `package main
import _ "github.com/kilingzhang/fake-agent-sdk-go/fakeagent"
`)
	mustWrite("good_fake_ui_test.go", `package main
import _ "github.com/kilingzhang/fake-agent-sdk-go/fakeagent"
`)

	viols, err := CheckRepo(Options{RootDir: root})
	if err != nil {
		t.Fatalf("CheckRepo: %v", err)
	}
	var gotBadProdSDK, gotBadTestSDK, gotBadFakeProd, gotRetiredFlag, gotRetiredBinary bool
	for _, v := range viols {
		switch {
		case v.File == "internal/agentsvc/bad_sdk.go" && v.Code == CodeLayer:
			gotBadProdSDK = true
		case v.File == "internal/agentsvc/bad_sdk_test.go" && v.Code == CodeLayer:
			gotBadTestSDK = true
		case v.File == "bad_fake_prod.go" && v.Code == CodeLayer:
			gotBadFakeProd = true
		case v.File == "internal/agentsvc/bad_sdk.go" && v.Code == CodeDriverBypass && v.Line == 5:
			gotRetiredFlag = true
		case v.File == "internal/agentsvc/bad_sdk.go" && v.Code == CodeDriverBypass && v.Line == 8:
			gotRetiredBinary = true
		case (v.File == "internal/agentsvc/codex/ok_sdk.go" || v.File == "good_fake_ui_test.go") && v.Code == CodeLayer:
			t.Fatalf("unexpected layer violation on allowlisted SDK file %s: %+v", v.File, v)
		}
	}
	if !gotBadProdSDK || !gotBadTestSDK || !gotBadFakeProd || !gotRetiredFlag || !gotRetiredBinary {
		t.Fatalf("missing expected SDK/bypass violations: prodSDK=%v testSDK=%v fakeProd=%v retired=%v retiredBinary=%v (all=%+v)",
			gotBadProdSDK, gotBadTestSDK, gotBadFakeProd, gotRetiredFlag, gotRetiredBinary, viols)
	}
}

func TestEnginePrefixedFilesInAgentsvcRootRejected(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel, src string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("go.mod", "module kong\n\ngo 1.24\n")
	badFiles := []string{
		"internal/agentsvc/antigravity_foo.go",
		"internal/agentsvc/antigravity_foo_test.go",
		"internal/agentsvc/codex_foo.go",
		"internal/agentsvc/claude_foo.go",
		"internal/agentsvc/acp_foo.go",
		"internal/agentsvc/pi_foo.go",
		"internal/agentsvc/fake_foo.go",
	}
	for _, rel := range badFiles {
		pkg := "agentsvc"
		if filepath.Ext(rel) == ".go" {
			mustWrite(rel, "package "+pkg+"\n")
		}
	}
	mustWrite("internal/agentsvc/antigravity/foo.go", "package antigravity\nfunc Foo() {}\n")
	mustWrite("internal/agentsvc/wire_trace_antigravity.go", "package agentsvc\nfunc wireHelper() {}\n")

	viols, err := CheckRepo(Options{RootDir: root})
	if err != nil {
		t.Fatalf("CheckRepo: %v", err)
	}
	got := make(map[string]bool)
	for _, v := range viols {
		if v.Code == CodeDriverBypass {
			got[v.File] = true
		}
	}
	for _, rel := range badFiles {
		if !got[rel] {
			t.Fatalf("expected %s violation for %s, all=%+v", CodeDriverBypass, rel, viols)
		}
	}
	if got["internal/agentsvc/antigravity/foo.go"] || got["internal/agentsvc/wire_trace_antigravity.go"] {
		t.Fatalf("unexpected violation on allowed paths: %+v", viols)
	}
}
