# L3 架构规格文档：主机权限统一与共享桌面能力

- **状态**：设计已定，尚未实施
- **复杂度**：`L3 架构级`
- **日期**：2026-11-19
- **关联规格**：[kong-remote-protocol.md](kong-remote-protocol.md) · [2026-11-17-multi-host-workbench-architecture.md](2026-11-17-multi-host-workbench-architecture.md) · [2026-11-19-p2p-direct-and-relay.md](2026-11-19-p2p-direct-and-relay.md)

---

## 1. 结论

这套能力由 `Kong Server.app`（`app.kong.server`）统一持有，不再让 `Kong.app` 和 `Kong Server` 各自申请一套屏幕录制、辅助功能权限。

最终模型：

```text
调用关系（箭头表示“谁调用谁”，不是“谁生谁”）

Kong.app                    ─┐
Terminal / Codex / CUA       ─┼── hostcap RPC ──> Kong Server.app
iPad / iPhone / 第三方客户端 ─┘                   内部 hostcap manager
                                                   ├── ScreenCaptureKit
                                                   ├── AXUIElement / AXObserver
                                                   ├── CGEvent
                                                   └── VideoToolbox
```

这里的“hostcap RPC”不是另一个独立进程，而是 `Kong Server.app` 内部注册的一组 RPC 方法。Terminal、Codex、CUA 是 server 启动和管理的子进程，不是被编译进 server 的同一个地址空间；它们调用 server 内部的 hostcap，因此不需要拥有自己的屏幕录制或辅助功能身份。

- **屏幕录制**：只属于 `app.kong.server`。
- **辅助功能**：只属于 `app.kong.server`。
- **`Kong.app`**：拥有自己的麦克风、摄像头、通知等本机客户端权限，但不再直接申请或调用 macOS 的屏幕录制、辅助功能。
- **iPad / iPhone**：纯客户端。只申请自己的麦克风、摄像头、照片、通知、本地网络权限，不持有 macOS 的主机级 TCC。
- **Terminal / Codex / CUA**：都在 `Kong Server` 进程树内，但产品链路不再依赖它们自己的 TCC 身份，而是统一调用 server 的 hostcap RPC；不再让它们各自调用 `screencapture`、`osascript` 或裸 AX API。
- **不拆独立 Host Agent**：用户已经明确要求直接由 `Kong Server` 统一持有。独立 agent 会增加一个常驻进程、一套 IPC 和一套签名身份，收益不足。

屏幕录制和辅助功能的实际调用，必须由 `Kong Server` 自己执行。只有这样，权限检查、授权引导和真正的系统 API 调用才始终对应同一个 bundle 身份 `app.kong.server`；子进程只通过 RPC 使用能力，不承担产品级 TCC 身份。

---

## 2. 背景与已确认事实

### 2.1 当前 TCC 中确实同时存在两个身份

系统 TCC 数据库中可以读到：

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

> `Kong Server` 是终端、Codex、CUA 等子进程的父进程，macOS 会把子进程的屏幕录制请求归到它名下。产品代码应该把这类能力收敛到 server 内的 hostcap，而不是让每个子进程各自调用系统工具。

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
- 权限记录还没有和新的 Developer ID helper 对齐。
- 从旧 ad-hoc helper 切到稳定 Developer ID helper 时，用户会看到一次重新授权。这是预期的一次性变化。

不要用 `tccutil reset` 或清 TCC 数据库来“解决”这个问题。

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
- 不做麦克风下沉。麦克风仍然属于当前正在录音的设备客户端。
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

- 使用 `mygo.App.Run()` 启动隐藏的 AppKit 事件循环。
- `LSUIElement=true` 和 `ActivationPolicyAccessory` 保证没有 Dock 图标。
- 没有主窗口，只有一个菜单栏状态项。
- 只在 `Kong Server.app` 由宿主 app 启动时开启。
- headless、测试、Linux 默认不开启。

这样：

- `hostcap.request` 在 server 进程内调用 `permissionflow.Request`。
- `hostcap.guide` 在 server 进程内调用 `permissionflow.Guide`，拖拽目标自然是 `Kong Server.app`。
- `hostcap.open_settings` 也可以在 server 进程内安全调用。
- 不再需要 UI 侧做一个“跨进程猜状态”的拖拽面板。

### D3. 用 Apple 原生能力，不引入第三方录屏或辅助功能 SDK

- 屏幕采集：`ScreenCaptureKit`。
- 单帧截图：`SCScreenshotManager`（macOS 14+），macOS 13 回退到短生命周期 `SCStream`。
- 视频编码：`VideoToolbox` H.264。
- 辅助功能：`AXUIElement`、`AXObserver`。
- 鼠标键盘：`CGEvent`。
- 权限检查、请求、引导：MyGo `permissionflow`，在 server 进程内运行。
- iPad 显示：`AVSampleBufferDisplayLayer` 或 `VideoToolbox` 解码。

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

两者都默认关闭，由 Mac 上的本地同用户操作开启。

### D6. helper 必须使用稳定 Developer ID 签名

日常运行的 `Kong Server.app` 必须是：

- `Identifier=app.kong.server`
- Developer ID Application 签名
- `TeamIdentifier` 稳定
- Hardened Runtime
- 带 timestamp
- 不能是 `Signature=adhoc`

staging 时只复制预签名 helper，不再对它执行 `codesign --sign -`。测试环境如果必须使用 ad-hoc，必须显式允许并使用隔离 `StateDir`，不能污染日常权限。

### D7. 远程操作默认关闭，且始终可停止

