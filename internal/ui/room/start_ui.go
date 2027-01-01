package room

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

const (
	// teamFace is the size of a character in the row of the team, and teamGap how
	// far over it its card floats, clear of the box the row is in.
	teamFace = float32(34)
	teamGap  = float32(15)
	// teamStep is how long each character waits for the one before it, as the
	// row comes up, and teamRises how long the row takes to at most.
	teamStep  = 45 * time.Millisecond
	teamRises = time.Second
)

// RenderHiveTeam draws who will work on the message at the top of a message
// box that starts a hive, and what keeps it from starting. Every character
// opens its card (docs/specs/hive.md 7.1).
func (ctrl *Controller) RenderHiveTeam(box kit.HiveBox) {
	live.From(func() *starter { return ctrl.startAt(box.Place()) }, func(s *starter) {
		if s == nil {
			return
		}
		box.PutAway = func() { ctrl.LeaveHiveStart(box.Place()) }
		col := ui.Column().Key("hive-team-"+box.BlockID).KeepFocus().Style(style.Width(style.Fill), style.MinWidth(0))
		kit.FadesOut(col, kit.MotionContextDisabled())
		col.Children(func() { ctrl.team(box, s) })
	})
}

// person is one of the team as the row shows it: where it stands, and whether
// it leads.
type person struct {
	d     *memberDraft
	look  agentproto.BotAvatar
	at    int
	leads bool
}

func (ctrl *Controller) people(s *starter) []person {
	looks := ctrl.looksOf(s)
	out := make([]person, len(s.team))
	for i, d := range s.team {
		out[i] = person{d, looks[i], i, i == 0 && s.invite == ""}
	}
	return out
}

// team is the row of people, with what keeps any of them from starting below.
func (ctrl *Controller) team(box kit.HiveBox, s *starter) {
	live.Sync(func() { ctrl.settle(box.Tx, s) })
	people := func() {
		live.Each(func() []person { return ctrl.people(s) }, func(who person) int { return who.d.id }, func(_ int, now func() person) { ctrl.personChip(box, s, now) })
	}
	row := ui.Row().Key("hive-people").Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(4), style.Align(style.Center), style.Padding(9, 9, 0, 9))
	if kit.IsPhoneWorkspace() {
		// One line that scrolls: the way to add somebody stays in reach.
		row.Children(func() {
			strip := ui.ScrollView().Style(style.Direction(style.Horizontal), style.Overflow(style.ScrollX), style.MinWidth(0), style.Shrink(1)).Key("hive-people-scroll").ScrollbarAxes(false, false).TrackScroll(&s.strip)
			strip.Children(func() {
				ui.Row().Style(style.Gap(4), style.Align(style.Center)).Children(people)
			})
			kit.FadeStripEdges(strip, &s.strip, box.Surface.PopoverBg)
			ctrl.addChip(box, s)
		})
	} else {
		row.Style(style.Wrap(true)).Children(func() {
			people()
			ctrl.addChip(box, s)
		})
	}
	live.Each(func() []problem { return ctrl.problems(box.Tx, s) }, func(p problem) int { return p.d.id }, func(_ int, now func() problem) { ctrl.problemLine(box, s, now) })
	live.Show(func() bool { return s.err != "" }, func() {
		note := ui.Box().Key("hive-start-err").Style(style.Width(style.Fill), style.Padding(7, 14, 0, 14))
		kit.FadeIn(note, kit.MotionContextDisabled())
		note.Children(func() {
			ui.Text(live.Of(func() string { return s.err })).Style(style.FontSize(kit.FontBody), style.LineHeight(1.4), style.TextColor(box.Palette.Danger), style.MinWidth(0)).Selectable()
		})
	})
}

// joins is how el, the i'th in the row, comes into it and goes: one after
// another as the row comes up, and popping in later, as the others make room.
func (ctrl *Controller) joins(s *starter, el ui.Element, i int) {
	if kit.MotionContextDisabled() {
		return
	}
	away := style.Of(style.Scale(.7), style.Opacity(0))
	el.Style(ui.Animate(&ui.Transition{
		Position: true, Colors: true, Pose: true, Opacity: true,
		Animation: kit.MotionSelectionGlideAnim(kit.MotionContextMode()), ExitDuration: 120 * time.Millisecond,
	}), style.Enter(away), style.Exit(away))
	if ctrl.now().Sub(s.since) < teamRises {
		kit.RiseIn(el, 8, teamStep*time.Duration(i), false)
	}
}

