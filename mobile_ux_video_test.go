//go:build !ios && !android

package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/ui/workspace"
	"fmt"
	"image"
	"image/color"
	"kong/internal/agentproto"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/mobilevoice"
	"kong/internal/ui/kit"
	shellui "kong/internal/ui/shell"
)

type mobileVideoRecorder struct {
	t        *testing.T
	tt       *ui.Tester
	cmd      *exec.Cmd
	stdin    *os.File
	w, h     int
	scale    float32
	safeTop  float32
	safeR    float32
	safeBot  float32
	safeL    float32
	hwBot    float32
	dark     bool
	touchOn  bool
	touchX   float32
	touchY   float32
	frames   int
	outPath  string
	frameBuf []byte
}

func startMobileVideo(t *testing.T, tt *ui.Tester, outPath string, logicalW, logicalH int, scale float32, dark bool) *mobileVideoRecorder {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatal(err)
	}
	tt.SetScale(scale)
	pw := int(math.Round(float64(logicalW) * float64(scale)))
	ph := int(math.Round(float64(logicalH) * float64(scale)))
	// libx264 yuv420p requires even dimensions.
	if pw%2 != 0 {
		pw++
	}
	if ph%2 != 0 {
		ph++
	}
	cmd := exec.Command("ffmpeg",
		"-y",
		"-loglevel", "error",
		"-f", "rawvideo",
		"-pix_fmt", "rgba",
		"-s", fmt.Sprintf("%dx%d", pw, ph),
		"-r", "30",
		"-i", "pipe:0",
		"-c:v", "libx264",
		"-preset", "veryfast",
		"-crf", "20",
		"-pix_fmt", "yuv420p",
		"-movflags", "+faststart",
		outPath,
	)
	pipeR, pipeW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = pipeR
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		_ = pipeR.Close()
		_ = pipeW.Close()
		t.Fatal(err)
	}
	_ = pipeR.Close()
	return &mobileVideoRecorder{
		t:        t,
		tt:       tt,
		cmd:      cmd,
		stdin:    pipeW,
		w:        pw,
		h:        ph,
		scale:    scale,
		dark:     dark,
		outPath:  outPath,
		frameBuf: make([]byte, pw*ph*4),
	}
}

func (r *mobileVideoRecorder) setInsets(top, right, bottom, left float32) {
	r.safeTop, r.safeR, r.safeBot, r.safeL = top, right, bottom, left
	if bottom < 120 {
		r.hwBot = bottom
	}
	r.tt.SetInsets(top, right, bottom, left)
}

func (r *mobileVideoRecorder) setDark(dark bool) {
	r.dark = dark
	r.tt.SetDark(dark)
}

func blendPx(buf []byte, w, h, x, y int, c color.RGBA) {
	if x < 0 || y < 0 || x >= w || y >= h || c.A == 0 {
		return
	}
	off := (y*w + x) * 4
	a := uint32(c.A)
	inv := 255 - a
	buf[off+0] = byte((uint32(c.R)*a + uint32(buf[off+0])*inv) / 255)
	buf[off+1] = byte((uint32(c.G)*a + uint32(buf[off+1])*inv) / 255)
	buf[off+2] = byte((uint32(c.B)*a + uint32(buf[off+2])*inv) / 255)
	buf[off+3] = 255
}

func fillRoundedRect(buf []byte, w, h, x0, y0, rw, rh, rad int, c color.RGBA) {
	if rw <= 0 || rh <= 0 {
		return
	}
	if rad*2 > rw {
		rad = rw / 2
	}
	if rad*2 > rh {
		rad = rh / 2
	}
	x1 := x0 + rw
	y1 := y0 + rh
	for y := max(0, y0); y < min(h, y1); y++ {
		for x := max(0, x0); x < min(w, x1); x++ {
			dx, dy := 0, 0
			if x < x0+rad {
				dx = (x0 + rad) - x
			} else if x >= x1-rad {
				dx = x - (x1 - rad - 1)
			}
			if y < y0+rad {
				dy = (y0 + rad) - y
			} else if y >= y1-rad {
				dy = y - (y1 - rad - 1)
			}
			if dx > 0 && dy > 0 && dx*dx+dy*dy > rad*rad {
				continue
			}
			blendPx(buf, w, h, x, y, c)
		}
	}
}

func drawCircle(buf []byte, w, h, cx, cy, outerR, innerR int, fill, ring color.RGBA) {
	for y := max(0, cy-outerR-1); y <= min(h-1, cy+outerR+1); y++ {
		dy := y - cy
		for x := max(0, cx-outerR-1); x <= min(w-1, cx+outerR+1); x++ {
			dx := x - cx
			d2 := dx*dx + dy*dy
			if d2 <= innerR*innerR {
				blendPx(buf, w, h, x, y, fill)
			} else if d2 <= outerR*outerR {
				blendPx(buf, w, h, x, y, ring)
			}
		}
	}
}

