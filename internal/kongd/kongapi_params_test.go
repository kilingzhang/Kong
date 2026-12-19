//go:build !ios && !android

package kongd

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// TestKongAPIParamsAreCurrent rebuilds kong_api's parameter docs from the
// method handlers' source and checks kongapi_params.json matches. Run it
// with KONG_UPDATE_KONG_API_PARAMS=1 to rewrite the file after changing a
// handler's parameters.
func TestKongAPIParamsAreCurrent(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	gen := newAPIDocGen(root, "kong")
	var names []string
	for _, m := range kongAPICallableMethods() {
		names = append(names, m.Name)
	}
	docs, unknown := gen.build("kong/internal/kongd", names)
	// A handful of methods decode in ways the generator cannot follow; they
	// fall back to the description. Keep the list short.
	if len(unknown) > 12 {
		t.Errorf("%d methods have no parameter docs: %v", len(unknown), unknown)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(docs); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("KONG_UPDATE_KONG_API_PARAMS") == "1" {
		if err := os.WriteFile("kongapi_params.json", buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %d methods; no docs for %v", len(docs), unknown)
		return
	}
	if !bytes.Equal(buf.Bytes(), kongAPIParamsJSON) {
		t.Fatal("kongapi_params.json is out of date; rerun with KONG_UPDATE_KONG_API_PARAMS=1")
	}
}

// apiDocGen reads Go source without compiling it: it finds each method's
// handler, follows the payload to the value it is decoded into, and turns
// that value's type into JSON Schema.
type apiDocGen struct {
	root   string
	module string
	fset   *token.FileSet
	pkgs   map[string]*docPkg
}

type docPkg struct {
	path  string
	files []*ast.File
	types map[string]docDecl[*ast.TypeSpec]
	funcs map[string][]docDecl[*ast.FuncDecl]
	// enums holds the string constants of each named string type; strs holds
	// every string constant by name.
	enums map[string][]string
	strs  map[string]string
}

type docDecl[T any] struct {
	node T
	file *ast.File
	pkg  *docPkg
}

type docCtx struct {
	pkg  *docPkg
	file *ast.File
}

// docSite is one place a payload is read: the statements to search, the
// payload's name there, and the enclosing bodies where its locals live.
type docSite struct {
	stmts   []ast.Stmt
	payload string
	scopes  []*ast.BlockStmt
	ctx     docCtx
}

func newAPIDocGen(root, module string) *apiDocGen {
	return &apiDocGen{root: root, module: module, fset: token.NewFileSet(), pkgs: map[string]*docPkg{}}
}

func (g *apiDocGen) pkg(path string) *docPkg {
	if p, ok := g.pkgs[path]; ok {
		return p
	}
	p := &docPkg{path: path, types: map[string]docDecl[*ast.TypeSpec]{}, funcs: map[string][]docDecl[*ast.FuncDecl]{}, enums: map[string][]string{}, strs: map[string]string{}}
	g.pkgs[path] = p
	if path != g.module && !strings.HasPrefix(path, g.module+"/") {
		return p
	}
	dir := filepath.Join(g.root, strings.TrimPrefix(strings.TrimPrefix(path, g.module), "/"))
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(g.fset, filepath.Join(dir, name), nil, parser.ParseComments)
		if err != nil {
			continue
		}
		p.files = append(p.files, f)
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				p.funcs[d.Name.Name] = append(p.funcs[d.Name.Name], docDecl[*ast.FuncDecl]{d, f, p})
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch spec := spec.(type) {
					case *ast.TypeSpec:
						if _, dup := p.types[spec.Name.Name]; !dup {
							p.types[spec.Name.Name] = docDecl[*ast.TypeSpec]{spec, f, p}
						}
					case *ast.ValueSpec:
						if d.Tok != token.CONST {
							continue
						}
						id, typed := spec.Type.(*ast.Ident)
						for i, v := range spec.Values {
							s, ok := stringLit(v)
							if !ok {
								continue
							}
							if i < len(spec.Names) {
								p.strs[spec.Names[i].Name] = s
							}
							if typed {
								p.enums[id.Name] = append(p.enums[id.Name], s)
							}
						}
					}
				}
			}
		}
	}
	return p
}

