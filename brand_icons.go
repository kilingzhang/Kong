package main

import (
	"embed"
	"fmt"
	"sync"

	"github.com/egoist/mygo/ui"
)

// LobeHub Icons copyright (c) 2023 LobeHub, MIT licensed. These are the
// official provider marks from https://lobehub.com/icons/lobehub, kept as
// filled currentColor paths so they tint with the surrounding text. The
// source commit and per-file checksums are recorded in
// resources/brand/manifest.json.
//
//go:embed resources/brand/*.svg resources/brand/LICENSE resources/brand/manifest.json
var brandAssets embed.FS

var brandIconCache sync.Map

// brandSVG returns a shared provider mark. Draw it with ui.Icon, or through
// iconRef.view, so its currentColor follows the row's text color.
func brandSVG(name string) *ui.SVG {
	if cached, ok := brandIconCache.Load(name); ok {
		return cached.(*ui.SVG)
	}
	data, err := brandAssets.ReadFile("resources/brand/" + name)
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
func brandIcon(name string) iconRef {
	return iconRef{svg: brandSVG(name)}
}
