package remotedesktop

import (
	"slices"
	"strings"

	"kong/internal/kongproto"
	"kong/locales"
)

// Each app has the keys that belong to it: Back and Reload in a browser, Stop in
// a terminal. The user adds their own, and what they change is theirs on every
// device (Host.RemoteKeys).

// rdCombo is a key with its modifiers, as the computer takes them.
type rdCombo struct {
	key  string
	mods []string
}

// rdBuiltInKey is a key Kong brings. mac is for a Mac, pc for Windows and
// Linux. One without a combo does not exist there.
type rdBuiltInKey struct {
	name    func(locales.Messages) string
	mac, pc rdCombo
}

func rdPress(key string, mods ...string) rdCombo { return rdCombo{key: key, mods: mods} }

var rdBuiltInKeys = map[string]rdBuiltInKey{
	"back":            {locales.Messages.RdKeyBack, rdPress("[", "cmd"), rdPress("arrowleft", "alt")},
	"forward":         {locales.Messages.RdKeyForward, rdPress("]", "cmd"), rdPress("arrowright", "alt")},
	"reload":          {locales.Messages.RdKeyReload, rdPress("r", "cmd"), rdPress("r", "ctrl")},
	"address":         {locales.Messages.RdKeyAddress, rdPress("l", "cmd"), rdPress("l", "ctrl")},
	"new_tab":         {locales.Messages.RdKeyNewTab, rdPress("t", "cmd"), rdPress("t", "ctrl")},
	"close_tab":       {locales.Messages.RdKeyCloseTab, rdPress("w", "cmd"), rdPress("w", "ctrl")},
	"reopen_tab":      {locales.Messages.RdKeyReopenTab, rdPress("t", "shift", "cmd"), rdPress("t", "ctrl", "shift")},
	"find":            {locales.Messages.RdKeyFind, rdPress("f", "cmd"), rdPress("f", "ctrl")},
	"undo":            {locales.Messages.RdKeyUndo, rdPress("z", "cmd"), rdPress("z", "ctrl")},
	"redo":            {locales.Messages.RdKeyRedo, rdPress("z", "shift", "cmd"), rdPress("y", "ctrl")},
	"copy":            {locales.Messages.RdKeyCopy, rdPress("c", "cmd"), rdPress("c", "ctrl")},
	"paste":           {locales.Messages.RdKeyPaste, rdPress("v", "cmd"), rdPress("v", "ctrl")},
	"save":            {locales.Messages.RdKeySave, rdPress("s", "cmd"), rdPress("s", "ctrl")},
	"select_all":      {locales.Messages.RdKeySelectAll, rdPress("a", "cmd"), rdPress("a", "ctrl")},
	"close":           {locales.Messages.RdKeyClose, rdPress("w", "cmd"), rdPress("w", "ctrl")},
	"bold":            {locales.Messages.RdKeyBold, rdPress("b", "cmd"), rdPress("b", "ctrl")},
	"folder_up":       {locales.Messages.RdKeyFolderUp, rdPress("arrowup", "cmd"), rdPress("arrowup", "alt")},
	"new_folder":      {locales.Messages.RdKeyNewFolder, rdPress("n", "shift", "cmd"), rdPress("n", "ctrl", "shift")},
	"quick_look":      {locales.Messages.RdKeyQuickLook, rdPress("space"), rdCombo{}},
	"interrupt":       {locales.Messages.RdKeyInterrupt, rdPress("c", "ctrl"), rdPress("c", "ctrl")},
	"last_command":    {locales.Messages.RdKeyLastCommand, rdPress("arrowup"), rdPress("arrowup")},
	"clear":           {locales.Messages.RdKeyClear, rdPress("l", "ctrl"), rdPress("l", "ctrl")},
	"shell_tab":       {locales.Messages.RdKeyNewTab, rdPress("t", "cmd"), rdPress("t", "ctrl", "shift")},
	"shell_paste":     {locales.Messages.RdKeyPaste, rdPress("v", "cmd"), rdPress("v", "ctrl", "shift")},
	"open_file":       {locales.Messages.RdKeyOpenFile, rdPress("p", "cmd"), rdPress("p", "ctrl")},
	"commands":        {locales.Messages.RdKeyCommands, rdPress("p", "shift", "cmd"), rdPress("p", "ctrl", "shift")},
	"find_everywhere": {locales.Messages.RdKeyFindEverywhere, rdPress("f", "shift", "cmd"), rdPress("f", "ctrl", "shift")},
	"comment":         {locales.Messages.RdKeyComment, rdPress("/", "cmd"), rdPress("/", "ctrl")},
	"run":             {locales.Messages.RdKeyRun, rdPress("r", "cmd"), rdCombo{}},
	"build":           {locales.Messages.RdKeyBuild, rdPress("b", "cmd"), rdCombo{}},
	"stop_run":        {locales.Messages.RdKeyInterrupt, rdPress(".", "cmd"), rdCombo{}},
	"open_quickly":    {locales.Messages.RdKeyOpenFile, rdPress("o", "shift", "cmd"), rdCombo{}},
	"slide_next":      {locales.Messages.RdKeySlideNext, rdPress("arrowright"), rdPress("arrowright")},
	"slide_previous":  {locales.Messages.RdKeySlidePrevious, rdPress("arrowleft"), rdPress("arrowleft")},
	"show_start":      {locales.Messages.RdKeyShowStart, rdPress("return", "shift", "cmd"), rdPress("f5")},
	"keynote_start":   {locales.Messages.RdKeyShowStart, rdPress("p", "alt", "cmd"), rdCombo{}},
	"show_end":        {locales.Messages.RdKeyShowEnd, rdPress("escape"), rdPress("escape")},
	"play":            {locales.Messages.RdKeyPlay, rdPress("space"), rdPress("space")},
	"skip_back":       {locales.Messages.RdKeySkipBack, rdPress("arrowleft"), rdPress("arrowleft")},
	"skip_ahead":      {locales.Messages.RdKeySkipAhead, rdPress("arrowright"), rdPress("arrowright")},
	"spotlight":       {locales.Messages.RdKeySearch, rdPress("space", "cmd"), rdCombo{}},
	"mission_control": {locales.Messages.RdKeyAllWindows, rdPress("arrowup", "ctrl"), rdCombo{}},
	"start_menu":      {locales.Messages.RdKeyStartMenu, rdCombo{}, rdPress("command")},
	"task_view":       {locales.Messages.RdKeyAllWindows, rdCombo{}, rdPress("tab", "cmd")},
	"switch_app":      {locales.Messages.RdKeySwitchApp, rdPress("tab", "cmd"), rdPress("tab", "alt")},
	"show_desktop":    {locales.Messages.RdKeyShowDesktop, rdCombo{}, rdPress("d", "cmd")},
}

