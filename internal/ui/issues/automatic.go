package issues

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// Link automatically (docs/specs/tasks.md 3.4): Kong reads a chat and proposes
// which tasks its turns belong to. The user changes that as they like, and
// nothing is linked before they accept it.

// autoState is what Kong found for one chat, and what the user made of it.
type autoState struct {
	reading bool
	err     error
	got     *agentproto.IssueAnalysis
	cards   []*autoCard
	// lastID names the cards apart.
	lastID int
	// off are the commits and chats the user took out, by their key.
	off map[string]bool
	// later is what the turns to come are for: a card, laterNow for the task the
	// chat works on anyway, or laterNone. laterSet says that the user chose it.
	later    int
	laterSet bool
	// home is the computer that keeps the new tasks.
	home string
	// saving is the acceptance under way, or its undo.
	saving bool
	fault  string
	// undo takes the acceptance back, which linked the tasks in linked.
	undo   *agentproto.IssueUndo
	linked []agentproto.IssueRef
}

const (
	laterNone = 0
	laterNow  = -1
)

// autoCard is one stretch of the chat with its task.
type autoCard struct {
	id int
	agentproto.IssueStretch
	// byHand marks one the user added, and changed one that is no longer as it
	// was proposed.
	byHand, changed bool
	// fresh says that its task is a new one, whose title the user can write.
	fresh bool
}

func (st *autoState) card(id int) *autoCard {
	for _, cd := range st.cards {
		if cd.id == id {
			return cd
		}
	}
	return nil
}

func (st *autoState) add(part agentproto.IssueStretch) *autoCard {
	st.lastID++
	cd := &autoCard{id: st.lastID, IssueStretch: part, fresh: part.Issue.ID == "" && part.Issue.Title != ""}
	st.cards = append(st.cards, cd)
	slices.SortStableFunc(st.cards, func(a, b *autoCard) int { return a.From - b.From })
	return cd
}

// linked reports whether a card only shows what is linked already.
func (cd *autoCard) linked() bool { return cd.Linked && !cd.changed }

func (cd *autoCard) worksOn() bool { return cd.Relation == agentproto.RelationWorksOn }

// chosen reports whether a card has a task.
func (cd *autoCard) chosen() bool {
	return cd.Issue.ID != "" || strings.TrimSpace(cd.Issue.Title) != ""
}

func sameTask(a, b agentproto.IssueRef) bool {
	return a.Is(b) || a.ID == "" && b.ID == "" && strings.TrimSpace(a.Title) == strings.TrimSpace(b.Title)
}

// clash finds a card whose turns another one before it has for another task. A
// turn works for one task.
func (st *autoState) clash(cd *autoCard) *autoCard {
	for _, o := range st.cards {
		if o == cd {
			return nil
		}
		if o.worksOn() && cd.worksOn() && o.From <= cd.To && cd.From <= o.To && !sameTask(o.Issue, cd.Issue) {
			return o
		}
	}
	return nil
}

func (st *autoState) ready() bool {
	return len(st.cards) > 0 && !slices.ContainsFunc(st.cards, func(cd *autoCard) bool { return !cd.chosen() || st.clash(cd) != nil })
}

// laterChoice is what the turns to come are for: what the user chose while that
// is still there, and otherwise the task of the last stretch.
func (st *autoState) laterChoice(now *agentproto.IssueBinding) int {
	if st.laterSet {
		if cd := st.card(st.later); st.later == laterNone || st.later == laterNow && now != nil || cd != nil && cd.worksOn() {
			return st.later
		}
	}
	for _, cd := range slices.Backward(st.cards) {
		if cd.worksOn() {
			return cd.id
		}
	}
	if now != nil {
		return laterNow
	}
	return laterNone
}

