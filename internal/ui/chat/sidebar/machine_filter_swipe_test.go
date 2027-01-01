package sidebar

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

type computersHost struct{ mobileFeelHost }

func (h *computersHost) IsMachineInScope(string) bool        { return true }
func (h *computersHost) HasIngressGatewayTarget() bool       { return false }
func (h *computersHost) CanOpenInLocalHostShell(string) bool { return false }
func (h *computersHost) RemoteHosts() []RemoteHostInfo {
	return []RemoteHostInfo{{ID: "studio", Connected: true}, {ID: "laptop", Connected: true}}
}

// TestPhoneComputersFilterSwipesBack swipes from the choice of a computer to
// the projects, in the sheet that filters the chats.
func TestPhoneComputersFilterSwipesBack(t *testing.T) {
	host := &computersHost{mobileFeelHost{
		testHost: testHost{
			projects:       []agentproto.Project{{ID: "p1", Name: "Kong", RootPath: "/tmp/kong"}, {ID: "p2", Name: "Website", RootPath: "/tmp/site"}},
			hasRemoteHosts: true,
		},
		phoneRoot: true,
		vp:        kit.ViewportProfile{WindowW: 393, WindowH: 852, SafeTop: 59, SafeBottom: 34, HWBottom: 34, UsableW: 393, UsableH: 759, PhoneLayout: true},
	}}
	ctl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}, ProjectFilterOpen: true}, &ShelfState{}, &PaletteState{}, new(string))
	tt := ui.NewTesterWith(func() {
		kit.InLook(func() { kit.SetWorkspacePresentation(true, false, true) }, func() {
			anchor := ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill))
			ctl.pen(kit.Colors(false)).projectFilter(anchor, anchor)
		})
	}, 393, 852, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}})
	tt.SetInsets(59, 0, 34, 0)
	run := func(n int) {
		for range n {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	run(40)
	tx := host.Tx()
	saveSidebarSnapshot(t, "phone-filter-projects.png", tt)
	for _, x := range []float32{130, 6} {
		ctl.search.MachineFilterPicking = true
		run(30)
		back, ok := tt.AccessByRole(ui.RoleButton, tx.NavBack())
		if !ok {
			t.Fatalf("no computers to choose from; texts=%v", tt.Texts())
		}
		y := back.Bounds.Y + back.Bounds.H + 30
		tt.FingerDown(ui.Point{X: x, Y: y})
		run(3)
		for i := range 10 {
			tt.Advance(16 * time.Millisecond)
			tt.FingerMove(ui.Point{X: x + float32(i+1)*24, Y: y + 2})
			tt.Frame()
			if i == 5 {
				saveSidebarSnapshot(t, "phone-filter-swipe.png", tt)
			}
		}
		tt.FingerUp(ui.Point{X: x + 240, Y: y + 2})
		run(30)
		if ctl.search.MachineFilterPicking || !ctl.search.ProjectFilterOpen {
			t.Fatalf("a swipe from %v: still choosing %v, open %v", x, ctl.search.MachineFilterPicking, ctl.search.ProjectFilterOpen)
		}
	}
}
