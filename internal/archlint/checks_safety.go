package archlint

import (
	"fmt"
	"go/ast"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var (
	launchctlSubmitRe = regexp.MustCompile(`\blaunchctl\s+submit\b`)
	adhocSignFlagRe   = regexp.MustCompile(`(?:^|\s)(?:-sign|--sign|-s)(?:\s+|=)-(?:\s|$|"|')`)
)

func checkSafetyInvariants(pp *parsedPkg, pf *parsedFile, violations *[]Violation) {
	if pf == nil || pf.astFile == nil || pf.generated {
		return
	}
	inScriptOrCmd := strings.HasPrefix(pp.relDir, "script/") || pp.relDir == "script" || strings.HasPrefix(pp.relDir, "cmd/")
	isUI := !pf.isTest && (pp.relDir == "." || strings.HasPrefix(pp.relDir, "internal/ui/"))

	for _, decl := range pf.astFile.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		if pf.isTest && !inScriptOrCmd {
			checkTestClaudeExec(pf, fn.Body, violations)
		}
		checkLaunchctlSubmit(pf, fn.Body, violations)
		if isUI {
			checkUIBlockScrollGuards(pf, fn, violations)
		}
	}
}

func checkTestClaudeExec(pf *parsedFile, body *ast.BlockStmt, violations *[]Violation) {
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		bin, ok := extractExecCommandBinary(call)
		if !ok {
			return true
		}
		base := filepath.Base(bin)
		if base != "claude" {
			return true
		}
		pos := pf.fset.Position(call.Pos())
		if pf.isAllowed(pos.Line, CodeSubproc) {
			return true
		}
		*violations = append(*violations, Violation{
			File:        pf.relPath,
			Line:        pos.Line,
			Col:         pos.Column,
			Code:        CodeSubproc,
			Summary:     fmt.Sprintf("测试代码禁止直接调用真实外部 %q 二进制", bin),
			Rule:        "自动化测试必须保持 100% 离线，禁止拉起本机真实 Claude Code 进程。",
			Remediation: "请改用临时假可执行文件、注入 Transport 响应或 third_party/claude-sdk-go/claude/testdata/replay/ 离线回放语料。",
		})
		return true
	})
}

func checkLaunchctlSubmit(pf *parsedFile, body *ast.BlockStmt, violations *[]Violation) {
	ast.Inspect(body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CallExpr:
			bin, args, ok := extractExecCommandBinaryAndArgs(node)
			if !ok || filepath.Base(bin) != "launchctl" {
				return true
			}
			if len(args) > 0 && args[0] == "submit" {
				pos := pf.fset.Position(node.Pos())
				*violations = append(*violations, unsafeExecViolation(
					pf.relPath, pos.Line, pos.Column,
					"禁止调用 `launchctl submit` 启动后台任务",
					"`launchctl submit` 会隐式启用 KeepAlive，导致退出码为 0 的脚本每约 13 秒循环重启。",
					"请改用 `nohup`/`setsid`，或写入 `KeepAlive=false` 的一次性 plist 后通过 `launchctl bootstrap` 与 `bootout` 管理。",
				))
			}
		case *ast.BasicLit:
			if node.Kind != token.STRING {
				return true
			}
			unq, err := strconv.Unquote(node.Value)
			if err == nil && launchctlSubmitRe.MatchString(unq) {
				pos := pf.fset.Position(node.Pos())
				*violations = append(*violations, unsafeExecViolation(
					pf.relPath, pos.Line, pos.Column,
					"禁止在命令字符串中使用 `launchctl submit`",
					"`launchctl submit` 会隐式启用 KeepAlive，引起无限重启循环。",
					"请改用 `launchctl bootstrap`（显式 KeepAlive=false）或 `nohup`/`setsid`。",
				))
			}
		}
		return true
	})
}

