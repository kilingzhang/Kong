package room

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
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
func (ctrl *Controller) RenderHiveTeam(c *ui.Context, box kit.HiveBox) {
	s := ctrl.startAt(box.Place)
	if s == nil {
		return
	}
	box.PutAway = func() { ctrl.LeaveHiveStart(box.Place) }
	col := ui.Column(c.Key("hive-team-" + box.Place.BlockID)).FillWidth().MinWidth(0)
	kit.FadesOut(c, col, kit.MotionContextDisabled(c))
	col.Children(func() { ctrl.team(c, box, s) })
}

// team is the row of people, with what keeps any of them from starting below.
func (ctrl *Controller) team(c *ui.Context, box kit.HiveBox, s *starter) {
	ctrl.settle(box.Tx, s)
	looks := ctrl.looksOf(s)
	people := func() {
		for i := range s.team {
			ctrl.personChip(c, box, s, i, looks[i])
		}
	}
	row := ui.Row(c.Key("hive-people")).FillWidth().MinWidth(0).Gap(4).AlignItems(ui.Center).Padding(9, 9, 0, 9)
	if kit.IsPhoneWorkspace(c) {
		// One line that scrolls: the way to add somebody stays in reach.
		row.Children(func() {
			strip := ui.ScrollHorizontal(c.Key("hive-people-scroll")).MinWidth(0).Shrink(1).ScrollbarAxes(false, false).TrackScroll(&s.strip)
			strip.Children(func() {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(people)
			})
			kit.FadeStripEdges(strip, &s.strip, box.Surface.PopoverBg)
			ctrl.addChip(c, box, s)
		})
	} else {
		row.Wrap().Children(func() {
			people()
			ctrl.addChip(c, box, s)
		})
	}
	for _, d := range s.team {
		ctrl.problem(c, box, s, d)
	}
	if s.err != "" {
		note := ui.Box(c.Key("hive-start-err")).FillWidth().Padding(7, 14, 0, 14)
		kit.FadeIn(c, note, kit.MotionContextDisabled(c))
		note.Children(func() {
			ui.Text(c, s.err).FontSize(kit.FontBody).LineHeight(1.4).TextColor(box.Palette.Danger).Selectable().MinWidth(0)
		})
	}
}

// joins is how el, the i'th in the row, comes into it and goes: one after
// another as the row comes up, and popping in later, as the others make room.
func (ctrl *Controller) joins(c *ui.Context, s *starter, el ui.Element, i int) {
	if kit.MotionContextDisabled(c) {
		return
	}
	anim := kit.MotionSelectionGlideAnim(kit.MotionContextMode(c))
	el.Transition(ui.ElementTransition{
		Position: true, Colors: true, Animation: &anim,
		Enter:        &ui.Motion{Scale: .7, Opacity: 0},
		Exit:         &ui.Motion{Scale: .7, Opacity: 0},
		ExitDuration: 120 * time.Millisecond,
	})
	if ctrl.now().Sub(s.since) < teamRises {
		kit.RiseIn(c, el, 8, teamStep*time.Duration(i), false)
	}
}