- 远程屏幕查看和桌面控制默认关闭。
- 一个目标同一时间只允许一个控制器。
- 本地用户始终可以抢占控制权并停止所有会话。
- 锁屏、安全输入、server 退出、客户端断线时，自动停止采集并释放所有按键和鼠标状态。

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
    APP["Kong.app<br/>UI / Agent 客户端"]
    TERM["Terminal / Codex / CUA<br/>server 子进程"]
    PAD["iPad / iPhone<br/>纯客户端"]
    CLI["kong CLI<br/>hostcap 客户端"]

    SERVER["Kong Server.app<br/>app.kong.server"]
    UI["serverui<br/>隐藏 MyGo App 循环 + 菜单栏"]
    PERM["permissionflow<br/>Check / Request / Guide"]
    MANAGER["hostcap manager<br/>session / auth / audit"]
    NATIVE["libHostcap.dylib<br/>ScreenCaptureKit / AX / CGEvent"]
    STREAM["/api/host/stream<br/>kong.hostcap.v1"]

    APP -->|local unix RPC| SERVER
    TERM -->|local unix RPC| SERVER
    CLI -->|local unix RPC| SERVER
    PAD -->|Tailnet / P2P / relay<br/>Bearer + ticket| SERVER

    SERVER --> UI
    SERVER --> PERM
    SERVER --> MANAGER
    MANAGER --> NATIVE
    MANAGER --> STREAM
    STREAM --> APP
    STREAM --> PAD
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

所有这些子进程的屏幕录制和辅助功能访问，最终都应该走 server 内的 hostcap。子进程自己调用 `screencapture` 仍然可能触发 TCC，但 TCC 会归到 server 名下，不会归到 `Kong.app`。

---

## 7. 代码结构

### 7.1 新增 `internal/hostcap`

这是 Swift 原生模块，Go 侧只定义能力契约。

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
  hostcap_tickets.go
  hostcap_permissions_darwin.go
  hostcap_permissions_other.go
  client_hostcap.go
  hostcap_test.go
```

`kongd` 只依赖纯 Go 类型和接口，不依赖 Swift 模块。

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
- 创建菜单栏状态项。
- 让 `permissionflow.Guide` 在 server 进程内可用。
- server 退出时关闭 App，App 退出时取消 server context。

### 7.5 `cmd/kong` 的 `server run` 增加 `--ui`

```sh
kong server run --listen ... --state-dir ... --ui
```

- 宿主 `Kong.app` staging 出来的 helper 默认传 `--ui`。
- `kong server run` 手动启动默认不传，避免测试和 headless 环境创建 AppKit。
- `hostcap.guide` 在没有 `--ui` 时返回 `local_action_required`，并说明需要在 Mac 上的 Kong Server UI 里操作。

---

## 8. Hostcap Go 契约

以下代码是契约草案，最终以 `go tool mygo native check internal/hostcap` 生成的签名为准。

### 8.1 原生接口

```go
//go:build !ios && !android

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

    Capture(ctx context.Context, opts CaptureOptions) iter.Seq2[Frame, error]

    AXApps(ctx context.Context) ([]AXApp, error)
    AXTree(ctx context.Context, opts AXTreeOptions) (AXNode, error)
    AXPerform(ctx context.Context, elementID, action string) error
    AXSetValue(ctx context.Context, elementID, value string) error
    AXRaiseWindow(ctx context.Context, pid int, windowID uint32) error

    SendInput(ctx context.Context, events []InputEvent) error
}
```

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
    PermissionNeedsRestart PermissionState = "needs_restart"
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
    Children []AXNode
}
```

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

老客户端看到未知方法返回 `method_not_found`，看到未知 feature 就不显示相关 UI。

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
  "team_id": "SD58V5WA54",
  "cdhash": "60aafb...",
  "screen_recording": "granted",
  "accessibility": "granted",
  "screen_capture_ready": true,
  "accessibility_ready": true,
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
- `guide_available` 只有在 server `--ui` 时为 true。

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

- 只允许本地同用户 Unix peer 或本地管理员调用。
- 远程调用返回 `local_action_required`。
- 必须在显式用户操作后调用，不能在冷启动、后台定时器、打开设置页时调用。
- 同一权限同时只允许一个请求，避免重复弹窗。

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

- 只允许本地同用户 Unix peer。
- 需要 server `--ui`，因为 `permissionflow.Guide` 需要 `App.Run`。
- 在 server 进程内运行，拖拽目标是当前的 `Kong Server.app`。
- 用户关闭 System Settings 或取消时返回当前状态。

#### `hostcap.open_settings`

请求：

```json
{"permission": "screen_recording"}
```

约束：

- 只允许本地同用户 Unix peer。
- 需要 server `--ui`。
- 仅用于 CLI 或明确的“打开设置”操作，不替代 `hostcap.guide`。

### 9.3 显示器和窗口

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

- 本地同用户：允许，但仍审计。
- 远程：需要 `HostScreenView`。
- 没有权限时返回 `permission_required`，客户端再调用 `hostcap.request` 或 `hostcap.guide`。
- 同一目标已有共享采集时，返回 `reused=true`，不重复启动 `SCStream`。
- `snapshot` 模式只发送一帧，发送后 session 自动关闭。

#### `hostcap.capture.stop`

```json
{"session_id": "hcs_..."}
```

#### `hostcap.capture.list`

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

- 断线重连。
- 客户端无法在 WebSocket 自定义 header 时使用。
- ticket 单次使用、15 秒过期、绑定 session 和 principal。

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
{"lease_id": "lease_..."}
```

约束：

- 远程桌面控制必须同时具备 `HostDesktopControl`。
- 一个目标同一时间只允许一个控制租约。
- 租约 30 秒无输入自动释放。
- 本地同用户可以抢占。
- 租约释放、客户端断开、server 停止时，自动发送所有按键和鼠标的释放事件。

### 9.6 辅助功能

#### `hostcap.ax.apps`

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
  "pid": 123,
  "window_id": 456,
  "max_depth": 12,
  "max_nodes": 2000,
  "max_text": 4096,
  "values": true
}
```

