# Kong 通用会话翻译插件设计规范（参考 Phrase）

> 历史存档。2026-11-24 用 Artideck（当时名为 Ryugi）撰写并批准的设计稿。文中提到的插件平台已经移除，会话翻译现在是 Kong 的内置功能。内容保持原样，不代表现状。

本规范定义了 Kong 的**通用对话拦截与展示覆盖层插件能力**，以及基于该能力实现的**官方内置会话翻译插件（`translation`）**。核心目标是让用户在 Kong 的任意 Coding Agent 会话中，以中文自然输入、由 Agent 保持英文高质量思考和回复，并在时间线上以无侵入方式阅读双语或中文译文（可选开启 Phrase 风格的英语地道表达学习）。

## 1. 意图与背景

日常使用 Coding Agent（Claude Code、Codex、Antigravity 等）时，中文提示词往往不如英文精确，而纯英文长回复的阅读心智负担较重。`kilingzhang/phrase` 验证了一种很顺手的工作流：发送前自动将中文转英文、强制 Agent 英文回复、后台异步把回复翻译成中文并提取 0–3 个地道表达，同时**展示译文绝不进入 Agent 的真实对话历史**。

但 `phrase` 依赖 Claude Code 私有 JS mod 钩子，无法跨引擎工作，也无法在 Kong 的桌面端、移动端与远程 `kongd` 宿主间共享。Kong 已经具备 `internal/kongd` Extension 体系与 `Settings → 插件` 面板，因此本次设计分两层推进：先补齐 Kong 插件平台的**发送前改写**、**消息展示覆盖层**与**多维度启用控制**，再落地官方内置翻译插件，一次覆盖全部引擎与客户端。

## 2. 已确认的核心决策

| 决策项 | 结论 | 来源 |
| --- | --- | --- |
| **落地架构** | **通用插件能力 + 官方内置翻译插件**：在 Kong 扩展平台补齐输入改写与 Turn 译文覆盖层能力，并在 `Settings → 插件` 提供一键启用的官方翻译插件（无需外部下载 Node/npm）。 | 用户已确认（Round 1 #1） |
| **启用粒度** | 支持按**单个 Session** 与按**Agent（引擎）维度**独立开启/关闭，优先级：`Session 覆盖 > Agent 维度配置 > Project 覆盖 > 全局默认`（全局总开关关闭时零开销停用）。 | 用户已确认（批注 z5opehEVXs） |
| **功能定位** | **双向翻译为主 + 可选「表达学习」模块**：默认专注高效中英双语翻译；表达提取、原文高亮与例句面板作为独立可开关/折叠的增强模块。 | 用户已确认（Round 1 #2） |
| **翻译后端** | **OpenAI 兼容接口优先**：支持自定义 Base URL / Model / API Key，默认预填本地 Magpie（`http://127.0.0.1:3425/v1`），**不硬编码默认模型**，自动拉取 `GET /models` 列表并默认选中第一个模型（同时支持在设置中下拉切换或手动输入），兼容 Ollama、DeepSeek、OpenRouter 等任意兼容网关。 | 用户已确认（Round 1 #3） |
| **Turn 翻译范围** | **仅翻译 Agent 文字回复（`assistant` + `commentary`）**，自动保护代码块，不翻译思考过程（`thought`）、命令输出、文件 Diff 与工具日志。 | 用户已确认（Round 1 #4） |
| **输入翻译失败策略** | **拦截发送、保留草稿并内联报错**：绝不静默把中文原文发进英文会话；输入框保留原草稿，提供「重试翻译」与「跳过翻译直接发送」两个明确操作。 | 用户已确认（Round 1 #5） |
| **配置与密钥归属** | **主客户端统一管理（Option A）**：非敏感插件配置存入主客户端 `Preferences`（`preferences.json`，支持多设备同步），API Key 存入系统 Keychain（`mygo.Secrets`）；由客户端直连配置的翻译网关（连接任意远程 `kongd` 宿主时亦可直接使用本机 Magpie）。 | 用户已确认 |
| **钩子边界** | **纯 Kong 层拦截与旁路观察**：钩子位于 Kong 自身的客户端会话发送管线与事件流/Sidecar 覆盖层，**完全不侵入** Claude / Codex / ACP 原生 Hook、Provider Driver 或 `agentsvc` 调度器 Hook 链。 | 用户已确认 |
| **译文存储与同步** | **由目标宿主 `kongd` 提供通用 Sidecar 覆盖层缓存**：客户端翻译完成后写入 `kongd` 的 Sidecar 缓存并广播给同会话多端；永不污染 Agent 原生线程历史，重开会话或移动端切换秒级还原。 | 用户已确认（Round 1 #6） |

## 3. 目标、非目标与反目标

### 目标（Goals）

