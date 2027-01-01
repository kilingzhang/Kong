package streamreveal

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/ui/live"
)

func TestTrackerGroupingLatinAndCJK(t *testing.T) {
	src := "Hello, **world**! 你好，世界。"
	letter := groupTokens(tokenizeMarkdownAware(src), UnitLetter)
	if len(letter) < 10 {
		t.Fatalf("expected letter groups >= 10, got %d", len(letter))
	}
	// Verify concatenated group bytes cover the whole source without gaps.
	cur := 0
	for _, g := range letter {
		if g.ByteStart != cur {
			t.Fatalf("letter group gap/overlap: got start %d, want %d", g.ByteStart, cur)
		}
		cur = g.ByteEnd
	}
	if cur != len(src) {
		t.Fatalf("letter groups ended at %d, want %d", cur, len(src))
	}

	word := groupTokens(tokenizeMarkdownAware("你好，世界"), UnitWord)
	if len(word) != 4 {
		t.Fatalf("expected 4 CJK word groups ([你, 好，, 世, 界]), got %d: %+v", len(word), word)
	}

	phrases := groupTokens(tokenizeMarkdownAware("First clause, second clause. 你好，世界。"), UnitPhrase)
	if len(phrases) < 4 {
		t.Fatalf("expected at least 4 phrase chunks, got %d: %+v", len(phrases), phrases)
	}
}

func TestTrackerPacingAndSettlement(t *testing.T) {
	var tr Tracker
	t0 := time.Unix(1000, 0)
	cfg := Config{Effect: EffectSoftEdge, MotionScale: 1.0}
	src := "Streaming responses smoothly across multiple tokens and lines of Markdown content."

	tr.Advance(src, true, t0, cfg)
	if tr.Revealing() != true {
		t.Fatal("expected tracker to be revealing on first streaming tick")
	}
	firstShown := tr.shownByteEnd()
	if firstShown <= 0 || firstShown >= len(src) {
		t.Fatalf("expected partial shown bytes during live stream, got %d/%d", firstShown, len(src))
	}

	// Simulate streaming frames at 16ms intervals.
	for step := 1; step <= 45; step++ {
		tr.Advance(src, true, t0.Add(time.Duration(step)*16*time.Millisecond), cfg)
	}
	midShown := tr.shownByteEnd()
	if midShown <= firstShown {
		t.Fatalf("expected forward progress during streaming (%d -> %d)", firstShown, midShown)
	}

	// Mark completion; catch-up should settle within 900ms for short text.
	doneAt := t0.Add(50 * 16 * time.Millisecond)
	settledAt := time.Duration(0)
	for ms := 16; ms <= 1200; ms += 16 {
		tr.Advance(src, false, doneAt.Add(time.Duration(ms)*time.Millisecond), cfg)
		if !tr.Revealing() {
			settledAt = time.Duration(ms) * time.Millisecond
			break
		}
	}
	if tr.Revealing() {
		t.Fatal("expected tracker to settle cleanly after completion")
	}
	if settledAt > 900*time.Millisecond {
		t.Fatalf("expected short completed message to settle <= 900ms, took %v", settledAt)
	}
}

// A reply that was already half written when the reader opens it stands there
// at once; what comes after it types itself in.
func TestTrackerShowsWrittenTextAtOnce(t *testing.T) {
	var tr Tracker
	t0 := time.Unix(1000, 0)
	cfg := Config{Effect: EffectSoftEdge, MotionScale: 1.0}
	written := "A long reply that was already here before the reader opened the session."

	tr.Show(written, true, t0, cfg)
	for step := 1; step <= 3; step++ {
		if tr.Revealing() || tr.shownByteEnd() != len(written) {
			t.Fatalf("frame %d shows %d of %d bytes, revealing=%v", step, tr.shownByteEnd(), len(written), tr.Revealing())
		}
		tr.Advance(written, true, t0.Add(time.Duration(step)*16*time.Millisecond), cfg)
	}

	more := written + " And this sentence comes in while they read it."
	tr.Advance(more, true, t0.Add(80*time.Millisecond), cfg)
	if shown := tr.shownByteEnd(); !tr.Revealing() || shown < len(written) || shown >= len(more) {
		t.Fatalf("new words show %d of %d bytes (%d were there), revealing=%v", shown, len(more), len(written), tr.Revealing())
	}
}

func TestPreviewStreamSourceAndCJKPacing(t *testing.T) {
	cfg := Config{Effect: EffectSoftEdge, Unit: UnitPhrase, MotionScale: 1.0}
	src := "流式输出 **Markdown** 与 `代码` 片段，阅读流畅自然。"
	part := PreviewStreamSource(src, 0.3, cfg)
	if len(part) == 0 || len(part) >= len(src) {
		t.Fatalf("expected non-empty proper prefix at 30%%, got %q", part)
	}
	if PreviewStreamSource(src, 1.0, cfg) != src {
		t.Fatalf("expected full source at progress=1")
	}

	var enTr, zhTr Tracker
	t0 := time.Unix(2000, 0)
	enSrc := "Streaming smoothly across lines of Markdown prose."
	zhSrc := "流式输出文字逐字浮现，阅读自然舒适不突兀。"
	enTr.Advance(enSrc, true, t0, cfg)
	zhTr.Advance(zhSrc, true, t0, cfg)
	enTr.Advance(enSrc, true, t0.Add(300*time.Millisecond), cfg)
	zhTr.Advance(zhSrc, true, t0.Add(300*time.Millisecond), cfg)
	if zhTr.shown >= enTr.shown {
		t.Fatalf("expected CJK stream pacing (%v) to advance gentler than Latin (%v)", zhTr.shown, enTr.shown)
	}
}

