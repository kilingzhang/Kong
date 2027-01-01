package textmarks

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

func TestParseColor(t *testing.T) {
	cases := []struct {
		in        string
		codeForms bool
		want      style.Color
		ok        bool
	}{
		{"#10a37f", false, rgba(0x10, 0xa3, 0x7f, 255), true},
		{"#6C63FF", true, rgba(0x6c, 0x63, 0xff, 255), true},
		{"#10a37f80", false, rgba(0x10, 0xa3, 0x7f, 0x80), true},
		{"#fff", true, rgba(255, 255, 255, 255), true},
		{"#f0a8", true, rgba(255, 0, 170, 136), true},
		{"#fff", false, style.Color{}, false},
		{"#123", false, style.Color{}, false},
		{"#1234", false, style.Color{}, false},
		{"#10a37f0", true, style.Color{}, false},
		{"#zzzzzz", true, style.Color{}, false},
		{"rgb(16, 163, 127)", false, rgba(16, 163, 127, 255), true},
		{"rgba(16, 163, 127, 0.5)", false, rgba(16, 163, 127, 128), true},
		{"rgb(16 163 127 / 50%)", false, rgba(16, 163, 127, 128), true},
		{"rgb(100%, 0%, 50%)", false, rgba(255, 0, 128, 255), true},
		{"rgb(300, 0, 0)", false, style.Color{}, false},
		{"hsl(165, 82%, 35%)", false, rgba(16, 162, 126, 255), true},
		{"hsla(243deg 100% 69% / 0.8)", false, rgba(105, 97, 255, 204), true},
		{"hsl(120, 50, 50)", false, style.Color{}, false},
		{"hwb(165 6% 36%)", false, rgba(15, 163, 126, 255), true},
		{"oklch(0.62 0.14 166)", false, oklchToColor(0.62, 0.14, 166), true},
		{"oklab(0.62 -0.11 0.04)", false, oklabToColor(0.62, -0.11, 0.04), true},
		{"lab(58 -45 14)", false, cieLabToColor(58, -45, 14), true},
		{"lch(58 47 162)", false, cieLabToColor(58, 47*0.9510565162951535*-1, 47*0.30901699437494745), true},
		{"color(srgb 0.06 0.64 0.50)", false, rgba(15, 163, 128, 255), true},
		{"color(display-p3 0.2 0.8 0.5 / 50%)", false, func() style.Color { c, _ := parseCSSColorFunc("display-p3 0.2 0.8 0.5 / 50%"); return c }(), true},
		// Code-only constructors & Tailwind palette
		{`ui.Hex("#10a37f")`, true, rgba(0x10, 0xa3, 0x7f, 255), true},
		{`ui.RGB(16, 163, 127)`, true, rgba(16, 163, 127, 255), true},
		{`ui.RGBA(16, 163, 127, 0.5)`, true, rgba(16, 163, 127, 128), true},
		{`Color(red: 0.06, green: 0.64, blue: 0.50)`, true, rgba(15, 163, 128, 255), true},
		{`UIColor(red: 0.42, green: 0.39, blue: 1.0, alpha: 0.5)`, true, rgba(107, 99, 255, 128), true},
		{"emerald-500", true, style.Hex("#10b981"), true},
		{"bg-indigo-500/80", true, style.Hex("#6366f1").Alpha(0.8), true},
		{"emerald-500", false, style.Color{}, false},
		{"grok", true, style.Color{}, false},
		{"0x10a37f", true, style.Color{}, false},
	}
	for _, tc := range cases {
		got, ok := ParseColor(tc.in, tc.codeForms)
		if ok != tc.ok {
			t.Errorf("ParseColor(%q, %v) ok=%v, want %v", tc.in, tc.codeForms, ok, tc.ok)
			continue
		}
		if ok && got != tc.want {
			t.Errorf("ParseColor(%q, %v) = %+v, want %+v", tc.in, tc.codeForms, got, tc.want)
		}
	}
}

