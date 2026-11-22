# L3 架构规格文档：主机权限统一与共享桌面能力

- **状态**：评审修订版，供分组开发和验收。文中的接口、状态与测试为实现要求。
- **源码基线**：本地工作区，`HEAD 4283f5a`。第 2 节记录历史机器观察，第 20 节列出待执行验收。
- **复杂度**：`L3 架构级`
- **日期**：2026-11-19
- **关联规格**：[kong-remote-protocol.md](kong-remote-protocol.md) · [2026-11-17-multi-host-workbench-architecture.md](2026-11-17-multi-host-workbench-architecture.md) · [2026-11-19-p2p-direct-and-relay.md](2026-11-19-p2p-direct-and-relay.md)

---

## 1. 结论

这套能力由 `Kong Server.app`（`app.kong.server`）统一持有，不再让 `Kong.app` 和 `Kong Server` 各自申请一套屏幕录制、辅助功能权限。

最终模型：

```text
┌─────────────────────── 客户端（只做展示与发指令，不持有主机 TCC）──────────────────────┐
│  本机 Kong.app (Unix Socket)   远端 Mac Kong.app / iPad / iPhone (LAN/Tailnet/P2P/Relay)│
└──────────────────────┬───────────────────────────────────────────┬─────────────────────┘
                       │ kong.control.v1 + kong.hostcap.v1         │
                       ▼                                           ▼
┌────────────────────── Mac 服务端大本营：Kong Server.app (app.kong.server) ──────────────┐
│                                                                                        │
│  [同一进程内：唯一持有屏幕录制 & 辅助功能 TCC]                                         │
│   ├── kongd           统一 RPC 网关、鉴权、控制租约、审计、/api/host/stream            │
│   ├── serverui        隐藏 AppKit 循环（Accessory 模式）+ permissionflow + 按需菜单栏  │
│   ├── hostcap         ScreenCaptureKit + VideoToolbox + AXUIElement + CGEvent          │
│   ├── agentsvc ──────► 拉起并管理 codex app-server 子进程 ─┐                           │
│   └── termsvc  ──────► 拉起并管理 Terminal PTY / shell 子进程 ─┼─► 通过 kong hostcap   │
│                                                                │   CLI（走本机 Unix    │
│                                                                │   Socket）共用上面    │
│                                                                └── 的 hostcap 能力     │
└────────────────────────────────────────────────────────────────────────────────────────┘
```

图中的调用分为两类。

- **服务端内部共用**。`hostcap`、管理 Codex 的 `agentsvc` 和管理终端的 `termsvc` 都在 Server 内。子进程通过 `kong hostcap` 回到同一个 Server 执行截屏或桌面操作。`KONG_SERVER_SOCK` 仅用于找到服务地址，Server 仍需验证操作来源及其授权。
- **客户端远程/本地连接**：Mac 上的 `Kong.app` 和 iPad / iPhone 上的 `Kong` 都是客户端，通过 RPC 和流协议复用 `Kong Server.app` 的同一套能力。

- **屏幕录制**：只属于 `app.kong.server`。
- **辅助功能**：只属于 `app.kong.server`。
- **`Kong.app`**：拥有自己的麦克风、摄像头、通知等本机客户端权限，但不再直接申请或调用 macOS 的屏幕录制、辅助功能。
- **iPad / iPhone**：纯客户端。只申请自己的麦克风、摄像头、照片、通知、本地网络权限，不持有 macOS 的主机级 TCC。
- **Terminal / Codex / CUA**：都在 `Kong Server` 进程树内，但产品链路不再依赖它们自己的 TCC 身份，而是统一调用 server 的 hostcap RPC；不再让它们各自调用 `screencapture`、`osascript` 或裸 AX API。
- **不拆独立 Host Agent**：用户已经明确要求直接由 `Kong Server` 统一持有。独立 agent 会增加一个常驻进程、一套 IPC 和一套签名身份，收益不足。

屏幕录制和辅助功能的实际调用，必须由 `Kong Server` 自己执行。只有这样，权限检查、授权引导和真正的系统 API 调用才始终对应同一个 bundle 身份 `app.kong.server`；子进程只通过 RPC 使用能力，不承担产品级 TCC 身份。

---

## 2. 背景与已确认事实

### 2.1 历史机器上的权限记录

2026-11-19 的只读检查记录了四项 TCC 状态：

```text
kTCCServiceScreenCapture | app.kong        | granted
kTCCServiceScreenCapture | app.kong.server | granted
kTCCServiceAccessibility | app.kong        | denied
kTCCServiceAccessibility | app.kong.server | granted
```

用户看到 `Kong Server` 申请权限是真实的，不是误认。

### 2.2 屏幕录制弹窗的真实触发者

2026-11-19 的一次实际测试中，Codex 会话执行了：

```sh
/usr/sbin/screencapture -x /Users/dev/Kong/.cua-xcode-cloud/shell-screen.png
```

返回：

```text
could not create image from display
```

同一时间的 TCC 日志显示：

```text
responsible = app.kong.server
responsible_path = .../Kong Server.app
accessing = com.apple.screencapture
requesting = com.apple.replayd
```

这说明：

1. `Kong Server` 不是产品代码里写了“自己截屏”。
2. CUA 测试命令调用了 `screencapture`。
3. macOS 按 responsible process 把这次访问归到 `Kong Server.app` 名下。
4. `LSUIElement=true` 只隐藏 Dock 和菜单栏，不阻止 TCC。

因此不能再表述为“Kong Server 不会申请权限”。正确表述是：

> 这一次，系统把子进程触发的屏幕访问记在 `Kong Server.app` 名下。产品提供的截屏和控制操作应由 Server 直接执行。其他用户自行启动的工具，其系统权限归属由 macOS 判断。

### 2.3 `Kong.app` 不是纯 UI

`Kong.app` 的 `Contents/MacOS/Kong` 是薄启动器，通过 `dlopen` 加载 `Contents/Frameworks/libKongCore.dylib`。UI、会话、服务管理、Codex 逻辑都在 `libKongCore.dylib` 内。

但“UI 里有逻辑”不等于“UI 应该申请主机级 TCC”。本规格的边界是：

- `Kong.app` 可以继续拥有 UI、会话、Agent 客户端逻辑。
- `Kong.app` 不再直接调用屏幕录制和辅助功能 API。
- `Kong.app` 通过 local Unix socket 调用 `Kong Server` 的 hostcap RPC。

### 2.4 当前签名与 TCC 的升级断点

截至 2026-11-19 的只读检查：

- 当前运行中的 helper 已经是 Developer ID 签名，`Identifier=app.kong.server`。
- helper 已经有 `CFBundleIconFile=AppIcon.icns` 和 `Contents/Resources/AppIcon.icns`。
- 但 TCC 中 `app.kong.server` 的 `csreq` 仍然保存着旧 ad-hoc helper 的 cdhash。

这意味着：

- 图标问题已经在源码和当前 helper 包内修复。
- 权限记录还没有和新的 Developer ID helper 匹配。
- 旧签名的授权可能无法匹配 Developer ID helper。切换后按 Server 的实际权限检查结果提示用户。是否弹窗、是否需要重启和跨版本能否保留授权，由第 20 节虚拟机用例验证。

不要用 `tccutil reset` 或清 TCC 数据库来“解决”这个问题。

---

### 2.5 实施前已有的代码行为

| 入口 | 当前行为和本设计依赖 |
| --- | --- |
| [终端创建](../../internal/kongd/terminal_methods.go)、[本机管理](../../internal/kongd/management.go)、[SSH 转接](../../internal/kongd/sshtunnel/tunnel.go) | `terminal.create` 当前不保留创建者的 Principal，SSH 可转发到本机 Unix socket，`sameUserManagement` 只验证同 UID。第 10 节所需的工具来源与本机 UI 验证需要新增 |
| [iCloud 组网](../../applecloud_sync.go)、[远程配对](../../internal/kongd/pairing.go) | `ensureICloudMeshToken` 为同一 iCloud 账号下的设备默认签发（并原地升级旧记录为）具备查看与控制权限的桌面凭据，经端到端加密的 iCloud 钥匙串同步。`remoteServeHandler` 遇到 `tailscale_owner` 时仍须验证桌面凭据 |
| [终端票据](../../internal/kongd/tickets.go) | `consume` 根据票和资源返回签发时的主体。新媒体路由按 §12.1 添加兑换者及当前授权检查，保留旧终端路径 |
| [版本发布](../../internal/kongd/staging.go)、[目录与锁](../../internal/kongd/paths.go)、[自动更新](../../server_update.go) | 版本目录跨 endpoint 共享，现有 `Versions/Current` 直接指向 app，更新流程主要依据活跃 Agent turn。第 18、19 节规定新启动及回滚行为 |

---

## 3. 目标与非目标

### 3.1 目标

1. `Kong Server` 成为 macOS 屏幕录制和辅助功能的唯一 TCC owner。
2. `Kong.app`、Terminal、Codex、CUA、iPad 都能通过同一套 hostcap RPC 使用 server 的能力。
3. `Kong.app` 和 iPad 不再触发屏幕录制、辅助功能的系统弹窗。
4. 支持屏幕快照、实时屏幕查看、远程鼠标键盘和辅助功能语义操作。
5. 远程能力默认关闭，按设备单独授权。
6. 所有远程屏幕查看和桌面控制都有审计，且不记录像素内容和输入文本。
7. helper 更新后权限不因 ad-hoc 签名变化而反复失效。
8. iPad/iOS 在纯客户端模式下正常连接 Mac，不引入 macOS TCC 依赖。

### 3.2 非目标

- 不拆独立 `Kong Host Agent`。
- 不做系统音频采集。
- 不把麦克风移到服务端。麦克风仍然属于当前正在录音的设备客户端。
- 不让 iPad 远程点击 macOS 的 TCC 授权弹窗。
- 不提供 AppleScript、任意脚本执行或任意 shell 能力。
- 不把 TCC 数据库当作产品状态源。
- 不在物理机上自动点击或重置 TCC 弹窗。
- 不修改当前正在运行的 server，直到用户结束当前会话并确认切换。

---

## 4. 核心设计决策

### D1. `Kong Server` 是唯一主机能力 owner

屏幕录制和辅助功能由 `app.kong.server` 持有。`Kong.app` 只显示状态和发起请求，不作为 TCC 主体。

`Kong.app` 仍然可以拥有自己的麦克风、摄像头、通知权限，因为这些是当前设备上的客户端能力，不是“控制整台 Mac”的主机能力。

### D2. `Kong Server` 在 macOS 上运行一个隐藏的 MyGo UI 循环

`permissionflow.Guide` 必须在拥有 TCC 的进程里运行，否则它会检查错误的进程状态。

因此 server 增加一个显式的 `--ui` 模式：

- 使用 `mygo.App.Run()` 启动隐藏的 AppKit 事件循环（基于 `purego`，与 `cmd/kong` 的 `CGO_ENABLED=0` 构建完全兼容）。
- **必须在 `mygo.App.Run()` 前显式调用**：
  - `mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)`（否则 MyGo `Backend.Init` 默认设为 `Regular` 并调用 `activateIgnoringOtherApps`，会无视 `Info.plist` 的 `LSUIElement=true` 强行在 Dock 显示第二个 Kong 图标）；
  - `mygo.App.SetMenu(nil)`（避免装入默认顶部应用菜单）；
  - `mygo.App.OnWindowAllClosed(func() {})`（否则任何临时浮窗或 Flyout 关闭使 `len(Windows()) == 0` 时，MyGo 默认会自动调用 `App.Quit()` 杀掉整个守护进程）。
- Server 空闲时隐藏共享图标。开始远程共享前，由 Server 菜单栏显示查看设备并提供本机停止按钮。原生视图报告两者就绪后才能交付远程第一帧或执行第一个控制动作，入口失效立即结束远程共享。`Kong.app` 退出不影响这个入口。
- 仅在当前登录用户的图形会话中，由已验证的正式 helper 提供远程桌面。宿主安装和独立发行包遵守同一签名及界面就绪检查，见 §18。
- headless、测试、Linux 默认不开启。

这样：

- `hostcap.request` 在 server 进程内调用 `permissionflow.Request`。
- `hostcap.guide` 在 server 进程内调用 `permissionflow.Guide(ctx, perm, GuideOptions{App: stableServerAppPath, Name: "Kong Server"})`，拖拽目标固定指向稳定路径的 `Kong Server.app`。
- `hostcap.open_settings` 也可以在 server 进程内安全调用。
- 不再需要 UI 侧做一个“跨进程猜状态”的拖拽面板。

### D3. 用 Apple 原生能力，不引入第三方录屏或辅助功能 SDK

- 屏幕采集：`ScreenCaptureKit`。
- 单帧截图：`SCScreenshotManager`（macOS 14+），macOS 13 回退到短生命周期 `SCStream`。
- 视频编码：`VideoToolbox` H.264。
- 辅助功能：`AXUIElement`、`AXObserver`。
- 鼠标键盘：`CGEvent`。
- 权限检查、请求、引导：MyGo `permissionflow`，在 server 进程内运行。
- 客户端显示（macOS 远端查看与 iPad / iPhone 共用）：快照与低帧率 JPEG 直接走纯 Go `*ui.Bitmap`；实时 H.264 优先用 `VTDecompressionSession` 解码为 `CVPixelBuffer` 并喂给 MyGo 零拷贝 GPU 纹理 `*native.Texture`（或 `ui.NativeView` 托管 `AVSampleBufferDisplayLayer`）。

