package textmarks

import (
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
)

func parseGradientStopColor(part string) (style.Color, bool) {
	p := strings.TrimSpace(part)
	if p == "" {
		return style.Color{}, false
	}
	// Try full string first (handles functional colors with spaces).
	if c, ok := ParseColor(p, true); ok {
		return c, true
	}
	// If it starts with a functional color followed by a stop position (e.g. "rgba(16, 163, 127, 0.5) 20%").
	if open := strings.IndexByte(p, '('); open > 0 {
		depth := 0
		for i := open; i < len(p); i++ {
			if p[i] == '(' {
				depth++
			} else if p[i] == ')' {
				depth--
				if depth == 0 {
					return ParseColor(p[:i+1], true)
				}
			}
		}
		return style.Color{}, false
	}
	// Otherwise split off trailing stop position (e.g. "#10a37f 0%" or "emerald-500 50%").
	if sp := strings.IndexAny(p, " \t"); sp > 0 {
		return ParseColor(p[:sp], true)
	}
	return style.Color{}, false
}

func parseHexColor(hex string, allowShort bool) (style.Color, bool) {
	switch len(hex) {
	case 3:
		if !allowShort {
			return style.Color{}, false
		}
		r, ok1 := hexNibble(hex[0])
		g, ok2 := hexNibble(hex[1])
		b, ok3 := hexNibble(hex[2])
		if !ok1 || !ok2 || !ok3 {
			return style.Color{}, false
		}
		return rgba(r*16+r, g*16+g, b*16+b, 255), true
	case 4:
		if !allowShort {
			return style.Color{}, false
		}
		r, ok1 := hexNibble(hex[0])
		g, ok2 := hexNibble(hex[1])
		b, ok3 := hexNibble(hex[2])
		a, ok4 := hexNibble(hex[3])
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return style.Color{}, false
		}
		return rgba(r*16+r, g*16+g, b*16+b, a*16+a), true
	case 6:
		r, ok1 := hexByte(hex[0], hex[1])
		g, ok2 := hexByte(hex[2], hex[3])
		b, ok3 := hexByte(hex[4], hex[5])
		if !ok1 || !ok2 || !ok3 {
			return style.Color{}, false
		}
		return rgba(r, g, b, 255), true
	case 8:
		r, ok1 := hexByte(hex[0], hex[1])
		g, ok2 := hexByte(hex[2], hex[3])
		b, ok3 := hexByte(hex[4], hex[5])
		a, ok4 := hexByte(hex[6], hex[7])
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return style.Color{}, false
		}
		return rgba(r, g, b, a), true
	default:
		return style.Color{}, false
	}
}

func hexNibble(b byte) (uint8, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}

func hexByte(hi, lo byte) (uint8, bool) {
	a, ok1 := hexNibble(hi)
	b, ok2 := hexNibble(lo)
	if !ok1 || !ok2 {
		return 0, false
	}
	return a*16 + b, true
}

func isHexDigit(b byte) bool {
	_, ok := hexNibble(b)
	return ok
}

// splitColorArgs splits either comma-separated ("a, b, c[, d]") or
// space-separated ("a b c [/ d]") CSS color function arguments.
func splitColorArgs(body string) (c1, c2, c3, alpha string, hasAlpha, ok bool) {
	if strings.ContainsRune(body, ',') {
		if strings.ContainsRune(body, '/') {
			return "", "", "", "", false, false
		}
		parts := strings.Split(body, ",")
		if len(parts) != 3 && len(parts) != 4 {
			return "", "", "", "", false, false
		}
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
			if parts[i] == "" {
				return "", "", "", "", false, false
			}
		}
		if len(parts) == 4 {
			return parts[0], parts[1], parts[2], parts[3], true, true
		}
		return parts[0], parts[1], parts[2], "", false, true
	}
	left := body
	if slash := strings.IndexByte(body, '/'); slash >= 0 {
		if strings.IndexByte(body[slash+1:], '/') >= 0 {
			return "", "", "", "", false, false
		}
		left = strings.TrimSpace(body[:slash])
		alpha = strings.TrimSpace(body[slash+1:])
		if alpha == "" {
			return "", "", "", "", false, false
		}
		hasAlpha = true
	}
	fields := strings.Fields(left)
	if len(fields) != 3 {
		return "", "", "", "", false, false
	}
	return fields[0], fields[1], fields[2], alpha, hasAlpha, true
}

