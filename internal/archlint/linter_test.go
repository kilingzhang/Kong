package archlint

import (
	"fmt"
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
	_ = kongd.Dispatch("demo.used_rpc", "turn.failed")
}
`,
		"internal/kongd/client_demo.go": `package kongd

func CallInternal() string { return "demo.client_used_rpc" }
`,
		"internal/kongd/demo_methods.go": `package kongd

func Dispatch(method, evType string) string {
	switch evType {
	case "turn.failed":
		return "event"
	}
	switch method {
	case "demo.used_rpc":
		return "ok"
	case "demo.client_used_rpc":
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
		"oversized_test.go": "package main\n" + strings.Repeat("// filler\n", 1505),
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
	if len(rep.LargeTestFiles) != 1 || rep.LargeTestFiles[0].File != "oversized_test.go" {
		t.Fatalf("expected oversized test file hotspot, got %+v", rep.LargeTestFiles)
	}
	rendered := FormatGCReport(rep)
	if !strings.Contains(rendered, "demo.orphan_rpc") || !strings.Contains(rendered, "2026-11-27-demo.md") || !strings.Contains(rendered, "Oversized Test Files (>1500 lines)") {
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

func TestYShapedLayeringAndBranchIsolation(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			name: "unclassified package blocked",
			files: map[string]string{
				"go.mod":                         "module kong\n\ngo 1.24\n",
				"internal/unregistered/hello.go": "package unregistered\n\nconst Val = 1\n",
			},
			want: "未归层包",
		},
		{
			name: "L0 unauthorized lateral import blocked",
			files: map[string]string{
				"go.mod": "module kong\n\ngo 1.24\n",
				"internal/redact/leak.go": `package redact

import "kong/internal/cosmos"

var _ = cosmos.Version
`,
				"internal/cosmos/x.go": "package cosmos\n\nconst Version = 1\n",
			},
			want: "L0 基础原语同层隔离",
		},
		{
			name: "L2 sibling driver cross-import blocked",
			files: map[string]string{
				"go.mod": "module kong\n\ngo 1.24\n",
				"internal/agentsvc/claude/drv.go": `package claude

import "kong/internal/agentsvc/codex"

var _ = codex.ID
`,
				"internal/agentsvc/codex/drv.go": "package codex\n\nconst ID = 1\n",
			},
			want: "L2 引擎驱动隔离违规",
		},
		{
			name: "L3-Client importing mygo/ui blocked",
			files: map[string]string{
				"go.mod": "module kong\n\ngo 1.24\n",
				"internal/client/gateway/bad_ui.go": `package gateway

import _ "github.com/egoist/mygo/ui"
`,
			},
			want: "禁止导入 UI 渲染包",
		},
		{
			name: "L3-Client importing internal/kongdb blocked",
			files: map[string]string{
				"go.mod": "module kong\n\ngo 1.24\n",
				"internal/client/gateway/bad_db.go": `package gateway

import "kong/internal/kongdb"

var _ = kongdb.Version
`,
				"internal/kongdb/db.go": "package kongdb\n\nconst Version = 1\n",
			},
			want: "禁止导入服务端数据库包 internal/kongdb",
		},
		{
			name: "cmd/kong importing L3-Client blocked",
			files: map[string]string{
				"go.mod": "module kong\n\ngo 1.24\n",
				"cmd/kong/bad.go": `package main

import "kong/internal/client/gateway"

func main() { _ = gateway.LocalServerID }
`,
				"internal/client/gateway/gw.go": "package gateway\n\nconst LocalServerID = \"local\"\n",
			},
			want: "防止污染 KongServerDomainSHA256",
		},
		{
			name: "internal/kongd importing L3-Client blocked",
			files: map[string]string{
				"go.mod": "module kong\n\ngo 1.24\n",
				"internal/kongd/bad.go": `package kongd

import "kong/internal/client/gateway"

var _ = gateway.LocalServerID
`,
				"internal/client/gateway/gw.go": "package gateway\n\nconst LocalServerID = \"local\"\n",
			},
			want: "服务端/客户端分支隔离违规",
		},
		{
			name: "root main skipping into kongdb or driver blocked",
			files: map[string]string{
				"go.mod": "module kong\n\ngo 1.24\n",
				"main.go": `package main

import (
	"kong/internal/agentsvc/claude"
	"kong/internal/kongdb"
)

func main() {
	_ = kongdb.Version
	_ = claude.ID
}
`,
				"internal/kongdb/db.go":         "package kongdb\n\nconst Version = 1\n",
				"internal/agentsvc/claude/d.go": "package claude\n\nconst ID = 1\n",
			},
			want: "L4 UI 入口（main）",
		},
		{
			name: "L3-Server importing L0 uiOnly workbench blocked",
			files: map[string]string{
				"go.mod": "module kong\n\ngo 1.24\n",
				"internal/kongd/bad_ui_prim.go": `package kongd

import "kong/internal/workbench"

var _ = workbench.ComposerStyle{}
`,
				"internal/workbench/w.go": "package workbench\n\ntype ComposerStyle struct{}\n",
			},
			want: "UI 原语隔离违规",
		},
		{
			name: "L1-Wire importing L1 agentsvc or creation blocked",
			files: map[string]string{
				"go.mod": "module kong\n\ngo 1.24\n",
				"internal/kongrpc/bad_domain.go": `package kongrpc

import (
	"kong/internal/agentsvc"
	"kong/internal/creation"
)

var _ = agentsvc.ID
var _ = creation.ID
`,
				"internal/agentsvc/a.go": "package agentsvc\n\nconst ID = 1\n",
				"internal/creation/c.go": "package creation\n\nconst ID = 1\n",
			},
			want: "L1-Wire 协议",
		},
		{
			name: "L3-Client importing L1 agentsvc blocked",
			files: map[string]string{
				"go.mod": "module kong\n\ngo 1.24\n",
				"internal/client/agentchat/bad.go": `package agentchat

import "kong/internal/agentsvc"

var _ = agentsvc.ID
`,
				"internal/agentsvc/a.go": "package agentsvc\n\nconst ID = 1\n",
			},
			want: "L3-Client 分支隔离违规",
		},
		{
			name: "root main importing L1 agentsvc, creation, or archlint blocked",
			files: map[string]string{
				"go.mod": "module kong\n\ngo 1.24\n",
				"main.go": `package main

import (
	"kong/internal/agentsvc"
	"kong/internal/archlint"
	"kong/internal/creation"
)

func main() {
	_ = agentsvc.ID
	_ = archlint.ID
	_ = creation.ID
}
`,
				"internal/agentsvc/a.go": "package agentsvc\n\nconst ID = 1\n",
				"internal/archlint/x.go": "package archlint\n\nconst ID = 1\n",
				"internal/creation/c.go": "package creation\n\nconst ID = 1\n",
			},
			want: "L4 UI 入口（main）",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			writeFiles(t, tmp, tc.files)
			vs, err := CheckRepo(Options{RootDir: tmp})
			if err != nil {
				t.Fatalf("CheckRepo: %v", err)
			}
			for _, v := range vs {
				if v.Code == CodeLayer && strings.Contains(v.Summary, tc.want) {
					return
				}
			}
			t.Fatalf("expected ARCH-LAYER summary containing %q, got:\n%s", tc.want, FormatViolations(vs))
		})
	}
}

