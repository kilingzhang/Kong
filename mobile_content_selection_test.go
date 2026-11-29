//go:build !ios && !android

package main

import (
	chat "kong/internal/ui/chat"
	"image/png"
	"kong/internal/ui/kit"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestMobileContentTouchSelection(t *testing.T) {
	a, _, proj, _, blk, sv := newMobileAdaptiveTestApp(t, false)
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Summarize the mobile selection flow."},
		{
			ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "Alpha paragraph introduces touch selection on mobile.\n\nBeta paragraph continues with cross-paragraph range expansion.",
		},
	}
	sv.ContentSeq++

	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
	tt.SetScale(3)
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	var p1, p2 ui.Rect
	for _, n := range tt.AccessAll() {
		if strings.Contains(n.Name, "Alpha paragraph") {
			p1 = n.Bounds
		}
		if strings.Contains(n.Name, "Beta paragraph") {
			p2 = n.Bounds
		}
	}
	if p1.W <= 0 || p2.W <= 0 {
		t.Fatalf("expected assistant markdown paragraphs in access tree, p1=%+v p2=%+v", p1, p2)
	}

	// 1. Long-press on the very first word of paragraph 1 (inside the 0..28pt
	// left edge-back zone!) and hold-drag into paragraph 2 without releasing.
	tt.FingerDown(p1.X+8, p1.Y+p1.H/2)
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	tt.FingerMove(p2.X+140, p2.Y+p2.H/2)
	tt.Frame()
	tt.FingerUp(p2.X+140, p2.Y+p2.H/2)
	tt.Frame()
	tt.Frame()

	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	if !pv.MdLayout.HasChatSelection {
		t.Fatal("expected pv.hasChatSelection=true after mobile long-press hold-drag")
	}
	tt.Key(ui.Cmd, ui.KeyC)
	got := tt.Clipboard()
	if !strings.Contains(got, "Alpha") || !strings.Contains(got, "Beta") {
		t.Fatalf("expected cross-paragraph selection in chat timeline, copied %q", got)
	}
	// Cite button should appear and leave clearance below the end handle knob.
	citeBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentCiteSelection())
	if !ok {
		t.Fatalf("expected Cite button after mobile text selection")
	}
	if citeBtn.Bounds.Y < p2.Y+p2.H+10 && citeBtn.Bounds.Y+citeBtn.Bounds.H > p2.Y-10 {
		// Only fail if overlapping the paragraph line/knob directly without vertical clearance.
		if citeBtn.Bounds.Y < p2.Y+p2.H+14 && citeBtn.Bounds.Y > p2.Y {
			t.Fatalf("expected Cite button clearance from bottom handle knob: btn=%+v p2=%+v", citeBtn.Bounds, p2)
		}
	}

	// 2. Open a standalone Markdown file preview on mobile and verify hold-drag selection.
	mdFile := filepath.Join(proj.RootPath, "guide.md")
	if err := os.WriteFile(mdFile, []byte("Guide paragraph one.\n\nGuide paragraph two with details.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(blk.ID, proj.RootPath, kit.FilePreviewTarget{Path: mdFile})
	tt.Frame()
	tt.Frame()

	var m1, m2 ui.Rect
	for _, n := range tt.AccessAll() {
		if strings.Contains(n.Name, "Guide paragraph one") {
			m1 = n.Bounds
		}
		if strings.Contains(n.Name, "Guide paragraph two") {
			m2 = n.Bounds
		}
	}
	if m1.W <= 0 || m2.W <= 0 {
		t.Fatalf("expected markdown preview paragraphs, m1=%+v m2=%+v", m1, m2)
	}
	tt.Advance(time.Second)
	tt.FingerDown(m1.X+8, m1.Y+m1.H/2)
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	tt.FingerMove(m2.X+180, m2.Y+m2.H/2)
	tt.Frame()
	tt.FingerUp(m2.X+180, m2.Y+m2.H/2)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyC)
	if mdGot := tt.Clipboard(); !strings.Contains(mdGot, "Guide") || !strings.Contains(mdGot, "two") {
		t.Fatalf("expected mobile markdown file preview hold-drag selection, got %q", mdGot)
	}

	// 3. Open a read-only code file preview on mobile and verify hold-drag selection.
	goFile := filepath.Join(proj.RootPath, "sample.go")
	if err := os.WriteFile(goFile, []byte("package sample\n\nfunc MobileSelect() string {\n\treturn \"ok\"\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(blk.ID, proj.RootPath, kit.FilePreviewTarget{Path: goFile})
	tt.Frame()
	tt.Frame()

	var edBox ui.Rect
	for _, n := range tt.AccessAll() {
		if n.Role == ui.RoleTextField {
			edBox = n.Bounds
			break
		}
	}
	if edBox.W <= 0 {
		t.Fatalf("expected code preview editor in access tree")
	}
	tt.Advance(time.Second)
	tt.FingerDown(edBox.X+76, edBox.Y+14)
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	tt.FingerMove(edBox.X+180, edBox.Y+54)
	tt.Frame()
	tt.FingerUp(edBox.X+180, edBox.Y+54)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyC)
	if codeGot := tt.Clipboard(); !strings.Contains(codeGot, "package") || !strings.Contains(codeGot, "func") {
		t.Fatalf("expected mobile code file preview hold-drag selection, got %q", codeGot)
	}

	// 4. Open a diff file preview on mobile and verify selectable diff lines.
	a.explorer().OpenFilePreviewFromBlock(blk.ID, proj.RootPath, kit.FilePreviewTarget{
		Path:       goFile,
		Diff:       "@@ -1,2 +1,2 @@\n-oldMobileLine()\n+newMobileLine()\n contextLine()\n",
		PreferDiff: true,
	})
	tt.Frame()
	tt.Frame()

	var d1, d2 ui.Rect
	for _, n := range tt.AccessAll() {
		if strings.Contains(n.Name, "oldMobileLine") {
			d1 = n.Bounds
		}
		if strings.Contains(n.Name, "newMobileLine") {
			d2 = n.Bounds
		}
	}
	if d1.W <= 0 || d2.W <= 0 {
		t.Fatalf("expected diff preview rows in access tree, d1=%+v d2=%+v", d1, d2)
	}
	tt.Advance(time.Second)
	tt.FingerDown(d1.X+30, d1.Y+d1.H/2)
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	tt.FingerMove(d2.X+110, d2.Y+d2.H/2)
	tt.Frame()
	tt.FingerUp(d2.X+110, d2.Y+d2.H/2)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyC)
	if diffGot := tt.Clipboard(); !strings.Contains(diffGot, "oldMobileLine") || !strings.Contains(diffGot, "newMobileLine") {
		t.Fatalf("expected mobile diff preview hold-drag selection, got %q", diffGot)
	}
}

