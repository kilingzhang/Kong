//go:build !ios && !android

package main

import (
	"fmt"
	"image/color"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/client/agentchat"
	"kong/internal/ui/chat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// flowPicker is the picker behind the Workflow button of a message box.
type flowPicker struct {
	t    *testing.T
	a    *app
	tt   *ui.Tester
	tx   locales.Messages
	h    *flowHome
	pane *chat.PaneView
}

// openFlowPickerChat turns the app to the chat that goes on, with a Workflow on.
func openFlowPickerChat(t *testing.T, a *app, tt *ui.Tester, tx locales.Messages, h *flowHome) *flowPicker {
	t.Helper()
	a.chatCtrl().BindActivePaneToSession("sess-1")
	settleTasks(tt)
	p := &flowPicker{t: t, a: a, tt: tt, tx: tx, h: h}
	p.turnOn()
	return p
}

// turnOn has the message box in view start a Workflow, with its button. A new
// chat in the place of one that had it on has it on too.
func (p *flowPicker) turnOn() {
	p.t.Helper()
	p.pane = p.a.chatCtrl().State.Panes[p.a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	if card := p.pane.ComposerPlace(); !p.pane.Flow.On && !flowButtonShows(p.tt, p.tx.FlowTitle()) {
		// A small box at rest has no buttons but those of an ordinary message.
		p.tt.ClickAt(ui.Point{X: card.X + card.W/2, Y: card.Y + card.H/2})
		settleTasks(p.tt)
	}
	if !p.pane.Flow.On {
		clickNamed(p.t, p.tt, ui.RoleButton, p.tx.FlowTitle())
	}
	waitTasks(p.t, p.tt, "the Workflow in the message box", func() bool { return p.pane.Flow.On })
}

// button is the Workflow button that is on, and says which one that is.
func (p *flowPicker) button(name string) ui.AccessInfo {
	p.t.Helper()
	n, ok := p.tt.AccessByRole(ui.RolePopUpButton, name)
	if !ok {
		p.t.Fatalf("the message box does not say %q: %v", name, p.tt.Texts())
	}
	return n
}

func (p *flowPicker) open(name string) {
	p.t.Helper()
	clickNamed(p.t, p.tt, ui.RolePopUpButton, name)
	settleTasks(p.tt)
	if !p.shows() {
		p.t.Fatalf("the picker does not open: %v", p.tt.Texts())
	}
}

func (p *flowPicker) shows() bool { return flowButtonShows(p.tt, p.tx.FlowBoxOff()) }

// box is what the picker covers of the window.
func (p *flowPicker) box() ui.Rect {
	p.t.Helper()
	for _, n := range p.tt.AccessAll() {
		if n.Role == ui.RolePopup && n.Name == p.tx.FlowTitle() && n.Bounds.W > 0 {
			return n.Bounds
		}
	}
	p.t.Fatalf("there is no picker: %v", p.tt.Texts())
	return ui.Rect{}
}

func (p *flowPicker) key(key ui.Key) {
	p.tt.Key(0, key)
	settleTasks(p.tt)
}

// giveOwn gives the user more Workflows than a picker has room for, the first
// with a long name and much to say, and returns every name in the picker's order.
func (p *flowPicker) giveOwn(n int) []string {
	p.t.Helper()
	p.h.mu.Lock()
	for i := range n {
		t := agentproto.FlowTemplate{Name: fmt.Sprintf("Own Workflow %d", i+1), About: "Collect, write, send", Drawing: flow.BuiltIn()[0].Drawing.Clone()}
		if i == 0 {
			t.Name, t.About = "Release notes for the website and the app", "Collect what changed, write it down, have it read, and publish it everywhere"
		}
		p.h.keep(t)
	}
	p.h.mu.Unlock()
	p.a.chatCtrl().HandleAgentServerEvent("agent_flow_shelf_changed", nil)
	var names []string
	waitTasks(p.t, p.tt, "the user's own Workflows", func() bool {
		names = nil
		for _, o := range p.a.workflowsUI().FlowOffers(p.tx, agentchat.FlowPlace{ServerID: localServerID, ProjectID: "proj-1"}, agentchat.FlowPick{}) {
			names = append(names, o.Name)
		}
		return len(names) == n+len(flow.BuiltIn())
	})
	return names
}

// TestTheWorkflowPickerPicksWithAPress opens the picker of a chat that goes on,
// picks another Workflow with a press, takes the run its worktree with the one
// switch there is, and sends: the start asks for that Workflow in the project's
// folder (docs/specs/workflows.md 4.7).
func TestTheWorkflowPickerPicksWithAPress(t *testing.T) {
	a, _, tt, tx, h := flowStartApp(t)
	p := openFlowPickerChat(t, a, tt, tx, h)
	p.open(tx.FlowWordDevelopment())
	if len(tt.Menu()) > 0 {
		t.Fatalf("a menu of the system opens: %v", tt.Menu())
	}
	for _, want := range []string{tx.FlowWordSmallFix(), tx.FlowAboutSmallFix(), tx.FlowWordResearch(), tx.FlowAboutResearch(), tx.FlowWordReport(), tx.FlowAboutReport()} {
		if !tt.HasText(want) {
			t.Errorf("the picker lacks %q: %v", want, tt.Texts())
		}
	}
	if tt.HasText(tx.FlowBeginFolderProject()) {
		t.Error("the project folder is a choice of its own beside the switch")
	}

	clickNamed(t, tt, ui.RoleButton, tx.FlowWordResearch())
	settleTasks(tt)
	if p.shows() || !tt.HasText(tx.FlowBoxPlaceholder(tx.FlowWordResearch())) {
		t.Fatalf("a press on a line leaves the picker open=%v: %v", p.shows(), tt.Texts())
	}

	p.open(tx.FlowWordResearch())
	if n, ok := tt.AccessByRole(ui.RoleButton, tx.FlowWordResearch()); !ok || !n.Selected {
		t.Fatalf("the picker does not mark the Workflow that is on: %+v", n)
	}
	clickNamed(t, tt, ui.RoleSwitch, tx.FlowBeginFolderOwn())
	if !p.pane.Flow.InProject || !p.shows() {
		t.Fatalf("the switch has the run in the project=%v, the picker open=%v", p.pane.Flow.InProject, p.shows())
	}
	// Its words flip it too.
	clickNamed(t, tt, ui.RoleButton, tx.FlowBeginFolderOwn())
	if p.pane.Flow.InProject {
		t.Fatal("the words of the switch do not flip it")
	}
	clickNamed(t, tt, ui.RoleButton, tx.FlowBeginFolderOwn())
	shotTasks(tt, "picker-switch-off")

	// Writing on puts the picker away, and Return sends.
	tt.Type("Which phones sign in with a passkey")
	settleTasks(tt)
	if p.shows() {
		t.Fatal("the picker stays open while the user writes")
	}
	tt.Key(0, ui.KeyEnter)
	call := h.wait(t, "flow.begin_in_chat")
	for _, want := range []string{`"template":"` + flow.BuiltInResearch + `"`, `"folder":"project"`, `"prompt":"Which phones sign in with a passkey"`} {
		if !strings.Contains(call, want) {
			t.Errorf("the start lacks %s: %s", want, call)
		}
	}
}

// TestTheWorkflowPickerHasNoSwitchWithoutAChoice opens it where a run has no
// worktree to choose: in a new chat, whose Worktree chip says it, and in a
// project without Git.
func TestTheWorkflowPickerHasNoSwitchWithoutAChoice(t *testing.T) {
	a, _, tt, tx, h := flowStartApp(t)
	p := openFlowPickerChat(t, a, tt, tx, h)
	hasSwitch := func() bool {
		_, ok := tt.AccessByRole(ui.RoleSwitch, tx.FlowBeginFolderOwn())
		return ok
	}
	p.open(tx.FlowWordDevelopment())
	if !hasSwitch() {
		t.Fatalf("a chat that goes on has no switch: %v", tt.Texts())
	}
	p.key(ui.KeyEscape)

	a.chatCtrl().State.StatCaches.GitBranchCache[kit.QualifyServerEntityID(localServerID, "/tmp/kong")] = &chat.AgentGitBranchEntry{CheckedAt: time.Now()}
	p.open(tx.FlowWordDevelopment())
	if hasSwitch() {
		t.Fatal("a project without Git offers a worktree")
	}
	p.key(ui.KeyEscape)

	a.chatCtrl().AgentCreateSession("proj-2", "")
	settleTasks(tt)
	p.turnOn()
	p.open(tx.FlowWordDevelopment())
	if hasSwitch() {
		t.Fatal("a new chat has the switch beside its Worktree chip")
	}
}

// TestTheWorkflowPickerGoesByKeys goes through the picker without the pointer:
// the arrows move, Return picks and sends nothing, and Escape closes the picker
// first and takes the Workflow off next.
func TestTheWorkflowPickerGoesByKeys(t *testing.T) {
	a, _, tt, tx, h := flowStartApp(t)
	p := openFlowPickerChat(t, a, tt, tx, h)
	tt.Type("Sign in with a passkey")
	settleTasks(tt)
	picked := func(name string) {
		t.Helper()
		p.button(name)
		if p.shows() || !p.pane.Flow.On || p.pane.Draft != "Sign in with a passkey" {
			t.Fatalf("after the pick the picker is open=%v, the Workflow on=%v, the box has %q", p.shows(), p.pane.Flow.On, p.pane.Draft)
		}
	}

	p.open(tx.FlowWordDevelopment())
	p.key(ui.KeyDown)
	p.key(ui.KeyDown)
	p.key(ui.KeyUp)
	p.key(ui.KeyEnter)
	picked(tx.FlowWordSmallFix())
	// Return on the line it opens at changes nothing.
	p.open(tx.FlowWordSmallFix())
	p.key(ui.KeyEnter)
	picked(tx.FlowWordSmallFix())

	p.open(tx.FlowWordSmallFix())
	p.key(ui.KeyEscape)
	picked(tx.FlowWordSmallFix())
	p.key(ui.KeyEscape)
	if p.pane.Flow.On || p.pane.Draft != "Sign in with a passkey" {
		t.Fatalf("the second Escape leaves the Workflow on=%v, the box with %q", p.pane.Flow.On, p.pane.Draft)
	}

	// Up from the first line is the last one: no Workflow.
	p.turnOn()
	p.open(tx.FlowWordSmallFix())
	p.key(ui.KeyUp)
	p.key(ui.KeyUp)
	p.key(ui.KeyEnter)
	if p.pane.Flow.On || p.shows() {
		t.Fatalf("Return on No Workflow leaves it on=%v, the picker open=%v", p.pane.Flow.On, p.shows())
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, call := range h.calls {
		if strings.HasPrefix(call, "flow.begin") {
			t.Errorf("a key in the picker started a run: %s", call)
		}
	}
}

// contrast is how far two colors are apart, from 1 to 21, as WCAG counts it.
func contrast(a, b color.Color) float64 {
	light := func(c color.Color) float64 {
		r, g, b, _ := c.RGBA()
		of := func(v uint32) float64 {
			if s := float64(v) / 0xffff; s > .04045 {
				return math.Pow((s+.055)/1.055, 2.4)
			} else {
				return s / 12.92
			}
		}
		return .2126*of(r) + .7152*of(g) + .0722*of(b)
	}
	la, lb := light(a), light(b)
	return (max(la, lb) + .05) / (min(la, lb) + .05)
}

// TestTheWorkflowPickerShowsTheLineOfTheKeys looks at the colors: the line that
// Return would pick stands out from the lines around it, in the dark as in the
// light, and more than the one the pointer rests on.
func TestTheWorkflowPickerShowsTheLineOfTheKeys(t *testing.T) {
	for _, tc := range []struct {
		name   string
		scheme int
	}{{"light", 1}, {"dark", 2}} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, tt, tx, h := flowStartApp(t)
			a.prefs.Interface.Scheme = tc.scheme
			settleTasks(tt)
			p := openFlowPickerChat(t, a, tt, tx, h)
			p.open(tx.FlowWordDevelopment())
			for range 3 {
				p.key(ui.KeyDown)
			}
			under, _ := tt.AccessByRole(ui.RoleButton, tx.FlowWordReport())
			tt.MoveTo(ui.Point{X: under.Bounds.X + under.Bounds.W/2, Y: under.Bounds.Y + under.Bounds.H/2})
			settleTasks(tt)
			shotTasks(tt, "picker-keys-"+tc.name)
			img := tt.Image()
			// ground is the color of a line between its left edge and its name.
			ground := func(name string) color.Color {
				t.Helper()
				n, ok := tt.AccessByRole(ui.RoleButton, name)
				if !ok {
					t.Fatalf("the picker lacks %q: %v", name, tt.Texts())
				}
				return img.At(int(n.Bounds.X)+4, int(n.Bounds.Y+n.Bounds.H/2))
			}
			plain := ground(tx.FlowWordSmallFix())
			picked, keys, pointer := contrast(ground(tx.FlowWordDevelopment()), plain), contrast(ground(tx.FlowWordResearch()), plain), contrast(ground(tx.FlowWordReport()), plain)
			if picked < 1.1 || pointer < 1.1 || keys < 1.15 || keys <= pointer {
				t.Errorf("against a plain line the picked one has a contrast of %.2f, the one of the keys %.2f, the one under the pointer %.2f", picked, keys, pointer)
			}
		})
	}
}