func TestParseGradient(t *testing.T) {
	stops, ok := ParseGradient("linear-gradient(135deg, #10a37f 0%, #6c63ff 50%, rgba(224, 122, 95, 0.8) 100%)")
	if !ok || len(stops) != 3 {
		t.Fatalf("expected 3 stops, got ok=%v stops=%+v", ok, stops)
	}
	if stops[0] != style.Hex("#10a37f") || stops[1] != style.Hex("#6c63ff") {
		t.Fatalf("unexpected gradient stops: %+v", stops)
	}
	if _, ok := ParseGradient("linear-gradient(to right, #10a37f)"); ok {
		t.Fatal("single-stop gradient must not parse")
	}
}

func TestEnsureColorContrast(t *testing.T) {
	darkBg := style.Hex("#161a28")
	lightBg := style.Hex("#f6f7fb")
	samples := []style.Color{
		style.Hex("#10a37f"),
		style.Hex("#6c63ff"),
		style.Hex("#7c6df0"),
		style.Hex("#000000"),
		style.Hex("#ffffff"),
		style.Hex("#facc15"),
		style.Hex("#cc5f43"),
	}
	for _, raw := range samples {
		for _, bg := range []style.Color{darkBg, lightBg} {
			got := ensureColorContrast(raw, bg, 4.5)
			if cr := contrastRatio(got, bg); cr < 4.4 {
				t.Errorf("contrastRatio(%+v -> %+v, %+v) = %.2f, want >= 4.4", raw, got, bg, cr)
			}
		}
	}
}

func TestTimesAndSchedules(t *testing.T) {
	for _, good := range []string{"GET", "POST", "DELETE", "GET /api/v1/sessions", "200 OK", "404 Not Found", "503 Service Unavailable", "HTTP 429"} {
		if _, _, ok := parseHTTPBadge(good); !ok {
			t.Errorf("%q is no request or answer", good)
		}
	}
	for _, bad := range []string{"200", "404", "get", "GETTING", "POST foo"} {
		if _, _, ok := parseHTTPBadge(bad); ok {
			t.Errorf("%q is read as a request or an answer", bad)
		}
	}
	if at, ok := parseTime("2026-11-23T01:40:40+08:00", false); !ok || at.Unix() != 1795369240 {
		t.Errorf("a time with its zone reads as %v, %v", at, ok)
	}
	if at, ok := parseTime("1795369240", true); !ok || at.Unix() != 1795369240 {
		t.Errorf("seconds in code read as %v, %v", at, ok)
	}
	if _, ok := parseTime("1795369240", false); ok {
		t.Error("a number in a sentence reads as a time")
	}
	if _, ok := parseTime("0000000123", true); ok {
		t.Error("a small number reads as a time")
	}
	c, ok := ParseCron("*/5 * * * *")
	if !ok || !strings.Contains(c.Describe(true), "5") || c.Describe(false) != "Every 5 minutes" {
		t.Fatalf("every five minutes reads as %q, %v", c.Describe(false), ok)
	}
	runs := c.NextRuns(time.Date(2026, 11, 23, 1, 41, 0, 0, time.UTC), 3)
	if len(runs) != 3 || runs[0].Minute() != 45 || runs[1].Minute() != 50 || runs[2].Minute() != 55 {
		t.Errorf("it runs next at %v", runs)
	}
	if _, ok := ParseCron("1 2 3 4 5"); ok {
		t.Error("five numbers read as a schedule")
	}
}

const sample = "### 1. Colors and gradients\n\n" +
	"1. **OpenAI green** (`#10a37f`, far from the blue)\n" +
	"2. **Codex violet** (`#6c63ff`/`#7c6df0`) and #000000 and #10a37f, not #123 or foo#10a37f or `#10a37f0`\n" +
	"3. **Wide and code**: `color(display-p3 0.15 0.72 0.56)`, `oklab(0.62 -0.11 0.04)`, `hwb(165 6% 36%)`, `bg-emerald-500`, `indigo-500/80`\n" +
	"4. **Gradient**: `linear-gradient(135deg, #10a37f, #6c63ff, #e07a5f)`\n\n" +
	"### 2. Keys, requests, times and schedules\n\n" +
	"- Keys: <kbd>⌘K</kbd> opens the palette, <kbd>⌘</kbd>+<kbd>⇧</kbd>+<kbd>P</kbd> switches\n" +
	"- Requests: `GET /api/v1/sessions` answers `200 OK`, `POST /api/v1/turns` answers `429 Too Many Requests`\n" +
	"- Times: built 2026-11-23T01:40:40+08:00 (stamp `1795369240`), checks `*/5 * * * *` and `0 9 * * 1-5`\n\n" +
	"```css\n.kong-badge {\n  color: #10a37f;\n  background: rgba(108, 99, 255, 0.22);\n  background-image: linear-gradient(90deg, #10a37f, #6c63ff);\n}\n```\n"

