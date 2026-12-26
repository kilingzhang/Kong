package archlint

import (
	"fmt"
	"go/ast"
	"go/token"
	"sort"
	"strconv"
	"strings"
)

func checkFileDecls(pf *parsedFile, violations *[]Violation) {
	for _, decl := range pf.astFile.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			checkFuncDecl(pf, d, violations)
		case *ast.GenDecl:
			checkGenDecl(pf, d, violations)
		}
	}
}

func checkFuncDecl(pf *parsedFile, d *ast.FuncDecl, violations *[]Violation) {
	if d.Name == nil {
		return
	}
	pos := pf.fset.Position(d.Pos())
	endPos := pf.fset.Position(d.End())
	recv := recvTypeName(d.Recv)

	if patchSymRe.MatchString(d.Name.Name) {
		*violations = append(*violations, Violation{
			File:    pf.relPath,
			Line:    pos.Line,
			Col:     pos.Column,
			Code:    CodeNaming,
			Summary: fmt.Sprintf("函数或方法名 %q 含有禁止的批次/版本号/兼容后缀（M2/Batch/Group/V2/Compat/Shim）", d.Name.Name),
			Rule:    "标识符必须按真实业务职责命名；改需求时应原地替换旧实现，禁止并存 Foo 与 FooV2/FooM2/FooCompat（AGENTS.md: Clean replacement & Domain-owned naming）。",
			Remediation: fmt.Sprintf(
				"请去掉 %q 中的批次或版本后缀，改为描述业务动作的清晰名称，并同步删除被替代的旧版同名函数。",
				d.Name.Name,
			),
		})
	}

	if params := countFieldListNames(d.Type.Params); params > DefaultMaxFuncParams {
		*violations = append(*violations, Violation{
			File:    pf.relPath,
			Line:    pos.Line,
			Col:     pos.Column,
			Code:    CodeParams,
			Summary: fmt.Sprintf("函数 %s 位置参数过多（当前 %d 个 > 上限 %d 个）", displaySym(recv, d.Name.Name), params, DefaultMaxFuncParams),
			Rule:    fmt.Sprintf("函数位置参数不得超过 %d 个，防止调用点传入一长串难以辨认的布尔值与空字符串。", DefaultMaxFuncParams),
			Remediation: fmt.Sprintf(
				"请将 %s 的相关配置或请求输入封装为一个具名参数结构体（如 xxxRequest / xxxOptions），替代继续追加位置参数。",
				displaySym(recv, d.Name.Name),
			),
		})
	}

	if fnLines := endPos.Line - pos.Line + 1; fnLines > DefaultMaxFuncLines {
		*violations = append(*violations, Violation{
			File:    pf.relPath,
			Line:    pos.Line,
			Col:     pos.Column,
			Code:    CodeSize,
			Summary: fmt.Sprintf("函数 %s 长度超标（%d 行 > 上限 %d 行）", displaySym(recv, d.Name.Name), fnLines, DefaultMaxFuncLines),
			Rule:    fmt.Sprintf("单个函数或方法不得超过 %d 行，确保单一职责与良好的局部可读性。", DefaultMaxFuncLines),
			Remediation: fmt.Sprintf(
				"请按阶段或子组件将 %s 拆分为多个命名清晰的辅助函数（每个不超过 %d 行）。",
				displaySym(recv, d.Name.Name), DefaultMaxFuncLines,
			),
		})
	}

	if d.Body != nil {
		inspectRuntimeInvariants(pf, d.Body, false, violations)
	}
}

