# Creative Workshop Naming and Information Architecture

- **Status**: Superseded by [creation-and-observability.md](creation-and-observability.md) (historical implementation record)
- **Date**: 2026-11-17
- **Scope**: user-visible naming in Creation Mode, the Creative Workshop page structure, and reserved vocabulary for a future remote workshop
- **Out of scope**: remote subscription or publishing implementation

---

## 1. Goals

1. Rename the work library to **创意工坊 / Creative Workshop**.
2. Use familiar Steam Workshop terms in navigation so users understand it immediately.
3. Keep Kong's build, version, and rollback capabilities, but demote versions to build information on collection cards.
4. Reserve a non-conflicting vocabulary for future subscription, publishing, and updates.
5. Never leak internal identifiers into user-facing copy.

## 2. Product Model

Kong is the game, Creation Mode is the editor, the Creative Workshop is the work library, and the official build is the base game with no items loaded.

Users enter Creation Mode to make things, and each thing they make is a **Workshop Item**. Enabling several items makes the current set the **Current Collection**. Saving the current collection produces a **Collection** with build artifacts, and the collection card shows its specific **Version**. With no items enabled, the state is **Vanilla**.

## 3. Glossary

### 3.1 Current Terms

| Concept | Chinese | English | Definition | Location |
|---|---|---|---|---|
| Work library | 创意工坊 | Creative Workshop | Library of all items and collections | Settings category, page title, buttons |
| Single change | 工坊物品 | Workshop Item | One change that can be enabled or disabled | Item card, count, empty state |
| Group of items | 合集 | Collection | A set of enabled items and the unit of save and load | Collection card, buttons, counts |
| Base state | 官方原版 | Vanilla | Base game with 0 items | Status pill, collection card |
| Current combination | 当前合集 | Current Collection | Currently enabled item set, possibly with unsaved changes | Overview |
| Running | 当前启用 | Active | The currently loaded build | Status, collection card |
| Local toggle | 启用 / 停用 | Enable / Disable | Add or remove an item from the current collection | Item card |
| Local save | 保存为合集 | Save as Collection | Save the current collection locally | Button |
| Apply collection | 载入合集 | Load Collection | Apply a saved collection | Button |
| Build information | 版本 | Version | Specific build identity on a collection card | Collection card |
| Build identity | 构建 ID | Build ID | Short build ID | Collection card metadata |
| Upstream contribution | 投稿官方 | Submit to Official | Submit an item as a patch to Kong upstream | Item card |
| Included upstream | 已被官方收录 | Added to Official | The official build already contains this change | Item status |
| Upgrade conflict | 待适配新版本 | Needs Adaptation | Needs adaptation after an official upgrade | Item status |
| Cache available | 可快速载入 | Instant Load | Cached binary matches the current app | Collection status |
| Cache invalid | 需重新编译 | Needs Rebuild | Cached binary must be rebuilt | Collection status |

### 3.2 Reserved for a Future Remote Workshop

These terms do not appear in the UI now and are reserved for a future online Creative Workshop.

| Concept | Chinese | English | Definition |
|---|---|---|---|
| Remote acquisition | 订阅 / 取消订阅 | Subscribe / Unsubscribe | Get an item or collection from the workshop and follow its updates |
| Public upload | 发布到创意工坊 | Publish to Workshop | Publicly upload your item or collection |
| Content update | 更新 | Update | A new build of published content |
| Update record | 更新说明 | Change Note | Notes for one update |
| Source state | 已订阅 | Subscribed | Item or collection came from remote |
| Source state | 已发布 | Published | Your content is public |
| Remote favorite | 收藏 | Favorite | A favorite, not a collection |

### 3.3 Wording Rules

