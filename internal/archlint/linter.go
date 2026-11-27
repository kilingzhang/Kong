package archlint

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
	skipDirNames = map[string]bool{
		".git":         true,
		"build":        true,
		".build":       true,
		"third_party":  true,
		"node_modules": true,
		".mygo":        true,
		"DerivedData":  true,
		".agents":      true,
		".ryugi":       true,
		".claude":      true,
		".cursor":      true,
		"vendor":       true,
		"app-study":    true,
		"design":       true,
		"docs":         true,
		"locales":      true,
		"resources":    true,
	}

	patchFileRe = regexp.MustCompile(`(?i)(batch\d+|(?:^|_)m[1-9](?:_|\.go$)|phase\d+|^group\d+_|_fix(es)?_test\.go$|_v[2-9](?:_test)?\.go$|workaround|(?:^|_)(?:legacy|compat|shim|deprecated)(?:_|\.go$))`)
	patchSymRe  = regexp.MustCompile(`(?:M[1-9]$|M[1-9][A-Z_]|^batch\d+|Batch\d+|^group\d+|Group\d+|Phase\d+|V[2-9]$|Compat$|Shim$|Workaround$)`)
	twinSufRe   = regexp.MustCompile(`^(.*)(V[2-9]|M[1-9]|Legacy|Old|Compat|Shim)$`)

	generatedCommentRe = regexp.MustCompile(`^// Code generated .* DO NOT EDIT\.$`)
	osFileSuffixes     = []string{
		"_darwin.go", "_linux.go", "_windows.go", "_ios.go", "_android.go",
		"_unix.go", "_other.go", "_stub.go", "_cgo.go", "_nocgo.go", "_e2e.go",
	}

	tccSymbols = map[string]bool{
		"AXIsProcessTrusted":             true,
		"AXIsProcessTrustedWithOptions":  true,
		"CGRequestScreenCaptureAccess":   true,
		"CGPreflightScreenCaptureAccess": true,
	}

	driverBypassSymbols = map[string]bool{
		"UsesSharedServiceProcess":                     true,
		"UsesSharedAntigravityRuntime":                 true,
		"isSharedCodexDriver":                          true,
		"isSharedAntigravityDriver":                    true,
		"persistedAntigravitySessionData":              true,
		"persistedClaudeSessionData":                   true,
		"persistedACPSessionData":                      true,
		"shouldHydrateExternalAntigravityTranscript":   true,
		"dedupeAntigravityTranscriptShadowTurns":       true,
		"trimTrailingClaudeNativeTurnsMatchingUserItems": true,
	}

	legacyProviderRPCPrefixes = []string{
		"codex.status",
		"codex.binary.",
		"antigravity.",
		"claude.",
		"cli.runtime.",
	}

	legacyProviderEvents = map[string]bool{
		"codex_status_changed":       true,
		"antigravity_status_changed": true,
		"claude_status_changed":      true,
		"codex_binary_changed":       true,
		"antigravity_binary_changed": true,
		"external_cli_changed":       true,
	}
)

// Package layer tiers enforce strict unidirectional dependencies:
// Tier 0 (Protocol / Leaf) -> Tier 1 (Shared Infra & Kernels) -> Tier 2 (Domain Services) -> Tier 3 (Daemon kongd) -> Tier 4 (Host / CLI / Client Bridges) -> Tier 5 (Root UI).
func packageTier(pkgRel string) (tier int, tierName string, known bool) {
	switch {
	case pkgRel == ".":
		return 5, "Tier-5 Root UI (main)", true
	case pkgRel == "internal/kongproto":
		return 0, "Tier-0 Wire Protocol (kongproto)", true
	case pkgRel == "internal/redact" ||
		pkgRel == "internal/promptref" ||
		pkgRel == "internal/citation" ||
		pkgRel == "internal/previewfmt" ||
		pkgRel == "internal/configmeta" ||
		pkgRel == "internal/fdlimit" ||
		pkgRel == "internal/labelmotion" ||
		pkgRel == "internal/cosmos" ||
		pkgRel == "internal/pixelart" ||
		pkgRel == "internal/imageeditor" ||
		pkgRel == "internal/archlint":
		return 0, "Tier-0 Leaf Utility", true
	case pkgRel == "internal/kongdb" ||
		pkgRel == "internal/resourcediag" ||
		pkgRel == "internal/binmgr" ||
		pkgRel == "internal/creation" || strings.HasPrefix(pkgRel, "internal/creation/") ||
		pkgRel == "internal/applecloud" ||
		pkgRel == "internal/irohp2p" ||
		pkgRel == "internal/translate" ||
		pkgRel == "internal/customizations" ||
		pkgRel == "internal/mobilekeepalive" ||
		pkgRel == "internal/liveactivity" ||
		pkgRel == "internal/mobilevoice":
		return 1, "Tier-1 Shared Infrastructure", true
	case pkgRel == "internal/agentsvc" || strings.HasPrefix(pkgRel, "internal/agentsvc/") ||
		pkgRel == "internal/devicesvc" || strings.HasPrefix(pkgRel, "internal/devicesvc/") ||
		pkgRel == "internal/termsvc" || strings.HasPrefix(pkgRel, "internal/termsvc/") ||
		pkgRel == "internal/usagesvc" || strings.HasPrefix(pkgRel, "internal/usagesvc/") ||
		pkgRel == "internal/remotehost" || strings.HasPrefix(pkgRel, "internal/remotehost/") ||
		pkgRel == "internal/workbench" || strings.HasPrefix(pkgRel, "internal/workbench/"):
		return 2, "Tier-2 Domain Service", true
	case pkgRel == "internal/kongd" || strings.HasPrefix(pkgRel, "internal/kongd/"):
		return 3, "Tier-3 Daemon Server (kongd)", true
	case pkgRel == "internal/servercli" || strings.HasPrefix(pkgRel, "internal/servercli/") ||
		pkgRel == "internal/agentinspect" || strings.HasPrefix(pkgRel, "internal/agentinspect/") ||
		pkgRel == "internal/serverui" || strings.HasPrefix(pkgRel, "internal/serverui/") ||
		pkgRel == "internal/remotehostsvc" || strings.HasPrefix(pkgRel, "internal/remotehostsvc/") ||
		pkgRel == "internal/extbridge" || strings.HasPrefix(pkgRel, "internal/extbridge/") ||
		pkgRel == "internal/nodebridge" || strings.HasPrefix(pkgRel, "internal/nodebridge/") ||
		pkgRel == "internal/remoteview" || strings.HasPrefix(pkgRel, "internal/remoteview/") ||
		pkgRel == "internal/windowchrome" || strings.HasPrefix(pkgRel, "internal/windowchrome/") ||
		pkgRel == "internal/notices" || strings.HasPrefix(pkgRel, "internal/notices/") ||
		strings.HasPrefix(pkgRel, "cmd/"):
		return 4, "Tier-4 Host / CLI / Client Adapter", true
	default:
		return -1, "", false
	}
}

type parsedFile struct {
	relPath   string
	baseName  string
	isTest    bool
	generated bool
	hasBuild  bool
	lineCount int
	fset      *token.FileSet
	astFile   *ast.File
	allowCode map[int]map[string]bool // line -> ruleCode -> allowed
	keepLines map[int]bool            // line -> archlint:keep
	badDirect []Violation             // malformed //archlint: directives
}

