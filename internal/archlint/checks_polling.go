package archlint

import (
	"go/ast"
	"regexp"
	"strings"
)

// CodePoll flags feature code that repeats or retries RPC calls on a timer
// or loop of its own instead of the shared scheduler.
const CodePoll = "ARCH-POLL"

// pollScopes are the packages of feature code: the app and its clients.
var pollScopes = []string{"internal/ui/", "internal/client/"}

// rpcCalleeRe matches the names of RPC callers: Call, CallNode, callAgent,
// CallUsageRPC, but not callback.
var rpcCalleeRe = regexp.MustCompile(`^(Call|call)([A-Z].*)?$|RPC`)

const kongrpcDir = "internal/kongrpc"

// clientLifecycleMethods are kongrpc.Client methods that send a request as
// part of opening or closing the session; their names are too common to
// mark a call as an RPC call.
var clientLifecycleMethods = map[string]bool{
	"Close": true, "Abandon": true, "Bootstrap": true, "Login": true, "Logout": true, "Info": true,
}

func inPollScope(relDir string) bool {
	if relDir == "." {
		return true // the root package is the app
	}
	for _, p := range pollScopes {
		if strings.HasPrefix(relDir+"/", p) {
			return true
		}
	}
	return false
}

// callGraph is a package's functions by name, each with the package
// functions and same-receiver methods it calls.
type callGraph map[string]map[string]bool

// packageCallGraph counts calls made anywhere in a function, callbacks
// included: a function that hands a call to the UI thread still makes it.
func packageCallGraph(pp *parsedPkg) callGraph {
	return buildCallGraph(pp, localCalleeNames)
}

// packageDirectCallGraph counts only the calls a function makes itself, not
// those in function literals it hands to someone else (an event handler,
// a timer): registering a handler does not call it.
func packageDirectCallGraph(pp *parsedPkg) callGraph {
	return buildCallGraph(pp, directLocalCalleeNames)
}

func buildCallGraph(pp *parsedPkg, callees func(*ast.BlockStmt, string) map[string]bool) callGraph {
	g := callGraph{}
	for _, pf := range pp.files {
		if pf.isTest || pf.generated {
			continue
		}
		for _, d := range pf.astFile.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			if g[fd.Name.Name] == nil {
				g[fd.Name.Name] = map[string]bool{}
			}
			for name := range callees(fd.Body, receiverName(fd)) {
				g[fd.Name.Name][name] = true
			}
		}
	}
	return g
}

// senders returns the functions in direct, and those that reach one through
// the package functions and same-receiver methods they call.
func (g callGraph) senders(direct map[string]bool) map[string]bool {
	out := map[string]bool{}
	for name := range direct {
		out[name] = true
	}
	for changed := true; changed; {
		changed = false
		for name, callees := range g {
			if out[name] {
				continue
			}
			for c := range callees {
				if c != name && out[c] {
					out[name] = true
					changed = true
					break
				}
			}
		}
	}
	return out
}

// directSenders returns pp's functions that make a call send matches.
func directSenders(pp *parsedPkg, send func(string) bool) map[string]bool {
	out := map[string]bool{}
	for _, pf := range pp.files {
		if pf.isTest || pf.generated {
			continue
		}
		for _, d := range pf.astFile.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			for name := range calleeNames(fd.Body) {
				if send(name) {
					out[fd.Name.Name] = true
					break
				}
			}
		}
	}
	return out
}

// reaches reports whether calling the names in from leads to target.
func (g callGraph) reaches(from map[string]bool, target string) bool {
	seen := map[string]bool{}
	queue := make([]string, 0, len(from))
	for n := range from {
		queue = append(queue, n)
	}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		if n == target {
			return true
		}
		if seen[n] {
			continue
		}
		seen[n] = true
		for c := range g[n] {
			queue = append(queue, c)
		}
	}
	return false
}

// checkPrivatePolling flags, in feature code, a loop that both waits on a
// timer and makes an RPC call, and a time.AfterFunc callback that makes one
// and schedules itself again (polling, or retrying after a delay). Repeating
// calls run on kongrpc's scheduler, and only the link layer retries a failed
// call. A call counts as an RPC call when its callee is named like one, is
// one of kongrpc.Client's methods that send a request, or is a function of
// the same package that makes such a call.
func checkPrivatePolling(pkgs []*parsedPkg, filter map[string]bool, violations *[]Violation) {
	rpc := map[string]bool{}
	for _, pp := range pkgs {
		if pp.relDir == kongrpcDir {
			for name := range packageCallGraph(pp).senders(directSenders(pp, func(n string) bool { return n == "call" || n == "Call" })) {
				if ast.IsExported(name) && !clientLifecycleMethods[name] {
					rpc[name] = true
				}
			}
		}
	}
	isRPC := func(name string) bool { return rpcCalleeRe.MatchString(name) || rpc[name] }
	for _, pp := range pkgs {
		if !inPollScope(pp.relDir) || (len(filter) > 0 && !filter[pp.relDir]) {
			continue
		}
		local := packageCallGraph(pp).senders(directSenders(pp, isRPC))
		direct := packageDirectCallGraph(pp)
		for _, pf := range pp.files {
			if pf.isTest || pf.generated {
				continue
			}
			checkPollingInFile(pf, direct, isRPC, local, violations)
		}
	}
}

