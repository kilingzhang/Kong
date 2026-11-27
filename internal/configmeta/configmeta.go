package configmeta

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"
)

// Settings metadata is the primary record for what a preference
// controls, what it depends on, how it applies, and how risky it is to change.
// It is intentionally lazy: callers receive a compact category index by default
// and query full metadata for one key or search term on demand.

const (
	TypeBool       = "bool"
	TypeNumber     = "number"
	TypeString     = "string"
	TypeEnum       = "enum"
	TypeStringList = "string_list"
	TypeMap        = "map"
	TypeObject     = "object"

	ApplyLive       = "live"
	ApplyNextWindow = "next_window"
	ApplyRestart    = "restart"

	RiskSafe        = "safe"
	RiskSensitive   = "sensitive"
	RiskDestructive = "destructive"
	RiskInternal    = "internal"

	ScopeGlobal  = "global"
	ScopeProject = "project"
	ScopeSession = "session"
)

// SettingMeta describes one persisted preference field.
type SettingMeta struct {
	Key           string   `json:"key"`
	Category      string   `json:"category"`
	Title         string   `json:"title"`
	Summary       string   `json:"summary"`
	Type          string   `json:"type"`
	Default       string   `json:"default,omitempty"`
	Min           *float64 `json:"min,omitempty"`
	Max           *float64 `json:"max,omitempty"`
	Options       []string `json:"options,omitempty"`
	Affects       []string `json:"affects,omitempty"`
	DependsOn     []string `json:"dependsOn,omitempty"`
	ConflictsWith []string `json:"conflictsWith,omitempty"`
	Scope         string   `json:"scope,omitempty"`
	Apply         string   `json:"apply"`
	Risk          string   `json:"risk"`
	Reversible    bool     `json:"reversible"`
	Keywords      []string `json:"keywords,omitempty"`

	// Explicit marks a hand-written description. Fallback entries still carry
	// complete structural metadata but should be enriched over time.
	Explicit bool `json:"-"`
}

var categoryOrder = []string{
	"devices", "interface", "themes", "terminal", "shortcuts",
	"integrations", "notifications", "archive", "creation", "labs",
	"logs", "advanced",
}

var categoryTitles = map[string]string{
	"devices":       "Devices & Network",
	"interface":     "Interface",
	"themes":        "Themes",
	"terminal":      "Terminal",
	"shortcuts":     "Shortcuts",
	"integrations":  "Integrations",
	"notifications": "Notifications",
	"archive":       "Archive",
	"creation":      "Creation",
	"labs":          "Labs",
	"logs":          "Logs & Diagnostics",
	"advanced":      "Advanced",
}

// CategoryForKey maps persisted preference groups onto the settings
// pages users actually see. Updates and per-project composer memory live under
// Advanced, diagnostics lives under Logs, and experiments live under Labs.
func CategoryForKey(key string) string {
	switch {
	case key == "developer.promptSuggestions", key == "developer.minimalStream", key == "developer.layoutGuides", key == "developer.metalHUD", key == "developer.metalHUDLayout", key == "developer.metalHUDScale":
		return "labs"
	case strings.HasPrefix(key, "developer."):
		return "logs"
	case strings.HasPrefix(key, "updates."), strings.HasPrefix(key, "composer."):
		return "advanced"
	case strings.HasPrefix(key, "remote."), strings.HasPrefix(key, "server."), strings.HasPrefix(key, "network."):
		return "devices"
	default:
		return strings.SplitN(key, ".", 2)[0]
	}
}

func floatPtr(v float64) *float64 { return &v }

// BuildExplicit returns hand-written metadata for user-facing and
// operational fields. Every field not listed here still receives a complete
// fallback entry from LeafPaths.
type explicitMetaBuilder struct {
	out []SettingMeta
}

func (b *explicitMetaBuilder) add(key, title, summary, typ, apply, risk string, mutate ...func(*SettingMeta)) {
	m := SettingMeta{
		Key:        key,
		Category:   CategoryForKey(key),
		Title:      title,
		Summary:    summary,
		Type:       typ,
		Apply:      apply,
		Risk:       risk,
		Reversible: true,
		Scope:      ScopeGlobal,
		Explicit:   true,
	}
	for _, fn := range mutate {
		fn(&m)
	}
	b.out = append(b.out, m)
}

