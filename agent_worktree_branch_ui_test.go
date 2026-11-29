package main

import (
	"kong/internal/agentproto"
	worktreeui "kong/internal/ui/chat/worktree"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	threaddetails "kong/internal/ui/threaddetails"
	"kong/locales"
)

func TestBranchPickerWorktreeBadgesReuseAndPRCheckoutUI(t *testing.T) {
	a := newApp()
	a.motion = int(kit.MotionOff)
	tx := locales.In("en")

	proj := agentproto.Project{ID: "p1", Name: "Kong", RootPath: "/tmp/repo"}
	sess := agentproto.Session{ID: "s1", ProjectID: "p1", Status: "running", Branch: "main"}
	a.chatCtrl().State.Index.Projects = []agentproto.Project{proj}
	a.chatCtrl().State.Index.Sessions = []agentproto.Session{sess}

	var (
		prCheckoutRef string
		reusedWTPath  string
	)
	a.chatCtrl().State.WtPrefsA.ActionHooks = &worktreeui.ActionHooks{
		OnCheckoutPR:    func(ref string) { prCheckoutRef = ref },
		OnReuseWorktree: func(wtPath, branch string) { reusedWTPath = wtPath + "@" + branch },
	}

	blk := &UIBlock{ID: "blk-br", ProjectID: proj.ID, SessionID: sess.ID}
	td := a.paneTD(blk.ID, true)
	td.tdMenusA.BranchMenuOpen = true
	td.wsGitA.BranchesRoot = proj.RootPath
	td.wsGitA.Branches = []kongrpc.FSGitBranchItem{
		{Name: "main", Current: true, IsDefault: true, WorktreePath: "/tmp/repo"},
		{Name: "feat/other-wt", WorktreePath: "/tmp/wt/kong/feat-other"},
		{Name: "origin/release", Remote: true},
	}

	sum := kongrpc.FSGitSummaryOutput{IsRepo: true, Branch: "main", DefaultBranch: "main"}

	tt := ui.NewTester(func(c *ui.Context) {
		theme := c.Theme()
		p := a.previewPalette(theme.Dark)
		tones := a.agentChatTones(theme, p)
		surf := a.agentSurfaces(theme, p)
		ui.Column(c).Fill().Background(p.Canvas).Padding(16).Children(func() {
			anchor := ui.Box(c.Key("anchor")).Size(140, 26)
			a.threadDetails().RenderBranchPickerPopover(c, threaddetails.BranchPickerArgs{
				Theme: theme, Palette: p, Tones: tones, Surface: surf, Tx: tx,
				Block: tdBlockRef(blk), State: td.tdState(), SID: localServerID, Root: proj.RootPath, Summary: sum,
			}, anchor)
		})
	}, 420, 420)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})

	// 1. Verify current, default, worktree, and remote badges render.
	for _, want := range []string{tx.WtBadgeCurrent(), tx.WtBadgeDefault(), tx.WtBadgeWorktree(), tx.WtBadgeRemote()} {
		if !tt.HasText(want) {
			t.Fatalf("expected badge %q in branch picker (texts=%v)", want, tt.Texts())
		}
	}

	// 2. Clicking worktree branch while session has active turn blocks with toast (does NOT reuse).
	a.shell().Toasts.Pending = nil
	clickButtonLabel(t, tt, "feat/other-wt")
	if reusedWTPath != "" {
		t.Fatalf("expected active turn to block worktree reuse, got %q", reusedWTPath)
	}
	if len(a.shell().Toasts.Pending) == 0 {
		t.Fatalf("expected active-turn block toast when clicking worktree branch")
	}

	// 3. Once session is idle, clicking worktree branch reuses that worktree.
	a.chatCtrl().State.Index.Sessions[0].Status = "idle"
	tt.Frame()
	clickButtonLabel(t, tt, "feat/other-wt")
	if reusedWTPath != "/tmp/wt/kong/feat-other@feat/other-wt" {
		t.Fatalf("expected worktree reuse callback, got %q", reusedWTPath)
	}

	// 4. Typing a PR reference (#42 or GitHub URL) reveals "Checkout PR #42 in worktree" row.
	td.tdMenusA.BranchMenuOpen = true
	td.wsGitA.BranchQuery = "https://github.com/acme/kong/pull/42"
	tt.Frame()
	prLabel := tx.WtBranchCheckoutPRFmt("42")
	if !tt.HasText(prLabel) {
		t.Fatalf("expected PR checkout row %q (texts=%v)", prLabel, tt.Texts())
	}
	clickButtonLabel(t, tt, prLabel)
	if prCheckoutRef != "https://github.com/acme/kong/pull/42" {
		t.Fatalf("expected onCheckoutPR called with URL, got %q", prCheckoutRef)
	}

	// 5. Sidebar worktree display helper returns worktree dir basename/branch label.
	lbl := worktreeui.SidebarSessionLabel(agentproto.Session{
		WorktreePath: "/tmp/wt/kong/feat-abc-1234",
		Branch:       "feat/abc",
	})
	if lbl == "" {
		t.Fatalf("expected non-empty sidebar worktree label")
	}
}

