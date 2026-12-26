package worktree

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

type stubHost struct {
	draft       DraftState
	orphan      OrphanConfirm
	sessions    []agentproto.Session
	projects    map[string]agentproto.Project
	groups      map[string]string
	archivedIDs []string
	removedWTs  []string
}

func (s *stubHost) LocalServerID() string { return "local" }
func (s *stubHost) SplitServerEntityID(id string) (string, string) {
	return "local", id
}
func (s *stubHost) DraftState() *DraftState           { return &s.draft }
func (s *stubHost) OrphanConfirm() *OrphanConfirm     { return &s.orphan }
func (s *stubHost) SelectedRepos(string) []string     { return nil }
func (s *stubHost) SetSelectedRepos(string, []string) {}
func (s *stubHost) FindSession(id string) (agentproto.Session, bool) {
	for _, sess := range s.sessions {
		if sess.ID == id {
			return sess, true
		}
	}
	return agentproto.Session{}, false
}
func (s *stubHost) FindSessionAny(id string) (agentproto.Session, bool) { return s.FindSession(id) }
func (s *stubHost) AllSessions() ([]agentproto.Session, []agentproto.Session) {
	return s.sessions, nil
}
func (s *stubHost) SidebarSessionGroups() map[string]string { return s.groups }
func (s *stubHost) FindProject(id string) (agentproto.Project, bool) {
	if s.projects != nil {
		p, ok := s.projects[id]
		return p, ok
	}
	return agentproto.Project{}, false
}
func (s *stubHost) PaneBranches(string, string) BranchList                   { return BranchList{} }
func (s *stubHost) OpenBranchesPopover(*ui.Context, string)                  {}
func (s *stubHost) LoadBranches(string, string)                              {}
func (s *stubHost) OnCheckoutPRResult(string, string, string, string, error) {}
func (s *stubHost) OnRebindPane(string, string, string)                      {}
func (s *stubHost) RestoreSetupDraft(string, string, []string)               {}
func (s *stubHost) ActivateOrOpenTerminalByID(string)                        {}
func (s *stubHost) ArchiveSession(id string)                                 { s.archivedIDs = append(s.archivedIDs, id) }
func (s *stubHost) ArchiveSessions(ids []string)                             { s.archivedIDs = append(s.archivedIDs, ids...) }
func (s *stubHost) DeleteSession(string)                                     {}
func (s *stubHost) CallAgentRPCWithGeneration(context.Context, string, string, any, any) error {
	return nil
}
func (s *stubHost) BeginSettingsFetch() bool                                      { return false }
func (s *stubHost) EndSettingsFetch()                                             {}
func (s *stubHost) SyncHydratedWorktreeDraft(string, agentproto.WorktreeSettings) {}
func (s *stubHost) RunOnMain(fn func())                                           { fn() }
func (s *stubHost) MonoFontFamily() string                                        { return "Menlo" }
func (s *stubHost) MotionDisabled(*ui.Context) bool                               { return true }
func (s *stubHost) TouchHapticSelection(*ui.Context)                              {}
func (s *stubHost) Msg() locales.Messages                                         { return locales.In("en") }
func (s *stubHost) QueueToast(string, string, string)                             {}
func (s *stubHost) QueueErrorToast(error)                                         {}
func (s *stubHost) ConfigureAdaptiveDialog(*ui.Context, ui.Element, ui.Element, float32) bool {
	return false
}
func (s *stubHost) StyleAdaptiveDialogPanel(*ui.Context, ui.Element, AdaptivePanelOpts) {}
func (s *stubHost) BindAdaptiveSheetGesture(*ui.Context, ui.Element, ui.Element, kit.AdaptiveSheetGestureOpts) bool {
	return false
}
func (s *stubHost) InvalidateAllWindows() {}

