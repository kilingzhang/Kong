package issues

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

const phoneW, phoneH = 393, 852

// showPhone draws the Tasks tab as a phone shows it, or the task that is open.
func showPhone(t *testing.T, a *fakeApp) *screen {
	t.Helper()
	ctl := newController(a)
	var scroll ui.ScrollState
	tt := ui.NewTesterWith(func(c *ui.Context) {
		kit.SetWorkspacePresentation(c, true, false, false)
		th := c.Theme()
		p := kit.Colors(th.Dark)
		back := kit.PhonePageCanvas(th.Dark, p)
		args := Args{Theme: th, Palette: p, Tx: tx, W: phoneW, H: phoneH - 44}
		ui.Column(c.Key("root")).Fill().Background(back).Children(func() {
			ui.Row(c.Key("bar")).FillWidth().Height(44).Shrink(0).Padding(0, 14).AlignItems(ui.Center).Children(func() {
				if ctl.Shown() != "" {
					ctl.RenderPhoneBar(c, args)
					return
				}
				ui.Spacer(c)
				kit.PhoneHomeTopBarUtilities(c, kit.PhoneHomeTopBarUtilitiesOpts{
					Theme: th, Palette: p, Tx: tx, KeyPrefix: "tasks", ButtonSize: 44, LeadingItems: []kit.PhoneTopBarUtilityItem{ctl.PhoneFilter(c, args)},
				})
			})
			ui.Box(c.Key("body")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				if ctl.Shown() != "" {
					ctl.RenderPage(c, PageArgs{Args: args, Back: back})
				} else {
					ctl.RenderPhoneTab(c, PhoneArgs{Args: args, Left: 14, Right: 14, Bottom: 90, Scroll: &scroll, Back: back})
				}
			})
			ctl.RenderDialogs(c, args)
		})
	}, phoneW, phoneH, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}})
	s := &screen{Tester: tt, t: t, app: a, ctl: ctl}
	s.settle()
	return s
}

func TestPhoneLook(t *testing.T) {
	s := showPhone(t, sampleTasks())
	s.shot("phone-list")
	s.press(tx.IssuesFilter())
	s.shot("phone-filter")
	s.press(tx.IssueStage())
	s.shot("phone-filter-stage")
	s.press("实现")
	s.shot("phone-filter-picked")
	s.typed(0, ui.KeyEscape)
	s.typed(0, ui.KeyEscape)
	s.shot("phone-filtered")
	s = showPhone(t, sampleTasks())
	s.ctl.showTab(tabClosed)
	s.settle()
	s.shot("phone-closed")
	s.ctl.Show("remote-128")
	s.settle()
	s.shot("phone-task")
	s.ctl.Show("")
	s.settle()
	s.ctl.newTask(agentproto.IssueOpen{})
	s.settle()
	s.shot("phone-new")
	showPhone(t, newFakeApp()).shot("phone-empty")
}

func TestPhoneList(t *testing.T) {
	a := sampleTasks()
	s := showPhone(t, a)
	s.has("T-128 · dev-remote", activityLabel(tx, agentproto.IssueWaiting))
	if card, ok := s.Access("T-128 · dev-remote " + a.view("remote-128").Title); !ok || card.Bounds.H < kit.MinTouchTarget {
		t.Fatalf("a task should be a card to press: %+v", card)
	}
	s.press("T-128 · dev-remote " + a.view("remote-128").Title)
	if s.ctl.Shown() != "remote-128" {
		t.Fatalf("shown = %q", s.ctl.Shown())
	}
	s.has("T-128 · dev-remote", a.view("remote-128").Title)
	s.press(tx.IssuesMore())
	s.press(tx.IssueCopyName())
	if !strings.HasPrefix(a.copied, "T-128 · dev-remote") {
		t.Fatalf("copied %q", a.copied)
	}
}

// TestPhoneFindsTasks checks what the search of the phone, the quick palette,
// gets: open tasks first, and those that are over as well.
func TestPhoneFindsTasks(t *testing.T) {
	s := showPhone(t, sampleTasks())
	names := func(search string) (out []string) {
		for _, o := range s.ctl.Found(tx, search, 20) {
			out = append(out, o.Name)
		}
		return out
	}
	if got := names("T-126"); !slices.Equal(got, []string{"T-126 · dev-remote"}) {
		t.Fatalf("found %q", got)
	}
	over := false
	all := s.ctl.Found(tx, "T-1", 20)
	if len(all) < 3 {
		t.Fatalf("found %+v", all)
	}
	for _, o := range all {
		ended := s.ctl.look.byID[o.ID].over()
		if over && !ended {
			t.Fatalf("an open task stands under one that is over: %+v", all)
		}
		over = ended
	}
	if !over {
		t.Fatalf("no task that is over: %+v", all)
	}
}

func TestPhoneFilter(t *testing.T) {
	a := sampleTasks()
	s := showPhone(t, a)
	all := s.ctl.shown(tx, tabOpen, "").count()
	s.press(tx.IssuesFilter())
	s.has(tx.IssuesShowTasks(all))
	s.press(propLabelText(tx, propStage))
	s.press(stageLabel(tx, agentproto.IssueStageBuild))
	if got := a.choices.Filters[propStage]; !slices.Equal(got, []string{agentproto.IssueStageBuild}) {
		t.Fatalf("filters = %v", a.choices.Filters)
	}
	some := s.ctl.shown(tx, tabOpen, "").count()
	if some == 0 || some >= all {
		t.Fatalf("%d of %d fit", some, all)
	}
	s.press(tx.NavBack())
	s.has(stageLabel(tx, agentproto.IssueStageBuild))
	s.press(tx.IssuesShowTasks(some))
	if s.ctl.menu(menuPhoneFilter).open {
		t.Fatal("the sheet should close")
	}
	s.press(tx.IssuesFilter())
	s.press(tx.IssuesClear())
	if len(a.choices.Filters) != 0 {
		t.Fatalf("filters = %v", a.choices.Filters)
	}
}