// accepted is what the user left, as the chat's computer takes it.
func (st *autoState) accepted(now *agentproto.IssueBinding) agentproto.IssueAcceptInput {
	in := agentproto.IssueAcceptInput{Home: st.home}
	later := st.laterChoice(now)
	for _, cd := range st.cards {
		part := cd.IssueStretch
		part.Span, part.Chats = st.got.Span(part.From, part.To), nil
		part.Issue.Title = strings.TrimSpace(part.Issue.Title)
		part.Linked = cd.linked()
		if cd.worksOn() {
			for _, l := range st.got.LinksIn(part.Span) {
				switch off := st.off[l.Key()]; {
				case l.Kind == agentproto.ResourceSession && !off:
					part.Chats = append(part.Chats, l.Resource)
				case l.Kind == agentproto.ResourceCommit && off && !slices.Contains(in.Except, l.ID):
					in.Except = append(in.Except, l.ID)
				}
			}
		}
		if in.Stretches = append(in.Stretches, part); cd.id == later {
			in.Later = len(in.Stretches)
		}
	}
	if later == laterNow && now != nil {
		in.Stretches = append(in.Stretches, agentproto.IssueStretch{
			Issue: now.IssueRef, Relation: agentproto.RelationWorksOn, Span: agentproto.IssueSpan{FromMs: now.SinceMs}, Linked: true,
		})
		in.Later = len(in.Stretches)
	}
	return in
}

func (ctl *Controller) auto(sessionID string) *autoState {
	st := ctl.autos[sessionID]
	if st == nil {
		st = &autoState{off: map[string]bool{}}
		ctl.autos[sessionID] = st
	}
	return st
}

// linkAutomatically has Kong read a chat, and shows what it finds beside it. A
// proposal the user has not answered yet is shown again.
func (ctl *Controller) linkAutomatically(sessionID string) {
	if st := ctl.auto(sessionID); st.got == nil || st.undo != nil {
		ctl.readChat(sessionID)
	}
	ctl.host.OpenAutomatic(sessionID)
}

func (ctl *Controller) readChat(sessionID string) {
	if ctl.auto(sessionID).reading {
		return
	}
	st := &autoState{off: map[string]bool{}, reading: true}
	ctl.autos[sessionID] = st
	ctl.issues().Analyze(sessionID, func(got agentproto.IssueAnalysis, err error) {
		if st.reading = false; err != nil {
			st.err = err
			return
		}
		st.got = &got
		for _, part := range got.Stretches {
			st.add(part)
		}
	})
}

// dropAutomatic puts a proposal away and closes its tab.
func (ctl *Controller) dropAutomatic(sessionID string) {
	delete(ctl.autos, sessionID)
	ctl.host.CloseAutomatic(sessionID)
}

func (ctl *Controller) acceptAutomatic(tx locales.Messages, sess agentproto.Session) {
	st := ctl.auto(sess.ID)
	if st.saving || !st.ready() {
		return
	}
	st.saving, st.fault = true, ""
	in := st.accepted(sess.Issue)
	ctl.issues().Accept(sess.ID, in, func(undo agentproto.IssueUndo, err error) {
		if st.saving = false; err != nil {
			st.fault = ctl.host.FormatError(err)
			return
		}
		st.undo = &undo
		made := slices.Clone(undo.Made)
		for _, part := range in.Stretches {
			ref := part.Issue
			if ref.ID == "" {
				i := slices.IndexFunc(made, func(m agentproto.IssueRef) bool { return m.Title == ref.Title })
				if i < 0 {
					continue
				}
				ref = made[i]
			}
			if !slices.ContainsFunc(st.linked, ref.Is) {
				st.linked = append(st.linked, ref)
			}
		}
	})
}

func (ctl *Controller) undoAutomatic(sessionID string) {
	st := ctl.auto(sessionID)
	if st.saving || st.undo == nil {
		return
	}
	st.saving, st.fault = true, ""
	ctl.issues().UndoAccept(sessionID, *st.undo, func(err error) {
		if st.saving = false; err != nil {
			st.fault = ctl.host.FormatError(err)
			return
		}
		// The proposal is there again, as the user left it.
		st.undo, st.linked = nil, nil
	})
}

// found is what Kong found for a chat while it is drawn.
type found struct {
	*pen
	a  ChatArgs
	id string
	st *autoState
}