| 方案 | 适合什么 | 为什么不作为第一版 |
| --- | --- | --- |
| `ScreenCaptureKit` + `VideoToolbox` | macOS 本机采集、窗口枚举、低延迟 H.264 | 原生、无额外账号或云依赖，TCC 和 responsible process 最清晰 |
| WebRTC | 浏览器客户端、复杂弱网自适应、标准回声消除 | 现有 P2P/QUIC、配对、Tailnet 已解决连接和鉴权；再引入会重复一套 ICE、传输和权限模型 |
| LiveKit / 云录制 SDK | 多端会议和云端转码 | 需要外部服务、账号和上传链路，不适合“本机能力留在本机”的默认边界 |
| OBS / ffmpeg / 外部采集进程 | 录制和推流工具 | 会引入新的进程身份和 TCC 归属，正是这次要消除的碎片化 |
| RustDesk / VNC 类远程桌面框架 | 完整第三方远程桌面产品 | 协议、鉴权和输入安全模型与 Kong 现有连接层重叠，第一版不划算 |

第一版先用 Apple 原生能力，把“权限归属、采集、编码、传输、审计”做成一条可控链路。未来如果需要浏览器客户端或更强的弱网自适应，再单独评估 WebRTC，而不是现在就引入第二套传输。

### D4. 屏幕视频走独立二进制流，不走普通 control event

普通 control event 有 `MaxMessageBytes = 1 MiB` 和 `MaxEventBacklog = 8 MiB` 限制，不能承载视频帧。

新增：

```text
GET /api/host/stream?session_id=<id>&ticket=<ticket>
Sec-WebSocket-Protocol: kong.hostcap.v1
```

control plane 继续用 JSON RPC；媒体面用二进制帧和分片。

### D5. 远程能力按客户端单独授权

远端默认只能看到权限状态，不能直接看屏幕或控制桌面。

新增两个独立能力：

- `HostScreenView`：查看 Mac 屏幕。
- `HostDesktopControl`：发送鼠标、键盘和 AX 操作。

登录同一 iCloud 账号的 Mac、iPad 和 iPhone 通过 iCloud 同步加密凭据后默认完成桌面配对并开启查看与控制；跨账号或未登录 iCloud 的手动配对设备两项权限初始关闭，由被控 Mac 上的用户确认。远程控制要求同时取得查看权与控制权。

- 同一 iCloud 账号设备自动共享 `dd_icloud_*` 桌面凭据并默认开启查看与控制（本机仍可在设备页随时关闭或撤销）；非同 iCloud 设备单独配对获得 `desktop_device_id` 及仅保存在该设备上的凭据。Tailnet 账号、SSH 和普通网络准入只负责连接，跨路由时 Server 继续验证桌面凭据。
- 每个查看者拥有独立会话。媒体连接同时验证独立身份、一次性票据、会话归属和当前权限。撤销设备时中断该设备的画面和输入，作废未用票据，其他设备继续工作。
- 本机 Unix peer 提供 UID 和进程信息。系统授权、引导和设备授权变更必须经过受信任的本机界面操作。Terminal、Codex 和 CUA 只在已验证的会话范围内使用已授能力。完整的同用户 shell 本身已有的操作系统能力超出 Kong 桌面开关的控制范围。具体判定见第 10 节。

### D6. helper 必须使用稳定 Developer ID 签名

日常运行的 `Kong Server.app` 必须是：

- `Identifier=app.kong.server`
- Developer ID Application 签名
- `TeamIdentifier` 稳定
- Hardened Runtime
- 带 timestamp
- 不能是 `Signature=adhoc`

正式桌面功能只由通过 §18.6 校验的 helper 提供。staging 原样复制预签名包。裸 CLI 或不合格的 Creation slot 仍可提供原有终端和 Agent 服务，桌面能力标记为不可用。实际 TCC 验收使用隔离 VM 中的受信签名包。

### D7. 远程操作默认关闭，且始终可停止

- 远程屏幕查看和桌面控制默认关闭。
- 一个 macOS 登录桌面同时只允许一个控制者，包括控制不同显示器或经不同 endpoint 连接的设备。v1 支持显示器控制和单窗口观看。
- 本机共享指示器提供紧急停止。锁屏、安全输入、停止入口失效或 Server 退出时，结束受影响的共享，清空待发画面并释放已按下的键和鼠标按钮。单个查看者断线只结束其输入，其他获准查看者继续观看。

---

## 5. 权限归属矩阵

| 权限或能力 | owner | 说明 |
| --- | --- | --- |
| 屏幕录制 `kTCCServiceScreenCapture` | `app.kong.server` | 整台 Mac 的屏幕、窗口、快照和实时流 |
| 辅助功能 `kTCCServiceAccessibility` | `app.kong.server` | AX 树、AX 操作、`CGEvent` 输入 |
| 输入监控 `kTCCServiceInputMonitoring` | 不申请 | 本期只发送事件，不监听全局键盘 |
| 麦克风 | 当前设备客户端 | Mac 上是 `Kong.app`；iPad 上是 iPad App |
| 摄像头 | 当前设备客户端 | iPad 扫码；macOS 当前没有产品需求 |
| 通知 | 当前设备客户端 | 各自申请 |
| 照片 | iPad | 附件选择 |
| 本地网络 | iPad | 发现和连接 Mac |
| Keychain | 各 app 自己 | 不走 TCC，但同样需要稳定签名 |

重要区别：

- 屏幕录制和辅助功能是“主机级能力”，必须统一到 server。
- 麦克风、摄像头是“当前设备能力”，Mac 和 iPad 各自持有不是重复。
- Keychain 不是 TCC，但 ad-hoc 签名同样会让条目失效，所以也要稳定签名。

---

## 6. 总体架构

```mermaid
flowchart TB
    subgraph CLIENTS["客户端层（不持有 macOS 主机 TCC）"]
        APP["Mac Kong.app<br/>本机桌面客户端"]
        PAD["iPad / iPhone Kong<br/>纯远程客户端"]
    end

    subgraph SERVER["Mac 服务端层：Kong Server.app (app.kong.server)"]
        RPC["kongd RPC + /api/host/stream<br/>鉴权 / 租约 / 审计"]
        UI["serverui<br/>隐藏 MyGo App 循环 + 菜单栏"]
        PERM["permissionflow<br/>Check / Request / Guide"]
        MANAGER["hostcap manager<br/>共享采集 / 会话管理"]
        NATIVE["libHostcap.dylib<br/>ScreenCaptureKit / VideoToolbox / AX / CGEvent"]
        AGENT["agentsvc -> codex app-server 子进程"]
        TERM["termsvc -> Terminal PTY 子进程"]
    end

    APP <-->|本机 Unix Socket| RPC
    PAD <-->|LAN / Tailnet / P2P / Relay<br/>设备独立凭据 + 媒体一次票| RPC
    AGENT -->|kong hostcap CLI / 内部调用| RPC
    TERM -->|kong hostcap CLI| RPC
    RPC --> UI
    UI --> PERM
    RPC --> MANAGER
    MANAGER --> NATIVE
```

### 6.1 control plane

继续使用 `kong.control.v1`：

- 状态查询
- 权限请求和引导
- 显示器、窗口枚举
- 会话创建、停止、ticket
- AX 操作
- 远程能力设置
- 审计查询

### 6.2 media plane

新增 `kong.hostcap.v1`：

- 屏幕快照
- 实时 JPEG 或 H.264 帧
- 输入事件
- 流控和关键帧请求

### 6.3 process tree

```text
launchd
└── Kong Server.app/Contents/MacOS/kong server run --ui
    │   [server 主进程；app.kong.server；TCC owner]
    ├── shell / PTY                         [terminal 子进程]
    ├── codex app-server                    [Codex 子进程]
    └── 由 Codex/terminal 再启动的工具进程   [孙进程]

Kong.app                                    [独立进程；只做客户端]
iPad / iPhone                               [独立设备；远程客户端]
```

“在 server 里”在本规格中有两个不同层次：

- **同一进程内**：hostcap manager、权限申请、ScreenCaptureKit/AX/CGEvent 调用。
- **server 进程树下**：Terminal、Codex、CUA 等子进程。它们共享 server 提供的能力，但不直接持有产品级 TCC。

Kong 自带的子进程工具调用 hostcap 时，服务端保留可信的调用来源。共享终端的写入者发生变化后要重新判定其权限。来源未知时拒绝桌面操作，普通终端功能继续。

---

## 7. 代码结构

### 7.1 新增 `internal/hostcap`

服务端原生模块只支持 macOS。Swift 包声明最低系统版本 macOS 13，Go 的服务端适配文件使用 `darwin && !ios` 构建约束。iOS 客户端只引入可移植的 RPC 类型和解码模块。构建验收检查实际依赖和包内容，确认 iOS 包不包含主机采集模块。

```text
internal/hostcap/
  hostcap.go
  hostcap_native.go              # mygo native check 生成，不手改
  swift/
    Package.swift
    Sources/Hostcap/
      Hostcap.swift
      Hostcap.mygo.swift         # 生成，不手改
      Capture.swift
      Encoder.swift
      Accessibility.swift
      Input.swift
```

职责：

- 枚举显示器、窗口、App。
- 调用 ScreenCaptureKit。
- 编码 JPEG 或 H.264。
- 读取 AX 树、执行 AX 操作。
- 发送 `CGEvent`。
- 不负责 TCC 的 Check、Request、Guide。权限流程在 server 的 Go 侧，用 `permissionflow`。

### 7.2 新增 `internal/hostcapsvc`

这是 `internal/hostcap` 和 `internal/kongd` 之间的适配层。

```text
internal/hostcapsvc/
  backend.go
```

职责：

- 把 `hostcap.Service` 适配成 `kongd.HostCapBackend`。
- 把原生 `iter.Seq2[Frame, error]` 转成 server 可消费的帧通道。
- 把原生错误映射成 server 错误码。
- 让 `internal/kongd` 不直接 import `internal/hostcap`。

### 7.3 `internal/kongd` 新增纯 Go 契约

```text
internal/kongd/
  hostcap.go
  hostcap_types.go
  hostcap_methods.go
  hostcap_manager.go
  hostcap_stream.go
  hostcap_permissions_darwin.go
  hostcap_permissions_other.go
  client_hostcap.go
  hostcap_test.go
```

`kongd` 依赖纯 Go 接口。扩展 `internal/kongd/tickets.go`，区分终端资源与屏幕会话。终端票继续使用原有兑换规则。屏幕票在媒体握手时必须核对调用者的独立身份、会话和最新授权，参见 §12.1。

`internal/kongd.Config` 增加：

```go
type Config struct {
    // ...
    HostCapFactory func() (HostCapBackend, error)
    ServerUI      bool
}
```

`servercli` 注入 `hostcapsvc.New`。`libKongCore.dylib` 的 UI build 不注入 hostcap 工厂。

### 7.4 新增 `internal/serverui`

只在 macOS 的非 iOS 构建中使用。

```text
internal/serverui/
  run_darwin.go
  run_other.go
  tray.go
```

职责：

- `--ui` 时运行隐藏的 `mygo.App.Run()`。
- 启动 `srv.Run(ctx)` 的 goroutine。
- 在远程共享开始时建立菜单栏状态项，向会话管理器报告停止入口就绪与失效事件。
- 让 `permissionflow.Guide` 在 server 进程内可用。
- server 退出时关闭 App，App 退出时取消 server context。

### 7.5 `cmd/kong` 的 `server run` 增加 `--ui`

```sh
kong server run --listen ... --state-dir ... --ui
```

- 宿主 `Kong.app` staging 出来的 helper 默认传 `--ui`。
- `kong server run` 手动启动默认不传，避免测试和 headless 环境创建 AppKit。
- 无图形界面的实例继续承载终端和 Agent。系统授权引导提示到 Mac 操作，远程查看和控制要求有可用的本机共享及停止入口。

### 7.6 `internal/servercli` 新增 `kong hostcap` 子命令（供 Terminal / Codex 共用）

为了让 Server 拉起的 Terminal 与 Codex 会话直接复用 `Kong Server.app` 已获得的权限，而不再调用 `/usr/sbin/screencapture` 或裸 `osascript`，在 `kong` CLI 中新增 `hostcap` 命令组（自动走继承的 `KONG_SERVER_SOCK` 或 `-S <host>`）：

```sh
kong hostcap status [--json]
kong hostcap authorize <screen_recording|accessibility>   # 显示在本机设置中授权的提示
kong hostcap displays [--json]
kong hostcap windows [--display <id>] [--json]
kong hostcap screenshot [--display <id> | --window <id>] [-o <file.jpg>]
kong hostcap capture start --display <id> --mode live
kong hostcap control acquire --session <display-session>
kong hostcap ax apps --session <id> --lease <id> [--json]
kong hostcap ax tree --pid <pid> --session <id> --lease <id> [--window <id>] [--json]
kong hostcap ax perform --session <id> --lease <id> --element <id> --action <action>
kong hostcap input <click|move|scroll|key|text> --session <id> --lease <id> [flags]
kong hostcap control release --session <id> --lease <id>
```