func BuildExplicit() []SettingMeta {
	var b explicitMetaBuilder
	b.appendServerAndAppearanceMeta()
	b.appendGeometryTabsAndThemesMeta()
	b.appendTerminalAndShortcutMeta()
	b.appendIntegrationsNotificationsAndTailMeta()
	return b.out
}

func (b *explicitMetaBuilder) appendServerAndAppearanceMeta() {
	// Server
	b.add("server.client_label", "Server client label", "Name Kong reports to the local server and remote controller.", TypeString, ApplyRestart, RiskSensitive)
	b.add("server.remote_control", "Remote control", "Allow the server to accept remote sessions from authorized devices.", TypeBool, ApplyRestart, RiskSensitive)
	b.add("network.relaySource", "Relay source", "Choose whether this device uses no relay or a self-hosted Kong relay saved on this device.", TypeEnum, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Options = []string{"off", "custom"}
		m.Keywords = []string{"relay", "custom", "中继", "自定义"}
	})
	b.add("network.relayURL", "Custom relay address", "The self-hosted Kong relay address stored for this device.", TypeString, ApplyLive, RiskSensitive, func(m *SettingMeta) {
		m.Keywords = []string{"relay", "custom", "中继", "自定义"}
	})

	// Interface: appearance
	b.add("interface.language", "Language", "Interface language and live catalog switching.", TypeEnum, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Options = []string{"", "en", "zh-Hans"}
		m.Keywords = []string{"language", "locale", "语言", "翻译"}
		m.Affects = []string{"all UI surfaces"}
	})
	b.add("interface.scheme", "Color scheme", "Follow the system, or force light or dark appearance.", TypeEnum, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Options = []string{"auto", "light", "dark"}
		m.Keywords = []string{"scheme", "light", "dark", "appearance", "配色", "深色", "浅色"}
		m.Affects = []string{"all windows", "theme selection"}
	})
	b.add("interface.material", "Material", "Classic surfaces or native glass materials.", TypeEnum, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Options = []string{"glass", "classic"}
		m.Keywords = []string{"material", "glass", "classic", "材质", "玻璃"}
		m.Affects = []string{"window backgrounds", "pane surfaces"}
	})
	b.add("interface.tint", "Tint", "Tint glass surfaces with the active accent color.", TypeBool, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Keywords = []string{"tint", "accent", "色调"}
	})
	b.add("interface.glassPanes", "Glass panes", "Draw pane backgrounds with glass material.", TypeBool, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.DependsOn = []string{"interface.material"}
		m.Keywords = []string{"glass", "panes", "玻璃分栏"}
	})
	b.add("interface.density", "Density", "Comfortable or compact pane spacing.", TypeEnum, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Options = []string{"comfortable", "compact"}
		m.Keywords = []string{"density", "compact", "spacing", "密度", "紧凑"}
	})
	b.add("interface.motion", "Animation style", "Off, Snappy, Natural, or Overdrive motion.", TypeEnum, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Options = []string{"off", "snappy", "natural", "overdrive"}
		m.Keywords = []string{"motion", "animation", "reduce motion", "动效", "动画"}
		m.Affects = []string{"all transitions", "panel animations"}
	})
	b.add("interface.layout", "Toolbar layout", "Place the toolbar above, left, or right of the content.", TypeEnum, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Options = []string{"above", "left", "right"}
		m.Keywords = []string{"layout", "toolbar", "布局", "工具栏"}
	})
	b.add("interface.toolbarBehavior", "Toolbar visibility", "Always show the toolbar, show it on hover, or hide it.", TypeEnum, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Options = []string{"Always show", "Show on hover", "Hidden"}
		m.Keywords = []string{"toolbar", "hover", "hidden", "工具栏", "悬停"}
	})
	b.add("interface.headerBehavior", "Pane header visibility", "Always show pane headers, show them on hover, or hide them.", TypeEnum, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Options = []string{"Always show", "Show on hover", "Hidden"}
		m.Keywords = []string{"header", "pane", "悬停", "标题"}
	})
}

