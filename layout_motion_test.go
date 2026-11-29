package main

import (
	"fmt"
	"kong/internal/agentproto"
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func TestFloatingLayerDragTracksPointer(t *testing.T) {
	for _, layout := range []int{0, 1, 2} {
		for _, collapsed := range []bool{false, true} {
			for _, width := range []int{900, 1440} {
				t.Run(fmt.Sprintf("layout=%d/collapsed=%t/width=%d", layout, collapsed, width), func(t *testing.T) {
					a := newApp()
					a.prefs.Interface.Language = "en"
					a.prefs.Interface.Layout = layout
					a.collapsed = collapsed
					a.motion = int(kit.MotionOff)
					a.wsCtrl().EnsureLayout().AddFloatingLayer(blockKindAgentChat)
					tt := newTester(t, a)
					tt.SetSize(width, 900)
					tt.Frame()
					before, ok := tt.Find("Floating")
					if !ok {
						t.Fatal("floating header missing")
					}
					x, y := before.X+before.W/2, before.Y+before.H/2
					const dx, dy float32 = -100, 60
					tt.Press(x, y)
					tt.Move(x+dx, y+dy)
					tt.Release(x+dx, y+dy)
					tt.Frame()
					after, ok := tt.Find("Floating")
					if !ok {
						t.Fatal("floating header disappeared after drag")
					}
					if math.Abs(float64(after.X-before.X-dx)) > .1 || math.Abs(float64(after.Y-before.Y-dy)) > .1 {
						t.Fatalf("pointer moved (%g, %g), floating layer moved (%g, %g)", dx, dy, after.X-before.X, after.Y-before.Y)
					}
				})
			}
		}
	}
}

func TestSidebarResizeKeyboardTracksDivider(t *testing.T) {
	for _, layout := range []int{1, 2} {
		t.Run(fmt.Sprint(layout), func(t *testing.T) {
			a := newApp()
			a.prefs.Interface.Language = "en"
			a.prefs.Interface.Layout = layout
			tt := newTester(t, a)
			before, ok := tt.Find("Resize Sidebar")
			if !ok {
				t.Fatal("sidebar divider missing")
			}
			tt.ClickAt(before.X+before.W/2, before.Y+before.H/2)
			tt.Key(0, ui.KeyLeft)
			after, _ := tt.Find("Resize Sidebar")
			if after.X != before.X-8 {
				t.Fatalf("Left key moved divider from %g to %g; want %g", before.X, after.X, before.X-8)
			}
			if a.prefs.Interface.SidebarWidth != a.sidebarWidth {
				t.Fatal("keyboard resize did not update the persisted sidebar width")
			}
			tt.Key(0, ui.KeyRight)
			restored, _ := tt.Find("Resize Sidebar")
			if restored.X != before.X {
				t.Fatalf("Right key did not restore divider: %g != %g", restored.X, before.X)
			}
		})
	}
}

func TestNarrowSplitPaneActionsStayInsidePane(t *testing.T) {
	for _, locale := range []string{"en", "zh-Hans"} {
		t.Run(locale, func(t *testing.T) {
			a := newApp()
			a.prefs.Interface.Language = locale
			a.motion = int(kit.MotionOff)
			proj := agentproto.Project{ID: "proj-1", Name: "demo", RootPath: t.TempDir()}
			sess := agentproto.Session{ID: "sess-1", ProjectID: proj.ID, Title: "Narrow Pane Session", Status: "idle"}
			a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{
				Projects: []agentproto.Project{proj},
				Sessions: []agentproto.Session{sess},
			})

			a.wsCtrl().EnsureLayout().SplitBlock("", "horizontal", blockKindAgentChat)
			a.chatCtrl().BindActivePaneToSession(sess.ID)
			tt := newTester(t, a)
			tt.SetSize(900, 600)
			tt.Frame()

			leftPane, rightPane := splitPaneBounds(t, tt, a.msg().ContentPaneLabel())
			effortLabel := kit.AgentEffortLabel(a.msg(), a.agentDefaultEffortForModel(""))
			modelEffortLabel := a.msg().AgentModelDefault() + " · " + effortLabel
			for paneIdx, pane := range []ui.Rect{leftPane, rightPane} {
				for _, label := range []string{modelEffortLabel, a.msg().AgentSend()} {
					var matched *ui.AccessInfo
					for _, info := range tt.AccessAll() {
						if info.Name != label {
							continue
						}
						cx := info.Bounds.X + info.Bounds.W/2
						if cx >= pane.X && cx <= pane.X+pane.W {
							item := info
							matched = &item
							break
						}
					}
					if matched == nil || matched.Bounds.W <= 0 ||
						matched.Bounds.X < pane.X || matched.Bounds.X+matched.Bounds.W > pane.X+pane.W ||
						matched.Bounds.Y < pane.Y || matched.Bounds.Y+matched.Bounds.H > pane.Y+pane.H {
						t.Fatalf("pane[%d] control %q is clipped or missing: matched=%+v, pane=%+v", paneIdx, label, matched, pane)
					}
				}
			}
		})
	}
}

func TestSidebarCollapseRestoresWindowWidth(t *testing.T) {
	for _, width := range []int{780, 900, 909, 1100, 1440} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			a := newApp()
			for range 3 {
				collapsed := a.wsCtrl().SidebarWindowWidth(width)
				if collapsed < min(mainWindowAutoResizeFloor, width) || collapsed > width {
					t.Fatalf("collapse changed %d to invalid width %d", width, collapsed)
				}
				a.collapsed = true
				if restored := a.wsCtrl().SidebarWindowWidth(collapsed); restored != width {
					t.Fatalf("collapse/expand changed width from %d to %d", width, restored)
				}
				a.collapsed = false
			}
		})
	}
}