**免配置 `PATH` 自举与大体积截图通道**：

1. 终端与 Agent 当前从 Server 环境继承连接地址（`internal/termsvc/service.go`、`internal/agentsvc/env.go`）。`kongd` 复用现有 CLI 启动器生成逻辑，向受管进程的 `PATH` 加入 `<StateDir>/bin`。`-S <remote>` 选择远端主机时按 §10 验证设备身份。
2. `kong hostcap screenshot -o <file.jpg>` 底层走 `Client.DialHostStream`（snapshot 二进制流）直接落盘，不把多 MB 图片做 Base64 塞进 1 MiB 上限的 `/api/control` JSON RPC，也不受 `kong api call` 固定 `8s` 超时限制。
3. `capture start --mode live` 前台保持本工具会话的控制连接和媒体连接，并输出会话 ID。后续子命令使用同一工具委派，显式提交会话、租约及元素 ID；Server 把控制权绑定到长连接的会话持有者。短命令退出不结束该租约，持有者退出则释放租约并作废元素 ID。一次性截图不创建控制租约。
4. CLI 的 `authorize` 返回本机手动操作提示。只有第 10 节认可的本地 UI 可以发起系统授权或设备授权。受管工具由服务端建立会话委派，远程发起的工具继续受原设备授权限制。
5. 禁用 shell 的 ACP / MCP 会话可在后续通过现有 `ctrlmcp.Gateway` 提供相同的工具调用，也需要传递经认证的来源。

---

## 8. Hostcap Go 契约

以下代码是契约草案，最终以 `go tool mygo native check internal/hostcap` 生成的签名为准。

### 8.1 原生接口

```go
//go:build darwin && !ios

package hostcap

import (
    "context"
    "iter"
)

//mygo:native
type Service interface {
    Info(ctx context.Context) (Info, error)

    Displays(ctx context.Context) ([]Display, error)
    Windows(ctx context.Context) ([]Window, error)

    Capture(ctx context.Context, encoderID string, opts CaptureOptions) iter.Seq2[Frame, error]
    RequestKeyframe(ctx context.Context, encoderID string) error

    AXApps(ctx context.Context) ([]AXApp, error)
    AXTree(ctx context.Context, opts AXTreeOptions) (AXTreeResult, error)
    AXPerform(ctx context.Context, elementID, action string) error
    AXSetValue(ctx context.Context, elementID, value string) error
    AXRaiseWindow(ctx context.Context, pid int, windowID uint32) error

    SendInput(ctx context.Context, events []InputEvent) error
}
```

`encoderID` 是 Server 分配的内部编码输出标识。管理器把查看者的 `stream.request_keyframe` 映射到该输出，对并发请求限频。多个编码输出可引用同一采集源。原生适配器按 §13.5 的采集参数与编码参数分别管理引用，最后一个订阅消失时释放资源。AX 和输入的设备、会话、租约检查由管理器在调用这些原生方法前完成，原生发送时再次检查当前桌面和受保护目标。

### 8.2 基础类型

```go
type Permission string

const (
    PermissionScreenRecording Permission = "screen_recording"
    PermissionAccessibility   Permission = "accessibility"
)

type PermissionState string

const (
    PermissionGranted      PermissionState = "granted"
    PermissionDenied       PermissionState = "denied"
    PermissionUnknown      PermissionState = "unknown"
    PermissionUnsupported  PermissionState = "unsupported"
)

type Info struct {
    Platform     string
    BundleID     string
    BundlePath   string
    Version      string
    TeamID       string
    CDHash       string
    ProcessID    int
    StartedAtUnix int64
}

type Display struct {
    ID         uint32
    Width      int
    Height     int
    Scale      float64
    X          float64
    Y          float64
    IsMain     bool
    Name       string
}

type Window struct {
    ID            uint32
    PID           int
    AppName       string
    BundleID      string
    Title         string
    Width         int
    Height        int
    X             float64
    Y             float64
    IsOnScreen    bool
}
```

### 8.3 采集类型

```go
type CaptureMode string

const (
    CaptureSnapshot CaptureMode = "snapshot"
    CaptureLive     CaptureMode = "live"
)

type Codec string

const (
    CodecJPEG Codec = "jpeg"
    CodecH264 Codec = "h264"
)

type CaptureTarget struct {
    Kind      string // "display" | "window"
    DisplayID uint32
    WindowID  uint32
    PID       int
}

type CaptureOptions struct {
    Target     CaptureTarget
    Mode       CaptureMode
    Codec      Codec
    MaxWidth   int
    MaxHeight  int
    FPS        int
    Quality    float64
    ShowCursor bool
    ExcludeKong bool
}

type Frame struct {
    Data       []byte
    Codec      Codec
    Keyframe   bool
    Width      int
    Height     int
    PTSMicros  int64
    AVCC       []byte // H.264 配置，关键帧携带
}
```

### 8.4 AX 类型

```go
type AXApp struct {
    PID      int
    Name     string
    BundleID string
    Active   bool
}

type AXTreeOptions struct {
    PID       int
    WindowID  uint32
    MaxDepth  int
    MaxNodes  int
    MaxText   int
    Values    bool
}

type AXTreeResult struct {
    Nodes     []AXNode
    Truncated bool
}

type AXNode struct {
    ID       string
    ParentID string
    Role     string
    Subrole  string
    Title    string
    Value    string
    Desc     string
    Enabled  bool
    Focused  bool
    X        float64
    Y        float64
    Width    float64
    Height   float64
}
```

当前 MyGo 的 nativegen 拒绝递归的值类型。Swift 按先序返回扁平节点及 `ParentID`，保留兄弟节点顺序。Go 校验唯一 ID、父子关系与深度后，构建仅用于 RPC 的嵌套树，并将对外元素 ID 限定在当前会话和租约内。原生遍历和返回数据都有预算，见 §9.6。

### 8.5 输入类型

```go
type InputEvent struct {
    Kind       string   // mouse_move, mouse_down, mouse_up, scroll, key_down, key_up, text
    DisplayID  uint32
    X          float64  // 0..1 归一化
    Y          float64  // 0..1 归一化
    Button     string   // left, right, middle
    DeltaX     float64
    DeltaY     float64
    Key        string
    Modifiers  []string // cmd, ctrl, alt, shift, fn
    Text       string
}
```

---

## 9. RPC 契约

所有方法都通过现有 `Server.RegisterMethod` 或 `dispatchMethod` 注册。新增能力在 welcome `features` 中声明：

```text
hostcap_v1
hostcap_permissions_v1
hostcap_stream_v1
hostcap_ax_v1
hostcap_input_v1
```

客户端按服务端公布的 feature 显示对应功能，忽略未知 feature。新客户端遇到旧服务端的 `method_not_found` 时恢复到“主机版本暂不支持”的状态。

网络准入、桌面设备身份、本机用户确认分别校验。控制调用与媒体连接均从已验证连接取得身份；客户端提交的设备名、ID、`local=true` 等字段均不能作为证明。每项桌面操作适用第 10 节矩阵。

### 9.1 状态

#### `hostcap.status`

请求：

```json
{}
```

响应：

```json
{
  "available": true,
  "platform": "darwin",
  "server_bundle_id": "app.kong.server",
  "server_path": ".../Kong Server.app",
  "server_pid": 1234,
  "server_ui": true,
  "indicator_ready": true,
  "team_id": "SD58V5WA54",
  "cdhash": "60aafb...",
  "signature_mode": "developer_id",
  "screen_recording": "granted",
  "accessibility": "granted",
  "screen_capture_ready": true,
  "accessibility_ready": true,
  "needs_restart": false,
  "guide_available": true,
  "secure_input": false,
  "screen_locked": false,
  "active_sessions": 0,
  "remote_screen_view": false,
  "remote_desktop_control": false
}
```

约束：

- 只做被动检查，不弹窗。
- `screen_recording` 和 `accessibility` 来自 `permissionflow.Check`，检查的是 server 当前进程。
- 该示例是可信本机 UI 的诊断视图。`indicator_ready` 表示当前登录桌面可创建可用的共享指示器及本机停止入口；远程首帧和首次控制前还需实际显示。`screen_capture_ready` 表示当前进程已可采集；如果需要重启才生效，则为 false。
- 已准入的远程调用者只看经裁剪的主机能力状态和自己的有效权限。`remote_screen_view`、`remote_desktop_control` 由其设备独立凭据和当前授权决定；不返回进程路径、其他设备或会话明细。仅可信本机 UI 在 server 的图形会话可用时得到 `guide_available=true`。

### 9.2 权限

#### `hostcap.request`

请求：

```json
{"permission": "screen_recording"}
```

响应：

```json
{"permission": "screen_recording", "state": "denied", "guide_available": true}
```

约束：

- 授权只由 Mac 登录用户在可信本机 UI 中明确确认。Kong.app 设置页通过受验证的本地 UI 连接发起，最终由 `serverui` 的本机操作处理。直接调用 CLI、自动化、SSH 或其他 RPC 返回 `local_action_required`，不显示系统框或本机确认窗。见第 10 节。
- 冷启动、后台任务和打开设置页只执行被动检查。
- 同一权限从本机确认到申请、复查、引导结束只保留一个进行中的流程。另一个入口或重复点击读取当前状态，不再确认、弹窗或显示第二张卡。用户取消确认、取消系统框或关闭拖动卡即结束本次流程，不自动重开。
- 设置页的「授权」只有一个入口：本版本授权身份首次申请时在后台调用 `permissionflow.Request` 并等待用户作答，完成后重查当前进程的权限；仍未开启时，同一流程直接衔接 `hostcap.guide` 的拖动卡，不再让用户找第二个按钮。`prompted_identities` 只记录本版本授权身份已尝试申请，供下一次操作选择是否跳过系统框；它既不能证明系统框曾显示，也不能代表已获权。正式签名身份按 bundle ID 和指定代码要求匹配，同一身份的正常升级不按每版 cdhash 重置提示记录。
- 本机确认后 `hostcap.request` 立即返回当前被动状态，系统框和拖动卡在后台继续，不随 RPC 超时中断，也不阻塞设置页其他操作。系统框返回的结果只用于记录已申请；是否继续引导以随后的被动复查为准。

#### `hostcap.guide`

请求：

```json
{"permission": "accessibility"}
```

响应：

```json
{"permission": "accessibility", "state": "granted"}
```

约束：

- 与 `hostcap.request` 使用相同的可信本机 UI 和用户操作校验。
- 需要 server `--ui`，因为 `permissionflow.Guide` 需要 `App.Run`。
- 在 server 进程内运行，拖拽目标是当前的 `Kong Server.app`。
- 用户关闭 System Settings 或取消时返回当前状态。

#### `hostcap.open_settings`

请求：

```json
{"permission": "screen_recording"}
```

约束：

- 与 `hostcap.request` 使用相同的可信本机 UI 和用户操作校验。
- 需要 server `--ui`。
- 用于用户在 Mac 上选择“打开设置”。CLI 提示用户进入设置页。权限仍未开启时与 `hostcap.guide` 走同一条拖动卡路径；已获权时直接打开对应设置页。

### 9.3 显示器和窗口

两种枚举均在服务端先校验查看权限、当前授权状态。对远程请求仍须得到第 10 节允许的设备身份。未获权时不调用会触发系统框的枚举方法，也不泄露窗口标题或缩略图。

#### `hostcap.displays`

响应：

```json
{
  "displays": [
    {
      "id": 1,
      "name": "Built-in Retina Display",
      "width": 1728,
      "height": 1117,
      "scale": 2,
      "x": 0,
      "y": 0,
      "is_main": true
    }
  ]
}
```

#### `hostcap.windows`

请求：

```json
{"display_id": 1, "on_screen_only": true}
```

约束：

- 只返回 `SCShareableContent` 能看到的窗口。
- 默认排除 `app.kong.server` 和 `app.kong` 自己的窗口，避免无限镜像。

### 9.4 采集会话

#### `hostcap.capture.start`

请求：

```json
{
  "mode": "snapshot",
  "codec": "jpeg",
  "target": {"kind": "display", "display_id": 1},
  "max_width": 2048,
  "max_height": 2048,
  "quality": 0.8,
  "fps": 1,
  "show_cursor": true,
  "exclude_kong": true
}
```

实时流：

```json
{
  "mode": "live",
  "codec": "h264",
  "target": {"kind": "display", "display_id": 1},
  "max_width": 1280,
  "max_height": 720,
  "fps": 15,
  "quality": 0.7,
  "show_cursor": true
}
```

响应：

```json
{
  "session_id": "hcs_...",
  "ticket": "one-time-15s-token",
  "ttl_sec": 15,
  "stream_url": "/api/host/stream?session_id=hcs_...",
  "codec": "h264",
  "width": 1280,
  "height": 720,
  "fps": 15,
  "reused": false
}
```

约束：

- 可信本地 UI 和已绑定本地会话的 Terminal / Agent 受本地使用策略约束并记录审计。远程操作须提交有效的独立设备凭据且具有 `HostScreenView`。缺少系统权限时只向 Mac 用户提供本机授权入口。
- 每个查看者独享一个 `session_id` 和一条媒体连接；同一底层采集可以服务多个查看者。`reused` 表示请求时是否已有配置匹配的资源，仅用于诊断。握手成功后按 §13.5 再次匹配，不能据此跳过过滤或授权。响应报告协商后的格式、尺寸与帧率；首次建立流以前不采集。
- 远程开始前校验签名、登录桌面及本机停止入口可用；媒体握手通过后、采集第一帧前实际显示共享指示器。如创建失败或运行中失效，结束受影响的远程会话，清除队列并释放租约。
- `snapshot` 模式只发送一帧，发送后 session 自动关闭。

