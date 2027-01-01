package archlint

import (
	"fmt"
	"strings"
)

type archLayer int

const (
	layerFoundation archLayer = iota
	layerDomain
	layerWire
	layerDriver
	layerServer
	layerClient
	layerEntry
)

type pkgRole struct {
	layer        archLayer
	name         string
	zeroKong     bool // true for kongproto / locales: 0 internal kong/* imports allowed
	uiOnly       bool // true for L0 UI primitive leaves (may import mygo/ui, UI-entry only)
	isCLI        bool // true for CLI entrypoints (isolated from L3-Client & mygo/ui)
	isTestBridge bool // true for tear/ model-test harnesses, which span both branches and UI
	isDaemon     bool // true for internal/kongd itself
	isUIFeature  bool // true for L4 internal/ui/* feature packages (isolated from siblings)
}

var foundationAllowedEdges = map[string]map[string]bool{
	"internal/aiprovider":            {"internal/kongproto": true},
	"internal/genui":                 {"internal/agentsvc/mcpapp": true},
	"internal/genui/answerui":        {"internal/genui": true},
	"internal/agentsvc/botaction":    {"internal/agentproto": true},
	"internal/agentsvc/botpersona":   {},
	"internal/agentsvc/botmemory":    {},
	"internal/agentsvc/botlife":      {"internal/agentproto": true},
	"internal/agentsvc/botrt":        {"internal/agentproto": true},
	"internal/agentsvc/botactivity":  {"internal/agentproto": true, "internal/agentsvc/botmemory": true},
	"internal/agentsvc/botinterests": {"internal/agentproto": true, "internal/agentsvc/botmemory": true, "internal/agentsvc/botrt": true},
	"internal/agentsvc/botinbox":     {"internal/agentproto": true},
	"internal/agentsvc/botownwork":   {"internal/agentproto": true, "internal/agentsvc/botmemory": true, "internal/agentsvc/botinterests": true},
	"internal/macnotices":            {"internal/agentproto": true},
	"internal/mailbox":               {"internal/agentproto": true},
	"internal/screenwatch":           {"internal/agentproto": true},
	"internal/agentsvc/botvoice":     {"internal/agentproto": true},
	"internal/agentsvc/apphub":       {"internal/agentproto": true, "internal/sealedfile": true},
	"internal/agentsvc/filehistory":  {"internal/agentproto": true, "internal/pathfmt": true},
	"internal/agentsvc/gitfacts":     {},
	"internal/agentsvc/steplock":     {},
	"internal/agentsvc/issues":       {"internal/agentproto": true, "internal/kongdb": true},
	"internal/agentsvc/flow":         {"internal/agentproto": true, "internal/kongdb": true},
	"internal/agentsvc/flow/script":  {},
	"internal/agentsvc/ledger":       {"internal/agentproto": true, "internal/agentsvc/gitfacts": true, "internal/codehost": true, "internal/kongdb": true},
	"internal/agentsvc/turnfacts":    {"internal/agentproto": true, "internal/kongproto": true},
	"internal/agentsvc/botsecrets":   {"internal/agentproto": true, "internal/sealedfile": true},
	"internal/codehost":              {"internal/agentproto": true},
	"internal/codehost/testcodehost": {},
	"internal/sealedfile":            {"internal/pathfmt": true},
	"internal/binmgr":                {"internal/silence": true},
	"internal/botbrowser":            {"internal/binmgr": true},
	"internal/agentproto":            {"internal/kongproto": true, "internal/resourcediag": true},
	"internal/citation":              {"internal/promptref": true},
	"internal/pixelart":              {"internal/cosmos": true, "internal/ui/live": true},
	"internal/pathfmt":               {"internal/kongproto": true, "internal/agentproto": true},
	"internal/workshopslot":          {"internal/kongproto": true},
	"internal/translate":             {"internal/kongproto": true, "internal/silence": true},
	"internal/testrpc":               {"internal/kongproto": true},
	"internal/wsfs":                  {"internal/kongproto": true, "internal/agentproto": true, "internal/pathfmt": true},
	"internal/wsfsclient":            {"internal/kongproto": true, "internal/pathfmt": true},
	"internal/mountpath":             {"internal/kongproto": true},
	"internal/projectsetup":          {"internal/kongproto": true, "internal/agentproto": true},
	"internal/wsfsmount":             {"internal/kongproto": true, "internal/wsfsclient": true, "internal/pathfmt": true},
	"internal/daemonctl":             {"internal/kongproto": true, "internal/pathfmt": true, "internal/applecloud": true, "internal/fdlimit": true, "internal/resourcediag": true},
	"internal/healthreport":          {"internal/agentproto": true, "internal/deviceapps": true},
	"internal/transport/remotertp":   {"internal/kongproto": true},
	"internal/transport/portfwd":     {"internal/kongproto": true},
	"internal/transport/p2p":         {"internal/kongproto": true},
	"internal/transport/netproxy":    {"internal/kongproto": true},
	"internal/transport/meshconn":    {"internal/kongproto": true, "internal/pathfmt": true, "internal/irohp2p": true, "internal/transport/p2p": true, "internal/transport/netproxy": true, "internal/transport/sshtunnel": true},
	"internal/transport/sshtunnel":   {"internal/silence": true, "internal/transport/sshagent": true, "internal/transport/sshaskpass": true},
	"internal/transport/meshjournal": {"internal/kongproto": true, "internal/transport/meshconn": true},
	"internal/creation":              {"internal/archlint": true, "internal/creation": true, "internal/kongproto": true, "internal/silence": true, "internal/workshopslot": true},
	"internal/remoteview":            {"internal/remoteview/mfdec": true},
	"internal/workbench":             {"internal/streamreveal": true, "internal/ui/kit": true, "internal/ui/live": true},
	"internal/streamreveal":          {"internal/ui/live": true},
	"internal/imageeditor":           {"internal/ui/live": true},
	"internal/ui/live":               {"internal/kongproto": true},
	"internal/ui/kit":                {"internal/ui/live": true, "resources/ui": true, "resources/appmarks": true, "resources/kubai": true, "resources/brand": true, "locales": true, "internal/pixelart": true, "internal/cosmos": true, "internal/labelmotion": true, "internal/kongproto": true, "internal/agentproto": true, "internal/previewfmt": true, "internal/assetviewer": true, "internal/pathfmt": true, "internal/remoteview/mfdec": true},
}

