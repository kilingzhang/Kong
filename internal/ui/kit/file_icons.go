package kit

import (
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/previewfmt"
)

var (
	fileGoInfinitySVG = ui.MustParseSVG([]byte(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round">` +
			`<path d="M5.1 5.3a2.7 2.7 0 1 0 0 5.4c1.6 0 2.5-1.4 2.9-2.7.4-1.3 1.3-2.7 2.9-2.7a2.7 2.7 0 1 1 0 5.4c-1.6 0-2.5-1.4-2.9-2.7-.4-1.3-1.3-2.7-2.9-2.7Z"/>` +
			`</svg>`,
	))
	fileDocOutlineSVG = ui.MustParseSVG([]byte(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
			`<path d="M4.2 2.4h5l3 3v8.2a1 1 0 0 1-1 1H4.2a1 1 0 0 1-1-1V3.4a1 1 0 0 1 1-1Z"/>` +
			`<path d="M9.2 2.4v3h3"/>` +
			`<path d="M5.6 8.3h4.8M5.6 10.9h3.4"/>` +
			`</svg>`,
	))
	fileBracesSVG = ui.MustParseSVG([]byte(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round">` +
			`<path d="M6.2 3.2c-1.1 0-1.6.6-1.6 1.6v1.6c0 .8-.4 1.3-1.2 1.6.8.3 1.2.8 1.2 1.6v1.6c0 1 .5 1.6 1.6 1.6"/>` +
			`<path d="M9.8 3.2c1.1 0 1.6.6 1.6 1.6v1.6c0 .8.4 1.3 1.2 1.6-.8.3-1.2.8-1.2 1.6v1.6c0 1-.5 1.6-1.6 1.6"/>` +
			`</svg>`,
	))
	fileShellSVG = ui.MustParseSVG([]byte(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
			`<path d="M3.2 4.8L6.8 8l-3.6 3.2M8.2 11.4h4.6"/>` +
			`</svg>`,
	))
)

type fileBadgeSpec struct {
	svg   *ui.SVG
	tag   string
	color style.Color
}

func fileLinkBadgeSpec(path string, dark bool, p Palette) fileBadgeSpec {
	ext := strings.ToLower(RemotePathExt(path))
	pick := func(lightHex, darkHex string) style.Color {
		if dark {
			return style.Hex(darkHex)
		}
		return style.Hex(lightHex)
	}
	switch ext {
	case ".go":
		return fileBadgeSpec{svg: fileGoInfinitySVG, color: pick("#0891b2", "#38bdf8")}
	case ".ts", ".tsx", ".mts", ".cts":
		return fileBadgeSpec{tag: "TS", color: pick("#2563eb", "#60a5fa")}
	case ".js", ".jsx", ".mjs", ".cjs":
		return fileBadgeSpec{tag: "JS", color: pick("#ca8a04", "#facc15")}
	case ".swift":
		return fileBadgeSpec{tag: "SW", color: pick("#ea580c", "#fb923c")}
	case ".rs":
		return fileBadgeSpec{tag: "RS", color: pick("#c2410c", "#fb923c")}
	case ".py", ".pyi":
		return fileBadgeSpec{tag: "PY", color: pick("#2563eb", "#60a5fa")}
	case ".json", ".jsonc", ".yaml", ".yml", ".toml":
		return fileBadgeSpec{svg: fileBracesSVG, color: pick("#7c3aed", "#c084fc")}
	case ".sh", ".zsh", ".bash":
		return fileBadgeSpec{svg: fileShellSVG, color: pick("#059669", "#34d399")}
	case ".md", ".mdx", ".txt":
		return fileBadgeSpec{svg: fileDocOutlineSVG, color: pick("#475569", "#94a3b8")}
	case ".css", ".scss", ".less":
		return fileBadgeSpec{tag: "CS", color: pick("#4f46e5", "#818cf8")}
	case ".html", ".htm", ".xml", ".svg":
		return fileBadgeSpec{tag: "<>", color: pick("#d97706", "#fbbf24")}
	case ".sql":
		return fileBadgeSpec{tag: "SQ", color: pick("#0284c7", "#38bdf8")}
	case ".c", ".h", ".cc", ".cpp", ".hpp", ".m", ".mm":
		return fileBadgeSpec{tag: "C", color: pick("#4f46e5", "#818cf8")}
	default:
		return fileBadgeSpec{svg: fileDocOutlineSVG, color: p.Text.Alpha(0.48)}
	}
}

// MarkdownFileLinkColor returns the calm ink link color when dest resolves to a local file preview.
func MarkdownFileLinkColor(dest, projectRoot string, dark bool, p Palette) (style.Color, bool) {
	if strings.TrimSpace(dest) == "" {
		return style.Color{}, false
	}
	if _, ok := ParseFilePreviewTarget(dest, projectRoot); !ok {
		return style.Color{}, false
	}
	if dark {
		return p.Text.Alpha(0.92), true
	}
	return p.Text.Alpha(0.88), true
}