- **多引擎一致体验**：对 Kong 全部会话引擎（`codex`、`claude`、`antigravity`、`opencode`、`pi`、`grok`、`kimi`、`cursor`）提供完全一致的双向翻译与阅读切换体验。
- **细粒度开关控制**：在全局插件启用后，支持按 Agent 引擎维度设置默认开关，并在每个 Session 聊天框上方随时单独开关当前 Session，不互相干扰。
- **严格上下文零污染**：Agent 侧只看到翻译后的英文 Prompt、英文回复指令与自己的英文输出；所有中文译文与表达学习卡片仅存在于覆盖层，不会进入上下文或原生会话记录。
- **防呆与高保真**：完整保护代码块、行内代码、文件路径、URL、斜杠/Shell 命令、`@` 文件引用、`$` 技能引用以及带引号的中文业务字面量；翻译模型破坏保护标记时自动 fail-closed。
- **多端与远程同步**：桌面端（macOS）与移动端（iOS/iPadOS）连接本地或远程 `kongd` 时，历史会话的译文覆盖层均可秒级还原，无需重复调用翻译网关。

### 非目标（Non-Goals）

- **不做流式逐 Token 实时翻译**：仅在 `assistant` / `commentary` 条目文本完成后异步翻译，避免流式重排抖动、破坏 Markdown 结构及重复消耗 Token。
- **一期不自动翻译 `thought`（思考过程）、工具输出、Diff、子 Agent 内部对话**：保持低延迟与阅读清爽。
- **不做自动多网关容灾切换**：当配置的网关不可用时直接展示可读错误，不私自路由到其他第三方服务（对齐 Phrase 透明原则）。
- **一期不做自定义多语种编辑器 UI 矩阵**：底层协议预留 `source_lang` / `target_lang` 配置字段（默认 `zh-CN` ↔ `en`），Settings 面板默认围绕中英互译设计并保留语言代码配置项（建议默认值）。

### 反目标（Anti-Goals）

- **未启用时零资源占用**：插件关闭时，会话热路径仅做单次原子布尔判断（`HasActiveExtensions()`），0 额外 goroutine、0 HTTP 请求、0 输入框 UI 噪音。
- **禁止打断 `TrackScroll` 滚动物理**：异步译文回填导致消息高度变化时，必须遵守 Kong `TrackScroll` 规范，用户向上滚动浏览历史时绝不强制拉回底部。
- **禁止凭据与隐私明文外泄**：API Key 仅存系统 Keychain（`mygo.Secrets`），绝不写入 `preferences.json`、不同步到远程设备、不回传给 `kongd`；诊断日志严禁记录用户原文、译文内容或未脱敏的密钥。

## 4. 系统架构与数据流

```mermaid
flowchart TB
    subgraph Client["Kong 主客户端（Desktop / iOS / iPadOS · MyGo）"]
      Prefs["Preferences &amp; Keychain<br/>preferences.json（同步）· mygo.Secrets（本地密钥）"]
      SettingsUI["Settings → 插件（会话翻译）<br/>总开关 · 网关/模型/密钥 · Agent 引擎开关矩阵"]
      ComposerBar["输入框上方翻译快捷条<br/>Session/Agent 开关 · 双语/中/英 · 学习 · 重试/直发"]
      KongPlugin["Kong 层会话插件管线（不侵入 Agent Hook）<br/>BeforeSend 发送前拦截 · OnItemCompleted 旁路翻译"]
      TimelineUI["Session 时间线渲染器<br/>User 原文+译文 · Assistant 覆盖层 · 表达折叠卡"]
    end

    subgraph Gateway["OpenAI 兼容翻译网关（客户端直连）"]
      API["POST /chat/completions<br/>默认 http://127.0.0.1:3425/v1（Magpie）<br/>连接远程宿主时同样可用本机网关"]
    end

    subgraph Daemon["目标宿主 kongd（本地或远程）"]
      OverlayStore["通用 Sidecar Overlay Store<br/>plugin.overlay.put · 历史水合 · 多端事件广播"]
      AgentSvc["agentsvc &amp; Coding Agent 引擎（零翻译侵入）<br/>仅接收英文 Prompt 与产出英文 TurnItem"]
    end

    SettingsUI <--> Prefs
    ComposerBar <--> KongPlugin
    KongPlugin <--> Prefs
    KongPlugin <-->|"translate / analyze（带 Keychain 密钥）"| API
    KongPlugin -->|"SentPrompt + 轻量英文回复上下文"| AgentSvc
    KongPlugin <-->|"plugin.overlay.put / extension_overlay_updated"| OverlayStore
    AgentSvc -->|"统一 TurnItem 事件流"| KongPlugin
    OverlayStore -->|"历史加载自动合并 TurnItem.ExtensionOverlays"| TimelineUI
```

### 端到端一次对话时序