var foundationZeroLeaves = map[string]bool{
	"internal/kongproto": true,
	"locales":            true,
}

var foundationUIPkgs = map[string]bool{
	"internal/assetviewer":      true,
	"internal/cosmos":           true,
	"internal/imageeditor":      true,
	"internal/labelmotion":      true,
	"internal/pixelart":         true,
	"internal/previewfmt":       true,
	"internal/remoteview":       true,
	"internal/remoteview/mfdec": true,
	"internal/streamreveal":     true,
	"internal/testpreview":      true,
	"internal/windowchrome":     true,
	"internal/workbench":        true,
}

var foundationInfraPkgs = map[string]bool{
	"internal/agentsvc/botaction":    true,
	"internal/agentsvc/botpersona":   true,
	"internal/agentsvc/botmemory":    true,
	"internal/agentsvc/botlife":      true,
	"internal/agentsvc/botrt":        true,
	"internal/agentsvc/botinterests": true,
	"internal/agentsvc/botownwork":   true,
	"internal/agentsvc/steplock":     true,
	"internal/agentsvc/botactivity":  true,
	"internal/agentsvc/botinbox":     true,
	"internal/agentsvc/botvoice":     true,
	"internal/agentsvc/apphub":       true,
	"internal/agentsvc/botsecrets":   true,
	"internal/agentsvc/filehistory":  true,
	"internal/agentsvc/gitfacts":     true,
	"internal/agentsvc/issues":       true,
	"internal/agentsvc/flow":         true,
	"internal/agentsvc/flow/script":  true,
	"internal/agentsvc/ledger":       true,
	"internal/agentsvc/turnfacts":    true,
	"internal/botbrowser":            true,
	"internal/codehost":              true,
	"internal/codehost/testcodehost": true,
	"internal/deviceapps":            true,
	"internal/sealedfile":            true,
	"internal/signinsheet":           true,
	"internal/silence":               true,
	"internal/agentsvc/mcpapp":       true,
	"internal/agentproto":            true,
	"internal/aiprovider":            true,
	"internal/applecloud":            true,
	"internal/archlint":              true,
	"internal/binmgr":                true,
	"internal/childproc":             true,
	"internal/citation":              true,
	"internal/configmeta":            true,
	"internal/customizations":        true,
	"internal/daemonctl":             true,
	"internal/fdlimit":               true,
	"internal/genui":                 true,
	"internal/genui/answerui":        true,
	"internal/ioskeyboard":           true,
	"internal/irohp2p":               true,
	"internal/kongdb":                true,
	"internal/macnotices":            true,
	"internal/mailbox":               true,
	"internal/liveactivity":          true,
	"internal/mobilekeepalive":       true,
	"internal/mobilevoice":           true,
	"internal/notices":               true,
	"internal/photosave":             true,
	"internal/pathfmt":               true,
	"internal/promptref":             true,
	"internal/protowire":             true,
	"internal/redact":                true,
	"internal/resourcediag":          true,
	"internal/screenwatch":           true,
	"internal/sessionsearch":         true,
	"internal/speech":                true,
	"internal/sqlitero":              true,
	"internal/squarepic":             true,
	"internal/lightvideo":            true,
	"internal/testrpc":               true,
	"internal/translate":             true,
	"internal/workshopslot":          true,
	"internal/wsfs":                  true,
	"internal/wsfsclient":            true,
	"internal/mountpath":             true,
	"internal/projectsetup":          true,
	"internal/wsfsmount":             true,
	"internal/healthreport":          true,
}