// personChip is one of the team: its character, its name, and what it runs on,
// and the way to take it out, which only the chat's own agent has not.
func (ctrl *Controller) personChip(c *ui.Context, box kit.HiveBox, s *starter, i int, look agentproto.BotAvatar) {
	p, tx, d := box.Palette, box.Tx, s.team[i]
	name := ctrl.nameOf(d)
	runs := kit.EngineName(d.Engine)
	if d.Computer != "" && d.Computer != ctrl.starterServer(s) {
		runs = ctrl.host.ServerLabel(d.Computer) + " · " + runs
	}
	leads := i == 0 && s.invite == ""
	still := kit.MotionContextDisabled(c)
	whole := ui.Row(c.Key("hive-person-" + strconv.Itoa(d.id))).Radius(13).AlignItems(ui.Center).Shrink(0)
	ctrl.joins(c, s, whole, i)
	if s.newest == d {
		s.newest = nil
		glide := kit.MotionScrollGlideAnimForMode(kit.MotionContextMode(c))
		whole.ScrollIntoView(ui.ScrollIntoViewOptions{Animation: &glide})
	}
	if d.card || kit.TouchHover(c, whole) {
		whole.Background(p.Hover)
	}
	whole.Children(func() {
		ctrl.personButton(c, box, s, d, look, runs, leads)
		if !d.own {
			out := kit.RenderWhoOut(c, p, "hive-person-out", tx.RoomStartLeaveFmt(name)).Margin(0, 5, 0, 0)
			out.KeepFocus()
			kit.ApplyTouchPressScale(c, out, .9, still)
			kit.BindTouchClickEnabled(c, out.Disabled(s.busy), !s.busy, func() { takeOut(box, s, d) })
		}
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

// personButton is who a member of the team is. It opens the card about it.
func (ctrl *Controller) personButton(c *ui.Context, box kit.HiveBox, s *starter, d *memberDraft, look agentproto.BotAvatar, runs string, leads bool) {
	p, tx, name := box.Palette, box.Tx, ctrl.nameOf(d)
	right := float32(4)
	if d.own {
		right = 11
	}
	chip := ui.ButtonBase(c.Key("hive-person-who")).Padding(4, right, 4, 4).Radius(13).Gap(8).AlignItems(ui.Center).Justify(ui.Start).Shrink(0).
		Label(name).Description(runs).Role(ui.RolePopUpButton).Expanded(d.card).Disabled(s.busy)
	chip.KeepFocus()
	if chip.Pressed() {
		chip.Background(p.Pressed)
	}
	still := kit.MotionContextDisabled(c)
	kit.ApplyTouchPressScale(c, chip, .97, still)
	chip.Children(func() {
		face := ui.Box(c.Key("face")).Shrink(0)
		if !still {
			face.Transition(kit.HiveFaceFlight(c, s.roomID, d.name))
		}
		face.Children(func() {
			kit.RenderHiveFace(c, kit.BotFace{BotAvatar: look, ID: s.roomID + d.name, Still: !d.card && !chip.Hovered()}, teamFace)
		})
		ui.Column(c).MinWidth(0).Children(func() {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				ui.Text(c, name).FontSize(kit.FontBody).LineHeight(1.3).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
				if leads {
					tag := kit.RenderWhoTag(c, p, leadWords(tx, d.own))
					kit.FadeIn(c, tag, still)
				}
			})
			tone := p.Muted
			if ctrl.cannotStart(tx, s, d) != "" {
				tone = p.Warning
			}
			ui.Text(c, runs).FontSize(kit.FontLabel).LineHeight(1.3).TextColor(tone).SingleLine().Ellipsis("…").MaxWidth(170)
		})
	})
	kit.BindTouchClickEnabled(c, chip, !s.busy, func() {
		open := !d.card
		s.closeCards()
		d.card = open
	})
	kit.AnchoredCard{Key: "hive-person-card-" + box.Place.BlockID + "-" + strconv.Itoa(d.id), Open: &d.card, Width: kit.WhoCardWidth, Surface: box.Surface, Above: teamGap}.
		Show(c, chip, func() { ctrl.personCard(c, box, s, d, look, leads) })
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
func (ctrl *Controller) addChip(c *ui.Context, box kit.HiveBox, s *starter) {
	p, tx := box.Palette, box.Tx
	if len(s.team) >= mostMembers {
		return
	}
	only, one := ctrl.onlyChoice(tx, s)
	add := ui.ButtonBase(c.Key("hive-person-add")).Size(teamFace, teamFace).Radius(kit.BotPictureRadius(teamFace)).Center().Shrink(0).Margin(4, 2, 4, 4).
		Label(tx.RoomStartAdd()).Tooltip(tx.RoomStartAdd()).Disabled(s.busy)
	if !one {
		add.Role(ui.RolePopUpButton).Expanded(s.adding)
	}
	add.KeepFocus()
	tone, bg := p.Muted, p.Text.Alpha(.055)
	if s.adding || kit.TouchHover(c, add) || add.Pressed() {
		tone, bg = p.Text, p.Text.Alpha(.1)
	}
	add.Background(bg)
	ctrl.joins(c, s, add, len(s.team))
	kit.ApplyTouchPressScale(c, add, .92, kit.MotionContextDisabled(c))
	add.Children(func() { kit.NewTabIcon.View(c, 14, tone) })
	kit.BindTouchClickEnabled(c, add, !s.busy, func() {
		open := !s.adding && !one
		s.closeCards()
		if s.adding = open; one {
			ctrl.addTo(s, only)
		}
	})
	kit.AnchoredCard{Key: "hive-add-card-" + box.Place.BlockID, Open: &s.adding, Width: 264, Surface: box.Surface, Above: teamGap + 4}.
		Show(c, add, func() { ctrl.addCard(c, box, s) })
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
func (ctrl *Controller) addCard(c *ui.Context, box kit.HiveBox, s *starter) {
	p, tx, server := box.Palette, box.Tx, ctrl.starterServer(s)
	kit.RenderWhoHint(c, p, tx.RoomStartAddHint())
	add := func(a kit.HiveAgent) { ctrl.addTo(s, a) }
	some := false
	for _, eng := range agentproto.AgentEngines {
		if has, _ := ctrl.host.Installed(server, eng); !has {
			continue
		}
		some = true
		why := ""
		if ctrl.host.SignedOut(server, eng) {
			why = tx.RoomStartSignedOut()
		}
		kit.WhoAct{Key: "add-" + eng, Icon: kit.EngineBrandIcon(eng), Label: kit.EngineName(eng), Sub: why, Off: why != "", Run: func() { add(kit.HiveAgent{Engine: eng}) }}.Render(c, p)
	}
	if !some {
		eng := ctrl.host.DefaultEngine(server)
		kit.WhoAct{Key: "add-" + eng, Icon: kit.EngineBrandIcon(eng), Label: kit.EngineName(eng), Run: func() { add(kit.HiveAgent{Engine: eng}) }}.Render(c, p)
	}
	for _, pc := range ctrl.host.Computers(tx, server) {
		if pc.ServerID == server {
			continue
		}
		ctrl.host.LoadAgents(pc.ServerID)
		kit.WhoAct{Key: "add-on-" + pc.ServerID, Icon: kit.WSDeviceIcon, Label: tx.RoomOnComputerFmt(pc.Label), Sub: pc.Why, Off: pc.Why != "" && !pc.CanSetUp, Run: func() {
			add(kit.HiveAgent{Engine: ctrl.host.DefaultEngine(pc.ServerID), Computer: pc.ServerID})
		}}.Render(c, p)
	}
}

// personCard is one of the team up close: who it is, the agent, the model, and
// the computer it runs on, and what the person can change about it.
func (ctrl *Controller) personCard(c *ui.Context, box kit.HiveBox, s *starter, d *memberDraft, look agentproto.BotAvatar, leads bool) {
	p, tx, name := box.Palette, box.Tx, ctrl.nameOf(d)
	about := tx.RoomStartOther()
	switch {
	case d.own:
		about = tx.RoomStartOwnFmt(name)
	case leads:
		about = tx.RoomStartFirstFmt(name)
	case s.invite != "":
		about = tx.RoomInviteDesc()
	}
	kit.RenderWhoHead(c, p, kit.WhoLook{Face: &kit.BotFace{BotAvatar: look, ID: "card" + s.roomID + d.name}}, name, about)
	if d.own {
		return
	}
	server := ctrl.serverOfDraft(s, d)
	var agents []kit.WhoPick
	for _, eng := range agentproto.AgentEngines {
		if has, _ := ctrl.host.Installed(server, eng); !has && eng != d.Engine {
			continue
		}
		label, out := kit.EngineName(eng), ctrl.host.SignedOut(server, eng)
		if out {
			label += " · " + tx.RoomStartSignedOut()
		}
		agents = append(agents, kit.WhoPick{Key: "agent-" + eng, Label: label, On: d.Engine == eng, Off: out, Run: func() { s.runOn(d, eng) }})
	}
	kit.RenderWhoPicks(c, p, tx.RoomStartAgent(), agents)
	kit.RenderWhoPart(c, "model", func() {
		ctrl.host.RenderAgentFields(c, p, kit.ModelRuntimeFieldsOpts{
			Key: "hive-" + box.Place.BlockID + "-" + strconv.Itoa(d.id), ServerID: server,
			Engine: &d.Engine, Model: &d.Model, Effort: &d.Effort, ServiceTier: &d.Tier, Picker: &d.picker,
		})
	})
	ctrl.whereCard(c, box, s, d)
	if s.invite == "" && !leads && s.at.SessionID == "" {
		kit.WhoAct{Key: "leads", Label: tx.RoomStartLeadsFmt(name), Run: func() {
			s.closeCards()
			s.leads(d)
		}}.Render(c, p)
	}
	kit.WhoAct{Key: "leave", Label: tx.RoomStartLeaveFmt(name), Danger: true, Run: func() { takeOut(box, s, d) }}.Render(c, p)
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
func (ctrl *Controller) whereCard(c *ui.Context, box kit.HiveBox, s *starter, d *memberDraft) {
	p, tx, home := box.Palette, box.Tx, ctrl.starterServer(s)
	computers := ctrl.host.Computers(tx, home)
	if len(computers) < 2 && d.Computer == "" {
		return
	}
	var why []string
	var picks []kit.WhoPick
	for _, pc := range computers {
		sid := pc.ServerID
		if sid == home {
			sid = ""
		}
		off := pc.Why != "" && !pc.CanSetUp
		if off {
			why = append(why, pc.Label+" · "+pc.Why)
		}
		picks = append(picks, kit.WhoPick{Key: "on-" + pc.ServerID, Label: pc.Label, On: d.Computer == sid, Off: off, Run: func() { ctrl.move(s, d, sid) }})
	}
	kit.RenderWhoPicks(c, p, tx.RoomStartComputer(), picks)
	if len(why) > 0 {
		ui.Box(c.Key("where-why")).FillWidth().Padding(0, 8, 4, 8).Children(func() {
			ui.Text(c, strings.Join(why, "\n")).FontSize(kit.FontLabel).LineHeight(1.4).TextColor(p.Muted).MinWidth(0)
		})
	}
}

// problem says what keeps d from starting, with Set Up where that can fix it.
func (ctrl *Controller) problem(c *ui.Context, box kit.HiveBox, s *starter, d *memberDraft) {
	p, tx := box.Palette, box.Tx
	why := ctrl.cannotStart(tx, s, d)
	if why == "" {
		return
	}
	pc, _ := ctrl.computerOf(tx, s, d)
	line := ui.Row(c.Key("hive-problem-"+strconv.Itoa(d.id))).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Padding(7, 14, 0, 14)
	kit.FadeIn(c, line, kit.MotionContextDisabled(c))
	line.Children(func() {
		text, tone := why, p.Warning
		switch {
		case d.settingUp || d.setUpShown:
			text = tx.DevicePlacementSetupWaitingFmt(pc.Label)
		case d.setUpErr != "":
			text, tone = d.setUpErr, p.Danger
		}
		ui.Text(c, text).FontSize(kit.FontBody).LineHeight(1.4).TextColor(tone).Shrink(1).MinWidth(0)
		if pc.CanSetUp {
			kit.SettingsButton(c, "set-up", p, tx.RunElsewhereSetUp()).Shrink(0).Disabled(d.settingUp || s.busy).OnClick(func() {
				d.settingUp, d.setUpShown, d.setUpErr = true, false, ""
				ctrl.host.SetUpFileAccess(tx, pc.ServerID, func(problem string) {
					d.settingUp, d.setUpShown, d.setUpErr = false, problem == "", problem
				})
			})
		}
	})
}

// ---- How they work ----

// RenderHiveWays draws, among the buttons of a message box, how the hive will
// work: together or each alone, and whether it goes on until the job is done.
// A phone has room for the first, whose card then has both.
func (ctrl *Controller) RenderHiveWays(c *ui.Context, box kit.HiveBox) {
	s := ctrl.startAt(box.Place)
	if s == nil {
		return
	}
	tx, phone := box.Tx, kit.IsPhoneWorkspace(c)
	label := tx.RoomModeSplit()
	if s.each {
		label = tx.RoomModeEach()
	}
	how := ctrl.wayChip(c, box, s, "hive-how", label, false, true)
	how.Role(ui.RolePopUpButton).Expanded(s.how)
	kit.BindTouchClickEnabled(c, how, !s.busy, func() {
		open := !s.how
		s.closeCards()
		s.how = open
	})
	kit.AnchoredCard{Key: "hive-how-card-" + box.Place.BlockID, Open: &s.how, Width: 300, Surface: box.Surface, Above: 6}.
		Show(c, how, func() { ctrl.howCard(c, box, s, phone) })
	if phone {
		return
	}
	on := ctrl.wayChip(c, box, s, "hive-until-done", tx.RoomKeepGoingLabel(), s.keepGoing, false)
	on.Role(ui.RoleCheckBox).Checked(s.keepGoing).Tooltip(tx.RoomKeepGoingDesc())
	kit.BindTouchClickEnabled(c, on, !s.busy, func() { s.keepGoing = !s.keepGoing })
}

// wayChip is a quiet button with words among those of the message box.
func (ctrl *Controller) wayChip(c *ui.Context, box kit.HiveBox, s *starter, key, label string, on, opens bool) ui.Element {
	p := box.Palette
	b := ui.ButtonBase(c.Key(key+"-"+box.Place.BlockID)).Height(box.Height).Padding(0, 9).Radius(8).Gap(5).AlignItems(ui.Center).Shrink(1).MinWidth(0).Label(label).Disabled(s.busy)
	b.KeepFocus()
	switch {
	case b.Pressed():
		b.Background(p.Pressed)
	case kit.TouchHover(c, b):
		b.Background(p.Hover)
	case on:
		b.Background(p.Accent.Alpha(.12))
	}
	still := kit.MotionContextDisabled(c)
	if !still {
		anim := kit.MotionSelectionGlideAnim(kit.MotionContextMode(c))
		b.Transition(ui.ElementTransition{
			Position: true, Width: true, Colors: true, Animation: &anim,
			// It goes at once: the chat's own buttons take its place.
			Enter: &ui.Motion{X: -8, Opacity: 0},
		})
	}
	kit.ApplyTouchPressScale(c, b, .97, still)
	b.Children(func() {
		tone := p.Muted
		if on {
			tone = p.AccentOnContainer
			kit.CheckIcon.View(c, 11, tone).Shrink(0)
		}
		ui.Text(c, label).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(tone).SingleLine().Ellipsis("…").MinWidth(0)
		if opens {
			kit.RenderDisclosureChevron(c, 9, 1, 90, tone)
		}
	})
	return b
}

// howCard chooses how the members work, and what they do about files.
func (ctrl *Controller) howCard(c *ui.Context, box kit.HiveBox, s *starter, untilDone bool) {
	p, tx := box.Palette, box.Tx
	for i, way := range [][2]string{{tx.RoomModeSplit(), tx.RoomModeSplitDesc()}, {tx.RoomModeEach(), tx.RoomModeEachDesc()}} {
		each := i == 1
		kit.WhoAct{Key: "way-" + strconv.Itoa(i), Label: way[0], Sub: way[1], Choice: true, On: s.each == each, Run: func() { s.each = each }}.Render(c, p)
	}
	if untilDone {
		ui.Box(c.Key("how-line")).FillWidth().Height(1).Margin(4, 8).Background(p.Border)
		kit.WhoAct{Key: "until-done", Label: tx.RoomKeepGoingLabel(), Sub: tx.RoomKeepGoingDesc(), Choice: true, On: s.keepGoing, Run: func() { s.keepGoing = !s.keepGoing }}.Render(c, p)
	}
	if s.each {
		return
	}
	files := ui.Column(c.Key("how-files")).FillWidth()
	kit.ApplyCollapseTransition(c, files)
	files.Children(func() {
		names := []string{tx.RoomFilesKong(), tx.RoomFilesOwn(), tx.RoomFilesShared()}
		picks := make([]kit.WhoPick, len(names))
		for i, name := range names {
			picks[i] = kit.WhoPick{Key: "files-" + strconv.Itoa(i), Label: name, On: s.files == i, Run: func() { s.files = i }}
		}
		kit.RenderWhoPicks(c, p, tx.RoomFilesLabel(), picks)
		ui.Box(c).FillWidth().Padding(0, 8, 6, 8).Children(func() {
			about := []string{tx.RoomFilesKongDesc(), tx.RoomFilesOwnDesc(), tx.RoomFilesSharedDesc()}[s.files]
			ui.Text(c, about).FontSize(kit.FontLabel).LineHeight(1.4).TextColor(p.Muted).MinWidth(0)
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
