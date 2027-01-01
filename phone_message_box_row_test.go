//go:build !ios && !android

package main

import (
	"cmp"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/chat"
	"kong/internal/ui/kit"
	"kong/locales"
)

type phoneMessageBox struct {
	a   *app
	tt  *ui.Tester
	blk *UIBlock
	pv  *chat.PaneView
	sv  *chat.SessionView

	computer bool
	words    map[string]float32 // how wide the words of Queue and Steer are
}

func newPhoneMessageBox(t *testing.T, computer bool) phoneMessageBox {
	t.Helper()
	a, _, tt, _, _ := flowStartApp(t)
	a.wsCtrl().NavB.PlatformDesktopOverride = &computer
	a.wsCtrl().NavA.PhoneOnSessionList = false
	a.motion = int(kit.MotionOff)
	a.prefs.Developer.PromptSuggestions = true
	wl := a.wsCtrl().EnsureLayout()
	blk := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	a.chatCtrl().SwitchBlockSession(blk, "sess-1")
	sv := a.chatCtrl().State.EnsureSessionView("sess-1")
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Fix the release script"},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Completed: true, Status: "completed", Text: "The script signs the app again."},
	}
	sv.LatestTurnID = "t1"
	return phoneMessageBox{a: a, tt: tt, blk: blk, pv: a.chatCtrl().State.EnsurePaneView(blk.ID), sv: sv, computer: computer, words: map[string]float32{}}
}

func (b phoneMessageBox) work(on bool) {
	status := "idle"
	if on {
		status = "running"
	}
	b.sv.Status = status
	for i := range b.a.chatCtrl().State.Index.Sessions {
		b.a.chatCtrl().State.Index.Sessions[i].Status = status
	}
}

// phone makes the window a phone of that size, or a computer's as narrow.
func (b phoneMessageBox) phone(width, height int, keyboard float32) *ui.Tester {
	tx := b.a.msg()
	ui.NewTester(func(c *ui.Context) {
		for _, word := range []string{tx.AgentQueueButton(), tx.AgentSteerButton()} {
			b.words[word], _ = c.MeasureText(0, ui.Span{Text: word, Size: kit.FontBody, Weight: kit.WeightStrong})
		}
	}, 100, 100).Frame()
	if !b.computer {
		b.tt.SetTitleBar(ui.TitleBar{})
		b.tt.SetPreferences(ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true})
		b.tt.SetInsets(59, 0, max(34, keyboard), 0)
	}
	b.tt.SetSize(width, height)
	return b.tt
}

// TestPhoneMessageBoxShowsAllOfSend looks at the buttons of the message box on
// phones of every width, in every state a chat can be in. The row cuts off
// what does not fit, and what sends the message is the last one on the right.
func TestPhoneMessageBoxShowsAllOfSend(t *testing.T) {
	showsAllOfSend(t, false, []phoneSize{{375, 667, 260}, {375, 812, 336}, {393, 852, 336}, {402, 874, 336}, {440, 956, 346}})
	// The same phones with the interface scaled up to 150%, 125% and 110%.
	showsAllOfSend(t, false, []phoneSize{{250, 541, 224}, {268, 583, 224}, {300, 650, 269}, {341, 738, 305}})
}

// TestNarrowWindowShowsAllOfSend is the same for a window of a computer that
// is as narrow as a phone.
func TestNarrowWindowShowsAllOfSend(t *testing.T) {
	showsAllOfSend(t, true, []phoneSize{{360, 700, 0}, {440, 700, 0}, {599, 700, 0}})
}

type phoneSize struct {
	w, h     int
	keyboard float32
}

func showsAllOfSend(t *testing.T, computer bool, sizes []phoneSize) {
	t.Helper()
	const short, long = "可以不参考，适合能实现才好", "可以不参考，也可以参考，适合能实现才好。可以不参考，也可以参考，适合能实现才好。可以不参考，也可以参考，适合能实现才好。可以不参考，也可以参考，适合能实现才好。"
	b := newPhoneMessageBox(t, computer)
	a := b.a
	for _, lang := range []string{"zh-Hans", "en"} {
		a.prefs.Interface.Language = lang
		a.setLanguage(lang)
		tx := a.msg()
		for _, size := range sizes {
			for _, keyboard := range slices.Compact([]float32{0, size.keyboard}) {
				for _, state := range []string{"queue", "steer", "idle", "suggestion"} {
					for _, draft := range []string{"", short, long} {
						if state == "suggestion" && draft != "" {
							continue
						}
						name := fmt.Sprintf("%v-%s-%dx%d-kb%.0f-%s-%d", computer, lang, size.w, size.h, keyboard, state, len([]rune(draft)))
						b.pv.Draft = draft
						b.work(state == "queue" || state == "steer")
						a.prefs.Interface.FollowUpBehavior = state
						b.sv.PromptSuggestion = nil
						if state == "suggestion" {
							b.sv.PromptSuggestion = &agentproto.PromptSuggestion{TurnID: "t1", Text: "Commit the fix"}
						}
						b.sv.ContentSeq++
						tt := b.phone(size.w, size.h, keyboard)
						b.pv.CompFocus.ComposerFocused = computer || keyboard > 0
						tt.Frame()
						advanceAndFrame(tt, 40*time.Millisecond, 4)
						saveMobileRenderPNG(t, os.Getenv("KONG_RENDER_DIR"), name, tt)
						b.checkRow(t, tt, tx, name, size.w)
					}
				}
			}
		}
	}
}