var domainPkgs = map[string]bool{
	"internal/agentsvc":             true,
	"internal/agentsvc/services":    true,
	"internal/devicesvc":            true,
	"internal/remotehost":           true,
	"internal/remotehost/linuxhost": true,
	"internal/remotehost/winhost":   true,
	"internal/remotehost/reach":     true,
	"internal/termsvc":              true,
	"internal/usagesvc":             true,
	"internal/usagesvc/limits":      true,
}

var driverPkgs = map[string]bool{
	"internal/agentsvc/acp":            true,
	"internal/agentsvc/antigravity":    true,
	"internal/agentsvc/claude":         true,
	"internal/agentsvc/codex":          true,
	"internal/agentsvc/ctrlmcp":        true,
	"internal/agentsvc/fake":           true,
	"internal/agentsvc/pi":             true,
	"internal/agentsvc/sched/goal":     true,
	"internal/agentsvc/sched/room":     true,
	"internal/agentsvc/sched/workflow": true,
	"internal/agentsvc/worktree":       true,
}

var serverAdapterPkgs = map[string]bool{
	"internal/agentinspect":  true,
	"internal/remotehostsvc": true,
	"internal/serverui":      true,
}

// IsServerDomainPackage reports whether pkgRel (repo-relative Go package path,
// e.g. "internal/kongd", "internal/kongdb", "cmd/kong", "locales") participates
// in the ./cmd/kong server binary build closure.
func IsServerDomainPackage(pkgRel string) bool {
	pkgRel = strings.Trim(strings.TrimSpace(pkgRel), "/")
	if pkgRel == "" || pkgRel == "." {
		return false
	}
	if strings.HasPrefix(pkgRel, "cmd/kong-host") || strings.HasPrefix(pkgRel, "script/") || strings.HasPrefix(pkgRel, "tear/") {
		return false
	}
	switch pkgRel {
	case "internal/configmeta",
		"internal/ioskeyboard",
		"internal/liveactivity",
		"internal/mobilekeepalive",
		"internal/mobilevoice",
		"internal/notices",
		"internal/photosave",
		"internal/signinsheet",
		"internal/speech":
		return false
	}
	role, ok := classifyPackage(pkgRel)
	if !ok {
		return false
	}
	if role.uiOnly || role.layer == layerClient {
		return false
	}
	return true
}