// rdKeySets are the keys of each kind of app. An app belongs to the first kind
// that names a part of what the computer calls it: its bundle ID on a Mac, its
// program file on Windows, its window class on Linux.
var rdKeySets = []struct {
	apps []string
	keys []string
}{
	{[]string{"dt.xcode"}, []string{"run", "stop_run", "build", "open_quickly", "find_everywhere", "undo", "save"}},
	{[]string{"safari", "chrom", "msedge", "edgemac", "firefox", "thebrowser", "brave", "vivaldi", "opera", "kagi", "duckduckgo"},
		[]string{"back", "forward", "reload", "address", "new_tab", "close_tab", "reopen_tab", "find"}},
	{[]string{"apple.finder", "explorer.exe", "nautilus", "dolphin", "thunar", "nemo"},
		[]string{"back", "folder_up", "quick_look", "copy", "paste", "new_folder", "find", "undo"}},
	{[]string{"terminal", "iterm", "ghostty", "warp", "kitty", "alacritty", "wezterm", "powershell", "pwsh", "cmd.exe", "konsole", "ptyxis", "xterm"},
		[]string{"interrupt", "last_command", "clear", "shell_paste", "shell_tab"}},
	{[]string{"vscode", "vscodium", "code.exe", "code.code", "cursor", "todesktop.230313mzl4w4u92", "windsurf", "trae", "dev.zed", "zed.exe"},
		[]string{"save", "undo", "redo", "open_file", "commands", "find_everywhere", "comment"}},
	{[]string{"keynote"}, []string{"slide_next", "slide_previous", "keynote_start", "show_end", "undo"}},
	{[]string{"powerpoint", "powerpnt"}, []string{"slide_next", "slide_previous", "show_start", "show_end", "undo"}},
	{[]string{"quicktime", "vlc", "iina", "mpv", "apple.tv", "potplayer"}, []string{"play", "skip_back", "skip_ahead"}},
	{[]string{"iwork.pages", "microsoft.word", "winword", "apple.notes", "textedit", "obsidian", "notion"},
		[]string{"undo", "redo", "bold", "copy", "paste", "find", "select_all"}},
}

