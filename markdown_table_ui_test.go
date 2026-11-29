package main

import (
	chat "kong/internal/ui/chat"
	"os"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestMarkdownTableDisplayMobileAndDesktop(t *testing.T) {
	sampleMD := `二、真实跨机实测结果（本机 Mac → ` + "`dev-remote`" + ` 纯 Iroh P2P）

| 验证项 | 实测结果 | 状态 |
| --- | --- | --- |
| 进程内 ` + "`Security.framework`" + ` 对端验签（零 ` + "`ps`" + `/` + "`codesign`" + ` 子进程） | 校验真实运行中的签名 ` + "`Kong.app`" + ` (PID ` + "`16871`" + `) 返回 ` + "`ok=true`" + ` (12.97ms)；校验未签名测试进程 (PID ` + "`21080`" + `) 返回 ` + "`ok=false`" + ` | PASS |
| 进程内 ` + "`Security.framework`" + ` 自身验签 | ` + "`dev-remote`" + ` 的 ` + "`remotehost.status`" + ` 返回 ` + "`available=true`" + ` | PASS |
| 跨机剪贴板同步 | UTF-8 中文文本与代码片段往返一致，延迟 ` + "`18ms`" + ` | PASS |
`

	// 1. Mobile portrait (iPhone 16 Pro: 393x852, @3x) Dark & Light.
	a, _, _, _, blk, sv := newMobileAdaptiveTestApp(t, false)
	sv.Items = []*chat.AgentRenderItem{
		{
			ID:        "tbl-1",
			TurnID:    "t-tbl",
			Kind:      "assistant",
			Phase:     "final_answer",
			Completed: true,
			Status:    "completed",
			Text:      sampleMD,
		},
	}
	sv.ContentSeq++
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.Creating.PinnedBottom = false
	pv.Scroll.Y = 0

	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	ttMobile := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: coarsePrefs, Dark: true})
	ttMobile.SetScale(3)
	ttMobile.SetInsets(59, 0, 34, 0)
	ttMobile.Frame()
	ttMobile.Frame()

	if pv.MdLayout.MdOptsDark == nil || pv.MdLayout.MdOptsDark.Theme == nil {
		t.Fatal("expected dark markdown options to be initialized")
	}
	th := pv.MdLayout.MdOptsDark.Theme
	if th.TableMaxColumn < 12 || th.TableMaxColumn > 16 {
		t.Fatalf("expected compact mobile TableMaxColumn in [12, 16], got %v", th.TableMaxColumn)
	}
	if th.TableCellPadding[0] < 0.55 || th.TableCellPadding[1] < 0.40 {
		t.Fatalf("expected breathable compact TableCellPadding, got %+v", th.TableCellPadding)
	}
	if th.TableHeader.A <= 0 || th.TableStripe.A <= 0 || th.TableBorder.A <= 0 {
		t.Fatalf("expected non-zero TableHeader/TableStripe/TableBorder, got header=%+v stripe=%+v border=%+v", th.TableHeader, th.TableStripe, th.TableBorder)
	}

	// Verify rendered table header cells have readable column width instead of squished ~85pt strips.
	col0, ok0 := ttMobile.AccessByRole(ui.RoleColumnHeader, "验证项")
	col1, ok1 := ttMobile.AccessByRole(ui.RoleColumnHeader, "实测结果")
	col2, ok2 := ttMobile.AccessByRole(ui.RoleColumnHeader, "状态")
	if !ok0 || !ok1 || !ok2 {
		t.Fatalf("expected all 3 table column headers, found: col0=%v col1=%v col2=%v", ok0, ok1, ok2)
	}
	col0W := col0.Bounds.W
	col1W := max(col1.Bounds.W, col2.Bounds.X-col1.Bounds.X)
	if col0W < 180 || col1W < 180 {
		t.Fatalf("expected readable mobile table columns (>=180pt), got col0=%v col1=%v (unclippedW=%.2f) col2=%v", col0.Bounds, col1.Bounds, col1W, col2.Bounds)
	}
	totalTableW := max(col0.Bounds.W+col1.Bounds.W+col2.Bounds.W, col2.Bounds.X-col0.Bounds.X)
	if totalTableW < 340 {
		t.Fatalf("expected mobile table to fill viewport width (>=340pt), got total=%v", totalTableW)
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		saveMobileRenderPNG(t, dir, "table_mobile_dark", ttMobile)
		a.prefs.Interface.Scheme = 1
		ttMobile.SetDark(false)
		ttMobile.Frame()
		ttMobile.Frame()
		saveMobileRenderPNG(t, dir, "table_mobile_light", ttMobile)
	}

	// 2. Desktop (1080x760) Dark.
	aDesk, _, _, _, blkDesk, svDesk := newMobileAdaptiveTestApp(t, true)
	svDesk.Items = []*chat.AgentRenderItem{
		{
			ID:        "tbl-desk-1",
			TurnID:    "t-tbl",
			Kind:      "assistant",
			Phase:     "final_answer",
			Completed: true,
			Status:    "completed",
			Text:      sampleMD,
		},
	}
	svDesk.ContentSeq++
	pvDesk := aDesk.chatCtrl().State.EnsurePaneView(blkDesk.ID)
	pvDesk.Creating.PinnedBottom = false
	pvDesk.Scroll.Y = 0

	ttDesk := ui.NewTesterWith(aDesk.view, 1080, 760, ui.TesterOptions{Dark: true})
	ttDesk.SetScale(2)
	ttDesk.Frame()
	ttDesk.Frame()

	if pvDesk.MdLayout.MdOptsDark == nil || pvDesk.MdLayout.MdOptsDark.Theme == nil {
		t.Fatal("expected desktop dark markdown options")
	}
	if pvDesk.MdLayout.MdOptsDark.Theme.TableCellPadding[0] < 0.65 {
		t.Fatalf("expected desktop horizontal TableCellPadding >= 0.65, got %+v", pvDesk.MdLayout.MdOptsDark.Theme.TableCellPadding)
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		saveMobileRenderPNG(t, dir, "table_desktop_dark", ttDesk)
	}
}
