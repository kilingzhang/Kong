//go:build !ios && !android

package botbrowser

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"unicode"
)

type keyInfo struct {
	code string
	vk   int
	text string
}

var namedKeys = map[string]keyInfo{
	"Enter": {"Enter", 13, "\r"}, "Tab": {"Tab", 9, ""}, "Escape": {"Escape", 27, ""}, "Backspace": {"Backspace", 8, ""},
	"Delete": {"Delete", 46, ""}, "Space": {"Space", 32, " "}, "ArrowUp": {"ArrowUp", 38, ""}, "ArrowDown": {"ArrowDown", 40, ""},
	"ArrowLeft": {"ArrowLeft", 37, ""}, "ArrowRight": {"ArrowRight", 39, ""}, "Home": {"Home", 36, ""}, "End": {"End", 35, ""},
	"PageUp": {"PageUp", 33, ""}, "PageDown": {"PageDown", 34, ""},
}

var keyAliases = map[string]string{
	"return": "Enter", "esc": "Escape", "up": "ArrowUp", "down": "ArrowDown", "left": "ArrowLeft", "right": "ArrowRight", "del": "Delete", " ": "Space",
}

const (
	modAlt   = 1
	modCtrl  = 2
	modMeta  = 4
	modShift = 8
)

// Mods says which keys are held with another.
func Mods(alt, ctrl, meta, shift bool) (mods int) {
	for _, m := range []struct {
		held bool
		mod  int
	}{{alt, modAlt}, {ctrl, modCtrl}, {meta, modMeta}, {shift, modShift}} {
		if m.held {
			mods |= m.mod
		}
	}
	return mods
}

// editCommands are what a Mac's menus do with these keys. A browser without a
// window has a clipboard of its own, apart from the user's.
var editCommands = map[string]string{"a": "selectAll", "z": "undo", "c": "copy", "x": "cut", "v": "paste"}

// keyOf describes a key as the browser wants it.
func keyOf(name string) map[string]any {
	if k, ok := namedKeys[name]; ok {
		key := name
		if name == "Space" {
			key = " "
		}
		out := map[string]any{"key": key, "code": k.code, "windowsVirtualKeyCode": k.vk}
		if k.text != "" {
			out["text"] = k.text
		}
		return out
	}
	r := []rune(name)[0]
	out := map[string]any{"key": name}
	switch up := unicode.ToUpper(r); {
	case up >= 'A' && up <= 'Z':
		out["code"], out["windowsVirtualKeyCode"] = "Key"+string(up), int(up)
		if unicode.IsUpper(r) {
			out["modifiers"] = modShift
		}
	case r >= '0' && r <= '9':
		out["code"], out["windowsVirtualKeyCode"] = "Digit"+string(r), int(r)
	case r == ' ':
		out["code"], out["windowsVirtualKeyCode"] = "Space", 32
	}
	return out
}

// parseKey reads a key such as "Enter", "Shift+Tab" or "Mod+A".
func parseKey(text string) (map[string]any, error) {
	parts, mods := strings.Split(strings.TrimSpace(text), "+"), 0
	for _, m := range parts[:len(parts)-1] {
		switch strings.ToLower(strings.TrimSpace(m)) {
		case "shift":
			mods |= modShift
		case "alt", "option":
			mods |= modAlt
		case "control", "ctrl":
			mods |= modCtrl
		case "meta", "cmd", "command":
			mods |= modMeta
		case "mod":
			if runtime.GOOS == "darwin" {
				mods |= modMeta
			} else {
				mods |= modCtrl
			}
		default:
			return nil, fmt.Errorf("there is no key %s", quote(text))
		}
	}
	name := parts[len(parts)-1]
	if full := keyAliases[strings.ToLower(name)]; full != "" {
		name = full
	}
	for known := range namedKeys {
		if strings.EqualFold(known, name) {
			name = known
		}
	}
	if _, ok := namedKeys[name]; !ok && len([]rune(name)) != 1 {
		return nil, fmt.Errorf("there is no key %s", quote(text))
	}
	if mods&(modCtrl|modMeta) != 0 && mods&modShift == 0 {
		name = lowerLetter(name)
	}
	return pressed(name, mods), nil
}

func lowerLetter(name string) string {
	if len(name) == 1 {
		return strings.ToLower(name)
	}
	return name
}

// pressed describes a key held with others.
func pressed(name string, mods int) map[string]any {
	k := keyOf(name)
	if own, _ := k["modifiers"].(int); own != 0 {
		mods |= own
	}
	k["modifiers"] = mods
	if mods&(modCtrl|modMeta) != 0 {
		delete(k, "text")
		if c := editCommands[strings.ToLower(name)]; c != "" && runtime.GOOS == "darwin" && mods == modMeta {
			k["commands"] = []string{c}
		}
	} else if len([]rune(name)) == 1 {
		k["text"] = name
	}
	return k
}

func (t *tab) keyPress(ctx context.Context, text string) error {
	k, err := parseKey(text)
	if err != nil {
		return err
	}
	return t.sendKey(ctx, k)
}

func (t *tab) sendKey(ctx context.Context, k map[string]any) error {
	k["type"] = "rawKeyDown"
	if k["text"] != nil {
		k["type"] = "keyDown"
	}
	if err := t.step(ctx, "Input.dispatchKeyEvent", k); err != nil || t.asks() != nil {
		return err
	}
	k["type"] = "keyUp"
	delete(k, "text")
	delete(k, "commands")
	return t.step(ctx, "Input.dispatchKeyEvent", k)
}
