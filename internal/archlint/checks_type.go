package archlint

import (
	"go/ast"
	"go/token"
	"strconv"
	"strings"
)

// typeScaleFile names the text sizes and weights, so it alone spells them as
// numbers.
const typeScaleFile = "internal/ui/kit/type_scale.go"

// drawnTextSize is where a number stops being a text size: over it, letters are
// part of a drawing.
const drawnTextSize = 60

// checkTypeScale holds views to the named text sizes and weights of kit. It
// flags a number handed to FontSize, FontWeight or a span, also through a local
// variable, and a size nudged by a point. A size that is a share of something
// (the letter in an avatar) stays free.
func checkTypeScale(pf *parsedFile, out *[]Violation) {
	if pf.isTest || pf.relPath == typeScaleFile || strings.Contains(pf.relPath, "/") && !strings.HasPrefix(pf.relPath, "internal/ui/") {
		return
	}
	seen := map[token.Pos]bool{}
	for _, d := range pf.astFile.Decls {
		check := func(e ast.Expr, weight bool) {
			looseNumbers(e, d, 0, func(l *ast.BasicLit) {
				v, err := strconv.ParseFloat(l.Value, 64)
				if err != nil || v == 0 || seen[l.Pos()] || !weight && v > drawnTextSize {
					return
				}
				seen[l.Pos()] = true
				what := "size "
				if weight {
					what = "weight "
				}
				pos := pf.fset.Position(l.Pos())
				*out = append(*out, Violation{
					File:        pf.relPath,
					Line:        pos.Line,
					Col:         pos.Column,
					Code:        CodeTypeScale,
					Summary:     "Loose text " + what + l.Value,
					Rule:        "Text has only the sizes and weights named in internal/ui/kit/type_scale.go, so screens match each other.",
					Remediation: "Use the name that says what the text is, such as kit.FontLabel, kit.FontBody or kit.WeightMedium; kit.Smaller(size) is the lesser half of a pair.",
				})
			})
		}
		ast.Inspect(d, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				if len(x.Args) != 1 {
					return true
				}
				switch calleeName(x.Fun) {
				case "FontSize", "ScaledDocFont", "ScaledCardMonoFont":
					check(x.Args[0], false)
				case "FontWeight":
					check(x.Args[0], true)
				}
			case *ast.CompositeLit:
				span := calleeName(x.Type) == "Span"
				for _, el := range x.Elts {
					kv, ok := el.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					switch key, _ := kv.Key.(*ast.Ident); {
					case key == nil:
					case strings.HasSuffix(strings.ToLower(key.Name), "fontsize"), span && key.Name == "Size":
						check(kv.Value, false)
					case strings.HasSuffix(strings.ToLower(key.Name), "fontweight"), span && key.Name == "Weight":
						check(kv.Value, true)
					}
				}
			}
			return true
		})
	}
}

// looseNumbers reports the numbers an expression is made of. It follows a local
// variable to what the declaration around it puts in it.
func looseNumbers(e ast.Expr, scope ast.Node, depth int, report func(*ast.BasicLit)) {
	switch x := e.(type) {
	case *ast.BasicLit:
		report(x)
	case *ast.BinaryExpr:
		if x.Op == token.ADD || x.Op == token.SUB {
			looseNumbers(x.X, scope, depth, report)
			looseNumbers(x.Y, scope, depth, report)
		}
	case *ast.CallExpr:
		switch calleeName(x.Fun) {
		case "float32", "max", "min", "fs":
			for _, a := range x.Args {
				if isShare(a) {
					return
				}
			}
			for _, a := range x.Args {
				looseNumbers(a, scope, depth, report)
			}
		}
	case *ast.Ident:
		if depth > 1 {
			return
		}
		set := func(name ast.Expr, value ast.Expr) {
			if id, ok := name.(*ast.Ident); ok && id.Name == x.Name {
				looseNumbers(value, scope, depth+1, report)
			}
		}
		ast.Inspect(scope, func(n ast.Node) bool {
			switch as := n.(type) {
			case *ast.AssignStmt:
				for i := range as.Lhs {
					if len(as.Lhs) == len(as.Rhs) {
						set(as.Lhs[i], as.Rhs[i])
					}
				}
			case *ast.ValueSpec:
				for i := range as.Values {
					if len(as.Names) == len(as.Values) {
						set(as.Names[i], as.Values[i])
					}
				}
			}
			return true
		})
	}
}

// isShare tells a size taken as a part of another measure.
func isShare(e ast.Expr) bool {
	b, ok := e.(*ast.BinaryExpr)
	return ok && (b.Op == token.MUL || b.Op == token.QUO)
}
