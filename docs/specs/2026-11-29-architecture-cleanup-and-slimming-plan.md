# Kong 架构治理、卫生清理与全面瘦身执行方案（2026-11-29）

- **Status**: In Progress
- **Date**: 2026-11-29
- **Scope**: 对 Kong 代码库执行系统性的架构降熵、规范统一、模块解耦与复杂度治理：清理未提交现场与历史残留、切断 UI 客户端对后端领域包与 `kongdb` 的传递依赖、拆分臃肿的 `internal/kongrpc`、清空 `internal/agentsvc` 根包中滞留的 58 个引擎私有文件、消除历史双轨设施、按产品域拆分根目录 `package main`（607 文件 / 31 万行），并精简重复臃肿的测试套件，使仓库成为清晰、易理解、适合多 Agent 并行开发的工程系统。
- **Related Specs**: [architecture-harness.md](architecture-harness.md) · [scheduling-and-sessions.md](scheduling-and-sessions.md) · [mesh-and-store.md](mesh-and-store.md) · [extensions.md](extensions.md) · [2026-11-27-architecture-deep-audit.md](2026-11-27-architecture-deep-audit.md)

---

## 一、核心指导思想与工程原则

### 1. 第一天假设（Day-1 Ideal Architecture）

> 假设今天是 Kong 诞生的第一天，但我们已经完整掌握当前所有真实需求、业务约束和产品形态。先推演这个代码库在理想状态下应该呈现怎样的模块边界、依赖方向与接口契约，再通过安全、渐进、每步可验证的重构持续演进到目标状态。

目标不是为了好看或刷低行数，而是把整个代码库治理成一个**人类能一眼看懂结构、修改边界清晰、多个 Agent 可按模块安全并行开发而不互相踩踏**的工程系统。

### 2. 七项核心工程属性

1. **唯一正式定义（Canonical Definition）**：每一种业务规则、数据模型、配置项、状态字段和 UI 设计规范，都只保留唯一明确的定义与维护位置，不在多处复制维护。
2. **唯一标准实现（Canonical Implementation）**：同一语义、同一职责只保留一种标准实现。系统性清理历史遗留的平行实现、重复逻辑、临时补丁、无意义的兼容包装和多套并存方案；仅保留有真实调用方或明确外部协议契约要求的兼容能力。
3. **深模块设计（Deep Modules）**：遵循 John Ousterhout《A Philosophy of Software Design》原则，把复杂性封装在模块内部，通过尽可能简单、稳定的接口暴露能力；减少浅模块、无意义的转发层以及泄漏内部实现细节的抽象。
4. **高内聚、低耦合（High Cohesion, Low Coupling）**：每个模块都有明确的职责、所有权与单向依赖方向。模块内部高度内聚，模块之间通过稳定契约通信；消除循环依赖、隐式耦合、跨层访问和共享可变状态。
5. **修改局部化（Locality of Change）**：修改一个业务概念时，尽量只修改一个逻辑位置，避免一个需求牵动大量无关文件，同时降低多 Agent 并行修改的冲突面。
6. **优先删除而非堆叠（Deletion over Accumulation）**：优先评估能否删掉不必要的复杂性。每次引入新的标准实现，都必须排查并迁移全部旧调用方，在确认安全后立即删除被替代的实现；禁止让新旧体系长期并存。
7. **可自动强制的架构规范（Enforceable Architecture）**：将已确立的工程边界转化为机器可执行的硬约束，借助 Go 类型系统、包可见性、`archlint` AST 检查、契约测试（`AdapterCompliance` / `TestDocHygiene`）和 CI 阻止后续开发重新引入已消除的混乱。

### 3. 抽象审查工具：Deletion Test（删除测试）

审视任何中间层、接口封装、包装函数或桥接包时，统一使用删除测试：

> **如果删除这一层，复杂性会直接消失，还是会扩散到所有调用方？**
> - 只有真正吸收并隔离复杂性的深模块才值得保留；
> - 如果删除后调用方并未变复杂、甚至代码更直接清晰，就必须删除该层。

### 4. 明确禁止事项

- **禁止过度抽象**：不为假设性的未来扩展制造多层接口、空包装或冗余工厂。
- **禁止无价值的目录搬迁**：只挪动文件路径而不理清依赖方向、所有权与接口边界的搬家一律不做。
- **禁止为压低行数牺牲可读性**：不用晦涩压缩写法换行数，也不把不同职责硬塞进同一函数。
- **禁止为形式统一强行合并不同语义**：外形相似但业务语义与生命周期不同的概念保持独立。
- **禁止机械切片过上限**：不得为了把 1,100 行压到 950 行而在同包内生切 `*_parts_ui.go` / `*_substate.go`。
- **禁止半途迁移**：禁止只建新抽象、新目录或新接口，却不迁移原有调用方、不删旧实现。

---

## 二、现状基线、基础测绘地图与核心病根

截至 **2026-11-29 00:15**，当前工作区可通过 `go build .`、`go build ./cmd/kong` 与 `go run ./script/archlint`，但全仓体量已膨胀到 **797,330 行 Go 代码**（生产 `564,251` 行、测试 `233,079` 行；扣除 `42,112` 行生成代码和 `60,918` 行内嵌 SDK 后，手写业务代码仍有 **~69.4 万行**），多处迁移处于“新旧并存”或“文件切碎但耦合未拆”的中间状态。

### 1. 代码体量分布实测