// RenderAutomatic draws what Kong found for a chat, as a tab beside it.
func (ctl *Controller) RenderAutomatic(a ChatArgs) {
	d := ctl.pen(a.Args)
	type tab struct {
		id string
		st *autoState
		// done says that it was linked, and asked that Kong made its proposal.
		done, asked bool
	}
	live.From(func() tab {
		id := a.Now().Session.ID
		st := ctl.auto(id)
		return tab{id, st, st.undo != nil, st.got != nil}
	}, func(now tab) {
		f := found{d, a, now.id, now.st}
		ui.Column().Key("issue-auto-"+now.id).Style(wide, s.Height(s.Fill), s.MinHeight(0)).Label(d.tx.IssueLinkAutomatically()).Children(func() {
			switch {
			case now.done:
				f.done()
			case now.asked:
				f.cards()
			default:
				f.start()
			}
		})
	})
}

// start is the tab while there is no proposal: before the user asks for one,
// while Kong reads, and when that failed.
func (f found) start() {
	tx, st, host := f.tx, f.st, f.ctl.host
	type standing struct {
		reading, failed, noModel bool
		fault                    string
	}
	home := func() string { return host.ChatLink(f.a.Now().Session).Device }
	read := func() { f.ctl.readChat(f.id) }
	ui.Column().Style(wide, s.Grow(1), s.Padding(0, 28, 60, 28), s.Gap(10), centre).Children(func() {
		live.From(func() standing {
			if st.reading || st.err == nil {
				return standing{reading: st.reading}
			}
			at := standing{failed: true, noModel: agentchat.NoModel(st.err), fault: host.FormatError(st.err)}
			if at.noModel {
				at.fault = tx.IssueAutoNoModel(host.DeviceLabel(home()))
			}
			return at
		}, func(at standing) {
			ui.Box().Style(square(28)).Children(func() {
				if at.reading {
					kit.RenderPixelOrbitSpinner(20, f.th.Dark, f.p, f.still)
					return
				}
				kit.AgentSparkIcon.DrawView(22, f.p.Accent, sfsymbols.Medium, true)
			})
			head, text := tx.IssueLinkAutomatically(), tx.IssueAutoText()
			switch {
			case at.reading:
				head, text = tx.IssueAutoReading(), tx.IssueAutoReadingText()
			case at.failed:
				head, text = tx.IssueAutoFailed(), at.fault
			}
			f.text(head, kit.FontHeading, kit.WeightStrong, f.p.Text).Style(s.TextAlign(s.Center), s.MarginTop(4))
			f.text(text, kit.FontBody, kit.WeightRegular, f.tones.Secondary).Style(s.LineHeight(1.5), s.TextAlign(s.Center), s.MaxWidth(320))
			if at.reading {
				return
			}
			ui.Row().Style(s.Gap(8), s.MarginTop(8)).Children(func() {
				switch {
				case !at.failed:
					f.accent("read", tx.IssueAutoRead(), "", nil, nil).OnClick(read)
				case at.noModel:
					f.quiet("again", tx.IssueReadAgain()).OnClick(read)
					f.accent("provider", tx.IssueSetUpModel(), "", nil, nil).OnClick(func() { host.OpenProviders(home()) })
				default:
					f.accent("again", tx.IssueReadAgain(), "", nil, nil).OnClick(read)
				}
			})
		})
	})
}

