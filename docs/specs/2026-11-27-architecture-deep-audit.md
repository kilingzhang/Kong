# Kong 架构与代码深度审查报告（2026-11-27）

- **Status**: Superseded by [architecture-harness.md](architecture-harness.md)
- **Date**: 2026-11-27
- **Scope**: 分层架构依赖隔离、Creation Mode 构建域检测、`kongdb` 连接池与并发关闭、`archlint` 扫描盲区、`L1/L2` 驱动迁出残余问题
- **Related Specs**: [architecture-harness.md](architecture-harness.md) · [mesh-and-store.md](mesh-and-store.md) · [scheduling-and-sessions.md](scheduling-and-sessions.md) · [creation-and-observability.md](creation-and-observability.md)

## 总览

在当前仓库 `go run ./script/archlint` 报告 0 违规且 Stage 1 隔离测试通过的前提下 `[已知，置信度：高]`，结合真实编译依赖图（`go list -deps`）、静态分析规则源码、数据库并发连接池与异步协程生命周期做深度取证，识别出 **3 项 `[P1]` 级架构与稳定性隐患** 和 **3 项 `[P2]` 级检查盲区与重构残留问题** `[推算，置信度：高]`。

| 编号 | 级别 | 问题主题 | 核心位置 | 核心影响 |
| :--- | :--- | :--- | :--- | :--- |
| `[P1]-1` | P1 | 客户端与 UI 仍直接依赖 `internal/kongd` 与 `internal/servercli` | [layers.go](../../internal/archlint/layers.go#L314-L350), [server_cli.go](../../server_cli.go#L5), [gateway_client.go](../../gateway_client.go#L14) | UI 二进制传递链接 `kongdb` 与全部 11 个 `L2` 驱动 |
| `[P1]-2` | P1 | Creation Mode `MatchesServerDomain` 静态前缀表遗漏 22 个真实服务端包 | [patchstack.go](../../internal/creation/patchstack.go#L52-L65), [gates_stages.go](../../internal/creation/gates_stages.go#L94-L96) | 改动底层协议/存储/领域包时漏编 `kong` 二进制 |
| `[P1]-3` | P1 | `kongdb` 连接池 `PRAGMA` 缺陷叠加标题协程未等待退出触发 `SQLITE_BUSY` | [db_sqlite.go](../../internal/kongdb/db_sqlite.go#L102-L135), [session_title.go](../../internal/agentsvc/session_title.go#L581-L593) | 服务重启或高并发写入时锁冲突失败 |
| `[P2]-4` | P2 | `archlint --gc-report` 漏扫非 `*_methods.go` 分发文件且被零调用导出方法遮蔽 | [gc_report.go](../../internal/archlint/gc_report.go#L81-L161) | 漏报 9 个零引用 RPC 与 24 个零调用 `*Client` 方法 |
| `[P2]-5` | P2 | `L1 -> L2` 驱动迁移遗留判空缺失、双份驱动副本与跨包重复实现 | [worktree_setup_controls.go](../../internal/agentsvc/worktree_setup_controls.go#L307-L337), [antigravity_driver_bridge.go](../../internal/agentsvc/antigravity_driver_bridge.go#L132-L522) | 裸 `Service` 分支生成失败路径、双轨维护成本与重复代码 |
| `[P2]-6` | P2 | `archlint` 跳过测试文件分层检查且未拦截循环内 `exec.Command` | [linter.go](../../internal/archlint/linter.go#L474-L478), [checks_decls.go](../../internal/archlint/checks_decls.go#L164-L234) | 同包测试越层与循环串行子进程逃逸检查 |

---

## `[P1]-1` 客户端与 UI 入口仍直接导入 `internal/kongd` 与 `internal/servercli`，服务端实现被完整链入客户端产物

### 代码位置

- 分层规则定义：[layers.go](../../internal/archlint/layers.go#L314-L350)
- 根包直接导入 CLI 入口：[server_cli.go](../../server_cli.go#L5)
- 根包与 `L3-Client` 直接导入 `kongd`：[gateway_client.go](../../gateway_client.go#L14-L54)、[client.go](../../internal/client/gateway/client.go#L11)、[fs.go](../../internal/client/previewfs/fs.go#L8)、[git.go](../../internal/client/previewfs/git.go#L12)

### 实测证据

1. 执行 `go list -deps . | grep '^kong/'` 实测，根包 `package main`（桌面 UI 与测试二进制）的传递依赖中包含以下按规则本不应出现在 UI 侧的服务端包 `[已知，置信度：高]`：
   - 服务端存储与守护进程：`kong/internal/kongd`、`kong/internal/kongdb`
   - CLI 与宿主适配器：`kong/internal/servercli`、`kong/internal/agentinspect`、`kong/internal/remotehostsvc`、`kong/internal/serverui`
   - 全部 11 个 `L2` 引擎与调度驱动子包：`internal/agentsvc/{acp,antigravity,claude,codex,ctrlmcp,pi,remote,worktree}` 及 `internal/agentsvc/sched/{goal,orchestrator,swarm}`
2. 根包 `*.go` 以及 `L3-Client` 下的 `internal/client/gateway`、`internal/client/previewfs` 直接 `import "kong/internal/kongd"`，而 [server_cli.go](../../server_cli.go#L5) 直接 `import "kong/internal/servercli"`。

### 根因分析

1. [layers.go](../../internal/archlint/layers.go#L314) 的 `validateClientEdge` 显式放行了 `dstPkg == "internal/kongd"`，`validateEntryEdge`（第 337–350 行）只拦截了 UI 对 `kongdb`、`layerDriver`、`agentinspect`、`remotehostsvc`、`serverui` 的**直接导入**，未拦截对 `internal/kongd` 和 `isCLI`（`internal/servercli`）的导入 `[已知，置信度：高]`。
2. 网关协议数据结构（如 `MeshProfile`、`NodeConfig`、`HostRecord`、`PairedClientSummary` 等）与控制面客户端实现（`internal/kongd/client*.go`）仍写在 `internal/kongd` 包内。由于 Go 以包为单位编译链接，客户端仅引用 DTO 类型或 `*kongd.Client` 就会将整个 `kongd` 服务端初始化路径、SQLite 驱动与 11 个 `L2` 引擎实现一并编入桌面 UI，这也是 [test.sh](../../script/test.sh) 至今需要传入 `-gcflags="kong=-N -l -c=1"` 以降低链接器内存占用的直接原因 `[推断，置信度：高]`。

### 整改方向

1. 将纯粹线上传输结构体从 `internal/kongd/types.go` 及 `*_types.go` 移至 `L0` 协议包（[constants.go](../../internal/kongproto/constants.go) 所在的 `internal/kongproto` 或独立无依赖协议类型包），将 `internal/kongd/client*.go` 迁入 `L3-Client` 的 `internal/client/gateway`。
2. 确认桌面端不再直接承载服务端 CLI 逻辑，命令行统一经由 `./cmd/kong`（`Contents/Helpers/kong`）执行，移除 [server_cli.go](../../server_cli.go)。
3. 收紧 [layers.go](../../internal/archlint/layers.go#L314-L350)：移除 `validateClientEdge` 对 `internal/kongd` 的放行，禁止 UI 入口直接导入 `internal/kongd` 与 `isCLI` 包，并用 `go list -deps .` 校验根包闭合依赖不再包含 `internal/kongdb`、`internal/servercli` 及任何 `L2` 驱动。

---

## `[P1]-2` Creation Mode 的 `MatchesServerDomain` 静态前缀表遗漏 22 个真实服务端依赖包

### 代码位置

- 静态前缀表：[patchstack.go](../../internal/creation/patchstack.go#L52-L65)
- 改动域判定调用点：[gates_stages.go](../../internal/creation/gates_stages.go#L94-L96)
- 服务端构建判断分支：[gates_stages.go](../../internal/creation/gates_stages.go#L385-L429)
- 对照脚本（动态依赖闭包）：[build-creation-bundle.sh](../../script/build-creation-bundle.sh#L203-L214)

### 实测证据

[build-creation-bundle.sh](../../script/build-creation-bundle.sh#L203-L214) 使用 `GOWORK=off go list -deps -f '{{.Dir}}' ./cmd/kong` 动态收集服务端全部输入文件来计算 `KongServerDomainSHA256`。但在创意工坊（Creation Mode）内部，`MatchesServerDomain` 仍手写匹配 10 个目录前缀 + `go.mod`/`go.sum` `[已知，置信度：高]`。

实测 `GOWORK=off go list -deps ./cmd/kong | grep '^kong/'` 共列出 **43 个**仓内 Go 包，其中仅 21 个落入现有前缀表，其余 **22 个真实参与编出 `./cmd/kong` 二进制的仓内包在 `MatchesServerDomain` 中全部返回 `false`** `[推算，置信度：高]`：

- **`L0` 公共层（20 个）**：`locales`、`internal/kongproto`、`internal/kongdb`、`internal/archlint`、`internal/applecloud`、`internal/binmgr`、`internal/citation`、`internal/customizations`、`internal/fdlimit`、`internal/irohp2p`、`internal/promptref`、`internal/redact`、`internal/resourcediag`、`internal/translate`，以及 `internal/transport/{p2p,relay,sshagent,sshaskpass,sshconfig,sshtunnel}`
- **`L1` 领域层（2 个）**：`internal/devicesvc`、`internal/usagesvc`

### 触发条件与风险

当开发者在创意工坊修改上述任一包（例如修改 [kongproto](../../internal/kongproto/constants.go) 错误码、`internal/kongdb` Schema 迁移、`internal/devicesvc` 或 `internal/transport/*` 网络逻辑）并运行 Gate 2 构建验证时，[gates_stages.go](../../internal/creation/gates_stages.go#L94-L96) 判定 `serverChanged == false`，导致 `runGate2BuildArtifacts`（第 385 行）仅重编前端 `libKongCore.dylib` 而跳过编译 `./cmd/kong` `[已知，置信度：高]`。这会造成新前端动态库挂在旧服务端二进制上运行，引发协议字段不匹配或校验失败，直到外部手动完整重装 `/Applications/Kong.app` 才暴露 `[推断，置信度：高]`。

### 整改方向

1. 在 `MatchesServerDomain` 中改为基于分层映射表判定：除客户端独占包（根包 `.`、`internal/client/*`、`internal/clientcache`、`L0` `uiOnly` 组件包、docs/tests）外，凡参与服务端二进制构成的目录改动均返回 `true`。
2. 在 [patchstack_test.go](../../internal/creation/patchstack_test.go) 新增自动化防漂移测试：遍历 `go list -deps ./cmd/kong` 全部仓内包，逐一断言 `MatchesServerDomain("<pkg>/sample.go") == true`，同时保留根包 UI 文件断言 `false` 的负向用例。

---

## `[P1]-3` `kongdb` 连接池 PRAGMA 顺序与多连接配置缺陷叠加 `Service.Close()` 协程未同步等待，导致重启 `SQLITE_BUSY` 竞态

### 代码位置

- 数据库建连与 PRAGMA 初始化：[db_sqlite.go](../../internal/kongdb/db_sqlite.go#L102-L135)
- 连接池关闭：[db_sqlite.go](../../internal/kongdb/db_sqlite.go#L181-L200)
- 写事务实现：[db_sqlite.go](../../internal/kongdb/db_sqlite.go#L223-L234)
- 后台标题生成与取消：[session_title.go](../../internal/agentsvc/session_title.go#L339-L404)、[session_title.go](../../internal/agentsvc/session_title.go#L581-L593)
- 服务关闭编排：[service_turn_hydrate.go](../../internal/agentsvc/service_turn_hydrate.go#L747-L811)

### 复现证据

本轮执行 `./script/test.sh ./internal/agentsvc` 时，[local_history_test.go](../../internal/agentsvc/local_history_test.go#L232-L240)（`TestUnifiedProviderHistoryPersistsMediaAndAdaptsCrossCuttingFeatures/claude` 子用例）在刚执行完 `svc.Close()` 后紧接着调用 `New(Options{StateDir: stateDir})` 重启服务时发生真实失败 `[已知，置信度：高]`：

```text
local_history_test.go:239: New restarted: kongdb: apply PRAGMA journal_mode = WAL;: database is locked (5) (SQLITE_BUSY)
```

### 三重叠加根因

1. **后台标题写入协程未排空即关闭服务**：Claude 回合完成后，`maybeGenerateClaudeSessionTitle` 启动后台 goroutine 执行标题采样并更新 `kong.db`（`finishSessionTitleSample`）。但 `Service.Close()` 在第 758 行调用 `cancelAllSessionTitleSamples()` 后，[session_title.go](../../internal/agentsvc/session_title.go#L589-L592) 直接在主线程调用 `entry.finish()` 关闭 `entry.done` 通道，**完全没有等待后台标题 goroutine 退出**，导致后台任务仍可能在 `svc.Close()` 返回后继续访问 store 或持有事务 `[已知，置信度：高]`。
2. **引用归零释放竞态**：`db.Close()`（第 187–198 行）先在 `sharedPoolMu` 锁内将路径从 `sharedByPath` 删除，再解锁调用 `core.sqlDB.Close()`。依据 Go `database/sql` 语义，若有未归还连接正在事务中，`sqlDB.Close()` 只关闭空闲连接并在活跃连接归还时延迟关闭；与此同时，紧随其后打开同一 `StateDir` 的新实例因 `sharedByPath` 已空而重新 `sql.Open`，与旧实例残余活跃连接争抢文件锁 `[已知，置信度：高]`。
3. **连接池 `PRAGMA` 执行时机与连接隔离缺陷**：
   - `initConnectionPragmasAndSchema`（第 125–135 行）将 `"PRAGMA journal_mode = WAL;"` 排在 `"PRAGMA busy_timeout = 5000;"` **之前**执行，遇并发锁时等待超时为 `0ms`，直接抛出 `SQLITE_BUSY`。
   - 连接池设置了 `sqlDB.SetMaxOpenConns(4)`（第 106 行），而通过 `sqlDB.Exec("PRAGMA ...")` 下发的配置在 SQLite 中仅对当前拿到的那 1 条物理连接有效；`withWriteTx` 第 223 行的 `db.core.sqlDB.Exec("PRAGMA busy_timeout = 5000; PRAGMA foreign_keys = ON;")` 与第 226 行的 `db.core.sqlDB.Begin()` 甚至可能被池分配到两条不同连接上，使新事务连接缺少 `busy_timeout` 与外键检查 `[已知，置信度：高]`。

### 整改方向

1. 在 `db_sqlite.go` 构造 `modernc.org/sqlite` DSN 时，通过 `_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)` 让连接池内**每条新建物理连接**在建连时自动应用相同配置；并将初始化语句列表中的 `PRAGMA busy_timeout = 5000;` 移到最前，移除 `withWriteTx` 内对 `sqlDB.Exec` 的无效跨连接 `PRAGMA` 调用（或仅在独立事务连接对象 `*sql.Conn` 上执行）。
2. 修复 `inFlightTitleSample` 同步协议：仅允许后台标题 goroutine 在 `defer entry.finish()` 时关闭 `done` 通道；`cancelAllSessionTitleSamples` 调用 `entry.cancel()` 后阻塞等待 `<-entry.done`（可加有界上下文检查），确保所有标题后台写库完成后再继续关闭 `s.store` 与 `s.db`。

---

## `[P2]-4` `archlint --gc-report` 的无引用 RPC 扫描存在文件漏扫与零调用客户端包装遮蔽

### 代码位置

- 扫描逻辑：[gc_report.go](../../internal/archlint/gc_report.go#L81-L161)
- 跨包导出符号排除策略：[checks_decls.go](../../internal/archlint/checks_decls.go#L347-L404)

### 实测证据

1. **后缀过滤规则遗漏 4 个关键服务端分发文件（含 5 个无外部引用 RPC）**：
   [gc_report.go](../../internal/archlint/gc_report.go#L92-L110) 硬编码只解析 `*_methods.go` 中的 `switch method` 分支，跳过了以下同样包含 `switch method` 分发逻辑的服务端文件，且反而将这些分发文件内部的 `"..."` 常量纳入了 `externalStrings` `[已知，置信度：高]`：
   - [agent_methods_turn.go](../../internal/kongd/agent_methods_turn.go)（29 个 RPC case）
   - [agent_methods_sched.go](../../internal/kongd/agent_methods_sched.go)（16 个 RPC case）
   - [creation_methods_dispatch.go](../../internal/kongd/creation_methods_dispatch.go)（13 个 RPC case）
   - [translate_plugin_rpc.go](../../internal/kongd/translate_plugin_rpc.go)（2 个插件子动作 case：`to_english`、`analyze_chinese`）
   全仓非测试生产代码扫描证实，上述漏扫文件中共有 **5 个 RPC 在 `internal/kongd` 之外与 `kongd.Client` 均无任何字面量引用** `[推算，置信度：高]`：
   - `agent.profile.delete`（`internal/kongd/agent_methods_turn.go:639`）
   - `agent.goal.set`（`internal/kongd/agent_methods_sched.go:19`）
   - `agent.goal.status`（`internal/kongd/agent_methods_sched.go:168`）
   - `agent.orchestrator.status`（`internal/kongd/agent_methods_sched.go:268`）
   - `agent.swarm.status`（`internal/kongd/agent_methods_sched.go:471`）

2. **零调用 `kongd.Client` 导出方法遮蔽服务端死 RPC（实测 24 个零调用方法、遮蔽 4 个 RPC）**：
   `gc_report.go` 将 `internal/kongd/client*.go` 中的 RPC 字符串计入 `externalStrings`，但 `ARCH-DEAD` 不检查非 `main` 包的导出方法。实测全仓非测试 Go 文件对 `*kongd.Client` 导出方法的引用，发现 `internal/kongd/client*.go` 共有 **24 个全仓生产代码零调用的导出方法** `[推算，置信度：高]`：
   - 连接/协议查询：`Client.LastActivityAt`（`client.go:554`）、`Client.SimulateAbnormalDrop`（`client_dial.go:619`）、`Client.NegotiatedRevision`（`client_dial.go:629`）
   - 文件/Git 封装：`Client.FSGitDiff`、`Client.FSGitSummary`、`Client.FSGitBranches`、`Client.FSGitCheckout`、`Client.FSGitAction`、`Client.FSGitPullRequests`、`Client.DownloadImagePreview`、`Client.DownloadFileStream`、`Client.QueryResumableUploadOffset`、`Client.UploadFileResumable`、`Client.UploadAttachmentFile`（均位于 `client_fs.go`）
   - LiveActivity/配对/SSH/终端：`Client.RegisterLiveActivity`、`Client.UnregisterLiveActivity`、`Client.LiveActivityStatus`（`client_liveactivity.go`）；`Client.ListPairedClients`、`Client.MintPairedClient`（`client_management.go`）；`Client.ListSSHAgents`、`Client.DiscoverSSHConfigHosts`、`Client.SetSSHTermGuard`（`client_ssh.go`）；`Client.SSHTunnelMode`（`client_ssh_transport_desktop.go:81`）；`Client.DialTerminalStream`（`client_terminal.go:17`）

   其中以下 **4 个在 `internal/kongd` 之外零生产引用的 RPC 正好被上述零调用 `Client` 包装方法遮蔽**，导致 `--gc-report` 未能检出 `[推算，置信度：高]`：
   - `liveactivity.status`（仅被 [client_liveactivity.go](../../internal/kongd/client_liveactivity.go#L21) 的 `Client.LiveActivityStatus` 引用）
   - `pairing.list`（仅被 [client_management.go](../../internal/kongd/client_management.go#L70) 的 `Client.ListPairedClients` 引用）
   - `pairing.mint`（仅被 [client_management.go](../../internal/kongd/client_management.go#L87) 的 `Client.MintPairedClient` 引用）
   - `ssh.config.set_term_guard`（仅被 [client_ssh.go](../../internal/kongd/client_ssh.go#L46) 的 `Client.SetSSHTermGuard` 引用）

### 整改方向

1. 移除 `strings.HasSuffix(pf.baseName, "_methods.go")` 文件名硬编码限制，改为扫描 `internal/kongd` 下除 `client*.go` 之外所有非测试文件里的 RPC 分发开关（例如 `switch method`、`switch req.Method` 及相关常量映射）。
2. 在 `--gc-report` 中先统计 `internal/kongd` 包外生产代码实际调用了哪些导出符号/方法，再从活跃外部入口可达的客户端方法收集 RPC 引用，同步输出全仓零生产引用的跨包导出方法候选项（并在 `L3-Client` 外迁后统一纳入治理）。

---

## `[P2]-5` `L1 -> L2` 驱动迁移残余：无驱动判空缺失、`L1/L2` 双套驱动与跨包重复工具

### 代码位置

- 缺少 `DriverForEngine` 校验：[worktree_setup_controls.go](../../internal/agentsvc/worktree_setup_controls.go#L307-L337)、[claude_runtime_instances.go](../../internal/agentsvc/claude_runtime_instances.go#L347-L389)
- `L1` 与 `L2` 驱动副本重复：[antigravity_driver_bridge.go](../../internal/agentsvc/antigravity_driver_bridge.go#L132-L522) vs [session.go](../../internal/agentsvc/antigravity/session.go)；`internal/agentsvc/codex_driver_bridge.go`（已在 Phase 4B 移除）
- `hidewin` 双包重复：[hidewin_windows.go](../../internal/client/hostsys/hidewin_windows.go) vs [hidewin_windows.go](../../internal/kongd/hidewin_windows.go)

### 具体表现与风险

1. **裸 `Service` 未校验 `DriverForEngine` 能力直接构造失败闭包**：
   `resolveWorktreeBranchGenerator`（[worktree_setup_controls.go](../../internal/agentsvc/worktree_setup_controls.go#L307-L337)）仅通过 `s.ClaudeStatus` 判断 `claude` 已安装且已登录，未检查 `s.DriverForEngine(EngineClaude)` 是否注册并实现 `TextGeneratorProvider`。当 `Service` 独立运行且未挂载 `L2` `claude.NewDriver` 时，该函数仍返回一个非空闭包，调用后才在 [claude_runtime_instances.go](../../internal/agentsvc/claude_runtime_instances.go#L423-L433) 报错，无法触发上层本应走到的 `nil` 启发式命名回退路径 `[已知，置信度：高]`。同样，[claude_runtime_instances.go](../../internal/agentsvc/claude_runtime_instances.go#L347-L389) 中的 `GenerateClaudeSessionTitle` 在调用 `GenerateClaudeText` 前先调用 `ResolveClaudeBinaryPath` 扫描外部环境，若前置检查驱动是否实现 `TextGeneratorProvider`，还可避免无驱动单测误触宿主 `PATH` 中的 `claude` 可执行文件 `[推断，置信度：高]`。
2. **`L1/L2` 双份驱动实现长期并存风险**：
   为兼容 `internal/agentsvc` 内部大量直接调用 `agentsvc.New(...)` 的单元测试，目前 [antigravity_driver_bridge.go](../../internal/agentsvc/antigravity_driver_bridge.go#L132-L522) 内仍维护一套完整的 `builtinAntigravityDriver` + `builtinAntigravitySession`（约 390 行），与 `L2` [session.go](../../internal/agentsvc/antigravity/session.go) 形成对称副本（`builtinCodexDriver` 同理），而 `internal/agentsvc` 顶层至今保留 64 个引擎前缀文件（45,222 行）`[已知，置信度：高]`。后续只改 `L2` 而漏改 `builtin*Driver` 时，生产行为与 `agentsvc` 单测行为会发生隐性分裂 `[推断，置信度：高]`。
3. **`hidewin` 工具函数跨包重复**：
   `hidewin_{other,windows}.go` 在迁入 `internal/client/hostsys` 后，[internal/kongd/hidewin_windows.go](../../internal/kongd/hidewin_windows.go)（及其 `_other.go`）仍保留了一模一样的 Windows 隐藏窗口实现，未抽至 `L0` 公共包共享 `[已知，置信度：高]`。

### 整改方向

1. 在 `resolveWorktreeBranchGenerator` 与 `GenerateClaudeSessionTitle` 入口增加 `drv, ok := s.DriverForEngine(EngineClaude)` 且实现 `TextGeneratorProvider` 的前置判定，未就绪时直接返回 `nil` 或 `ErrUnsupportedCapability` 走明确回退逻辑。
2. 逐步将依赖真实/半真实引擎协议的 `internal/agentsvc/*_test.go` 移至 `L2` 驱动包或独立 `package agentsvc_test` 中构造 `L2` 驱动测试，随后下线 `builtin*Driver` 与顶层引擎私有运行时实现。
3. 将 Windows 无弹窗子进程标志工具抽到 `L0` 公共基础包，令 `internal/kongd` 与 `internal/client/hostsys` 共同引用。

---

## `[P2]-6` `archlint` 对测试文件与循环内串行子进程存在检查盲区

### 代码位置

- 测试文件跳过点：[linter.go](../../internal/archlint/linter.go#L474-L478)
- 运行时子进程检查：[checks_decls.go](../../internal/archlint/checks_decls.go#L164-L234)
- 存量热点雷达：[gc_report.go](../../internal/archlint/gc_report.go#L17-L22)

### 具体表现与风险

1. **同包测试文件绕过分层与权限检查**：
   [linter.go](../../internal/archlint/linter.go#L474-L478) 在 `if pf.isTest { return }` 处提前返回，仅对测试文件运行 `ARCH-NAMING` 文件名检查，完全跳过 `checkFileLayering`、`ARCH-SUBPROC`、`ARCH-TCC` 与 `ARCH-GLOBAL-MAP` `[已知，置信度：高]`。对于同包测试（`package foo`，而非外部黑盒测试 `package foo_test`），Go 编译器将测试文件的 `import` 纳入包测试编译闭包；若同包测试直接导入禁止层级或直接调用 `os/exec("ps")`、`AXIsProcessTrusted`，`archlint` 不会产生任何告警 `[推断，置信度：高]`。
2. **`ARCH-SUBPROC` 未检测循环内串行 `exec.Command`**：
   [checks_decls.go](../../internal/archlint/checks_decls.go#L169-L182) 目前只拦截调用名为 `"ps"` 或 `"/bin/ps"` 的 `exec.Command`，未检查 `for` / `range` 循环体内调用 `exec.Command` / `exec.CommandContext`（例如在目录或进程循环中串行拉起 `git`、`pgrep`、`lsof`）的情况，无法在静态阶段拦截违反项目并发与低资源占用约束的新增代码 `[已知，置信度：高]`。
3. **存量近上限文件与结构体仍需持续消化**：
   `archlint --gc-report` 实测全仓仍存在 **63 个** `850–966` 行的近上限文件、**141 个** `150–179` 行的近上限函数与 **133 个**近上限结构体 `[已知，置信度：高]`。目前 `--gc-report` 依赖人工或调度器手动触发，尚未与周期巡检绑定成固定输出。

### 整改方向

1. 在 `linter.go` 区分外部测试包（`strings.HasSuffix(pf.astFile.Name.Name, "_test")`）与同包测试：同包测试保留 `checkFileLayering` 约束，并统一对所有 `*_test.go` 启用关键运行时规范告警（测试辅助特例通过 `//archlint:allow` 显式标注原因）。
2. 在 `checks_decls.go` 增加 AST 遍历的循环嵌套深度状态：在非测试代码中发现 `for` / `range` 语句块内直接调用 `exec.Command*` 时输出 `[ARCH-SUBPROC]` 诊断，提示改为单次批量采样或缓存（合理批处理外循环或重试验场景可通过 `//archlint:allow ARCH-SUBPROC <原因>` 说明）。
3. 使用 `/schedule` 建立周期性 `--gc-report` 与 `--prune-dead --skip-dirty` 清理任务，持续消化存量近上限文件、超长函数与大结构体。

---

## 建议推进顺序

1. **第一批（构建正确性与并发稳定性，建议优先修复）** `[推断，置信度：高]`：
   - 修复 **`[P1]-3`**：在 `kongdb` 连接字符串补齐统一 `PRAGMA` 并修正标题采样后台协程关闭同步，消除重启 `SQLITE_BUSY` 竞态。
   - 修复 **`[P1]-2`**：同步 `MatchesServerDomain` 与 `./cmd/kong` 真实依赖包集合，补齐防漂移单元测试。
2. **第二批（检测精度提升与局部消债）**：
   - 修复 **`[P2]-4`**：扩展 `gc_report.go` 对 `*_methods_turn.go` / `*_sched.go` / `*_dispatch.go` 及零调用 `kongd.Client` 导出方法的识别，并评估退场确认出的 `9` 个无外部引用 RPC 与 `24` 个未用客户端包装方法。
   - 修复 **`[P2]-5`** 局部缺陷与 **`[P2]-6`**：补齐 `resolveWorktreeBranchGenerator` 驱动能力判空、共享 `hidewin` 至 `L0`，并补充 `archlint` 同包测试分层与循环子进程规则。
3. **第三批（客户端与服务端物理脱钩）**：
   - 推进 **`[P1]-1`** 与 **`[P2]-5`** 深层拆解：将协议 DTO 从 `internal/kongd` 抽离至 `internal/kongproto`、将 `*Client` 迁至 `internal/client/gateway`，切断 UI 与 CLI 对 `internal/kongd` / `internal/servercli` 的双向耦合；同时将 `internal/agentsvc` 顶层 64 个引擎文件逐步移至 `L2` 子包。