| 目录 / 包 | 总行数 | 生产行数 | 测试行数 | 文件数 | 核心问题 |
| :--- | ---: | ---: | ---: | ---: | :--- |
| 根目录 `package main` | **310,658** | 196,498 | 114,160 | **607** | 占全仓 39%；379 个生产文件平铺在同一包内共享 `*app` |
| `internal/agentsvc` | **184,282** | 123,471 | 60,811 | **414** | 58 个引擎私有文件（3.8 万行）仍滞留在 `L1` 根包，未迁入 `L2` |
| `internal/kongd` | **76,954** | 45,195 | 31,759 | **197** | 仍含 8 个零外部引用 RPC、`ext_manager_shims.go` 兼容层 |
| `internal/kongrpc` | **27,946** | 21,704 | 6,242 | **108** | 刚从 `kongd` 抽离，但夹带 48 个非 RPC 运维/媒体/网络文件 |
| `third_party/*-sdk-go` | **60,918** | 58,445 | 2,473 | 239 | 4 套零依赖 SDK 已独立成 Go Module，但仍全量内嵌在主仓 |
| `locales/catalog_gen.go` | **39,361** | 39,361 | 0 | 1 | 生成的多语言目录（非手写，自动生成） |
| `internal/usagesvc` | **22,009** | 17,438 | 4,571 | 46 | 单一用量域膨胀至 2.2 万行，混入多套第三方解析器 |
| `internal/devicesvc` | **6,402** | 5,885 | 517 | 15 | 仍维护独立于 `kongd` 的私有 SSH 主机注册表与隧道 |
| 其余 30+ 子包合计 | ~68,800 | ~56,254 | ~12,546 | — | 边界相对清晰 |

### 2. 六份基础测绘地图（执行前建账，每轮重构后刷新）

开工前先整理记录并按阶段刷新以下 6 份基础地图，让每次决策都有真实依赖和调用方证据支撑：

| 地图 / 清单 | 测绘内容 | 生成 / 核验手段 | 长期归宿 |
| :--- | :--- | :--- | :--- |
| **1. 架构地图** | `L0`–`L4` 分层、Server/Client 双分支、目标目录树与子包职责边界 | [layers.go](../../internal/archlint/layers.go) + 本文第四节 | [architecture-harness.md](architecture-harness.md) |
| **2. 依赖图** | 根包 `.`、`cmd/kong`、`internal/kongrpc`、`internal/agentsvc` 传递依赖闭包与包间导入矩阵 | `go list -deps` + `go list -f '{{.ImportPath}} -> {{.Imports}}'` | `archlint` 分层规则 |
| **3. 状态所有权地图** | SQLite 持久化表、Daemon 内存运行时、Client 状态机缓存（`internal/client/*`）、UI 局部视图态各自唯一维护者 | 核查 `kongdb` schema、`kongd`、`agentsvc.Service`、根包 `*app` 字段 | 各域常绿规格 `docs/specs/<domain>.md` |
| **4. 重复实现清单** | 双份驱动、双份扩展桥、双份 SSH 主机栈、重复 JSONL 解析、重复 RPC/测试脚手架 | `archlint --gc-report` + 符号检索 | 随本方案逐项清零 |
| **5. 技术方案清单** | RPC/WS 传输、P2P/RTP/SSH 隧道、配置/环境变量、错误处理、日志轮转、TCC 权限、构建签名与发布脚本 | 盘点 `internal/transport/*`、`script/`、核心基础设施包 | 归入对应域规格 |
| **6. 规范偏离清单** | 偏离 `AGENTS.md` / `DESIGN.md` / `docs/specs/*.md` 的实现、被 `archlint` 跳过的同包测试与循环子进程 | `go run ./script/archlint --gc-report` + `TestDocHygiene` | 转化为 `archlint` 自动化报错 |

### 3. 五类必须彻底解决的结构病根

1. **客户端仍传递链接服务端数据库与领域核心（假解耦）**：
   - `go list -deps .` 实测显示，根包 `.` 虽已移除 `internal/kongd` 与 `L2` 驱动，但仍直接导入 **46 个仓内包**（167 个文件导入 `internal/agentsvc`、11 个导入 `internal/usagesvc`、10 个导入 `internal/creation`、8 个导入 `internal/termsvc`、6 个导入 `internal/devicesvc`），且 [internal/kongrpc](../../internal/kongrpc) 也直接导入 `internal/agentsvc` 与 `internal/termsvc`。
   - 结果导致桌面与移动 UI 二进制仍把**完整 SQLite 服务端存储层、12.3 万行会话引擎、`archlint` 静态分析器**全部编进了客户端。
2. **`internal/kongrpc` 职责失焦（108 文件的新杂物间）**：
   - 原本只需承载线协议 DTO 与 RPC 客户端，却把 **48 个非 RPC 文件**（远程桌面 RTP/FEC 编解码 3,040 行、daemon 进程生命周期与 `launchd`/包替换约 4,200 行、Mesh 连接器与 P2P 代理约 4,800 行）全部塞进了 `internal/kongrpc`。
3. **`internal/agentsvc` 半拉子迁移与双份驱动并存**：
   - `internal/agentsvc` 根包仍残留 **58 个引擎私有文件（37,745 行）**，其中 Antigravity 独占 38 文件（27,759 行）并在 [antigravity_driver_bridge.go](../../internal/agentsvc/antigravity_driver_bridge.go) 维持着与 `L2` [internal/agentsvc/antigravity](../../internal/agentsvc/antigravity) 双份重复的 `builtinAntigravityDriver`；Claude 残留 13 文件（8,466 行）。
4. **机械切片替代拆包，破坏可读性与局部化**：
   - 根目录 `package main` 平铺 **607 个文件**（含 203 个 `agent_*`、198 个无统一前缀的 `other_root`、12 个 `*_substate` / `*_parts_ui` / `*_sections_ui` 切片文件），`archlint --gc-report` 仍有 **66 个文件卡在 850–967/1000 行**、**138 个函数卡在 150–179/180 行**。
5. **僵尸残留、历史双轨与测试膨胀未做减法**：
   - 存在 8 个零生产调用 RPC、[ext_manager_shims.go](../../internal/kongd/ext_manager_shims.go)（517 行）、一次性迁移脚本 [script/migrate-legacy-to-sqlite](../../script/migrate-legacy-to-sqlite/main.go)（1,448 行）、两套扩展宿主桥（`internal/extbridge` vs `internal/nodebridge`）、两套 SSH 主机管理（[internal/devicesvc/ssh_host.go](../../internal/devicesvc/ssh_host.go) vs `kongd`）；`archlint` 跳过同包测试分层检查与循环内子进程检查；新测试体系上线后 23.3 万行旧测试尚未裁剪。

---

## 三、十二维系统治理矩阵

全仓重构围绕以下 12 个工程维度逐一排查与治理，确保不遗漏横切关注点：

