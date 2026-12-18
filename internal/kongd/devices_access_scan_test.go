//go:build !ios && !android

package kongd

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The one access rule (docs/specs/devices.md, Group 2 invariant): no access
// decision reads a credential kind, a grant, a road, or a Tailscale identity,
// except the 6-digit code's local-network-or-tailnet rule and the Tailscale
// Serve login check. This test reads the package's source to hold that.

type kongdSourceFile struct {
	name string
	file *ast.File
}

func parseKongdSources(t *testing.T) (*token.FileSet, []kongdSourceFile) {
	t.Helper()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var out []kongdSourceFile
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		out = append(out, kongdSourceFile{name: name, file: f})
	}
	if len(out) == 0 {
		t.Fatal("no kongd sources found")
	}
	return fset, out
}

// funcName names a function declaration as "Recv.Name" or "Name".
func funcName(fd *ast.FuncDecl) string {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return fd.Name.Name
	}
	typ := fd.Recv.List[0].Type
	if star, ok := typ.(*ast.StarExpr); ok {
		typ = star.X
	}
	if id, ok := typ.(*ast.Ident); ok {
		return id.Name + "." + fd.Name.Name
	}
	return fd.Name.Name
}

// eachFunc calls visit for every node inside every function declaration,
// with the function's name.
func eachFunc(files []kongdSourceFile, visit func(file, fn string, n ast.Node)) {
	for _, sf := range files {
		for _, decl := range sf.file.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			name := funcName(fd)
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if n != nil {
					visit(sf.name, name, n)
				}
				return true
			})
		}
	}
}

func isKongprotoSel(e ast.Expr, name string) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == "kongproto"
}

// TestAccessRuleAdmitsOnlyByListServeLoginOrForward holds that a caller
// becomes one of the user's devices only through the devices list (or a
// request one of them forwarded), and a browser only through the Serve login
// check.
func TestAccessRuleAdmitsOnlyByListServeLoginOrForward(t *testing.T) {
	_, files := parseKongdSources(t)
	allowed := map[string]map[string]bool{
		"AdmissionDevice": {
			"Server.linkPrincipal":                true, // the list
			"Server.effectivePrincipalForRequest": true, // forwarded by one of your devices
		},
		"AdmissionTailscale": {
			"classifyTailscaleCaller":             true, // Serve login check (tsnet)
			"AuthorizeTailnetServeUnix":           true, // Serve login check (system tailscaled)
			"Server.effectivePrincipalForRequest": true, // forwarded by one of your devices
		},
	}
	found := map[string]map[string]bool{"AdmissionDevice": {}, "AdmissionTailscale": {}}
	var stray []string
	note := func(file, fn string, value ast.Expr) {
		for admission := range allowed {
			if !isKongprotoSel(value, admission) {
				continue
			}
			found[admission][fn] = true
			if !allowed[admission][fn] {
				stray = append(stray, file+": "+fn+" sets "+admission)
			}
		}
	}
	eachFunc(files, func(file, fn string, n ast.Node) {
		switch x := n.(type) {
		case *ast.AssignStmt:
			for i, lhs := range x.Lhs {
				if sel, ok := lhs.(*ast.SelectorExpr); ok && sel.Sel.Name == "Admission" && i < len(x.Rhs) {
					note(file, fn, x.Rhs[i])
				}
			}
		case *ast.CompositeLit:
			// A listener's description names its admission; it admits no one.
			if isKongprotoSel(x.Type, "ListenerInfo") {
				return
			}
			for _, el := range x.Elts {
				kv, ok := el.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				if key, ok := kv.Key.(*ast.Ident); ok && key.Name == "Admission" {
					note(file, fn, kv.Value)
				}
			}
		}
	})
	sort.Strings(stray)
	for _, s := range stray {
		t.Errorf("admission outside the one rule: %s", s)
	}
	for admission, fns := range allowed {
		for fn := range fns {
			if !found[admission][fn] {
				t.Errorf("%s no longer sets %s: update this test with the rule's new home", fn, admission)
			}
		}
	}
}