#### `hostcap.capture.stop`

```json
{"session_id": "hcs_..."}
```

#### `hostcap.capture.list`

远程主体只能列出或停止自己的会话。本机可信 UI 可查看和停止所有会话。停止其中一个查看者不影响其他合法订阅。

响应：

```json
{
  "sessions": [
    {
      "id": "hcs_...",
      "mode": "live",
      "target": {"kind": "display", "display_id": 1},
      "owner": "Kong.app",
      "viewers": 1,
      "codec": "h264",
      "width": 1280,
      "height": 720,
      "fps": 15,
      "started_at": "...",
      "last_activity": "..."
    }
  ]
}
```

#### `hostcap.ticket`

请求：

```json
{"session_id": "hcs_..."}
```

响应：

```json
{"ticket": "one-time-15s-token", "ttl_sec": 15}
```

用途：

- 仅会话所有者可在重连宽限期内申请新票。重新签票需重新验证主体和当前查看权限，作废该会话的未用旧票。
- 票据单次使用、最长 15 秒，不能延长会话期限。兑换时仍须独立认证当前连接。首次连接和断线重连的结束条件见第 15.1 节。

### 9.5 远程控制租约

#### `hostcap.control.acquire`

请求：

```json
{"session_id": "hcs_...", "mode": "desktop"}
```

响应：

```json
{"lease_id": "lease_...", "expires_in_sec": 30}
```

#### `hostcap.control.release`

```json
{"session_id": "hcs_...", "lease_id": "lease_..."}
```

约束：

- 只接受当前主体拥有、已连接的显示器会话。远程设备需同时具备 `HostScreenView`、`HostDesktopControl`、主机辅助功能授权和可用的本机指示器。v1 窗口会话只允许观看；对它申请控制返回 `target_read_only`。
- 同一个 macOS 登录桌面同时只有一个输入租约，覆盖所有显示器、窗口、键鼠和 AX。按登录图形会话分配控制权，绑定主体、`session_id` 与 `lease_id`。订阅其他显示器不能产生第二份租约。
- 30 秒没有有效输入或 AX 操作自动释放；本机用户可在可信 UI 抢占或立即停止。释放、会话持有者的控制或媒体连接断开、权限撤销、锁屏、安全输入、指示器失效及正常停服时立即丢弃待执行动作，抬起该租约按下的按键和鼠标并作废其 AX 元素 ID。

### 9.6 辅助功能

下列每个方法（包括只读查询）均显式传入 `session_id` 和 `lease_id`。服务端逐次校验主体、绑定的显示器会话、有效租约和当前操作权限，再读取 AX 或执行动作。所有远程动作遵守第 14.5 节的本机保护规则。

#### `hostcap.ax.apps`

请求：

```json
{"session_id": "hcs_...", "lease_id": "lease_..."}
```

响应：

```json
{
  "apps": [
    {"pid": 123, "name": "Safari", "bundle_id": "com.apple.Safari", "active": true}
  ]
}
```

#### `hostcap.ax.tree`

请求：

```json
{
  "session_id": "hcs_...",
  "lease_id": "lease_...",
  "pid": 123,
  "window_id": 456,
  "max_depth": 12,
  "max_nodes": 2000,
  "max_text": 4096,
  "values": true
}
```

响应包含 `root` 和 `truncated`。`root` 是带 `id`、`role`、`title`、`value`、`bounds` 和 `children` 的树。达到深度、节点、文本或字节上限时保留完整节点并返回 `truncated=true`。

约束：

- 远程调用需要 `HostDesktopControl` 和有效控制租约。
- 元素 ID 只在当前 session 和控制租约内有效。
- 包括 `ax.apps` 和 `ax.tree` 在内的全部 AX 请求携带 `session_id`、`lease_id`。服务端验证当前持有者及目标桌面，只枚举或返回允许访问的应用、窗口和节点。系统授权和本机授权管理界面不进入可操作元素列表。
- 安全输入框的值永远返回 `••••`，不返回明文。
- Swift 遍历应用 §14.1 的上限并限制累计文本字节。Go 以完整 UTF-8 JSON 序列化大小为准，给 RPC 封套预留空间；整个响应须小于或等于 `MaxMessageBytes`。写入将超限的节点前停止，保留可解析的部分树；超大根节点先缩减文本。用中文和含引号文本验证截断结果。

#### `hostcap.ax.perform`

```json
{"session_id": "hcs_...", "lease_id": "lease_...", "element_id": "ax_...", "action": "press"}
```

动作白名单：

```text
press
show_menu
raise
confirm
cancel
increment
decrement
pick
```

#### `hostcap.ax.set_value`

```json
{"session_id": "hcs_...", "lease_id": "lease_...", "element_id": "ax_...", "value": "hello"}
```

只允许文本输入框、复选框、滑块等可写角色。安全输入框、系统授权窗口、System Settings 和 SecurityAgent 一律拒绝。

#### `hostcap.ax.raise`

```json
{"session_id": "hcs_...", "lease_id": "lease_...", "pid": 123, "window_id": 456}
```

### 9.7 输入

#### `hostcap.input.send`

请求：

```json
{
  "session_id": "hcs_...",
  "lease_id": "lease_...",
  "events": [
    {"kind": "mouse_move", "display_id": 1, "x": 0.42, "y": 0.51},
    {"kind": "mouse_down", "button": "left"},
    {"kind": "mouse_up", "button": "left"}
  ]
}
```

约束：

- 最多 120 事件/秒，单次请求最多 64 KiB。
- v1 输入只接受当前显示器会话。客户端先剔除缩放/留黑区域，再提交相对于显示器图像的 0 到 1 坐标。服务端在当前显示器的全局逻辑点边界内映射；负原点显示器保留原点偏移。像素到点只换算一次。显示器不符、已消失或坐标越界时拒绝整批。
- RPC 与媒体连接上的输入共用同一套租约、权限、保护目标及限流检查，在提交系统动作前再次检查。远程不能操作本机权限确认和停止面板。

### 9.8 设置与审计

#### `hostcap.settings.get`

返回：

```json
{
  "allow_local_screen_view": true,
  "max_session_minutes": 60,
  "audit_retention_days": 14
}
```

#### `hostcap.settings.set`

仅可信本机 UI 在用户明确操作后修改本机策略。设备的查看和控制权限由下面的方法管理。

#### `hostcap.device.set_permissions`

```json
{"desktop_device_id": "dd_...", "host_screen_view": true, "host_desktop_control": false}
```

只允许可信本机 UI。服务器拥有的本机确认界面显示设备、将获得的能力和变更方向，用户确认后才提交。启用控制要求同时启用查看；关闭查看会同时撤销控制。只关闭控制时立即释放该设备的租约及待执行动作，保留获准的观看。撤销查看、解除设备配对时关闭所有该设备的流、清空队列、作废租约及未兑换票据。响应成功前完成上述处理，其他设备不受影响。

#### `hostcap.stop_all`

- 本机停止入口和可信本机 UI：立即停止全部采集、控制租约、AX 会话和未用票据。
- 其他已认证的使用者：只停止自身或其委派会话的订阅并释放相应租约。

#### `hostcap.audit.list`

只允许可信本机 UI。返回审计摘要，不回放像素、不返回输入文本。

---

## 10. 权限矩阵

| 已验证来源 | 状态 | 系统授权、引导、设备管理 | 查看、显示器/窗口枚举 | AX、键鼠 | 停止 |
| --- | --- | --- | --- | --- | --- |
| 可信本机 UI | 本机诊断 | 本机用户明确操作 | 本地查看策略 | 显示器会话、辅助功能授权、租约 | 全部 |
| 专属本地 Terminal / Codex / CUA 工具会话 | 自身 | 拒绝 | 本地查看策略及会话范围 | 本地会话范围、辅助功能授权、租约 | 自身 |
| 独立桌面设备（任意已准入路由，包括 SSH 转接） | 自身 | 拒绝 | 本设备有查看授权 | 本设备有查看和控制授权、辅助功能授权、租约 | 自身 |
| 远程设备委派的工具会话 | 自身 | 拒绝 | 取设备当前授权与会话范围的交集 | 同左，另须显示器会话、辅助功能授权和租约 | 本委派会话 |
| Tailnet 账号、普通旧配对；无来源的同 UID 调用 | 已准入者可看摘要 | 拒绝 | 拒绝 | 拒绝 | 无 |
| `moejs` 内部脚本（现有 `Kind=="peer" && Transport=="internal"`） | 摘要 | 拒绝 | 拒绝 | 拒绝 | 无 |
| 匿名、login server | 拒绝 | 拒绝 | 拒绝 | 拒绝 | 无 |

**本机操作。** `sameUserManagement` 只验证 Unix peer 的用户，不能区分 Kong.app、远程 PTY 与 SSH 转发。管理入口只接受 server 自己的本机动作，或直接连来的同用户 Kong.app，由 server 按连接取得的进程身份校验正式 app 的指定签名要求，并由 server 的本机确认视图接收用户点击。系统或者产品确认按钮均禁止远程输入，`client.perform`、插件和脚本不得代理这些本机操作。RPC 参数、客户端自报 PID、环境变量和 UI 端弹窗截图均不能充当确认。菜单栏紧急停止直接生效。

**工具来源。** `termsvc`、`agentsvc` 与 CUA 适配层从经过验证的发起连接记录会话来源，为受管 CLI 调用签发只限该工具会话、能力范围和生命周期的委派凭据；socket 路径只是地址。服务端每次解析委派关系并重查设备和会话的当前权限。远程可写或重新附着的终端不能沿用创建时的本机身份；切换写入者先使旧委派失效。多个写入者或无法证明当前来源时拒绝这类桌面调用。任意同 UID shell 已具有的系统能力属于 macOS 账户信任范围；这些规则约束 Kong 的产品接口。

**设备身份。** 同一 iCloud 账号下的设备通过 `ensureICloudMeshToken` 签发（或将旧 `iCloud Mesh` 记录原地升级为）`purpose="desktop"` 的 `dd_icloud_*` 凭据，经 iCloud 端到端加密钥匙串同步到同账号 Mac、iPad 与 iPhone，默认具备查看与控制权限，无需手动扫码或输入 PIN。跨账号或未登录 iCloud 的设备复用本机发起的手动配对流程，服务器颁发专属配对凭据和 `desktop_device_id`，两项授权初始均关闭，客户端保存在本设备私有的非同步凭据存储。普通手动配对记录缺少桌面绑定字段时仅有普通连通能力。

本机设置页在 iCloud 已就绪时提示同账号设备已默认配对，仅保留“配对其他设备”用于手动配对非同账号设备，用现有配对挑战流程创建一次性“桌面设备”邀请并在挑战记录内标记用途。原生客户端通过 `POST /api/pair/exchange` 兑换。桌面交换结果包含 `desktop_device_id` 及专属凭据；调用方不得仅凭请求参数把普通邀请升级为桌面邀请。旧客户端不能消费桌面专属邀请：交换双方须明确支持独立设备凭据，以免旧客户端把这种凭据写入通用 `HostRecord.Token`。显示名称和设备短标识供本机用户在授权时核对。

原生客户端为 hostcap 单独建立 control 连接，在握手用 `Authorization: Bearer <本设备的专属配对凭据>` 标识设备。该凭据可复用普通 pairing 的准入检查。远程设备凭据只通过已验证对端的 TLS、QUIC 或 SSH 加密通道发送；不向明文 TCP 端点发送。经 LAN、Tailnet、QUIC、Relay 或桌面 SSH 时，先按现有路由准入，再独立验证专属凭据，服务端同时保留传输身份和桌面设备身份。即便 `remoteServeHandler` 已识别 `tailscale_owner`，hostcap 仍须查询该凭据。网络切换只需重新验证同一设备；不能自动改用账号授权。移动端只使用其已支持的路由。

远程调用 `hostcap.request`、`hostcap.guide`、`hostcap.open_settings` 一律返回：

```json
{
  "code": "local_action_required",
  "message": "在运行 Kong Server 的 Mac 上授权这个权限。"
}
```

---

## 11. 错误码

新增：

```text
permission_required
permission_denied
permission_needs_restart
local_action_required
screen_locked
secure_input_active
session_limit
remote_disabled
desktop_identity_required
indicator_unavailable
invalid_ticket
session_expired
target_read_only
control_lease_required
control_lease_conflict
target_not_found
unsupported
```

映射：

