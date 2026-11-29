package kit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image/color"
	brandresources "kong/resources/brand"
	"strings"
	"testing"
)

// TestCodexBrandMarkAsset guards the Codex runtime mark: it is the bundled
// LobeHub provider logo, parsed once, drawn as a filled currentColor path
// rather than an empty placeholder.
func TestCodexBrandMarkAsset(t *testing.T) {
	mark := brandSVG("codex.svg")
	if again := brandSVG("codex.svg"); again != mark {
		t.Fatal("brand SVG is not cached")
	}
	if w, h := mark.Size(); w != 24 || h != 24 {
		t.Fatalf("Codex mark is %gx%g, want 24x24", w, h)
	}
	if CodexBrandIcon.SVG != mark {
		t.Fatal("Codex runtime icon is not the bundled LobeHub mark")
	}

	const px = 96
	tint := color.NRGBA{R: 0x12, G: 0x34, B: 0x56, A: 0xff}
	img := mark.Image(px, px, tint)
	ink, opaque, tinted := 0, 0, 0
	for y := 0; y < px; y++ {
		for x := 0; x < px; x++ {
			r, g, b, a := img.At(x, y).RGBA()
			if a == 0 {
				continue
			}
			ink++
			if a == 0xffff {
				opaque++
				if r>>8 == uint32(tint.R) && g>>8 == uint32(tint.G) && b>>8 == uint32(tint.B) {
					tinted++
				}
			}
		}
	}
	if ratio := float64(ink) / (px * px); ratio < 0.45 || ratio > 0.9 {
		t.Fatalf("Codex mark ink coverage %.2f, want a filled 45-90%% mark", ratio)
	}
	if tinted != opaque {
		t.Fatalf("Codex mark ignores currentColor: %d of %d opaque pixels tinted", tinted, opaque)
	}
	for _, p := range [][2]int{{0, 0}, {px - 1, 0}, {0, px - 1}, {px - 1, px - 1}} {
		if _, _, _, a := img.At(p[0], p[1]).RGBA(); a != 0 {
			t.Fatalf("Codex mark corner %v is not transparent", p)
		}
	}
}

func TestBrandIconManifestMatchesBundledSVGs(t *testing.T) {
	data, err := brandresources.Assets.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Commit string `json:"commit"`
		Icons  map[string]struct {
			Brand      string `json:"brand"`
			SourcePath string `json:"sourcePath"`
			Variant    string `json:"variant"`
			SHA256     string `json:"sha256"`
		} `json:"icons"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Commit == "" {
		t.Fatal("brand manifest records no source commit")
	}
	if len(manifest.Icons) == 0 {
		t.Fatal("brand manifest records no icons")
	}

	entries, err := brandresources.Assets.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	bundled := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".svg") {
			continue
		}
		bundled[name] = true
		meta, ok := manifest.Icons[name]
		if !ok {
			t.Fatalf("%s is bundled but missing from the manifest", name)
		}
		if meta.Brand == "" || meta.SourcePath == "" || meta.Variant == "" || meta.SHA256 == "" {
			t.Fatalf("%s has incomplete manifest metadata: %+v", name, meta)
		}
		svg, err := brandresources.Assets.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		switch meta.Variant {
		case "monochrome":
			if !bytes.Contains(svg, []byte("currentColor")) {
				t.Fatalf("%s is marked monochrome but does not use currentColor", name)
			}
		case "gradient":
		default:
			t.Fatalf("%s has unknown variant %q", name, meta.Variant)
		}
		sum := sha256.Sum256(svg)
		if got := hex.EncodeToString(sum[:]); got != meta.SHA256 {
			t.Fatalf("%s sha256=%s, manifest records %s", name, got, meta.SHA256)
		}
		mark := brandSVG(name)
		if w, h := mark.Size(); w != 24 || h != 24 {
			t.Fatalf("%s is %gx%g, want 24x24", name, w, h)
		}
		if again := brandSVG(name); again != mark {
			t.Fatalf("%s is not cached", name)
		}
	}
	for name := range manifest.Icons {
		if !bundled[name] {
			t.Fatalf("manifest lists %s but the asset is not bundled", name)
		}
	}
}
