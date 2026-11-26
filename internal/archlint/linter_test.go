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

	vs, err := CheckRepo(Options{RootDir: tmp, Baseline: NewEmptyBaseline()})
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

func TestBaselineRatchetFreezesLegacyAndBlocksWorsening(t *testing.T) {
	tmp := t.TempDir()
	writeFiles(t, tmp, map[string]string{
		"main.go": `package main

type legacyPane struct {
	b1, b2, b3, b4, b5, b6, b7, b8 bool
}

func main() {
	var p legacyPane
	_ = p
}
`,
		"agent_batch1_ui.go": `package main

func init() {}
`,
	})

	snap, err := ScanSnapshot(tmp)
	if err != nil {
		t.Fatalf("ScanSnapshot: %v", err)
	}

	// Frozen legacy code passes cleanly under its snapshot baseline.
	vs, err := CheckRepo(Options{RootDir: tmp, Baseline: snap})
	if err != nil {
		t.Fatalf("CheckRepo with baseline: %v", err)
	}
	if len(vs) != 0 {
		t.Fatalf("expected 0 violations under frozen snapshot, got:\n%s", FormatViolations(vs))
	}

	// Adding a 9th bool to legacyPane trips ARCH-STATE immediately.
	writeFiles(t, tmp, map[string]string{
		"main.go": `package main

type legacyPane struct {
	b1, b2, b3, b4, b5, b6, b7, b8, b9 bool
}

func main() {
	var p legacyPane
	_ = p
}
`,
	})
	vs, err = CheckRepo(Options{RootDir: tmp, Baseline: snap})
	if err != nil {
		t.Fatalf("CheckRepo after worsening: %v", err)
	}
	if hasViolationCode(vs, CodeState) == nil {
		t.Fatalf("expected ARCH-STATE when adding 9th bool to legacyPane, got: %v", vs)
	}

	// TightenBaseline refuses to raise legacyPane's bool cap from 8 to 9.
	worsenedSnap, err := ScanSnapshot(tmp)
	if err != nil {
		t.Fatalf("ScanSnapshot worsened: %v", err)
	}
	tightened, _ := TightenBaseline(snap, worsenedSnap)
	if got := tightened.StructLimits[".:legacyPane"].Bools; got != 8 {
		t.Fatalf("TightenBaseline must not increase bool limit: got %d, want 8", got)
	}

	// Deleting agent_batch1_ui.go and reducing bools to 5 removes both from tightened baseline.
	if err := os.Remove(filepath.Join(tmp, "agent_batch1_ui.go")); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, tmp, map[string]string{
		"main.go": `package main

type legacyPane struct {
	b1, b2, b3, b4, b5 bool
}

func main() {
	var p legacyPane
	_ = p
}
`,
	})
	cleanedSnap, err := ScanSnapshot(tmp)
	if err != nil {
		t.Fatal(err)
	}
	tightened, changes := TightenBaseline(snap, cleanedSnap)
	if changes == 0 {
		t.Fatalf("expected positive ratchet change count when cleaning debt")
	}
	if len(tightened.LegacyPatchFiles) != 0 {
		t.Fatalf("expected LegacyPatchFiles to be empty after deleting file, got %v", tightened.LegacyPatchFiles)
	}
	if _, exists := tightened.StructLimits[".:legacyPane"]; exists {
		t.Fatalf("expected legacyPane to drop out of StructLimits once <= %d bools", DefaultMaxStructBools)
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
	vs, err := CheckRepo(Options{RootDir: tmp, Baseline: NewEmptyBaseline()})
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
	vs, err = CheckRepo(Options{RootDir: tmp, Baseline: NewEmptyBaseline()})
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 0 {
		t.Fatalf("expected 0 violations with reasoned //archlint:keep, got:\n%s", FormatViolations(vs))
	}
}

func TestNextBacklogItemsOrdersByCleanupWave(t *testing.T) {
	tmp := t.TempDir()
	writeFiles(t, tmp, map[string]string{
		"main.go": `package main

import "os/exec"

type bloated struct {
	b1, b2, b3, b4, b5, b6, b7 bool
}

func main() {
	var x bloated
	_ = x
	runPs()
}

func runPs() {
	_ = exec.Command("ps", "-ax")
}

func unusedLeaf() {}
`,
		"agent_m2.go": `package main

func init() {}
`,
	})

	snap, err := ScanSnapshot(tmp)
	if err != nil {
		t.Fatal(err)
	}
	summary := FormatSummary(snap)
	if !strings.Contains(summary, "Wave 1") || !strings.Contains(summary, "Wave 4") {
		t.Fatalf("unexpected summary format:\n%s", summary)
	}

	items, total, err := NextBacklogItems(BacklogQuery{RootDir: tmp, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if total < 4 || len(items) < 4 {
		t.Fatalf("expected >=4 backlog items across waves, got total=%d items=%v", total, items)
	}
	for i := 1; i < len(items); i++ {
		wPrev := RemediationWave(items[i-1].Code)
		wCur := RemediationWave(items[i].Code)
		if wCur < wPrev {
			t.Fatalf("backlog items not ordered by wave: item[%d]=%s(w%d) before item[%d]=%s(w%d)",
				i-1, items[i-1].Code, wPrev, i, items[i].Code, wCur)
		}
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