func extractExecCommandBinaryAndArgs(call *ast.CallExpr) (string, []string, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", nil, false
	}
	pkgIdent, ok := sel.X.(*ast.Ident)
	if !ok || pkgIdent.Name != "exec" {
		return "", nil, false
	}
	argIdx := -1
	switch sel.Sel.Name {
	case "Command":
		argIdx = 0
	case "CommandContext":
		argIdx = 1
	default:
		return "", nil, false
	}
	if len(call.Args) <= argIdx {
		return "", nil, false
	}
	bin, ok := stringLitValue(call.Args[argIdx])
	if !ok {
		return "", nil, false
	}
	var rest []string
	for _, a := range call.Args[argIdx+1:] {
		if s, ok := stringLitValue(a); ok {
			rest = append(rest, s)
		} else {
			rest = append(rest, "")
		}
	}
	return bin, rest, true
}

func stringLitValue(expr ast.Expr) (string, bool) {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	unq, err := strconv.Unquote(lit.Value)
	if err != nil {
		return "", false
	}
	return unq, true
}

func checkUIBlockScrollGuards(pf *parsedFile, fn *ast.FuncDecl, violations *[]Violation) {
	if funcTakesUIContext(fn) {
		inspectBlockScrollAssignments(pf, fn.Body, false, violations)
		return
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || !isRenderDrawCall(call) {
			return true
		}
		for _, arg := range call.Args {
			if lit, ok := arg.(*ast.FuncLit); ok && lit.Body != nil {
				inspectBlockScrollAssignments(pf, lit.Body, false, violations)
			}
		}
		return false
	})
}

func funcTakesUIContext(fn *ast.FuncDecl) bool {
	if fn.Type == nil || fn.Type.Params == nil {
		return false
	}
	for _, field := range fn.Type.Params.List {
		star, ok := field.Type.(*ast.StarExpr)
		if !ok {
			continue
		}
		sel, ok := star.X.(*ast.SelectorExpr)
		if !ok {
			continue
		}
		if id, ok := sel.X.(*ast.Ident); ok && id.Name == "ui" && sel.Sel.Name == "Context" {
			return true
		}
	}
	return false
}

func isRenderDrawCall(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel == nil {
		return false
	}
	return sel.Sel.Name == "Draw" || sel.Sel.Name == "DrawOver"
}

func isActionCallbackCall(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel == nil {
		return false
	}
	switch sel.Sel.Name {
	case "OnClick", "OnSubmit", "OnChange", "OnShortcut", "OnDoubleClick",
		"BindTouchClick", "BindTouchClickEnabled", "After", "Update", "PostHubUIUpdate":
		return true
	}
	return false
}

func inspectBlockScrollAssignments(pf *parsedFile, block *ast.BlockStmt, guarded bool, violations *[]Violation) {
	if block == nil {
		return
	}
	curGuarded := guarded
	for _, stmt := range block.List {
		if !curGuarded && isEarlyScrollReturnGuard(stmt) {
			curGuarded = true
		}
		inspectStmtScrollAssignments(pf, stmt, curGuarded, violations)
	}
}

func inspectStmtScrollAssignments(pf *parsedFile, stmt ast.Stmt, guarded bool, violations *[]Violation) {
	if stmt == nil {
		return
	}
	switch s := stmt.(type) {
	case *ast.BlockStmt:
		inspectBlockScrollAssignments(pf, s, guarded, violations)
	case *ast.IfStmt:
		posGuard, negGuard := evalScrollGuardCond(s.Cond)
		inspectBlockScrollAssignments(pf, s.Body, guarded || posGuard, violations)
		if s.Else != nil {
			inspectStmtScrollAssignments(pf, s.Else, guarded || negGuard, violations)
		}
	case *ast.ForStmt:
		inspectBlockScrollAssignments(pf, s.Body, guarded, violations)
	case *ast.RangeStmt:
		inspectBlockScrollAssignments(pf, s.Body, guarded, violations)
	case *ast.SwitchStmt:
		inspectBlockScrollAssignments(pf, s.Body, guarded, violations)
	case *ast.TypeSwitchStmt:
		inspectBlockScrollAssignments(pf, s.Body, guarded, violations)
	case *ast.CaseClause:
		for _, sub := range s.Body {
			inspectStmtScrollAssignments(pf, sub, guarded, violations)
		}
	case *ast.AssignStmt:
		if !guarded && s.Tok == token.ASSIGN {
			checkUnguardedScrollAssign(pf, s, violations)
		}
	case *ast.ExprStmt:
		inspectExprScrollCallbacks(pf, s.X, guarded, violations)
	}
}

