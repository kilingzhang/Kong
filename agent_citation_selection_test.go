package main

import (
	chat "kong/internal/ui/chat"
	"image/png"
	"kong/internal/citation"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/testpreview"
)

func TestAgentCitationToolbarInsertsLink(t *testing.T) {
	t.Run("light", func(t *testing.T) { testAgentCitationToolbarInsertsLink(t, "en", false, "") })
	t.Run("dark", func(t *testing.T) { testAgentCitationToolbarInsertsLink(t, "zh-Hans", true, "") })
	t.Run("orchard", func(t *testing.T) { testAgentCitationToolbarInsertsLink(t, "en", false, "sage-morning") })
}

func testAgentCitationToolbarInsertsLink(t *testing.T, language string, dark bool, lightTheme string) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = language
	snapshot := language
	if lightTheme != "" {
		a.prefs.Themes.LightID = lightTheme
		snapshot += "-" + lightTheme
	}
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("kong-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Citation", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	tt.SetDark(dark)
	if os.Getenv("KONG_RENDER_DIR") != "" {
		tt.SetScale(2)
	}
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Explain this."},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "Alpha beta gamma delta epsilon zeta eta theta."},
	}
	sv.ContentSeq++
	tt.Frame()

	var bounds ui.Rect
	found := false
	for _, info := range tt.AccessAll() {
		if strings.Contains(info.Name, "Alpha beta gamma") {
			bounds, found = info.Bounds, true
			break
		}
	}
	if !found {
		var names []string
		for _, info := range tt.AccessAll() {
			if info.Name != "" {
				names = append(names, info.Name)
			}
		}
		t.Fatalf("assistant text not found in access tree: %v", names)
	}
	tt.Press(bounds.X+40, bounds.Y+bounds.H/2)
	tt.Move(bounds.X+bounds.W*0.55, bounds.Y+bounds.H/2)
	tt.Release(bounds.X+bounds.W*0.55, bounds.Y+bounds.H/2)
	tt.Frame()

	blockID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.Panes[blockID]
	sel := chat.CitationSelectionFor(pv)
	if sel == nil {
		t.Fatal("selection did not produce a citation")
	}
	if sel.Citation.MessageID != "a1" {
		t.Fatalf("citation source: %#v", sel.Citation)
	}
	if sel.Citation.Start <= 0 || string([]rune(sv.Items[1].Text)[sel.Citation.Start:sel.Citation.End]) != sel.Citation.Text {
		t.Fatalf("selected range does not match source: %#v", sel.Citation)
	}
	wantLabel := citation.Label(sel.Citation)
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentCiteSelection()); !ok {
		t.Fatal("Cite button did not appear")
	}
	saveCitationSnapshot(t, tt, "selection-"+snapshot)
	testSelectionCopyAndSearch(t, a, tt, snapshot)
	click(t, tt, a.msg().AgentCiteSelection())
	tt.Frame()
	tt.Frame()
	if !strings.Contains(pv.Draft, "[Assistant quote](kong-citation://v1/") {
		t.Fatalf("composer draft has no citation link: %q", pv.Draft)
	}
	if chat.CitationSelectionFor(pv) != nil || len(tt.SelectedTexts(pv.MdLayout.ChatColID)) != 0 {
		t.Fatal("citation selection remained after inserting it")
	}
	if _, ok := tt.AccessByRole(ui.RolePopup, a.msg().AgentCitationComment()); !ok {
		t.Fatal("Cite did not open the comment popover")
	}
	if !tt.Focused(a.msg().AgentCitationComment()) {
		t.Fatal("comment did not receive keyboard focus")
	}
	saveCitationSnapshot(t, tt, "comment-"+snapshot)
	click(t, tt, a.msg().AgentCitationSave())
	tt.Frame()
	if !hasAccessContaining(tt, wantLabel) {
		t.Fatalf("composer citation chip %q did not render", wantLabel)
	}
	if len(pv.Citations.ComposerCitationRects) == 0 {
		t.Fatal("inline citation chip did not render")
	}
	// composerCitationRects are input-local; click the accessible link itself
	// so the test is independent of the composer's window position.
	link, ok := tt.AccessByRole(ui.RoleLink, wantLabel)
	if !ok {
		t.Fatalf("composer citation chip %q has no clickable link", wantLabel)
	}
	tt.ClickAt(link.Bounds.X+min(link.Bounds.W/2, 40), link.Bounds.Y+link.Bounds.H/2)
	tt.Frame()
	if pv.Citations.CitationHighlight.MessageID != "a1" {
		t.Fatalf("inline citation chip did not reveal its source: %#v", pv.Citations.CitationHighlight)
	}
	tt.Advance(325 * time.Millisecond)
	saveCitationSnapshot(t, tt, "inline-"+snapshot)
	tt.Advance(3 * time.Second)
}