// cards is the proposal, for the user to change and to accept.
func (f found) cards() {
	p, tx, st := f.p, f.tx, f.st
	ui.ScrollView().Key("cards").Style(wide, s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(wide, s.Padding(18, 16, 18, 16), s.Gap(12)).Children(func() {
			ui.Column().Style(wide, s.Gap(4)).Children(func() {
				ui.Row().Style(s.Gap(8), middle).Children(func() {
					kit.AgentSparkIcon.DrawView(14, p.Accent, sfsymbols.Medium, true).Style(stays)
					f.line(tx.IssueAutoHead(), kit.FontHeading, kit.WeightStrong, p.Text)
				})
				f.text(tx.IssueAutoWasRead(len(st.got.Turns), st.got.Files, len(st.got.Commits)), kit.FontLabel, kit.WeightRegular, f.tones.Secondary).Style(s.LineHeight(1.5))
			})
			if len(st.got.Silent) > 0 {
				f.text(live.Of(func() string {
					var names []string
					for _, id := range st.got.Silent {
						names = append(names, f.ctl.host.DeviceLabel(id))
					}
					return tx.IssueAutoSilent(strings.Join(names, tx.IssueListComma()))
				}), kit.FontLabel, kit.WeightRegular, p.Warning).Style(s.LineHeight(1.5))
			}
			live.Show(func() bool { return len(st.got.Stretches) == 0 && len(st.cards) == 0 }, func() {
				f.text(tx.IssueAutoNothing(), kit.FontBody, kit.WeightRegular, p.Text).Style(s.LineHeight(1.5), s.Margin(4, 0))
			})
			live.Each(func() []*autoCard { return st.cards }, func(cd *autoCard) int { return cd.id }, func(_ int, now func() *autoCard) { f.card(ui.Untrack(now)) })
			label := tx.IssueAutoAdd()
			ui.ButtonBase().Key("add").Style(s.Height(kit.TouchReach(28)), s.Padding(0, 8), s.Radius(8), s.Gap(8), middle, stays, s.AlignSelf(s.Start), kit.Hovered(s.Background(p.Hover))).KeepFocus().Label(label).Children(func() {
				kit.NewTabIcon.StandardView(f.tones.Secondary)
				f.line(label, kit.FontLabel, kit.WeightMedium, f.tones.Secondary)
			}).OnClick(func() {
				from, to := st.freeTurns()
				cd := st.add(agentproto.IssueStretch{From: from, To: to, Relation: agentproto.RelationWorksOn})
				cd.byHand = true
				f.ctl.openMenu(f.key(cd, "task"))
			})
		})
	})
	f.foot()
}

// freeTurns are the first turns in a row that no card has, or all of them.
func (st *autoState) freeTurns() (from, to int) {
	n := len(st.got.Turns)
	taken := func(turn int) bool {
		return slices.ContainsFunc(st.cards, func(cd *autoCard) bool { return cd.worksOn() && cd.From <= turn && turn <= cd.To })
	}
	for turn := 1; turn <= n; turn++ {
		if taken(turn) {
			if from > 0 {
				return from, turn - 1
			}
			continue
		}
		if from == 0 {
			from = turn
		}
	}
	if from == 0 {
		return 1, n
	}
	return from, n
}

// key names a menu of a card.
func (f found) key(cd *autoCard, what string) string {
	return "auto:" + f.id + ":" + itoa(int64(cd.id)) + ":" + what
}

// choice is a button that shows a choice and opens the others.
func (d *pen) choice[L ui.StringValue](key string, label L, o picker, body func()) ui.Element {
	b := ui.ButtonBase().Key(key).Style(s.Height(kit.TouchReach(30)), s.Padding(0, 9), s.Radius(8), s.Gap(7), middle, s.MinWidth(0), s.Background(d.p.Text.Alpha(.05)), lit(s.Background(d.p.Text.Alpha(.085))),
		kit.Holds(func() bool { return d.ctl.menuOpen(o.key) }, s.Background(d.p.Text.Alpha(.085)))).KeepFocus().Role(ui.RolePopUpButton).Label(label)
	b.Children(func() {
		body()
		kit.WSChevronDownIcon.StandardView(d.tones.Tertiary).Style(stays)
	})
	d.opener(b, o)
	return b
}