- **Enable** means only local inclusion in the current collection. It never means a remote subscription.
- **Subscribe** is reserved for a future remote workshop and does not appear now.
- **Save as Collection** means local save only, not public upload.
- **Publish** is reserved for future public upload and does not appear now.
- **Submit to Official** is an upstream contribution, not publishing to the Creative Workshop.
- **Collection** is a set of items. **Favorite** is separate and never conflated with a collection.
- **Version** is build information on a collection card, not a top-level section.
- All items are local for now, so cards carry no "Local" badge. Add "Subscribed" and "Published" only when remote items exist.
- The primary UI noun is **Workshop Item**. Promotional or introductory copy may say **work**, but navigation, buttons, and counts use "item" consistently.

## 4. Information Architecture

### 4.1 Settings > Creation > Creative Workshop

The page order changes from "Overview → Versions → Creation" to "Overview → Workshop Items → Collections".

```text
Creative Workshop
┌──────────────────────────────────────────────┐
│ Current collection: 3 items    Active: Vanilla│
│ Based on: Vanilla                            │
│ [Enter Creation Mode] [Inspect and Build] [Load Build] │
└──────────────────────────────────────────────┘

Workshop Items
┌──────────────────────────────────────────────┐
│ Minimal sidebar            Enabled    [toggle]│
│ 4 files · based on v0.9.8  [Changes] [Submit to Official] │
└──────────────────────────────────────────────┘

Collections
┌──────────────────────────────────────────────┐
│ Vanilla · 0 items                     [Load] │
├──────────────────────────────────────────────┤
│ Minimal sidebar collection     Active        │
│ Version 15:30 · 3 items · v0.9.8             │
│ [Load] [Rebuild and Load] [Rename] [Delete]  │
└──────────────────────────────────────────────┘
```

#### Overview Card

- Current collection: number of currently enabled items, marked when there are unsaved changes.
- Active: name of the running build, either Vanilla or a collection.
- Based on: whether the current collection is based on Vanilla or another collection.
- Actions: enter Creation Mode, inspect and build, save as collection, load build, load collection, return to Vanilla.

#### Workshop Items

- Card title, status, and enable switch.
- Source: hidden now. Remote items will show "Subscribed" or "Published" later.
- Metadata: file count and the official version or collection it is based on.
- Actions: compare changes, submit to official, and AI adaptation when adaptation is needed.
- Empty state: the Creative Workshop has no items yet. Enter Creation Mode, build the feature you want, and it appears here after checks pass.

#### Collections

- A fixed "Vanilla · 0 items" card at the top acts as a special collection that can be loaded directly.
- Collection card: name, active state, version, build ID, item count, and the official version or collection it is based on.
- Actions: load, rebuild and load, rename, delete, and view diff.
- Expand to see the included item list.
- Empty state: no saved collections yet. Enable a few items, then click "Save as Collection".

### 4.2 Session Header and Popover

- The status pill continues to show slot, build progress, load progress, failures, and pending adaptation.
- Primary button copy:
  - Open Creative Workshop
  - Inspect and Build
  - Load this version (~1s)
  - Restart daemon and load (~2s)
- The popover title stays "Creation Mode" because it is the mode control panel. The library area inside is called "Creative Workshop".
- The popover version list becomes a collection list:
  - Title: Collections
  - Button: All collections (N)
  - Save action: Save as Collection
  - Per-card actions: load, continue from this collection, rename, delete, view diff.

### 4.3 Sidebar

- Wand button: enter Creation Mode.
- Context menu: new session, open Creative Workshop.
- Project display name: Creation Mode.
- Creation Mode has no idle project row in the sidebar; enter from the wand button, its context menu, ⇧⌘E, or the project picker.
- Do not add a separate workshop sidebar entry that duplicates the Creation Mode entry.

### 4.4 Command Palette and Shortcuts

- Command: Open Creative Workshop / 打开创意工坊.
- Shortcut: entering Creation Mode remains ⇧⌘E. The Creative Workshop has no default shortcut.
- Search keywords add: 创意工坊, 工坊物品, 合集, 官方原版, workshop, collection, item, vanilla.

### 4.5 Settings Card

- Title: Creation Mode.
- First row: currently active version.
- Second row: source and toolchain.
- Third row: Creative Workshop, summarized as "3 items enabled · 5 total · 2 collections", with an "Open Creative Workshop" button.