// personChip is one of the team: its character, its name, and what it runs on,
// and the way to take it out, which only the chat's own agent has not.
func (ctrl *Controller) personChip(box kit.HiveBox, s *starter, now func() person) {
	p, tx, who := box.Palette, box.Tx, now()
	d := who.d
	whole := ui.Row().Key("hive-person-"+strconv.Itoa(d.id)).Style(style.Radius(13), style.Align(style.Center), style.NoShrink(true),
		style.When(live.Of(func() bool { return d.card }), style.Background(p.Hover)), kit.Hovered(style.Background(p.Hover)))
	ctrl.joins(s, whole, who.at)
	live.Sync(func() {
		if s.newest == d {
			s.newest = nil
			glide := kit.MotionScrollGlideAnimForMode(kit.MotionContextMode())
			whole.ScrollIntoView(ui.ScrollIntoViewOptions{Animation: &glide})
		}
	})
	whole.Children(func() {
		ctrl.personButton(box, s, now)
		if d.own {
			return
		}
		out := kit.RenderWhoOut(p, "hive-person-out", tx.RoomStartLeaveFmt(ctrl.nameOf(d))).Style(style.Margin(0, 5, 0, 0)).Disabled(live.Of(func() bool { return s.busy }))
		out.KeepFocus()
		kit.ApplyTouchPressScale(out, .9, kit.MotionContextDisabled())
		kit.BindTouchClick(out, func() { takeOut(box, s, d) })
	})
}

// takeOut takes d out of the row. With too few left for a hive the row goes,
// and keeps d for when the person comes back to it.
func takeOut(box kit.HiveBox, s *starter, d *memberDraft) {
	s.closeCards()
	if len(s.team) > s.fewest() {
		s.leave(d)
		return
	}
	box.PutAway()
}

// runsOn is the agent d runs on, and the computer where that is another one.
func (ctrl *Controller) runsOn(s *starter, d *memberDraft) string {
	computer := ""
	if d.Computer != "" && d.Computer != ctrl.starterServer(s) {
		computer = ctrl.host.ServerLabel(d.Computer)
	}
	return kit.JoinWords(computer, kit.EngineName(d.Engine))
}

// personButton is who a member of the team is. It opens the card about it.
func (ctrl *Controller) personButton(box kit.HiveBox, s *starter, now func() person) {
	p, tx, d, still := box.Palette, box.Tx, now().d, kit.MotionContextDisabled()
	name := live.Of(func() string { return ctrl.nameOf(d) })
	runs := live.Of(func() string { return ctrl.runsOn(s, d) })
	right := float32(4)
	if d.own {
		right = 11
	}
	chip := ui.ButtonBase().Key("hive-person-who").Style(style.Padding(4, right, 4, 4), style.Radius(13), style.Gap(8), style.Align(style.Center), style.Justify(style.Start), style.NoShrink(true), style.Pressed(style.Background(p.Pressed))).
		Label(name).Description(runs).Role(ui.RolePopUpButton).Expanded(live.Of(func() bool { return d.card })).Disabled(live.Of(func() bool { return s.busy }))
	chip.KeepFocus()
	kit.ApplyTouchPressScale(chip, .97, still)
	over := kit.Over(chip)
	chip.Children(func() {
		face := ui.Box().Key("face").Style(style.NoShrink(true))
		if !still {
			face.Style(ui.Animate(kit.HiveFaceFlight(s.roomID, d.name)))
		}
		face.Children(func() {
			live.From(func() kit.BotFace {
				return kit.BotFace{BotAvatar: now().look, ID: s.roomID + d.name, Still: !d.card && !over()}
			}, func(f kit.BotFace) { kit.RenderHiveFace(f, teamFace) })
		})
		ui.Column().Style(style.MinWidth(0)).Children(func() {
			ui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
				ui.Text(name).Style(style.FontSize(kit.FontBody), style.LineHeight(1.3), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text), style.SingleLine(true))
				live.Show(func() bool { return now().leads }, func() {
					kit.FadeIn(kit.RenderWhoTag(p, leadWords(tx, d.own)), still)
				})
			})
			ui.Text(runs).Style(style.FontSize(kit.FontLabel), style.LineHeight(1.3), style.TextColor(p.Muted), style.When(live.Of(func() bool { return ctrl.cannotStart(tx, s, d) != "" }), style.TextColor(p.Warning)), style.SingleLine(true), style.Ellipsis("…"), style.MaxWidth(170))
		})
	})
	kit.BindTouchClick(chip, func() {
		open := !d.card
		s.closeCards()
		d.card = open
	})
	kit.AnchoredCard{Key: "hive-person-card-" + box.BlockID + "-" + strconv.Itoa(d.id), Open: live.Field(func() *bool { return &d.card }), Width: kit.WhoCardWidth, Surface: box.Surface, Above: teamGap}.
		Show(chip, func() { ctrl.personCard(box, s, now) })
}