// taskWords shows a task in a choice: its name, and its title in quiet text.
// fresh says that it is a new one.
func (d *pen) taskWords(of func() (ref agentproto.IssueRef, fresh bool)) {
	type words struct {
		name, title string
		fresh       bool
	}
	live.From(func() words {
		ref, fresh := of()
		if ref.ID == "" {
			return words{fresh: fresh}
		}
		ct := d.ctl.refTask(d.tx, ref)
		return words{name: d.refName(ct), title: d.refTitle(ct)}
	}, func(w words) {
		kit.TaskIcon.DrawView(12, d.tones.Tertiary, sfsymbols.Medium, true).Style(stays)
		switch {
		case w.name != "":
			d.line(w.name, kit.FontLabel, kit.WeightMedium, d.p.Text).Style(digits, stays)
			d.line(w.title, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Style(s.Grow(1), gives)
		case w.fresh:
			d.line(d.tx.IssuesNew(), kit.FontLabel, kit.WeightMedium, d.p.Text).Style(s.Grow(1))
		default:
			d.line(d.tx.IssueAutoChoose(), kit.FontLabel, kit.WeightMedium, d.tones.Tertiary).Style(s.Grow(1))
		}
	})
}

func (d *pen) turnsWord(from, to int) string {
	if from == to {
		return d.tx.IssueAutoTurn(from)
	}
	return d.tx.IssueAutoTurns(from, to)
}

func (f found) card(cd *autoCard) {
	p, tx, st := f.p, f.tx, f.st
	ui.Column().Style(wide, s.Radius(14), s.Padding(10, 10, 12, 12), s.Gap(8), s.Background(p.SurfaceRaised), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
		ui.Row().Style(wide, s.Gap(8), middle).Children(func() {
			f.turns(cd)
			f.line(cd.Name, kit.FontBody, kit.WeightStrong, p.Text).Style(s.Grow(1), gives)
			if !cd.byHand {
				live.From(cd.linked, func(linked bool) {
					switch {
					case linked:
						f.tag(tx.IssueAutoLinked())
					case cd.Sure:
						f.tint(tx.IssueAutoSure(), p.Success)
					default:
						f.tint(tx.IssueAutoUnsure(), p.Warning)
					}
				})
			}
			f.iconButton("drop", crossIcon, 24, 12, tx.IssueAutoDrop(), f.tones.Secondary).OnClick(func() {
				st.cards = slices.DeleteFunc(slices.Clone(st.cards), func(o *autoCard) bool { return o == cd })
			})
		})
		ui.Row().Style(wide, s.Gap(6)).Children(func() {
			f.choice("task", tx.IssueKindTask(), f.taskPicker(cd), func() {
				f.taskWords(func() (agentproto.IssueRef, bool) { return cd.Issue, cd.fresh })
			}).Style(s.Grow(1), s.Basis(0))
			relation := live.Of(func() string { return relationLabel(tx, cd.Relation) })
			f.choice("relation", func() string { return tx.IssueRelation() + ": " + relation() }, picker{key: f.key(cd, "relation"), title: tx.IssueRelation(), width: 200, end: true, items: func(string) []item {
				var out []item
				for _, r := range relationsOf(agentproto.ResourceSession) {
					out = append(out, item{label: relationLabel(tx, r), check: r == cd.Relation, do: func() { cd.Relation, cd.changed = r, true }})
				}
				return out
			}}, func() { f.line(relation, kit.FontLabel, kit.WeightMedium, p.Text) }).Style(stays)
		})
		live.Show(func() bool { return cd.Issue.ID == "" && cd.fresh }, func() {
			ui.TextInputBase(live.Field(func() *string { return &cd.Issue.Title })).Placeholder(tx.IssueTitleHint()).Key("title").
				Style(wide, s.Height(kit.TouchReach(30)), s.Padding(0, 10), s.Radius(8), s.FontSize(kit.FontBody), s.TextColor(p.Text), s.BorderWidth(1), s.BorderColor(p.Text.Alpha(.12)), s.PlaceholderColor(f.tones.Tertiary)).
				Label(tx.IssueTitle())
		})
		quiet := func(words string, tone s.Color) ui.Element {
			return f.text(words, kit.FontLabel, kit.WeightRegular, tone).Style(s.LineHeight(1.5))
		}
		if cd.Why != "" {
			quiet(cd.Why, f.tones.Secondary)
		}
		if cd.Said != nil && cd.Said.Text != "" {
			quiet(tx.IssueAutoSaid(cd.Said.Text), f.tones.Tertiary).Style(s.MaxLines(2))
		}
		live.From(func() string {
			if o := st.clash(cd); o != nil {
				return tx.IssueAutoClash(f.turnsWord(max(o.From, cd.From), min(o.To, cd.To)))
			}
			return ""
		}, func(clash string) {
			if clash != "" {
				quiet(clash, p.Danger)
			}
		})
		live.Each(func() []agentproto.ResourceLink {
			if !cd.worksOn() {
				return nil
			}
			return slices.DeleteFunc(slices.Clone(st.got.LinksIn(st.got.Span(cd.From, cd.To))), func(l agentproto.ResourceLink) bool {
				return cd.linked() && l.Kind == agentproto.ResourceCommit
			})
		}, func(l agentproto.ResourceLink) string { return l.Key() }, func(_ string, now func() agentproto.ResourceLink) { f.link(live.Read(now)) })
	})
}