func inspectExprScrollCallbacks(pf *parsedFile, expr ast.Expr, guarded bool, violations *[]Violation) {
	ast.Inspect(expr, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if isActionCallbackCall(call) {
			return false
		}
		for _, arg := range call.Args {
			if lit, ok := arg.(*ast.FuncLit); ok && lit.Body != nil {
				inspectBlockScrollAssignments(pf, lit.Body, guarded, violations)
			}
		}
		return true
	})
}

func checkUnguardedScrollAssign(pf *parsedFile, assign *ast.AssignStmt, violations *[]Violation) {
	for i, lhs := range assign.Lhs {
		if i >= len(assign.Rhs) {
			continue
		}
		sel, ok := lhs.(*ast.SelectorExpr)
		if !ok || sel.Sel == nil || sel.Sel.Name != "Y" {
			continue
		}
		if !isBottomPinExpr(assign.Rhs[i]) {
			continue
		}
		if !exprMentionsScroll(sel.X) && !exprEndsWithIdent(assign.Rhs[i], "MaxY") {
			continue
		}
		pos := pf.fset.Position(assign.Pos())
		if pf.isAllowed(pos.Line, CodeScrollGuard) {
			continue
		}
		*violations = append(*violations, Violation{
			File:        pf.relPath,
			Line:        pos.Line,
			Col:         pos.Column,
			Code:        CodeScrollGuard,
			Summary:     "渲染路径中未经 Scrolling()/Active() 守卫直接将 Scroll.Y 置底",
			Rule:        "渲染阶段或 Draw 回调中禁止无条件写 ScrollState.Y 置底，否则会打断鼠标滚轮惯性与触控板平滑滚动。",
			Remediation: "请先检查 `!scroll.Scrolling()` 或 `!scroll.Active()` 与置底条件后再赋值，或仅在 OnClick 等用户动作回调中写入（确需豁免请标注 `//archlint:allow ARCH-SCROLL-GUARD <原因>`）。",
		})
	}
}

func isBottomPinExpr(expr ast.Expr) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok || sel.Sel == nil {
		return false
	}
	if sel.Sel.Name == "MaxY" {
		return true
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == "math" && sel.Sel.Name == "MaxFloat32"
}

func exprEndsWithIdent(expr ast.Expr, name string) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	return ok && sel.Sel != nil && sel.Sel.Name == name
}

func exprMentionsScroll(expr ast.Expr) bool {
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && strings.Contains(strings.ToLower(id.Name), "scroll") {
			found = true
			return false
		}
		return true
	})
	return found
}

func isEarlyScrollReturnGuard(stmt ast.Stmt) bool {
	ifStmt, ok := stmt.(*ast.IfStmt)
	if !ok || ifStmt.Body == nil || len(ifStmt.Body.List) == 0 || ifStmt.Else != nil {
		return false
	}
	last := ifStmt.Body.List[len(ifStmt.Body.List)-1]
	_, isRet := last.(*ast.ReturnStmt)
	if !isRet {
		return false
	}
	_, negGuard := evalScrollGuardCond(ifStmt.Cond)
	return negGuard
}

