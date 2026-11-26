package archlint

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// RemediationWave assigns each violation code to a progressive cleanup wave
// ordered from lowest runtime risk (Wave 1: pure dead code) to structural splits (Wave 4).
func RemediationWave(code string) int {
	switch code {
	case CodeDead, CodeWrapper, CodeOrphanPkg, CodeDirective:
		return 1
	case CodeTestOnly, CodeSubproc, CodeTCC, CodeGlobalMap:
		return 2
	case CodeLayer, CodeNaming, CodeDriverBypass:
		return 3
	case CodeState, CodeParams, CodeSize:
		return 4
	default:
		return 4
	}
}

// FormatSummary renders a 4-wave burn-down progress board from the current Baseline.
func FormatSummary(b *Baseline) string {
	if b == nil {
		b = NewEmptyBaseline()
	}
	w1 := len(b.LegacyDeadSymbols) + len(b.LegacyWrapperFiles) + len(b.LegacyOrphanPkgs)
	w2 := len(b.LegacyTestOnlySymbols) + len(b.LegacySubprocCalls) + len(b.LegacyTCCUsages) + len(b.LegacyGlobalMaps)
	w3 := len(b.LegacyLayerEdges) + len(b.LegacyPatchFiles) + len(b.LegacyPatchSymbols)
	w4 := len(b.StructLimits) + len(b.FuncParamLimits) + len(b.FileLineLimits) + len(b.FuncLineLimits)
	total := w1 + w2 + w3 + w4

	var sb strings.Builder
	fmt.Fprintf(&sb, "=== Kong 历史架构债清零进度台账（剩余总项数: %d，目标: 0）===\n", total)
	fmt.Fprintf(&sb, "Wave 1 [零行为变更纯死代码]   小计 %4d  (dead_symbols=%d, wrapper_files=%d, orphan_pkgs=%d)\n",
		w1, len(b.LegacyDeadSymbols), len(b.LegacyWrapperFiles), len(b.LegacyOrphanPkgs))
	fmt.Fprintf(&sb, "Wave 2 [僵尸单测与运行时规范] 小计 %4d  (test_only=%d, ps_subproc=%d, tcc=%d, global_maps=%d)\n",
		w2, len(b.LegacyTestOnlySymbols), len(b.LegacySubprocCalls), len(b.LegacyTCCUsages), len(b.LegacyGlobalMaps))
	fmt.Fprintf(&sb, "Wave 3 [分层边界与领域重命名] 小计 %4d  (layer_edges=%d, patch_files=%d, patch_symbols=%d)\n",
		w3, len(b.LegacyLayerEdges), len(b.LegacyPatchFiles), len(b.LegacyPatchSymbols))
	fmt.Fprintf(&sb, "Wave 4 [巨型结构体与大文件拆解] 小计 %4d  (god_structs=%d, many_params=%d, big_files=%d, big_funcs=%d)\n",
		w4, len(b.StructLimits), len(b.FuncParamLimits), len(b.FileLineLimits), len(b.FuncLineLimits))
	return strings.TrimRight(sb.String(), "\n")
}

// BacklogQuery configures selection of the next actionable legacy debt items.
type BacklogQuery struct {
	RootDir    string
	Limit      int
	Wave       int      // 0 = all waves (ordered 1..4); 1..4 = specific wave only
	PkgFilters []string // optional package filter
	SkipDirty  bool     // skip files currently modified in `git status --porcelain`
}

// NextBacklogItems evaluates the repository without baseline exemptions and returns
// the next highest-priority legacy items ordered by Wave (1 -> 4), ready for cleanup.
func NextBacklogItems(q BacklogQuery) (selected []Violation, totalMatching int, err error) {
	all, err := CheckRepo(Options{
		RootDir:    q.RootDir,
		Baseline:   NewEmptyBaseline(),
		PkgFilters: q.PkgFilters,
	})
	if err != nil {
		return nil, 0, err
	}

	dirtySet := make(map[string]bool)
	if q.SkipDirty {
		dirtySet = gitDirtyFiles(q.RootDir)
	}

	var filtered []Violation
	for _, v := range all {
		if q.Wave > 0 && RemediationWave(v.Code) != q.Wave {
			continue
		}
		if q.SkipDirty && dirtySet[v.File] {
			continue
		}
		filtered = append(filtered, v)
	}

	sort.SliceStable(filtered, func(i, j int) bool {
		wi, wj := RemediationWave(filtered[i].Code), RemediationWave(filtered[j].Code)
		if wi != wj {
			return wi < wj
		}
		if filtered[i].Code != filtered[j].Code {
			return filtered[i].Code < filtered[j].Code
		}
		if filtered[i].File != filtered[j].File {
			return filtered[i].File < filtered[j].File
		}
		return filtered[i].Line < filtered[j].Line
	})

	totalMatching = len(filtered)
	limit := q.Limit
	if limit <= 0 || limit > len(filtered) {
		limit = len(filtered)
	}
	return filtered[:limit], totalMatching, nil
}

// CheckTouchedWave1And2 strips Wave 1 & Wave 2 legacy exemptions from files modified
// in git working tree ("Boy Scout rule": clean dead code / ps / TCC in files you touch).
func CheckTouchedWave1And2(rootDir string) ([]Violation, error) {
	dirty := gitDirtyFiles(rootDir)
	if len(dirty) == 0 {
		return nil, nil
	}
	all, err := CheckRepo(Options{
		RootDir:  rootDir,
		Baseline: NewEmptyBaseline(),
	})
	if err != nil {
		return nil, err
	}
	var out []Violation
	for _, v := range all {
		if !dirty[v.File] {
			continue
		}
		if RemediationWave(v.Code) <= 2 {
			out = append(out, v)
		}
	}
	return out, nil
}

func gitDirtyFiles(rootDir string) map[string]bool {
	out, err := exec.Command("git", "-C", rootDir, "status", "--porcelain").Output()
	if err != nil {
		return nil
	}
	dirty := make(map[string]bool)
	for _, line := range strings.Split(string(out), "\n") {
		if len(line) < 4 {
			continue
		}
		pathPart := strings.TrimSpace(line[3:])
		if idx := strings.Index(pathPart, " -> "); idx >= 0 {
			pathPart = strings.TrimSpace(pathPart[idx+4:])
		}
		pathPart = strings.Trim(pathPart, `"`)
		if pathPart != "" {
			dirty[filepath.ToSlash(filepath.Clean(pathPart))] = true
		}
	}
	return dirty
}
