package shortcuts

import (
	"encoding/json"
	"fmt"
	"runtime"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/locales"
	uiresources "kong/resources/ui"
)

// Action describes a declaratively registered keyboard shortcut entry loaded from bundled metadata.
type Action struct {
	ID                string `json:"id"`
	Category          string `json:"category"`
	Title             string `json:"title"`
	Description       string `json:"description"`
	RequiredArguments bool   `json:"required_arguments"`
	Default           string `json:"default"`
}

// Actions holds all shortcut actions bundled with Kong.
var Actions = func() []Action {
	data, err := uiresources.Shortcuts.ReadFile("shortcuts-actions.json")
	if err != nil {
		panic(err)
	}
	var actions []Action
	if err := json.Unmarshal(data, &actions); err != nil {
		panic(err)
	}
	return actions
}()

// DefaultKeyForOS returns the platform-appropriate default key binding for action.
func DefaultKeyForOS(action Action, goos string) string {
	if goos != "darwin" && goos != "ios" {
		switch action.ID {
		case "client.window.fullscreen.toggle":
			return "f11"
		case "client.screensaver":
			return "ctrl+alt+s"
		case "pane.insert_path":
			return "ctrl+alt+i"
		}
	}
	return action.Default
}

// Key returns the resolved canonical binding string for action id across recorded, file, and default layers.
func Key(p prefs.ShortcutPreferences, id string) string {
	if key, exists := p.Recorded[id]; exists {
		return key
	}
	for i := len(p.FileBindings) - 1; i >= 0; i-- {
		if p.FileBindings[i].Action == id {
			return p.FileBindings[i].Key
		}
	}
	for _, action := range Actions {
		if action.ID == id {
			return DefaultKeyForOS(action, runtime.GOOS)
		}
	}
	return ""
}

// Priority returns precedence rank for conflict resolution (lower numbers win).
func Priority(p prefs.ShortcutPreferences, id string) int {
	if _, ok := p.Recorded[id]; ok {
		for i, x := range p.Order {
			if id == x {
				return i
			}
		}
		return len(p.Order)
	}
	for i := len(p.FileBindings) - 1; i >= 0; i-- {
		if p.FileBindings[i].Action == id {
			return 10000 + len(p.FileBindings) - 1 - i
		}
	}
	if Supported(id) {
		return 20000
	}
	return 30000
}

// CategoryTitle returns the localized heading for a shortcut category ID.
func CategoryTitle(tx locales.Messages, cat string) string {
	switch cat {
	case "Global":
		return tx.ShortcutCatGlobal()
	case "Window":
		return tx.ShortcutCatWindow()
	case "App":
		return tx.ShortcutCatApp()
	case "Session":
		return tx.ShortcutCatSession()
	case "Host":
		return tx.ShortcutCatHost()
	case "Tab":
		return tx.ShortcutCatTab()
	case "Pane":
		return tx.ShortcutCatPane()
	case "Keys":
		return tx.ShortcutCatKeys()
	case "Find":
		return tx.ShortcutCatFind()
	case "View":
		return tx.ShortcutCatView()
	default:
		return cat
	}
}

// ActionTitle returns the localized label for a shortcut action.
func ActionTitle(locale string, a Action) string {
	key := "shortcutAction_" + strings.ReplaceAll(a.ID, ".", "_")
	if _, _, ok := locales.Catalog.Message(locale, key); ok {
		return locales.Catalog.Format(locale, key, nil)
	}
	return a.Title
}

// ActionByID looks up a bundled shortcut action by ID.
func ActionByID(id string) (Action, bool) {
	for _, a := range Actions {
		if a.ID == id {
			return a, true
		}
	}
	return Action{}, false
}

// SortedIn filters and sorts bundled actions matching query across localized titles and key combos.
func SortedIn(p prefs.ShortcutPreferences, query, locale string) []Action {
	query = strings.ToLower(strings.TrimSpace(query))
	out := []Action{}
	for _, a := range Actions {
		key := Key(p, a.ID)
		display := Display(key)
		var b strings.Builder
		b.WriteString(a.Title)
		b.WriteByte(' ')
		b.WriteString(a.Description)
		b.WriteByte(' ')
		b.WriteString(a.Category)
		b.WriteByte(' ')
		b.WriteString(a.ID)
		b.WriteByte(' ')
		b.WriteString(key)
		b.WriteByte(' ')
		b.WriteString(display)
		for _, loc := range append([]string{locale}, prefs.SupportedCatalogLocales()...) {
			ltx := locales.In(loc)
			b.WriteByte(' ')
			b.WriteString(ActionTitle(loc, a))
			b.WriteByte(' ')
			b.WriteString(CategoryTitle(ltx, a.Category))
		}
		text := strings.ToLower(b.String())
		if query == "" || strings.Contains(text, query) || (strings.Contains(query, "+") && prefs.NormalizeShortcut(query) == prefs.NormalizeShortcut(key)) {
			out = append(out, a)
		}
	}
	if strings.Contains(query, "+") {
		sort.SliceStable(out, func(i, j int) bool { return Priority(p, out[i].ID) < Priority(p, out[j].ID) })
	}
	return out
}

