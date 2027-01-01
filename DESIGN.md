# Kong Design and Visual Language Specification

This document defines Kong's overall design positioning, interface geometry, material layers, default cosmic pixel framework, theme color system, graphics responsibilities, and motion rules. Before changing interface layout, controls, icons, themes, or animations, consult this specification and the corresponding code modules.

---

## 1. Design Positioning and Responsibility Boundaries

Kong's design language can be summarized as: **a restrained, clean macOS native engineering interface skeleton + a global HD-2D modern optical pixel default visual framework + a purely skinable multi-theme color system**. It stays calm like deep-space obsidian most of the time, then delivers arcade overload feedback at key interaction moments.

Three boundaries divide responsibilities across areas:

1. **High-frequency coding and reading areas**: session message streams, code blocks, diffs, terminal blocks, settings forms, and menus keep high-DPI vector typography, flat hairline separators, and clear contrast. They never use jagged pixel fonts or decorative noise.
2. **Brand, spatial state, and micro-feedback**: the app icon, menu bar icon, sidebar marks, onboarding, empty-session star map, screensaver canvas, energy progress bars, and loading/completion/approval/send moments all use grid-aligned, unfeathered **cosmic pixel** graphics and theme-following **optical bloom**.
3. **Decoupled visual framework and palette**: **pixels are the default visual framework for the whole app, not a single theme**. Themes under `Settings → Themes` only represent color schemes. Switching any built-in or imported theme keeps the pixel framework unchanged while the full set of pixel sprites, crystal rims, and blooms follows that theme palette.

---

## 2. Interface Skeleton, Geometry, and Two-Tier Materials

Related implementation: [tokens.go](internal/ui/kit/tokens.go), [general_appearance.go](internal/ui/settings/general_appearance.go), [controller.go](internal/ui/settings/controller.go)

### 2.1 Core Dimensions (`UIMetrics` and Settings Panels)

- **Window and hierarchy corner radii**:
  - The main window defaults to `1360×840pt` (minimum `360×556pt`) with `13pt` window corners. Tiled workspace panes use `0pt` radii and `0pt` gaps, separated by `1pt` dividers (the Classic sidebar edge is `0.5pt`).
  - Floating surfaces, cards, and pills follow the Fibonacci integer ladder (`8, 13, 21pt`): floating panels and settings cards use `13pt` (onboarding cards and empty-state cards also use `13pt`), the floating status pill expands to `13pt` and collapses to `20pt` (minimum height `40pt`), floating popovers use `10pt`, tags and theme swatches use `8pt`, and the sidebar selection capsule uses `15pt` (row height `30pt`).
- **Main workspace skeleton**:
  - The section column on the left edge is `48pt` wide. Kong's mark (`21pt`) is the first thing in it, under the title bar, and folds the column; while the column is folded, or the window is too low for one more icon, the mark stands in the title bar with the name, and there it also brings the column back. Each section is one of Kong's line icons in a `32pt` square with `8pt` corners, in the quiet text color, and in the primary text color while it is selected or under the pointer. Names show beside the icons under the pointer (`kit.TooltipBeside`), so that they hide no other icon. The buttons at the bottom belong to no section. A blue dot marks what is new.
  - The main sidebar defaults to `288pt` wide (three golden-ratio steps, `φ⁻³ ≈ 23.6%`, draggable from `220–380pt`, leaving `76.4%` for content). Panel headers are `36pt` tall. Content uses a compact `21pt` inset or a comfortable `34pt` inset (`34 / 21 ≈ 1.619`).
  - Below `600pt` of available width, the session list and conversation are separate full-width pages, including on desktop. Selecting a session opens it; Back or an inward drag from the left edge returns to the list. Phone controls use the same `44pt` touch targets with a mouse. Desktop windows with a mouse use a sidebar drawer from `600pt` up to (but not including) `760pt`; wider windows dock the sidebar.
  - The sidebar header uses a compact single-row layout: an adaptive search field on the left (no border or fill at rest, subtle fill on hover, highlighted stroke on focus) with three `28×28pt` icon buttons on the right for project filtering, adding a project, and starting a new chat. Shelf and drawer headers use a `36pt` row height. Session cards follow the T3 thread row: a `20pt` project/status header, a title line, and a `16pt` metadata line ending with branch, pending, machine, engine, and the running spinner at the far right. While other sessions work for this one, the line says how many are at work in place of the branch, and the row keeps its height. Hovering any session replaces the status with a Settle or Reopen action and opens a preview card aligned to the row's top edge, `4pt` to its right. The card hugs its title and metadata between `220–400pt`, capped by the room beside the row. In a multi-machine workspace, the machine label stays quiet metadata before the engine mark, never a filled chip.
  - Standard buttons are `24pt` tall. Segmented controls are `30pt` outside and `28pt` inside. Switches are `36×18pt` with `9pt` corners.
