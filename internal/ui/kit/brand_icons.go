package kit

import (
	"fmt"
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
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

func normalizeEngineBrandKey(engine string) string {
	v := strings.ToLower(strings.TrimSpace(engine))
	v = strings.ReplaceAll(v, " ", "")
	v = strings.ReplaceAll(v, "-", "")
	v = strings.ReplaceAll(v, "_", "")
	return v
}

// EngineBrandIcon returns the bundled brand IconRef for an AI engine identifier.
func EngineBrandIcon(engine string) IconRef {
	v := normalizeEngineBrandKey(engine)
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

// EngineBrandOpticalSize scales a target visual icon height so marks with wide
// internal viewBox padding (such as Claude's) match full-bleed marks optically.
func EngineBrandOpticalSize(engine string, targetSize float32) float32 {
	switch normalizeEngineBrandKey(engine) {
	case "claudecode", "claude":
		return targetSize * 1.24
	case "kimi":
		return targetSize * 1.12
	case "opencode":
		return targetSize * 1.05
	default:
		return targetSize
	}
}

// EngineBrandColor returns the semantic brand tint for an AI engine icon so
// Sessions, Pulse, and Usage render matching provider colors.
func EngineBrandColor(engine string, dark bool, fallback s.Color, emphasized, compactRest bool) s.Color {
	if compactRest {
		return fallback
	}
	alpha := float32(0.72)
	if dark {
		alpha = 0.80
	}
	if emphasized {
		alpha = 0.92
	}
	v := normalizeEngineBrandKey(engine)
	switch v {
	case "codex", "openai":
		if dark {
			return s.Hex("#7c6df0").Alpha(alpha)
		}
		return s.Hex("#6c63ff").Alpha(alpha)
	case "claudecode", "claude":
		return s.Hex("#d97757").Alpha(alpha)
	case "antigravity":
		return s.Hex("#5b87bf").Alpha(alpha)
	case "gemini", "geminicli":
		return s.Hex("#4c8bf5").Alpha(alpha)
	case "grok":
		if dark {
			return s.Hex("#a5b4fc").Alpha(alpha)
		}
		return s.Hex("#4f46e5").Alpha(alpha)
	case "opencode":
		return s.Hex("#5b9bbd").Alpha(alpha)
	case "pi":
		return s.Hex("#4d9f8a").Alpha(alpha)
	case "cursor":
		if dark {
			return s.Hex("#8ea6c2").Alpha(alpha)
		}
		return s.Hex("#6b7f99").Alpha(alpha)
	case "muse":
		return s.Hex("#0866ff").Alpha(alpha)
	default:
		if emphasized {
			return fallback.Alpha(0.88)
		}
		return fallback
	}
}