响应：一棵带 `id`、`role`、`title`、`value`、`bounds` 和 `children` 的树。

约束：

- 远程调用需要 `HostDesktopControl` 和有效控制租约。
- 元素 ID 只在当前 session 和控制租约内有效。
- 安全输入框的值永远返回 `••••`，不返回明文。
- 深度、节点数、文本长度都有上限。

#### `hostcap.ax.perform`

```json
{"element_id": "ax_...", "action": "press"}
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
{"element_id": "ax_...", "value": "hello"}
```

只允许文本输入框、复选框、滑块等可写角色。安全输入框、系统授权窗口、System Settings 和 SecurityAgent 一律拒绝。

#### `hostcap.ax.raise`

```json
{"pid": 123, "window_id": 456}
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
- 坐标是相对于目标 display 或 window 的 0 到 1 归一化值。
- 服务端按 display bounds 和 scale 转成全局 CGPoint。
- 无效坐标被夹到边界内，不抛错。

### 9.8 设置与审计

#### `hostcap.settings.get`

返回：

```json
{
  "allow_local_screen_view": true,
  "allow_remote_screen_view": false,
  "allow_remote_desktop_control": false,
  "max_session_minutes": 60,
  "idle_timeout_seconds": 120,
  "audit_retention_days": 14
}
```

#### `hostcap.settings.set`

只允许本地同用户。

#### `hostcap.stop_all`

- 本地同用户：停止所有采集、控制租约和 AX 会话。
- 远程客户端：只停止自己拥有的 session。

#### `hostcap.audit.list`

只允许本地同用户。返回审计摘要，不回放像素、不返回输入文本。

---

## 10. 权限矩阵

| 调用者 | status | request | guide | screen view | desktop control | settings | stop_all |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 本机同用户 Unix peer | 允许 | 允许 | 允许 | 允许 | 允许 | 允许 | 允许 |
| 本机内部脚本 | 只读 | 拒绝 | 拒绝 | 默认拒绝 | 默认拒绝 | 拒绝 | 拒绝 |
| Tailscale owner | 允许 | 拒绝 | 拒绝 | 需要 `HostScreenView` | 需要 `HostDesktopControl` | 拒绝 | 只停自己 |
| Tailscale identified | 允许 | 拒绝 | 拒绝 | 需要 `HostScreenView` 且成员被允许 | 需要 `HostDesktopControl` 且成员被允许 | 拒绝 | 只停自己 |
| paired bearer（iPad） | 允许 | 拒绝 | 拒绝 | 需要 `HostScreenView` | 需要 `HostDesktopControl` | 拒绝 | 只停自己 |
| login server / anonymous | 拒绝 | 拒绝 | 拒绝 | 拒绝 | 拒绝 | 拒绝 | 拒绝 |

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
control_lease_required
control_lease_conflict
target_not_found
unsupported
```

映射：

| 错误码 | HTTP 或 RPC 状态 | 说明 |
| --- | --- | --- |
| `permission_required` | 403 | 还没授权，客户端应显示授权按钮 |
| `permission_denied` | 403 | 已拒绝，需要 guide 或系统设置 |
| `permission_needs_restart` | 409 | 屏幕录制已开启但当前 server 需要重启 |
| `local_action_required` | 403 | 远程不能触发 TCC，需要到 Mac 上操作 |
| `screen_locked` | 409 | Mac 已锁屏 |
| `secure_input_active` | 409 | 安全输入激活，禁止采集或输入 |
| `session_limit` | 429 | 超过并发 session 上限 |
| `remote_disabled` | 403 | 该客户端没有对应远程能力 |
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

- ticket 必须存在，即使连接本身已有 Bearer token。
- ticket 单次使用，15 秒过期。
- ticket 绑定 session ID 和 principal。
- 不允许多个 principal 共用 ticket。
- WebSocket Origin 继续走现有 `upgradeWebSocketWithOptions` 校验。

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

- 单帧 payload 最大 512 KiB。
- header 最大 8 KiB。
- 完整 WebSocket message 不超过现有 `MaxMessageBytes = 1 MiB`。
- 关键帧可以分成多个 chunk。
- 客户端按 `frame_id` 重组。
- 新 viewer 加入时请求关键帧。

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

服务端 text JSON：

```json
{"type": "stream.ready", "session_id": "hcs_..."}
{"type": "stream.notice", "code": "secure_input_active"}
{"type": "stream.stats", "fps": 14.8, "dropped": 0, "bytes": 123456}
{"type": "stream.end", "session_id": "hcs_..."}
{"type": "stream.error", "code": "screen_locked", "message": "..."}
```

### 12.5 慢客户端

每个 viewer 有独立的有界队列：

- 最多 4 帧或 4 MiB。
- 队列满时优先丢非关键帧。
- 连续 2 秒无法送出关键帧则关闭连接。
- 采集和编码永远不等待某个 viewer。

---

## 13. ScreenCaptureKit 实现

### 13.1 快照

`hostcap.capture.start` 的 `mode=snapshot`：

1. `SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: true)`。
2. 按 target 找 display 或 window。
3. macOS 14+ 用 `SCScreenshotManager.captureImage(contentFilter:configuration:)`。
4. macOS 13 回退到启动一个短生命周期 `SCStream`，取第一帧后立即停止。
5. 输出 JPEG，质量默认 0.8，最长边不超过 2048。
6. 只走内存和 WebSocket，不写临时文件。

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
stream.addStreamOutput(self, type: .screen, sampleHandlerQueue: queue)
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
- 输出 AVCC，关键帧带 SPS/PPS 和 `avcC`。

### 13.4 质量档位

