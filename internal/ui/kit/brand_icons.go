package kit

import (
	"fmt"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
	brandresources "kong/resources/brand"
)

// LobeHub Icons copyright (c) 2023 LobeHub, MIT licensed. These are the
// official provider marks from https://lobehub.com/icons/lobehub, kept as
// filled currentColor paths so they tint with the surrounding text. The
// source commit and per-file checksums are recorded in
// resources/brand/manifest.json.

var brandIconCache sync.Map

// brandSVG returns a shared provider mark. Draw it with ui.Icon, or through
// IconRef.View, so its currentColor follows the row's text color.
func brandSVG(name string) *ui.SVG {
	if cached, ok := brandIconCache.Load(name); ok {
		return cached.(*ui.SVG)
	}
	data, err := brandresources.Assets.ReadFile(name)
	if err != nil {
		panic(fmt.Sprintf("brand icon %q is not bundled: %v", name, err))
	}
	svg := ui.MustParseSVG(data)
	existing, _ := brandIconCache.LoadOrStore(name, svg)
	return existing.(*ui.SVG)
}

// brandIcon returns a bundled provider or coding-agent mark by file name,
// for example brandIcon("deepseek.svg"). resources/brand/manifest.json lists
// every available mark.
func brandIcon(name string) IconRef {
	return IconRef{SVG: brandSVG(name)}
}

// EngineBrandIcon returns the bundled brand IconRef for an AI engine identifier.
func EngineBrandIcon(engine string) IconRef {
	v := strings.ToLower(strings.TrimSpace(engine))
	if v == "" {
		v = "codex"
	}
	switch v {
	case "antigravity":
		return AntigravityBrandIcon
	case "claudecode", "claude":
		return ClaudeCodeBrandIcon
	case "pi":
		return PiBrandIcon
	case "opencode":
		return OpenCodeBrandIcon
	case "cursor":
		return CursorBrandIcon
	case "grok":
		return GrokBrandIcon
	case "kimi":
		return KimiBrandIcon
	default:
		return CodexBrandIcon
	}
}
