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
	// teamFace is the size of a character in the row of the team, teamCard the
	// width of the card it opens, and teamGap how far over it that floats, clear
	// of the box the row is in.
	teamFace = float32(34)
	teamCard = float32(318)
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
		runs += " · " + ctrl.host.ServerLabel(d.Computer)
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
			out := removeButton(c, p, "hive-person-out", tx.RoomStartLeaveFmt(name)).Margin(0, 5, 0, 0)
			out.KeepFocus()
			kit.ApplyTouchPressScale(c, out, .9, still)
			kit.BindTouchClickEnabled(c, out.Disabled(s.busy), !s.busy, func() { takeOut(box, s, d) })
		}
	})
}

// removeButton is the cross that takes a person out of a hive.
func removeButton(c *ui.Context, p kit.Palette, key, label string) ui.Element {
	w, h := float32(20), float32(20)
	if kit.UsesTouchControls(c) || kit.IsPhoneWorkspace(c) {
		w, h = 30, 40
	}
	b := ui.ButtonBase(c.Key(key)).Size(w, h).Radius(6).Center().Shrink(0).Label(label).Tooltip(label)
	tone := p.Tertiary
	switch {
	case b.Pressed():
		b.Background(p.Pressed)
		tone = p.Text
	case kit.TouchHover(c, b):
		b.Background(p.Text.Alpha(.08))
		tone = p.Text
	}
	b.Children(func() { kit.CloseIcon.View(c, 11, tone) })
	return b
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
					tag := leadTag(c, p, tx, d.own)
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
	kit.AnchoredCard{Key: "hive-person-card-" + box.Place.BlockID + "-" + strconv.Itoa(d.id), Open: &d.card, Width: teamCard, Surface: box.Surface, Above: teamGap}.
		Show(c, chip, func() { ctrl.personCard(c, box, s, d, look, leads) })
}

// leadTag marks the member that leads. here says that it is the very chat the
// person is in.
func leadTag(c *ui.Context, p kit.Palette, tx locales.Messages, here bool) ui.Element {
	words := tx.RoomLeadTag()
	if here {
		words = tx.RoomLeadTagHere()
	}
	tag := ui.Box(c.Key("lead")).Padding(0, 5).Radius(5).Background(p.Text.Alpha(.07)).Shrink(0)
	tag.Children(func() {
		ui.Text(c, words).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Muted).SingleLine()
	})
	return tag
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

// cardHint is a quiet line at the top of a card, or above a group in it.
func cardHint(c *ui.Context, p kit.Palette, text string) {
	ui.Box(c).FillWidth().Padding(5, 8, 3, 8).Children(func() {
		ui.Text(c, text).FontSize(kit.FontLabel).TextColor(p.Muted)
	})
}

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
	cardHint(c, p, tx.RoomStartAddHint())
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
		cardRow{key: "add-" + eng, icon: kit.EngineBrandIcon(eng), label: kit.EngineName(eng), sub: why, off: why != "", run: func() { add(kit.HiveAgent{Engine: eng}) }}.draw(c, box)
	}
	if !some {
		eng := ctrl.host.DefaultEngine(server)
		cardRow{key: "add-" + eng, icon: kit.EngineBrandIcon(eng), label: kit.EngineName(eng), run: func() { add(kit.HiveAgent{Engine: eng}) }}.draw(c, box)
	}
	for _, pc := range ctrl.host.Computers(tx, server) {
		if pc.ServerID == server {
			continue
		}
		ctrl.host.LoadAgents(pc.ServerID)
		cardRow{key: "add-on-" + pc.ServerID, icon: kit.WSDeviceIcon, label: tx.RoomOnComputerFmt(pc.Label), sub: pc.Why, off: pc.Why != "" && !pc.CanSetUp, run: func() {
			add(kit.HiveAgent{Engine: ctrl.host.DefaultEngine(pc.ServerID), Computer: pc.ServerID})
		}}.draw(c, box)
	}
}