func (b *explicitMetaBuilder) appendGeometryTabsAndThemesMeta() {
	// Interface: typography and geometry
	b.add("interface.fontFamily", "Text font", "Font family used for conversation and interface text.", TypeString, ApplyLive, RiskSafe)
	b.add("interface.monoFontFamily", "Monospace font", "Font family used for code, logs, and terminal text.", TypeString, ApplyLive, RiskSafe)
	b.add("interface.fontSize", "Text size", "Base size for conversation and interface text.", TypeNumber, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(12)
		m.Max = floatPtr(20)
		m.Keywords = []string{"font size", "text size", "字号", "字体大小"}
	})
	b.add("interface.lineHeight", "Line height", "Spacing between lines of prose.", TypeNumber, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(1.2)
		m.Max = floatPtr(2.0)
		m.Keywords = []string{"line height", "leading", "行高"}
	})
	b.add("interface.uiScale", "Interface scale", "Scale the whole interface from 80% to 150%.", TypeNumber, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(80)
		m.Max = floatPtr(150)
		m.Keywords = []string{"scale", "zoom", "缩放", "比例"}
		m.Affects = []string{"all windows", "layout geometry"}
	})
	b.add("interface.contentMaxWidth", "Content width", "Maximum width of the conversation column.", TypeNumber, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(640)
		m.Max = floatPtr(1400)
		m.Keywords = []string{"width", "content", "宽度"}
	})
	b.add("interface.sidebarText", "Sidebar text size", "Font size used in the session sidebar.", TypeNumber, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(13)
		m.Max = floatPtr(20)
	})
	b.add("interface.sidebarWidth", "Sidebar width", "Current sidebar width in points.", TypeNumber, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(220)
		m.Max = floatPtr(380)
	})
	b.add("interface.preserveWidth", "Preserve sidebar width", "Keep the sidebar width when switching layouts or windows.", TypeBool, ApplyLive, RiskSafe)
	b.add("interface.gesture", "Sidebar gesture", "Swipe, scroll, or disable the sidebar gesture.", TypeEnum, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Options = []string{"Swipe", "Scroll", "Off"}
		m.Keywords = []string{"gesture", "swipe", "scroll", "手势", "滑动"}
	})
	b.add("interface.trackpad", "Trackpad gestures", "Enable trackpad navigation gestures.", TypeBool, ApplyLive, RiskSafe)
	b.add("interface.iconLocation", "Icon location", "Show the app icon in the Dock, menu bar, or both.", TypeEnum, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Options = []string{"Dock and menu bar", "Dock only", "Menu bar only"}
		m.Keywords = []string{"dock", "menu bar", "图标位置"}
	})
	b.add("interface.showOnLaunch", "Show on launch", "Open the main window when Kong starts.", TypeBool, ApplyLive, RiskSafe)

	// Interface: tabs and panes
	b.add("interface.tabIcons", "Tab icons", "Tab icon visibility level.", TypeNumber, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(0)
		m.Max = floatPtr(3)
	})
	b.add("interface.tabColor", "Tab color", "When to color tabs by project or state.", TypeEnum, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Options = []string{"Never", "Active", "Always"}
	})
	b.add("interface.shellTheme", "Shell theme", "Follow the active theme or use a fixed shell color.", TypeString, ApplyLive, RiskSafe)
	b.add("interface.paddingX", "Horizontal padding", "Horizontal padding around pane content.", TypeNumber, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(0)
		m.Max = floatPtr(80)
	})
	b.add("interface.paddingY", "Vertical padding", "Vertical padding around pane content.", TypeNumber, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(0)
		m.Max = floatPtr(80)
	})
	b.add("interface.fillProgram", "Fill program", "How the shell fills unused space.", TypeString, ApplyLive, RiskSafe)
	b.add("interface.includeHeader", "Include header", "Include the header when rendering the shell surface.", TypeBool, ApplyLive, RiskSafe)
	b.add("interface.highlightActive", "Highlight active pane", "Emphasize the focused pane.", TypeBool, ApplyLive, RiskSafe)
	b.add("interface.fadeInactive", "Fade inactive panes", "Dim panes that are not focused.", TypeString, ApplyLive, RiskSafe)
	b.add("interface.autoBalance", "Auto balance", "Balance split panes automatically.", TypeBool, ApplyLive, RiskSafe)
	b.add("interface.goldenSplits", "Golden splits", "Use golden-ratio split sizes.", TypeBool, ApplyLive, RiskSafe)
	b.add("interface.focusMouse", "Focus follows mouse", "Focus panes when the pointer enters them.", TypeBool, ApplyLive, RiskSafe)
	b.add("interface.favoriteModels", "Favorite models", "Models pinned in the composer model picker.", TypeStringList, ApplyLive, RiskSafe)
	b.add("interface.fastMode", "Fast mode", "Prefer faster responses when supported.", TypeBool, ApplyLive, RiskSafe)
	b.add("interface.onboardingCompleted", "Onboarding completed", "Internal flag recording whether the welcome guide finished.", TypeBool, ApplyLive, RiskInternal)
	b.add("interface.screensaverIdle", "ScreenSaver idle", "Start the ScreenSaver after this much idle time.", TypeEnum, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Options = []string{"Off", "5m", "10m", "15m", "30m"}
	})
	b.add("interface.screensaverShowHUD", "ScreenSaver HUD", "Show the status HUD while the ScreenSaver runs.", TypeBool, ApplyLive, RiskSafe)

	// Themes
	b.add("themes.lightExtended", "Extended light palette", "Use the extended color palette in light mode.", TypeBool, ApplyLive, RiskSafe)
	b.add("themes.darkExtended", "Extended dark palette", "Use the extended color palette in dark mode.", TypeBool, ApplyLive, RiskSafe)
	b.add("themes.lightID", "Light theme", "Selected theme for light appearance.", TypeString, ApplyLive, RiskSafe)
	b.add("themes.darkID", "Dark theme", "Selected theme for dark appearance.", TypeString, ApplyLive, RiskSafe)
	b.add("themes.custom", "Custom themes", "User-created and imported theme documents.", TypeStringList, ApplyLive, RiskSafe)
}

