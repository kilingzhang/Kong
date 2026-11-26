package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
	"sort"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"kong/locales"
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
			return action.Default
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
	if runtime.GOOS != "darwin" {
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
func (a *app) executeShortcut(id string) bool {
	switch id {
	case "client.settings":
		a.openSettings()
	case "client.diagnostics":
		a.openLogsSettings()
	case "client.shortcuts.edit":
		a.settings.navigate(settingsCategoryIndex("general"))
		a.settings.navigateSubpage("shortcuts")
		a.openSettings()
	case "client.sidebar.toggle":
		a.toggleSidebar()
	case "client.sidebar.filter.focus":
		return a.focusSidebarSearch()
	case "client.navigation.back":
		return a.navigateHistory(-1)
	case "client.navigation.forward":
		return a.navigateHistory(1)
	case "session.new":
		a.triggerShortcutNewSession()
	case "session.pin":
		return a.toggleActiveOrSelectedPin()
	case "session.switch":
		a.toggleQuickPalette(false)
	case "client.palette.toggle":
		a.toggleQuickPalette(true)
	case "client.close":
		// Close targets the window that received the keyboard. In particular,
		// a shortcut from Settings must never close the main window.
		target := mygo.FocusedWindow()
		if target == nil {
			return false
		}
		return a.performCloseShortcut(target)
	case "client.window.close", "client.window.fullscreen.toggle":
		// Window commands target the window that received the keyboard. In
		// particular, a shortcut from Settings must never close the main window.
		target := mygo.FocusedWindow()
		if target == nil {
			return false
		}
		if id == "client.window.fullscreen.toggle" && !a.windowSupportsFullScreen(target) {
			return false
		}
		return performShortcutWindowAction(id, target)
	case "client.tab_style.toggle":
		a.prefs.Interface.Layout = (a.prefs.Interface.Layout + 1) % 3
		a.preferencesChanged()
		a.syncShortcutMenu()
	case "client.screensaver":
		a.toggleScreensaver()
	case "client.layout_guides.toggle":
		a.toggleLayoutGuides()
	case "client.update.check":
		a.checkForUpdatesInteractive(mygo.FocusedWindow())
	case "client.update.install", "client.update.accept":
		a.acceptOrInstallUpdate(mygo.FocusedWindow())
	case "client.update.accept_when_idle":
		a.acceptUpdateWhenIdle(mygo.FocusedWindow())
	case "client.update.status":
		a.showUpdateStatus()
	case "client.update.set_automation", "client.update.set_channel":
		a.openUpdateSettings()
	case "client.creation.open":
		if runtime.GOOS != "darwin" {
			return false
		}
		a.openCreationSession(false)
	case "client.creation.workshop":
		if runtime.GOOS != "darwin" {
			return false
		}
		a.openCreativeWorkshop()
	case "client.usage.open":
		a.toggleUsage()
	case "client.tab.new":
		if wl := a.ensureLayout(); wl != nil {
			if win := wl.activeWindow(); win != nil {
				if blk := wl.Blocks[win.FocusedBlockID]; blk != nil && blk.Kind == blockKindRightPanel {
					rp := a.ensureRightPanelPane(blk.ID)
					if len(rp.surfaces) > 0 {
						rp.addMenuOpen = !rp.addMenuOpen
						rp.addMenuHighlightIdx = -1
					} else {
						rp.addMenuOpen = false
					}
					a.invalidateAllWindows()
					return true
				}
			}
		}
		kind := blockKindAgentChat
		if blk, _ := a.activeTerminalBlock(); blk != nil {
			kind = blockKindTerminal
		}
		if kind == blockKindTerminal {
			a.openNewTerminalInWorkspace("tab", "")
		} else {
			a.ensureLayout().addWindow(blockKindAgentChat)
			a.recordWorkspaceNav()
		}
	case "client.tab.close":
		wl := a.ensureLayout()
		if len(wl.Windows) <= 1 {
			return false
		}
		if win := wl.activeWindow(); win != nil {
			wl.closeWindow(win.ID)
			a.syncAgentAttachments()
			a.recordWorkspaceNav()
		}
	case "client.tab.close_others":
		wl := a.ensureLayout()
		win := wl.activeWindow()
		if win == nil || len(wl.Windows) <= 1 {
			return false
		}
		var closeIDs []string
		for _, w := range wl.Windows {
			if w.ID != win.ID {
				closeIDs = append(closeIDs, w.ID)
			}
		}
		for _, wid := range closeIDs {
			wl.closeWindow(wid)
		}
		a.syncAgentAttachments()
		a.recordWorkspaceNav()
	case "client.tab.next":
		if a.cycleFocusedRightPanelSurface(1) {
			return true
		}
		return a.cycleWorkspaceTab(1)
	case "client.tab.previous":
		if a.cycleFocusedRightPanelSurface(-1) {
			return true
		}
		return a.cycleWorkspaceTab(-1)
	case "pane.split.left":
		return a.executeSplitShortcut("left")
	case "pane.split.right":
		return a.executeSplitShortcut("right")
	case "pane.split.up":
		return a.executeSplitShortcut("up")
	case "pane.split.down":
		return a.executeSplitShortcut("down")
	case "pane.split.auto":
		return a.executeSplitShortcut("auto")
	case "pane.focus.left":
		return a.executeFocusShortcut("left")
	case "pane.focus.right":
		return a.executeFocusShortcut("right")
	case "pane.focus.up":
		return a.executeFocusShortcut("up")
	case "pane.focus.down":
		return a.executeFocusShortcut("down")
	case "pane.float":
		wl := a.ensureLayout()
		win := wl.activeWindow()
		var anchor *UIBlock
		if win != nil {
			anchor = wl.Blocks[win.FocusedBlockID]
		}
		newID, copiedSrc := wl.toggleFloatFocusedPane()
		if newID == "" {
			return false
		}
		if copiedSrc != nil {
			a.initFloatedBlockCopy(newID, copiedSrc)
		} else if blk := wl.Blocks[newID]; blk != nil && blk.Kind == blockKindTerminal {
			a.initTerminalBlockDefaults(blk, anchor)
			v := a.ensureTerminalViewStruct(blk.ID)
			v.unreadBell = false
			v.pendingFocus = true
		}
		a.recordWorkspaceNav()
	case "pane.new_floating":
		wl := a.ensureLayout()
		win := wl.activeWindow()
		var anchor *UIBlock
		kind := blockKindAgentChat
		if win != nil {
			anchor = wl.Blocks[win.FocusedBlockID]
			if anchor != nil && anchor.Kind == blockKindTerminal {
				kind = blockKindTerminal
			}
		}
		if kind == blockKindTerminal {
			a.openNewTerminalInWorkspace("float", "")
		} else {
			wl.addFloatingLayer(kind)
			a.recordWorkspaceNav()
		}
	case "pane.minimize_floating":
		return a.ensureLayout().minimizeFocusedFloating()
	case "pane.minimize_all_floating":
		return a.ensureLayout().minimizeAllFloating()
	case "pane.zoom":
		wl := a.ensureLayout()
		win := wl.activeWindow()
		if win == nil || win.FocusedBlockID == "" {
			return false
		}
		wl.toggleZoom(win.FocusedBlockID)
	case "pane.toggle_terminal":
		wl := a.ensureLayout()
		win := wl.activeWindow()
		if win == nil {
			return false
		}
		return a.toggleWorkspaceTerminalSplit(win.FocusedBlockID)
	case "pane.toggle_changes":
		wl := a.ensureLayout()
		win := wl.activeWindow()
		if win == nil {
			return false
		}
		a.toggleWorkspaceRightPanel(win.FocusedBlockID)
		return true
	case "pane.close":
		return a.closeFocusedPane()
	case "pane.close_others":
		wl := a.ensureLayout()
		win := wl.activeWindow()
		if win == nil {
			return false
		}
		keepParentID := ""
		if blk := wl.Blocks[win.FocusedBlockID]; blk != nil {
			childSessID := ""
			if blk.Kind == blockKindAgentChat {
				if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.IsHiddenChild() {
					childSessID = sess.ID
				}
			} else if blk.Kind == blockKindRightPanel {
				if scBlk := a.activeRightPanelSideChatBlock(blk); scBlk != nil && scBlk.SessionID != "" {
					childSessID = scBlk.SessionID
				}
			}
			if childSessID != "" {
				rootID := a.agentRootCompanionParentID(childSessID)
				if parent := a.chatBlockForSessionInWindow(win, rootID); parent != nil {
					keepParentID = parent.ID
				}
			}
		}
		return wl.closeOtherBlocks(win.FocusedBlockID, keepParentID) > 0
	case "pane.balance":
		return a.ensureLayout().balanceActiveWindow()
	case "pane.golden_ratio":
		ok := a.ensureLayout().applyGoldenRatioActive()
		if ok {
			a.refreshMain()
		}
		return ok
	case "pane.copy_id", "pane.paste", "pane.copy", "pane.select_all":
		blk, _ := a.activeTerminalBlock()
		return blk != nil
	case "client.find.open":
		return a.executeFindShortcut("open")
	case "client.find.next":
		return a.executeFindShortcut("next")
	case "client.find.previous":
		return a.executeFindShortcut("prev")
	case "client.font.increase":
		a.runFontShortcutAction(func() {
			if a.fontShortcutTargetsTerminal() {
				a.prefs.Terminal.FontSize = min(32, a.prefs.Terminal.FontSize+1)
			} else {
				a.prefs.Interface.FontSize = min(20, a.contentFontSizeFloat()+1)
			}
			a.preferencesChanged()
		})
	case "client.font.decrease":
		a.runFontShortcutAction(func() {
			if a.fontShortcutTargetsTerminal() {
				a.prefs.Terminal.FontSize = max(9, a.prefs.Terminal.FontSize-1)
			} else {
				a.prefs.Interface.FontSize = max(12, a.contentFontSizeFloat()-1)
			}
			a.preferencesChanged()
		})
	case "client.font.reset":
		a.runFontShortcutAction(func() {
			if a.fontShortcutTargetsTerminal() {
				a.prefs.Terminal.FontSize = 13
			} else {
				a.prefs.Interface.FontSize = 14
				a.prefs.Interface.UIScale = 100
			}
			a.preferencesChanged()
		})

	default:
		return false
	}
	return true
}

func (a *app) runFontShortcutAction(fn func()) {
	if (a.settingsWin != nil && !a.settingsWin.IsDestroyed() && mygo.FocusedWindow() == a.settingsWin) || a.settings.inWindowOpen {
		if fn != nil {
			fn()
		}
		return
	}
	fn()
}

func (a *app) fontShortcutTargetsTerminal() bool {
	if a.settingsWin != nil && !a.settingsWin.IsDestroyed() && mygo.FocusedWindow() == a.settingsWin {
		return a.settings.selected >= 0 && a.settings.selected < len(settingsCategories) && settingsCategories[a.settings.selected].id == "tools"
	}
	if !a.runtimeReady && a.settings.selected >= 0 && a.settings.selected < len(settingsCategories) && settingsCategories[a.settings.selected].id == "tools" {
		return true
	}
	if blk, _ := a.activeTerminalBlock(); blk != nil {
		return true
	}
	return false
}

func (a *app) cycleWorkspaceTab(delta int) bool {
	wl := a.ensureLayout()
	if len(wl.Windows) <= 1 {
		return false
	}
	idx := slices.IndexFunc(wl.Windows, func(w *WorkspaceWindow) bool { return w.ID == wl.ActiveWindowID })
	if idx < 0 {
		idx = 0
	}
	next := (idx + delta + len(wl.Windows)) % len(wl.Windows)
	wl.ActiveWindowID = wl.Windows[next].ID
	if blk := wl.Blocks[wl.Windows[next].FocusedBlockID]; blk != nil && blk.Kind == blockKindTerminal {
		v := a.ensureTerminalViewStruct(blk.ID)
		v.unreadBell = false
		v.pendingFocus = true
	}
	a.recordWorkspaceNav()
	return true
}

func (a *app) executeSplitShortcut(side string) bool {
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if win == nil {
		return false
	}
	anchor := wl.Blocks[win.FocusedBlockID]
	kind := blockKindAgentChat
	if anchor != nil && anchor.Kind == blockKindTerminal {
		kind = blockKindTerminal
	}
	splitPct := float32(50)
	if a.prefs.Interface.GoldenSplits {
		splitPct = goldenSplitPct
	}
	newID := wl.splitBlockSideWithPercent(win.FocusedBlockID, side, kind, splitPct)
	if newID == "" {
		return false
	}
	if a.prefs.Interface.AutoBalance && !a.prefs.Interface.GoldenSplits {
		wl.balanceActiveWindow()
	}
	if kind == blockKindTerminal {
		a.initTerminalBlockDefaults(wl.Blocks[newID], anchor)
		v := a.ensureTerminalViewStruct(newID)
		v.pendingFocus = true
	}
	a.recordWorkspaceNav()
	return true
}

func (a *app) executeFocusShortcut(dir string) bool {
	wl := a.ensureLayout()
	nextID := wl.focusBlockInDirection(dir)
	if nextID == "" {
		return false
	}
	if blk := wl.Blocks[nextID]; blk != nil && blk.Kind == blockKindTerminal {
		v := a.ensureTerminalViewStruct(blk.ID)
		v.unreadBell = false
		v.pendingFocus = true
	}
	a.invalidateAllWindows()
	return true
}

func (a *app) executeFindShortcut(op string) bool {
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if win == nil {
		return false
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk == nil {
		return false
	}
	switch blk.Kind {
	case blockKindTerminal:
		switch op {
		case "open":
			return a.openTerminalFind(blk.ID)
		case "next":
			if v := a.term.views[blk.ID]; v != nil && v.term != nil && v.findOpen {
				v.term.SearchNext()
				return true
			}
		case "prev":
			if v := a.term.views[blk.ID]; v != nil && v.term != nil && v.findOpen {
				v.term.SearchPrevious()
				return true
			}
		}
	case blockKindFilePreview:
		if fp := a.filePreviews[blk.ID]; fp != nil {
			switch op {
			case "open":
				fp.edState.Run(editor.Find)
				return true
			case "next":
				fp.edState.Run(editor.FindNext)
				return true
			case "prev":
				fp.edState.Run(editor.FindPrevious)
				return true
			}
		}
	}
	return false
}
func (s *shortcutState) matchesPrefs(p *shortcutPreferences) bool {
	if !s.cacheValid || len(s.snapRecorded) != len(p.Recorded) {
		return false
	}
	for k, v := range p.Recorded {
		sv, ok := s.snapRecorded[k]
		if !ok || sv != v {
			return false
		}
	}
	return slices.Equal(s.snapOrder, p.Order) && slices.Equal(s.snapFileBindings, p.FileBindings)
}

func (a *app) ensureCompiledShortcuts(s *shortcutState) {
	if s.matchesPrefs(&a.prefs.Shortcuts) {
		return
	}
	s.cacheValid = true
	s.cacheGen++
	clear(s.snapRecorded)
	if len(a.prefs.Shortcuts.Recorded) > 0 {
		if s.snapRecorded == nil {
			s.snapRecorded = make(map[string]string, len(a.prefs.Shortcuts.Recorded))
		}
		for k, v := range a.prefs.Shortcuts.Recorded {
			s.snapRecorded[k] = v
		}
	}
	s.snapOrder = append(s.snapOrder[:0], a.prefs.Shortcuts.Order...)
	s.snapFileBindings = append(s.snapFileBindings[:0], a.prefs.Shortcuts.FileBindings...)
	s.compiledSpecs = s.compiledSpecs[:0]
	for _, action := range shortcutActions {
		id := action.ID
		key := a.prefs.Shortcuts.key(id)
		if !shortcutSupported(id) || a.prefs.Shortcuts.executableWinner(key) != id {
			continue
		}
		mods, k, ok := parseShortcut(key)
		if !ok {
			continue
		}
		s.compiledSpecs = append(s.compiledSpecs, compiledShortcutSpec{id: id, mods: mods, key: k})
	}
	s.compiledExtraCmdEq = a.prefs.Shortcuts.executableWinner("cmd+=") == "" &&
		a.prefs.Shortcuts.key("client.font.increase") == "cmd+shift+="
}

func (a *app) shortcutCacheForContext(s *shortcutState, svcs ui.Services) *shortcutCtxCache {
	var cc *shortcutCtxCache
	for _, item := range s.ctxCaches {
		if item.svcs == svcs {
			cc = item
			break
		}
	}
	if cc == nil {
		cc = &shortcutCtxCache{svcs: svcs}
		if len(s.ctxCaches) >= 8 {
			copy(s.ctxCaches, s.ctxCaches[1:])
			s.ctxCaches[len(s.ctxCaches)-1] = cc
		} else {
			s.ctxCaches = append(s.ctxCaches, cc)
		}
	}
	if cc.gen != s.cacheGen {
		ctxCache := cc
		ctxCache.gen = s.cacheGen
		ctxCache.entries = ctxCache.entries[:0]
		for _, spec := range s.compiledSpecs {
			id := spec.id
			entry := compiledShortcutEntry{mods: spec.mods, key: spec.key}
			switch id {
			case "client.version.copy":
				entry.fn = func() {
					ctxCache.svcs.WriteClipboard(a.versionClipboardText(a.msg().ServerNotStarted()))
				}
			case "client.debug.copy":
				entry.fn = func() {
					ctxCache.svcs.WriteClipboard(a.debugSummaryClipboardText())
				}
			case "client.config.copy_path":
				entry.fn = func() {
					ctxCache.svcs.WriteClipboard(clientStateConfigPath())
				}
			case "pane.copy_id":
				entry.fn = func() {
					if win := a.ensureLayout().activeWindow(); win != nil && win.FocusedBlockID != "" {
						ctxCache.svcs.WriteClipboard(win.FocusedBlockID)
					}
				}
			case "pane.paste":
				entry.fn = func() {
					if _, v := a.activeTerminalBlock(); v != nil && v.term != nil {
						if text := ctxCache.svcs.ReadClipboard(); text != "" {
							v.term.Paste(text)
						}
					}
				}
			default:
				entry.fn = func() {
					a.executeShortcut(id)
				}
			}
			ctxCache.entries = append(ctxCache.entries, entry)
		}
		if s.compiledExtraCmdEq {
			if ctxCache.extraFn == nil {
				ctxCache.extraFn = func() {
					a.executeShortcut("client.font.increase")
				}
			}
		} else {
			ctxCache.extraFn = nil
		}
	}
	return cc
}

func (a *app) registerShortcuts(c *ui.Context) {
	s := &a.shortcuts
	if s.recording != "" {
		for name, key := range shortcutKeys {
			for bits := 0; bits < 16; bits++ {
				name, key, bits := name, key, bits
				var mods ui.Modifiers
				if bits&1 != 0 {
					mods |= ui.Ctrl
				}
				if bits&2 != 0 {
					mods |= ui.Alt
				}
				if bits&4 != 0 {
					mods |= ui.Super
				}
				if bits&8 != 0 {
					mods |= ui.Shift
				}
				m := mods
				s.recorder.OnShortcut(c, m, key, func() {
					if s.recording == "" {
						return
					}
					if key == ui.KeyEscape && m == 0 {
						a.setShortcutRecording("")
						return
					}
					parts := []string{}
					if m&ui.Cmd != 0 {
						parts = append(parts, "cmd")
					}
					if ui.Cmd != ui.Ctrl && m&ui.Ctrl != 0 {
						parts = append(parts, "ctrl")
					}
					if m&ui.Alt != 0 {
						parts = append(parts, "alt")
					}
					if ui.Cmd != ui.Super && m&ui.Super != 0 {
						parts = append(parts, "cmd")
					}
					if m&ui.Shift != 0 {
						parts = append(parts, "shift")
					}
					parts = append(parts, name)
					recID := s.recording
					combo := strings.Join(parts, "+")
					a.setShortcutRecording("")
					a.prefs.Shortcuts.set(recID, combo)
					a.preferencesChanged()
					a.syncShortcutMenu()
				})
			}
		}
		return
	}
	a.ensureCompiledShortcuts(s)
	cc := a.shortcutCacheForContext(s, c.Services())
	for _, entry := range cc.entries {
		c.OnWindowShortcut(entry.mods, entry.key, entry.fn)
	}
	if cc.extraFn != nil {
		c.OnWindowShortcut(ui.Cmd, ui.KeyEqual, cc.extraFn)
	}
}

func (a *app) shortcutConfigurationMenu(c *ui.Context) {
	_, p, _ := a.applyTheme(c)
	tx := a.tx(c)
	btn := settingsIconButton(c, "shortcuts-configuration", p, tx.ShortcutsConfigButton(), settingsIcon).
		Tooltip(tx.ShortcutsConfigButton())
	resetIc := agentResetIcon
	items := []phoneActionSheetItem{
		{
			label:       tx.ShortcutsResetRecorded(),
			icon:        &resetIc,
			destructive: true,
			run: func() {
				a.setShortcutRecording("")
				if len(a.prefs.Shortcuts.Recorded) == 0 {
					a.actionBlockedToast(tx.ShortcutsResetRecorded(), tx.ShortcutsResetBlocked())
					return
				}
				a.prefs.Shortcuts.Recorded = map[string]string{}
				a.prefs.Shortcuts.Order = nil
				a.preferencesChanged()
				a.syncShortcutMenu()
			},
		},
	}
	if isPhoneWorkspace(c) && a.useTouchUI(c) {
		a.attachAdaptiveMenuButton(c, p, btn, "shortcuts-configuration-sheet", tx.ShortcutsConfigButton(), items)
		return
	}
	btn.PopoverMenuButton(func(m *ui.Menu) {
		populateUIMenuFromActions(m, items)
	})
}

func (a *app) shortcutSettings(c *ui.Context, p uiPalette, card ui.Color) {
	t := c.Theme()
	_, _, _, searchBg, _, trackColor, _, _ := settingsSurfacesFor(t)
	locale := a.effectiveLocale(c)
	tx := locales.In(locale)
	s := &a.shortcuts
	ui.Column(c.Key("shortcut-settings")).Gap(0).Children(func() {
		ui.Row(c).FillWidth().Height(32).Radius(8).Padding(0, 10).Gap(7).AlignItems(ui.Center).
			Background(searchBg).Border(1, t.Text.Alpha(.11)).Children(func() {
			searchIcon.standardView(c, p.Muted)
			ui.TextInput(c.Key("shortcut-filter"), &s.query).Label(tx.ShortcutsFilterLabel()).
				Placeholder(tx.ShortcutsFilterPlaceholder()).FontSize(12.5).Grow(1).MinWidth(0).
				Background(ui.Color{}).Border(0, ui.Color{}).Padding(0).OnChange(a.cancelShortcutRecording)
			if s.query != "" {
				clr := ui.ButtonBase(c.Key("shortcut-filter-clear")).Size(18, 18).Radius(9).Center().Label(tx.SettingsClearSearch())
				if clr.Hovered() {
					clr.Background(t.Text.Alpha(.10))
				}
				clr.Children(func() { closeIcon.standardView(c, p.Muted) })
				clr.OnClick(func() {
					s.query = ""
					a.cancelShortcutRecording()
				})
			}
		})
		intro := tx.ShortcutsIntro()
		if runtime.GOOS != "darwin" {
			intro = tx.ShortcutsIntroCtrl()
		}
		settingsFootnote(c, p, intro)
		actions := a.prefs.Shortcuts.sortedIn(s.query, locale)
		actions = slices.DeleteFunc(actions, func(action shortcutAction) bool {
			return !shortcutSupported(action.ID) || action.RequiredArguments
		})
		if len(actions) == 0 {
			settingsCardGap(c)
			settingsCard(c, card, func() {
				ui.Row(c).Padding(24, 0).Center().Children(func() {
					ui.Text(c, tx.ShortcutsNoMatches()).FontSize(13).TextColor(p.Muted)
				})
			})
		}
		for start := 0; start < len(actions); {
			end := start + 1
			for end < len(actions) && actions[end].Category == actions[start].Category {
				end++
			}
			rows := actions[start:end]
			ui.Column(c.Key("group-" + rows[0].ID)).Gap(0).Children(func() {
				settingsHeading(c, p, shortcutCategoryTitle(tx, rows[0].Category))
				settingsCard(c, card, func() {
					for i, action := range rows {
						if i > 0 {
							settingsRule(c, p)
						}
						a.shortcutRow(c, p, trackColor, action)
					}
				})
				if rows[0].Category == "Global" {
					settingsFootnote(c, p, tx.ShortcutsGlobalUnavailable())
				}
			})
			start = end
		}
		settingsFootnote(c, p, tx.ShortcutsFooterNote())
	})
}
func (a *app) shortcutRow(c *ui.Context, p uiPalette, trackColor ui.Color, action shortcutAction) {
	t := c.Theme()
	_, _, _, _, _, _, segmentColor, _ := settingsSurfacesFor(t)
	locale := a.effectiveLocale(c)
	tx := locales.In(locale)
	actionTitle := shortcutActionTitle(locale, action)
	s := &a.shortcuts
	services := c.Services()
	key := a.prefs.Shortcuts.key(action.ID)
	ui.Column(c.Key(action.ID)).Children(func() {
		ui.Row(c).MinHeight(uiMetrics(false).SettingsRowHeight).Padding(6, 0).Gap(10).AlignItems(ui.Center).Children(func() {
			title := ui.Text(c, actionTitle).FontSize(13).TextColor(p.Text).Grow(1).MinWidth(0)
			if !shortcutSupported(action.ID) {
				title.Tooltip(shortcutUnavailableReason(tx, action.ID))
			}
			if action.RequiredArguments {
				ui.Box(c).Size(24, 24).Center().Tooltip(tx.ShortcutsArgsUnavailable()).Children(func() {
					infoIcon.standardView(c, p.Muted)
				})
				return
			}
			if s.recording == action.ID {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Button(c.Key("capture-"+action.ID), tx.ShortcutsTypeShortcut()).Bind(&s.recorder).OnUnmount(func() {
						if s.recording == action.ID {
							a.cancelShortcutRecording()
							services.Invalidate()
						}
					}).AutoFocus().Label(tx.ShortcutsRecordKeysLabel()).FontSize(12).MinWidth(132).Height(26).Radius(7).Padding(0, 10).
						Background(p.Accent.Alpha(.14)).TextColor(p.Accent).Border(1, p.Accent)
					ui.Button(c.Key("cancel-"+action.ID), "↶").Label(tx.ShortcutsCancelRecording()).
						FontSize(13).Padding(0).Size(26, 26).Radius(7).
						Background(trackColor).TextColor(p.Text).Border(1, t.Text.Alpha(.12)).
						OnClick(func() { a.setShortcutRecording("") })
					ui.Button(c.Key("remove-"+action.ID), "×").Label(tx.ShortcutsRemoveLabel(actionTitle)).
						FontSize(13).Padding(0).Size(26, 26).Radius(7).
						Background(trackColor).TextColor(p.Text).Border(1, t.Text.Alpha(.12)).
						Disabled(key == "").OnClick(func() {
						actID := action.ID
						a.setShortcutRecording("")
						a.prefs.Shortcuts.set(actID, "")
						a.preferencesChanged()
						a.syncShortcutMenu()
					})
				})
			} else {
				text := shortcutDisplay(key)
				label := tx.ShortcutsChangeLabel(actionTitle)
				btnBg := trackColor
				btnBorder := t.Text.Alpha(.14)
				btnFg := p.Text
				if text == "" {
					text = tx.ShortcutsRecordButton()
					label = tx.ShortcutsRecordLabel(actionTitle)
					btnBg = settingsButtonFill(t, segmentColor, false, false)
					btnBorder = t.Text.Alpha(.12)
					btnFg = p.Muted
				}
				button := ui.Button(c.Key("record-"+action.ID), text).Label(label).
					FontSize(12).MinWidth(118).Height(26).Radius(7).Padding(0, 10).
					Background(btnBg).TextColor(btnFg).Border(1, btnBorder).
					Disabled(!shortcutSupported(action.ID)).OnClick(func() { a.setShortcutRecording(action.ID) })
				if !shortcutSupported(action.ID) {
					button.Tooltip(shortcutUnavailableReason(tx, action.ID))
				}
			}
		})
		if winnerID := a.prefs.Shortcuts.winner(key); key != "" && winnerID != action.ID {
			winnerTitle := winnerID
			if wa, ok := shortcutActionByID(winnerID); ok {
				winnerTitle = shortcutActionTitle(locale, wa)
			}
			ui.Text(c, tx.ShortcutsConflict(winnerTitle)).FontSize(11.5).TextColor(p.Warning).Padding(0, 0, 8, 0)
		}
	})
}

