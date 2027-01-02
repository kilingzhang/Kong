package main

import (
	"fmt"
	"image"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	chat "kong/internal/ui/chat"
	translationui "kong/internal/ui/chat/translation"
)

// standing follows where words stand from frame to frame.
type standing struct {
	tt   *ui.Tester
	at   map[string]ui.Rect
	dir  map[string]int
	step float32
}

func (s *standing) find(words string) (ui.Rect, bool) {
	best, found := ui.Rect{}, false
	for _, n := range s.tt.AccessAll() {
		if r := n.Bounds; (n.Role == ui.RoleText || n.Role == ui.RoleHeading) && strings.Contains(n.Name, words) && (!found || r.W*r.H < best.W*best.H) {
			best, found = r, true
		}
	}
	return best, found
}

// look fails when words on screen are gone, went back where they came from, or
// went far at once.
func (s *standing) look(t *testing.T, when string, words ...string) {
	t.Helper()
	for _, w := range words {
		r, ok := s.find(w)
		was, seen := s.at[w]
		if !ok {
			if seen {
				t.Fatalf("%s: %q is gone", when, w)
			}
			continue
		}
		s.at[w] = r
		if !seen {
			continue
		}
		d := r.Y - was.Y
		if d > s.step || d < -s.step {
			t.Errorf("%s: %q went %.1f at once", when, w, d)
		}
		if d > 0.2 || d < -0.2 {
			dir := 1
			if d < 0 {
				dir = -1
			}
			if s.dir[w] == -dir {
				t.Errorf("%s: %q went back by %.1f", when, w, d)
			}
			s.dir[w] = dir
		}
	}
}

// A translation comes in under a reply, piece by piece, with every line of the
// reply staying on screen and going one way in small steps.
func TestTranslationsComeInWithoutFlickering(t *testing.T) {
	const reply = "Mark one: the build **works** again, and the failing test was reading a file that is gone.\n\n## Heading two\n\nMark three says why it happened. It goes on for a while, to have two sentences.\n\n- Mark four is an item\n- Mark five is an item\n\n```go\nfunc marked() int { return 7 }\n```\n\nMark six closes the reply."
	marks := []string{"Mark one", "Heading two", "Mark three", "Mark four", "Mark five", "Mark six"}
	for name, translation := range map[string]string{
		"equal": "第一处：构建已经**恢复正常**，失败的测试读取了一个不存在的文件。\n\n## 第二个标题\n\n第三处说明了原因。它继续了一会儿，好有两句话。\n\n- 第四处是一项\n- 第五处是一项\n\n```go\nfunc marked() int { return 7 }\n```\n\n第六处结束了回复。",
		"split": "第一处：构建已经**恢复正常**。\n\n失败的测试读取了一个不存在的文件。\n\n## 第二个标题\n\n第三处说明了原因。它继续了一会儿，好有两句话。\n\n- 第四处是一项\n- 第五处是一项\n\n第六处结束了回复。",
	} {
		t.Run(name, func(t *testing.T) {
			h := newAgentTestHarness(t, nil)
			a := newApp()
			a.prefs.Interface.Language = "en"
			a.motion = 0
			a.setTestAgentService(h.svc)
			proj, _, err := h.svc.AddProject("Flicker", h.repoDir)
			if err != nil {
				t.Fatal(err)
			}
			s, snap, err := h.svc.CreateSession(proj.ID, name, "", "")
			if err != nil {
				t.Fatal(err)
			}
			a.chatCtrl().ApplyAgentIndex(snap)
			tt := newClockTester(t, a.inWindow(), 1000, 900)
			a.chatCtrl().BindActivePaneToSession(s.ID)
			sv := a.chatCtrl().State.EnsureSessionView(s.ID)
			sv.Hydration.Hydrated = true
			add := func(it *chat.AgentRenderItem) {
				it.Completed, it.Status = true, "completed"
				sv.Items = append(sv.Items, it)
				sv.IndexRenderItem(it)
			}
			for k := range 4 {
				id := fmt.Sprintf("t%d", k)
				add(&chat.AgentRenderItem{ID: "u" + id, TurnID: id, Kind: "user", Text: "Question"})
				text := strings.Repeat("An older answer that takes some room in the chat.\n\n", 6)
				if k == 3 {
					text = reply
				}
				add(&chat.AgentRenderItem{ID: "a" + id, TurnID: id, Kind: "assistant", Phase: "final_answer", Text: text})
			}
			sv.ContentSeq++
			tt.Frame()
			setTestTranslationEnabled(a, true)
			setTestTranslationReadingMode(a, prefs.TranslationModeBilingual)
			tt.Frame()
			tt.Advance(time.Second)
			see := &standing{tt: tt, at: map[string]ui.Rect{}, dir: map[string]int{}, step: 26}
			see.look(t, "at first", marks...)
			if len(see.at) != len(marks) {
				t.Fatalf("not all of the reply is on screen: %v", see.at)
			}
			ms := int64(0)
			send := func(status, text string) {
				ms++
				a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{SessionID: s.ID, TurnID: "t3", ItemID: "at3", Type: agentproto.SessionEventExtensionOverlay, Overlay: &agentproto.TurnItemOverlay{
					PluginID: translationui.PluginID, Kind: "assistant_translation", Status: status, Translated: text, ReadingText: text, UpdatedAtMs: ms,
				}})
				tt.Frame()
				all := append([]string{"第一处", "第二个标题", "第三处", "第四处", "第五处"}, marks...)
				for range 12 {
					see.look(t, fmt.Sprintf("%s %d", status, ms), all...)
					tt.Frame()
				}
			}
			send("translating", "")
			runes := []rune(translation)
			for i := 12; i < len(runes); i += 12 {
				send("translating", string(runes[:i]))
			}
			if _, ok := see.at["第四处"]; !ok {
				t.Error("nothing of the list showed before the translation was done")
			}
			send("ready", translation)
			for range 60 {
				tt.Frame()
				see.look(t, "at the end", marks...)
			}
			for i, zh := range []string{"第一处", "第二个标题", "第三处", "第四处", "第五处", "第六处"} {
				under, ok := see.find(zh)
				if !ok || under.Y < see.at[marks[i]].Y || i+1 < len(marks) && under.Y > see.at[marks[i+1]].Y {
					t.Errorf("%s stands at %v (%v), not under %s at %v", zh, under, ok, marks[i], see.at[marks[i]])
				}
			}
		})
	}
}

