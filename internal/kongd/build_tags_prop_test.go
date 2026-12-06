//go:build !ios && !android

package kongd

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"
	"testing"
)

type propSourceFile struct {
	name       string
	declared   []string // package-level funcs, types, vars and consts
	unresolved []string // identifiers the file does not declare itself
}

func propParsePackageSources(t *testing.T) []propSourceFile {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	fset := token.NewFileSet()
	var files []propSourceFile
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		src := propSourceFile{name: name}
		for _, decl := range parsed.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil && d.Name.Name != "init" && d.Name.Name != "_" {
					src.declared = append(src.declared, d.Name.Name)
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						src.declared = append(src.declared, s.Name.Name)
					case *ast.ValueSpec:
						for _, n := range s.Names {
							if n.Name != "_" {
								src.declared = append(src.declared, n.Name)
							}
						}
					}
				}
			}
		}
		for _, ident := range parsed.Unresolved {
			src.unresolved = append(src.unresolved, ident.Name)
		}
		files = append(files, src)
	}
	return files
}

// Domain: every non-test source file of this package, under each of 15 build
// configurations (GOOS in darwin, linux, windows, ios, android on arm64, times
// the tag sets none, kong_core, kong_no_tailscale). For each configuration the
// files the go tool would select must form a closed set: every package-level
// name a selected file uses is declared by exactly one selected file.
//
// This is the rule behind 0a90c08c (shared types left in desktop-only files),
// 5521142c (a file a commit depended on was missing) and the two files that
// lacked the "!ios && !android" constraint: a file compiled for a target must
// not lean on a declaration that target does not compile. The check is
// syntactic (it sees names, not methods or types of expressions), so it is a
// proof of name closure only; the compiler remains the full check.
func TestProof_BuildConfigurationsSelectClosedFileSets(t *testing.T) {
	files := propParsePackageSources(t)
	declaredAnywhere := map[string]bool{}
	for _, f := range files {
		for _, name := range f.declared {
			declaredAnywhere[name] = true
		}
	}
	var problems []string
	for _, goos := range []string{"darwin", "linux", "windows", "ios", "android"} {
		for _, tags := range [][]string{nil, {"kong_core"}, {"kong_no_tailscale"}} {
			ctx := build.Default
			ctx.GOOS, ctx.GOARCH, ctx.CgoEnabled, ctx.BuildTags = goos, "arm64", true, tags
			config := fmt.Sprintf("%s%v", goos, tags)

			declaredBy := map[string][]string{}
			var selected []propSourceFile
			for _, f := range files {
				match, err := ctx.MatchFile(".", f.name)
				if err != nil {
					t.Fatalf("match %s for %s: %v", f.name, config, err)
				}
				if !match {
					continue
				}
				selected = append(selected, f)
				for _, name := range f.declared {
					declaredBy[name] = append(declaredBy[name], f.name)
				}
			}
			if len(selected) == 0 {
				t.Fatalf("%s selects no files; the check would be vacuous", config)
			}
			for name, owners := range declaredBy {
				if len(owners) > 1 {
					problems = append(problems, fmt.Sprintf("%s: %s declared twice (%s)", config, name, strings.Join(owners, ", ")))
				}
			}
			for _, f := range selected {
				seen := map[string]bool{}
				for _, name := range f.unresolved {
					if seen[name] || !declaredAnywhere[name] || len(declaredBy[name]) > 0 {
						continue
					}
					seen[name] = true
					problems = append(problems, fmt.Sprintf("%s: %s uses %s, which no file selected for this target declares", config, f.name, name))
				}
			}
		}
	}
	sort.Strings(problems)
	if len(problems) > 0 {
		t.Fatalf("%d build-constraint problems:\n%s", len(problems), strings.Join(problems, "\n"))
	}
}