// link is a commit or a chat that comes with a stretch.
func (f found) link(l agentproto.ResourceLink) {
	tx, key := f.tx, l.Key()
	on := live.Of(func() bool { return !f.st.off[key] })
	title := live.Of(func() string { title, _ := f.linkWords(l, true); return title })
	ui.ButtonBase().Key("link-"+key).Style(wide, s.Height(kit.TouchReach(24)), s.Gap(9), s.Justify(s.Start), middle).KeepFocus().FocusRing(false).
		Role(ui.RoleCheckBox).Label(title).Checked(on).Children(func() {
		live.From(on, f.checkbox)
		ui.Box().Style(square(16)).Children(func() { linkIcon(l.Kind).DrawView(13, f.tones.Tertiary, sfsymbols.Medium, true) })
		f.line(title, kit.FontLabel, kit.WeightRegular, func() s.Color {
			if on() {
				return f.p.Text
			}
			return f.tones.Tertiary
		}).Style(s.Grow(1), gives)
		if len(l.ChangedSince) > 0 {
			f.line(tx.IssueChangedSince(), kit.FontCaption, kit.WeightRegular, f.tones.Tertiary).Style(stays)
		} else {
			f.line(tx.IssueAutoCertain(), kit.FontCaption, kit.WeightMedium, f.p.Success).Style(stays)
		}
	}).OnClick(func() { f.st.off[key] = !f.st.off[key] })
}

// tint is a label in a colour.
func (d *pen) tint(label string, col s.Color) {
	ui.Box().Style(s.Height(20), s.Padding(0, 7), s.Radius(6), centre, stays, s.Background(col.Alpha(.12))).Children(func() {
		d.line(label, kit.FontCaption, kit.WeightMedium, col)
	})
}

// turns shows the turns of a card. They are changed by their first and their
// last one.
func (f found) turns(cd *autoCard) {
	tx, menu := f.tx, f.key(cd, "turns")
	word := live.Of(func() string { return f.turnsWord(cd.From, cd.To) })
	b := ui.ButtonBase().Key("turns").Style(s.Height(kit.TouchReach(22)), s.Padding(0, 5), s.MarginLeft(-5), s.Radius(6), middle, stays, lit(s.Background(f.p.Text.Alpha(.06))),
		kit.Holds(func() bool { return f.ctl.menuOpen(menu) }, s.Background(f.p.Text.Alpha(.06)))).KeepFocus().Role(ui.RolePopUpButton).Label(word).Tooltip(tx.IssueAutoTurnsHint())
	b.Children(func() { f.line(word, kit.FontCaption, kit.WeightMedium, f.tones.Tertiary).Style(digits) })
	turns := func(now int, off func(int) bool, pick func(int)) func() []item {
		return func() []item {
			var out []item
			for i, t := range f.st.got.Turns {
				n := i + 1
				out = append(out, item{label: itoa(int64(n)) + "  " + t.Text, check: n == now, off: off(n), do: func() { pick(n); cd.changed = true }})
			}
			return out
		}
	}
	f.opener(b, picker{key: menu, title: tx.IssueAutoTurnsHint(), width: 220, items: func(string) []item {
		return []item{
			{label: tx.IssueAutoFrom(cd.From), subWidth: 300, sub: turns(cd.From, func(n int) bool { return n > cd.To }, func(n int) { cd.From = n })},
			{label: tx.IssueAutoTo(cd.To), subWidth: 300, sub: turns(cd.To, func(n int) bool { return n < cd.From }, func(n int) { cd.To = n })},
		}
	}})
}

