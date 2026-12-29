package sidebar

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

type mobileFeelHost struct {
	testHost
	phoneRoot bool
	touchUI   bool
	vp        kit.ViewportProfile
	archived  []string
	settled   []string
}

func (h *mobileFeelHost) IsDesktopPlatform() bool     { return !h.phoneRoot }
func (h *mobileFeelHost) UseTouchUI(*ui.Context) bool { return h.touchUI }
func (h *mobileFeelHost) UsesPhoneSessionRoot() bool  { return h.phoneRoot }
func (h *mobileFeelHost) PhoneWorkspace() bool        { return h.phoneRoot }
func (h *mobileFeelHost) PhoneBottomDockActive() bool { return h.phoneRoot }
func (h *mobileFeelHost) RuntimeReady() bool          { return false }
func (h *mobileFeelHost) TouchHapticLight(*ui.Context) {
}
func (h *mobileFeelHost) Viewport() kit.ViewportProfile { return h.vp }
func (h *mobileFeelHost) RequestArchiveWithCheck(id string) {
	h.archived = append(h.archived, id)
}
func (h *mobileFeelHost) ToggleSessionSettled(id string) {
	h.settled = append(h.settled, id)
}

func saveSidebarSnapshot(t *testing.T, name string, tt *ui.Tester) {
	t.Helper()
	dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("create snapshot %s: %v", name, err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatalf("encode snapshot %s: %v", name, err)
	}
}