// cardRow is a line of a card that does something, or is one of a choice.
type cardRow struct {
	key        string
	icon       kit.IconRef
	label, sub string
	// choice marks one of several, and on the one that is chosen.
	choice, on bool
	off        bool
	tone       ui.Color
	run        func()
}

func (r cardRow) draw(c *ui.Context, box kit.HiveBox) {
	p := box.Palette
	row := ui.ButtonBase(c.Key(r.key)).FillWidth().MinWidth(0).MinHeight(kit.WorkspaceControlSize(c, 34)).Padding(6, 8).Radius(9).Gap(10).
		AlignItems(ui.Center).Justify(ui.Start).Label(r.label).Description(r.sub).Disabled(r.off)
	row.KeepFocus()
	if r.choice {
		row.Role(ui.RoleMenuItemRadio).Checked(r.on)
	}
	switch {
	case r.off:
		row.Opacity(.55)
	case row.Pressed():
		row.Background(p.Pressed)
	case kit.TouchHover(c, row):
		row.Background(p.Hover)
	}
	kit.ApplyHoverColorTransition(c, row)
	tone := p.Text
	if r.tone != (ui.Color{}) {
		tone = r.tone
	}
	row.Children(func() {
		if r.icon != (kit.IconRef{}) {
			ui.Box(c).Size(26, 26).Radius(8).Center().Shrink(0).Background(p.Text.Alpha(.06)).Children(func() { r.icon.DrawView(c, 14, p.Text, 0, false) })
		}
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, r.label).FontSize(kit.FontBody).LineHeight(1.35).FontWeight(kit.WeightMedium).TextColor(tone).MinWidth(0)
			if r.sub != "" {
				ui.Text(c, r.sub).FontSize(kit.FontLabel).LineHeight(1.35).TextColor(p.Muted).MinWidth(0)
			}
		})
		if r.on {
			kit.CheckIcon.View(c, 13, p.Accent).Shrink(0)
		}
	})
	kit.BindTouchClickEnabled(c, row, !r.off, r.run)
}

// pick is one of a few short choices that stand side by side in a card.
func pick(c *ui.Context, p kit.Palette, key, label string, on, off bool, run func()) {
	h, font := float32(28), kit.FontBody
	if kit.UsesTouchControls(c) || kit.IsPhoneWorkspace(c) {
		h, font = 36, kit.FontReading
	}
	b := ui.ButtonBase(c.Key(key)).Height(h).Padding(0, 11).Radius(h / 2).Center().MinWidth(0).MaxWidthPercent(100).Label(label).Role(ui.RoleRadio).Checked(on).Disabled(off)
	b.KeepFocus()
	tone, line, weight := p.Text, p.BorderStrong, kit.WeightRegular
	switch {
	case on:
		tone, line, weight = p.AccentOnContainer, p.Accent, kit.WeightStrong
		b.Background(p.Accent.Alpha(.08))
	case off:
		b.Opacity(.5)
	case b.Pressed() || kit.TouchHover(c, b):
		b.Background(p.Hover)
	}
	b.Border(1, line)
	kit.ApplyHoverColorTransition(c, b)
	kit.ApplyTouchPressScale(c, b, .96, kit.MotionContextDisabled(c))
	b.Children(func() {
		ui.Text(c, label).FontSize(font).FontWeight(weight).TextColor(tone).SingleLine().Ellipsis("…").MinWidth(0)
	})
	if !on {
		kit.BindTouchClickEnabled(c, b, !off, run)
	}
}