## 5. Key Copy Replacements

| Location | Current | Change to |
|---|---|---|
| Settings category, page title | 我的世界 / Atelier | 创意工坊 / Creative Workshop |
| Open button | 打开我的世界 | 打开创意工坊 |
| Settings card description | 管理当前运行版本、编译环境与我的世界 | 管理当前启用版本、编译环境与创意工坊 |
| Count | 我的世界：已启用 {active} 项 · 共 {total} 项 | 创意工坊：已启用 {active} 件物品 · 共 {total} 件 |
| Empty title | 我的世界还是空的 | 创意工坊还是空的 |
| Empty description | 进入创造模式，把界面、快捷键或功能改成你想要的样子，检查通过后就会出现在这里。 | 进入创造模式，把界面、快捷键或功能做成工坊物品，检查通过后就会出现在这里。 |
| Item noun | 创作 | 工坊物品 |
| Saved output | 已保存的版本 | 合集 |
| All button | 全部版本 ({count}) | 全部合集 ({count}) |
| Count | 已保存 {count} 个版本 | {count} 个合集 |
| Empty collection | 还没有保存的版本 | 还没有保存的合集 |
| Save button | 保存这次创作 | 保存为合集 |
| Load button | 让创作立即生效 (~1s) | 载入此版本 (~1s) |
| Restart and load | 重启守护进程并生效 (~2s) | 重启守护进程并载入 (~2s) |
| Loading | 正在自检并切换到这次创作… | 正在自检并载入这个版本… |
| Load failure | 生效失败 | 载入失败 |
| Pending load | 创作 {build} 已通过检查，可立即生效 | 版本 {build} 已通过检查，可载入 |
| Switch | 切换生效 | 载入 |
| Rebuild and switch | 重编并切换 | 重新编译并载入 |
| Current state | 当前运行 | 当前启用 |
| Current version | 当前运行版本 | 当前启用版本 |
| Fast switch | 可秒切 | 可快速载入 |
| Rebuild state | 需重编 | 需重新编译 |
| Submit | 把这件创作贡献给官方 | 把这件物品投稿给官方 |
| Already merged | 已合入官方 {ver} | 已被官方收录 {ver} |
| Needs adaptation | 待适配新版 | 待适配新版本 |
| Upgrade banner | 官方版本已升级 · {count} 项创作待适配 | 官方版本已升级 · {count} 件物品待适配 |
| Upgrade banner | 可基于新版源码重新生成已启用的创作 | 可基于新版源码重新生成已启用的物品 |
| Rebuild button | 重新生成已启用的创作 | 重新生成已启用的物品 |
| Continue from collection | 从这里继续创作 | 基于此合集继续创作 |
| Long copy | 从该版本继续创作 | 基于此合集继续创作 |
| Name placeholder | 给这次创作起个名字（如：极简侧边栏） | 给这个合集起个名字（如：极简侧边栏） |
| Default name | 创作 {time} | 合集 {time} |
| Working base | 当前创作基于：{name} | 当前合集基于：{name} |
| Official baseline | 官方原版 / Factory | 官方原版 / Vanilla |
| Creation Mode description | 描述你想要的 Kong，它会做出来 · 改完立即生效 | 描述你想要的 Kong，它会做出来 · 检查通过后可载入 |
| Source upgrade | 迁移已有创作 | 迁移已有物品 |
| Technical slot | 槽位 {slot} · {build} | 构建 {build} |

Rule: when "创作" is used as a noun, change it to "物品". Keep it when used as a verb, as in "开始创作", "继续创作", and "基于此合集继续创作".

## 6. Data Mapping

| Existing data | New UI concept | Notes |
|---|---|---|
| `FeaturePatch` | Workshop Item | One change that can be enabled or disabled |
| `SavedVersion` | Collection | Build snapshot of a whole work set, including the item combination and binaries at that time |
| `SavedVersion.BuildID` | Version / Build ID | Build information on a collection card |
| `WorkingVersion` | Base of the current collection | Which collection or Vanilla the current collection is based on |
| `Factory` | Vanilla | Base state with 0 items |
| Patch stack | Current Collection | Currently enabled item combination |

