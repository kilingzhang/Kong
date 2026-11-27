package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/locales"
	"runtime"
	"sort"
	"strings"
)

//go:embed resources/ui/shortcuts*.json
var shortcutResources embed.FS

type shortcutAction struct {
	ID                string `json:"id"`
	Category          string `json:"category"`
	Title             string `json:"title"`
	Description       string `json:"description"`
	RequiredArguments bool   `json:"required_arguments"`
	Default           string `json:"default"`
}

var shortcutActions = func() []shortcutAction {
	data, err := shortcutResources.ReadFile("resources/ui/shortcuts-actions.json")
	if err != nil {
		panic(err)
	}
	var actions []shortcutAction
	if err := json.Unmarshal(data, &actions); err != nil {
		panic(err)
	}
	return actions
}()

// Recorded overrides precede file bindings and built-in defaults. An empty
// override explicitly disables an action's default binding.
type shortcutPreferences struct {
	Recorded     map[string]string `json:"recorded,omitempty"`
	Order        []string          `json:"order,omitempty"`
	FileBindings []shortcutBinding `json:"fileBindings,omitempty"`
}

type shortcutBinding struct {
	Action string `json:"action"`
	Key    string `json:"key"`
}

func defaultShortcutPreferences() shortcutPreferences {
	return shortcutPreferences{Recorded: map[string]string{}}
}

type shortcutState struct {
	query, recording, message string
	recorder                  ui.Handle
	menu                      *mygo.MenuItem
	nativeKeys                []shortcutNativeKey

	cacheValid         bool
	cacheGen           uint64
	snapRecorded       map[string]string
	snapOrder          []string
	snapFileBindings   []shortcutBinding
	compiledSpecs      []compiledShortcutSpec
	compiledExtraCmdEq bool
	ctxCaches          []*shortcutCtxCache
}

type compiledShortcutSpec struct {
	id   string
	mods ui.Modifiers
	key  ui.Key
}

type compiledShortcutEntry struct {
	mods ui.Modifiers
	key  ui.Key
	fn   func()
}

type shortcutCtxCache struct {
	svcs    ui.Services
	gen     uint64
	entries []compiledShortcutEntry
	extraFn func()
}