type parsedPkg struct {
	relDir        string
	cleanProdList []string
	cleanTestList []string
	files         []*parsedFile
}

// Options configures a repository architecture check or snapshot scan.
type Options struct {
	RootDir    string
	Baseline   *Baseline
	PkgFilters []string // optional repo-relative package dirs; empty checks whole repo
}

// ScanSnapshot analyzes the repository and builds a Baseline representing all
// current metrics above clean default thresholds (used to initialize or tighten
// .arch-baseline.json).
func ScanSnapshot(rootDir string) (*Baseline, error) {
	pkgs, err := loadRepoPackages(rootDir)
	if err != nil {
		return nil, err
	}
	snap, _ := evaluate(pkgs, nil, nil, true)
	snap.Normalize()
	return snap, nil
}

// CheckRepo evaluates architectural fitness functions against the repository
// using the supplied Baseline ratchet (if nil, strict defaults apply everywhere).
func CheckRepo(opts Options) ([]Violation, error) {
	pkgs, err := loadRepoPackages(opts.RootDir)
	if err != nil {
		return nil, err
	}
	base := opts.Baseline
	if base == nil {
		base = NewEmptyBaseline()
	}
	var filter map[string]bool
	if len(opts.PkgFilters) > 0 {
		filter = make(map[string]bool, len(opts.PkgFilters))
		for _, p := range opts.PkgFilters {
			clean := filepath.ToSlash(filepath.Clean(strings.TrimPrefix(strings.TrimSpace(p), "./")))
			if clean == "" {
				clean = "."
			}
			filter[clean] = true
		}
	}
	_, violations := evaluate(pkgs, base, filter, false)
	sortViolations(violations)
	return violations, nil
}

func loadRepoPackages(rootDir string) ([]*parsedPkg, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, err
	}
	dirFiles := make(map[string][]string)
	err = filepath.WalkDir(absRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if path != absRoot && skipDirNames[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" {
			return nil
		}
		rel, rErr := filepath.Rel(absRoot, path)
		if rErr != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		pkgDir := filepath.ToSlash(filepath.Dir(relSlash))
		dirFiles[pkgDir] = append(dirFiles[pkgDir], path)
		return nil
	})
	if err != nil {
		return nil, err
	}

	pkgDirs := make([]string, 0, len(dirFiles))
	for dir := range dirFiles {
		pkgDirs = append(pkgDirs, dir)
	}
	sort.Strings(pkgDirs)

	results := make([]*parsedPkg, len(pkgDirs))
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	if workers < 1 {
		workers = 1
	}

	var wg sync.WaitGroup
	jobs := make(chan int, len(pkgDirs))
	for i := range pkgDirs {
		jobs <- i
	}
	close(jobs)

	var parseErr error
	var errOnce sync.Once

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				dir := pkgDirs[idx]
				paths := dirFiles[dir]
				sort.Strings(paths)
				pp := &parsedPkg{relDir: dir}
				for _, fullPath := range paths {
					rel, _ := filepath.Rel(absRoot, fullPath)
					relSlash := filepath.ToSlash(rel)
					base := filepath.Base(relSlash)
					isTest := strings.HasSuffix(base, "_test.go")
					if !patchFileRe.MatchString(base) && base != "catalog_gen.go" {
						if isTest {
							pp.cleanTestList = append(pp.cleanTestList, base)
						} else {
							pp.cleanProdList = append(pp.cleanProdList, base)
						}
					}
					fset := token.NewFileSet()
					af, pErr := parser.ParseFile(fset, fullPath, nil, parser.ParseComments)
					if pErr != nil {
						errOnce.Do(func() {
							parseErr = fmt.Errorf("parse %s: %w", relSlash, pErr)
						})
						continue
					}
					tf := fset.File(af.Pos())
					lineCount := 0
					if tf != nil {
						lineCount = tf.LineCount()
					}
					gen, hasBuild, allowMap, keepMap, badDirs := parseDirectives(relSlash, fset, af)
					if base == "catalog_gen.go" || strings.HasSuffix(base, "_gen.go") || strings.HasSuffix(base, ".pb.go") {
						gen = true
					}
					pp.files = append(pp.files, &parsedFile{
						relPath:   relSlash,
						baseName:  base,
						isTest:    isTest,
						generated: gen,
						hasBuild:  hasBuild,
						lineCount: lineCount,
						fset:      fset,
						astFile:   af,
						allowCode: allowMap,
						keepLines: keepMap,
						badDirect: badDirs,
					})
				}
				results[idx] = pp
			}
		}()
	}
	wg.Wait()
	if parseErr != nil {
		return nil, parseErr
	}
	return results, nil
}

func parseDirectives(relPath string, fset *token.FileSet, af *ast.File) (
	generated bool,
	hasBuild bool,
	allowCode map[int]map[string]bool,
	keepLines map[int]bool,
	bad []Violation,
) {
	allowCode = make(map[int]map[string]bool)
	keepLines = make(map[int]bool)

	for _, cg := range af.Comments {
		for _, c := range cg.List {
			pos := fset.Position(c.Pos())
			txt := strings.TrimSpace(c.Text)
			if pos.Line <= 5 && generatedCommentRe.MatchString(txt) {
				generated = true
			}
			if pos.Line <= 10 && (strings.HasPrefix(txt, "//go:build ") || strings.HasPrefix(txt, "// +build ")) {
				hasBuild = true
			}
			if strings.HasPrefix(txt, "//archlint:keep") {
				reason := strings.TrimSpace(strings.TrimPrefix(txt, "//archlint:keep"))
				if reason == "" {
					bad = append(bad, Violation{
						File:        relPath,
						Line:        pos.Line,
						Col:         pos.Column,
						Code:        CodeDirective,
						Summary:     "//archlint:keep 缺少豁免原因说明",
						Rule:        "所有静态检查豁免注释必须写明具体原因（如测试注入点或跨平台钩子），禁止无理由屏蔽检查。",
						Remediation: "请补充原因，格式为 `//archlint:keep <具体原因>`，或直接删除未使用的死代码。",
					})
				} else {
					keepLines[pos.Line] = true
					keepLines[pos.Line+1] = true
				}
			} else if strings.HasPrefix(txt, "//archlint:allow") {
				rest := strings.TrimSpace(strings.TrimPrefix(txt, "//archlint:allow"))
				fields := strings.Fields(rest)
				if len(fields) < 2 {
					bad = append(bad, Violation{
						File:        relPath,
						Line:        pos.Line,
						Col:         pos.Column,
						Code:        CodeDirective,
						Summary:     "//archlint:allow 格式不完整（需同时提供规则编码与豁免原因）",
						Rule:        "豁免注释必须明确指定单个规则编码（如 ARCH-TCC）及客观原因。",
						Remediation: "请改为 `//archlint:allow <RULE-CODE> <具体原因>`，或按原规则提示重构代码。",
					})
				} else {
					code := fields[0]
					for _, ln := range []int{pos.Line, pos.Line + 1} {
						if allowCode[ln] == nil {
							allowCode[ln] = make(map[string]bool)
						}
						allowCode[ln][code] = true
					}
				}
			}
		}
	}
	return generated, hasBuild, allowCode, keepLines, bad
}