func checkTestFileInvariants(pf *parsedFile, violations *[]Violation) {
	if pf == nil || pf.astFile == nil {
		return
	}
	for _, decl := range pf.astFile.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Body != nil {
				inspectRuntimeInvariants(pf, d.Body, true, violations)
			}
		case *ast.GenDecl:
			if d.Tok != token.VAR {
				continue
			}
			for _, sp := range d.Specs {
				vs, ok := sp.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, nameIdent := range vs.Names {
					if nameIdent == nil || nameIdent.Name == "_" {
						continue
					}
					pos := pf.fset.Position(nameIdent.Pos())
					if pf.isAllowed(pos.Line, CodeGlobalMap) {
						continue
					}
					var val ast.Expr
					if i < len(vs.Values) {
						val = vs.Values[i]
					}
					if isMutableGlobalMap(vs.Type, val) {
						*violations = append(*violations, Violation{
							File:    pf.relPath,
							Line:    pos.Line,
							Col:     pos.Column,
							Code:    CodeGlobalMap,
							Summary: fmt.Sprintf("禁止在测试文件中使用包级可变全局字典 `var %s`", nameIdent.Name),
							Rule:    "包级可变全局 map 会破坏隔离测试并发安全并在重复用例间污染状态（AGENTS.md: Ultra-low resource footprint）。",
							Remediation: fmt.Sprintf(
								"请将 `%s` 改为测试函数局部 map 或测试夹具结构体字段；若确需受控全局表，请标注 `//archlint:allow ARCH-GLOBAL-MAP <原因>`。",
								nameIdent.Name,
							),
						})
					}
				}
			}
		}
	}
}

func checkGenDecl(pf *parsedFile, d *ast.GenDecl, violations *[]Violation) {
	switch d.Tok {
	case token.TYPE:
		for _, sp := range d.Specs {
			ts, ok := sp.(*ast.TypeSpec)
			if !ok || ts.Name == nil {
				continue
			}
			pos := pf.fset.Position(ts.Pos())
			if patchSymRe.MatchString(ts.Name.Name) {
				*violations = append(*violations, Violation{
					File:        pf.relPath,
					Line:        pos.Line,
					Col:         pos.Column,
					Code:        CodeNaming,
					Summary:     fmt.Sprintf("类型名 %q 含有禁止的批次/版本号/兼容后缀", ts.Name.Name),
					Rule:        "类型必须按业务概念命名，禁止新增 *M2、*Batch1、*V2、*Compat 等过渡命名类型。",
					Remediation: fmt.Sprintf("请将 %q 重命名为准确的业务领域类型名，并清理被替代的旧结构体定义。", ts.Name.Name),
				})
			}

			st, isStruct := ts.Type.(*ast.StructType)
			if !isStruct || st.Fields == nil || pf.isAllowed(pos.Line, CodeState) {
				continue
			}
			total, bools, syncs := countStructMetrics(st)
			if total > DefaultMaxStructFields || bools > DefaultMaxStructBools || syncs > DefaultMaxStructSyncs {
				*violations = append(*violations, Violation{
					File: pf.relPath,
					Line: pos.Line,
					Col:  pos.Column,
					Code: CodeState,
					Summary: fmt.Sprintf(
						"结构体超标 %s（当前 fields=%d, bool=%d, sync=%d；上限 fields<=%d, bool<=%d, sync<=%d）",
						ts.Name.Name, total, bools, syncs, DefaultMaxStructFields, DefaultMaxStructBools, DefaultMaxStructSyncs,
					),
					Rule: "禁止构造膨胀结构体或堆叠松散布尔开关/锁；超过 2 个互斥状态必须建模为枚举或独立子结构体（AGENTS.md: Explicit state ownership）。",
					Remediation: fmt.Sprintf(
						"请拆解 %s：(1) 若为互斥弹窗、菜单或模式开关，请合并为单一枚举字段；(2) 若为某项功能的一组状态，请封装为独立内聚子结构体后再组合挂载；若为纯序列化协议 Schema，请标注 `//archlint:allow ARCH-STATE <原因>`。",
						ts.Name.Name,
					),
				})
			}
		}

	case token.VAR:
		for _, sp := range d.Specs {
			vs, ok := sp.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, nameIdent := range vs.Names {
				if nameIdent == nil || nameIdent.Name == "_" {
					continue
				}
				pos := pf.fset.Position(nameIdent.Pos())
				if pf.isAllowed(pos.Line, CodeGlobalMap) {
					continue
				}
				var val ast.Expr
				if i < len(vs.Values) {
					val = vs.Values[i]
				}
				if isMutableGlobalMap(vs.Type, val) {
					*violations = append(*violations, Violation{
						File:    pf.relPath,
						Line:    pos.Line,
						Col:     pos.Column,
						Code:    CodeGlobalMap,
						Summary: fmt.Sprintf("禁止使用包级可变全局字典 `var %s`", nameIdent.Name),
						Rule:    "包级可变全局 map 极易在多面板/多会话关闭后遗留未回收键值造成内存泄漏，且破坏隔离测试并发安全（AGENTS.md: Ultra-low resource footprint）。",
						Remediation: fmt.Sprintf(
							"请将 `%s` 移入拥有明确生命周期与销毁清理钩子的宿主实例（如 Pane、Session 或 Service 子组件）字段中；若确为带容量/引用计数清理的受控全局表，请在声明处标注 `//archlint:allow ARCH-GLOBAL-MAP <原因>`。",
							nameIdent.Name,
						),
					})
				}
			}
		}
	}
}