```mermaid
sequenceDiagram
    participant U as 用户（Composer）
    participant P as Kong 层翻译插件（客户端）
    participant G as 翻译网关（本机 Magpie / OpenAI）
    participant K as 目标宿主 kongd（本地/远程）
    participant E as Coding Agent 引擎（无感）

    U->>P: 点击发送（中文 Prompt）
    alt 对当前 Session/Agent 未启用 或 为 / ! 命令 或 纯英文
      P->>K: 原样发送 agent.turn.start / enqueue
    else 需要翻译
      P->>G: POST /chat/completions（掩码保护代码/路径/引号）
      alt 网关失败或掩码被破坏
        P-->>U: 当场拦截并保留草稿（展示重试 / 跳过翻译直接发送）
      else 翻译成功
        P->>K: 发送英文 SentPrompt（+ 轻量英文回复上下文，零 Agent Hook）
        P->>K: plugin.overlay.put（写入 UserOverlay 原文，供多端同步）
        P-->>U: 立即渲染 User 气泡（中文原文 + 淡色英文）
        K->>E: 正常驱动引擎执行轮次
        E-->>K: 流式产出 assistant / commentary 英文内容
        K-->>U: 实时渲染英文原文
        E-->>K: 条目完成 / Turn 结束
        K-->>P: 统一 SessionEvent（条目完成，无已缓存译文）
        P-->>U: 标记该条目状态为 translating
        P->>G: POST /chat/completions（翻译 + 可选提取 0-3 表达）
        P->>K: plugin.overlay.put（持久化至 Sidecar 缓存并广播其他客户端）
        P-->>U: 增量渲染双语/中文译文与地道表达
      end
    end
```

## 5. Kong 层通用插件平台扩展设计（不侵入 Agent Hook）

所有插件拦截与展示能力均严格构建在 **Kong 自身的客户端会话层与 `kongd` 通用 Sidecar 覆盖层**，**完全不侵入**各 Coding Agent 原生 Hook（如 `.claude/settings.json` / Codex Hook）、Provider Driver（`claude` / `codex` / `acp` / `pi`）或 `agentsvc` 内部的调度钩子链（`HookChainRunner`）。底层 Agent 运行时对翻译插件完全无感：

### 5.1 客户端托管的内置官方插件（`runtime: "builtin"`）

- 在 `ExtensionManifest.Validate()` 与 `BuiltInExtensionCatalog()` 中新增官方内置条目 `id: "translation"`（显示名 **Phrase Translate** / 中文 **会话翻译**，署名致敬参考项目 `kilingzhang/phrase`，无 Node.js 运行时依赖），统一呈现在 `Settings → 插件` 目录中（与 `Ryugi` 并列）。
- **配置与密钥归属（用户已确认 Option A）**：
  - 非敏感配置存入主客户端 `Preferences`（`preferences.json`），自动复用 Kong 现有的 `device.preferences.set/get` 与 `mergeSharedPreferences` 跨设备同步机制。
  - API Key 存入本机系统 **Keychain**（`mygo.Secrets.Service("app.kong.plugin.translation")`，与 `deviceRelaySecrets` / `creation.HostKeyService` 完全同源），绝不写入 `preferences.json`，也绝不传给远程 `kongd` 宿主。
  - 连接任意本地或远程 `kongd` 宿主时，均由当前主客户端直连你配置的网关（如 Mac 本机 Magpie `http://127.0.0.1:3425/v1`）完成翻译，并将脱敏后的译文覆盖层写回目标宿主的 Sidecar 缓存供多端共享。
- **一期扩展边界**：`BeforeSend` 与 `OnItemCompleted` 在一期作为 Kong 客户端层的通用 Go 插件接口落地，同时在 `TurnItemOverlay` 与 `kongd` 侧 `plugin.overlay.*` 保持完全插件无关的通用信封结构，后续其他 Kong 会话层插件可直接复用。

### 5.2 三级启用作用域解析（Session > Agent > Global）

在主客户端 `Preferences` 中新增 `TranslationPluginPreferences`（同步至 `preferences.json`）：

```go
type TranslationPluginPreferences struct {
    Enabled          bool            `json:"enabled"`
    DefaultEnabled   bool            `json:"default_enabled"`            // 总开关开启时各 Agent 的默认值（默认 true）
    BaseURL          string          `json:"base_url,omitempty"`         // 默认 http://127.0.0.1:3425/v1
    Model            string          `json:"model,omitempty"`            // 留空不硬编码；自动加载 GET /models 列表第一个模型，支持用户覆盖
    SourceLang       string          `json:"source_lang,omitempty"`      // 默认 zh-CN
    TargetLang       string          `json:"target_lang,omitempty"`      // 默认 en
    ReadingMode      string          `json:"reading_mode,omitempty"`     // bilingual | chinese | english
    LearningEnabled  bool            `json:"learning_enabled,omitempty"` // 默认 false
    LearningExpanded bool            `json:"learning_expanded,omitempty"`
    AgentOverrides   map[string]bool `json:"agent_overrides,omitempty"`  // key: NormalizeEngine(engine), 如 "claude", "codex", "antigravity"
    SessionOverrides map[string]bool `json:"session_overrides,omitempty"`// key: "<serverID>/<sessionID>"（按单会话独立覆盖）
}
```