| 错误码 | HTTP 或 RPC 状态 | 说明 |
| --- | --- | --- |
| `permission_required` | 403 | Mac 尚未授予系统权限；远端只提示在 Mac 上操作 |
| `permission_denied` | 403 | 已拒绝，需要 guide 或系统设置 |
| `permission_needs_restart` | 409 | 屏幕录制已开启但当前 server 需要重启 |
| `local_action_required` | 403 | 远程不能触发 TCC，需要到 Mac 上操作 |
| `screen_locked` | 409 | Mac 已锁屏 |
| `secure_input_active` | 409 | 安全输入激活，禁止采集或输入 |
| `session_limit` | 429 | 超过并发 session 上限 |
| `remote_disabled` | 403 | 该客户端没有对应远程能力 |
| `desktop_identity_required` | 403 | 缺少独立桌面设备凭据或受管工具来源，不能使用桌面能力 |
| `indicator_unavailable` | 409 | 图形会话、共享状态指示或本机停止入口不可用，远程桌面暂停 |
| `invalid_ticket` | 403 | 媒体票据无效、已消费、已撤销或与当前主体不符 |
| `session_expired` | 410 | 本主体会话的首连期限、重连宽限或时长上限已过，须重新开始 |
| `target_read_only` | 409 | v1 窗口会话只支持观看 |
| `control_lease_required` | 403 | 没有控制租约 |
| `control_lease_conflict` | 409 | 另一个客户端正在控制 |
| `target_not_found` | 404 | display 或 window 已消失 |
| `unsupported` | 501 | 非 macOS 或没有 hostcap |

---

## 12. 二进制流协议

### 12.1 endpoint

```text
GET /api/host/stream?session_id=<session_id>&ticket=<ticket>
Sec-WebSocket-Protocol: kong.hostcap.v1
```

规则：

- 握手必须同时提交一次性 ticket 和独立的连接身份证明。原生客户端发送与控制连接相同的设备专属 Authorization bearer；本机 UI 验证受信 peer，受管工具验证其会话委派。仅带 ticket 的请求、缺少有效身份证明的客户端均拒绝，不把长期设备凭据放入 URL。
- 泛化 `internal/kongd/tickets.go` 的存储，使用 `"hoststream:" + sessionID` 作为资源键。现有 `consume(token, resource)` 只能取回签发时身份。为 hostcap 增加当前主体校验与原子兑现：验证票据未过期且未使用、资源、会话所有者、主体与当前设备授权版本一致，再消费并登记活动流；与撤销互斥，未通过检查不发送像素。票据上限 15 秒，设备权限撤销、会话结束时提前失效。终端流保留自身的认证兼容规则。
- 将路由注册在本地 mux 和 `remoteServeHandler` 的路径表。保留普通远程准入，不能照搬现有 `/api/data?ticket=` 的免 header 逻辑。客户端用 `c.dialTransport(ctx)` 和 `dialWebSocketWithOptions`，独立媒体连接须再次认证；同一套权限检查覆盖 Unix、LAN TLS、Tailnet、QUIC、Relay 和桌面 SSH。
- 两端显式设置 `DisableCompression: true`，保留现有 WebSocket 消息上限。JPEG/H.264 已经过编码。
- 已连通的媒体流连续 `20s` 没有数据时可发送 WebSocket Ping，保持可能经过空闲超时代理的连接。无活跃连接时取消保活，不为静止画面重复编码。

### 12.2 frame envelope

二进制帧：

```text
byte 0      version = 1
byte 1      type: 1=video, 2=audio(预留), 3=control(预留)
byte 2      codec: 1=JPEG, 2=H264_AVCC
byte 3      flags: bit0=keyframe, bit1=config
byte 4..5   header_len uint16 big endian
byte 6..    header JSON UTF-8
rest        payload
```

header 示例：

```json
{
  "session_id": "hcs_...",
  "frame_id": 42,
  "chunk_index": 0,
  "chunk_count": 1,
  "pts_us": 123456,
  "width": 1280,
  "height": 720,
  "scale": 2
}
```

限制：

- 单 chunk payload 最大 64 KiB。流量控制仍依赖有界队列和底层传输的背压。
- header 最大 8 KiB。
- 完整 WebSocket message 不超过现有 `MaxMessageBytes = 1 MiB`。
- 关键帧可以分成多个 chunk。
- 一条媒体连接服务一个查看者会话。服务端给共享编码结果加上该查看者的 `session_id` 和递增的 `frame_id`。客户端在同一会话内按完整帧重组，校验分片索引与数量，单帧重组最多 4 MiB，超限或连接关闭即释放缓冲。
- JPEG 每帧可独立显示。H.264 在首次连接、重连和解码配置变化时均从新配置与可独立解码的 IDR 帧开始。

### 12.3 stream.config

第一条视频帧之前，server 发送一个 text JSON：

```json
{
  "type": "stream.config",
  "session_id": "hcs_...",
  "codec": "h264",
  "width": 1280,
  "height": 720,
  "fps": 15,
  "avcc": "base64-encoded-avcC",
  "preset": "standard"
}
```

JPEG 模式没有 `avcc`。

H.264 新查看者接入时，服务端先发当前编码配置，再发 IDR。当画面静止而已有其他查看者时，编码器可使用相同过滤条件下仍在采集的最新画面强制编码 IDR。客户端缺失参考帧或解码失败时，清空待解码的参考链，通过当前已鉴权的媒体连接发送 `{"type":"stream.request_keyframe","session_id":"hcs_..."}`。服务端只接受本连接自己的会话，合并同一编码器尚未完成的关键帧请求，发出 `stream.config` 和下一帧 IDR 后再继续发送预测帧。若改变分辨率或 `avcC`，先发送新配置，客户端重建解码会话。

### 12.4 输入事件

客户端到 server 用 text JSON：

```json
{
  "type": "input",
  "session_id": "hcs_...",
  "lease_id": "lease_...",
  "seq": 123,
  "events": [
    {"kind": "mouse_move", "x": 0.42, "y": 0.51},
    {"kind": "scroll", "delta_x": 0, "delta_y": -12}
  ]
}
```

控制 RPC 与媒体连接的输入都进入同一套输入处理函数。两种消息都必须携带 `session_id` 和 `lease_id`，服务端按实际连接身份核对会话归属、当前设备控制授权、当前登录桌面的活动租约及安全状态，媒体消息还必须匹配本连接的会话。只读窗口会话不接受输入。

服务端可分别发送以下文本消息（每行是一条独立 WebSocket 消息）。

```jsonl
{"type": "stream.ready", "session_id": "hcs_..."}
{"type": "stream.notice", "code": "secure_input_active"}
{"type": "stream.stats", "fps": 14.8, "dropped": 0, "bytes": 123456}
{"type": "stream.end", "session_id": "hcs_..."}
{"type": "stream.error", "code": "screen_locked", "message": "..."}
```

### 12.5 慢客户端

每个 viewer 有独立的有界队列：

- 最多 4 帧且总计最多 4 MiB，以先达到者为准。队列的单位是完整帧，切片只发生在向该查看者写数据时。
- JPEG 队列满时丢弃旧画面。H.264 队列满或丢失参考帧时，丢弃该查看者尚未发送的预测帧，按 §12.3 请求 IDR。该查看者从新配置和 IDR 恢复。
- 进入等待 IDR 状态后，连续 2 秒仍无法送出可解码的关键帧则关闭该连接。新接入或重连期间，同一目标的其他查看者可继续接收。
- 采集和编码永远不等待某个 viewer。

---

## 13. ScreenCaptureKit 实现

### 13.1 快照

`hostcap.capture.start` 的 `mode=snapshot` 先返回待连接会话。远程连接完成 §12.1 的二次鉴权、本机共享指示器和停止入口就绪后，才能实际采集和交付首帧。

1. `SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: true)`。
2. 按 target 找 display 或 window。
3. macOS 14+ 用 `SCScreenshotManager.captureImage(contentFilter:configuration:)`。
4. macOS 13 可从配置相同的活动采集源取下一完整帧，也可启动一次性 `SCStream`。取帧完成后释放这次订阅。
5. 输出 JPEG，质量默认 0.8，最长边不超过 2048。
6. 帧只在内存和 WebSocket 中传输。快照会话发送一帧即结束，实时查看者持有的采集源和编码器继续工作。

### 13.2 实时流

```swift
let filter = SCContentFilter(display: display, excludingWindows: windows)
let config = SCStreamConfiguration()
config.width = width
config.height = height
config.minimumFrameInterval = CMTime(value: 1, timescale: CMTimeScale(fps))
config.queueDepth = 3
config.showsCursor = showCursor
config.capturesAudio = false
config.pixelFormat = kCVPixelFormatType_420YpCbCr8BiPlanarFullRange

let stream = SCStream(filter: filter, configuration: config, delegate: self)
try stream.addStreamOutput(self, type: .screen, sampleHandlerQueue: queue)
try await stream.startCapture()
```

`SCStreamOutput` 收到 `CMSampleBuffer` 后：

- 从 `CVPixelBuffer` 读图像。
- JPEG 模式直接压缩。
- H.264 模式送 `VTCompressionSession`。
- 采集队列和编码队列分离，避免编码阻塞采集。

### 13.3 H.264 参数

推荐：

- H.264 baseline 或 main profile，优先兼容旧 iPad。
- 禁止 B 帧。
- `kVTCompressionPropertyKey_RealTime = true`。
- `AllowFrameReordering = false`。
- 关键帧间隔 2 秒。
- 无帧重排，低延迟。
- 输出长度前缀的 AVCC sample，把 SPS/PPS 放在 `stream.config.avcc` 的 AVCDecoderConfigurationRecord 中。编码器应接受 §12.3 的强制 IDR 请求。采集、编码资源释放时一并清空画面和参数缓存。

### 13.4 质量档位

| preset | 分辨率 | 帧率 | 码率 | 用途 |
| --- | --- | --- | --- | --- |
| `thumbnail` | 最长边 480 | 2 fps | JPEG | Agent 看一眼屏幕 |
| `snapshot` | 最长边 2048 | 1 帧 | JPEG | 截图和诊断 |
| `standard` | 1280x720 | 15 fps | 2.5 Mbps | iPad / Tailnet |
| `high` | 最高 1920x1200 | 30 fps | 6 Mbps | 局域网 |

server 按调用者和网络裁剪档位，客户端不能无限要求高码率。

### 13.5 共享采集

每个查看者获得独立的 `session_id`、所有者、票据、队列和停止操作。服务端分别决定能否复用采集源和编码输出。

| 资源 | 匹配条件 | 释放时机 |
| --- | --- | --- |
| 采集源 `captureKey` | 同一登录桌面、目标类型及 ID、裁切区域、窗口过滤规则及生效的排除项、光标策略，以及相同的实际原始输出尺寸、像素格式和采样帧率 | 最后一个使用此源的订阅离开时立即停止 `SCStream`，清除原始帧 |
| 编码输出 `encodeKey` | 同一采集源、codec、实际宽高、帧率、码率或 JPEG 质量、编码档位相同 | 最后一个需要此编码输出的订阅离开时立即释放编码器和缓存 |
| 查看者会话 | 属于一个调用者和一次 `capture.start`。独立核对当前授权与会话参数 | 快照单帧完成即结束；实时查看者断线立即退订，释放控制租约并清空传输队列 |

先把请求转换成实际配置，再查找可复用资源；精确匹配不了时创建独立资源或明确拒绝配置。若排除特定应用或窗口的规则变化，先暂停受影响的源并丢弃待发旧帧，应用新的过滤条件后再恢复。终端同时请求“隐藏 Kong 的 JPEG”和 iPad 请求“包含 Kong 的 H.264”时，两条路径各按自己的规则产出画面。相同配置下，关闭 A 的会话不影响 B。

首次建连最多等待 15 秒，此时只保留请求元数据；最后一个查看者离开后立即停止采集、编码和缓存。普通实时断线可保留该查看者的会话元数据 5 秒，供原设备重新鉴权并兑换新票。宽限期不延长、不保留像素或控制租约；过期后需重新调用 `capture.start`。撤权、锁屏、安全输入或本机停止共享时立即结束相应会话并作废票据。

---

## 14. 辅助功能与输入

### 14.1 AX 树

使用：

```swift
AXUIElementCreateApplication(pid)
AXUIElementCopyAttributeValue(element, kAXWindowsAttribute, &value)
AXUIElementCopyAttributeValue(element, kAXChildrenAttribute, &value)
```

读取属性：

```text
kAXRoleAttribute
kAXSubroleAttribute
kAXTitleAttribute
kAXValueAttribute
kAXDescriptionAttribute
kAXPositionAttribute
kAXSizeAttribute
kAXFocusedAttribute
kAXEnabledAttribute
```

限制：

- 最大深度 12。
- 最大节点数 2000。
- 单节点文本最多 4096 字符。
- 安全输入框、密码框、系统授权窗口的值返回 `••••`。
- 元素 ID 不暴露底层指针。
- 元素 ID 只在当前 session 和控制租约内有效。

### 14.2 动作

只允许：

```text
press
show_menu
raise
confirm
cancel
increment
decrement
pick
```

服务端只接受白名单动作。执行动作前重新解析元素所属窗口和进程、验证安全状态，并确认元素仍属于本会话和租约。若目标消失、焦点转移到受保护界面或无法判定归属，拒绝该动作，不换用坐标点击。

### 14.3 鼠标和键盘

使用 `CGEvent`：

