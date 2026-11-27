// Active spec: docs/specs/architecture-harness.md
package archlint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
}

func hasViolationCode(vs []Violation, code string) *Violation {
	for i := range vs {
		if vs[i].Code == code {
			return &vs[i]
		}
	}
	return nil
}

func TestCheckRepoCatchesViolationsWithRemediation(t *testing.T) {
	tmp := t.TempDir()
	writeFiles(t, tmp, map[string]string{
		"main.go": `package main

import (
	"os/exec"
	"kong/internal/kongproto"
	"kong/internal/unusedpkg"
)

var leakedPanes = map[string]int{}

type viewState struct {
	b1, b2, b3, b4, b5, b6, b7 bool
}

func main() {
	_ = kongproto.Version
	_ = unusedpkg.Val
	runTurnM2(1, 2, 3, 4, 5, 6, 7, 8)
}

func runTurnM2(a, b, c, d, e, f, g, h int) {
	_ = exec.Command("ps", "-ax")
	_ = "x-apple.systempreferences:com.apple.preference.security"
}

func deadHelper() int { return 42 }

func zombieHelper() int { return 7 }
`,
		"agent_turn_ui_fixes_test.go": `package main

import "testing"

func TestZombie(t *testing.T) {
	_ = zombieHelper()
}
`,
		"wrapper_alias.go": `package main

import "kong/internal/kongproto"

type A = kongproto.Msg
type B = kongproto.Err
func ForwardVersion() string { return kongproto.GetVersion() }
`,
		"internal/kongproto/proto.go": `package kongproto

import "kong/internal/kongd"

const Version = "1"
type Msg struct{}
type Err struct{}
func GetVersion() string { return kongd.Name }
`,
		"internal/kongd/server.go": `package kongd

const Name = "kongd"
`,
		"internal/unusedpkg/unused.go": `package unusedpkg

const Val = 1
`,
		"internal/deadpkg/dead.go": `package deadpkg

const Orphan = 1
`,
	})

	vs, err := CheckRepo(Options{RootDir: tmp})
	if err != nil {
		t.Fatalf("CheckRepo error: %v", err)
	}

	expectedCodes := []string{
		CodeLayer,
		CodeNaming,
		CodeWrapper,
		CodeState,
		CodeGlobalMap,
		CodeParams,
		CodeSubproc,
		CodeTCC,
		CodeDead,
		CodeTestOnly,
		CodeOrphanPkg,
	}
	for _, code := range expectedCodes {
		v := hasViolationCode(vs, code)
		if v == nil {
			t.Errorf("expected violation code %s, got violations:\n%s", code, FormatViolations(vs))
			continue
		}
		rendered := v.Format()
		if !strings.Contains(rendered, "规则:") || !strings.Contains(rendered, "修复指令:") {
			t.Errorf("violation %s missing 3-part remediation fields:\n%s", code, rendered)
		}
	}
}

func TestStructuralDirectivesCannotBypassInvariants(t *testing.T) {
	tmp := t.TempDir()
	var longBody strings.Builder
	longBody.WriteString("//archlint:allow ARCH-SIZE pretend big func is fine\n")
	longBody.WriteString("func tooLongFunc() {\n")
	for i := 0; i < 185; i++ {
		longBody.WriteString("\t_ = 1\n")
	}
	longBody.WriteString("}\n")

	writeFiles(t, tmp, map[string]string{
		"go.mod": "module kong\n\ngo 1.24\n",
		"main.go": `package main

import "kong/internal/kongproto"

//archlint:allow ARCH-GLOBAL-MAP bounded valid handle map
var validMap = map[string]int{}

//archlint:keep valid chaos hook
func keptHook() {}

func main() {
	_ = kongproto.Version
	_ = validMap
	var _ A
	var _ B
	_ = Forward()
	manyParams(1, 2, 3, 4, 5, 6, 7, 8)
	tooLongFunc()
}

//archlint:allow ARCH-PARAMS pretend too many args are fine
func manyParams(a, b, c, d, e, f, g, h int) {}

` + longBody.String(),
		//archlint:allow ARCH-NAMING pretend patch file is ok
		"agent_m2.go": "//archlint:allow ARCH-NAMING pretend patch file is ok\npackage main\n\nfunc init() {}\n",
		"wrapper.go": `//archlint:allow ARCH-WRAPPER pretend alias wrapper is ok
package main

import "kong/internal/kongproto"

type A = kongproto.Msg
type B = kongproto.Err
func Forward() string { return kongproto.GetVersion() }
`,
		"internal/kongproto/proto.go": `package kongproto

//archlint:allow ARCH-LAYER pretend reverse dep is ok
import "kong/internal/kongd"

const Version = "1"
type Msg struct{}
type Err struct{}
func GetVersion() string { return kongd.Name }
`,
		"internal/kongd/server.go": `package kongd

const Name = "kongd"
`,
	})

	vs, err := CheckRepo(Options{RootDir: tmp})
	if err != nil {
		t.Fatalf("CheckRepo: %v", err)
	}

	directiveCount := 0
	for _, v := range vs {
		if v.Code == CodeDirective {
			directiveCount++
		}
		if v.Code == CodeGlobalMap || v.Code == CodeDead {
			t.Fatalf("unexpected violation for validly exempted item: %+v", v)
		}
	}
	if directiveCount < 5 {
		t.Fatalf("expected >=5 ARCH-DIRECTIVE violations for structural bypass attempts, got %d:\n%s",
			directiveCount, FormatViolations(vs))
	}
	for _, want := range []string{CodeSize, CodeParams, CodeNaming, CodeWrapper, CodeLayer} {
		if hasViolationCode(vs, want) == nil {
			t.Fatalf("expected structural violation %s to remain enforced despite //archlint:allow, got:\n%s",
				want, FormatViolations(vs))
		}
	}
}