// build returns each method's parameter schema, and the methods whose
// handler or decoded value it could not find.
func (g *apiDocGen) build(handlerPkg string, methods []string) (map[string]map[string]any, []string) {
	known := make(map[string]bool, len(methods))
	for _, m := range methods {
		known[m] = true
	}
	sites := g.handlerSites(g.pkg(handlerPkg), known)
	docs := map[string]map[string]any{}
	var unknown []string
	for _, m := range methods {
		var merged map[string]any
		used, found := false, false
		for _, site := range sites[m] {
			schemas, u := g.analyze(site, 0)
			used = used || u
			for _, s := range schemas {
				found = true
				merged = mergeSchemas(merged, s)
			}
			if found {
				break
			}
		}
		switch {
		case found:
			docs[m] = merged
		case len(sites[m]) > 0 && !used:
			docs[m] = map[string]any{"type": "object", "properties": map[string]any{}}
		default:
			unknown = append(unknown, m)
		}
	}
	sort.Strings(unknown)
	return docs, unknown
}

// handlerSites finds where each method is served: a case of a dispatch switch,
// or a call that registers a handler under the method's name, such as
// RegisterMethod or a local register helper.
func (g *apiDocGen) handlerSites(p *docPkg, known map[string]bool) map[string][]docSite {
	out := map[string][]docSite{}
	for _, f := range p.files {
		ctx := docCtx{p, f}
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			payload := rawMessageParam(fd.Type)
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CaseClause:
					if payload == "" {
						return true
					}
					for _, v := range n.List {
						if name, ok := stringLit(v); ok {
							out[name] = append(out[name], docSite{n.Body, payload, []*ast.BlockStmt{{List: n.Body}, fd.Body}, ctx})
						}
					}
				case *ast.CallExpr:
					if len(n.Args) != 2 {
						return true
					}
					name, ok := stringLit(n.Args[0])
					if id, isIdent := n.Args[0].(*ast.Ident); !ok && isIdent {
						name, ok = p.strs[id.Name]
					}
					// A method named by a constant of the protocol package.
					if sel, isSel := n.Args[0].(*ast.SelectorExpr); !ok && isSel {
						if x, isIdent := sel.X.(*ast.Ident); isIdent && x.Name == "kongproto" {
							name, ok = g.pkg(g.module + "/internal/kongproto").strs[sel.Sel.Name]
						}
					}
					if !ok || !known[name] {
						return true
					}
					switch h := n.Args[1].(type) {
					case *ast.FuncLit:
						if pl := rawMessageParam(h.Type); pl != "" {
							out[name] = append(out[name], docSite{h.Body.List, pl, []*ast.BlockStmt{h.Body, fd.Body}, ctx})
						} else {
							out[name] = append(out[name], docSite{nil, "", nil, ctx})
						}
					case *ast.SelectorExpr:
						out[name] = append(out[name], g.funcSites(p, h.Sel.Name, -1)...)
					case *ast.Ident:
						out[name] = append(out[name], g.funcSites(p, h.Name, -1)...)
					}
				}
				return true
			})
		}
	}
	return out
}

// funcSites returns the bodies of the functions named name, with the payload
// as their parameter number arg, or their json.RawMessage parameter when arg
// is -1.
func (g *apiDocGen) funcSites(p *docPkg, name string, arg int) []docSite {
	var out []docSite
	for _, fn := range p.funcs[name] {
		if fn.node.Body == nil {
			continue
		}
		payload := rawMessageParam(fn.node.Type)
		if arg >= 0 {
			payload = paramName(fn.node.Type, arg)
		}
		if payload == "" || payload == "_" {
			out = append(out, docSite{nil, "", nil, docCtx{fn.pkg, fn.file}})
			continue
		}
		out = append(out, docSite{fn.node.Body.List, payload, []*ast.BlockStmt{fn.node.Body}, docCtx{fn.pkg, fn.file}})
	}
	return out
}