func TestTearModelBridgeMayImportClientPackages(t *testing.T) {
	tmp := t.TempDir()
	writeFiles(t, tmp, map[string]string{
		"go.mod":                        "module kong\n\ngo 1.24\n",
		"internal/clientcache/cache.go": "package clientcache\n\nconst Name = 1\n",
		"tear/bridge/main.go": `package main

import "kong/internal/clientcache"

func main() {
	_ = clientcache.Name
}
`,
	})
	vs, err := CheckRepo(Options{RootDir: tmp})
	if err != nil {
		t.Fatalf("CheckRepo: %v", err)
	}
	for _, v := range vs {
		if v.Code == CodeLayer && strings.Contains(v.Summary, "tear/bridge") {
			t.Fatalf("tear model bridge layer violation: %s", FormatViolations(vs))
		}
	}
}

func TestTearModelBridgeMayImportUIPackages(t *testing.T) {
	tmp := t.TempDir()
	writeFiles(t, tmp, map[string]string{
		"go.mod":                         "module kong\n\ngo 1.24\n",
		"internal/ui/kit/kit.go":         "package kit\n\nconst Name = 1\n",
		"internal/ui/chat/gitpanel/c.go": "package gitpanel\n\nconst Name = 2\n",
		"tear/bridge/main.go": `package main

import (
	"kong/internal/ui/chat/gitpanel"
	"kong/internal/ui/kit"
	"github.com/egoist/mygo/ui"
)

func main() {
	_ = kit.Name
	_ = gitpanel.Name
	_ = ui.Context{}
}
`,
	})
	vs, err := CheckRepo(Options{RootDir: tmp})
	if err != nil {
		t.Fatalf("CheckRepo: %v", err)
	}
	for _, v := range vs {
		if v.Code == CodeLayer && strings.Contains(v.Summary, "tear/bridge") {
			t.Fatalf("tear model bridge layer violation: %s", FormatViolations(vs))
		}
	}
}

