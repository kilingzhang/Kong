//go:build !ios && !android

package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/ui/workspace"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/ui/chat/gitpanel"
	"kong/internal/ui/kit"
)

func seed16ProLongContentApp(t *testing.T) (*app, agentproto.Project, agentproto.Session, *UIBlock, *chat.SessionView) {
	t.Helper()
	a, svc, proj, sess, blk, sv := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 2
	a.motion = int(kit.MotionSnappy)
	a.prefs.Interface.Motion = int(kit.MotionSnappy)

	// Seed 28 sessions so the sidebar drawer is a genuinely long scrollable list.
	for i := 1; i <= 28; i++ {
		title := fmt.Sprintf("Session #%02d — Long List & Scroll Audit", i)
		if _, snap, err := svc.CreateSession(proj.ID, title, "", ""); err == nil {
			a.chatCtrl().ApplyAgentIndex(snap)
		}
	}
	a.chatCtrl().SwitchBlockSession(blk, sess.ID)

	// Seed 45 files in proj.RootPath so Explorer is a genuinely long scrollable tree.
	for i := 1; i <= 45; i++ {
		fname := fmt.Sprintf("module_%02d_scroll_controller.go", i)
		var b strings.Builder
		fmt.Fprintf(&b, "package scrollmod\n\n// File %02d with wide lines and 140 lines of code for iPhone 16 Pro scroll testing.\n\n", i)
		for line := 1; line <= 140; line++ {
			fmt.Fprintf(&b, "func HandleScrollFrame_%02d_%03d(viewportWidth, viewportHeight, scrollOffsetY, maxScrollY float32) float32 { return scrollOffsetY + %d.0 }\n", i, line, line)
		}
		if err := os.WriteFile(filepath.Join(proj.RootPath, fname), []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Seed a 16-turn long conversation with wide code blocks, wide tables, and command outputs.
	now := time.Now()
	var items []*chat.AgentRenderItem
	for i := 0; i < 16; i++ {
		tid := fmt.Sprintf("long-t%d", i)
		uText := fmt.Sprintf("Turn %02d: Inspect portrait 393×852 scroll physics, diagonal thumb drag tolerance, wide code horizontal pan, and bottom safe-area inset behavior.", i+1)
		aText := fmt.Sprintf("Completed pass %02d on iPhone 16 Pro (`393×852`, `SafeTop=59`, `SafeBottom=34`).\n\n", i+1)
		if i%3 == 0 {
			aText += "```go\nfunc auditPortraitScrollAndHorizontalPanInteraction(viewportW, viewportH, safeTop, safeBottom, touchStartX, touchDeltaX, touchDeltaY float32) bool {\n    return touchStartX <= 36 && touchDeltaX > 1.5*touchDeltaY && viewportW < 600\n}\n```\n"
		} else if i%3 == 1 {
			aText += "| Surface | Height | SafeBottom | Horizontal Scroll | Edge Gesture | Status |\n| --- | --- | --- | --- | --- | --- |\n| Chat Timeline | 2400pt | 34pt | Code + Tables | Left-edge Drawer | Checking |\n| Sidebar Drawer | 1900pt | 34pt | None | Swipe Left Close | Checking |\n| File Preview | 3200pt | 34pt | Wide Code Pan | Left-edge Pop | Checking |\n"
		} else {
			aText += "- Verified vertical scroll momentum and deceleration curve.\n- Checked nested disclosure cards and touch targets.\n- Confirmed bottom padding keeps final lines clear of the Home Indicator."
		}
		items = append(items,
			&chat.AgentRenderItem{
				ID: fmt.Sprintf("long-u%d", i), TurnID: tid, Kind: "user",
				Completed: true, Status: "completed",
				SentAtMs: now.Add(-time.Duration(35-i*2) * time.Minute).UnixMilli(),
				Text:     uText,
			},
			&chat.AgentRenderItem{
				ID: fmt.Sprintf("long-a%d", i), TurnID: tid, Kind: "assistant",
				Phase: "final_answer", Completed: true, Status: "completed",
				Text: aText,
			},
		)
	}
	sv.Items = items
	sv.LatestTurnID = "long-t15"
	sv.ContentSeq++
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.Creating.PinnedBottom = true
	return a, proj, sess, blk, sv
}

func TestRecord16ProScrollAndDragVideos(t *testing.T) {
	dir := os.Getenv("KONG_16PRO_SCROLL_VIDEO_DIR")
	if dir == "" {
		t.Skip("set KONG_16PRO_SCROLL_VIDEO_DIR to record iPhone 16 Pro scroll/swipe/drag videos")
	}

	// =========================================================================
	// VIDEO 1: Long Chat Scroll + Wide Code/Table Horizontal Pan + 28-Session Sidebar Scroll
	// =========================================================================
	t.Run("01_16pro_long_chat_sidebar_scroll", func(t *testing.T) {
		a, _, sess, blk, _ := seed16ProLongContentApp(t)
		prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
		tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
		rec := startMobileVideo(t, tt, filepath.Join(dir, "01_16pro_long_chat_sidebar_scroll.mp4"), 393, 852, 2, true)
		defer rec.close()
		rec.setInsets(59, 0, 34, 0)
		rec.hold(14)

		pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
		t.Logf("[01] Initial long chat: scrollY=%.1f maxY=%.1f", pv.Scroll.Y, pv.Scroll.MaxY)

		// 1. Multi-swipe fast scroll UP through the 16-turn long chat.
		rec.drag(196, 260, 196, 650, 10, 8)
		rec.drag(196, 240, 196, 660, 10, 8)
		rec.drag(196, 240, 196, 660, 10, 12)
		t.Logf("[01] After 3 swipes UP: scrollY=%.1f maxY=%.1f pinned=%v", pv.Scroll.Y, pv.Scroll.MaxY, pv.Creating.PinnedBottom)

		// 2. Horizontal drag right in the MIDDLE of chat content (x=140 -> x=320, e.g. panning a wide table/code block):
		//    MUST NOT accidentally pop back to Session List!
		rec.drag(140, 420, 320, 422, 12, 12)
		t.Logf("[01] After mid-screen horizontal drag right (x=140->320): onSessionList=%v", a.wsCtrl().NavA.PhoneOnSessionList)

		// 3. Left-edge swipe right (x=14 -> x=310): MUST pop back to standalone Session List smoothly 1:1.
		rec.drag(14, 420, 310, 422, 14, 14)
		t.Logf("[01] After left-edge swipe right (x=14->310): onSessionList=%v", a.wsCtrl().NavA.PhoneOnSessionList)

		// 4. Inside 28-session standalone list: scroll down with a realistic slightly diagonal right-hand thumb swipe!
		rec.drag(190, 620, 156, 280, 12, 8)
		rec.drag(190, 620, 160, 240, 12, 8)
		rec.drag(190, 620, 162, 220, 12, 14)
		t.Logf("[01] After 3 diagonal vertical swipes in 28-session list: onSessionList=%v listScrollY=%.1f maxY=%.1f",
			a.wsCtrl().NavA.PhoneOnSessionList, a.chatCtrl().State.SidebarShelves.SidebarListScroll.Y, a.chatCtrl().State.SidebarShelves.SidebarListScroll.MaxY)

		// 4b. Tap "Kong" brand header to smoothly scroll 28-session list back to top!
		rec.tapAccess("Kong", 18)
		t.Logf("[01] After tapping Kong brand header to scroll-to-top: listScrollY=%.1f", a.chatCtrl().State.SidebarShelves.SidebarListScroll.Y)

		// 5. Tap session card at top of list to push back into Thread cleanly.
		if a.wsCtrl().NavA.PhoneOnSessionList {
			if _, ok := tt.Access("Session #28 — Long List & Scroll Audit"); ok {
				rec.tapAccess("Session #28 — Long List & Scroll Audit", 18)
			} else {
				rec.tapAccess("Adaptive Layout Thread", 18)
			}
		}
		t.Logf("[01] After tapping session card to return to Thread: onSessionList=%v", a.wsCtrl().NavA.PhoneOnSessionList)
		if blk.SessionID != sess.ID {
			a.chatCtrl().SwitchBlockSession(blk, sess.ID)
			rec.hold(8)
		}

		// 6. Tap Jump-to-Latest to glide back to bottom of long chat.
		rec.tapAccess(a.msg().AgentJumpToLatest(), 18)
	})

	// =========================================================================
	// VIDEO 2: Long Bottom Sheets (Quick Palette 30+ items, Model Picker 20+ models, Thread Details)
	// =========================================================================
	t.Run("02_16pro_long_sheets_scroll_drag", func(t *testing.T) {
		a, _, _, blk, _ := seed16ProLongContentApp(t)
		tx := a.msg()
		prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
		tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
		rec := startMobileVideo(t, tt, filepath.Join(dir, "02_16pro_long_sheets_scroll_drag.mp4"), 393, 852, 2, true)
		defer rec.close()
		rec.setInsets(59, 0, 34, 0)
		rec.hold(10)

		// 1. Quick Palette (30+ sessions & commands): scroll DOWN, then scroll BACK UP mid-list!
		a.sidebarUI().OpenQuickPalette(false)
		rec.hold(14)
		// Scroll down the palette list (drag finger up: y=660 -> y=340).
		rec.drag(196, 660, 196, 340, 12, 8)
		rec.drag(196, 660, 196, 340, 12, 10)
		t.Logf("[02] Quick Palette after scrolling down 2x: open=%v", a.chatCtrl().State.PaletteNav.PaletteOpen)
		// Scroll BACK UP mid-list (drag finger down: y=440 -> y=680) -> MUST scroll list up, NOT dismiss sheet!
		rec.drag(196, 440, 196, 680, 12, 12)
		t.Logf("[02] Quick Palette after scrolling BACK UP mid-list: open=%v", a.chatCtrl().State.PaletteNav.PaletteOpen)
		// Now drag down from top grabber/header to dismiss sheet cleanly.
		if a.chatCtrl().State.PaletteNav.PaletteOpen {
			if pal, ok := tt.Access(tx.PaletteTitle()); ok {
				rec.drag(196, pal.Bounds.Y+16, 196, pal.Bounds.Y+200, 12, 12)
			} else {
				a.sidebarUI().CloseQuickPalette()
				rec.hold(8)
			}
		}
		t.Logf("[02] Quick Palette after grabber dismiss: open=%v", a.chatCtrl().State.PaletteNav.PaletteOpen)

		// 2. Model & Effort Sheet: seed 16 models so it overflows well on 393x852!
		a.chatCtrl().State.ProviderStat.Daemon.Models = nil
		for i := 1; i <= 16; i++ {
			a.chatCtrl().State.ProviderStat.Daemon.Models = append(a.chatCtrl().State.ProviderStat.Daemon.Models, agentproto.ModelOption{
				ID:               fmt.Sprintf("gpt-5.%d-codex", i),
				Model:            fmt.Sprintf("gpt-5.%d-codex", i),
				DisplayName:      fmt.Sprintf("GPT-5.%d Codex", i),
				SupportedEfforts: []string{"low", "medium", "high"},
			})
		}
		pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
		pv.PickerUI.ModelPickerOpen = true
		rec.hold(14)
		// Scroll down through models inside the scrollable model list (y=720 -> y=490),
		// then scroll BACK UP inside the model list (y=540 -> y=760) — must stay open!
		rec.drag(196, 720, 196, 490, 12, 10)
		rec.drag(196, 720, 196, 490, 12, 10)
		t.Logf("[02] Model Picker after scrolling down 2x: open=%v", pv.PickerUI.ModelPickerOpen)
		rec.drag(196, 540, 196, 760, 12, 12)
		t.Logf("[02] Model Picker after scrolling BACK UP mid-list: open=%v", pv.PickerUI.ModelPickerOpen)
		// Dismiss via top grabber.
		if pv.PickerUI.ModelPickerOpen {
			if grab, ok := tt.AccessByRole(ui.RoleButton, tx.AgentModelPickerLabel()); ok {
				rec.drag(196, grab.Bounds.Y+10, 196, grab.Bounds.Y+210, 12, 12)
			} else {
				pv.PickerUI.ModelPickerOpen = false
				rec.hold(8)
			}
		}
		t.Logf("[02] Model Picker after grabber dismiss: open=%v", pv.PickerUI.ModelPickerOpen)

		// 3. Thread Details sheet scroll down & back up + dismiss.
		a.threadDetails().OpenWorkspacePopover(nil, blk.ID, "")
		rec.hold(14)
		rec.drag(196, 660, 196, 360, 12, 10)
		rec.drag(196, 440, 196, 660, 12, 10)
		td := a.paneTD(blk.ID, true)
		t.Logf("[02] Thread Details after scroll down + back up: open=%v", td.wsGitA.WorkspacePopoverOpen)
		if td.wsGitA.WorkspacePopoverOpen {
			if grab, ok := tt.AccessByRole(ui.RoleButton, tx.NavWorkspace()); ok {
				rec.drag(196, grab.Bounds.Y+10, 196, grab.Bounds.Y+210, 12, 12)
			} else {
				td.wsGitA.WorkspacePopoverOpen = false
				rec.hold(8)
			}
		}
	})

	// =========================================================================
	// VIDEO 3: Long Explorer (45 files) + Long Wide File Preview (140 lines) + Right Panel Tabs/Diff + Long Settings
	// =========================================================================
	t.Run("03_16pro_long_panes_files_diff_settings", func(t *testing.T) {
		a, proj, _, blk, _ := seed16ProLongContentApp(t)
		tx := a.msg()
		prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
		tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
		rec := startMobileVideo(t, tt, filepath.Join(dir, "03_16pro_long_panes_files_diff_settings.mp4"), 393, 852, 2, true)
		defer rec.close()
		rec.setInsets(59, 0, 34, 0)
		rec.hold(10)

		wl := a.wsCtrl().EnsureLayout()
		win := wl.ActiveWindow()

		// 1. Explorer with 45 files -> scroll all the way to bottom (check Home Indicator clearance!) -> edge swipe pop.
		a.explorer().OpenExplorerInWorkspace(blk.ID, proj.RootPath)
		rec.hold(14)
		for range 4 {
			rec.drag(196, 680, 196, 220, 10, 6)
		}
		rec.hold(14)
		// Edge swipe right pops Explorer back to Chat.
		rec.drag(18, 420, 300, 422, 12, 12)
		t.Logf("[03] Explorer popped back to primary: focused=%s primary=%s", win.FocusedBlockID, blk.ID)

		// 2. Right Panel with 6 tabs + wide 140-line File Preview:
		//    Test horizontal tab strip swipe right + wide code horizontal pan right (MUST NOT accidentally pop Right Panel!).
		for i := 1; i <= 6; i++ {
			fpath := filepath.Join(proj.RootPath, fmt.Sprintf("module_%02d_scroll_controller.go", i))
			a.wsCtrl().OpenRightPanelSurface(blk.ID, workspace.RPKindFile, fpath)
		}
		rec.hold(14)
		rpID := win.FocusedBlockID
		// Swipe right on the Right Panel tab strip (y=102, x=100 -> x=300) to scroll tabs back left!
		rec.drag(100, 102, 300, 102, 12, 10)
		t.Logf("[03] After swiping right on Right Panel tab strip: stillFocusedRP=%v", win.FocusedBlockID == rpID)

		// Scroll down vertically in the 140-line code file, then pan horizontally left & right inside wide code!
		if win.FocusedBlockID == rpID {
			rec.drag(196, 660, 196, 240, 10, 8)
			rec.drag(310, 420, 100, 422, 10, 8)  // pan right into wide line
			rec.drag(120, 420, 310, 422, 12, 12) // pan back left toward col 0 -> MUST NOT pop Right Panel!
			t.Logf("[03] After panning wide code back left (x=120->310): stillFocusedRP=%v", win.FocusedBlockID == rpID)
		}

		// Open Git Changes tab in Right Panel with 16 changed files + wide diff!
		if rp := a.wsCtrl().RightPanels[rpID]; rp != nil {
			a.wsCtrl().OpenRightPanelSurface(blk.ID, rpKindDiff, "")
			rec.hold(8)
			diffSubID := ""
			for _, tab := range rp.Surfaces {
				if tab.Kind == rpKindDiff && tab.SubBlockID != "" {
					diffSubID = tab.SubBlockID
				}
			}
			if diffSubID != "" {
				gp := a.gitPanel().EnsurePane(diffSubID)
				var files []kongrpc.FSGitFileChange
				for i := 1; i <= 16; i++ {
					files = append(files, kongrpc.FSGitFileChange{
						Path:      fmt.Sprintf("internal/scroll/module_%02d_controller.go", i),
						Status:    "M",
						Additions: 14 + i,
						Deletions: 3,
					})
				}
				gp.Summary = kongrpc.FSGitSummaryOutput{IsRepo: true, Branch: "main", Files: files}
				gp.SelectedPath = files[0].Path
				gp.HasLoaded = true
				gp.SummaryLoading = false
				var diffB strings.Builder
				diffB.WriteString("diff --git a/internal/scroll/module_01_controller.go b/internal/scroll/module_01_controller.go\n--- a/internal/scroll/module_01_controller.go\n+++ b/internal/scroll/module_01_controller.go\n@@ -1,4 +1,24 @@\n")
				for l := 1; l <= 24; l++ {
					fmt.Fprintf(&diffB, "+func HandleLongDiffLine_%02d(viewportW, viewportH, safeBottom, scrollY float32) float32 { return scrollY + %d }\n", l, l)
				}
				gp.FileDiffs[files[0].Path] = &gitpanel.FileDiffCache{
					Data: kit.ParsePatchPreview(diffB.String()),
				}
			}
			rec.hold(14)
			// Scroll file list & diff vertically, and pan wide diff horizontally left & right (MUST NOT pop Right Panel!).
			rec.drag(196, 260, 196, 150, 10, 8)
			rec.drag(320, 560, 90, 562, 10, 8)  // pan wide diff right
			rec.drag(110, 560, 320, 562, 10, 8) // pan wide diff back left -> MUST NOT pop!
			rec.drag(196, 680, 196, 380, 10, 10)
			t.Logf("[03] After panning wide diff horizontally (x=110->320): stillFocusedRP=%v", win.FocusedBlockID == rpID)
		}
		// Left-edge swipe (x=16 -> x=300) pops Right Panel cleanly back to Chat!
		if win.FocusedBlockID != blk.ID {
			rec.drag(16, 420, 300, 422, 12, 12)
		}
		t.Logf("[03] After left-edge swipe pop from Right Panel: backAtPrimary=%v", win.FocusedBlockID == blk.ID)

		// 3. Long Settings Categories & Interface Detail scroll to very bottom (check Home Indicator clearance!).
		a.openSettings()
		rec.hold(12)
		rec.drag(196, 680, 196, 260, 10, 12) // scroll category list to bottom
		rec.drag(196, 280, 196, 680, 10, 8)  // scroll back up
		rec.tapAccess(tx.CatAppearance(), 14)
		for range 3 {
			rec.drag(196, 680, 196, 240, 10, 8)
		}
		rec.hold(14)
		// Tap Appearance header title to smoothly scroll back to top!
		rec.tapAccess(tx.CatAppearance(), 18)
		t.Logf("[03] Settings after tap-title scroll-to-top: detailScrollY=%.1f", a.settings.Nav.DetailScroll.Y)
		// Left-edge swipe back to categories.
		rec.drag(14, 420, 300, 422, 12, 12)
		t.Logf("[03] Settings after edge swipe back: showCategories=%v open=%v", a.settings.Nav.ShowCategories, a.settings.Window.InWindowOpen)
	})
}
