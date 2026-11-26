# Creative Workshop Platform Design: Source Patches and Plugins First

- **Status**: Superseded by [extensions.md](extensions.md) (`moejs` client plugins and standalone `game` surface were replaced by process-level Extension Bundles)
- **Date**: 2026-11-17
- **Scope**: the Creative Workshop supports two extension mechanisms first, source patches and plugins. Games are one plugin surface
- **Prerequisite**: [Creative Workshop Naming and Information Architecture](2026-11-17-creative-workshop-naming.md)
- **Not included yet**: themes, asset packs, remote workshop, payments, and trading

---

## 1. Core Judgment

The Creative Workshop is not a "source patch library". It is **one unified library for every hot-updatable extension**.

Phase one supports two extension mechanisms:

1. **Source Patch**: modify Kong source, compile, pass gates, and hot-switch slots.
2. **Plugin**: no source changes, integrated through extension APIs. Plugins are divided into server, client, and game surfaces.

The game is not a third mechanism. It is a `plugin` surface whose runtime is a standalone Godot process. This keeps phase one to two drivers, simplifies the architecture, and still lets games live in the Creative Workshop.

- **Creation Mode** is the workbench.
- **Creative Workshop** is the library responsible for item versions, dependencies, enablement, collections, updates, and publishing.
- **Vanilla** is the empty collection.

## 2. Three Object Layers

### 2.1 Workshop Item

One extension that can be independently enabled, disabled, updated, and published. An item has one of two top-level mechanisms: `source` or `plugin`.

### 2.2 Item Version

One version of a single item. Source patches have patch versions, plugins have plugin versions, and games have game versions.

### 2.3 Collection

A locked set of item versions plus the core build at that time. A collection is the unit users save and load, and a snapshot of a whole configuration. A collection is not an item type; it is a grouping object.

`FeaturePatch` in current code maps to a `source` item. `SavedVersion` in current code maps to a collection version. The current moejs plugin maps to a `plugin` item.

## 3. Two Extension Mechanisms

| Mechanism | Chinese | English | Changes source | Runtime | Hot update |
|---|---|---|---|---|---|
| source | 源码补丁 | Source Patch | Yes | Kong core | Compile, gates, A/B slot hot switch |
| plugin | 插件 | Plugin | No | moejs / Go / standalone process / Godot | Module hot reload or process restart |

### 3.1 Source Patch

- Modifies Kong's Go, MyGo, locales, and resources source.
- Runs the existing Gate 0 through Gate 3.
- Produces `libKongCore.dylib` and optionally `kong`.
- Hot-switches through A/B slots.
- The most capable and highest-risk type. Gates and signing must remain.

### 3.2 Plugin

Plugins have three surfaces:

| Surface | Chinese | Runtime | Capabilities |
|---|---|---|---|
| server | 服务端插件 | moejs / Go / standalone process | RPC methods, events, state, timers, storage, network |
| client | 客户端插件 | moejs | Commands, shortcuts, status items, panels, settings pages, notifications |
| game | 游戏 | Godot / standalone process | Full experience, scenes, assets, Bridge API |

Plugins do not modify Kong source, run in a sandbox or standalone process, declare permissions, and support hot reload and rollback.

### 3.3 Game

A game is the `game` surface of `plugin`, not a third mechanism.

- Standalone runtime, preferably a standalone Godot process.
- Uses Kong sessions, party, network, saves, and rewards through the Bridge API.
- Has its own version, save namespace, dependencies, and permissions.
- Can be developed, tested, hot-updated, packaged, and published in the Creative Workshop.
- Game updates do not require rebuilding Kong, only Bridge API compatibility.

## 4. Unified Item Model

### 4.1 WorkshopItem

```text
id
mechanism            source | plugin
surface              server | client | game (plugin only)
runtime              core | moejs | go | process | godot
name
description
tags                 theme, interface, shortcut, feature, workflow, fix, experiment
icon
previews
source               local | subscribed | published
publisher
versions             item version list
current_version
compatibility        Kong version, API version, runtime version
dependencies         item dependencies, app dependencies, runtime dependencies
permissions          capability declarations
integrity            hash, signature, publisher
status               draft | testing | ready | enabled | disabled | needs_update | needs_rebuild | incompatible | blocked
runtime_state        source slot | plugin loaded | game pid
authoring            project path, editor type, test command
publishing           visibility, changelog, comments
```

### 4.2 WorkshopItemVersion

```text
id
item_id
version
manifest
artifacts            files, build artifacts, asset packs
changelog
hashes
compatibility
created_at
```

### 4.3 WorkshopCollection

```text
id
name
description
items                version lock per item
core_version         core build version
apply_plan           generated apply plan
created_at
updated_at
```

### 4.4 WorkshopApplyPlan

```text
hot_items            plugins that can hot update
rebuild_items        source patches that need a rebuild
restart_items        games or server plugins that need a restart
blocked_items        missing dependencies, incompatible versions, ungranted permissions
order                dependency-sorted execution order
estimated_time       estimated duration
```