func classifyPackage(pkgRel string) (pkgRole, bool) {
	switch {
	case pkgRel == ".":
		return pkgRole{layer: layerEntry, name: "L4 UI Entrypoint (main)"}, true
	case pkgRel == "resources" || pkgRel == "resources/ui" || pkgRel == "resources/kubai" || pkgRel == "resources/brand" || pkgRel == "resources/appmarks":
		return pkgRole{layer: layerFoundation, name: "L0 UI Asset Catalog", zeroKong: true, uiOnly: true}, true
	case pkgRel == "internal/ui/kit" || pkgRel == "internal/ui/live" || pkgRel == "internal/ui/textmarks":
		return pkgRole{layer: layerFoundation, name: "L0 UI Kit", uiOnly: true}, true
	case strings.HasPrefix(pkgRel, "internal/ui/"):
		return pkgRole{layer: layerEntry, name: "L4 UI Feature", uiOnly: true, isUIFeature: true}, true
	case pkgRel == "internal/servercli" || strings.HasPrefix(pkgRel, "cmd/") || strings.HasPrefix(pkgRel, "script/"):
		return pkgRole{layer: layerEntry, name: "L4 CLI Entrypoint", isCLI: true}, true
	case strings.HasPrefix(pkgRel, "tear/"):
		// The Tear model-test bridge drives real server and client state
		// machines from one harness binary. IsServerDomainPackage excludes
		// tear/, so these imports cannot enter the app's server closure or
		// trigger a background kongd restart.
		return pkgRole{layer: layerEntry, name: "L4 Model Test Bridge", isCLI: true, isTestBridge: true}, true
	case foundationZeroLeaves[pkgRel]:
		return pkgRole{layer: layerFoundation, name: "L0 Zero-Dep Protocol/Catalog", zeroKong: true}, true
	case foundationUIPkgs[pkgRel]:
		return pkgRole{layer: layerFoundation, name: "L0 UI Primitive", uiOnly: true}, true
	case foundationInfraPkgs[pkgRel] ||
		pkgRel == "internal/creation" || strings.HasPrefix(pkgRel, "internal/creation/") ||
		strings.HasPrefix(pkgRel, "internal/transport/"):
		return pkgRole{layer: layerFoundation, name: "L0 Foundation"}, true
	case domainPkgs[pkgRel]:
		return pkgRole{layer: layerDomain, name: "L1 Domain Core"}, true
	case pkgRel == "internal/kongrpc":
		return pkgRole{layer: layerWire, name: "L1-Wire Control Protocol & Client"}, true
	case driverPkgs[pkgRel]:
		return pkgRole{layer: layerDriver, name: "L2 Pluggable Driver"}, true
	case pkgRel == "internal/kongd":
		return pkgRole{layer: layerServer, name: "L3-Server Daemon (kongd)", isDaemon: true}, true
	case serverAdapterPkgs[pkgRel]:
		return pkgRole{layer: layerServer, name: "L3-Server Host Adapter"}, true
	case pkgRel == "internal/clientcache" || pkgRel == "internal/nodebridge" || strings.HasPrefix(pkgRel, "internal/client/"):
		return pkgRole{layer: layerClient, name: "L3-Client SDK & State"}, true
	default:
		return pkgRole{}, false
	}
}

const yLayerRuleSummary = "Kong 采用 Y 字形 5 层单向依赖（L0 基础原语 -> L1 领域核心 -> [L2 引擎驱动 -> L3-Server 服务端] || [L3-Client 客户端状态] -> L4 入口），严禁未归层包、跨层越权或同层非法互导。"

func checkPkgClassification(pp *parsedPkg) *Violation {
	if pp.relDir == "internal/archlint" {
		return nil
	}
	if _, ok := classifyPackage(pp.relDir); ok {
		return nil
	}
	firstFile := pp.relDir
	if len(pp.files) > 0 {
		firstFile = pp.files[0].relPath
	}
	return &Violation{
		File:    firstFile,
		Line:    1,
		Col:     1,
		Code:    CodeLayer,
		Summary: fmt.Sprintf("未归层包 %q 未登记到架构分层表", pp.relDir),
		Rule:    yLayerRuleSummary,
		Remediation: fmt.Sprintf(
			"请先明确 %s 所属职责层级并登记到 internal/archlint/layers.go（若属于客户端状态请置于 internal/client/*；若属于传输/基础原语请置于 internal/transport/* 或 L0 基础层）。",
			pp.relDir,
		),
	}
}