// TestTheWorkflowPickerGoesByKeysInASmallWindow does it where the picker is a
// sheet over the message box, which has the caret no more.
func TestTheWorkflowPickerGoesByKeysInASmallWindow(t *testing.T) {
	a, _, tt, tx, h := flowStartApp(t)
	tt.Resize(560, 820)
	settleTasks(tt)
	p := openFlowPickerChat(t, a, tt, tx, h)
	p.open(tx.FlowWordDevelopment())
	shotTasks(tt, "picker-small-window")
	p.key(ui.KeyDown)
	p.key(ui.KeyEnter)
	p.button(tx.FlowWordSmallFix())
	if p.shows() || !p.pane.Flow.On {
		t.Fatalf("after the pick the sheet is open=%v, the Workflow on=%v", p.shows(), p.pane.Flow.On)
	}
	p.open(tx.FlowWordSmallFix())
	p.key(ui.KeyEscape)
	if p.shows() || !p.pane.Flow.On {
		t.Fatalf("after Escape the sheet is open=%v, the Workflow on=%v", p.shows(), p.pane.Flow.On)
	}
	p.key(ui.KeyEscape)
	if p.pane.Flow.On {
		t.Fatal("the second Escape leaves the Workflow on")
	}
}

// TestTheWorkflowPickerLeavesTheMessageInView measures where the picker goes: in
// a chat that goes on over the message box, in a new chat under the button, and
// in every window inside its edges, with the line the keys are on in view.
func TestTheWorkflowPickerLeavesTheMessageInView(t *testing.T) {
	for _, tc := range []struct {
		name          string
		width, height float32
		own           int
		dark          bool
		lang          string
	}{
		{name: "wide", width: 1280, height: 820, lang: "zh-Hans"},
		{name: "dark", width: 1280, height: 820, dark: true, lang: "en"},
		{name: "narrow", width: 640, height: 820, lang: "en"},
		{name: "low", width: 1280, height: 500, lang: "zh-Hans"},
		{name: "many", width: 1280, height: 820, own: 14, lang: "en"},
		{name: "low-many", width: 1280, height: 500, own: 14, lang: "en"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, tt, _, h := flowStartApp(t)
			a.prefs.Interface.Language = tc.lang
			if tc.dark {
				a.prefs.Interface.Scheme = 2
			}
			tt.Resize(tc.width, tc.height)
			settleTasks(tt)
			tx := a.tx()
			p := openFlowPickerChat(t, a, tt, tx, h)
			var names []string
			if tc.own > 0 {
				names = p.giveOwn(tc.own)
			}
			inside := func(when string) ui.Rect {
				t.Helper()
				box := p.box()
				if box.X < 0 || box.Y < 0 || box.X+box.W > tc.width || box.Y+box.H > tc.height {
					t.Errorf("%s the picker is at %v in a window of %.0f by %.0f", when, box, tc.width, tc.height)
				}
				off, _ := tt.AccessByRole(ui.RoleButton, tx.FlowBoxOff())
				if off.Bounds.Y+off.Bounds.H > box.Y+box.H {
					t.Errorf("%s the last line is at %v, the picker at %v", when, off.Bounds, box)
				}
				return box
			}

			p.open(tx.FlowWordDevelopment())
			shotTasks(tt, "picker-chat-"+tc.name)
			box, card := inside("in a chat"), p.pane.ComposerPlace()
			if box.Y+box.H > card.Y {
				t.Errorf("the picker at %v covers the message box at %v", box, card)
			}
			if gap := card.Y - box.Y - box.H; gap > 12 {
				t.Errorf("the picker stands %v over the message box", gap)
			}
			if tc.own > 0 {
				inView := func(name string) {
					t.Helper()
					n, ok := tt.AccessByRole(ui.RoleButton, name)
					if !ok || n.Bounds.H < 32 || n.Bounds.Y < box.Y || n.Bounds.Y+n.Bounds.H > box.Y+box.H-80 {
						t.Errorf("the line %q the keys are on is at %v, the picker at %v", name, n.Bounds, box)
					}
				}
				// The list keeps off the title, with no line cut in two there.
				clear := func() {
					t.Helper()
					title, _ := tt.AccessByRole(ui.RoleHeading, tx.FlowTitle())
					for _, name := range names {
						// What shows of a line is its box. Of the one after the last
						// that is the part above its words at most.
						if n, ok := tt.AccessByRole(ui.RoleButton, name); ok && n.Bounds.H > 5 && (n.Bounds.H < 32 || n.Bounds.Y < title.Bounds.Y+title.Bounds.H+5) {
							t.Errorf("the line %q is cut or at the title: it is at %v, the title at %v", name, n.Bounds, title.Bounds)
						}
					}
				}
				at := slices.Index(names, tx.FlowWordDevelopment())
				inView(names[at])
				clear()
				for at > 0 {
					at--
					p.key(ui.KeyUp)
					inView(names[at])
					clear()
				}
				shotTasks(tt, "picker-keys-"+tc.name)
				for at < len(names)-1 {
					at++
					p.key(ui.KeyDown)
					inView(names[at])
				}
			}
			p.key(ui.KeyEscape)

			a.chatCtrl().AgentCreateSession("proj-2", "")
			settleTasks(tt)
			p.turnOn()
			p.open(tx.FlowWordDevelopment())
			shotTasks(tt, "picker-new-"+tc.name)
			box = inside("in a new chat")
			button := p.button(tx.FlowWordDevelopment()).Bounds
			if box.Y < button.Y+button.H {
				t.Errorf("the picker of a new chat is at %v, its button at %v", box, button)
			}
		})
	}
}