func (pf *parsedFile) isAllowed(line int, code string) bool {
	if m := pf.allowCode[line]; m != nil && m[code] {
		return true
	}
	if m := pf.allowCode[line-1]; m != nil && m[code] {
		return true
	}
	return false
}

func evaluate(pkgs []*parsedPkg, base *Baseline, pkgFilter map[string]bool, recordOnly bool) (*Baseline, []Violation) {
	snap := NewEmptyBaseline()
	var violations []Violation

	var (
		layerEdgeSet   = make(map[string]bool)
		patchFileSet   = make(map[string]bool)
		patchSymSet    = make(map[string]bool)
		wrapperFileSet = make(map[string]bool)
		globalMapSet   = make(map[string]bool)
		subprocSet     = make(map[string]bool)
		tccSet         = make(map[string]bool)
		deadSymSet     = make(map[string]bool)
		testOnlySet    = make(map[string]bool)
		orphanPkgSet   = make(map[string]bool)
	)
	if base != nil {
		layerEdgeSet = toSet(base.LegacyLayerEdges)
		patchFileSet = toSet(base.LegacyPatchFiles)
		patchSymSet = toSet(base.LegacyPatchSymbols)
		wrapperFileSet = toSet(base.LegacyWrapperFiles)
		globalMapSet = toSet(base.LegacyGlobalMaps)
		subprocSet = toSet(base.LegacySubprocCalls)
		tccSet = toSet(base.LegacyTCCUsages)
		deadSymSet = toSet(base.LegacyDeadSymbols)
		testOnlySet = toSet(base.LegacyTestOnlySymbols)
		orphanPkgSet = toSet(base.LegacyOrphanPkgs)
	}

	inScope := func(pkgDir string) bool {
		if len(pkgFilter) == 0 {
			return true
		}
		return pkgFilter[pkgDir]
	}

	internalProdImporters := make(map[string]int)
	internalTestImporters := make(map[string]int)
	internalDirs := make(map[string]*parsedPkg)

	for _, pp := range pkgs {
		if strings.HasPrefix(pp.relDir, "internal/") {
			internalDirs[pp.relDir] = pp
		}
		for _, pf := range pp.files {
			for _, imp := range pf.astFile.Imports {
				impPath := strings.Trim(imp.Path.Value, `"`)
				if strings.HasPrefix(impPath, "kong/internal/") {
					targetRel := strings.TrimPrefix(impPath, "kong/")
					if pf.isTest {
						internalTestImporters[targetRel]++
					} else {
						internalProdImporters[targetRel]++
					}
				}
			}
		}
	}

	// Whole-repo orphan internal package check (only when scanning without narrow package filter).
	if len(pkgFilter) == 0 {
		for dir, pp := range internalDirs {
			if dir == "internal/archlint" || strings.HasPrefix(filepath.Base(dir), "test") {
				continue
			}
			hasProdGo := false
			for _, pf := range pp.files {
				if !pf.isTest {
					hasProdGo = true
					break
				}
			}
			if !hasProdGo {
				continue
			}
			if internalProdImporters[dir] == 0 {
				snap.LegacyOrphanPkgs = append(snap.LegacyOrphanPkgs, dir)
				if !recordOnly && !orphanPkgSet[dir] {
					firstFile := dir
					if len(pp.files) > 0 {
						firstFile = pp.files[0].relPath
					}
					violations = append(violations, Violation{
						File:    firstFile,
						Line:    1,
						Col:     1,
						Code:    CodeOrphanPkg,
						Summary: fmt.Sprintf("内部包 %s 在全仓生产代码中没有任何导入方（0 prod importers）", dir),
						Rule:    "废弃或已被替代的 internal 子包必须在同一次改动中连带删除，禁止保留无生产调用的孤立包（AGENTS.md: Clean replacement on requirement pivots）。",
						Remediation: fmt.Sprintf(
							"若 %s 是新抽离的子包，请立即在调用方接入并删除旧实现；若原业务已下线，请删除整个 %s 目录及其孤立测试。",
							dir, dir,
						),
					})
				}
			}
		}
	}

	for _, pp := range pkgs {
		if pp.relDir == "internal/archlint" || !inScope(pp.relDir) {
			continue
		}
		for _, pf := range pp.files {
			violations = append(violations, pf.badDirect...)

			if pf.generated {
				continue
			}

			// 1. File naming check (applies to both prod and test files).
			if patchFileRe.MatchString(pf.baseName) && !pf.isAllowed(1, CodeNaming) {
				snap.LegacyPatchFiles = append(snap.LegacyPatchFiles, pf.relPath)
				if !recordOnly && !patchFileSet[pf.relPath] {
					candidates := pp.cleanProdList
					if pf.isTest {
						candidates = pp.cleanTestList
					}
					hint := suggestSiblingFiles(candidates, 5)
					violations = append(violations, Violation{
						File:    pf.relPath,
						Line:    1,
						Col:     1,
						Code:    CodeNaming,
						Summary: fmt.Sprintf("禁止按里程碑、批次、组号或单次缺陷症状命名文件 %q", pf.baseName),
						Rule:    "文件必须按产品或技术业务域组织，严禁使用 *_m2.go、*_batch1_*.go、group6_*、*_v2.go、*_fixes_test.go、*compat* 等临时命名（AGENTS.md: Domain-owned files and naming）。",
						Remediation: fmt.Sprintf(
							"请将该文件中的代码合并至同目录所属业务域文件%s，或以清晰的业务域名词重命名文件并删除当前批次文件。",
							hint,
						),
					})
				}
			}

			if pf.isTest {
				continue
			}

			// 2. Package dependency layering check.
			checkFileLayering(pp.relDir, pf, base, snap, layerEdgeSet, recordOnly, &violations)

			// 3. File line-count cap & ratchet.
			if pf.lineCount > DefaultMaxFileLines && !pf.isAllowed(1, CodeSize) {
				snap.FileLineLimits[pf.relPath] = pf.lineCount
				if !recordOnly {
					if prevMax, ok := base.FileLineLimits[pf.relPath]; ok {
						allowedMax := prevMax + LegacyFileHeadroom
						if pf.lineCount > allowedMax {
							violations = append(violations, Violation{
								File:    pf.relPath,
								Line:    1,
								Col:     1,
								Code:    CodeSize,
								Summary: fmt.Sprintf("超大型历史文件 %s 继续膨胀（当前 %d 行 > 棘轮上限 %d+%d 行）", pf.relPath, pf.lineCount, prevMax, LegacyFileHeadroom),
								Rule:    "已超过 1000 行的历史大文件仅允许小幅缺陷修补，禁止继续向其追加大段新功能逻辑。",
								Remediation: fmt.Sprintf(
									"请将本次新增的独立业务函数或结构体抽离到 %s 目录下按业务域命名的独立 .go 文件中（单文件不超过 %d 行）。",
									displayDir(pp.relDir), DefaultMaxFileLines,
								),
							})
						}
					} else {
						violations = append(violations, Violation{
							File:    pf.relPath,
							Line:    1,
							Col:     1,
							Code:    CodeSize,
							Summary: fmt.Sprintf("新建或未建档文件 %s 行数超标（%d 行 > 上限 %d 行）", pf.relPath, pf.lineCount, DefaultMaxFileLines),
							Rule:    fmt.Sprintf("单个生产 Go 文件行数上限为 %d 行，避免形成难以局部阅读和维护的巨型文件。", DefaultMaxFileLines),
							Remediation: fmt.Sprintf(
								"请按子职责将 %s 拆分为多个职责清晰的业务域文件（每个不超过 %d 行）。",
								pf.relPath, DefaultMaxFileLines,
							),
						})
					}
				}
			}

			// 4. Pass-through alias / wrapper file check.
			if isPassThroughWrapperFile(pf) && !pf.isAllowed(1, CodeWrapper) {
				snap.LegacyWrapperFiles = append(snap.LegacyWrapperFiles, pf.relPath)
				if !recordOnly && !wrapperFileSet[pf.relPath] {
					violations = append(violations, Violation{
						File:    pf.relPath,
						Line:    1,
						Col:     1,
						Code:    CodeWrapper,
						Summary: fmt.Sprintf("文件 %s 仅包含跨包类型别名或单行转发包装函数", pf.relPath),
						Rule:    "代码迁入 internal/* 子包后必须直接更新调用方，禁止在原包留下纯转发空壳文件（AGENTS.md: Domain-owned files and naming）。",
						Remediation: fmt.Sprintf(
							"请将调用方直接改为导入并调用目标子包符号，然后删除空壳转发文件 %s。",
							pf.relPath,
						),
					})
				}
			}

			// 5. Declarations: symbol naming, function length & params, struct bloat, global mutable maps, ps/TCC invariants.
			checkFileDecls(pp.relDir, pf, base, snap, patchSymSet, globalMapSet, subprocSet, tccSet, recordOnly, &violations)
		}

		// 6. Dead & test-only production symbol check (skip cmd/* and script/* tiny CLI entry wrappers).
		if !strings.HasPrefix(pp.relDir, "cmd/") && !strings.HasPrefix(pp.relDir, "script/") && pp.relDir != "internal/archlint" {
			checkPkgDeadSymbols(pp, snap, deadSymSet, testOnlySet, recordOnly, &violations)
			checkPkgTwinCollisions(pp, snap, patchSymSet, recordOnly, &violations)
		}
	}

	return snap, violations
}