// lua emits documented Kong configuration statements in increasing precedence.
func (p shortcutPreferences) lua() string {
	var out strings.Builder
	out.WriteString("-- Shortcuts recorded in Kong.\n")
	ids := make([]string, 0, len(p.Recorded))
	for id := range p.Recorded {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		pi, pj := p.priority(ids[i]), p.priority(ids[j])
		if pi == pj {
			return ids[i] < ids[j]
		}
		return pi > pj
	})
	for _, id := range ids {
		fallback := p
		fallback.Recorded = nil
		if old := fallback.key(id); old != "" {
			fmt.Fprintf(&out, "kong.unbind(%q, %q)\n", old, id)
		}
	}
	for _, id := range ids {
		if key := p.Recorded[id]; key != "" {
			fmt.Fprintf(&out, "kong.bind(%q, %q)\n", key, id)
		}
	}
	return out.String()
}

// settingsMenuItem retains the real native menu item so edited bindings update
// both its visible key equivalent and AppKit shortcut dispatch.
func (a *app) settingsMenuItem() *mygo.MenuItem {
	item := &mygo.MenuItem{ID: "settings", Label: a.msg().SettingsEllipsis(), Accelerator: a.settingsMenuAccelerator(), Click: func(_ *mygo.MenuItem, _ *mygo.Window) { a.openSettings() }}
	a.shortcuts.menu = item
	return item
}
func (a *app) settingsMenuAccelerator() string { return a.shortcutMenuAccelerator("client.settings") }
func (a *app) shortcutMenuAccelerator(id string) string {
	if a.shortcuts.recording != "" {
		return ""
	}
	key := a.prefs.Shortcuts.key(id)
	if a.prefs.Shortcuts.executableWinner(key) != id {
		return ""
	}
	if _, _, ok := parseShortcut(key); !ok {
		return ""
	}
	parts := strings.Split(normalizeShortcut(key), "+")
	for i, p := range parts {
		switch p {
		case "cmd":
			parts[i] = "CmdOrCtrl"
		case "ctrl":
			parts[i] = "Ctrl"
		case "alt":
			parts[i] = "Alt"
		case "shift":
			parts[i] = "Shift"
		default:
			parts[i] = strings.ToUpper(p)
		}
	}
	return strings.Join(parts, "+")
}

