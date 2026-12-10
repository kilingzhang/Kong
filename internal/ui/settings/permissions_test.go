package settings

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestSystemPermissionsSubpageGroupsAndTriggers(t *testing.T) {
	host := newFakeHost()
	var triggered []string
	hostSnap := SystemPermissionsSnapshot{
		TargetServerID: kit.LocalServerID,
		TargetLabel:    "MacBook Pro",
		PendingCount:   3,
		Items: []SystemPermissionItem{
			{ID: "fskit", Group: SystemPermGroupRemote, State: SystemPermStateDenied, DetailCode: "fskit_disabled", Action: SystemPermActionGuide},
			{ID: "screen_recording", Group: SystemPermGroupRemote, State: SystemPermStateGranted, Action: SystemPermActionOpenSettings},
			{ID: "accessibility", Group: SystemPermGroupRemote, State: SystemPermStateDenied, Action: SystemPermActionGuide},
			{ID: "local_network", Group: SystemPermGroupRemote, State: SystemPermStateOnDemand, Action: SystemPermActionOpenSettings},
			{ID: "microphone", Group: SystemPermGroupMedia, State: SystemPermStateNotDetermined, Action: SystemPermActionRequest},
			{ID: "camera", Group: SystemPermGroupMedia, State: SystemPermStateGranted, Action: SystemPermActionOpenSettings},
			{ID: "notifications", Group: SystemPermGroupNotices, State: SystemPermStateDenied, Action: SystemPermActionOpenSettings},
		},
	}

	tx := locales.In("zh-Hans")
	ctrl := New(&permFakeHost{
		fakeHost: host,
		tx:       tx,
		snap:     hostSnap,
		onTrigger: func(target, permID, action string) {
			triggered = append(triggered, target+":"+permID+":"+action)
		},
	})
	p := kit.Colors(false)

	tester := ui.NewTesterWith(func(c *ui.Context) {
		ui.Scroll(c.Key("perm-test-scroll")).Fill().Background(p.Canvas).Children(func() {
			ui.Column(c).FillWidth().Padding(20, 24).Children(func() {
				ctrl.generalPermissionsSubpage(c, p, p.SurfaceRaised)
			})
		})
	}, 820, 740, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})

	if !tester.HasText(tx.PermGroupRemote()) || !tester.HasText(tx.PermGroupMedia()) || !tester.HasText(tx.PermGroupNotices()) {
		t.Fatalf("expected all 3 permission groups rendered; texts=%v", tester.Texts())
	}
	if !tester.HasText(tx.PermSummaryPendingFmt("3")) {
		t.Fatalf("expected pending count summary 3")
	}
	if err := tester.Click(tx.PermActionRequest()); err != nil {
		t.Fatalf("click request microphone button: %v", err)
	}
	if len(triggered) != 1 || triggered[0] != kit.LocalServerID+":microphone:request" {
		t.Fatalf("unexpected triggered action: %+v", triggered)
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "pc-system-permissions.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tester.Image()); err != nil {
			t.Fatal(err)
		}
	}
}

type permFakeHost struct {
	*fakeHost
	tx        locales.Messages
	snap      SystemPermissionsSnapshot
	onTrigger func(target, permID, action string)
}

func (p *permFakeHost) Tx(_ *ui.Context) locales.Messages {
	return p.tx
}
func (p *permFakeHost) SystemPermissionsForTarget(_ string) SystemPermissionsSnapshot {
	return p.snap
}
func (p *permFakeHost) TriggerSystemPermission(target, permID, action string) {
	if p.onTrigger != nil {
		p.onTrigger(target, permID, action)
	}
}