// evalScrollGuardCond reports whether cond guards against active scrolling in the
// true branch (posGuard, e.g. `!s.Scrolling()`) or in the false/return path
// (negGuard, e.g. `s.Active()`).
func evalScrollGuardCond(cond ast.Expr) (posGuard, negGuard bool) {
	if cond == nil {
		return false, false
	}
	switch c := cond.(type) {
	case *ast.ParenExpr:
		return evalScrollGuardCond(c.X)
	case *ast.UnaryExpr:
		if c.Op == token.NOT {
			p, n := evalScrollGuardCond(c.X)
			return n, p
		}
	case *ast.BinaryExpr:
		lp, ln := evalScrollGuardCond(c.X)
		rp, rn := evalScrollGuardCond(c.Y)
		switch c.Op {
		case token.LAND:
			return lp || rp, false
		case token.LOR:
			return false, ln || rn
		}
	case *ast.CallExpr:
		if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel != nil {
			if sel.Sel.Name == "Scrolling" || sel.Sel.Name == "Active" {
				return false, true
			}
		}
	}
	return false, false
}

func checkRepoScripts(rootDir string, violations *[]Violation) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return
	}
	for _, sub := range []string{"script", ".github/workflows"} {
		dir := filepath.Join(absRoot, sub)
		_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil || d.IsDir() {
				return nil
			}
			ext := filepath.Ext(d.Name())
			if ext != ".sh" && ext != ".py" && ext != ".yml" && ext != ".yaml" {
				return nil
			}
			rel, rErr := filepath.Rel(absRoot, path)
			if rErr != nil {
				return nil
			}
			relSlash := filepath.ToSlash(rel)
			if strings.HasSuffix(relSlash, "_test.py") || strings.HasPrefix(filepath.Base(relSlash), "test_") {
				return nil
			}
			raw, oErr := os.ReadFile(path)
			if oErr != nil {
				return nil
			}
			scanScriptLines(relSlash, ext, string(raw), violations)
			return nil
		})
	}
}

func scanScriptLines(relPath, ext, content string, violations *[]Violation) {
	lines := strings.Split(content, "\n")
	for idx, rawLine := range lines {
		lineNo := idx + 1
		codeLine := stripScriptComment(rawLine, ext)
		if strings.TrimSpace(codeLine) == "" {
			continue
		}
		if launchctlSubmitRe.MatchString(codeLine) {
			*violations = append(*violations, unsafeExecViolation(
				relPath, lineNo, 1,
				"脚本禁止使用 `launchctl submit`",
				"`launchctl submit` 会隐式开启 KeepAlive 并触发无限重启循环。",
				"请改用 `launchctl bootstrap`（显式 KeepAlive=false）+ `bootout` 或 `nohup`/`setsid`。",
			))
		}
		if (strings.Contains(codeLine, "codesign") || strings.Contains(codeLine, "mygo build")) &&
			adhocSignFlagRe.MatchString(codeLine) {
			*violations = append(*violations, unsafeExecViolation(
				relPath, lineNo, 1,
				"禁止对 Kong macOS 产物使用 `-sign -` / `--sign -` 临时签名",
				"临时 ad-hoc 签名会丢失 TeamIdentifier，导致 macOS 26 NSGlassEffectView 玻璃材质静默退化。",
				"请改用正式 Developer ID 签名标识（`$KONG_SIGN_IDENTITY`）。",
			))
		}
	}
}

func stripScriptComment(line, ext string) string {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "#") {
		return ""
	}
	if ext == ".py" {
		return line
	}
	// Strip trailing shell/YAML comments only when '#' follows whitespace.
	for i := 1; i < len(line); i++ {
		if line[i] == '#' && (line[i-1] == ' ' || line[i-1] == '\t') {
			return line[:i]
		}
	}
	return line
}

func unsafeExecViolation(file string, line, col int, summary, rule, remediation string) Violation {
	return Violation{
		File:        file,
		Line:        line,
		Col:         col,
		Code:        CodeUnsafeExec,
		Summary:     summary,
		Rule:        rule,
		Remediation: remediation,
	}
}