func TestStage03TestFileAndLoopSubprocessChecks(t *testing.T) {
	t.Run("same-package internal test layering blocked while external test allowed", func(t *testing.T) {
		tmp := t.TempDir()
		writeFiles(t, tmp, map[string]string{
			"go.mod":                        "module kong\n\ngo 1.24\n",
			"internal/client/gateway/gw.go": "package gateway\n\nconst Ok = 1\n",
			"internal/kongd/srv.go":         "package kongd\n\nconst Server = 1\n",
			"internal/client/gateway/bad_test.go": `package gateway

import "kong/internal/kongd"

var _ = kongd.Server
`,
			"internal/client/gateway/good_ext_test.go": `package gateway_test

import "kong/internal/kongd"

var _ = kongd.Server
`,
		})
		vs, err := CheckRepo(Options{RootDir: tmp, PkgFilters: []string{"internal/client/gateway"}})
		if err != nil {
			t.Fatalf("CheckRepo: %v", err)
		}
		var badHit, goodHit bool
		for _, v := range vs {
			if v.File == "internal/client/gateway/bad_test.go" && v.Code == CodeLayer {
				badHit = true
			}
			if v.File == "internal/client/gateway/good_ext_test.go" && v.Code == CodeLayer {
				goodHit = true
			}
		}
		if !badHit || goodHit {
			t.Fatalf("unexpected test layering violations: badHit=%v goodHit=%v\n%s", badHit, goodHit, FormatViolations(vs))
		}
	})

	t.Run("test files enforce ARCH-SUBPROC ARCH-TCC and ARCH-GLOBAL-MAP", func(t *testing.T) {
		tmp := t.TempDir()
		writeFiles(t, tmp, map[string]string{
			"go.mod": "module kong\n\ngo 1.24\n",
			"internal/redact/r_test.go": `package redact

import (
	"os/exec"
	"testing"
)

var globalScratch = make(map[string]int)

func TestBad(t *testing.T) {
	_ = globalScratch
	_ = exec.Command("ps", "-ef")
	_ = "x-apple.systempreferences:com.apple.preference.security"
}
`,
		})
		vs, err := CheckRepo(Options{RootDir: tmp, PkgFilters: []string{"internal/redact"}})
		if err != nil {
			t.Fatalf("CheckRepo: %v", err)
		}
		seen := map[string]bool{}
		for _, v := range vs {
			seen[v.Code] = true
		}
		for _, want := range []string{CodeGlobalMap, CodeSubproc, CodeTCC} {
			if !seen[want] {
				t.Fatalf("expected %s violation on test file, got:\n%s", want, FormatViolations(vs))
			}
		}
	})

	t.Run("non-test exec.Command inside loops flagged unless allowed", func(t *testing.T) {
		tmp := t.TempDir()
		writeFiles(t, tmp, map[string]string{
			"go.mod": "module kong\n\ngo 1.24\n",
			"internal/redact/loop.go": `package redact

import (
	"context"
	"os/exec"
)

func badLoops(items []string) {
	for _, it := range items {
		_ = exec.Command("git", "status", it)
	}
	for i := 0; i < len(items); i++ {
		_ = exec.CommandContext(context.Background(), "git", "rev-parse", items[i])
	}
}

func okLoops(items []string) {
	_ = exec.Command("git", "status")
	for _, it := range items {
		//archlint:allow ARCH-SUBPROC bounded test fixture
		_ = exec.Command("git", "show", it)
	}
}
`,
		})
		vs, err := CheckRepo(Options{RootDir: tmp, PkgFilters: []string{"internal/redact"}})
		if err != nil {
			t.Fatalf("CheckRepo: %v", err)
		}
		count := 0
		for _, v := range vs {
			if v.Code == CodeSubproc && strings.Contains(v.Summary, "循环内") {
				count++
			}
		}
		if count != 2 {
			t.Fatalf("expected 2 loop ARCH-SUBPROC violations, got %d:\n%s", count, FormatViolations(vs))
		}
	})
}