func checkVendorSDKImports(pkgDir string, pf *parsedFile, violations *[]Violation) {
	if pf == nil || pf.astFile == nil {
		return
	}
	for _, imp := range pf.astFile.Imports {
		impPath := strings.Trim(imp.Path.Value, `"`)
		pos := pf.fset.Position(imp.Pos())
		var badMsg, badRem string
		switch {
		case hasImportPrefix(impPath, "github.com/dominicnunez/codex-sdk-go"):
			if pkgDir != "internal/agentsvc/codex" && pkgDir != "script/record-codex-replay" {
				badMsg = fmt.Sprintf("厂商 SDK 隔离违规：%s 禁止导入 %q", pf.relPath, impPath)
				badRem = "codex-sdk-go 仅允许在 internal/agentsvc/codex 与 script/record-codex-replay 中导入；请通过 internal/agentsvc 抽象接口或 MockJSONRPCTransport 交互。"
			}
		case hasImportPrefix(impPath, "github.com/kilingzhang/claude-sdk-go"):
			if pkgDir != "internal/agentsvc/claude" && pkgDir != "script/record-claude-replay" {
				badMsg = fmt.Sprintf("厂商 SDK 隔离违规：%s 禁止导入 %q", pf.relPath, impPath)
				badRem = "claude-sdk-go 仅允许在 internal/agentsvc/claude 与 script/record-claude-replay 中导入；请通过 internal/agentsvc 抽象接口交互。"
			}
		case hasImportPrefix(impPath, "github.com/kilingzhang/acp-sdk-go"):
			if pkgDir != "internal/agentsvc/acp" && pkgDir != "internal/agentsvc/antigravity" && pkgDir != "script/record-acp-replay" {
				badMsg = fmt.Sprintf("厂商 SDK 隔离违规：%s 禁止导入 %q", pf.relPath, impPath)
				badRem = "acp-sdk-go 仅允许在 internal/agentsvc/acp、internal/agentsvc/antigravity 与 script/record-acp-replay 中导入；请通过 internal/agentsvc 抽象接口交互。"
			}
		case hasImportPrefix(impPath, "github.com/kilingzhang/fake-agent-sdk-go"):
			if pkgDir != "internal/agentsvc/fake" && !(pf.isTest && pkgDir == ".") {
				badMsg = fmt.Sprintf("厂商 SDK 隔离违规：%s 禁止导入 %q", pf.relPath, impPath)
				badRem = "fake-agent-sdk-go 在生产代码中仅允许在 internal/agentsvc/fake 中导入（根目录纯 UI *_test.go 可用于 FakeChatHarness 测试）。"
			}
		}
		if badMsg != "" {
			*violations = append(*violations, Violation{
				File:        pf.relPath,
				Line:        pos.Line,
				Col:         pos.Column,
				Code:        CodeLayer,
				Summary:     badMsg,
				Rule:        "厂商 SDK（codex-sdk-go、claude-sdk-go、acp-sdk-go、fake-agent-sdk-go）只能由配对驱动包与录制脚本直接引用，核心服务与测试均不得越权导入。",
				Remediation: badRem,
			})
		}
	}
}

func hasImportPrefix(impPath, root string) bool {
	return impPath == root || strings.HasPrefix(impPath, root+"/")
}

func checkFileLayering(pkgDir string, pf *parsedFile, violations *[]Violation) {
	srcRole, ok := classifyPackage(pkgDir)
	if !ok {
		return
	}
	for _, imp := range pf.astFile.Imports {
		impPath := strings.Trim(imp.Path.Value, `"`)
		pos := pf.fset.Position(imp.Pos())

		if impPath == "github.com/egoist/mygo/ui" || strings.HasPrefix(impPath, "github.com/egoist/mygo/ui/") {
			if forbidsMygoUI(srcRole) {
				*violations = append(*violations, Violation{
					File:        pf.relPath,
					Line:        pos.Line,
					Col:         pos.Column,
					Code:        CodeLayer,
					Summary:     fmt.Sprintf("%s (%s) 禁止导入 UI 渲染包 %q", pkgDir, srcRole.name, impPath),
					Rule:        "业务核心、引擎驱动、守护进程、CLI 与 L3-Client 客户端状态层必须保持与 GUI 渲染解耦，以便独立单测与无头编译。",
					Remediation: fmt.Sprintf("请将界面渲染代码留在根目录 package main（或 L0 UI 原语包），仅在 %s 中保留纯状态与协议逻辑。", pkgDir),
				})
			}
			continue
		}

		if !strings.HasPrefix(impPath, "kong/") {
			continue
		}
		targetRel := strings.TrimPrefix(impPath, "kong/")
		dstRole, dstOK := classifyPackage(targetRel)
		if !dstOK {
			*violations = append(*violations, Violation{
				File:        pf.relPath,
				Line:        pos.Line,
				Col:         pos.Column,
				Code:        CodeLayer,
				Summary:     fmt.Sprintf("禁止导入未归层内部包 %q", impPath),
				Rule:        yLayerRuleSummary,
				Remediation: fmt.Sprintf("请将 %s 纳入 internal/archlint/layers.go 分层定义，或改用已归层的公共包。", targetRel),
			})
			continue
		}

		if pf.isTest && pkgDir == "internal/ui/room" && targetRel == "internal/agentsvc/sched/room" {
			// The hive's screens are tested with what its computer makes of the same
			// records. Nothing of it gets into the app.
			continue
		}
		if msg, rem, bad := validateLayerEdge(pkgDir, srcRole, targetRel, dstRole); bad {
			*violations = append(*violations, Violation{
				File:        pf.relPath,
				Line:        pos.Line,
				Col:         pos.Column,
				Code:        CodeLayer,
				Summary:     msg,
				Rule:        yLayerRuleSummary,
				Remediation: rem,
			})
		}
	}
}