- `CGEventSource(stateID: .hidSystemState)`
- `CGEventPost(.cghidEventTap, event)`
- v1 仅允许在显示器会话内申请控制。客户端先去掉视图缩放和留白；服务端按会话绑定的显示器及其当前全局逻辑边界（含原点偏移）换算归一化坐标。解码像素宽高不作为系统事件坐标。显示器消失或配置过期时停止输入，等待重新选择目标。窗口会话只提供画面和本地视口操作。
- 发送每项操作前校验命中窗口及进程，键盘操作还需校验当前焦点。点击后焦点可能变化，后续按键需要重新检查。保护系统授权、主机授权管理界面及本机停止入口；目标位于许可显示器外、被受保护窗口覆盖或无法确认时拒绝事件。
- 键盘使用固定 key map。
- 文本输入用 `CGEventKeyboardSetUnicodeString`。
- 组合键通过 modifiers flag 传递。

### 14.4 控制器租约

一次登录的图形桌面共享一套键盘、指针和焦点。该桌面允许多人同时观看，最多一个控制者，范围覆盖所有显示器和所有启用 hostcap 的 server endpoint。

1. 调用者以自己的活动显示器会话申请 `hostcap.control.acquire {session_id}`。服务端校验设备身份、当前查看与控制授权、TCC、图形会话和本机停止入口，窗口会话保持只读。
2. 获取该图形登录会话专属的系统互斥后才返回 `lease_id`。多个 endpoint 使用相同的互斥键，例如按用户及图形登录会话 ID 命名的本地文件锁，由内核在进程退出时释放；仅使用每个进程的 map 无法保证独占。第二个控制者收到 `control_lease_conflict`。
3. 两条输入通道和全部 AX 请求都携带 `session_id`、`lease_id`。逐次检查当前授权、会话所有者、登录桌面与有效租约，远程只读会话拒绝操作。受信本机界面可结束现有租约。
4. 建立指示器和可用的本机停止入口后才能交付首个远程动作。30 秒无控制活动、查看者断线、撤权、显式释放或本机停止时立即终止租约。
5. 停止接收输入，丢弃待发动作，由服务端释放该租约尚按下的键和鼠标按钮，再释放系统互斥，避免误释放后一个控制者的输入。所有者重连后须重新申请控制权。

### 14.5 安全边界

永久禁止：

- 控制 System Settings 的权限开关。
- 控制 SecurityAgent、TCC 授权弹窗、密码输入框。
- 读取安全输入框的值。
- 在锁屏、安全输入激活或无法确认桌面安全状态时继续采集或输入。
- 让远程客户端触发 TCC 弹窗。
- 让远程客户端修改 hostcap settings。

锁屏通知用于及时停止。首次采集、交付第一帧及输入执行前检查当前锁屏和安全输入状态；活动期间持续检查状态变化，避免错过订阅前已经发生的锁屏。在锁屏、安全输入激活时，停止该桌面采集和输入，关闭流、清空待发像素、作废票据并释放租约。连接可用时通知客户端原因，客户端立即清除画面。恢复后由用户显式建立新会话。

远程共享须保持由 Server 提供的本机可见指示器和停止入口。从首次采集或远程动作前开始验证，两者失效时立即终止受影响的远程会话，执行相同的清理流程；终端与 Agent 可以继续工作。锁屏、安全输入或停止入口异常均不适用普通断线的 5 秒宽限。

---

## 15. 会话、配置与审计

### 15.1 session

```go
type hostCapSession struct {
    ID           string
    Owner        HostCapSubject // 已验证的本机 UI、独立桌面设备或该来源委派的工具会话
    Target       CaptureTarget
    Mode         CaptureMode
    Codec        Codec
    Width        int
    Height       int
    FPS          int
    CreatedAt    time.Time
    LastActivity time.Time
    State        string // pending, connected, reconnecting, closed
    ExpiresAt    time.Time
    LeaseID      string
}
```

限制：

- 每个调用主体最多 4 个 session；受管工具同时计入其原始主体限额。
- 单 server 最多 16 个 session。
- live session 默认最长 60 分钟。
- `pending` 从 `capture.start` 起最多等首个媒体连接 15 秒。此时不持有采集资源。首连超时关闭会话并作废所有票据。
- `connected` 只允许一个已验证的查看连接。不同查看者创建独立会话，符合第 13.5 节条件时共用底层采集或编码。停掉一个人的会话只减少相应订阅。
- live 连接正常掉线进入 `reconnecting`。立即释放租约、清空该查看者队列并解除订阅；最后一个订阅离开时立即停采集和编码。只保留会话元数据 5 秒，同主体可在此期间重新签票连接；超时后返回 `session_expired`，先重新 `capture.start`。快速重连也需重新取得控制租约。
- snapshot 发出一帧即结束。明确停止、撤销查看、锁屏、安全输入、指示器丢失或停服也直接进入 `closed`，没有重连宽限。

### 15.2 配置

存储：

```text
<StateDir>/hostcap.json
```

权限 `0600`。

```json
{
  "allow_local_screen_view": true,
  "max_session_minutes": 60,
  "audit_retention_days": 14,
  "prompted_identities": {}
}
```

本机常规设置和引导历史可按 StateDir 保存。设备授权单独存入对应 endpoint 的 `<ServerDir>/paired-clients.json`。扩展现有 `pairedCredential`，记录凭据用途（普通连接或桌面专属）、不可变的 `desktop_device_id`、两项能力及授权版本。签发桌面专属凭据时创建绑定；普通凭据、Mesh、旧数据缺字段时两项能力均为 false。UI 连接名、设备名称、Tailscale 账号均不作匹配键。公开摘要的新增字段如下：

```go
type PairedClientSummary struct {
    ID                 string `json:"id"`
    Label              string `json:"label"`
    CreatedAt          time.Time `json:"created_at"`
    DesktopDeviceID    string `json:"desktop_device_id,omitempty"`
    HostScreenView     bool   `json:"host_screen_view"`
    HostDesktopControl bool   `json:"host_desktop_control"`
}
```

`hostcap.device.set_permissions` 和现有解除配对入口共用授权更新与撤销逻辑。成功应答前，服务端须持久化变更、更新授权版本、使未兑换的旧票失效，并执行第 9.8 节的停流或释放控制操作。桌面凭据轮换、解绑或重新配对均不能恢复旧会话。授权更新和媒体登记按主体同步；另一个网络路由上的活动流也须同时处理。

### 15.3 审计

存储：

```text
<StateDir>/hostcap-audit.jsonl
```

权限 `0600`，单文件 10 MiB，最多 3 个文件，同时遵守配置的按日保留期限。

记录：

```json
{
  "ts": "2026-11-19T19:00:00+08:00",
  "event": "capture.start",
  "principal_kind": "desktop_device",
  "desktop_device_id": "dd_...",
  "session_id": "hcs_...",
  "target": "display:1",
  "result": "ok"
}
```

不记录：

- 像素内容。
- 截图路径。
- 输入文本。
- 剪贴板内容。
- 密码或安全字段值。
- 桌面凭据、工具委派凭据、ticket 和完整流 URL。对委派操作只记录原始设备及工具会话的非秘密标识，跨路由保留同一个设备标识。

---

## 16. 客户端与本机停止入口

### 16.1 Mac 设置页

在 `Settings > Devices` 的“本机服务”下列出“屏幕录制”和“辅助功能”。每行分别显示 Kong Server 报告的系统授权状态与功能是否就绪。打开页面只做被动查询。用户在 Mac 上点击授权或打开设置，由受信的本机界面按 §9.2 和 §10 执行确认，再由 Server 调用 `permissionflow`。需要重启时，同时显示会受到影响的任务、查看者和控制者；等待空闲或由本机用户确认中断。

“已配对设备”只对完成桌面身份登记的设备显示“允许查看屏幕”和“允许控制桌面”。普通配对或同账号发现的设备显示“需要单独配对以使用桌面共享”。设备名称用于展示，操作绑定 `desktop_device_id`。关闭查看权限结束该设备的观看和控制，单独关闭控制权限释放其租约，保留仍有权观看的会话。每次操作完成后刷新显示服务端实际结果。

### 16.2 Server 菜单栏与停止共享

图标属于 `Kong Server.app`。空闲时隐藏。有远程查看者请求订阅时，Server 在本机图形会话中建立状态项，显示查看者、控制者和“立即停止共享与控制”。本机停止动作必须可以执行，随后才允许交付媒体和执行控制。普通状态查询不显示图标。关闭主 `Kong.app` 后仍能用同一入口停止共享。

用户点击停止时，Server 先停止交付并释放输入，再使当前会话、票据和重连资格失效，最后移除状态项。客户端把此次停止视为用户明确的终止，不自动重连。图形会话或停止入口丢失时执行相同的终止流程。设备授权开关保留，后续主动发起新的会话时重新检查。

### 16.3 iPad、iPhone 与另一台 Mac

远端在“我的设备”下选择 Mac 后，先显示这台 Mac 的授权状态及本设备的查看、控制权限。缺少系统授权时提示“请在这台 Mac 上为 Kong Server 开启权限”。缺少设备授权时提示“请在这台 Mac 上允许此设备查看屏幕”。任一状态未知时保持相应操作不可用。窗口目标提供“查看”，显示器目标在观看会话就绪且具备控制权限时提供“请求控制”。

---

## 17. iPad / iOS 纯客户端

### 17.1 连接

复用现有：

- `kong.control.v1`
- `kong.terminal.v1`
- LAN / Tailscale / P2P / relay 的 endpoint 选择
- 控制面的连接选择及已有配对功能
- `ClientOptions.CustomDial` / `P2PDial`

新增：

```go
func (c *Client) DialHostStream(ctx context.Context, sessionID, ticket string) (*HostStreamConn, error)
```

该方法通过现有传输连接 `/api/host/stream`，协商 `kong.hostcap.v1`。桌面设备凭据按主机保存在此客户端本机的非同步凭据存储。远端控制面和媒体握手均提交该设备的凭据；媒体握手同时提交会话的一次性票据。服务端由验证过的凭据解析 `desktop_device_id`，核对此设备仍获授权且拥有该会话，再消费票据。新设备首次使用时需完成独立绑定并由主机用户授权。

iCloud Mesh 和 Tailscale 账号身份用于发现与连通。多台同账号设备分别绑定；从局域网切到 Tailnet、P2P 或 Relay 后，客户端仍在媒体握手的 `Authorization: Bearer …` 头提供原设备的独立凭据。设备 A 换路可继续查看；只有共享连接凭据的设备 B 无法兑换 A 的票或获得画面。

### 17.2 iPad 自己的权限

只申请：

- `NSCameraUsageDescription`：扫码配对。
- `NSMicrophoneUsageDescription`：语音消息。
- `NSPhotoLibraryUsageDescription`：照片附件。
- `NSLocalNetworkUsageDescription`：连接局域网 Mac。
- `NSBonjourServices`：`_kong._tcp`。

iPad 不申请：

- macOS Screen Recording。
- macOS Accessibility。
- macOS Input Monitoring。

### 17.3 远程显示

客户端解码与渲染同时服务 **iPad / iPhone** 与 **另一台 Mac 上的 `Kong.app`**（经 `serverHub` 连接远端主机）：

- `snapshot` / 低帧率 JPEG 模式：直接解码为纯 Go `*ui.Bitmap`，通过 `ui.Image` 渲染，零额外原生视图开销。
- `live` H.264 模式由跨 macOS/iOS 的 `internal/remoteview` 在收到 `stream.config` 和 IDR 后开始解码。给 `VTDecompressionSession` 传入 MyGo `NativeTexture.pixelBufferAttributes` 指定的 BGRA、Metal 兼容、IOSurface 支持的输出配置，实际格式兼容时才用 `tex.present(pixelBuffer)` 上屏。若实际输出是双平面 NV12，须先转换成兼容纹理或用支持该格式的原生显示层。验收用彩色画面核对通道、方向及黑边。
- 断线、撤权、应用进入后台或主机因安全状态结束会话时，立即遮蔽并清空最后一帧，释放纹理与解码缓冲。仅在新一轮鉴权成功并收到可解码画面后恢复显示。

### 17.4 手势映射

默认：

- 单指轻点：左键单击。
- 长按：右键。
- 双指上下滑：滚轮。
- 单指拖动：拖拽。
- 硬件键盘：发送键盘事件。
- 修饰键条：Cmd / Option / Ctrl / Shift。

观看模式的手势仅操作本地视口。显示器会话获得有效控制租约后才显示远程输入工具，手势坐标去掉缩放和画面留白后依据当前显示器转换，以上映射此时才生效。窗口会话始终只读；断线、租约失效或切换目标时立即退出控制模式。

### 17.5 前后台

- iPad 进入后台时释放控制权，关闭桌面媒体连接并遮蔽画面，使系统切换器快照也不会保留桌面内容。远程主机立即退订该查看者，最后一个查看者离开时停止采集和编码。
- 普通断线或应用回前台时，若原登录桌面和设备授权仍然有效，可在 5 秒元数据宽限期内为原会话请求新票，重新执行 §12.1 的媒体握手；超时或会话已过期时重新 `capture.start`。首次建立会话只等待握手 15 秒，时限内没有查看者就结束。重连成功后重新获取编码配置，控制权须显式重新申请。
- 对撤权、锁屏、安全输入、本机停止或停止入口失效，立即清除旧会话与票据。返回相应原因并留在停止状态，恢复且用户重新开始后再建会话。网络中断后客户端若无法区分过期与本机明确停止，也应由用户重新开始。

---

## 18. 构建、签名与打包

### 18.1 允许提供主机桌面的构建

