package main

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

	"kong/internal/creation"
)

// Settings metadata is the primary record for what a preference
// controls, what it depends on, how it applies, and how risky it is to change.
// It is intentionally lazy: callers receive a compact category index by default
// and query full metadata for one key or search term on demand.

const (
	SettingTypeBool       = "bool"
	SettingTypeNumber     = "number"
	SettingTypeString     = "string"
	SettingTypeEnum       = "enum"
	SettingTypeStringList = "string_list"
	SettingTypeMap        = "map"
	SettingTypeObject     = "object"

	SettingApplyLive       = "live"
	SettingApplyNextWindow = "next_window"
	SettingApplyRestart    = "restart"

	SettingRiskSafe        = "safe"
	SettingRiskSensitive   = "sensitive"
	SettingRiskDestructive = "destructive"
	SettingRiskInternal    = "internal"

	SettingScopeGlobal  = "global"
	SettingScopeProject = "project"
	SettingScopeSession = "session"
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

var configCategoryOrder = []string{
	"devices", "interface", "themes", "terminal", "shortcuts",
	"integrations", "notifications", "archive", "creation", "labs",
	"logs", "advanced",
}

var configCategoryTitles = map[string]string{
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

// configCategoryForKey maps persisted preference groups onto the settings
// pages users actually see. Updates and per-project composer memory live under
// Advanced, diagnostics lives under Logs, and experiments live under Labs.
func configCategoryForKey(key string) string {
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

var (
	configMetaOnce  sync.Once
	configMetaByKey map[string]SettingMeta
	configMetaOrder []string
)

func floatPtr(v float64) *float64 { return &v }

// buildConfigMetaExplicit returns hand-written metadata for user-facing and
// operational fields. Every field not listed here still receives a complete
// fallback entry from preferenceLeafPaths.
func buildConfigMetaExplicit() []SettingMeta {
	var out []SettingMeta
	add := func(key, title, summary, typ, apply, risk string, mutate ...func(*SettingMeta)) {
		m := SettingMeta{
			Key:        key,
			Category:   configCategoryForKey(key),
			Title:      title,
			Summary:    summary,
			Type:       typ,
			Apply:      apply,
			Risk:       risk,
			Reversible: true,
			Scope:      SettingScopeGlobal,
			Explicit:   true,
		}
		for _, fn := range mutate {
			fn(&m)
		}
		out = append(out, m)
	}

	// Server
	add("server.client_label", "Server client label", "Name Kong reports to the local server and remote controller.", SettingTypeString, SettingApplyRestart, SettingRiskSensitive)
	add("server.remote_control", "Remote control", "Allow the server to accept remote sessions from authorized devices.", SettingTypeBool, SettingApplyRestart, SettingRiskSensitive)
	add("network.relaySource", "Relay source", "Choose whether this device uses no relay or a self-hosted Kong relay saved on this device.", SettingTypeEnum, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Options = []string{"off", "custom"}
		m.Keywords = []string{"relay", "custom", "中继", "自定义"}
	})
	add("network.relayURL", "Custom relay address", "The self-hosted Kong relay address stored for this device.", SettingTypeString, SettingApplyLive, SettingRiskSensitive, func(m *SettingMeta) {
		m.Keywords = []string{"relay", "custom", "中继", "自定义"}
	})

	// Interface: appearance
	add("interface.language", "Language", "Interface language and live catalog switching.", SettingTypeEnum, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Options = []string{"", "en", "zh-Hans"}
		m.Keywords = []string{"language", "locale", "语言", "翻译"}
		m.Affects = []string{"all UI surfaces"}
	})
	add("interface.scheme", "Color scheme", "Follow the system, or force light or dark appearance.", SettingTypeEnum, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Options = []string{"auto", "light", "dark"}
		m.Keywords = []string{"scheme", "light", "dark", "appearance", "配色", "深色", "浅色"}
		m.Affects = []string{"all windows", "theme selection"}
	})
	add("interface.material", "Material", "Classic surfaces or native glass materials.", SettingTypeEnum, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Options = []string{"glass", "classic"}
		m.Keywords = []string{"material", "glass", "classic", "材质", "玻璃"}
		m.Affects = []string{"window backgrounds", "pane surfaces"}
	})
	add("interface.tint", "Tint", "Tint glass surfaces with the active accent color.", SettingTypeBool, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Keywords = []string{"tint", "accent", "色调"}
	})
	add("interface.glassPanes", "Glass panes", "Draw pane backgrounds with glass material.", SettingTypeBool, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.DependsOn = []string{"interface.material"}
		m.Keywords = []string{"glass", "panes", "玻璃分栏"}
	})
	add("interface.density", "Density", "Comfortable or compact pane spacing.", SettingTypeEnum, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Options = []string{"comfortable", "compact"}
		m.Keywords = []string{"density", "compact", "spacing", "密度", "紧凑"}
	})
	add("interface.motion", "Animation style", "Off, Snappy, Natural, or Overdrive motion.", SettingTypeEnum, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Options = []string{"off", "snappy", "natural", "overdrive"}
		m.Keywords = []string{"motion", "animation", "reduce motion", "动效", "动画"}
		m.Affects = []string{"all transitions", "panel animations"}
	})
	add("interface.layout", "Toolbar layout", "Place the toolbar above, left, or right of the content.", SettingTypeEnum, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Options = []string{"above", "left", "right"}
		m.Keywords = []string{"layout", "toolbar", "布局", "工具栏"}
	})
	add("interface.toolbarBehavior", "Toolbar visibility", "Always show the toolbar, show it on hover, or hide it.", SettingTypeEnum, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Options = []string{"Always show", "Show on hover", "Hidden"}
		m.Keywords = []string{"toolbar", "hover", "hidden", "工具栏", "悬停"}
	})
	add("interface.headerBehavior", "Pane header visibility", "Always show pane headers, show them on hover, or hide them.", SettingTypeEnum, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Options = []string{"Always show", "Show on hover", "Hidden"}
		m.Keywords = []string{"header", "pane", "悬停", "标题"}
	})

	// Interface: typography and geometry
	add("interface.fontFamily", "Text font", "Font family used for conversation and interface text.", SettingTypeString, SettingApplyLive, SettingRiskSafe)
	add("interface.monoFontFamily", "Monospace font", "Font family used for code, logs, and terminal text.", SettingTypeString, SettingApplyLive, SettingRiskSafe)
	add("interface.fontSize", "Text size", "Base size for conversation and interface text.", SettingTypeNumber, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(12)
		m.Max = floatPtr(20)
		m.Keywords = []string{"font size", "text size", "字号", "字体大小"}
	})
	add("interface.lineHeight", "Line height", "Spacing between lines of prose.", SettingTypeNumber, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(1.2)
		m.Max = floatPtr(2.0)
		m.Keywords = []string{"line height", "leading", "行高"}
	})
	add("interface.uiScale", "Interface scale", "Scale the whole interface from 80% to 150%.", SettingTypeNumber, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(80)
		m.Max = floatPtr(150)
		m.Keywords = []string{"scale", "zoom", "缩放", "比例"}
		m.Affects = []string{"all windows", "layout geometry"}
	})
	add("interface.contentMaxWidth", "Content width", "Maximum width of the conversation column.", SettingTypeNumber, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(640)
		m.Max = floatPtr(1400)
		m.Keywords = []string{"width", "content", "宽度"}
	})
	add("interface.sidebarText", "Sidebar text size", "Font size used in the session sidebar.", SettingTypeNumber, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(13)
		m.Max = floatPtr(20)
	})
	add("interface.sidebarWidth", "Sidebar width", "Current sidebar width in points.", SettingTypeNumber, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(220)
		m.Max = floatPtr(380)
	})
	add("interface.preserveWidth", "Preserve sidebar width", "Keep the sidebar width when switching layouts or windows.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)
	add("interface.gesture", "Sidebar gesture", "Swipe, scroll, or disable the sidebar gesture.", SettingTypeEnum, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Options = []string{"Swipe", "Scroll", "Off"}
		m.Keywords = []string{"gesture", "swipe", "scroll", "手势", "滑动"}
	})
	add("interface.trackpad", "Trackpad gestures", "Enable trackpad navigation gestures.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)
	add("interface.iconLocation", "Icon location", "Show the app icon in the Dock, menu bar, or both.", SettingTypeEnum, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Options = []string{"Dock and menu bar", "Dock only", "Menu bar only"}
		m.Keywords = []string{"dock", "menu bar", "图标位置"}
	})
	add("interface.showOnLaunch", "Show on launch", "Open the main window when Kong starts.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)

	// Interface: tabs and panes
	add("interface.tabIcons", "Tab icons", "Tab icon visibility level.", SettingTypeNumber, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(0)
		m.Max = floatPtr(3)
	})
	add("interface.tabColor", "Tab color", "When to color tabs by project or state.", SettingTypeEnum, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Options = []string{"Never", "Active", "Always"}
	})
	add("interface.shellTheme", "Shell theme", "Follow the active theme or use a fixed shell color.", SettingTypeString, SettingApplyLive, SettingRiskSafe)
	add("interface.paddingX", "Horizontal padding", "Horizontal padding around pane content.", SettingTypeNumber, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(0)
		m.Max = floatPtr(80)
	})
	add("interface.paddingY", "Vertical padding", "Vertical padding around pane content.", SettingTypeNumber, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(0)
		m.Max = floatPtr(80)
	})
	add("interface.fillProgram", "Fill program", "How the shell fills unused space.", SettingTypeString, SettingApplyLive, SettingRiskSafe)
	add("interface.includeHeader", "Include header", "Include the header when rendering the shell surface.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)
	add("interface.highlightActive", "Highlight active pane", "Emphasize the focused pane.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)
	add("interface.fadeInactive", "Fade inactive panes", "Dim panes that are not focused.", SettingTypeString, SettingApplyLive, SettingRiskSafe)
	add("interface.autoBalance", "Auto balance", "Balance split panes automatically.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)
	add("interface.goldenSplits", "Golden splits", "Use golden-ratio split sizes.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)
	add("interface.focusMouse", "Focus follows mouse", "Focus panes when the pointer enters them.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)
	add("interface.favoriteModels", "Favorite models", "Models pinned in the composer model picker.", SettingTypeStringList, SettingApplyLive, SettingRiskSafe)
	add("interface.fastMode", "Fast mode", "Prefer faster responses when supported.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)
	add("interface.onboardingCompleted", "Onboarding completed", "Internal flag recording whether the welcome guide finished.", SettingTypeBool, SettingApplyLive, SettingRiskInternal)
	add("interface.screensaverIdle", "ScreenSaver idle", "Start the ScreenSaver after this much idle time.", SettingTypeEnum, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Options = []string{"Off", "5m", "10m", "15m", "30m"}
	})
	add("interface.screensaverShowHUD", "ScreenSaver HUD", "Show the status HUD while the ScreenSaver runs.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)

	// Themes
	add("themes.lightExtended", "Extended light palette", "Use the extended color palette in light mode.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)
	add("themes.darkExtended", "Extended dark palette", "Use the extended color palette in dark mode.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)
	add("themes.lightID", "Light theme", "Selected theme for light appearance.", SettingTypeString, SettingApplyLive, SettingRiskSafe)
	add("themes.darkID", "Dark theme", "Selected theme for dark appearance.", SettingTypeString, SettingApplyLive, SettingRiskSafe)
	add("themes.custom", "Custom themes", "User-created and imported theme documents.", SettingTypeStringList, SettingApplyLive, SettingRiskSafe)

	// Terminal
	add("terminal.shellMode", "Shell mode", "Use the system shell, zsh, bash, or a custom shell.", SettingTypeEnum, SettingApplyLive, SettingRiskSensitive, func(m *SettingMeta) {
		m.Options = []string{"system", "zsh", "bash", "custom"}
	})
	add("terminal.customShell", "Custom shell", "Executable and arguments used when shell mode is custom.", SettingTypeString, SettingApplyLive, SettingRiskSensitive)
	add("terminal.exitBehavior", "Exit behavior", "Keep the pane, close on clean exit, or close always.", SettingTypeEnum, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Options = []string{"keep", "close-clean", "close-always"}
	})
	add("terminal.fontSize", "Terminal font size", "Terminal text size in points.", SettingTypeNumber, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(9)
		m.Max = floatPtr(32)
	})
	add("terminal.lineHeight", "Terminal line height", "Spacing between terminal lines.", SettingTypeNumber, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(0.9)
		m.Max = floatPtr(2.0)
	})
	add("terminal.cursorStyle", "Cursor style", "Block, bar, or underline terminal cursor.", SettingTypeEnum, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Options = []string{"block", "bar", "underline"}
	})
	add("terminal.cursorBlink", "Cursor blink", "Blink the terminal cursor.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)
	add("terminal.optionAsAlt", "Option as Alt", "Send Option as Alt/Meta in the terminal.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)
	add("terminal.copyOnSelect", "Copy on select", "Copy terminal selections automatically.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)
	add("terminal.rightClick", "Right click", "Show a menu, copy or paste, or paste on right click.", SettingTypeEnum, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Options = []string{"menu", "copy-or-paste", "paste"}
	})
	add("terminal.scrollbackMB", "Scrollback", "Terminal scrollback buffer in megabytes.", SettingTypeNumber, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(1)
		m.Max = floatPtr(256)
	})
	add("terminal.scrollSpeed", "Scroll speed", "Terminal scroll speed multiplier.", SettingTypeNumber, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(0.25)
		m.Max = floatPtr(4.0)
	})
	add("terminal.minContrast", "Minimum contrast", "Minimum contrast ratio for terminal text.", SettingTypeNumber, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(1)
		m.Max = floatPtr(21)
	})

	// Shortcuts
	add("shortcuts.recorded", "Recorded shortcuts", "User-recorded key bindings keyed by action ID.", SettingTypeMap, SettingApplyLive, SettingRiskSafe)
	add("shortcuts.order", "Shortcut order", "Display order for shortcut actions.", SettingTypeStringList, SettingApplyLive, SettingRiskSafe)
	add("shortcuts.fileBindings", "File bindings", "Shortcut bindings imported from external configuration.", SettingTypeStringList, SettingApplyLive, SettingRiskSensitive)

	// Integrations
	add("integrations.autoUpdateEngines", "Auto-update engines", "Allow Kong to update installed coding-agent binaries.", SettingTypeBool, SettingApplyLive, SettingRiskSensitive)
	add("integrations.runtimeUpdatePolicy", "CLI runtime updates", "Automatically check, auto-update when idle, or manually check installed CLI runtimes.", SettingTypeEnum, SettingApplyLive, SettingRiskSensitive, func(m *SettingMeta) {
		m.Options = []string{"check", "auto", "manual"}
		m.Default = "check"
	})
	add("integrations.runtimeCheckIntervalHours", "CLI check interval", "Hours between automatic CLI runtime update checks (1–24).", SettingTypeNumber, SettingApplyLive, SettingRiskSensitive, func(m *SettingMeta) {
		m.Min = floatPtr(1)
		m.Max = floatPtr(24)
		m.Default = "1"
		m.Keywords = []string{"interval", "frequency", "hours", "cli", "codex", "antigravity", "agy", "间隔", "频率", "小时"}
	})
	add("integrations.codexMode", "Codex mode", "Use an auto-detected, managed, or custom Codex binary.", SettingTypeEnum, SettingApplyRestart, SettingRiskSensitive, func(m *SettingMeta) {
		m.Options = []string{"auto", "managed", "custom"}
	})
	add("integrations.codexBinaryPath", "Codex binary path", "Custom path to the Codex executable.", SettingTypeString, SettingApplyRestart, SettingRiskSensitive)
	add("integrations.codexChannel", "Codex channel", "Stable or beta Codex releases.", SettingTypeEnum, SettingApplyRestart, SettingRiskSensitive, func(m *SettingMeta) {
		m.Options = []string{"stable", "beta"}
	})
	add("integrations.antigravityMode", "Antigravity mode", "Use an auto-detected, managed, or custom Antigravity CLI binary.", SettingTypeEnum, SettingApplyLive, SettingRiskSensitive, func(m *SettingMeta) {
		m.Options = []string{"auto", "managed", "custom"}
	})
	add("integrations.antigravityBinaryPath", "Antigravity binary path", "Custom path to the Antigravity CLI (agy) executable.", SettingTypeString, SettingApplyLive, SettingRiskSensitive)
	add("integrations.antigravityChannel", "Antigravity channel", "Stable or beta Antigravity CLI releases.", SettingTypeEnum, SettingApplyLive, SettingRiskSensitive, func(m *SettingMeta) {
		m.Options = []string{"stable", "beta"}
	})
	add("integrations.claudeBinaryPath", "Claude Code binary path", "Custom path to the Claude Code (claude) executable.", SettingTypeString, SettingApplyLive, SettingRiskSensitive)
	add("integrations.cursorBinaryPath", "Cursor CLI binary path", "Custom path to the Cursor CLI (cursor-agent) executable.", SettingTypeString, SettingApplyLive, SettingRiskSensitive)
	add("integrations.openCodeBinaryPath", "OpenCode binary path", "Custom path to the OpenCode (opencode) executable.", SettingTypeString, SettingApplyLive, SettingRiskSensitive)
	add("integrations.grokBinaryPath", "Grok CLI binary path", "Custom path to the Grok CLI (grok) executable.", SettingTypeString, SettingApplyLive, SettingRiskSensitive)
	add("integrations.piBinaryPath", "Pi binary path", "Custom path to the Pi (pi) executable.", SettingTypeString, SettingApplyLive, SettingRiskSensitive)
	add("integrations.kimiBinaryPath", "Kimi CLI binary path", "Custom path to the Kimi CLI (kimi) executable.", SettingTypeString, SettingApplyLive, SettingRiskSensitive)

	// Notifications
	add("notifications.position", "Notification position", "Where activity notifications appear on screen.", SettingTypeNumber, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(0)
		m.Max = floatPtr(5)
	})
	add("notifications.tabs", "In-app notifications", "Show activity cards inside the app.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)
	add("notifications.system", "System notifications", "Deliver notifications through macOS.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)
	add("notifications.dock", "Dock badge", "Show an unread badge on the Dock icon.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)
	add("notifications.sounds", "Notification sounds", "Play sounds for activity notifications.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)
	add("notifications.terminal", "Terminal notifications", "Notify for terminal bells and notices using the Done status.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)
	add("notifications.tailscaleSignIn", "Tailscale sign-in notifications", "Notify when Tailscale needs interactive sign-in.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)
	add("notifications.tailscaleApproval", "Tailscale device approval notifications", "Notify when the Tailnet requires administrator device approval.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)
	add("notifications.tailscaleFailures", "Tailscale failure notifications", "Notify when Tailscale networking encounters an error.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)
	add("notifications.volume", "Notification volume", "Volume for notification sounds.", SettingTypeNumber, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Min = floatPtr(0)
		m.Max = floatPtr(1)
	})

	// Updates
	add("updates.automation", "Update automation", "Automatically check, notify, or only check manually.", SettingTypeEnum, SettingApplyLive, SettingRiskSensitive, func(m *SettingMeta) {
		m.Options = []string{"auto", "check", "manual"}
	})
	add("updates.intervalHours", "Update check interval", "Hours between automatic update checks. Kong checks once after every launch.", SettingTypeNumber, SettingApplyLive, SettingRiskSensitive, func(m *SettingMeta) {
		m.Min = floatPtr(1)
		m.Max = floatPtr(24)
		m.Default = "4"
		m.Keywords = []string{"interval", "frequency", "hours", "间隔", "频率", "小时"}
	})
	add("updates.channel", "Update channel", "Stable or beta release channel.", SettingTypeEnum, SettingApplyLive, SettingRiskSensitive, func(m *SettingMeta) {
		m.Options = []string{"stable", "beta"}
	})
	add("updates.skippedVersion", "Skipped version", "Internal record of the release the user skipped.", SettingTypeString, SettingApplyLive, SettingRiskInternal)
	add("updates.lastCheckedAt", "Last checked", "Internal timestamp of the last update check.", SettingTypeString, SettingApplyLive, SettingRiskInternal)

	// Composer
	add("composer.projects", "Composer project memory", "Last model, effort, and access mode per project.", SettingTypeMap, SettingApplyLive, SettingRiskInternal)

	// Diagnostics and creation
	add("developer.enabled", "Diagnostic logging", "Record local client, rendering, and server diagnostics.", SettingTypeBool, SettingApplyLive, SettingRiskSensitive, func(m *SettingMeta) {
		m.Keywords = []string{"logs", "diagnostics", "debug", "日志", "诊断"}
	})
	add("developer.promptSuggestions", "Prompt suggestions", "Predict the next composer message after a turn completes.", SettingTypeBool, SettingApplyLive, SettingRiskSafe)
	add("developer.metalHUD", "Metal performance HUD", "Show real-time Metal FPS, GPU time, CPU frame time, and frame drops over the main window.", SettingTypeBool, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Keywords = []string{"fps", "frame rate", "metal", "hud", "gpu", "帧率", "掉帧", "性能浮层", "卡顿"}
	})
	add("developer.metalHUDLayout", "Metal HUD content", "Choose the FPS-only overlay or the full performance HUD.", SettingTypeEnum, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Options = []string{"standard", "fps"}
		m.Keywords = []string{"fps", "compact", "minimal", "layout", "hud", "帧率", "精简", "完整"}
	})
	add("developer.metalHUDScale", "Metal HUD size", "Set the HUD width from 10% to 100% of the main window.", SettingTypeNumber, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Keywords = []string{"fps", "hud", "size", "scale", "resize", "浮层", "尺寸", "大小", "缩放"}
	})

	// Archive
	add("archive.autoArchiveSettledAfter", "Auto-archive settled threads", "Automatically archive settled threads after they remain settled for this period.", SettingTypeEnum, SettingApplyLive, SettingRiskSafe, func(m *SettingMeta) {
		m.Options = []string{"3d", "7d", "30d", "off"}
		m.Default = "3d"
		m.Keywords = []string{"archive", "auto-archive", "settled", "3d", "7d", "30d", "days", "never", "归档", "自动归档", "已完结", "3天", "7天", "30天"}
	})

	// Internal schema version
	add("version", "Preferences version", "Internal preferences schema version.", SettingTypeNumber, SettingApplyRestart, SettingRiskInternal)

	return out
}

func configMeta() (map[string]SettingMeta, []string) {
	configMetaOnce.Do(func() {
		defaults := defaultPreferences()
		metas := make(map[string]SettingMeta)

		for _, key := range preferenceLeafPaths() {
			metas[key] = fallbackSettingMeta(key)
		}
		for _, m := range buildConfigMetaExplicit() {
			metas[m.Key] = m
		}

		order := make([]string, 0, len(metas))
		for key, m := range metas {
			if m.Category == "" {
				m.Category = configCategoryForKey(key)
			}
			if m.Apply == "" {
				m.Apply = SettingApplyLive
			}
			if m.Risk == "" {
				m.Risk = SettingRiskSensitive
			}
			if m.Scope == "" {
				m.Scope = SettingScopeGlobal
			}
			if m.Type == "" {
				m.Type = SettingTypeString
			}
			if value, ok := preferenceValueByKey(&defaults, key); ok {
				m.Default = formatSettingDefault(value)
			}
			metas[key] = m
			order = append(order, key)
		}
		sort.Slice(order, func(i, j int) bool {
			ci, cj := metas[order[i]].Category, metas[order[j]].Category
			if ci != cj {
				return configCategoryRank(ci) < configCategoryRank(cj)
			}
			return order[i] < order[j]
		})
		configMetaByKey = metas
		configMetaOrder = order
	})
	return configMetaByKey, configMetaOrder
}

func configCategoryRank(id string) int {
	for i, category := range configCategoryOrder {
		if category == id {
			return i
		}
	}
	return len(configCategoryOrder)
}

func fallbackSettingMeta(key string) SettingMeta {
	parts := strings.Split(key, ".")
	category := configCategoryForKey(key)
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
		Type:       SettingTypeString,
		Apply:      SettingApplyLive,
		Risk:       SettingRiskSensitive,
		Reversible: true,
		Scope:      SettingScopeGlobal,
	}
}

// preferenceLeafPaths walks Preferences and returns every persisted leaf path.
func preferenceLeafPaths() []string {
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
	walk(reflect.TypeOf(Preferences{}), "")
	sort.Strings(out)
	return out
}

func preferenceValueByKey(prefs *Preferences, key string) (any, bool) {
	if prefs == nil || strings.TrimSpace(key) == "" {
		return nil, false
	}
	value := reflect.ValueOf(prefs).Elem()
	for _, part := range strings.Split(key, ".") {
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

func formatSettingDefault(value any) string {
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

// ConfigCompactIndex is the only config metadata injected into an agent
// context. Full metadata is queried lazily.
type configCategorySummary struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Count int    `json:"count"`
}

func ConfigCompactIndex() map[string]any {
	metas, _ := configMeta()
	counts := make(map[string]int, len(configCategoryOrder))
	for _, m := range metas {
		counts[m.Category]++
	}
	categories := make([]configCategorySummary, 0, len(configCategoryOrder))
	for _, id := range configCategoryOrder {
		categories = append(categories, configCategorySummary{
			ID:    id,
			Title: configCategoryTitles[id],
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

// ConfigSearch returns at most limit metadata entries matching key, title,
// summary, or keywords. A non-positive limit defaults to 20.
func ConfigSearch(query string, limit int) []SettingMeta {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return nil
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	metas, order := configMeta()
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

func ConfigDescribe(key string) (SettingMeta, bool) {
	metas, _ := configMeta()
	m, ok := metas[strings.TrimSpace(key)]
	return m, ok
}

// ConfigCategory returns metadata for one settings category only, so callers
// can load a page without materializing the full registry.
func ConfigCategory(category string) []SettingMeta {
	category = strings.TrimSpace(category)
	if category == "" {
		return nil
	}
	metas, order := configMeta()
	out := make([]SettingMeta, 0, 16)
	for _, key := range order {
		if metas[key].Category == category {
			out = append(out, metas[key])
		}
	}
	return out
}

func ConfigGet(prefs *Preferences, key string) (any, bool) {
	return preferenceValueByKey(prefs, strings.TrimSpace(key))
}

func ConfigRelated(key string) (map[string]any, bool) {
	metas, _ := configMeta()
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

func ConfigMetadataJSON() ([]byte, error) {
	metas, order := configMeta()
	list := make([]SettingMeta, 0, len(order))
	for _, key := range order {
		list = append(list, metas[key])
	}
	return json.MarshalIndent(list, "", "  ")
}

// writeConfigMetaSnapshot publishes the lazy metadata registry for read-only
// agent inspection. The snapshot is small, written once after the app connects,
// and never injected wholesale into the agent's default context.
func writeConfigMetaSnapshot(stateDir string) error {
	if strings.TrimSpace(stateDir) == "" {
		return nil
	}
	metas, order := configMeta()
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
		Compact:     ConfigCompactIndex(),
		Settings:    list,
	}
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(creation.RootDir(stateDir), "config-meta.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return creation.WriteBytesAtomic(path, append(data, '\n'), 0600)
}