Two easily confused states:

- **Current Collection**: the enabled item combination in the workspace, possibly with unsaved changes.
- **Active**: the running build, either Vanilla or a saved collection.

The overview card shows both, so users can see differences such as "the current collection has 3 items while the active build is still Vanilla".

No backend model change is needed. The only derived concept is "Current Collection", computed from enabled items and the current working base. It requires no extra persistence.

## 7. Future Remote Workshop Reservations

Remote features are not implemented now, but the vocabulary and data structures leave room for them.

### 7.1 Source

Items and collections gain a source concept:

- Local: created by the user, editable by default.
- Subscribed: from a remote Creative Workshop, read-only by default, with "Save as local item".
- Published: the user's own public content, updatable.

All content is local now, and the UI shows no "Local" badge to avoid noise. Add status badges when remote content exists.

### 7.2 Actions

- Subscribe / Unsubscribe: only for remote items or collections.
- Publish to Creative Workshop: only after sharing ships.
- Update: when published content has a new build.
- Change Note: update record for published content.
- Favorite: a remote feature, separate from collections.

### 7.3 Terms Never Mixed

- Local enable is not "subscribe".
- Local save is not "publish".
- Submit to Official is not "publish".
- Collection is not "favorite".

## 8. Implementation Checklist

1. **Copy**: update `locales/en.json` and `locales/zh-Hans.json`, then regenerate `locales/catalog_gen.go`.
2. **Pages**: change `creationWorkshopSubpage` to "Overview → Workshop Items → Collections" and add the Vanilla card plus the collection item list.
3. **Popover**: change `renderCreationPopoverCollectionsSection` to the collection area and update buttons and empty states.
4. **Settings**: change the third row of `creationSettings` to the Creative Workshop count and entry.
5. **Header**: sync the status pill, primary buttons, and narrow-width collapse copy.
6. **Shortcuts**: sync titles, descriptions, and keywords in `resources/ui/shortcuts-actions.json`.
7. **Default names**: change Go default item and collection names from `Creation` to `Workshop Item` and `Collection`.
8. **Tests**: update expected copy in `creation_test.go`, `internal/creation/versions_test.go`, `internal/kongd/creation_methods_test.go`, and related tests.
9. **Docs**: update old names in `AGENTS.md` and `docs/specs/2026-11-17-agent-native-observability.md`.
10. **Internal Cleanup**: all `selfdev` / `self_edit` / `SelfEdit` / `SelfDev` symbols, files, and RPCs are unified under `creation`.

## 9. Acceptance Criteria

- User-visible copy anywhere in the repository no longer says "我的世界 / Atelier".
- Creative Workshop, Workshop Item, Collection, and Vanilla are used consistently in Settings, pages, popovers, and the command palette.
- Items and collections are two clear sections with correct counts.
- Vanilla appears as a special 0-item collection card and can be loaded directly.
- Save as Collection, Load Collection, Rebuild and Load, and Submit to Official all work.
- The difference between Current Collection and Active is understandable.
- Future terms (Subscribe, Publish, Update, Favorite) do not appear in the current UI.
- Live switching between English and Chinese works.
- Wide and narrow headers, empty states, and Reduce Motion all work.
- `go tool mygo i18n check .`, `go tool mygo generate .`, `go build ./...`, and related tests pass.
- A real Stage 2 walkthrough in both English and Chinese passes.

## 10. Decisions for This Round

- The primary UI noun is **Workshop Item**, not **work**, for navigation.
- The unit of save and load is **Collection**, and **Version** is demoted to build information on a collection card.
- The English base state is **Vanilla**, and the Chinese term is **官方原版**.
- Only local-layer terms are used now. Subscribe, publish, update, and favorite are reserved.
- Internal identifiers have been renamed cleanly from `selfEdit*` / `self_edit` / `selfdev` to `creation*` / `creation`.