| # | 治理维度 | Kong 当前主要熵增点 | 目标标准实现与约束 | 对应执行阶段 |
| :-: | :--- | :--- | :--- | :--- |
| 1 | **UI 组件与设计系统** | 根目录平铺 607 文件、共享巨型 `*app`；`*_parts_ui.go` 机械切片多；部分样式常数与组件散落 | 严格以 `DESIGN.md` 与 `uiMetrics` 为唯一样式定义（`TestDocHygieneDesignTokensMatchDesignDoc` 锁定）；按产品域拆入 `internal/ui/*`，通用控件归入共享 UI 原语包 | Stage 4 |
| 2 | **业务逻辑与领域模型** | `agentsvc` 根包混入 58 个引擎私有文件与双份驱动；`usagesvc` 混杂外部解析器膨胀至 2.2 万行 | `L1 agentsvc` 只保留引擎无关会话内核与调度接口；单引擎状态全部归入 `L2` 驱动包；`usagesvc` 抽离统一流式统计并裁剪失效来源 | Stage 2、Stage 3.3 |
| 3 | **API 接口与数据契约** | 客户端与 `kongrpc` 直接导入服务端领域包；8 个零引用 RPC 未下线；`kongrpc` 夹带 48 个非 RPC 文件 | 跨网络 DTO 与事件契约全部移到零内部依赖的 `L0`（`internal/agentproto` / `internal/kongproto`）；`internal/kongrpc` 只留线协议与客户端；清理零引用 RPC | Stage 0.2、Stage 1 |
| 4 | **状态管理与数据流** | 根目录 `*app` 挂载数十个域状态字段；部分模块用多个零散布尔值表达互斥态 | 明确四层状态所有权（SQLite 持久化 → `kongd`/`agentsvc` 运行态 → `internal/client/*` 投影态 → `internal/ui/*` 视图态）；互斥状态统一用枚举或内聚子结构体 | Stage 1、Stage 4 |
| 5 | **数据访问与缓存** | UI 二进制传递链接 `internal/kongdb`；`usagesvc` 含独立 `sqlite_ro.go`；残留一次性 SQLite 迁移脚本 | 仅服务端包访问 `internal/kongdb`（由 `archlint` 锁定客户端零导入）；连接池 PRAGMA 统一管理；复用公共读取能力并删除过期迁移脚本 | Stage 0.1–0.2、Stage 1.2、Stage 3.3 |
| 6 | **配置与环境变量** | 多处零散读取 `os.Getenv`；测试若未清理 `KONG_SERVER_SOCK` / `KONG_STATE_DIR` 易误连日常实例 | 进程启动期在单一配置入口解析环境变量与路径（`internal/daemonctl` / 路径配置结构体），业务包只接收显式配置值；测试基座默认隔离环境变量 | Stage 1.1、Stage 5.1 |
| 7 | **错误处理与重试机制** | `devicesvc` 另起私有 SSH 重连循环；部分裸 `Service` 调用缺少驱动能力判空；重试退避策略分散 | 统一 RPC 错误码与取消传播语义；复用 `kongd` / `meshconn` 单一重连与退避实现；在驱动调度入口补齐能力前置校验，删除重复重试循环 | Stage 0.2、Stage 1.1、Stage 3.2 |
| 8 | **日志与可观测性** | `logrotate.go` 寄居在 `internal/kongrpc`；诊断采集与零散日志输出并行 | `logrotate` 归位 `internal/daemonctl`；资源与运行态诊断统一由 `internal/resourcediag` 提供；空闲态零后台轮询、零无变化广播 | Stage 1.1、Stage 3 |
| 9 | **权限与身份认证** | OS/TCC 权限需持续防散落原生调用；Mesh TLS / 节点身份 / 审批状态分散在 `kongrpc` 与业务包 | OS/TCC 全部走 MyGo `permissionflow`（`archlint` `ARCH-TCC` 锁定）；Mesh TLS 与身份校验归口 `internal/transport/meshconn` 与 `internal/kongd`；审批交互契约归口 `agentproto` | Stage 0.3、Stage 1 |
| 10 | **命名、目录结构与模块边界** | `device_*`（模拟器）与 `devices_*`（多机节点）撞车；`other_root` 198 文件无清晰归属；`extbridge` 与 `nodebridge` 双轨 | 统一领域命名（`simdevices` vs `mesh_nodes`）；清理兼容 shim 与双轨包；禁止批次/修复/机械切片命名；根目录压至 `<= 40` 生产文件 | Stage 0.2、Stage 3、Stage 4 |
| 11 | **工具函数与公共基础设施** | `kongrpc` 混入 `artideck_artifact_url.go`、`git_pr_ref.go`、RTP/FEC 与进程启停工具 | 严格复用 `internal/pathfmt`、`internal/binmgr`、`internal/resourcediag`、`internal/transport/*`、`internal/daemonctl`；通过 Deletion Test 清除浅包装壳文件 | Stage 1.1、Stage 3.1 |
| 12 | **测试、构建与开发工具链** | 测试达 23.3 万行（单文件最高 7,799 行）；旧测试与新回放/Harness 重复；`archlint` 有 2 处盲区；4 套 SDK 内嵌主仓 | 落实三层测试去重与 `1,500` 行警戒线；补齐 `archlint` 同包测试分层与循环 `exec.Command` 检查；稳定后将 4 套 `*-sdk-go` 独立发包 | Stage 0.3、Stage 5 |

---

## 四、目标架构与双轨验收标准

### 1. 目标目录树