func inspectRuntimeInvariants(pf *parsedFile, body *ast.BlockStmt, isTest bool, violations *[]Violation) {
	inKongd := !isTest && strings.HasPrefix(pf.relPath, "internal/kongd/")
	skipLoopExec := isTest || strings.HasPrefix(pf.relPath, "script/") || strings.HasPrefix(pf.relPath, "cmd/")
	var loopStack []bool
	loopDepth := 0
	ast.Inspect(body, func(n ast.Node) bool {
		if n == nil {
			if len(loopStack) > 0 {
				if loopStack[len(loopStack)-1] {
					loopDepth--
				}
				loopStack = loopStack[:len(loopStack)-1]
			}
			return false
		}
		_, isFor := n.(*ast.ForStmt)
		_, isRange := n.(*ast.RangeStmt)
		isLoop := isFor || isRange
		loopStack = append(loopStack, isLoop)
		if isLoop {
			loopDepth++
		}
		switch node := n.(type) {
		case *ast.CallExpr:
			if sel, ok := node.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "CommandContext" && isExecCommandCall(node) && !isTest && !mayUseCommandContext(pf.relPath) {
				pos := pf.fset.Position(node.Pos())
				if !pf.isAllowed(pos.Line, CodeSubproc) {
					*violations = append(*violations, Violation{
						File:        pf.relPath,
						Line:        pos.Line,
						Col:         pos.Column,
						Code:        CodeSubproc,
						Summary:     "禁止在生产代码中直接调用 exec.CommandContext",
						Rule:        "外部程序遗留的后台子进程会一直占用输出管道，使 exec.CommandContext 的 Wait 在超时后仍继续等待（见 internal/childproc 包注释）。",
						Remediation: "请改用 `childproc.Command(ctx, name, args...)`（kong/internal/childproc），它保证在程序结束或超时后 2 秒内返回，并在 Windows 上隐藏控制台窗口。",
					})
				}
			}
			if cmdName, ok := extractExecCommandBinary(node); ok && (cmdName == "ps" || cmdName == "/bin/ps") {
				pos := pf.fset.Position(node.Pos())
				if !pf.isAllowed(pos.Line, CodeSubproc) {
					*violations = append(*violations, Violation{
						File:        pf.relPath,
						Line:        pos.Line,
						Col:         pos.Column,
						Code:        CodeSubproc,
						Summary:     fmt.Sprintf("禁止在生产代码中调用外部 %q 子进程采样进程状态", cmdName),
						Rule:        "Kong 常驻运行严禁通过拉起外部 ps 子进程采集进程树或资源状态（AGENTS.md: No serial subprocesses in loops）。",
						Remediation: "请删除 exec.Command(\"ps\", ...) 调用，改用 `kong/internal/resourcediag` 包提供的零子进程原生系统进程表批量采样接口。",
					})
				}
			} else if !skipLoopExec && loopDepth > 0 && isExecCommandCall(node) {
				pos := pf.fset.Position(node.Pos())
				if !pf.isAllowed(pos.Line, CodeSubproc) {
					*violations = append(*violations, Violation{
						File:        pf.relPath,
						Line:        pos.Line,
						Col:         pos.Column,
						Code:        CodeSubproc,
						Summary:     "禁止在循环内直接调用 exec.Command / exec.CommandContext 启动外部子进程",
						Rule:        "Kong 严禁在 for/range 循环内串行启动外部子进程（AGENTS.md: No serial subprocesses in loops）。",
						Remediation: "请将多次外部命令合并为单次批量调用或缓存不可变元数据；若确为有界固定项且无法批量化，请在调用处标注 `//archlint:allow ARCH-SUBPROC <原因>`。",
					})
				}
			}
		case *ast.BasicLit:
			if node.Kind != token.STRING {
				return true
			}
			if inKongd {
				inspectKongdStringLit(pf, node, violations)
			}
			if strings.Contains(node.Value, "x-apple.systempreferences:") {
				pos := pf.fset.Position(node.Pos())
				if !pf.isAllowed(pos.Line, CodeTCC) {
					*violations = append(*violations, Violation{
						File:        pf.relPath,
						Line:        pos.Line,
						Col:         pos.Column,
						Code:        CodeTCC,
						Summary:     "禁止直接拼接 `x-apple.systempreferences:` 跳转系统设置",
						Rule:        "所有操作系统 TCC 权限检查、申请与系统设置恢复引导必须统一使用 MyGo `permissionflow`（AGENTS.md: Permissions and TCC）。",
						Remediation: "请删除手写的 `open x-apple.systempreferences:...` 调用，改用 MyGo `permissionflow` 及 `permissionflow.Guide` 处理权限引导。",
					})
				}
			}
		case *ast.Ident:
			if !isTest && driverBypassSymbols[node.Name] && !strings.HasPrefix(pf.relPath, "internal/archlint/") {
				pos := pf.fset.Position(node.Pos())
				*violations = append(*violations, Violation{
					File:        pf.relPath,
					Line:        pos.Line,
					Col:         pos.Column,
					Code:        CodeDriverBypass,
					Summary:     fmt.Sprintf("禁止通过逃生口 %q 绕过 ProviderDriver 直通 Service 内部实现", node.Name),
					Rule:        "所有引擎（含 Codex / Antigravity / Claude）必须通过 ProviderDriver / ProviderSession 和可选能力接口执行，禁止绕过逃生口。",
					Remediation: "请将引擎差异封装在各自驱动包内，并通过 internal/agentsvc/driver_capabilities.go 中的窄接口暴露能力。",
				})
			}
			if tccSymbols[node.Name] {
				pos := pf.fset.Position(node.Pos())
				if !pf.isAllowed(pos.Line, CodeTCC) {
					*violations = append(*violations, Violation{
						File:        pf.relPath,
						Line:        pos.Line,
						Col:         pos.Column,
						Code:        CodeTCC,
						Summary:     fmt.Sprintf("禁止散落直接调用底层 TCC API %q", node.Name),
						Rule:        "禁止在业务代码中散落调用 AXIsProcessTrusted 或 CGRequestScreenCaptureAccess（AGENTS.md: Permissions and TCC）。",
						Remediation: "请统一通过 MyGo `permissionflow` 进行被动预检、用户显式触发申请与 `permissionflow.Guide` 恢复提示。",
					})
				}
			}
		}
		return true
	})
}