var (
	rdOtherAppKeys = []string{"undo", "copy", "paste", "find", "save", "select_all", "close"}
	rdComputerKeys = []string{"spotlight", "mission_control", "start_menu", "task_view", "switch_app", "show_desktop", "copy", "paste", "undo"}
)

// remoteIsMac reports whether the computer has a Mac's keys. One that has not
// said what it is counts as a Mac.
func (r *Controller) remoteIsMac(st *remoteDesktopState) bool {
	platform := r.remoteDesktopHostPlatform(st)
	return platform == "" || platform == "macos"
}

// rdComputerKeysFor is the app name of the whole computer's row.
const rdComputerKeysFor = "computer"

func rdKeySetFor(app string) []string {
	if app == rdComputerKeysFor {
		return rdComputerKeys
	}
	for _, set := range rdKeySets {
		if slices.ContainsFunc(set.apps, func(part string) bool { return strings.Contains(app, part) }) {
			return set.keys
		}
	}
	return rdOtherAppKeys
}

// rdAppKeyRow turns keys into a row for a Mac or another computer. A key that
// Kong does not know, or that the computer does not have, is left out.
func rdAppKeyRow(tx locales.Messages, keys []kongproto.RemoteKey, mac bool) []rdAppKeyItem {
	row := make([]rdAppKeyItem, 0, len(keys))
	for i, k := range keys {
		item := rdAppKeyItem{at: i, name: k.Name, combo: rdCombo{key: k.Key, mods: k.Mods}}
		if k.ID != "" {
			known := rdBuiltInKeys[k.ID]
			item.combo = known.pc
			if mac {
				item.combo = known.mac
			}
			if item.combo.key == "" {
				continue
			}
			item.name = known.name(tx)
		}
		if item.name == "" {
			item.name = rdComboText(tx, item.combo, mac)
		}
		row = append(row, item)
	}
	return row
}

type rdAppKeyItem struct {
	at    int // its place in the row as it is kept
	name  string
	combo rdCombo
}

// rdKeyNames are the names of keys that are no letter.
var rdKeyNames = map[string]string{
	"arrowleft": "←", "arrowright": "→", "arrowup": "↑", "arrowdown": "↓",
	"return": "↩", "escape": "Esc", "tab": "Tab", "backspace": "⌫", "delete": "Del",
	"pageup": "PgUp", "pagedown": "PgDn", "home": "Home", "end": "End",
}

// rdComboText writes a combo as the computer's own menus do: ⇧⌘D on a Mac,
// Ctrl+Shift+D elsewhere.
func rdComboText(tx locales.Messages, combo rdCombo, mac bool) string {
	key := rdKeyNames[combo.key]
	switch {
	case key != "":
	case combo.key == "space":
		key = tx.RdKeySpace()
	case combo.key == "command":
		key = "Win"
	default:
		key = strings.ToUpper(combo.key)
	}
	var b strings.Builder
	for _, mod := range []struct{ id, sign, word string }{{"ctrl", "⌃", "Ctrl"}, {"alt", "⌥", "Alt"}, {"shift", "⇧", "Shift"}, {"cmd", "⌘", "Win"}} {
		if !slices.Contains(combo.mods, mod.id) {
			continue
		}
		if mac {
			b.WriteString(mod.sign)
		} else {
			b.WriteString(mod.word + "+")
		}
	}
	return b.String() + key
}