```text
Kong/
├── *.go                      # 仅保留应用入口、窗口装配、顶层路由与快捷键（目标 <= 20,000 行，<= 40 生产文件）
├── cmd/                      # kong CLI、kong-host 原生加载器
├── internal/
│   ├── agentproto/           # L0 零内部依赖：Agent 会话/时间线/审批/能力纯 DTO 契约
│   ├── kongproto/            # L0 零内部依赖：终端/设备/用量/创作/节点纯 DTO 契约
│   ├── transport/            # L0 纯传输与连接原语（p2p, relay, sshtunnel, meshconn, remotertp）
│   ├── daemonctl/            # 守护进程启停、launchd、原子包替换、日志轮转与进程分离
│   ├── kongrpc/              # L1-Wire 纯控制面 RPC 客户端与 WS 帧传输（目标 <= 35 生产文件）
│   ├── client/               # L3-Client 无 UI 依赖的客户端状态机与缓存（gateway, agentchat, previewfs...）
│   ├── ui/                   # L4 按产品域拆分的界面子包（chat, remotedesktop, settings, explorer, simdevices, devices, usage, creation, shell）
│   ├── agentsvc/             # L1 引擎无关会话内核与调度接口（根包零引擎前缀文件）
│   │   └── {codex,claude,antigravity,acp,pi,fake,remote,worktree,sched/*}  # L2 引擎薄驱动与调度器
│   ├── kongd/                # L3-Server 常驻守护进程与 RPC 分发（零僵尸 RPC、零历史兼容 shim）
│   └── {kongdb,termsvc,devicesvc,usagesvc,remotehost,nodebridge,resourcediag,pathfmt,binmgr,...}
└── docs/specs/               # 常绿域规格 <= 160 行，已完成/被替代提案统一归档
```

### 2. 定量硬验收指标（可直接由命令校验）

| 指标 | 当前基线（2026-11-29） | 阶段完成目标 | 校验方式 |
| :--- | :--- | :--- | :--- |
| 根包 `.` 传递依赖中的服务端包 | 含 `kongdb`、`agentsvc`、`devicesvc`、`termsvc`、`usagesvc`、`creation`、`archlint` | **0 个**（客户端彻底脱离 `kongdb` 与后端领域实现） | `go list -deps .` |
| `internal/kongrpc` 文件数 | 108 文件（含 48 个非 RPC 杂项） | **<= 35 生产文件**（只留线协议与 RPC 客户端） | `ls internal/kongrpc` |
| `internal/agentsvc` 根包引擎私有文件 | **58 文件（37,745 行）** | **0 文件**（全部归入对应 `L2` 子包） | `archlint` 静态规则 |
| 根目录 `package main` 生产文件数 / 行数 | **379 文件 / 196,498 行** | **<= 40 文件 / <= 20,000 行** | 目录统计 |
| 无引用 RPC / 历史兼容 shim / 双轨模块 | 8 个 RPC + `ext_manager_shims.go` + 2 套桥/SSH | **0 僵尸 RPC、0 历史 shim、双轨清零** | `archlint --gc-report` |
| 静态检查盲区 | 跳过 `*_test.go` 分层检查、未拦截循环内 `exec.Command` | 同包测试纳入分层检查 + 循环 `exec.Command` 报错 | `go run ./script/archlint` |
| 测试代码总行数 | **233,079 行**（单文件最高 7,799 行） | **<= 130,000 行**（清理重复重型用例，单测文件建议 `<= 1,500` 行） | 行数统计 + 定向单测 |

### 3. 定性架构验收标准（全部 8 项必须同时满足）

1. **核心概念唯一实现**：每种核心业务概念（会话、审批、节点连接、权限、配置、设计 Token、扩展桥接）都有唯一明确的标准定义与维护位置。
2. **模块边界与接口清晰**：每个核心模块职责单一、边界清晰，对外仅暴露稳定、最小化的公开接口（通过 Deletion Test 审查）。
3. **无未说明的多套实现**：同一语义不存在未经记录的平行实现、兼容副本或遗留双轨代码。
4. **无未批准循环依赖与跨层访问**：核心模块之间依赖方向严格单向，UI/Client 层与 Server/DB 层边界由编译器与 `archlint` 双重保障。
5. **业务逻辑与外围清晰解耦**：核心领域逻辑与 UI 框架、SQLite 存储、外部 CLI/SDK 和操作系统原生能力合理隔离。
6. **新功能局部化开发**：新增功能可在明确的单个或极少数相关模块内完成，支持多个 Agent 按目录/子包安全并行协作。
7. **自动化防回归约束**：每项确立的架构边界、分层规则、命名约束、设计常量同步与运行时禁令均具备自动检查（类型系统、`archlint`、契约测试与 CI）。
8. **完整兼容性保障**：所有现有产品功能、用户历史 SQLite/配置数据兼容性与对外 RPC/协议契约均完整保留，不产生静默破坏。

---

## 五、十二步持续重构循环与分阶段执行计划

### 1. 每轮重构的标准 12 步循环

每一个子阶段（如 `0.2`、`1.1`、`2.1`、`Wave 1`）都严格按以下 12 步走完完整链路，不跳步、不留半成品：

```text
1. 扫描系统（archlint --gc-report / go list -deps / 体积统计）
   ↓
2. 识别具体的架构熵增点与规范偏离
   ↓
3. 排查全部真实调用方、外部契约与隐式依赖
   ↓
4. 拟定 2–3 个候选重构方案（并执行 Deletion Test 审查抽象层）
   ↓
5. 选择总复杂度最低、迁移边界最干净的方案
   ↓
6. 建立行为基线与定向回归测试（确保改前红绿明确）
   ↓
7. 一次性迁移全部真实调用方（不留长期双轨包装）
   ↓
8. 立即删除已被替代的旧实现、死代码与过期测试
   ↓
9. 独立复审（核查模块边界、状态所有权、隐性副作用与可读性）
   ↓
10. 执行分层验证（archlint / mygo vet / 隔离单测 / 必要时 Stage 2 差量验证）
   ↓
11. 将新边界固化为自动化防回归约束（archlint 规则 / 契约测试 / TestDocHygiene）
   ↓
12. 更新测绘地图与 Checklist，独立提交后进入下一轮
```

> **硬约束**：每轮重构必须完成“建立标准实现 → 全量迁移调用方 → 删除旧实现 → 补齐自动防回归”的完整流程；禁止只建新目录或新抽象而不清理旧路径。

---

### Stage 0：现场整理、基础测绘、分批提交与零争议垃圾清理

**目标**：先结束当前 965 个脏文件的高风险状态，导出首版 6 份基础测绘基线，清掉所有零争议僵尸代码，并堵上 `archlint` 的两处检查盲区。