func isExecCommandCall(call *ast.CallExpr) bool {
	return execCommandArg(call) >= 0
}

// execCommandArg returns which argument of a call that starts a program is the
// name of it, or -1 for any other call.
func execCommandArg(call *ast.CallExpr) int {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return -1
	}
	pkgIdent, ok := sel.X.(*ast.Ident)
	if !ok {
		return -1
	}
	switch pkgIdent.Name + "." + sel.Sel.Name {
	case "exec.Command":
		return 0
	case "exec.CommandContext", "childproc.Command":
		return 1
	}
	return -1
}

// mayUseCommandContext tells the code that starts programs without childproc:
// childproc itself, and tools that do not run in the app or its server.
func mayUseCommandContext(relPath string) bool {
	if !strings.HasPrefix(relPath, "internal/") {
		return true
	}
	for _, dir := range []string{"internal/childproc/", "internal/archlint/", "internal/creation/", "internal/testpreview/"} {
		if strings.HasPrefix(relPath, dir) {
			return true
		}
	}
	return false
}

func inspectKongdStringLit(pf *parsedFile, node *ast.BasicLit, violations *[]Violation) {
	unq, err := strconv.Unquote(node.Value)
	if err != nil {
		return
	}
	pos := pf.fset.Position(node.Pos())
	if legacyProviderEvents[unq] {
		*violations = append(*violations, Violation{
			File:        pf.relPath,
			Line:        pos.Line,
			Col:         pos.Column,
			Code:        CodeDriverBypass,
			Summary:     fmt.Sprintf("禁止使用按引擎拆分的旧推送事件 %q", unq),
			Rule:        "所有引擎状态与二进制推送事件必须统一使用 `provider_status_changed` / `provider_binary_changed`。",
			Remediation: "请改用统一事件名 `provider_status_changed`（ProviderStatusSnapshot）或 `provider_binary_changed`（ProviderBinaryState）。",
		})
		return
	}
	for _, pfx := range legacyProviderRPCPrefixes {
		if unq == pfx || strings.HasPrefix(unq, pfx) {
			*violations = append(*violations, Violation{
				File:        pf.relPath,
				Line:        pos.Line,
				Col:         pos.Column,
				Code:        CodeDriverBypass,
				Summary:     fmt.Sprintf("禁止在 kongd 中路由按引擎拆分的旧 RPC %q", unq),
				Rule:        "引擎状态、认证、二进制、模型、技能和外部会话导入必须统一通过 `provider.*` RPC 路由。",
				Remediation: "请在 internal/kongd/provider_methods.go 通过 `provider.*` 暴露能力，并在驱动侧实现对应可选能力接口。",
			})
			return
		}
	}
}

