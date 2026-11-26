# L3 Engineering Architecture Specification: Kong Agent-Native Perception and Operations

- **Status**: Superseded by [creation-and-observability.md](creation-and-observability.md) (historical implementation record; `"Atelier / 我的世界"` was renamed to `"Creative Workshop / 创意工坊"`)
- **Complexity**: `L3 High-Risk / Architectural`
- **Date**: 2026-11-17
- **Related specification**: [2026-11-15-self-edit-architecture.md](2026-11-15-self-edit-architecture.md)

---

## 1. Why (Background and Non-Negotiable Constraints)

Kong today is "an app with a chat window". The agent can chat and modify source, but it cannot actively understand app state, query data, change configuration, or operate the app itself. The goal is to make Kong an app the agent can perceive, understand, and operate, while keeping observability, diagnosability, and privacy controllable by default.

Non-negotiable constraints:

1. **Configuration must describe itself**: every setting states what it affects, what it depends on, what it conflicts with, when it takes effect, its risk level, and whether it is reversible.
2. **Configuration metadata must load lazily**: the default agent context carries only a compact index. Full metadata is queried on demand, and the full schema is never injected into every session.
3. **Creation Mode is on by default**: Creation Mode is no longer hidden in a developer category, and its entry is visible by default.
4. **Logs are collected by default**: users do not need to enable developer mode first. Logs rotate on a schedule, have a total size cap, and are redacted by default.
5. **Prompts and message bodies are not logged by default**: only metadata, errors, durations, correlation IDs, and redacted paths are recorded. Diagnostic exports can explicitly include content when requested.
6. **Read-only first**: data queries are read-only by default. Configuration writes are tiered, confirmable, reversible, and audited.
7. **The capability catalog is deferred**: this batch does not implement "expose every Kong capability". It only records the work for a separate design.

---

## 2. Confirmed Decisions

| Item | Decision |
| --- | --- |
| Chinese display name for the work library | 我的世界 |
| English name for the work library | Atelier |
| Mode name | 创造模式 / Creation Mode |
| Developer category | Removed. No hidden "Developer" page remains |
| Log defaults | 8 MiB per file, rotate daily or by size, keep 7 days, 100 MB total cap, gzip older files |
| Log content | No prompts or message bodies by default. Optional in exports |
| Data queries | Read-only by default. Session metadata is readable. Message bodies are read-only for the current session by default |
| Configuration writes | Safe items automatic, sensitive items confirmed, destructive items explicitly confirmed. Undo and audit supported |
| First Creation Mode use | Entry visible by default. Source and the roughly 158 MB toolchain download only on the first "Inspect and Build" |
| Capability catalog | Recorded only in this batch, not implemented |

---

## 3. Orthogonal Intention Groups

### Group 1: `[Product IA & Naming]` Promote Creation Mode to Top Level, "我的世界 / Atelier", Remove the Developer Category

**Scope**

- Settings categories: add `creation` and `logs`, remove `developer`, and move experiments to `labs` or into related settings.
- Sidebar and settings entries: Creation Mode stays a top-level entry, and the work library displays as "我的世界 / Atelier".
- Language packs: update `locales/en.json`, `locales/zh-Hans.json`, shortcuts, and search keywords in the same change.
- Update "developer mode" wording in `docs`, `AGENTS.md`, and developer instructions.
- Standardize the Creation Mode working directory at `<StateDir>/creation`. Do not migrate legacy `<StateDir>/self-dev`; discard old data. Build commands use `kong creation ...`, and read-only inspection uses `kong inspect ...`.
- The CLI helper is `Contents/Helpers/kong` (formerly `kong-server`). Pending build artifacts and slot-local server helpers also use the name `kong`.
- Existing diagnostic export, debug summaries, and experiment switches remain available. Only their location changes.

**Invariant**

- Settings contain no "Developer" category and no "Developer mode" switch.
- Creation Mode is visible by default and does not require enabling a hidden switch.
- "我的世界 / Atelier" is only the work library name. The mode remains Creation Mode.
- Existing diagnostic export, debug summaries, and experiments remain reachable.
- Code reads and writes only `<StateDir>/creation`. It does not read, migrate, or delete legacy `<StateDir>/self-dev`; the user cleans up old directories.
- `go tool mygo i18n check .` passes with no hardcoded copy.
- Build, slot, Gate, signing, and hot-switch logic are unchanged.