func TestTabletSessionsSwipeOpaqueBacking(t *testing.T) {
	now := time.Now()
	nowMs := now.UnixMilli()
	pinnedMs := nowMs - 60_000
	proj := agentproto.Project{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}
	host := &mobileFeelHost{
		testHost: testHost{
			projects: []agentproto.Project{proj},
			sessions: []agentproto.Session{
				{ID: "s-pin-1", ProjectID: proj.ID, Title: "查找全局文档与产品目标", Branch: "main", Status: "idle", PinnedAt: &pinnedMs, UpdatedAt: nowMs - 10_000},
				{ID: "s-pin-2", ProjectID: proj.ID, Title: "Publish New Version", Branch: "main", Status: "idle", PinnedAt: &pinnedMs, UpdatedAt: nowMs - 20_000},
				{ID: "s-unread", ProjectID: proj.ID, Title: "动态页汇总未读与待关注任务", Branch: "main", Status: "idle", HasUnread: true, UpdatedAt: nowMs - 5_000},
				{ID: "s-run", ProjectID: proj.ID, Title: "重写示例网站的订单接口", Branch: "game", Status: "running", UpdatedAt: nowMs - 1_000},
				{ID: "s-rec-2", ProjectID: proj.ID, Title: "App UI Aesthetic Review", Branch: "main", Status: "idle", UpdatedAt: nowMs - 30_000},
				{ID: "s-rec-3", ProjectID: proj.ID, Title: "Skill 改为输入区内联渲染", Branch: "main", Status: "idle", UpdatedAt: nowMs - 40_000},
				{ID: "s-rec-4", ProjectID: proj.ID, Title: "Mobile Liquid Glass Polish", Branch: "main", Status: "idle", HasUnread: true, UpdatedAt: nowMs - 50_000},
				{ID: "s-rec-5", ProjectID: proj.ID, Title: "iOS 26 Native Scroll Physics", Branch: "main", Status: "idle", UpdatedAt: nowMs - 60_000},
				{ID: "s-rec-6", ProjectID: proj.ID, Title: "Mesh Relay P2P Diagnostics", Branch: "main", Status: "idle", UpdatedAt: nowMs - 70_000},
			},
			motion:   int(kit.MotionSnappy),
			material: 0,
		},
		touchUI: true,
		vp: kit.ViewportProfile{
			WindowW:    393,
			WindowH:    852,
			SafeTop:    59,
			SafeBottom: 34,
			HWBottom:   34,
			UsableW:    393,
			UsableH:    759,
		},
	}

	renderMode := func(dark bool) (*Controller, *ui.Tester) {
		ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &ShelfState{}, &PaletteState{}, new(string))
		prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}
		tt := ui.NewTesterWith(func(c *ui.Context) {
			tTheme := &ui.Theme{Dark: dark}
			p := kit.Colors(dark)
			m := kit.Metrics(false)
			kit.SetWorkspacePresentation(c, false, false, true)
			kit.SetMotionContext(c, kit.MotionSnappy)
			ui.Box(c).Fill().Background(kit.PhonePageCanvas(dark, p)).Children(func() {
				kit.RenderPhoneLiquidBackdrop(c, "test-liquid-backdrop", dark, p, true)
				ui.Column(c).Fill().ZIndex(1).Children(func() {
					ctrl.RenderBody(c, tTheme, p, m, 0)
				})
			})
		}, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: dark})
		tt.SetInsets(59, 0, 34, 0)
		tt.Frame()
		tt.Frame()
		return ctrl, tt
	}

	_, tt := renderMode(false)
	saveSidebarSnapshot(t, "tablet-sessions-light-rest.png", tt)

	rowRect, ok := tt.Find("Publish New Version")
	if !ok {
		t.Fatalf("missing Publish New Version row; texts=%v", tt.Texts())
	}
	cy := rowRect.Y + rowRect.H/2

	// Drag the row left to reveal the Archive + Settle action tiles.
	tt.FingerDown(310, cy)
	tt.Frame()
	for i := 1; i <= 10; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.FingerMove(310-float32(i)*17, cy)
		tt.Frame()
	}
	tt.FingerUp(140, cy)
	for range 12 {
		tt.Advance(30 * time.Millisecond)
		tt.Frame()
	}

	tx := host.Tx(nil)
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentArchiveSession()); !ok {
		t.Fatalf("expected Archive swipe tile after left drag; texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentSettleSession()); !ok {
		t.Fatalf("expected Settle swipe tile after left drag; texts=%v", tt.Texts())
	}
	saveSidebarSnapshot(t, "tablet-sessions-light-swiped.png", tt)

	// Press and drag partway closed: verify the sliding card stays crisp white
	// and never turns translucent gray or leaks red archive pixels through.
	tt.FingerDown(120, cy)
	tt.Frame()
	tt.Advance(120 * time.Millisecond)
	tt.Frame()
	tt.FingerMove(190, cy)
	tt.Frame()
	saveSidebarSnapshot(t, "tablet-sessions-light-swiped-pressed.png", tt)

	img := tt.Image()
	// Sample inside the sliding card near the right edge of the card (over the archive tile area).
	sampleX := int(185 * float32(img.Bounds().Dx()) / 393)
	sampleY := int((cy + 12) * float32(img.Bounds().Dy()) / 852)
	r, g, b, _ := img.At(sampleX, sampleY).RGBA()
	r8, g8, b8 := uint8(r>>8), uint8(g>>8), uint8(b>>8)
	// Pure/near-white card surface must not bleed crimson red (r >> g, b) or muddy dark gray.
	if r8 < 235 || g8 < 235 || b8 < 235 || int(r8)-int(g8) > 15 {
		t.Fatalf("expected opaque bright card surface while dragging/pressing swiped row, got RGB(%d,%d,%d) at (%d,%d)", r8, g8, b8, sampleX, sampleY)
	}
	tt.FingerUp(190, cy)
	for range 12 {
		tt.Advance(30 * time.Millisecond)
		tt.Frame()
	}

	// Render dark mode swiped snapshot for visual inspection.
	_, ttDark := renderMode(true)
	if darkRow, ok := ttDark.Find("Publish New Version"); ok {
		dcy := darkRow.Y + darkRow.H/2
		ttDark.FingerDown(310, dcy)
		ttDark.Frame()
		for i := 1; i <= 10; i++ {
			ttDark.Advance(16 * time.Millisecond)
			ttDark.FingerMove(310-float32(i)*17, dcy)
			ttDark.Frame()
		}
		ttDark.FingerUp(140, dcy)
		for range 12 {
			ttDark.Advance(30 * time.Millisecond)
			ttDark.Frame()
		}
		saveSidebarSnapshot(t, "tablet-sessions-dark-swiped.png", ttDark)
	}
}