type declCandidate struct {
	kind string
	name string
	recv string
	file string
	line int
	col  int
}

func checkPkgDeadSymbols(pp *parsedPkg, violations *[]Violation) {
	isMainPkg := pp.relDir == "."
	declIdents := make(map[*ast.Ident]bool)
	prodRefs := make(map[string]int)
	testRefs := make(map[string]int)
	var candidates []declCandidate

	for _, pf := range pp.files {
		if !pf.isTest && !pf.generated {
			collectDeadCandidates(pf, isMainPkg, declIdents, &candidates)
		}
	}
	for _, pf := range pp.files {
		ast.Inspect(pf.astFile, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok || id.Name == "_" || declIdents[id] {
				return true
			}
			if pf.isTest {
				testRefs[id.Name]++
			} else {
				prodRefs[id.Name]++
			}
			return true
		})
	}

	seen := make(map[string]bool)
	for _, c := range candidates {
		if prodRefs[c.name] > 0 {
			continue
		}
		key := fmt.Sprintf("%s:%s:%s", pp.relDir, c.kind, strings.TrimPrefix(c.recv+".", ".")+c.name)
		if seen[key] {
			continue
		}
		seen[key] = true

		if testRefs[c.name] > 0 {
			*violations = append(*violations, Violation{
				File:    c.file,
				Line:    c.line,
				Col:     c.col,
				Code:    CodeTestOnly,
				Summary: fmt.Sprintf("生产符号 %s %s 在正式代码中零调用，仅被测试文件引用", c.kind, displaySym(c.recv, c.name)),
				Rule:    "当需求改版或实现迁移后，禁止让废弃的生产代码仅靠旧单元测试维持引用（AGENTS.md: Clean replacement on requirement pivots）。",
				Remediation: fmt.Sprintf(
					"若原业务分支已下线，请将 %s 连同只断言它的旧单测一并删除；若该符号仅用于测试构造或断言辅助，请直接移入同包的 `*_test.go` 文件中（特殊测试注入点可标注 `//archlint:keep <原因>`）。",
					displaySym(c.recv, c.name),
				),
			})
		} else {
			*violations = append(*violations, Violation{
				File:    c.file,
				Line:    c.line,
				Col:     c.col,
				Code:    CodeDead,
				Summary: fmt.Sprintf("未使用的死代码符号 %s %s（生产与测试代码均无引用）", c.kind, displaySym(c.recv, c.name)),
				Rule:    "禁止在代码库中遗留无任何调用方的死函数、死方法或死类型。",
				Remediation: fmt.Sprintf(
					"若 %s 为本次新写功能但尚未接入调用链，请完成调用接线；若为重构替换后的旧残留代码，请直接删除该定义及关联死辅助函数。",
					displaySym(c.recv, c.name),
				),
			})
		}
	}
}

