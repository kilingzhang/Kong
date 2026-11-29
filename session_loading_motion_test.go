package main

import (
	chat "kong/internal/ui/chat"
	"image"
	"image/png"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/labelmotion"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
)

func TestSessionTimelineLoadingLibraryAndThinkingGlow(t *testing.T) {
	// Find three real session IDs that map to each distinct loader in the library.
	wantKinds := pixelart.SessionLoaders()
	sampleIDs := make(map[pixelart.LoaderKind]string, len(wantKinds))
	for i := 0; i < 500 && len(sampleIDs) < len(wantKinds); i++ {
		sid := "sess-demo-" + string(rune('a'+i%26)) + "-" + string(rune('0'+(i/26)%10)) + "-" + string(rune('0'+(i/260)%10))
		k := pixelart.SessionLoaderForID(sid)
		if _, ok := sampleIDs[k]; !ok {
			sampleIDs[k] = sid
		}
	}
	if len(sampleIDs) != len(wantKinds) {
		t.Fatalf("could not find representative session IDs for all %d loaders, got %v", len(wantKinds), sampleIDs)
	}

	// Verify active turn trace renders cleanly, animates while running, and
	// drops to zero idle frames once settled.
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionSnappy)
	sessID := sampleIDs[pixelart.LoaderMatrixRipple]
	blk := &UIBlock{ID: "blk-trace-loader", Kind: blockKindAgentChat, SessionID: sessID}
	a.wsCtrl().EnsureLayout().Blocks[blk.ID] = blk
	sv := &chat.SessionView{SessionCore: agentchat.SessionCore{Status: "running"}}
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	runningSeg := chat.AgentTurnSegment{
		TurnID:   "turn-1",
		IsActive: true,
		TraceItems: []*chat.AgentRenderItem{
			{ID: "th-1", TurnID: "turn-1", Kind: "thought", Text: "Inspecting layout tokens", Completed: false, Status: "running"},
		},
	}
	settledSeg := chat.AgentTurnSegment{
		TurnID:   "turn-1",
		IsActive: false,
		TraceItems: []*chat.AgentRenderItem{
			{ID: "th-1", TurnID: "turn-1", Kind: "thought", Text: "Inspecting layout tokens", Completed: true, Status: "completed", DurationMs: 2400},
		},
	}

	running := true
	tt := ui.NewTester(func(c *ui.Context) {
		a.applyTheme(c)
		tTheme := c.Theme()
		p := a.themePalette(true, kit.Colors(true))
		tTheme.Dark = true
		tones := a.agentChatTones(tTheme, p)
		tx := a.tx(c)
		seg := settledSeg
		sum := chat.AgentTurnTraceSummary{Show: true, TraceDurMs: 2400}
		if running {
			seg = runningSeg
			sum = chat.AgentTurnTraceSummary{Show: true, AnyTraceRunning: true}
		}
		ui.Box(c).Fill().Background(p.Canvas).Padding(16).Children(func() {
			a.chatCtrl().RenderAgentTurnTrace(c, chat.AgentTimelineTraceCtx{
				T: tTheme, P: p, Tones: tones, Tx: tx, Pv: pv, BlockID: blk.ID,
				Sv: sv, TraceKey: "turn-1",
			}, sessID, seg, sum)
		})
	}, 420, 120)

	tt.Frame()
	if !tt.FramePending() {
		t.Fatalf("expected running trace row to schedule animation frames")
	}
	f1 := tt.Image()
	tt.Advance(380 * time.Millisecond)
	tt.Frame()
	f2 := tt.Image()
	if regionDiffCount(f1, f2, image.Rect(0, 0, 420, 120)) == 0 {
		t.Fatalf("expected running trace loader + glowing Thinking sweep to change pixels across 380ms")
	}

	// Settle the turn: once the completion glint finishes, idle frames must drop to zero.
	running = false
	sv.Status = "idle"
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if tt.FramePending() {
		t.Fatalf("expected settled trace row to settle to zero pending animation frames")
	}

	// Optional visual inspection sheet when KONG_RENDER_DIR is set.
	renderDir := os.Getenv("KONG_RENDER_DIR")
	if renderDir == "" {
		return
	}
	if err := os.MkdirAll(renderDir, 0o755); err != nil {
		t.Fatal(err)
	}

	type sheetTheme struct {
		name    string
		themeID string
		dark    bool
	}
	sheets := []sheetTheme{
		{name: "obsidian-dusk", themeID: "obsidian-dusk", dark: true},
		{name: "copper-dusk", themeID: "copper-dusk", dark: true},
		{name: "starlight-mist", themeID: "starlight-mist", dark: false},
	}

	for _, sh := range sheets {
		appView := newApp()
		appView.prefs.Interface.Language = "en"
		appView.motion = int(kit.MotionSnappy)
		if sh.dark {
			appView.prefs.Themes.DarkID = sh.themeID
		} else {
			appView.prefs.Themes.LightID = sh.themeID
		}

		// Render 4 time slices of the full showcase (all 16 loaders inline with glowing
		// "Thinking" / "思考中", plus 38pt close-ups and Animation Style: Off).
		times := []time.Duration{
			0,
			400 * time.Millisecond,
			820 * time.Millisecond,
			1220 * time.Millisecond,
		}
		var frames []*image.RGBA
		var curStep time.Duration
		st := ui.NewTester(func(c *ui.Context) {
			appView.applyTheme(c)
			p := appView.themePalette(sh.dark, kit.Colors(sh.dark))
			lblCol := kit.AgentTraceLabelColor(sh.dark, p, false)
			ui.Column(c).Fill().Background(p.Canvas).Padding(18).Gap(12).Children(func() {
				ui.Text(c, sh.name+" @ "+curStep.String()).FontSize(11).TextColor(p.Text.Alpha(0.55))
				// Inline session timeline rows in 2 balanced columns for every loader kind.
				half := (len(wantKinds) + 1) / 2
				ui.Row(c.Key("demo-inline-cols")).Gap(20).AlignItems(ui.Start).Children(func() {
					ui.Column(c.Key("demo-col-l")).Gap(8).Children(func() {
						for _, k := range wantKinds[:half] {
							sid := sampleIDs[k]
							ui.Row(c.Key("demo-row-" + k.String())).Gap(4).AlignItems(ui.Center).Children(func() {
								chat.RenderAgentTimelineLoader(c, sid, 13.5, sh.dark, p, false)
								labelmotion.RenderMorphLabel(c, "demo-lbl-"+k.String(), "Thinking", 13.5, lblCol,
									kit.AgentShimmerStyle(sh.dark, p, lblCol, true, false))
								ui.Text(c, " · "+k.String()).FontSize(10).TextColor(p.Text.Alpha(0.42))
							})
						}
					})
					ui.Column(c.Key("demo-col-r")).Gap(8).Children(func() {
						for _, k := range wantKinds[half:] {
							sid := sampleIDs[k]
							ui.Row(c.Key("demo-row-" + k.String())).Gap(4).AlignItems(ui.Center).Children(func() {
								chat.RenderAgentTimelineLoader(c, sid, 13.5, sh.dark, p, false)
								labelmotion.RenderMorphLabel(c, "demo-lbl-"+k.String(), "Thinking", 13.5, lblCol,
									kit.AgentShimmerStyle(sh.dark, p, lblCol, true, false))
								ui.Text(c, " · "+k.String()).FontSize(10).TextColor(p.Text.Alpha(0.42))
							})
						}
						// Chinese label row to verify CJK glow & alignment.
						ui.Row(c.Key("demo-row-zh")).Gap(4).AlignItems(ui.Center).Children(func() {
							chat.RenderAgentTimelineLoader(c, sampleIDs[pixelart.LoaderMatrixGlider], 13.5, sh.dark, p, false)
							labelmotion.RenderMorphLabel(c, "demo-lbl-zh", "正在思考 4 秒", 13.5, lblCol,
								kit.AgentShimmerStyle(sh.dark, p, lblCol, true, false))
						})
					})
				})
				// 38pt close-ups of all 16 loaders + static Reduce Motion tile (3 rows of 6).
				type closeupItem struct {
					label         string
					kind          pixelart.LoaderKind
					disableMotion bool
				}
				items := make([]closeupItem, 0, len(wantKinds)+1)
				for _, k := range wantKinds {
					items = append(items, closeupItem{label: k.String(), kind: k})
				}
				items = append(items, closeupItem{label: "motion-off", kind: pixelart.LoaderMatrixDiamond, disableMotion: true})
				for rowStart := 0; rowStart < len(items); rowStart += 6 {
					rowEnd := min(rowStart+6, len(items))
					ui.Row(c.Key("demo-closeup-"+string(rune('0'+rowStart/6)))).Gap(12).Padding(4, 0, 0, 0).AlignItems(ui.Center).Children(func() {
						for _, item := range items[rowStart:rowEnd] {
							ui.Column(c).Gap(4).AlignItems(ui.Center).Children(func() {
								ui.Box(c).Size(52, 52).Radius(12).Center().
									Background(p.SurfaceSubtle).Border(0.5, p.Border).Children(func() {
									renderPixelLoaderKind(c, item.kind, 38, sh.dark, p, item.disableMotion)
								})
								ui.Text(c, item.label).FontSize(9).TextColor(p.Text.Alpha(0.55))
							})
						}
					})
				}
			})
		}, 430, 544)
		st.SetScale(2)

		// Align to exact phase 0ms of ShimmerPeriod so the 4 stitched frames
		// always capture the same sweep moments deterministically.
		rem := time.Duration(st.Now().UnixNano() % int64(2000*time.Millisecond))
		if rem < 0 {
			rem += 2000 * time.Millisecond
		}
		if rem > 0 {
			st.Advance(2000*time.Millisecond - rem)
		}
		prev := time.Duration(0)
		for _, ts := range times {
			if delta := ts - prev; delta > 0 {
				st.Advance(delta)
			}
			prev = ts
			curStep = ts
			st.Frame()
			frames = append(frames, st.Image())
		}

		// Stitch 4 frames horizontally into a single Retina comparison PNG.
		fw, fh := frames[0].Bounds().Dx(), frames[0].Bounds().Dy()
		out := image.NewRGBA(image.Rect(0, 0, fw*len(frames), fh))
		for i, fr := range frames {
			b := fr.Bounds()
			for y := b.Min.Y; y < b.Max.Y; y++ {
				for x := b.Min.X; x < b.Max.X; x++ {
					out.Set(i*fw+x, y, fr.At(x, y))
				}
			}
		}
		path := filepath.Join(renderDir, "session-loaders-"+sh.name+".png")
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, out); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		_ = f.Close()
		_ = agentproto.Session{}
	}
}
