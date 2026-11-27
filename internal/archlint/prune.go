package archlint

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

type byteSpan struct {
	start int
	end   int
}

// PruneResult summarizes an automated multi-pass ARCH-DEAD cleanup run.
type PruneResult struct {
	Passes         int
	RemovedSymbols int
	TouchedFiles   int
}

// PruneDeadSymbols iteratively removes 0-caller ARCH-DEAD functions, methods, and
// types (including cascading helper functions that become unreferenced after outer
// dead callers are removed) and strips newly unused imports.
// When skipDirty is true, pre-existing modified files in git working tree are skipped.
func PruneDeadSymbols(rootDir string, pkgFilters []string, skipDirty bool) (PruneResult, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return PruneResult{}, err
	}

	var preDirty map[string]bool
	if skipDirty {
		preDirty = gitDirtyFiles(absRoot)
	}

	touched := make(map[string]bool)
	var res PruneResult

	for pass := 1; pass <= 6; pass++ {
		allViolations, cErr := CheckRepo(Options{
			RootDir:    absRoot,
			PkgFilters: pkgFilters,
		})
		if cErr != nil {
			return res, cErr
		}

		byFile := make(map[string][]Violation)
		for _, v := range allViolations {
			if v.Code != CodeDead {
				continue
			}
			if preDirty[v.File] {
				continue
			}
			byFile[v.File] = append(byFile[v.File], v)
		}
		if len(byFile) == 0 {
			break
		}

		res.Passes = pass
		passRemoved := 0
		pkgNameCache := make(map[string]string)

		files := make([]string, 0, len(byFile))
		for f := range byFile {
			files = append(files, f)
		}
		sort.Strings(files)

		for _, relFile := range files {
			fullPath := filepath.Join(absRoot, filepath.FromSlash(relFile))
			removed, pErr := pruneDeadInFile(absRoot, fullPath, byFile[relFile], pkgNameCache)
			if pErr != nil {
				return res, fmt.Errorf("prune %s: %w", relFile, pErr)
			}
			if removed > 0 {
				passRemoved += removed
				res.RemovedSymbols += removed
				touched[relFile] = true
			}
		}
		if passRemoved == 0 {
			break
		}
	}

	res.TouchedFiles = len(touched)
	return res, nil
}

func pruneDeadInFile(absRoot, fullPath string, targets []Violation, pkgNameCache map[string]string) (int, error) {
	src, err := os.ReadFile(fullPath)
	if err != nil {
		return 0, err
	}
	fset := token.NewFileSet()
	af, err := parser.ParseFile(fset, fullPath, src, parser.ParseComments)
	if err != nil {
		return 0, err
	}

	targetLines := make(map[int]bool, len(targets))
	for _, t := range targets {
		targetLines[t.Line] = true
	}

	beforePkgUses := selectorPkgCounts(af)
	var spans []byteSpan

	for _, decl := range af.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			pos := fset.Position(d.Pos())
			if !targetLines[pos.Line] {
				continue
			}
			startOff := fset.Position(d.Pos()).Offset
			if d.Doc != nil {
				docOff := fset.Position(d.Doc.Pos()).Offset
				if docOff < startOff {
					startOff = docOff
				}
			}
			endOff := fset.Position(d.End()).Offset
			spans = append(spans, byteSpan{start: startOff, end: endOff})

		case *ast.GenDecl:
			if d.Tok != token.TYPE {
				continue
			}
			var matchedSpecs []*ast.TypeSpec
			for _, sp := range d.Specs {
				ts, ok := sp.(*ast.TypeSpec)
				if !ok {
					continue
				}
				if targetLines[fset.Position(ts.Pos()).Line] || targetLines[fset.Position(d.Pos()).Line] {
					matchedSpecs = append(matchedSpecs, ts)
				}
			}
			if len(matchedSpecs) == 0 {
				continue
			}
			if len(matchedSpecs) == len(d.Specs) {
				startOff := fset.Position(d.Pos()).Offset
				if d.Doc != nil {
					docOff := fset.Position(d.Doc.Pos()).Offset
					if docOff < startOff {
						startOff = docOff
					}
				}
				endOff := fset.Position(d.End()).Offset
				spans = append(spans, byteSpan{start: startOff, end: endOff})
			} else {
				for _, ts := range matchedSpecs {
					startOff := fset.Position(ts.Pos()).Offset
					if ts.Doc != nil {
						docOff := fset.Position(ts.Doc.Pos()).Offset
						if docOff < startOff {
							startOff = docOff
						}
					}
					endOff := fset.Position(ts.End()).Offset
					if ts.Comment != nil && fset.Position(ts.Comment.End()).Offset > endOff {
						endOff = fset.Position(ts.Comment.End()).Offset
					}
					spans = append(spans, byteSpan{start: startOff, end: endOff})
				}
			}
		}
	}

	if len(spans) == 0 {
		return 0, nil
	}

	sort.Slice(spans, func(i, j int) bool { return spans[i].start > spans[j].start })
	out := bytes.Clone(src)
	for _, sp := range spans {
		end := sp.end
		for end < len(out) && (out[end] == ' ' || out[end] == '\t') {
			end++
		}
		if end < len(out) && out[end] == '\n' {
			end++
		}
		out = append(out[:sp.start], out[end:]...)
	}

	out, err = pruneDroppedImports(absRoot, fullPath, out, beforePkgUses, pkgNameCache)
	if err != nil {
		return 0, err
	}
	formatted, err := format.Source(out)
	if err != nil {
		return 0, fmt.Errorf("gofmt failed: %w", err)
	}
	if err := os.WriteFile(fullPath, formatted, 0o644); err != nil {
		return 0, err
	}
	return len(spans), nil
}

