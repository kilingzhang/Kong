package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"os"
	"path/filepath"
	"testing"
)

func TestPreferencesPersistAcrossApplicationInstances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Kong", "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", path)
	a := newApp()
	if err := a.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	a.material = 0
	a.density = 1
	a.motion = 2
	a.prefs.Interface.Layout = 2
	a.prefs.Interface.Scheme = 2
	a.prefs.Notifications.Position = 0
	a.prefs.Themes.LightID = "lilac-study"
	a.preferencesChanged()
	b := newApp()
	if err := b.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	if b.material != 0 || b.density != 1 || b.motion != 2 || b.prefs.Interface.Layout != 2 || b.prefs.Interface.Scheme != 2 || b.prefs.Notifications.Position != 0 {
		t.Fatal("persisted settings were not restored")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatal("preferences must remain private")
	}
}
func TestInvalidPreferencesAreReportedWithoutOverwriting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", path)
	bad := []byte(`{"version":1,"interface":`)
	if err := os.WriteFile(path, bad, 0600); err != nil {
		t.Fatal(err)
	}
	a := newApp()
	if err := a.loadPreferences(); err == nil {
		t.Fatal("corrupt settings silently accepted")
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(bad) {
		t.Fatal("corrupt document overwritten")
	}
}
func TestInterfaceChoicesHaveVisibleEffects(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	dark := false
	tt := testpreview.NewTester(t, func(c *ui.Context) { a.view(c); dark = c.Theme().Dark }, 1100, 760)
	a.prefs.Interface.Layout = 0
	tt.Frame()
	if _, ok := tt.Find("Settings…"); !ok {
		t.Fatal("top toolbar missing")
	}
	a.prefs.Interface.Layout = 2
	tt.Frame()
	if searchIn, ok := tt.Find("Search Sessions"); !ok || searchIn.X < 600 {
		t.Fatalf("right sidebar Search input not placed at right: ok=%v bounds=%+v", ok, searchIn)
	}
	var sidebarNewBtn ui.AccessInfo
	foundSidebarNew := false
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == a.msg().SidebarNewChat() && info.Bounds.X > 800 {
			sidebarNewBtn = info
			foundSidebarNew = true
			break
		}
	}
	if !foundSidebarNew || sidebarNewBtn.Bounds.X <= 800 {
		t.Fatalf("right sidebar New chat button not placed at right: found=%v bounds=%+v", foundSidebarNew, sidebarNewBtn.Bounds)
	}
	a.prefs.Interface.Scheme = 2
	tt.Frame()
	if !dark {
		t.Fatal("dark appearance not applied")
	}
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.HighlightActive = true
	tt.Frame()

}

func TestTerminalPreferencesPreserveWindowsShellModesAndRemotePathHelpers(t *testing.T) {
	for _, mode := range []string{"system", "zsh", "bash", "powershell", "cmd", "custom"} {
		tp := defaultTerminalPreferences()
		tp.ShellMode = mode
		tp.normalize()
		if tp.ShellMode != mode {
			t.Fatalf("ShellMode %q reset to %q", mode, tp.ShellMode)
		}
	}
	if rel, ok := remoteRelativeSlashPath("/Users/dev/Kong", "/Users/dev/Kong/internal/kongd/git_ops.go"); !ok || rel != "internal/kongd/git_ops.go" {
		t.Fatalf("posix remote rel failed: ok=%v rel=%q", ok, rel)
	}
	if rel, ok := remoteRelativeSlashPath(`F:\AI\Apps\ComfyUI-aki`, `f:\AI\Apps\ComfyUI-aki\web\app.ts`); !ok || rel != "web/app.ts" {
		t.Fatalf("windows remote rel failed: ok=%v rel=%q", ok, rel)
	}
	if got := joinRemotePath(`C:\Users\dev`, "work"); got != `C:\Users\dev\work` {
		t.Fatalf("joinRemotePath windows = %q", got)
	}
	if got := joinRemotePath("/Users/dev", "Kong"); got != "/Users/dev/Kong" {
		t.Fatalf("joinRemotePath posix = %q", got)
	}
	if got := remotePathBase(`C:\Users\dev\Kong\`); got != "Kong" {
		t.Fatalf("remotePathBase windows = %q", got)
	}
}
