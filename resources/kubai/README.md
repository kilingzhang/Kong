# Kubai Icons

Official icon definitions and renderSVG renderer from https://github.com/kubai087/kubai-icons at commit 7459692178f673595de5192e988dc7f610e04026.

The selected icons are exported using the official packages/core/src/render.js implementation, variant color, rest pose, size 96, pad 2.5. Individual accents use the official colorful palette. The original standalone SVG exports retain outside-outline masks, gradients, shadow filters, and top inner highlights.

MyGo v0.9.0 explicitly omits SVG filters. The application therefore embeds transparent PNGs rendered from the official SVG with macOS WebKit, in an offscreen window, without activating any application. The 32-point canvas has 64px @2x and 96px @3x exports. Render with ui.Image and explicit layout size to retain the colors and highlights.

LICENSE contains the upstream MIT notice. manifest.json records the source, renderer, colors, and resource hashes. No skill text or website source is redistributed here.
