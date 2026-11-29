// Active spec: docs/specs/architecture-harness.md
package archlint

import (
	"bufio"
	"fmt"
	"go/ast"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	nearCapFileLines    = 850
	nearCapFuncLines    = 150
	nearCapStructFields = 38
	nearCapStructBools  = 5
	nearCapTestFileLines = 1500
)

var (
	datedSpecRe  = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}-.*\.md$`)
	specStatusRe = regexp.MustCompile(`(?im)^(?:- \*\*Status\*\*|Status|- \*\*状态\*\*|状态)\s*[:：]\s*(.+)$`)
	specDraftRe  = regexp.MustCompile(`(?i)^\s*(?:Draft|In Progress|草稿|进行中)\b`)
)

// RPCCandidate identifies a kongd control method literal with zero non-kongd Go references.
type RPCCandidate struct {
	File   string
	Line   int
	Method string
}

// NearCapItem flags a file, function, or struct approaching hard zero-tolerance caps.
type NearCapItem struct {
	Kind   string // "file", "func", "struct"
	Target string
	File   string
	Line   int
	Detail string
	Ratio  float64
}

// GCReport summarizes structural entropy hotspots and cleanup candidates across Kong.
type GCReport struct {
	DirtyFiles         []string
	UnreferencedRPCs   []RPCCandidate
	NearCapFiles       []NearCapItem
	NearCapFuncs       []NearCapItem
	NearCapStructs     []NearCapItem
	InFlightDatedSpecs []string
	LargeTestFiles     []NearCapItem
}

// BuildGCReport inspects concurrent dirty files, unreferenced kongd RPCs, near-cap
// files/functions/structs, and un-merged dated specs for scheduled garbage collection.
func BuildGCReport(rootDir string) (GCReport, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return GCReport{}, err
	}
	pkgs, err := loadRepoPackages(absRoot)
	if err != nil {
		return GCReport{}, err
	}

	var rep GCReport
	for f := range gitDirtyFiles(absRoot) {
		rep.DirtyFiles = append(rep.DirtyFiles, f)
	}
	sort.Strings(rep.DirtyFiles)

	rep.UnreferencedRPCs = collectUnreferencedRPCs(pkgs)
	collectNearCapItems(pkgs, &rep)
	rep.InFlightDatedSpecs = collectInFlightDatedSpecs(absRoot)
	return rep, nil
}

func collectUnreferencedRPCs(pkgs []*parsedPkg) []RPCCandidate {
	externalStrings := make(map[string]bool)
	var defined []RPCCandidate
	seenDefined := make(map[string]bool)

	for _, pp := range pkgs {
		inKongd := pp.relDir == "internal/kongd" || strings.HasPrefix(pp.relDir, "internal/kongd/")
		for _, pf := range pp.files {
			if pf.isTest || pf.generated {
				continue
			}
			isDispatchOrHelp := inKongd && (strings.Contains(pf.baseName, "_methods") || pf.baseName == "help.go" || pf.baseName == "translate_plugin_rpc.go")
			if !isDispatchOrHelp {
				ast.Inspect(pf.astFile, func(n ast.Node) bool {
					lit, ok := n.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						return true
					}
					if unq, err := strconv.Unquote(lit.Value); err == nil && unq != "" {
						externalStrings[unq] = true
					}
					return true
				})
				if !inKongd {
					continue
				}
			}
			if !inKongd {
				continue
			}
			ast.Inspect(pf.astFile, func(n ast.Node) bool {
				sw, ok := n.(*ast.SwitchStmt)
				if !ok {
					return true
				}
				tagIdent, ok := sw.Tag.(*ast.Ident)
				if !ok || tagIdent.Name != "method" || sw.Body == nil {
					return true
				}
				for _, stmt := range sw.Body.List {
					cc, ok := stmt.(*ast.CaseClause)
					if !ok {
						continue
					}
					for _, expr := range cc.List {
						lit, ok := expr.(*ast.BasicLit)
						if !ok || lit.Kind != token.STRING {
							continue
						}
						unq, err := strconv.Unquote(lit.Value)
						if err != nil || !isLikelyRPCMethodName(unq) || seenDefined[unq] {
							continue
						}
						seenDefined[unq] = true
						pos := pf.fset.Position(lit.Pos())
						defined = append(defined, RPCCandidate{
							File:   pf.relPath,
							Line:   pos.Line,
							Method: unq,
						})
					}
				}
				return true
			})
		}
	}

	var unused []RPCCandidate
	for _, cand := range defined {
		if !externalStrings[cand.Method] {
			unused = append(unused, cand)
		}
	}
	sort.Slice(unused, func(i, j int) bool {
		if unused[i].File != unused[j].File {
			return unused[i].File < unused[j].File
		}
		return unused[i].Line < unused[j].Line
	})
	return unused
}

func isLikelyRPCMethodName(s string) bool {
	if len(s) < 3 || !strings.Contains(s, ".") || strings.ContainsAny(s, " \t/:") {
		return false
	}
	return s[0] >= 'a' && s[0] <= 'z'
}

func collectNearCapItems(pkgs []*parsedPkg, rep *GCReport) {
	for _, pp := range pkgs {
		if pp.relDir == "internal/archlint" || strings.HasPrefix(pp.relDir, "cmd/") || strings.HasPrefix(pp.relDir, "script/") {
			continue
		}
		for _, pf := range pp.files {
			if pf.generated {
				continue
			}
			if pf.isTest {
				if pf.lineCount > nearCapTestFileLines {
					rep.LargeTestFiles = append(rep.LargeTestFiles, NearCapItem{
						Kind:   "test_file",
						Target: pf.relPath,
						File:   pf.relPath,
						Line:   1,
						Detail: fmt.Sprintf("%d/%d lines", pf.lineCount, nearCapTestFileLines),
						Ratio:  float64(pf.lineCount) / float64(nearCapTestFileLines),
					})
				}
				continue
			}
			if pf.lineCount >= nearCapFileLines {
				rep.NearCapFiles = append(rep.NearCapFiles, NearCapItem{
					Kind:   "file",
					Target: pf.relPath,
					File:   pf.relPath,
					Line:   1,
					Detail: fmt.Sprintf("%d/%d lines", pf.lineCount, DefaultMaxFileLines),
					Ratio:  float64(pf.lineCount) / float64(DefaultMaxFileLines),
				})
			}
			collectNearCapDecls(pp.relDir, pf, rep)
		}
	}
	sortNearCap := func(items []NearCapItem) {
		sort.Slice(items, func(i, j int) bool {
			if items[i].Ratio != items[j].Ratio {
				return items[i].Ratio > items[j].Ratio
			}
			return items[i].Target < items[j].Target
		})
	}
	sortNearCap(rep.NearCapFiles)
	sortNearCap(rep.NearCapFuncs)
	sortNearCap(rep.NearCapStructs)
	sortNearCap(rep.LargeTestFiles)
}

func collectNearCapDecls(pkgDir string, pf *parsedFile, rep *GCReport) {
	for _, decl := range pf.astFile.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Name == nil {
				continue
			}
			pos := pf.fset.Position(d.Pos())
			endPos := pf.fset.Position(d.End())
			fnLines := endPos.Line - pos.Line + 1
			if fnLines >= nearCapFuncLines {
				recv := recvTypeName(d.Recv)
				rep.NearCapFuncs = append(rep.NearCapFuncs, NearCapItem{
					Kind:   "func",
					Target: qualifySym(pkgDir, recv, d.Name.Name),
					File:   pf.relPath,
					Line:   pos.Line,
					Detail: fmt.Sprintf("%d/%d lines", fnLines, DefaultMaxFuncLines),
					Ratio:  float64(fnLines) / float64(DefaultMaxFuncLines),
				})
			}
		case *ast.GenDecl:
			if d.Tok != token.TYPE {
				continue
			}
			for _, sp := range d.Specs {
				ts, ok := sp.(*ast.TypeSpec)
				if !ok || ts.Name == nil {
					continue
				}
				pos := pf.fset.Position(ts.Pos())
				st, isStruct := ts.Type.(*ast.StructType)
				if !isStruct || st.Fields == nil || pf.isAllowed(pos.Line, CodeState) {
					continue
				}
				fields, bools, _ := countStructMetrics(st)
				if fields >= nearCapStructFields || bools >= nearCapStructBools {
					fRatio := float64(fields) / float64(DefaultMaxStructFields)
					bRatio := float64(bools) / float64(DefaultMaxStructBools)
					maxRatio := fRatio
					if bRatio > maxRatio {
						maxRatio = bRatio
					}
					rep.NearCapStructs = append(rep.NearCapStructs, NearCapItem{
						Kind:   "struct",
						Target: qualifySym(pkgDir, "", ts.Name.Name),
						File:   pf.relPath,
						Line:   pos.Line,
						Detail: fmt.Sprintf("fields=%d/%d bool=%d/%d", fields, DefaultMaxStructFields, bools, DefaultMaxStructBools),
						Ratio:  maxRatio,
					})
				}
			}
		}
	}
}

func collectInFlightDatedSpecs(absRoot string) []string {
	specDir := filepath.Join(absRoot, "docs", "specs")
	entries, err := os.ReadDir(specDir)
	if err != nil {
		return nil
	}
	var pending []string
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !datedSpecRe.MatchString(name) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(specDir, name))
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(strings.NewReader(string(raw)))
		var head []string
		for i := 0; i < 20 && sc.Scan(); i++ {
			head = append(head, sc.Text())
		}
		if m := specStatusRe.FindStringSubmatch(strings.Join(head, "\n")); m != nil && specDraftRe.MatchString(m[1]) {
			pending = append(pending, filepath.ToSlash(filepath.Join("docs/specs", name)))
		}
	}
	sort.Strings(pending)
	return pending
}

// FormatGCReport renders a concise structured entropy radar for cleanup runs.
func FormatGCReport(r GCReport) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "=== Kong Architecture GC & Entropy Radar ===\n")
	fmt.Fprintf(&sb, "\n1. Concurrent Dirty Files (%d, avoid touching without coordination):\n", len(r.DirtyFiles))
	printLimitedLines(&sb, r.DirtyFiles, 25)

	fmt.Fprintf(&sb, "\n2. Unreferenced kongd RPC Candidates (%d outside internal/kongd non-test code):\n", len(r.UnreferencedRPCs))
	if len(r.UnreferencedRPCs) == 0 {
		sb.WriteString("  (none)\n")
	} else {
		for i, c := range r.UnreferencedRPCs {
			if i >= 25 {
				fmt.Fprintf(&sb, "  ... (%d more)\n", len(r.UnreferencedRPCs)-25)
				break
			}
			fmt.Fprintf(&sb, "  - %-34s %s:%d\n", c.Method, c.File, c.Line)
		}
	}

	writeHotspots := func(title string, items []NearCapItem) {
		fmt.Fprintf(&sb, "\n%s (%d):\n", title, len(items))
		if len(items) == 0 {
			sb.WriteString("  (none)\n")
			return
		}
		for i, it := range items {
			if i >= 20 {
				fmt.Fprintf(&sb, "  ... (%d more)\n", len(items)-20)
				break
			}
			fmt.Fprintf(&sb, "  - %-28s %-38s %s:%d\n", it.Detail, it.Target, it.File, it.Line)
		}
	}
	writeHotspots("3. Near-Cap Files (>=850/1000 lines)", r.NearCapFiles)
	writeHotspots("4. Near-Cap Functions (>=150/180 lines)", r.NearCapFuncs)
	writeHotspots("5. Near-Cap Structs (>=38/45 fields or >=5/6 bools)", r.NearCapStructs)

	fmt.Fprintf(&sb, "\n6. In-Flight Dated Specs Pending Merge/Supersede (%d):\n", len(r.InFlightDatedSpecs))
	printLimitedLines(&sb, r.InFlightDatedSpecs, 25)

	writeHotspots("7. Oversized Test Files (>1500 lines)", r.LargeTestFiles)
	return strings.TrimRight(sb.String(), "\n")
}

func printLimitedLines(sb *strings.Builder, items []string, limit int) {
	if len(items) == 0 {
		sb.WriteString("  (none)\n")
		return
	}
	for i, it := range items {
		if i >= limit {
			fmt.Fprintf(sb, "  ... (%d more)\n", len(items)-limit)
			return
		}
		fmt.Fprintf(sb, "  - %s\n", it)
	}
}