// Winner returns the highest-priority action bound to key across all catalog entries.
func Winner(p prefs.ShortcutPreferences, key string) string {
	winner := ""
	priority := int(^uint(0) >> 1)
	for _, a := range Actions {
		if key != "" && prefs.NormalizeShortcut(Key(p, a.ID)) == prefs.NormalizeShortcut(key) && Priority(p, a.ID) < priority {
			winner = a.ID
			priority = Priority(p, a.ID)
		}
	}
	return winner
}

// ExecutableWinner excludes disabled backend actions while retaining their
// original bindings in the searchable reference inventory.
func ExecutableWinner(p prefs.ShortcutPreferences, key string) string {
	winner := ""
	priority := int(^uint(0) >> 1)
	for _, action := range Actions {
		if Supported(action.ID) && key != "" && prefs.NormalizeShortcut(Key(p, action.ID)) == prefs.NormalizeShortcut(key) && Priority(p, action.ID) < priority {
			winner = action.ID
			priority = Priority(p, action.ID)
		}
	}
	return winner
}

const (
	shortcutModCtrl uint8 = 1 << iota
	shortcutModAlt
	shortcutModCmd
	shortcutModShift
)

// Display formats a normalized shortcut string with platform keycap glyphs or labels.
func Display(key string) string {
	return DisplayForOS(key, runtime.GOOS)
}

// DisplayForOS formats a normalized shortcut string for the specified GOOS.
func DisplayForOS(key, goos string) string {
	key = prefs.NormalizeShortcut(key)
	if key == "" {
		return ""
	}
	var mods uint8
	last := key
	if idx := strings.LastIndexByte(key, '+'); idx >= 0 {
		modsPart := key[:idx]
		last = key[idx+1:]
		i := 0
		for {
			plus := strings.IndexByte(modsPart[i:], '+')
			var part string
			if plus < 0 {
				part = modsPart[i:]
			} else {
				part = modsPart[i : i+plus]
			}
			switch part {
			case "ctrl":
				mods |= shortcutModCtrl
			case "alt":
				mods |= shortcutModAlt
			case "cmd":
				mods |= shortcutModCmd
			case "shift":
				mods |= shortcutModShift
			}
			if plus < 0 {
				break
			}
			i += plus + 1
		}
	}
	var b strings.Builder
	b.Grow(16)
	if goos != "darwin" && goos != "ios" {
		if mods&shortcutModCmd != 0 || mods&shortcutModCtrl != 0 {
			b.WriteString("Ctrl+")
		}
		if mods&shortcutModAlt != 0 {
			b.WriteString("Alt+")
		}
		if mods&shortcutModShift != 0 {
			b.WriteString("Shift+")
		}
		switch last {
		case "ctrl", "cmd":
			b.WriteString("Ctrl")
		case "alt":
			b.WriteString("Alt")
		case "shift":
			b.WriteString("Shift")
		case "left":
			b.WriteString("←")
		case "right":
			b.WriteString("→")
		case "up":
			b.WriteString("↑")
		case "down":
			b.WriteString("↓")
		case "enter":
			b.WriteString("Enter")
		case "backspace":
			b.WriteString("Backspace")
		case "escape":
			b.WriteString("Esc")
		default:
			b.WriteString(strings.ToUpper(last))
		}
		return b.String()
	}
	if mods&shortcutModCtrl != 0 {
		b.WriteString("⌃")
	}
	if mods&shortcutModAlt != 0 {
		b.WriteString("⌥")
	}
	if mods&shortcutModShift != 0 {
		b.WriteString("⇧")
	}
	if mods&shortcutModCmd != 0 {
		b.WriteString("⌘")
	}
	switch last {
	case "ctrl":
		b.WriteString("⌃")
	case "alt":
		b.WriteString("⌥")
	case "cmd":
		b.WriteString("⌘")
	case "shift":
		b.WriteString("⇧")
	case "left":
		b.WriteString("←")
	case "right":
		b.WriteString("→")
	case "up":
		b.WriteString("↑")
	case "down":
		b.WriteString("↓")
	case "enter":
		b.WriteString("↩")
	case "backspace":
		b.WriteString("⌫")
	case "escape":
		b.WriteString("⎋")
	default:
		b.WriteString(strings.ToUpper(last))
	}
	return b.String()
}

