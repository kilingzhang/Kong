package textmarks

import (
	"fmt"
	"math"

	"github.com/egoist/mygo/style"
)

func oklchToColor(L, C, Hdeg float64) style.Color {
	hrad := Hdeg * math.Pi / 180
	return oklabToColor(L, C*math.Cos(hrad), C*math.Sin(hrad))
}

func oklabToColor(L, a, b float64) style.Color {
	l_ := L + 0.3963377774*a + 0.2158037573*b
	m_ := L - 0.1055613458*a - 0.0638541728*b
	s_ := L - 0.0894841775*a - 1.2914855480*b

	l := l_ * l_ * l_
	m := m_ * m_ * m_
	s := s_ * s_ * s_

	rl := +4.0767416621*l - 3.3077115913*m + 0.2309699292*s
	gl := -1.2684380046*l + 2.6097574011*m - 0.3413193965*s
	bl := -0.0041960863*l - 0.7034186147*m + 1.7076147010*s

	return rgba(clampByte(linearToSRGB(rl)*255), clampByte(linearToSRGB(gl)*255), clampByte(linearToSRGB(bl)*255), 255)
}

func cieLabToColor(L, a, b float64) style.Color {
	// CIE Lab (D50) -> XYZ D50.
	fy := (L + 16) / 116
	fx := a/500 + fy
	fz := fy - b/200

	const eps = 216.0 / 24389.0
	const kappa = 24389.0 / 27.0
	fInv := func(f float64) float64 {
		f3 := f * f * f
		if f3 > eps {
			return f3
		}
		return (116*f - 16) / kappa
	}
	// D50 reference white.
	x50 := fInv(fx) * 0.96422
	y50 := fInv(fy) * 1.00000
	z50 := fInv(fz) * 0.82521

	// Bradford chromatic adaptation D50 -> D65.
	x65 := +0.9555766*x50 - 0.0230393*y50 + 0.0631636*z50
	y65 := -0.0282895*x50 + 1.0099416*y50 + 0.0210077*z50
	z65 := +0.0122982*x50 - 0.0204830*y50 + 1.3299098*z50

	// XYZ D65 -> linear sRGB.
	rl := +3.2404542*x65 - 1.5371385*y65 - 0.4985314*z65
	gl := -0.9692660*x65 + 1.8760108*y65 + 0.0415560*z65
	bl := +0.0556434*x65 - 0.2040259*y65 + 1.0572252*z65

	return rgba(clampByte(linearToSRGB(rl)*255), clampByte(linearToSRGB(gl)*255), clampByte(linearToSRGB(bl)*255), 255)
}

func linearToSRGB(v float64) float64 {
	if v <= 0 {
		return 0
	}
	if v >= 1 {
		return 1
	}
	if v <= 0.0031308 {
		return 12.92 * v
	}
	return 1.055*math.Pow(v, 1.0/2.4) - 0.055
}