func TestPickerEffectiveStrategy(t *testing.T) {
	resolved := agentproto.ResolvedWorktreeSettings{NewWorktreesStartFromOrigin: true}
	var nilPS *PickerState
	if got := nilPS.EffectiveStrategy(resolved).Type; got != agentproto.WorkspaceStrategyLocal {
		t.Fatalf("nil picker expected local, got %q", got)
	}
	wantFalse := false
	ps := &PickerState{
		Mode:            agentproto.WorkspaceStrategyWorktree,
		BaseBranch:      " develop ",
		StartFromRemote: &wantFalse,
		SelectedRepos:   []string{"repo-a"},
	}
	got := ps.EffectiveStrategy(resolved)
	if got.Type != agentproto.WorkspaceStrategyWorktree || got.BaseRef != "develop" || got.StartFromOrigin {
		t.Fatalf("unexpected worktree strategy: %+v", got)
	}
	psExisting := &PickerState{
		Mode:           agentproto.WorkspaceStrategyExistingWorktree,
		ExistingPath:   " /tmp/wt/feat ",
		ExistingBranch: " feat ",
	}
	gotEx := psExisting.EffectiveStrategy(resolved)
	if gotEx.WorktreePath != "/tmp/wt/feat" || gotEx.Branch != "feat" {
		t.Fatalf("unexpected existing strategy: %+v", gotEx)
	}
}

func TestWorktreePureHelpersAndProjectOverrides(t *testing.T) {
	if lbl := SidebarSessionLabel(agentproto.Session{WorktreePath: "/tmp/wt/feat-a", Branch: "feat/a"}); lbl != "feat-a · feat/a" {
		t.Fatalf("unexpected sidebar label %q", lbl)
	}
	now := time.UnixMilli(65_000)
	if el := FormatElapsed(500, 900, now); el != "400ms" {
		t.Fatalf("expected 400ms, got %q", el)
	}
	if el := FormatElapsed(1_000, 0, now); el != "1m4s" {
		t.Fatalf("expected 1m4s, got %q", el)
	}
	tx := locales.In("en")
	if SetupStageLabel(tx, agentproto.WorktreeSetupStageFetch) != tx.WtSetupStageFetch() {
		t.Fatalf("stage label mismatch")
	}

	h := &stubHost{}
	ctrl := NewController(h)
	settings := agentproto.DefaultWorktreeSettings()
	prefix := "ov/"
	settings.ProjectOverrides = map[string]agentproto.ProjectWorktreeOverride{
		"p1": {
			BranchNamePrefix: &prefix,
			CleanupMode:      agentproto.WorktreeCleanupModeOff,
		},
	}
	h.draft.Settings = &settings
	res := ctrl.ResolvedSettingsForProject("p1")
	if res.BranchNamePrefix != "ov/" {
		t.Fatalf("expected override prefix, got %q", res.BranchNamePrefix)
	}
	ctrl.RecordLastForProject("p1", "/tmp/wt/one", "feat/one")
	ch, ok := ctrl.LastForProject("p1")
	if !ok || ch.Path != "/tmp/wt/one" || ch.Branch != "feat/one" {
		t.Fatalf("unexpected last choice: %+v ok=%v", ch, ok)
	}
}

func TestBaseRowsPutTheCurrentBranchFirstAndFilter(t *testing.T) {
	branches := []kongrpc.FSGitBranchItem{{Name: "feat/new"}, {Name: "main", IsDefault: true}, {Name: "fix/old"}}
	prev := &LastChoice{Path: "/wt/feat-prev", Branch: "feat/prev"}
	names := func(rows []baseRow) string {
		var out []string
		for _, r := range rows {
			if r.previous != nil {
				out = append(out, "prev:"+r.previous.label())
				continue
			}
			out = append(out, r.branch.Name)
		}
		return strings.Join(out, " ")
	}
	if got := names(baseRows(prev, branches, "main", "")); got != "main feat/new fix/old prev:feat/prev" {
		t.Fatalf("all rows: %s", got)
	}
	if got := names(baseRows(prev, branches, "main", " FEAT")); got != "feat/new prev:feat/prev" {
		t.Fatalf("rows matching feat: %s", got)
	}
	if rows := baseRows(nil, nil, "main", ""); len(rows) != 1 || !rows[0].branch.Current {
		t.Fatalf("before the branches load: %+v", rows)
	}
}

func TestPickerStateDropsChoicesOfAnotherProject(t *testing.T) {
	ps := &PickerState{}
	ps.UseProject("p1")
	ps.Mode, ps.ExistingPath, ps.BaseBranch = agentproto.WorkspaceStrategyExistingWorktree, "/wt/one", "feat/one"
	ps.UseProject("p1")
	if ps.ExistingPath != "/wt/one" {
		t.Fatalf("same project lost its choice: %+v", ps)
	}
	ps.UseProject("p2")
	if ps.Mode != "" || ps.ExistingPath != "" || ps.BaseBranch != "" {
		t.Fatalf("another project kept the choice: %+v", ps)
	}
}