**解析规则（严格优先级）**：

1. 若插件总开关 `Enabled == false`，直接返回 `false`（总闸门，保证关闭时热路径仅一次布尔判断、零开销）。
2. 若 `SessionOverrides[scopedSessionKey]` 存在，采用该值。
3. 否则若 `AgentOverrides[NormalizeEngine(engine)]` 存在，采用该值。
4. 否则回退到 `DefaultEnabled`（默认 `true`，用户可在 Settings 的 Agent 矩阵里关闭不需要的引擎；某引擎关闭后，仍可在单个 Session 快捷条里单独开启）。

当会话被删除或归档清理时，自动修剪 `SessionOverrides` 中的陈旧键（同时受限于最大保留条数避免偏好文件膨胀）。

### 5.3 Kong 会话发送前拦截（Client Chat Pipeline）

拦截点严格位于 **Kong 客户端聊天发送管线**（发出 `agent.turn.start`、`agent.turn.steer`、`agent.turn.enqueue` 以及新会话首轮发送之前），完全不进入底层 Agent Hook 或 Provider Driver：

```go
type KongChatBeforeSendInput struct {
    ServerID      string
    SessionID     string
    Engine        string
    Prompt        string
    IsSteer       bool
    IsEnqueue     bool
    SkipTransform bool // 用户手动点「跳过翻译直接发送」时为 true
}

type KongChatBeforeSendResult struct {
    Transformed  bool
    SentPrompt   string           // 实际发送给 kongd / Agent 的英文文本
    UserOverlay  *TurnItemOverlay // 含用户原始输入（OriginalText），立即本地展示并写入 Sidecar
    ExtraContext string           // 仅在有效启用时随请求附带的轻量英文回复说明（不走 Agent Hook）
}
```

- **零侵入边界**：发送前翻译、失败拦截、草稿保留全部在客户端发包前完成；失败时根本不发送 RPC 给 `kongd`，不触碰 `agentsvc` turn slot、调度器 Hook 链或底层引擎进程。
- **排队与移动端离线队列语义**：
  - 会话忙碌时发送追问（`agent.turn.enqueue`）：在客户端提交入队前立即同步翻译，失败当场拦截并保留输入框草稿；成功后发送翻译后的英文 `SentPrompt` 入队并写入 `UserOverlay`，队列卡片显示中文原文 + 淡色英文，出队执行时不再二次触发翻译。
  - 移动端离线发件箱（`mobile_outbox.go`）：离线时保留原始草稿；重连冲刷前经过同一 `BeforeSend` 管线，若网关不可达则标记条目失败并提供「重试翻译」与「跳过翻译直接发送」。
- **英文回复说明的轻量传递**：在 `agent.turn.start` / `steer` / `enqueue` 请求中增加一个通用的可选字段 `extra_context`（纯 Kong 层传入当轮上下文，不注册任何 Agent Hook），仅在当前会话启用了翻译插件时由 Kong 层附带一段简短的英文回复说明；关闭插件后该字段为空，彻底零残留。
- **零污染保证**：底层引擎（Claude / Codex / ACP / Pi）仅收到英文 `SentPrompt`；原生线程历史保持纯英文；用户原始中文输入仅存于展示覆盖层。

### 5.4 Kong 事件流旁路观察与通用 Sidecar 覆盖层（`TurnItemOverlay`）

结果翻译同样完全留在 **Kong 层**：客户端旁路观察从 `kongd` 收到的统一 `SessionEvent` / `TurnItem` 流，在 `assistant` 或 `commentary` 条目完成后异步调用本机/配置的翻译网关，并把结果写入目标宿主 `kongd` 的**插件无关 Sidecar Overlay Store**，由 `kongd` 负责持久化、历史水合与同会话多端广播——**不修改 `agentsvc` 原始消息存储，也不侵入任何 Agent Hook 或引擎回调**：