func shortcutDefaultKeyForOS(action shortcutAction, goos string) string {
	if goos != "darwin" {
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

func (p shortcutPreferences) key(id string) string {
	if key, exists := p.Recorded[id]; exists {
		return key
	}
	for i := len(p.FileBindings) - 1; i >= 0; i-- {
		if p.FileBindings[i].Action == id {
			return p.FileBindings[i].Key
		}
	}
	for _, action := range shortcutActions {
		if action.ID == id {
			return shortcutDefaultKeyForOS(action, runtime.GOOS)
		}
	}
	return ""
}

func (p *shortcutPreferences) set(id, key string) {
	if p.Recorded == nil {
		p.Recorded = map[string]string{}
	}
	p.Recorded[id] = key
	next := []string{id}
	for _, old := range p.Order {
		if old != id {
			next = append(next, old)
		}
	}
	p.Order = next
}

func (p shortcutPreferences) priority(id string) int {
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
	if shortcutSupported(id) {
		return 20000
	}
	return 30000
}

func shortcutCategoryTitle(tx locales.Messages, cat string) string {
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

func shortcutActionTitle(locale string, a shortcutAction) string {
	key := "shortcutAction_" + strings.ReplaceAll(a.ID, ".", "_")
	if _, _, ok := locales.Catalog.Message(locale, key); ok {
		return locales.Catalog.Format(locale, key, nil)
	}
	return a.Title
}

func shortcutActionByID(id string) (shortcutAction, bool) {
	for _, a := range shortcutActions {
		if a.ID == id {
			return a, true
		}
	}
	return shortcutAction{}, false
}

func (p shortcutPreferences) sorted(query string) []shortcutAction {
	return p.sortedIn(query, "en")
}

func (p shortcutPreferences) sortedIn(query, locale string) []shortcutAction {
	query = strings.ToLower(strings.TrimSpace(query))
	out := []shortcutAction{}
	for _, a := range shortcutActions {
		key := p.key(a.ID)
		display := shortcutDisplay(key)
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
		for _, loc := range append([]string{locale}, supportedCatalogLocales()...) {
			ltx := locales.In(loc)
			b.WriteByte(' ')
			b.WriteString(shortcutActionTitle(loc, a))
			b.WriteByte(' ')
			b.WriteString(shortcutCategoryTitle(ltx, a.Category))
		}
		text := strings.ToLower(b.String())
		if query == "" || strings.Contains(text, query) || (strings.Contains(query, "+") && normalizeShortcut(query) == normalizeShortcut(key)) {
			out = append(out, a)
		}
	}
	if strings.Contains(query, "+") {
		sort.SliceStable(out, func(i, j int) bool { return p.priority(out[i].ID) < p.priority(out[j].ID) })
	}
	return out
}

func (p shortcutPreferences) winner(key string) string {
	winner := ""
	priority := int(^uint(0) >> 1)
	for _, a := range shortcutActions {
		if key != "" && normalizeShortcut(p.key(a.ID)) == normalizeShortcut(key) && p.priority(a.ID) < priority {
			winner = a.ID
			priority = p.priority(a.ID)
		}
	}
	return winner
}

// executableWinner excludes disabled backend actions while retaining their
// original bindings in the searchable reference inventory.
func (p shortcutPreferences) executableWinner(key string) string {
	winner := ""
	priority := int(^uint(0) >> 1)
	for _, action := range shortcutActions {
		if shortcutSupported(action.ID) && key != "" && normalizeShortcut(p.key(action.ID)) == normalizeShortcut(key) && p.priority(action.ID) < priority {
			winner = action.ID
			priority = p.priority(action.ID)
		}
	}
	return winner
}

var shortcutReplacer = strings.NewReplacer(
	"command", "cmd",
	"control", "ctrl",
	"option", "alt",
	"super", "cmd",
	"meta", "cmd",
	"win", "cmd",
	"opt", "alt",
	"⌘", "cmd+",
	"⌃", "ctrl+",
	"⌥", "alt+",
	"⇧", "shift+",
)

const (
	shortcutModCtrl uint8 = 1 << iota
	shortcutModAlt
	shortcutModCmd
	shortcutModShift
)

func trimASCIIWhitespace(s string) string {
	start := 0
	for start < len(s) && (s[start] == ' ' || s[start] == '\t' || s[start] == '\n' || s[start] == '\r') {
		start++
	}
	end := len(s)
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t' || s[end-1] == '\n' || s[end-1] == '\r') {
		end--
	}
	return s[start:end]
}

func shortcutNeedLowerOrAlias(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if (b >= 'A' && b <= 'Z') || b >= 0x80 || b == ' ' || b == '\t' || b == '\n' || b == '\r' {
			return true
		}
	}
	return strings.Contains(s, "command") ||
		strings.Contains(s, "control") ||
		strings.Contains(s, "option") ||
		strings.Contains(s, "super") ||
		strings.Contains(s, "meta") ||
		strings.Contains(s, "win") ||
		strings.Contains(s, "opt")
}

func normalizeShortcut(s string) string {
	s = trimASCIIWhitespace(s)
	if s == "" {
		return ""
	}
	if strings.ContainsFunc(s, func(r rune) bool { return r >= 0x80 }) {
		s = strings.ToLower(strings.TrimSpace(s))
		s = shortcutReplacer.Replace(s)
	} else if shortcutNeedLowerOrAlias(s) {
		s = strings.ToLower(strings.TrimSpace(s))
		s = shortcutReplacer.Replace(s)
	}

	var mods uint8
	var lastOrder uint8
	canonical := true
	key := ""
	i := 0
	for {
		plus := strings.IndexByte(s[i:], '+')
		var tok string
		if plus < 0 {
			tok = s[i:]
		} else {
			tok = s[i : i+plus]
		}
		trimmed := trimASCIIWhitespace(tok)
		if len(trimmed) != len(tok) || trimmed == "" {
			canonical = false
		}
		switch trimmed {
		case "ctrl":
			if key != "" || mods&shortcutModCtrl != 0 || lastOrder > 1 {
				canonical = false
			}
			mods |= shortcutModCtrl
			lastOrder = 1
		case "alt":
			if key != "" || mods&shortcutModAlt != 0 || lastOrder > 2 {
				canonical = false
			}
			mods |= shortcutModAlt
			lastOrder = 2
		case "cmd":
			if key != "" || mods&shortcutModCmd != 0 || lastOrder > 3 {
				canonical = false
			}
			mods |= shortcutModCmd
			lastOrder = 3
		case "shift":
			if key != "" || mods&shortcutModShift != 0 || lastOrder > 4 {
				canonical = false
			}
			mods |= shortcutModShift
			lastOrder = 4
		case "":
		default:
			if key != "" {
				canonical = false
			}
			key = trimmed
		}
		if plus < 0 {
			break
		}
		i += plus + 1
	}
	if canonical {
		return s
	}
	if mods == 0 {
		return key
	}
	var buf [64]byte
	n := 0
	appendPart := func(part string) {
		if n > 0 {
			buf[n] = '+'
			n++
		}
		n += copy(buf[n:], part)
	}
	// Stack buffer holds common shortcuts without heap building.
	need := len(key) + 24
	if need <= len(buf) {
		if mods&shortcutModCtrl != 0 {
			appendPart("ctrl")
		}
		if mods&shortcutModAlt != 0 {
			appendPart("alt")
		}
		if mods&shortcutModCmd != 0 {
			appendPart("cmd")
		}
		if mods&shortcutModShift != 0 {
			appendPart("shift")
		}
		if key != "" {
			appendPart(key)
		}
		return string(buf[:n])
	}
	var b strings.Builder
	b.Grow(need)
	writePart := func(part string) {
		if b.Len() > 0 {
			b.WriteByte('+')
		}
		b.WriteString(part)
	}
	if mods&shortcutModCtrl != 0 {
		writePart("ctrl")
	}
	if mods&shortcutModAlt != 0 {
		writePart("alt")
	}
	if mods&shortcutModCmd != 0 {
		writePart("cmd")
	}
	if mods&shortcutModShift != 0 {
		writePart("shift")
	}
	if key != "" {
		writePart(key)
	}
	return b.String()
}

func shortcutDisplay(key string) string {
	return shortcutDisplayForOS(key, runtime.GOOS)
}

func shortcutDisplayForOS(key, goos string) string {
	key = normalizeShortcut(key)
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
	if goos != "darwin" {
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

func parseShortcut(key string) (ui.Modifiers, ui.Key, bool) {
	var mods ui.Modifiers
	parts := strings.Split(normalizeShortcut(key), "+")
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

func shortcutUnavailableReason(tx locales.Messages, id string) string {
	if id == "client.window.new" {
		return tx.ShortcutsWindowNewUnavailable()
	}
	if id == "client.visibility.toggle" {
		return tx.ShortcutsGlobalUnavailable()
	}
	return tx.ShortcutsGenericUnavailable()
}

func shortcutSupported(id string) bool {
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

func (a *app) shortcutDisplayFor(id string) string {
	key := a.prefs.Shortcuts.key(id)
	if key == "" || a.prefs.Shortcuts.executableWinner(key) != id {
		return ""
	}
	return shortcutDisplay(key)
}