func TestRenderAllEffectsAndReduceMotion(t *testing.T) {
	effects := []string{
		EffectSoftEdge,
		EffectBlurIn,
		EffectDecode,
		EffectPixelTrail,
		EffectRise,
		EffectOff,
	}
	sample := "AI streaming **Markdown** with `inlineCode` and [citations](https://example.com) 中文测试，自然流畅。"

	for _, eff := range effects {
		t.Run(eff, func(t *testing.T) {
			streaming := true
			src := sample
			cfg := Config{
				Effect:          eff,
				Unit:            UnitAuto,
				MotionScale:     1.0,
				AccentPrimary:   s.RGB(48, 108, 224),
				AccentSecondary: s.RGB(142, 74, 212),
				AccentTertiary:  s.RGB(235, 104, 75),
			}
			var reply Reply
			Use(func() Config { return cfg })
			tt := ui.NewTester(func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.RGB(252, 252, 253)), s.Padding(16)).Children(func() {
					reply = RenderMarkdown(live.Just(src), nil, live.Of(func() bool { return streaming }))
				})
			}, 440, 120)

			// Step frames so an active mid-stream edge is visible.
			frames := 14
			if eff == EffectRise {
				frames = 4
			}
			for i := 0; i < frames; i++ {
				tt.Advance(16 * time.Millisecond)
			}
			img := tt.Image()
			if img.Bounds().Dx() != 440 {
				t.Fatalf("unexpected image width %d", img.Bounds().Dx())
			}
			midPix := append([]byte(nil), img.Pix...)

			if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
				_ = os.MkdirAll(dir, 0o755)
				outPath := filepath.Join(dir, "streamreveal_"+eff+".png")
				f, err := os.Create(outPath)
				if err != nil {
					t.Fatalf("create %s: %v", outPath, err)
				}
				_ = png.Encode(f, img)
				_ = f.Close()
			}

			if eff == EffectOff {
				if !reply.Revealed() {
					t.Fatal("expected EffectOff to reveal immediately")
				}
				return
			}
			if reply.Revealed() {
				t.Fatalf("effect %s revealed prematurely during active streaming", eff)
			}

			streaming = false
			tt.Frame()
			for i := 0; i < 120 && !reply.Revealed(); i++ {
				tt.Advance(16 * time.Millisecond)
			}
			if !reply.Revealed() {
				t.Fatalf("effect %s did not settle after completion frames", eff)
			}
			settledImg := tt.Image()
			if len(settledImg.Pix) != len(midPix) {
				t.Fatal("settled image dimension changed")
			}
			differs := false
			for idx := range midPix {
				if midPix[idx] != settledImg.Pix[idx] {
					differs = true
					break
				}
			}
			if !differs {
				t.Fatalf("effect %s mid-stream render did not differ from settled state", eff)
			}
		})
	}
}

func TestMultiBlockHeadingsQuotesListsAndDarkPalette(t *testing.T) {
	src := "# Streaming Heading\n\nFirst settled paragraph with enough words to finish before the trailing blocks begin arriving.\n\n> Quoted insight during live output.\n\n- Bullet item one with **strong** emphasis and `code`\n- Bullet item two still revealing smoothly"
	streaming := true
	cfg := Config{
		Effect:          EffectSoftEdge,
		Unit:            UnitWord,
		MotionScale:     1.0,
		Dark:            true,
		AccentPrimary:   s.RGB(94, 156, 255),
		AccentSecondary: s.RGB(184, 128, 255),
		AccentTertiary:  s.RGB(255, 132, 92),
	}
	var reply Reply
	Use(func() Config { return cfg })
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.RGB(24, 25, 29)), s.Padding(16)).Children(func() {
			reply = RenderMarkdown(live.Just(src), &markdown.Options{
				Theme: &markdown.Theme{
					FontSize:       14,
					LineHeight:     1.5,
					Text:           s.RGB(235, 237, 242),
					Strong:         s.RGB(250, 251, 255),
					QuoteText:      s.RGB(170, 176, 190),
					Code:           s.RGB(235, 237, 242),
					CodeBackground: s.RGBA(255, 255, 255, 22),
					Link:           s.RGB(94, 156, 255),
				},
			}, live.Of(func() bool { return streaming }))
		})
	}, 480, 260)

	for i := 0; i < 22; i++ {
		tt.Advance(16 * time.Millisecond)
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		outPath := filepath.Join(dir, "streamreveal_dark_multiblock.png")
		f, err := os.Create(outPath)
		if err != nil {
			t.Fatalf("create %s: %v", outPath, err)
		}
		_ = png.Encode(f, tt.Image())
		_ = f.Close()
	}

	streaming = false
	tt.Frame()
	for i := 0; i < 120 && !reply.Revealed(); i++ {
		tt.Advance(16 * time.Millisecond)
	}
	if !reply.Revealed() {
		t.Fatal("expected multi-block dark markdown stream to settle cleanly")
	}
}
