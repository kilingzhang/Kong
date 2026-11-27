// Active spec: docs/specs/architecture-harness.md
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
	"strings"
	"sync"
)

// Zero-tolerance thresholds enforced uniformly across all files, functions, and structs.
const (
	DefaultMaxFileLines    = 1000
	DefaultMaxFuncLines    = 180
	DefaultMaxFuncParams   = 7
	DefaultMaxStructFields = 45
	DefaultMaxStructBools  = 6
	DefaultMaxStructSyncs  = 2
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

	// Only narrow boundary/lifecycle rules may use inline //archlint:allow;
	// structural, layering, naming, size, param, wrapper, orphan-pkg, and driver-bypass
	// invariants are non-bypassable.
	allowableDirectiveCodes = map[string]bool{
		CodeGlobalMap: true,
		CodeState:     true,
		CodeTCC:       true,
		CodeSubproc:   true,
		CodeDead:      true,
		CodeTestOnly:  true,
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
// Tier 0 (Protocol / Leaf) -> Tier 1 (Shared Infra) -> Tier 2 (Domain Services) -> Tier 3 (Daemon kongd) -> Tier 4 (Host / CLI / Client Bridges) -> Tier 5 (Root UI).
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
	badDirect []Violation             // malformed or disallowed //archlint: directives
}

type parsedPkg struct {
	relDir        string
	cleanProdList []string
	cleanTestList []string
	files         []*parsedFile
}

// Options configures a repository architecture check.
type Options struct {
	RootDir    string
	PkgFilters []string // optional repo-relative package dirs; empty checks whole repo
}

// CheckRepo evaluates zero-exemption architectural invariants across the repository.
func CheckRepo(opts Options) ([]Violation, error) {
	pkgs, err := loadRepoPackages(opts.RootDir)
	if err != nil {
		return nil, err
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
	violations := evaluate(pkgs, filter)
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
		pkgDir := filepath.ToSlash(filepath.Dir(filepath.ToSlash(rel)))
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
				pp, pErr := parsePkgFiles(absRoot, dir, dirFiles[dir])
				if pErr != nil {
					errOnce.Do(func() { parseErr = pErr })
					continue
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

func parsePkgFiles(absRoot, dir string, paths []string) (*parsedPkg, error) {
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
			return nil, fmt.Errorf("parse %s: %w", relSlash, pErr)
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
	return pp, nil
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
				continue
			}
			if strings.HasPrefix(txt, "//archlint:allow") {
				rest := strings.TrimSpace(strings.TrimPrefix(txt, "//archlint:allow"))
				fields := strings.Fields(rest)
				if len(fields) < 2 {
					bad = append(bad, Violation{
						File:        relPath,
						Line:        pos.Line,
						Col:         pos.Column,
						Code:        CodeDirective,
						Summary:     "//archlint:allow 格式不完整（需同时提供规则编码与豁免原因）",
						Rule:        "豁免注释必须明确指定单个可豁免规则编码（如 ARCH-TCC）及客观原因。",
						Remediation: "请改为 `//archlint:allow <RULE-CODE> <具体原因>`，或按原规则提示重构代码。",
					})
					continue
				}
				code := fields[0]
				if !allowableDirectiveCodes[code] {
					bad = append(bad, Violation{
						File:        relPath,
						Line:        pos.Line,
						Col:         pos.Column,
						Code:        CodeDirective,
						Summary:     fmt.Sprintf("//archlint:allow 禁止豁免结构性规则 %s", code),
						Rule:        "分层依赖（ARCH-LAYER）、领域命名（ARCH-NAMING）、代码体积（ARCH-SIZE）、参数数量（ARCH-PARAMS）、透传包装（ARCH-WRAPPER）、孤立子包（ARCH-ORPHAN-PKG）与驱动边界（ARCH-DRIVER-BYPASS）属于不可豁免的不变量，禁止用行内注释绕过。",
						Remediation: "请删除该 //archlint:allow 注释，直接按对应规则拆分文件或函数、封装参数结构体、重命名文件或解除反向依赖。",
					})
					continue
				}
				for _, ln := range []int{pos.Line, pos.Line + 1} {
					if allowCode[ln] == nil {
						allowCode[ln] = make(map[string]bool)
					}
					allowCode[ln][code] = true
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

func evaluate(pkgs []*parsedPkg, pkgFilter map[string]bool) []Violation {
	var violations []Violation

	internalProdImporters := make(map[string]int)
	internalDirs := make(map[string]*parsedPkg)
	for _, pp := range pkgs {
		if strings.HasPrefix(pp.relDir, "internal/") {
			internalDirs[pp.relDir] = pp
		}
		for _, pf := range pp.files {
			if pf.isTest {
				continue
			}
			for _, imp := range pf.astFile.Imports {
				impPath := strings.Trim(imp.Path.Value, `"`)
				if strings.HasPrefix(impPath, "kong/internal/") {
					internalProdImporters[strings.TrimPrefix(impPath, "kong/")]++
				}
			}
		}
	}

	if len(pkgFilter) == 0 {
		violations = append(violations, checkOrphanInternalPkgs(internalDirs, internalProdImporters)...)
	}

	for _, pp := range pkgs {
		if pp.relDir == "internal/archlint" || (len(pkgFilter) > 0 && !pkgFilter[pp.relDir]) {
			continue
		}
		for _, pf := range pp.files {
			violations = append(violations, pf.badDirect...)
			if pf.generated {
				continue
			}
			checkFileInvariants(pp, pf, &violations)
		}
		if !strings.HasPrefix(pp.relDir, "cmd/") && !strings.HasPrefix(pp.relDir, "script/") {
			checkPkgDeadSymbols(pp, &violations)
			checkPkgTwinCollisions(pp, &violations)
		}
	}
	return violations
}

func checkOrphanInternalPkgs(internalDirs map[string]*parsedPkg, prodImporters map[string]int) []Violation {
	var violations []Violation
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
		if !hasProdGo || prodImporters[dir] > 0 {
			continue
		}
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
	return violations
}

func checkFileInvariants(pp *parsedPkg, pf *parsedFile, violations *[]Violation) {
	if patchFileRe.MatchString(pf.baseName) {
		candidates := pp.cleanProdList
		if pf.isTest {
			candidates = pp.cleanTestList
		}
		*violations = append(*violations, Violation{
			File:    pf.relPath,
			Line:    1,
			Col:     1,
			Code:    CodeNaming,
			Summary: fmt.Sprintf("禁止按里程碑、批次、组号或单次缺陷症状命名文件 %q", pf.baseName),
			Rule:    "文件必须按产品或技术业务域组织，严禁使用 *_m2.go、*_batch1_*.go、group6_*、*_v2.go、*_fixes_test.go、*compat* 等临时命名（AGENTS.md: Domain-owned files and naming）。",
			Remediation: fmt.Sprintf(
				"请将该文件中的代码合并至同目录所属业务域文件%s，或以清晰的业务域名词重命名文件并删除当前批次文件。",
				suggestSiblingFiles(candidates, 5),
			),
		})
	}
	if pf.isTest {
		return
	}

	checkFileLayering(pp.relDir, pf, violations)

	if pf.lineCount > DefaultMaxFileLines {
		*violations = append(*violations, Violation{
			File:    pf.relPath,
			Line:    1,
			Col:     1,
			Code:    CodeSize,
			Summary: fmt.Sprintf("文件 %s 行数超标（%d 行 > 上限 %d 行）", pf.relPath, pf.lineCount, DefaultMaxFileLines),
			Rule:    fmt.Sprintf("单个生产 Go 文件行数上限为 %d 行，确保模块可局部阅读与维护。", DefaultMaxFileLines),
			Remediation: fmt.Sprintf(
				"请按子职责将 %s 拆分为多个职责清晰的业务域文件（每个不超过 %d 行）。",
				pf.relPath, DefaultMaxFileLines,
			),
		})
	}

	if isPassThroughWrapperFile(pf) {
		*violations = append(*violations, Violation{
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

	checkFileDecls(pf, violations)
}

func checkFileLayering(pkgDir string, pf *parsedFile, violations *[]Violation) {
	srcTier, srcName, ok := packageTier(pkgDir)
	if !ok {
		return
	}
	const layerRule = "依赖方向必须严格单向：Tier-0 (kongproto/Leaf) -> Tier-1 (Shared Infra) -> Tier-2 (Domain Services) -> Tier-3 (kongd) -> Tier-4 (Host/CLI/Bridges) -> Tier-5 (Root UI)。"
	for _, imp := range pf.astFile.Imports {
		impPath := strings.Trim(imp.Path.Value, `"`)
		if !strings.HasPrefix(impPath, "kong/") {
			continue
		}
		pos := pf.fset.Position(imp.Pos())
		targetRel := strings.TrimPrefix(impPath, "kong/")

		if pkgDir == "internal/kongproto" {
			*violations = append(*violations, Violation{
				File:        pf.relPath,
				Line:        pos.Line,
				Col:         pos.Column,
				Code:        CodeLayer,
				Summary:     fmt.Sprintf("协议层包 internal/kongproto 禁止反向导入内部包 %q", impPath),
				Rule:        layerRule,
				Remediation: "请将共享常量、错误码或协议数据结构移到 internal/kongproto 中定义，删除对上层包的导入。",
			})
			continue
		}

		dstTier, dstName, dstOK := packageTier(targetRel)
		if !dstOK || dstTier <= srcTier {
			continue
		}
		*violations = append(*violations, Violation{
			File:    pf.relPath,
			Line:    pos.Line,
			Col:     pos.Column,
			Code:    CodeLayer,
			Summary: fmt.Sprintf("跨层反向依赖：%s (%s) 禁止导入上层包 %s (%s)", pkgDir, srcName, targetRel, dstName),
			Rule:    layerRule,
			Remediation: fmt.Sprintf(
				"请通过接口注入回调，或将双方共用的类型与纯函数抽到 Tier-%d 及以下的独立包（如 internal/kongproto 或基础组件包），解除 %s 对 %s 的反向引用。",
				srcTier, pkgDir, targetRel,
			),
		})
	}
}