- **Adjustable content column width**:
  - The session timeline, composer, and new-session column default to a maximum width of `840pt` (legacy `contentWidth` values migrate automatically). `Settings → Interface` and `Settings → Interface → Typography` provide a continuous `640–1400pt` slider (`20pt` steps, with the rightmost step meaning `Fill`) plus shortcut-panel nudges. Narrow windows and split view shrink to fill the available width, and Markdown file preview widens in sync (minimum `740pt`).
- **Settings window and theme editor**:
  - The settings window defaults to `900×556pt` (minimum `760×470pt`, `900 / 556 ≈ 1.618`). The settings sidebar is `212pt` wide (`φ⁻³ ≈ 23.6%`), category rows are `32pt` tall, the search field is `30pt` tall, cards use `16pt` horizontal insets, and standard settings rows are `42pt` tall.
  - The theme editor modal defaults to `744×460pt` (minimum `614×380pt`, `744 / 460 ≈ 1.617`).

### 2.2 Type Scale and Text Opacity Ladder

- **Type scale**: text has nine sizes and three weights, named in `internal/ui/kit/type_scale.go`. A view uses the name that says what the text is, never a number, and `script/archlint` holds it to that. `kit.Smaller` and `kit.Larger` give the other half of a pair, such as the hint under a card's text.

  | Name | pt | For |
  | --- | --- | --- |
  | `FontMicro` | 10 | counts in badges, keycaps, chart units, the words in the phone's tab bar |
  | `FontCaption` | 11 | times, hints, section labels |
  | `FontLabel` | 12 | descriptions, chips, small buttons, code |
  | `FontBody` | 13 | rows, menus, buttons, fields |
  | `FontReading` | 14 | messages and documents (default line height `1.62`), rows on a phone |
  | `FontHeading` | 15 | titles of cards and dialogs, fields on a phone |
  | `FontTitle` | 17 | page titles |
  | `FontDisplay` | 22 | greetings, key figures, titles of empty screens |
  | `FontFigure` | 30 | the one number a screen is about |

  The weights are `WeightRegular` (400), `WeightMedium` (500) for what can be pressed or stands out in a line, and `WeightStrong` (600) for titles. Only letters that are part of a picture, such as an avatar's, take their size from the picture.
- **Three font roles**: text, code, and the terminal. Each is resolved in one place (`kit.TextFont`, `kit.CodeFont`, `kit.TerminalFont`), and no view names a font itself. The default of all three is the system's own font (San Francisco and SF Mono on Apple devices, Segoe UI and Cascadia Mono on Windows). The terminal uses the code font unless it has its own. What a chosen font lacks comes from the system's font, and so does everything when a device does not have the chosen font, as after a sync: the setting then says so.
- **Picking a font**: `Settings → Interface → Typography` picks the text and code fonts, the terminal's settings its own. The picker lists only fonts this device has, each drawn in itself, with a search; code and the terminal get fonts for code only, with the letters that are easily mixed up beside the name.
- **Sizes and scaling**: the same settings adjust the body size (`fontSize`: `12–20pt`), body line height (`lineHeight`: `1.20–2.00`, default `1.62`), sidebar text size (`sidebarText`: `13–20pt`), and overall main-workspace scale (`uiScale`: `80%–150%`).
- **Turn spacing and hover action bar**: the session timeline groups content by turn (`turn-grp-`) and keeps a three-level vertical rhythm: "thought eyebrow to body `5pt` (expanded `9pt`) < in-turn bubbles and replies `12pt` / paragraph gap `0.82em` < cross-turn visual gap `~41pt`". User bubbles cap at `min(74%, 620pt)`. Time, copy, and revert metadata sits on its own row below the bubble, aligned to the bubble's right edge. Together with the borderless ghost icon buttons below historical replies, it stays hidden at rest and fades in smoothly when the turn is hovered (space is reserved and no idle animation frames run).
- **Opacity instead of gray steps**:
  - Unselected sidebar labels overlay transparency directly on the theme body color (`0.67` in light mode, `0.735` in dark mode) so the theme hue remains.
  - Panel header titles and the main mark keep `100%` body color. Secondary action icons on the right side of the header drop to `0.315` (`chromeFaintAlpha`) so visual emphasis stays on session content.

### 2.3 Three-Level Luminance Depth and Two Material Modes

In both light and dark modes, the main workspace always keeps three levels: **the active panel is the brightest focus, the sidebar recedes one level, and inactive split panes recede one more level**.

- **Classic (`material == 1`)**: solid color layers for long coding sessions. The active panel uses `Canvas`, the sidebar uses `SurfaceSubtle`, and inactive splits are dimmed proportionally.
- **Glass (`material == 0`)**: AppKit window backing vibrancy (`VibrancyHUD`) plus `shellGlassBackdrop`:
  - **Background scrim**: when theme tinting (`Tint`) is on, overlay `p.ShellTint`. When tinting is off, use a neutral frost scrim (`rgba(252, 252, 254, 0.755)` in light mode, `rgba(14, 15, 18, 0.48)` in dark mode).
  - **Area layering**: the sidebar stays transparent to reveal the window's vibrancy base. With pane translucency (`GlassPanes`) enabled, the active panel lifts slightly (a `38%` white overlay in light mode, a `3.2%` lift in dark mode), while inactive splits dim slightly (a `3.5%` dark overlay in light mode, a `10.5%` black overlay in dark mode).
  - **Selection capsule**: selected sidebar rows use `selectionCapsule` and `selectionRim` (`24%` white top and bottom highlights plus dark side edges in dark mode, a uniform `0.5pt` stroke in light mode).