#### 0.1 整理并发工作区并按主题拆分提交
- **现状**：`HEAD` 停在 `88ad910`，工作区混杂了 11-28 的四层 SDK 解耦、离线停测、全引擎卡死检测、自动已读，以及 `cf884f1d` 做到最后的 `internal/kongrpc` 抽离与 `kongdb` PRAGMA 修复。
- **动作**：
  1. 完整运行受影响包的隔离测试（`internal/kongdb`、`internal/kongrpc`、`internal/kongd`、`internal/agentsvc`、`internal/agentsvc/{codex,claude,acp,fake}`、`third_party/*-sdk-go`、`TestDocHygiene`）与 `go tool mygo vet .`、`go run ./script/archlint`，确认 `cf884f1d` 遗留改动无回归。
  2. 将工作区改动按语义拆分为 4 笔清晰提交：
     - 提交 1：Agent 四层解耦与独立 SDK / 离线回放体系；
     - 提交 2：离线停测 `Presence`、全引擎卡死检测、自动已读与 UI 交互修复；
     - 提交 3：`internal/kongrpc` 抽离、`kongdb` 连接池 PRAGMA 与标题后台协程关闭修复、`MatchesServerDomain` 与 `gc_report` 修正；
     - 提交 4：规格文档与 `AGENTS.md` 同步更新。