**Likely files**

`settings.go`, `creation_ui.go`, `diagnostics.go`, `creation_client.go`, `codex_ui.go`, `codex_palette.go`, `locales/en.json`, `locales/zh-Hans.json`, `resources/ui/shortcuts-actions.json`, `AGENTS.md`, and related tests.

**Verification**

- Stage 1: i18n check, generate, vet, the full Go test suite, and headless `ui.Tester` snapshots.
- Stage 2: an isolated `cua-pool` instance covering settings navigation, the Creation Mode entry, the Atelier list, diagnostic export, experiment switches, language switching, and `Animation Style: Off`.

---

### Group 2: `[Config Metadata Contract]` Self-Describing Configuration Registry with Lazy Loading

**Scope**

- Define `SettingMeta`: key, category, name, description, type, default, range or enum, current value, impact, dependencies, conflicts, scope, activation mode, risk level, reversibility, search keywords, and documentation link.
- Build one configuration metadata registry covering every `preferences.json` field.
- Provide a compact index, lookup by key, search by keyword, and related queries.
- Generate a JSON snapshot for tools and documentation.
- Add a coverage test so new settings cannot ship without metadata.

**Invariant**

- Every persisted configuration item has metadata.
- The default agent context contains only a compact "category + key + one-line summary" index with a hard size cap (about 1.5 KB), verified by a test.
- Full metadata is returned only on demand through `config.describe(key)`, `config.search(query)`, and `config.related(key)`, with pagination and result limits.
- Settings loads metadata by category, never all at once.
- Unknown keys return an explicit error. The agent cannot guess configuration.
- Metadata is the primary record. UI descriptions, search, validation, agent context, and documentation no longer duplicate it by hand.

**Likely files**

A new configuration metadata module (suggested `internal/configmeta` or root `config_meta.go`), `preferences.go`, `settings.go`, and tests.

**Verification**

- Coverage test: reflect over `Preferences` fields and fail when metadata is missing.
- Context budget test: the serialized compact index stays within the agreed size.
- Search and describe tests: English and Chinese keywords both match, and unknown keys error.

---

### Group 3: `[Observability Defaults]` Default Log Collection, Rotation, Caps, and Redaction

**Scope**

- Remove the diagnostic log dependency on `Developer.Enabled` so collection starts at launch.
- Structured JSONL: time, level, category, event, version, slot, session ID, turn ID, request ID, build ID, duration, error, and redacted path.
- Categories: client, server, build, crash.
- Rotation: 8 MiB per file, daily or by size, 7 days retained, 100 MB total cap, gzip older files, delete the oldest when over cap.
- Build logs are stored by build ID and remain readable after restart.
- Redaction: home directory, project paths, secrets, tokens, Authorization, Cookie, and environment values.
- First-launch explanation. "Logs & Diagnostics" settings page: switch, usage, retention days, reveal in Finder, export, and clear.
- Move diagnostic bundles and debug summaries into the new category.

**Invariant**

- Collection starts without enabling developer mode.
- The diagnostic directory never exceeds 100 MB and never grows without bound.
- Prompts and message bodies are not logged by default.
- Home directory, project paths, secrets, tokens, Authorization, Cookie, and environment values are redacted.
- Rotation is checked on write or date change and introduces no idle timers.
- Build logs remain readable after restart.
- First launch has a short explanation, and Settings can disable, clear, and export logs.

**Likely files**

`diagnostics.go`, `preferences.go`, `settings.go`, `creation_ui.go`, `internal/kongd/lifecycle.go`, `internal/creation/gates.go`, `locales/*.json`, and tests.

**Verification**

- Rotation and capacity tests: simulate more than 100 MB of writes and confirm the oldest files are deleted.
- Redaction tests: construct home directory, project paths, secrets, and tokens and confirm output contains no originals.
- Content policy tests: default logs contain no prompts or message bodies.
- Idle tests: no timers or background redraws when nothing is written.
- Build-log persistence tests: build logs are readable after restart.