func (b *explicitMetaBuilder) appendTerminalAndShortcutMeta() {
	// Terminal
	b.add("terminal.shellMode", "Shell mode", "Use the system shell, zsh, bash, or a custom shell.", TypeEnum, ApplyLive, RiskSensitive, func(m *SettingMeta) {
		m.Options = []string{"system", "zsh", "bash", "custom"}
	})
	b.add("terminal.customShell", "Custom shell", "Executable and arguments used when shell mode is custom.", TypeString, ApplyLive, RiskSensitive)
	b.add("terminal.exitBehavior", "Exit behavior", "Keep the pane, close on clean exit, or close always.", TypeEnum, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Options = []string{"keep", "close-clean", "close-always"}
	})
	b.add("terminal.fontSize", "Terminal font size", "Terminal text size in points.", TypeNumber, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(9)
		m.Max = floatPtr(32)
	})
	b.add("terminal.lineHeight", "Terminal line height", "Spacing between terminal lines.", TypeNumber, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(0.9)
		m.Max = floatPtr(2.0)
	})
	b.add("terminal.cursorStyle", "Cursor style", "Block, bar, or underline terminal cursor.", TypeEnum, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Options = []string{"block", "bar", "underline"}
	})
	b.add("terminal.cursorBlink", "Cursor blink", "Blink the terminal cursor.", TypeBool, ApplyLive, RiskSafe)
	b.add("terminal.optionAsAlt", "Option as Alt", "Send Option as Alt/Meta in the terminal.", TypeBool, ApplyLive, RiskSafe)
	b.add("terminal.copyOnSelect", "Copy on select", "Copy terminal selections automatically.", TypeBool, ApplyLive, RiskSafe)
	b.add("terminal.rightClick", "Right click", "Show a menu, copy or paste, or paste on right click.", TypeEnum, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Options = []string{"menu", "copy-or-paste", "paste"}
	})
	b.add("terminal.scrollbackMB", "Scrollback", "Terminal scrollback buffer in megabytes.", TypeNumber, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(1)
		m.Max = floatPtr(256)
	})
	b.add("terminal.scrollSpeed", "Scroll speed", "Terminal scroll speed multiplier.", TypeNumber, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(0.25)
		m.Max = floatPtr(4.0)
	})
	b.add("terminal.minContrast", "Minimum contrast", "Minimum contrast ratio for terminal text.", TypeNumber, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(1)
		m.Max = floatPtr(21)
	})

	// Shortcuts
	b.add("shortcuts.recorded", "Recorded shortcuts", "User-recorded key bindings keyed by action ID.", TypeMap, ApplyLive, RiskSafe)
	b.add("shortcuts.order", "Shortcut order", "Display order for shortcut actions.", TypeStringList, ApplyLive, RiskSafe)
	b.add("shortcuts.fileBindings", "File bindings", "Shortcut bindings imported from external configuration.", TypeStringList, ApplyLive, RiskSensitive)
}