// A message sent in translation keeps its words where they are as the line with
// what was sent opens under them.
func TestSentTranslationOpensUnderTheMessage(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = 0
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Flicker", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	s, snap, err := h.svc.CreateSession(proj.ID, "Sent", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newClockTester(t, a.inWindow(), 1000, 900)
	a.chatCtrl().BindActivePaneToSession(s.ID)
	sv := a.chatCtrl().State.EnsureSessionView(s.ID)
	sv.Hydration.Hydrated = true
	tt.Frame()
	setTestTranslationEnabled(a, true)
	setTestTranslationReadingMode(a, prefs.TranslationModeBilingual)
	const said, sent = "请把失败的测试修好，然后告诉我原因是什么", "Fix the failing test, then tell me what the cause was"
	mine := a.chatCtrl().NewOptimisticAgentUserItem(said, said, nil, nil, nil, nil)
	mine.TurnID = "t1"
	sv.Items = append(sv.Items, mine)
	sv.IndexRenderItem(mine)
	sv.ContentSeq++
	tt.Frame()
	tt.Advance(time.Second)
	see := &standing{tt: tt, at: map[string]ui.Rect{}, dir: map[string]int{}, step: 12}
	see.look(t, "at first", said)
	before := see.at[said]
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{SessionID: s.ID, TurnID: "t1", ItemID: "u1", Type: "item_started", Text: sent, Item: &agentproto.TurnItem{
		ID: "u1", Kind: "user", Text: sent, ClientMessageID: mine.ClientMessageID, ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{
			translationui.PluginID: {PluginID: translationui.PluginID, Kind: "user_translation", Status: "ready", OriginalText: said, Translated: sent, UpdatedAtMs: 1},
		},
	}})
	tt.Frame()
	for range 60 {
		x := see.at[said].X
		if see.look(t, "sent", said); see.at[said].X < x-12 {
			t.Errorf("the message went %.1f to the side at once", see.at[said].X-x)
		}
		tt.Frame()
	}
	if _, ok := see.find(sent); !ok {
		t.Error("what was sent is not shown")
	}
	if after := see.at[said]; after.X >= before.X {
		t.Errorf("the line is no longer wider than the message, which stood at %v and stands at %v: make it so", before, after)
	}
}

// The reply on screen stays as it is, its table with it, as its translation
// begins.
func TestTranslationBeginsWithoutTouchingTheReply(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = 0
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Flicker", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	s, snap, err := h.svc.CreateSession(proj.ID, "Table", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	// Above the footer, whose button says what is going on.
	area := image.Rect(300, 60, 1000, 300)
	var frames [][]byte
	on := false
	var tt *ui.Tester
	grab := func() {
		if !on {
			return
		}
		img := tt.Image()
		g := make([]byte, 0, area.Dx()*area.Dy())
		for y := area.Min.Y; y < area.Max.Y; y++ {
			for x := area.Min.X; x < area.Max.X; x++ {
				g = append(g, img.Pix[img.PixOffset(x, y)+1])
			}
		}
		frames = append(frames, g)
	}
	tt = newClockTester(t, filmed(a.inWindow(), grab), 1000, 900)
	a.chatCtrl().BindActivePaneToSession(s.ID)
	sv := a.chatCtrl().State.EnsureSessionView(s.ID)
	sv.Hydration.Hydrated = true
	for _, it := range []*chat.AgentRenderItem{
		{ID: "u", TurnID: "t1", Kind: "user", Text: "Question"},
		{ID: "a", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Text: "A table:\n\n| Name | Value |\n|---|---|\n| alpha | one |\n| beta | two |\n\nText after it, and more of it.\n\nThe end."},
	} {
		it.Completed, it.Status = true, "completed"
		sv.Items = append(sv.Items, it)
		sv.IndexRenderItem(it)
	}
	sv.ContentSeq++
	tt.Frame()
	setTestTranslationEnabled(a, true)
	setTestTranslationReadingMode(a, prefs.TranslationModeBilingual)
	tt.Frame()
	tt.Advance(time.Second)
	if r, ok := (&standing{tt: tt}).find("beta"); !ok || int(r.Y+r.H) > area.Max.Y {
		t.Fatalf("the table is not where the test looks: %v (%v)", r, ok)
	}
	on = true
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{SessionID: s.ID, TurnID: "t1", ItemID: "a", Type: agentproto.SessionEventExtensionOverlay, Overlay: &agentproto.TurnItemOverlay{
		PluginID: translationui.PluginID, Kind: "assistant_translation", Status: "translating", UpdatedAtMs: 1,
	}})
	tt.Frame()
	for range 20 {
		tt.Frame()
	}
	tt.Frame()
	grab()
	for f, n := range goneAgain(frames) {
		if n > 80 {
			t.Errorf("frame %d of %d: %d pixels of the reply went away", f, len(frames), n)
		}
	}
}