func checkFileLayering(
	pkgDir string,
	pf *parsedFile,
	base *Baseline,
	snap *Baseline,
	layerEdgeSet map[string]bool,
	recordOnly bool,
	violations *[]Violation,
) {
	srcTier, srcName, ok := packageTier(pkgDir)
	if !ok {
		return
	}
	for _, imp := range pf.astFile.Imports {
		impPath := strings.Trim(imp.Path.Value, `"`)
		if !strings.HasPrefix(impPath, "kong/") {
			continue
		}
		pos := pf.fset.Position(imp.Pos())
		if pf.isAllowed(pos.Line, CodeLayer) {
			continue
		}
		targetRel := strings.TrimPrefix(impPath, "kong/")

		// kongproto must not import any kong/* package at all.
		if pkgDir == "internal/kongproto" {
			edgeKey := pkgDir + " -> " + targetRel
			snap.LegacyLayerEdges = append(snap.LegacyLayerEdges, edgeKey)
			if !recordOnly && !layerEdgeSet[edgeKey] {
				*violations = append(*violations, Violation{
					File:        pf.relPath,
					Line:        pos.Line,
					Col:         pos.Column,
					Code:        CodeLayer,
					Summary:     fmt.Sprintf("协议层包 internal/kongproto 禁止反向导入内部包 %q", impPath),
					Rule:        "依赖方向必须严格单向：Tier-0 (kongproto/Leaf) -> Tier-1 (kongdb/resourcediag/binmgr) -> Tier-2 (agentsvc/devicesvc/...) -> Tier-3 (kongd/servercli) -> Tier-4 (Root UI)。",
					Remediation: "请将共享常量、错误码或协议数据结构移到 internal/kongproto 中定义，删除对上层包的导入。",
				})
			}
			continue
		}

		dstTier, dstName, dstOK := packageTier(targetRel)
		if !dstOK {
			continue
		}
		if dstTier > srcTier {
			edgeKey := pkgDir + " -> " + targetRel
			snap.LegacyLayerEdges = append(snap.LegacyLayerEdges, edgeKey)
			if !recordOnly && !layerEdgeSet[edgeKey] {
				*violations = append(*violations, Violation{
					File:    pf.relPath,
					Line:    pos.Line,
					Col:     pos.Column,
					Code:    CodeLayer,
					Summary: fmt.Sprintf("跨层反向依赖：%s (%s) 禁止导入上层包 %s (%s)", pkgDir, srcName, targetRel, dstName),
					Rule:    "底层包禁止反向依赖上层服务或守护进程包，保持单向分层：Tier-0 (Leaf) -> Tier-1 (Shared Infra) -> Tier-2 (Domain Service) -> Tier-3 (Daemon/CLI) -> Tier-4 (Root UI)。",
					Remediation: fmt.Sprintf(
						"请通过接口注入回调，或将双方共用的类型与纯函数抽到 Tier-%d 及以下的独立包（如 internal/kongproto 或基础组件包），解除 %s 对 %s 的反向引用。",
						srcTier, pkgDir, targetRel,
					),
				})
			}
		}
	}
}