// leadWords mark the member that leads. here says that it is the very chat the
// person is in.
func leadWords(tx locales.Messages, here bool) string {
	if here {
		return tx.RoomLeadTagHere()
	}
	return tx.RoomLeadTag()
}

// nameOf is what a member is called: a hive that gave all its names away calls
// the next one by its agent until its computer names it.
func (ctrl *Controller) nameOf(d *memberDraft) string {
	return kit.FirstNonEmptyString(d.name, kit.EngineName(d.Engine))
}

// addChip brings one more person in.
func (ctrl *Controller) addChip(box kit.HiveBox, s *starter) {
	p, tx := box.Palette, box.Tx
	live.Show(func() bool { return len(s.team) < mostMembers }, func() {
		add := ui.ButtonBase().Key("hive-person-add").Style(style.Width(teamFace), style.Height(teamFace), style.Radius(kit.BotPictureRadius(teamFace)), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true), style.Margin(4, 2, 4, 4),
			style.TextColor(p.Muted), style.Background(p.Text.Alpha(.055))).
			Label(tx.RoomStartAdd()).Tooltip(tx.RoomStartAdd()).Disabled(live.Of(func() bool { return s.busy }))
		lit := style.Of(style.TextColor(p.Text), style.Background(p.Text.Alpha(.1)))
		add.Style(style.When(live.Of(func() bool { return s.adding }), lit), kit.Hovered(lit), style.Pressed(lit))
		add.KeepFocus()
		live.Sync(func() {
			role := ui.RolePopUpButton
			if _, one := ctrl.onlyChoice(tx, s); one {
				role = ui.RoleButton
			}
			add.Role(role)
		})
		ctrl.joins(s, add, len(s.team))
		kit.ApplyTouchPressScale(add, .92, kit.MotionContextDisabled())
		add.Children(func() { kit.NewTabIcon.View(14, style.Color{}) })
		kit.BindTouchClick(add, func() {
			only, one := ctrl.onlyChoice(tx, s)
			open := !s.adding && !one
			s.closeCards()
			if s.adding = open; one {
				ctrl.addTo(s, only)
			}
		})
		kit.AnchoredCard{Key: "hive-add-card-" + box.BlockID, Open: live.Field(func() *bool { return &s.adding }), Width: 264, Surface: box.Surface, Above: teamGap + 4}.
			Show(add, func() { ctrl.addCard(box, s) })
	})
}

// ---- The cards ----

// addTo puts one more member the person asked for in the team, and in sight.
func (ctrl *Controller) addTo(s *starter, a kit.HiveAgent) {
	s.filled, s.adding = false, false
	s.newest = ctrl.join(s, a)
}