func (b *explicitMetaBuilder) appendIntegrationsNotificationsAndTailMeta() {
	// Integrations
	b.add("integrations.autoUpdateEngines", "Auto-update engines", "Allow Kong to update installed coding-agent binaries.", TypeBool, ApplyLive, RiskSensitive)
	b.add("integrations.runtimeUpdatePolicy", "CLI runtime updates", "Automatically check, auto-update when idle, or manually check installed CLI runtimes.", TypeEnum, ApplyLive, RiskSensitive, func(m *SettingMeta) {
		m.Options = []string{"check", "auto", "manual"}
		m.Default = "check"
	})
	b.add("integrations.runtimeCheckIntervalHours", "CLI check interval", "Hours between automatic CLI runtime update checks (1–24).", TypeNumber, ApplyLive, RiskSensitive, func(m *SettingMeta) {
		m.Min = floatPtr(1)
		m.Max = floatPtr(24)
		m.Default = "1"
		m.Keywords = []string{"interval", "frequency", "hours", "cli", "codex", "antigravity", "agy", "间隔", "频率", "小时"}
	})
	b.add("integrations.codexMode", "Codex mode", "Use an auto-detected, managed, or custom Codex binary.", TypeEnum, ApplyRestart, RiskSensitive, func(m *SettingMeta) {
		m.Options = []string{"auto", "managed", "custom"}
	})
	b.add("integrations.codexBinaryPath", "Codex binary path", "Custom path to the Codex executable.", TypeString, ApplyRestart, RiskSensitive)
	b.add("integrations.codexChannel", "Codex channel", "Stable or beta Codex releases.", TypeEnum, ApplyRestart, RiskSensitive, func(m *SettingMeta) {
		m.Options = []string{"stable", "beta"}
	})
	b.add("integrations.antigravityMode", "Antigravity mode", "Use an auto-detected, managed, or custom Antigravity CLI binary.", TypeEnum, ApplyLive, RiskSensitive, func(m *SettingMeta) {
		m.Options = []string{"auto", "managed", "custom"}
	})
	b.add("integrations.antigravityBinaryPath", "Antigravity binary path", "Custom path to the Antigravity CLI (agy) executable.", TypeString, ApplyLive, RiskSensitive)
	b.add("integrations.antigravityChannel", "Antigravity channel", "Stable or beta Antigravity CLI releases.", TypeEnum, ApplyLive, RiskSensitive, func(m *SettingMeta) {
		m.Options = []string{"stable", "beta"}
	})
	b.add("integrations.claudeBinaryPath", "Claude Code binary path", "Custom path to the Claude Code (claude) executable.", TypeString, ApplyLive, RiskSensitive)
	b.add("integrations.cursorBinaryPath", "Cursor CLI binary path", "Custom path to the Cursor CLI (cursor-agent) executable.", TypeString, ApplyLive, RiskSensitive)
	b.add("integrations.openCodeBinaryPath", "OpenCode binary path", "Custom path to the OpenCode (opencode) executable.", TypeString, ApplyLive, RiskSensitive)
	b.add("integrations.grokBinaryPath", "Grok CLI binary path", "Custom path to the Grok CLI (grok) executable.", TypeString, ApplyLive, RiskSensitive)
	b.add("integrations.piBinaryPath", "Pi binary path", "Custom path to the Pi (pi) executable.", TypeString, ApplyLive, RiskSensitive)
	b.add("integrations.kimiBinaryPath", "Kimi CLI binary path", "Custom path to the Kimi CLI (kimi) executable.", TypeString, ApplyLive, RiskSensitive)

	// Notifications
	b.add("notifications.position", "Notification position", "Where activity notifications appear on screen.", TypeNumber, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(0)
		m.Max = floatPtr(5)
	})
	b.add("notifications.tabs", "In-app notifications", "Show activity cards inside the app.", TypeBool, ApplyLive, RiskSafe)
	b.add("notifications.system", "System notifications", "Deliver notifications through macOS.", TypeBool, ApplyLive, RiskSafe)
	b.add("notifications.dock", "Dock badge", "Show an unread badge on the Dock icon.", TypeBool, ApplyLive, RiskSafe)
	b.add("notifications.sounds", "Notification sounds", "Play sounds for activity notifications.", TypeBool, ApplyLive, RiskSafe)
	b.add("notifications.terminal", "Terminal notifications", "Notify for terminal bells and notices using the Done status.", TypeBool, ApplyLive, RiskSafe)
	b.add("notifications.tailscaleSignIn", "Tailscale sign-in notifications", "Notify when Tailscale needs interactive sign-in.", TypeBool, ApplyLive, RiskSafe)
	b.add("notifications.tailscaleApproval", "Tailscale device approval notifications", "Notify when the Tailnet requires administrator device approval.", TypeBool, ApplyLive, RiskSafe)
	b.add("notifications.tailscaleFailures", "Tailscale failure notifications", "Notify when Tailscale networking encounters an error.", TypeBool, ApplyLive, RiskSafe)
	b.add("notifications.volume", "Notification volume", "Volume for notification sounds.", TypeNumber, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(0)
		m.Max = floatPtr(1)
	})

	// Updates
	b.add("updates.automation", "Update automation", "Automatically check, notify, or only check manually.", TypeEnum, ApplyLive, RiskSensitive, func(m *SettingMeta) {
		m.Options = []string{"auto", "check", "manual"}
	})
	b.add("updates.intervalHours", "Update check interval", "Hours between automatic update checks. Kong checks once after every launch.", TypeNumber, ApplyLive, RiskSensitive, func(m *SettingMeta) {
		m.Min = floatPtr(1)
		m.Max = floatPtr(24)
		m.Default = "4"
		m.Keywords = []string{"interval", "frequency", "hours", "间隔", "频率", "小时"}
	})
	b.add("updates.channel", "Update channel", "Stable or beta release channel.", TypeEnum, ApplyLive, RiskSensitive, func(m *SettingMeta) {
		m.Options = []string{"stable", "beta"}
	})
	b.add("updates.skippedVersion", "Skipped version", "Internal record of the release the user skipped.", TypeString, ApplyLive, RiskInternal)
	b.add("updates.lastCheckedAt", "Last checked", "Internal timestamp of the last update check.", TypeString, ApplyLive, RiskInternal)

	// Composer
	b.add("composer.projects", "Composer project memory", "Last model, effort, and access mode per project.", TypeMap, ApplyLive, RiskInternal)

	// Diagnostics and creation
	b.add("developer.enabled", "Diagnostic logging", "Record local client, rendering, and server diagnostics.", TypeBool, ApplyLive, RiskSensitive, func(m *SettingMeta) {
		m.Keywords = []string{"logs", "diagnostics", "debug", "日志", "诊断"}
	})
	b.add("developer.promptSuggestions", "Prompt suggestions", "Predict the next composer message after a turn completes.", TypeBool, ApplyLive, RiskSafe)
	b.add("developer.metalHUD", "Metal performance HUD", "Show real-time Metal FPS, GPU time, CPU frame time, and frame drops over the main window.", TypeBool, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Keywords = []string{"fps", "frame rate", "metal", "hud", "gpu", "帧率", "掉帧", "性能浮层", "卡顿"}
	})
	b.add("developer.metalHUDLayout", "Metal HUD content", "Choose the FPS-only overlay or the full performance HUD.", TypeEnum, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Options = []string{"standard", "fps"}
		m.Keywords = []string{"fps", "compact", "minimal", "layout", "hud", "帧率", "精简", "完整"}
	})
	b.add("developer.metalHUDScale", "Metal HUD size", "Set the HUD width from 10% to 100% of the main window.", TypeNumber, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Keywords = []string{"fps", "hud", "size", "scale", "resize", "浮层", "尺寸", "大小", "缩放"}
	})

	// Archive
	b.add("archive.autoArchiveSettledAfter", "Auto-archive settled threads", "Automatically archive settled threads after they remain settled for this period.", TypeEnum, ApplyLive, RiskSafe, func(m *SettingMeta) {
		m.Options = []string{"3d", "7d", "30d", "off"}
		m.Default = "3d"
		m.Keywords = []string{"archive", "auto-archive", "settled", "3d", "7d", "30d", "days", "never", "归档", "自动归档", "已完结", "3天", "7天", "30天"}
	})

	// Internal schema version
	b.add("version", "Preferences version", "Internal preferences schema version.", TypeNumber, ApplyRestart, RiskInternal)
}