func checkFileDecls(
	pkgDir string,
	pf *parsedFile,
	base *Baseline,
	snap *Baseline,
	patchSymSet map[string]bool,
	globalMapSet map[string]bool,
	subprocSet map[string]bool,
	tccSet map[string]bool,
	recordOnly bool,
	violations *[]Violation,
) {
	for _, decl := range pf.astFile.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Name == nil {
				continue
			}
			pos := pf.fset.Position(d.Pos())
			endPos := pf.fset.Position(d.End())
			recv := recvTypeName(d.Recv)
			symKey := qualifySym(pkgDir, recv, d.Name.Name)

			// 5a. Patch/batch symbol naming.
			if patchSymRe.MatchString(d.Name.Name) && !pf.isAllowed(pos.Line, CodeNaming) {
				snap.LegacyPatchSymbols = append(snap.LegacyPatchSymbols, symKey)
				if !recordOnly && !patchSymSet[symKey] {
					*violations = append(*violations, Violation{
						File:    pf.relPath,
						Line:    pos.Line,
						Col:     pos.Column,
						Code:    CodeNaming,
						Summary: fmt.Sprintf("函数或方法名 %q 含有禁止的批次/版本号/兼容后缀（M2/Batch/Group/V2/Compat/Shim）", d.Name.Name),
						Rule:    "标识符必须按真实业务职责命名；改需求时应原地替换旧实现，禁止并存 Foo 与 FooV2/FooM2/FooCompat（AGENTS.md: Clean replacement & Domain-owned naming）。",
						Remediation: fmt.Sprintf(
							"请去掉 %q 中的批次或版本后缀，改为描述业务动作的清晰名称，并同步删除被替代的旧版同名函数。",
							d.Name.Name,
						),
					})
				}
			}

			// 5b. Function parameter count.
			params := countFieldListNames(d.Type.Params)
			if params > DefaultMaxFuncParams && !pf.isAllowed(pos.Line, CodeParams) {
				snap.FuncParamLimits[symKey] = params
				if !recordOnly {
					prevLim, hasPrev := base.FuncParamLimits[symKey]
					limit := DefaultMaxFuncParams
					if hasPrev {
						limit = prevLim
					}
					if params > limit {
						*violations = append(*violations, Violation{
							File:    pf.relPath,
							Line:    pos.Line,
							Col:     pos.Column,
							Code:    CodeParams,
							Summary: fmt.Sprintf("函数 %s 位置参数过多（当前 %d 个 > 上限 %d 个）", displaySym(recv, d.Name.Name), params, limit),
							Rule:    fmt.Sprintf("函数位置参数不得超过 %d 个（历史超标函数严禁继续追加新参数），防止调用点传入一长串难以辨认的布尔值与空字符串。", DefaultMaxFuncParams),
							Remediation: fmt.Sprintf(
								"请将 %s 的相关配置或请求输入封装为一个具名参数结构体（如 xxxRequest / xxxOptions），替代继续追加位置参数。",
								displaySym(recv, d.Name.Name),
							),
						})
					}
				}
			}

			// 5c. Function line length.
			fnLines := endPos.Line - pos.Line + 1
			if fnLines > DefaultMaxFuncLines && !pf.isAllowed(pos.Line, CodeSize) {
				snap.FuncLineLimits[symKey] = fnLines
				if !recordOnly {
					if prevLim, hasPrev := base.FuncLineLimits[symKey]; hasPrev {
						if fnLines > prevLim+LegacyFuncHeadroom {
							*violations = append(*violations, Violation{
								File:    pf.relPath,
								Line:    pos.Line,
								Col:     pos.Column,
								Code:    CodeSize,
								Summary: fmt.Sprintf("超长历史函数 %s 继续膨胀（当前 %d 行 > 棘轮上限 %d+%d 行）", displaySym(recv, d.Name.Name), fnLines, prevLim, LegacyFuncHeadroom),
								Rule:    "已超长的历史函数禁止继续堆叠新分支与内联渲染块。",
								Remediation: fmt.Sprintf(
									"请将 %s 中新增的子步骤、弹窗分段或事件分支拆分为独立的小函数（单函数不超过 %d 行）。",
									displaySym(recv, d.Name.Name), DefaultMaxFuncLines,
								),
							})
						}
					} else {
						*violations = append(*violations, Violation{
							File:    pf.relPath,
							Line:    pos.Line,
							Col:     pos.Column,
							Code:    CodeSize,
							Summary: fmt.Sprintf("函数 %s 长度超标（%d 行 > 上限 %d 行）", displaySym(recv, d.Name.Name), fnLines, DefaultMaxFuncLines),
							Rule:    fmt.Sprintf("新增函数或方法不得超过 %d 行，确保单一职责与良好的局部可读性。", DefaultMaxFuncLines),
							Remediation: fmt.Sprintf(
								"请按阶段或子组件将 %s 拆分为多个命名清晰的辅助函数（每个不超过 %d 行）。",
								displaySym(recv, d.Name.Name), DefaultMaxFuncLines,
							),
						})
					}
				}
			}

			// 5d. Runtime invariants inside function body (ps subprocess & ad-hoc TCC / System Settings).
			if d.Body != nil {
				inspectRuntimeInvariants(pkgDir, symKey, pf, d.Body, snap, subprocSet, tccSet, recordOnly, violations)
			}

		case *ast.GenDecl:
			switch d.Tok {
			case token.TYPE:
				for _, sp := range d.Specs {
					ts, ok := sp.(*ast.TypeSpec)
					if !ok || ts.Name == nil {
						continue
					}
					pos := pf.fset.Position(ts.Pos())
					typeKey := pkgDir + ":" + ts.Name.Name

					if patchSymRe.MatchString(ts.Name.Name) && !pf.isAllowed(pos.Line, CodeNaming) {
						snap.LegacyPatchSymbols = append(snap.LegacyPatchSymbols, typeKey)
						if !recordOnly && !patchSymSet[typeKey] {
							*violations = append(*violations, Violation{
								File:        pf.relPath,
								Line:        pos.Line,
								Col:         pos.Column,
								Code:        CodeNaming,
								Summary:     fmt.Sprintf("类型名 %q 含有禁止的批次/版本号/兼容后缀", ts.Name.Name),
								Rule:        "类型必须按业务概念命名，禁止新增 *M2、*Batch1、*V2、*Compat 等过渡命名类型。",
								Remediation: fmt.Sprintf("请将 %q 重命名为准确的业务领域类型名，并清理被替代的旧结构体定义。", ts.Name.Name),
							})
						}
					}

					st, isStruct := ts.Type.(*ast.StructType)
					if !isStruct || st.Fields == nil || pf.isAllowed(pos.Line, CodeState) {
						continue
					}
					total, bools, syncs := countStructMetrics(st)
					if total > DefaultMaxStructFields || bools > DefaultMaxStructBools || syncs > DefaultMaxStructSyncs {
						snap.StructLimits[typeKey] = StructLimit{Fields: total, Bools: bools, Syncs: syncs}
						if !recordOnly {
							lim := StructLimit{
								Fields: DefaultMaxStructFields,
								Bools:  DefaultMaxStructBools,
								Syncs:  DefaultMaxStructSyncs,
							}
							hasLegacy := false
							if base != nil {
								if prev, ok := base.StructLimits[typeKey]; ok {
									hasLegacy = true
									if prev.Fields > lim.Fields {
										lim.Fields = prev.Fields
									}
									if prev.Bools > lim.Bools {
										lim.Bools = prev.Bools
									}
									if prev.Syncs > lim.Syncs {
										lim.Syncs = prev.Syncs
									}
								}
							}
							if total > lim.Fields || bools > lim.Bools || syncs > lim.Syncs {
								kindDesc := "新建结构体超标"
								if hasLegacy {
									kindDesc = "巨型结构体突破棘轮上限"
								}
								*violations = append(*violations, Violation{
									File: pf.relPath,
									Line: pos.Line,
									Col:  pos.Column,
									Code: CodeState,
									Summary: fmt.Sprintf(
										"%s %s（当前 fields=%d, bool=%d, sync=%d；允许上限 fields<=%d, bool<=%d, sync<=%d）",
										kindDesc, ts.Name.Name, total, bools, syncs, lim.Fields, lim.Bools, lim.Syncs,
									),
									Rule: "禁止在巨型结构体上继续追加字段、松散布尔开关或锁；超过 2 个互斥状态必须建模为枚举或独立子结构体（AGENTS.md: Explicit state ownership）。",
									Remediation: fmt.Sprintf(
										"请勿直接在 %s 顶层新增字段/bool/锁：(1) 若为互斥弹窗、菜单或模式开关，请合并为单一枚举字段；(2) 若为某项功能的一组状态，请封装为独立内聚子结构体（例如 xxxController / xxxState）再组合挂载。",
										ts.Name.Name,
									),
								})
							}
						}
					}
				}

			case token.VAR:
				for _, sp := range d.Specs {
					vs, ok := sp.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for i, nameIdent := range vs.Names {
						if nameIdent == nil || nameIdent.Name == "_" {
							continue
						}
						pos := pf.fset.Position(nameIdent.Pos())
						if pf.isAllowed(pos.Line, CodeGlobalMap) {
							continue
						}
						var val ast.Expr
						if i < len(vs.Values) {
							val = vs.Values[i]
						}
						if isMutableGlobalMap(vs.Type, val) {
							mapKey := pkgDir + ":" + nameIdent.Name
							snap.LegacyGlobalMaps = append(snap.LegacyGlobalMaps, mapKey)
							if !recordOnly && !globalMapSet[mapKey] {
								*violations = append(*violations, Violation{
									File:    pf.relPath,
									Line:    pos.Line,
									Col:     pos.Column,
									Code:    CodeGlobalMap,
									Summary: fmt.Sprintf("禁止新增包级可变全局字典 `var %s`", nameIdent.Name),
									Rule:    "包级可变全局 map 极易在多面板/多会话关闭后遗留未回收键值造成内存泄漏，且破坏隔离测试并发安全（AGENTS.md: Ultra-low resource footprint）。",
									Remediation: fmt.Sprintf(
										"请将 `%s` 移入拥有明确生命周期与销毁清理钩子的宿主实例（如 Pane、Session 或 Service 子组件）字段中；若确为进程级只读常量查表，请在声明处直接使用非空字面量初始化。",
										nameIdent.Name,
									),
								})
							}
						}
					}
				}
			}
		}
	}
}