func checkPollingInFile(pf *parsedFile, g callGraph, isRPC func(string) bool, local map[string]bool, violations *[]Violation) {
	report := func(n ast.Node, what, via string) {
		pos := pf.fset.Position(n.Pos())
		*violations = append(*violations, Violation{
			File:        pf.relPath,
			Line:        pos.Line,
			Col:         pos.Column,
			Code:        CodePoll,
			Summary:     what + "自行重复或重试 RPC 调用（经由 " + via + "）",
			Rule:        "重复的调用只在共享调度器（kongrpc.Scheduler）上运行，由它统一负责间隔、抖动、失败退避，以及链路不在线或界面不可见时暂停；失败重试只由链路层负责。",
			Remediation: "把这段轮询改为 Scheduler 注册的任务；一次性调用失败时直接返回错误，不要在功能代码里循环或延时重试。",
		})
	}
	var recv string
	firstSend := func(body *ast.BlockStmt) string {
		for name := range calleeNames(body) {
			if isRPC(name) {
				return name
			}
		}
		for name := range localCalleeNames(body, recv) {
			if local[name] {
				return name
			}
		}
		return ""
	}
	for _, d := range pf.astFile.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Body == nil {
			continue
		}
		recv = receiverName(fd)
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.ForStmt:
				if via := firstSend(node.Body); via != "" && bodyWaits(node.Body) {
					report(node, "循环", via)
				}
			case *ast.RangeStmt:
				if via := firstSend(node.Body); via != "" && (rangesOverTimer(node.X) || bodyWaits(node.Body)) {
					report(node, "循环", via)
				}
			case *ast.CallExpr:
				if !isPkgCall(node, "time", "AfterFunc") || len(node.Args) != 2 {
					return true
				}
				lit, ok := node.Args[1].(*ast.FuncLit)
				if !ok {
					return true
				}
				callees := localCalleeNames(lit.Body, recv)
				if via := firstSend(lit.Body); via != "" && (callees[fd.Name.Name] || g.reaches(callees, fd.Name.Name)) {
					report(node, "time.AfterFunc 回调", via)
				}
			}
			return true
		})
	}
}

func isPkgCall(call *ast.CallExpr, pkg, name string) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == pkg
}

// bodyWaits reports whether body sleeps or waits on a timer: time.Sleep,
// time.After or time.Tick, or a receive from a timer's or ticker's C.
func bodyWaits(body *ast.BlockStmt) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CallExpr:
			if isPkgCall(node, "time", "Sleep") || isPkgCall(node, "time", "After") || isPkgCall(node, "time", "Tick") {
				found = true
			}
		case *ast.UnaryExpr:
			if sel, ok := node.X.(*ast.SelectorExpr); ok && node.Op.String() == "<-" && sel.Sel.Name == "C" {
				found = true
			}
		}
		return !found
	})
	return found
}

// rangesOverTimer reports whether a range clause reads a timer's or
// ticker's C, or time.Tick.
func rangesOverTimer(x ast.Expr) bool {
	switch e := x.(type) {
	case *ast.SelectorExpr:
		return e.Sel.Name == "C"
	case *ast.CallExpr:
		return isPkgCall(e, "time", "Tick")
	}
	return false
}

// calleeNames returns the names of the functions body calls.
func calleeNames(body *ast.BlockStmt) map[string]bool {
	out := map[string]bool{}
	ast.Inspect(body, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if name := calleeName(call.Fun); name != "" {
				out[name] = true
			}
		}
		return true
	})
	return out
}

// receiverName is the name of fd's receiver, or "".
func receiverName(fd *ast.FuncDecl) string {
	if fd.Recv == nil || len(fd.Recv.List) == 0 || len(fd.Recv.List[0].Names) == 0 {
		return ""
	}
	return fd.Recv.List[0].Names[0].Name
}

// localCalleeNames returns the package functions body calls, and the methods
// it calls on recv.
func localCalleeNames(body *ast.BlockStmt, recv string) map[string]bool {
	return localCallees(body, recv, false)
}

// directLocalCalleeNames is localCalleeNames without the calls inside
// function literals that body does not call on the spot.
func directLocalCalleeNames(body *ast.BlockStmt, recv string) map[string]bool {
	return localCallees(body, recv, true)
}

func localCallees(body *ast.BlockStmt, recv string, direct bool) map[string]bool {
	out := map[string]bool{}
	invoked := map[*ast.FuncLit]bool{}
	ast.Inspect(body, func(n ast.Node) bool {
		if lit, ok := n.(*ast.FuncLit); ok && direct && !invoked[lit] {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if lit, ok := call.Fun.(*ast.FuncLit); ok {
			invoked[lit] = true
		}
		switch f := call.Fun.(type) {
		case *ast.Ident:
			out[f.Name] = true
		case *ast.SelectorExpr:
			if id, ok := f.X.(*ast.Ident); ok && recv != "" && id.Name == recv {
				out[f.Sel.Name] = true
			}
		}
		return true
	})
	return out
}