- **Composer token cards**: settled `/command`, `$skill`, and `@mention` tokens in the composer reserve an inline object box (`TextRange.ObjectWidth`) and paint a `7pt`-radius card with `7pt` left/right and `4pt` top/bottom padding: `/command` and `$skill` use the accent tint (`8%` fill and `22%` hairline in light mode, `15%` and `32%` in dark mode), while `@mention` file references use the neutral card surface (`CardBg` and `CardBorder` hairline with crisp ink). Selecting a skill from `$` or a file from `@` inserts the inline token into the draft instead of rendering a separate chip above the input. A sent message keeps those tokens in its own text and renders them as matching inline chips there (with tooltips, and clicks that open skill instructions or file previews); inline `$skill` and `@mention` tokens are not repeated as cards above the text, while skills or mentions attached without an inline token keep their chip above the text. Because each card occupies line width, the space typed after the token stays outside the card and separates it from the caret and following text, while keeping the underlying draft string unchanged for editing, selection, copy, and submission.
- **A message reads formatted while it is typed**: the message boxes of chats and hives, and the fields a Workflow is answered in, show Markdown as the message will read once it is sent, and the marks (`**`, `` ` ``, `#`) show only at the caret. `kit.MarkdownInk` lays the look over the ordinary text box: the draft, the keys, sending, chips and input methods stay those of the box, and what is sent is what was typed. Backspace takes the dot of an item as one, Shift+Return (Return on a phone) goes on with a list, and a check box can be clicked. Text over 24 KB or 400 lines shows as it was typed. Longer Markdown with a place of its own (a task, a schedule, a file) uses `kit.MarkdownField`; there is no Edit and Preview switch anywhere.
- **Pictures in a sent message**: every picture stands above the words, wherever in the text it was put. One picture keeps its own shape (at most `320×220pt`). Several are tiles of one size at `4:3`, two in a row for two or four, three for more, and four from seven on where there is room, with `6pt` between them and `10pt` corners. The text keeps a mark for a picture only where the words need it, as in "compare A with B": the mark and the tile then carry the same number, and the mark of an only picture its name. A click on either opens the pictures as one set. A queued message keeps its pictures as chips, because its row is low.

### 2.4 Global Golden Ratio (φ ≈ 1.618) and the Fibonacci Ladder

- **Golden-ratio constant system**: [tokens.go](internal/ui/kit/tokens.go) defines `goldenPhi = 1.618034` (φ), `goldenInv = 0.618034` (φ⁻¹), `goldenMinor = 0.381966` (φ⁻²), `goldenThird = 0.236068` (φ⁻³), `goldenFourth = 0.145898` (φ⁻⁴), and `goldenSplitPct = 61.8034`.
- **Golden ratio for splits and floating surfaces**:
  - Terminal companion splits (`Split with Terminal`) and file preview splits default to **61.8% main conversation : 38.2% auxiliary panel**. `Customize panes` in Settings offers a default golden-ratio toggle for new splits (`GoldenSplits`) and an `Apply 61.8 : 38.2` button. The `pane.golden_ratio` shortcut (`⌃⌥G`) cycles between `61.8 : 38.2`, `38.2 : 61.8`, and `50 : 50`.
  - New floating panels default to `0.618 × 0.618` of the available size, starting at `φ⁻⁴ ≈ 14.6%` from the top.
- **1.618 ratio for cards and preview frames**:
  - Appearance and material choice cards in Settings use a preview frame with `AspectRatio(goldenPhi)`. The single app icon preview is `89pt` tall (Fibonacci `89`). Theme cards are `120×74pt` (`120 / 74 ≈ 1.62`). Onboarding step previews are `55pt` tall (`34pt` in compact mode, `55 / 34 ≈ 1.618`).
- **Spatial composition focus `0.382 : 0.618`**:
  - Onboarding (`internal/ui/shell/onboarding.go`), the empty-session cosmos (`agent_empty_pane_ui.go`), and empty project pages (`agent_empty_pane_ui.go`) all use a vertical focus split of `0.382` above and `0.618` below. Onboarding and cosmos nebula blooms anchor at `(0.382, 0.236)`, `(0.618, 0.618)`, and `(0.618, 0.146)`. Screensaver HUD and exit prompt margins are `Left/Right 34pt, Bottom 21pt` (`34 / 21 ≈ 1.619`).
- **Fibonacci integer ladder and energy multipliers**:
  - Insets, card radii, and pixel sprite sizes prefer `2, 3, 5, 8, 13, 21, 34, 55, 89pt` and integer pixel grids (`3×3 / 5×5 / 7×7 / 9×9`). This matches φ steps while keeping high-DPI integer edges crisp.
  - HD-2D motion optics and particle energy multipliers (`hd2dEnergyScale`) progress as `Natural: 0.786 (1/√φ)` → `Snappy: 1.0 (φ⁰)` → `Overdrive: 1.618 (φ¹)`. `Off` and Reduce Motion remain `0`.

---

## 3. Default Cosmic Pixel Framework

Related implementation: [pixel_sprites.go](internal/ui/kit/pixel_sprites.go), [cosmos.go](internal/ui/kit/cosmos.go), [onboarding.go](internal/ui/shell/onboarding.go), [screensaver.go](internal/ui/shell/screensaver.go), [app_icons.go](internal/ui/shell/app_icons.go), [tray_menu.go](internal/ui/shell/tray_menu.go), [tray_panel.go](internal/ui/shell/tray_panel.go), [script/build-kong-icons.py](script/build-kong-icons.py)

Every pixel element is built from grid-aligned, right-angled square blocks around one brand motif: **"an eclipse-notched star ring + an escaping satellite at the upper right + diagonal trail sparks"**.

### 3.1 App Icon and Menu Bar Icon

- **macOS App Icon (`resources/icon.png` and `resources/appicons/*.png`)**:
  - [script/build-kong-icons.py](script/build-kong-icons.py) generates it deterministically on a `1024×1024` canvas inside a continuous-curvature rounded rectangle defined by `CROP_BOX = (100, 100, 924, 924)`.
  - The subject is a `28px` stepped pixel-mosaic star ring, a `5×5` escaping satellite at the upper right, and two diagonal sparks. Each tile keeps a `2px` recessed gap plus upper-left highlight and lower-right bevel shading. A low-contrast `28px` pixel grid and four corner stars sit underneath.
  - `default-light` and `default-dark` are the light and dark base patterns. At runtime Kong samples the active theme while preserving the base pattern's outline and texture. Preview changes in the theme editor update the icon only after the theme is saved and applied.
  - The running Dock icon, Settings preview, onboarding, tray menu, and tray panel share the same themed artwork. The menu bar status icon uses its `36×36` color version. A new artwork is generated only when an actually used color or the light/dark mode changes.
  - Finder keeps using the system icon inside the signed bundle. `Assets.car` is generated by [script/build-app-icon-catalog.sh](script/build-app-icon-catalog.sh). Switching Kong themes never rewrites the app bundle or macOS appearance settings.
- **Native system interfaces**: macOS native menus, the About panel, file dialogs, notification banners, and permission prompts follow the system appearance. Kong's custom theme palette cannot override them.
- **Sidebar brand mark (`renderPixelKongMark`)**:
  - A `7×7` pixel star ring. While a session is running, the upper-right satellite blinks between two states on a `260ms` beat to signal activity.

### 3.2 Spatial Atmosphere Canvas, Optical Crystals, and Pixel Micro-Sprites

- **Empty-session interactive star map (`internal/ui/kit/cosmos.go`)**: a square pixel lattice forms nebula bands and an escaping sapphire satellite at the upper right. Restrained HD-2D optical soft light overlays the empty sky and bright clusters while avoiding the bottom composer bay. Clicking a falling star blooms a burst of star particles and glow. With no interaction it stays quiet, and after 30 s (15 s on the phone) it slows to a standstill: the sky covers its whole pane, so each of its frames draws everything there again. The pointer, a typed word, a click or the window coming to the front wakes it where it stood.
- **Onboarding and screensaver pixel flow fields (`internal/ui/kit/pixel_fluid.go`, `internal/ui/shell/onboarding.go`, `internal/ui/shell/screensaver.go`)**: lookup-table noise distorts a flowing pixel matrix. Low-contrast HD-2D soft light overlays the dual-flow cloud canopy and highlighted star clusters, and a low-density reading sanctuary sits at the center so the first-screen title, action cards, and screensaver clock and status summary remain legible. The onboarding first-screen mark has a two-tone optical halo and `4` corner pixel particles.
- **Settings preview backdrop (`renderPixelChoiceBackdrop`)**: a `10pt` fine pixel grid with constellation dots. Mini windows and backdrops inside appearance and material cards reflect the currently selected light or dark theme in real time through `previewPalette`.
- **Screensaver pixel aquarium (`internal/ui/kit/cosmos.go`)**: five pixel fish types, neon tetra, goldfish, angelfish, clownfish, and pufferfish, cruise above the flowing pixel field at their own depth bands. Clicking drops food, the fish school toward it, feeding raises micro-ripples and bubbles, and sustained feeding grows them smoothly. Reduce Motion freezes the scene, and hiding or minimizing the window pauses its timers.
- **Micro state sprites (`pixel_sprites.go`, `internal/pixelart/loaders.go`)**:
  - **Session loading animation library (16 loaders: `LoaderOrbit` + 15 `7×7` LED dot-matrix loaders)**: in-progress rows inside a session event stream (thinking, working, running tools, subagents, and session hydration) deterministically bind one loader per `sessionID` (`SessionLoaderForID`), keeping each session's loader fixed while reserving a `1/3` probability for `LoaderOrbit` regardless of library growth and distributing the remaining `2/3` uniformly across the `7×7` LED dot-matrix loaders. `LoaderOrbit` (`renderPixelOrbitSpinner`) is the `5×5` cosmic pixel comet. The `7×7` LED dot-matrix family (`internal/pixelart/loaders.go`, `loaders_matrix.go`, `loaders_matrix_activity.go`) includes `LoaderMatrixRipple` (continuous Euclidean radial wave), `LoaderMatrixSynapse` (orthogonal thought-walker trails + central `+` synapse pulse), `LoaderMatrixEmbers` (drifting ember clouds + firing sparks), `LoaderMatrixDiamond` (Manhattan diamond pulse with a calm rest beat), `LoaderMatrixBreath` (expanding/contracting Euclidean ring), `LoaderMatrixArcs` (twin symmetric circular arcs sweeping between top/bottom arches around a center pivot), `LoaderMatrixPerimeter` (clockwise outer-border comet + center heartbeat), `LoaderMatrixArrow` (left-to-right impulse blooming into a rightward arrow), `LoaderMatrixFigure8` (vertical Figure-8 Lissajous comet), `LoaderMatrixGlider` (toroidal Conway's Game of Life glider), `LoaderMatrixConstellation` (6-node neural constellation wireframe with staggered light pulses), `LoaderMatrixRadar` (clockwise radar sweep lighting target blips), `LoaderMatrixTranslate` (vertical scanline wiping between `"A"` and `"文"`), `LoaderMatrixSort` (7-column bar sort with bright active swap pairs and a sorted sweep), and `LoaderMatrixLaunch` (launchpad base with vertical payload liftoff and exhaust plume). Every loader follows `pixelAccents(dark, p)` and freezes to a zero-timer static frame under `Animation Style: Off` or Reduce Motion.
  - **In-progress timeline label glow (`internal/labelmotion/label_motion.go`)**: active timeline labels (`Thinking`, `Working`, running tool steps) sweep a `2000ms` theme-accented luminous beam with a calm dark breath between passes and an atlas-cached soft optical text glow (`TextShadow`) on the illuminated letters.
  - `renderPixelTurnGlint`: when a turn completes, a `5×5` cross and diagonal star sparkle with a soft expanding glow while the summary text briefly highlights, then returns to calm.
  - `renderPixelStatusSprite`, `renderPixelPlanetBadge`, `renderPixelProgressRing`, and `renderPixelStateDot`: `7×7` pixel states for error, blocked, complete, downloadable, and harvest; a `9×9` pixel planet badge for empty lists; a `4×4` pixel progress ring with `12` outer cells for updates and context usage; and `3×3` pixel beacons for server, tray, and hot-update state.