func collectDeadCandidates(pf *parsedFile, isMainPkg bool, declIdents map[*ast.Ident]bool, candidates *[]declCandidate) {
	for _, d := range pf.astFile.Decls {
		switch decl := d.(type) {
		case *ast.FuncDecl:
			if decl.Name == nil {
				continue
			}
			declIdents[decl.Name] = true
			name := decl.Name.Name
			pos := pf.fset.Position(decl.Pos())
			if name == "main" || name == "init" || name == "_" ||
				hasExportOrLinkname(decl.Doc) ||
				pf.keepLines[pos.Line] ||
				pf.isAllowed(pos.Line, CodeDead) ||
				pf.isAllowed(pos.Line, CodeTestOnly) {
				continue
			}
			recv := recvTypeName(decl.Recv)
			if ast.IsExported(name) && (!isMainPkg || recv != "") {
				continue
			}
			kind := "func"
			if recv != "" {
				kind = "method"
			}
			*candidates = append(*candidates, declCandidate{
				kind: kind, name: name, recv: recv,
				file: pf.relPath, line: pos.Line, col: pos.Column,
			})
		case *ast.GenDecl:
			if decl.Tok != token.TYPE {
				continue
			}
			docKeep := hasExportOrLinkname(decl.Doc)
			declLine := pf.fset.Position(decl.Pos()).Line
			for _, sp := range decl.Specs {
				ts, ok := sp.(*ast.TypeSpec)
				if !ok || ts.Name == nil || ts.Name.Name == "_" {
					continue
				}
				declIdents[ts.Name] = true
				pos := pf.fset.Position(ts.Pos())
				if docKeep || hasExportOrLinkname(ts.Doc) ||
					pf.keepLines[declLine] || pf.keepLines[pos.Line] ||
					pf.isAllowed(pos.Line, CodeDead) || pf.isAllowed(pos.Line, CodeTestOnly) {
					continue
				}
				if !isMainPkg && ast.IsExported(ts.Name.Name) {
					continue
				}
				*candidates = append(*candidates, declCandidate{
					kind: "type", name: ts.Name.Name,
					file: pf.relPath, line: pos.Line, col: pos.Column,
				})
			}
		}
	}
}

