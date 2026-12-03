package kongrpc

import (
	"fmt"
	"maps"
	"testing"

	"kong/internal/kongproto"
)

func TestNormalizeSidebarSessionGroups(t *testing.T) {
	t.Parallel()

	if got := NormalizeSidebarSessionGroups(nil); got != nil {
		t.Fatalf("expected nil for empty map, got %+v", got)
	}
	if got := NormalizeSidebarSessionGroups(map[string]string{
		"":                         "p1",
		"   ":                      "p2",
		"-":                        "p3",
		"s1":                       "",
		"s2":                       "s2",
		"@host:game/s3":            "s3",
		"@host:game/s4":            "@host:local/p1",
		"@host:game/s5":            kongproto.SidebarSessionGroupDetached,
		"@host:remote/dup":         "old-p",
		"dup":                      "new-p",
	}); !maps.Equal(got, map[string]string{
		"s4":  "p1",
		"s5":  kongproto.SidebarSessionGroupDetached,
		"dup": "new-p",
	}) {
		t.Fatalf("unexpected normalized groups: %+v", got)
	}

	large := make(map[string]string, maxSidebarSessionGroups+12)
	for i := 0; i < maxSidebarSessionGroups+12; i++ {
		large[fmt.Sprintf("sess-%04d", i)] = "root-1"
	}
	capped := NormalizeSidebarSessionGroups(large)
	if len(capped) != maxSidebarSessionGroups {
		t.Fatalf("capped len = %d, want %d", len(capped), maxSidebarSessionGroups)
	}
	if _, hasOldest := capped["sess-0000"]; hasOldest {
		t.Fatal("expected deterministic sorted cap to drop earliest keys")
	}
	if _, hasNewest := capped[fmt.Sprintf("sess-%04d", maxSidebarSessionGroups+11)]; !hasNewest {
		t.Fatal("expected deterministic sorted cap to retain latest keys")
	}
}

func TestReconcileClientMeshProfileSetMergesSidebarSessionGroups(t *testing.T) {
	t.Parallel()

	base := kongproto.DefaultMeshProfile()
	base.Revision = 1
	base.Interface.SidebarSessionGroups = map[string]string{
		"s1": "p1",
		"s2": "p1",
	}

	cur := kongproto.DefaultMeshProfile()
	cur.Revision = 2
	cur.Interface.SidebarSessionGroups = map[string]string{
		"s1": "p1",
		"s2": kongproto.SidebarSessionGroupDetached,
		"s3": "p2",
	}

	next := base
	next.Interface.SidebarSessionGroups = map[string]string{
		"s2": "p1",
		"s4": "p3",
	}

	merged := ReconcileClientMeshProfileSet(cur, &base, next)
	want := map[string]string{
		"s2": kongproto.SidebarSessionGroupDetached,
		"s3": "p2",
		"s4": "p3",
	}
	if !maps.Equal(merged.Interface.SidebarSessionGroups, want) {
		t.Fatalf("merged groups = %+v, want %+v", merged.Interface.SidebarSessionGroups, want)
	}

	// Unrelated composer updates must preserve server's SidebarSessionGroups.
	composerOnly := base
	composerOnly.Composer.LastProjectID = "proj-x"
	merged2 := ReconcileClientMeshProfileSet(cur, &base, composerOnly)
	if !maps.Equal(merged2.Interface.SidebarSessionGroups, cur.Interface.SidebarSessionGroups) {
		t.Fatalf("unrelated composer edit clobbered SidebarSessionGroups: got %+v, want %+v",
			merged2.Interface.SidebarSessionGroups, cur.Interface.SidebarSessionGroups)
	}

	// Nil-base stale revision update must preserve server's SidebarSessionGroups.
	staleNilBase := kongproto.DefaultMeshProfile()
	staleNilBase.Revision = 1
	staleNilBase.Interface.FontSize = 16
	mergedNilBase := ReconcileClientMeshProfileSet(cur, nil, staleNilBase)
	if !maps.Equal(mergedNilBase.Interface.SidebarSessionGroups, cur.Interface.SidebarSessionGroups) ||
		mergedNilBase.Interface.SidebarSessionGroupsUpdatedAtMs != cur.Interface.SidebarSessionGroupsUpdatedAtMs {
		t.Fatalf("nil-base stale update clobbered SidebarSessionGroups: got %+v ts=%d, want %+v ts=%d",
			mergedNilBase.Interface.SidebarSessionGroups, mergedNilBase.Interface.SidebarSessionGroupsUpdatedAtMs,
			cur.Interface.SidebarSessionGroups, cur.Interface.SidebarSessionGroupsUpdatedAtMs)
	}

	// Timestamp-only difference between base.Interface and next.Interface must not trigger Interface overwrite.
	curWithIfaceDiff := cur
	curWithIfaceDiff.Interface.FontSize = 18
	curWithIfaceDiff.Interface.SidebarSessionGroupsUpdatedAtMs = 2000
	baseDiffTS := base
	baseDiffTS.Interface.FontSize = 14
	baseDiffTS.Interface.SidebarSessionGroupsUpdatedAtMs = 1000
	nextComposerTS := baseDiffTS
	nextComposerTS.Interface.SidebarSessionGroupsUpdatedAtMs = 1500
	nextComposerTS.Composer.LastProjectID = "proj-y"
	mergedDiffTS := ReconcileClientMeshProfileSet(curWithIfaceDiff, &baseDiffTS, nextComposerTS)
	if mergedDiffTS.Interface.FontSize != 18 {
		t.Fatalf("expected timestamp-only diff not to overwrite server FontSize=18, got %v", mergedDiffTS.Interface.FontSize)
	}
}