### 3.3 Marks in Pixels: State, Progress, and Empty Pages

Related implementation: [marks.go](internal/pixelart/marks.go), [pixel_marks.go](internal/ui/kit/pixel_marks.go), [issues/marks.go](internal/ui/issues/marks.go)

What says how something stands is drawn in pixels, the same way in every part of Kong:

- **A dot for a state** (`kit.RenderStatusDot`), with a rim on the corner of an icon (`kit.RenderBadgeDot`), and moving while something runs (`kit.RenderPixelStateDot`). Nobody draws a round dot by hand; `ARCH-ROUND-DOT` in [archlint](internal/archlint/checks_dots.go) refuses it. The color key of a chart is a small square, because it names a color and not a state.
- **A ring for a piece of work**: the marks of a task's stages, and how much of a hive's work is done (`kit.RenderRingMark`, `kit.RenderRingPart`).
- **A bar for a share** of something used or done (`kit.RenderShareBar`).
- **A planet for a page with nothing on it** (`kit.RenderEmptyMark`).
- **One amber for "waiting for you"** (`kit.WaitingColor`), wherever the user is asked for something.

Calm on purpose, and so without pixels: text, code, terminals, forms, menus, the gray line icons, and backgrounds behind reading.

### 3.4 HD-2D Modern Optical Pixels and Arcade Overload Feedback

