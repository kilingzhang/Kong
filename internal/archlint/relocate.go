package archlint

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type importReq struct {
	alias string // empty if default package name
	path  string
}

// RelocateResult summarizes an automated ARCH-TEST-ONLY relocation pass.
type RelocateResult struct {
	Passes        int
	MovedSymbols  int
	KeptOSHelpers int
	PrunedDead    int
}

// RelocateTestOnlySymbols moves non-build-tagged ARCH-TEST-ONLY functions, methods,
// and types out of production .go files into same-package *_test.go files (copying
// required imports and stripping dropped production imports), and marks OS-split
// test helpers with reasoned //archlint:keep comments.
func RelocateTestOnlySymbols(rootDir string, pkgFilters []string) (RelocateResult, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return RelocateResult{}, err
	}

	var res RelocateResult
	pkgNameCache := make(map[string]string)

	for pass := 1; pass <= 6; pass++ {
		allViolations, cErr := CheckRepo(Options{
			RootDir:    absRoot,
			Baseline:   NewEmptyBaseline(),
			PkgFilters: pkgFilters,
		})
		if cErr != nil {
			return res, cErr
		}

		byFile := make(map[string][]Violation)
		for _, v := range allViolations {
			if v.Code == CodeTestOnly {
				byFile[v.File] = append(byFile[v.File], v)
			}
		}
		if len(byFile) == 0 {
			break
		}

		res.Passes = pass
		passChanged := 0

		files := make([]string, 0, len(byFile))
		for f := range byFile {
			files = append(files, f)
		}
		sort.Strings(files)

		for _, relFile := range files {
			moved, kept, rErr := relocateFileTestOnly(absRoot, relFile, byFile[relFile], pkgNameCache)
			if rErr != nil {
				return res, fmt.Errorf("relocate %s: %w", relFile, rErr)
			}
			res.MovedSymbols += moved
			res.KeptOSHelpers += kept
			passChanged += moved + kept
		}

		pruned, pErr := PruneDeadSymbols(absRoot, pkgFilters, false)
		if pErr != nil {
			return res, pErr
		}
		res.PrunedDead += pruned.RemovedSymbols
		passChanged += pruned.RemovedSymbols

		if passChanged == 0 {
			break
		}
	}

	return res, nil
}

func isOSSplitOrTaggedFile(relFile string, af *ast.File, fset *token.FileSet) bool {
	lower := strings.ToLower(filepath.Base(relFile))
	for _, suf := range osFileSuffixes {
		if strings.HasSuffix(lower, suf) {
			return true
		}
	}
	for _, cg := range af.Comments {
		for _, c := range cg.List {
			if fset.Position(c.Pos()).Line <= 10 {
				txt := strings.TrimSpace(c.Text)
				if strings.HasPrefix(txt, "//go:build ") || strings.HasPrefix(txt, "// +build ") {
					return true
				}
			}
		}
	}
	return false
}