// taskPicker chooses the task of a card.
func (f found) taskPicker(cd *autoCard) picker {
	tx := f.tx
	write := func(title string) {
		if title == "" {
			title = cd.Name
		}
		if title == "" {
			title = f.a.Now().Session.Title
		}
		cd.Issue, cd.fresh, cd.changed = agentproto.IssueRef{Title: title}, true, true
	}
	return picker{key: f.key(cd, "task"), title: tx.IssueTakeUp(), width: 350, field: tx.IssueTakeUpHint(), enter: write, items: func(find string) []item {
		take := func(t *task) { cd.Issue, cd.fresh, cd.changed = t.Ref(), false, true }
		but := func(t *task) bool { return t.ID == cd.Issue.ID }
		in := f.ctl.sameProject(tx, f.a.Now().Project)
		found := f.taskItems(find, 8, func(t *task) bool { return but(t) || find == "" && !in(t) }, take)
		if len(found) == 0 && find == "" {
			found = f.taskItems("", 8, but, take)
		}
		label := tx.IssuesNew()
		if find != "" {
			label = tx.IssueNewNamed(find)
		}
		if len(found) > 0 {
			found = append(found, item{line: true})
		}
		return append(found, item{mark: func() { kit.NewTabIcon.StandardView(f.tones.Secondary) }, label: label, do: func() { write(find) }})
	}}
}

// foot says what the turns to come are for, and has the answer to the proposal.
func (f found) foot() {
	tx, ctl, st := f.tx, f.ctl, f.st
	some := live.Of(func() bool { return len(st.cards) > 0 })
	f.rule()
	ui.Column().Style(wide, s.Padding(12, 16, 16, 16), s.Gap(10), stays).Children(func() {
		live.Show(some, f.later)
		live.Show(func() bool {
			return slices.ContainsFunc(st.cards, func(cd *autoCard) bool { return cd.Issue.ID == "" && cd.chosen() })
		}, f.newHome)
		f.fault(func() string { return st.fault })
		ui.Row().Style(wide, s.Gap(8), middle).Children(func() {
			f.line(tx.IssueAutoWhole(), kit.FontCaption, kit.WeightRegular, f.tones.Tertiary).Style(s.Grow(1), gives)
			live.From(some, func(some bool) {
				no := tx.IssueReject()
				if !some {
					no = tx.IssueDialogClose()
				}
				f.quiet("reject", no).OnClick(func() { ctl.dropAutomatic(f.id) })
				if some {
					f.accent("accept", tx.IssueAutoAccept(), "", func() bool { return st.saving }, st.ready).OnClick(func() { ctl.acceptAutomatic(tx, f.a.Now().Session) })
				}
			})
		})
	})
}

// newHome chooses the computer that keeps the new tasks: the chat's own at
// first.
func (f found) newHome() {
	st, host, label := f.st, f.ctl.host, f.tx.IssueAutoHome()
	home := func() string {
		if st.home != "" {
			return st.home
		}
		return host.ChatLink(f.a.Now().Session).Device
	}
	ui.Row().Style(wide, s.Gap(8), middle).Children(func() {
		f.line(label, kit.FontLabel, kit.WeightRegular, f.tones.Secondary).Style(stays)
		f.choice("home", label, picker{key: "auto:" + f.id + ":home", title: label, width: 240, end: true, items: func(string) []item {
			return f.homeItems(home(), func(host string) { st.home = host })
		}}, func() {
			computerIcon.DrawView(13, f.tones.Tertiary, sfsymbols.Medium, true).Style(stays)
			f.line(live.Of(func() string { return host.DeviceLabel(home()) }), kit.FontLabel, kit.WeightMedium, f.p.Text).Style(s.Grow(1))
		}).Style(s.Grow(1), s.Basis(0))
	})
}