func selectorPkgCounts(af *ast.File) map[string]int {
	counts := make(map[string]int)
	for _, decl := range af.Decls {
		if gd, ok := decl.(*ast.GenDecl); ok && gd.Tok == token.IMPORT {
			continue
		}
		ast.Inspect(decl, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok {
				counts[id.Name]++
			}
			return true
		})
	}
	return counts
}

func resolveImportPkgName(absRoot, impPath string, cache map[string]string) string {
	if cached, ok := cache[impPath]; ok {
		return cached
	}
	cmd := exec.Command("go", "list", "-f", "{{.Name}}", impPath)
	cmd.Dir = absRoot
	if out, err := cmd.Output(); err == nil {
		if name := strings.TrimSpace(string(out)); name != "" {
			cache[impPath] = name
			return name
		}
	}
	base := filepath.Base(impPath)
	if len(base) >= 2 && base[0] == 'v' && base[1] >= '0' && base[1] <= '9' {
		base = filepath.Base(filepath.Dir(impPath))
	}
	base = strings.TrimPrefix(base, "go-")
	cache[impPath] = base
	return base
}

func pruneDroppedImports(absRoot, fullPath string, src []byte, beforeUses map[string]int, cache map[string]string) ([]byte, error) {
	fset := token.NewFileSet()
	af, err := parser.ParseFile(fset, fullPath, src, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	afterUses := selectorPkgCounts(af)

	droppedIdents := make(map[string]bool)
	for ident, prevCount := range beforeUses {
		if prevCount > 0 && afterUses[ident] == 0 {
			droppedIdents[ident] = true
		}
	}
	if len(droppedIdents) == 0 {
		return src, nil
	}

	var spans []byteSpan
	for _, decl := range af.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.IMPORT {
			continue
		}
		var removeSpecs []*ast.ImportSpec
		for _, sp := range gd.Specs {
			imp, ok := sp.(*ast.ImportSpec)
			if !ok {
				continue
			}
			var localName string
			if imp.Name != nil {
				if imp.Name.Name == "_" || imp.Name.Name == "." {
					continue
				}
				localName = imp.Name.Name
			} else {
				impPath := strings.Trim(imp.Path.Value, `"`)
				localName = resolveImportPkgName(absRoot, impPath, cache)
			}
			if droppedIdents[localName] && afterUses[localName] == 0 {
				removeSpecs = append(removeSpecs, imp)
			}
		}
		if len(removeSpecs) == 0 {
			continue
		}
		if len(removeSpecs) == len(gd.Specs) {
			spans = append(spans, byteSpan{
				start: fset.Position(gd.Pos()).Offset,
				end:   fset.Position(gd.End()).Offset,
			})
		} else {
			for _, imp := range removeSpecs {
				startOff := fset.Position(imp.Pos()).Offset
				endOff := fset.Position(imp.End()).Offset
				if imp.Comment != nil && fset.Position(imp.Comment.End()).Offset > endOff {
					endOff = fset.Position(imp.Comment.End()).Offset
				}
				spans = append(spans, byteSpan{start: startOff, end: endOff})
			}
		}
	}
	if len(spans) == 0 {
		return src, nil
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].start > spans[j].start })
	out := bytes.Clone(src)
	for _, sp := range spans {
		end := sp.end
		for end < len(out) && (out[end] == ' ' || out[end] == '\t') {
			end++
		}
		if end < len(out) && out[end] == '\n' {
			end++
		}
		out = append(out[:sp.start], out[end:]...)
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
		if pathPart != "" {
			dirty[filepath.ToSlash(pathPart)] = true
		}
	}
	return dirty
}