func (r *mobileVideoRecorder) overlayHardwareChrome(img *image.RGBA) {
	b := img.Bounds()
	copyW := min(r.w, b.Dx())
	copyH := min(r.h, b.Dy())
	for y := 0; y < copyH; y++ {
		srcOff := y * img.Stride
		dstOff := y * r.w * 4
		copy(r.frameBuf[dstOff:dstOff+copyW*4], img.Pix[srcOff:srcOff+copyW*4])
	}
	s := r.scale

	// 1. Dynamic Island (portrait top or landscape left).
	if r.safeTop >= 47 {
		islandW := int(124 * s)
		islandH := int(36 * s)
		islandX := (r.w - islandW) / 2
		islandY := int(11 * s)
		fillRoundedRect(r.frameBuf, r.w, r.h, islandX, islandY, islandW, islandH, islandH/2, color.RGBA{10, 10, 12, 245})
	} else if r.safeL >= 47 {
		islandW := int(36 * s)
		islandH := int(124 * s)
		islandX := int(11 * s)
		islandY := (r.h - islandH) / 2
		fillRoundedRect(r.frameBuf, r.w, r.h, islandX, islandY, islandW, islandH, islandW/2, color.RGBA{10, 10, 12, 245})
	}

	// 2. Simulated iOS software keyboard when safeBottom >= 120.
	if r.safeBot >= 120 {
		kbH := int(r.safeBot * s)
		kbY := r.h - kbH
		kbBg := color.RGBA{210, 213, 219, 250}
		keyBg := color.RGBA{255, 255, 255, 245}
		if r.dark {
			kbBg = color.RGBA{28, 30, 36, 252}
			keyBg = color.RGBA{56, 60, 70, 245}
		}
		fillRoundedRect(r.frameBuf, r.w, r.h, 0, kbY, r.w, kbH, 0, kbBg)
		// Top hairline of keyboard
		fillRoundedRect(r.frameBuf, r.w, r.h, 0, kbY, r.w, max(1, int(s)), 0, color.RGBA{120, 125, 135, 120})
		// Draw 4 subtle keycap rows so the keyboard area is immediately unmistakable
		padX := int(6 * s)
		gap := int(5 * s)
		keyH := int(42 * s)
		rowStart := kbY + int(12*s)
		rows := []int{10, 9, 9, 4}
		for ri, count := range rows {
			ry := rowStart + ri*(keyH+int(10*s))
			if ry+keyH > r.h-int(r.hwBot*s) {
				break
			}
			availW := r.w - padX*2 - gap*(count-1)
			kw := availW / count
			for ci := 0; ci < count; ci++ {
				kx := padX + ci*(kw+gap)
				fillRoundedRect(r.frameBuf, r.w, r.h, kx, ry, kw, keyH, int(6*s), keyBg)
			}
		}
	}

	// 3. Home Indicator bar at bottom.
	if r.hwBot >= 16 {
		barW := int(134 * s)
		barH := int(5 * s)
		barX := (r.w - barW) / 2
		barY := r.h - int(8*s) - barH
		barCol := color.RGBA{30, 32, 38, 175}
		if r.dark {
			barCol = color.RGBA{235, 238, 245, 175}
		}
		fillRoundedRect(r.frameBuf, r.w, r.h, barX, barY, barW, barH, barH/2, barCol)
	}

	// 4. Touch finger indicator.
	if r.touchOn {
		cx := int(r.touchX * s)
		cy := int(r.touchY * s)
		drawCircle(r.frameBuf, r.w, r.h, cx, cy, int(18*s), int(11*s),
			color.RGBA{235, 118, 86, 155},
			color.RGBA{255, 255, 255, 215},
		)
	}
}

func (r *mobileVideoRecorder) captureFrame() {
	r.tt.Frame()
	r.overlayHardwareChrome(r.tt.Image())
	if _, err := r.stdin.Write(r.frameBuf); err != nil {
		r.t.Fatalf("write video frame %d: %v", r.frames, err)
	}
	r.frames++
}

func (r *mobileVideoRecorder) hold(frames int) {
	for i := 0; i < frames; i++ {
		r.tt.Advance(33 * time.Millisecond)
		r.captureFrame()
	}
}

func (r *mobileVideoRecorder) tapAt(x, y float32, settleFrames int) {
	r.touchOn = true
	r.touchX, r.touchY = x, y
	r.tt.FingerDown(x, y)
	r.captureFrame()
	r.hold(3)
	r.tt.FingerUp(x, y)
	r.touchOn = false
	r.captureFrame()
	r.hold(settleFrames)
}

func (r *mobileVideoRecorder) tapAccess(label string, settleFrames int) bool {
	if info, ok := r.tt.Access(label); ok && info.Bounds.W > 0 && info.Bounds.H > 0 {
		r.tapAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2, settleFrames)
		return true
	}
	if rect, ok := r.tt.Find(label); ok && rect.W > 0 && rect.H > 0 {
		r.tapAt(rect.X+rect.W/2, rect.Y+rect.H/2, settleFrames)
		return true
	}
	r.t.Logf("[VIDEO WARN] target %q not found in current frame", label)
	return false
}

func (r *mobileVideoRecorder) drag(x0, y0, x1, y1 float32, steps, settleFrames int) {
	r.touchOn = true
	r.touchX, r.touchY = x0, y0
	r.tt.FingerDown(x0, y0)
	r.captureFrame()
	for i := 1; i <= steps; i++ {
		u := float32(i) / float32(steps)
		// Smooth ease-in-out finger trajectory.
		e := u * u * (3 - 2*u)
		r.touchX = x0 + (x1-x0)*e
		r.touchY = y0 + (y1-y0)*e
		r.tt.Advance(22 * time.Millisecond)
		r.tt.FingerMove(r.touchX, r.touchY)
		r.captureFrame()
	}
	r.tt.FingerUp(x1, y1)
	r.touchOn = false
	r.captureFrame()
	r.hold(settleFrames)
}

func (r *mobileVideoRecorder) animateIME(toBottom float32, steps int) {
	from := r.safeBot
	for i := 1; i <= steps; i++ {
		u := float32(i) / float32(steps)
		e := 1 - (1-u)*(1-u)*(1-u)
		cur := from + (toBottom-from)*e
		r.setInsets(r.safeTop, r.safeR, cur, r.safeL)
		r.tt.Advance(25 * time.Millisecond)
		r.captureFrame()
	}
	r.setInsets(r.safeTop, r.safeR, toBottom, r.safeL)
	r.hold(6)
}

func (r *mobileVideoRecorder) close() {
	if r.stdin != nil {
		_ = r.stdin.Close()
		r.stdin = nil
	}
	if r.cmd != nil {
		if err := r.cmd.Wait(); err != nil {
			r.t.Fatalf("ffmpeg exit for %s: %v", r.outPath, err)
		}
		r.cmd = nil
	}
	r.t.Logf("Recorded %s (%d frames, %.1fs)", r.outPath, r.frames, float64(r.frames)/30.0)
}