func inspectRuntimeInvariants(
	pkgDir string,
	symKey string,
	pf *parsedFile,
	body *ast.BlockStmt,
	snap *Baseline,
	subprocSet map[string]bool,
	tccSet map[string]bool,
	recordOnly bool,
	violations *[]Violation,
) {
	recordedSubproc := false
	recordedTCC := false

	ast.Inspect(body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CallExpr:
			if cmdName, ok := extractExecCommandBinary(node); ok && (cmdName == "ps" || cmdName == "/bin/ps") {
				pos := pf.fset.Position(node.Pos())
				if !pf.isAllowed(pos.Line, CodeSubproc) {
					if !recordedSubproc {
						snap.LegacySubprocCalls = append(snap.LegacySubprocCalls, symKey)
						recordedSubproc = true
					}
					if !recordOnly && !subprocSet[symKey] {
						*violations = append(*violations, Violation{
							File:        pf.relPath,
							Line:        pos.Line,
							Col:         pos.Column,
							Code:        CodeSubproc,
							Summary:     fmt.Sprintf("禁止在生产代码中调用外部 %q 子进程采样进程状态", cmdName),
							Rule:        "Kong 常驻运行严禁通过拉起外部 ps 子进程采集进程树或资源状态（AGENTS.md: No serial subprocesses in loops）。",
							Remediation: "请删除 exec.Command(\"ps\", ...) 调用，改用 `kong/internal/resourcediag` 包提供的零子进程原生系统进程表批量采样接口。",
						})
					}
				}
			}
		case *ast.BasicLit:
			if node.Kind == token.STRING && strings.HasPrefix(pf.relPath, "internal/kongd/") {
				if unq, err := strconv.Unquote(node.Value); err == nil {
					if legacyProviderEvents[unq] {
						pos := pf.fset.Position(node.Pos())
						if !recordOnly && !pf.isAllowed(pos.Line, CodeDriverBypass) {
							*violations = append(*violations, Violation{
								File:        pf.relPath,
								Line:        pos.Line,
								Col:         pos.Column,
								Code:        CodeDriverBypass,
								Summary:     fmt.Sprintf("禁止使用按引擎拆分的旧推送事件 %q", unq),
								Rule:        "所有引擎状态与二进制推送事件必须统一使用 `provider_status_changed` / `provider_binary_changed`（docs/specs/scheduling-and-sessions.md）。",
								Remediation: "请改用统一事件名 `provider_status_changed`（ProviderStatusSnapshot）或 `provider_binary_changed`（CodexBinaryState）。",
							})
						}
					} else {
						for _, pfx := range legacyProviderRPCPrefixes {
							if unq == pfx || strings.HasPrefix(unq, pfx) {
								pos := pf.fset.Position(node.Pos())
								if !recordOnly && !pf.isAllowed(pos.Line, CodeDriverBypass) {
									*violations = append(*violations, Violation{
										File:        pf.relPath,
										Line:        pos.Line,
										Col:         pos.Column,
										Code:        CodeDriverBypass,
										Summary:     fmt.Sprintf("禁止在 kongd 中路由按引擎拆分的旧 RPC %q", unq),
										Rule:        "引擎状态、认证、二进制、模型、技能和外部会话导入必须统一通过 `provider.*` RPC 路由（docs/specs/scheduling-and-sessions.md）。",
										Remediation: "请在 internal/kongd/provider_methods.go 通过 `provider.*` 暴露能力，并在驱动侧实现对应可选能力接口。",
									})
								}
								break
							}
						}
					}
				}
			}
			if node.Kind == token.STRING && strings.Contains(node.Value, "x-apple.systempreferences:") {
				pos := pf.fset.Position(node.Pos())
				if !pf.isAllowed(pos.Line, CodeTCC) {
					if !recordedTCC {
						snap.LegacyTCCUsages = append(snap.LegacyTCCUsages, symKey)
						recordedTCC = true
					}
					if !recordOnly && !tccSet[symKey] {
						*violations = append(*violations, Violation{
							File:        pf.relPath,
							Line:        pos.Line,
							Col:         pos.Column,
							Code:        CodeTCC,
							Summary:     "禁止直接拼接 `x-apple.systempreferences:` 跳转系统设置",
							Rule:        "所有操作系统 TCC 权限检查、申请与系统设置恢复引导必须统一使用 MyGo `permissionflow`（AGENTS.md: Permissions and TCC）。",
							Remediation: "请删除手写的 `open x-apple.systempreferences:...` 调用，改用 MyGo `permissionflow` 及 `permissionflow.Guide` 处理权限引导。",
						})
					}
				}
			}
		case *ast.Ident:
			if driverBypassSymbols[node.Name] && !strings.HasPrefix(pf.relPath, "internal/archlint/") {
				pos := pf.fset.Position(node.Pos())
				if !recordOnly && !pf.isAllowed(pos.Line, CodeDriverBypass) {
					*violations = append(*violations, Violation{
						File:        pf.relPath,
						Line:        pos.Line,
						Col:         pos.Column,
						Code:        CodeDriverBypass,
						Summary:     fmt.Sprintf("禁止通过逃生口 %q 绕过 ProviderDriver 直通 Service 内部实现", node.Name),
						Rule:        "所有引擎（含 Codex / Antigravity / Claude）必须通过 ProviderDriver / ProviderSession 和可选能力接口执行，禁止绕过逃生口（docs/specs/scheduling-and-sessions.md）。",
						Remediation: "请将引擎差异封装在各自驱动包内，并通过 internal/agentsvc/driver_capabilities.go 中的窄接口暴露能力。",
					})
				}
			}
			if tccSymbols[node.Name] {
				pos := pf.fset.Position(node.Pos())
				if !pf.isAllowed(pos.Line, CodeTCC) {
					if !recordedTCC {
						snap.LegacyTCCUsages = append(snap.LegacyTCCUsages, symKey)
						recordedTCC = true
					}
					if !recordOnly && !tccSet[symKey] {
						*violations = append(*violations, Violation{
							File:        pf.relPath,
							Line:        pos.Line,
							Col:         pos.Column,
							Code:        CodeTCC,
							Summary:     fmt.Sprintf("禁止散落直接调用底层 TCC API %q", node.Name),
							Rule:        "禁止在业务代码中散落调用 AXIsProcessTrusted 或 CGRequestScreenCaptureAccess（AGENTS.md: Permissions and TCC）。",
							Remediation: "请统一通过 MyGo `permissionflow` 进行被动预检、用户显式触发申请与 `permissionflow.Guide` 恢复提示。",
						})
					}
				}
			}
		}
		return true
	})
}

