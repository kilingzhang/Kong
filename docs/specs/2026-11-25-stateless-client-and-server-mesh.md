# L3 工程架构规范：无状态纯渲染客户端与 Server 对等组网架构

- **状态**：已废弃（Status: Superseded by [mesh-and-store.md](mesh-and-store.md) — `mesh_profile.json`、`node_config.json` 与桌面端远程网关切换方案已被 SQLite 单库 `kong.db` 与统一网格架构替代）
- **复杂度**：`L3 High-Risk / Architectural`
- **日期**：2026-11-25
- **设计原则**：只保留最终目标形态，不保留双轨兼容层、旧版镜像协议或进程内直连分支；历史本地配置与草稿通过启动时一次性迁移处理完毕后立即清理。
- **关联规范**：[2026-11-17-multi-host-workbench-architecture.md](2026-11-17-multi-host-workbench-architecture.md) · [2026-11-18-multi-network-pairing-and-icloud-mesh.md](2026-11-18-multi-network-pairing-and-icloud-mesh.md) · [2026-11-19-p2p-direct-and-relay.md](2026-11-19-p2p-direct-and-relay.md) · [2026-11-23-extension-bundle-and-ryugi-plugin.md](2026-11-23-extension-bundle-and-ryugi-plugin.md) · [kong-remote-protocol.md](kong-remote-protocol.md)

---

## 1. 背景与要解决的架构问题

当前仓库虽然在进程上分出了客户端（`Kong.app` / iOS）和服务端（`Kong Server` / `kongd`），但演进过程中客户端承担了大量本应属于服务端的状态存储、插件执行与多机连接职责：

1. **配置主存储方向颠倒**：全量配置定义在客户端本地 `preferences.json`（[`preferences.go`](../../preferences.go)），混装了界面外观与引擎二进制路径、自动归档、配额统计等服务端业务配置；服务端 `device_preferences.json`（[`device_prefs_methods.go`](../../internal/kongd/device_prefs_methods.go)）只是客户端反向推送的不透明 JSON 镜像，编辑远端设备设置还需要在渲染期间临时替换客户端内存指针（[`settings_device_prefs_sync.go`](../../settings_device_prefs_sync.go)）。
2. **插件运行位置分裂**：外部扩展包（如 `ryugi`）运行在服务端的 [`ext_manager.go`](../../internal/kongd/ext_manager.go)，而内置翻译插件却运行在客户端进程内（[`chat_plugin_translation.go`](../../chat_plugin_translation.go)），API Key 存在客户端本机 Keychain，导致跨端行为不一致且客户端离线时后台回合无法执行翻译。
3. **客户端各自扇出组网导致桌面与移动端分叉**：目前由客户端的 [`server_hub.go`](../../server_hub.go) 和 [`applecloud_sync.go`](../../applecloud_sync.go) 直接向 N 台远端主机发起连接。由于 iOS 没有本地 `kongd`，被迫单独维护 [`server_runtime_mobile.go`](../../server_runtime_mobile.go) 与 [`client_host_store_mobile.go`](../../internal/kongd/client_host_store_mobile.go)，且移动端无法访问桌面主机通过 `ssh://` 连接的内网 Linux 开发机。
4. **网络上下文错位**：监听端口检测（[`thread_details_dialogs.go`](../../thread_details_dialogs.go) 中的 `lsof`）写在桌面客户端里，远端会话和移动端直接返回空；在远端设备 B 的会话中打开 `http://localhost:3000` 会错误访问客户端本机回环网络，而非设备 B 的网络。
5. **会话草稿、磁盘缓存与进程内直连残留**：输入框草稿（`composer_drafts.json`）、会话磁盘缓存（`session_cache/`）保存在客户端本地；桌面客户端还残留了直接导入并实例化引擎运行时的 [`agent_local_desktop.go`](../../agent_local_desktop.go)。

本方案将系统彻底重构为 **「全状态对等组网 Server + 单入口无状态纯渲染 Client」**，一次性迁移旧文件并删除全部遗留分支。

---

## 2. 最终目标架构