func TestMergeMeshProfilesProtectsSidebarSessionGroups(t *testing.T) {
	t.Parallel()

	// 1a. Older peer (nil groups, ts=0) with newer overall timestamp/revision must not wipe local groups (ts > 0).
	localStamped := kongproto.DefaultMeshProfile()
	localStamped.Revision = 5
	localStamped.UpdatedAtUnixMs = 1000
	localStamped.Interface.SidebarSessionGroups = map[string]string{"s1": "p1"}
	localStamped.Interface.SidebarSessionGroupsUpdatedAtMs = 1000

	legacyPeer := kongproto.DefaultMeshProfile()
	legacyPeer.Revision = 9
	legacyPeer.UpdatedAtUnixMs = 5000
	legacyPeer.Interface.FontSize = 17

	merged1a, changed1a := MergeMeshProfiles(localStamped, legacyPeer)
	if !changed1a || merged1a.Interface.FontSize != 17 {
		t.Fatalf("expected legacyPeer scalar fields to win, changed=%v font=%v", changed1a, merged1a.Interface.FontSize)
	}
	if !maps.Equal(merged1a.Interface.SidebarSessionGroups, localStamped.Interface.SidebarSessionGroups) ||
		merged1a.Interface.SidebarSessionGroupsUpdatedAtMs != 1000 {
		t.Fatalf("legacy peer wiped stamped SidebarSessionGroups: got %+v ts=%d",
			merged1a.Interface.SidebarSessionGroups, merged1a.Interface.SidebarSessionGroupsUpdatedAtMs)
	}

	// 1b. Older peer (nil groups, ts=0) must also not wipe local groups when local ts=0.
	localLegacyTS := kongproto.DefaultMeshProfile()
	localLegacyTS.Revision = 5
	localLegacyTS.UpdatedAtUnixMs = 1000
	localLegacyTS.Interface.SidebarSessionGroups = map[string]string{"s1": "p1"}

	merged1b, changed1b := MergeMeshProfiles(localLegacyTS, legacyPeer)
	if !changed1b || !maps.Equal(merged1b.Interface.SidebarSessionGroups, localLegacyTS.Interface.SidebarSessionGroups) {
		t.Fatalf("legacy peer wiped ts=0 SidebarSessionGroups: changed=%v groups=%+v",
			changed1b, merged1b.Interface.SidebarSessionGroups)
	}

	// 2. Updated peer explicitly clearing the last manual group (ts newer) clears local groups.
	clearPeer := kongproto.DefaultMeshProfile()
	clearPeer.Revision = 4
	clearPeer.UpdatedAtUnixMs = 2000
	clearPeer.Interface.SidebarSessionGroups = nil
	clearPeer.Interface.SidebarSessionGroupsUpdatedAtMs = 2000

	merged2, changed2 := MergeMeshProfiles(localStamped, clearPeer)
	if !changed2 || len(merged2.Interface.SidebarSessionGroups) != 0 || merged2.Interface.SidebarSessionGroupsUpdatedAtMs != 2000 {
		t.Fatalf("expected explicit newer clear to remove groups: changed=%v groups=%+v ts=%d",
			changed2, merged2.Interface.SidebarSessionGroups, merged2.Interface.SidebarSessionGroupsUpdatedAtMs)
	}

	// 3. Older overall incoming profile with newer group timestamp adopts SidebarSessionGroups onto local.
	localNewerUnrelated := kongproto.DefaultMeshProfile()
	localNewerUnrelated.Revision = 20
	localNewerUnrelated.UpdatedAtUnixMs = 9000
	localNewerUnrelated.Interface.FontSize = 18
	localNewerUnrelated.Interface.SidebarSessionGroups = map[string]string{"s1": "p1"}
	localNewerUnrelated.Interface.SidebarSessionGroupsUpdatedAtMs = 1000

	incomingOlderOverall := kongproto.DefaultMeshProfile()
	incomingOlderOverall.Revision = 12
	incomingOlderOverall.UpdatedAtUnixMs = 4000
	incomingOlderOverall.Interface.FontSize = 14
	incomingOlderOverall.Interface.SidebarSessionGroups = map[string]string{"s1": "p1", "s2": "p1"}
	incomingOlderOverall.Interface.SidebarSessionGroupsUpdatedAtMs = 3500

	merged3, changed3 := MergeMeshProfiles(localNewerUnrelated, incomingOlderOverall)
	if !changed3 {
		t.Fatal("expected MergeMeshProfiles to report changed when adopting newer SidebarSessionGroups")
	}
	if merged3.Interface.FontSize != 18 {
		t.Fatalf("expected newer unrelated FontSize=18 to win, got %v", merged3.Interface.FontSize)
	}
	if !maps.Equal(merged3.Interface.SidebarSessionGroups, incomingOlderOverall.Interface.SidebarSessionGroups) ||
		merged3.Interface.SidebarSessionGroupsUpdatedAtMs != 3500 {
		t.Fatalf("expected newer SidebarSessionGroups adopted, got %+v ts=%d",
			merged3.Interface.SidebarSessionGroups, merged3.Interface.SidebarSessionGroupsUpdatedAtMs)
	}
}

