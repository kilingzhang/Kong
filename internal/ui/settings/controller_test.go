package settings

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestControllerNavigationHistoryAndSearch(t *testing.T) {
	host := newFakeHost()
	ctrl := New(host)

	ctrl.Navigate(CategoryIndex("appearance"))
	ctrl.NavigateSubpage("appearance_advanced")
	if ctrl.Nav.Selected != CategoryIndex("appearance") || ctrl.Nav.Subpage != "appearance_advanced" {
		t.Fatalf("unexpected nav state: %+v", ctrl.Nav)
	}
	ctrl.navigateUp()
	if ctrl.Nav.Subpage != "" {
		t.Fatalf("navigateUp from appearance_advanced kept subpage=%q", ctrl.Nav.Subpage)
	}
	ctrl.NavigateSubpage("working")
	ctrl.navigateUp()
	if ctrl.Nav.Subpage != "notifications" {
		t.Fatalf("navigateUp from status expected notifications, got %q", ctrl.Nav.Subpage)
	}
	ctrl.moveHistory(-1)
	if ctrl.Nav.Subpage != "working" {
		t.Fatalf("moveHistory(-1) expected working, got %q", ctrl.Nav.Subpage)
	}
	ctrl.moveHistory(1)
	if ctrl.Nav.Subpage != "notifications" {
		t.Fatalf("moveHistory(1) expected notifications, got %q", ctrl.Nav.Subpage)
	}

	ctrl.Nav.Query = "工作树"
	if !ctrl.Matches(Categories[CategoryIndex("sessions")], locales.In("zh-Hans")) {
		t.Fatal("expected Chinese keyword match for sessions worktrees")
	}
	ctrl.Nav.Query = "terminal"
	if !ctrl.Matches(Categories[CategoryIndex("tools")], locales.In("en")) {
		t.Fatal("expected English keyword match for tools terminal")
	}
}

// A Bot's chat can have limits of its own. The sessions it starts are listed
// once they have some, or once the user moved them to Sessions.
func TestResourceProtectionListsChatsNotBotWork(t *testing.T) {
	h := newFakeHost()
	h.active = []agentproto.Session{
		{ID: "chat", Title: "My chat"},
		{ID: "bot", Title: "Assistant", BotID: "b1", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindBot}},
		{ID: "work", Title: "Its work", BotID: "b1"},
		{ID: "limited", Title: "Its limited work", BotID: "b1"},
		{ID: "moved", Title: "Its moved work", BotID: "b1", ShowInSessions: true},
	}
	policy := ResourceProtectionPolicy{Sessions: map[string]ResourceProtectionBudget{"limited": {}}}
	var got []string
	for _, option := range New(h).resourceProtectionScopeOptions(locales.In("en"), kit.LocalServerID, policy)[1:] {
		got = append(got, option.Value)
	}
	slices.Sort(got)
	if want := []string{"bot", "chat", "limited", "moved"}; !slices.Equal(got, want) {
		t.Fatalf("listed %v, want %v", got, want)
	}
}

func TestResourceProtectionGiBRoundTripsByteBudget(t *testing.T) {
	for _, bytes := range []uint64{0, 1, 1 << 30, uint64(1<<30) + 1, 107374182, ^uint64(0)} {
		draft := BudgetDraft(ResourceProtectionBudget{Mode: "off", MemoryBytes: bytes})
		budget, ok := draft.budget()
		if !ok || budget.MemoryBytes != bytes {
			t.Errorf("%d bytes formatted as %q round-tripped to %d, valid=%v", bytes, draft.memory, budget.MemoryBytes, ok)
		}
	}
	if got, ok := resourceProtectionMemoryBytes("0.1"); !ok || got != 107374182 {
		t.Errorf("0.1 GiB: got %d, valid=%v", got, ok)
	}
}

func TestNotificationHelpers(t *testing.T) {
	txZh := locales.In("zh-Hans")
	if got := notifPermissionText(txZh, "denied", nil); got != "已拒绝" {
		t.Fatalf("got %q want 已拒绝", got)
	}
	if got := notifPermissionText(txZh, "not-determined", nil); got != "尚未请求" {
		t.Fatalf("got %q want 尚未请求", got)
	}
	if got := notifPermissionText(txZh, "unknown", nil); got != "未知" {
		t.Fatalf("got %q want 未知", got)
	}
	if got := notifPermissionText(txZh, "", errors.New("boom")); got != "检查失败：boom" {
		t.Fatalf("got %q want 检查失败：boom", got)
	}
	txEn := locales.In("en")
	if got := notificationPermissionActionLabel(txEn, ""); got != txEn.NotifCheck() {
		t.Fatalf("unchecked permission action = %q", got)
	}
	if got := notificationPermissionActionLabel(txEn, "not-determined"); got != txEn.NotifAllow() {
		t.Fatalf("undetermined permission action = %q", got)
	}
	if got := notificationPermissionActionLabel(txEn, "denied"); got != txEn.NotifOpenSettings() {
		t.Fatalf("denied permission action = %q", got)
	}
	if got := notificationPermissionActionLabel(txEn, "authorized"); got != txEn.NotifCheck() {
		t.Fatalf("authorized permission action = %q", got)
	}
}