// Registry lazily constructs and caches metadata for a preferences struct type.
type Registry struct {
	defaultsFn func() any

	once  sync.Once
	byKey map[string]SettingMeta
	order []string
}

func NewRegistry(defaultsFn func() any) *Registry {
	return &Registry{defaultsFn: defaultsFn}
}

func (r *Registry) All() (map[string]SettingMeta, []string) {
	r.once.Do(func() {
		var defaults any
		if r.defaultsFn != nil {
			defaults = r.defaultsFn()
		}
		metas := make(map[string]SettingMeta)
		for _, key := range LeafPaths(defaults) {
			metas[key] = fallbackMeta(key)
		}
		for _, m := range BuildExplicit() {
			metas[m.Key] = m
		}

		order := make([]string, 0, len(metas))
		for key, m := range metas {
			if m.Category == "" {
				m.Category = CategoryForKey(key)
			}
			if m.Apply == "" {
				m.Apply = ApplyLive
			}
			if m.Risk == "" {
				m.Risk = RiskSensitive
			}
			if m.Scope == "" {
				m.Scope = ScopeGlobal
			}
			if m.Type == "" {
				m.Type = TypeString
			}
			if value, ok := ValueByKey(defaults, key); ok {
				m.Default = formatDefault(value)
			}
			metas[key] = m
			order = append(order, key)
		}
		sort.Slice(order, func(i, j int) bool {
			ci, cj := metas[order[i]].Category, metas[order[j]].Category
			if ci != cj {
				return categoryRank(ci) < categoryRank(cj)
			}
			return order[i] < order[j]
		})
		r.byKey = metas
		r.order = order
	})
	return r.byKey, r.order
}