Related implementation: [pixel_sprites.go](internal/ui/kit/pixel_sprites.go), [effort_slider.go](internal/ui/chat/effort_slider.go), [deck.go](internal/ui/chat/approvals/deck.go), [body.go](internal/ui/chat/sidebar/body.go), [header_ui.go](internal/ui/creation/header_ui.go)

1. **Optical crystal rims and engraved lines (`applyHD2DCrystalRim`, `drawHD2DPixelLattice`)**: interactive pills, the composer bay, the slash-command popover, and onboarding cards carry fine, sharp optical highlight ridges along their top edges. When the composer is focused or hovered during a drag, corner pixel brackets and two-tone soft corner glows light up (with zero timers while focused at rest).
2. **Checkerboard pixel-dither progress bars (`renderHD2DDitherProgressBar`)**: the context usage popover, update downloads, and Creation Mode build and transfer bars share a `2×2` Bayer pixel-dither fill, a `2px` bright leading edge, and a soft optical leading bloom (stronger at high load, `≥ 75%`).
3. **Peak arcade feedback (`drawHD2DShockwaveBurst`, `hd2dMicroShakeOffset`, `renderHD2DStaggeredText`)**: reasoning effort slider overload at the top stop ([effort_slider.go](internal/ui/chat/effort_slider.go)), starship-jump charge on long press ([pill_warp.go](internal/ui/kit/pill_warp.go)), send-click rising pulse sparks and button rebound, approval-card acceptance ([deck.go](internal/ui/chat/approvals/deck.go)) with a top-edge light sweep and micro-shake, Creation Mode `Build` and `Apply` click shockwaves, and model or effort changes flipping letter by letter all follow the theme palette through `pixelAccents(dark, p)`. With `Animation Style: Off` or the system Reduce Motion setting, they fall back to static pixels with zero timers.