// analyze returns the schemas of the values a site decodes its payload into,
// and whether the site reads the payload at all.
func (g *apiDocGen) analyze(site docSite, depth int) ([]map[string]any, bool) {
	if site.payload == "" || depth > 3 {
		return nil, false
	}
	var out []map[string]any
	used := false
	for _, stmt := range site.stmts {
		ast.Inspect(stmt, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.Ident:
				if n.Name == site.payload {
					used = true
				}
			case *ast.CallExpr:
				out = append(out, g.analyzeCall(site, n, depth)...)
			}
			return true
		})
	}
	return out, used
}

func (g *apiDocGen) analyzeCall(site docSite, call *ast.CallExpr, depth int) []map[string]any {
	isPayload := func(e ast.Expr) bool {
		if c, ok := e.(*ast.CallExpr); ok && len(c.Args) == 1 {
			e = c.Args[0] // []byte(payload)
		}
		id, ok := e.(*ast.Ident)
		return ok && id.Name == site.payload
	}
	if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
		if x, ok := sel.X.(*ast.Ident); ok && x.Name == "json" && sel.Sel.Name == "Unmarshal" && len(call.Args) == 2 && isPayload(call.Args[0]) {
			if typ := g.targetType(site, call.Args[1]); typ != nil {
				if s := g.schema(typ, site.ctx, 0, nil); s != nil {
					return []map[string]any{s}
				}
			}
			return nil
		}
	}
	for i, a := range call.Args {
		if !isPayload(a) {
			continue
		}
		var sites []docSite
		switch fn := call.Fun.(type) {
		case *ast.IndexExpr: // decode[T](payload)
			if s := g.schema(fn.Index, site.ctx, 0, nil); s != nil {
				return []map[string]any{s}
			}
		case *ast.SelectorExpr:
			sites = g.funcSites(site.ctx.pkg, fn.Sel.Name, i)
		case *ast.Ident:
			if lit := localFuncLit(site.scopes, fn.Name); lit != nil {
				sites = []docSite{{lit.Body.List, paramName(lit.Type, i), append([]*ast.BlockStmt{lit.Body}, site.scopes...), site.ctx}}
			} else {
				sites = g.funcSites(site.ctx.pkg, fn.Name, i)
			}
		}
		for _, s := range sites {
			if schemas, _ := g.analyze(s, depth+1); len(schemas) > 0 {
				return schemas
			}
		}
	}
	// A local closure that reads the payload it captured, such as botID().
	if id, ok := call.Fun.(*ast.Ident); ok && len(call.Args) == 0 {
		if lit := localFuncLit(site.scopes, id.Name); lit != nil {
			schemas, _ := g.analyze(docSite{lit.Body.List, site.payload, append([]*ast.BlockStmt{lit.Body}, site.scopes...), site.ctx}, depth+1)
			return schemas
		}
	}
	return nil
}

// targetType finds the declared type of the value json.Unmarshal fills.
func (g *apiDocGen) targetType(site docSite, target ast.Expr) ast.Expr {
	if u, ok := target.(*ast.UnaryExpr); ok && u.Op == token.AND {
		target = u.X
	}
	switch t := target.(type) {
	case *ast.Ident:
		return localVarType(site.scopes, t.Name)
	case *ast.CompositeLit:
		return t.Type
	}
	return nil
}

func localVarType(scopes []*ast.BlockStmt, name string) ast.Expr {
	for _, scope := range scopes {
		var found ast.Expr
		ast.Inspect(scope, func(n ast.Node) bool {
			if found != nil {
				return false
			}
			switch n := n.(type) {
			case *ast.ValueSpec:
				for _, id := range n.Names {
					if id.Name == name && n.Type != nil {
						found = n.Type
					}
				}
			case *ast.AssignStmt:
				for i, lhs := range n.Lhs {
					id, ok := lhs.(*ast.Ident)
					if !ok || id.Name != name || i >= len(n.Rhs) {
						continue
					}
					rhs := n.Rhs[i]
					if u, ok := rhs.(*ast.UnaryExpr); ok && u.Op == token.AND {
						rhs = u.X
					}
					switch r := rhs.(type) {
					case *ast.CompositeLit:
						found = r.Type
					case *ast.CallExpr:
						if f, ok := r.Fun.(*ast.Ident); ok && f.Name == "new" && len(r.Args) == 1 {
							found = r.Args[0]
						}
					}
				}
			}
			return true
		})
		if found != nil {
			return found
		}
	}
	return nil
}