```go
type TurnItemOverlay struct {
    PluginID     string              `json:"plugin_id"`
    Kind         string              `json:"kind"` // "user_translation" | "assistant_translation"
    Status       string              `json:"status"` // "translating" | "ready" | "error"
    SourceLang   string              `json:"source_lang,omitempty"`
    TargetLang   string              `json:"target_lang,omitempty"`
    OriginalText string              `json:"original_text,omitempty"` // 用于 user 气泡保留用户输入原文
    Translated   string              `json:"translated_text,omitempty"`
    ReadingText  string              `json:"reading_text,omitempty"`  // 双语模式下已去重相同代码块的译文
    Phrases      []TranslationPhrase `json:"phrases,omitempty"`
    Error        string              `json:"error,omitempty"`
    ProviderKey  string              `json:"provider_key,omitempty"`  // hash(base_url + model + learning)
    UpdatedAtMs  int64               `json:"updated_at_ms,omitempty"`
}

type TranslationPhrase struct {
    Expression string `json:"expression"`
    Meaning    string `json:"meaning"`
    Example    string `json:"example"`
}
```

- **写入与多端广播 RPC（`plugin.overlay.put`）**：客户端完成翻译后调用目标宿主的 `plugin.overlay.put`（参数 `plugin_id`、`session_id`、`item_id`、`content_hash`、`overlay`），`kongd` 落盘至 Sidecar 缓存并向同会话其他在线客户端广播 `extension_overlay_updated` 事件（单客户端就地合并刷新，不重拉历史）。
- **历史加载自动水合**：`kongd` 在返回会话历史（`agent.session.history` / `agent.session.get`）时，从 Sidecar 缓存按 `(session_id, item_id)` 与 `content_hash` 批量水合 `TurnItem.ExtensionOverlays`，桌面端、iOS/iPadOS 与远程宿主重开会话秒级还原，无需重复调用翻译网关。
- **按需单条翻译与重试**：失败条目的「重试翻译」、切换模型/开启学习后的单条重译，以及对**中途开启翻译前的历史未译消息**点击 hover 栏「翻译」按钮，均直接触发客户端单条翻译并在完成后调用 `plugin.overlay.put` 写回缓存（不自动批量回译旧历史，避免打开长会话突发消耗大量 Token）。

## 6. 官方翻译插件（`translation`）详细设计

### 6.1 文本保护与掩码还原（借鉴 `phrase/mcp/translator.mjs`）

在向翻译模型发送任何文本前，先用确定性扫描器将不可翻译片段替换为不透明占位符 `KONG_TR_0_END`、`KONG_TR_1_END`…，合并重叠区间后再发给模型：

- 围栏代码块（`` ```…``` `` / `~~~…~~~`）与缩进代码块
- 行内代码（`` `…` ``）
- URL（`http(s)://…`）与 Markdown 链接/图片目标地址 `(…)`
- 常见路径与环境变量（`/abs/path`、`./rel/path`、`~/path`、`pkg/file.go:42`、`$VAR`）
- Kong 专属引用标记（`@path/to/file`、`$skill-name`、文件路径锚点）
- 显式加引号的中文业务字面量（如 `"设置"`、`「重试翻译」`、`『提交』`，防止用户要求修改中文 UI 文案时被误翻成英文）

模型返回后执行**严格 1:1 校验还原**：每个占位符必须恰好出现一次，且输出中不得残留伪造的 `KONG_TR_` 前缀；一旦校验不通过，直接判定为翻译校验失败（触发 fail-closed 或错误重试），绝不把损坏的代码或路径发给 Agent。

### 6.2 发送前输入翻译与会话语言指令

- **放行条件（不触发翻译）**：空文本；以 `/` 或 `!` 开头的命令；调度器/内部交接消息（`IsSchedulerTurn == true`）；`SkipTransform == true`；或当前方向为中译英但输入不含汉字（`unicode.Han`），直接放行。
- **输出校验**：中译英结果必须非空、包含拉丁字母且不能原封不动返回中文原文（防止模型拒绝翻译或复读）。
- **英文回复引导（Kong 层轻量附带）**：只要当前 Session 有效启用了翻译插件，客户端在发送该轮请求时通过 `extra_context` 附带轻量的英文回复引导（参考 Phrase 提示词）：要求 Agent 用英文进行推理说明、提问、规划和回复，同时严格保留用户明确要求的交付物语言（如中文文档、中文 UI 文案、引号内文本与代码内容），且不要自己附加中文翻译或词汇表；关闭插件后零附带，不碰任何 Agent 原生 Hook。
- **超时控制**：输入翻译请求超时 `25s`（支持用户取消上下文）；单条最大字符数上限 `100,000` 字符。

### 6.3 Turn 结果后台翻译与可选「表达学习」