func TestOrphanWorktreeDeleteConfirmationUI(t *testing.T) {
	a := newApp()
	a.motion = int(kit.MotionOff)
	tx := locales.In("en")

	proj := agentproto.Project{ID: "p1", Name: "Kong", RootPath: "/tmp/repo"}
	sess1 := agentproto.Session{ID: "s1", ProjectID: "p1", WorktreePath: "/tmp/wt/kong/feat-a", Branch: "feat/a"}
	sess2 := agentproto.Session{ID: "s2", ProjectID: "p1", WorktreePath: "/tmp/wt/kong/feat-a", Branch: "feat/a"}
	a.chatCtrl().State.Index.Projects = []agentproto.Project{proj}
	a.chatCtrl().State.Index.Sessions = []agentproto.Session{sess1, sess2}

	var deletedSession string
	var removedWorktree string
	a.chatCtrl().State.WtPrefsA.ActionHooks = &worktreeui.ActionHooks{
		OnDeleteSession: func(sid string) { deletedSession = sid },
		OnRemoveWorktree: func(wtPath string, force bool) {
			if force {
				removedWorktree = wtPath
			}
		},
	}

	// 1. Shared worktree (2 occupants): skips confirmation modal and deletes session directly.
	a.worktreeUI().RequestDeleteWithCheck(sess1.ID)
	if a.chatCtrl().State.MediaModals.OrphanWTConfirm.Open {
		t.Fatalf("expected shared worktree to skip orphan confirmation modal")
	}
	if deletedSession != sess1.ID {
		t.Fatalf("expected direct delete of %s, got %q", sess1.ID, deletedSession)
	}

	// 2. Last occupant + worktreeOnDelete=true: skips modal (backend auto-cleans).
	a.chatCtrl().State.Index.Sessions = []agentproto.Session{sess1}
	settings := agentproto.DefaultWorktreeSettings()
	settings.Cleanup.WorktreeOnDelete = true
	a.chatCtrl().State.WtPrefsA.Settings = &settings
	deletedSession = ""
	a.worktreeUI().RequestDeleteWithCheck(sess1.ID)
	if a.chatCtrl().State.MediaModals.OrphanWTConfirm.Open {
		t.Fatalf("expected worktreeOnDelete=true to skip orphan confirmation modal")
	}
	if deletedSession != sess1.ID {
		t.Fatalf("expected direct delete when worktreeOnDelete=true")
	}

	// 3. Last occupant + worktreeOnDelete=false: opens destructive orphan confirmation modal!
	settings.Cleanup.WorktreeOnDelete = false
	a.chatCtrl().State.WtPrefsA.Settings = &settings
	deletedSession = ""
	a.worktreeUI().RequestDeleteWithCheck(sess1.ID)
	if !a.chatCtrl().State.MediaModals.OrphanWTConfirm.Open {
		t.Fatalf("expected orphan worktree confirmation modal to open")
	}

	tt := ui.NewTester(func(c *ui.Context) {
		theme := c.Theme()
		p := a.previewPalette(theme.Dark)
		tones := a.agentChatTones(theme, p)
		surf := a.agentSurfaces(theme, p)
		ui.Column(c).Fill().Background(p.Canvas).Children(func() {
			a.worktreeUI().RenderOrphanDeleteModal(c, theme, p, kit.AgentTones(tones), surf, tx)
		})
	}, 600, 400)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})

	if !tt.HasText(tx.WtOrphanDeleteTitle()) {
		t.Fatalf("expected orphan delete title %q", tx.WtOrphanDeleteTitle())
	}
	clickButtonLabel(t, tt, tx.WtOrphanDeleteConfirm())
	if deletedSession != sess1.ID || removedWorktree != sess1.WorktreePath {
		t.Fatalf("expected session delete + force worktree remove, got sess=%q wt=%q", deletedSession, removedWorktree)
	}
	if a.chatCtrl().State.MediaModals.OrphanWTConfirm.Open {
		t.Fatalf("expected modal closed after confirm")
	}
}