var shortcutKeys = func() map[string]ui.Key {
	m := map[string]ui.Key{"enter": ui.KeyEnter, "escape": ui.KeyEscape, "backspace": ui.KeyBackspace, "tab": ui.KeyTab, "space": ui.KeySpace, "delete": ui.KeyDelete, "home": ui.KeyHome, "end": ui.KeyEnd, "pageup": ui.KeyPageUp, "pagedown": ui.KeyPageDown, "left": ui.KeyLeft, "right": ui.KeyRight, "up": ui.KeyUp, "down": ui.KeyDown, "-": ui.KeyMinus, "=": ui.KeyEqual, ",": ui.KeyComma, ".": ui.KeyPeriod, "/": ui.KeySlash, ";": ui.KeySemicolon, "'": ui.KeyQuote, "[": ui.KeyBracketLeft, "]": ui.KeyBracketRight, "\\": ui.KeyBackslash, "`": ui.KeyBackquote}
	for i := 0; i < 26; i++ {
		m[string(rune('a'+i))] = ui.KeyA + ui.Key(i)
	}
	for i := 0; i < 10; i++ {
		m[fmt.Sprint(i)] = ui.Key0 + ui.Key(i)
	}
	for i := 0; i < 12; i++ {
		m[fmt.Sprintf("f%d", i+1)] = ui.KeyF1 + ui.Key(i)
	}
	return m
}()

// Parse decodes a canonical shortcut binding into UI modifiers and key.
func Parse(key string) (ui.Modifiers, ui.Key, bool) {
	var mods ui.Modifiers
	parts := strings.Split(prefs.NormalizeShortcut(key), "+")
	for _, part := range parts[:len(parts)-1] {
		switch part {
		case "cmd":
			mods |= ui.Cmd
		case "ctrl":
			mods |= ui.Ctrl
		case "shift":
			mods |= ui.Shift
		case "alt":
			mods |= ui.Alt
		}
	}
	k, ok := shortcutKeys[parts[len(parts)-1]]
	return mods, k, ok
}

// UnavailableReason explains why an inactive shortcut action cannot be bound or triggered.
func UnavailableReason(tx locales.Messages, id string) string {
	if id == "client.window.new" {
		return tx.ShortcutsWindowNewUnavailable()
	}
	if id == "client.visibility.toggle" {
		return tx.ShortcutsGlobalUnavailable()
	}
	return tx.ShortcutsGenericUnavailable()
}

// Supported reports whether Kong currently implements and dispatches shortcut action id.
func Supported(id string) bool {
	switch id {
	case "client.settings", "client.shortcuts.edit", "client.sidebar.toggle", "client.sidebar.filter.focus",
		"client.navigation.back", "client.navigation.forward",
		"session.new", "session.pin", "session.switch", "client.palette.toggle",
		"client.window.close", "client.close", "client.window.fullscreen.toggle",
		"client.version.copy", "client.debug.copy", "client.diagnostics",
		"client.config.copy_path", "client.tab_style.toggle", "client.screensaver",
		"client.layout_guides.toggle",
		"client.update.check", "client.update.install", "client.update.accept",
		"client.update.accept_when_idle", "client.update.status",
		"client.update.set_automation", "client.update.set_channel",
		"client.tab.new", "client.tab.close", "client.tab.close_others", "client.tab.next", "client.tab.previous",
		"pane.split.left", "pane.split.right", "pane.split.up", "pane.split.down", "pane.split.auto",
		"pane.focus.left", "pane.focus.right", "pane.focus.up", "pane.focus.down",
		"pane.float", "pane.new_floating", "pane.minimize_floating", "pane.minimize_all_floating",
		"pane.zoom", "pane.toggle_terminal", "pane.toggle_changes", "pane.close", "pane.close_others", "pane.balance", "pane.golden_ratio",
		"pane.copy_id", "pane.paste", "pane.copy", "pane.select_all",
		"client.find.open", "client.find.next", "client.find.previous",
		"client.font.increase", "client.font.decrease", "client.font.reset",
		"client.usage.open":
		return true
	case "client.creation.open", "client.creation.workshop":
		return runtime.GOOS == "darwin"
	}
	return false
}