func localFuncLit(scopes []*ast.BlockStmt, name string) *ast.FuncLit {
	for _, scope := range scopes {
		var found *ast.FuncLit
		ast.Inspect(scope, func(n ast.Node) bool {
			if a, ok := n.(*ast.AssignStmt); ok && found == nil {
				for i, lhs := range a.Lhs {
					if id, ok := lhs.(*ast.Ident); ok && id.Name == name && i < len(a.Rhs) {
						if lit, ok := a.Rhs[i].(*ast.FuncLit); ok {
							found = lit
						}
					}
				}
			}
			return found == nil
		})
		if found != nil {
			return found
		}
	}
	return nil
}

// schema turns a type expression into JSON Schema. It returns nil for types
// that cannot travel as JSON.
func (g *apiDocGen) schema(expr ast.Expr, ctx docCtx, depth int, seen map[string]bool) map[string]any {
	switch t := expr.(type) {
	case *ast.ParenExpr:
		return g.schema(t.X, ctx, depth, seen)
	case *ast.StarExpr:
		return g.schema(t.X, ctx, depth, seen)
	case *ast.IndexExpr:
		return g.schema(t.X, ctx, depth, seen)
	case *ast.Ident:
		switch t.Name {
		case "string":
			return map[string]any{"type": "string"}
		case "bool":
			return map[string]any{"type": "boolean"}
		case "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "byte", "rune", "uintptr":
			return map[string]any{"type": "integer"}
		case "float32", "float64":
			return map[string]any{"type": "number"}
		case "any", "error":
			return map[string]any{}
		}
		if d, ok := ctx.pkg.types[t.Name]; ok {
			return g.named(d, depth, seen)
		}
		return map[string]any{}
	case *ast.SelectorExpr:
		x, ok := t.X.(*ast.Ident)
		if !ok {
			return map[string]any{}
		}
		path := importPath(ctx.file, x.Name)
		switch path + "." + t.Sel.Name {
		case "time.Time":
			return map[string]any{"type": "string", "format": "date-time"}
		case "time.Duration":
			return map[string]any{"type": "integer", "description": "nanoseconds"}
		}
		if path == g.module || strings.HasPrefix(path, g.module+"/") {
			if d, ok := g.pkg(path).types[t.Sel.Name]; ok {
				return g.named(d, depth, seen)
			}
		}
		return map[string]any{}
	case *ast.ArrayType:
		if id, ok := t.Elt.(*ast.Ident); ok && id.Name == "byte" {
			return map[string]any{"type": "string"}
		}
		items := g.schema(t.Elt, ctx, depth, seen)
		if items == nil {
			return nil
		}
		return map[string]any{"type": "array", "items": items}
	case *ast.MapType:
		vals := g.schema(t.Value, ctx, depth, seen)
		if vals == nil {
			return nil
		}
		return map[string]any{"type": "object", "additionalProperties": vals}
	case *ast.InterfaceType:
		return map[string]any{}
	case *ast.StructType:
		return g.structSchema(t, ctx, depth, seen)
	}
	return nil
}

func (g *apiDocGen) named(d docDecl[*ast.TypeSpec], depth int, seen map[string]bool) map[string]any {
	key := d.pkg.path + "." + d.node.Name.Name
	if seen[key] || depth > 4 {
		return map[string]any{"type": "object"}
	}
	next := map[string]bool{key: true}
	for k := range seen {
		next[k] = true
	}
	s := g.schema(d.node.Type, docCtx{d.pkg, d.file}, depth+1, next)
	if s != nil && s["type"] == "string" {
		if vals := d.pkg.enums[d.node.Name.Name]; len(vals) > 0 {
			s = cloneSchema(s)
			s["enum"] = vals
		}
	}
	return s
}