func saveDemoPNG(t *testing.T, rec *mobileVideoRecorder, path string) {
	t.Helper()
	rec.tt.Frame()
	img := rec.tt.Image()
	rec.overlayHardwareChrome(img)
	out := img.SubImage(img.Bounds())
	// Copy overlaid frameBuf into a clean RGBA image so Dynamic Island, Home Indicator,
	// and touch indicator (when active) appear in the PNG too.
	outImg := *img
	outImg.Pix = append([]byte(nil), rec.frameBuf...)
	outImg.Stride = rec.w * 4
	out = &outImg
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, out); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRecordMobileContentSelectionDemo(t *testing.T) {
	dir := os.Getenv("KONG_MOBILE_SELECTION_DEMO_DIR")
	if dir == "" {
		t.Skip("set KONG_MOBILE_SELECTION_DEMO_DIR to record mobile content selection walkthrough video and screenshots")
	}

	a, _, proj, _, blk, sv := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.Language = "zh-Hans"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "帮我检查移动端内容区的滑动选区体验。"},
		{
			ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "现在移动端内容区已经支持完整的触控选区交互：\n\n" +
				"第一段：从每行最左侧首字长按即可选中，长按震动后不松手直接滑动即可跨段落连续扩选。\n\n" +
				"第二段：松手后首尾蓝色手柄自动贴合高亮边界，拖动任意一端都可以自由调整选区范围并支持手柄交叉。\n\n" +
				"```go\nfunc selectRange(anchor, caret int) (int, int) {\n\tif anchor > caret {\n\t\treturn caret, anchor\n\t}\n\treturn anchor, caret\n}\n```\n\n" +
				"第三段：拖到屏幕上下边缘时会自动平滑滚动，同时“引用”按钮自动避让底部手柄。\n\n" +
				"第四段：用于验证边缘自动滚动的长文本段落，继续向下拖动底部蓝色手柄可以看到列表跟随滚动并扩展选区。\n\n" +
				"第五段：底部的补充说明文字，用于确认长内容跨屏滑动选择同样顺畅。",
		},
	}
	sv.ContentSeq++

	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
	rec := startMobileVideo(t, tt, filepath.Join(dir, "mobile_selection_demo.mp4"), 393, 852, 2, true)
	defer rec.close()
	rec.setInsets(59, 0, 34, 0)
	rec.hold(12)

	findText := func(sub string) ui.Rect {
		for _, n := range tt.AccessAll() {
			if strings.Contains(n.Name, sub) && n.Bounds.W > 0 {
				return n.Bounds
			}
		}
		return ui.Rect{}
	}

	holdAndDrag := func(x0, y0, x1, y1 float32, dragSteps int, midShot string) {
		rec.touchOn = true
		rec.touchX, rec.touchY = x0, y0
		tt.FingerDown(x0, y0)
		// Hold 550ms (~17 frames at 30fps) so viewer sees the long-press trigger.
		for range 17 {
			tt.Advance(33 * time.Millisecond)
			rec.captureFrame()
		}
		for i := 1; i <= dragSteps; i++ {
			f := float32(i) / float32(dragSteps)
			x := x0 + (x1-x0)*f
			y := y0 + (y1-y0)*f
			rec.touchX, rec.touchY = x, y
			tt.Advance(33 * time.Millisecond)
			tt.FingerMove(x, y)
			rec.captureFrame()
			if midShot != "" && i == dragSteps {
				saveDemoPNG(t, rec, midShot)
			}
		}
		tt.Advance(33 * time.Millisecond)
		tt.FingerUp(x1, y1)
		rec.touchOn = false
		rec.hold(16)
	}

	dragHandleSmooth := func(x0, y0, x1, y1 float32, steps int) {
		rec.touchOn = true
		rec.touchX, rec.touchY = x0, y0
		tt.FingerDown(x0, y0)
		rec.captureFrame()
		for i := 1; i <= steps; i++ {
			f := float32(i) / float32(steps)
			x := x0 + (x1-x0)*f
			y := y0 + (y1-y0)*f
			rec.touchX, rec.touchY = x, y
			tt.Advance(33 * time.Millisecond)
			tt.FingerMove(x, y)
			rec.captureFrame()
		}
		tt.Advance(33 * time.Millisecond)
		tt.FingerUp(x1, y1)
		rec.touchOn = false
		rec.hold(18)
	}

	// 1. Chat timeline: long-press at left-edge first character of paragraph 1 and hold-drag to paragraph 2.
	p1 := findText("第一段")
	p2 := findText("第二段")
	p3 := findText("第三段")
	if p1.W <= 0 || p2.W <= 0 {
		t.Fatalf("missing chat paragraphs: p1=%+v p2=%+v", p1, p2)
	}
	holdAndDrag(p1.X+10, p1.Y+10, p2.X+220, p2.Y+12, 22, "")
	saveDemoPNG(t, rec, filepath.Join(dir, "01_chat_cross_para_handles.png"))

	// Grab the bottom handle right at the end of selection and drag down into paragraph 3!
	if p3.W > 0 {
		dragHandleSmooth(p2.X+220, p2.Y+24, p3.X+200, p3.Y+24, 24)
		saveDemoPNG(t, rec, filepath.Join(dir, "02_chat_handle_drag_extended.png"))
	}

	// 2. Standalone Markdown file preview.
	mdFile := filepath.Join(proj.RootPath, "mobile_guide.md")
	if err := os.WriteFile(mdFile, []byte("# 移动端选区指南\n\n第一段：独立 Markdown 预览现在可以直接长按首字并滑动跨段落选中。\n\n第二段：支持首尾蓝色手柄微调与一键复制，不再被右键菜单拦截。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(blk.ID, proj.RootPath, kit.FilePreviewTarget{Path: mdFile})
	rec.hold(12)
	m1 := findText("独立 Markdown")
	m2 := findText("支持首尾蓝色手柄")
	if m1.W > 0 && m2.W > 0 {
		holdAndDrag(m1.X+10, m1.Y+10, m2.X+220, m2.Y+12, 20, "")
		saveDemoPNG(t, rec, filepath.Join(dir, "03_markdown_preview_selection.png"))
	}

	// 3. Read-only Code file preview.
	goFile := filepath.Join(proj.RootPath, "selection.go")
	if err := os.WriteFile(goFile, []byte("package touch\n\n// HandleDrag extends a selection range cleanly.\nfunc HandleDrag(start, end int) (int, int) {\n\tif start > end {\n\t\treturn end, start\n\t}\n\treturn start, end\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(blk.ID, proj.RootPath, kit.FilePreviewTarget{Path: goFile})
	rec.hold(12)
	var edBox ui.Rect
	for _, n := range tt.AccessAll() {
		if n.Role == ui.RoleTextField {
			edBox = n.Bounds
			break
		}
	}
	if edBox.W > 0 {
		holdAndDrag(edBox.X+76, edBox.Y+14, edBox.X+220, edBox.Y+90, 20, "")
		saveDemoPNG(t, rec, filepath.Join(dir, "04_code_preview_selection.png"))
	}

	// 4. Diff file preview.
	a.explorer().OpenFilePreviewFromBlock(blk.ID, proj.RootPath, kit.FilePreviewTarget{
		Path:       goFile,
		Diff:       "@@ -1,4 +1,5 @@\n package touch\n-func OldSelect(x int) int {\n-    return x\n+func NewTouchSelect(start, end int) (int, int) {\n+    return start, end\n }\n",
		PreferDiff: true,
	})
	rec.hold(12)
	d1 := findText("OldSelect")
	d2 := findText("NewTouchSelect")
	if d1.W > 0 && d2.W > 0 {
		holdAndDrag(d1.X+24, d1.Y+d1.H/2, d2.X+190, d2.Y+d2.H/2, 18, "")
		saveDemoPNG(t, rec, filepath.Join(dir, "05_diff_preview_selection.png"))
	}
}