func seedRichMobileApp(t *testing.T, lang string) (*app, agentproto.Project, agentproto.Session, *UIBlock, *chat.SessionView) {
	t.Helper()
	a, svc, proj, sess, blk, sv := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.Language = lang
	a.prefs.Interface.Scheme = 2
	a.motion = int(kit.MotionSnappy)
	a.prefs.Interface.Motion = int(kit.MotionSnappy)

	// Add extra sessions & projects so sidebar looks realistic.
	_, snap2, err := svc.CreateSession(proj.ID, "Mobile Gesture & Sheet Polish", "", "")
	if err == nil {
		a.chatCtrl().ApplyAgentIndex(snap2)
	}
	_, snap3, err := svc.CreateSession(proj.ID, "Right Panel Touch Targets", "", "")
	if err == nil {
		a.chatCtrl().ApplyAgentIndex(snap3)
	}
	a.chatCtrl().SwitchBlockSession(blk, sess.ID)

	now := time.Now()
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u0", TurnID: "t0", Kind: "user", Completed: true, Status: "completed", SentAtMs: now.Add(-6 * time.Minute).UnixMilli(),
			Text: "Can you audit the mobile navigation and composer layout across portrait and landscape?"},
		{ID: "th0", TurnID: "t0", Kind: "thought", Completed: true, ThoughtSummary: "Checking viewport breakpoints and safe-area insets",
			ThoughtText: "Inspecting ViewportProfile, docked composer, adaptive sheets, and touch targets across iPhone and iPad."},
		{ID: "c0", TurnID: "t0", Kind: "command", Completed: true, Status: "completed", DurationMs: 640,
			Command: "go test -run TestMobileAdaptive .", Output: "ok  kong\t1.82s\nPASS"},
		{ID: "a0", TurnID: "t0", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "I audited the mobile layout across `393×852`, `852×393`, and `820×1180` viewports.\n\n| Surface | Portrait | Landscape |\n| --- | --- | --- |\n| Composer | Docked above IME | Respects 59pt side safe areas |\n| Sheets | Drag-to-dismiss | Clamped to short height |\n\n```go\nfunc (a *app) updateViewportProfile(c *ui.Context) ViewportProfile {\n    winW, winH := c.Size()\n    return ViewportProfile{WindowW: winW, WindowH: winH}\n}\n```\nEverything is ready for interactive verification."},
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", SentAtMs: now.Add(-2 * time.Minute).UnixMilli(),
			Text: "Great! Let's also check scrolling, drawer gestures, model picker, thread details, and right panel."},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "Here is the complete checklist we should verify frame by frame:\n\n1. Left-edge swipe to open the sidebar drawer smoothly without jitter.\n2. Composer ergonomics above the software keyboard with comfortable touch targets.\n3. Bottom sheets with grabbers, detents, and clean safe-area padding.\n4. Secondary panes (Right Panel, Explorer, File Preview, Terminal) with clear Back navigation.\n5. Settings and Onboarding readability in both Dark and Light themes."},
	}
	sv.LatestTurnID = "t1"
	sv.ContentSeq++
	a.chatCtrl().State.EnsurePaneView(blk.ID).Draft = "Check spacing & touch targets"
	return a, proj, sess, blk, sv
}