| preset | 分辨率 | 帧率 | 码率 | 用途 |
| --- | --- | --- | --- | --- |
| `thumbnail` | 最长边 480 | 2 fps | JPEG | Agent 看一眼屏幕 |
| `snapshot` | 最长边 2048 | 1 帧 | JPEG | 截图和诊断 |
| `standard` | 1280x720 | 15 fps | 2.5 Mbps | iPad / Tailnet |
| `high` | 最高 1920x1200 | 30 fps | 6 Mbps | 局域网 |

server 按调用者和网络裁剪档位，客户端不能无限要求高码率。

### 13.5 共享采集

同一个 target 只启动一个 `SCStream` 和一个编码器。

```text
sharedCapture[targetKey]
  ├── viewer A session
  ├── viewer B session
  └── viewer C session
```

- 第一个 viewer 创建 capture。
- 后续 viewer 复用。
- 最后一个 viewer 断开后延迟 5 秒停止，允许重连。
- 没有 viewer 时立即停止采集，零帧、零编码、零轮询。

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

不提供任意 AX action 字符串，不提供 AppleScript，不提供 shell。

### 14.3 鼠标和键盘

使用 `CGEvent`：

- `CGEventSource(stateID: .hidSystemState)`
- `CGEventPost(.cghidEventTap, event)`
- 鼠标坐标从归一化坐标映射到 display bounds。
- 键盘使用固定 key map。
- 文本输入用 `CGEventKeyboardSetUnicodeString`。
- 组合键通过 modifiers flag 传递。

### 14.4 控制器租约

远程控制不是“谁连上谁就能动鼠标”。流程：

1. 查看者调用 `hostcap.control.acquire`。
2. server 检查 `HostDesktopControl`。
3. 没有冲突时返回 `lease_id`。
4. 所有 `hostcap.input.send` 和 AX 操作必须带 `lease_id`。
5. 30 秒无输入自动释放。
6. 释放时发送 key-up 和 mouse-up，避免卡键。

### 14.5 安全边界

永久禁止：

- 控制 System Settings 的权限开关。
- 控制 SecurityAgent、TCC 授权弹窗、密码输入框。
- 读取安全输入框的值。
- 在锁屏或安全输入激活时继续采集或输入。
- 让远程客户端触发 TCC 弹窗。
- 让远程客户端修改 hostcap settings。

锁屏和安全输入：

- 使用 `DistributedNotificationCenter` 监听锁屏和解锁。
- 使用系统安全输入状态检测。
- 锁屏开始时停止所有 capture 和 input。
- 安全输入激活时发送 `stream.notice secure_input_active`，暂停输入；是否暂停画面由设置决定，默认暂停画面。

---

## 15. 会话、配置与审计

### 15.1 session

```go
type hostCapSession struct {
    ID           string
    Owner        Principal
    Target       CaptureTarget
    Mode         CaptureMode
    Codec        Codec
    Width        int
    Height       int
    FPS          int
    CreatedAt    time.Time
    LastActivity time.Time
    Viewers      int
    LeaseID      string
}
```

限制：

- 单用户最多 4 个 session。
- 单 server 最多 16 个 session。
- live session 默认最长 60 分钟。
- 无 viewer 120 秒后关闭。
- snapshot session 一帧后立即关闭。

### 15.2 配置

存储：

```text
<StateDir>/hostcap.json
```

权限 `0600`。

```json
{
  "allow_local_screen_view": true,
  "allow_remote_screen_view": false,
  "allow_remote_desktop_control": false,
  "max_session_minutes": 60,
  "idle_timeout_seconds": 120,
  "audit_retention_days": 14
}
```

远程客户端的能力在 `ClientInfo` 和 `ClientPreferences` 中单独记录：

```go
type ClientInfo struct {
    ID            string `json:"id"`
    Label         string `json:"label"`
    Connected     bool   `json:"connected"`
    RemoteControl bool   `json:"remote_control"`
    HostScreenView bool  `json:"host_screen_view"`
    HostDesktopControl bool `json:"host_desktop_control"`
}
```

`management.client.preferences` 只能由本地同用户修改。

### 15.3 审计

存储：

```text
<StateDir>/hostcap-audit.jsonl
```

权限 `0600`，单文件 10 MiB，保留最近 3 个文件。

记录：

```json
{
  "ts": "2026-11-19T19:00:00+08:00",
  "event": "capture.start",
  "principal_kind": "paired_bearer",
  "principal_id": "client:...",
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

---

## 16. UI 与文案

### 16.1 Kong.app 的 Host Permissions 页面

位置：

```text
Settings > Server > Host Permissions
```

两行状态：

```text
Screen Recording
Required for screen sharing, snapshots, and remote viewing.
Status: Granted / Not granted / Restart required
[Request Access] [Open System Settings]

Accessibility
Required for remote mouse, keyboard, and accessibility actions.
Status: Granted / Not granted
[Request Access] [Open System Settings]
```

页面说明：

```text
这些权限由 Kong Server 统一申请，Kong.app 和 iPad 共用。
Kong.app 不会单独申请屏幕录制或辅助功能。
```

按钮行为：

- `Request Access`：调用 `hostcap.request`。
- 如果返回 `denied`，调用 `hostcap.guide`，由 server 显示拖拽卡片。
- `Open System Settings`：调用 `hostcap.open_settings`。
- `Restart Kong Server`：在 server 空闲时重启；有活动会话时先确认。

### 16.2 server 菜单栏

`Kong Server` 的隐藏 App 循环创建一个菜单栏状态项：

```text
Kong Server
  Screen Sharing: On / Off
  Desktop Control: On / Off
  Stop Sharing
  Host Permissions...
  Quit Kong Server