func TestNormalizeAndReconcileMeshProfileFixes(t *testing.T) {
	t.Parallel()

	// SessionOverrides strips @host/ prefixes cleanly.
	p := kongproto.DefaultMeshProfile()
	p.Translation.SessionOverrides = map[string]bool{
		"@host:remote/sess-1": true,
		"sess-2":              false,
		"@host:remote/sess-3": false,
		"sess-3":              true,
	}
	NormalizeMeshProfile(&p)
	if !maps.Equal(p.Translation.SessionOverrides, map[string]bool{
		"sess-1": true,
		"sess-2": false,
		"sess-3": true,
	}) {
		t.Fatalf("unexpected normalized SessionOverrides: %+v", p.Translation.SessionOverrides)
	}

	// ReconcileClientMeshProfileSet: same-revision content mismatch still triggers field merge instead of blind clobber.
	cur := kongproto.DefaultMeshProfile()
	cur.Revision = 5
	cur.Interface.FontSize = 18
	cur.Interface.Density = 1
	cur.Interface.SidebarSessionGroups = map[string]string{"s1": "p1"}

	base := kongproto.DefaultMeshProfile()
	base.Revision = 5
	base.Interface.FontSize = 14
	base.Interface.Density = 0

	next := base
	next.Interface.FontSize = 16 // changed by client
	next.Interface.SidebarSessionGroups = map[string]string{"s2": "p2"}

	reconciled := ReconcileClientMeshProfileSet(cur, &base, next)
	if reconciled.Interface.FontSize != 16 {
		t.Fatalf("expected changed FontSize=16 applied, got %v", reconciled.Interface.FontSize)
	}
	if reconciled.Interface.Density != 1 {
		t.Fatalf("expected concurrent scalar Density=1 preserved instead of clobbered, got %d", reconciled.Interface.Density)
	}
	if !maps.Equal(reconciled.Interface.SidebarSessionGroups, map[string]string{"s1": "p1", "s2": "p2"}) {
		t.Fatalf("expected concurrent SidebarSessionGroups merged on same rev divergence, got %+v", reconciled.Interface.SidebarSessionGroups)
	}

	// Custom theme concurrent add/delete reconciliation.
	cur.Themes.Custom = []kongproto.MeshCustomTheme{
		{ID: "custom-a", Data: []byte(`{"id":"custom-a"}`)},
		{ID: "custom-server", Data: []byte(`{"id":"custom-server"}`)},
	}
	base.Themes.Custom = []kongproto.MeshCustomTheme{
		{ID: "custom-a", Data: []byte(`{"id":"custom-a"}`)},
	}
	next.Themes.Custom = nil
	next.Themes.DeletedIDs = map[string]int64{"custom-a": 1900}
	next.Revision = 4
	cur.Revision = 6
	reconciledThemes := ReconcileClientMeshProfileSet(cur, &base, next)
	if len(reconciledThemes.Themes.Custom) != 1 || reconciledThemes.Themes.Custom[0].ID != "custom-server" {
		t.Fatalf("expected concurrent custom-server theme kept and custom-a deleted, got %+v", reconciledThemes.Themes.Custom)
	}
	if reconciledThemes.Themes.DeletedIDs["custom-a"] != 1900 {
		t.Fatalf("expected DeletedIDs preserved, got %+v", reconciledThemes.Themes.DeletedIDs)
	}
}