func TestRecordMobileUXVideos(t *testing.T) {
	dir := os.Getenv("KONG_MOBILE_VIDEO_DIR")
	if dir == "" {
		t.Skip("set KONG_MOBILE_VIDEO_DIR to record mobile UX review videos")
	}

	// =========================================================================
	// VIDEO 1: iPhone 16 Pro Core Chat, Scroll, Drawer, Composer, IME, Sheets, Light + ZH
	// =========================================================================
	t.Run("01_iphone_core_chat_composer_ime", func(t *testing.T) {
		a, _, _, blk, _ := seedRichMobileApp(t, "en")
		tx := a.msg()
		prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
		tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
		rec := startMobileVideo(t, tt, filepath.Join(dir, "01_iphone_core_chat_composer_ime.mp4"), 393, 852, 2, true)
		defer rec.close()
		rec.setInsets(59, 0, 34, 0)
		rec.hold(22)

		// 1. Finger scroll up in chat timeline -> check Jump-to-latest pill -> scroll back down.
		rec.drag(196, 360, 196, 620, 14, 18)
		rec.tapAccess(tx.AgentJumpToLatest(), 15)

		// 2. Left-edge swipe right 1:1 to open Sidebar Drawer, inspect, then swipe left to close.
		rec.drag(16, 420, 260, 420, 16, 20)
		rec.drag(240, 420, 30, 420, 14, 16)

		// 3. Focus composer & raise IME keyboard.
		pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
		rec.tapAccess(tx.AgentComposerPlaceholder(), 4)
		pv.CompFocus.ComposerFocused = true
		rec.animateIME(336, 10)
		rec.hold(18)

		// 4. Open [+] quick actions menu above keyboard.
		rec.tapAccess(tx.AgentComposerActionsLabel(), 18)
		// Dismiss [+] menu by tapping outside.
		rec.tapAt(196, 180, 12)

		// 5. Open Model & Effort sheet above keyboard -> expand detent -> dismiss down.
		pv.PickerUI.ModelPickerOpen = true
		rec.hold(18)
		if grab, ok := tt.AccessByRole(ui.RoleButton, tx.AgentModelPickerLabel()); ok {
			rec.drag(196, grab.Bounds.Y+10, 196, grab.Bounds.Y-72, 12, 14)
		}
		if grab, ok := tt.AccessByRole(ui.RoleButton, tx.AgentModelPickerLabel()); ok {
			rec.drag(196, grab.Bounds.Y+10, 196, grab.Bounds.Y+190, 14, 14)
		} else {
			pv.PickerUI.ModelPickerOpen = false
			rec.hold(10)
		}

		// 6. Dismiss IME keyboard.
		pv.CompFocus.ComposerFocused = false
		rec.animateIME(34, 10)

		// 7. Open Thread Details sheet from header -> inspect!
		a.threadDetails().OpenWorkspacePopover(nil, blk.ID, "")
		rec.hold(32)
		a.paneTD(blk.ID, true).wsGitA.WorkspacePopoverOpen = false
		rec.hold(10)

		// 8. Open Quick Palette bottom sheet -> drag down to dismiss.
		a.sidebarUI().OpenQuickPalette(false)
		rec.hold(18)
		if pal, ok := tt.Access(tx.PaletteTitle()); ok {
			rec.drag(196, pal.Bounds.Y+16, 196, pal.Bounds.Y+190, 14, 12)
		} else {
			a.chatCtrl().State.PaletteNav.PaletteOpen = false
			rec.hold(8)
		}

		// 9. Switch to Light Mode + Chinese (zh-Hans) to inspect visual polish & bilingual fit!
		a.prefs.Interface.Language = "zh-Hans"
		a.prefs.Interface.Scheme = 1
		rec.setDark(false)
		rec.hold(24)
		// Open drawer in Light Chinese mode too.
		rec.drag(16, 420, 260, 420, 14, 20)
		rec.drag(240, 420, 30, 420, 12, 12)
	})

	// =========================================================================
	// VIDEO 2: iPhone 16 Pro Secondary Panes (Right Panel, Explorer, File Preview, Terminal)
	// =========================================================================
	t.Run("02_iphone_panes_rightpanel_terminal_explorer", func(t *testing.T) {
		a, proj, _, blk, _ := seedRichMobileApp(t, "en")
		samplePath := filepath.Join(proj.RootPath, "very_long_mobile_interactive_controller.go")
		_ = os.WriteFile(samplePath, []byte("package main\n\nimport \"fmt\"\n\nfunc renderMobileSurface() {\n\tfmt.Println(\"10/10 polish\")\n}\n"), 0o644)
		_ = os.WriteFile(filepath.Join(proj.RootPath, "README.md"), []byte("# Kong Mobile\n\nAdaptive layout verification.\n"), 0o644)

		prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
		tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
		rec := startMobileVideo(t, tt, filepath.Join(dir, "02_iphone_panes_rightpanel_terminal_explorer.mp4"), 393, 852, 2, true)
		defer rec.close()
		rec.setInsets(59, 0, 34, 0)
		rec.hold(12)

		// 1. Open Right Panel empty launcher -> open Files & Diff tabs -> inspect top bar & tabs!
		rpID := a.wsCtrl().EnsureWorkspaceRightPanelOpen(blk.ID)
		rec.hold(22)
		if rp := a.wsCtrl().RightPanels[rpID]; rp != nil {
			// Open "+" menu inside Right Panel
			rp.AddMenuOpen = true
			rec.hold(20)
			rp.AddMenuOpen = false
			rec.hold(8)
		}
		a.wsCtrl().OpenRightPanelSurface(blk.ID, rpKindFiles, "")
		rec.hold(20)
		a.wsCtrl().OpenRightPanelSurface(blk.ID, workspace.RPKindFile, samplePath)
		rec.hold(20)
		// Try swipe-right to pop Right Panel back to Chat.
		rec.drag(32, 420, 310, 420, 16, 16)
		// Close right panel cleanly before next pane demo.
		if rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(a.wsCtrl().EnsureLayout().ActiveWindow(), blk); rpBlk != nil {
			a.wsCtrl().ToggleWorkspaceRightPanel(rpBlk.ID)
			rec.hold(10)
		}

		// 2. Open Explorer -> open File Preview -> inspect header + overflow + swipe-right pop.
		a.explorer().OpenExplorerInWorkspace(blk.ID, proj.RootPath)
		rec.hold(20)
		a.explorer().OpenFilePreviewFromBlock(blk.ID, proj.RootPath, kit.FilePreviewTarget{Path: samplePath})
		rec.hold(22)
		// Header swipe to switch pane.
		rec.drag(280, 82, 130, 82, 12, 16)
		// Body swipe-right pop back to primary chat.
		a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID = a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
		rec.drag(36, 420, 310, 420, 14, 16)

		// 3. Open Terminal split -> inspect terminal + touch accessory bar + IME open!
		a.wsCtrl().ToggleWorkspaceTerminalSplit(blk.ID)
		rec.hold(20)
		rec.animateIME(336, 10)
		rec.hold(22)
		rec.animateIME(34, 10)
		rec.hold(12)
	})

	// =========================================================================
	// VIDEO 3: Settings, Usage, Onboarding, Screensaver, Landscape & iPhone SE
	// =========================================================================
	t.Run("03_iphone_settings_usage_onboarding_landscape", func(t *testing.T) {
		a, _, _, _, _ := seedRichMobileApp(t, "en")
		tx := a.msg()
		prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
		tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
		rec := startMobileVideo(t, tt, filepath.Join(dir, "03_iphone_settings_usage_onboarding_landscape.mp4"), 393, 852, 2, true)
		defer rec.close()
		rec.setInsets(59, 0, 34, 0)
		rec.hold(10)

		// 1. Settings category list -> Interface detail -> scroll -> left-edge swipe back -> Devices -> Add Host modal -> close.
		a.openSettings()
		rec.hold(20)
		rec.tapAccess(tx.CatAppearance(), 18)
		rec.drag(196, 620, 196, 300, 14, 12)
		rec.drag(12, 420, 290, 420, 14, 16)
		rec.tapAccess(tx.CatDevices(), 18)
		a.subsystems.devices.OpenAddRemoteHostModal()
		rec.hold(14)
		rec.animateIME(336, 8)
		rec.hold(16)
		a.subsystems.devices.RemoteHosts.EditorOpen = false
		rec.animateIME(34, 8)
		// Swipe back to categories, then swipe right to close Settings.
		rec.drag(12, 420, 290, 420, 14, 14)
		rec.drag(100, 420, 350, 420, 14, 14)

		// 2. Usage dialog -> swipe-right dismiss.
		a.usage.OpenModal()
		rec.hold(20)
		rec.drag(40, 320, 330, 320, 14, 14)

		// 3. Onboarding Steps 1 -> 2 -> 3 (swipe left through steps).
		a.shell().ReopenOnboarding()
		a.shell().SetOnboardingStep(shellui.OnboardStepWelcome, tt.Now())
		rec.hold(20)
		rec.drag(310, 420, 80, 420, 14, 18)
		rec.drag(310, 420, 80, 420, 14, 22)
		a.shell().Onboarding.Open = false
		rec.hold(8)

		// 4. Screensaver -> hold resting state clearly, then swipe up to unlock.
		a.shell().Screensaver.Open = true
		rec.hold(34)
		rec.drag(196, 680, 196, 460, 14, 14)
	})

	// =========================================================================
	// VIDEO 3B: iPhone 16 Pro Landscape (852x393)
	// =========================================================================
	t.Run("03b_iphone_landscape", func(t *testing.T) {
		a, _, _, blk, _ := seedRichMobileApp(t, "en")
		prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
		tt := ui.NewTesterWith(a.view, 852, 393, ui.TesterOptions{Preferences: prefs, Dark: true})
		rec := startMobileVideo(t, tt, filepath.Join(dir, "03b_iphone_landscape.mp4"), 852, 393, 2, true)
		defer rec.close()
		rec.setInsets(0, 59, 21, 59)
		rec.hold(24)
		// Open drawer in landscape
		rec.drag(64, 196, 320, 196, 14, 18)
		rec.drag(280, 196, 40, 196, 14, 14)
		// Open Model picker sheet in short landscape
		pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
		pv.PickerUI.ModelPickerOpen = true
		rec.hold(22)
		pv.PickerUI.ModelPickerOpen = false
		rec.hold(10)
		// Open Settings in short landscape
		a.openSettings()
		rec.hold(22)
		a.settings.Window.InWindowOpen = false
		rec.hold(8)
	})

	// =========================================================================
	// VIDEO 4: iPad Portrait (820x1180) & Slide-Over Inspector
	// =========================================================================
	t.Run("04_ipad_portrait_adaptive", func(t *testing.T) {
		a, proj, _, blk, _ := seedRichMobileApp(t, "en")
		samplePath := filepath.Join(proj.RootPath, "ipad_preview.go")
		_ = os.WriteFile(samplePath, []byte("package main\n\nfunc ipadAdaptive() {}\n"), 0o644)

		prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
		tt := ui.NewTesterWith(a.view, 820, 1180, ui.TesterOptions{Preferences: prefs, Dark: true})
		rec := startMobileVideo(t, tt, filepath.Join(dir, "04_ipad_portrait_adaptive.mp4"), 820, 1180, 1, true)
		defer rec.close()
		rec.setInsets(24, 0, 20, 0)
		rec.hold(20)

		// 1. Open left drawer on iPad portrait -> close.
		rec.drag(16, 540, 300, 540, 14, 18)
		rec.drag(260, 540, 20, 540, 14, 14)

		// 2. Open Right Panel as Slide-Over Inspector -> inspect -> swipe right to dismiss!
		a.wsCtrl().OpenRightPanelSurface(blk.ID, rpKindFiles, "")
		rec.hold(24)
		rec.drag(420, 540, 780, 540, 16, 16)

		// 3. Open Settings centered split dialog on iPad Portrait.
		a.openSettings()
		rec.hold(24)
		a.settings.Window.InWindowOpen = false
		rec.hold(10)
	})

	// =========================================================================
	// VIDEO 5: iPhone SE (375x667) Smallest Screen + Light Mode Settings & Composer
	// =========================================================================
	t.Run("05_iphone_se_compact", func(t *testing.T) {
		a, _, _, blk, _ := seedRichMobileApp(t, "zh-Hans")
		a.prefs.Interface.Scheme = 1
		prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
		tt := ui.NewTesterWith(a.view, 375, 667, ui.TesterOptions{Preferences: prefs, Dark: false})
		rec := startMobileVideo(t, tt, filepath.Join(dir, "05_iphone_se_compact.mp4"), 375, 667, 2, false)
		defer rec.close()
		rec.setInsets(20, 0, 0, 0)
		rec.hold(22)

		// Raise IME on smallest iPhone SE screen.
		pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
		pv.CompFocus.ComposerFocused = true
		rec.animateIME(260, 8)
		rec.hold(20)
		pv.CompFocus.ComposerFocused = false
		rec.animateIME(0, 8)

		// Open Model & Effort sheet in Light Chinese on iPhone SE.
		pv.PickerUI.ModelPickerOpen = true
		rec.hold(22)
		pv.PickerUI.ModelPickerOpen = false
		rec.hold(8)

		// Open Settings -> Interface in Light Chinese on iPhone SE.
		a.openSettings()
		rec.hold(18)
		rec.tapAccess(a.msg().CatAppearance(), 22)
		rec.drag(188, 520, 188, 220, 12, 18)
		a.settings.Window.InWindowOpen = false
		rec.hold(8)
	})

	// =========================================================================
	// VIDEO 6: iPad Landscape (1180x820) Expanded Dual-Pane Layout
	// =========================================================================
	t.Run("06_ipad_landscape_expanded", func(t *testing.T) {
		a, proj, _, blk, _ := seedRichMobileApp(t, "en")
		samplePath := filepath.Join(proj.RootPath, "ipad_landscape.go")
		_ = os.WriteFile(samplePath, []byte("package main\n\nfunc ipadLandscape() {}\n"), 0o644)

		prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
		tt := ui.NewTesterWith(a.view, 1180, 820, ui.TesterOptions{Preferences: prefs, Dark: true})
		rec := startMobileVideo(t, tt, filepath.Join(dir, "06_ipad_landscape_expanded.mp4"), 1180, 820, 1, true)
		defer rec.close()
		rec.setInsets(24, 0, 20, 0)
		rec.hold(22)

		// Open Right Panel with Files + File tab side by side with persistent sidebar & chat.
		a.wsCtrl().OpenRightPanelSurface(blk.ID, rpKindFiles, "")
		rec.hold(20)
		a.wsCtrl().OpenRightPanelSurface(blk.ID, workspace.RPKindFile, samplePath)
		rec.hold(22)
	})

	// =========================================================================
	// VIDEO 8: Phone Session List Swipe + New Session Cosmos (Dark/Light) + Approval Deck + Voice Pill
	// =========================================================================
	t.Run("08_iphone_newsession_voice_swipe_approvals", func(t *testing.T) {
		a, _, sess, blk, sv := seedRichMobileApp(t, "en")
		tx := a.msg()
		prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
		tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
		rec := startMobileVideo(t, tt, filepath.Join(dir, "08_iphone_newsession_voice_swipe_approvals.mp4"), 393, 852, 2, true)
		defer rec.close()
		rec.setInsets(59, 0, 34, 0)

		// 1. Start on standalone Phone Session List: partial swipe left to inspect Archive + Settle labels, then tap back closed.
		a.wsCtrl().NavA.PhoneOnSessionList = true
		rec.hold(16)
		if rowNode, ok := tt.Access("Mobile Gesture & Sheet Polish"); ok {
			ry := rowNode.Bounds.Y + rowNode.Bounds.H*0.5
			rec.drag(330, ry, 180, ry, 14, 22)
			rec.tapAt(60, ry, 14)
		}

		// 2. Tap New Chat button -> inspect New Session Cosmos in Dark & Light modes!
		rec.tapAccess(tx.SidebarNewChat(), 22)
		a.prefs.Interface.Scheme = 1
		tt.SetDark(false)
		rec.dark = false
		rec.hold(22)
		a.prefs.Interface.Scheme = 2
		tt.SetDark(true)
		rec.dark = true
		rec.hold(14)

		// 3. Switch back to active session & show User-Input Question Deck + Command Approval Deck above docked composer!
		a.wsCtrl().NavA.PhoneOnSessionList = false
		a.chatCtrl().SwitchBlockSession(blk, sess.ID)
		rec.hold(12)
		sv.PendingRequests = []agentproto.PendingRequest{{
			ID:   "req-q1",
			Kind: agentproto.PendingRequestUserInput,
			Questions: []agentproto.PendingQuestion{{
				ID:       "q-mobile",
				Header:   "Mobile Layout",
				Question: "Which mobile composer behavior do you prefer while reading long threads?",
				Options: []agentproto.PendingQuestionOption{
					{Label: "(Recommended) Compact resting capsule", Description: "Auto-collapses toolbar until focused"},
					{Label: "Always expanded card", Description: "Keeps attachment and voice controls visible"},
				},
			}},
		}}
		sv.ContentSeq++
		rec.hold(26)

		sv.PendingRequests = []agentproto.PendingRequest{{
			ID:      "req-cmd1",
			Kind:    agentproto.PendingRequestCommandExecution,
			Command: "./script/test.sh . && ./script/build-creation-bundle.sh --out build/darwin-arm64/Kong.app",
			Cwd:     "/Users/dev/Kong",
		}}
		sv.ContentSeq++
		rec.hold(26)
		sv.PendingRequests = nil
		sv.ContentSeq++
		rec.hold(10)

		// 4. Activate Mobile Voice Dictation live waveform inside composer, then return to Session List to inspect Global Floating Voice Pill!
		okSvc := newReadyFakeMobileVoiceService("Polished mobile layout and gestures")
		okSvc.prepLocale = "en-US"
		a.voice().DictationServiceFactory = func() (mobilevoice.Service, error) {
			return okSvc, nil
		}
		a.voice().StartVoiceDictation(blk.ID)
		rec.hold(24)

		// Navigate back to Session List while voice dictation stays active -> Right-edge Global Floating Voice Pill appears!
		a.wsCtrl().ReturnToPhoneSessionList(nil)
		rec.hold(20)
		rec.tapAccess(tx.MobileVoiceExpandPill(), 24)
		rec.tapAccess(tx.MobileVoiceCollapsePill(), 16)
		a.voice().CancelVoiceDictation(blk.ID)
		rec.hold(10)
	})
}