// picks lays short choices out, with what they are about above.
func picks(c *ui.Context, p kit.Palette, label string, content func()) {
	ui.Column(c.Key(label)).FillWidth().Padding(6, 8, 4, 8).Children(func() {
		formField(c, p, label, func() { ui.Row(c).FillWidth().Wrap().Gap(6).Children(content) })
	})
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
	ui.Row(c.Key("who")).FillWidth().Padding(6, 8, 4, 8).Gap(11).AlignItems(ui.Center).Children(func() {
		kit.RenderHiveFace(c, kit.BotFace{BotAvatar: look, ID: "card" + s.roomID + d.name}, 40)
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, name).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text)
			ui.Text(c, about).FontSize(kit.FontBody).LineHeight(1.4).TextColor(p.Muted).MinWidth(0)
		})
	})
	if d.own {
		return
	}
	server := ctrl.serverOfDraft(s, d)
	picks(c, p, tx.RoomStartAgent(), func() {
		for _, eng := range agentproto.AgentEngines {
			if has, _ := ctrl.host.Installed(server, eng); !has && eng != d.Engine {
				continue
			}
			label, out := kit.EngineName(eng), ctrl.host.SignedOut(server, eng)
			if out {
				label += " · " + tx.RoomStartSignedOut()
			}
			pick(c, p, "agent-"+eng, label, d.Engine == eng, out, func() { s.runOn(d, eng) })
		}
	})
	ui.Column(c.Key("model")).FillWidth().Padding(6, 8, 4, 8).Children(func() {
		ctrl.host.RenderAgentFields(c, p, kit.ModelRuntimeFieldsOpts{
			Key: "hive-" + box.Place.BlockID + "-" + strconv.Itoa(d.id), ServerID: server,
			Engine: &d.Engine, Model: &d.Model, Effort: &d.Effort, ServiceTier: &d.Tier, Picker: &d.picker,
		})
	})
	ctrl.whereCard(c, box, s, d)
	foot := func(row cardRow) { row.draw(c, box) }
	if s.invite == "" && !leads && s.at.SessionID == "" {
		foot(cardRow{key: "leads", label: tx.RoomStartLeadsFmt(name), run: func() {
			s.closeCards()
			s.leads(d)
		}})
	}
	foot(cardRow{key: "leave", label: tx.RoomStartLeaveFmt(name), tone: p.Danger, run: func() { takeOut(box, s, d) }})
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
	picks(c, p, tx.RoomStartComputer(), func() {
		for _, pc := range computers {
			sid := pc.ServerID
			if sid == home {
				sid = ""
			}
			off := pc.Why != "" && !pc.CanSetUp
			if off {
				why = append(why, pc.Label+" · "+pc.Why)
			}
			pick(c, p, "on-"+pc.ServerID, pc.Label, d.Computer == sid, off, func() { ctrl.move(s, d, sid) })
		}
	})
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
	b := ui.ButtonBase(c.Key(key+"-"+box.Place.BlockID)).Height(box.Height).Padding(0, 9).Radius(8).Gap(5).AlignItems(ui.Center).Shrink(0).Label(label).Disabled(s.busy)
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
		ui.Text(c, label).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(tone).SingleLine()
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
		cardRow{key: "way-" + strconv.Itoa(i), label: way[0], sub: way[1], choice: true, on: s.each == each, run: func() { s.each = each }}.draw(c, box)
	}
	if untilDone {
		ui.Box(c.Key("how-line")).FillWidth().Height(1).Margin(4, 8).Background(p.Border)
		cardRow{key: "until-done", label: tx.RoomKeepGoingLabel(), sub: tx.RoomKeepGoingDesc(), choice: true, on: s.keepGoing, run: func() { s.keepGoing = !s.keepGoing }}.draw(c, box)
	}
	if s.each {
		return
	}
	files := ui.Column(c.Key("how-files")).FillWidth()
	kit.ApplyCollapseTransition(c, files)
	files.Children(func() {
		names := []string{tx.RoomFilesKong(), tx.RoomFilesOwn(), tx.RoomFilesShared()}
		picks(c, p, tx.RoomFilesLabel(), func() {
			for i, name := range names {
				pick(c, p, "files-"+strconv.Itoa(i), name, s.files == i, false, func() { s.files = i })
			}
		})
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