// testSelectionCopyAndSearch drives Copy and Search beside a live selection,
// which both must leave in place.
func testSelectionCopyAndSearch(t *testing.T, a *app, tt *testpreview.Tester, snapshot string) {
	t.Helper()
	// Message footers have their own Copy; the toolbar's shares Cite's row.
	press := func(label string) bool {
		cite, _ := tt.AccessByRole(ui.RoleButton, a.msg().AgentCiteSelection())
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && info.Name == label && info.Bounds.Y == cite.Bounds.Y {
				tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
				tt.Frame()
				return true
			}
		}
		return false
	}
	tt.Command("copy")
	want := tt.Clipboard()
	if want == "" {
		t.Fatal("the copy command put nothing on the clipboard")
	}
	tt.SetClipboard("")
	if !press(a.msg().ChatSelectionCopy()) {
		t.Fatal("Copy did not appear in the selection toolbar")
	}
	if got := tt.Clipboard(); got != want {
		t.Fatalf("Copy put %q on the clipboard, the shortcut puts %q", got, want)
	}
	saveCitationSnapshot(t, tt, "copied-"+snapshot)
	// The bar leaves the focus with the text, so the highlight stays and the
	// shortcut still copies it.
	tt.SetClipboard("")
	tt.Command("copy")
	if got := tt.Clipboard(); got != want {
		t.Fatalf("after pressing Copy the shortcut puts %q, want %q", got, want)
	}
	if !press(a.msg().ChatSelectionCopied()) {
		t.Fatal("Copy did not confirm")
	}
	tt.Advance(2 * time.Second)
	if !press(a.msg().ChatSelectionSearch()) {
		t.Fatal("Search did not appear in the selection toolbar")
	}
	opened := tt.OpenedURLs()
	if len(opened) != 1 || opened[0] != "https://www.google.com/search?q="+url.QueryEscape(strings.TrimSpace(want)) {
		t.Fatalf("Search opened %q for %q", opened, want)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().ChatSelectionCopy()); !ok {
		t.Fatal("the Copy confirmation did not expire")
	}
}

