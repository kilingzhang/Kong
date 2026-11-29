package main

import (
	"kong/internal/agentproto"
	"maps"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func TestSettingsResourceProtectionSavesOnlySelectedSession(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("resource protection runs on macOS")
	}
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, client, _, cleanup := startIsolatedTestKongd(t)
	t.Cleanup(cleanup)

	readPolicy := func() resourceProtectionPolicy {
		t.Helper()
		var policy resourceProtectionPolicy
		if _, err := client.Call(t.Context(), "resource.protection.get", nil, &policy); err != nil {
			t.Fatal(err)
		}
		return policy
	}
	budgetB := resourceProtectionBudget{Mode: "observe", CPUPercent: 220, WindowSeconds: 25, MemoryBytes: 5 << 30}
	if _, err := client.Call(t.Context(), "resource.protection.set", resourceProtectionEdit{SessionID: "raw-b", Limits: &budgetB}, nil); err != nil {
		t.Fatal(err)
	}

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	host := kongproto.HostRecord{ID: "test-host", Label: "Execution Mac"}
	a.gw.hosts = []kongproto.HostRecord{host}
	a.gw.nodes[host.ID] = &meshNodeState{
		Summary: kongrpc.MeshNodeSummary{
			ID:           host.ID,
			Label:        host.Label,
			Online:       true,
			Capabilities: &kongproto.NodeCapabilities{OS: "darwin", SupportsResourceProtection: true},
		},
		serverConnState: serverConnState{record: host, client: client, connected: true, gen: 1},
	}
	a.settings.targetServerID = host.ID
	remote := a.remoteDeviceSettings(host.ID)
	remote.srvConn.statusLoaded, remote.srvConn.pairedLoaded, remote.srvConn.remoteHostLoaded = true, true, true
	a.agent.index.Sessions = []agentproto.Session{
		{ID: qualifyServerEntityID(host.ID, "raw-a"), Title: "Session A"},
		{ID: qualifyServerEntityID(host.ID, "raw-b"), Title: "Session B"},
		{ID: "raw-a", Title: "Other Host Session"},
	}

	completions := make(chan func(), 1)
	a.settings.resourceProtection.dispatchMain = func(fn func()) { completions <- fn }
	tt := testpreview.NewTester(t, a.settingsView, 900, 670)
	await := func() {
		t.Helper()
		select {
		case complete := <-completions:
			complete()
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out waiting for resource protection settings; visible text: %v", tt.Texts())
		}
		tt.Frame()
	}
	choose := func(label, option string) {
		t.Helper()
		click(t, tt, label)
		click(t, tt, option)
	}
	edit := func(label, value string) {
		t.Helper()
		click(t, tt, label)
		tt.Key(ui.Super, ui.KeyA)
		tt.Type(value)
	}
	tx := a.msg()
	a.settings.navigate(settingsCategoryIndex("sessions"))
	tt.Frame()
	for range 8 {
		if r, ok := tt.Find(tx.ResourceProtectionSettingsTitle()); ok && r.Y >= 56 && r.Y+r.H <= 660 {
			break
		}
		tt.Scroll(500, 300, 0, 320)
		tt.Frame()
	}
	click(t, tt, tx.ResourceProtectionSettingsTitle())
	await()
	if !tt.HasText(tx.ResourceProtectionSettingsDefault()) {
		t.Fatalf("device budget did not load: %v", tt.Texts())
	}

	edit(tx.ResourceProtectionSettingsCPU(), "300")
	click(t, tt, tx.ResourceProtectionSettingsSave())
	await()
	hostDefault := readPolicy()
	if hostDefault.Default.CPUPercent != 300 || hostDefault.Sessions["raw-b"] != budgetB {
		t.Fatalf("setting the host budget changed the session override: %+v", hostDefault)
	}

	click(t, tt, tx.ResourceProtectionSettingsScope())
	if tt.HasText("Other Host Session") {
		t.Fatal("the picker exposed a session owned by another device")
	}
	click(t, tt, "Session A")
	if !tt.HasText(tx.ResourceProtectionSettingsInherited()) {
		t.Fatalf("inherited budget missing: %v", tt.Texts())
	}
	choose(tx.ResourceProtectionSettingsMode(), tx.ResourceProtectionSettingsEnforce())
	edit(tx.ResourceProtectionSettingsCPU(), "75")
	edit(tx.ResourceProtectionSettingsWindow(), "12")
	edit(tx.ResourceProtectionSettingsMemory(), "1.5")
	click(t, tt, tx.ResourceProtectionSettingsSave())
	await()
	budgetA := resourceProtectionBudget{Mode: "enforce", CPUPercent: 75, WindowSeconds: 12, MemoryBytes: 3 << 29}
	saved := readPolicy()
	if saved.Default != hostDefault.Default || !maps.Equal(saved.Sessions, map[string]resourceProtectionBudget{"raw-a": budgetA, "raw-b": budgetB}) {
		t.Fatalf("expected a single raw-ID override for A and unchanged B, got %+v", saved)
	}
	if !tt.HasText(tx.ResourceProtectionSettingsSaved()) || !tt.HasText(tx.ResourceProtectionSettingsOverridden()) {
		t.Fatalf("save state missing: %v", tt.Texts())
	}
	saveSettingsRedesignPNG(t, tt.Image(), "settings-resource-protection.png")

	choose(tx.ResourceProtectionSettingsScope(), "Session B")
	if draft := a.settings.resourceProtection.hosts[host.ID].draft; draft != budgetDraft(budgetB) {
		t.Fatalf("B shows the wrong budget: %+v", draft)
	}
	choose(tx.ResourceProtectionSettingsScope(), "Session A")
	choose(tx.ResourceProtectionSettingsMode(), tx.ResourceProtectionSettingsOff())
	click(t, tt, tx.ResourceProtectionSettingsSave())
	await()
	budgetA.Mode = "off"
	disabled := readPolicy()
	if disabled.Default != hostDefault.Default || !maps.Equal(disabled.Sessions, map[string]resourceProtectionBudget{"raw-a": budgetA, "raw-b": budgetB}) {
		t.Fatalf("disabling A changed a different budget: %+v", disabled)
	}
	click(t, tt, tx.ResourceProtectionSettingsRestore())
	await()
	restored := readPolicy()
	if restored.Default != hostDefault.Default || !maps.Equal(restored.Sessions, map[string]resourceProtectionBudget{"raw-b": budgetB}) {
		t.Fatalf("restoring A changed a different budget: %+v", restored)
	}
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	if !tt.HasText("正在使用设备默认值。") || !tt.HasText("CPU 时间窗（秒）") {
		t.Fatalf("Chinese labels missing after switching locale: %v", tt.Texts())
	}
	saveSettingsRedesignPNG(t, tt.Image(), "settings-resource-protection-zh.png")
	choose("应用范围", "设备默认")
	if state := a.settings.resourceProtection.hosts[host.ID]; state.sessionID != "" || state.draft != budgetDraft(hostDefault.Default) {
		t.Fatalf("switching back to the device default selected %q with draft %+v", state.sessionID, state.draft)
	}
}

func TestResourceProtectionGiBRoundTripsByteBudget(t *testing.T) {
	for _, bytes := range []uint64{0, 1, 1 << 30, uint64(1<<30) + 1, 107374182, ^uint64(0)} {
		draft := budgetDraft(resourceProtectionBudget{Mode: "off", MemoryBytes: bytes})
		budget, ok := draft.budget()
		if !ok || budget.MemoryBytes != bytes {
			t.Errorf("%d bytes formatted as %q round-tripped to %d, valid=%v", bytes, draft.memory, budget.MemoryBytes, ok)
		}
	}
	if got, ok := resourceProtectionMemoryBytes("0.1"); !ok || got != 107374182 {
		t.Errorf("0.1 GiB: got %d, valid=%v", got, ok)
	}
}