func TestDirectivesRequireExplicitReason(t *testing.T) {
	tmp := t.TempDir()
	writeFiles(t, tmp, map[string]string{
		"main.go": `package main

func main() {}

//archlint:keep
func bareKeep() {}
`,
	})
	vs, err := CheckRepo(Options{RootDir: tmp})
	if err != nil {
		t.Fatal(err)
	}
	if hasViolationCode(vs, CodeDirective) == nil {
		t.Fatalf("expected ARCH-DIRECTIVE for reasonless //archlint:keep, got:\n%s", FormatViolations(vs))
	}

	writeFiles(t, tmp, map[string]string{
		"main.go": `package main

func main() {}

//archlint:keep chaos fault-injection hook invoked by external e2e harness
func validKeep() {}
`,
	})
	vs, err = CheckRepo(Options{RootDir: tmp})
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 0 {
		t.Fatalf("expected 0 violations with reasoned //archlint:keep, got:\n%s", FormatViolations(vs))
	}
}

func TestBuildGCReportFindsUnreferencedRPCNearCapsAndDatedSpecs(t *testing.T) {
	tmp := t.TempDir()
	writeFiles(t, tmp, map[string]string{
		"go.mod": "module kong\n\ngo 1.24\n",
		"main.go": `package main

import "kong/internal/kongd"

type nearCap struct {
	b1, b2, b3, b4, b5 bool
}

func main() {
	var nc nearCap
	_ = nc
	_ = kongd.Dispatch("demo.used_rpc")
}
`,
		"internal/kongd/demo_methods.go": `package kongd

func Dispatch(method string) string {
	switch method {
	case "demo.used_rpc":
		return "ok"
	case "demo.orphan_rpc":
		return "unused"
	default:
		return ""
	}
}
`,
		"docs/specs/2026-11-27-demo.md": `# Demo Proposal
- **Status**: In Progress
`,
	})

	rep, err := BuildGCReport(tmp)
	if err != nil {
		t.Fatalf("BuildGCReport: %v", err)
	}
	if len(rep.UnreferencedRPCs) != 1 || rep.UnreferencedRPCs[0].Method != "demo.orphan_rpc" {
		t.Fatalf("expected demo.orphan_rpc unreferenced RPC, got %+v", rep.UnreferencedRPCs)
	}
	if len(rep.NearCapStructs) != 1 || !strings.Contains(rep.NearCapStructs[0].Target, "nearCap") {
		t.Fatalf("expected nearCap struct hotspot, got %+v", rep.NearCapStructs)
	}
	if len(rep.InFlightDatedSpecs) != 1 || rep.InFlightDatedSpecs[0] != "docs/specs/2026-11-27-demo.md" {
		t.Fatalf("expected in-flight dated spec, got %+v", rep.InFlightDatedSpecs)
	}
	rendered := FormatGCReport(rep)
	if !strings.Contains(rendered, "demo.orphan_rpc") || !strings.Contains(rendered, "2026-11-27-demo.md") {
		t.Fatalf("unexpected rendered GC report:\n%s", rendered)
	}
}

func TestPruneDeadSymbolsCascadesAndCleansImports(t *testing.T) {
	tmp := t.TempDir()
	writeFiles(t, tmp, map[string]string{
		"main.go": `package main

import (
	"fmt"
	"strings"
)

func main() {
	fmt.Println("alive")
}

func outerDead() string {
	return innerDead()
}

func innerDead() string {
	return strings.TrimSpace(" dead ")
}
`,
	})
	res, err := PruneDeadSymbols(tmp, nil, false)
	if err != nil {
		t.Fatalf("PruneDeadSymbols: %v", err)
	}
	if res.RemovedSymbols != 2 || res.Passes < 2 {
		t.Fatalf("expected 2 cascading symbols removed across >=2 passes, got %+v", res)
	}
	after, err := os.ReadFile(filepath.Join(tmp, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(after), "strings") || strings.Contains(string(after), "innerDead") {
		t.Fatalf("expected unused import strings and dead funcs removed, got:\n%s", string(after))
	}
}
