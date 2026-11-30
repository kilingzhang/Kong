# Extension Bundle Runtime, Artideck Integration & Server Overlays

- **Status**: Active
- **Domain**: Process-level extension bundles, isolated web bridges, Artideck adapter, and server-side translation overlays

## 1. Code Ownership

- **Extension Bundle Runtime & Artideck Driver**: [ext_manager.go](../../internal/kongd/ext_manager.go), `internal/kongd/ext_artideck_*.go`, `internal/kongd/ext_overlays.go`
- **Cross-Origin Loopback Preview Bridges**: [bridge.go](../../internal/nodebridge/bridge.go), [ext_bridge.go](../../internal/nodebridge/ext_bridge.go)
- **Server-Side Translation Overlay Plugin**: [translate_plugin.go](../../internal/kongd/translate_plugin.go), [translate_cache.go](../../internal/kongd/translate_cache.go), `internal/translate`, [controller.go](../../internal/ui/chat/translation/controller.go), [settings_ui.go](../../internal/ui/chat/translation/settings_ui.go), [bilingual_ui.go](../../internal/ui/chat/translation/bilingual_ui.go)
- **On-Device Text-to-Speech Selection Action**: `internal/speech`, [tts.go](../../internal/ui/chat/voice/tts.go)
- **Extensions Management UI**: [ext_host.go](../../ext_host.go), `internal/ui/extensions/`, [plugins_artideck.go](../../internal/ui/settings/plugins_artideck.go)

## 2. Architecture & State Boundaries

1. **Process-Level Extension Bundles (`<StateDir>/extensions/`)**:
   - Extensions install on demand as verified bundles confined strictly within `<StateDir>/extensions/<id>/` and `<StateDir>/extensions-data/<id>/`, projecting CLI shims via `<StateDir>/bin/` and read-only skill views without touching `~/.claude`, `~/.codex`, `~/.gemini`, or `/usr/local/bin`.
   - Uninstalling an extension stops all worker processes, removes sockets/shims/projections, and leaves zero global state.
2. **Strict Web-Origin Isolation (`nodebridge`)**:
   - Extension web surfaces (such as Artideck's hub and artboard sandboxes) are proxied onto dedicated loopback ports with ticket authentication, never sharing a Web Origin or control-plane credentials with `kongd` (`/api/control`, `/api/fs/*`).
3. **Artideck Integration & Durable Inbox**:
   - Integrates upstream `Innei/artideck` (`artideck` CLI with `adeck` and `ryugi` aliases), preserving attribution, license notices, verbatim `skills/*/SKILL.md` files, and `.ryugi/` dotdir wire compatibility; startup migrates prior `ryugi` installs to `artideck` in place.
   - The official installer requires `skills/route/SKILL.md`. Artideck uses this skill for session bootstrap and `$artideck`. The installer uses the `artideck` npm package and verifies the platform-specific `adeck-*` release assets.
   - A same-user local preview can open a document or artboard from another active registered project on the same server. If the current session's workspaces do not contain the artifact, the server looks for a unique source. The ticket stays with that source on renewal; opening the preview does not change who receives review events.
   - User review submissions persist into `ExtensionEventInbox` before waking idle sessions or queueing behind active turns; archived or deleted sessions return exit code `10` so comment-watch workers auto-unsubscribe cleanly.
4. **Server-Owned Session Translation Overlays & Persistent Translation Cache**:
   - Translation credentials (`NodeSecrets`), provider HTTP/SSE streaming, and cached message/citation overlays execute solely on `kongd` (`translate_plugin.go`) and persist in `<StateDir>/kong.db` (`turn_overlays` plus the bounded `translation_cache` table reused across prompts, replies, selections, and mesh borrowing); clients render block- and list-item-interleaved bilingual overlays and selection popovers with zero client-held API keys.
   - Outgoing prompt translation in `BeforeTurnSend` fails closed (`ErrCodeTranslationFailed`) when active and `!skip_translation`, preserving the user's unsent draft for Retry or explicit Send Original (`skip_translation`), while `agent.session.attach` hydrates turns whenever `OverlayStore` holds updates newer than the client's `known_turns` overlay version.
5. **Client-Local On-Device Speech Synthesis (`internal/speech`)**:
   - Selection and translation-popup playback (`Speak` / `Stop`) runs locally on-device via `AVSpeechSynthesizer` with automatic language/script routing and zero subprocess spawns.

## 3. Hard Invariants & Non-Goals

- **Cold path costs zero processes**: Disabled or unused extensions perform an in-memory check only; Artideck event hooks post over an in-process HTTP client only when `.ryugi/artifacts/.state/server-info` is active.
- **No `.ryugi/` workspace commits by default**: Root `.gitignore` excludes `/.ryugi/`; architecture specs committed to the repository live as standard Markdown in `docs/specs/`.
- **Non-Goals**: Embedded in-process JS/TS scripting engines (`moejs` was retired in favor of isolated Extension Bundles and native Go modules).