// onlyChoice is who joins when there is nobody else to pick: the one agent of
// the hive's computer, with no other computer around.
func (ctrl *Controller) onlyChoice(tx locales.Messages, s *starter) (kit.HiveAgent, bool) {
	server := ctrl.starterServer(s)
	if slices.ContainsFunc(ctrl.host.Computers(tx, server), func(pc Computer) bool { return pc.ServerID != server }) {
		return kit.HiveAgent{}, false
	}
	var there []string
	for _, eng := range agentproto.AgentEngines {
		if has, known := ctrl.host.Installed(server, eng); !known {
			return kit.HiveAgent{}, false
		} else if has {
			there = append(there, eng)
		}
	}
	if len(there) != 1 || ctrl.host.SignedOut(server, there[0]) {
		return kit.HiveAgent{}, false
	}
	return kit.HiveAgent{Engine: there[0]}, true
}

// addCard lists who can join: one click adds an agent of the hive's computer,
// or one that runs on another.
func (ctrl *Controller) addCard(box kit.HiveBox, s *starter) {
	p, tx := box.Palette, box.Tx
	kit.RenderWhoHint(p, tx.RoomStartAddHint())
	type choice struct{ engine, why string }
	live.From(func() []choice {
		server := ctrl.starterServer(s)
		var out []choice
		for _, eng := range agentproto.AgentEngines {
			if has, _ := ctrl.host.Installed(server, eng); !has {
				continue
			}
			why := ""
			if ctrl.host.SignedOut(server, eng) {
				why = tx.RoomStartSignedOut()
			}
			out = append(out, choice{eng, why})
		}
		if out == nil {
			out = []choice{{engine: ctrl.host.DefaultEngine(server)}}
		}
		return out
	}, func(choices []choice) {
		for _, c := range choices {
			kit.WhoAct{Key: "add-" + c.engine, Icon: kit.EngineBrandIcon(c.engine), Label: kit.EngineName(c.engine), Sub: c.why, Off: live.Just(c.why != ""), Run: func() { ctrl.addTo(s, kit.HiveAgent{Engine: c.engine}) }}.Render(p)
		}
	})
	others := func() []Computer {
		server := ctrl.starterServer(s)
		return slices.DeleteFunc(slices.Clone(ctrl.host.Computers(tx, server)), func(pc Computer) bool { return pc.ServerID == server })
	}
	// Each is asked once while the card shows: what it lacks stays unknown to it,
	// and its answer would have it asked again without an end.
	asked := map[string]bool{}
	live.Sync(func() {
		for _, pc := range others() {
			if !asked[pc.ServerID] {
				asked[pc.ServerID] = true
				ctrl.host.LoadAgents(pc.ServerID)
			}
		}
	})
	live.From(others, func(computers []Computer) {
		for _, pc := range computers {
			kit.WhoAct{Key: "add-on-" + pc.ServerID, Icon: kit.WSDeviceIcon, Label: tx.RoomOnComputerFmt(pc.Label), Sub: pc.Why, Off: live.Just(pc.Why != "" && !pc.CanSetUp), Run: func() {
				ctrl.addTo(s, kit.HiveAgent{Engine: ctrl.host.DefaultEngine(pc.ServerID), Computer: pc.ServerID})
			}}.Render(p)
		}
	})
}

// about is what one of the team is there for.
func (ctrl *Controller) about(tx locales.Messages, s *starter, who person) string {
	switch name := ctrl.nameOf(who.d); {
	case who.d.own:
		return tx.RoomStartOwnFmt(name)
	case who.leads:
		return tx.RoomStartFirstFmt(name)
	case s.invite != "":
		return tx.RoomInviteDesc()
	}
	return tx.RoomStartOther()
}