```mermaid
flowchart TB
    subgraph Clients["无状态纯渲染客户端（桌面 / iOS / iPadOS / CLI 同一架构）"]
        MacUI["macOS Kong.app<br/>默认挂靠本机 unix://server.sock"]
        MobileUI["iOS / iPadOS Kong<br/>BootstrapDialer 择优挂靠单台入口 Server"]
        WebView["内嵌 WKWebView 预览<br/>NodeWebBridge (127.0.0.1:随机端口)"]
    end

    subgraph Mesh["Kong Server 对等组网层（PeerHub：LAN TLS / Iroh P2P / Tailscale / Relay / SSH）"]
        NodeA["Kong Server A（如家里 Mac）<br/>MeshProfile 同步副本 + NodeConfig A<br/>iCloud 名片发布 + Magpie 本地翻译"]
        NodeB["Kong Server B（如公司 Mac）<br/>MeshProfile 同步副本 + NodeConfig B<br/>Agent / PTY / Ryugi / localhost:5173"]
        NodeC["Kong Server C（如内网 Linux 开发机）<br/>MeshProfile 同步副本 + NodeConfig C<br/>Agent / PTY / localhost:3000（无 iCloud）"]
    end

    MacUI -->|"单条控制与流连接"| NodeA
    MobileUI -->|"iCloud 名片发现 → 单条入口连接"| NodeA
    WebView -->|"多路复用字节流 (node_id=C, port=3000)"| NodeA

    NodeA <-->|"LAN / P2P / Tailscale"| NodeB
    NodeA <-->|"OpenSSH ControlMaster 隧道"| NodeC
    NodeB <-->|"P2P / Tailscale"| NodeC
```

### 2.1 核心架构约束

1. **客户端单入口无状态（Single-Gateway Stateless Client）**
   - 任何客户端（macOS、iOS、iPadOS）同一时刻**只维护 1 条到当前入口 Server（Ingress Gateway）的连接**（`GatewayConn`）。
   - macOS 客户端默认直连本机 `unix://<StateDir>/server.sock`（也支持切换挂靠到任意远端 Server）；iOS / iPadOS 客户端不运行本地 `kongd`，在组网拓扑中属于**边缘接入客户端（Edge Client）**：通过极薄的 `BootstrapDialer` 从 iCloud（`NSUbiquitousKeyValueStore` + iCloud Keychain）及本地已配对网关列表中读取候选入口，并发测速（250ms Happy Eyeballs）挑选最快可达的 1 台 Server 挂靠；当前入口断线时自动切换至下一台在线入口。
   - 客户端本地磁盘**只保存最小网关引导凭证**（`bootstrap_gateways.json` + Keychain 配对 Token）及操作系统原生窗口几何坐标，不保存任何业务配置、插件密钥、会话草稿或主机拓扑表。
   - **单连接承载全组网全局会话视图**：客户端只连 1 台入口 Server，但看到和操作的依然是**组网内全部机器的全部项目与全部 Session**——由入口 Server 的 `PeerHub` 汇总各节点的会话索引与状态事件，通过这一条连接推送给客户端（侧边栏全局混排或按机器筛选、桌面多栏同时并排打开不同机器的会话与终端均原样支持；若某台远端节点临时离线，入口 Server 仍保留其最近一次会话列表只读快照并标注离线状态）。
2. **服务端双层配置模型（`MeshProfile` + `NodeConfig`）**
   - **`MeshProfile`（`<ServerDir>/mesh_profile.json`，组网内各 Server 自动同步）**：只存放与机器环境无关的个人偏好——明暗模式、主题与自定义配色、玻璃/经典材质、紧凑度、动效等级、字体字号行高、界面缩放、内容宽度、快捷键、界面语言、通知开关、屏保时间、默认发送模式（排队/插话）、自动归档时长、用量展示偏好、远程桌面快捷输入栏，以及翻译插件的**阅读模式（双语/仅译文）、源语言、目标语言、词组学习开关与按引擎默认开关**。采用 `(revision, updated_at_ms, origin_host_id)` 在组网节点间自动同步，客户端无论挂靠哪台入口 Server 都获得一致的界面配置。
   - **`NodeConfig`（`<ServerDir>/node_config.json` + 节点本机机密存储，严格归单台 Server 所有，绝不跨机器同步覆盖）**：存放所有与本机硬件、路径、端口或本地服务绑定的配置——监听与组网设置（原 `ServerSettings`）、各引擎二进制路径与更新策略、账号实例、执行 Profile、项目目录与脚本、已安装扩展包（如 `ryugi`），以及**本机翻译后端服务参数（`enabled`、`base_url` 默认 `http://127.0.0.1:3425/v1`、`model`、`api_key`、`allow_mesh_borrow`）**。