func TestProgramsStartThroughChildproc(t *testing.T) {
	const source = `package %s

import (
	"context"
	"os/exec"
)

func Start(ctx context.Context) { _ = exec.CommandContext(ctx, "git", "status").Run() }
`
	tmp := t.TempDir()
	writeFiles(t, tmp, map[string]string{
		"go.mod":                          "module kong\n\ngo 1.24\n",
		"internal/redact/redact.go":       fmt.Sprintf(source, "redact"),
		"internal/redact/redact_test.go":  fmt.Sprintf(source, "redact"),
		"internal/childproc/childproc.go": fmt.Sprintf(source, "childproc"),
	})
	vs, err := CheckRepo(Options{RootDir: tmp})
	if err != nil {
		t.Fatalf("CheckRepo: %v", err)
	}
	var at []string
	for _, v := range vs {
		if v.Code == CodeSubproc {
			at = append(at, v.File)
		}
	}
	if len(at) != 1 || at[0] != "internal/redact/redact.go" {
		t.Fatalf("reported %v:\n%s", at, FormatViolations(vs))
	}
}

func TestUIFeatureSiblingAndBackendIsolation(t *testing.T) {
	tmp := t.TempDir()
	writeFiles(t, tmp, map[string]string{
		"go.mod": "module kong\n\ngo 1.24\n",
		"resources/ui/assets.go": `package uiresources

const Tag = "ui"
`,
		"internal/kongproto/types.go": `package kongproto

const Name = "proto"
`,
		"internal/ui/kit/tokens.go": `package kit

import (
	"kong/internal/kongproto"
	uiresources "kong/resources/ui"
)

func ThemeName() string { return kongproto.Name + uiresources.Tag }
`,
		"internal/kongrpc/client.go": `package kongrpc

const ClientTag = "rpc"
`,
		"internal/client/gateway/client.go": `package gateway

import "kong/internal/kongrpc"

func Tag() string { return kongrpc.ClientTag }
`,
		"internal/agentsvc/svc.go": `package agentsvc

const SvcTag = "agent"
`,
		"internal/kongd/server.go": `package kongd

const DaemonTag = "daemon"
`,
		"internal/ui/explorer/explorer.go": `package explorer

import "kong/internal/ui/kit"

func View() string { return kit.ThemeName() }
`,
		"internal/ui/remotedesktop/rd.go": `package remotedesktop

import (
	"kong/internal/agentsvc"
	"kong/internal/client/gateway"
	"kong/internal/kongd"
	"kong/internal/kongrpc"
	"kong/internal/ui/explorer"
	"kong/internal/ui/kit"
)

func Render() string {
	return kit.ThemeName() + gateway.Tag() + kongrpc.ClientTag + explorer.View() + agentsvc.SvcTag + kongd.DaemonTag
}
`,
	})
	vs, err := CheckRepo(Options{RootDir: tmp, PkgFilters: []string{"internal/ui/remotedesktop", "internal/ui/explorer", "internal/ui/kit", "resources/ui"}})
	if err != nil {
		t.Fatalf("CheckRepo: %v", err)
	}
	var layerMsgs []string
	for _, v := range vs {
		if v.Code != CodeLayer {
			t.Fatalf("unexpected violation code %s: %s", v.Code, v.Summary)
		}
		layerMsgs = append(layerMsgs, v.Summary)
	}
	if len(layerMsgs) != 3 {
		t.Fatalf("expected 3 ARCH-LAYER violations (explorer sibling, agentsvc L1, kongd), got %d:\n%s", len(layerMsgs), FormatViolations(vs))
	}
}
