# Remote Attached Workspaces (code stays on its machine, agents run on other devices)

- **Status**: In progress. The architecture and the three mount shells are confirmed. Sections 1 to 5 and 7 to 10 give the agreed design, section 6 the mount layer as implemented, and section 11 what was measured on real systems and what is still unverified.
- **Who holds the chat**: [chat-home.md](chat-home.md). The chat lives with its agent, on the agent runner. This document covers how the runner gets the project of another computer: the lease, the mount, and the commands that run on the workspace host.
- **Domain**: Project sources and material stay on the machine that holds them, while model capacity or agent processes on a paired device join the work on demand
- **Related Specs**: [chat-home.md](chat-home.md), [scheduling-and-sessions.md](scheduling-and-sessions.md), [worktrees.md](worktrees.md), [mesh-network.md](mesh-network.md)

## 1. Background and constraints

The user wants to keep the sources, Git history, documents, environment variables and build tool chain of a project on their own computer (the **workspace host**), and at any time bring in agents running on another paired device (an **agent runner**) without syncing code to it.

Four constraints follow:

1. **One mount architecture.** There is no compatibility path for older macOS versions and no "no mount available, fall back to an MCP tool proxy" mode. When the target device has no working virtual mount, the request fails with a clear reason and no attached-workspace session starts.
2. **One native mount per platform, with `CGO_ENABLED=0` cross builds kept**:
   - **macOS (26.0+)**: Apple's **FSKit**, shipped as an App Extension inside `Kong.app`. `Kong.app` has to be installed and has to carry a provisioning profile that includes the FSKit entitlement.
   - **Linux**: the kernel's **FUSE3** (pure Go `github.com/hanwen/go-fuse/v2`).
   - **Windows**: **WinFsp** (pure Go `syscall.NewLazyDLL` calls into the native C ABI of `winfsp-*.dll`; no CGO; the WinFsp installer ships with the Kong Windows package).
3. **No project file written on the agent runner.** The virtual file system caches metadata and file content in memory only, and the mount goes away when the session is settled. The chat and the agent's own saved session do stay on the agent runner, because the chat lives there, and they can quote project code ([chat-home.md](chat-home.md) 13).
4. **Heavy work goes back to the workspace host.** Repository-wide search, compilation, tests, Git and dev servers run natively on the workspace host. The agent runner needs no project SDK, libraries or environment variables.

## 2. Roles and the three execution tiers

### 2.1 Roles

- **Workspace host**: the computer that holds the project sources, the Git repository, APFS/Git worktrees and the build tool chain. The project's files live on its disk only. [chat-home.md](chat-home.md) calls it the project's computer.
- **Agent runner**: a paired computer that runs the agent (Claude Code, Codex, Antigravity, Cursor and similar, signed in on another Mac, Linux or Windows machine) and holds the chat with its approvals. It stores no project files. [chat-home.md](chat-home.md) calls it the chat's computer.

### 2.2 Three tiers by real need

Not every "borrow another device" need requires running an agent there. The design has three tiers:

| Tier | Real need | Where it runs | Engines | Notes |
| --- | --- | --- | --- | --- |
| **Tier 1: remote model bridge** | The agent runner has a local GPU (Ollama / MLX / vLLM) or an API / network exit | **The agent stays on the workspace host**; only the model HTTP request is forwarded over Kong Mesh | Claude, Codex, Pi, OpenCode and other engines that accept a custom base URL | No file system cost; disk and builds stay local |
| **Tier 2: remote attached workspace (this document)** | Borrow the subscription of a closed-source agent that is signed in on the agent runner, or bring agents of several devices into one hive | **File access through the runner's in-memory VFS mount; search / build / test / Git run natively on the workspace host** | **All engines** (Claude / Codex / Antigravity / ACP / Pi) | Near local speed on a LAN; over a WAN repeated reads hit the memory cache and heavy work runs on the workspace host |
| **Tier 3: remote code and build environment of its own** | The agent runner is a dedicated build machine (a separate `ios-build` Mac for example) that already has the repository | **The whole session runs on the agent runner** | All engines | An ordinary chat in a project of that computer |

## 3. Architecture and code ownership

### 3.1 Data flow

```mermaid
flowchart LR
  subgraph Host["Workspace host (kongd)"]
    direction TB
    Lent["Lent folders and leases (lent_workspaces)"]
    WT["Worktree Manager (APFS / Git)"]
    WSFS["wsfs file service + fsnotify change stream"]
    Exec["Host execution (workspace_exec / search / git, project hooks and tool servers)"]
    Lent --> WT
    WT --> WSFS
    WT --> Exec
  end

  subgraph Runner["Agent runner (kongd)"]
    direction TB
    Session["Session / History / Approvals"]
    Agent["Agent process (Claude / Codex / AGY / ACP / Pi)"]
    VFSCore["Shared Go VFS core (in-memory cache + flush write-through barrier)"]
    Mount["Thin OS mount shell (macOS FSKit / Linux FUSE3 / Windows WinFsp)"]
    MCP["ctrlmcp (workspace_* / service_* / device_*)"]
    Session --> Agent
    Agent -- "POSIX file reads and writes" --> Mount
    Mount --> VFSCore
    Agent -- "MCP / DynamicTool" --> MCP
  end

  Session -- "Same two-way Mesh Link (workspace.attach)" --> Lent
  WSFS <-- "Same two-way Mesh Link (wsfs.* RPC + wsfs.changes)" --> VFSCore
  Exec <-- "Same two-way Mesh Link (workspace.* / capability forwarding)" --> MCP
```

### 3.2 Code ownership (a shared pure Go core plus three thin OS mount shells)

- **New modules**:
  - `internal/wsfs`: lease management on the workspace host, path confinement, the `wsfs.*` file operations, the read-only `.git` view, the watcher (`fsnotify`, and FSEvents on macOS) and the change stream.
  - `internal/wsfsclient`: the shared pure Go VFS core on the agent runner (in-memory inode and data LRU caches, a write buffer per open handle with a `Flush` write-through `write_seq` barrier, invalidation, scan-storm rules, mount life cycle and crash cleanup; `CGO_ENABLED=0` everywhere).
  - `internal/wsfsmount`: the three thin mount shells (they leave the `CGO_ENABLED=0` cross builds of [build-windows.sh](../../script/build-windows.sh) and [build-server-tarballs.sh](../../script/build-server-tarballs.sh) intact):
    - `mount_linux.go` (`//go:build linux`): pure Go `github.com/hanwen/go-fuse/v2` against Linux `/dev/fuse` (FUSE3, no CGO).
    - `mount_windows.go` (`//go:build windows`): pure Go `syscall.NewLazyDLL` / `golang.org/x/sys/windows` calls into the native C ABI of `winfsp-x64.dll` / `winfsp-a64.dll` (not `cgofuse`, which needs CGO), with the callbacks mapped onto `internal/wsfsclient.Core`.
    - `mount_darwin.go` (`//go:build darwin`): runs the loopback TCP bridge and starts and stops the FSKit mount.
    - `darwin/KongFSKitExtension/`: the macOS Swift App Extension (macOS 26.0+ `FSUnaryFileSystem` + `FSGenericURLResource`), which hands the kernel's file system requests to that bridge.
- **Existing modules reused and extended**:
  - Protocol registry: [methods_table.go](../../internal/kongproto/methods_table.go) (declares the `wsfs.*`, `workspace.*` and `ai.proxy.*` methods with their lane and budget).
  - Host control and execution: [remote_exec.go](../../internal/kongd/remote_exec.go), [fs_methods.go](../../internal/kongd/fs_methods.go), [worktree_methods.go](../../internal/kongd/worktree_methods.go), [agent_methods.go](../../internal/kongd/agent_methods.go), [ai_providers.go](../../internal/kongd/ai_providers.go), [workspace_ports.go](../../internal/kongd/workspace_ports.go), [node_proxy.go](../../internal/kongd/node_proxy.go).
  - Session, scheduling and capability layer: [workspace.go](../../internal/agentsvc/workspace.go), [attached_workspace_host.go](../../internal/agentsvc/attached_workspace_host.go), [lent_workspaces.go](../../internal/agentsvc/lent_workspaces.go), [mount_paths.go](../../internal/agentsvc/mount_paths.go), [workspace_attach.go](../../internal/kongd/workspace_attach.go), [ctrlmcp/policy.go](../../internal/agentsvc/ctrlmcp/policy.go), [worktree/manager.go](../../internal/agentsvc/worktree/manager.go), [room/tools.go](../../internal/agentsvc/sched/room/tools.go), [room_tools.go](../../internal/kongd/room_tools.go).
  - Packaging scripts: [build-creation-bundle.sh](../../script/build-creation-bundle.sh) (builds, signs and embeds `KongFSKitExtension`), [build-windows.sh](../../script/build-windows.sh) (puts WinFsp into the Windows package).

## 4. Protocol and RPC design

Every new RPC follows section 4 of [mesh-network.md](mesh-network.md): it is declared with its lane, budget and idempotency in [methods_table.go](../../internal/kongproto/methods_table.go), and a method that is not declared is refused.

### 4.1 Workspace attachment lease (`WorkspaceAttachment`)

Before a turn, the agent runner asks the workspace host for the project of the session with `workspace.attach` ([chat-home.md](chat-home.md) 4.1). The answer holds a lease record:

```go
type ExtraRoot struct {
	Alias    string `json:"alias"`     // such as "ue-engine"; fixed to "*" when Scope is "*"
	Scope    string `json:"scope"`     // "dir" (a named directory) | "*" (the whole host file system, only when the user turns it on)
	ReadOnly bool   `json:"read_only"` // true by default; writable only when explicitly allowed and the session is full-access
	// HostPath stays in the host's lease table and is never sent to an untrusted
	// context; the host gives a display path when a path mapping needs one.
}

type WorkspaceAttachment struct {
	AttachmentID    string      `json:"attachment_id"`          // the same for every lease of a session
	HostDeviceKey   string      `json:"host_device_key"`        // Ed25519 device key of the workspace host
	HostOS          string      `json:"host_os"`                // darwin | linux | windows (for cross-system shells and path mapping)
	HostArch        string      `json:"host_arch"`              // arm64 | amd64
	HostShell       string      `json:"host_shell"`             // zsh | bash | pwsh | cmd
	SessionID       string      `json:"session_id"`             // session ID, held by the agent runner
	WorktreeID      string      `json:"worktree_id,omitempty"`  // the lease ID of the worktree, when one is used
	RepoName        string      `json:"repo_name"`              // names the mount directory on the agent runner
	RuntimeMode     string      `json:"runtime_mode"`           // read-only | workspace-write | full-access
	ExtraRoots      []ExtraRoot `json:"extra_roots,omitempty"`  // optional: authorized outside directories, or "*" for all of them
	CapabilityToken string      `json:"capability_token"`       // random token valid for this lease only
	InitialGen      uint64      `json:"initial_gen"`            // initial workspace_gen
	ExpiresAtUnixMs int64       `json:"expires_at_unix_ms"`
}
```