func categoryRank(id string) int {
	for i, category := range categoryOrder {
		if category == id {
			return i
		}
	}
	return len(categoryOrder)
}

func fallbackMeta(key string) SettingMeta {
	parts := strings.Split(key, ".")
	category := CategoryForKey(key)
	title := parts[len(parts)-1]
	title = strings.ReplaceAll(title, "_", " ")
	if title != "" {
		title = strings.ToUpper(title[:1]) + title[1:]
	}
	return SettingMeta{
		Key:        key,
		Category:   category,
		Title:      title,
		Summary:    "Structured preference metadata. Query related keys and current value before changing.",
		Type:       TypeString,
		Apply:      ApplyLive,
		Risk:       RiskSensitive,
		Reversible: true,
		Scope:      ScopeGlobal,
	}
}

// LeafPaths walks a preferences struct or pointer and returns every persisted leaf path.
func LeafPaths(sample any) []string {
	if sample == nil {
		return nil
	}
	var out []string
	var walk func(t reflect.Type, prefix string)
	walk = func(t reflect.Type, prefix string) {
		for t.Kind() == reflect.Ptr {
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct {
			return
		}
		for i := 0; i < t.NumField(); i++ {
			field := t.Field(i)
			if field.PkgPath != "" {
				continue
			}
			tag := strings.Split(field.Tag.Get("json"), ",")[0]
			if tag == "" || tag == "-" {
				continue
			}
			key := tag
			if prefix != "" {
				key = prefix + "." + tag
			}
			ft := field.Type
			for ft.Kind() == reflect.Ptr {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct {
				walk(ft, key)
				continue
			}
			out = append(out, key)
		}
	}
	walk(reflect.TypeOf(sample), "")
	sort.Strings(out)
	return out
}

// ValueByKey resolves a dotted JSON tag path inside a preferences struct or pointer.
func ValueByKey(prefs any, key string) (any, bool) {
	if prefs == nil || strings.TrimSpace(key) == "" {
		return nil, false
	}
	value := reflect.ValueOf(prefs)
	for value.Kind() == reflect.Ptr {
		if value.IsNil() {
			return nil, false
		}
		value = value.Elem()
	}
	for _, part := range strings.Split(strings.TrimSpace(key), ".") {
		for value.Kind() == reflect.Ptr {
			if value.IsNil() {
				return nil, false
			}
			value = value.Elem()
		}
		if value.Kind() != reflect.Struct {
			return nil, false
		}
		found := false
		typ := value.Type()
		for i := 0; i < typ.NumField(); i++ {
			tag := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
			if tag == part {
				value = value.Field(i)
				found = true
				break
			}
		}
		if !found {
			return nil, false
		}
	}
	if !value.IsValid() || !value.CanInterface() {
		return nil, false
	}
	return value.Interface(), true
}

func formatDefault(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		return fmt.Sprintf("%t", typed)
	case int:
		return fmt.Sprintf("%d", typed)
	case int64:
		return fmt.Sprintf("%d", typed)
	case float64:
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.4f", typed), "0"), ".")
	case float32:
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.4f", typed), "0"), ".")
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprint(value)
	}
	return string(raw)
}

type categorySummary struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Count int    `json:"count"`
}