// later chooses the task of the turns to come.
func (f found) later() {
	st, label := f.st, f.tx.IssueAutoLater()
	set := func(id int) func() { return func() { st.later, st.laterSet = id, true } }
	works := func() *agentproto.IssueBinding { return f.a.Now().Session.Issue }
	ui.Row().Style(wide, s.Gap(8), middle).Children(func() {
		f.line(label, kit.FontLabel, kit.WeightRegular, f.tones.Secondary).Style(stays)
		f.choice("later", label, picker{key: "auto:" + f.id + ":later", title: label, width: 320, end: true, items: func(string) []item {
			now := works()
			at := st.laterChoice(now)
			var out []item
			var seen []agentproto.IssueRef
			add := func(id int, ref agentproto.IssueRef) {
				if slices.ContainsFunc(seen, func(o agentproto.IssueRef) bool { return sameTask(o, ref) }) {
					return
				}
				seen = append(seen, ref)
				it := item{label: ref.Title, check: id == at, do: set(id)}
				if ref.ID != "" {
					ct := f.ctl.refTask(f.tx, ref)
					it.label, it.hint = f.refTitle(ct), f.refName(ct)
				}
				out = append(out, it)
			}
			if cd := st.card(at); cd != nil {
				add(at, cd.Issue)
			}
			for _, cd := range st.cards {
				if cd.worksOn() && cd.chosen() {
					add(cd.id, cd.Issue)
				}
			}
			if now != nil {
				add(laterNow, now.IssueRef)
			}
			return append(out, item{label: f.tx.IssueNone(), check: at == laterNone, do: set(laterNone)})
		}}, func() {
			// title is that of a new task, and some says that there is one at all.
			type words struct {
				some  bool
				title string
			}
			ref := func() (ref agentproto.IssueRef, fresh, some bool) {
				now := works()
				at := st.laterChoice(now)
				if at == laterNow {
					return now.IssueRef, false, true
				}
				if cd := st.card(at); cd != nil {
					return cd.Issue, cd.fresh, true
				}
				return ref, false, false
			}
			live.From(func() words {
				at, _, some := ref()
				if at.ID != "" || strings.TrimSpace(at.Title) == "" {
					at.Title = ""
				}
				return words{some, at.Title}
			}, func(w words) {
				switch {
				case !w.some:
					f.line(f.tx.IssueNone(), kit.FontLabel, kit.WeightMedium, f.tones.Secondary).Style(s.Grow(1))
				case w.title != "":
					kit.TaskIcon.DrawView(12, f.tones.Tertiary, sfsymbols.Medium, true).Style(stays)
					f.line(w.title, kit.FontLabel, kit.WeightMedium, f.p.Text).Style(s.Grow(1), gives)
				default:
					f.taskWords(func() (agentproto.IssueRef, bool) { ref, fresh, _ := ref(); return ref, fresh })
				}
			})
		}).Style(s.Grow(1), s.Basis(0))
	})
}

// done is what was linked, with the one step that takes it back.
func (f found) done() {
	tx, ctl, st := f.tx, f.ctl, f.st
	type row struct {
		id, title, name string
		known           bool
		ring            ring
	}
	ui.Column().Style(wide, s.Grow(1), s.MinHeight(0), s.Padding(18, 16), s.Gap(6)).Children(func() {
		ui.Row().Style(s.Gap(8), middle, s.MarginBottom(6)).Children(func() {
			mark{kind: pixelart.RingDone}.draw(16, f.p.Success)
			f.line(tx.IssueAutoDone(), kit.FontHeading, kit.WeightStrong, f.p.Text)
		})
		live.Each(func() []row {
			out := make([]row, len(st.linked))
			for i, ref := range st.linked {
				ct := ctl.refTask(tx, ref)
				out[i] = row{id: ref.ID, title: f.refTitle(ct), name: f.refName(ct), known: ct.t != nil}
				if ct.t != nil {
					out[i].ring = ctl.ringOf(ct.t)
				}
			}
			return out
		}, func(r row) string { return r.id }, func(id string, now func() row) {
			r := live.Read(now)
			ui.ButtonBase().Key(id).Style(wide, s.Height(kit.TouchReach(34)), s.Padding(0, 10), s.Radius(8), s.Gap(9), s.Justify(s.Start), middle, lit(s.Background(f.p.Text.Alpha(.04)))).FocusRing(false).Label(r.title).Children(func() {
				if r.known {
					f.ring(r.ring, 16)
				}
				f.line(r.title, kit.FontBody, kit.WeightMedium, f.p.Text).Style(s.Grow(1), gives)
				f.line(r.name, kit.FontLabel, kit.WeightRegular, f.tones.Tertiary).Style(digits, stays)
			}).OnClick(func() { ctl.host.OpenBeside(f.id, id) })
		})
		f.fault(func() string { return st.fault })
		ui.Row().Style(s.Gap(8), s.MarginTop(10)).Children(func() {
			f.quiet("undo", tx.IssueAutoUndo()).Disabled(live.Of(func() bool { return st.saving })).OnClick(func() { ctl.undoAutomatic(f.id) })
			f.quiet("close", tx.IssueDialogClose()).OnClick(func() { ctl.dropAutomatic(f.id) })
		})
	})
}