func checkPkgTwinCollisions(pp *parsedPkg, violations *[]Violation) {
	baseDecls := make(map[string]string)
	for _, pf := range pp.files {
		if pf.isTest || pf.generated {
			continue
		}
		for _, decl := range pf.astFile.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Name != nil {
					baseDecls[qualifySym("", recvTypeName(d.Recv), d.Name.Name)] = pf.relPath
				}
			case *ast.GenDecl:
				if d.Tok == token.TYPE {
					for _, sp := range d.Specs {
						if ts, ok := sp.(*ast.TypeSpec); ok && ts.Name != nil {
							baseDecls[qualifySym("", "", ts.Name.Name)] = pf.relPath
						}
					}
				}
			}
		}
	}
	for _, pf := range pp.files {
		if pf.isTest || pf.generated {
			continue
		}
		for _, decl := range pf.astFile.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Name == nil {
				continue
			}
			m := twinSufRe.FindStringSubmatch(fn.Name.Name)
			if m == nil || m[1] == "" {
				continue
			}
			recv := recvTypeName(fn.Recv)
			origFile, hasBase := baseDecls[qualifySym("", recv, m[1])]
			if !hasBase {
				continue
			}
			pos := pf.fset.Position(fn.Pos())
			*violations = append(*violations, Violation{
				File:    pf.relPath,
				Line:    pos.Line,
				Col:     pos.Column,
				Code:    CodeNaming,
				Summary: fmt.Sprintf("同包内同时存在 %s 与新旧并存变体 %s（原定义位于 %s）", displaySym(recv, m[1]), displaySym(recv, fn.Name.Name), origFile),
				Rule:    "禁止在同包内并存 foo 与 fooNew/fooNext/fooV2/fooLegacy 双套实现（AGENTS.md: Clean replacement on requirement pivots）。",
				Remediation: fmt.Sprintf(
					"请直接原地更新 %s 的实现并删除过渡变体 %s，统一所有调用点。",
					displaySym(recv, m[1]), displaySym(recv, fn.Name.Name),
				),
			})
		}
	}
}

func isPassThroughWrapperFile(pf *parsedFile) bool {
	if pf.hasBuild {
		return false
	}
	lower := strings.ToLower(pf.baseName)
	for _, suf := range osFileSuffixes {
		if strings.HasSuffix(lower, suf) {
			return false
		}
	}
	nonImportDecls := 0
	for _, decl := range pf.astFile.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			if d.Tok == token.IMPORT {
				continue
			}
			if d.Tok != token.TYPE {
				return false
			}
			for _, sp := range d.Specs {
				ts, ok := sp.(*ast.TypeSpec)
				if !ok || !ts.Assign.IsValid() || !isPkgSelectorType(ts.Type) {
					return false
				}
				nonImportDecls++
			}
		case *ast.FuncDecl:
			if d.Recv != nil || d.Body == nil || len(d.Body.List) != 1 || !isSinglePkgForwardStmt(d.Body.List[0]) {
				return false
			}
			nonImportDecls++
		default:
			return false
		}
	}
	return nonImportDecls >= 3
}

func isPkgSelectorType(expr ast.Expr) bool {
	switch t := expr.(type) {
	case *ast.SelectorExpr:
		_, ok := t.X.(*ast.Ident)
		return ok
	case *ast.StarExpr:
		return isPkgSelectorType(t.X)
	case *ast.ArrayType:
		return isPkgSelectorType(t.Elt)
	default:
		return false
	}
}

func isSinglePkgForwardStmt(stmt ast.Stmt) bool {
	var callExpr *ast.CallExpr
	switch s := stmt.(type) {
	case *ast.ReturnStmt:
		if len(s.Results) != 1 {
			return false
		}
		c, ok := s.Results[0].(*ast.CallExpr)
		if !ok {
			return false
		}
		callExpr = c
	case *ast.ExprStmt:
		c, ok := s.X.(*ast.CallExpr)
		if !ok {
			return false
		}
		callExpr = c
	default:
		return false
	}
	sel, ok := callExpr.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	_, ok = sel.X.(*ast.Ident)
	return ok
}