---

### Group 4: `[Agent Perception]` Read-Only Data, Configuration, Logs, and State Perception

**Scope**

- Unified read-only data query API: schema and session, project, and item metadata. Message bodies are scope-limited.
- Configuration metadata and current value queries.
- Log tail reads, search by correlation ID, and rotated file listing.
- App state snapshots: version, slot, server status, and recent errors.
- Inject a compact context at session start.
- Open first to Creation Mode agents. Regular sessions can be enabled later on demand.

**Invariant**

- Everything is read-only. SQL writes, ATTACH, and direct file path access are not allowed.
- Queries have timeouts, row limits, and concurrency limits and never lock the database.
- The default context still contains only the compact index and never injects the full schema.
- All results are redacted.
- Out-of-scope access is rejected.
- Current storage is `codex_store.json`. Historical SQLite databases are handled through an adapter. The agent queries schema and metadata through `inspect store` and never reads storage files directly.

**Likely files**

A new read-only perception module, `internal/codexsvc/creation_instructions.go`, `internal/kongd` methods, `AGENTS.md`, and tests.

**Verification**

- Read-only tests: write statements, ATTACH, and unknown tables are all rejected.
- Timeout and row-limit tests: large table queries do not block the UI or lock the database.
- Redaction tests: results contain no home directory, project paths, or secrets.
- Context budget tests: injected context stays within the agreed size.
- Scope tests: out-of-scope message bodies are rejected.

**Implementation (2026-11-17)**

- The first version uses the CLI rather than MCP: `kong inspect status|config|store|logs`.
- After the GUI connects, configuration metadata is written to `<StateDir>/creation/config-meta.json`. By default only the compact category index is returned; `--key`, `--search`, and `--category` read on demand.
- Data queries read projects and sessions metadata from `codex_store.json`. They never return message bodies and never accept SQL or arbitrary file paths.
- Logs support listing active, rotated, and gzip files, tail reads, and search by ID, with a 15-second timeout and limits on rows and files.
- Creation Mode developer instructions inject a short index of those commands, not the full configuration metadata.

---

### Group 5: `[Config Action]` Tiered Configuration Writes, Validation, Undo, and Audit

**Scope**

- Three tiers: safe, sensitive, and destructive.
- Change plans and previews.
- Atomic writes, live refresh, audit, and undo.
- Confirmation UI for sensitive and destructive operations.

**Invariant**

- Safe items can change automatically: appearance, font size, theme, layout, language, animation style, sidebar behavior, and Creation Mode view preferences.
- Sensitive items require confirmation: server address, automatic updates, privacy and log retention, permissions, terminal shell, integration credentials, and remote access.
- Destructive items require explicit confirmation: clearing data, deleting sessions or projects, resetting the app, and uninstalling customizations.
- No half-applied configuration. A failed write rolls back completely.
- Undo restores the exact pre-change value.
- Audit records who changed which key in which session, the before and after values, and the result.
- Every write passes through the Group 2 metadata validation.

**Likely files**

Configuration write module, `preferences.go`, `settings.go`, `creation_ui.go`, `internal/kongd` methods, `locales/*.json`, and tests.

**Verification**

- Three-tier permission tests: safe items automatic, sensitive items confirmed, destructive items explicitly confirmed.
- Atomicity tests: simulate a failed write and confirm no partial configuration.
- Undo tests: after undo, values exactly match the pre-change state.
- Audit tests: records include actor, session, key, before and after values, and result.
- Live refresh tests: language, theme, and layout update immediately.

---

### Group 6: `[Creation Mode Defaults]` Default Entry and First-Use On-Demand Download

**Scope**

- The Creation Mode entry is visible by default.
- Source and the roughly 158 MB toolchain download only on the first "Inspect and Build".
- Progress, retry, disk-space checks, cache reuse, and failure states.

**Invariant**

- No background pre-download at launch.
- The entry does not depend on developer mode.
- Download starts only on explicit user action.
- An incomplete toolchain is never marked ready.
- Network failures can be retried, and cache hits do not download again.

**Likely files**

