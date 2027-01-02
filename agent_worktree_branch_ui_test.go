package main

import (
	"errors"
	"image/png"
	"kong/internal/agentproto"
	worktreeui "kong/internal/ui/chat/worktree"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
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

	tt := newClockTester(t, func() {
		c := ui.Current()
		theme := c.Theme()
		p := a.previewPalette(theme.Dark)
		tones := a.agentChatTones(theme, p)
		surf := a.agentSurfaces(theme, p)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas), s.Padding(16)).Children(func() {
			anchor := ui.Box().Key("anchor").Style(s.Width(140), s.Height(26))
			a.threadDetails().RenderBranchPickerPopover(threaddetails.BranchPickerArgs{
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

// TestBranchPickerKeepsItsListWhileSwitching checks that the branches stay in
// place, out of reach, while one of them is checked out or the list is read
// again, instead of making the popover collapse to a line and grow back.
func TestBranchPickerKeepsItsListWhileSwitching(t *testing.T) {
	a := newApp()
	a.motion = int(kit.MotionOff)
	tx := locales.In("en")
	blk := &UIBlock{ID: "blk-busy"}
	td := a.paneTD(blk.ID, true)
	td.tdMenusA.BranchMenuOpen = true
	td.wsGitA.BranchesRoot = "/tmp/repo"
	for _, name := range []string{"main", "feat/one", "feat/two", "feat/three", "fix/four"} {
		td.wsGitA.Branches = append(td.wsGitA.Branches, kongrpc.FSGitBranchItem{Name: name, Current: name == "main"})
	}
	td.wsGitA.Branches = append(td.wsGitA.Branches, kongrpc.FSGitBranchItem{Name: "origin/release", Remote: true})

	tt := newClockTester(t, func() {
		c := ui.Current()
		theme := c.Theme()
		p := a.previewPalette(theme.Dark)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas), s.Padding(16)).Children(func() {
			anchor := ui.Box().Key("anchor").Style(s.Width(140), s.Height(26))
			a.threadDetails().RenderBranchPickerPopover(threaddetails.BranchPickerArgs{
				Theme: theme, Palette: p, Tones: a.agentChatTones(theme, p), Surface: a.agentSurfaces(theme, p), Tx: tx,
				Block: tdBlockRef(blk), State: td.tdState(), SID: localServerID, Root: "/tmp/repo",
				Summary: kongrpc.FSGitSummaryOutput{IsRepo: true, Branch: "main", DefaultBranch: "main"},
			}, anchor)
		})
	}, 420, 560)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	tt.Frame()

	for _, wait := range []struct {
		name, notice string
		set          func(bool)
	}{
		{"switching", tx.WorkspaceSwitchingBranch(), func(on bool) { td.wsGitA.CheckoutBusy = on }},
		{"reading again", tx.GitChangesLoading(), func(on bool) { td.wsGitA.BranchesLoading = on }},
	} {
		last, ok := tt.Find(tx.TdBranchStartFromRemote())
		if !ok {
			t.Fatalf("no list to begin with: %v", tt.Texts())
		}
		wait.set(true)
		tt.Frame()
		tt.Advance(time.Second)
		if dir := os.Getenv("KONG_BRANCH_WAIT_DIR"); dir != "" {
			f, err := os.Create(filepath.Join(dir, "branch-"+strings.ReplaceAll(wait.name, " ", "-")+".png"))
			if err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(png.Encode(f, tt.Image()), f.Close()); err != nil {
				t.Fatal(err)
			}
		}
		if !tt.HasText(wait.notice) || !tt.HasText("feat/one") {
			t.Fatalf("%s: want the notice over the branches: %v", wait.name, tt.Texts())
		}
		if now, ok := tt.Find(tx.TdBranchStartFromRemote()); !ok || now != last {
			t.Fatalf("%s: the end of the list moved from %v to %v", wait.name, last, now)
		}
		row, _ := tt.Find("feat/two")
		tt.ClickAt(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
		tt.Frame()
		if td.wsGitA.BranchHold != "" {
			t.Fatalf("%s: a branch could be picked meanwhile", wait.name)
		}
		wait.set(false)
		tt.Frame()
		if tt.HasText(wait.notice) {
			t.Fatalf("%s: the notice stayed", wait.name)
		}
	}
}

// TestBranchPickerSaysWhyItHasNoBranches checks that a failed read of the
// branches is told, instead of being asked again in every frame.
func TestBranchPickerSaysWhyItHasNoBranches(t *testing.T) {
	a := newApp()
	a.motion = int(kit.MotionOff)
	tx := locales.In("en")
	blk := &UIBlock{ID: "blk-err"}
	td := a.paneTD(blk.ID, true)
	td.tdMenusA.BranchMenuOpen = true
	td.wsGitA.BranchesErr = "not a repository any more"
	tt := newClockTester(t, func() {
		c := ui.Current()
		theme := c.Theme()
		p := a.previewPalette(theme.Dark)
		anchor := ui.Box().Key("anchor").Style(s.Width(140), s.Height(26))
		a.threadDetails().RenderBranchPickerPopover(threaddetails.BranchPickerArgs{
			Theme: theme, Palette: p, Tones: a.agentChatTones(theme, p), Surface: a.agentSurfaces(theme, p), Tx: tx,
			Block: tdBlockRef(blk), State: td.tdState(), SID: localServerID, Root: "/tmp/repo",
		}, anchor)
	}, 420, 420)
	tt.Frame()
	if td.wsGitA.BranchesLoading || !tt.HasText("not a repository any more") {
		t.Fatalf("loading=%v, texts=%v", td.wsGitA.BranchesLoading, tt.Texts())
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

	tt := newClockTester(t, func() {
		c := ui.Current()
		theme := c.Theme()
		p := a.previewPalette(theme.Dark)
		tones := a.agentChatTones(theme, p)
		surf := a.agentSurfaces(theme, p)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas)).Children(func() {
			a.worktreeUI().RenderOrphanDeleteModal(theme, p, kit.AgentTones(tones), surf, tx)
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