func view(dark, pressable bool, pressed func(Mark)) func() {
	text, bg, code := style.Hex("#171926"), style.Hex("#f6f7fb"), style.Hex("#171926").Alpha(0.052)
	if dark {
		text, bg, code = style.Hex("#eef0f8"), style.Hex("#1c1d22"), style.Hex("#eef0f8").Alpha(0.095)
	}
	th := &markdown.Theme{Font: "PingFang SC", CodeFont: "Menlo", FontSize: 14, LineHeight: 1.62, CodeSize: 0.87, InlineCodeSize: 0.87,
		LinkWeight: 500, Text: text, Strong: text, StrongWeight: 600, Code: text.Alpha(0.88), Muted: text.Alpha(0.6), CodeBackground: code}
	o := &markdown.Options{Theme: th, OnLink: func(to string) bool {
		if m, ok := Of(to); ok {
			pressed(m)
			return true
		}
		return false
	}}
	Look{Theme: th, Surface: bg, Dark: dark, Pressable: pressable}.Set(o)
	return func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(bg), style.Padding(24)).Children(func() {
			markdown.View(sample, o)
		})
	}
}

func TestMarksShowPressAndCopy(t *testing.T) {
	var got []Mark
	tt := ui.NewTesterWith(view(true, true, func(m Mark) { got = append(got, m) }), 840, 620, ui.TesterOptions{Dark: true})
	tt.Frame()
	for _, m := range []Mark{{Kind: Color, Raw: "#6c63ff"}, {Kind: Color, Raw: "#000000"}, {Kind: Gradient, Raw: "linear-gradient(135deg, #10a37f, #6c63ff, #e07a5f)"}} {
		if err := tt.Click("\u2060" + m.Raw); err != nil {
			t.Fatal(err)
		}
		if k := len(got) - 1; k < 0 || got[k].Kind != m.Kind || got[k].Raw != m.Raw || !got[k].Color.IsSet() {
			t.Errorf("a press on %s gave %+v", m.Raw, got)
		}
	}
	for _, raw := range []string{"1795369240", "2026-11-23T01:40:40+08:00", "0 9 * * 1-5"} {
		if err := tt.Click(raw); err != nil {
			t.Fatal(err)
		}
		if k := len(got) - 1; got[k].Raw != raw || got[k].Kind == Time && got[k].At.Unix() != 1795369240 {
			t.Errorf("a press on %s gave %+v", raw, got[k])
		}
	}
	for _, plain := range []string{"#123", "#10a37f0"} {
		if tt.Click(plain) == nil {
			t.Errorf("%s is a color", plain)
		}
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Key(ui.Cmd, ui.KeyC)
	if text := tt.Clipboard(); strings.ContainsAny(text, "\uFFFC\u2060") || !strings.Contains(text, "#6c63ff/#7c6df0") || !strings.Contains(text, "  color: #10a37f;\n  background: rgba(") {
		t.Errorf("copied %q", text)
	}
}

func TestPictures(t *testing.T) {
	dir := os.Getenv("KONG_MARKS_PICTURES")
	if dir == "" {
		t.Skip("KONG_MARKS_PICTURES says where they go")
	}
	for name, dark := range map[string]bool{"dark": true, "light": false} {
		tt := ui.NewTesterWith(view(dark, true, nil), 840, 620, ui.TesterOptions{Dark: dark})
		tt.SetScale(2)
		tt.Frame()
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
}