func seedLongStreamingMobileApp(t *testing.T, lang string) (*app, agentproto.Project, agentproto.Session, *UIBlock, *chat.SessionView, *chat.AgentRenderItem) {
	t.Helper()
	a, _, proj, sess, blk, sv := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.Language = lang
	a.prefs.Interface.Scheme = 2
	a.motion = int(kit.MotionSnappy)
	a.prefs.Interface.Motion = int(kit.MotionSnappy)

	now := time.Now()
	var items []*chat.AgentRenderItem
	for i := 0; i < 8; i++ {
		tid := fmt.Sprintf("hist-t%d", i)
		uText := fmt.Sprintf("Turn %d: Please audit the streaming buffer and scroll anchor behavior in module %d, especially when the viewport resizes under mobile keyboard transitions.", i+1, i+1)
		aText := fmt.Sprintf("Checked module %d.\n\n- Verified `TrackScroll` preserves user offset when `Scrolling()` is active.\n- Confirmed `MaxY` clamping happens after layout settles so rapid token appends do not flicker.\n- Noted composer growth interacts with bottom padding when the keyboard is docked.", i+1)
		if lang == "zh-Hans" {
			uText = fmt.Sprintf("第 %d 轮：请检查模块 %d 的流式缓冲与滚动锚点逻辑，特别是移动端键盘弹起和输入框换行时视图高度变化的处理。", i+1, i+1)
			aText = fmt.Sprintf("已完成模块 %d 检查：\n\n- 确认 `TrackScroll` 在用户手势滑动期间不会强制改写滚动位置。\n- 确认长对话底部跟随与内容增量更新保持同步，无闪烁。\n- 记录了键盘展开时输入区与排队卡片占用的垂直高度。", i+1)
		}
		items = append(items,
			&chat.AgentRenderItem{
				ID: fmt.Sprintf("hist-u%d", i), TurnID: tid, Kind: "user",
				Completed: true, Status: "completed",
				SentAtMs: now.Add(-time.Duration(20-i*2) * time.Minute).UnixMilli(),
				Text:     uText,
			},
			&chat.AgentRenderItem{
				ID: fmt.Sprintf("hist-a%d", i), TurnID: tid, Kind: "assistant",
				Phase: "final_answer", Completed: true, Status: "completed",
				Text: aText,
			},
		)
	}

	// Active streaming turn at the bottom of the long conversation.
	activeUser := "Now design the complete streaming scroll + multiline composer architecture and list every edge case to guard."
	activeThought := "Tracing TrackScroll viewport shrink, composer line-growth, and queued turn layout"
	activeInitial := "Analyzing the streaming conversation input flow across compact viewports:\n\n"
	if lang == "zh-Hans" {
		activeUser = "现在请详细梳理移动端流式输出时的长对话输入体验方案，并逐条列出需要重点处理的边界场景。"
		activeThought = "正在分析长对话流式渲染、键盘弹起高度分配、队列卡片与滚动锚点"
		activeInitial = "正在为你梳理移动端流式输出场景下的长对话输入体验优化方案：\n\n"
	}

	streamAns := &chat.AgentRenderItem{
		ID:        "live-a",
		TurnID:    "live-turn",
		Kind:      "assistant",
		Phase:     "final_answer",
		Completed: false,
		Status:    "in_progress",
		Text:      activeInitial,
	}
	items = append(items,
		&chat.AgentRenderItem{
			ID: "live-u", TurnID: "live-turn", Kind: "user",
			Completed: true, Status: "completed",
			SentAtMs: now.Add(-12 * time.Second).UnixMilli(),
			Text:     activeUser,
		},
		&chat.AgentRenderItem{
			ID: "live-th", TurnID: "live-turn", Kind: "thought",
			Completed: true, Status: "completed",
			ThoughtSummary: activeThought,
			ThoughtText:    "Checking composer height budget above IME, queued turns compact mode, and focus stability.",
		},
		streamAns,
	)

	sv.Items = items
	sv.ActiveTurnID = "live-turn"
	sv.LatestTurnID = "live-turn"
	sv.Status = "running"
	sv.ContentSeq++

	// Mark session running in index too so renderAgentComposer sees running == true.
	for i := range a.chatCtrl().State.Index.Sessions {
		if a.chatCtrl().State.Index.Sessions[i].ID == sess.ID {
			a.chatCtrl().State.Index.Sessions[i].Status = "running"
		}
	}
	a.chatCtrl().ApplyAgentIndex(a.chatCtrl().State.Index)
	sess.Status = "running"

	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.Creating.PinnedBottom = true
	pv.Draft = ""
	return a, proj, sess, blk, sv, streamAns
}

