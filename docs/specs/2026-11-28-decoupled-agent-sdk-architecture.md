# Agent 无关对话交互层、薄适配层与多 SDK 独立回放架构规格

- **Status**: Superseded by [scheduling-and-sessions.md](scheduling-and-sessions.md) · [architecture-harness.md](architecture-harness.md)
- **Date**: 2026-11-28
- **Scope**: 纯 UI 对话渲染与能力驱动契约、可编程 Fake SDK (`fake-agent-sdk-go`)、薄引擎适配层（`fake`/`codex`/`claude`/`acp`）、独立零依赖厂商 SDK 与离线录制回放体系
- **Related Specs**: [scheduling-and-sessions.md](scheduling-and-sessions.md) · [architecture-harness.md](architecture-harness.md)

---

## 1. 背景与现状问题

目前 Kong 已建立 [TurnItem](../../internal/agentsvc/types_events.go#L16-L57)、[SessionEvent](../../internal/agentsvc/types_events.go#L225-L271) 与 [PendingRequestKind](../../internal/agentsvc/types_catalog.go#L446-L455) 等跨引擎抽象，主时间线与审批弹窗也已基本围绕标准类型渲染；但从编译依赖和分层测试来看，仍存在 4 处耦合与不对称：

1. **纯 UI 测试与能力边界（Phase 1 & Phase 5 已完成）**：已抽离 [agentproto](../../internal/agentproto/capabilities.go)、[agentchat](../../internal/client/agentchat)、[fake-agent-sdk-go](../../third_party/fake-agent-sdk-go/README.md) 与 [internal/agentsvc/fake](../../internal/agentsvc/fake/session.go)；纯 UI `FakeChatHarness` 不再依赖真实 `kongd` 与 SQLite，已将 `agent_ui_test.go` 中的纯 UI 流式交互用例切换为 `fake-agent-sdk-go` 驱动，并将剩余少量 Codex JSON-RPC 线协议断言拆入独立的 [agent_codex_transport_harness_test.go](../../agent_codex_transport_harness_test.go)，[antigravity_settings_ui.go](../../antigravity_settings_ui.go) 与 [agent_composer_selection.go](../../agent_composer_selection.go) 也已改用统一的 `providerCatalog` / `modelsForEngine` 查询。
2. **`L1` 领域核心与 Codex 适配边界（Phase 2 & Phase 4B 已完成）**：已完成 `internal/agentsvc/codex` 按领域拆分为 `driver.go`、`capabilities.go`、`session.go`、`items.go`、`events.go`、`approvals.go`、`process_tree.go`，全部共享长驻 `codex_*` 路径均已迁入 `internal/agentsvc/codex`，`DriverManagedTurnLifecycle` 已移除，`CodexBinary*` 已重命名为中性的 `ManagedProviderBinary*` / `ProbeProviderBinaryVersion`；`internal/agentsvc` 根包不再导入 `codex-sdk-go` 或其他厂商 SDK。
3. **各家 SDK 封装深度**：
   - [third_party/codex-sdk-go](../../third_party/codex-sdk-go/README.md)（Phase 2 已完成）已补齐 `appserver/replay`、28 条真实 `codex_transcript.ndjson` 离线回放语料以及手动录制器 [script/record-codex-replay](../../script/record-codex-replay/README.md)，并通过 16 组 `codex.Driver` 回放用例及统一生命周期（`agentsvc.New`）集成验证。
   - [third_party/claude-sdk-go](../../third_party/claude-sdk-go/README.md)（Phase 3 已完成）已补齐全量顶层帧与 `system` 子类型强类型解码（`protocol.DecodeFrame` -> 封闭 `protocol.Event`）、`OnEvent` + `Subscribe` 事件分发、全量入站控制回调与控制方法、工作流/附件/技能/文档侧栏辅助，以及零依赖 `replay` 包与 42 条离线 `claude_transcript.ndjson` 语料；`internal/agentsvc/claude` 已瘦身为面向 `claude-sdk-go` 的纯映射适配层。
   - [third_party/acp-sdk-go](../../third_party/acp-sdk-go/README.md)（Phase 4A 已完成）已从 `internal/agentsvc/acp` 抽离 ACP JSON-RPC 2.0 传输、强类型 `SessionUpdateEvent` 解码、多媒体 Prompt 块、权限/表单构造以及零依赖 `replay` 包与 10 条 `acp_transcript.ndjson` 语料（配套 [script/record-acp-replay](../../script/record-acp-replay/README.md)）。
4. **前端 UI 能力查询统一（Phase 1 & Phase 5 已完成）**：[ProviderCapabilities](../../internal/agentproto/capabilities.go) 与 `providerCatalog` 已覆盖组件能力判断，`archlint` 与跨引擎适配器一致性测试（`TestAdapterCompliance`、`TestAdapterComplianceStreamingSemantics`）持续验证约束生效。

本架构的目标是将体系重构为**严格单向的四层结构**：纯 UI 层只认 Kong 自有能力与事件契约，通过可编程 Fake SDK 测试完整交互；中间适配层只做无状态数据结构翻译；各厂商 SDK 各自通过真实 CLI 录制回放独立验证协议解析。

---

## 2. 四层单向解耦架构

```mermaid
flowchart TD
    subgraph L4_UI["第 1 层：纯 Chat UI 与交互渲染层 (package main + L3-Client agentchat)"]
        UI["时间线渲染 / Composer 控件 / 审批弹窗 / 子代理视图"]
        Port["L3-Client 窄交互端口与能力目录 (internal/client/agentchat)"]
        UITest["纯 UI 交互测试 (FakeChatHarness + FakeGateway + ui.Tester，零 kongd / 零 SQLite / 零厂商报文)"]
    end

    subgraph L0_L1_Domain["第 2 层：L0 零依赖能力契约 + L1 领域核心 (internal/agentproto + internal/agentsvc)"]
        Cap["L0 能力与引擎契约 (internal/agentproto: ProviderCapabilities)"]
        Evt["事件、模型与双向交互契约 (SessionEvent + TurnItem + PendingRequest + ModelOption)"]
        DrvIF["统一驱动接口 (ProviderDriver + ProviderSession)"]
    end

    subgraph L2_Adapters["第 3 层：纯薄适配层 (internal/agentsvc/fake, codex, claude, acp)"]
        FakeDrv["internal/agentsvc/fake (Fake 适配器)"]
        CodexDrv["internal/agentsvc/codex (Codex 适配器)"]
        ClaudeDrv["internal/agentsvc/claude (Claude 适配器)"]
        ACPDrv["internal/agentsvc/acp (ACP 适配器)"]
    end

    subgraph SDKs["第 4 层：独立零依赖 SDK 层 (third_party/*-sdk-go)"]
        FakeSDK["third_party/fake-agent-sdk-go (可编程剧本 SDK)"]
        CodexSDK["third_party/codex-sdk-go + JSON-RPC 录制回放"]
        ClaudeSDK["third_party/claude-sdk-go + NDJSON 录制回放"]
        ACPSDK["third_party/acp-sdk-go + ACP 录制回放"]
    end

    UITest --> UI
    UI --> Port
    Port --> Cap
    Port --> Evt
    UITest -. 纯 UI 直连测试 .-> FakeSDK
    DrvIF --> FakeDrv
    DrvIF --> CodexDrv
    DrvIF --> ClaudeDrv
    DrvIF --> ACPDrv
    FakeDrv --> FakeSDK
    CodexDrv --> CodexSDK
    ClaudeDrv --> ClaudeSDK
    ACPDrv --> ACPSDK
```

### 2.1 第 1 层：纯 Chat UI 与交互渲染层（`L4 package main` + `L3-Client internal/client/agentchat`）

- **零厂商判断**：UI 渲染、历史导入入口、Composer 菜单、会话设置项与错误提示动作统一通过 `internal/client/agentchat` 的 `ProviderCatalog` 与 `Port` 读取能力与事件契约字段，不写引擎名称字符串分支。
- **能力驱动控件**：
  - 上下文窗口切换（如 `1M`）、`Fast` / `Ultracode` 开关、思考开关、Effort 选择器按当前模型与驱动声明的能力动态展示。
  - `/compact` 手动压缩、消息节点回滚（Rollback）、原生分支 Fork、`/review`、后台任务单独终止（`StopTask`）、外部历史导入标签页、外部 MCP OAuth 登录按钮全部由 `agentproto.ProviderCapabilities` 布尔位控制可用状态。
- **标准时间线与交互弹窗**：
  - 时间线组件只消费标准 `TurnItem` 序列，保证思考块（`thought`）与工具调用严格按执行先后交错展示，单次工具调用直接渲染为工具卡片而不外包分组头，独立保留每条步骤的折叠状态。
  - 阻塞弹窗组件统一消费 6 类 `PendingRequestKind`，覆盖命令审批、文件变更 Diff 确认、作用域授权、`AskUserQuestion` 多选问答、MCP `Elicitation` 动态表单以及久置会话恢复提示。
- **渐进抽离 UI 组件包**：随着 `L0` 零依赖对话契约完善，纯无状态视图组件可继续逐块迁入 `L0 uiOnly` 原语子包，脱离 `*app` 全局状态。

### 2.2 第 2 层：`L0` 零依赖能力契约（`internal/agentproto`）与 `L1` 会话领域层（`internal/agentsvc`）

[internal/agentproto](../../internal/agentproto/capabilities.go) 提供零内部依赖的引擎枚举、标准化函数与 `ProviderCapabilities` 结构体，使前端 `L3-Client`/`L4` 与后端 `L1`/`L2` 共用同一份能力声明。

[driver.go](../../internal/agentsvc/driver.go) 所属的 `L1` 领域核心层负责会话状态机、持久化、多引擎切换衔接（`TransitionCreateWithHandoff`）、排队与 Steer 调度、闪念同 ID 升级支线以及 Goal/Swarm 调度，并对上对下固定三组契约：

1. **声明式能力契约（`agentproto.ProviderCapabilities` + `ModelOption`）**：
   - 会话级能力：`SupportsNonDestructiveSteer`、`SupportsInSessionModelSwitch`、`SupportsDynamicMCP`、`SupportsNativeFork`、`SupportsTurnRollback`、`SupportsManualCompact`、`SupportsNativeReview`、`SupportsBackgroundTasks`、`SupportsStopTask`、`SupportsExternalHistoryImport`、`SupportsRuntimeModeLimits`、`SupportsMCPOAuth`、`SupportsFastMode`、`SupportsPromptUltrathink`、`PreserveBackgroundOnIdle`。
   - 模型级能力：`SupportedEfforts`、`SupportsThinkingToggle`、`SupportsSelectable1M`、`SupportsFastMode`、`SupportsUltracode`、`InputModalities`（图片/PDF/音频）。
2. **时间线与流事件契约**：
   - 标准卡片类型 `TurnItem.Kind`（15 类：`user`、`notification`、`thought`、`commentary`、`assistant`、`command`、`file_change`、`mcp_tool`、`web_search`、`plan`、`image_view`、`collab`、`subagent`、`compaction`、`scheduler_event`）与流式增量/完成事件 `SessionEvent`。
   - 移除 `DriverManagedTurnLifecycle` 特权路径，使 Codex 与 Claude/ACP 走完全对等的事件发射与 Turn 生命周期；将 `CodexBinary*` 重命名为厂商无关的 `ProviderBinary*`。
3. **双向交互契约**：
   - 6 类 `PendingRequestKind`（`commandExecution`、`fileChange`、`permissions`、`userInput`、`mcpElicitation`、`dynamicToolCall`）与统一的 `ApprovalRequest` -> `RequestDecision` 接口。
4. **静态分层硬约束（[internal/archlint/layers.go](../../internal/archlint/layers.go)）**：
   - `L4`（`package main`）与 `L1`（`internal/agentsvc`）**严禁直接导入任何 `third_party/*-sdk-go` 包**。
   - 每个独立 SDK 仅允许由其对应唯一的 `L2` 驱动包（`internal/agentsvc/{fake,codex,claude,acp}`）以及配套的 `script/record-*-replay` 导入（纯 UI 测试专用的 `fake-agent-sdk-go` 除外）。

### 2.3 第 3 层：纯薄适配层（`L2` `internal/agentsvc/{fake,codex,claude,acp}`）

所有引擎适配器严格遵守“只做类型翻译与状态映射，不做底层帧解析、不写前端交互规则”：
- **下行翻译（Kong -> SDK）**：将 `ProviderSessionConfig`、`ProviderTurnRequest`、`ProviderForkOptions` 与 `RequestDecision` 映射成目标 SDK 的会话配置、控制调用与权限响应。
- **上行翻译（SDK -> Kong）**：消费目标 SDK 发出的强类型 `Event` 与交互回调，1:1 映射成 Kong 标准的 `SessionEvent`、`TurnItem` 与 `ApprovalRequest`。
- **驱动统一注册**：所有适配器统一实现 `ProviderDriver` / `ProviderSession` 及可选能力接口（[driver_capabilities.go](../../internal/agentsvc/driver_capabilities.go)），在核心包内消除按驱动名区分的特殊处理分支。

### 2.4 第 4 层：独立零依赖 SDK 层（`third_party/*-sdk-go`）

四套均只依赖 Go 标准库的独立 Go Module，对外提供一致的 `Client` / `Session` / 强类型 `Event` 流设计风格：

1. **`third_party/fake-agent-sdk-go`（可编程剧本式 Fake SDK）**：
   - **纯内存确定性模拟**：零子进程、零网络、零磁盘读写，专供纯 UI 测试与无真实模型联调使用。
   - **可配置能力矩阵**：支持通过配置注入任意 `Capabilities` 与 `ModelOption` 组合，覆盖受限模式、不同上下文长度、工具支持度切换等全部前端分支。
   - **剧本与同步原语**：提供 `Scenario` / `ScriptedTurn` 编排能力，每一步返回确定性同步句柄，显式控制 `EmitThoughtDelta`、`EmitTextDelta`、`EmitToolCall`、`PauseForApproval`、`AwaitSteer`、`EmitSubagentTree`、`EmitCompaction`、`EmitRateLimit`、`CompleteTurn` / `FailTurn`，消除测试中的 `time.Sleep` 等待。
2. **`third_party/codex-sdk-go`（[README.md](../../third_party/codex-sdk-go/README.md)）**：
   - 维持现有 JSON-RPC 2.0 `appserver` 客户端与封闭 `Event` 接口。
   - 已落地 `appserver/replay`（内存 stdio 对端 `NewSegmentPeer`、场景执行器 `ReplayTranscript`、工作区与身份脱敏 `RedactTranscript`、`KeepAliveAfterSteps` 与 `thread/read` 合成水合）、`appserver/testdata/replay/` 28 条真实 `codex app-server` 语料，以及手动录制工具 [script/record-codex-replay](../../script/record-codex-replay/README.md)。
3. **`third_party/claude-sdk-go`（[README.md](../../third_party/claude-sdk-go/README.md)）**：
   - 已将全部顶层 NDJSON 帧、13 类 `system` 子类型、工作流进度状态机、附件预算/技能/文档侧栏辅助、`GetSettings` / `VerifySettingsReadback` / `GetUsage` / `BackgroundTasks` / MCP OAuth / `ReadMCPResource` / `CallMCPTool` / `HookCallback` 控制方法及 `OnElicitation` / `OnUserDialog` / `OnControlCancel` / `OnControlRequest` / `OnSessionExit` 回调迁入 SDK，并对外提供强类型 `Event`（`OnEvent` + `Subscribe`）。
   - 已落地零依赖 `replay` 包与 `third_party/claude-sdk-go/claude/testdata/replay/` 42 条 `claude_transcript.ndjson` 语料；`TestClaudeSDKReplayAllFixtures` 在 SDK 内独立验证全量解码无未知帧，[script/record-claude-replay](../../script/record-claude-replay/README.md) 保持独立维护。
4. **`third_party/acp-sdk-go`（[README.md](../../third_party/acp-sdk-go/README.md)）**：
   - 已将原 [internal/agentsvc/acp](../../internal/agentsvc/acp/driver.go) 中的 JSON-RPC 2.0 双向传输、进程组守护、`initialize` / `session/*` 控制、强类型 `SessionUpdateEvent` 解码、多媒体 Prompt 块与权限/表单构造迁入独立零依赖 SDK。
   - 已落地零依赖 `replay` 包与 `third_party/acp-sdk-go/acp/testdata/replay/` 10 条 `acp_transcript.ndjson` 语料，配套 [script/record-acp-replay](../../script/record-acp-replay/README.md) 手动录制器。

---

## 3. 三层正交测试与质量验证体系

| 测试层级 | 目标与责任范围 | 注入方式与测试工具 | 核心原则 |
| :--- | :--- | :--- | :--- |
| **1A. 纯 UI 交互测试** | `package main` + `internal/client/agentchat` 时间线展示、Composer 能力开关、多轮对话、Steer、审批问答弹窗、折叠状态、`TrackScroll` 滚动行为 | `ui.Tester` + `FakeGateway` + `FakeChatHarness`（测试脚手架），以及开发者工具的沙盒模式开关（开启 `FakeAgentSandbox` 后在主客户端引擎列表选用 `Fake Agent`，通过 `kongd` -> `internal/agentsvc/fake` -> `fake-agent-sdk-go` 驱动） | 零真实 CLI、零手写厂商报文、毫秒级确定性断言与可交互验证 |
| **1B. 会话编排集成测试** | `internal/agentsvc` 排队、Steer、闪念升支线、Goal/Swarm 与 `ui.Tester` 全链路联调 | `InMemoryAgentDispatcher` + `internal/agentsvc/fake`（接入 `fake-agent-sdk-go`） | 验证领域状态机与 UI 事件一致，仍不依赖真实 CLI |
| **2. 适配层契约测试** | `internal/agentsvc/{fake,codex,claude,acp}` 四个薄适配器 | 统一 **Adapter Compliance** 测试套件（输入标准事件流 -> 校验输出 `SessionEvent`/`TurnItem` 序列） | 确保各家在思考/工具交错、单工具渲染、打断/Steer 竞态、错误状态上语义一致 |
| **3. 独立 SDK 录制回放测试** | `codex-sdk-go`、`claude-sdk-go`、`acp-sdk-go` 协议解码、模型用量统计计算、错误识别与控制往返 | 各 SDK 自带真实 CLI 录制的 `testdata/replay/*.ndjson` + 手动录制器 `script/record-*-replay` | 官方 CLI 升级改版时，仅重录并修复对应 SDK 回归用例，上层适配器与 UI 无需改动 |

---

## 4. 退役清理清单（Sunset List）

随各阶段落地，同步删除以下旧实现与兼容代码（不保留双轨包装）：
1. UI 测试中直接构造 `testMockTransport`、`protocol.Notification`、`account/read` / `model/list` JSON-RPC 响应的测试辅助代码（[agent_ui_test.go](../../agent_ui_test.go#L33-L145)）及同类厂商报文直连 UI 测试。
2. UI 代码中按 `"codex"` / `"claude"` / `"antigravity"` 名称控制的交互分支，替换为读取 `agentproto.ProviderCapabilities` 与 `ModelOption` 能力字段。
3. `internal/agentsvc` 根包中所有对 `codex-sdk-go` 的直接引用、特权开关 `DriverManagedTurnLifecycle` 与 `CodexBinary*` 厂商前缀类型。
4. `internal/agentsvc/claude` 中的重复底层协议帧定义与未迁入 SDK 的控制请求代码；`internal/agentsvc/acp` 中自建的通用 JSON-RPC 传输与标准协议解析代码。

---

## 5. 五阶段演进计划（Intention Groups）

### Phase 1：抽离 UI 契约边界、`fake-agent-sdk-go` 与纯 UI 测试框架（已完成）
- **产出**：新建零依赖 `L0` 包 `internal/agentproto`（引擎/驱动常量、`ProviderCapabilities` 与默认值）；扩充 `ProviderStatusSnapshot` 携带 `Capabilities`；新建 `L3-Client` `internal/client/agentchat`（`ProviderCatalog` 与窄交互 `Port`）并替换 UI 中硬编码的引擎名分支；新建 `third_party/fake-agent-sdk-go`、`internal/agentsvc/fake` 与零 `kongd`/SQLite 的 `FakeChatHarness`，跑通纯 UI 交互与能力驱动套件（为后续逐块迁出独立 `L0 uiOnly` 视图包建立前提）。
- **验收**：UI 新增 Fake 交互测试不启动 `kongd`/`agentsvc`、不导入任何厂商 SDK 且不写 `time.Sleep`；`archlint` 通过。

### Phase 2：Codex 独立回放体系、`codex` 适配层域拆分与 `L1` 通用路径去耦（已完成）
- **产出**：在 `third_party/codex-sdk-go` 检入 28 条真实 `codex_transcript.ndjson` 语料并构建零外部依赖的 `appserver/replay`（`NewSegmentPeer` / `ReplayTranscript` / `RedactTranscript` / `KeepAliveAfterSteps`）与手动录制器 `script/record-codex-replay`；将 `internal/agentsvc/codex` 按领域拆分为 `driver.go`、`capabilities.go`、`session.go`、`items.go`、`events.go`、`approvals.go`、`process_tree.go`，为独立路径（`d.svc == nil`、`DriverManagedTurnLifecycle: false`）补齐完整的事件、步骤、审批与水合/压缩/中断实现；消除 `turn_stream_runtime.go`、`operation_diagnostics.go`、`hydrate_budget_trim.go` 与 `scheduler_host.go` 4 个通用 `internal/agentsvc` 文件对 `codex-sdk-go` 的导入。
- **验收**：`third_party/codex-sdk-go` 28/28 离线回放全过，`script/record-codex-replay` 离线单测通过，`internal/agentsvc/codex` 16 组适配层回放与统一生命周期集成测试（`agentsvc.New`）全过，`go tool mygo vet .` 与 `go run ./script/archlint` 通过。

### Phase 3：补齐 `claude-sdk-go` 强类型事件流并瘦身 Claude 适配层（已完成）
- **产出**：已将全部顶层 NDJSON 帧解码、`protocol.Event` 强类型分发、入站控制回调、剩余控制方法、工作流与文档/附件/技能辅助，以及零依赖 `replay` 包和 42 条 `claude_transcript.ndjson` 语料迁入 [third_party/claude-sdk-go](../../third_party/claude-sdk-go/README.md)；已删除 `internal/agentsvc/claude` 重复底层实现与旧夹具目录，使其仅保留面向 Kong 契约的无状态映射。
- **验收**：`claude-sdk-go` 独立单测与 42 条回放全过，`internal/agentsvc/claude`、`script/record-claude-replay`、关联 `./internal/agentsvc` 用例、`go tool mygo vet .`、`go run ./script/archlint` 与 `TestDocHygiene` 全过。

### Phase 4：抽取 `third_party/acp-sdk-go`、ACP 录制回放并清除剩余 `L1` Codex 耦合（已完成）
- **产出**：已完成 Phase 4A——抽取通用 ACP stdio JSON-RPC 客户端、协议类型与 `SessionUpdateEvent` 解码到独立模块 [third_party/acp-sdk-go](../../third_party/acp-sdk-go/README.md)，新增 [script/record-acp-replay](../../script/record-acp-replay/README.md) 与 10 条离线 `acp_transcript.ndjson` 回放用例并完成 `internal/agentsvc/acp` 瘦身（删除 `client.go`、`proc_unix.go`、`proc_windows.go`）；已完成 Phase 4B——将共享长驻 `codex_*` 路径完全迁入 `internal/agentsvc/codex`，移除 `DriverManagedTurnLifecycle` 特权标志并统一 `ManagedProviderBinary*` / `ProbeProviderBinaryVersion` 命名。
- **验收**：`acp-sdk-go`、`script/record-acp-replay` 与 `internal/agentsvc/acp` 10 组回放、`internal/agentsvc` 根包 `codex-sdk-go` 零导入以及全引擎统一生命周期回归全部通过。

### Phase 5：`archlint` 静态隔离规则、全局契约测试与文档归档（已完成）
- **产出**：在 [layers.go](../../internal/archlint/layers.go) 锁定禁止 `L1` / `L4` / 非配对包导入 `third_party/*-sdk-go` 并在 [linter.go](../../internal/archlint/linter.go) 锁定已退场生命周期/二进制符号；通过 [adapter_compliance_test.go](../../internal/agentsvc/adapter_compliance_test.go) 建立覆盖 `fake`/`codex`/`claude`/`acp` 的共用契约与流式时间线一致性套件（`TestAdapterCompliance`、`TestAdapterComplianceStreamingSemantics`）；将 `agent_ui_test.go` 纯 UI 流式用例迁移到 `fake-agent-sdk-go` 并拆分 [agent_codex_transport_harness_test.go](../../agent_codex_transport_harness_test.go)，将长期约束合入 [scheduling-and-sessions.md](scheduling-and-sessions.md) 与 [architecture-harness.md](architecture-harness.md) 并将本提案标记为 `Status: Superseded`。
- **验收**：`go run ./script/archlint`、`go tool mygo vet .`、`TestDocHygiene`、跨引擎适配器一致性与各包回归验证通过。
