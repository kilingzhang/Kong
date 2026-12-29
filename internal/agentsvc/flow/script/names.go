//go:build !ios && !android

package script

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/MoeForge/moejs/syntax"
)

// Code that reads a name there is none of fails only where it comes to it, and
// a script that catches that says something else went wrong. What a script asks
// flow for and does not get is worse: it goes on with nothing. Both are plain
// from the code.

// CheckNames says which name a script reads that there is none of. handed are
// the names of what it is handed as flow.
func (e *Engine) CheckNames(code string, handed []string) error {
	c, err := e.compile(code)
	if err != nil {
		return err
	}
	tree, err := syntax.ParseModule("script.ts", c.src, syntax.Options{TypeScript: true})
	if err != nil {
		return failf("The script cannot be read: %s", syntaxText(err))
	}
	r := &reader{world: world(), handed: handed}
	if fn := entry(tree, c.hook); fn != nil && len(fn.Params) > 0 {
		switch p := fn.Params[0].(type) {
		case *syntax.Ident:
			r.flow = p.Binding
		case *syntax.ObjectPattern:
			r.takes("flow", p)
		}
	}
	syntax.Walk(r, tree)
	if r.why == nil {
		return nil
	}
	return r.why
}

// world lists what a script finds without being handed it.
var world = sync.OnceValue(func() []string {
	out, err := New(Options{}).Run(context.Background(), Job{Code: `return Object.getOwnPropertyNames(globalThis).join(" ")`})
	if err != nil {
		panic("script: its world cannot be read: " + err.Error())
	}
	return append(strings.Fields(out.Text), "arguments")
})

// entry is the function that a script runs from.
func entry(tree *syntax.Module, hook string) *syntax.Function {
	for _, s := range tree.Body {
		var decl syntax.Node
		switch s := s.(type) {
		case *syntax.ExportDecl:
			decl = s.Decl
		case *syntax.ExportDefault:
			decl = s.Decl
		}
		if f, ok := decl.(*syntax.FuncDecl); ok && (hook == "default" || f.Func.Name != nil && f.Func.Name.Name == hook) {
			return f.Func
		}
	}
	return nil
}

// reader goes through the code of a script and keeps the first name that is
// wrong.
type reader struct {
	world  []string
	handed []string
	flow   *syntax.Binding
	why    *Failure
}

// Visit looks at the names that are read. A name of a property, a label, or a
// function that is only declared is none.
func (r *reader) Visit(n syntax.Node) syntax.Visitor {
	if r.why != nil {
		return nil
	}
	walk := func(list ...syntax.Node) syntax.Visitor {
		for _, n := range list {
			syntax.Walk(r, n)
		}
		return nil
	}
	switch n := n.(type) {
	case *syntax.Ident:
		if n.Binding == nil && !slices.Contains(r.world, n.Name) {
			r.why = failf("There is no %s in a script. It has flow, kong, console, URL, and what the language itself has.", n.Name)
		}
	case *syntax.UnaryExpr:
		if _, plain := n.X.(*syntax.Ident); plain && n.Op.String() == "typeof" {
			return nil // it asks whether there is one
		}
	case *syntax.MemberExpr:
		r.reads(n)
		if !n.Computed {
			return walk(n.Object)
		}
	case *syntax.CallExpr:
		if at, ok := n.Callee.(*syntax.MemberExpr); ok && len(n.Args) == 0 && !at.Computed {
			if p, ok := at.Prop.(*syntax.Ident); ok && (p.Name == "json" || p.Name == "text") {
				r.why = failf("What kong.fetch gives has no %s(). Its text is there already, as answer.text, and JSON.parse(answer.text) reads it.", p.Name)
			}
		}
	case *syntax.Declarator:
		if p, ok := n.Target.(*syntax.ObjectPattern); ok && n.Init != nil {
			r.takes(r.called(n.Init), p)
		}
	case *syntax.Function:
		for _, p := range n.Params {
			walk(p)
		}
		if n.Rest != nil {
			walk(n.Rest)
		}
		if n.Body != nil {
			walk(n.Body)
		}
		if n.ExprBody != nil {
			walk(n.ExprBody)
		}
		return nil
	case *syntax.Class:
		if n.Super != nil {
			walk(n.Super)
		}
		for _, m := range n.Members {
			walk(m)
		}
		return nil
	case *syntax.ClassMember:
		if n.Computed {
			walk(n.Key)
		}
		if n.Value != nil {
			walk(n.Value)
		}
		if n.Body != nil {
			walk(n.Body)
		}
		return nil
	case *syntax.Property:
		if n.Computed && n.Key != nil {
			walk(n.Key)
		}
		return walk(n.Value)
	case *syntax.PatternProp:
		if n.Computed {
			walk(n.Key)
		}
		return walk(n.Value)
	case *syntax.LabeledStmt:
		return walk(n.Body)
	case *syntax.BreakStmt, *syntax.ContinueStmt, *syntax.ExportNamed:
		return nil
	}
	return r
}

// called says which of the things with known names an expression is: flow, kong,
// or kong.files.
func (r *reader) called(e syntax.Expr) string {
	switch e := e.(type) {
	case *syntax.Ident:
		switch {
		case r.flow != nil && e.Binding == r.flow:
			return "flow"
		case e.Binding == nil && e.Name == "kong":
			return "kong"
		}
	case *syntax.MemberExpr:
		if p, ok := e.Prop.(*syntax.Ident); ok && !e.Computed && p.Name == "files" && r.called(e.Object) == "kong" {
			return "kong.files"
		}
	}
	return ""
}

// reads looks at a name that is asked for with a dot.
func (r *reader) reads(at *syntax.MemberExpr) {
	if p, ok := at.Prop.(*syntax.Ident); ok && !at.Computed {
		r.has(r.called(at.Object), p.Name)
	}
}

// takes looks at names that are taken apart: const { files } = flow.
func (r *reader) takes(of string, p *syntax.ObjectPattern) {
	for _, prop := range p.Props {
		if k, ok := prop.Key.(*syntax.Ident); ok && !prop.Computed {
			r.has(of, k.Name)
		}
	}
}

// has keeps that one of the things with known names has not got this one.
func (r *reader) has(of, name string) {
	var known []string
	switch of {
	case "flow":
		known = r.handed
	case "kong", "kong.files":
		for _, call := range Calls {
			group, last, grouped := strings.Cut(call, ".")
			switch {
			case of == "kong" && !slices.Contains(known, group):
				known = append(known, group)
			case of == "kong."+group && grouped:
				known = append(known, last)
			}
		}
	default:
		return
	}
	if r.why == nil && !slices.Contains(known, name) {
		r.why = failf("%s has no %s. It has %s.", of, name, strings.Join(known, ", "))
	}
}