`creation_client.go`, `creation_ui.go`, `internal/creation/toolchain.go`, `internal/kongd/creation_methods.go`, `locales/*.json`, and tests.

**Verification**

- Entry tests: Creation Mode is reachable without developer mode.
- On-demand tests: launch performs no download, and clicking starts it.
- Failure and retry tests: offline, low disk, and verification failure all produce clear states.
- Cache tests: an existing toolchain is not downloaded again.

---

### Deferred Design Track: Capability Catalog (Not Implemented in This Batch)

- Exposure mechanism: internal tool bus, MCP, RPC, or a hybrid.
- Exposure scope: sessions, projects, file preview, terminal, search, notifications, settings, updates, and Creation Mode.
- Parameter design, response structure, error model, capability composition, permission tiers, confirmation policy, audit, scope, and whether external agents share it.
- Recorded only in this batch, with no runtime code.

---

## 4. Impact (Shared Contracts and Review Hot Spots)

- **Shared modules and contracts**: `preferences.go`, `settings.go`, `diagnostics.go`, `locales/*.json`, `resources/ui/shortcuts-actions.json`, `AGENTS.md`, `internal/codexsvc/creation_instructions.go`, `codex_ui.go`, `creation_ui.go`, plus the new configuration metadata and read-only perception modules.
- **Compatibility**: keep `developer.enabled` for one version as a deprecated field so old configurations and tests do not break. Old log files remain readable. Settings subpage IDs and shortcut IDs get migration mappings. Existing custom patches, slots, and signing are unaffected.
- **Review hot spots**: configuration metadata coverage, default context size, log redaction and capacity caps, read-only query boundaries, configuration write rollback and audit, and i18n sync.

---

## 5. Non-Goals

- Do not implement the full capability catalog, a general MCP service, or expose "all Kong capabilities".
- Do not change the creation build, slot, Gate, signing, or hot-switch logic.
- Do not expose raw SQL write access or database file paths.
- Do not log prompts or message bodies by default.
- Do not rewrite the entire settings UI. Integrate metadata incrementally.
- Do not pre-download the toolchain in the background.
- Do not perform unrelated naming, formatting, or opportunistic refactoring.

---

## 6. Rollout, Rollback, and Compatibility

- **Order**: Group 1 → Group 2 → Group 3 → Group 4 → Group 5 → Group 6. Group 2 must precede Groups 4 and 5. Group 3 can run in parallel with Group 2 after Group 1.
- **Rollback**: each group is independently reversible. Group 3 ships an on-by-default switch that can be turned off in one click. Group 5 does not expose write tools until metadata coverage reaches 100%. Group 1 can roll back by restoring the category mapping.
- **Legacy data**: `developer.enabled` remains but is ignored. Old logs remain readable. Read-only queries change no storage schema. Existing preference files run without migration.

---

## 7. Open Trade-offs (To Confirm or Resolve During Implementation)

1. **Configuration metadata source**: recommended as a Go registry plus a build-time JSON snapshot, balancing type safety with agent readability.
2. **Default context budget**: recommended at about 1.5 KB for the compact index, enforced as a hard test limit.
3. **Data source**: current storage is `codex_store.json`. Historical SQLite databases go through an adapter. Start with a unified read-only API rather than binding the agent to SQLite.
4. **Regular agent permissions**: recommended that this batch gives read-only perception only to Creation Mode agents. Regular sessions can be enabled later on demand.
5. **Legacy developer fields**: recommended to keep one version as deprecated fields, then remove them.

---

## 8. Execution and Review Contract

1. Proceed strictly in the order **Group 1 → Group 2 → Group 3 → Group 4 → Group 5 → Group 6**. After each group, run the full Stage 1 suite against that group's `Invariant`, run Stage 2 when needed, then move on.
2. Each Group should form one independent, reversible atomic commit. Do not mix unrelated refactoring or formatting into the same group.
3. If implementation must break a `Non-Goals` item or change a shared contract or file not listed in the group, split out and confirm a new Intention Group first. Never merge it silently.
4. After each Group, list in the delivery notes: changed files, verification commands, passing invariants, and uncovered behavior with reasons.
5. The capability catalog is recorded only and is not implemented by this specification. Open a separate specification when needed.