func gammaToLinear(v float64) float64 {
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

func srgbToLinear(u uint8) float64 {
	return gammaToLinear(float64(u) / 255.0)
}

func relativeLuminance(c style.Color) float64 {
	return 0.2126*srgbToLinear(c.R) + 0.7152*srgbToLinear(c.G) + 0.0722*srgbToLinear(c.B)
}

func contrastRatio(a, b style.Color) float64 {
	la := relativeLuminance(a)
	lb := relativeLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// ContrastRatio returns the WCAG 2.1 contrast ratio between two opaque colors.
func ContrastRatio(a, b style.Color) float64 { return contrastRatio(a, b) }

// Hex formats c as #rrggbb (or #rrggbbaa when translucent).
func Hex(c style.Color) string {
	if c.A < 255 {
		return fmt.Sprintf("#%02x%02x%02x%02x", c.R, c.G, c.B, c.A)
	}
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}

// RGB formats c as rgb(r, g, b) or rgba(r, g, b, a).
func RGB(c style.Color) string {
	if c.A < 255 {
		return fmt.Sprintf("rgba(%d, %d, %d, %.2f)", c.R, c.G, c.B, float64(c.A)/255)
	}
	return fmt.Sprintf("rgb(%d, %d, %d)", c.R, c.G, c.B)
}

// HSL formats c as hsl(h, s%, l%) or hsla(h, s%, l%, a).
func HSL(c style.Color) string {
	h, s, l := rgbToHSL(c)
	hi := int(math.Round(h)) % 360
	si := int(math.Round(s * 100))
	li := int(math.Round(l * 100))
	if c.A < 255 {
		return fmt.Sprintf("hsla(%d, %d%%, %d%%, %.2f)", hi, si, li, float64(c.A)/255)
	}
	return fmt.Sprintf("hsl(%d, %d%%, %d%%)", hi, si, li)
}

// OKLCH formats c as oklch(L C H) or oklch(L C H / a).
func OKLCH(c style.Color) string {
	rl, gl, bl := srgbToLinear(c.R), srgbToLinear(c.G), srgbToLinear(c.B)
	l := math.Cbrt(0.4122214708*rl + 0.5363325363*gl + 0.0514459929*bl)
	m := math.Cbrt(0.2119034982*rl + 0.6806995451*gl + 0.1073969566*bl)
	s := math.Cbrt(0.0883024619*rl + 0.2817188376*gl + 0.6299787005*bl)
	L := 0.2104542553*l + 0.7936177850*m - 0.0040720468*s
	av := 1.9779984951*l - 2.4285922050*m + 0.4505937099*s
	bv := 0.0259040371*l + 0.7827717662*m - 0.8086757660*s
	C := math.Hypot(av, bv)
	H := math.Atan2(bv, av) * 180 / math.Pi
	if H < 0 {
		H += 360
	}
	if C < 0.0005 {
		C, H = 0, 0
	}
	if c.A < 255 {
		return fmt.Sprintf("oklch(%.2f %.3f %.0f / %.2f)", L, C, H, float64(c.A)/255)
	}
	return fmt.Sprintf("oklch(%.2f %.3f %.0f)", L, C, H)
}

func rgbToHSL(c style.Color) (h, s, l float64) {
	r := float64(c.R) / 255
	g := float64(c.G) / 255
	b := float64(c.B) / 255
	hi := max(r, max(g, b))
	lo := min(r, min(g, b))
	l = (hi + lo) / 2
	d := hi - lo
	if d == 0 {
		return 0, 0, l
	}
	if l < 0.5 {
		s = d / (hi + lo)
	} else {
		s = d / (2 - hi - lo)
	}
	switch hi {
	case r:
		h = (g - b) / d
		if g < b {
			h += 6
		}
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	h *= 60
	return h, s, l
}

func hslToColor(h, s, l float64) style.Color {
	if s <= 0 {
		v := clampByte(l * 255)
		return rgba(v, v, v, 255)
	}
	var q float64
	if l < 0.5 {
		q = l * (1 + s)
	} else {
		q = l + s - l*s
	}
	p := 2*l - q
	hk := math.Mod(h/360, 1)
	if hk < 0 {
		hk += 1
	}
	hue := func(t float64) float64 {
		if t < 0 {
			t += 1
		}
		if t > 1 {
			t -= 1
		}
		switch {
		case t < 1.0/6.0:
			return p + (q-p)*6*t
		case t < 0.5:
			return q
		case t < 2.0/3.0:
			return p + (q-p)*(2.0/3.0-t)*6
		default:
			return p
		}
	}
	return rgba(clampByte(hue(hk+1.0/3.0)*255), clampByte(hue(hk)*255), clampByte(hue(hk-1.0/3.0)*255), 255)
}

func clampByte(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v + 0.5)
}

// ensureColorContrast preserves hue and saturation while adjusting lightness
// only as much as needed to meet minRatio against bg.
func ensureColorContrast(fg, bg style.Color, minRatio float64) style.Color {
	if contrastRatio(fg, bg) >= minRatio {
		return fg
	}
	h, s, l := rgbToHSL(fg)
	bgLum := relativeLuminance(bg)
	lighten := bgLum < 0.5

	search := func(up bool) (style.Color, bool) {
		var lo, hi float64
		if up {
			lo, hi = l, 1.0
			if contrastRatio(hslToColor(h, s, hi), bg) < minRatio {
				return hslToColor(h, s, hi), false
			}
			for range 16 {
				mid := (lo + hi) * 0.5
				if contrastRatio(hslToColor(h, s, mid), bg) >= minRatio {
					hi = mid
				} else {
					lo = mid
				}
			}
			return hslToColor(h, s, hi), true
		}
		lo, hi = 0.0, l
		if contrastRatio(hslToColor(h, s, lo), bg) < minRatio {
			return hslToColor(h, s, lo), false
		}
		for range 16 {
			mid := (lo + hi) * 0.5
			if contrastRatio(hslToColor(h, s, mid), bg) >= minRatio {
				lo = mid
			} else {
				hi = mid
			}
		}
		return hslToColor(h, s, lo), true
	}

	if c, ok := search(lighten); ok {
		return c
	}
	alt, ok := search(!lighten)
	if ok {
		return alt
	}
	lightEnd := hslToColor(h, s, 1)
	darkEnd := hslToColor(h, s, 0)
	if contrastRatio(lightEnd, bg) >= contrastRatio(darkEnd, bg) {
		return lightEnd
	}
	return darkEnd
}

// colorLiteralPalette derives a readable foreground color and (for inline code)
// a subtle tinted pill background from raw over the active theme surface.
func colorLiteralPalette(raw, surface, codeBg style.Color, dark, isCode bool) (fg, bg style.Color) {
	if surface.A == 0 {
		if dark {
			surface = style.Hex("#161a28")
		} else {
			surface = style.Hex("#ffffff")
		}
	}
	vis := raw.Over(surface)
	minContrast := 4.5
	if dark {
		minContrast = 5.0
	}
	if !isCode {
		return ensureColorContrast(vis, surface, minContrast), style.Color{}
	}
	tintAlpha := float32(0.14)
	if dark {
		tintAlpha = 0.18
	}
	if contrastRatio(vis, surface) < 1.35 {
		bg = codeBg
	} else {
		bg = vis.Alpha(tintAlpha)
	}
	effBg := bg.Over(surface)
	fg = ensureColorContrast(vis, effBg, minContrast)
	return fg, bg
}