发行版和日常安装版使用同一个预签名 `Kong Server.app`。由构建流程设置 `CFBundleIdentifier=app.kong.server`、`CFBundleExecutable=kong`、`CFBundlePackageType=APPL`、`CFBundleDisplayName=Kong Server`、`CFBundleIconFile=AppIcon.icns`、`LSUIElement=true` 和 `NSPrincipalClass=NSApplication`，并声明 `NSLocalNetworkUsageDescription` 与 `NSBonjourServices=["_kong._tcp"]`。动态生成的 LaunchAgent 必须把 `AssociatedBundleIdentifiers` 设置为实际宿主 `.app` 的 `CFBundleIdentifier`：默认发行版是 `app.kong`，自定义 `--bundle-id` 构建使用该自定义标识，不能硬编码或使用 `app.kong.server`。这样 macOS 才会把局域网等隐私决定记录到安装这个 agent 的主 App，而不是按后台进程重新询问；独立归档没有宿主 App 时不得伪造一个不存在的关联。helper 内同时交付以下文件。

```text
Kong Server.app/Contents/
  MacOS/kong
  Frameworks/libHostcap.dylib
  Resources/libghostty-vt.dylib
  Resources/AppIcon.icns
  Info.plist
```

构建、安装和 staging 分别核对图标实物、主程序和适用于目标架构的动态库。发布和 daily 检查失败时保留上一个合格版本。实际启用远程桌面还须处在登录用户的图形会话，且本机共享指示器和停止入口可用（第 16.2 节）。仅签名合格不能代替这两项运行时检查。

### 18.2 原生库加载

从**实际运行的已验证 helper** 解析不可变版本目录，取其 `Contents/Frameworks/libHostcap.dylib`。MyGo FFI 会优先读取 `MYGO_NATIVE_HOSTCAP`。启动受信 helper 时由 Kong 将它设置为该版本包内的规范化绝对路径，屏蔽继承的外部覆盖值。CLI、slot、开发缓存和在更新时可能改指的软链都不能用来选择生产桌面库。缺库或架构错误要在候选版本就绪检查时报告。

### 18.3 宿主 App 的构建脚本

- `script/build-creation-bundle.sh` 目前单独编译 `./cmd/kong`，只在其 Go 依赖目录的第一层计算 `SERVER_DOMAIN_SHA`。将 hostcap 的 `swift/Package.swift`、`swift/Sources/**`、生成的 Go 绑定和实际参与该 helper 构建的模块描述纳入确定性哈希，排除 `.build` 等构建产物。UI-only 改动保留原来的 server hash。
- 在 Mac 的隔离构建目录生成并检查模块。开发机可用 `go tool mygo native check internal/hostcap` 和 `go tool mygo native build -target host -lang swift internal/hostcap`。按仓库锁定的 MyGo，`-target host` 为本机调试构建。发行构建用 `go tool mygo native build -target darwin-arm64,darwin-amd64 -lang swift internal/hostcap`，从该次构建产生或按源哈希复用的 universal 发行归档中取库，校验目标架构后再组装 bundle。不要把调试库、发布归档本身或上一次目录中的任意 dylib 复制进 helper。
- 保持宿主内嵌位置 `Kong.app/Contents/Resources/KongServer/Kong Server.app`。`cmd/kong-host` 可传入 `KONG_HOST_BUNDLE_PATH` 以定位工厂资源。此值只用于查找，候选包还要通过 第 18.6 节 的校验。
- 先签包内库与主程序，再签 helper 和外层宿主。发布、daily 安装、staging 对同一份已签 bundle 核验。`script/install-daily.py` 继续通过内置更新流程与已运行的 server 协调切换。

### 18.4 独立安装与 SSH

保留 `bin/kong` 及 Linux 归档的现有布局。支持桌面的两个 Darwin 归档还须在根目录包含完整、已签名且架构匹配的 `Kong Server.app`。`script/build-server-tarballs.sh` 和 `internal/kongd/sshtunnel/install.go` 一起修改，保留 `~/.local/share/kong/bin/kong` 的 CLI 入口，让 `server start` 能发现同一发行目录中的预签包并走 第 18.5 节。远端安装不依赖目标 Mac 持有签名私钥。

解包或更新失败要保留已安装的可用版本。SSH 安装脚本应遵守 第 19.2 节 的忙碌检查，不能忽略 `server stop` 的拒绝并继续切换。远端只有裸 CLI、旧版归档或 headless 会话时，终端、Agent 及连接功能继续可用，桌面状态说明不可用原因。远程安装动作本身不触发系统授权。

### 18.5 Staging 与 Creation Mode

`stagePrebuiltServerHelperBundle` 对合格的候选包先验签，使用 `ditto` 原样复制到不可变版本目录并验证复制后的内容。`prebuiltServerHelperApp` 目前只识别宿主 `Contents/Helpers/kong`，应同时识别 第 18.4 节 的受支持安装布局。版本写入完成只表示可以试启动。激活责任在 第 18.7 节。

UI-only 的 Creation slot 继续使用工厂 helper。涉及 server 域的 slot 使用该 slot 的 server 运行原有终端与 Agent。只要该构建不满足 第 18.6 节，桌面能力就保持不可用，界面可引导切回工厂版本。运行时不索取发布者证书、不替生产 helper 临时签名。裸 CLI / slot 延续原有启动和终端库定位。需要测试未签名桌面代码时使用隔离 StateDir 和 fake backend，真实 TCC 验收用受信签名的 VM 构建。

在 `internal/creation/patchstack.go` 的 `IsForbiddenRepoPath` 中保护 hostcap、remoteview 原生源码和绑定，离线工具链继续按现状工作。在 `MatchesServerDomain` 登记 `internal/hostcap/`、`internal/hostcapsvc/`、`internal/serverui/` 的 server 依赖。`internal/remoteview/` 属于客户端，不应仅因改动它就重启 server。

### 18.6 代码身份与权限

校验应同时覆盖签名有效性、`app.kong.server` 标识、发行配置指定的 Developer ID Application 团队及签名要求、Hardened Runtime、发行时间戳和嵌套代码。单凭 `codesign --verify` 成功或读到一个团队字符串，都不足以把候选识别为可提供桌面的生产 helper。受信版本的升级测试需比较旧版和候选新版的 designated requirement，允许新版 cdhash 变化。最终可用性由运行中的 helper 调用 `permissionflow.Check` 及授权后的功能验证确定。

### 18.7 每个 endpoint 的激活、回滚和版本清理

- **目录约定**。不可变包共用仓库位置为 `<StateDir>/KongServer/Versions/<tag>/Kong Server.app`（仅用于校验、缓存与回滚源，不直接执行）。`Config.ServerDir()` 按 endpoint 隔离，`<ServerDir>/Kong Server.app` 必须是**真实 `.app` 目录**（通过 `ditto`/APFS clone 物化并同卷 `RENAME_SWAP` 原子交换，绝不使用指向 `Versions/<tag>` 的软链），否则 macOS `execve`/`proc_pidpath` 会解引用软链到带哈希的 `Versions/<tag>`，导致 Local Network Privacy 每次更新都按新路径重新弹窗。试启动、正式 launchd job、`MYGO_NATIVE_*` 库路径及 `GuideOptions.App` 全部指向 `<ServerDir>/Kong Server.app`。历史安装若仍为软链，在停机切换或同版本启动时原地迁移为真实目录。
- **记录与验证**。在 `<ServerDir>/helper-activation.json` 原子保存该 endpoint 的 `active`、`previous` 和更新中的 `pending` 版本引用，在包外同级 `<ServerDir>/.helper-bundle-tag` 记录当前物化版本（绝不写入 `.app` 内部以保持代码签名密封）。沿用 endpoint 的 start 锁串行安排切换。候选先写入共享版本目录并登记 `pending`。按 §19.2 取得切换资格、停止旧实例并确认释放 socket 后，先把候选克隆并用 `RENAME_SWAP` 原子交换进 `<ServerDir>/Kong Server.app`（旧目录保留在同级备份中），调用 `lsregister -f <ServerDir>/Kong Server.app` 刷新固定路径的 Mach-O UUID 登记，随后直接从固定路径 `<ServerDir>/Kong Server.app/Contents/MacOS/kong` 启动临时试跑 job（关闭 KeepAlive）。旧实例退出到正式 job 就绪之间会短暂中断该 endpoint。仅允许启动探测。不得在试启动期间接收新的用户会话。核实实际进程、endpoint、StateDir、实例 ID、版本标签/源哈希和正常控制面响应。桌面发行包还须验证原生库可加载。收到 ready FIFO、旧进程返回 Running 或预先取得 TCC 都不足以判定该候选成功。
- **提交或恢复**。候选就绪后按正常退出流程结束临时 job，按配置的 KeepAlive 安装正式 job，重新验证运行身份和就绪状态，再提交 `active=候选`、`previous=原活动版`、清除 `pending` 并删除同级旧备份目录。任一步失败时停止本次试启动/正式候选，用 `RENAME_SWAP` 将同级旧备份原子换回 `<ServerDir>/Kong Server.app`（或从 `Versions/<previous>` 重新物化），刷新固定路径 LaunchServices 登记、恢复 job 配置并验证旧版就绪。同时报告原始失败和回滚结果。若是首次安装且没有旧版，删除 `<ServerDir>/Kong Server.app`、清除失败的 job 并明确返回未启动。进程在切换期间退出时，下次开始先检查 `pending` 与实际 job，已满足提交条件就完成提交，其余情形恢复最后一个已提交版本。禁止让失败的候选通过 KeepAlive 反复重启。
- **按引用清理**。在同一 StateDir 内，版本发布、修改或移除引用与 GC 共用短时版本目录锁。不在持有该锁时等待进程启动。GC 在成功切换后批量收集所有 endpoint 的 `active/previous/pending`、实际运行进程、已登记 launchd job 对不可变版本的引用和仍在迁移的旧启动配置。只处理 manifest 合法且无任何引用的版本。引用无法识别或读不到时跳过本次删除。保留量按全体引用计算。只清理 Kong 确认拥有的文件，删除历史包不需要修改系统 TCC。历史 job 迁移限于已确认归属的 endpoint，不能按 label 前缀批量注销。

---

## 19. 迁移方案

### 19.1 既有安装与迁移起点

第 2 节记录的是 2026-11-19 的一次检查。当时的 helper 已有 Developer ID 和图标，历史 TCC 中仍能看到旧 ad-hoc 身份。是否需要再授权取决于登录用户、当前 helper 代码身份及系统实际判断。以已有 endpoint 的运行记录、job 及其可执行包核实原版本，建立 `active`。不能从最后改写的全局 `Current` 推断各 endpoint 的活动版。无法可靠识别的旧版本先保留。

### 19.2 切换与重启条件

1. 更新器先下载、验签并预备候选包，旧服务继续运行。GUI、CLI、SSH 安装与服务端停机 RPC 共用服务端报告的忙碌状态，至少包含活动 Agent turn、有效屏幕订阅与控制租约。保留既有的客户端和其他活动检查。任一项活跃时显示中断对象并延后自动重启。显式确认立即重启时先结束桌面流、释放租约及按键。自动重启必须由 server 接收停机请求时再次核对，阻止状态查询后新建会话造成误停。
2. 等待空闲或取得明确确认后，按 第 18.7 节 试启动及提交。更新结果报告本 endpoint 和最终实际运行的版本。失败时单独报告回滚结果。第一次引入桌面能力时，旧 server 缺少新状态字段，客户端按其协商的 feature 处理。不能将一个宣称支持 hostcap 但状态未知的服务视为空闲。
3. 本机用户打开权限页时先被动查询。确需授权才由用户在受信本机界面发起，由 server 执行授权请求或设置引导。若系统要求重启才能生效，则按同一忙碌检查重启并复查功能。iPad 可以显示 Mac 的状态和本机操作提示。
4. VM 验收分别覆盖干净安装、历史 ad-hoc 转发行签名、同签名要求下 A→B 常规升级、两个 endpoint 各用不同版本、候选启动失败后的回滚，以及零 Agent turn 但 iPad 正在共享时自动重启被延后。记录升级前后实际运行版本、被动权限状态及功能结果。弹窗次数由实际环境记录。

### 19.3 历史权限条目

新产品路径不依赖 `app.kong` 的历史录屏或辅助功能记录。用户可以在系统设置中自行决定是否整理旧条目。安装、升级、回滚和 GC 均不写入 TCC 数据库，也不以清除记录或重启 `tccd` 作为迁移步骤。

---

## 20. 开发验收

以下是实现后必须取得的结果。第 1 组用模拟设备、可控时钟、界面状态和采集后端验证授权行为。真实 TCC 弹窗、拒绝恢复和首启只在通过 `cua-pool` 租用的隔离 macOS VM 上测试。

### 20.1 身份、撤权与恢复