// checkRow finds the buttons of the row, left to right, and reports one that is
// cut off or lies on its neighbor.
func (b phoneMessageBox) checkRow(t *testing.T, tt *ui.Tester, tx locales.Messages, name string, width int) {
	t.Helper()
	mid := float32(-1)
	// At rest the box is one line without the + button, and a hive has neither.
	for _, l := range []string{tx.RoomStartOff(), tx.AgentAttachFiles(), tx.AgentComposerActionsLabel()} {
		if n, ok := tt.AccessByRole(ui.RoleButton, l); ok && n.Bounds.H > 0 {
			mid = n.Bounds.Y + n.Bounds.H/2
		}
	}
	if mid < 0 {
		t.Errorf("%s: no message box", name)
		return
	}
	var row []ui.AccessInfo
	for _, n := range tt.AccessAll() {
		if (n.Role == ui.RoleButton || n.Role == ui.RolePopUpButton) && n.Bounds.W > 0 && n.Bounds.Y < mid && n.Bounds.Y+n.Bounds.H > mid {
			row = append(row, n)
		}
	}
	slices.SortFunc(row, func(x, y ui.AccessInfo) int { return cmp.Compare(x.Bounds.X, y.Bounds.X) })
	var line, wrong []string
	for i, n := range row {
		line = append(line, fmt.Sprintf("%s %.0f..%.0f", n.Name, n.Bounds.X, n.Bounds.X+n.Bounds.W))
		word := b.words[n.Name]
		switch {
		case i > 0 && n.Bounds.X < row[i-1].Bounds.X+row[i-1].Bounds.W:
			wrong = append(wrong, n.Name+" lies on "+row[i-1].Name)
		case n.Bounds.W < n.Bounds.H-.5:
			wrong = append(wrong, n.Name+" is cut off")
		case word > 0 && n.Bounds.W > n.Bounds.H+.5 && n.Bounds.W < word+kit.UIIconSize+5+2*13-.5:
			wrong = append(wrong, "the word of "+n.Name+" is cut off")
		case word > 0 && n.Bounds.W <= n.Bounds.H+.5 && width > 375 && !b.computer:
			wrong = append(wrong, n.Name+" lost its word")
		}
	}
	if len(wrong) > 0 {
		t.Errorf("%s: %s\n%s", name, strings.Join(wrong, ", "), strings.Join(line, " | "))
	}
}

// TestPhoneStartsAWorkflowAndAHiveWithoutTheirButtons: where the row has no
// room for them, both start from the + button, with what was written.
func TestPhoneStartsAWorkflowAndAHiveWithoutTheirButtons(t *testing.T) {
	const words = "Fix the login too"
	b := newPhoneMessageBox(t, false)
	tx := b.a.msg()
	b.work(true)
	b.a.prefs.Interface.FollowUpBehavior = "queue"
	b.pv.Draft = words
	tt := b.phone(375, 812, 0)
	settle := func(name string) {
		advanceAndFrame(tt, 60*time.Millisecond, 12)
		saveMobileRenderPNG(t, os.Getenv("KONG_RENDER_DIR"), name, tt)
	}
	settle("plus-0")
	pick := func(name, shot string) {
		t.Helper()
		if _, ok := tt.AccessByRole(ui.RoleButton, name); ok {
			t.Fatalf("%q has a button in the row", name)
		}
		clickNamed(t, tt, ui.RoleButton, tx.AgentComposerActionsLabel())
		settle(shot + "-sheet")
		clickNamed(t, tt, ui.RoleButton, name)
		settle(shot)
		if b.pv.Draft != words {
			t.Fatalf("after %q the message box holds %q", name, b.pv.Draft)
		}
		for _, width := range []int{440, 393, 375, 300, 268, 250} {
			tt.SetSize(width, 812)
			settle(fmt.Sprintf("%s-%d", shot, width))
			b.checkRow(t, tt, tx, shot, width)
		}
	}
	pick(tx.FlowTitle(), "plus-workflow")
	if !b.pv.Flow.On {
		t.Fatal("the + button did not start a Workflow")
	}
	b.pv.Flow.On = false
	settle("plus-1")
	pick(tx.RoomOpenTitle(), "plus-hive")
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.RoomStartOff()); !ok {
		t.Fatal("the + button did not start a hive")
	}
}

// TestPhoneNewChatShowsAllOfSend is the same look at the message box of a new
// chat, which says what its buttons are.
func TestPhoneNewChatShowsAllOfSend(t *testing.T) {
	newChatShowsAllOfSend(t, false, []int{250, 268, 300, 341, 375, 393, 440})
}

func TestNarrowWindowNewChatShowsAllOfSend(t *testing.T) {
	newChatShowsAllOfSend(t, true, []int{360, 440, 599})
}

func newChatShowsAllOfSend(t *testing.T, computer bool, widths []int) {
	t.Helper()
	b := newPhoneMessageBox(t, computer)
	b.a.chatCtrl().AgentCreateSession("proj-2", "")
	b.pv.Draft = "Write the release notes"
	for _, lang := range []string{"zh-Hans", "en"} {
		b.a.prefs.Interface.Language = lang
		b.a.setLanguage(lang)
		for _, width := range widths {
			for _, keyboard := range []float32{0, 336} {
				for _, flow := range []bool{false, true} {
					b.pv.Flow.On = flow
					name := fmt.Sprintf("new-%v-%s-%d-kb%.0f-flow-%v", computer, lang, width, keyboard, flow)
					tt := b.phone(width, 852, keyboard)
					advanceAndFrame(tt, 60*time.Millisecond, 5)
					saveMobileRenderPNG(t, os.Getenv("KONG_RENDER_DIR"), name, tt)
					b.checkRow(t, tt, b.a.msg(), name, width)
				}
			}
		}
	}
}