func relocateFileTestOnly(absRoot, relFile string, targets []Violation, pkgNameCache map[string]string) (moved int, kept int, err error) {
	fullPath := filepath.Join(absRoot, filepath.FromSlash(relFile))
	src, err := os.ReadFile(fullPath)
	if err != nil {
		return 0, 0, err
	}
	fset := token.NewFileSet()
	af, err := parser.ParseFile(fset, fullPath, src, parser.ParseComments)
	if err != nil {
		return 0, 0, err
	}

	targetLines := make(map[int]bool, len(targets))
	for _, t := range targets {
		targetLines[t.Line] = true
	}

	// OS-specific files cannot drop symbols into an untagged *_test.go without breaking other OS builds.
	if isOSSplitOrTaggedFile(relFile, af, fset) {
		var insertOffsets []int
		for _, decl := range af.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if targetLines[fset.Position(d.Pos()).Line] {
					insertOffsets = append(insertOffsets, fset.Position(d.Pos()).Offset)
				}
			case *ast.GenDecl:
				if d.Tok == token.TYPE {
					for _, sp := range d.Specs {
						ts, ok := sp.(*ast.TypeSpec)
						if ok && (targetLines[fset.Position(ts.Pos()).Line] || targetLines[fset.Position(d.Pos()).Line]) {
							insertOffsets = append(insertOffsets, fset.Position(d.Pos()).Offset)
							break
						}
					}
				}
			}
		}
		if len(insertOffsets) == 0 {
			return 0, 0, nil
		}
		sort.Sort(sort.Reverse(sort.IntSlice(insertOffsets)))
		out := bytes.Clone(src)
		note := []byte("//archlint:keep platform-specific helper invoked by package tests\n")
		for _, off := range insertOffsets {
			out = append(out[:off], append(note, out[off:]...)...)
		}
		formatted, fErr := format.Source(out)
		if fErr != nil {
			return 0, 0, fErr
		}
		if wErr := os.WriteFile(fullPath, formatted, 0o644); wErr != nil {
			return 0, 0, wErr
		}
		return 0, len(insertOffsets), nil
	}

	// Build map of local import ident -> importReq from source file.
	fileImports := make(map[string]importReq)
	for _, imp := range af.Imports {
		impPath := strings.Trim(imp.Path.Value, `"`)
		var localIdent, alias string
		if imp.Name != nil {
			if imp.Name.Name == "_" || imp.Name.Name == "." {
				continue
			}
			localIdent = imp.Name.Name
			alias = imp.Name.Name
		} else {
			localIdent = resolveImportPkgName(absRoot, impPath, pkgNameCache)
		}
		fileImports[localIdent] = importReq{alias: alias, path: impPath}
	}

	beforePkgUses := selectorPkgCounts(af)
	var removeSpans []byteSpan
	var snippets []string
	neededImports := make(map[string]importReq)

	collectNodeImports := func(n ast.Node) {
		ast.Inspect(n, func(sub ast.Node) bool {
			sel, ok := sub.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok {
				if req, exists := fileImports[id.Name]; exists {
					neededImports[req.alias+":"+req.path] = req
				}
			}
			return true
		})
	}

	for _, decl := range af.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			pos := fset.Position(d.Pos())
			if !targetLines[pos.Line] {
				continue
			}
			startOff := pos.Offset
			if d.Doc != nil && fset.Position(d.Doc.Pos()).Offset < startOff {
				startOff = fset.Position(d.Doc.Pos()).Offset
			}
			endOff := fset.Position(d.End()).Offset
			snippets = append(snippets, string(src[startOff:endOff]))
			removeSpans = append(removeSpans, byteSpan{start: startOff, end: endOff})
			collectNodeImports(d)

		case *ast.GenDecl:
			if d.Tok != token.TYPE {
				continue
			}
			var matched []*ast.TypeSpec
			for _, sp := range d.Specs {
				ts, ok := sp.(*ast.TypeSpec)
				if ok && (targetLines[fset.Position(ts.Pos()).Line] || targetLines[fset.Position(d.Pos()).Line]) {
					matched = append(matched, ts)
				}
			}
			if len(matched) == 0 {
				continue
			}
			if len(matched) == len(d.Specs) {
				startOff := fset.Position(d.Pos()).Offset
				if d.Doc != nil && fset.Position(d.Doc.Pos()).Offset < startOff {
					startOff = fset.Position(d.Doc.Pos()).Offset
				}
				endOff := fset.Position(d.End()).Offset
				snippets = append(snippets, string(src[startOff:endOff]))
				removeSpans = append(removeSpans, byteSpan{start: startOff, end: endOff})
				collectNodeImports(d)
			} else {
				for _, ts := range matched {
					tsStart := fset.Position(ts.Pos()).Offset
					specStart := tsStart
					if ts.Doc != nil && fset.Position(ts.Doc.Pos()).Offset < specStart {
						specStart = fset.Position(ts.Doc.Pos()).Offset
					}
					tsEnd := fset.Position(ts.End()).Offset
					var docPrefix string
					if specStart < tsStart {
						docPrefix = string(src[specStart:tsStart])
					}
					snippets = append(snippets, docPrefix+"type "+string(src[tsStart:tsEnd]))
					endRemove := tsEnd
					if ts.Comment != nil && fset.Position(ts.Comment.End()).Offset > endRemove {
						endRemove = fset.Position(ts.Comment.End()).Offset
					}
					removeSpans = append(removeSpans, byteSpan{start: specStart, end: endRemove})
					collectNodeImports(ts)
				}
			}
		}
	}

	if len(removeSpans) == 0 {
		return 0, 0, nil
	}

	destTestPath, err := chooseDestTestFile(filepath.Dir(fullPath), filepath.Base(fullPath), af.Name.Name)
	if err != nil {
		return 0, 0, err
	}
	if err := appendSnippetsToTestFile(absRoot, destTestPath, af.Name.Name, neededImports, snippets, pkgNameCache); err != nil {
		return 0, 0, err
	}

	sort.Slice(removeSpans, func(i, j int) bool { return removeSpans[i].start > removeSpans[j].start })
	out := bytes.Clone(src)
	for _, sp := range removeSpans {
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
		return 0, 0, err
	}
	formatted, err := format.Source(out)
	if err != nil {
		return 0, 0, fmt.Errorf("gofmt source %s: %w", relFile, err)
	}
	if err := os.WriteFile(fullPath, formatted, 0o644); err != nil {
		return 0, 0, err
	}
	return len(removeSpans), 0, nil
}