func forbidsMygoUI(r pkgRole) bool {
	if r.isTestBridge {
		// The model-test bridge drives real UI controllers headlessly, exactly
		// like the root UI entrypoint does. tear/ never enters a shipped build
		// closure, so this import cannot pull rendering into a product binary.
		return false
	}
	if r.layer == layerFoundation && r.uiOnly {
		return false
	}
	if r.layer == layerEntry && !r.isCLI {
		return false
	}
	return true
}

func validateLayerEdge(srcPkg string, src pkgRole, dstPkg string, dst pkgRole) (summary, remediation string, bad bool) {
	if srcPkg == dstPkg {
		return "", "", false
	}
	if src.zeroKong {
		return fmt.Sprintf("零依赖底层包 %s 禁止导入内部包 %s", srcPkg, dstPkg),
			fmt.Sprintf("请将共享常量、错误码或基础类型留在 %s，解除对 %s 的依赖。", srcPkg, dstPkg), true
	}
	if dst.uiOnly && src.layer != layerFoundation && !(src.layer == layerEntry && (!src.isCLI || src.isTestBridge)) {
		return fmt.Sprintf("UI 原语隔离违规：%s (%s) 禁止导入 UI 基础组件包 %s", srcPkg, src.name, dstPkg),
			fmt.Sprintf("%s 属于纯界面渲染原语（依赖 mygo/ui），仅允许根目录 UI 入口导入；请移除 %s 对它的依赖。", dstPkg, srcPkg), true
	}

	switch src.layer {
	case layerFoundation:
		if dst.layer != layerFoundation {
			return fmt.Sprintf("底层原语包 %s (%s) 禁止反向依赖上层包 %s (%s)", srcPkg, src.name, dstPkg, dst.name),
				fmt.Sprintf("请通过接口或回调解耦，解除 %s 对 %s 的反向引用。", srcPkg, dstPkg), true
		}
		srcKey := srcPkg
		if strings.HasPrefix(srcPkg, "internal/creation/") {
			srcKey = "internal/creation"
		}
		dstKey := dstPkg
		if strings.HasPrefix(dstPkg, "internal/creation/") {
			dstKey = "internal/creation"
		}
		// Every package that starts a program does it through childproc, which
		// stands in for os/exec and knows nothing of Kong.
		if srcKey == dstKey || dstKey == "internal/childproc" && !src.zeroKong {
			return "", "", false
		}
		if !foundationAllowedEdges[srcKey][dstKey] {
			return fmt.Sprintf("L0 基础原语同层隔离：%s 禁止横向导入 %s", srcPkg, dstPkg),
				fmt.Sprintf("L0 包默认必须彼此独立；请将共用基础工具下沉或保持 %s 零横向依赖。", srcPkg), true
		}
		return "", "", false

	case layerDomain:
		if dst.layer == layerFoundation {
			return "", "", false
		}
		if dst.layer == layerDomain &&
			((srcPkg == "internal/agentsvc" && (dstPkg == "internal/usagesvc" || dstPkg == "internal/usagesvc/limits" || dstPkg == "internal/agentsvc/services")) ||
				(srcPkg == "internal/usagesvc" && dstPkg == "internal/usagesvc/limits")) {
			return "", "", false
		}
		return fmt.Sprintf("L1 领域层越界：%s (%s) 禁止导入 %s (%s)", srcPkg, src.name, dstPkg, dst.name),
			fmt.Sprintf("L1 领域包仅可依赖 L0 基础原语（同域之间默认隔离）；请通过 L1 接口或 L3 组装层协作，勿直接导入 %s。", dstPkg), true

	case layerWire:
		if dstPkg == "internal/kongdb" || dstPkg == "internal/archlint" ||
			dstPkg == "internal/creation" || strings.HasPrefix(dstPkg, "internal/creation/") {
			return fmt.Sprintf("L1-Wire 协议客户端包 %s 禁止导入服务端实现包 %s", srcPkg, dstPkg),
				"控制面协议与客户端传输包不得依赖服务端数据库、代码验证或构建引擎包；共享类型请置于 internal/kongproto 或 internal/agentproto。", true
		}
		if dst.layer == layerFoundation {
			return "", "", false
		}
		return fmt.Sprintf("L1-Wire 协议层越界：%s 禁止导入 %s (%s)", srcPkg, dstPkg, dst.name),
			fmt.Sprintf("internal/kongrpc 仅可依赖 L0（kongdb/archlint/creation 除外），严禁导入领域核心、驱动或服务端/客户端实现 %s。", dstPkg), true

	case layerDriver:
		if dst.layer == layerFoundation || dstPkg == "internal/agentsvc" {
			return "", "", false
		}
		return fmt.Sprintf("L2 引擎驱动隔离违规：%s 禁止导入 %s (%s)", srcPkg, dstPkg, dst.name),
			fmt.Sprintf("各引擎/调度驱动仅可导入 L0 基础包与契约核心 internal/agentsvc，严禁驱动间互导或上探 %s。", dstPkg), true

	case layerServer:
		return validateServerEdge(srcPkg, src, dstPkg, dst)

	case layerClient:
		return validateClientEdge(srcPkg, dstPkg, dst)

	case layerEntry:
		return validateEntryEdge(srcPkg, src, dstPkg, dst)
	}
	return "", "", false
}

