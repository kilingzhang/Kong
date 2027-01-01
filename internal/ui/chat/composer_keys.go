package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"strings"
)

func agentComposerSubmitKey(k ui.TextKey, touchControls bool) bool {
	if k.Key != ui.KeyEnter {
		return false
	}
	if touchControls {
		return k.Mods == ui.Cmd || k.Mods == ui.Super
	}
	return k.Mods == 0 || k.Mods == ui.Cmd || k.Mods == ui.Super
}

// agentComposerAlternateSubmitKey reports whether k requests the alternate
// running-turn follow-up mode (Steer when default is Queue, or Queue when
// default is Steer). On desktop, ⌘↩ / Super+↩ overrides plain ↩; on touch
// devices with a hardware keyboard (where ⌘↩ is primary submit), ⌘⇧↩, ⌘⌥↩,
// or Ctrl+↩ triggers the alternate mode.
func AgentComposerAlternateSubmitKey(k ui.TextKey, touchControls bool) bool {
	if k.Key != ui.KeyEnter {
		return false
	}
	if !touchControls {
		return k.Mods == ui.Cmd || k.Mods == ui.Super
	}
	return k.Mods == (ui.Cmd|ui.Shift) ||
		k.Mods == (ui.Super|ui.Shift) ||
		k.Mods == (ui.Cmd|ui.Alt) ||
		k.Mods == (ui.Super|ui.Alt) ||
		(ui.Cmd != ui.Ctrl && k.Mods == ui.Ctrl)
}

func agentComposerSubmitHint() string {
	if kit.UsesTouchControls() {
		return " (⌘↩)"
	}
	return " (↩)"
}

func isPromptWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func (pv *PaneView) cachedPromptUltrathink() string {
	if pv == nil {
		return "none"
	}
	if pv.CompFocus.ultraCacheMode != "" && pv.CompFocus.ultraCacheDraft == pv.Draft {
		return pv.CompFocus.ultraCacheMode
	}
	mode := ReadPromptUltrathink(pv.Draft)
	pv.CompFocus.ultraCacheDraft = pv.Draft
	pv.CompFocus.ultraCacheMode = mode
	return mode
}

// readPromptUltrathink reports whether prompt activates Claude Ultrathink via a
// leading keyword ("prefix"), an in-body keyword ("body"), or not at all ("none").
func ReadPromptUltrathink(prompt string) string {
	const kw = "ultrathink"
	lower := strings.ToLower(prompt)
	searchFrom := 0
	sawPrefix := false
	for {
		rel := strings.Index(lower[searchFrom:], kw)
		if rel < 0 {
			break
		}
		start := searchFrom + rel
		end := start + len(kw)
		searchFrom = end
		if start > 0 && isPromptWordByte(lower[start-1]) {
			continue
		}
		if end < len(lower) && isPromptWordByte(lower[end]) {
			continue
		}
		if !sawPrefix && strings.TrimSpace(prompt[:start]) == "" {
			sawPrefix = true
			continue
		}
		return "body"
	}
	if sawPrefix {
		return "prefix"
	}
	return "none"
}