func saveCitationSnapshot(t *testing.T, tt *testpreview.Tester, name string) {
	t.Helper()
	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "citation-"+name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAgentCitationCommentEditing(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("kong-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Citation comment", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Explain this."},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "Alpha beta gamma delta epsilon zeta eta theta."},
	}
	sv.ContentSeq++
	tt.Frame()

	var bounds ui.Rect
	found := false
	for _, info := range tt.AccessAll() {
		if strings.Contains(info.Name, "Alpha beta gamma") {
			bounds, found = info.Bounds, true
			break
		}
	}
	if !found {
		t.Fatal("assistant text not found")
	}
	tt.Press(bounds.X+4, bounds.Y+bounds.H/2)
	tt.Move(bounds.X+bounds.W*0.55, bounds.Y+bounds.H/2)
	tt.Release(bounds.X+bounds.W*0.55, bounds.Y+bounds.H/2)
	tt.Frame()
	click(t, tt, "Cite")
	tt.Frame()

	input, ok := tt.AccessByRole(ui.RoleTextField, a.msg().AgentCitationComment())
	if !ok {
		t.Fatal("citation comment field did not open")
	}
	tt.ClickAt(input.Bounds.X+input.Bounds.W/2, input.Bounds.Y+input.Bounds.H/2)
	tt.Type("Looks good")
	tt.Frame()
	click(t, tt, "Save")
	tt.Frame()

	blockID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.Panes[blockID]
	if pv == nil || !strings.Contains(pv.Draft, "comment=Looks+good") {
		t.Fatalf("comment was not saved into the citation: %q", pv.Draft)
	}
	click(t, tt, a.msg().AgentCitationEditComment())
	tt.Type(" revised")
	tt.Key(0, ui.KeyEscape)
	if pv.Citations.CitationComment != nil || !strings.Contains(pv.Draft, "comment=Looks+good") || strings.Contains(pv.Draft, "revised") {
		t.Fatalf("Escape did not discard the edit: %q", pv.Draft)
	}
	before := pv.Draft
	tt.Press(bounds.X+9, bounds.Y+bounds.H/2)
	tt.Move(bounds.X+bounds.W*0.68, bounds.Y+bounds.H/2)
	tt.Release(bounds.X+bounds.W*0.68, bounds.Y+bounds.H/2)
	click(t, tt, a.msg().AgentCiteSelection())
	tt.Key(0, ui.KeyEscape)
	if pv.Citations.CitationComment != nil || pv.Draft != before {
		t.Fatalf("Escape did not remove the new cite: %q, wanted %q", pv.Draft, before)
	}
	click(t, tt, a.msg().AgentCitationEditComment())
	blocks := len(a.wsCtrl().EnsureLayout().Blocks)
	tt.Key(ui.Cmd, ui.KeyEnter)
	if len(a.wsCtrl().EnsureLayout().Blocks) != blocks || pv.Citations.CitationComment != nil {
		t.Fatal("Cmd+Enter in the comment editor must send without splitting the pane")
	}
}

func TestAgentCitationCommentQuickAnswers(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("kong-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Quick answers", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	if os.Getenv("KONG_RENDER_DIR") != "" {
		tt.SetScale(2)
	}
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Plan the rollout."},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "Should idle pods also skip build tasks entirely?"},
	}
	sv.ContentSeq++
	tt.Frame()

	blockID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.Panes[blockID]
	cit := citation.Citation{
		Version: citation.Version, EnvironmentID: localServerID, ThreadID: sess.ID, MessageID: "a1",
		Text: "Should idle pods also skip build tasks entirely?", Start: 0, End: 48,
	}
	pv.Draft = citation.Serialize(cit) + " "
	pv.OpenNewAgentCitationComment(cit, 0, 0, citation.RuneLen(pv.Draft), ui.Rect{X: 40, Y: 120, W: 220, H: 20}, "")
	tt.Frame()
	tt.Frame()

	tx := a.msg()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentCitationQuickYes()); !ok {
		t.Fatal("empty comment editor must offer the Yes quick answer")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentCitationQuickNo()); !ok {
		t.Fatal("empty comment editor must offer the No quick answer")
	}
	saveCitationSnapshot(t, tt, "quick-answers")

	tt.Type("Only on weekends")
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentCitationQuickYes()); ok {
		t.Fatal("quick answers must hide once the comment has other text, so a click cannot replace it")
	}
	for range len("Only on weekends") {
		tt.Key(0, ui.KeyBackspace)
	}
	tt.Frame()

	click(t, tt, tx.AgentCitationQuickNo())
	tt.Frame()
	if pv.Citations.CitationComment != nil || !strings.Contains(pv.Draft, "comment=No") {
		t.Fatalf("No quick answer did not save and close: %q", pv.Draft)
	}

	click(t, tt, tx.AgentCitationEditComment())
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentCitationQuickYes()); !ok {
		t.Fatal("editing a quick-answer comment must still offer the quick answers")
	}
	saveCitationSnapshot(t, tt, "quick-answers-selected")
	click(t, tt, tx.AgentCitationQuickYes())
	tt.Frame()
	if pv.Citations.CitationComment != nil || !strings.Contains(pv.Draft, "comment=Yes") || strings.Contains(pv.Draft, "comment=No") {
		t.Fatalf("Yes quick answer did not replace the earlier answer: %q", pv.Draft)
	}
}