3. **所有插件与会话草稿统一归属目标 Server**
   - 输入框草稿、待提交审批/问答草稿、临时模型参数覆盖统一存储在会话所属 Server 的 `agentsvc` 中，跨设备打开同一会话实时同步。
   - 翻译插件迁入服务端会话管道执行：发送前改写与助手流式译文均在会话所属 Server 生成并直接写入该会话的 `TurnItemOverlay`；若当前节点未配置本地翻译服务（例如纯 Linux 开发机 C），可通过组网内部 RPC `mesh.translate.invoke` 借用组网内开启了 `allow_mesh_borrow` 且服务就绪的节点（例如跑着本机 Magpie 的 Mac A）完成翻译，结果仍保存在节点 C 的会话记录中。
4. **网络上下文严格归属目标设备（`NodeWebBridge`）**
   - 在节点 C 的对话中打开 `http://localhost:3000`、检测工作区监听端口，或打开节点 C 上的 `ryugi` 审阅面板，全部访问**节点 C 本机的网络栈与进程**。
   - 客户端内嵌 `WKWebView` 仅在本地按需绑定随机回环端口 `127.0.0.1:0`（满足浏览器同源隔离与安全上下文），所有 HTTP 请求与 WebSocket 升级（含前端 HMR 热更新）通过 `Client ↔ 入口 Server A ↔ 目标 Server C` 的二进制流直接转发至节点 C 的 `127.0.0.1:<port>` 或 `/ext/*` Unix Socket。关闭预览面板后立即释放本地随机端口，空闲时保持 0 监听端口。
5. **跨跳安全与低资源占用约束**
   - 入口 Server A 向目标 Server B 转发客户端请求时，附带客户端原始鉴权身份摘要（`delegated_principal`）与防环路由头（`via_host_id`，最大跳数 2）。远端配对设备（`paired_bearer`）经由本机 Server 转发时，不能提权调用目标节点的仅限本机同 UID 接口（如 `server.stop`、Creation Mode 槽位写入）。
   - 严格保持 `AGENTS.md` 低开销要求：无活动预览与空闲状态下，0 后台轮询子进程、0 周期性 STUN 发包、0 无变更广播与重绘。

---

## 3. 正交 Intention Groups（实施与审阅分章）

### Group 1：`[Config, Drafts & One-Time Migration]` 服务端双层配置模型、草稿入库与一次性历史迁移

- **范围**
  - 在 `internal/kongd` 新增 `mesh_profile.go` 与 `node_config.go`，正式定义类型化的 `MeshProfile` 与 `NodeConfig`（吸收原 `ServerSettings`），提供 RPC：
    - `config.mesh.get` / `config.mesh.set`（更新后广播 `mesh_profile_changed`）
    - `config.node.get` / `config.node.set`（支持目标 `node_id`，广播 `node_config_changed`）
  - 在 `internal/agentsvc` 新增会话级与项目新建页草稿存储（`draft.get` / `draft.put` / `draft.delete`，防抖原子落盘至 `<StateDir>/drafts.json` 并通过会话事件增量推送），同时在服务端保存工作区分屏布局快照（`workspace.layout.get` / `workspace.layout.put`）。
  - 扩展 `server.bootstrap` 返回当前生效的 `MeshProfile`、入口本机 `NodeConfig`（脱敏）、工作区布局与草稿摘要。
  - 新增 `internal/kongd/migrate_v2.go`：在服务端首次启动且不存在 `<ServerDir>/schema_v2.migrated` 时执行**一次性迁移**：
    1. 读取旧版客户端 `<UserConfigDir>/Kong/preferences.json`（若不存在则读 `<ServerDir>/device_preferences.json`）及 `<ServerDir>/settings.json`，按字段归属拆分写入 `mesh_profile.json` 与 `node_config.json`，并将客户端 Keychain `app.kong.plugin.translation` 中的翻译密钥迁入服务端机密存储；
    2. 读取旧版 `<UserConfigDir>/Kong/composer_drafts.json` 导入 `agentsvc` 草稿库；
    3. 写入 `schema_v2.migrated` 标记，删除旧版 `preferences.json`、`device_preferences.json`、`settings.json`、`composer_drafts.json` 与 `session_cache/`。
  - 删除 `internal/kongd/device_prefs_methods.go`、`device_prefs_types.go` 及对应旧测试。
