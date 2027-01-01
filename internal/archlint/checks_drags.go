package archlint

import (
	"go/ast"
	"strings"
)

// checkFingerDrags has a view that follows the pointer say which way it is
// dragged. A mouse that is held goes on moving what it pressed. A finger moves
// what scrolls around it instead, and the window itself hears every scroll, so a
// view that does not say so follows a mouse alone.
func checkFingerDrags(pf *parsedFile, out *[]Violation) {
	if pf.isTest || strings.Contains(pf.relPath, "/") && !strings.HasPrefix(pf.relPath, "internal/ui/") {
		return
	}
	for _, d := range pf.astFile.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Body == nil {
			continue
		}
		if called := calleeNames(fd.Body); called["DragAxis"] || called["DragWhere"] || called["Draggable"] {
			continue
		}
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || calleeName(call.Fun) != "OnPointer" || len(call.Args) != 1 {
				return true
			}
			fn, ok := call.Args[0].(*ast.FuncLit)
			if !ok || !followsPointer(fn) {
				return true
			}
			pos := pf.fset.Position(call.Pos())
			*out = append(*out, Violation{
				File:        pf.relPath,
				Line:        pos.Line,
				Col:         pos.Column,
				Code:        CodeFingerDrag,
				Summary:     "A drag that a finger cannot do",
				Rule:        "What follows the pointer follows a finger too, which moves what scrolls around it unless the view says that it is dragged.",
				Remediation: "Add .DragAxis(s.Horizontal), .DragAxis(s.Vertical), or .DragAxis() for both to the element, before OnPointer.",
			})
			return true
		})
	}
}

// followsPointer reports whether a handler looks at where the pointer moves to, or
// hands the event on to one that may.
func followsPointer(fn *ast.FuncLit) bool {
	if len(fn.Type.Params.List) != 1 || len(fn.Type.Params.List[0].Names) != 1 {
		return false
	}
	event, follows := fn.Type.Params.List[0].Names[0].Name, false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			follows = follows || n.Sel.Name == "PointerMove"
		case *ast.CallExpr:
			for _, arg := range n.Args {
				id, ok := arg.(*ast.Ident)
				follows = follows || ok && id.Name == event
			}
		}
		return !follows
	})
	return follows
}