| 场景 | 操作 | 通过条件 |
| --- | --- | --- |
| 同账号的两台 iPad | A、B 均可用 iCloud Mesh 连接同一 Mac。分别完成独立桌面配对，只给 A 查看权。A 从 LAN 切到同账号 Tailnet，B 也尝试查看 | A 换路后继续使用原 `desktop_device_id`。B 和仅持 Mesh 凭据的客户端均拿不到画面和窗口信息。A 也不能执行 AX 或输入 |
| 媒体票据 | B 带自己的凭据和 A 的票连接；A 带正确凭据、过期票或已经消费的票连接；仅持票据连接 | 全部拒绝，零像素输出。正确身份、正确会话、有效一次票只成功一次。既有终端票行为保持兼容 |
| 设备撤销 | A 正在看屏，再为 A 建一个待连接会话并保留未兑票。在 Mac 撤销 A，同时尝试兑换、重连和取帧 | 成功应答后 A 的流已关闭，队列已清空，旧票和控制权失效，跨路由重连被拒。给 B 单独授权后，撤销 A 不影响 B |
| 只撤控制 | A 已获两项授权并按住一个修饰键，本机只关闭控制 | 抬键、释放租约、作废 AX 元素和待发输入；A 继续获准观看 |
| 工具与本机操作 | 从受管本地工具、远端发起的 Agent、换过写入者的 PTY、SSH 转接及插件调用；对照本机设置页真实用户动作 | 各来源只取得 §10 对应权限。无法验证来源的调用不能使用桌面；远端、脚本或 CLI 不能弹授权框或改设备开关 |
| 本机指示器 | 模拟指示器创建失败、第一帧前失效、共享中失效及本机点击停止 | 创建失败时采集及输入计数为零；失效或手动停止后不再交付画面，清队列、票据和按键，终端仍可用 |
| 登录桌面互斥 | 在同一登录桌面的两个显示器、两个 endpoint 上并发申请控制；对窗口会话也申请一次 | 显示器会话只有一个成功，另一请求得到 `control_lease_conflict`；窗口返回 `target_read_only`。RPC 与媒体输入均拒绝错误的会话、租约或所有者 |
| 首连与断线 | 控制时断线，分别在 5 秒内、5 秒后、首连等待 15 秒后尝试使用同一会话 | 断线即释放控制；最后一个订阅离开即停原生采集。宽限内同主体可用新票重连，超时重新 start。锁屏、撤权及本机停止直接作废会话 |

### 20.2 媒体和客户端

- 用 fake backend 运行真实 control/媒体握手，核对要求独立凭据的路径在本地 mux、远端白名单、Tailscale owner 优先路径和 SSH 转接上一致。原生客户端的 LAN、Tailnet、P2P 和 Relay 分别完成一次认证握手及首帧。iOS 使用已支持的路由。
- 在同一显示器同时发起“排除 Kong 的 JPEG 截图”和“包含 Kong 的 H.264 实时流”，交换启动顺序。分别核对像素中窗口可见性、光标、编码类型、实际分辨率。相同配置的两名查看者可共享资源，结束快照或撤掉其中一名查看者不影响另一人。
- 检查 64 KiB 分片的边界、越界和重组上限。接收者丢失参考帧、静态桌面新订阅、解码器重建和网络切换时，都能从 `stream.config` 和独立关键帧恢复。慢查看者不会阻塞另一设备，最后一个查看者离开后采集和编码计数归零。
- 在 iPad 上检查彩色画面的颜色、方向、缩放、留白和黑边。观看窗口时触控仅操作本地视口；取得显示器控制租约后，负原点多显示器与 Retina 缩放下的操作落在预期位置。后台、撤权或停流后，屏幕与系统切换器均遮蔽旧画面。
- 验证 H.264 720p/15 fps 连续观看 5 分钟，记录实际设备、协商格式、发送/显示帧数、丢帧、内存和断线恢复结果。模拟器结果与真机解码结果分开记录。

### 20.3 原生权限与升级

- 在干净 VM 安装隔离签名包。冷启动和打开设置保持静默。本机点击授权后，验证系统识别 `app.kong.server`，拒绝后可引导到当前 helper，再验证实际截图及受控测试 App 上的 AX 操作。依据系统返回的就绪状态决定是否需要重启。
- 分享期间关闭主 `Kong.app`，仍能从 Server 停止共享。验证首帧前已锁屏、运行中进入安全输入、本机停止入口失效，均停止远程采集与输入。用测试 App 验证普通点击、滚动、释放按键及受保护目标拒绝；用含中文、引号和长值的大型 AX 树验证 native 绑定可生成、RPC 截断后仍为完整 JSON 且未超过消息上限；物理机不参与 TCC 或首次弹窗测试。
- 在隔离 StateDir 下按 §18.7、§19.2 执行双 endpoint 升级。注入候选启动失败、提交前中断、正式 job 健康检查失败；原健康版本可恢复，另一实例可继续服务，被引用的版本仍在。未完成恢复时不执行 GC。
- 执行“0 个 Agent turn、1 个 iPad 查看订阅”及“有控制租约”两种升级用例。客户端、CLI、SSH 安装及服务端自动路径均延后重启；最后一个占用释放后重新判定。验证 idle 检查与停止之间新建订阅的竞态。
- 分别验证宿主正式包、独立签名 Mac 发行包和复用工厂 helper 的 UI-only 自编辑槽。在签名不合格或无图形会话的单独用例中，桌面能力报告不可用，基础服务仍可启动。旧 ad-hoc 迁移与同一代码身份升级分别在 VM 记录检查结果。

### 20.4 项目检查

Go 用例为每个 server 显式传入隔离的 `StateDir`（例如 `t.TempDir()`）和对应 endpoint。开发环境先清除继承的服务发现变量，再运行受影响的测试。

```sh
env -u KONG_SERVER_SOCK -u KONG_SERVER -u KONG_STATE_DIR ./script/test.sh ./internal/kongd -run 'HostCap|Hostcap' -count=1
go tool mygo vet .
```

后续分组按变更补测 `internal/servercli`、`internal/termsvc`、`internal/agentsvc`、根包 UI 和升级路径。涉及 Swift 原生模块时执行 `go tool mygo native check internal/hostcap` 和相应的 remoteview 检查；涉及 UI 文案时执行 `go tool mygo i18n check .`、`go tool mygo generate .` 及对应 `ui.Tester` 测试。构建 iOS 客户端后检查成品中只带客户端模块。GUI 验收遵守项目的 `cua-pool` 流程，结束后释放租约、清理测试实例与临时状态。

---

## 21. 实施分组

| 分组 | 改动与依赖 | 本组通过条件 |
| --- | --- | --- |
| 1. 身份、设备授权与协议 | 在 `internal/kongd` 建立方案中的主体、授权和会话状态，扩展 `pairing.go`、`tickets.go`、control/媒体鉴权以及错误码。在 `termsvc`、`agentsvc` 保留可信来源，`servercli` 提供共用的 `kong hostcap` 接口。用 fake backend 模拟原生能力、锁、指示器和时间 | §20.1 全部通过，尤其是同账号 A/B 换路与撤销、SSH 与共享终端不能取得本机管理身份。旧配对仅可普通连接。生产端只公布已具备后端的功能 |
| 2. Mac 权限和本机停止入口 | `internal/serverui`、`internal/kongd/lifecycle.go`、`internal/servercli/cli.go` 接入受信本机确认、隐藏 AppKit 循环及 `permissionflow`。正式 helper 经签名验证；菜单栏就绪与失效事件接入会话管理器 | VM 通过冷启动、拒绝引导与授权归属检查，关闭主 App 后停止入口仍可用；无界面或指示器失败时远程首帧与输入均为零 |
| 3. JPEG 快照与查看 | `internal/hostcap`、`internal/hostcapsvc` 实现枚举、快照和低帧率 JPEG。将组 1 的票据校验接入实际媒体路由，接入锁屏、安全输入检测和队列清理；同步把原生库加入测试 helper 并正确签名 | VM 真实图片可见，系统权限为拒绝时远端零弹窗；两个查看者可分别撤销。64 KiB 分片复原；断开最后一个查看者后原生采集计数为零 |
| 4. H.264 与 iPad 解码 | `internal/hostcap/swift` 实现 VideoToolbox 编码与关键帧请求，`internal/remoteview` 接入 macOS/iOS 解码上屏。按 §13.5 的采集、编码条件分别复用 | §20.2 混合 JPEG/H.264 且相反排除策略在两种启动顺序都正确；静态画面新订阅和丢参考帧可恢复，iPad 彩色画面正确 |
| 5. 输入和辅助功能 | 在共享桌面管理器与 Swift AX、CGEvent 入口验证显示器会话和登录桌面的唯一控制租约。RPC 和媒体调用复用同一授权、输入状态及保护目标检查 | 跨显示器、跨 endpoint 只有一个控制者；窗口只读，错误租约和受保护目标被拒绝，断线与撤权不会留下按下状态 |
| 6. Mac 和移动端界面 | `devices_settings.go`、`devices_remote_ui.go`、`server_hub.go` 接入本机授权、逐设备设置和远端桌面。iPad 实现触控与前后台处理，补齐 Bonjour、本地网络声明以及全部目标语言文案 | 在 Mac 给 A 开放查看、再关闭控制时，B 的设置和操作保持独立；客户端区分系统缺权、设备缺权、窗口只读与控制冲突 |
| 7. 发行和迁移 | 按 §18–19 修改 `staging.go`、`lifecycle.go`、更新与 SSH 安装逻辑（含 `internal/kongd/sshtunnel/install.go`）、构建脚本和 Creation Mode 规则。按 endpoint 发布健康版本和回滚引用 | §20.3 的忙碌升级、双 endpoint、失败恢复、在用版本保留与签名矩阵通过后，才启用正式分发 |

## 22. 开发与评审顺序

1. 按组实施。第 1 组可并行验证授权、换路和撤销逻辑；通过后再接原生采集。每组提交对应的定向检查结果。
2. 协议可预先定义。对外公布的 `features`、设置开关和客户端入口只对应当期已实现且可检查的能力。组 3 交付真实图像前，应已具备签名、保护状态检查、本机停止入口和撤权处理。
3. 生产打包与迁移在第 7 组验收。前面各组为 VM 构建真实测试包所必需的签名、装库与哈希改动，随使用它们的分组交付。

## 23. 兼容与失败处理

| 用户遇到的情况 | Server 和客户端行为 |
| --- | --- |
| 旧主机、Linux 或基础服务可用但缺少正式桌面模块 | 返回可用功能或 `unsupported`，保留终端和 Agent；客户端按 feature 显示入口 |
| 操作系统授权已改，Server 需要重启后才能采集 | 返回 `needs_restart=true` 和 `screen_capture_ready=false`；本机界面使用 §19.2 的忙碌判定 |
| iPad 在后台超过重连宽限，或网络切换导致连接丢失 | 清空最后一帧和输入状态，按 §17.5 重新验证设备与会话。明确停止、撤权或无法辨别终止原因时，等待用户主动开始 |
| AX 元素消失、无法定位当前窗口或焦点进入受保护界面 | 返回目标错误或拒绝操作；不会自动改为坐标点击 |
| 收到安全状态变化，或无法保持共享指示器及停止入口 | 优先停止交付和输入，清队列、释放租约，在 Mac 和远端显示停止原因；普通终端继续 |
| 更新失败且旧版本仍被使用 | 保留上一健康版本及其引用，按 endpoint 恢复；待恢复完成后再计算可删除版本 |

## 24. 最终用户可见结果

Mac 用户给 `Kong Server` 授予系统权限，再选择允许哪些设备查看或控制这台 Mac。Terminal 和 Codex 可以在获准的工具会话里共用能力。本机菜单栏能看到谁在看、谁在控制，并可随时停止。iPad 可以只看一个窗口，或在取得显示器控制权后操作桌面。其他同账号设备需要各自绑定和授权。

## 25. 最小联调流程

### 25.1 首次授权

在 Mac 上打开 Kong 设置，先调用 `hostcap.status`。用户点「授权」，Server 的本机界面接收明确确认后立即返回当前状态，并在后台执行 `permissionflow.Request`，完成后被动复查权限。首次申请仍被拒绝时，同一流程直接进入 `hostcap.guide`，显示可拖动的当前 `Kong Server.app`；“打开系统设置”在缺权时也走这条路径，已获权时才直接打开设置页。取消确认、取消系统框或关闭拖动卡后流程结束，不自动重开。若显示 `needs_restart`，按 §19.2 重启，重新检查就绪并实际取得一帧；iPad 只显示对应状态。

### 25.2 iPad 查看和控制

```text
Mac 用户在本机确认 A 的设备授权；B 的同账号普通连接保持原状。
A 用本设备专属凭据建立桌面 control 连接，查询 hostcap.status。
A 调 hostcap.capture.start，选择 display，得到自己的 session_id 和 15 秒首次票据。
A 带设备 Authorization 和票据连接 /api/host/stream。
Server 原子校验设备、票据、会话和当前授权；显示本机停止入口后交付画面。
只有查看权时，A 在此结束操作，媒体流可继续。
本机若再给 A 控制权，A 调 hostcap.control.acquire {session_id}，得到 lease_id。
A 调 hostcap.input.send {session_id, lease_id, events}。
A 调 hostcap.ax.tree {session_id, lease_id, pid}，使用返回的 element_id。
A 调 hostcap.ax.perform {session_id, lease_id, element_id, action: press}。
A 调 hostcap.control.release {session_id, lease_id}，继续观看或停止自己的会话。
```

### 25.3 现场撤销

Mac 用户关闭 A 的查看权限。Server 停止 A 的画面和输入、释放租约并使待用票失效，再确认撤销成功。A 即使换路也须重新取得本机授权才能查看；B 已有的独立授权与会话继续有效。验收以实际交付帧数、输入动作和连接结果为准。

