package archlint

import (
	"go/ast"
	"go/token"
	"strconv"
	"strings"
)

// checkRoundDots holds views to the pixel dot of kit. A round one is a box of 5
// to 9 points whose corners take half of it: smaller ones are parts of a form's
// mark, larger ones knobs and pictures.
func checkRoundDots(pf *parsedFile, out *[]Violation) {
	if pf.isTest || strings.Contains(pf.relPath, "/") && !strings.HasPrefix(pf.relPath, "internal/ui/") {
		return
	}
	ast.Inspect(pf.astFile, func(n ast.Node) bool {
		size, ok := n.(*ast.CallExpr)
		if !ok || calleeName(size.Fun) != "Radius" || len(size.Args) != 1 {
			return true
		}
		radius, known := pointsOf(size.Args[0])
		side := squareSide(size.Fun)
		if !known || side < 5 || side > 9 || radius < side/2 {
			return true
		}
		pos := pf.fset.Position(size.Pos())
		*out = append(*out, Violation{
			File:        pf.relPath,
			Line:        pos.Line,
			Col:         pos.Column,
			Code:        CodeRoundDot,
			Summary:     "Round dot drawn by hand",
			Rule:        "How something stands is a pixel dot, the same one in all of Kong (DESIGN.md 3.3).",
			Remediation: "Use kit.RenderStatusDot, kit.RenderBadgeDot on the corner of an icon, or kit.RenderPixelStateDot for one that moves; the color key of a chart is a square with Radius(2).",
		})
		return true
	})
}

// squareSide is the side of a square box in the calls before Radius, 0 for
// anything else.
func squareSide(fun ast.Expr) float64 {
	for {
		sel, ok := fun.(*ast.SelectorExpr)
		if !ok {
			return 0
		}
		call, ok := sel.X.(*ast.CallExpr)
		if !ok {
			return 0
		}
		if calleeName(call.Fun) == "Size" && len(call.Args) == 2 {
			w, wide := pointsOf(call.Args[0])
			h, high := pointsOf(call.Args[1])
			if wide && high && w == h {
				return w
			}
			return 0
		}
		fun = call.Fun
	}
}

func pointsOf(e ast.Expr) (float64, bool) {
	l, ok := e.(*ast.BasicLit)
	if !ok || l.Kind != token.INT && l.Kind != token.FLOAT {
		return 0, false
	}
	v, err := strconv.ParseFloat(l.Value, 64)
	return v, err == nil
}