func TestWorktreeScopeOptionsExcludeCreationAndRemote(t *testing.T) {
	host := newFakeHost()
	host.projects = []agentproto.Project{
		{ID: "p1", Name: "Alpha", RootPath: "/tmp/alpha"},
		{ID: "p2", Name: "CreationProj", RootPath: "/tmp/creation", Meta: map[string]string{agentproto.ProjectMetaSystemKey: agentproto.SessionRoleCreation}},
		{ID: "@remote/p3", Name: "RemoteProj", RootPath: "/tmp/remote"},
	}
	ctrl := New(host)
	opts := ctrl.worktreeScopes(locales.In("en"), kit.LocalServerID)
	if len(opts) != 2 || opts[0].Value != "" || opts[1].Value != "p1" {
		t.Fatalf("unexpected worktree scope options: %+v", opts)
	}
}

func TestHistoryImportProjectOptionsSkipSystemProjects(t *testing.T) {
	host := newFakeHost()
	host.projects = []agentproto.Project{
		{ID: "p1", Name: "Alpha"},
		{ID: "p2", Name: "Creation", Meta: map[string]string{agentproto.ProjectMetaSystemKey: agentproto.SessionRoleCreation}},
	}
	ctrl := New(host)
	opts := ctrl.historyImportProjects(locales.In("en"), kit.LocalServerID)
	if len(opts) != 1 || opts[0].Value != "p1" {
		t.Fatalf("unexpected import project options: %+v", opts)
	}
	if !isSupportedHistoryImportAgent("claude") {
		t.Fatal("expected Claude Code to be registered in historyImportAgents")
	}
}

func TestControllerHeadlessRenderAllCategories(t *testing.T) {
	host := newFakeHost()
	ctrl := New(host)
	tt := ui.NewTester(ctrl.RenderView, 900, 620)
	for i := range Categories {
		ctrl.Navigate(i)
		tt.Frame()
	}
	ctrl.Window.InWindowOpen = true
	tt.Frame()
}

func TestResetAllSettingsForTargetHygiene(t *testing.T) {
	host := newFakeHost()
	host.desktop = false
	host.material = 1
	host.motion = int(kit.MotionOff)
	host.motionSeg = kit.MotionToSegmentIndex(kit.MotionOff)
	host.prefs.Interface.Language = "ja"
	host.prefs.Interface.Density = 1
	host.prefs.Interface.Motion = int(kit.MotionOff)
	host.prefs.Themes.DeletedIDs = map[string]int64{"retired-theme": 12345}
	host.prefs.Network.IrohDisableDefaultRelays = true

	now := time.Unix(1760000000, 0)
	ctrl := New(host)

	// Resetting a remote host must leave local MeshProfile prefs intact.
	ctrl.ResetAllSettingsForTarget("remote-1", now)
	if host.prefs.Interface.Language != "ja" || !host.prefs.Network.IrohDisableDefaultRelays {
		t.Fatalf("remote target reset modified local prefs: lang=%q disableDef=%v", host.prefs.Interface.Language, host.prefs.Network.IrohDisableDefaultRelays)
	}

	// Resetting local keeps DeletedIDs tombstones, stamps relay timestamp, updates *motSeg,
	// and sets mobile EffectiveMaterial (Liquid Glass = 0).
	ctrl.ResetAllSettingsForTarget(kit.LocalServerID, now)
	if host.prefs.Themes.DeletedIDs["retired-theme"] != 12345 {
		t.Fatalf("expected Themes.DeletedIDs preserved across reset, got %+v", host.prefs.Themes.DeletedIDs)
	}
	if host.prefs.Network.IrohRelaysUpdatedAtUnix != now.Unix() {
		t.Fatalf("expected IrohRelaysUpdatedAtUnix=%d, got %d", now.Unix(), host.prefs.Network.IrohRelaysUpdatedAtUnix)
	}
	if host.material != 0 {
		t.Fatalf("expected mobile EffectiveMaterial=0 after reset, got %d", host.material)
	}
	if wantSeg := kit.MotionToSegmentIndex(kit.MotionMode(host.prefs.Interface.Motion)); host.motionSeg != wantSeg {
		t.Fatalf("expected motionSeg=%d, got %d", wantSeg, host.motionSeg)
	}
}
