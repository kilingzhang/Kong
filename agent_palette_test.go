package main

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
)

func TestQuickPaletteHidesSettledAndArchivedSessions(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(motionOff)
	project := agentsvc.Project{ID: "focused", Name: "Focused Project", RootPath: t.TempDir()}
	other := agentsvc.Project{ID: "other", Name: "Other Project", RootPath: t.TempDir()}
	now := time.Now().UnixMilli()
	open := agentsvc.Session{ID: "open", ProjectID: other.ID, Title: "Review cache metrics", Status: "idle"}
	settled := agentsvc.Session{ID: "settled", ProjectID: project.ID, Title: "Resolved cache warnings", Status: "idle", SettledAt: &now}
	archived := agentsvc.Session{ID: "archived", ProjectID: project.ID, Title: "Retired cache experiment", Status: "idle", ArchivedAt: &now}
	snapshot := agentsvc.IndexSnapshot{
		Projects:         []agentsvc.Project{project, other},
		Sessions:         []agentsvc.Session{open, settled},
		ArchivedSessions: []agentsvc.Session{archived},
	}
	a.applyAgentIndex(snapshot)
	a.agent.sidebarSearch.projectFilterIDs[project.ID] = true
	for _, sess := range []agentsvc.Session{settled, archived} {
		id := sess.ID + "-terminal"
		a.term.sessionLayouts[sessionPaneOwnerKey(sess.ID, "", "")] = &sessionPaneLayout{
			Blocks: map[string]*UIBlock{
				id: {ID: id, Kind: blockKindTerminal, AgentSessionID: sess.ID, TerminalCwd: filepath.Join(project.RootPath, id)},
			},
		}
	}

	tt := newTester(t, a)
	assertOption := func(title string, want bool) {
		t.Helper()
		if _, got := tt.AccessByRole(ui.RoleOption, title); got != want {
			t.Errorf("palette option %q present = %v, want %v", title, got, want)
		}
	}
	search := func(query string) {
		tt.Key(ui.Super, ui.KeyA)
		tt.Type(query)
		tt.Frame()
	}

	tt.Key(ui.Super, ui.KeyK)
	tt.Frame()
	assertOption(open.Title, true)
	for _, sess := range []agentsvc.Session{settled, archived} {
		assertOption(sess.Title, false)
		assertOption(sess.ID+"-terminal", false)
	}

	for _, sess := range []agentsvc.Session{settled, archived} {
		search(sess.Title)
		if !tt.HasText(a.msg().PaletteNoMatches()) {
			t.Errorf("search for %q should have no matches, got %v", sess.Title, tt.Texts())
		}
	}
	search(open.Title)
	assertOption(open.Title, true)

	settled.SettledAt = nil
	archived.ArchivedAt = nil
	snapshot.Sessions = []agentsvc.Session{open, settled, archived}
	snapshot.ArchivedSessions = nil
	a.applyAgentIndex(snapshot)
	for _, sess := range []agentsvc.Session{settled, archived} {
		search(sess.Title)
		assertOption(sess.Title, true)
		assertOption(sess.ID+"-terminal", true)
	}
}