func TestMergeMeshProfilesTranslationTombstonesRemoteDesktopComposerAndMobileMaterial(t *testing.T) {
	t.Parallel()

	// Explicit newer disable of Translation must NOT be resurrected by older peer.
	local := kongproto.DefaultMeshProfile()
	local.Revision = 10
	local.UpdatedAtUnixMs = 1000
	local.Translation.Enabled = true
	local.Translation.UpdatedAtMs = 1000
	local.Composer.Projects = map[string]kongproto.MeshComposerProjectSelection{
		"proj-local": {Engine: "codex"},
	}
	mobMat := 1
	local.Interface.MobileMaterial = &mobMat

	explicitOff := kongproto.DefaultMeshProfile()
	explicitOff.Revision = 8
	explicitOff.UpdatedAtUnixMs = 2000
	explicitOff.Translation.Enabled = false
	explicitOff.Translation.UpdatedAtMs = 2000
	explicitOff.Composer.Projects = map[string]kongproto.MeshComposerProjectSelection{
		"proj-remote": {Engine: "claude"},
	}

	merged, changed := MergeMeshProfiles(local, explicitOff)
	if !changed || merged.Translation.Enabled || merged.Translation.UpdatedAtMs != 2000 {
		t.Fatalf("expected newer explicit disable to stick without resurrection, changed=%v tr=%+v", changed, merged.Translation)
	}
	if len(merged.Composer.Projects) != 2 || merged.Composer.Projects["proj-local"].Engine != "codex" || merged.Composer.Projects["proj-remote"].Engine != "claude" {
		t.Fatalf("expected Composer.Projects union merged across peers, got %+v", merged.Composer.Projects)
	}
	if merged.Interface.MobileMaterial == nil || *merged.Interface.MobileMaterial != 1 {
		t.Fatalf("expected legacy peer without MobileMaterial not to wipe mobile material, got %v", merged.Interface.MobileMaterial)
	}

	// SourceLang / TargetLang change with equal timestamps sets changed=true.
	langA := kongproto.DefaultMeshProfile()
	langA.Revision = 5
	langA.UpdatedAtUnixMs = 5000
	langA.Translation.SourceLang = "zh-CN"
	langA.Translation.TargetLang = "en"
	langB := langA
	langB.Revision = 4
	langB.UpdatedAtUnixMs = 4000
	langB.Translation.UpdatedAtMs = 6000
	langB.Translation.TargetLang = "ja"
	mergedLang, changedLang := MergeMeshProfiles(langA, langB)
	if !changedLang || mergedLang.Translation.TargetLang != "ja" {
		t.Fatalf("expected newer Translation TargetLang adopted and flagged changed, changed=%v lang=%q", changedLang, mergedLang.Translation.TargetLang)
	}

	// Legacy 0.2.44 peer cannot wipe 0.2.45+ RemoteDesktop fields.
	rdLocal := kongproto.DefaultMeshProfile()
	rdLocal.Revision = 10
	rdLocal.UpdatedAtUnixMs = 1000
	rdLocal.RemoteDesktop = kongproto.MeshRemoteDesktopConfig{
		CloseWindowAction:     "pip",
		KeepBackgroundFullFPS: true,
		AutoPiPOnMinimize:     true,
		UpdatedAtMs:           1500,
	}
	rdLegacy := kongproto.DefaultMeshProfile()
	rdLegacy.Revision = 20
	rdLegacy.UpdatedAtUnixMs = 5000
	mergedRD, changedRD := MergeMeshProfiles(rdLocal, rdLegacy)
	if !changedRD || mergedRD.RemoteDesktop.CloseWindowAction != "pip" || !mergedRD.RemoteDesktop.KeepBackgroundFullFPS || !mergedRD.RemoteDesktop.AutoPiPOnMinimize {
		t.Fatalf("expected 0.2.44 peer not to wipe RemoteDesktop fields, changed=%v rd=%+v", changedRD, mergedRD.RemoteDesktop)
	}

	// Tombstone with same length but different key sets changed=true.
	delA := kongproto.DefaultMeshProfile()
	delA.Revision = 10
	delA.UpdatedAtUnixMs = 5000
	delA.Themes.DeletedIDs = map[string]int64{"custom-1": 1000}
	delB := kongproto.DefaultMeshProfile()
	delB.Revision = 9
	delB.UpdatedAtUnixMs = 4000
	delB.Themes.DeletedIDs = map[string]int64{"custom-2": 2000}
	mergedDel, changedDel := MergeMeshProfiles(delA, delB)
	if !changedDel || len(mergedDel.Themes.DeletedIDs) != 2 {
		t.Fatalf("expected tombstone union with equal/different keys to report changed, changed=%v del=%+v", changedDel, mergedDel.Themes.DeletedIDs)
	}
}