// closePaneMenuItemID names File > Close Pane, the item that binds
// client.close, as the native Close role did before.
const closePaneMenuItemID = "close-pane"

type shortcutNativeKey struct {
	item        *mygo.MenuItem
	accelerator string
}

func (a *app) attachShortcutMenu(menu *mygo.Menu) *mygo.Menu {
	a.shortcuts.nativeKeys = nil
	var visit func([]*mygo.MenuItem)
	visit = func(items []*mygo.MenuItem) {
		for _, item := range items {
			if item.ID != "settings" && (item.ID == "screensaver" || item.ID == "usage" || item.ID == "check-updates" || item.ID == closePaneMenuItemID || item.Accelerator != "") {
				a.shortcuts.nativeKeys = append(a.shortcuts.nativeKeys, shortcutNativeKey{item, item.Accelerator})
			}
			visit(item.Submenu)
		}
	}
	visit(menu.Items())
	a.syncShortcutMenu()
	return menu
}
func (a *app) syncShortcutMenu() {
	if item := a.shortcuts.menu; item != nil {
		item.SetAccelerator(a.settingsMenuAccelerator())
	}
	for _, native := range a.shortcuts.nativeKeys {
		key := native.accelerator
		if native.item.Role == mygo.RoleClose || native.item.ID == closePaneMenuItemID {
			native.item.SetAccelerator(a.shortcutMenuAccelerator("client.close"))
			continue
		}
		if native.item.Role == mygo.RoleToggleFullScreen {
			native.item.SetAccelerator(a.shortcutMenuAccelerator("client.window.fullscreen.toggle"))
			continue
		}
		if native.item.ID == "screensaver" {
			native.item.SetAccelerator(a.shortcutMenuAccelerator("client.screensaver"))
			continue
		}
		if native.item.ID == "check-updates" {
			native.item.SetAccelerator(a.shortcutMenuAccelerator("client.update.check"))
			continue
		}
		if native.item.ID == "usage" {
			native.item.SetAccelerator(a.shortcutMenuAccelerator("client.usage.open"))
			continue
		}
		if a.shortcuts.recording != "" {
			key = ""
		} else {
			normalized := normalizeShortcut(strings.ReplaceAll(strings.ToLower(key), "cmdorctrl", "cmd"))
			if winner := a.prefs.Shortcuts.executableWinner(normalized); winner != "" && a.prefs.Shortcuts.priority(winner) < 20000 {
				key = ""
			}
		}
		native.item.SetAccelerator(key)
	}
}
func (a *app) setShortcutRecording(id string) {
	if id != "" && !shortcutSupported(id) {
		return
	}
	a.shortcuts.recording = id
	a.syncShortcutMenu()
}