func parseColorFloat(s string) (float64, bool) {
	if s == "" || strings.ContainsAny(s, "eE_") {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func parseAlphaArg(s string) (uint8, bool) {
	if strings.HasSuffix(s, "%") {
		v, ok := parseColorFloat(s[:len(s)-1])
		if !ok || v < 0 || v > 100 {
			return 0, false
		}
		return clampByte(v / 100 * 255), true
	}
	v, ok := parseColorFloat(s)
	if !ok || v < 0 || v > 1 {
		return 0, false
	}
	return clampByte(v * 255), true
}

func parseRGBChannel(s string) (uint8, bool) {
	if strings.HasSuffix(s, "%") {
		v, ok := parseColorFloat(s[:len(s)-1])
		if !ok || v < 0 || v > 100 {
			return 0, false
		}
		return clampByte(v / 100 * 255), true
	}
	v, ok := parseColorFloat(s)
	if !ok || v < 0 || v > 255 {
		return 0, false
	}
	return clampByte(v), true
}

func parseUnitOrPercent(s string, maxVal float64) (float64, bool) {
	if strings.HasSuffix(s, "%") {
		v, ok := parseColorFloat(s[:len(s)-1])
		if !ok || v < 0 || v > 100 {
			return 0, false
		}
		return v / 100 * maxVal, true
	}
	v, ok := parseColorFloat(s)
	if !ok || v < 0 || v > maxVal {
		return 0, false
	}
	return v, true
}

func parseSignedOrPercent(s string, pctScale, absMax float64) (float64, bool) {
	if strings.HasSuffix(s, "%") {
		v, ok := parseColorFloat(s[:len(s)-1])
		if !ok || v < -100 || v > 100 {
			return 0, false
		}
		return v / 100 * pctScale, true
	}
	v, ok := parseColorFloat(s)
	if !ok || v < -absMax || v > absMax {
		return 0, false
	}
	return v, true
}

func parseRGBColor(body string) (style.Color, bool) {
	c1, c2, c3, alpha, hasAlpha, ok := splitColorArgs(body)
	if !ok {
		return style.Color{}, false
	}
	r, ok1 := parseRGBChannel(c1)
	g, ok2 := parseRGBChannel(c2)
	b, ok3 := parseRGBChannel(c3)
	if !ok1 || !ok2 || !ok3 {
		return style.Color{}, false
	}
	a := uint8(255)
	if hasAlpha {
		var ok4 bool
		a, ok4 = parseAlphaArg(alpha)
		if !ok4 {
			return style.Color{}, false
		}
	}
	return rgba(r, g, b, a), true
}

func parseAngleDeg(s string) (float64, bool) {
	ls := strings.ToLower(s)
	scale := 1.0
	switch {
	case strings.HasSuffix(ls, "deg"):
		ls = ls[:len(ls)-3]
	case strings.HasSuffix(ls, "grad"):
		ls = ls[:len(ls)-4]
		scale = 0.9
	case strings.HasSuffix(ls, "rad"):
		ls = ls[:len(ls)-3]
		scale = 180.0 / math.Pi
	case strings.HasSuffix(ls, "turn"):
		ls = ls[:len(ls)-4]
		scale = 360.0
	}
	v, ok := parseColorFloat(ls)
	if !ok {
		return 0, false
	}
	deg := math.Mod(v*scale, 360)
	if deg < 0 {
		deg += 360
	}
	return deg, true
}

func parsePercentUnit(s string) (float64, bool) {
	if !strings.HasSuffix(s, "%") {
		return 0, false
	}
	v, ok := parseColorFloat(s[:len(s)-1])
	if !ok || v < 0 || v > 100 {
		return 0, false
	}
	return v / 100, true
}

func parseHSLColor(body string) (style.Color, bool) {
	c1, c2, c3, alpha, hasAlpha, ok := splitColorArgs(body)
	if !ok {
		return style.Color{}, false
	}
	h, ok1 := parseAngleDeg(c1)
	s, ok2 := parsePercentUnit(c2)
	l, ok3 := parsePercentUnit(c3)
	if !ok1 || !ok2 || !ok3 {
		return style.Color{}, false
	}
	a := uint8(255)
	if hasAlpha {
		var ok4 bool
		a, ok4 = parseAlphaArg(alpha)
		if !ok4 {
			return style.Color{}, false
		}
	}
	col := hslToColor(h, s, l)
	col.A = a
	return col, true
}

func parseHWBColor(body string) (style.Color, bool) {
	if strings.ContainsRune(body, ',') {
		return style.Color{}, false
	}
	c1, c2, c3, alpha, hasAlpha, ok := splitColorArgs(body)
	if !ok {
		return style.Color{}, false
	}
	h, ok1 := parseAngleDeg(c1)
	w, ok2 := parsePercentUnit(c2)
	bl, ok3 := parsePercentUnit(c3)
	if !ok1 || !ok2 || !ok3 {
		return style.Color{}, false
	}
	a := uint8(255)
	if hasAlpha {
		var ok4 bool
		a, ok4 = parseAlphaArg(alpha)
		if !ok4 {
			return style.Color{}, false
		}
	}
	if w+bl >= 1 {
		v := clampByte((w / (w + bl)) * 255)
		return rgba(v, v, v, a), true
	}
	base := hslToColor(h, 1, 0.5)
	scale := 1 - w - bl
	return rgba(clampByte((float64(base.R)/255*scale+w)*255), clampByte((float64(base.G)/255*scale+w)*255), clampByte((float64(base.B)/255*scale+w)*255), a), true
}

func parseOKLCHColor(body string) (style.Color, bool) {
	if strings.ContainsRune(body, ',') {
		return style.Color{}, false
	}
	c1, c2, c3, alpha, hasAlpha, ok := splitColorArgs(body)
	if !ok {
		return style.Color{}, false
	}
	L, ok1 := parseUnitOrPercent(c1, 1)
	C, ok2 := parseUnitOrPercent(c2, 0.4)
	if !ok2 {
		// Allow raw chroma up to 1.0 (wide gamut values > 0.4).
		var rawC float64
		rawC, ok2 = parseColorFloat(c2)
		if ok2 && rawC >= 0 && rawC <= 1 {
			C = rawC
		} else {
			ok2 = false
		}
	}
	H, ok3 := parseAngleDeg(c3)
	if !ok1 || !ok2 || !ok3 {
		return style.Color{}, false
	}
	a := uint8(255)
	if hasAlpha {
		var ok4 bool
		a, ok4 = parseAlphaArg(alpha)
		if !ok4 {
			return style.Color{}, false
		}
	}
	col := oklchToColor(L, C, H)
	col.A = a
	return col, true
}

func parseOKLabColor(body string) (style.Color, bool) {
	if strings.ContainsRune(body, ',') {
		return style.Color{}, false
	}
	c1, c2, c3, alpha, hasAlpha, ok := splitColorArgs(body)
	if !ok {
		return style.Color{}, false
	}
	L, ok1 := parseUnitOrPercent(c1, 1)
	av, ok2 := parseSignedOrPercent(c2, 0.4, 0.5)
	bv, ok3 := parseSignedOrPercent(c3, 0.4, 0.5)
	if !ok1 || !ok2 || !ok3 {
		return style.Color{}, false
	}
	a := uint8(255)
	if hasAlpha {
		var ok4 bool
		a, ok4 = parseAlphaArg(alpha)
		if !ok4 {
			return style.Color{}, false
		}
	}
	col := oklabToColor(L, av, bv)
	col.A = a
	return col, true
}

func parseCIELabColor(body string) (style.Color, bool) {
	if strings.ContainsRune(body, ',') {
		return style.Color{}, false
	}
	c1, c2, c3, alpha, hasAlpha, ok := splitColorArgs(body)
	if !ok {
		return style.Color{}, false
	}
	L, ok1 := parseUnitOrPercent(c1, 100)
	av, ok2 := parseSignedOrPercent(c2, 125, 160)
	bv, ok3 := parseSignedOrPercent(c3, 125, 160)
	if !ok1 || !ok2 || !ok3 {
		return style.Color{}, false
	}
	a := uint8(255)
	if hasAlpha {
		var ok4 bool
		a, ok4 = parseAlphaArg(alpha)
		if !ok4 {
			return style.Color{}, false
		}
	}
	col := cieLabToColor(L, av, bv)
	col.A = a
	return col, true
}

func parseCIELCHColor(body string) (style.Color, bool) {
	if strings.ContainsRune(body, ',') {
		return style.Color{}, false
	}
	c1, c2, c3, alpha, hasAlpha, ok := splitColorArgs(body)
	if !ok {
		return style.Color{}, false
	}
	L, ok1 := parseUnitOrPercent(c1, 100)
	C, ok2 := parseUnitOrPercent(c2, 150)
	if !ok2 {
		var rawC float64
		rawC, ok2 = parseColorFloat(c2)
		if ok2 && rawC >= 0 && rawC <= 230 {
			C = rawC
		} else {
			ok2 = false
		}
	}
	H, ok3 := parseAngleDeg(c3)
	if !ok1 || !ok2 || !ok3 {
		return style.Color{}, false
	}
	a := uint8(255)
	if hasAlpha {
		var ok4 bool
		a, ok4 = parseAlphaArg(alpha)
		if !ok4 {
			return style.Color{}, false
		}
	}
	hrad := H * math.Pi / 180
	col := cieLabToColor(L, C*math.Cos(hrad), C*math.Sin(hrad))
	col.A = a
	return col, true
}

func parseCSSColorFunc(body string) (style.Color, bool) {
	if strings.ContainsRune(body, ',') {
		return style.Color{}, false
	}
	left := body
	alphaStr := ""
	hasAlpha := false
	if slash := strings.IndexByte(body, '/'); slash >= 0 {
		if strings.IndexByte(body[slash+1:], '/') >= 0 {
			return style.Color{}, false
		}
		left = strings.TrimSpace(body[:slash])
		alphaStr = strings.TrimSpace(body[slash+1:])
		if alphaStr == "" {
			return style.Color{}, false
		}
		hasAlpha = true
	}
	fields := strings.Fields(left)
	if len(fields) != 4 {
		return style.Color{}, false
	}
	space := strings.ToLower(fields[0])
	r, ok1 := parseUnitOrPercent(fields[1], 1)
	g, ok2 := parseUnitOrPercent(fields[2], 1)
	b, ok3 := parseUnitOrPercent(fields[3], 1)
	if !ok1 || !ok2 || !ok3 {
		return style.Color{}, false
	}
	a := uint8(255)
	if hasAlpha {
		var ok4 bool
		a, ok4 = parseAlphaArg(alphaStr)
		if !ok4 {
			return style.Color{}, false
		}
	}
	switch space {
	case "srgb":
		return rgba(clampByte(r*255), clampByte(g*255), clampByte(b*255), a), true
	case "display-p3":
		lr := gammaToLinear(r)
		lg := gammaToLinear(g)
		lb := gammaToLinear(b)
		// Display P3 linear -> sRGB linear (W3C CSS Color 4 matrix).
		sr := +1.2249401762805588*lr - 0.2249401762805588*lg
		sg := -0.0420569547096883*lr + 1.0420569547096883*lg
		sb := -0.0196375545903343*lr - 0.0786360455506324*lg + 1.0982736001409667*lb
		return rgba(clampByte(linearToSRGB(sr)*255), clampByte(linearToSRGB(sg)*255), clampByte(linearToSRGB(sb)*255), a), true
	default:
		return style.Color{}, false
	}
}

// parseSwiftColor parses SwiftUI/UIKit/AppKit constructors such as:
// Color(red: 0.06, green: 0.64, blue: 0.50) or UIColor(red: 0.42, green: 0.39, blue: 1, alpha: 0.8).
func parseSwiftColor(body string) (style.Color, bool) {
	parts := strings.Split(body, ",")
	if len(parts) < 3 || len(parts) > 4 {
		return style.Color{}, false
	}
	var r, g, b float64
	a := 1.0
	hasR, hasG, hasB := false, false, false
	for _, part := range parts {
		colon := strings.IndexByte(part, ':')
		if colon <= 0 {
			return style.Color{}, false
		}
		k := strings.TrimSpace(part[:colon])
		vStr := strings.TrimSpace(part[colon+1:])
		v, ok := parseColorFloat(vStr)
		if !ok || v < 0 || v > 1 {
			return style.Color{}, false
		}
		switch k {
		case "red":
			r, hasR = v, true
		case "green":
			g, hasG = v, true
		case "blue":
			b, hasB = v, true
		case "opacity", "alpha":
			a = v
		default:
			return style.Color{}, false
		}
	}
	if !hasR || !hasG || !hasB {
		return style.Color{}, false
	}
	return rgba(clampByte(r*255), clampByte(g*255), clampByte(b*255), clampByte(a*255)), true
}

// Official Tailwind CSS palette (v3/v4 hex values).
var tailwindPalette = map[string][11]uint32{
	"slate":   {0xf8fafc, 0xf1f5f9, 0xe2e8f0, 0xcbd5e1, 0x94a3b8, 0x64748b, 0x475569, 0x334155, 0x1e293b, 0x0f172a, 0x020617},
	"gray":    {0xf9fafb, 0xf3f4f6, 0xe5e7eb, 0xd1d5db, 0x9ca3af, 0x6b7280, 0x4b5563, 0x374151, 0x1f2937, 0x111827, 0x030712},
	"zinc":    {0xfafafa, 0xf4f4f5, 0xe4e4e7, 0xd4d4d8, 0xa1a1aa, 0x71717a, 0x52525b, 0x3f3f46, 0x27272a, 0x18181b, 0x09090b},
	"neutral": {0xfafafa, 0xf5f5f5, 0xe5e5e5, 0xd4d4d4, 0xa3a3a3, 0x737373, 0x525252, 0x404040, 0x262626, 0x171717, 0x0a0a0a},
	"stone":   {0xfafaf9, 0xf5f5f4, 0xe7e5e4, 0xd6d3d1, 0xa8a29e, 0x78716c, 0x57534e, 0x44403c, 0x292524, 0x1c1917, 0x0c0a09},
	"red":     {0xfef2f2, 0xfee2e2, 0xfecaca, 0xfca5a5, 0xf87171, 0xef4444, 0xdc2626, 0xb91c1c, 0x991b1b, 0x7f1d1d, 0x450a0a},
	"orange":  {0xfff7ed, 0xffedd5, 0xfed7aa, 0xfdba74, 0xfb923c, 0xf97316, 0xea580c, 0xc2410c, 0x9a3412, 0x7c2d12, 0x431407},
	"amber":   {0xfffbeb, 0xfef3c7, 0xfde68a, 0xfcd34d, 0xfbbf24, 0xf59e0b, 0xd97706, 0xb45309, 0x92400e, 0x78350f, 0x451a03},
	"yellow":  {0xfefce8, 0xfef9c3, 0xfef08a, 0xfde047, 0xfacc15, 0xeab308, 0xca8a04, 0xa16207, 0x854d0e, 0x713f12, 0x422006},
	"lime":    {0xf7fee7, 0xecfccb, 0xd9f99d, 0xbef264, 0xa3e635, 0x84cc16, 0x65a30d, 0x4d7c0f, 0x3f6212, 0x365314, 0x1a2e05},
	"green":   {0xf0fdf4, 0xdcfce7, 0xbbf7d0, 0x86efac, 0x4ade80, 0x22c55e, 0x16a34a, 0x15803d, 0x166534, 0x14532d, 0x052e16},
	"emerald": {0xecfdf5, 0xd1fae5, 0xa7f3d0, 0x6ee7b7, 0x34d399, 0x10b981, 0x059669, 0x047857, 0x065f46, 0x064e3b, 0x022c22},
	"teal":    {0xf0fdfa, 0xccfbf1, 0x99f6e4, 0x5eead4, 0x2dd4bf, 0x14b8a6, 0x0d9488, 0x0f766e, 0x115e59, 0x134e4a, 0x042f2e},
	"cyan":    {0xecfeff, 0xcffafe, 0xa5f3fc, 0x67e8f9, 0x22d3ee, 0x06b6d4, 0x0891b2, 0x0e7490, 0x155e75, 0x164e63, 0x083344},
	"sky":     {0xf0f9ff, 0xe0f2fe, 0xbae6fd, 0x7dd3fc, 0x38bdf8, 0x0ea5e9, 0x0284c7, 0x0369a1, 0x075985, 0x0c4a6e, 0x082f49},
	"blue":    {0xeff6ff, 0xdbeafe, 0xbfdbfe, 0x93c5fd, 0x60a5fa, 0x3b82f6, 0x2563eb, 0x1d4ed8, 0x1e40af, 0x1e3a8a, 0x172554},
	"indigo":  {0xeef2ff, 0xe0e7ff, 0xc7d2fe, 0xa5b4fc, 0x818cf8, 0x6366f1, 0x4f46e5, 0x4338ca, 0x3730a3, 0x312e81, 0x1e1b4b},
	"violet":  {0xf5f3ff, 0xede9fe, 0xddd6fe, 0xc4b5fd, 0xa78bfa, 0x8b5cf6, 0x7c3aed, 0x6d28d9, 0x5b21b6, 0x4c1d95, 0x2e1065},
	"purple":  {0xfaf5ff, 0xf3e8ff, 0xe9d5ff, 0xd8b4fe, 0xc084fc, 0xa855f7, 0x9333ea, 0x7e22ce, 0x6b21a8, 0x581c87, 0x3b0764},
	"fuchsia": {0xfdf4ff, 0xfae8ff, 0xf5d0fe, 0xf0abfc, 0xe879f9, 0xd946ef, 0xc026d3, 0xa21caf, 0x86198f, 0x701a75, 0x4a044e},
	"pink":    {0xfdf2f8, 0xfce7f3, 0xfbcfe8, 0xf9a8d4, 0xf472b6, 0xec4899, 0xdb2777, 0xbe185d, 0x9d174d, 0x831843, 0x500724},
	"rose":    {0xfff1f2, 0xffe4e6, 0xfecdd3, 0xfda4af, 0xfb7185, 0xf43f5e, 0xe11d48, 0xbe123c, 0x9f1239, 0x881337, 0x4c0519},
}

var tailwindPrefixes = []string{
	"bg-", "text-", "border-", "ring-", "fill-", "stroke-",
	"from-", "via-", "to-", "accent-", "decoration-", "outline-",
	"shadow-", "divide-", "placeholder-",
}

func tailwindShadeIndex(s string) (int, bool) {
	switch s {
	case "50":
		return 0, true
	case "100":
		return 1, true
	case "200":
		return 2, true
	case "300":
		return 3, true
	case "400":
		return 4, true
	case "500":
		return 5, true
	case "600":
		return 6, true
	case "700":
		return 7, true
	case "800":
		return 8, true
	case "900":
		return 9, true
	case "950":
		return 10, true
	default:
		return 0, false
	}
}

func parseTailwindColor(s string) (style.Color, bool) {
	if len(s) < 5 || len(s) > 36 || strings.ContainsAny(s, " \t\n") {
		return style.Color{}, false
	}
	alpha := uint8(255)
	if slash := strings.IndexByte(s, '/'); slash >= 0 {
		opStr := s[slash+1:]
		s = s[:slash]
		op, err := strconv.Atoi(opStr)
		if err != nil || op < 0 || op > 100 {
			return style.Color{}, false
		}
		alpha = clampByte(float64(op) / 100 * 255)
	}
	for _, pfx := range tailwindPrefixes {
		if strings.HasPrefix(s, pfx) {
			s = s[len(pfx):]
			break
		}
	}
	dash := strings.IndexByte(s, '-')
	if dash <= 0 || dash >= len(s)-1 {
		return style.Color{}, false
	}
	hue := s[:dash]
	shadeIdx, ok := tailwindShadeIndex(s[dash+1:])
	if !ok {
		return style.Color{}, false
	}
	row, ok := tailwindPalette[hue]
	if !ok {
		return style.Color{}, false
	}
	hex := row[shadeIdx]
	return rgba(uint8(hex>>16), uint8(hex>>8), uint8(hex), alpha), true
}