// personCard is one of the team up close: who it is, the agent, the model, and
// the computer it runs on, and what the person can change about it.
func (ctrl *Controller) personCard(box kit.HiveBox, s *starter, now func() person) {
	p, tx, d := box.Palette, box.Tx, now().d
	type head struct {
		name, about string
		look        agentproto.BotAvatar
	}
	live.From(func() head { return head{ctrl.nameOf(d), ctrl.about(tx, s, now()), now().look} }, func(h head) {
		kit.RenderWhoHead(p, kit.WhoLook{Face: &kit.BotFace{BotAvatar: h.look, ID: "card" + s.roomID + d.name}}, h.name, h.about)
	})
	if d.own {
		return
	}
	ctrl.agentCard(box, s, d)
	kit.RenderWhoPart("model", func() {
		live.From(func() string { return ctrl.serverOfDraft(s, d) }, func(server string) {
			ctrl.host.RenderAgentFields(p, kit.ModelRuntimeFieldsOpts{
				Key: "hive-" + box.BlockID + "-" + strconv.Itoa(d.id), ServerID: server,
				Engine: &d.Engine, Model: &d.Model, Effort: &d.Effort, ServiceTier: &d.Tier, Picker: &d.picker,
			})
		})
	})
	ctrl.whereCard(box, s, d)
	name := ctrl.nameOf(d)
	live.Show(func() bool { return s.invite == "" && !now().leads && s.at.SessionID == "" }, func() {
		kit.WhoAct{Key: "leads", Label: tx.RoomStartLeadsFmt(name), Run: func() {
			s.closeCards()
			s.leads(d)
		}}.Render(p)
	})
	kit.WhoAct{Key: "leave", Label: tx.RoomStartLeaveFmt(name), Danger: true, Run: func() { takeOut(box, s, d) }}.Render(p)
}

// agentCard is the agent d runs on, and the others its computer has.
func (ctrl *Controller) agentCard(box kit.HiveBox, s *starter, d *memberDraft) {
	type agent struct {
		engine string
		out    bool
	}
	live.From(func() []agent {
		server := ctrl.serverOfDraft(s, d)
		var there []agent
		for _, eng := range agentproto.AgentEngines {
			if has, _ := ctrl.host.Installed(server, eng); has || eng == d.Engine {
				there = append(there, agent{eng, ctrl.host.SignedOut(server, eng)})
			}
		}
		return there
	}, func(there []agent) {
		picks := make([]kit.WhoPick, len(there))
		for i, a := range there {
			out := ""
			if a.out {
				out = box.Tx.RoomStartSignedOut()
			}
			picks[i] = kit.WhoPick{Key: "agent-" + a.engine, Label: kit.JoinWords(kit.EngineName(a.engine), out), On: func() bool { return d.Engine == a.engine }, Off: live.Just(a.out), Run: func() { s.runOn(d, a.engine) }}
		}
		kit.RenderWhoPicks(box.Palette, box.Tx.RoomStartAgent(), picks)
	})
}

// fewest is how many people the row keeps: a hive is at least two, and
// somebody has to come when people are brought in.
func (s *starter) fewest() int {
	if s.invite != "" {
		return 1
	}
	return 2
}

// whereCard is the computer d runs on, and the others it could. One that
// cannot open the project's files says why.
func (ctrl *Controller) whereCard(box kit.HiveBox, s *starter, d *memberDraft) {
	p, tx := box.Palette, box.Tx
	type where struct {
		home      string
		computers []Computer
	}
	live.From(func() where {
		w := where{home: ctrl.starterServer(s)}
		if w.computers = ctrl.host.Computers(tx, w.home); len(w.computers) < 2 && d.Computer == "" {
			w.computers = nil
		}
		return w
	}, func(w where) {
		if len(w.computers) == 0 {
			return
		}
		var why []string
		picks := make([]kit.WhoPick, len(w.computers))
		for i, pc := range w.computers {
			on, off := pc.ServerID, pc.Why != "" && !pc.CanSetUp
			if on == w.home {
				on = ""
			}
			if off {
				why = append(why, kit.JoinWords(pc.Label, pc.Why))
			}
			picks[i] = kit.WhoPick{Key: "on-" + pc.ServerID, Label: pc.Label, On: func() bool { return d.Computer == on }, Off: live.Just(off), Run: func() { ctrl.move(s, d, on) }}
		}
		kit.RenderWhoPicks(p, tx.RoomStartComputer(), picks)
		if len(why) > 0 {
			ui.Box().Key("where-why").Style(style.Width(style.Fill), style.Padding(0, 8, 4, 8)).Children(func() {
				ui.Text(strings.Join(why, "\n")).Style(style.FontSize(kit.FontLabel), style.LineHeight(1.4), style.TextColor(p.Muted), style.MinWidth(0))
			})
		}
	})
}

// problem is what keeps d from starting, or how setting its computer up goes.
type problem struct {
	d      *memberDraft
	text   string
	failed bool
	// setUp is the computer Set Up can fix it on, "" for none.
	setUp string
}