type declCandidate struct {
	kind string
	name string
	recv string
	file string
	line int
	col  int
}

func checkPkgDeadSymbols(
	pp *parsedPkg,
	snap *Baseline,
	deadSymSet map[string]bool,
	testOnlySet map[string]bool,
	recordOnly bool,
	violations *[]Violation,
) {
	isMainPkg := pp.relDir == "."
	declIdents := make(map[*ast.Ident]bool)
	prodRefs := make(map[string]int)
	testRefs := make(map[string]int)
	var candidates []declCandidate

	for _, pf := range pp.files {
		if !pf.isTest && !pf.generated {
			for _, d := range pf.astFile.Decls {
				switch decl := d.(type) {
				case *ast.FuncDecl:
					if decl.Name == nil {
						continue
					}
					declIdents[decl.Name] = true
					name := decl.Name.Name
					pos := pf.fset.Position(decl.Pos())
					if name == "main" || name == "init" || name == "_" ||
						hasExportOrLinkname(decl.Doc) ||
						pf.keepLines[pos.Line] ||
						pf.isAllowed(pos.Line, CodeDead) ||
						pf.isAllowed(pos.Line, CodeTestOnly) {
						continue
					}
					recv := recvTypeName(decl.Recv)
					exp := ast.IsExported(name)
					// Exported methods on structs can satisfy external interfaces (e.g. ui.Widget Build/Layout,
					// io.Reader, json.Marshaler); exported symbols in non-main packages belong to package API.
					if exp && (!isMainPkg || recv != "") {
						continue
					}
					kind := "func"
					if recv != "" {
						kind = "method"
					}
					candidates = append(candidates, declCandidate{
						kind: kind,
						name: name,
						recv: recv,
						file: pf.relPath,
						line: pos.Line,
						col:  pos.Column,
					})
				case *ast.GenDecl:
					if decl.Tok != token.TYPE {
						continue
					}
					docKeep := hasExportOrLinkname(decl.Doc)
					declLine := pf.fset.Position(decl.Pos()).Line
					for _, sp := range decl.Specs {
						ts, ok := sp.(*ast.TypeSpec)
						if !ok || ts.Name == nil || ts.Name.Name == "_" {
							continue
						}
						declIdents[ts.Name] = true
						pos := pf.fset.Position(ts.Pos())
						if docKeep || hasExportOrLinkname(ts.Doc) ||
							pf.keepLines[declLine] || pf.keepLines[pos.Line] ||
							pf.isAllowed(pos.Line, CodeDead) || pf.isAllowed(pos.Line, CodeTestOnly) {
							continue
						}
						if !isMainPkg && ast.IsExported(ts.Name.Name) {
							continue
						}
						candidates = append(candidates, declCandidate{
							kind: "type",
							name: ts.Name.Name,
							file: pf.relPath,
							line: pos.Line,
							col:  pos.Column,
						})
					}
				}
			}
		}
	}

	for _, pf := range pp.files {
		ast.Inspect(pf.astFile, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok || id.Name == "_" || declIdents[id] {
				return true
			}
			if pf.isTest {
				testRefs[id.Name]++
			} else {
				prodRefs[id.Name]++
			}
			return true
		})
	}

	seen := make(map[string]bool)
	for _, c := range candidates {
		if prodRefs[c.name] > 0 {
			continue
		}
		key := fmt.Sprintf("%s:%s:%s", pp.relDir, c.kind, strings.TrimPrefix(c.recv+".", ".")+c.name)
		if seen[key] {
			continue
		}
		seen[key] = true

		if testRefs[c.name] > 0 {
			snap.LegacyTestOnlySymbols = append(snap.LegacyTestOnlySymbols, key)
			if !recordOnly && !testOnlySet[key] {
				*violations = append(*violations, Violation{
					File:    c.file,
					Line:    c.line,
					Col:     c.col,
					Code:    CodeTestOnly,
					Summary: fmt.Sprintf("生产符号 %s %s 在正式代码中零调用，仅被测试文件引用", c.kind, displaySym(c.recv, c.name)),
					Rule:    "当需求改版或实现迁移后，禁止让废弃的生产代码仅靠旧单元测试维持引用（AGENTS.md: Clean replacement on requirement pivots）。",
					Remediation: fmt.Sprintf(
						"若原业务分支已下线，请将 %s 连同只断言它的旧单测一并删除；若该符号仅用于测试构造或断言辅助，请直接移入同包的 `*_test.go` 文件中（特殊测试注入点可标注 `//archlint:keep <原因>`）。",
						displaySym(c.recv, c.name),
					),
				})
			}
		} else {
			snap.LegacyDeadSymbols = append(snap.LegacyDeadSymbols, key)
			if !recordOnly && !deadSymSet[key] {
				*violations = append(*violations, Violation{
					File:    c.file,
					Line:    c.line,
					Col:     c.col,
					Code:    CodeDead,
					Summary: fmt.Sprintf("未使用的死代码符号 %s %s（生产与测试代码均无引用）", c.kind, displaySym(c.recv, c.name)),
					Rule:    "禁止在代码库中遗留无任何调用方的死函数、死方法或死类型。",
					Remediation: fmt.Sprintf(
						"若 %s 为本次新写功能但尚未接入调用链，请完成调用接线；若为重构替换后的旧残留代码，请直接删除该定义及关联死辅助函数。",
						displaySym(c.recv, c.name),
					),
				})
			}
		}
	}
}

func isPassThroughWrapperFile(pf *parsedFile) bool {
	if pf.hasBuild {
		return false
	}
	lower := strings.ToLower(pf.baseName)
	for _, suf := range osFileSuffixes {
		if strings.HasSuffix(lower, suf) {
			return false
		}
	}
	nonImportDecls := 0
	for _, decl := range pf.astFile.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			if d.Tok == token.IMPORT {
				continue
			}
			if d.Tok != token.TYPE {
				return false
			}
			for _, sp := range d.Specs {
				ts, ok := sp.(*ast.TypeSpec)
				if !ok || !ts.Assign.IsValid() {
					return false
				}
				if !isPkgSelectorType(ts.Type) {
					return false
				}
				nonImportDecls++
			}
		case *ast.FuncDecl:
			if d.Recv != nil || d.Body == nil || len(d.Body.List) != 1 {
				return false
			}
			if !isSinglePkgForwardStmt(d.Body.List[0]) {
				return false
			}
			nonImportDecls++
		default:
			return false
		}
	}
	return nonImportDecls >= 3
}

func isPkgSelectorType(expr ast.Expr) bool {
	switch t := expr.(type) {
	case *ast.SelectorExpr:
		_, ok := t.X.(*ast.Ident)
		return ok
	case *ast.StarExpr:
		return isPkgSelectorType(t.X)
	case *ast.ArrayType:
		return isPkgSelectorType(t.Elt)
	default:
		return false
	}
}

