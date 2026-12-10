package settings

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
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

	tester := ui.NewTesterWith(func(c *ui.Context) {
		st := worktreeSettingsViewCtx{
			t:              c.Theme(),
			p:              p,
			tx:             tx,
			target:         kit.LocalServerID,
			scopePID:       "proj-mygame",
			scopeRawPID:    "proj-mygame",
			isProjectScope: true,
		}
		ui.Column(c).Fill().Padding(24).Children(func() {
			ctrl.renderProjectExtraRootsCard(c, st, p.SurfaceRaised)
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