// TestAccessRuleChecksTheListAndTheServeLogin holds that the functions that
// admit a caller decide by the list and by the Serve login check.
func TestAccessRuleChecksTheListAndTheServeLogin(t *testing.T) {
	_, files := parseKongdSources(t)
	want := map[string]string{
		"Server.linkPrincipal":      "member",
		"classifyTailscaleCaller":   "tailnetIsYours",
		"AuthorizeTailnetServeUnix": "tailnetLoginIsYours",
	}
	seen := map[string]bool{}
	eachFunc(files, func(_ string, fn string, n ast.Node) {
		callee, ok := want[fn]
		if !ok {
			return
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return
		}
		switch f := call.Fun.(type) {
		case *ast.Ident:
			if f.Name == callee {
				seen[fn] = true
			}
		case *ast.SelectorExpr:
			if f.Sel.Name == callee {
				seen[fn] = true
			}
		}
	})
	for fn, callee := range want {
		if !seen[fn] {
			t.Errorf("%s does not call %s", fn, callee)
		}
	}
}

// TestAccessRuleReadsNoRoadExceptTheCode holds that only the 6-digit code
// looks at the road a request took.
func TestAccessRuleReadsNoRoadExceptTheCode(t *testing.T) {
	_, files := parseKongdSources(t)
	roads := map[string]bool{"lan": true, "tailnet": true, "relay": true, "direct": true, "wan": true}
	var stray []string
	eachFunc(files, func(file, fn string, n ast.Node) {
		be, ok := n.(*ast.BinaryExpr)
		if !ok || (be.Op != token.EQL && be.Op != token.NEQ) {
			return
		}
		for _, pair := range [][2]ast.Expr{{be.X, be.Y}, {be.Y, be.X}} {
			sel, ok := pair[0].(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Path" {
				continue
			}
			lit, ok := pair[1].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				continue
			}
			if v, err := strconv.Unquote(lit.Value); err == nil && roads[v] && fn != "joinCodeRoadAllowed" {
				stray = append(stray, file+": "+fn+" compares a road")
			}
		}
	})
	for _, s := range stray {
		t.Errorf("access by road outside the code rule: %s", s)
	}
}

// TestRetiredTrustModelStaysGone holds that the credential model's grants,
// trust list, and pairing names do not come back.
func TestRetiredTrustModelStaysGone(t *testing.T) {
	_, files := parseKongdSources(t)
	retiredIdents := map[string]bool{
		"capRemoteExec": true, "capDesktopView": true, "capDesktopControl": true,
		"capAutoPairDesktop": true, "capManageDevice": true, "agentMethodsRequiringRemoteExec": true,
		"remoteExecTrustedHosts": true, "pairedCredential": true, "AuthzVersion": true,
		"RestrictAccount": true, "AllowTailnetMembers": true, "ensureTailscalePeerToken": true,
		"ensureTailnetTokens": true, "RequestToken": true, "ErrCodeDesktopIdentityRequired": true,
	}
	retiredStrings := []string{"remote_exec_trusted_hosts", "/api/pair/auto", "hosts.auto_pair", "remote.trust", "management.pairing."}
	var stray []string
	for _, sf := range files {
		ast.Inspect(sf.file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.Ident:
				if retiredIdents[x.Name] {
					stray = append(stray, sf.name+": "+x.Name)
				}
			case *ast.BasicLit:
				if x.Kind != token.STRING {
					return true
				}
				for _, s := range retiredStrings {
					if strings.Contains(x.Value, s) {
						stray = append(stray, sf.name+": "+x.Value)
					}
				}
			}
			return true
		})
	}
	for _, s := range stray {
		t.Errorf("retired trust model is back: %s", s)
	}
}