func validateServerEdge(srcPkg string, src pkgRole, dstPkg string, dst pkgRole) (string, string, bool) {
	if dst.layer == layerClient {
		return fmt.Sprintf("服务端/客户端分支隔离违规：%s (%s) 禁止导入客户端包 %s", srcPkg, src.name, dstPkg),
			fmt.Sprintf("服务端分支与客户端分支必须物理分离（确保客户端改动不影响 KongServerDomainSHA256），请勿导入 %s。", dstPkg), true
	}
	if dst.layer <= layerDriver {
		return "", "", false
	}
	if !src.isDaemon && dst.layer == layerServer {
		if dstPkg == "internal/kongd" {
			return "", "", false
		}
	}
	return fmt.Sprintf("L3-Server 层级越界：%s 禁止导入 %s (%s)", srcPkg, dstPkg, dst.name),
		fmt.Sprintf("请保持 %s 仅依赖 L0–L2（宿主适配器另可依赖 kongd），移除对 %s 的导入。", srcPkg, dstPkg), true
}

func validateClientEdge(srcPkg, dstPkg string, dst pkgRole) (string, string, bool) {
	if dstPkg == "internal/kongdb" {
		return fmt.Sprintf("L3-Client 客户端分支 %s 禁止导入服务端数据库包 internal/kongdb", srcPkg),
			"客户端本地持久化请使用 internal/clientcache 或 OS Keychain（mygo.Secrets），业务数据库仅归属服务端。", true
	}
	if dstPkg == "internal/archlint" || dstPkg == "internal/creation" || strings.HasPrefix(dstPkg, "internal/creation/") {
		return fmt.Sprintf("L3-Client 客户端分支 %s 禁止导入服务端专用包 %s", srcPkg, dstPkg),
			"客户端状态与 SDK 层仅可依赖 L0 协议/路径工具、L1-Wire 或同分支 L3-Client。", true
	}
	if dst.layer == layerFoundation || dst.layer == layerWire || dst.layer == layerClient {
		return "", "", false
	}
	return fmt.Sprintf("L3-Client 分支隔离违规：%s 禁止导入 %s (%s)", srcPkg, dstPkg, dst.name),
		fmt.Sprintf("客户端层仅可依赖 L0（kongdb/archlint/creation 除外）、L1-Wire (internal/kongrpc) 或同分支 L3-Client，严禁引入 %s。", dstPkg), true
}