func (g *apiDocGen) structSchema(st *ast.StructType, ctx docCtx, depth int, seen map[string]bool) map[string]any {
	props := map[string]any{}
	for _, field := range st.Fields.List {
		tagName, skip := jsonTagName(field.Tag)
		if skip {
			continue
		}
		fs := g.schema(field.Type, ctx, depth, seen)
		if fs == nil {
			continue
		}
		if len(field.Names) == 0 {
			if tagName == "" {
				if sub, ok := fs["properties"].(map[string]any); ok {
					for k, v := range sub {
						props[k] = v
					}
				}
				continue
			}
		}
		if doc := fieldDoc(field); doc != "" {
			fs = cloneSchema(fs)
			fs["description"] = doc
		}
		names := field.Names
		if len(names) == 0 {
			names = []*ast.Ident{ast.NewIdent(tagName)}
		}
		for _, n := range names {
			if !n.IsExported() && tagName == "" {
				continue
			}
			key := tagName
			if key == "" {
				key = n.Name
			}
			props[key] = fs
		}
	}
	return map[string]any{"type": "object", "properties": props}
}

func mergeSchemas(a, b map[string]any) map[string]any {
	if a == nil {
		return b
	}
	ap, aok := a["properties"].(map[string]any)
	bp, bok := b["properties"].(map[string]any)
	if !aok || !bok {
		return a
	}
	merged := map[string]any{}
	for k, v := range ap {
		merged[k] = v
	}
	for k, v := range bp {
		if _, ok := merged[k]; !ok {
			merged[k] = v
		}
	}
	out := cloneSchema(a)
	out["properties"] = merged
	return out
}

func cloneSchema(s map[string]any) map[string]any {
	out := make(map[string]any, len(s)+1)
	for k, v := range s {
		out[k] = v
	}
	return out
}

func jsonTagName(tag *ast.BasicLit) (string, bool) {
	if tag == nil {
		return "", false
	}
	raw, err := strconv.Unquote(tag.Value)
	if err != nil {
		return "", false
	}
	v, ok := reflect.StructTag(raw).Lookup("json")
	if !ok {
		return "", false
	}
	name, _, _ := strings.Cut(v, ",")
	if name == "-" {
		return "", true
	}
	return name, false
}

func fieldDoc(f *ast.Field) string {
	text := ""
	if f.Doc != nil {
		text = f.Doc.Text()
	} else if f.Comment != nil {
		text = f.Comment.Text()
	}
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > 240 {
		text = text[:240]
		if i := strings.LastIndexByte(text, ' '); i > 160 {
			text = text[:i]
		}
		text += "…"
	}
	return text
}

func importPath(f *ast.File, name string) string {
	for _, imp := range f.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		alias := path[strings.LastIndexByte(path, '/')+1:]
		if imp.Name != nil {
			alias = imp.Name.Name
		}
		if alias == name {
			return path
		}
	}
	return name
}

func rawMessageParam(ft *ast.FuncType) string {
	if ft == nil || ft.Params == nil {
		return ""
	}
	for _, p := range ft.Params.List {
		if sel, ok := p.Type.(*ast.SelectorExpr); ok && sel.Sel.Name == "RawMessage" {
			if x, ok := sel.X.(*ast.Ident); ok && x.Name == "json" && len(p.Names) > 0 {
				return p.Names[0].Name
			}
		}
	}
	return ""
}

func paramName(ft *ast.FuncType, index int) string {
	if ft == nil || ft.Params == nil {
		return ""
	}
	i := 0
	for _, p := range ft.Params.List {
		names := p.Names
		if len(names) == 0 {
			names = []*ast.Ident{{Name: "_"}}
		}
		for _, n := range names {
			if i == index {
				return n.Name
			}
			i++
		}
	}
	return ""
}

func stringLit(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}