// openPhoneFlowPicker turns a phone to a chat that goes on, with a Workflow on.
func openPhoneFlowPicker(t *testing.T) *flowPicker {
	t.Helper()
	a, gw, tt, tx := newMobileHomeTestApp(t)
	h := serveFlows(gw)
	serveFlowChats(a, gw, h)
	seedPhoneBots(a, gw)
	settleTasks(tt)
	a.chatCtrl().BindWorkspaceSession("sess-1", "")
	settleTasks(tt)
	p := &flowPicker{t: t, a: a, tt: tt, tx: tx, h: h}
	p.turnOn()
	return p
}

// TestPhoneWorkflowPickerShowsTheOneThatIsOn opens the sheet with more Workflows
// than fit: the one that is on is in view, and the lines keep off the title.
func TestPhoneWorkflowPickerShowsTheOneThatIsOn(t *testing.T) {
	p := openPhoneFlowPicker(t)
	names := p.giveOwn(14)
	p.open(p.tx.FlowWordDevelopment())
	shotTasks(p.tt, "picker-phone-many")
	on, _ := p.tt.AccessByRole(ui.RoleButton, p.tx.FlowWordDevelopment())
	folder, _ := p.tt.AccessByRole(ui.RoleSwitch, p.tx.FlowBeginFolderOwn())
	if on.Bounds.H < 48 || on.Bounds.Y+on.Bounds.H > folder.Bounds.Y {
		t.Errorf("of %d Workflows the one that is on is at %v, the switch under them at %v", len(names), on.Bounds, folder.Bounds)
	}
	title, _ := p.tt.AccessByRole(ui.RoleHeading, p.tx.FlowTitle())
	for _, name := range names {
		if n, ok := p.tt.AccessByRole(ui.RoleButton, name); ok && n.Bounds.H > 0 && n.Bounds.Y < title.Bounds.Y+title.Bounds.H+8 {
			t.Errorf("the line %q is at %v, the title at %v", name, n.Bounds, title.Bounds)
		}
	}
}