func validateEntryEdge(srcPkg string, src pkgRole, dstPkg string, dst pkgRole) (string, string, bool) {
	if src.isCLI {
		if src.isTestBridge && (dst.layer == layerClient || (dst.layer == layerEntry && dst.isUIFeature)) {
			// The model-test bridge drives real client state machines and UI
			// controllers headlessly. tear/ is outside the server domain hash
			// closure, so neither import can reach a shipped binary.
			return "", "", false
		}
		if dst.layer == layerClient {
			return fmt.Sprintf("CLI/服务端入口 %s 禁止导入客户端包 %s（防止污染 KongServerDomainSHA256）", srcPkg, dstPkg),
				fmt.Sprintf("CLI 与 ./cmd/kong 服务端闭包严禁依赖 L3-Client（%s），否则改动客户端会触发后台 kongd 重启。", dstPkg), true
		}
		if dst.layer == layerEntry && srcPkg == "cmd/kong" && dstPkg == "internal/servercli" {
			return "", "", false
		}
		if dst.layer <= layerServer {
			return "", "", false
		}
		return fmt.Sprintf("L4 CLI 入口越界：%s 禁止导入 %s (%s)", srcPkg, dstPkg, dst.name),
			fmt.Sprintf("请移除 %s 对 %s 的导入。", srcPkg, dstPkg), true
	}

	// Root UI entrypoint (package main).
	if dstPkg == "internal/kongdb" {
		return "L4 UI 入口（main）禁止直接导入服务端数据库 internal/kongdb",
			"UI 必须通过 L3-Client 网关或 internal/clientcache 访问数据，不得直连服务端 SQLite。", true
	}
	if dstPkg == "internal/kongd" {
		return "L4 UI 入口（main）禁止直接导入服务端守护进程包 internal/kongd",
			"UI 必须通过 internal/kongrpc 与 internal/client/gateway 交互，不得链入 kongd 服务端实现。", true
	}
	if dstPkg == "internal/archlint" || dstPkg == "internal/creation" || strings.HasPrefix(dstPkg, "internal/creation/") {
		return fmt.Sprintf("L4 UI 入口（main）禁止直接导入服务端包 %s", dstPkg),
			"UI 请通过 internal/kongproto、internal/workshopslot 与 gateway.Client RPC 交互，勿链入服务端构建与静态检查实现。", true
	}
	if dst.isCLI {
		return fmt.Sprintf("L4 UI 入口（main）禁止导入 CLI 入口包 %s", dstPkg),
			"CLI 逻辑统一经由 ./cmd/kong 执行，UI 入口不得导入 internal/servercli。", true
	}
	if dst.layer == layerDomain {
		return fmt.Sprintf("L4 UI 入口（main）禁止直接导入 L1 领域核心 %s", dstPkg),
			"UI 只能引用 internal/agentproto、internal/kongproto 等 L0 契约，通过 internal/client/* 与 internal/kongrpc 访问服务端能力。", true
	}
	if dst.layer == layerDriver {
		return fmt.Sprintf("L4 UI 入口（main）禁止跨层直连服务端驱动 %s", dstPkg),
			"UI 严禁直接导入具体引擎/工作树驱动实现（internal/agentsvc/*），请通过 L1 模型与 gateway.Client RPC 交互。", true
	}
	if src.isUIFeature && dst.isUIFeature && !strings.HasPrefix(dstPkg, srcPkg+"/") {
		return fmt.Sprintf("L4 UI 特性包横向隔离：%s 禁止导入兄弟特性包 %s", srcPkg, dstPkg),
			fmt.Sprintf("各 internal/ui/* 特性包必须保持独立并通过 Port 接口与主壳通信，公共组件请下沉至 internal/ui/kit，移除对 %s 的导入。", dstPkg), true
	}
	if dstPkg == "internal/agentinspect" || dstPkg == "internal/remotehostsvc" || dstPkg == "internal/serverui" {
		return fmt.Sprintf("L4 UI 入口（main）禁止导入服务端/CLI 宿主包 %s", dstPkg),
			fmt.Sprintf("请通过网关协议或窗口桥接交互，移除对 %s 的直接导入。", dstPkg), true
	}
	return "", "", false
}