---

## 4. Pure Color Theme System and Three-Color Linkage

Related implementation: [themes_palette.go](internal/ui/settings/themes_palette.go), [themes_catalog.go](internal/ui/settings/themes_catalog.go), [tokens.go](internal/ui/kit/tokens.go)

- **Pure color naming**: built-in and custom themes express color atmosphere only. Theme names must not contain visual-framework words such as `"Pixel"` or `"Galactic"`.
  - **Default light `Starlight Mist` (`starlight-mist`)**: canvas `#f6f7fb`, sidebar `#eef0f7`, floating surface white `#ffffff`, body `#171926`, primary coral red `#cc5f43`, and default pixel accents `#7c4dff` (violet) and `#2589bd` (gemstone teal).
  - **Default dark `Obsidian Dusk` (`obsidian-dusk`)**: canvas `#10131e`, sidebar `#161a28`, floating surface `#1c2030`, body `#eef0f8`, primary coral orange `#e07a5f`, and default pixel accents `#a78bfa` and `#67e8f9`.
  - **Multi-theme extension and legacy compatibility**: the built-in light and dark palettes include `Warm Clay`, `Paper Harbor`, `Peach Ledger`, `Ink Harbor`, and `Copper Dusk`, and Ghostty and iTerm themes can be imported. `normalizeThemeID` maps legacy `galactic-pixel-light` and `galactic-pixel-dark` configurations to the new default IDs.
- **Dynamic three-color pixel accents (`pixelAccents(dark, p)`)**:
  - Every app pixel sprite, star map, flow field, preview backdrop, and composer focus stroke obtains `(p.Accent, p.PixelSecondary, p.PixelTertiary)` through `pixelAccents(dark, p)`. Rendering code never hardcodes fixed violet or cyan values.
  - When switching to a non-default theme, `themePalette` derives `PixelSecondary` and `PixelTertiary` by blending that theme's own ANSI palette (ANSI 5 and 6 in light mode, ANSI 13 and 14 in dark mode, falling back to `p.Info` when absent) with `p.Accent`, so the full pixel system remains harmonious with the current palette.

---

## 5. Three-Tier Graphics Responsibilities and Highlight Pills

Related implementation: [kubai_icons.go](internal/ui/kit/kubai_icons.go), [icons.go](internal/ui/kit/icons.go), [pill.go](internal/ui/kit/pill.go)

- **Strict three-tier icon responsibilities**:
  1. **Kubai multilayer color icons** (`resources/kubai/*@3x.png`): reserved for entry icons such as Settings sidebar categories. They must be drawn in native color with `ui.Image` and never overridden by a monochrome `ui.Icon`, so their frames, shadows, and highlight layers survive.
  2. **SF Symbols and monochrome vector icons** (`icons.go`, `resources/ui/icons/*.svg`): used in high-frequency spots such as toolbars, panel headers, and list row buttons, and inherit the surrounding text color and opacity. All functional icons use `iconRef.standardView` at the natural optical size of `uiIconSize` (16 DIP), matching the visual size of the three reference icons at the bottom of the sidebar for appearance, creation, and settings. Only glyphs etched into fixed plates, such as the tab terminal badge panel, scale with the plate.
  3. **Cosmic pixel sprites** (`pixel_sprites.go`): used for brand marks, running-state breathing and rotation, completion sparkles, and empty-state accents.
- **Optical highlight pills (Pill UI, `internal/ui/kit/pill.go`)**:
  - Used for global status notices, update progress, and floating feedback. Minimum height is `40pt` (collapsed radius `20pt`, expanded radius `16pt`). Container size uses a physical spring (`Stiffness: 480, Damping: 40`), and progress and count digits use a rolling numeric spring (`Stiffness: 900, Damping: 54`).

### 5.1 Who Does Something: One Row for Every Agent

Related implementation: [who.go](internal/ui/kit/who.go), [who_card.go](internal/ui/kit/who_card.go), [workflows/who.go](internal/ui/workflows/who.go), [session_proposal_who.go](internal/ui/chat/session_proposal_who.go)

