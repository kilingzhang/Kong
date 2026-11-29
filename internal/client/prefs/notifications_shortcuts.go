package prefs

import (
	"runtime"
	"strings"
)

type StatusNotificationPreferences struct {
	Enabled   bool   `json:"enabled"`
	Tabs      bool   `json:"tabs"`
	System    bool   `json:"system"`
	Dock      bool   `json:"dock"`
	Sound     bool   `json:"sound"`
	SoundName string `json:"soundName"`
}

//archlint:allow ARCH-STATE flat user preferences.json persistence schema
type NotificationPreferences struct {
	Position          int                           `json:"position"`
	Tabs              bool                          `json:"tabs"`
	System            bool                          `json:"system"`
	Dock              bool                          `json:"dock"`
	Sounds            bool                          `json:"sounds"`
	Terminal          bool                          `json:"terminal"`
	TailscaleSignIn   bool                          `json:"tailscaleSignIn"`
	TailscaleApproval bool                          `json:"tailscaleApproval"`
	TailscaleFailures bool                          `json:"tailscaleFailures"`
	Volume            float64                       `json:"volume"`
	Working           StatusNotificationPreferences `json:"working"`
	Blocked           StatusNotificationPreferences `json:"blocked"`
	Error             StatusNotificationPreferences `json:"error"`
	Done              StatusNotificationPreferences `json:"done"`
}

func DefaultNotificationPreferences() NotificationPreferences {
	active := StatusNotificationPreferences{true, true, true, true, true, "Attention"}
	p := NotificationPreferences{
		Position:          5,
		Tabs:              true,
		System:            true,
		Dock:              true,
		Sounds:            false,
		Terminal:          false,
		TailscaleSignIn:   true,
		TailscaleApproval: true,
		TailscaleFailures: true,
		Volume:            .6,
		Blocked:           active,
		Error:             active,
		Done:              active,
	}
	p.Working = StatusNotificationPreferences{Enabled: true, Tabs: true, SoundName: "Loading"}
	p.Error.SoundName = "Error"
	p.Done.SoundName = "Success"
	return p
}

func NotificationStatusAlias(name string) string {
	switch name {
	case "warning":
		return "blocked"
	case "danger":
		return "error"
	case "success":
		return "done"
	default:
		return name
	}
}

func (p *NotificationPreferences) Status(name string) *StatusNotificationPreferences {
	switch NotificationStatusAlias(name) {
	case "working":
		return &p.Working
	case "blocked":
		return &p.Blocked
	case "error":
		return &p.Error
	case "done":
		return &p.Done
	}
	return nil
}

// NotificationSoundsSupported reports whether the current OS supports notification sound cues.
func NotificationSoundsSupported() bool {
	return runtime.GOOS == "darwin" || runtime.GOOS == "windows" || runtime.GOOS == "linux"
}

func (p NotificationPreferences) SoundEnabled(s *StatusNotificationPreferences) bool {
	return s != nil && s.Enabled && p.Sounds && s.Sound
}

func (p *NotificationPreferences) ActivityPolicy(status string, hasProgress bool) (s *StatusNotificationPreferences, inAppOnly bool) {
	switch status {
	case "progress", "downloading", "loading", "available", "info", "accent":
		return &p.Working, true
	case "working":
		return &p.Working, hasProgress
	default:
		return p.Status(status), false
	}
}

// Recorded overrides precede file bindings and built-in defaults. An empty
// override explicitly disables an action's default binding.
type ShortcutPreferences struct {
	Recorded     map[string]string `json:"recorded,omitempty"`
	Order        []string          `json:"order,omitempty"`
	FileBindings []ShortcutBinding `json:"fileBindings,omitempty"`
}

type ShortcutBinding struct {
	Action string `json:"action"`
	Key    string `json:"key"`
}

func DefaultShortcutPreferences() ShortcutPreferences {
	return ShortcutPreferences{Recorded: map[string]string{}}
}

func (p *ShortcutPreferences) Set(id, key string) {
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

func NormalizeShortcut(s string) string {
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