#### 0.2 删除明确僵尸代码与一次性迁移残留
- **动作**：
  1. **下线 7 个零外部引用 RPC**（并同步删除仅引用它们的过期测试断言）：
     - [agent_methods_sched.go](../../internal/kongd/agent_methods_sched.go)：`agent.goal.set`（L20）、`agent.goal.status`（L169）、`agent.orchestrator.status`（L269）、`agent.swarm.status`（L472）；
     - [agent_methods_turn.go](../../internal/kongd/agent_methods_turn.go)：`agent.threads.list_external`（L571）、`agent.threads.sync`（L595）、`agent.profile.delete`（L659）；
     - 核查 `server.whoami`（[server_methods.go](../../internal/kongd/server_methods.go#L384)）：确认是否仍有 CLI 调试入口依赖，无则一并删除。
  2. **清理兼容 shim 与一次性脚本**：
     - 将 [ext_manager_shims.go](../../internal/kongd/ext_manager_shims.go)（517 行）的剩余调用方直接切到正式扩展管理方法后删除该文件；
     - 确认现网全部节点已完成 SQLite 迁移后，删除 [script/migrate-legacy-to-sqlite](../../script/migrate-legacy-to-sqlite/main.go)（1,448 行）。
  3. **补齐 `2026-11-27` 审计遗留的判空缺陷**：
     - 在 [worktree_setup_controls.go](../../internal/agentsvc/worktree_setup_controls.go) 与 [claude_runtime_instances.go](../../internal/agentsvc/claude_runtime_instances.go) 补齐 `DriverForEngine(EngineClaude)` 能力前置判空，避免裸 `Service` 走失败路径。

#### 0.3 补齐 `archlint` 两项检查盲区
- **位置**：[linter.go](../../internal/archlint/linter.go)、[checks_decls.go](../../internal/archlint/checks_decls.go)
- **动作**：
  1. 区分同包测试（`package foo`）与外部黑盒测试（`package foo_test`）：对同包测试恢复 `checkFileLayering` 检查，并对全部 `*_test.go` 启用 `ARCH-SUBPROC`、`ARCH-TCC`、`ARCH-GLOBAL-MAP` 约束。
  2. 在 `checks_decls.go` 增加 AST 循环嵌套深度跟踪，对非测试代码中 `for` / `range` 内直接调用 `exec.Command` / `exec.CommandContext` 报 `ARCH-SUBPROC` 错误。

- **Stage 0 验收**：工作区干净；`go run ./script/archlint --gc-report` 零僵尸 RPC；`go run ./script/archlint` 0 违规；`go tool mygo vet .` 通过。

---

### Stage 1：完成客户端/服务端依赖脱钩与 `internal/kongrpc` 拆分瘦身

**目标**：让 UI 客户端二进制在编译层面**彻底不链接** `internal/kongdb`、`internal/agentsvc`、`internal/termsvc`、`internal/devicesvc`、`internal/usagesvc`、`internal/creation` 与 `internal/archlint`；同时把 `internal/kongrpc` 里的 48 个非 RPC 杂项按职责归位，并梳理配置/日志/连接层的单一入口。

#### 1.1 拆分 `internal/kongrpc` 中混入的 48 个非 RPC 文件
将 [internal/kongrpc](../../internal/kongrpc) 按真实职责拆出 3 个边界清晰的深模块：

| 目标包（层级） | 迁入文件清单（现位于 `internal/kongrpc/`） | 估算行数 | 职责说明 |
| :--- | :--- | ---: | :--- |
| **`internal/transport/remotertp`**（`L0`） | `remotehost_budget_cc.go`、`remotehost_contract.go`、`remotehost_fec_gf256.go`、`remotehost_rtp_codec.go`、`remotehost_rtp_frames.go`、`remotehost_rtp_media.go`、`remotehost_wire.go` 及对应测试 | ~3,040 行 | 远程桌面 RTP/FEC/拥塞控制媒体协议 |
| **`internal/transport/meshconn`**（`L0`） | `host_connector*.go`（4 文件）、`iroh_datagram_hub.go`、`mesh_profile_merge.go`、`node_card.go`、`p2p_client_dial.go`、`p2p_proxy_*.go`（3 文件）、`p2p_relays.go`、`remote_endpoint.go` 及对应测试 | ~4,800 行 | 多路径 Mesh 节点连接器、Presence 状态、TLS 身份校验与 P2P 代理 |
| **`internal/daemonctl`**（`L0` 或 `L3-Server`） | `detach_*.go`（3 文件）、`helper_activation*.go`（2 文件）、`helper_bundle_*.go`（3 文件）、`helper_identity.go`、`hidewin_*.go`（2 文件）、`launchd_*.go`（2 文件）、`lifecycle.go`、`local_daemon_mobile.go`、`local_endpoint.go`、`logrotate.go`、`owner_bundle.go`、`staging.go`、`paths.go` | ~4,200 行 | 守护进程启停、`launchd`、原子包替换、环境变量路径解析与日志轮转 |
| 归位零散小工具 | `artideck_artifact_url.go`（52 行）→ 扩展协议包；`git_pr_ref.go`（33 行）→ `internal/pathfmt` 或 `internal/client/previewfs` | 85 行 | 清理不相关辅助函数 |

拆分后，`internal/kongrpc` 只保留：`types.go`、`*_types.go`、`client.go`、`client_*.go`、`ws.go`、`chunk.go`、`protocol_constants.go`、`mesh_tls.go`、`net_helpers.go`、`proxy_helpers.go`（约 30 个生产文件）。

#### 1.2 将客户端消费的纯 DTO 从服务端领域包迁入 `L0` 协议包
当前根包 `.` 与 `internal/kongrpc` 导入服务端领域包，核心原因只是引用其导出的结构体和枚举常量：
1. **`internal/agentproto`（扩展现有 `L0` 零依赖包）**：
   - 将 `internal/agentsvc` 中跨网络传输且被前端/客户端直接使用的纯数据结构体迁入 `internal/agentproto`（会话摘要、时间线 `TurnItem`、`SessionEvent`、`PendingRequest`、`ApprovalRequest`、`ModelOption`、`ProviderStatusSnapshot`、工作树摘要、调度状态快照、草稿快照等）。
   - `internal/agentsvc` 内部直接使用 `agentproto.*`（单批全量替换调用方，不留永久 `type X = Y` 别名）。
2. **`internal/kongproto`（扩展现有 `L0` 零依赖包）**：
   - 将前端仅作展示或 RPC 传参用的 `termsvc`、`devicesvc`、`usagesvc`、`creation` 纯 DTO 迁入 `internal/kongproto`（或 `internal/kongproto/{term,device,usage,creation}` 子包）。
   - 替换根目录 `device_*.go`（6 文件）、`terminal_*.go`（8 文件）、`usage_*.go`（11 文件）、`creation_*.go`（10 文件）与 `agent_*.go`（167 文件）的导入路径，彻底切断对后端领域包的编译依赖。
3. **在 [layers.go](../../internal/archlint/layers.go) 锁定硬边界**：
   - 禁止 `L4 UI`（根包 `.`）、`L3-Client`、`L1-Wire`（`internal/kongrpc`）导入任何 `L1` 服务端领域包（`agentsvc`/`devicesvc`/`termsvc`/`usagesvc`/`remotehost`）、`internal/kongdb`、`internal/creation` 和 `internal/archlint`。

- **Stage 1 验收**：
  - `go list -deps . | grep -E 'kongdb|agentsvc|devicesvc|termsvc|usagesvc|creation|archlint|kongd'` **输出为空**；
  - `go run ./script/archlint` 0 违规；桌面/iOS 交叉编译通过。

---

### Stage 2：彻底清空 `internal/agentsvc` 根包的 58 个引擎私有文件（3.8 万行）

**目标**：让 `L1 internal/agentsvc` 成为纯粹的“引擎无关会话内核”，消除 `L1/L2` 双份驱动副本与单引擎私有字段泄漏。

#### 2.1 迁完 Antigravity 38 个文件（27,759 行）并删除双份驱动
- **目标文件**：`internal/agentsvc/antigravity_*.go`（32 个生产文件 18,545 行 + 6 个测试文件 9,214 行）。
- **动作**：
  1. 将全部运行时、ACP 回调、审批、登录认证、二进制管理、子代理监听、流式分片、水合与 Swarm 适配代码迁入 [internal/agentsvc/antigravity](../../internal/agentsvc/antigravity)，仅通过 [driver_host_api.go](../../internal/agentsvc/driver_host_api.go) 等窄宿主接口与 `agentsvc` 交互。
  2. **删除 [antigravity_driver_bridge.go](../../internal/agentsvc/antigravity_driver_bridge.go)（521 行）中的 `builtinAntigravityDriver` 副本**，将原本直接调 `agentsvc.New` 测 Antigravity 的单测迁入 `internal/agentsvc/antigravity` 或外部黑盒测试包 `package agentsvc_test`。
  3. 同步拆解 7,799 行的 `antigravity_runtime_test.go`（按认证/水合/审批/子代理/流式分拆并剔除重复场景）。

#### 2.2 迁完 Claude 13 个文件（8,466 行）
- **目标文件**：`claude_history.go`、`claude_history_parser.go`、`claude_models.go`、`claude_probe.go`、`claude_probe_settings.go`、`claude_runtime.go`、`claude_runtime_instances.go`、`claude_runtime_sessions.go`、`claude_state.go`、`claude_types.go` 及 3 个 `claude_*_test.go`。
- **动作**：全部迁入 [internal/agentsvc/claude](../../internal/agentsvc/claude)；历史解析与探测统一经 `ProviderDriver` 可选能力接口暴露，清理 `agentsvc.Service` 结构体上挂载的 Claude 私有状态字段。

#### 2.3 清空剩余 7 个引擎碎片文件并加锁规则
- **目标文件**：`codex_host_state.go`、`codex_models_cache_test.go`、`codex_test_harness_test.go`、`codex_user_turn_context_test.go`、`acp_session_ops.go`、`acp_fork_handoff_test.go`、`fake_session_ops.go`。
- **动作**：分别迁入 `internal/agentsvc/{codex,acp,fake}` 或外部 `agentsvc_test`；在 `internal/archlint` 新增规则禁止 `internal/agentsvc/` 根目录下出现 `codex_*`、`claude_*`、`antigravity_*`、`acp_*`、`pi_*`、`fake_*` 前缀文件。

- **Stage 2 验收**：`internal/agentsvc/` 根包引擎前缀文件数为 `0`；`agentsvc.Service` 不再持有任何单引擎私有状态；`TestAdapterCompliance` 与各 `L2` 驱动单测全过。

---

### Stage 3：消灭历史双轨系统与膨胀模块瘦身

**目标**：消除两套历史并存设施，统一错误处理/重连与命名冲突，并给过度膨胀的服务端边缘包减重。

#### 3.1 合并 `internal/extbridge` 与 `internal/nodebridge`
- **现状**：[internal/extbridge](../../internal/extbridge/bridge.go)（587 行）与 [internal/nodebridge](../../internal/nodebridge/bridge.go)（956 行）功能高度重叠。
- **动作**：保留统一的扩展宿主桥包（如 `internal/nodebridge`），把 `extbridge` 的桥接逻辑合入后删除 `internal/extbridge` 与根目录 [ext_view_bridge.go](../../ext_view_bridge.go) 浅包装壳文件（Deletion Test 淘汰），并更新 [layers.go](../../internal/archlint/layers.go) 与 [extensions.md](extensions.md)。

#### 3.2 合并 `internal/devicesvc` 的私有 SSH 栈到 `kongd`
- **现状**：[internal/devicesvc/ssh_host.go](../../internal/devicesvc/ssh_host.go) 在 `"device_settings"` 下维护第二套 SSH 主机列表与重连循环，与 `kongd` 统一的 `peer_nodes`（`source = 'ssh'`）+ `internal/transport/sshtunnel` 重复；前端 `device_*.go`（模拟器）与 `devices_*.go`（多机节点）命名撞车。
- **动作**：
  1. `devicesvc` 的远端设备发现改为消费 `kongd` 统一的 SSH 节点与 `sshtunnel` 能力，删除 `devicesvc` 私有 SSH 表、独立重连循环与编辑弹窗。
  2. 统一文件命名：模拟器相关统一使用 `sim_device_*`（配合 Stage 4 迁入 `internal/ui/simdevices`），多机节点统一使用 `mesh_nodes_*`。

#### 3.3 瘦身 `internal/usagesvc`（22,009 行）
- **现状**：46 个文件、2.2 万行，包含 `grok_limits.go`（907 行）、`cliproxy.go`（794 行）、`sqlite_ro.go`（900 行）、`readers_transcript.go`（871 行）、`antigravity_step_decode.go`（832 行）等。
- **动作**：
  1. 逐一核对非核心外部数据源（如 `grok_limits`、`cliproxy`）是否仍在产品范围内；不再维护的直接删除。
  2. 抽离通用流式统计框架，复用 `internal/kongdb` / `third_party/*-sdk-go` 已有解码能力，消除重复 JSONL 与只读 SQLite 扫描逻辑，目标将 `internal/usagesvc` 压缩至 **10,000 行以内**。

- **Stage 3 验收**：双轨包和重复 SSH 栈清零；`internal/usagesvc` 与扩展桥相关测试全过；`archlint` 0 违规。

---

### Stage 4：根目录 `package main` 按产品域拆分（607 文件 → 清晰子包树）

**目标**：解决根目录平铺 607 文件 / 31 万行导致人类与 Agent 都难以理解定位的根本问题。**核心方法：按产品功能域拆出深模块子包，明确 UI 视图态归属，每个子包通过窄 `Port` 接口与主壳通信，不再共享巨型 `*app`。**

> **前提**：先完成 Stage 1，确保 DTO 与 RPC 客户端已脱离后端依赖；每个子包迁出后同步纳入 [layers.go](../../internal/archlint/layers.go) 的 `L4 UI Feature`（或 `L0 uiOnly`）层级，由 `archlint` 禁止特性子包之间互相交叉导入。

#### 分 6 波迁移顺序（从最独立、耦合最低的模块开始）

| 波次 | 目标子包 | 迁出根目录文件范围 | 迁出体量（生产+测试） | 解耦策略 |
| :---: | :--- | :--- | ---: | :--- |
| **Wave 1** | `internal/ui/remotedesktop` | `remote_desktop_*.go`（26 文件） | ~14,629 行 | 依赖最独立；通过窄 `HostTransportPort` 与窗口生命周期回调接入主壳 |
| **Wave 2** | `internal/ui/explorer` | `explorer*.go`、`file_preview*.go`（41 文件） | ~15,597 行 | 依赖 `internal/client/previewfs` 与 `internal/previewfmt`，脱离 `*app` |
| **Wave 3** | `internal/ui/settings` | `settings_*.go`、`*_settings*.go`、`advanced_settings.go`、`archive_settings.go`（32 文件） | ~17,927 行 | 按设置 Tab 拆子状态，通过 `SettingsClientPort` 读写配置 |
| **Wave 4** | `internal/ui/usage` + `internal/ui/creation` + `internal/ui/simdevices` + `internal/ui/devices` | `usage_*.go`、`creation_*.go`、`devices_*.go`、`device_*.go`、`ext_*.go`、`terminal*.go`（约 65 文件） | ~35,000 行 | 每个顶层面板独立成包，仅向主壳暴露 `Panel` 渲染与事件分发入口；同时解决模拟器与多机节点命名撞车 |
| **Wave 5** | `internal/ui/chat`（及子包 `timeline`/`composer`/`sidebar`/`approvals`） | `agent_*.go`（203 文件）、`chat_plugin_translation*.go`、`claude_*`/`codex_*`/`antigravity_*` UI（6 文件） | ~116,000 行 | 以 `internal/client/agentchat` 与 `internal/agentproto` 为契约边界；重组此前硬切的 `*_parts_ui.go`、`*_sections_ui.go`、`*_substate.go`，用清晰状态枚举替代散落布尔值 |
| **Wave 6** | 清理根目录剩余 `other_root` | `mobile_*`（29 文件）与 `workspace`/`layout`/`pill`/`right`/`feedback`/`onboarding` 等 | ~110,000 行 | 将桌面壳与移动壳的通用布局抽入 `internal/ui/shell`；根目录 `package main` 仅留 `main.go`、窗口装配、顶层导航和全局事件总线（**目标 `<= 20,000` 行、`<= 40` 生产文件**） |

- **Stage 4 验收**：
  - 根目录 `.` 生产文件数降至 `<= 40`、生产代码 `<= 20,000` 行；
  - `internal/ui/*` 各特性包之间无互相导入（由 `archlint` 锁定）；
  - 受影响 UI 的 Stage 1 `ui.Tester` 用例与必要 PNG 快照通过；涉及滚动/动效/原生视图的波次补跑 Stage 2 `cua-pool` 差量验证。

---

### Stage 5：测试套件实质减脂与外部 SDK 仓库解耦

**目标**：把总代码体量压回精干、高信噪比状态，缩短日常编译和测试反馈时间。

#### 5.1 裁剪重复与过度重量级的测试套件（目标减少 8–10 万行测试代码）
1. **建立三层去重原则**：
   - 协议帧解析与 CLI 边界行为 → **只在** `third_party/*-sdk-go` 的 80 条离线回放中测一次；
   - 引擎事件映射与流式语义 → **只在** `AdapterCompliance` 与对应 `L2` 驱动单测中测一次；
   - UI 交互、排版、审批弹窗、滚动行为 → **只在** `FakeChatHarness` + `ui.Tester` 中测一次（毫秒级，不启动 `kongd`/SQLite）。
2. **重点瘦身对象**：
   - `internal/agentsvc/antigravity_runtime_test.go`（7,799 行）：按领域拆分，删除与 SDK 回放及 `AdapterCompliance` 重复的用例；
   - [agent_ui_test.go](../../agent_ui_test.go)（6,613 行）与 [agent_turn_submit_ui_test.go](../../agent_turn_submit_ui_test.go)（2,912 行）：移除仍拉起真实 `kongd` + SQLite 只为测前端渲染状态的重复用例；
   - 根包 228 个碎片测试文件（11.4 万行）：随 Stage 4 迁入各 `internal/ui/*` 子包并合并历史“单 bug 单文件”碎片测试；统一清理重复手写的 JSON-RPC Mock 与 `kongd` 启动脚手架，并保证测试基座默认清理 `KONG_SERVER_SOCK` / `KONG_SERVER` / `KONG_STATE_DIR`。
3. **测试文件卫生上限**：在 `archlint --gc-report` 中增加测试文件体积告警线（`1,500` 行），防止再次长出数千行巨型测试文件。

#### 5.2 将 4 套独立厂商 SDK 迁出主仓（减重 ~6.1 万行）
- **现状**：`third_party/codex-sdk-go`（40,652 行）、`third_party/claude-sdk-go`（10,473 行）、`third_party/fake-agent-sdk-go`（5,518 行）、`third_party/acp-sdk-go`（4,275 行）已全部是零主仓依赖的独立 Go Module 并具备独立回放单测。
- **动作**：待 API 连续稳定 1–2 个版本后，发布为独立 Git 仓库版本并通过主仓 `go.mod` 正常依赖引入，从主仓移除 `third_party/*-sdk-go` 源码。

#### 5.3 文档合并归档
- 将本方案与 [2026-11-27-architecture-deep-audit.md](2026-11-27-architecture-deep-audit.md) 的长期架构边界、状态所有权与 12 维规范合并进 [architecture-harness.md](architecture-harness.md)、[mesh-and-store.md](mesh-and-store.md)、[scheduling-and-sessions.md](scheduling-and-sessions.md) 和 [extensions.md](extensions.md)，并将两份日期提案均标为 `Status: Superseded` 登记至 [docs/specs/README.md](README.md)。

---

## 六、执行纪律与全量跟踪清单（Checklist）

### 每阶段必跑校验（4 项基础校验 + 独立复审）

1. `go run ./script/archlint`（0 违规，并核对 `--gc-report` 指标下降）；
2. `go tool mygo vet .`；
3. 受影响包的隔离单测：`env -u KONG_SERVER_SOCK -u KONG_SERVER -u KONG_STATE_DIR ./script/test.sh <affected-pkgs>`；
4. 依赖闭包核查：`go list -deps . | grep '^kong/'` 与 `go list -deps ./cmd/kong | grep '^kong/'`；
5. 独立复审：核对 Deletion Test、有无残留旧实现或过渡包装、8 项定性验收标准是否倒退，确认后立即按小步提交。

### 全量执行跟踪清单

- [x] **Stage 0.1**：验证并按主题分批提交当前 965 脏文件工作区（结束 `cf884f1d` 现场），建立首版 6 份基础测绘基线
- [ ] **Stage 0.2**：删除 7 个零引用 RPC、`ext_manager_shims.go`、`script/migrate-legacy-to-sqlite`，补齐 `worktree_setup_controls.go` 能力判空
- [ ] **Stage 0.3**：补齐 `archlint` 同包测试分层检查与循环内 `exec.Command` 拦截
- [ ] **Stage 1.1**：将 `internal/kongrpc` 中 48 个非 RPC 文件拆入 `internal/transport/remotertp`、`internal/transport/meshconn`、`internal/daemonctl`，统一配置路径与日志轮转入口
- [ ] **Stage 1.2**：抽离 `L0` 纯 DTO（`internal/agentproto` / `internal/kongproto`），实现 `go list -deps .` 彻底不含 `kongdb` / `agentsvc` / `devicesvc` / `termsvc` / `usagesvc` / `creation` / `archlint`
- [ ] **Stage 2.1**：迁出 `internal/agentsvc/antigravity_*.go`（38 文件）至 `L2` 并删除 `antigravity_driver_bridge.go` 双份驱动
- [ ] **Stage 2.2**：迁出 `internal/agentsvc/claude_*.go`（13 文件）至 `L2`
- [ ] **Stage 2.3**：迁出剩余 7 个 `codex`/`acp`/`fake` 残留文件并由 `archlint` 锁定 `L1` 根包零引擎前缀文件
- [ ] **Stage 3.1**：合并 `internal/extbridge` 与 `internal/nodebridge`，通过 Deletion Test 删除 `ext_view_bridge.go` 壳文件
- [ ] **Stage 3.2**：将 `internal/devicesvc/ssh_host.go` 私有 SSH 栈与重连循环并入 `kongd` `peer_nodes` + `sshtunnel`，统一模拟器与多机节点命名
- [ ] **Stage 3.3**：清理与压缩 `internal/usagesvc`（2.2 万行 → `<= 1 万行`）
- [ ] **Stage 4 (Wave 1–4)**：根包迁出 `internal/ui/{remotedesktop,explorer,settings,usage,creation,simdevices,devices}`
- [ ] **Stage 4 (Wave 5–6)**：根包迁出 `internal/ui/chat` 与 `internal/ui/shell`，将根目录 `package main` 压至 `<= 2 万行` / `<= 40` 生产文件
- [ ] **Stage 5.1**：按三层去重原则裁剪旧重复测试，测试总量压至 `<= 13 万行` 并加入 `1,500` 行告警线
- [ ] **Stage 5.2**：将稳定后的 `third_party/*-sdk-go`（6.1 万行）独立成外部 Go Module 依赖
- [ ] **Stage 5.3**：对照 8 项定性标准与 7 项定量指标完成终验，更新常绿域文档并归档两份日期提案