Wherever the user says which agent does something, it is the row the message box shows for a hive: a picture, the name in bold, a tag for a role, and a quiet second line (`kit.WhoLine`). That is a Workflow's step, a scheduled task, a Bot, and a suggested session.

- **A press on the row opens its card** (`kit.WhoCard`): the agent, its model, how hard it thinks, and the computer. There is no other form for it anywhere.
- **The second line** has the model and how hard it thinks. A computer stands in it only when it is another one than the work is on already, and then it comes first.
- **Several agents** stand side by side where there is room and as lines of the full width in a narrow panel. `×` takes one out, `+` adds one (`kit.WhoAdd`), and one of them leads.
- **Plain text stays** where the choice belongs to the message being written: the model and the computer under the message box.

### 5.2 Characters: Who Has One

Related implementation: [bot_face.go](internal/ui/kit/bot_face.go), [hive_look.go](internal/ui/kit/hive_look.go), [helper_face.go](internal/ui/kit/helper_face.go)

- **An agent with a name, or one of several, is a character**: a Bot, a member of a hive, one of the agents of a Workflow's step, and a chat's helpers. **An agent by itself is the logo of its engine**: a normal chat, a scheduled task, a suggested session. Computers, projects and tasks are never characters.
- **The same one everywhere.** A character is picked from an ID that is the same on every device, so a helper looks alike in the chat, in the list of helpers and on its own page. A helper is never red: red says that something failed.
- **It shows how the agent stands**: dots over its head while it works, an exclamation mark while it waits for the user. It moves only then. That something failed is a red word beside it.
- **Size**: 16 in a line of a chat, 18 in lists and headers, and on a tile of its color from 26.

---

## 6. Motion Rhythm, Bilingual Constraints, and Performance Red Lines

Related implementation: [tokens.go](internal/ui/kit/tokens.go), [settings_chrome.go](internal/ui/kit/settings_chrome.go), [motion.go](internal/ui/kit/motion.go)

- **Four global animation styles**:
  - **`Snappy` (fast, default)**: uses the crisp ease-out curve `pixelEaseOut = cubic-bezier(0.23, 1, 0.32, 1)`. Sidebar and onboarding steps run `220ms`, popovers and bubbles `170–180ms`, and switch thumb travel `140ms` (`60ms` ease-out press scale, `250ms` damped spring release). Peak interactions use restrained HD-2D optical glow and pixel sparks.
  - **`Natural`**: uses lightly bouncy physical springs (for example, sidebar `Duration: 220ms, Bounce: 0.15`) and a slightly slower overall cadence.
  - **`Overdrive`**: increases spring rebound (sidebar `190ms, Bounce: 0.20`) and enables send micro-shake and higher-energy optical pixel shockwaves.
  - **`Off` and system Reduce Motion**: every transition jumps immediately to its end value. The pixel orbit loader becomes a static five-point pixel cross constellation with no timers. Flow fields, star maps, and blooms render frozen and run zero background timers.
- **Every movement says where something comes from or where it goes**. Four rules hold for the Mac and the phone alike, and [motion_rules_test.go](motion_rules_test.go) plays the app frame by frame to see that they do:
  1. **What comes leaves the way it came.** A pane comes in from its edge of the window and goes back there ([pane_glide.go](internal/ui/workspace/pane_glide.go)); a pane that fills the window sends its neighbours to their edges, and lets them back in. A sheet rises by its own height and goes down by it (`kit.SheetComesUp`), and the page behind it goes back and comes forward with it. A page of the phone comes in from the right and leaves there, by its button as by a swipe (`kit.PageOver`, `BackSwipe`). A menu grows out of its control and fades back in `130ms` (`ApplyAttachedPopoverMotion`). A message comes up out of the message box ([timeline_carry.go](internal/ui/chat/timeline_carry.go)), as what is said in a hive does.
  2. **What stays on the screen does not move, or moves in one piece to its new place.** The shade behind a dialog is a layer of its own that fades in place (`kit.DialogBase`). Panes around one that opens go to their new sizes together with it. A pane that is not in use dims softly (`kit.PaneDim`). A card shown by the pointer stays away once the row was pressed.
  3. **A page keeps its look while it moves.** What is known already shows in the first frame, what is not waits until the page has arrived. No title, tab or list changes on the way.
  4. **The same kind of thing always moves the same way**, by the shared code named above. A view does not bring a movement of its own for a sheet, a menu, a dialog or a page.

  Nothing takes longer than half a second, and no single frame does most of the way. Places that take turns in one spot (tabs, a list and its board, one chat and the next) switch at once, because nothing went anywhere.