func TestAgentCitationCommentMobileSheet(t *testing.T) {
	for _, tc := range []struct {
		name string
		lang string
		dark bool
	}{
		{name: "light-zh", lang: "zh-Hans", dark: false},
		{name: "dark-en", lang: "en", dark: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newAgentTestHarness(t, nil)
			a := newApp()
			a.prefs.Interface.Language = tc.lang
			a.setTestAgentService(h.svc)
			proj, _, err := h.svc.AddProject("kong-repo", h.repoDir)
			if err != nil {
				t.Fatal(err)
			}
			sess, snap, err := h.svc.CreateSession(proj.ID, "Mobile citation", "", "")
			if err != nil {
				t.Fatal(err)
			}
			a.chatCtrl().ApplyAgentIndex(snap)
			tt := newTester(t, a)
			tt.SetSize(390, 844)
			tt.SetDark(tc.dark)
			tt.SetPreferences(ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true})
			if os.Getenv("KONG_RENDER_DIR") != "" {
				tt.SetScale(2)
			}
			a.chatCtrl().BindActivePaneToSession(sess.ID)
			tt.Frame()

			sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
			sv.Items = []*chat.AgentRenderItem{
				{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Explain this."},
				{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
					Text: "Alpha beta gamma delta epsilon zeta eta theta."},
			}
			sv.ContentSeq++
			tt.Frame()

			blockID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
			pv := a.chatCtrl().State.Panes[blockID]
			cit := citation.Citation{
				Version:       citation.Version,
				EnvironmentID: localServerID,
				ThreadID:      sess.ID,
				MessageID:     "a1",
				Text:          "Alpha beta gamma delta epsilon",
				Start:         0,
				End:           30,
			}
			pv.Draft = citation.Serialize(cit) + " "
			pv.OpenNewAgentCitationComment(cit, 0, 0, citation.RuneLen(pv.Draft), ui.Rect{X: 24, Y: 200, W: 180, H: 24}, "")
			tt.Frame()
			tt.Frame()

			tx := a.msg()
			if !hasAccessContaining(tt, tx.AgentCitationAddComment()) {
				t.Fatalf("mobile citation sheet missing title %q", tx.AgentCitationAddComment())
			}
			if !hasAccessContaining(tt, "Alpha beta gamma") {
				t.Fatal("mobile citation sheet missing quoted excerpt preview")
			}
			cancelBtn, okCancel := tt.AccessByRole(ui.RoleButton, tx.AgentCitationCancel())
			saveBtn, okSave := tt.AccessByRole(ui.RoleButton, tx.AgentCitationSave())
			if !okCancel || !okSave {
				t.Fatalf("mobile citation sheet missing Cancel/Save buttons: cancel=%v save=%v", okCancel, okSave)
			}
			if saveBtn.Bounds.H != 40 || cancelBtn.Bounds.H != 40 || saveBtn.Bounds.W <= saveBtn.Bounds.H || cancelBtn.Bounds.W <= cancelBtn.Bounds.H {
				t.Fatalf("unexpected mobile button proportions: cancel=%+v save=%+v", cancelBtn.Bounds, saveBtn.Bounds)
			}
			saveCitationSnapshot(t, tt, "mobile-sheet-"+tc.name)

			tt.Type("Needs clarification")
			tt.Frame()
			click(t, tt, tx.AgentCitationSave())
			tt.Frame()
			if pv.Citations.CitationComment != nil || !strings.Contains(pv.Draft, "Needs+clarification") {
				t.Fatalf("mobile sheet did not save comment: %q", pv.Draft)
			}
		})
	}
}

// registerChatSelectionAction registers a feature action provider into
// the floating chat text-selection tool card.
func (a *app) registerChatSelectionAction(provider chat.ChatSelectionActionProvider) {
	if a == nil || provider == nil {
		return
	}
	a.chatCtrl().EnsureDefaultChatSelectionActions()
	a.chatCtrl().SelectionActions.Providers = append(a.chatCtrl().SelectionActions.Providers, provider)
}