```

作用：

- 本地可见地显示正在共享或控制。
- 提供本地紧急停止。
- 让用户知道屏幕录制来自 server，不是 Kong.app。

### 16.3 iPad 页面

iPad 只显示只读状态：

```text
Screen Recording: Granted on Mac
Accessibility: Not granted on Mac
Enable these permissions on the Mac that runs Kong Server.
```

如果用户点击 iPad 上的权限按钮，返回：

```text
请在运行 Kong Server 的 Mac 上授权这个权限。
```

iPad 不显示拖拽卡片，也不能打开 macOS 的 System Settings。

---

## 17. iPad / iOS 纯客户端

### 17.1 连接

复用现有：

- `kong.control.v1`
- `kong.terminal.v1`
- LAN / Tailscale / P2P / relay 的 endpoint 选择
- Bearer token 和 pairing
- `ClientOptions.CustomDial` / `P2PDial`

新增：

```go
func (c *Client) DialHostStream(ctx context.Context, sessionID, ticket string) (*HostStreamConn, error)
```

它与 `DialTerminalStream` 类似，走 `/api/host/stream` 和 `kong.hostcap.v1`。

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

新增 Swift 原生视图模块，例如 `internal/remoteview`：

- macOS 和 iOS 共用。
- JPEG 模式用 `UIImage` / `NSImage` 显示。
- H.264 模式用 `AVSampleBufferDisplayLayer` 或 `VideoToolbox` 解码。
- 通过 `ui.NativeView` 嵌入 MyGo UI。
- 断线时显示明确状态，不清空最后一帧。

### 17.4 手势映射

默认：

- 单指轻点：左键单击。
- 长按：右键。
- 双指上下滑：滚轮。
- 单指拖动：拖拽。
- 硬件键盘：发送键盘事件。
- 修饰键条：Cmd / Option / Ctrl / Shift。

缩放和滚动默认只影响本地视口，不发送到 Mac，除非用户显式进入控制模式。

### 17.5 前后台

- iPad 进入后台时断开或暂停流。
- 回到前台时重新 `hostcap.ticket` 并重连。
- server 在 viewer 断开后 5 秒停止共享。
- 不在 iOS 后台保持长连接或屏幕采集。

---

## 18. 构建、签名与打包

### 18.1 `Kong Server.app` 的 Info.plist

必须包含：

```xml
<key>CFBundleExecutable</key>
<string>kong</string>
<key>CFBundleIdentifier</key>
<string>app.kong.server</string>
<key>CFBundleName</key>
<string>Kong Server</string>
<key>CFBundleDisplayName</key>
<string>Kong Server</string>
<key>CFBundleIconFile</key>
<string>AppIcon.icns</string>
<key>LSUIElement</key>
<true/>
<key>NSPrincipalClass</key>
<string>NSApplication</string>
```

如果 server 需要 AppKit UI 循环，`NSPrincipalClass=NSApplication` 必须存在。

### 18.2 hostcap dylib

`libHostcap.dylib` 放入：

```text
Kong Server.app/Contents/Frameworks/libHostcap.dylib
```

加载顺序：

1. `MYGO_NATIVE_HOSTCAP` 指定的文件。
2. app 的 `Contents/Frameworks`。
3. 可执行文件旁边。

`lifecycle.Start` 在 server 环境变量中显式设置：

```text
MYGO_NATIVE_HOSTCAP=<helper>/Contents/Frameworks/libHostcap.dylib
```

这样即使 helper 通过 `Current` 符号链接启动，也能找到明确的库。

### 18.3 `script/build-creation-bundle.sh`

新增：

- 构建/复制 `libHostcap.dylib` 到 `Kong Server.app/Contents/Frameworks`。
- 对 dylib、helper executable、helper app 由内到外签名。
- 校验 `Identifier=app.kong.server`、Developer ID、Team、非 ad-hoc。
- 校验 `CFBundleIconFile` 和 `AppIcon.icns`。
- 校验 `Contents/Frameworks/libHostcap.dylib` 存在。

### 18.4 `script/build-server-tarballs.sh`

macOS server tarball 需要：

- `Kong Server.app`，或
- 明确的 `bin/kong` + `lib/libHostcap.dylib`，并在文档里说明 TCC 可能归到 Terminal。

推荐 macOS 远程安装也使用 `Kong Server.app`，否则裸 `bin/kong` 的 TCC responsible process 可能不是稳定的 app bundle。

Linux tarball 不包含 hostcap，server 返回 `unsupported`。

### 18.5 `staging.go`

必须满足：

- 生产路径优先 `stagePrebuiltServerHelperBundle`，使用 `/usr/bin/ditto` 原样复制预签名 helper。
- 不再对生产 helper 执行 `codesign --sign -`。
- 只有显式 `KONG_ALLOW_ADHOC_HELPER=1` 且隔离 `StateDir` 时，才允许开发/测试 ad-hoc staging。
- 失败时给出明确错误，不要静默降级。

### 18.6 稳定签名

日常 `Kong Server.app` 必须：

```text
Identifier=app.kong.server
Authority=Developer ID Application: ...
TeamIdentifier=...
Signature=Developer ID
```

不能：

```text
Signature=adhoc
TeamIdentifier=not set
```

原因：

- ad-hoc 的 TCC `csreq` 会绑定 cdhash。
- 每次 helper 内容变化，cdhash 变化，权限失效。
- Developer ID 的 designated requirement 绑定 bundle id 和 team，更新 helper 不需要重新授权。

---

## 19. 迁移方案

### 19.1 当前状态

只读检查显示：

- 当前运行中的 helper 已经是 Developer ID 签名。
- helper 已经有图标。
- TCC 中 `app.kong.server` 的屏幕录制和辅助功能 `csreq` 仍然是旧 ad-hoc cdhash。
- `app.kong` 的屏幕录制 `csreq` 是旧团队签名。

因此切换后会有一次重新授权。

### 19.2 切换步骤

1. 当前 codex 会话结束后，再通过正常安装/更新流程重启 server。
2. 安装后检查：

```sh
codesign -dvvv "/Applications/Kong.app/Contents/Resources/KongServer/Kong Server.app"
codesign -dvvv "/Applications/Kong.app/Contents/Resources/KongServer/Kong Server.app/Contents/Frameworks/libHostcap.dylib"
```

3. 确认：

```text
Identifier=app.kong.server
TeamIdentifier=SD58V5WA54
Signature=Developer ID
```

4. 打开 Kong.app 的 Host Permissions 页面。
5. 点击 `Request Access`，由 server 触发一次系统授权。
6. 如果屏幕录制需要重启，页面显示 `Restart required`，在会话空闲时重启 server。
7. 在 System Settings 手动移除旧的 `Kong` 和重复的旧 `Kong Server` 条目，只保留当前 `Kong Server`。
8. 不要执行 `tccutil reset`，不要杀 `tccd`。
9. 确认 iPad 只显示只读 Mac 状态，不出现 macOS TCC 弹窗。
10. 旧 helper 版本在新 server 稳定运行后再清理，保留当前版本。

### 19.3 旧权限处理

- `app.kong` 的屏幕录制和辅助功能记录可以保留，但产品不再使用。
- 不要用脚本删除系统 TCC 数据库。
- 如果用户想清理，只能在 System Settings 里手动移除。

---

## 20. 测试与验收

### 20.1 单元测试

- hostcap 权限状态映射。
- 远程能力矩阵。
- 本地同用户和远程 principal 的授权。
- ticket 15 秒过期、单次使用、session 绑定、principal 绑定。
- frame 分片和重组。
- 慢客户端丢帧。
- session 空闲停止。
- 锁屏和安全输入过滤。
- 审计脱敏。
- 原生模块 fake backend。

### 20.2 Swift 测试

- capture target 选择。
- display 和 window 枚举。
- H.264 参数和 AVCC 输出。
- AX 树深度、节点数、文本截断。
- 安全输入框脱敏。
- 输入 key map。
- 控制租约释放时 key-up/mouse-up。

### 20.3 集成测试

- `httptest` + fake backend 跑完整 control RPC 和 `/api/host/stream`。
- 一个 viewer 收到 snapshot 后 session 结束。
- 两个 viewer 共享同一个 live session。
- 第一个 viewer 断开后，第二个继续。
- ticket 重用失败。
- 远程没有 `HostScreenView` 时 start 失败。
- 远程有 screen view 但没有 desktop control 时 AX 失败。
- 控制租约冲突时返回 `control_lease_conflict`。

### 20.4 Stage 2 VM

TCC 和首次启动权限弹窗只能在虚拟机测试，不能在物理机点击。

场景：

1. 干净 VM，安装隔离签名构建。
2. 确认 TCC 记录归属于 `app.kong.server`，不是 `app.kong`。
3. 冷启动不弹窗。
4. 用户点击 `Request Access` 后，由 server 弹一次屏幕录制授权。
5. 拒绝后点击 `Open System Settings`，server 拖拽卡片指向当前 `Kong Server.app`。
6. 授权后按提示重启 server，快照成功。
7. 辅助功能授权后，列出 App、读取 AX 树、点击测试 App。
8. iPad 模拟器或真实 iPad 配对，开启 screen view，查看 Mac 屏幕。
9. 开启 desktop control，鼠标、键盘、滚动正常。
10. 第二个 iPad 尝试控制，返回租约冲突。
11. 锁屏后 capture 和 input 立即停止。
12. 打开安全输入，画面暂停或提示，输入被拒绝。
13. 关闭 Kong.app，server 菜单栏仍显示共享状态，本地可以 Stop。
14. 清理测试进程和临时 StateDir。

### 20.5 Stage 3 物理机

物理机只做：

- 签名检查。
- 安装检查。
- 只读 TCC 状态查询。
- 不点击 TCC 授权弹窗。

由用户手动完成首次系统授权。

### 20.6 构建检查

```sh
go tool mygo vet .
./script/test.sh ./internal/kongd
go tool mygo native check internal/hostcap
go tool mygo i18n check .
go tool mygo generate .
```

UI 变更额外跑对应的 `ui.Tester` 和 Stage 2。

iOS 侧至少跑项目现有的 `go tool mygo build -platform ios` 或等价的移动端编译检查，确认没有把 hostcap 或 macOS-only 类型带进 iPad 客户端。

---

## 21. 正交意图分组

### Group 1：`[权限契约与能力代理]` hostcap 纯 Go 契约、RPC、授权矩阵、fake backend

**范围**

- 新增 `internal/kongd/hostcap_types.go`、`hostcap.go`、`hostcap_methods.go`、`hostcap_manager.go`、`hostcap_tickets.go`。
- 新增 `HostCapBackend` 接口和 fake backend。
- 注册 `hostcap.status`、`hostcap.request`、`hostcap.guide`、`hostcap.capture.*`、`hostcap.ax.*`、`hostcap.input.*`、`hostcap.settings.*`、`hostcap.audit.list`、`hostcap.stop_all`。
- 增加 `ClientInfo` / `ClientPreferences` 的远程能力字段。
- 增加错误码和 welcome feature。

**不变量**

- 未接原生模块时，所有方法可由 fake backend 完整跑通。
- 远程不能触发 `hostcap.request`、`hostcap.guide`、`hostcap.open_settings`。
- 没有 `HostScreenView` 时不能创建 live capture。
- 没有 `HostDesktopControl` 和有效租约时不能调用 AX 写操作或 input。
- 审计不记录像素和输入文本。

**文件**

- `internal/kongd/hostcap*.go`
- `internal/kongd/client_hostcap.go`
- `internal/kongd/types.go`
- `internal/kongd/management_types.go`
- `internal/kongd/server.go`
- `internal/kongd/server_methods.go`

**验证**

- `./script/test.sh ./internal/kongd -run 'HostCap|Hostcap' -count=1`
- 授权矩阵表驱动测试
- ticket 单次使用和过期测试

### Group 2：`[Server 权限 Owner]` 隐藏 MyGo UI 循环、permissionflow、菜单栏、稳定 helper

**范围**

- 新增 `internal/serverui`。
- `server run` 增加 `--ui`。
- `lifecycle.Start` 对宿主 helper 传 `--ui`。
- `hostcap.request`、`hostcap.guide`、`hostcap.open_settings` 在 server 进程内调用 `permissionflow`。
- 菜单栏状态项。
- `staging.go` 生产路径只复制预签名 helper，ad-hoc 需要显式测试开关。
- `script/build-creation-bundle.sh` 校验 Developer ID、图标、hostcap dylib。

**不变量**

- `Kong.app` 不再为屏幕录制或辅助功能调用 `permissionflow.Check`、`Request`、`Guide`。
- `hostcap.guide` 只在 server `--ui` 时可用。
- 生产 helper 不是 ad-hoc。
- helper 更新不需要用户重新授权，除非从旧 ad-hoc 迁移。

**文件**

- `internal/serverui/*`
- `internal/kongd/hostcap_permissions_darwin.go`
- `internal/kongd/lifecycle.go`
- `internal/kongd/staging.go`
- `internal/servercli/cli.go`
- `script/build-creation-bundle.sh`
- `script/build-server-tarballs.sh`
- `script/install-daily.py`

**验证**

- VM 中 server 进程内 `permissionflow.Guide` 正常显示拖拽卡片。
- `codesign -dvvv` helper 非 ad-hoc。
- 冷启动零 TCC 弹窗。

### Group 3：`[快照与流基础]` display/window 枚举、snapshot、ticket、二进制 WebSocket

**范围**

- 新增 `internal/hostcap` Swift 模块的 display/window 枚举。
- `SCScreenshotManager` 快照和 macOS 13 回退。
- `hostcap.capture.start` snapshot 模式。
- `/api/host/stream` 路由、`kong.hostcap.v1`、ticket store。
- JPEG 二进制帧、分片、重组。
- 共享采集和 viewer 队列。

**不变量**

- snapshot 只产生一帧并且 session 自动结束。
- ticket 不能跨 session 或跨 principal 使用。
- 没有 viewer 时零 `SCStream`。
- 慢 viewer 不影响采集。

**文件**

- `internal/hostcap/swift/Sources/Hostcap/Capture.swift`
- `internal/kongd/hostcap_stream.go`
- `internal/kongd/hostcap_tickets.go`
- `internal/kongd/server.go`
- `internal/kongd/client_hostcap.go`

**验证**

- 集成测试完整 snapshot 流转。
- 两个 viewer 共享 live JPEG 流。
- 1 MiB 上限和 512 KiB chunk 测试。

### Group 4：`[实时 H.264]` VideoToolbox 编码、关键帧、iPad 解码

**范围**

- `VTCompressionSession` H.264 编码。
- AVCC 和 `avcC` 配置。
- 关键帧请求。
- `stream.config`。
- 质量档位。
- iPad `AVSampleBufferDisplayLayer` 或 VideoToolbox 解码。
- 弱网丢帧和重连。

**不变量**

- 同一个 target 只编码一次。
- 新 viewer 能收到关键帧并恢复画面。
- 慢 viewer 不阻塞编码。
- H.264 解码失败时客户端能请求关键帧；如果仍失败，提示切换 snapshot 模式。

**文件**

- `internal/hostcap/swift/Sources/Hostcap/Encoder.swift`
- `internal/remoteview/*`
- `internal/kongd/client_hostcap.go`
- iPad 远程显示 UI

**验证**

- VM 内 720p/15fps 连续 5 分钟。
- 断线重连。
- 关键帧恢复。
- iPad 真实设备或模拟器显示。

### Group 5：`[辅助功能与输入]` AX、CGEvent、控制租约、安全过滤

**范围**

- `AXUIElement` App 枚举和树读取。
- 元素 ID 缓存和失效。
- AX action 白名单。
- `CGEvent` 鼠标、键盘、滚动、拖拽。
- 控制租约。
- 锁屏和安全输入检测。
- 禁止控制 System Settings、SecurityAgent、TCC 弹窗。

**不变量**

- 没有 `HostDesktopControl` 和租约时不能写。
- 安全输入框值永远脱敏。
- 锁屏立即停止 capture 和 input。
- 租约释放时不会留下按下的键或鼠标键。

**文件**

- `internal/hostcap/swift/Sources/Hostcap/Accessibility.swift`
- `internal/hostcap/swift/Sources/Hostcap/Input.swift`
- `internal/kongd/hostcap_manager.go`
- `internal/kongd/hostcap_methods.go`

**验证**

- Test App 点击、输入、滚动。
- 第二个控制器冲突。
- 锁屏和安全输入测试。
- System Settings 控制被拒绝。

### Group 6：`[产品界面与 iPad]` Kong.app Host Permissions、server 菜单栏、iPad 纯客户端、i18n

**范围**

- Kong.app 的 Host Permissions 页面。
- 状态、Request、Guide、Open Settings、Restart Server。
- server 菜单栏。
- iPad 只读权限状态和远程桌面入口。
- iPad 本地网络、Bonjour 声明。
- 中英文和所有目标语言目录。

**不变量**

- Kong.app 页面只显示 server 状态，不直接检查自己的 TCC。
- iPad 不显示 macOS 授权按钮。
- 远程默认关闭，按设备授权。
- `go tool mygo i18n check .` 和 `go tool mygo generate .` 通过。

**文件**

- `settings.go`
- `devices_settings.go`
- `platform_mobile.go`
- `locales/en.json`
- `locales/zh-Hans.json`
- `locales/catalog_gen.go`
- `mygo.json`

**验证**

- `ui.Tester` 中文和英文截图。
- iPad 适配和触控。
- Stage 2 VM。

### Group 7：`[迁移与发布]` 构建、签名、安装、迁移、清理

**范围**

- `script/build-creation-bundle.sh` 打包 hostcap 和 helper。
- `script/build-server-tarballs.sh` macOS 包结构。
- `script/install-daily.py` 校验。
- 迁移文档和用户提示。
- 旧 helper 清理。
- 旧 TCC 条目的手动清理说明。

**不变量**

- 生产 helper 是 Developer ID，不是 ad-hoc。
- helper 有图标和 hostcap dylib。
- 新 server 安装后只出现一次重新授权。
- 不执行 `tccutil reset`。
- 不在物理机点击 TCC 弹窗。

**验证**

- Stage 3 签名安装检查。
- 只读 TCC 查询。
- 用户手动授权后的实际快照和辅助功能。

---

## 22. 执行与评审契约

1. 严格按 Group 1 到 Group 7 的顺序实施。
2. 每完成一组，先跑该组的定向测试和不变量检查，再进入下一组。
3. Group 1 不依赖 Swift，可先用 fake backend 完成全部 RPC 和授权测试。
4. Group 2 引入 server UI 循环，必须先验证不会破坏现有 launchd、信号处理和 server 退出。
5. Group 3 和 Group 4 都使用同一条 `/api/host/stream` 协议，不允许先做一套临时协议再重写。
6. Group 5 的安全过滤不能作为后续优化，必须和 AX/input 同组完成。
7. Group 6 的文案必须同时更新 `locales/en.json`、`locales/zh-Hans.json` 和所有目标语言，生成 `locales/catalog_gen.go`。
8. Group 7 只在前面全部通过后执行。
9. 每个改动只做本组范围，不夹带无关重命名或格式调整。
10. 如果实施中发现必须改动共享契约，新增一个 Intent Group，不要塞进现有组。

---

## 23. 风险与边界

### 23.1 server 启动 MyGo UI 循环

风险：

- 增加 AppKit 生命周期。
- 可能与现有信号处理和 launchd 退出流程冲突。
- 无头环境或 Linux 不能启动。

缓解：

- 只在 `--ui` 且 macOS 上启用。
- headless 测试默认关闭。
- server 退出和 App 退出由一个 coordinator 统一处理。
- 菜单栏创建失败不阻塞 server。

### 23.2 屏幕录制授权后需要重启

风险：

- macOS 可能要求用户退出并重新打开 server。

缓解：

- `hostcap.status` 返回 `needs_restart` 或 UI 明确提示。
- 在 server 空闲时提供重启按钮。
- 不在活动会话中自动重启。

### 23.3 H.264 复杂度

风险：

- AVCC、关键帧、重连、iPad 解码容易出问题。

缓解：

- 先完成 JPEG snapshot 和低帧率流。
- H.264 作为第二阶段，但协议从第一天就支持。
- 失败时明确提示切换 snapshot 模式。

### 23.4 AX 兼容性

风险：

- 不同 App 的 AX 树差异很大。
- 某些 App 不响应 AX，或者返回超大属性。

缓解：

- 深度、节点数、文本长度硬上限。
- 超时和错误按 App 维度记录，不阻塞 server。
- 不支持时回退到屏幕坐标点击，但必须仍受控制租约和权限约束。

### 23.5 远程控制安全

风险：

- 远程控制拥有很强的权限。
- 同一进程内的插件或脚本可能绕过产品层授权。

缓解：

- 不向 moejs 插件暴露 hostcap manager。
- hostcap 只通过明确的 RPC 方法访问。
- 远程默认关闭，按设备授权。
- 菜单栏始终可见，可立即停止。
- 锁屏和安全输入强制停止。

---

## 24. 最终用户可见结果

完成后用户看到的是：

1. `Kong.app` 的 Host Permissions 页面显示：
   ```text
   Screen Recording: Granted by Kong Server
   Accessibility: Granted by Kong Server
   ```
2. 第一次授权时，弹窗和拖拽卡片都属于 `Kong Server.app`。
3. `Kong.app` 不再单独出现在屏幕录制和辅助功能列表里，除非用户手动保留了旧记录。
4. iPad 上可以查看 Mac 屏幕，默认不能控制；用户按设备开启 `Desktop Control` 后才能控制。
5. server 菜单栏显示共享状态，点击 `Stop Sharing` 立即停止。
6. 锁屏、安全输入、客户端断线时自动停止，不需要用户去系统设置里处理。

---

## 25. 附录：最小示例流程

### 25.1 首次授权屏幕录制

```text
Kong.app
  -> hostcap.status
     screen_recording = denied
  -> 用户点击 Request Access
  -> hostcap.request {permission: screen_recording}
     Kong Server 调 permissionflow.Request
     macOS 弹窗 responsible = app.kong.server
  -> 用户授权
  -> hostcap.guide {permission: screen_recording}
     server 打开 System Settings 并显示拖拽卡片
  -> hostcap.status
     screen_recording = granted
     screen_capture_ready = true
     needs_restart = true
  -> 用户确认重启 server
  -> hostcap.status
     needs_restart = false
```

### 25.2 远程查看屏幕

```text
iPad
  -> hostcap.status
     remote_screen_view = true
     screen_recording = granted
  -> hostcap.capture.start {mode: live, target: display 1}
  -> hostcap.ticket {session_id}
  -> GET /api/host/stream?session_id=...&ticket=...
  -> stream.config {codec: h264, avcc: ...}
  -> binary video frames
  -> iPad AVSampleBufferDisplayLayer
```

### 25.3 远程控制

```text
iPad
  -> hostcap.control.acquire {session_id}
  <- lease_id
  -> hostcap.input.send {lease_id, events}
  -> hostcap.ax.tree {pid}
  -> hostcap.ax.perform {element_id, action: press}
  -> hostcap.control.release {lease_id}
```