- **触发时机**：仅对主会话（非 subagent 内部进程）中已完成的 `assistant` 与 `commentary` 条目触发，按 `session_id` 串行或小并发（默认并发度 `2`，建议默认值）异步执行，避免瞬间打爆本地网关。
- **跳过条件**：纯代码块、空白文本、或内容本身已是目标阅读语言（例如英译中模式下文本主体已是中文且不含足够英文散文时跳过，避免重复翻译）。
- **双语代码块去重**：在 `bilingual` 模式下生成 `ReadingText` 时，比对原文与译文中的围栏代码块，自动剔除译文中与原文完全一致的代码块，使代码只展示一次、中文散文紧邻其下；`chinese` 模式下展示完整 `Translated`（保留代码块）。
- **可选「表达学习」模式**：
  - 默认关闭（`learning_enabled = false`，专注极速纯翻译；建议默认值）。
  - 开启后，同一次分析请求返回 JSON：`{"translation":"…","phrases":[{"expression":"…","meaning":"…","example":"…"}]}`。
  - 严格过滤提取结果：最多保留 3 条；`expression` 长度 ≤ 100、不含 Markdown 特殊符号或占位符、去重，且**必须是原文非代码散文中的精确连续子串**（校验不通过则丢弃该条，不影响译文展示）。
  - 渲染英文原文时（非 `chinese` 模式），仅在非代码/非链接/非已有加粗的散文区间中将命中的表达高亮加粗。
- **特殊会话类型与调度轮次边界（建议默认值）**：
  - **Fork 会话（`agent.session.fork`）**：继承父会话的 `SessionOverride`，并复制父会话的 Sidecar `(session_id, item_id)` 覆盖层索引（同时共享内容哈希缓存），确保 Fork 后历史双语状态不断裂。
  - **Sidechat（`sidechat_fleeting` / `sidechat_retained`）**：新建时继承父会话的显式 `SessionOverride`（若无则沿用 `AgentOverrides`），并支持在 Sidechat 内独立切换。
  - **Creation Mode（`IsCreation()`）**：按普通用户会话处理（遵循 Agent / Session 开关），方便用户在 Creation Mode 中用中文交互。
  - **子 Agent 与 Swarm Worker（`ProviderSubagent != nil` / `IsSwarmChild()`）**：排除在自动翻译之外，不自动改写或批量翻译内部协同消息。
  - **调度器触发轮次（`IsSchedulerTurn == true`，如 Goal / Orchestrator / 定时任务 / Ryugi 评审唤醒）**：跳过输入 `TransformPrompt`（绝不篡改系统生成的调度指令），但若会话已启用翻译，仍保持英文回复引导并自动翻译 Agent 产出的 `assistant` / `commentary` 结果，方便用户双语阅读执行汇报。
- **超时控制**：回复翻译/分析超时 `60s`；对 DeepSeek 系列模型自动附带 `thinking: {"type": "disabled"}` 以降低延迟（与 Phrase 一致）。

### 6.4 网关配置、Keychain 密钥安全与诊断日志

- **默认配置（存客户端 `Preferences`）**：`base_url = "http://127.0.0.1:3425/v1"`，`model = ""`（不硬编码；自动请求 `GET /models` 并默认选中返回列表的第一个模型，找不到或未配置时给出明确提示），`source_lang = "zh-CN"`，`target_lang = "en"`。
- **URL 安全校验**：仅允许 `http` / `https`，拒绝 URL 中夹带 `user:pass@`、query 或 fragment，自动拼接 `/chat/completions`。
- **密钥隔离存储（系统 Keychain）**：API Key 严格存储在系统 Keychain（`mygo.Secrets.Service("app.kong.plugin.translation")`，键名 `api_key`），绝不写入 `preferences.json`，绝不经 `device.preferences` 或任何 RPC 传出本机；UI 仅展示「已配置密钥」状态与「清除密钥」操作。
- **诊断日志**：翻译失败时自动追加 JSONL 到客户端数据目录下的 `logs/translation-plugin.log`（2 × 5 MiB 滚动），仅记录时间戳、操作类型（`translate` / `analyze`）、模型、脱敏后的 endpoint、HTTP 状态码与截断后的错误摘要，严禁记录原文/译文与凭据。
- **连通测试（Settings 测试连接）**：由客户端直接对当前配置的 `base_url` / `model` / Keychain 密钥发起轻量探测（如最小短句或 `/models` 检查），即时反馈可达性与错误信息。

### 6.5 Sidecar 译文缓存设计

- 存储位置：每个目标宿主 `kongd` 在 `<StateDir>/extensions-data/overlays/translation.json` 维护通用 Sidecar 缓存（`0600` 权限，原子临时文件 rename 落盘，异步防抖合并写入，避免频繁 fsync）。
- 两层索引：
  1. **内容缓存（LRU，上限 2000 条 / 16 MiB）**：键为 `sha256(provider_key | dir | text)`，相同内容跨会话复用零额外请求。
  2. **会话条目映射（`session_id → item_id → overlay_ref`）**：支持历史加载 O(1) 水合与 User 气泡原文恢复；随会话删除自动回收，Fork 会话自动复制映射，缓存总占用有硬上限。