func (r *Registry) CompactIndex() map[string]any {
	metas, _ := r.All()
	counts := make(map[string]int, len(categoryOrder))
	for _, m := range metas {
		counts[m.Category]++
	}
	categories := make([]categorySummary, 0, len(categoryOrder))
	for _, id := range categoryOrder {
		categories = append(categories, categorySummary{
			ID:    id,
			Title: categoryTitles[id],
			Count: counts[id],
		})
	}
	return map[string]any{
		"v":          1,
		"categories": categories,
		"tools":      []string{"config.search", "config.describe", "config.get", "config.related"},
		"note":       "Config metadata is lazy. Search or describe a key before reading or changing it.",
	}
}

func (r *Registry) Search(query string, limit int) []SettingMeta {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return nil
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	metas, order := r.All()
	out := make([]SettingMeta, 0, limit)
	for _, key := range order {
		m := metas[key]
		haystack := strings.ToLower(strings.Join([]string{
			m.Key, m.Title, m.Summary, strings.Join(m.Keywords, " "),
		}, " "))
		if strings.Contains(haystack, needle) {
			out = append(out, m)
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}

func (r *Registry) Describe(key string) (SettingMeta, bool) {
	metas, _ := r.All()
	m, ok := metas[strings.TrimSpace(key)]
	return m, ok
}

func (r *Registry) Category(category string) []SettingMeta {
	category = strings.TrimSpace(category)
	if category == "" {
		return nil
	}
	metas, order := r.All()
	out := make([]SettingMeta, 0, 16)
	for _, key := range order {
		if metas[key].Category == category {
			out = append(out, metas[key])
		}
	}
	return out
}

func (r *Registry) Related(key string) (map[string]any, bool) {
	metas, _ := r.All()
	m, ok := metas[strings.TrimSpace(key)]
	if !ok {
		return nil, false
	}
	resolve := func(keys []string) []SettingMeta {
		out := make([]SettingMeta, 0, len(keys))
		for _, k := range keys {
			if related, exists := metas[k]; exists {
				out = append(out, related)
			}
		}
		return out
	}
	return map[string]any{
		"setting":       m,
		"dependsOn":     resolve(m.DependsOn),
		"conflictsWith": resolve(m.ConflictsWith),
		"affects":       m.Affects,
	}, true
}

func (r *Registry) MetadataJSON() ([]byte, error) {
	metas, order := r.All()
	list := make([]SettingMeta, 0, len(order))
	for _, key := range order {
		list = append(list, metas[key])
	}
	return json.MarshalIndent(list, "", "  ")
}

// WriteSnapshot publishes the lazy metadata registry for read-only agent inspection.
func (r *Registry) WriteSnapshot(stateDir string) error {
	if strings.TrimSpace(stateDir) == "" {
		return nil
	}
	metas, order := r.All()
	list := make([]SettingMeta, 0, len(order))
	for _, key := range order {
		list = append(list, metas[key])
	}
	snapshot := struct {
		V           int            `json:"v"`
		GeneratedAt string         `json:"generated_at"`
		Compact     map[string]any `json:"compact"`
		Settings    []SettingMeta  `json:"settings"`
	}{
		V:           1,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Compact:     r.CompactIndex(),
		Settings:    list,
	}
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(stateDir, "creation", "config-meta.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return writeConfigMetaAtomic(path, append(data, '\n'), 0600)
}

func writeConfigMetaAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-meta-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