func (ctrl *Controller) problems(tx locales.Messages, s *starter) []problem {
	var out []problem
	for _, d := range s.team {
		text := ctrl.cannotStart(tx, s, d)
		if text == "" {
			continue
		}
		p := problem{d: d, text: text}
		pc, _ := ctrl.computerOf(tx, s, d)
		switch {
		case d.settingUp || d.setUpShown:
			p.text = tx.DevicePlacementSetupWaitingFmt(pc.Label)
		case d.setUpErr != "":
			p.text, p.failed = d.setUpErr, true
		}
		if pc.CanSetUp {
			p.setUp = pc.ServerID
		}
		out = append(out, p)
	}
	return out
}

// problemLine says what keeps one of the team from starting, with Set Up where
// that can fix it.
func (ctrl *Controller) problemLine(box kit.HiveBox, s *starter, now func() problem) {
	p, tx, d := box.Palette, box.Tx, now().d
	line := ui.Row().Key("hive-problem-"+strconv.Itoa(d.id)).Style(style.Width(style.Fill), style.Wrap(true), style.Gap(8), style.Align(style.Center), style.Padding(7, 14, 0, 14))
	kit.FadeIn(line, kit.MotionContextDisabled())
	line.Children(func() {
		ui.Text(live.Of(func() string { return now().text })).Style(style.FontSize(kit.FontBody), style.LineHeight(1.4), style.TextColor(p.Warning), style.When(func() bool { return now().failed }, style.TextColor(p.Danger)), style.Shrink(1), style.MinWidth(0))
		live.Show(func() bool { return now().setUp != "" }, func() {
			kit.SettingsButton("set-up", p, tx.RunElsewhereSetUp()).Style(style.NoShrink(true)).Disabled(live.Of(func() bool { return d.settingUp || s.busy })).OnClick(func() {
				server := now().setUp
				d.settingUp, d.setUpShown, d.setUpErr = true, false, ""
				ctrl.host.SetUpFileAccess(tx, server, func(problem string) {
					d.settingUp, d.setUpShown, d.setUpErr = false, problem == "", problem
				})
			})
		})
	})
}

// ---- How they work ----

// RenderHiveWays draws, among the buttons of a message box, how the hive will
// work: together or each alone, and whether it goes on until the job is done.
// A phone has room for the first, whose card then has both.
func (ctrl *Controller) RenderHiveWays(box kit.HiveBox) {
	live.From(func() *starter { return ctrl.startAt(box.Place()) }, func(s *starter) {
		if s == nil {
			return
		}
		tx, phone := box.Tx, kit.IsPhoneWorkspace()
		how := ctrl.wayChip(box, s, "hive-how", live.Of(func() string {
			if s.each {
				return tx.RoomModeEach()
			}
			return tx.RoomModeSplit()
		}), nil)
		how.Role(ui.RolePopUpButton).Expanded(live.Of(func() bool { return s.how }))
		kit.BindTouchClick(how, func() {
			open := !s.how
			s.closeCards()
			s.how = open
		})
		kit.AnchoredCard{Key: "hive-how-card-" + box.BlockID, Open: live.Field(func() *bool { return &s.how }), Width: 300, Surface: box.Surface, Above: 6}.
			Show(how, func() { ctrl.howCard(box, s, phone) })
		if phone {
			return
		}
		keeps := live.Of(func() bool { return s.keepGoing })
		on := ctrl.wayChip(box, s, "hive-until-done", live.Just(tx.RoomKeepGoingLabel()), keeps)
		on.Role(ui.RoleCheckBox).Checked(keeps).Tooltip(tx.RoomKeepGoingDesc())
		kit.BindTouchClick(on, func() { s.keepGoing = !s.keepGoing })
	})
}