func isMutableGlobalMap(typ ast.Expr, val ast.Expr) bool {
	if _, isMapType := typ.(*ast.MapType); isMapType {
		if val == nil || isMakeMapCall(val) {
			return true
		}
		if comp, ok := val.(*ast.CompositeLit); ok && len(comp.Elts) == 0 {
			return true
		}
		return false
	}
	if val == nil {
		return false
	}
	if isMakeMapCall(val) {
		return true
	}
	if comp, ok := val.(*ast.CompositeLit); ok {
		if _, isMap := comp.Type.(*ast.MapType); isMap && len(comp.Elts) == 0 {
			return true
		}
	}
	return false
}

func isMakeMapCall(expr ast.Expr) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok || len(call.Args) == 0 {
		return false
	}
	fn, ok := call.Fun.(*ast.Ident)
	if !ok || fn.Name != "make" {
		return false
	}
	_, isMap := call.Args[0].(*ast.MapType)
	return isMap
}

func extractExecCommandBinary(call *ast.CallExpr) (string, bool) {
	argIdx := execCommandArg(call)
	if argIdx < 0 || len(call.Args) <= argIdx {
		return "", false
	}
	lit, ok := call.Args[argIdx].(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	unq, err := strconv.Unquote(lit.Value)
	if err != nil {
		return "", false
	}
	return unq, true
}

func countStructMetrics(st *ast.StructType) (total, bools, syncs int) {
	if st == nil || st.Fields == nil {
		return 0, 0, 0
	}
	for _, f := range st.Fields.List {
		n := len(f.Names)
		if n == 0 {
			n = 1
		}
		total += n
		if id, ok := f.Type.(*ast.Ident); ok && id.Name == "bool" {
			bools += n
		}
		if exprHasSyncLock(f.Type) {
			syncs += n
		}
	}
	return total, bools, syncs
}

func exprHasSyncLock(e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if ok && id.Name == "sync" && (sel.Sel.Name == "Mutex" || sel.Sel.Name == "RWMutex") {
			found = true
			return false
		}
		return true
	})
	return found
}

func countFieldListNames(fl *ast.FieldList) int {
	if fl == nil {
		return 0
	}
	total := 0
	for _, f := range fl.List {
		if len(f.Names) == 0 {
			total++
		} else {
			total += len(f.Names)
		}
	}
	return total
}

func recvTypeName(fl *ast.FieldList) string {
	if fl == nil || len(fl.List) == 0 {
		return ""
	}
	t := fl.List[0].Type
	if star, ok := t.(*ast.StarExpr); ok {
		t = star.X
	}
	switch x := t.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.IndexExpr:
		if id, ok := x.X.(*ast.Ident); ok {
			return id.Name
		}
	case *ast.IndexListExpr:
		if id, ok := x.X.(*ast.Ident); ok {
			return id.Name
		}
	}
	return "other"
}

func hasExportOrLinkname(doc *ast.CommentGroup) bool {
	if doc == nil {
		return false
	}
	for _, c := range doc.List {
		if strings.HasPrefix(c.Text, "//export ") || strings.HasPrefix(c.Text, "//go:linkname ") {
			return true
		}
	}
	return false
}

func qualifySym(pkgDir, recv, name string) string {
	if recv != "" {
		return pkgDir + ":" + recv + "." + name
	}
	return pkgDir + ":" + name
}

func displaySym(recv, name string) string {
	if recv != "" {
		return "(" + recv + ")." + name
	}
	return name
}

func suggestSiblingFiles(candidates []string, limit int) string {
	if len(candidates) == 0 {
		return ""
	}
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	return "（如 " + strings.Join(candidates, "、") + "）"
}

func sortViolations(vs []Violation) {
	sort.Slice(vs, func(i, j int) bool {
		if vs[i].File != vs[j].File {
			return vs[i].File < vs[j].File
		}
		if vs[i].Line != vs[j].Line {
			return vs[i].Line < vs[j].Line
		}
		if vs[i].Col != vs[j].Col {
			return vs[i].Col < vs[j].Col
		}
		return vs[i].Code < vs[j].Code
	})
}
