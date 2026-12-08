package archlint

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// CodeMethod flags RPC method names that kongproto's method table does not declare.
const CodeMethod = "ARCH-METHOD"

const methodTableFile = "internal/kongproto/methods_table.go"

var (
	methodShapeRe  = regexp.MustCompile(`^[a-z][a-z_]*(\.[a-z][a-zA-Z0-9_]*)+$`)
	methodCallerRe = regexp.MustCompile(`^(Call|call)|RPC`)
)

// methodTable holds the declared method names and their first path segments.
type methodTable struct {
	names    map[string]bool
	prefixes map[string]bool
}

// loadMethodTable reads the declared method names from kongproto's table.
func loadMethodTable(rootDir string) (methodTable, bool) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filepath.Join(rootDir, methodTableFile), nil, 0)
	if err != nil {
		return methodTable{}, false
	}
	t := methodTable{names: map[string]bool{}, prefixes: map[string]bool{}}
	ast.Inspect(f, func(n ast.Node) bool {
		kv, ok := n.(*ast.KeyValueExpr)
		if !ok {
			return true
		}
		if key, ok := kv.Key.(*ast.Ident); !ok || key.Name != "Name" {
			return true
		}
		if name, ok := stringLit(kv.Value); ok {
			t.names[name] = true
			t.prefixes[strings.SplitN(name, ".", 2)[0]] = true
		}
		return true
	})
	return t, len(t.names) > 0
}

func stringLit(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}

// looksLikeMethod reports whether s names a method in one of the table's namespaces.
func (t methodTable) looksLikeMethod(s string) bool {
	return methodShapeRe.MatchString(s) && t.prefixes[strings.SplitN(s, ".", 2)[0]]
}

// checkMethodNames flags method-shaped string literals passed to RPC callers,
// and server dispatch cases, that are missing from the method table.
func checkMethodNames(pkgs []*parsedPkg, t methodTable, violations *[]Violation) {
	for _, pp := range pkgs {
		for _, pf := range pp.files {
			if pf.isTest || pf.generated {
				continue
			}
			checkMethodNamesInFile(pf, t, violations)
		}
	}
}

func checkMethodNamesInFile(pf *parsedFile, t methodTable, violations *[]Violation) {
	report := func(lit ast.Expr, name string) {
		pos := pf.fset.Position(lit.Pos())
		*violations = append(*violations, Violation{
			File:        pf.relPath,
			Line:        pos.Line,
			Col:         pos.Column,
			Code:        CodeMethod,
			Summary:     "RPC 方法 " + strconv.Quote(name) + " 未在方法表中声明",
			Rule:        "每个 RPC 方法必须在 " + methodTableFile + " 中声明一次（通道、时限、幂等、共享、顺序），准入、时限、重试与 hello 方法列表都只读取这张表。",
			Remediation: "在 " + methodTableFile + " 的 methodTable 中为该方法添加条目；若该方法已不存在，删除这处调用或分支。",
		})
	}
	ast.Inspect(pf.astFile, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CallExpr:
			if !methodCallerRe.MatchString(calleeName(node.Fun)) {
				return true
			}
			for _, arg := range node.Args {
				if s, ok := stringLit(arg); ok && t.looksLikeMethod(s) && !t.names[s] {
					report(arg, s)
				}
			}
		case *ast.FuncDecl:
			if !strings.HasPrefix(pf.relPath, "internal/kongd/") || !strings.HasPrefix(node.Name.Name, "dispatch") || node.Body == nil {
				return true
			}
			ast.Inspect(node.Body, func(m ast.Node) bool {
				cc, ok := m.(*ast.CaseClause)
				if !ok {
					return true
				}
				for _, e := range cc.List {
					if s, ok := stringLit(e); ok && t.looksLikeMethod(s) && !t.names[s] {
						report(e, s)
					}
				}
				return true
			})
		}
		return true
	})
}

func calleeName(fun ast.Expr) string {
	switch f := fun.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		return f.Sel.Name
	case *ast.IndexExpr:
		return calleeName(f.X)
	}
	return ""
}