- **可验证不变量（Invariant）**
  - 旧版配置文件存在时，首次启动自动无损拆分出 `mesh_profile.json`、`node_config.json` 与服务端草稿，并清理旧文件；重复启动不再触发迁移。
  - 翻译 `BaseURL`、`Model`、`APIKey` 与各引擎二进制路径仅出现在 `NodeConfig` 中，`MeshProfile` 中不包含任何本机路径、端口地址或密钥字段。

---

### Group 2：`[Server Mesh & Cross-Node Routing]` 服务端 `PeerHub` 对等组网、iCloud 服务端集成与跨节点路由

- **范围**
  - 新增 `internal/kongd/peerhub`：将原客户端的多路径并发拨号（LAN TLS → 静态 QUIC / Iroh P2P → Tailscale → 自建 Relay → OpenSSH `ControlMaster`）以及 `internal/applecloud` 的节点名片发布、iCloud 凭证交换与网络变化监听迁入 `kongd`（复用 `Kong Server.app` 已内嵌的 `libApplecloud.dylib` 与 `libIrohp2p.dylib`）。
  - 在 `kong.control.v1` 请求包头及 `internal/kongnet/session` 流包头加入可选 `node_id`：
    - `node_id == ""` 或等于当前 Server 的 `host_id` 时本地执行；
    - 指向组网内其他 `node_id` 时，由入口 Server 通过 `PeerHub` 转发至目标节点，并将目标节点的事件流标注 `node_id` 后复用同一条客户端控制连接下发。
  - 实现 `MeshProfile` 对等同步：节点握手与 `config.mesh.set` 时携带 `(revision, updated_at_ms, origin_host_id)` 同步更新组网内在线节点，自定义主题按 ID 合并（带删除墓碑）。
  - 实现跨跳安全校验：转发请求注入 `delegated_principal` 与 `via_host_id`（拒绝 `hop > 2` 或环路请求）；目标节点按 `delegated_principal` 校验权限矩阵，禁止跨跳调用仅限本机同 UID 的管理动作。
  - 聚合全组网全局会话视图：`mesh.nodes.list` 与 `server.bootstrap` 向客户端一次性返回组网内全部可达节点（含仅入口节点配置了 `ssh://` 的 Linux 主机）的在线状态、路由延迟，以及**全组网合并后的项目与 Session 索引列表**；远端节点的会话新增、状态跃迁（运行中/待审批/已完成）与未读变化由入口节点实时转发为带 `node_id` 的增量索引事件；节点离线时在入口节点缓存最近一次索引摘要供客户端只读展示。
  - **清理协议历史转换包袱**：将 `MinAPIRevision` 提升至新版 `CurrentAPIRevision`，删除 [`internal/kongd/compat.go`](../../internal/kongd/compat.go) 中的旧版降级翻译规则、`codex.*` 历史别名与 `bootstrap_legacy_test.go`，控制面只维护一套最新协议。
- **可验证不变量（Invariant）**
  - 客户端仅建立到节点 A 的 1 条连接，即可在三节点测试拓扑（`Client → A ↔ B`，以及 `A --ssh--> C`）中完整创建并操作 B、C 上的会话、终端与文件读写。
  - 在节点 A 修改 `MeshProfile` 后，节点 B 在 1 秒内收到同步并更新版本号；修改节点 A 的 `NodeConfig` 不会改动节点 B 的 `NodeConfig`。
  - 持 `paired_bearer` 凭证的客户端经由节点 A 向节点 B 调用 `server.stop` 或可写 `creation.*` 接口时，100% 返回 `403 refused`。

---

### Group 3：`[Server-Hosted Translation Plugin]` 翻译插件迁入服务端会话管道与组网能力借用