## 5. Runtime Layers

```text
Kong App / kongd
└─ Workshop Manager
   ├─ Source Patch Driver   -> creation/repo, builds, slots
   ├─ Plugin Host
   │  ├─ Server Runtime     -> moejs / Go / process
   │  ├─ Client Runtime     -> moejs, declarative UI
   │  └─ Game Runtime       -> Godot process, Bridge API
   └─ Index                 -> workshop/index.json, collections, dependencies, status
```

### 5.1 Workshop Manager

- Maintains the unified index.
- Resolves dependencies and compatibility.
- Computes apply plans.
- Calls each driver.
- Broadcasts state changes.
- Does not execute builds or load plugins itself.

### 5.2 Source Patch Driver

- Wraps the existing `internal/selfdev`.
- Maps `FeaturePatch` to `source` items.
- Maps `SavedVersion` to collection versions.
- Preserves Gate 0 through Gate 3, A/B slots, signing, and rollback.
- Does not rewrite the existing source patch pipeline.

### 5.3 Plugin Host

- Server plugins: register RPC methods, events, state, timers, and storage.
- Client plugins: register commands, shortcuts, status items, panels, settings pages, and notifications.
- Game: launches a standalone process and passes the Bridge endpoint, permission token, and save directory.
- Sandbox: moejs memory limits, call timeouts, and dynamic code disabled.
- Hot reload: load the new module, switch, and roll back to the old version on failure.

## 6. Creative Workshop Pages

### 6.1 Overview

- Current collection and active build.
- Enabled item count split by source and plugin.
- Pending apply plan.
- Create item, open workbench, load collection, and return to Vanilla.

### 6.2 Filters

- All
- Source
- Plugins

Plugin cards use badges to distinguish server, client, and game. Phase one does not filter themes or assets.

### 6.3 Item Card

- Type badge: source, or plugin plus surface.
- Name, status, and version.
- Source: hidden now. Local, subscribed, and published later.
- Dependency and compatibility hints.
- Enable switch.
- Actions: develop, test, hot update, update, view logs, submit to official, or publish.

### 6.4 Item Detail

- Description, screenshots, and tags.
- Version history and change notes.
- Dependencies, permissions, and compatibility.
- Runtime state, logs, and errors.
- Development and test entries.
- Publishing entry, reserved for a future remote workshop.

### 6.5 Collections

- Collection card: name, version, core version, item count, and types.
- Load, rename, delete, view diff, and view apply plan.
- Vanilla is a special 0-item collection.

## 7. Development and Hot Update

### 7.1 Create from the Creative Workshop

Choose a mechanism when creating an item:

- Source patch: open a Creation Mode session and use the existing conversation, inspect and build, then load.
- Plugin: open the plugin workbench, then choose a surface.

Plugin surfaces:

- Server plugin: choose a moejs, Go, or standalone process template.
- Client plugin: choose a panel, command, shortcut, or status item template.
- Game: import or create a Godot project.

### 7.2 Plugin Workbench

- Code editor plus agent conversation.
- Manifest editing: name, version, surface, runtime, methods, events, and permissions.
- Hot update testing: save to compile, load, and show logs and errors.
- Test console: call plugin methods, trigger events, and inspect state directly.
- Save version, enable, disable, and publish.

### 7.3 Game Workbench

The game workbench is a surface of the plugin workbench.

- Import or create a Godot project.
- Edit scenes, scripts, and assets.
- Local test run: standalone process, standalone saves, standalone logs.
- Hot update testing: reload scripts or scenes, restarting the process when necessary.
- Packaging: produce a PCK or standalone package.
- Save version, enable, disable, and publish.

### 7.4 Source Patch Workbench

- Reuses the existing Creation Mode.
- Conversational edits, inspect and build, then load this version.
- Gates, build logs, slot switching, and rollback all remain.

### 7.5 Apply Plan

When an item is enabled or disabled, the Creative Workshop computes an apply plan:

- Hot updatable: plugins.
- Needs rebuild: source patches.
- Needs restart: games and some server plugins.
- Blocked: missing dependencies, incompatible versions, or ungranted permissions.

The user sees a plan such as:

```text
Apply plan
- 2 plugins can hot update
- 1 source patch needs a rebuild
- 1 game needs a restart
- 1 item is missing a dependency
[Apply]
```

Execution follows dependency order, rolls back on failure, and generates or updates a collection version on success.

## 8. How Games Fit

### 8.1 Item Manifest

```json
{
  "mechanism": "plugin",
  "surface": "game",
  "id": "kong.expedition",
  "name": "Kong Expedition",
  "version": "0.1.0",
  "runtime": "godot",
  "entry": "game.pck",
  "main_scene": "res://scenes/Main.tscn",
  "bridge_api": "1",
  "permissions": ["party", "storage", "network"],
  "dependencies": [
    {"item": "kong.party", "version": ">=0.1.0"}
  ],
  "save_namespace": "expedition"
}
```

### 8.2 Runtime