- **Opening and closing a list**: a list of any length moves through the part of it that fits in the view (`clipDisclosure`), so thousands of steps open and close exactly as ten do. Moved through its whole height, a long list is there at once when it opens, and stands still when it closes until it is suddenly gone.
- **Continuous versus discrete responsibilities**: window splits, pill morphs, and switch thumbs keep high-frame-rate continuous interpolation. What glides without end (the shimmer of a working label, letters coming in, the light on a running step) moves 60 times a second, never fewer (`kit.MotionFrameRate`), and costs no more than it did at 30: make each frame cheaper by painting without building the window, and hand what repeats to macOS to play by itself (`Painter.AnimationLoop`, `Painter.AnimationSweep`), so that Kong draws nothing for it at all. A terminal that prints with nobody working in it moves by whole lines and stays at 30. Pixel sprites stay on discrete grid steps and never produce subpixel blurred trails.
- **Streaming text reveal effects (`streamreveal`)**: incoming Markdown replies buffer through a lag-adaptive token clock and support five animated reveal styles (`Soft edge` default theme-tinted gradient sweep, `Blur in` blur-to-crisp settle, `Decode` width-matched deterministic glyph decode, `Pixel trail` coarse-to-half block quantization with shedding pixel bits, and `Rise` upward phrase float) plus explicit `Off`, with `Auto` (`Rise` by phrase, others by letter), `Letter`, `Word`, and `Phrase` chunking configured under Appearance → Advanced. Static history renders immediately at once, `Animation Style: Off` and system Reduce Motion bypass reveal animations with zero timers, and active streams drop to zero frame requests once settled. A reply that comes in must not build the window for each of its steps: the text is laid out a moment ahead of what shows, and the letters of `Soft edge`, `Blur in` and `Decode` are painted over it 60 times a second ([tail.go](internal/streamreveal/tail.go)), so the window builds only when text arrives.
- **Unified loading feedback for slow RPCs**: user-triggered actions that clearly need waiting (creating a branch, reverting, starting a review, compacting context, syncing history, and so on) register in the in-flight records in `agent_pending_ops.go`. The trigger site swaps in `renderPixelOrbitSpinner` in place and rejects repeated clicks. Confirmation popovers stay open with progress during the operation and dismiss automatically when it finishes. Slow in-session operations (branch, revert, review, compact) also float a non-interactive progress pill above the composer, anchored to the action's origin and reading path, so progress stays visible after the trigger scrolls away. When it appears together with the "Back to latest" button, they stack vertically. If a popover or floating surface already shows progress, the pill does not duplicate it. On failure the same pill switches in place to an error summary for 8 seconds, while the full error still goes to the error banner at the end of the conversation. Revert confirmation and review popovers stay open and show the reason in place on failure. Records expire automatically when the RPC times out, and with `Animation Style: Off` the indicator is a static pixel cross with no persistent timers.
- **Placement of session state**: state that blocks the next send (missing Codex, sign-in required, daemon error, disconnected) stays fixed above the composer and does not scroll with the conversation. So does the reason a message or a new chat did not go out: the text is back in the composer, and the reason stays beside it for every agent until the next send, until the person closes it, or until the device it is about can open the project's files. If the chat is not on screen, a toast says it too. Warnings and model-reroute notices for the latest turn follow the end of the conversation so long threads cannot scroll them away. Notices that belong to conversation content, such as history truncation, stay in their original timeline position.
- **Results next to actions**: errors and confirmations appear in the control, card, or popover that triggered them, never at the other end of the page. Settings errors float below the page header and can be dismissed without shifting the page being edited. Server operation errors appear inside the relevant card. Background sidebar actions such as rename, archive, delete, and sync, plus tray actions, deliver results to the current window's pill surface through `queueToast`. When a blocking question exists, a prompt with a "View question" jump stays fixed above the composer. Terminal font-size previews stay below the header while scrolling. No notice should move the control the user just clicked.
- **Notices over content that is on screen**: a video, page, document, or list that already shows keeps its size and place while something is said about it. A wait that stops it (buffering, reconnecting, switching branches) lies over its middle with `kit.RenderWaitingOver`; a problem that leaves it usable floats at its bottom with its action and a dismiss button, `kit.ProblemOver`; something just done that can be taken back says so there for a while with Undo, `kit.UndoOver`. A spinner in a button takes the place of the label (`kit.SpinnerOverLabel`) unless the label itself changes. Messages that last over text and lists the user keeps reading, such as an ended terminal or a failed refresh, keep a row of their own so that they hide nothing.
- **Resource and interaction red lines**:
  - **Zero idle cost**: with no running animation or a hidden window, timers and background redraws drop to zero. Compare visible state before every redraw.
  - **Streaming auto-follow scrolling (`TrackScroll`)**: pin to the bottom only when the scroll view is at the bottom and the user is not actively scrolling with the wheel or trackpad. Never force-write the scroll offset every frame and interrupt momentum.
  - **Equal-length English and Chinese compatibility**: support live switching between the system default, `en`, and `zh-Hans`. Interactive controls bind stable untranslated `c.Key(...)` identifiers, and minimum control widths must fit both languages (for example, the four-step `Animation style` segmented control uses `.MinWidth(340)`, onboarding uses `.MinWidth(336)`, onboarding cards use `.MaxWidth(520)`, and segments use `padX = 5.5`).