// MarkdownFileLinkIcon builds a filetype badge inline object for markdown links pointing at local files.
func MarkdownFileLinkIcon(dest, projectRoot string, size float32, dark bool, p Palette) (markdown.InlineObject, bool) {
	if strings.TrimSpace(dest) == "" || size <= 0 {
		return markdown.InlineObject{}, false
	}
	target, ok := ParseFilePreviewTarget(dest, projectRoot)
	if !ok {
		return markdown.InlineObject{}, false
	}
	spec := fileLinkBadgeSpec(target.Path, dark, p)
	iconW := max(float32(12), size*0.92)
	gap := max(float32(3.5), size*0.26)
	ascent := size * 0.78
	descent := size * 0.16
	return markdown.InlineObject{
		Width:  iconW + gap,
		Height: ascent,
		Depth:  descent,
		Draw: func(pt *ui.Painter, r ui.Rect) {
			if spec.svg != nil {
				s := min(iconW, r.H*0.98)
				ir := ui.Rect{
					X: r.X + (iconW-s)*0.5,
					Y: r.Y + (r.H-s)*0.5 + 0.5,
					W: s,
					H: s,
				}
				pt.Icon(spec.svg, ir, spec.color)
				return
			}
			fontSz := max(float32(8.0), size*0.60)
			if len(spec.tag) == 1 {
				fontSz = max(float32(9.0), size*0.68)
			}
			tag := pt.ShapeText(spec.tag, style.Of(style.FontSize(fontSz), style.FontWeight(style.Weight(WeightStrong))), 0)
			pt.Text(tag, r.X+max(float32(0), (iconW-tag.Width)*0.5), r.Y+(r.H-tag.Height)*0.5+1.8, spec.color)
		},
	}, true
}

// FileTreeIconSpec returns the icon and semantic tint for an Explorer row or file header.
func FileTreeIconSpec(path string, isDir, isOpen, dark bool, p Palette) (IconRef, style.Color) {
	pick := func(lightHex, darkHex string) style.Color {
		if dark {
			return style.Hex(darkHex)
		}
		return style.Hex(lightHex)
	}
	if isDir {
		ic := FolderIcon
		if isOpen {
			ic = FolderOpenIcon
		}
		return ic, pick("#4f74b3", "#7aa2f7").Mix(p.Accent, 0.22)
	}
	ic := FilePreviewIconForPath(path)
	base := strings.ToLower(RemotePathBase(path))
	switch base {
	case "skill.md":
		return ic, p.Accent
	case "agents.md", "agent.md", "claude.md", "gemini.md":
		return ic, pick("#7c3aed", "#a78bfa")
	}
	ext := strings.ToLower(RemotePathExt(base))
	switch {
	case IsImageFileExt(path):
		return ic, pick("#059669", "#34d399")
	case IsVideoPreviewExt(path):
		return ic, pick("#e11d48", "#fb7185")
	case IsAudioPreviewExt(path):
		return ic, pick("#7c3aed", "#c084fc")
	case IsPDFPreviewExt(path):
		return ic, pick("#dc2626", "#f87171")
	case IsCSVPreviewExt(path), previewfmt.IsSQLitePath(path):
		return ic, pick("#0d9488", "#2dd4bf")
	case previewfmt.IsEnvPath(path):
		return ic, pick("#d97706", "#fbbf24")
	case previewfmt.IsPatchExt(path):
		return ic, pick("#ea580c", "#fb923c")
	case previewfmt.IsNotebookExt(path):
		return ic, pick("#ea580c", "#fdba74")
	case previewfmt.IsJSONLExt(path):
		return ic, pick("#7c3aed", "#c084fc")
	case IsHTMLPreviewExt(path):
		return ic, pick("#d97706", "#fbbf24")
	case IsMarkdownFileExt(path):
		return ic, pick("#3b6b9c", "#7dd3fc")
	}
	switch ext {
	case ".go", ".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs",
		".swift", ".rs", ".py", ".pyi", ".json", ".jsonc", ".yaml", ".yml", ".toml",
		".sh", ".zsh", ".bash", ".css", ".scss", ".less", ".xml", ".sql",
		".c", ".h", ".cc", ".cpp", ".hpp", ".m", ".mm":
		return ic, fileLinkBadgeSpec(path, dark, p).color
	}
	if ic.Symbol == FileCodeIcon.Symbol {
		return ic, pick("#4f46e5", "#818cf8")
	}
	if ic.Symbol == ConfigIcon.Symbol {
		return ic, pick("#7c3aed", "#c084fc")
	}
	return ic, p.Muted
}