// cancelShortcutRecording must run when the Settings window closes. It is
// safe to call more than once and restores native accelerators immediately.
func (a *app) cancelShortcutRecording() {
	if a.shortcuts.recording == "" {
		return
	}
	a.shortcuts.recording = ""
	a.syncShortcutMenu()
}

// shortcutSettingsDidNavigate must run after settings navigation or history.
func (a *app) shortcutSettingsDidNavigate() {
	if a.settings.selected != settingsCategoryIndex("general") || a.settings.subpage != "shortcuts" {
		a.cancelShortcutRecording()
	}
}

func (a *app) windowSupportsFullScreen(target *mygo.Window) bool {
	return target != nil && target != a.settingsWin && target != a.themes.editor
}

type shortcutWindow interface {
	IsDestroyed() bool
	Close()
	ToggleFullScreen()
	Invalidate()
}

// closeFocusedPane closes the active tab of a focused Right Panel (closing the
// Right Panel itself when its last tab closes), or closes the pane that has the
// focus in the active workspace window, and the workspace window with it when
// that was its last pane. It reports whether something closed: the last pane of
// the only window stays, so the caller closes that window instead.
func (a *app) closeFocusedPane() bool {
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if win == nil || win.FocusedBlockID == "" {
		return false
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk != nil && blk.Kind == blockKindRightPanel && a.closeActiveRightPanelSurface(blk.ID) {
		return true
	}
	// Never close the sole draft primary chat pane and leave an orphaned Right Panel behind.
	if blk != nil && blk.Kind == blockKindAgentChat && !a.isCompanionBlock(blk) && blk.SessionID == "" && a.countPrimaryChatBlocksInWindow(win) == 1 {
		if rpBlk := a.findOwnedRightPanelBlock(win, blk); rpBlk != nil {
			if a.closeActiveRightPanelSurface(rpBlk.ID) {
				return true
			}
			if wl.closeBlock(rpBlk.ID) {
				win.FocusedBlockID = blk.ID
				a.syncAgentAttachments()
				a.recordWorkspaceNav()
				a.invalidateAllWindows()
				return true
			}
		}
	}
	isSideChat := blk != nil && (len(blk.SideChatTabs) > 0 || (blk.Kind == blockKindRightPanel && a.rightPanelHasSideChat(blk.ID)))
	if blk != nil && !isSideChat {
		if sess, ok := a.agentFindSession(blk.SessionID); ok {
			isSideChat = sess.IsHiddenChild()
		}
	}
	if isSideChat {
		if !a.closeSideChatPaneBlock(blk) {
			return false
		}
	} else if !wl.closeBlock(win.FocusedBlockID) {
		return false
	} else {
		a.syncAgentAttachments()
	}
	a.recordWorkspaceNav()
	a.invalidateAllWindows()
	return true
}

// performCloseShortcut is Close (⌘W): the main window loses its focused
// pane first, and closes itself only once that was the last one. Windows
// of their own, as Settings and the theme editor, close whole.
func (a *app) performCloseShortcut(target *mygo.Window) bool {
	if target == nil || target.IsDestroyed() {
		return false
	}
	if target == a.win && a.usage.open {
		if a.usage.priceDialogOpen {
			a.usage.priceDialogOpen = false
			a.invalidateAllWindows()
			return true
		}
		if a.usage.modelDialogOpen {
			a.usage.modelDialogOpen = false
			a.invalidateAllWindows()
			return true
		}
		a.closeUsage()
		return true
	}
	if target == a.win && a.closeFocusedPane() {
		return true
	}
	return performShortcutWindowAction("client.close", target)
}

func performShortcutWindowAction(id string, target shortcutWindow) bool {
	if target == nil || target.IsDestroyed() {
		return false
	}
	switch id {
	case "client.window.close", "client.close":
		target.Close()
	case "client.window.fullscreen.toggle":
		target.ToggleFullScreen()
		target.Invalidate()
	default:
		return false
	}
	return true
}