- Standalone process, never embedded in the Kong main process.
- The Workshop Manager launches the process and passes the Bridge endpoint, permission token, and save directory.
- The game uses sessions, party, network, and rewards through the Bridge.
- Exit, crash, and updates are managed by the Game Runtime.

### 8.3 Single-Player First

- Start with local sessions, local saves, and local rewards.
- Party, host, fixed drops, and regroup are later phases.
- Party capability lives in the `kong.party` server plugin. Games depend on it instead of hardwiring multiplayer logic into the game.
- This lets the single-player version be complete and playable first, while the multiplayer version only adds dependencies and UI.

### 8.4 Relationship to Source Patches

- A game is not a source patch.
- Game updates do not require rebuilding Kong.
- Only Bridge API versions need compatibility.
- Games can depend on other plugins.
- Games can have their version locked by a collection.

## 9. Plugin Capability Boundaries

### 9.1 Server Plugins

- Register RPC methods.
- Subscribe to and emit events.
- Maintain JSON state.
- Timers and storage.
- Network and file access according to permissions.
- Call existing kongd methods.
- Suited to shortcuts, automation, lightweight backends, and data processing.

### 9.2 Client Plugins

- Register commands and shortcuts.
- Register status items and notifications.
- Register panels and settings pages.
- Listen to client events.
- Call server methods.
- UI uses a declarative component model and never executes arbitrary native code, preserving safety and cross-version stability.

### 9.3 Runtime Selection

- moejs: default, lightweight, fast hot reload, strong sandbox.
- Go: compiled into kongd, more capable, requires restart to update.
- Standalone process: suited to heavy logic, long-running work, and crash isolation.
- Godot: only for the game surface.

## 10. Storage and RPC

### 10.1 Storage

```text
<StateDir>/workshop/
  index.json
  items/<item-id>/
    item.json
    versions/<version>/
  collections/<collection-id>.json
  logs/
  cache/
```

Existing directories remain driver storage:

- `<StateDir>/creation/`: source patches, baselines, slots, and collection versions.
- `<StateDir>/plugins/`: moejs plugins and scripts.
- `<StateDir>/experiences/`: game projects and packages.

The Workshop Manager maintains only indexes and references and does not copy existing data. Phase one performs no large migration.

### 10.2 RPC

Unified entry points:

- `workshop.list`
- `workshop.get`
- `workshop.create`
- `workshop.update`
- `workshop.delete`
- `workshop.enable`
- `workshop.disable`
- `workshop.apply`
- `workshop.reload`
- `workshop.versions.list`
- `workshop.versions.save`
- `workshop.versions.load`
- `workshop.collections.list`
- `workshop.collections.save`
- `workshop.collections.load`
- `workshop.apply_plan`

Remote interfaces are added later:

- `workshop.publish`
- `workshop.subscribe`

Existing `selfdev.*` and `plugin.*` remain as driver-internal interfaces.

## 11. Implementation Phases

### Phase 0: Naming and Pages

- Complete the Creative Workshop, Workshop Item, Collection, and Vanilla copy and page order.
- No backend model changes.

### Phase 1: Unified Index

- Add `workshop/index.json` and the `WorkshopItem` model.
- Adapt existing `FeaturePatch` to `source` items.
- Adapt existing moejs plugins to `plugin` items.
- The Creative Workshop page lists both source patches and plugins.

### Phase 2: Plugin Workbench

- New plugin, manifest editing, hot update testing, logs, and test console.
- Server plugins first, client plugins next.
- Save plugin versions and enable or disable them.

### Phase 3: Game Surface

- Define the game manifest and Bridge API.
- Game Runtime start, stop, logs, and saves.
- Import a Godot single-player build as the first `plugin + game` item.
- Workbench supports test runs, hot update, packaging, and saving versions.

### Phase 4: Mixed Collections and Apply Plans

- Collections support source patches and plugins.
- Dependency resolution, compatibility checks, apply plans, execution order, and rollback.
- Automatically generate a collection version after a successful apply.

### Phase 5: Later Extensions

- Themes and assets.
- Remote workshop publishing, subscription, and updates.
- Payments, trading, and inventory are out of current scope.

## 12. Key Decisions

1. **Phase one supports only two mechanisms: source patches and plugins.** Games are a plugin surface, not a third mechanism.
2. **One Creative Workshop, two mechanisms, multiple drivers.** Do not force everything through one build pipeline.
3. **Separate item versions from collection versions.** An item version is one extension's version. A collection version is a snapshot of a set of items plus the core build.
4. **Source patches keep the existing gates and slots.** This is the most capable and highest-risk type.
5. **Plugins use extension APIs and sandboxes.** No source changes, with hot reload and permission declarations.
6. **Games are standalone experiences.** Standalone process, Bridge API, independent version, not source patches.
7. **A collection is the unified unit of application.** Phase one mixes source patches and plugins and applies them in dependency order.
8. **Themes, assets, and the remote workshop come later.**
9. **Internal identifiers are unchanged this round.** Unify the user-visible layer first and handle internal renames separately.
