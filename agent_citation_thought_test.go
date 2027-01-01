package main

import (
	"fmt"
	"kong/internal/citation"
	chat "kong/internal/ui/chat"
	"kong/internal/ui/kit"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestAgentCitationSettledThoughtSelection(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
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
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	const text = "Alpha beta gamma delta epsilon zeta eta theta."
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status, sv.ActiveTurnID = "idle", ""
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Explain this."},
		{ID: "th1", TurnID: "t1", Kind: "thought", Completed: true, Status: "completed", ThoughtText: text},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Done."},
	}
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()
	thoughtRow, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentThoughtDone())
	if !ok {
		t.Fatalf("thought row not found: %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: thoughtRow.Bounds.X + thoughtRow.Bounds.W/2, Y: thoughtRow.Bounds.Y + thoughtRow.Bounds.H/2})
	tt.Frame()
	tt.Advance(2 * time.Second)
	tt.Frame()

	bounds := wordsAt(t, tt, "Alpha beta gamma")
	tt.Press(ui.Point{X: bounds.X + 4, Y: bounds.Y + bounds.H/2}, 0)
	tt.MoveTo(ui.Point{X: bounds.X + bounds.W*0.55, Y: bounds.Y + bounds.H/2})
	tt.Release(ui.Point{X: bounds.X + bounds.W*0.55, Y: bounds.Y + bounds.H/2})
	tt.Frame()

	blockID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.Panes[blockID]
	sel := chat.CitationSelectionFor(pv)
	if sel == nil {
		t.Fatalf("selection in thinking did not produce a citation: selected=%v", pv.Messages.SelectedTexts())
	}
	if sel.Citation.MessageID != "th1" {
		t.Fatalf("citation source: %#v", sel.Citation)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentCiteSelection()); !ok {
		t.Fatal("Cite button did not appear")
	}
	saveCitationSnapshot(t, tt, "thought-selection")
	click(t, tt, a.tx().AgentCiteSelection())
	tt.Frame()
	tt.Frame()
	if !strings.Contains(pv.Draft, "[Assistant quote](kong-citation://v1/") {
		t.Fatalf("composer draft has no citation link: %q", pv.Draft)
	}
	if _, ok := tt.AccessByRole(ui.RolePopup, a.tx().AgentCitationComment()); !ok {
		t.Fatal("Cite did not open the comment popover")
	}
	saveCitationSnapshot(t, tt, "thought-comment")
}

func TestAgentCitationSelectsTheThoughtItemThatOwnsTheText(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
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
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	const firstThought = "Alpha beta gamma delta epsilon zeta eta theta."
	const secondThought = "Second thought stays separate."
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status, sv.ActiveTurnID = "idle", ""
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Explain this."},
		{ID: "th1", TurnID: "t1", Kind: "thought", Completed: true, Status: "completed", ThoughtText: firstThought},
		{ID: "th2", TurnID: "t1", Kind: "thought", Completed: true, Status: "completed", ThoughtText: secondThought},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Done."},
	}
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()
	thoughtRow, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentThoughtDone())
	if !ok {
		t.Fatalf("thought row not found: %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: thoughtRow.Bounds.X + thoughtRow.Bounds.W/2, Y: thoughtRow.Bounds.Y + thoughtRow.Bounds.H/2})
	tt.Frame()
	tt.Advance(2 * time.Second)
	tt.Frame()

	bounds := wordsAt(t, tt, "Alpha beta gamma")
	tt.Press(ui.Point{X: bounds.X + 4, Y: bounds.Y + bounds.H/2}, 0)
	tt.MoveTo(ui.Point{X: bounds.X + bounds.W*0.55, Y: bounds.Y + bounds.H/2})
	tt.Release(ui.Point{X: bounds.X + bounds.W*0.55, Y: bounds.Y + bounds.H/2})
	tt.Frame()

	blockID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.Panes[blockID]
	sel := chat.CitationSelectionFor(pv)
	if sel == nil {
		t.Fatalf("selection in thinking did not produce a citation: selected=%v", pv.Messages.SelectedTexts())
	}
	if sel.Citation.MessageID != "th1" {
		t.Fatalf("citation source = %q, want th1; text=%q", sel.Citation.MessageID, sel.Citation.Text)
	}
}

func TestAgentCitationLinkInThoughtRevealsSource(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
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
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	cit := citation.Citation{
		Version:       citation.Version,
		EnvironmentID: "local",
		ThreadID:      sess.ID,
		MessageID:     "a1",
		Text:          "Done.",
		Start:         0,
		End:           4,
	}
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status, sv.ActiveTurnID = "idle", ""
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Explain this."},
		{ID: "th1", TurnID: "t1", Kind: "thought", Completed: true, Status: "completed",
			ThoughtText: "Checking the answer. " + citation.Serialize(cit)},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Done."},
	}
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()
	thoughtRow, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentThoughtDone())
	if !ok {
		t.Fatalf("thought row not found: %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: thoughtRow.Bounds.X + thoughtRow.Bounds.W/2, Y: thoughtRow.Bounds.Y + thoughtRow.Bounds.H/2})
	tt.Frame()
	tt.Advance(2 * time.Second)
	tt.Frame()

	link, ok := tt.AccessByRole(ui.RoleLink, "Done.")
	if !ok {
		t.Fatalf("thought citation link not found: %v", tt.Texts())
	}
	if _, raw := tt.AccessByRole(ui.RoleLink, "Assistant quote"); raw {
		t.Fatalf("thought citation still shows the wire label: %v", tt.Texts())
	}
	saveCitationSnapshot(t, tt, "thought-link")
	tt.ClickAt(ui.Point{X: link.Bounds.X + link.Bounds.W/2, Y: link.Bounds.Y + link.Bounds.H/2})
	tt.Frame()

	blockID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.Panes[blockID]
	if pv == nil || pv.Reveal.Item != "a1" {
		t.Fatalf("thought citation link did not reveal its source: %+v", pv.Reveal)
	}
}

func TestAgentCitationOpensSettledWorkedForThought(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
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
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	const thought = "Alpha beta gamma delta epsilon zeta eta theta."
	cit := citation.Citation{
		Version:       citation.Version,
		EnvironmentID: "local",
		ThreadID:      sess.ID,
		MessageID:     "th1",
		Text:          thought,
		Start:         0,
		End:           citation.RuneLen(thought),
	}
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status, sv.ActiveTurnID = "idle", ""
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Explain this."},
		{ID: "th1", TurnID: "t1", Kind: "thought", Completed: true, Status: "completed", ThoughtText: thought},
		{ID: "cmd1", TurnID: "t1", Kind: "command", Completed: true, Status: "completed", Command: "go test .", DurationMs: 40},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Done."},
		{ID: "u2", TurnID: "t2", Kind: "user", Completed: true, Status: "completed",
			Text: "Review " + citation.Serialize(cit) + " before shipping."},
	}
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	for range 3 {
		tt.Frame()
	}
	if sv.Disclosures.WorkedFor["t1"] {
		t.Fatal("settled worked trace should start collapsed")
	}
	card, ok := tt.AccessByRole(ui.RoleLink, a.tx().AgentCitationCardLabel())
	if !ok {
		t.Fatalf("citation card not found: %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: card.Bounds.X + card.Bounds.W/2, Y: card.Bounds.Y + card.Bounds.H/2})
	for range 6 {
		tt.Frame()
	}
	if !sv.Disclosures.WorkedFor["t1"] {
		t.Fatalf("citation did not open the settled worked-for trace: %v", tt.Texts())
	}
	blockID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.Panes[blockID]
	if pv == nil || pv.Reveal.Item != "th1" {
		t.Fatalf("settled worked-for citation did not reveal its source: %+v", pv)
	}
	saveCitationSnapshot(t, tt, "settled-worked-thought-reveal")
}

// A citation must reopen a disclosure even after the user expanded and then
// collapsed it. The old layout rect cannot be trusted once its body is gone.
func TestAgentCitationIgnoresStaleBoundsAfterWorkedForCollapse(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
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
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	const commentary = "Running the checks now."
	cit := citation.Citation{
		Version:       citation.Version,
		EnvironmentID: "local",
		ThreadID:      sess.ID,
		MessageID:     "cm1",
		Text:          commentary,
		Start:         0,
		End:           citation.RuneLen(commentary),
	}
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status, sv.ActiveTurnID = "idle", ""
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Explain this."},
		{ID: "cm1", TurnID: "t1", Kind: "commentary", Completed: true, Status: "completed", Text: commentary},
		{ID: "cmd1", TurnID: "t1", Kind: "command", Completed: true, Status: "completed", Command: "go test .", DurationMs: 4000},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Done."},
		{ID: "u2", TurnID: "t2", Kind: "user", Completed: true, Status: "completed",
			Text: "Review " + citation.Serialize(cit) + " before shipping."},
	}
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	for range 3 {
		tt.Frame()
	}

	workedPrefix := strings.TrimSuffix(a.tx().AgentWorkedFor("%s"), "%s")
	findWorked := func() (ui.AccessInfo, bool) {
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && strings.HasPrefix(info.Name, workedPrefix) {
				return info, true
			}
		}
		return ui.AccessInfo{}, false
	}
	blockID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.Panes[blockID]
	if pv == nil {
		t.Fatal("chat pane view missing")
	}

	worked, ok := findWorked()
	if !ok {
		t.Fatalf("worked-for disclosure not found: %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: worked.Bounds.X + 16, Y: worked.Bounds.Y + worked.Bounds.H/2})
	for range 3 {
		tt.Frame()
	}
	tt.Advance(2 * time.Second)
	tt.Frame()

	worked, ok = findWorked()
	if !ok {
		t.Fatalf("worked-for disclosure disappeared after expanding: %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: worked.Bounds.X + 16, Y: worked.Bounds.Y + worked.Bounds.H/2})
	for range 3 {
		tt.Frame()
	}
	tt.Advance(2 * time.Second)
	tt.Frame()

	card, ok := tt.AccessByRole(ui.RoleLink, a.tx().AgentCitationCardLabel())
	if !ok {
		t.Fatalf("citation card not found: %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: card.Bounds.X + card.Bounds.W/2, Y: card.Bounds.Y + card.Bounds.H/2})
	for range 6 {
		tt.Frame()
	}
	if !sv.Disclosures.WorkedFor["t1"] {
		t.Fatalf("citation did not reopen the collapsed worked-for trace: %v", tt.Texts())
	}
	if pv.Reveal.Item != "cm1" {
		t.Fatalf("citation did not reveal the reopened commentary: %+v", pv.Reveal)
	}
	saveCitationSnapshot(t, tt, "worked-for-reopened")
}

func TestAgentCitationScrollsInsideLongThought(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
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
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	lines := make([]string, 0, 70)
	targetLine := ""
	for i := 1; i <= 70; i++ {
		line := fmt.Sprintf("Thinking line %02d keeps the source below the fold.", i)
		if i == 55 {
			line = "Thinking line 55 is the quoted source below the fold."
			targetLine = line
		}
		lines = append(lines, line)
	}
	thought := strings.Join(lines, "\n\n")
	start := strings.Index(thought, targetLine)
	cit := citation.Citation{
		Version:       citation.Version,
		EnvironmentID: "local",
		ThreadID:      sess.ID,
		MessageID:     "th1",
		Text:          targetLine,
		Start:         len([]rune(thought[:start])),
		End:           len([]rune(thought[:start])) + citation.RuneLen(targetLine),
	}
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status, sv.ActiveTurnID = "idle", ""
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Explain this."},
		{ID: "th1", TurnID: "t1", Kind: "thought", Completed: true, Status: "completed", ThoughtText: thought},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Done."},
		{ID: "u2", TurnID: "t2", Kind: "user", Completed: true, Status: "completed",
			Text: "Review " + citation.Serialize(cit) + " before shipping."},
	}
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	for range 3 {
		tt.Frame()
	}
	card, ok := tt.AccessByRole(ui.RoleLink, a.tx().AgentCitationCardLabel())
	if !ok {
		t.Fatalf("citation card not found: %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: card.Bounds.X + card.Bounds.W/2, Y: card.Bounds.Y + card.Bounds.H/2})
	for range 8 {
		tt.Frame()
	}
	gs := sv.TimelineGroupState("t1:think:th1")
	if gs.Scroll == nil || gs.Scroll.Y() <= 0 {
		t.Fatalf("citation did not scroll inside the long thought: %+v", gs.Scroll)
	}
	if !hasAccessContaining(tt, targetLine) {
		t.Fatalf("quoted line is not exposed after reveal: %v", tt.Texts())
	}
	saveCitationSnapshot(t, tt, "long-thought-reveal")
}

func TestAgentCitationCollapsedThoughtRevealsSource(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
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
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	const thought = "Alpha beta gamma delta epsilon zeta eta theta."
	cit := citation.Citation{
		Version:       citation.Version,
		EnvironmentID: "local",
		ThreadID:      sess.ID,
		MessageID:     "th1",
		Text:          thought,
		Start:         0,
		End:           citation.RuneLen(thought),
	}
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status, sv.ActiveTurnID = "idle", ""
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Explain this."},
		{ID: "th1", TurnID: "t1", Kind: "thought", Completed: true, Status: "completed", ThoughtText: thought},
		{ID: "th2", TurnID: "t1", Kind: "thought", Completed: true, Status: "completed", ThoughtText: "Second thought."},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Done."},
		{ID: "u2", TurnID: "t2", Kind: "user", Completed: true, Status: "completed",
			Text: "Review " + citation.Serialize(cit) + " before shipping."},
	}
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	for range 3 {
		tt.Frame()
	}
	blockID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.Panes[blockID]
	if pv == nil {
		t.Fatal("chat pane state missing")
	}
	countThought := func() int {
		n := 0
		for _, info := range tt.AccessAll() {
			if strings.Contains(info.Name, "Alpha beta gamma") {
				n++
			}
		}
		return n
	}
	if n := countThought(); n != 1 {
		t.Fatalf("settled thought should start collapsed, got %d thought-text nodes", n)
	}
	card, ok := tt.AccessByRole(ui.RoleLink, a.tx().AgentCitationCardLabel())
	if !ok {
		t.Fatalf("citation card not found: %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: card.Bounds.X + card.Bounds.W/2, Y: card.Bounds.Y + card.Bounds.H/2})
	for range 5 {
		tt.Frame()
	}
	if n := countThought(); n < 2 {
		t.Fatalf("citation did not expand its collapsed thought, got %d thought-text nodes", n)
	}
	if pv == nil || pv.Reveal.Item != "th1" {
		t.Fatalf("collapsed thought citation did not reveal its source: %+v", pv)
	}
	saveCitationSnapshot(t, tt, "collapsed-thought-reveal")

	tt.Advance(4 * time.Second)
	tt.Frame()
	revealedRow, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentThoughtDone())
	if !ok {
		t.Fatalf("thought row not found after reveal: %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: revealedRow.Bounds.X + revealedRow.Bounds.W/2, Y: revealedRow.Bounds.Y + revealedRow.Bounds.H/2})
	for range 3 {
		tt.Frame()
	}
	if n := countThought(); n != 1 {
		t.Fatalf("thought reopened after the citation highlight ended, got %d thought-text nodes", n)
	}
}