func chooseDestTestFile(dir, prodBase, pkgName string) (string, error) {
	stem := strings.TrimSuffix(prodBase, ".go")
	cand := filepath.Join(dir, stem+"_test.go")
	if patchFileRe.MatchString(filepath.Base(cand)) {
		cand = filepath.Join(dir, "helpers_test.go")
	}
	if raw, err := os.ReadFile(cand); err == nil {
		fset := token.NewFileSet()
		if taf, pErr := parser.ParseFile(fset, cand, raw, parser.ParseComments); pErr == nil {
			if taf.Name.Name == pkgName && !isOSSplitOrTaggedFile(cand, taf, fset) {
				return cand, nil
			}
		}
		return filepath.Join(dir, "helpers_test.go"), nil
	}
	return cand, nil
}

func appendSnippetsToTestFile(
	absRoot, testPath, pkgName string,
	needed map[string]importReq,
	snippets []string,
	pkgNameCache map[string]string,
) error {
	var existing []byte
	raw, err := os.ReadFile(testPath)
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		existing = []byte("package " + pkgName + "\n")
	} else {
		existing = raw
	}

	fset := token.NewFileSet()
	taf, err := parser.ParseFile(fset, testPath, existing, parser.ParseComments)
	if err != nil {
		return err
	}

	presentByIdent := make(map[string]string) // localIdent -> importPath
	presentPaths := make(map[string]bool)
	for _, imp := range taf.Imports {
		p := strings.Trim(imp.Path.Value, `"`)
		presentPaths[p] = true
		if imp.Name != nil && imp.Name.Name != "_" && imp.Name.Name != "." {
			presentByIdent[imp.Name.Name] = p
		} else {
			presentByIdent[resolveImportPkgName(absRoot, p, pkgNameCache)] = p
		}
	}

	var missing []importReq
	for _, req := range needed {
		localIdent := req.alias
		if localIdent == "" {
			localIdent = resolveImportPkgName(absRoot, req.path, pkgNameCache)
		}
		if existingPath, ok := presentByIdent[localIdent]; ok && existingPath == req.path {
			continue
		}
		if req.alias == "" && presentPaths[req.path] {
			continue
		}
		missing = append(missing, req)
	}
	sort.Slice(missing, func(i, j int) bool { return missing[i].path < missing[j].path })

	var outBuf bytes.Buffer
	if len(missing) > 0 {
		var impLines strings.Builder
		impLines.WriteString("\nimport (\n")
		for _, m := range missing {
			if m.alias != "" {
				fmt.Fprintf(&impLines, "\t%s %q\n", m.alias, m.path)
			} else {
				fmt.Fprintf(&impLines, "\t%q\n", m.path)
			}
		}
		impLines.WriteString(")\n")
		pkgEnd := fset.Position(taf.Name.End()).Offset
		for pkgEnd < len(existing) && existing[pkgEnd] != '\n' {
			pkgEnd++
		}
		if pkgEnd < len(existing) {
			pkgEnd++
		}
		outBuf.Write(existing[:pkgEnd])
		outBuf.WriteString(impLines.String())
		outBuf.Write(existing[pkgEnd:])
	} else {
		outBuf.Write(existing)
	}

	outBuf.WriteString("\n")
	for _, s := range snippets {
		outBuf.WriteString(s)
		outBuf.WriteString("\n\n")
	}

	formatted, err := format.Source(outBuf.Bytes())
	if err != nil {
		return fmt.Errorf("gofmt test %s: %w", testPath, err)
	}
	return os.WriteFile(testPath, formatted, 0o644)
}