// wayChip is a quiet button with words among those of the message box. One with
// on is a switch, and one without opens a card.
func (ctrl *Controller) wayChip(box kit.HiveBox, s *starter, key string, label func() string, on func() bool) ui.Element {
	p := box.Palette
	b := ui.ButtonBase().Key(key+"-"+box.BlockID).Style(style.Height(box.Height), style.Padding(0, 9), style.Radius(8), style.Gap(5), style.Align(style.Center), style.Shrink(1), style.MinWidth(0),
		style.TextColor(p.Muted), kit.Hovered(style.Background(p.Hover)), style.Pressed(style.Background(p.Pressed))).
		Label(label).Disabled(live.Of(func() bool { return s.busy }))
	if on != nil {
		b.Style(style.When(on, style.Background(p.Accent.Alpha(.12)), style.TextColor(p.AccentOnContainer)))
	}
	b.KeepFocus()
	still := kit.MotionContextDisabled()
	if !still {
		// It goes at once: the chat's own buttons take its place.
		b.Style(ui.Animate(&ui.Transition{
			Position: true, Width: true, Colors: true, Pose: true, Opacity: true, Animation: kit.MotionSelectionGlideAnim(kit.MotionContextMode()),
		}), style.Enter(style.X(-8), style.Opacity(0)))
	}
	kit.ApplyTouchPressScale(b, .97, still)
	b.Children(func() {
		if on != nil {
			live.Show(on, func() { kit.CheckIcon.View(11, style.Color{}).Style(style.NoShrink(true)) })
		}
		ui.Text(label).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightMedium), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0))
		if on == nil {
			kit.RenderDisclosureChevron(9, 1, 90, p.Muted)
		}
	})
	return b
}

// howCard chooses how the members work, and what they do about files.
func (ctrl *Controller) howCard(box kit.HiveBox, s *starter, untilDone bool) {
	p, tx := box.Palette, box.Tx
	for i, way := range [][2]string{{tx.RoomModeSplit(), tx.RoomModeSplitDesc()}, {tx.RoomModeEach(), tx.RoomModeEachDesc()}} {
		each := i == 1
		kit.WhoAct{Key: "way-" + strconv.Itoa(i), Label: way[0], Sub: way[1], On: func() bool { return s.each == each }, Run: func() { s.each = each }}.Render(p)
	}
	if untilDone {
		ui.Box().Key("how-line").Style(style.Width(style.Fill), style.Height(1), style.Margin(4, 8), style.Background(p.Border))
		kit.WhoAct{Key: "until-done", Label: tx.RoomKeepGoingLabel(), Sub: tx.RoomKeepGoingDesc(), On: func() bool { return s.keepGoing }, Run: func() { s.keepGoing = !s.keepGoing }}.Render(p)
	}
	live.Show(func() bool { return !s.each }, func() {
		files := ui.Column().Key("how-files").Style(style.Width(style.Fill))
		kit.ApplyCollapseTransition(files)
		files.Children(func() {
			names := []string{tx.RoomFilesKong(), tx.RoomFilesOwn(), tx.RoomFilesShared()}
			abouts := []string{tx.RoomFilesKongDesc(), tx.RoomFilesOwnDesc(), tx.RoomFilesSharedDesc()}
			picks := make([]kit.WhoPick, len(names))
			for i, name := range names {
				picks[i] = kit.WhoPick{Key: "files-" + strconv.Itoa(i), Label: name, On: func() bool { return s.files == i }, Run: func() { s.files = i }}
			}
			kit.RenderWhoPicks(p, tx.RoomFilesLabel(), picks)
			ui.Box().Style(style.Width(style.Fill), style.Padding(0, 8, 6, 8)).Children(func() {
				ui.Text(live.Of(func() string { return abouts[s.files] })).Style(style.FontSize(kit.FontLabel), style.LineHeight(1.4), style.TextColor(p.Muted), style.MinWidth(0))
			})
		})
	})
}

// HivePlaceholder says what to write in a message box that starts a hive.
func (ctrl *Controller) HivePlaceholder(tx locales.Messages, at kit.HivePlace) string {
	if s := ctrl.startAt(at); s != nil && s.each {
		return tx.RoomStartEachPlaceholder()
	}
	return tx.RoomStartPlaceholder()
}

// CloseHiveCard closes the card that shows over the row of people, and reports
// whether one did: Escape goes to it first.
func (ctrl *Controller) CloseHiveCard(at kit.HivePlace) bool {
	s := ctrl.startAt(at)
	return s != nil && s.closeCard()
}