func TestRecordMobileStreamingInputVideos(t *testing.T) {
	dir := os.Getenv("KONG_MOBILE_VIDEO_DIR")
	if dir == "" {
		t.Skip("set KONG_MOBILE_VIDEO_DIR to record streaming input UX videos")
	}

	enChunks := []string{
		"1. **Viewport height budget**: Keep at least half of the above-keyboard area readable for live streaming tokens even while drafting a multi-line reply.\n",
		"2. **Focus stability**: Deleting lines from the composer shrinks `composerH` and clamps `scroll.MaxY`; never mistake that clamp for a user scroll-up gesture that dismisses the keyboard.\n",
		"3. **Queued turns while typing**: On compact screens with the keyboard open, an expanded queue list plus a 6-line draft buries the stream. Collapse queued turns into a crisp bar until tapped.\n",
		"4. **Safe streaming actions**: Separate `Queue` from `Stop` visually so rapid thumbs never interrupt an active generation by mistake.\n",
		"5. **Reading history mid-stream**: Scrolling up unpins auto-follow cleanly and shows a live-streaming jump pill without losing your draft.\n\n",
		"```go\nfunc composerMaxLines(availAboveKB float32) int {\n    if availAboveKB < 220 { return 2 }\n    if availAboveKB < 440 { return 4 }\n    return 6\n}\n```\n",
		"6. **Touch targets**: Every queue action (`Steer`, `Edit`, `Remove`) stays comfortably tappable without crowding the prompt text.\n",
		"7. **Smooth recovery**: Tapping Jump-to-Latest glides back to the active stream while preserving composer state.\n",
	}

	zhChunks := []string{
		"1. **可视区高度分配**：键盘展开且正在输入多行追问时，上方流式对话区仍应保留充足可读空间。\n",
		"2. **删行不误关键盘**：删除输入框内容导致输入框变矮、滚动最大高度回缩时，绝不能误判成用户上滑而收起键盘。\n",
		"3. **排队区自动精简**：键盘展开时将排队消息收起为紧凑摘要条，点击即可展开管理，避免把流式回复完全挤没。\n",
		"4. **发送排队与停止分离**：清晰区分「排队发送」与「停止生成」，避免单手操作误触中断长输出。\n",
		"5. **上滑回看历史不抢焦点**：流式输出期间上滑阅读前文，底部回到底部胶囊带活跃状态提示，点按即可平滑回到最新流式输出。\n",
	}

	// =========================================================================
	// VIDEO 7A: iPhone 16 Pro (393x852) Long Conversation + Live Streaming + Multiline Input + Queue
	// =========================================================================
	t.Run("07a_streaming_long_chat_iphone16pro", func(t *testing.T) {
		a, _, _, blk, sv, streamAns := seedLongStreamingMobileApp(t, "en")
		tx := a.msg()
		prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
		tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
		rec := startMobileVideo(t, tt, filepath.Join(dir, "07a_streaming_long_chat_iphone16pro.mp4"), 393, 852, 2, true)
		defer rec.close()
		rec.setInsets(59, 0, 34, 0)

		chunkIdx := 0
		streamTick := func(frames int) {
			for i := 0; i < frames; i++ {
				if i%10 == 0 && chunkIdx < len(enChunks) {
					streamAns.Text += enChunks[chunkIdx]
					chunkIdx++
					sv.ContentSeq++
				}
				rec.tt.Advance(33 * time.Millisecond)
				rec.captureFrame()
			}
		}

		// Phase 1: Watch streaming in long conversation (pinned at bottom).
		streamTick(24)

		// Phase 2: Tap composer -> IME rises (336pt) while streaming continues.
		pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
		rec.tapAccess(tx.AgentComposerPlaceholder(), 4)
		pv.CompFocus.ComposerFocused = true
		rec.animateIME(336, 10)
		streamTick(12)

		// Phase 3: Type a long 6-line follow-up while tokens keep streaming live!
		draftSteps := []string{
			"Please also verify what happens when I write a longer multi-line follow-up",
			"Please also verify what happens when I write a longer multi-line follow-up\nwhile the response is still streaming tokens below.",
			"Please also verify what happens when I write a longer multi-line follow-up\nwhile the response is still streaming tokens below.\n1) Keep the live output readable above the composer",
			"Please also verify what happens when I write a longer multi-line follow-up\nwhile the response is still streaming tokens below.\n1) Keep the live output readable above the composer\n2) Do not dismiss the keyboard if I delete lines",
			"Please also verify what happens when I write a longer multi-line follow-up\nwhile the response is still streaming tokens below.\n1) Keep the live output readable above the composer\n2) Do not dismiss the keyboard if I delete lines\n3) Make queued turns easy to inspect without hiding chat\n4) Keep Queue and Stop clearly separated for thumbs",
		}
		for _, txt := range draftSteps {
			pv.Draft = txt
			pv.TriggerUI.PendingTextReplace = &chat.AgentPendingReplace{Start: 0, End: len(txt) + 100, Text: txt}
			streamTick(10)
		}
		streamTick(14)

		// Phase 4: Delete 3 lines from the draft -> check if focus/keyboard accidentally drops!
		shorter := "Please also verify what happens when I write a shorter follow-up while streaming."
		pv.Draft = shorter
		pv.TriggerUI.PendingTextReplace = &chat.AgentPendingReplace{Start: 0, End: 1000, Text: shorter}
		streamTick(14)
		t.Logf("[07a] After deleting lines while streaming: composerFocused=%v pinnedBottom=%v composerH=%.1f scrollY=%.1f maxY=%.1f",
			pv.CompFocus.ComposerFocused, pv.Creating.PinnedBottom, pv.ComposerH, pv.Scroll.Y, pv.Scroll.MaxY)

		// Phase 5: Queue 2 multi-line follow-ups while streaming, then type a 3rd multi-line draft!
		sv.Sched.QueuedTurns = []agentproto.QueuedTurn{
			{ID: "q-1", Prompt: "Follow-up #1: After finishing the analysis, add focused regression tests for TrackScroll auto-follow and keyboard focus stability."},
			{ID: "q-2", Prompt: "Follow-up #2: Double-check iPhone SE (375x667) and landscape safe areas in both Dark and Light mode."},
		}
		sv.ContentSeq++
		pv.CompFocus.ComposerFocused = true
		pv.Draft = "Follow-up #3: Also check how the composer behaves\nwhen two queued messages are already waiting\nand I am drafting another multi-line note."
		pv.TriggerUI.PendingTextReplace = &chat.AgentPendingReplace{Start: 0, End: 1000, Text: pv.Draft}
		streamTick(20)
		t.Logf("[07a] With 2 queued turns (collapsed) + 3-line draft + IME: composerH=%.1f viewportH=%.1f focused=%v",
			pv.ComposerH, pv.ScrollAnchor.LastViewportH, pv.CompFocus.ComposerFocused)

		// Phase 5b: Tap compact Queue bar to expand queue list while keeping focus, then tap collapse button back.
		rec.tapAccess(tx.AgentQueueDeckTitle(2), 24)
		t.Logf("[07a] Expanded queue with IME open: composerH=%.1f viewportH=%.1f focused=%v",
			pv.ComposerH, pv.ScrollAnchor.LastViewportH, pv.CompFocus.ComposerFocused)
		if btn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentQueueDeckTitle(2)); ok {
			rec.tapAt(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2, 12)
		}

		// Phase 5c: Tap Expand Editor (⤢) for long-form drafting, hold clearly to inspect, then collapse back (⤡).
		rec.tapAccess(tx.AgentComposerExpandInput(), 28)
		t.Logf("[07a] Expanded multiline editor: composerH=%.1f viewportH=%.1f focused=%v",
			pv.ComposerH, pv.ScrollAnchor.LastViewportH, pv.CompFocus.ComposerFocused)
		rec.tapAccess(tx.AgentComposerCollapseInput(), 12)

		// Phase 6: Scroll UP into earlier turns of the long conversation while streaming + draft active.
		rec.drag(196, 150, 196, 280, 12, 10)
		streamTick(16)
		t.Logf("[07a] Scrolled up mid-stream: pinnedBottom=%v scrollY=%.1f maxY=%.1f composerFocused=%v",
			pv.Creating.PinnedBottom, pv.Scroll.Y, pv.Scroll.MaxY, pv.CompFocus.ComposerFocused)

		// Dismiss IME so user reads history & checks full queue deck + live-streaming Jump-to-Latest pill.
		pv.CompFocus.ComposerFocused = false
		rec.animateIME(34, 10)
		streamTick(18)

		// Tap Jump-to-Latest pill to return to live streaming output!
		rec.tapAccess(tx.AgentJumpToLatest(), 18)
		streamTick(14)
	})

	// =========================================================================
	// VIDEO 7B: iPhone SE (375x667 Light ZH) + iPhone Landscape (852x393 Dark EN)
	// =========================================================================
	t.Run("07b_streaming_long_chat_se_light_zh", func(t *testing.T) {
		a, _, _, blk, sv, streamAns := seedLongStreamingMobileApp(t, "zh-Hans")
		a.prefs.Interface.Scheme = 1
		prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
		tt := ui.NewTesterWith(a.view, 375, 667, ui.TesterOptions{Preferences: prefs, Dark: false})
		rec := startMobileVideo(t, tt, filepath.Join(dir, "07b_streaming_long_chat_se_light_zh.mp4"), 375, 667, 2, false)
		defer rec.close()
		rec.setInsets(20, 0, 0, 0)

		chunkIdx := 0
		streamTick := func(frames int) {
			for i := 0; i < frames; i++ {
				if i%10 == 0 && chunkIdx < len(zhChunks) {
					streamAns.Text += zhChunks[chunkIdx]
					chunkIdx++
					sv.ContentSeq++
				}
				rec.tt.Advance(33 * time.Millisecond)
				rec.captureFrame()
			}
		}

		streamTick(18)
		pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
		pv.CompFocus.ComposerFocused = true
		rec.animateIME(260, 8)
		pv.Draft = "请帮我同时确认小屏手机（iPhone SE）在流式输出时的体验：\n1. 键盘弹起后上方还能清楚看到流式回复\n2. 队列里有多条追问时不会把对话区挤没\n3. 排队按钮和停止按钮不会误触"
		pv.TriggerUI.PendingTextReplace = &chat.AgentPendingReplace{Start: 0, End: 1000, Text: pv.Draft}
		streamTick(22)

		sv.Sched.QueuedTurns = []agentproto.QueuedTurn{
			{ID: "q-zh-1", Prompt: "追问 1：补齐移动端无障碍标签与触摸热区回归测试，确保所有按钮至少 44pt。"},
			{ID: "q-zh-2", Prompt: "追问 2：检查深色与浅色模式下排队摘要条和跳转胶囊的对比度。"},
		}
		sv.ContentSeq++
		streamTick(26)
		t.Logf("[07b-SE] With 2 queued turns + 4-line ZH draft + IME: composerH=%.1f viewportH=%.1f", pv.ComposerH, pv.ScrollAnchor.LastViewportH)

		// Dismiss IME and scroll up to verify jump-to-latest pill during streaming.
		pv.CompFocus.ComposerFocused = false
		rec.animateIME(0, 8)
		rec.drag(188, 260, 188, 480, 12, 12)
		streamTick(18)
	})

	t.Run("07c_streaming_long_chat_landscape", func(t *testing.T) {
		a, _, _, blk, sv, streamAns := seedLongStreamingMobileApp(t, "en")
		prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
		tt := ui.NewTesterWith(a.view, 852, 393, ui.TesterOptions{Preferences: prefs, Dark: true})
		rec := startMobileVideo(t, tt, filepath.Join(dir, "07c_streaming_long_chat_landscape.mp4"), 852, 393, 2, true)
		defer rec.close()
		rec.setInsets(0, 59, 21, 59)

		chunkIdx := 0
		streamTick := func(frames int) {
			for i := 0; i < frames; i++ {
				if i%10 == 0 && chunkIdx < len(enChunks) {
					streamAns.Text += enChunks[chunkIdx]
					chunkIdx++
					sv.ContentSeq++
				}
				rec.tt.Advance(33 * time.Millisecond)
				rec.captureFrame()
			}
		}

		streamTick(16)
		pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
		pv.CompFocus.ComposerFocused = true
		rec.animateIME(175, 8)
		sv.Sched.QueuedTurns = []agentproto.QueuedTurn{
			{ID: "q-land-1", Prompt: "Follow-up #1: Verify short landscape keyboard budget while streaming."},
		}
		pv.Draft = "Drafting a follow-up in landscape mode\nwhile streaming output continues above\nand a queued turn is waiting."
		pv.TriggerUI.PendingTextReplace = &chat.AgentPendingReplace{Start: 0, End: 1000, Text: pv.Draft}
		sv.ContentSeq++
		streamTick(26)
		t.Logf("[07c-Land] With 1 queued turn + 3-line draft + landscape IME: composerH=%.1f viewportH=%.1f", pv.ComposerH, pv.ScrollAnchor.LastViewportH)

		pv.CompFocus.ComposerFocused = false
		rec.animateIME(21, 8)
		streamTick(16)
	})
}
