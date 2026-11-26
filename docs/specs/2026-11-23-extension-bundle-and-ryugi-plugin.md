# L3 Architecture & Protocol Spec: Kong Extension Bundle System & Official Ryugi Integration Plugin (`ryugi`)

- **Status**: Reviewed & Finalized — Rev 3 (code-level security review, upstream protocol audit, and 4 product decisions finalized)
- **Complexity**: `L3 High-Risk / Architectural`
- **Date**: 2026-11-23
- **Core Principles & Repository Boundaries**:
  - **Respect the upstream author and brand**: Preserve **[Ryugi](https://github.com/Innei/ryugi)**'s original name, upstream author attribution `Innei`, CLI command `ryugi`, project directory `.ryugi/`, and all 10 upstream `skills/*/SKILL.md` texts verbatim—**no rebranding, reskinning, or rewritten copies**; positioned as "Kong's officially maintained deep integration bundle for Ryugi."
  - **Main Kong repository (`kong`)**: Implements the generic Extension Bundle Runtime (process-level extension foundation for the Creative Workshop `Plugin Host`), signature & permission verification, unified multi-engine mounting, cross-host `ExtViewBridge` preview bridge, and client management UI, decoupled from any plugin-specific business logic.
  - **Standalone adapter repository (`kong-plugin-ryugi`, plugin ID `ryugi`)**: Packages upstream `Innei/ryugi` per the Kong Extension Bundle standard (including full `LICENSE` and `Exhibit B` notice), Kong tool mapping (`kong-tools.md`), and `plugin.json`, downloaded on demand via GitHub Releases. The core `ryugi-artifacts` app continues to be fetched on demand by upstream's `ryugi.cjs` into Kong's isolated data directory—achieving **one-click install, one-click uninstall, and zero global leftovers**.
- **Related Docs**: [PRODUCT.md](../../PRODUCT.md) · [2026-11-17-creative-workshop-platform.md](2026-11-17-creative-workshop-platform.md) · [2026-11-17-multi-host-workbench-architecture.md](2026-11-17-multi-host-workbench-architecture.md) · [2026-11-19-multi-engine-deep-scheduling-architecture.md](2026-11-19-multi-engine-deep-scheduling-architecture.md) · [kong-dispatch-model](../../.agents/skills/kong-dispatch-model/SKILL.md)

---

## 1. Finalized Product Decisions

| Decision | Final Outcome |
| --- | --- |
| **1. Brand, Naming & Repository** | **Preserve original name `Ryugi`** (plugin ID: `ryugi`, display name: `Ryugi`, author attribution: `Innei`, terminal command: `ryugi`); standalone packaging repo named `kong-plugin-ryugi`, installed via Release bundles. |
| **2. Default Post-Install Workflow Profile** | Enable **`full_workflow` (All 10 Engineering Skills)** by default: out of the box, injects `using-ryugi` bootstrap guidance and all 10 Skills (brainstorming → interactive artifacts → task breakdown → TDD → verification); switchable globally in Settings or per project to `artifacts_only`. |
| **3. Default Display Mode for New Artifacts** | Default to **`timeline_card_only` (interactive preview in the session)**. The newest pending review opens in the timeline. Users can select an older card, submit feedback in place, or enlarge the same page in a desktop split or mobile full-screen view. |
| **4. Project `.ryugi/` Git Strategy** | Keep upstream's `.ryugi/` directory and, upon first artifact generation, **automatically ensure `.ryugi/.gitignore` ignores local artifacts and runtime files** so `git status` stays clean (design docs meant for archiving can be staged manually with `git add -f`). |

---

## 2. Non-Negotiable Invariants

1. **Clean full install, clean full uninstall, zero global pollution**:
   - Explicitly inject six environment variables—`PLUGIN_ROOT`, `PLUGIN_DATA`, `XDG_CACHE_HOME`, `RYUGI_SERVER_HOME`, `RYUGI_RUNTIME_DIR`, and `RYUGI_HOSTS_CONFIG`—to confine 100% of Ryugi caches (including the `ryugi-artifacts` npm package fetched by `ryugi.cjs`), Hub state, sockets, and comment-watch workers inside `<StateDir>/extensions/ryugi/` and `<StateDir>/extensions-data/ryugi/`.
   - **Never touch** the user's `~/.claude`, `~/.codex`, `~/.gemini`, `~/.ryugi`, `~/.config/ryugi`, `~/.cache/ryugi`, or `/usr/local/bin`.
   - After uninstall, guarantee: 0 leftover Node/Hub/Watcher processes, 0 leftover sockets, 0 leftover `<StateDir>/bin/ryugi` shims, and 0 leftover Hook or Skill projections.
2. **Ultra-low resident footprint & hot/cold tiered activation**:
   - When the plugin is not installed or is disabled, the session hot path performs only a single atomic boolean check (0 allocations, 0 subprocesses).
   - **Zero idle subprocess storms**: `on_step_observed` and `on_approval_request` activate only when the active service marker `.ryugi/artifacts/.state/server-info` exists under the project; `kongd` posts events directly in-process over a reused Go HTTP client (matching upstream's `agent-event.cjs` protocol) rather than cold-starting a `node` process per tool call. Projects not using the canvas spawn 0 plugin processes.
3. **Strict Web Origin isolation (prevent same-origin privilege escalation)**:
   - Plugin preview pages must **never** share a Web Origin or main control Cookie with `kongd`'s control plane (`/api/control`, `/api/data`, `/api/fs/*`).
   - Client-side `ExtViewBridge` maps Ryugi's main hub port (`27319+`) and artboard sandbox port (`27329+`) to two mutually distinct loopback Origins that are completely cross-origin from `kongd`, preserving Ryugi's native dual-port sandbox boundary.
4. **Zero-restart activation for live processes & unambiguous session binding**:
   - Exposing the CLI via the managed `<StateDir>/bin/ryugi` shim lets already-running shared `codex app-server`, 30-minute warm `claude`, Antigravity ACP, and open terminal PTYs pick it up immediately with **0 restarts**.
   - Leverage upstream `custom-hosts.cjs` + `cmd-comment-watch.cjs` (Protocol v1 + unsubscribe exit code `10`) to bind each watcher strictly by `session_id`, solving concurrent wakeups across shared `codex app-server` and multi-session workspaces.
5. **Compatibility with Creative Workshop, built-in scheduler, and Leave mode**:
   - Plugin manifests and registry records align with `WorkshopItem` (`mechanism: "plugin"`) from [2026-11-17-creative-workshop-platform.md](2026-11-17-creative-workshop-platform.md).
   - Review events persist first into `ExtensionEventInbox` so busy `Swarm` turns never drop events, and follow Leave-mode (`leave`) forwarding and structured notice-card rules from [kong-dispatch-model](../../.agents/skills/kong-dispatch-model/SKILL.md).
6. **License & upstream porting compliance**:
   - Follow upstream `docs/porting-to-a-new-harness.md`: keep `skills/*/SKILL.md` verbatim, adding only the `kong-tools.md` tool mapping and host bootstrap layer.
   - Follow `Ryugi License 1.0` sections 3.2–3.4: include the full `LICENSE`, copyright notice, and `Exhibit B`, clearly credit `Innei` and the `Ryugi` brand, and never repackage proprietary `ryugi-artifacts` assets inside the extension bundle.

---

## 3. Overall Architecture & Cross-Device Data Flow

```mermaid
flowchart TB
    subgraph ClientSide["Desktop / iOS / iPadOS Client (MyGo)"]
        PluginUI["Settings / Creative Workshop Plugin Manager<br/>One-click install Ryugi · Per-project profile · Clean uninstall"]
        TimelineCard["Session artifact card<br/>Newest pending review opens inline"]
        RightPanel["Shared WebView inside the card<br/>Expand into desktop split or mobile full screen"]
        ExtViewBridge["Client-local ExtViewBridge (127.0.0.1:0)<br/>Bridges local unix:// and remote SSH / P2P / Tailnet"]
    end

    subgraph HostDaemon["Target Host kongd &amp; agentsvc"]
        ExtMgr["ExtensionManager<br/>Multi-key signature verify · Anti-downgrade · Atomic install/uninstall · PGID cleanup"]
        ShimBin["&lt;StateDir&gt;/bin/ryugi Managed Shim<br/>Injects isolated RYUGI_* env + intercepts browser open into timeline cards"]
        SkillProj["Unified 3-Engine Bootstrap &amp; Skill Projection<br/>using-ryugi + kong-tools.md + Claude skills-only view"]
        HookDisp["Sidecar ExtensionHookDispatcher<br/>selection-context · Go direct agent-event POST · flush-artifacts"]
        DeliverRPC["kong plugin deliver-event &amp; ExtensionEventInbox<br/>Connects cmd-comment-watch.cjs (Protocol v1 · exit 10 unsubscribe)"]
        ExtProxy["Restricted Dual Proxy /ext/ryugi/{hub,board}/*<br/>Reads 0600 server-info · Rejects main control cookies"]
    end

    subgraph RyugiRuntime["Native Ryugi Runtime under Isolated Dir (&lt;StateDir&gt;/extensions[-data]/ryugi)"]
        Launcher["skills/artifacts/app/ryugi.cjs<br/>Fetches ryugi-artifacts on demand into isolated XDG_CACHE_HOME"]
        RyugiHub["Ryugi Hub &amp; Artboard Server<br/>127.0.0.1:27319+ / 27329+ + private hub.sock"]
        CmdWatch["cmd-comment-watch.cjs<br/>Subscribes to hub.sock comment/selection/Q&amp;A events"]
    end

    PluginUI <-->|"kong.control.v1"| ExtMgr
    TimelineCard -->|"Present review"| RightPanel
    RightPanel <-->|"Dual cross-origin HTTP/WS"| ExtViewBridge
    ExtViewBridge <-->|"unix:// or SSH/P2P/Tailnet"| ExtProxy
    ExtProxy <-->|"127.0.0.1 + key"| RyugiHub
    ShimBin --> Launcher --> RyugiHub
    HookDisp -->|"POST /api/agent-event"| RyugiHub
    RyugiHub -->|"hub.sock"| CmdWatch
    CmdWatch -->|"stdin JSON (Protocol v1)"| DeliverRPC
```

---

## 4. Generic Extension Bundle Spec & `ryugi`'s `plugin.json`

### 4.1 Host Disk Isolation Layout

```text
<StateDir>/
├── bin/
│   ├── kong                                 # Kong's own CLI
│   ├── __kong_ext_open                      # Internal URL interceptor (turns browser opens into timeline artifact cards)
│   └── ryugi                                # Atomically generated managed shim when enabled (removed on disable/uninstall)
├── workshop/
│   └── extensions_index.json                # WorkshopItem-compatible plugin state, version pins & per-project overrides
├── extensions-staging/                      # Staging dir for unpacking & upgrades (auto-cleaned on startup)
├── extensions-runtime/
│   └── claude-plugin-view/                  # Auto-synthesized read-only skills-only view (no hooks/monitors)
├── extensions/
│   └── ryugi/
│       ├── versions/
│       │   └── 1.102.9-kong.1/              # Immutable version directory (retains last 2 versions for offline rollback)
│       │       ├── plugin.json              # Kong Extension Bundle manifest
│       │       ├── release-attestation.json # Ed25519 signed attestation envelope
│       │       ├── LICENSE                  # Verbatim upstream Ryugi License 1.0 + Exhibit B
│       │       ├── kong/
│       │       │   ├── ryugi-wrapper.sh     # Injects isolated env vars and invokes ryugi.cjs
│       │       │   └── kong-tools.md        # Tool mapping table for Claude / Codex / ACP
│       │       ├── hooks/                   # Verbatim upstream hooks (selection-context.cjs, etc.)
│       │       └── skills/                  # Verbatim unmodified 10 upstream skills/
│       └── current -> versions/1.102.9-kong.1
└── extensions-data/
    └── ryugi/                               # Plugin's sole writable runtime dir (0700, purged completely on --purge)
        ├── runtime.json                     # Managed PID / PGID and instance state
        ├── hosts.json                       # Kong host delivery config read via RYUGI_HOSTS_CONFIG
        ├── data/                            # PLUGIN_DATA (stores cmd-comment-watch worker lock files)
        ├── cache/                           # XDG_CACHE_HOME (stores ryugi-artifacts fetched by ryugi.cjs)
        ├── server/                          # RYUGI_SERVER_HOME (stores Ryugi Hub port & project registration)
        └── logs/                            # 2 x 5 MiB rotating logs
```

### 4.2 Full `plugin.json` Definition (`schema_version: 1`)

```json
{
  "schema_version": 1,
  "mechanism": "plugin",
  "surfaces": ["agent", "server", "web"],
  "runtime": "bundle",
  "id": "ryugi",
  "name": "Ryugi",
  "description": "Interactive artifacts (Artboard, Document, Whiteboard, HTML, Slides, Verify, Storyboard) and engineering workflows by Innei, deeply integrated for Kong.",
  "version": "1.102.9-kong.1",
  "upstream_version": "1.102.9",
  "publisher": {
    "id": "kong-integrations",
    "name": "Kong Official Integration (Upstream Author: Innei)",
    "trust_tier": "official",
    "homepage": "https://github.com/Innei/ryugi",
    "license": "Ryugi-1.0 AND MIT"
  },
  "compatibility": {
    "min_kong_version": "0.9.0",
    "min_api_revision": 12,
    "os": ["darwin", "linux"],
    "arch": ["arm64", "amd64"],
    "runtime_requirements": {
      "node": ">=20.0.0"
    }
  },
  "dependencies": [],
  "cli": [
    {
      "name": "ryugi",
      "path": "kong/ryugi-wrapper.sh",
      "description": "Ryugi interactive artifacts and review workflow CLI"
    }
  ],
  "skills": {
    "root": "skills",
    "bootstrap_skill": "skills/using-ryugi/SKILL.md",
    "tool_mapping": "kong/kong-tools.md",
    "profiles": {
      "full_workflow": {
        "label": "Full Workflow (All 10 Skills)",
        "include": ["*"],
        "inject_bootstrap": true
      },
      "artifacts_only": {
        "label": "Artifacts Only",
        "include": ["artifacts"],
        "inject_bootstrap": false
      }
    },
    "default_profile": "full_workflow"
  },
  "mcp": {
    "enabled": false,
    "tools": []
  },
  "service": {
    "mode": "external_state_file",
    "project_state_file": ".ryugi/artifacts/.state/server-info",
    "stop_command": ["kong/ryugi-wrapper.sh", "stop"],
    "proxy_routes": {
      "hub": "/ext/ryugi/hub/",
      "artboard": "/ext/ryugi/board/"
    }
  },
  "hooks": {
    "driver": "ryugi_native_bridge",
    "project_active_marker": ".ryugi/artifacts/.state/server-info",
    "project_gitignore": {
      "dir": ".ryugi",
      "rules": ["*"]
    },
    "subscriptions": [
      {
        "event": "session_bootstrap",
        "mode": "sync",
        "wake_service": "never"
      },
      {
        "event": "before_turn_start",
        "command": ["node", "hooks/selection-context.cjs"],
        "mode": "sync",
        "wake_service": "when_marker_present",
        "timeout_ms": 800,
        "max_context_bytes": 8192,
        "on_error": "fail_open"
      },
      {
        "event": "on_step_observed",
        "mode": "async",
        "wake_service": "never",
        "coalesce_ms": 200,
        "on_error": "ignore"
      },
      {
        "event": "on_approval_request",
        "mode": "async",
        "wake_service": "never",
        "on_error": "ignore"
      },
      {
        "event": "on_turn_settled",
        "command": ["node", "hooks/flush-artifacts.cjs"],
        "mode": "async",
        "wake_service": "when_marker_present",
        "timeout_ms": 2000,
        "on_error": "ignore"
      }
    ]
  },
  "monitors": [
    {
      "id": "artifact-comments",
      "driver": "ryugi_cmd_comment_watch",
      "entry": ["node", "skills/artifacts/app/cmd-comment-watch.cjs"],
      "activation": "when_marker_present"
    }
  ],
  "ui": {
    "default_surface": "right_panel_webview",
    "timeline_card_types": ["artifact_ready", "artifact_review_submitted"],
    "sidebar_actions": [
      {"id": "home", "label": "Ryugi", "icon": "ryugi", "route_kind": "hub"}
    ],
    "settings_schema": [
      {
        "key": "skills_profile",
        "type": "enum",
        "options": ["full_workflow", "artifacts_only"],
        "default": "full_workflow",
        "project_overridable": true
      },
      {
        "key": "open_mode",
        "type": "enum",
        "options": ["timeline_card_only", "right_panel", "external_browser"],
        "default": "timeline_card_only",
        "project_overridable": true
      },
      {
        "key": "delivery_mode_when_busy",
        "type": "enum",
        "options": ["queue", "steer"],
        "default": "queue",
        "project_overridable": false
      }
    ]
  },
  "permissions": [
    "cli.path",
    "skills.register",
    "hooks.session_bootstrap",
    "hooks.before_turn_start",
    "hooks.observe_steps",
    "hooks.turn_settled",
    "session.review_and_wake",
    "service.local_http",
    "fs.project_dotdir:.ryugi",
    "network.npm_registry"
  ]
}
```

> **Note on `network.npm_registry`**: Out of respect for the upstream license prohibiting bundling proprietary `ryugi-artifacts` binaries inside the archive, `ryugi.cjs` fetches the matching `ryugi-artifacts` version from npm into `<StateDir>/extensions-data/ryugi/cache/` during installation or first `ryugi` invocation (installation supports a warm-up `ryugi --version` fetch so offline use works immediately after setup, with clear progress and error reporting).

### 4.3 Standalone sidebar action

An enabled desktop extension can declare a sidebar footer action in `ui.sidebar_actions`. The action opens the extension's page in a standalone window. The initial path is relative to the declared `hub` or `board` route. Omit `subpath` to open the route's root page. If the optional `icon` is absent or unrecognized, Kong uses the standard extension icon.

```json
{
  "schema_version": 1,
  "mechanism": "plugin",
  "runtime": "bundle",
  "id": "example",
  "name": "Example",
  "version": "1.0.0",
  "publisher": {"id": "example", "name": "Example"},
  "permissions": ["service.local_http"],
  "service": {
    "mode": "managed_unix",
    "proxy_routes": {"hub": "/ext/example/hub/"}
  },
  "ui": {
    "sidebar_actions": [
      {"id": "home", "label": "Example", "route_kind": "hub", "subpath": "library/"}
    ]
  }
}
```

The extension serves HTTP on `hub.sock` or `board.sock` inside its private `KONG_EXT_RUNTIME_DIR`. The extension starts its own service. Kong connects to its socket when a window opens. The local Kong client requests a short-lived `plugin.view_ticket` using `plugin_id` and `sidebar_action_id`. Kong resolves the declared page and checks the granted local HTTP permission. The client can open the window with no project or session selected.

Ryugi uses Kong's managed Ryugi Hub in place of a Unix HTTP socket. Kong starts the Hub on first use and opens the global library at its root. When Ryugi needs an empty workspace to serve the page, Kong keeps that workspace in the extension's private data and omits it from the library's project lists. A running Hub with a mounted workspace is reused. Previously installed official Ryugi manifests receive the same action in the catalog without a reinstall.

---

## 5. Exact Integration Between Upstream Ryugi Protocol & Kong Channels

### 5.1 Isolated Wrapper and In-Session Preview

The managed `<StateDir>/bin/ryugi` shim delegates to `kong/ryugi-wrapper.sh`:

1. **Full environment isolation**:
   ```sh
   export PLUGIN_ROOT="<StateDir>/extensions/ryugi/current"
   export PLUGIN_DATA="<StateDir>/extensions-data/ryugi/data"
   export XDG_CACHE_HOME="<StateDir>/extensions-data/ryugi/cache"
   export RYUGI_SERVER_HOME="<StateDir>/extensions-data/ryugi/server"
   export RYUGI_RUNTIME_DIR="/tmp/kong-ryugi-$(id -u)-<stateHash8>"
   export RYUGI_HOSTS_CONFIG="<StateDir>/extensions-data/ryugi/hosts.json"
   ```
2. **Automatic `.ryugi/.gitignore` creation (implements Decision 4)**:
   - When `.ryugi/` is created in a project and `.ryugi/.gitignore` does not exist yet, automatically write `*\n!.gitignore\n` so drafts and state under `.ryugi/artifacts/` never pollute `git status`.
3. **Intercept external browser pop-ups into chat timeline cards (implements Decision 3)**:
   - When `open_mode == "timeline_card_only"` (default):
     - The wrapper automatically passes `--no-open` to `start` / `open` subcommands (or points subprocess `BROWSER` to `<StateDir>/bin/__kong_ext_open`) to prevent macOS `open` from launching the system browser.
     - Parses the returned artifact metadata (`kind`, `slug`, `title`, path) and calls `kongd`'s internal notification method `agent.session.notify_artifact` to emit an **interactive artifact card** in the originating session timeline.
     - The newest pending card displays the live page. Expanding the preview and returning to chat reuse that page and preserve the current selection.
     - A confirmed submission updates the original card with the result. Links from older assistant replies resolve through the session’s host, including when the client is a phone connected to a remote host.

### 5.2 Native `custom-hosts.cjs` + `cmd-comment-watch.cjs` Integration (Live Wakeup & Auto-Unsubscribe)

After inspecting upstream `skills/artifacts/app/custom-hosts.cjs` and `cmd-comment-watch.cjs`, Kong achieves unified three-engine live wakeup with zero private hacks:

1. **`hosts.json` config** (generated automatically by `ExtensionManager` at `<StateDir>/extensions-data/ryugi/hosts.json` when enabled):
   ```json
   {
     "hosts": {
       "kong": {
         "env": "KONG_SESSION_ID",
         "agent": "Kong",
         "command": ["<StateDir>/bin/kong", "plugin", "deliver-event", "--state-dir", "<StateDir>", "--server", "<local-endpoint>", "--plugin", "ryugi"],
         "timeoutMs": 15000
       }
     }
   }
   ```
2. **Watcher binding compatible with all engines (including shared `codex app-server`)**:
   - Claude and Antigravity child processes carry `KONG_SESSION_ID` directly;
   - In addition, whenever `.ryugi/artifacts/.state/server-info` appears in any session's project (including shared-process **Codex**), `kongd` registers the watcher with the configured host. The JavaScript fallback runs `cmd-comment-watch.cjs watch` with registration data on `stdin`:
     ```json
     {"host": "kong", "session": "sess-8f9f2e9e6855729c", "project": "/Users/dev/my-app"}
     ```
     `cmd-comment-watch.cjs` deduplicates registrations internally using a per-session lock file under `<PLUGIN_DATA>/cmd-comment-watch/workers/kong/<session>.json`.
3. **Event delivery & exit code `10` auto-unsubscribe**:
   - When the user clicks Submit on an artboard, document, whiteboard, or verification page, `cmd-comment-watch.cjs` executes `kong plugin deliver-event --plugin ryugi`, passing Protocol v1 JSON on `stdin` (`session`, `project`, `artifact`, `type: "ryugi-comments" | "ryugi-choices" | "ryugi-answers"`, `wakeMessage`, `event`).
   - `kongd` writes the event to the persistent session inbox **`ExtensionEventInbox`** (preventing silent drops when `Swarm` is mid-turn), wraps it in untrusted-review boundary tags, wakes idle sessions or queues for busy turns, and returns JSON receipt `{"delivered": true, "receipt": "..."}` on stdout.
   - **Session lifecycle sync**: If the target `session_id` is archived, deleted, or an expired fleeting sidechat, `kong plugin deliver-event` exits immediately with **exit code `10`**—matching `cmd-comment-watch.cjs`'s `UNSUBSCRIBE_EXIT_CODE = 10` contract so the watcher unsubscribes and exits cleanly with 0 zombie processes.
   - **Leave-mode integration**: When the user is away in `leave` mode, pending artifact review cards emitted by agents are surfaced to the dispatcher's decision queue per [kong-dispatch-model](../../.agents/skills/kong-dispatch-model/SKILL.md).

### 5.3 Bootstrap, Three-Engine Skill Projection & Zero-Subprocess Progress Streaming

1. **`using-ryugi` bootstrap & tool mapping (implements Decision 2 `full_workflow` default)**:
   - Per upstream `docs/porting-to-a-new-harness.md`: keep `skills/*/SKILL.md` byte-for-byte untouched; maintain `kong/kong-tools.md` in the adapter layer to map tools accurately for the active engine (Claude Code / Codex / Antigravity, including Kong native subagents and worktrees).
   - When `skills_profile == "full_workflow"`, `ExtensionHookDispatcher` injects the `<EXTREMELY_IMPORTANT>` bootstrap block on the session's first turn only (never repeated every turn to avoid token bloat).
   - All three engines discover all 10 Skills under `skills/`; for Claude Code, synthesize a read-only skills-only view at `<StateDir>/extensions-runtime/claude-plugin-view/` **without exposing `.claude-plugin`, `hooks/`, or `monitors/`** to prevent double firing, and recycle idle warm Claude processes when switching profiles.
2. **Selection injection & zero-`node` live progress reporting**:
   - **`before_turn_start`**: Only when `<project>/.ryugi/artifacts/.state/server-info` exists, invoke `node hooks/selection-context.cjs <project> <cwd>` to append selected DOM nodes, `board#12` references, and temporary CSS tweaks to `TurnPlan.AppendContext`, recorded in [wire_inspector_ui.go](../../wire_inspector_ui.go) Wire Trace.
   - **`on_step_observed` / `on_approval_request`**: Read the local port and `key` from `server-info` and let `kongd` POST directly via Go HTTP client (200ms coalescing throttle) to `http://127.0.0.1:<port>/api/agent-event?key=<key>` for live canvas activity with zero subprocess spawns.
   - **`on_turn_settled`**: When `server-info` exists, asynchronously invoke `node hooks/flush-artifacts.cjs <project>`.

### 5.4 Dual-Origin `ExtViewBridge` Preview Bridge (Desktop Side-by-Side + Mobile/Remote Direct)

Ryugi's local service itself uses two ports for sandbox isolation:
- **Main hub port (default `27319–27321`)**: serves Library, Document, Whiteboard, Slides, Verify, Storyboard, and comment shell (URL stored in `server-info`'s `url` field).
- **Artboard sandbox port (default `27329–27331`)**: serves dynamic Artboard and HTML sandbox canvases.

To support **local Unix Sockets**, **remote SSH / Iroh P2P / Tailnet**, and **iOS/iPadOS** while staying strictly cross-origin from `kongd`'s control plane:
1. `kongd` exposes restricted proxy routes `/ext/ryugi/hub/*` and `/ext/ryugi/board/*` (accepting only extension-view tickets, **rejecting `kongd` main control cookies**, validating same-UID `0600` `server-info` on the server side, and injecting the local access `key`).
2. On first use, clients start two loopback listeners for the server, plugin, and project. The hub and board receive distinct local ports. The bridge renews an expiring ticket when a request arrives.
   - `http://127.0.0.1:<hub-port>/...` → forwards to `/ext/ryugi/hub/*`
   - `http://127.0.0.1:<board-port>/...` → forwards to `/ext/ryugi/board/*`
3. This preserves Ryugi's dual-port cross-origin sandbox boundary, keeps plugin pages physically cross-origin from `kongd` `/api/control`, and lets remote Macs and mobile/iPad clients inspect artboards, annotate selections, and click Submit to wake remote sessions without exposing any public ports.

---

## 6. Install, Upgrade, Rollback & Clean Uninstall State Machine

### 6.1 Install & Warm-up

1. **Supply-chain signature verification & anti-downgrade**: Download `ryugi-<ver>.tar.zst` and `release-attestation.json`; verify the Ed25519 signature against the built-in multi-key ring, `(plugin_id, version, os, arch, sha256)` tuple match, and minimum safe version.
2. **Environment & permission check**: Verify local `node >= 20` (reusing merged shell `PATH` discovery from [agent_bin.go](../../internal/agentsvc/agent_bin.go#L1900) so GUI launches detect `nvm`/`fnm`/`homebrew` `node`), and display requested permissions plus the upstream `Ryugi License 1.0` link for user confirmation.
3. **Unpack & runtime warm-up**:
   - Extract with path-traversal protection into `extensions/ryugi/versions/<ver>/`;
   - Run `node skills/artifacts/app/ryugi.cjs --version --format json` once inside the isolated env (`XDG_CACHE_HOME=<StateDir>/extensions-data/ryugi/cache`) to pre-fetch `ryugi-artifacts` and verify `ryugi.cli/v1` + `reviewBundlesV1` capabilities;
   - Atomically flip the `current` symlink, generate `<StateDir>/bin/ryugi`, `hosts.json`, and `claude-plugin-view`, and refresh the three engines' Skills caches.

### 6.2 Clean Uninstall (Zero Leftovers)

1. **Cut traffic & unmount**: Transition state to `Deactivating`; remove `<StateDir>/bin/ryugi`; remove `claude-plugin-view` and clear three-engine Skills caches; unregister hooks, monitors, and `/ext/ryugi/*` proxy routes.
2. **Stop all associated processes**:
   - Run `ryugi-wrapper.sh stop` under the isolated env to shut down Ryugi Hub cleanly;
   - Scan and terminate all watcher PIDs recorded in `<PLUGIN_DATA>/cmd-comment-watch/workers/kong/*.json` plus all plugin-managed process groups (`SIGTERM` → 3s timeout → `SIGKILL`);
   - Clean up `hub.sock` and temporary runtime dirs under `/tmp/kong-ryugi-<uid>-<stateHash8>`.
3. **Close client surfaces**: Notify connected clients to close open Ryugi right-panel `WebView` tabs and tear down `ExtViewBridge` routes.
4. **Clean disk directories**:
   - Remove `<StateDir>/extensions/ryugi/` and its registry entry;
   - By default also remove `<StateDir>/extensions-data/ryugi/` (including cached `ryugi-artifacts` npm files, `server/` state, and `logs/`; `disable` preserves the cache for instant re-enable);
   - Never delete `.ryugi/` inside user project directories automatically, as those hold user documents and artboard assets; state this clearly in the uninstall completion notice.

---

## 7. Orthogonal Intention Groups & Phased Roadmap

Executed across **6 orthogonal Intention Groups** (4 in the main `kong` repo + 2 in `kong-plugin-ryugi`):

### 7.1 Main Kong Repository (`kong`)

1. **`[Group 1 — Data Contracts & Registry Model]` Extension Bundle Manifest, Attestation, Inbox & Cross-Platform Types**
   - **Scope**: Define `WorkshopItem`-compatible `ExtensionManifest`, `ReleaseAttestation`, `ExtensionRecord` (with per-project overrides), `ExtensionEventInbox`, `ArtifactCardMeta`, built-in public keyring, and official plugin catalog entries (including `ryugi` metadata and upstream attribution) in `internal/kongd/` and `internal/agentsvc/`; pure types without OS build tags.
   - **Invariants**: 100% backward-compatible with existing MoeJS plugins; compiles cleanly for both macOS and iOS/iPadOS.
2. **`[Group 2 — Lifecycle, Supply-Chain Verification & Zero-Leftover Process Supervision]` Signature Verify, Install Warm-up, Upgrade/Rollback, Clean Uninstall & Diagnostics**
   - **Scope**: Implement `ExtensionManager` (Ed25519 verification & anti-downgrade, `node >= 20` check via merged `PATH`, traversal-safe staging unpack, atomic `versions/<ver>` + `current` swap, isolated env injection, full PGID cleanup for Hub + Watchers, crash recovery, and `kong plugin <list|install|upgrade|rollback|enable|disable|uninstall|status|doctor|logs>`).
   - **Invariants**: Verified post-uninstall: 0 leftover processes, 0 leftover sockets, 0 leftover `<StateDir>/bin` shims, and 0 modifications to user `HOME` directories.
3. **`[Group 3 — Multi-Engine Mounting, Hook Bridge & Comment Wakeup Channel]` Managed Shims, Three-Engine Bootstrap/Skill Projection, Hot/Cold Hooks & `deliver-event`**
   - **Scope**: Implement `<StateDir>/bin/` managed shims and `__kong_ext_open` interceptor; first-turn `using-ryugi` + `kong-tools.md` bootstrap injection and skills-only projection across all three engines (including idle warm-Claude recycling); `server-info`-gated `ExtensionHookDispatcher` (`selection-context`, Go direct `agent-event`, `flush-artifacts`, auto `.ryugi/.gitignore`, Wire Trace logging); `kong plugin deliver-event` (Protocol v1 parsing, persistent `ExtensionEventInbox`, busy-Swarm safety, exit code `10` on closed sessions, `leave`-mode integration) and dual `/ext/ryugi/{hub,board}/*` proxy routes.
   - **Invariants**: 0 plugin subprocesses spawned in ordinary projects lacking `server-info`; 100% comment delivery during busy Swarm turns without drops; watchers receive exit code `10` and terminate cleanly once a session closes.
4. **`[Group 4 — Client Dual-Origin ExtViewBridge, Timeline Artifact Cards & Management UI]`**
   - **Scope**: Implement lazy client-side `ExtViewBridge` (dual cross-origin loopback subdomains/ports bridging local `unix://` and remote SSH/P2P/Tailnet); interactive timeline artifact cards (default `timeline_card_only`) with optional desktop split or mobile full-screen expansion; one-click Ryugi install, profile switching (`full_workflow` default), per-project overrides, and uninstall UI in Settings / Creative Workshop with complete `locales/{en,zh-Hans}.json` copy.
   - **Invariants**: Plugin preview pages cannot access `/api/control` or `/api/fs/*` same-origin; `go tool mygo i18n check .` and focused `ui.Tester` regression tests pass.

### 7.2 Standalone Adapter Repository (`kong-plugin-ryugi`)

5. **`[Group 5 — Upstream Sync Packaging, Wrapper Script & kong-tools.md Mapping]`**
   - **Scope**: Create standalone repository `kong-plugin-ryugi` pinned to upstream `Innei/ryugi` release tags (preserving `skills/`, `hooks/`, `LICENSE`, and `Exhibit B` verbatim), author `plugin.json`, `kong/ryugi-wrapper.sh`, and three-engine `kong/kong-tools.md` tool mappings, and set up GitHub Actions to build signed archives and `release-attestation.json`.
   - **Invariants**: `skills/*/SKILL.md` is byte-identical to upstream (zero tampering), bundle contains no static copy of proprietary `ryugi-artifacts`, and licensing notices are complete and compliant.
6. **`[Group 6 — Three-Engine & Cross-Device End-to-End Acceptance]`**
   - **Scope**: Verify end-to-end across Claude Code, Codex, Antigravity, and remote/mobile connections: install warm-up → `full_workflow` triggering `brainstorming` and all 7 artifact kinds → timeline artifact card emitted (no system browser pop-up) → interact inline and expand the same page → comments/choices/Q&A Submit wakes session → artboard selection flows into next turn context → `.ryugi/.gitignore` active → clean one-click uninstall with zero leftovers.
   - **Invariants**: Upstream acceptance prompt (e.g., "Let's make a react todo list" triggering `brainstorming` and generating an artboard card) passes on all three engines with 0 orphan processes left after uninstall.

---

## 8. Execution & Review Contract

- Implement strictly sequentially (`Group 1 -> Group 6`), running the minimal required verification after each group (`go tool mygo vet .`, isolated-`StateDir` focused package tests with `KONG_SERVER*` cleared, and focused `ui.Tester` + `go tool mygo i18n check .` for UI/copy groups).
- If implementation reveals a need to modify unlisted shared contracts or introduce external behavior changes, pause and confirm explicitly rather than mixing them into the current group.