- **范围**
  - 新增 `internal/kongd/translateplugin` 并在 `agentsvc` 回合生命周期中挂载服务端翻译管道：
    - **输入阶段（`turn.start` / `enqueue` / `steer`）**：根据会话覆盖 → 引擎覆盖 → `MeshProfile` 默认开关及当前节点启用状态，在服务端将用户源语言输入翻译为目标语言后交由底层引擎执行，自动附加双语上下文提示，并在创建用户消息项时同步落盘 `TurnItemOverlay`。
    - **输出阶段（助手回复流与回合结束）**：在服务端后台执行流式/增量双语翻译与重点词组解析，持久化至 `TurnItemOverlay` 并广播 `session_overlay_updated`，无需客户端保持在线。
  - 实现**本机优先 + 组网借用**：
    - 节点在 `NodeConfig.Translation` 中独立维护本机服务参数（默认 `http://127.0.0.1:3425/v1`）并向 `PeerHub` 通告本节点翻译服务就绪状态（`translate_ready`）；
    - 当会话所在节点 B 开启翻译但本机未配置或本机翻译网关不可达时，自动通过 `PeerHub` 调用组网内任一 `translate_ready && allow_mesh_borrow` 节点（如运行本地 Magpie 的主力 Mac A）的内部方法 `mesh.translate.invoke`；若组网内无可用翻译节点，直接按原文执行并通过非阻塞状态提示告知用户。
  - 新增服务端翻译检测与模型列表 RPC：`plugin.translation.models`、`plugin.translation.test`（均支持指定 `node_id`）。
- **可验证不变量（Invariant）**
  - 客户端在回合进行中断开连接，服务端仍在后台完成助手回复的翻译 Overlay 落盘；客户端重连后直接渲染完整双语结果。
  - 节点 B 未运行本地翻译网关、节点 A 运行本地模拟网关时，节点 B 上的会话可借用节点 A 完成输入改写与回复翻译，且节点 B 的 `NodeConfig` 不会被写入节点 A 的地址。

---

### Group 4：`[Target-Node Network Bridge]` 目标节点端口发现与统一远程网页桥接（`NodeWebBridge`）

- **范围**
  - 在 `internal/kongd` 新增工作区监听端口按需探测接口 `workspace.ports.list`（macOS 使用单次批处理 `lsof`，Linux 直接解析 `/proc/net/tcp` 与 `/proc/<pid>/cwd`，Windows/其他平台安全返回空；仅在面板打开时按需调用，0 后台定时器）。
  - 在 `internal/kongd` 新增受控回环流转发处理器 `stream:node.loopback`：
    - 仅允许连接目标 Server 本机的 `127.0.0.1:<port>` / `[::1]:<port>`（拒绝 `0.0.0.0` 外网地址、非回环网卡 IP 与 `kongd` 自身控制端口，防止 SSRF 与控制面越权）以及 `/ext/<pluginID>/*` 扩展视图 Socket。
  - **将客户端 4 套回环代理统一合并为 1 个 `NodeWebBridge`（`internal/nodebridge`）**：
    - 在现有 [`internal/extbridge`](../../ext_view_bridge.go) 基础上统一吸收 [`device_view_bridge.go`](../../device_view_bridge.go)（模拟器视频/HID 桥接）、[`remote_media_proxy.go`](../../remote_media_proxy.go)（音视频 Range 流代理）以及新增的目标节点 `localhost:<port>` 网页桥接，删除后两个文件的重复 `http.Server` / 票据续期 / WebSocket 劫持代码；
    - 无论桌面端还是移动端，打开目标节点 B 的 `http://localhost:<port>`、`ryugi` 面板、模拟器画面或媒体流时，统一由 `NodeWebBridge` 在客户端按需分配 Origin 隔离的随机回环端口 `127.0.0.1:0`，将 HTTP 请求与 WebSocket 连接（含 Vite/Next HMR 热更新）封装为目标 `node_id = B` 的多路复用流，经当前入口 Server A 转发至节点 B 执行。
  - 删除客户端 [`thread_details_dialogs.go`](../../thread_details_dialogs.go) 中的本地 `discoverListeningWorkspacePorts` 实现，统一改为按会话所属 `node_id` 调用 `workspace.ports.list`。
- **可验证不变量（Invariant）**
  - 客户端挂靠节点 A 时，打开节点 B 会话中的 `localhost:<port>` 预览，WebView 加载的 HTTP 资源与 WebSocket 双向消息 100% 落在节点 B 的对应端口上，不访问客户端本机或节点 A 的同名端口。
  - 请求转发非回环目标地址或 `kongd` 控制面路径（`/api/control`）时，服务端 100% 拒绝并返回 `403`。
  - 关闭预览面板后，客户端本地临时监听端口立即关闭，保持 0 残留监听端口。

---

### Group 5：`[Stateless Client & Legacy Purge]` 单连接无状态客户端、`BootstrapDialer` 与遗留代码彻底清理