- **切换阅读模式零重译**：`bilingual` / `english` / `chinese` 切换纯粹在客户端视图层即时切换，不重新请求后端；仅当切换为「开启学习模式」且该条目旧缓存未含 `phrases` 时，允许用户点击单条重译或对新消息生效（不自动批量重刷历史会话，防止 Token 激增）。

## 7. 界面与交互规范（遵循 `DESIGN.md`）

Kong 的高频率阅读与输入区采用克制、高清晰度矢量排版与 0.5pt 细分隔线，不加装饰性噪音。以下 UI 融入现有组件体系，自动跟随全套主题色板与亮/暗模式：

### 7.1 输入框上方轻量翻译快捷条（Composer Translation Strip）

- **可见性**：仅当官方翻译插件在 `Settings → 插件` 中处于**启用**状态时展示；全局关闭时完全隐藏，零空间占用。
- **位置与结构**：紧贴聊天输入框上方（与现有 setup banner 同层，单行紧凑 `24–28pt` 高度，窄屏/移动端自动换行且触控目标 ≥ `44pt`）：
  - **状态与作用域切换按钮**：显示 `翻译：开` / `翻译：关`（若为当前 Session 单独覆盖可附轻量标记如 `本会话`；若继承自 Agent 显示如 `Claude`）。点击直接切换当前 Session 开关；右键或点击下拉箭头可展开菜单选择「仅当前会话开启/关闭」「恢复跟随 <Agent> 默认」「为 <Agent> 默认开启/关闭」。
  - **阅读模式切换**：一键循环 `双语` → `仅中文` → `仅英文`（全局客户端偏好或按会话记住，建议默认作为插件全局阅读视图偏好，切换即时刷新当前视口）。
  - **表达学习开关**：紧凑切换 `学习 ▸ / ▾`（开启学习模块时控制例句默认折叠/展开；未开启学习模块时点击可直接开启或提示）。
  - **设置入口图标**：点击直达 `Settings → 插件 → 会话翻译`。
- **发送前翻译态与失败条**：
  - 点击发送且需要翻译时，发送按钮/输入框上方展示轻量 `翻译中…` 指示（遵守 `Animation Style: Off` / `Reduce Motion` 降级为静态文本）。
  - 翻译失败时，输入框草稿**原样保留且可编辑**，紧邻输入框上方展示语义化危险色内联条（`p.Danger.Alpha(.10)` 底色 + `0.5pt` 边框），显示简明错误原因，并提供 **重试翻译** 与 **跳过翻译直接发送** 两个按钮。

### 7.2 时间线渲染规则

- **User 气泡**：
  - `双语` / `仅中文` 模式：主气泡显示用户原始中文输入；气泡下方以次级弱化色（`tones.Tertiary`）单行/多行展示 `EN · <发给 Agent 的英文 Prompt>`（超长可折叠）。
  - `仅英文` 模式：主气泡直接显示发给 Agent 的英文 Prompt，保持纯英文阅读沉浸感。
- **Assistant / Commentary 条目**：
  - `双语` 模式：上方渲染英文 Markdown（若学习开启且有命中表达，仅对非代码散文加粗高亮）；下方以 `0.5pt` 细分隔线 + `11pt` 弱化标签 `译文` 引出中文 Markdown（已去除与原文重复的代码块）。
  - `仅中文` 模式：译文就绪后直接展示完整中文 Markdown（含代码块）；译文加载中或失败时自动回退展示英文原文，确保回复永不空白。
  - `仅英文` 模式：仅展示英文 Markdown（学习开启时保留表达高亮）。
  - **加载、未译与失败态**：后台翻译中在英文正文下方显示一行弱化 `翻译中…`；失败时显示内联错误摘要与 `重试翻译` 幽灵按钮；在已启用翻译的会话中，若某条早期历史 `assistant` / `commentary` 尚未翻译，在消息 hover 操作栏提供轻量的 `翻译` 幽灵按钮按需触发（`仅中文` 模式下未译历史回退展示英文原文）。
  - **表达学习折叠块**：当 `phrases` 非空时，在条目底部展示 `地道表达 · N ▸ / ▾`；折叠态单行展示词组列表（使用主题强调色），展开态展示每条表达的中文释义与英文例句。单条展开状态独立记忆，不影响其他消息。
- **`TrackScroll` 保护**：收到 `extension_overlay_updated` 导致条目高度增减时，沿用现有流式自动跟随规则（仅当已在底部且未主动滚动时保持贴底，绝不打断用户的滚轮/触控板惯性或历史阅读位置）。

### 7.3 `Settings → 插件 → 会话翻译`