func isSinglePkgForwardStmt(stmt ast.Stmt) bool {
	var callExpr *ast.CallExpr
	switch s := stmt.(type) {
	case *ast.ReturnStmt:
		if len(s.Results) != 1 {
			return false
		}
		c, ok := s.Results[0].(*ast.CallExpr)
		if !ok {
			return false
		}
		callExpr = c
	case *ast.ExprStmt:
		c, ok := s.X.(*ast.CallExpr)
		if !ok {
			return false
		}
		callExpr = c
	default:
		return false
	}
	sel, ok := callExpr.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	_, ok = sel.X.(*ast.Ident)
	return ok
}

func isMutableGlobalMap(typ ast.Expr, val ast.Expr) bool {
	if _, isMapType := typ.(*ast.MapType); isMapType {
		if val == nil {
			return true
		}
		if comp, ok := val.(*ast.CompositeLit); ok && len(comp.Elts) == 0 {
			return true
		}
		if isMakeMapCall(val) {
			return true
		}
		return false
	}
	if val == nil {
		return false
	}
	if isMakeMapCall(val) {
		return true
	}
	if comp, ok := val.(*ast.CompositeLit); ok {
		if _, isMap := comp.Type.(*ast.MapType); isMap && len(comp.Elts) == 0 {
			return true
		}
	}
	return false
}

func isMakeMapCall(expr ast.Expr) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok || len(call.Args) == 0 {
		return false
	}
	fn, ok := call.Fun.(*ast.Ident)
	if !ok || fn.Name != "make" {
		return false
	}
	_, isMap := call.Args[0].(*ast.MapType)
	return isMap
}

func extractExecCommandBinary(call *ast.CallExpr) (string, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	pkgIdent, ok := sel.X.(*ast.Ident)
	if !ok || pkgIdent.Name != "exec" {
		return "", false
	}
	argIdx := -1
	switch sel.Sel.Name {
	case "Command":
		argIdx = 0
	case "CommandContext":
		argIdx = 1
	default:
		return "", false
	}
	if len(call.Args) <= argIdx {
		return "", false
	}
	lit, ok := call.Args[argIdx].(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	unq, err := strconv.Unquote(lit.Value)
	if err != nil {
		return "", false
	}
	return unq, true
}

func countStructMetrics(st *ast.StructType) (total, bools, syncs int) {
	if st == nil || st.Fields == nil {
		return 0, 0, 0
	}
	for _, f := range st.Fields.List {
		n := len(f.Names)
		if n == 0 {
			n = 1
		}
		total += n
		if id, ok := f.Type.(*ast.Ident); ok && id.Name == "bool" {
			bools += n
		}
		if exprHasSyncLock(f.Type) {
			syncs += n
		}
	}
	return total, bools, syncs
}

func exprHasSyncLock(e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if ok && id.Name == "sync" && (sel.Sel.Name == "Mutex" || sel.Sel.Name == "RWMutex") {
			found = true
			return false
		}
		return true
	})
	return found
}

func countFieldListNames(fl *ast.FieldList) int {
	if fl == nil {
		return 0
	}
	total := 0
	for _, f := range fl.List {
		if len(f.Names) == 0 {
			total++
		} else {
			total += len(f.Names)
		}
	}
	return total
}

func recvTypeName(fl *ast.FieldList) string {
	if fl == nil || len(fl.List) == 0 {
		return ""
	}
	t := fl.List[0].Type
	if star, ok := t.(*ast.StarExpr); ok {
		t = star.X
	}
	switch x := t.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.IndexExpr:
		if id, ok := x.X.(*ast.Ident); ok {
			return id.Name
		}
	case *ast.IndexListExpr:
		if id, ok := x.X.(*ast.Ident); ok {
			return id.Name
		}
	}
	return "other"
}

func hasExportOrLinkname(doc *ast.CommentGroup) bool {
	if doc == nil {
		return false
	}
	for _, c := range doc.List {
		if strings.HasPrefix(c.Text, "//export ") || strings.HasPrefix(c.Text, "//go:linkname ") {
			return true
		}
	}
	return false
}

func qualifySym(pkgDir, recv, name string) string {
	if recv != "" {
		return pkgDir + ":" + recv + "." + name
	}
	return pkgDir + ":" + name
}

func displaySym(recv, name string) string {
	if recv != "" {
		return "(" + recv + ")." + name
	}
	return name
}

func displayDir(pkgDir string) string {
	if pkgDir == "." {
		return "仓库根目录"
	}
	return pkgDir
}

func suggestSiblingFiles(candidates []string, limit int) string {
	if len(candidates) == 0 {
		return ""
	}
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	return "（如 " + strings.Join(candidates, "、") + "）"
}

func sortViolations(vs []Violation) {
	sort.Slice(vs, func(i, j int) bool {
		if vs[i].File != vs[j].File {
			return vs[i].File < vs[j].File
		}
		if vs[i].Line != vs[j].Line {
			return vs[i].Line < vs[j].Line
		}
		if vs[i].Col != vs[j].Col {
			return vs[i].Col < vs[j].Col
		}
		return vs[i].Code < vs[j].Code
	})
}

func checkPkgTwinCollisions(
	pp *parsedPkg,
	snap *Baseline,
	patchSymSet map[string]bool,
	recordOnly bool,
	violations *[]Violation,
) {
	baseDecls := make(map[string]string) // "recv.name" -> file
	for _, pf := range pp.files {
		if pf.isTest || pf.generated {
			continue
		}
		for _, decl := range pf.astFile.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Name != nil {
					baseDecls[qualifySym("", recvTypeName(d.Recv), d.Name.Name)] = pf.relPath
				}
			case *ast.GenDecl:
				if d.Tok == token.TYPE {
					for _, sp := range d.Specs {
						if ts, ok := sp.(*ast.TypeSpec); ok && ts.Name != nil {
							baseDecls[qualifySym("", "", ts.Name.Name)] = pf.relPath
						}
					}
				}
			}
		}
	}
	for _, pf := range pp.files {
		if pf.isTest || pf.generated {
			continue
		}
		for _, decl := range pf.astFile.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Name == nil {
				continue
			}
			m := twinSufRe.FindStringSubmatch(fn.Name.Name)
			if m == nil || m[1] == "" {
				continue
			}
			recv := recvTypeName(fn.Recv)
			baseKey := qualifySym("", recv, m[1])
			origFile, hasBase := baseDecls[baseKey]
			if !hasBase {
				continue
			}
			pos := pf.fset.Position(fn.Pos())
			if pf.isAllowed(pos.Line, CodeNaming) {
				continue
			}
			symKey := qualifySym(pp.relDir, recv, fn.Name.Name)
			snap.LegacyPatchSymbols = append(snap.LegacyPatchSymbols, symKey)
			if !recordOnly && !patchSymSet[symKey] {
				*violations = append(*violations, Violation{
					File:    pf.relPath,
					Line:    pos.Line,
					Col:     pos.Column,
					Code:    CodeNaming,
					Summary: fmt.Sprintf("同包内同时存在 %s 与新旧并存变体 %s（原定义位于 %s）", displaySym(recv, m[1]), displaySym(recv, fn.Name.Name), origFile),
					Rule:    "禁止在同包内并存 foo 与 fooNew/fooNext/fooV2/fooLegacy 双套实现（AGENTS.md: Clean replacement on requirement pivots）。",
					Remediation: fmt.Sprintf(
						"请直接原地更新 %s 的实现并删除过渡变体 %s，统一所有调用点。",
						displaySym(recv, m[1]), displaySym(recv, fn.Name.Name),
					),
				})
			}
		}
	}
}
