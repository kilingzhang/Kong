# Extension Bundle Runtime, Artideck Integration & Server Overlays

> Historical archive. The last spec of the Artideck integration before it was removed on 2026-12-07 (code last present at commit `7ca95e22`). File paths below no longer exist. Translation overlays and on-device speech are still part of Kong.

- **Status**: Active
- **Domain**: Process-level extension bundles, isolated web bridges, Artideck adapter, and server-side translation overlays

## 1. Code Ownership

- **Extension Bundle Runtime & Artideck Driver**: ext_manager.go, `internal/kongd/ext_artideck_*.go`, `internal/kongd/ext_overlays.go`
- **Cross-Origin Loopback Preview Bridges**: bridge.go, ext_bridge.go
- **Server-Side Translation Overlay Plugin**: translate_plugin.go, translate_cache.go, `internal/translate`, controller.go, settings_ui.go, reply_ui.go
- **On-Device Text-to-Speech Selection Action**: `internal/speech`, tts.go
- **Extensions Management UI**: ext_host.go, `internal/ui/extensions/`, plugins_artideck.go

## 2. Architecture & State Boundaries

1. **Process-Level Extension Bundles (`<StateDir>/extensions/`)**:
   - Extensions install on demand as verified bundles confined strictly within `<StateDir>/extensions/<id>/` and `<StateDir>/extensions-data/<id>/`, projecting CLI shims via `<StateDir>/bin/` and read-only skill views without touching `~/.claude`, `~/.codex`, `~/.gemini`, or `/usr/local/bin`.
   - Uninstalling an extension stops all worker processes, removes sockets/shims/projections, and leaves zero global state.
2. **Strict Web-Origin Isolation (`nodebridge`)**:
   - Extension web surfaces (such as Artideck's hub and artboard sandboxes) are proxied onto dedicated loopback ports with ticket authentication, never sharing a Web Origin or control-plane credentials with `kongd` (`/api/control`, `/api/fs/*`).
3. **Artideck Integration & Durable Inbox**:
   - Kong integrates `Innei/artideck` with the `artideck`, `adeck`, and `ryugi` command names. It keeps upstream skills and license notices intact and migrates existing `ryugi` extension installations in place.
   - The official installer requires `skills/route/SKILL.md`. Artideck uses this skill for session bootstrap and `$artideck`. The installer uses the `artideck` npm package and verifies the platform-specific `adeck-*` release assets.
   - Artideck stores artifacts and Hub state in `.artideck/`. Kong reads `.ryugi/` only in workspaces that have not moved yet. The existing workspace permission still applies after the move.
   - A same-user local preview can open a document or artboard from another active registered project on the same server. If the current session's workspaces do not contain the artifact, the server looks for a unique source. The renderer opens the artifact's directory name even if the saved card contains an opaque ID. Ticket renewal keeps using the source project, and opening the preview does not change who receives review events.
   - LAN Access is off by default and belongs to the host running the official Artideck extension. The setting selects a private IPv4 address by interface and subnet. A network change updates the listeners when the selected address changes or disappears.
   - Kong serves the LAN library and artifact viewer on the selected subnet over HTTP. Artboard content uses a separate port. Both listeners proxy only to Kong's managed loopback Hub and expose only artifact browsing, live updates, and review operations. Kong's APIs and the isolated in-app preview use their existing connections.
   - An authenticated Kong client issues a short-lived, one-use link. The link opens a browser session with its own expiry. The library and artifact routes use the active projects, worktrees, and Artideck grants on that host. Sandboxed content URLs grant temporary access to one artifact's files. Stopping or rebinding LAN Access ends the browser sessions and live connections.
   - User review submissions persist into `ExtensionEventInbox` before waking idle sessions or queueing behind active turns; archived or deleted sessions return exit code `10` so comment-watch workers auto-unsubscribe cleanly.
4. **Server-Owned Session Translation Overlays & Persistent Translation Cache**:
   - All Phrase Translate settings (enabled/default/reading mode/language pair/learning, plus agent and session overrides) live per device in `NodeConfig.Translation.Plugin`; they never replicate through `MeshProfile`. Each client resolves the settings of the device that owns the session, and the executing `kongd` reads its own NodeConfig. A device's local legacy `MeshProfile` translation block is adopted into its NodeConfig exactly once.
   - Translation credentials (`NodeSecrets`), provider HTTP/SSE streaming, and cached message/citation overlays execute solely on `kongd` (`translate_plugin.go`) and persist in `<StateDir>/kong.db` (`turn_overlays` plus the bounded `translation_cache` table reused across prompts, replies, selections, and mesh borrowing); clients render block- and list-item-interleaved bilingual overlays and selection popovers with zero client-held API keys.
   - Markdown files in the preview read in translation too: English in Simplified Chinese, Chinese in English. The preview asks for the paragraphs, headings and table rows in view first (`plugin.translation.translate` with `document`, two requests at most), then for about the next screen one request at a time, and for nothing the reader only scrolls past. `kongd` caches each piece on its own, so an edited file costs only what changed, and sends the model at most two document requests at a time from all windows and devices. The device the file is on translates it with its own settings, and the reader's device when that one cannot. The file is never changed.
   - Outgoing prompt translation in `BeforeTurnSend` fails closed (`ErrCodeTranslationFailed`) when active and `!skip_translation`, preserving the user's unsent draft for Retry or explicit Send Original (`skip_translation`), while `agent.session.attach` hydrates turns whenever `OverlayStore` holds updates newer than the client's `known_turns` overlay version.
5. **Client-Local On-Device Speech Synthesis (`internal/speech`)**:
   - Selection and translation-popup playback (`Speak` / `Stop`) runs locally on-device via `AVSpeechSynthesizer` with automatic language/script routing and zero subprocess spawns.

## 3. Hard Invariants & Non-Goals

- **Cold path costs zero processes**: Disabled or unused extensions perform an in-memory check only. Artideck event hooks use an in-process HTTP client and only post to an active workspace Hub.
- **Workspace artifacts are local**: Root `.gitignore` excludes `/.artideck/` and `/.ryugi/`. Committed architecture specs live in `docs/specs/`.
- **Non-Goals**: Embedded in-process JS/TS scripting engines (`moejs` was retired in favor of isolated Extension Bundles and native Go modules).