- **范围**
  - 新增客户端单入口连接层 `gateway_client.go` 与边缘引导器 `bootstrap_dialer.go`：
    - macOS 桌面端默认连接本机 `unix://<StateDir>/server.sock`（自动拉起或连接本地 `kongd`），同时支持在设备菜单中将入口临时切换至其他已配对 Server；
    - iOS / iPadOS 客户端启动时执行一次性旧版移动端 `hosts.json` 凭证提取（写入 `bootstrap_gateways.json` + Keychain 后删除旧文件），随后通过 `BootstrapDialer` 合并 iCloud 网关名片与已配对网关，按 Happy Eyeballs 竞速连接最快可达的 1 台入口 Server，并在断线或网络切换时自动重选入口；
    - 所有前端模块（会话、分屏、终端、文件树、Git Diff、用量、定时任务、扩展面板、`NodeWebBridge`）统一通过这唯一的 `GatewayConn` 按 `(node_id, entity_id)` 收发请求与事件。
  - **彻底删除客户端遗留状态、双套路径与进程内服务端（零历史包袱）**：
    - **清除全部 3 套客户端进程内服务回退**：删除 `agent_local_{desktop,mobile,service}.go`、[`terminal_desktop.go`](../../terminal_desktop.go) 中的 `ensureLocalTerminalService()`，以及 [`usage_client.go`](../../usage_client.go) 中的 `usageState.localSvc`；将纯传输结构体抽离至轻量无运行时依赖的 `internal/kongapi`，客户端根包不再实例化 `agentsvc` / `termsvc` / `usagesvc` 服务；
    - **清除客户端本地直读磁盘与本地 `git` 双路径**：删除 [`file_preview_fs.go`](../../file_preview_fs.go) 中的 `localPreviewFS`、删除 `file_preview_git_{desktop,mobile}.go` 和 `file_preview_video_{desktop,mobile}.go`，移除 `explorer.go`、`file_preview.go` 中的 `shouldUseRemoteFS` 分支——所有文件树、文件预览、Git Diff 与音视频全部通过 `GatewayClient` 走目标节点的 `fs.*` / `git.*`（连本机走 Unix Socket 延迟亚毫秒级），客户端实现 0 业务磁盘读写、0 `git`/`lsof` 子进程；
    - **消除 `localServerID` 特殊分支与双份内存状态**：客户端内存统一按 `nodes[nodeID]` 索引所有节点（本机 Server 仅通过元数据标记 `is_local_machine: true` 用于文案展示），砍掉散落在 `agent_client.go`、`settings_device_target.go`、`usage_client.go`、`ext_plugins_ui.go` 中上百处 `if sid == localServerID` 分叉与 `a.server` / `remoteDevices` 两套并存结构；
    - **删除旧本地配置、多机连接池、插件运行时与缓存**：删除 `settings_device_prefs_sync.go`（精简 `preferences.go` 为纯内存视图结构，无磁盘读写）、`server_hub.go`、`applecloud_sync.go`、`server_runtime_mobile.go`、`internal/kongd/client_host_store_mobile.go`、`chat_plugin_translation.go` 运行时、`agent_composer_drafts.go` 磁盘落盘及 `session_cache.go`；
    - **统一测试替身**：将客户端对外通信抽象为单一 `GatewayClient` 接口（`Call` / 事件订阅 / 流打开），并提供内存级 `FakeGateway` 测试替身——纯 UI 的 `ui.Tester` 单测直接注入 `FakeGateway` 测渲染、交互和发出的 RPC 断言（零进程、零磁盘、零网络），仅在少量关键前后端集成测试中使用隔离的 `startIsolatedTestKongd`。
- **可验证不变量（Invariant）**
  - 客户端包（根包 `package main`）不导入服务端引擎/PTY/用量运行时，不调用 `exec.Command("git")` / `exec.Command("lsof")`，运行期本地配置目录不再生成 `preferences.json`、`composer_drafts.json` 或 `session_cache/`。
  - 模拟入口 Server A 掉线时，配置了备用入口 B 的移动端/远程客户端自动切换至入口 B 并恢复组网内在线节点的会话视图与外观配置。
  - 纯 UI 的 `ui.Tester` 测试在无 `kongd`、无临时目录、无子进程的 `FakeGateway` 下全部毫秒级通过，且关键端到端集成测试在隔离 `kongd` 下通过。

---

### Group 6：`[Settings UI, Bilingual Copy & Acceptance]` 统一设置界面、双语词条更新与全流程验收