Lease and outside-directory rules:
- **Smallest scope by default**: with `extra_roots` empty, a lease is bound to one project directory (or the given worktree root) and cannot reach outside it.
- **Named outside directories (an UE engine, a shared SDK, a sibling library)**: the user adds read-only outside roots in the project settings (such as `ue-engine -> UE_5.5`). When a project file that refers to an outside engine (`.uproject` and similar) is found, the UI can offer to let the agent read it, and one confirmation writes it to the project configuration.
- **Wildcard `*` (every host directory)**: the user can set `*` in the project settings or the session approval. It lets the agent reach every path on the workspace host, which saves listing each outside dependency one by one on a device the user fully trusts. `*` is never on by default. It mounts read-only, and is writable only when `read_only: false` is also set and the session is `full-access`. On a Windows workspace host, `*` projects each drive as `/.kong-extra/*/C/...`, `/.kong-extra/*/D/...`.
- **Mounting and caching of outside directories**: named outside directories and `*` mount under their own subpath (`<mount_root>/.kong-extra/<alias>/` or `<mount_root>/.kong-extra/*/`). They read single files on demand and never warm a directory or watch the whole disk with `fsnotify`, so a 50 GB engine directory or `*` causes no scan storm and uses no disk.
- **One lease per session**: every turn of a session whose project is on another computer asks for the session's lease first. The lease stays the same, with the access mode of the turn, as long as it shares the same directories; otherwise a new one replaces it. `attachment_id` is derived from the host and the session, so every lease of a session is mounted at the same path; `capability_token` is new each time and tells one lease from the next. A turn whose project cannot be shared fails, so the agent never works in a folder of its own.
- **Keeping the workspace host awake**: each renewal says whether the session runs a turn. While one does, the workspace host holds an idle-sleep assertion (macOS `IOPMAssertion`, Windows `SetThreadExecutionState`, Linux `systemd-inhibit`). A renewal follows the end of a turn at once, so the assertion goes when the last related turn settles.
- **Lease life**: a lease lasts 5 minutes. The agent runner renews it every 90 seconds while the project is mounted, and keeps asking while the workspace host is away. A lease that ran out is renewed for the same token holder: a device that slept past the end comes back with its lease. A lease that was released, and another token, are refused. A workspace host that restarts has no leases, and the runner asks for a new one. The workspace host ends a lease once it hears that the session is settled, archived or deleted, and then stops its `fsnotify` watcher.
- **Settle and reopen**: settling a session unmounts its project and gives the lease back. The chat, the agent's saved session and the row that says who uses the folder stay. A session that still runs a turn, has messages queued or has background work keeps its mount, and the end of its last turn takes it away. Reopening mounts nothing by itself: the next message asks for a lease again, mounted at the same path, and the agent goes on with the session it saved.
- **One two-way Mesh `Link` reused**: `workspace.attach`, `wsfs.*`, the `wsfs.changes` subscription and the `workspace.*` calls all go from the agent runner to the workspace host. The agent runner reuses the existing two-way Mesh `Link` through `HostDeviceKey` ([mesh-network.md](mesh-network.md#L68)) and opens no separate connection, so that the calls also work behind a one-way network ACL or an SSH tunnel.
- Every `wsfs.*` and `workspace.*` request checks that the `Principal` is a paired device that matches the lease's device, that `capability_token` is valid and that the lease has not been revoked.

### 4.2 File RPCs (`wsfs.*`) and the change subscription

| Method / topic | Lane | Budget | Idempotent | Ordered | Purpose and key parameters |
| --- | --- | --- | --- | --- | --- |
| `wsfs.stat` | `LaneNormal` | 15 s | `true` | `false` | Returns the `stat` of one path by `(root_alias, path)`: kind, size, mode, mtime, etag/version, symlink target. An empty `root_alias` is the project root |
| `wsfs.readdir_plus` | `LaneNormal` | 15 s | `true` | `false` | Returns the names and full `stat` of many entries of a directory in one answer (paged by cursor), which removes the N round trips of `ls` and traversal |
| `wsfs.read` | `LaneNormal` | 15 s | `true` | `false` | Reads a chunk of a small or medium source file by `(root_alias, path, offset, length)` (files up to 4 MiB, at most 1 MiB per call; the client asks for 256 KiB) |
| `wsfs.tree` | `LaneNormal` | 15 s | `true` | `false` | Returns the listings of the folders the host reports on, from the top down, about 1,000 entries per answer. The runner reads a project with it once instead of asking folder by folder |
| `wsfs.read_files` | `LaneNormal` | 15 s | `true` | `false` | Returns several small files (up to 64 KiB each, 256 files or 1 MiB per answer). What it leaves out is read with `wsfs.read`. With `at_start` the host names the files itself: those an agent reads when it starts |
| `wsfs.read_bulk` | `LaneBulk` | streamed, no total limit (the no-progress timeout applies) | `true` | `false` | Reads large files and binary assets over 4 MiB (UE `.uasset` / `.pak`, big logs) as a stream that bypasses the memory cache, so they do not crowd out small source files |
| `wsfs.write` | `LaneNormal` | 15 s | `false` | `false` | Writes back to the workspace host by `(root_alias, path, offset, data, truncate, mode, idempotency_key)` and returns the next `write_seq` with the `stat`. **Updating an existing file keeps its POSIX permission bits by default**, so a Windows runner cannot clear `0755` from a script of a macOS or Linux host. A file opened with truncation whose first write does not start at the beginning is cut before that write. Syncing to disk is left to `wsfs.sync` when the caller asks for that, because a sync on every small write costs a disk round trip each |
| `wsfs.mkdir` | `LaneNormal` | 15 s | `false` | `false` | Creates a directory and returns `write_seq` with the `stat` |
| `wsfs.rename` | `LaneNormal` | 15 s | `false` | `false` | Atomic rename (POSIX `replace: true` over an existing target, which supports the "write a temporary file, then rename" save) and returns `write_seq` |
| `wsfs.remove` | `LaneNormal` | 15 s | `false` | `false` | Removes a file or an empty directory and returns `write_seq` |
| `wsfs.symlink` | `LaneNormal` | 15 s | `false` | `false` | Creates a symbolic link. The link text is stored as the runner sent it; following it later still goes through the lease's rooted access, so a link cannot expose anything outside the authorized roots |
| `wsfs.setattr` | `LaneNormal` | 15 s | `false` | `false` | Changes the permission bits, the access time or the modification time of a file or directory, and only the properties that were sent. The modification time is applied last, because the other two set it to the current time |
| `wsfs.sync` | `LaneNormal` | 15 s | `true` | `false` | Flushes what was written to a file to the disk of the workspace host |
| `wsfs.lease.renew` | `LaneBackground` | 60 s | `true` | `false` | Renews the lease |
| `wsfs.lease.release` | `LaneNormal` | 15 s | `true` | `false` | Releases the lease and stops the watcher on the workspace host |
| `wsfs.open_settings` | `LaneNormal` | 150 s | `false` | `false` | Opens what lets an agent runner mount workspaces and returns the current readiness. On macOS it makes the system know `KongFSKitExtension` and opens the File System Extensions sheet. On Windows it starts the WinFsp installer, which waits at a UAC prompt for the user, so the budget is longer than that prompt |
| Topic `wsfs.changes` | Log Topic | — | — | — | Sends `{workspace_gen, changed_paths[], stats[], origin_attachment_id, origin_write_seq, reset}` by `(attachment_id, after_gen)`. `stats` holds what is at a changed path now, or that it is gone, and the new dates of the folders around it. The origin marks the runner's own writes, so they are not echoed back to it |

The change stream carries three event types. Every stream opens with a `ping` that holds the host's current `workspace_gen`, and one follows every 5 seconds with the generation of the newest report, which shows that reports still arrive. A `changes` event lists what changed since. A `revoked` event tells the runner that the host no longer has its lease.

> **Why `wsfs.read` (`LaneNormal`) and `wsfs.read_bulk` (`LaneBulk`) are separate**
> By [mesh-network.md](mesh-network.md#L119-L124), `LaneBulk` allows 4 concurrent requests per link and `LaneNormal` 32. Source files up to 4 MiB go through `LaneNormal`; binary files over 4 MiB go through `LaneBulk` and bypass the memory cache. Repeated concurrent reads of source files stay fast, and opening a large binary asset neither flushes the hot source cache nor blocks small reads.

### 4.3 Execution RPCs (`workspace.*`) and the `ctrlmcp` tools

A session whose project is on another computer has these three workspace tools in its `ctrlmcp` (one with a local project does not see them). Each calls one RPC on the workspace host:

| MCP tool | Workspace host RPC | Lane | Purpose and reused modules |
| --- | --- | --- | --- |
| `workspace_exec` | `workspace.exec` | `LaneInteractive` (start) + a subscription for the output | Reuses [remote_exec.go](../../internal/kongd/remote_exec.go), the `termsvc` PTY and `internal/agentsvc/services`. The default `cwd` is the worktree of the lease. **The command runs natively in the environment of the workspace host and may use software and tool chains outside the project directory** (UE UBT/UAT, Xcode, SDKs). Project paths in the arguments and in the compiler output, and paths of authorized `extra_roots` or `*`, are mapped both ways between host and runner mount. Short commands return at once and long ones stream their output. |
| `workspace_search` | `workspace.search` | `LaneNormal` (budget 30 s) | Runs `rg` (content regex) or `fd` (file name / glob) on the workspace host. It searches the project root by default and takes a `root_alias` (or a host path once `*` is on) to search outside directories such as engine sources. It follows `.gitignore`, skips `.git`, and returns structured matches in one round trip with paths mapped back to the runner's mount. Without these programs Kong searches itself, and also leaves out what Git ignores: the builds of a project can be a thousand times its sources. A long matching line is shown only around the match. |
| `workspace_git` | `workspace.git` | `LaneNormal` (budget 30 s) | Reuses the `fs.git_*` operations and the worktree support of [fs_methods.go](../../internal/kongd/fs_methods.go) for `status` / `diff` / `log` / `branch` / `stage` / `commit` and similar structured operations. The agent runner never scans `.git/objects` through the virtual disk. |

In an attached-workspace session these capabilities are routed to the **workspace host**, so that they cannot land on the agent runner:
- **Background services (`service_start` / `service_stop` / `service_list` / `service_logs`)**: the runner's `ctrlmcp` creates no local service record. It forwards the call with the session's ID and `CapabilityToken` over the same Mesh `Link`, so the dev server or test service runs on the workspace host and can be previewed there (following the independent lifetime and restart adoption rules of [scheduling-and-sessions.md](scheduling-and-sessions.md#L42-L52)).
- **Preview ports and device screenshots (`workspace.ports.*`, `workspace.loopback_ticket`, `portfwd.*`, `device_*`)**: also forwarded by the runner's `ctrlmcp`. In an attached-workspace session a `device_*` call without a target device means the **workspace host**, so the agent can look at the web page or UE window that runs there.
- **Everything else stays with the chat.** Session tools, visual cards, hive tools and scheduled tasks work as in any chat of the runner. A hive tool goes to the hive's computer by the hive's own link ([chat-home.md](chat-home.md) 8), not through the lease.
- **Pictures and documents**: a file sent with a message goes to the agent runner, where the chat is, and is an ordinary local file for the agent. So is a picture the agent made for the chat. Nothing is copied between the two computers before or after a turn.
- **Approval ownership**: the session's access mode and its approvals are the chat's, so a question goes to the user as a `PendingRequest` of the agent runner. The **workspace host** still enforces the access mode of the lease on every file change and command, so a read-only session cannot write there whatever the runner says. The saved approval rules of the project come with the lease.

#### Paths between the two computers

The agent runner sees the project under its mount (`<state dir>/ws/<attachment_id>/<repo_name>/`), a path that means nothing anywhere else and only exists while the mount lasts. Whatever is stored or shown names the **workspace host's** files; whatever the agent gets names its own. `internal/mountpath` does the translation inside any text, in every spelling (either separator, escaped spaces, `~`, Windows drive letters and Git Bash, outside folders under `.kong-extra`).

| What crosses | Direction | Who translates |
| --- | --- | --- |
| Replies, tool calls, file changes, turn diffs, approval requests, history read from the agent's saved session | agent to chat | `internal/agentsvc/mount_paths.go`, on the agent runner |
| The message, context added to it, answers to requests | chat to agent | the same. The stored message stays as the user wrote it |
| `workspace_exec` command, arguments, environment and output; `workspace_git` paths; forwarded tool arguments and results; input and output of project hooks and tool servers | both | host `workspace.*` handlers |

- Text still streaming is held back where a path may have begun and not ended, so a mount path is never shown.
- **Hive messages**: a file a member on another computer shares is copied to the computers that read it, unless they have it in the lent folder ([chat-home.md](chat-home.md) 8).
- Clients read any mount path inside the session's project folder (`kit.JoinRemoteOrLocalPath`), which covers chats stored before this translation.

### 4.4 Tier 1 remote model bridge RPC

- The workspace host runs a loopback HTTP proxy (bound to `127.0.0.1` only, with a short-lived bearer token per session).
- `ai.proxy.stream` (`LaneInteractive` start + a streamed response) lets the workspace host forward an Anthropic- or OpenAI-compatible inference request over Kong Mesh to the `aiProviders` of a paired agent runner or to its local inference service (Ollama / MLX / vLLM): the agent stays local and only the remote GPU or model gateway is borrowed.

## 5. Shared Go VFS core and consistency (`internal/wsfsclient`)

### 5.1 In-memory cache and invalidation

- **Cache layout**: each mount keeps its own cache in memory:
  - Metadata table (path to `stat` and to the listing of a directory), bounded by count (50,000 stats, 8,192 listings).
  - **How long a copy counts**: the listing of a folder the host promised to report on counts until a report changes it, and so do the `stat` of its entries and the pages of its files. It answers for names that are not in it as well. This holds as long as the change stream was heard within the last 20 seconds. Everything else, and everything from a host that promises nothing, counts for 3 seconds in an OS mount (30 by default, 1.5 for a "not found" answer).
  - Page cache for file content (64 KiB pages, 256 MiB for all shared projects of a runner together; the project read longest ago gives up pages first, and one nobody read from for 30 minutes gives up all of them, as all do when the system runs short of memory; **never written to disk**).
  - **Large-file threshold (4 MiB)**: a file over 4 MiB stays out of the page cache and is read in chunks through `wsfs.read_bulk`, so opening a large binary asset or log does not flush the hot source cache.
- **Read path**:
  - A directory listing pulls the metadata of all entries at once with `wsfs.readdir_plus` and fills the directory and child `stat` caches;
  - A repeated read of a cached source file, rule file or `stat` is answered from memory with no network round trip;
  - A file is fetched in pieces of 256 KiB, at most 8 under way per mount, and readers of the same piece share one request. A file read from front to back is fetched up to 2 MiB ahead; reading only its start fetches nothing more. One 64 KiB page per round trip had held a picture to 0.65 MB/s over an 80 ms road, whatever the line could carry; the pieces read it at 4.3 MB/s on an 80 Mbit/s line and fill a 16 Mbit/s one.
  - **The whole project at once**: a mount that has no copies, or lost them, fetches all listings with `wsfs.tree` as soon as a program asks for something (up to 20,000 entries; again after 10 seconds at the earliest, or 20 times as long as the last time took).
  - **What an agent reads when it starts**: the listings and these texts are fetched ahead, beside the mounting and with each message that finds them missing: the `.git` view, the instruction files at the root (`AGENTS.md`, `CLAUDE.md`, `GEMINI.md` and their variants), and the texts in the folders of the agents (`.claude`, `.agents`, `.codex` and similar), of a skill only its `SKILL.md`. The host picks them (`internal/projectsetup/start.go`), leaves out the files of [chat-home.md](chat-home.md) 6.1, and sends at most 200 files and 512 KiB. An agent then starts without asking for anything: with 20 skills over an 80 ms road its start had cost 7 round trips one after another and 0.67 s, now none after the mounting.
  - **Many small files**: a search or a build reads one small file after another. Once two of them had to be fetched, each within 2 seconds of the answer before, the client fetches the files that follow in one `wsfs.read_files` request: 16 files at first, twice as many each time after, up to 192 files or 512 KiB, and those of the next folders once the program went from one folder to the next. The next request leaves when half of these are used up. Without a kept listing, a second lookup in one folder brings its listing, and a program that lists folder after folder gets the next ones ahead (up to 16). At most 16 such requests are under way. What was fetched ahead is ordinary cache content under the rules below.
  - **Measured** over an 80 ms road with 1,200 files of 2 KB in 60 folders, before and after these rules: looking at every file 61 requests and 0.5 s, now 35 and 0.3 s; reading every file 1,246 requests and 14 s, now 17 and 1.5 s; doing either again a few seconds later as many requests as the first time, now none. While one other file of the project changed 16 times a second, looking at every file took over 20 s, and now takes as long as without that.
  - **Large files from front to back**: a file over 4 MiB that is read on from where the last read ended is fetched in pieces of 1 MiB, 3 under way at once, checked against the version the read began with and dropped once read. Reads here and there go straight to the host.
  - A lookup or read that got no answer in time is asked once more before the program sees an error.
- **Invalidation and self-echo suppression**:
  - The workspace host watches the bound project directory recursively with `fsnotify`, on macOS with FSEvents (leaving out `.git/objects` and the noisy build output directories). A change raises `workspace_gen`, and `wsfs.changes` sends the changed paths.
  - An event carries `origin_attachment_id` and `origin_write_seq`. A runner drops the batches that carry its own origin, because its own write already updated its cache. One batch can mix a write made through this lease with a change another program made in the same window, so the host sends the two groups apart. The host remembers what the runner's change left behind (kind, size, date): a path that looks different by the time it is reported was changed by someone else, and is reported as such.
  - A change from outside corrects the memory cache by the `stats` of the event, or drops what is known about a path that comes without one, and is passed on to the OS mount (Linux FUSE `NotifyEntry` / `NotifyContent`, the FSKit refresh of section 6.2, the WinFsp invalidation).
  - **Order**: reports and replies travel on streams of their own and overtake each other. Each carries its generation. An answer that was asked for before its path changed is not kept, a reply does not undo a newer report, a report does not undo a newer reply, and where neither is known to be newer the host is asked again. A change of another path has no effect on an answer that is under way.
  - **A change without a reply**: when a change made here fails or gets no answer, the copies of its paths are dropped, and once more when the host reports it as this runner's own within two minutes.
  - **Names**: a host other than Linux opens a file under several spellings. A name that could be another spelling of a listed one (letter case, `~`, `:`, a trailing dot or space, anything beyond ASCII) is looked up at the host.
- **What the promise rests on** (`internal/wsfs/watch_told.go`): the host promises reports only for a folder that is watched, and remembers what it told the runner about each entry (at most 50,000 per lease).
  - It compares that with the disk when a turn begins, every 30 seconds while one runs and every 5 minutes otherwise, for at most 1/200 of the time. What differs is reported, and the watch of that folder is replaced. The date of a folder that is not watched is part of the comparison.
  - When the system drops reports, the runner is told to start over. After three such losses within a minute nothing is promised for 5 minutes.
  - The reports of the system are taken into a queue at once and handled from there. On Windows, adding a watch waits for the thread that delivers the reports, so handling a report directly could block both for good. The queue begins before the first folder is watched, because files may change during the first walk too.
  - A folder that was removed or moved and made again is watched anew.
  - **One watch per project on macOS** (`internal/wsfs/tree_watch_darwin.go`): all leases of a folder share one stream of FSEvents, the system's own record of changes in a whole tree. It takes no file handle for what is in the tree. Each lease keeps its own record of what its runner was told and which changes were the runner's own. A lease that joins takes over the list of folders from one that has it.
    - The system says that something happened to a path, collected over a few milliseconds, so the disk is looked at to tell how it ended.
    - It reports a file only once the program that writes to it closes it. A file the runner reads or writes is therefore also watched by itself, in every folder, so that a growing log is reported.
    - `workspace_exec` names what the command changed. The reports come about 12 ms late, so the host makes a small file of its own and waits until that is reported, twice, because reports close together can change places. On another disk than that of the temporary files it waits 50 ms instead.
  - **Handles on macOS**: watching a single file holds a handle open. All leases of the process together take at most a quarter of the handles Kong may have for it. Without one left, a file takes the place of the one its lease used longest ago.
- **Folders that are not watched** (`node_modules`, `.build`, `target` and similar, and whatever is past the limit of 4096 watched folders, on macOS 65,536): the system of the runner keeps what it learned about a file, so a change has to reach it before a program opens the file again. The host therefore follows what the runner asked about:
  - **Files that exist**: a file the runner looked at, read, wrote or got in a listing of at most 256 entries is watched on its own, at most 1024 per lease; the one used longest ago goes first. On Windows such a watch would hold the folder of the file open and could keep a build from deleting it, so there only the comparison below applies.
  - **Names that are missing**: the host remembers the names the runner asked for in vain (at most 4096 folders and 65,536 names per lease) and looks at the dates of their folders every second, for at most 1/200 of the time. A name that appeared is reported like any other change. This covers the main project root, not the outside directories of section 4.1.
  - **Comparison**: every answer of the host that brings a `stat` is compared with the copy the runner had, also when that copy ran out of time. A file that differs (kind, size, date) loses its cached pages and is reported to the mount.
- **A read is one version of a file**: each cached page carries the version of the file it came from. A read whose pages come from different versions starts over, at most 3 times; a file that changes all the time, such as a log, is then returned as it was read.
- **A request that finds its file missing** (`wsfs.read` on a path the cache still has, for example) makes the client ask again about that path and the folders above it, so the next try of the program does not fail on the same old copy.
- **Files created read-only**: a program may write to a file it created with mode `0444` until it closes it, which is how Git stores an object. Here every write opens the file anew, so the host remembers the files the runner created that way (at most 256 per lease) and lets it write to them until their permissions are set again.

### 5.2 Read-write causal barrier (no stale reads across devices)

The most common problem of running on two devices: the agent writes code and at once calls `workspace_exec` to run the tests, or `workspace_exec` ran `go generate` and the agent reads the generated file. With only an asynchronous watcher, the agent reads the old version. The write-through with a sequence number closes that gap:

```mermaid
sequenceDiagram
  participant Agent as Agent runner agent
  participant VFS as Agent runner VFS core
  participant MCP as Agent runner ctrlmcp
  participant Host as Workspace host kongd

  Agent->>VFS: write(chunk 1..k) -> merged in the handle's write buffer
  Agent->>VFS: close() triggers a synchronous Flush() / fsync()
  VFS->>Host: wsfs.write(path, coalesced_data, idempotency_key)
  Host-->>VFS: ok (write_seq = 42, stat)
  VFS-->>Agent: Flush() / close() returns success

  Agent->>MCP: workspace_exec("go generate ./... && go test ./...")
  MCP->>VFS: read current latest_write_seq (= 42)
  MCP->>Host: workspace.exec(cmd, min_write_seq = 42)
  Note over Host: starts the child process once every write <= 42 is on disk
  Host-->>MCP: exit_code=0, output, workspace_gen=108, changed_paths=["gen_zz.go"]
  MCP->>VFS: invalidate changed_paths=["gen_zz.go"] and advance gen=108
  MCP-->>Agent: return the output of the command

  Agent->>VFS: read("gen_zz.go")
  Note over VFS: the cache was invalidated, so the latest version comes from the workspace host
  VFS->>Host: wsfs.read("gen_zz.go")
  Host-->>VFS: the generated content
  VFS-->>Agent: return the latest content
```

The rules:
1. **A write buffer per handle, written through in `Flush` / `Fsync` (never deferred to the asynchronous `Release`)**. The kernel splits a file write into many `write(offset, buf)` calls. `wsfsclient` merges the writes of an open handle in memory, so that no `write` costs a serialized network round trip. The write-through happens in the hook that blocks the user's `close()` (`Flush`, and `Fsync` / the WinFsp `Cleanup` / `Flush` / FSKit `synchronize`), which returns only once the host has confirmed every piece. A large save sends pieces of 512 KiB while the program goes on writing, up to 4 at once; the piece that creates or cuts the file goes alone, and so does one that overlaps a piece under way. A piece that got lost goes back into the buffer, and the flush sends it again or reports the error. On macOS one large `write` of the system is sent as pieces of 1 MiB, 4 at once, and answered when all have arrived. **The write-through must never move to FUSE's asynchronous `Release` callback**, which runs after `close()` returned and would break the barrier.
   The `wsfs.*` changes of a client therefore run side by side, not in one queue. The host numbers a write and looks at the file in one step, so the highest `write_seq` carries the newest size and date, and the client takes the `stat` of a reply only when no newer one came before it.
2. **Barrier before execution**: every `workspace_exec` / `workspace_search` / `workspace_git` call carries the runner's current `latest_write_seq`. The workspace host starts the process only once every write up to that number is on disk.
3. **Invalidation after execution**: the three RPCs return the `changed_paths` seen while they ran and the latest `workspace_gen`. Unless the change stream delivered everything up to that generation already, the runner **invalidates its memory cache and the OS mount before it hands the tool result to the model**.

### 5.3 `.git` view and scan-storm protection

- **The `.git` of a worktree**: in a Git worktree created on the workspace host, `.git` at the root is a text file with the absolute path of the host (such as `gitdir: /Users/someone/Kong/.git/worktrees/wt-1`). An agent runner cannot resolve that path.
- **How it is handled**:
  - `wsfs` projects the root `.git` on the host as a **small read-only directory**: a generated `.git/HEAD` (the current branch name or the detached HEAD commit) and a minimal safe `.git/config` (no credentials, no absolute paths of the host). `.git/objects`, `.git/pack`, `.git/logs` and similar stay hidden, so a tool on the runner cannot walk the object database.
  - The view is reported like any other file: the host watches the folders that hold the two files, wherever a worktree has them, and a report names `.git/HEAD` when the branch changes. The view has the date of the newer of the two. Agents look at it when they start and before each message.
  - A host whose file system ignores case opens `.git` for `.GIT`. That spelling reaches the same read-only view when the host would resolve it to `.git`; on a host that tells the names apart, `.GIT` is another directory or nothing at all.
  - `.gitignore` stays readable, so the agent and helper tools still know the ignore rules.
  - Every real Git read and write and every diff runs on the workspace host through `workspace_git` or `workspace_exec`.
- **Scan storms and heavy local commands**:
  - Large and busy directories (`node_modules`, `target`, `build`, `.venv`, `.next`, `DerivedData`, `.gradle`, `Intermediate`, `Saved`) are "single file on demand" by default: a known path can be opened (to read the type definitions of one package for example), a directory is never warmed, and `readdir_plus` is paged (at most 512 entries per page).
  - For engines whose built-in shell cannot be switched off (Codex / Antigravity / Cursor), the runner's VFS watches each mount for unusual traversal or bulk writes in a short window (thousands of directory scans or many build outputs within 2 seconds, for example). When that happens it rate-limits non-interactive traversal to protect the Mesh link, and adds a note to the session that points at `workspace_search` / `workspace_exec`.

### 5.4 Security boundary

- **Root confinement and explicit grants**:
  - The project root and every named `extra_roots` directory are reached through their own confined root handle (Go 1.24+ `os.Root`), which stops `..` and symbolic links that lead outside the authorized directory;
  - Only when the user set the `extra_roots` wildcard `*` may `wsfs` and `workspace_search` reach any path on the workspace host. Without `*`, every path outside is refused.
- **Read and write permission is enforced**:
  - With `runtime_mode == "read-only"` the workspace host refuses every `wsfs.write` / `mkdir` / `rename` / `remove` / `symlink` / `setattr` and every `workspace_exec` that writes;
  - Named `extra_roots` and `*` are read-only unless `read_only` is explicitly off and the session is `full-access`.
  - The permission bits and times of a symbolic link belong to its target on the host. `wsfs.setattr` leaves them alone on a link and reports them as they are, because changing them would reach outside what the lease authorized.
- **Audit and authorization**: the existing device pairing check (`authorizeLinkRequest`) and the `remote.exec` audit log are reused. Every `workspace.exec` and every access to an outside root is logged with its `attachment_id`, `session_id` and the calling device key.

### 5.5 Cross-system semantics, no kernel hangs, long paths

1. **Both directions across systems (a Windows workspace host with a macOS or Linux agent runner, for example)**:
   - **Shell awareness**: `WorkspaceAttachment` carries `host_os`, `host_arch` and `host_shell`. They go into the runner session's persistent system instructions and the `workspace_exec` description, so that a macOS agent does not send `export` or `bash`-only syntax to a Windows workspace host.
   - **Paths normalized both ways**: the path mapping of `workspace_exec` and `workspace_search` handles `\` against `/`, Windows drive letters (`D:\...` against `/.kong-extra/*/D/...`) and the line format of compiler errors (`file.cpp(42)` against `file.cpp:42`).
   - **Permission bits kept**: `wsfs.write` keeps the POSIX mode of the host file when a file is edited across systems, so a save from Windows cannot clear the execute bit of a script.
   - **Atomic save and Windows handle semantics**: `wsfs.rename` replaces atomically as POSIX does; the WinFsp shell supports marking an open file for deletion (`SetFileDisposition`); file operations on a Windows host use the long path prefix (`\\?\`) to stay clear of the 260-character limit.
2. **No kernel hang when the network drops or a machine restarts**:
   - Every `wsfs.*` call has a deadline (10 to 15 seconds by default). When the Mesh link is `Down` (not `Restarting`) a call fails at once with `EIO` / `ETIMEDOUT` instead of waiting for the deadline, so no kernel file system thread blocks forever and no process ends in an uninterruptible state.
   - While the link is `Restarting`, a call waits for a short grace period (15 seconds) and then fails the same way.
   - **Coming back by itself**: a request that meets a lease which ran out renews the lease once and is sent again, and a failed request never marks the client down. The renew loop asks again every 3 seconds while the workspace host is away. The change stream reopens by itself (after half a second; after three quarters of a second when opening it fails).
   - **A gap in the stream clears the cache**: every new stream opens with a `ping` that carries the host's current generation. A generation above the last one this client saw on a stream means the stream was down while the workspace changed, and the changes of that gap were not delivered: nothing cached can be trusted, so the cache is cleared and the mount is told that everything may have changed. The generation reported by a read or a renewal does not count for this, because it says the host moved on, not that this client saw each change.
   - **A host that lost the lease ends the mount**: when the workspace host answers that it has no lease for this token (it restarted, or the session let go of the workspace), the client is revoked, the mount is removed and later calls fail at once with `ErrLinkDown`.
   - **Errors keep their meaning across systems**: the workspace host runs another operating system than the runner and its error arrives as text. `wsfsclient.ClassifyError` sorts an error into a kind (`not found`, `exists`, `permission`, `not empty`, `is a directory`, `link down`, `busy`, `too large`, `no space`, `unsupported`, ...), and each mount shell turns the kind into its own errno or NTSTATUS. Whether a lease ran out is decided by the reason at the end of the message only, so that a path such as `notes/lease expired.md` does not make a missing file look like a lapsed lease.
   - **Unmount order**: the agent process group is stopped first, then the mount is unmounted. When an outside process holds the mount point past a timeout, the platform's forced unmount runs (lazy unmount on Linux, force unmount on macOS, closing the volume handles on WinFsp), so an agent runner is never left hanging.
   - **One mount at a path**: mounting and unmounting the same `attachment_id` never overlap. A runner that gets a new lease removes the mount of the old one first, and the end of an old lease leaves a newer mount alone. Removing a mount point only removes empty folders: a mount that did not go away shows the project of the workspace host, so nothing in it may be deleted.
   - **A mount the system removed is put back**: the operating system can remove a mount without telling Kong. macOS ends every running copy of the file system extension when `Kong.app` is replaced, which an update does, and the folder is then empty. So a mount is asked for at the system, not taken from Kong's records: `MountHandle.Mounted()` reads the system's list of mounts, which no file system has to answer for, and reports a mount gone only when the list showed it once and no longer does. Before a turn, a folder whose mount is gone is mounted anew, and a mount that cannot be made refuses the message with `mount_unavailable`. Beside that the runner looks at its mounts every 5 seconds and makes a removed one again at the same path with `MountHandle.Remount()`, so a running turn has its folder back within seconds; while that fails it tries again after a wait that doubles up to a minute. On macOS the folder a workspace is mounted on allows no writing, so that a program which writes while the mount is away gets an error and does not leave its files on the runner ([incident](../incidents/2026-12-26-an-update-emptied-the-project-folders.md)).
   - **Replacing `Kong.app` waits for working chats**: `ServerStatus.folders_in_use` counts the sessions whose agent works right now in a mounted workspace. `kong update install` and `kong update push` wait for zero before they replace the app, and `--now` skips the wait. The automatic update already waits for every running turn. The file system extension's source is part of the server's identity (`script/server-domain-hash.sh`), so a new extension always comes with a server restart.
   - **A runner that cannot mount says so in the chat**: when the runner's node card reports `fskit_disabled` (or WinFsp missing), a chat that borrows its project shows a notice with Set Up above the message box on every device, also while a turn runs. The runner announces the change with `node_card_changed` after the first failed remount and after the remount that follows, and the app connected to that server applies the event itself.

## 6. Mount shells (`internal/wsfsmount`)

### 6.1 Shared interface and failure meanings

```go
type MountHandle struct {
	AttachmentID string
	MountRoot    string
	Client       *wsfsclient.Client
	// unmountFn removes the mount of the operating system
}

// Unmount removes the OS mount and closes the client with its caches.
func (h *MountHandle) Unmount(force bool) error

type Mounter interface {
	CheckAvailable() (ready bool, status string)
	Mount(ctx context.Context, client *wsfsclient.Client, repoName string) (*MountHandle, error)
}
```

- **One mode only**: an agent runner calls `CheckAvailable()` before it advertises that it supports attached workspaces, whenever a device list is refreshed, and again in `Mount`.
- `CheckAvailable()` answers a status code. Each code means one thing to the user, and the settings page and the device picker offer only the action that helps for it:

| Status | Meaning | What Kong offers |
| --- | --- | --- |
| `ready` | The mount works | Nothing is needed |
| `fskit_disabled` | macOS: the extension is in the bundle and the system knows it, and the user has not turned on its switch | Opens the File System Extensions sheet |
| `fskit_missing` | macOS: this Kong build has no `KongFSKitExtension` | Nothing in the app; update Kong |
| `winfsp_missing` | Windows: WinFsp is not installed | Runs the installer that ships with Kong |
| `fuse_unavailable` | Linux: `/dev/fuse` cannot be opened | Nothing in the app; install FUSE3 |
| `unsupported_os` | macOS older than 26, or a 32-bit Windows build | Nothing |

- **No fallback**: `Mount` returns `ErrMountUnavailable` with the status and a detail that says what to do, for example "KongFSKitExtension is off. Turn on \"Kong Remote Workspace FS\" in System Settings -> General -> Login Items & Extensions -> File System Extensions".
- `OpenMountSetup` returns `ErrMountSetupCanceled` when the user declines the system prompt that starts the setup, such as the UAC prompt of the WinFsp installer. The interface then stops waiting and does not report an error.
- The mount directory is `<stateDir>/ws/<attachment_id>/<repo_name>`. Both name segments are reduced to letters, digits, dot, underscore and dash.

### 6.2 macOS (26.0+): FSKit

- **SDK floor and mount method**:
  - `FSGenericURLResource` arrived with FSKit V2 in **macOS 26.0** (V1 of macOS 15.4 only supports the block device resource `FSBlockDeviceResource`, not a URL mount), so macOS needs **26.0 or later**, and the agent runner must have `Kong.app` installed (a plain server tarball cannot register an App Extension with the system).
  - The mount goes through `/sbin/mount -F` and a `kongws://` URL resource on both releases. On **macOS 27.0+ (FSKit V3)** the volume also adopts `FSVolume.DataCacheHandler` and answers every open with `.noCache`, so the kernel sends each read to the extension instead of keeping what it read. It still keeps the size of the file. **macOS 26.x** has no such handler and keeps the content as well. Both keep the name of a file the host deleted, and the answer that a name is missing. The kernel refresh below keeps the kernel's copy current on both.
- **Architecture**: `Kong.app` contains the Swift App Extension `KongFSKitExtension`, a subclass of `FSUnaryFileSystem` that declares `FSSupportedSchemes: ["kongws"]`.
- **Bridge**: the agent runner's `kongd` starts an NDJSON RPC service on a temporary port of `127.0.0.1` behind a random token. `KongFSKitExtension` connects to `kongws://127.0.0.1:<port>/?token=<token>` and only forwards: `lookupItem` / `enumerateDirectory` / `read` / `write` / `synchronize` / `createItem` / `removeItem` / `renameItem` and similar callbacks become RPC requests to the `internal/wsfsclient` core of `kongd`. The extension runs sandboxed with `com.apple.security.network.client` only and uses no App Group. The token travels in the URL, which the mount table shows to the other local users of the same Mac.
- **Left alone by Spotlight and Finder**:
  - The mount uses `MNT_DONTBROWSE` (`nobrowse`), so no volume icon appears in the Finder sidebar or on the desktop;
  - `wsfsclient` always shows a read-only empty `.metadata_never_index` in the virtual root, which keeps Spotlight from indexing the whole remote repository.
- **Entitlement and signing**: the Developer ID provisioning profile of `app.kong.fskit` must include `com.apple.developer.fskit.fsmodule`; `fskitd` refuses to load an ad-hoc signed extension without an embedded profile. [build-creation-bundle.sh](../../script/build-creation-bundle.sh) looks for the `MAC_APP_DIRECT` profile of `app.kong.fskit`, builds the `.appex`, embeds `embedded.provisionprofile` and signs it. A `--release` build without the profile fails instead of silently producing a package without the extension.
- **Registering the extension**: the system learns about an app extension when its app is registered. `Kong.app` updates in place, which can leave the new copy unknown to `pluginkit`: the extension is then missing from System Settings and there is nothing to turn on. `moduleState()` registers it with `pluginkit -a` when it is not listed, and `wsfs.open_settings` does the same before it opens the sheet. An in-place update keeps the registration and the on state.
- **First enable**: macOS does not turn on a third-party FSKit extension by itself. Once after installing, the user turns it on in System Settings -> General -> Login Items & Extensions -> File System Extensions (in Simplified Chinese: 系统设置 -> 通用 -> 登录项与扩展 -> 文件系统扩展). The switch carries the display name of the extension, "Kong Remote Workspace FS", and it is listed first in that sheet.
  - `OpenMountSetup` opens the sheet directly with `x-apple.systempreferences:com.apple.ExtensionsPreferences?extensionPointIdentifier=com.apple.fskit.fsmodule`. The query is not documented. When it does not open, it falls back to the Login Items & Extensions pane.
  - `CheckAvailable()` establishes the state in the order of what changes least often to what the user decides last: the macOS release, whether the bundle holds `Kong.app/Contents/Extensions/KongFSKitExtension.appex`, whether the system knows it, and whether the user turned it on. A missing extension shows "not included" (`fskit_missing`); one that is known and switched off shows "needs turning on" (`fskit_disabled`). The two are never mixed. The bundle identifier used to ask `pluginkit` is read from the `Info.plist` of the `.appex` that was found, not written into the code.
  - The user's choice is read from the record that `fskitd` keeps, `~/Library/Group Containers/group.com.apple.fskit.settings/enabledModules.plist`: an array of the bundle identifiers the user turned on. With `app.kong.fskit` in it the status is `ready`; without it the status is `fskit_disabled`. Both were measured on macOS 26 (section 11).
  - macOS 27 keeps that record from other programs, and `pluginkit` prints `+` for the module whether its switch is on or off. There `CheckAvailable()` asks `/sbin/mount` to mount an address that leads nowhere, which never mounts anything: `Module app.kong.fskit is disabled!` means off, and a failure at `Loading resource:` means on. Both texts are fixed English strings of `/sbin/mount`. An answer of on is kept for a minute, because asking starts the extension; an answer of off is not kept, so turning the switch on shows at once.
  - Nobody waits for this answer (`internal/kongd/system_access.go`). The server finds out once when it starts, outside its lock, and gives everyone the last answer. One older than 30 seconds is found out again beside them, and the other computers hear of every change. Only **Check Again**, **Set Up**, and mounting a folder while access is known to be off find it out first. Until 2026-12-24 every status, start answer, and card ran up to five programs of the system, partly while all other requests waited.
  - When the system says nothing either way, the state is unknown and the mount itself answers. A state that could not be established is reported as off, because the user still has to turn the module on before anything else helps.
  - Known limit: `fskitd` also keeps the list in memory. A record removed by editing the file behind its back leaves the system loading the module while Kong reports off. System Settings updates both, so this does not happen to a user.
- **The server finds the extension**: the Kong Server helper runs from a version copy under the state directory and cannot reach `Kong.app` by walking up from its own executable. The launcher (`daemonctl`) therefore writes `KONG_FSKIT_APPEX_PATH` into the environment, pointing at the extension inside the host `Kong.app`. `wsfsmount` looks in this order: that variable, upward from the directory of the executable, `~/Applications/Kong.app`, `/Applications/Kong.app`. The status check of the server and `wsfs.open_settings` both use this path.
- **The kernel refresh: a changed file**: on macOS 26 the kernel keeps the data it cached for a file and never asks the module again after the workspace host changed the file. `stat` shows the new size while a read returns the old bytes, or a prefix of the new content followed by zeros, and it stays that way after 12 to 77 seconds. Only a change of the modification time, or a size change made through the mount, makes the kernel drop its cache. Setting the times that the host already has does nothing. macOS 26 has no call for dropping the cache of one file. A file the kernel was already brought in step with, by size and date, is left alone when it is reported again, as every file is after a break in the connection. A write through the mount, another state in any answer to the kernel, or a read past the end the host has makes the next report count again, and so does a report within 3 seconds, which may be a second change with the same date.
  - `kongd` therefore makes three system calls on the mount for a file that the host reported changed. The bridge and the extension answer them, and nothing reaches the host:
    1. `os.Chtimes(path, atime, mtime)` with the marker modification time (`2_147_483_000` seconds and `123_456_000` nanoseconds) and an access time that carries the size (milliseconds past `2_100_000_000` seconds). The extension takes the times, stores the announced size on the item and replies with the real attributes.
    2. `os.Truncate(path, size)`. When the size equals the announced one, the extension consumes the request and does not forward it. Its reply carries the marker time, and the kernel drops its data and takes the size. A size that differs from the announcement belongs to a program and is forwarded normally.
    3. `os.Chtimes(path, atime, mtime)` with the real modification time. Until then the kernel shows the marker as the date of the file.
  - The order matters: marker time first, then size. `KongFSFileSystem.swift` knows the same markers.
  - The refresh runs only when the workspace is really mounted and the installed `.appex` declares `KongRefreshProtocol` 1 or later in its `Info.plist`. That protects a new `kongd` with an old extension, which would pass the far-future time on to the host.
  - It runs for every change the host reports, through the invalidation callback of the client, for 16 files at a time. The bridge keeps a list of what the kernel was told about each path (at most 65,536 paths), and a path the kernel never asked about needs no correction. A report without paths means changes were missed; the refresh then covers the files the mount handed out lately (at most 4096; then the list starts over) and every name the kernel holds to be missing. Reports are queued and merged. Unmounting waits at most 5 seconds for the work.
  - A read that asks for more than the file has means that the kernel still goes by the size from before a change. It fails with `ESTALE` and the file is corrected at once, because the alternative is a file with zeros at its end. On macOS 27 the kernel asks for less than 512 bytes past the end of a file, so a larger overhang tells; on macOS 26, whose rounding was not measured, only a read that begins past the end does.
  - A short read is filled with zeros up to its end. Before, the kernel showed whatever was in the buffer after the end of a file that was cut short.
  - Measured with the final build on macOS 26.5.2: a file that grew, a file that grew without being looked at since, a file rewritten with the same length and a file that was cut short all read fresh through a new open, and the modification time on the host did not change.
- **The kernel refresh: names**: macOS settles what a path is once it knows the name. `kongd` corrects that by requests through the mount which the bridge answers itself, so nothing is removed or created on the host:
  - **A file or folder the host deleted**: the kernel keeps the name and then refuses to create it again. `kongd` removes the name through the mount (`unlink` or `rmdir`). A kernel that has the name asks about the file a thousand times before it removes it, so the bridge says "missing" 8 times and then shows the file once more. When a program created the file again in the meantime, the bridge answers `EBUSY` and nothing is lost.
  - **A folder that went with everything in it**: only the topmost missing folder is removed. The kernel takes about 12 seconds for a name whose folder is gone as well, and everything below is forgotten with the folder.
  - **A path that is something else now** (a file that became a folder or a link, a link with another target): the old name is removed the same way, and the next lookup finds what is there.
  - **A name that was missing and exists now**: the kernel keeps the answer "missing" for good, and neither a listing nor a touch of the folder changes that. `kongd` calls `mkdir` with the name and the bridge answers that the name is taken, which makes the kernel look again.
- **Extended attributes stay on the runner**: macOS writes a companion file (`._name`) for nearly every file a program creates on a volume without extended attributes. The bridge keeps them in memory, at most 8 MiB each and 64 MiB for a mount, until the mount ends. On the host they would be stray files in the project, and each costs dozens of requests. Only what macOS writes is kept back: a file with such a name and other content goes to the host, and so does every request for a companion the host already has.
- **Limits of the refresh that stay**: a program that holds a descriptor open across the change reads the old content until it reopens the file (the close-to-open behavior of NFS). A program that opens a file in the moment between the change and its correction can fail once, or read the old version. A program's own truncate that arrives between the calls on the same file is applied normally.
- **Writes to an item that lost its path**: data written through a descriptor of a file that was removed or replaced belongs to that file, as on a local file system, where the kernel writes it into the inode that lost its name. This file system reaches files by path, so such a write is counted and dropped. It never creates the path again.
- **Diagnostic logging**: the extension logs every operation and path only in a build made with `-D KONGFS_TRACE`. Releases do not log the paths of a workspace.

### 6.3 Linux: FUSE3

- **Architecture**: pure Go `github.com/hanwen/go-fuse/v2` against the kernel's `/dev/fuse` (user space only, no root, `CGO_ENABLED=0` kept).
- **Mount path**: `<state dir>/ws/<attachment_id>/<repo_name>`, as on the other systems. It holds only the empty mount point; no file content is written.
- **Kernel cache**: entries, attributes and negative entries time out after 500 milliseconds, so what the host changed reaches a program within half a second even without a report. `DirectMount` (FUSE3) is on, writes go in units of at most 128 KiB, extended attributes are off, and other users of the machine cannot reach the mount.
- **Handles**: what a program does to a file it keeps open behaves as on a local disk. What was written is cut by a truncation through the same handle, and closing the handle does not bring it back. Another handle of the same file reads what this one wrote before either is closed, and reports the length. A file renamed while open takes its handle along: what is written after the move is in the moved file, and the old name stays gone. A file removed while open stays removed when more is written to it. Another file renamed onto one that is open keeps its own content, and the handle of the old one does not change it.
- **Availability**: `/dev/fuse` has to be openable by the user of `kongd`. A rootless container that is not given the device reports `fuse_unavailable`.

### 6.4 Windows: WinFsp

- **Architecture**: pure Go `syscall.NewLazyDLL` and `golang.org/x/sys/windows` call the native C ABI of `winfsp-x64.dll` / `winfsp-a64.dll` directly (`FspFileSystemCreate` / `FspFileSystemSetMountPoint` / `FspFileSystemStartDispatcher`), and the callbacks go straight to the shared `internal/wsfsclient.Core`. **`cgofuse` is not used**, because it needs CGO, so [build-windows.sh](../../script/build-windows.sh) and [build-server-tarballs.sh](../../script/build-server-tarballs.sh) keep their `CGO_ENABLED=0` cross builds. Kong ships Windows builds for amd64 and arm64 only; the callbacks are word-size specific, so a 32-bit build reports `unsupported_os`.
- **Arguments of a callback**: WinFsp passes each argument of a callback in one machine word. A 32-bit or 8-bit argument (`ULONG` lengths, `UINT32` attributes and options, `BOOLEAN` flags) arrives in a word whose upper part is not defined, so each of them is read through a mask (`uint32(...)`, `byte(...)`) and never as a whole word. An unmasked read of the write length once turned a 23-byte write into an allocation of 2,121,713,844,247 bytes, which used up the whole commit charge of the machine and stopped it. A callback also declares every argument, the ones it does not use included, because leaving one out moves each later argument onto the wrong word.
- **Names in the spelling of the host**: Windows matches names without regard to case, and WinFsp hands the mount names it put together itself in upper case, such as the old name of a rename and the directories of a new name. The workspace host may tell two spellings of a name apart, as Linux does, so before a name is used, each part of it has to be looked up in the listing of the directory above and spelled the way the host spells it. From the first part that has no match on, the name stays as it came, which is what a new name is made with. Without this step a rename and a delete of such a name fail on the host. A rename that only changes the case of a name keeps the case that was asked for.
- **Listing cost**: after each change in a directory Windows asks for the whole directory again, and listing it costs the workspace host one stat per entry. The mount keeps the listing of a directory for about a second and enters the changes made through the mount into it, so making n files in one directory no longer asks for that directory n times. On the machine this was measured on, 150 small files went from 3.3 s to 0.5 s.
- **Mount path**: a directory of the user (`%LOCALAPPDATA%\Kong\ws\<attachment_id>\<repo_name>`). **No drive letter** is used, so no letter is taken and Explorer is not cluttered. WinFsp creates the mount point itself and refuses a directory that is already there with a name collision, so a leftover of an earlier run is removed first, and the parent directory is removed when the mount ends.
- **Volume settings**: a 4096-byte sector, a label of at most 31 characters, 64 GiB of virtual capacity, and a one-second timeout for the file information Windows caches. Flush-and-purge on cleanup is on: without it Windows keeps the content of a closed file in its cache and serves it again on the next open, hiding an edit made on the workspace host.
- **File identity**: the number Windows shows as a file's identity, which programs compare to tell whether two names or handles are the same file, is derived from the path without regard to case, because Windows looks names up that way. A file gets another number when it is renamed.
- **Directory listings**: a listing with a search pattern (`*.txt`, `b.*`, `?.txt`) names only the entries that match it. A directory other than the root starts with its own dot entry and its parent's; the root of the volume has none. A listing that Windows asks for in several calls is answered from one snapshot of the directory, so no name is skipped or repeated.
- **Read-only and deletion**: the read-only attribute set through the mount is kept by the host and stops a write through the mount. A file removed while its handle stayed open (opened the way Node, Rust and similar programs open files, sharing their deletion) stays removed: later writes to that handle are accepted and dropped instead of creating the path again.
- **Driver installation and rights**:
  - The WinFsp DLL only works together with the kernel driver, and only the official MSI registers that driver, so Kong does not ship the DLL on its own. It ships the official installer: [fetch-winfsp.sh](../../script/fetch-winfsp.sh) downloads a fixed version (currently v2.2, `winfsp-2.2.26323.msi`) and checks its SHA-256; a mismatch fails. [build-windows.sh](../../script/build-windows.sh) puts it into `resources/windows-<arch>/drivers/winfsp/winfsp.msi`. With `KONG_WINFSP_REQUIRED=1` a missing installer fails the build (release builds use this); otherwise there is only a notice.
  - The NSIS package runs without administrator rights (`RequestExecutionLevel user`), so the install step asks for elevation itself: when `winfsp-x64.dll` / `winfsp-a64.dll` is not on the machine, it runs `msiexec /i ... /passive /norestart` through `ExecShell "runas"`, which shows a UAC prompt. It names `msiexec.exe` by its full path in the system directory, because that process runs with administrator rights. A silent install shows no prompt and installs nothing. Uninstalling Kong does **not** remove WinFsp, because other programs may use it. [patch-nsis-drivers.py](../../script/patch-nsis-drivers.py) writes the step into the `.nsi` that mygo generates, sharing one entry point with the virtual display driver, and [test_patch_nsis_drivers.py](../../script/test_patch_nsis_drivers.py) covers it, including a real `makensis` compile.
  - At run time the DLL is looked up through `InstallDir` of the registry key `HKLM\SOFTWARE\WinFsp` (the 32-bit view first) and then in `Program Files`, and only an absolute path is loaded. Without it the status is `winfsp_missing`, and the settings page and the device card of a new session offer "Install WinFsp": it runs the MSI that ships with Kong and waits for the status to become ready. A refused UAC prompt is not an error and ends the waiting. The launcher writes the path of that MSI into `KONG_WINFSP_MSI_PATH`, for the same reason as on macOS. A build without the MSI opens the official WinFsp releases page.
  - Starting the installer returns only once the user has answered the UAC prompt, which stays open for as long as the user leaves it. On another device that wait goes through `wsfs.open_settings`, whose budget is 150 seconds for this reason. While the device has not answered, its button is disabled and the card says that the system confirmation on that device is being waited for, so a second tap cannot raise a second prompt there.
  - After the installation, mounting and unmounting run with the rights of the ordinary user. No administrator rights are needed.
  - **Release license**: WinFsp is dual licensed, GPLv3 (with an open source exception) and a commercial license. Shipping the MSI inside a closed-source Kong release needs the commercial license first.
- **Indexing**: the mounted volume turns the "not content indexed" attribute on and keeps its directory hidden, so Windows Search and Defender do not scan the mount point for nothing.

### 6.5 What the real-mount tests check on every system

`internal/wsfsmount` has tests that mount a real workspace through the real mount of each system, with a workspace host in the same process. They are skipped unless a variable names the system, so they do not run in a plain `go test`:

- `KONG_REAL_FSKIT_MOUNT=1` runs `TestRealFSKitMount`, `TestRealFSKitReportedChanges`, `TestRealFSKitUnreportedChanges`, `TestRealFSKitEverydayTools`, `TestRealFSKitMountComesBack` (the mount is removed from outside and made again) and the slow link tests below (macOS with `Kong.app` installed and the switch on). `TestRealFSKitOpenSetup` also needs `KONG_REAL_FSKIT_OPEN_SETUP=1`, because it takes the extension out of `pluginkit` and opens System Settings the way the button of the app does.
- `KONG_REAL_FUSE_MOUNT=1` runs `TestRealFUSEMount`, `TestRealFUSEReportedChanges` and `TestRealFUSETools` (Linux with `/dev/fuse`).
- `KONG_REAL_WINFSP_MOUNT=1` runs `TestRealWinFspMount` and `TestRealWinFspReportedChanges`. Both hold the test process to 4 GiB of committed memory through a job object and refuse to run without that limit, so a wrong length in a callback fails the test process and not the machine. `TestRealWinFspSetup` also needs `KONG_REAL_WINFSP_SETUP=1`, because it runs the WinFsp installer.
- `KONG_REAL_MOUNT_HOLD=1` runs `TestRealMountHold`, which mounts a workspace and keeps it until a file named `stop` appears on the host, so that what the mount serves can be measured by hand.

The shared cases read, list, write, create directories, rename, remove and unmount against the host tree. They also cover: the exclusive creation of a name that exists fails as "file exists"; a symbolic link keeps its text and is followed when read; permission bits and times set through the mount reach the host; a program that reads a directory in small buffers (as `find` and `ls` do) gets the dot entries; and each write that was buffered is on the host after the handle closes. The reported-change cases change the host after the mount is up, without a test-side workaround: a file is created, rewritten with the same length, grown, cut short, and replaced by a rename. Each has to show through the mount, read through a new open. On POSIX systems the cases of section 6.3 run as well, on Windows those of section 6.4.

Faults in what macOS keeps about a file hardly show when the host answers at once. The slow link tests of macOS therefore make every request take 80 ms, which is what it costs between two computers that reach each other through a relay. The first three run in a watched folder and in `.build`, which is not watched:

- `TestRealFSKitSingleRead` changes a file on the host and reads it once, 0.3 seconds later and again after the cached copies ran out. A second read that is right does not help a program that opens a file once.
- `TestRealFSKitCreatesAgainWhatTheHostDeleted` deletes files and folders on the host and creates them again through the mount.
- `TestRealFSKitShowsWhatTheHostCreated` asks for a file that is missing and waits for the host to create it.
- `TestRealFSKitShowsWhatReplacedAPath` turns files into folders and links, and back.

Without the delay, `TestRealFSKitEverydayTools` runs everyday tools in the mount, among them `cp`, `ditto`, `rsync`, `codesign` and `git commit`, and checks that no companion file reaches the host. `TestRealFSKitUnreportedChanges` runs the reported-change cases on a file in `.build`.

## 7. Engine adapters and the boundary of project configuration

### 7.1 Engine matrix

| Engine | File reads and writes, rules and diff | Search / build / test / Git | Extra start constraints |
| --- | --- | --- | --- |
| **Claude Code** | Native `Read` / `Edit` / `Write` go through the VFS; `CLAUDE.md`, rules and the native diff are kept | Started with `--disallowedTools Bash,Grep,Glob`, and `ctrlmcp` adds `workspace_exec` / `workspace_search` / `workspace_git` | The project's rules, skills, commands and subagents load from the mount. Its hooks, tool servers and permission rules arrive with `--settings` and `--mcp-config` |
| **Pi** ([pi/driver.go](../../internal/agentsvc/pi/driver.go)) | Native, through the VFS | Its own `bash`, `powershell`, `grep` and `find` are off, and a small extension of Kong's offers `workspace_exec` / `workspace_search` / `workspace_git` with the rest of Kong's tools | Needs a Pi that can register tool servers; an older one says so instead of starting |
| **Codex** ([codex/dynamic_tools.go](../../internal/agentsvc/codex/dynamic_tools.go)) | Native file reads and `apply_patch` go through the VFS; `AGENTS.md` applies by itself | `RegisterDynamicTool` adds `workspace_exec` / `workspace_search` / `workspace_git`, and `DeveloperInstructions` point every search, build, test and Git command at `workspace_*` | The VFS is a real directory, so a built-in command that reads a small file now and then neither fails nor reads an empty directory |
| **Antigravity / generic ACP** (Cursor / Kimi / Grok / OpenCode) | Native reads and writes, rules, sub-agents and diff all go through the VFS | `ctrlmcp` adds `workspace_exec` / `workspace_search` / `workspace_git`, and system instructions send heavy work back to the workspace host | The mount leaves out the files that make an agent start programs ([chat-home.md](chat-home.md) 6.1) |

> **Routing instructions survive context compaction**: the system instructions of an attached workspace (the `host_os` / `host_shell` of the workspace host, the routing rules for `workspace_*` and `service_*`, and the list of available `extra_roots`) are a persistent instruction template that is sent again on every turn and after compaction, so they are not lost with the conversation history.

### 7.2 Repository configuration: plain-text rules against executable configuration

- **Plain-text rules and documents**: `AGENTS.md`, `CLAUDE.md`, `.claude/skills/` and the project documents are read through the VFS and apply natively in every engine.
- **Executable configuration**: the tool servers, git hooks, agent hooks and scripts of the repository **never start on the agent runner** (dependencies are missing and the environment does not match). They run on the workspace host, and the agent reaches them through Kong. [chat-home.md](chat-home.md) 6 has the rules for each engine.

## 8. Entry points, session ownership, hives and cleanup

### 8.1 One entry point (UI / MCP inside a session / CLI / hive / scheduled task)

A chat whose project is on another computer is created on the computer that runs its agent, whoever asks for it ([chat-home.md](chat-home.md) 7). These entry points share one decision and one execution path in `agentsvc.Service`:

| Entry point | How it is called | Notes |
| --- | --- | --- |
| **UI (desktop / phone)** | The new chat screen of a project picks an agent of another of the user's computers | `agent.session.create` goes to that computer, with `project_host` naming the one with the project |
| **Agent inside a session (MCP)** | `session_targets` lists the computers and their agents, then `session_start` with `server_id` or `device_requirements`, and `use_worktree` / `wake_when_done` as needed | The new session works on the same project, and the caller is woken when it is done |
| **CLI (terminal / script / command inside a session)** | `kong session targets` and `kong session start`, with the same parameters as the tools | No UI needed |
| **Hives and scheduled tasks** | `room_open` and `room_invite` ([room/tools.go](../../internal/agentsvc/sched/room/tools.go)) name a member's `computer`; `schedule_save` names a target device or `device_requirements` | A hive can hold members on several computers at once; a scheduled task picks its computer by conditions |

Shared decision rules and workspace policy:
- **Capability discovery**: a computer reports `supports_attached_workspace: bool` (decided live by its `Mounter.CheckAvailable()`) with a status, and the list of its engines, on its device card and in `session_targets`. One whose Kong is too old to keep such chats has the status `old_kong`.
- **The same project or a copy**: a session works on the project it was asked for, wherever its agent runs. To work on a copy that the other computer has of its own, name that copy's `project_id`: that is an ordinary session there.
- **Project root against worktree (for large projects)**: a session can **work in the project root directly (`direct` mode)** and needs no worktree. That matters for a UE project of 50 GB (Windows NTFS has no APFS `clonefile`, and much of `Content` / `Intermediate` is not in Git). A separate worktree is created on the workspace host only when several hive members work in parallel, or when the user selects `use_worktree`.

#### What the composer offers for a picked device

- **The computer that runs the agent decides what is offered**: the composer of a new session, of a session and of its side chat, and the editor of a scheduled task, read agents, models, efforts, access modes, sign-ins, limits and slash commands from the picked device. The project, its files and its Git state come from the workspace host.
- **Skills** are those of the project plus the personal ones of the picked device (`agent.skills.list` without a project).
- **One remembered choice per project and device**: going back to a device brings its last agent, model, effort and speed back. It is what a new chat starts with; a chat that exists keeps its own. A device used for the first time starts with the project's choice as far as it has that agent, model and effort, and with its own defaults otherwise.
- **A session keeps the device it was created with**, which is where it lives. The composer of an existing session offers only what that device has. Moving one to another device by hand is not built ([chat-home.md](chat-home.md) 19).
- **A session's computer is a capsule** wherever a list or title names it: the agent's logo in its color with the computer it runs on. A session whose project is on another computer adds a second part, a folder with the computer that has the files, so a second part always means that the files are elsewhere. One-line rows keep the first part only. It is in the rows and hover card of the sidebar, the details panel, the overview and on the phone, and its tooltip says where the session works in a sentence.
- **The agent's part stands alone** next to the model in the composer, where the project at the other end of the row belongs to the computer with the files, and in one-line rows and next to a pending badge, where there is no room for two names. A one-line row with a pending badge shows the computers only in its tooltip.
- `SessionDevices` of `internal/ui/chat` is the one place that decides the names, and `RenderSessionDevices` of `internal/ui/kit` the one that draws them.
- **Automatic placement** picks the device when the session starts (`mesh.device.pick`), so the composer shows what the workspace host has until then. Any computer can be the one, the workspace host and the one the user is at included.
- **Every control of a chat works the same**: manual compaction, native review, hooks and stopping a single background task reach the agent's process, which is where the chat is.
- **Scheduled tasks** run on the task's own computer, on a picked device, or on one that meets `device_requirements`. The newest choice replaces the earlier one, and a device named together with requirements wins.

### 8.2 Session ownership

- **The agent runner holds the session**: its history, approvals, queue, drafts, pictures, and the agent's own saved session. The **workspace host** holds the project, its worktrees and services, its hives, and one row per session elsewhere that uses the project (`lent_workspaces`, [chat-home.md](chat-home.md) 3.3 and 4.4).
- **A turn**: the agent runner asks for the lease, mounts it, starts or resumes the agent with the mount path as `cwd`, and offers it `workspace_*`, with `service_*` / `device_*` routed to the workspace host. A turn whose project cannot be shared does not start, and says why.
- **Recovery after a restart of either computer**: the next turn asks for the lease again and mounts it at the same path. The agent goes on with its saved session, and the workspace host rebuilds nothing.
- **`TurnDiff`**: made on the agent runner from the file changes the agent reports, with the project's real paths. The changes and Git state of the folder come from the workspace host, and no `git diff` runs through the mount.

### 8.3 Hives across machines

- `room_open` and `room_invite` ([room/tools.go](../../internal/agentsvc/sched/room/tools.go)) take a `computer` for a member. That member's session is created on it, for the hive's project ([chat-home.md](chat-home.md) 8).
- The workspace host gives every member that writes its own copy, a local APFS / Git worktree on a branch of the hive ([hive.md](hive.md) 4.5), and a member on another computer its own `WorkspaceAttachment` for it. The members change their own worktree without getting in each other's way, and the diff is reviewed and merged on the workspace host.

### 8.4 Disconnects

- **A short drop or a service restart (under 15 to 30 seconds)**: the `Restarting` grace period, the automatic path switch and the idempotency keys of [mesh-network.md](mesh-network.md) are reused; the VFS lease and the turn continue by themselves (section 5.5).
- **The workspace host is away during a turn**: file and command calls fail with that reason and the turn goes on. If it is back within 5 minutes, the turn continues with the same mount. After that Kong stops the turn, keeps what was written, and names the missing computer.
- **The workspace host is away between turns**: a new message is not sent. Its text stays in the message box, and Kong names the computer that is off ([chat-home.md](chat-home.md) 10).
- **The device the user looks from loses the agent runner**: the chat and its agent are together, so a turn that runs goes on by itself, and the device catches up when the runner is back.

### 8.5 Cleanup

1. **Memory**: the VFS cache lives in the memory of the process. When the session is settled, archived or deleted, the mount is removed and the memory is freed.
2. **No project file on the disk of the agent runner.** What stays there is the chat and the agent's own saved session. Both go when the chat is deleted, the saved session as far as the engine allows it.
3. **After a crash**: at every start `kongd` looks through `<state dir>/ws`, force-unmounts what an earlier run left mounted and removes the empty mount points.
4. **Before the server of a computer stops**, the app counts the busy chats it holds and those of other computers that work in one of its folders, because the stop interrupts both.

## 9. Hard invariants and non-goals

### 9.1 Hard invariants

- **One mount architecture**: every platform keeps one virtual mount path, FSKit / FUSE3 / WinFsp. There is no MCP-only fallback and no SMB compatibility path for older macOS versions.
- **Hard confinement to authorized roots**: without `*`, every file access of `wsfs` and `workspace_search` stays inside the `os.Root` handle of the project root or of one explicitly authorized `extra_roots` directory. Paths outside and symbolic links that escape are refused. The wildcard `*` is turned on by the user only, never by default.
- **No project file on disk**: the disk of an agent runner holds no project source and no object database of an attached session. The chat and the agent's saved session are there on purpose ([chat-home.md](chat-home.md) 13).
- **Causal consistency**: every `workspace_exec` / `workspace_search` / `workspace_git` waits until every write `<= min_write_seq` is on disk. The agent runner invalidates its local VFS cache by the `changed_paths` of the answer before the tool output reaches the model.
- **The VFS never blocks forever**: on a network timeout or a `Down` Mesh link the VFS answers the kernel with `EIO` / `ETIMEDOUT` within its deadline. An unmount that times out is forced, so an agent runner is never left hanging.
- **The workspace host holds background services and enforces the access mode**: `service_*` background services and the default target of `device_*` belong to it, and it refuses what the mode of the lease does not allow. Questions to the user are asked by the agent runner, where the chat is. Large files (over 4 MiB) bypass the VFS memory cache and take `LaneBulk`.
- **One registry, one capability layer, one entry point**: new RPCs are declared in [methods_table.go](../../internal/kongproto/methods_table.go); workspace tools are declared in `ctrlmcp.Gateway`; UI, MCP inside a session, CLI, hives and scheduled tasks all create a session the same way (section 8.1). The life cycle of a local worktree keeps following the single busy rule and the protection of unsaved changes of [worktrees.md](worktrees.md).

### 9.2 Non-goals

- No content-addressed repository or copy-on-write branch file system of its own (like LayerFS): the Git / APFS worktrees of the workspace host are used directly.
- No support for macOS older than 26.0 (no `FSGenericURLResource`), and no fallback mode for a confined container that cannot mount.
- No hooks, build scripts or tool servers of the repository run on the agent runner. They run on the workspace host ([chat-home.md](chat-home.md) 6).
- A phone (iOS / Android) is not an agent runner node; it stays a client for control and approval.

## 10. Phases and verification plan

| Phase | Scope | Main output | How it is verified |
| --- | --- | --- | --- |
| **Phase 1: Tier 1 remote model bridge** | A local agent borrows the AI provider or a local model port of a paired device | `ai.proxy.stream` + the loopback HTTP proxy + remote models in the model picker | `./script/test.sh ./internal/kongd ./internal/aiprovider`; an end-to-end streaming test from a local mock inference endpoint through a two-node in-memory Mesh |
| **Phase 2: `wsfs` and `workspace_*` on the workspace host** | The `internal/wsfs` server (leases, `os.Root` confinement, `extra_roots` and `*` authorization, file operations and `read_bulk`, permission bits kept, the `fsnotify` change stream with origin marks, the `.git` view, the sleep lock), `workspace_exec` / `search` / `git` (with cross-OS path mapping), and forwarding of `service_*` / `device_*` over the two-way Mesh `Link`. Who holds the chat came later, with [chat-home.md](chat-home.md) | The declarations in `methods_table.go`, `internal/wsfs`, the workspace and scheduling capabilities of `ctrlmcp` | Unit tests for refusing a symbolic link escape, the boundary of `extra_roots` and `*`, refusing writes in `read-only`, cross-OS paths and permission bits, the `write_seq` barrier and self-echo filtering; fake and replay tests, following the rule not to start real external CLIs |
| **Phase 3: Shared Go VFS core, Linux FUSE3 and Windows WinFsp** | `internal/wsfsclient` (in-memory LRU, bypass for files over 4 MiB, a write buffer per handle with synchronous write-through in `Flush` / `Fsync`, invalidation, scan-storm protection, no hang on a dropped link, forced unmount) + `mount_linux.go` (pure Go `go-fuse/v2`) + `mount_windows.go` (pure Go `NewLazyDLL` into `winfsp-*.dll`, `CGO_ENABLED=0` kept) + WinFsp in the Windows package | Remote workspaces mount on Linux and Windows and `workspace_*` keeps its causal consistency, without breaking the macOS cross builds | `./script/check-build-matrix.sh` passes + a real `/dev/fuse` integration test on Linux + a mount of an empty directory with WinFsp on a Windows machine or VM, no drive letter clutter, `Flush` write-through, no hang when the network drops, and `go test` for causal consistency |
| **Phase 4: the macOS FSKit extension (macOS 26.0+)** | `KongFSKitExtension` (`FSUnaryFileSystem` + `FSGenericURLResource`; `FSVolume.DataCacheHandler` from 27.0 on) + the loopback TCP bridge + the marker refresh of section 6.2 on macOS 26 + `MNT_DONTBROWSE` / `.metadata_never_index` + the embedded Developer ID FSKit provisioning profile in [build-creation-bundle.sh](../../script/build-creation-bundle.sh) + the first-enable path through System Settings | A native signed mount on macOS 26.0 and later, with no kext | Acceptance on an isolated macOS 26+ VM through `cua-pool`: the signed extension loads, mounting works, Spotlight does not scan, a dropped network does not hang, unmount and cleanup after a disconnect work; the end-to-end behavior of Claude / Codex / Antigravity / Pi |
| **Phase 5: Product entry points and hives across machines** | The session creator of the desktop and mobile apps selects "an agent on another device (attaching the current project)" for a local project; the project settings configure `extra_roots` and `*` (an outside engine found through `.uproject` and similar files is offered for a one-tap confirmation); rooms and scheduled tasks schedule across devices (with `direct` and `worktree`); the copy of both languages stays in sync (`locales/en.json`, `locales/zh-Hans.json`) | UI entry points, configuration and detection of outside directories, the guidance for turning on FSKit, rooms across machines, the copy and `mygo i18n check` | `go tool mygo vet .`, headless `ui.Tester` tests on the diff, and interactive acceptance through `cua-pool` |

## 11. What was measured, and what is still open

Everything in this section was run in December 2026 on the working tree. None of it is in a release.

### 11.1 Real mounts

Each row mounted a real workspace through the real mount of that system, with the workspace host in the same test process (section 6.5). The first two rows were run before the corrections of names and of files in folders that are not watched (sections 5.1 and 6.2), and so were Windows and Linux. The host and client parts of those corrections pass their unit tests on macOS and `go vet` for Linux and Windows.

| System | Tests | Result |
| --- | --- | --- |
| macOS 26.5.2, arm64, isolated VM, with the final build of `KongFSKitExtension` and its switch on in System Settings | `TestRealFSKitMount`, `TestRealFSKitReportedChanges` | Pass. The round trip took 8.3 seconds with an unmount of 19 ms. The five reported changes showed after 1, 102, 105, 107 and 106 ms. |
| macOS 27.3, arm64, a development Mac with its switch on | `TestRealFSKitMount`, `TestRealFSKitReportedChanges` | Pass, three runs. The round trip took 14 seconds with an unmount of 35 ms. The five reported changes showed after 2 to 109 ms. Without the marker refresh a file cut short read with zeros after its end for the whole 30 seconds of the test, and a file that grew was read cut off at its old size. |
| macOS 27.2, arm64, a second development Mac with its switch on, the extension of an earlier build | `TestRealFSKitMount`, `TestRealFSKitReportedChanges`, `TestRealFSKitUnreportedChanges`, `TestRealFSKitEverydayTools` and the slow link tests of section 6.5 | Pass. `TestRealFSKitSingleRead` ran five times with 28 reads each, the others twice. Before the corrections, a missing file that the host created never showed in 24 of 24 cases; it now shows after 0.3 to 0.5 seconds in a watched folder and within 1.3 seconds in `.build`. |
| Windows, machine `build-pc` with WinFsp installed | `TestRealWinFspMount`, `TestRealWinFspReportedChanges` | Pass, with the 4 GiB memory limit of section 6.5 in place. The round trip took 4.2 seconds with an unmount of 1.2 ms. The five reported changes showed after 1 to 102 ms. |
| Linux, arm64 container given `/dev/fuse`, ordinary user | `TestRealFUSEMount`, `TestRealFUSEReportedChanges`, `TestRealFUSETools` | Pass. The round trip took 3.0 seconds. The reported changes showed within 0 to 103 ms. Everyday tools (`find`, `grep`, `tar`, `cp`, `diff`, `dd`) worked through the mount in a test of 4.0 seconds. |

The limit of section 6.5 was measured on `build-pc` with a limit of 256 MiB: an allocation of 512 MiB failed after 75 ms, and the allocation of 2,121,713,844,247 bytes that once stopped the machine failed after 1.1 s. The commit charge of the system was 20.4 GB before and after both.

On the same Mac with macOS 27.3, Codex 0.177.4 ran a whole session inside the real mount, twice. It read a file of the project and wrote a new one, which appeared on the workspace host. After the host changed the first file, a second message returned the old content from the conversation and the new content from the file. Deleting the session removed the mount and left no Codex history on the runner. That was before the runner kept the chat ([chat-home.md](chat-home.md) 17 has what was tried since).

### 11.2 Status and settings on macOS 26.5.2

- `OpenMountSetup` makes the system know an extension that `pluginkit` did not list, and opens the File System Extensions sheet directly. The sheet lists "Kong Remote Workspace FS" first, with its switch. Screenshots of the system show the sheet before and after the switch was turned on.
- The Chinese names of the panes were read from the string tables of the system: 登录项与扩展 for Login Items & Extensions, 文件系统扩展 for File System Extensions.
- Turning the switch on makes the system add `app.kong.fskit` to the record of section 6.2, `enabledModules.plist`. The status reads that record: with the name in it the status was `ready` and a mount worked, and with the record removed the status was `fskit_disabled`.
- The record alone does not turn the module on. Written by hand, without the switch, it made the status `ready` while `mount` still failed with `Unable to invoke task`. Turning the switch on in System Settings ended that failure, so the mount tests turn it on too.

### 11.3 Not verified

- **The WinFsp installer step on Windows.** `build-windows.sh` ran from end to end, and its installer holds `drivers/winfsp/winfsp.msi` with the pinned SHA-256. The script compiled into that installer was read back: the step comes last in the install section, after the files are in place, and starts `$SYSDIR\msiexec.exe` through `runas` unless WinFsp is in `$PROGRAMFILES32\WinFsp`. On `build-pc` Kong found the installed WinFsp in `C:\Program Files (x86)\WinFsp`, whose `InstallDir` is in the 32-bit registry view, and a start that fails is reported as failed. The step itself did not run on a Windows desktop: the UAC prompt, the MSI installing and the machine being ready afterwards are untested, and neither `TestRealWinFspSetup` nor an install of the built installer ran.
- **Engines other than Codex inside a mount.** Section 11.1 has the Codex run. No other engine was run inside a real mount.
- **A session between two computers with the corrections of section 6.2.** Codex sessions ran between two Macs with the version before them, and showed the faults those corrections are for. The corrections themselves ran on one Mac with a simulated delay.
- **The corrections of names on macOS 26.** They were measured on macOS 27 only.
- **A Mac that runs only the server.** A plain server tarball cannot register the extension with the system; that path was not exercised.

### 11.4 Known limits that stay

- A program that holds a file open across a change on the host reads the old content until it reopens the file (close-to-open).
- In a folder that is not watched, a change is found on the next lookup after the 3-second cache time to live when the host does not follow the file: on a Windows host, past the limits of section 5.1, and for missing names in the outside directories of a session.
- The kernel refresh of macOS has the timing limits named in section 6.2.
- An empty file that a program itself names `._something` stays in the memory of the runner until it gets content (section 6.2).
- The token of the FSKit bridge travels in the `kongws://` URL, which the mount table shows to the other local users of the same Mac.
- The Windows installer finds an installed WinFsp only in `$PROGRAMFILES32\WinFsp`. One installed elsewhere makes every Kong install start the MSI again, with a UAC prompt.