- **Settings 插件卡片**：复用 `ext_plugins_ui.go` 卡片框架，展开展示：
  - 总开关、连通测试（Diagnostics / 测试连接）
  - 网关配置表单：`Base URL`、`Model`（自动拉取 `GET /models` 列表并默认选中第一项，支持刷新列表、下拉切换及手动填写自定义模型 ID）、`API Key`（密码框，留空不覆盖已存密钥，提供「清除密钥」操作）
  - **按 Agent（引擎）默认开启矩阵**：列出 Kong 各引擎（`Codex`、`Claude`、`Antigravity`、`OpenCode`、`Pi`、`Grok`、`Kimi`、`Cursor`）的独立开关芯片/行，直观控制哪些 Agent 默认启用翻译
  - 阅读与学习默认值：默认阅读模式（`双语 / 仅中文 / 仅英文`）、开启地道表达学习（默认关）、表达默认展开状态（默认折叠）
- **不新增斜杠命令**：不拦截 `/translate` 或 `/phrase`，所有快捷操作统一通过输入框上方翻译条与 Settings 面板完成（用户已确认）。

## 8. 约束与验证计划

- **国际化（i18n）合规**：所有新增用户可见文案（设置项、快捷条按钮、错误提示）全部写入 `locales/en.json` 与全部目标语言目录，并运行 `go tool mygo i18n check .` 与 `go tool mygo generate .`。
- **分层测试覆盖**：
  1. **Go 单元测试（`internal/translate` + `internal/kongd` + 客户端）**：掩码保护与严格还原（代码块/路径/URL/引号中文/篡改占位符 fail-closed）、三级作用域优先级（Session > Agent > Global）、输入翻译成功/拦截/跳过、`assistant+commentary` 过滤与 `thought` 排除、`kongd` 通用 Sidecar 缓存持久化/历史水合/Fork 复制/删除回收、Keychain 读写与脱敏、关闭时热路径零调用。
  2. **Headless UI 测试（`ui.Tester`）**：插件开关与快捷条可见性、输入翻译失败保留草稿 + 重试/直发交互、`双语/仅中文/仅英文` 切换、表达折叠块独立状态、异步译文更新下 `TrackScroll` 贴底/取消跟随回归测试，并按需产出 `KONG_RENDER_DIR` PNG 快照核对视觉效果。
  3. **Stage 2 `cua-pool` 实机验证**：仅验证涉及 `TrackScroll` 异步高度变化下的滚轮/触控板/滚动条行为与实机渲染。

## 9. 留给实现阶段自主决定的事项（What's Left to the Builder）

- **具体代码文件拆分**：例如新增纯 Go 翻译内核包 `internal/translate/`（掩码、OpenAI 客户端、表达式提取与去重），`internal/kongd/ext_overlays.go`（通用 Sidecar 存储与 RPC/水合），以及客户端 `chat_plugin_translation.go` / `agent_translation_ui.go`。
- **JSON 宽松解析细节**：兼容翻译模型偶尔包裹 `` ```json … ``` `` 代码围栏的情况，以及 HTTP 客户端连接池复用与重试退避策略。
- **Sidecar 缓存文件格式**：选用原子 JSON 快照或轻量 JSONL 追加+定期压缩，只要满足 2000 条 / 16 MiB 上限、0600 权限、快速加载与并发安全即可。
- **Agent 开关矩阵在窄屏/移动端的排布**：桌面端可用 2 列紧凑网格或换行药丸开关，移动端自动流式单列/换行，保持 `DESIGN.md` 间距与触控尺寸规范。

## 10. 本次讨论使用的 Artifact 记录

- **设计文档**：`document/translation-plugin`（`.ryugi/artifacts/document/translation-plugin/doc.xml`）— 完成了 Round 1 的 7 项核心架构与体验决策，通过批注确认了按单个 Session 与按 Agent（引擎）维度独立开启的需求，并已通过独立实现前评审（Builder Check）补齐多宿主归属、排队/离线发件箱、历史按需翻译、Fork/Sidechat/Swarm/调度轮次边界与一期内置钩子范围。

## 评审批注

- 批注「按单个 Session 独立开关」：需要支持按照单个 session 、按照 agent 维度开启
  - 处理：已记入「已确定的前提」：支持按单个 Session 和按 Agent（引擎）维度独立开启/关闭，生效优先级按 Session 覆盖 > Agent 维度配置 > 全局默认；并已同步更新第 7 题说明（不再重复询问）。如果你说的「agent 维度」除了引擎（Claude/Codex/Antigravity 等）之外还包含自定义 Agent Profile / 子 Agent，可以直接补充说明。
- 批注「auto/deepseek-v4.1-flash」：这个不要硬编码吧 自动加载 model list 第一个就好
  - 处理：已更新第 2、5.2、6.4、7.3 节：移除 auto/deepseek-v4.1-flash 硬编码默认值，改为默认留空并自动调用 GET /models 拉取模型列表、自动选中第一个模型，同时支持在 Settings 中刷新列表、下拉切换或手动输入自定义模型 ID。