- **范围**
  - 重构设置界面（`settings.go`、`settings_device_target.go`、`devices_settings.go`、`ext_plugins_ui.go`）：
    - 个人偏好分类（外观、主题、排版、快捷键、通知、归档默认项）直接绑定当前组网的 `MeshProfile`，一次修改全组网生效，无需切换目标设备；
    - 节点环境分类（设备与网络、引擎与集成、扩展包、本机翻译后端服务与组网借用开关、资源保护）顶部展示清晰的组网节点选择器，直接通过 `config.node.get/set(node_id)` 读写目标节点，彻底移除 `withTargetSettingsPrefs` 临时替换逻辑；
    - 移动端新增「当前接入网关」状态条（展示当前挂靠的入口节点、延迟及手动切换入口按钮）。
  - 更新 `locales/en.json` 与 `locales/zh-Hans.json`，清理已废弃旧同步词条，运行 `go tool mygo generate .` 重新生成 `locales/catalog_gen.go`。
  - 执行完整两阶段验证（Stage 1 无头测试与快照 + Stage 2 `cua-pool` 隔离 VM 真机验收 + Stage 3 签名安装 `/Applications/Kong.app`）。
- **可验证不变量（Invariant）**
  - `go tool mygo i18n check .`、`scan_jargon.py`、`go tool mygo vet .` 及相关包测试全部通过。
  - Stage 2 真机验证确认：新建与恢复会话、跨节点终端、远端 `localhost` 网页内嵌预览、`ryugi` 面板打开及设置实时同步均正常工作，退出测试后 0 残留进程。

---

## 4. 影响范围与兼容策略

- **涉及的核心共享模块与协议**：
  - `kong.control.v1` 与 `internal/kongnet/session` 协议头扩展 `node_id`、`via_host_id`、`delegated_principal`（提升 `CurrentAPIRevision` 并在同版本发布包中客户端与 `Kong Server` 成对构建发布）。
  - `internal/kongd`（新增 `MeshProfile`、`NodeConfig`、`PeerHub`、`translateplugin`、`workspace.ports.list`、`stream:node.loopback`、`migrate_v2`）。
  - 根包 `package main`（统一单入口 `GatewayConn`、`BootstrapDialer`、`NodeWebBridge`，移除客户端持久化与 `localAgentService`）。
- **历史数据处理策略（一次性迁移，无过渡兼容）**：
  - 不保留旧版客户端直连 `1-to-N` 兼容分支，不保留 `preferences.json` 双写，不保留 `device.preferences.*` 旧 RPC。
  - 升级后首次启动由 `migrate_v2` 一次性迁移本地已有配置、密钥与草稿并删除旧文件；macOS 与 iOS 客户端随同一次发布同步更新。

---

## 5. 明确不做的内容（Non-Goals）

1. **不保留任何新旧双轨兼容代码或特性开关**：不做渐进式双写开关，不维护旧版客户端连接新版 `kongd` 的降级转换层。
2. **不在移动端运行后台 `kongd` 或承担组网中继转发**：iOS / iPadOS 严格作为边缘纯客户端挂靠组网内任意一台 Server，不作为其他设备的流量跳板。
3. **不转发非回环任意外网流量**：`NodeWebBridge` 只桥接目标节点的 `127.0.0.1` / `[::1]` 监听端口与受管扩展 Socket，不做通用全局 VPN 或任意公网 HTTP 代理。
4. **保持提交与改动边界干净**：每个 Intention Group 独立实施与验证，不夹带无关的视觉改版或非相关模块重命名。

---

## 6. 执行与审阅约定（Execution & Review Contract）

1. 严格按 **Group 1 → Group 2 → Group 3 → Group 4 → Group 5 → Group 6** 顺序推进；每完成一个 Group，必须先跑通该 Group 对应的最小单元/无头测试并验证其 `Invariant`，再进入下一组（建议每组对应独立原子提交，便于按意图审阅 Diff）。
2. 测试全程清理 `KONG_SERVER_SOCK`、`KONG_SERVER`、`KONG_STATE_DIR` 环境变量并使用独立临时 `StateDir`，绝不触碰日常运行中的 Kong 实例数据。
3. 若实施过程中发现超出上述边界的新增共享契约改动，先显式拆分为独立子组并更新本规范，不静默混入当前组 Diff。