// TestPhoneWorkflowPicker opens the picker as a sheet from the bottom of a
// phone: a finger flips the switch, whose line says what it does, and picks.
func TestPhoneWorkflowPicker(t *testing.T) {
	p := openPhoneFlowPicker(t)
	tt, tx := p.tt, p.tx
	tap := func(role ui.AccessRole, name string) {
		t.Helper()
		n, ok := tt.AccessByRole(role, name)
		if !ok {
			t.Fatalf("the phone has no %q: %v", name, tt.Texts())
		}
		tt.FingerDown(ui.Point{X: n.Bounds.X + n.Bounds.W/2, Y: n.Bounds.Y + n.Bounds.H/2})
		tt.FingerUp(ui.Point{X: n.Bounds.X + n.Bounds.W/2, Y: n.Bounds.Y + n.Bounds.H/2})
		settleTasks(tt)
	}
	tap(ui.RolePopUpButton, tx.FlowWordDevelopment())
	if !p.shows() || !tt.HasText(tx.FlowBeginFolderOwnHint()) || !tt.HasText(tx.FlowAboutReport()) {
		t.Fatalf("the sheet shows %v", tt.Texts())
	}
	shotTasks(tt, "picker-phone")
	for _, name := range []string{tx.FlowWordDevelopment(), tx.FlowWordReport(), tx.FlowBoxOff()} {
		n, _ := tt.AccessByRole(ui.RoleButton, name)
		if n.Bounds.H < 44 || n.Bounds.X < 0 || n.Bounds.X+n.Bounds.W > 390 || n.Bounds.Y+n.Bounds.H > 844 {
			t.Errorf("the line %q is at %v", name, n.Bounds)
		}
	}
	tap(ui.RoleSwitch, tx.FlowBeginFolderOwn())
	if !p.pane.Flow.InProject || !p.shows() {
		t.Fatalf("the switch has the run in the project=%v, the sheet open=%v", p.pane.Flow.InProject, p.shows())
	}
	tap(ui.RoleButton, tx.FlowWordWriting())
	waitTasks(t, tt, "the closed sheet", func() bool { return !p.shows() })
	if !tt.HasText(tx.FlowBoxPlaceholderTouch(tx.FlowWordWriting())) || p.pane.Flow.Pick == (agentchat.FlowPick{}) {
		t.Fatalf("the phone did not pick: %v", tt.Texts())
	}
}
