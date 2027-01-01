package settings

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

func TestProjectExtraRootsCardDesktopRender(t *testing.T) {
	host := newFakeHost()
	host.projects = []agentproto.Project{
		{
			ID:       "proj-mygame",
			Name:     "MyGame",
			RootPath: "/Users/dev/MyGame",
			ExtraRoots: []kongproto.ExtraRoot{
				{Alias: "ue-sdk", Scope: kongproto.ExtraRootScopeDir, ReadOnly: true, HostPath: "/Users/Shared/Epic Games/UE_5.5"},
			},
		},
	}
	ctrl := New(host)
	tx := locales.In("zh-Hans")
	p := kit.Colors(false)

	tester := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24)).Children(func() {
			w := &worktreeSettings{page: ctrl.openPage(), p: p, tx: tx, draft: &ctrl.Worktrees.Draft, project: live.Just("proj-mygame")}
			w.resolved = func() agentproto.ResolvedWorktreeSettings {
				return host.ResolvedWorktreeSettingsForProject(w.project())
			}
			w.extraRoots(p.SurfaceRaised)
		})
	}, 860, 460, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})

	if !tester.HasText(tx.ExtraRootsHeading()) {
		t.Fatal("expected extra roots heading")
	}
	if !tester.HasText(tx.ExtraRootsAllowAll()) {
		t.Fatal("expected wildcard switch label")
	}
	if !tester.HasText("ue-sdk") || !tester.HasText("/Users/Shared/Epic Games/UE_5.5") {
		t.Fatal("expected configured ExtraRoot entry")
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "pc-extra-roots-settings.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tester.Image()); err != nil {
			t.Fatal(err)
		}
	}
}
