package issues

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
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

func (st *autoState) add(s agentproto.IssueStretch) *autoCard {
	st.lastID++
	cd := &autoCard{id: st.lastID, IssueStretch: s, fresh: s.Issue.ID == "" && s.Issue.Title != ""}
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
		s := cd.IssueStretch
		s.Span, s.Chats = st.got.Span(s.From, s.To), nil
		s.Issue.Title = strings.TrimSpace(s.Issue.Title)
		s.Linked = cd.linked()
		if cd.worksOn() {
			for _, l := range st.got.LinksIn(s.Span) {
				switch off := st.off[l.Key()]; {
				case l.Kind == agentproto.ResourceSession && !off:
					s.Chats = append(s.Chats, l.Resource)
				case l.Kind == agentproto.ResourceCommit && off && !slices.Contains(in.Except, l.ID):
					in.Except = append(in.Except, l.ID)
				}
			}
		}
		if in.Stretches = append(in.Stretches, s); cd.id == later {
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
		for _, s := range got.Stretches {
			st.add(s)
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
		for _, s := range in.Stretches {
			ref := s.Issue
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

// RenderAutomatic draws what Kong found for a chat, as a tab beside it.
func (ctl *Controller) RenderAutomatic(c *ui.Context, a ChatArgs) {
	d := ctl.pen(c, a.Theme, a.Palette, a.Tx)
	st := ctl.auto(a.Session.ID)
	ui.Column(c.Key("issue-auto-" + a.Session.ID)).Fill().MinHeight(0).Label(d.tx.IssueLinkAutomatically()).Children(func() {
		switch {
		case st.undo != nil:
			d.autoDone(c, &a, st)
		case st.got != nil:
			d.autoCards(c, &a, st)
		default:
			d.autoStart(c, &a, st)
		}
	})
}

// autoStart is the tab while there is no proposal: before the user asks for
// one, while Kong reads, and when that failed.
func (d *pen) autoStart(c *ui.Context, a *ChatArgs, st *autoState) {
	tx := d.tx
	ui.Column(c.Key("start")).FillWidth().Grow(1).Padding(0, 28, 60, 28).Gap(10).Center().Children(func() {
		ui.Box(c.Key("mark")).Size(28, 28).Center().Children(func() {
			if st.reading {
				kit.RenderPixelOrbitSpinner(c, 20, d.th.Dark, d.p, d.still)
				return
			}
			kit.AgentSparkIcon.DrawView(c, 22, d.p.Accent, sfsymbols.Medium, true)
		})
		head, text := tx.IssueLinkAutomatically(), tx.IssueAutoText()
		switch {
		case st.reading:
			head, text = tx.IssueAutoReading(), tx.IssueAutoReadingText()
		case st.err != nil:
			head, text = tx.IssueAutoFailed(), d.ctl.host.FormatError(st.err)
			if agentchat.NoModel(st.err) {
				text = tx.IssueAutoNoModel(d.ctl.host.DeviceLabel(d.ctl.host.ChatLink(a.Session).Device))
			}
		}
		d.text(c, head, kit.FontHeading, kit.WeightStrong, d.p.Text).TextAlign(ui.Center).Margin(4, 0, 0, 0)
		d.text(c, text, kit.FontBody, kit.WeightRegular, d.tones.Secondary).LineHeight(1.5).TextAlign(ui.Center).MaxWidth(320)
		if st.reading {
			return
		}
		read := func() { d.ctl.readChat(a.Session.ID) }
		ui.Row(c.Key("go")).Gap(8).Margin(8, 0, 0, 0).Children(func() {
			switch {
			case st.err == nil:
				d.accent(c, "read", tx.IssueAutoRead(), "", false, true).OnClick(read)
			case agentchat.NoModel(st.err):
				d.quiet(c, "again", tx.IssueReadAgain()).OnClick(read)
				d.accent(c, "provider", tx.IssueSetUpModel(), "", false, true).OnClick(func() { d.ctl.host.OpenProviders(d.ctl.host.ChatLink(a.Session).Device) })
			default:
				d.accent(c, "again", tx.IssueReadAgain(), "", false, true).OnClick(read)
			}
		})
	})
}

// autoCards is the proposal, for the user to change and to accept.
func (d *pen) autoCards(c *ui.Context, a *ChatArgs, st *autoState) {
	p, tx := d.p, d.tx
	ui.Scroll(c.Key("cards")).FillWidth().Grow(1).MinHeight(0).Children(func() {
		ui.Column(c.Key("col")).FillWidth().Padding(18, 16, 18, 16).Gap(12).Children(func() {
			ui.Column(c.Key("head")).FillWidth().Gap(4).Children(func() {
				ui.Row(c.Key("title")).Gap(8).AlignItems(ui.Center).Children(func() {
					kit.AgentSparkIcon.DrawView(c, 14, p.Accent, sfsymbols.Medium, true).Shrink(0)
					d.line(c, tx.IssueAutoHead(), kit.FontHeading, kit.WeightStrong, p.Text)
				})
				d.text(c, tx.IssueAutoWasRead(len(st.got.Turns), st.got.Files, len(st.got.Commits)), kit.FontLabel, kit.WeightRegular, d.tones.Secondary).LineHeight(1.5)
			})
			if len(st.got.Silent) > 0 {
				var names []string
				for _, id := range st.got.Silent {
					names = append(names, d.ctl.host.DeviceLabel(id))
				}
				d.text(c, tx.IssueAutoSilent(strings.Join(names, tx.IssueListComma())), kit.FontLabel, kit.WeightRegular, d.p.Warning).LineHeight(1.5)
			}
			if len(st.got.Stretches) == 0 && len(st.cards) == 0 {
				d.text(c, tx.IssueAutoNothing(), kit.FontBody, kit.WeightRegular, p.Text).LineHeight(1.5).Margin(4, 0)
			}
			for _, cd := range st.cards {
				d.autoCard(c, a, st, cd)
			}
			add := ui.ButtonBase(c.Key("add")).Height(d.reach(28)).Padding(0, 8).Radius(8).Gap(8).AlignItems(ui.Center).Shrink(0).AlignSelf(ui.Start).KeepFocus().Label(tx.IssueAutoAdd())
			if kit.TouchHover(c, add) {
				add.Background(p.Hover)
			}
			add.Children(func() {
				kit.NewTabIcon.StandardView(c, d.tones.Secondary)
				d.line(c, tx.IssueAutoAdd(), kit.FontLabel, kit.WeightMedium, d.tones.Secondary)
			}).OnClick(func() {
				from, to := st.freeTurns()
				cd := st.add(agentproto.IssueStretch{From: from, To: to, Relation: agentproto.RelationWorksOn})
				cd.byHand = true
				d.ctl.openMenu(d.autoKey(a, cd, "task"))
			})
		})
	})
	d.autoFoot(c, a, st)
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

func (d *pen) autoKey(a *ChatArgs, cd *autoCard, what string) string {
	return "auto:" + a.Session.ID + ":" + itoa(int64(cd.id)) + ":" + what
}

// choice is a button that shows a choice and opens the others.
func (d *pen) choice(c *ui.Context, key, menu, label string, body func()) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Height(d.reach(30)).Padding(0, 9).Radius(8).Gap(7).AlignItems(ui.Center).MinWidth(0).KeepFocus().Role(ui.RolePopUpButton).Label(label).
		Background(d.p.Text.Alpha(.05))
	if b.Pressed() || kit.TouchHover(c, b) || d.ctl.menu(menu).open {
		b.Background(d.p.Text.Alpha(.085))
	}
	return b.Children(func() {
		body()
		kit.WSChevronDownIcon.StandardView(c, d.tones.Tertiary).Shrink(0)
	}).OnClick(func() { d.ctl.openMenu(menu) })
}

// taskWords shows a task in a choice: its name, and its title in quiet text.
func (d *pen) taskWords(c *ui.Context, ref agentproto.IssueRef, fresh bool) {
	kit.TaskIcon.DrawView(c, 12, d.tones.Tertiary, sfsymbols.Medium, true).Shrink(0)
	if ref.ID == "" {
		word, tone := d.tx.IssuesNew(), d.p.Text
		if !fresh {
			word, tone = d.tx.IssueAutoChoose(), d.tones.Tertiary
		}
		d.line(c, word, kit.FontLabel, kit.WeightMedium, tone).Grow(1)
		return
	}
	ct := chatTask{ref: ref, t: d.ctl.look.byID[ref.ID]}
	d.line(c, d.refName(ct), kit.FontLabel, kit.WeightMedium, d.p.Text).FontFeatures("tnum").Shrink(0)
	d.line(c, d.refTitle(ct), kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Grow(1).Shrink(1).MinWidth(0)
}

func (d *pen) turnsWord(from, to int) string {
	if from == to {
		return d.tx.IssueAutoTurn(from)
	}
	return d.tx.IssueAutoTurns(from, to)
}

func (d *pen) autoCard(c *ui.Context, a *ChatArgs, st *autoState, cd *autoCard) {
	p, tx, ctl := d.p, d.tx, d.ctl
	ctl.tasks(tx)
	ui.Column(c.Key(cd.id)).FillWidth().Radius(14).Padding(10, 10, 12, 12).Gap(8).Background(p.SurfaceRaised).Border(1, p.Border).Children(func() {
		ui.Row(c.Key("head")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			d.turnsChoice(c, a, st, cd)
			d.line(c, cd.Name, kit.FontBody, kit.WeightStrong, p.Text).Grow(1).Shrink(1).MinWidth(0)
			switch {
			case cd.byHand:
			case cd.linked():
				d.tag(c, "sure", tx.IssueAutoLinked())
			case cd.Sure:
				d.tint(c, "sure", tx.IssueAutoSure(), p.Success)
			default:
				d.tint(c, "sure", tx.IssueAutoUnsure(), p.Warning)
			}
			d.iconButton(c, "drop", crossIcon, 24, 12, tx.IssueAutoDrop(), d.tones.Secondary).OnClick(func() {
				st.cards = slices.DeleteFunc(st.cards, func(o *autoCard) bool { return o == cd })
			})
		})
		ui.Row(c.Key("what")).FillWidth().Gap(6).Children(func() {
			menu := d.autoKey(a, cd, "task")
			b := d.choice(c, "task", menu, tx.IssueKindTask(), func() { d.taskWords(c, cd.Issue, cd.fresh) }).Grow(1).Basis(0)
			d.picker(c, b, d.autoTaskPicker(c, menu, a, cd))
			menu = d.autoKey(a, cd, "relation")
			word := relationLabel(tx, cd.Relation)
			b = d.choice(c, "relation", menu, tx.IssueRelation()+": "+word, func() { d.line(c, word, kit.FontLabel, kit.WeightMedium, p.Text) }).Shrink(0)
			d.picker(c, b, picker{key: menu, title: tx.IssueRelation(), width: 200, end: true, items: func(string) []item {
				var out []item
				for _, r := range relationsOf(agentproto.ResourceSession) {
					out = append(out, item{label: relationLabel(tx, r), check: r == cd.Relation, do: func() { cd.Relation, cd.changed = r, true }})
				}
				return out
			}})
		})
		if cd.Issue.ID == "" && cd.fresh {
			ui.TextInputBase(c.Key("title"), &cd.Issue.Title).FillWidth().Height(d.reach(30)).Padding(0, 10).Radius(8).FontSize(kit.FontBody).TextColor(p.Text).
				Border(1, p.Text.Alpha(.12)).Placeholder(tx.IssueTitleHint()).PlaceholderColor(d.tones.Tertiary).Label(tx.IssueTitle())
		}
		if cd.Why != "" {
			d.text(c, cd.Why, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).LineHeight(1.5)
		}
		if cd.Said != nil && cd.Said.Text != "" {
			d.text(c, tx.IssueAutoSaid(cd.Said.Text), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).LineHeight(1.5).MaxLines(2)
		}
		if o := st.clash(cd); o != nil {
			d.text(c, tx.IssueAutoClash(d.turnsWord(max(o.From, cd.From), min(o.To, cd.To))), kit.FontLabel, kit.WeightRegular, p.Danger).LineHeight(1.5)
		}
		if !cd.worksOn() {
			return
		}
		for _, l := range st.got.LinksIn(st.got.Span(cd.From, cd.To)) {
			if cd.linked() && l.Kind == agentproto.ResourceCommit {
				continue
			}
			d.autoLink(c, st, l)
		}
	})
}

// autoLink is a commit or a chat that comes with a stretch.
func (d *pen) autoLink(c *ui.Context, st *autoState, l agentproto.ResourceLink) {
	p, tx := d.p, d.tx
	key := l.Key()
	on := !st.off[key]
	title, _ := d.linkWords(l, true)
	row := ui.ButtonBase(c.Key("link-" + key)).FillWidth().Height(d.reach(24)).Gap(9).Justify(ui.Start).AlignItems(ui.Center).KeepFocus().FocusRing(false).
		Role(ui.RoleCheckBox).Label(title).Checked(on)
	row.Children(func() {
		d.checkbox(c, "box", on)
		ui.Box(c.Key("mark")).Size(16, 16).Center().Shrink(0).Children(func() { linkIcon(l.Kind).DrawView(c, 13, d.tones.Tertiary, sfsymbols.Medium, true) })
		tone := p.Text
		if !on {
			tone = d.tones.Tertiary
		}
		d.line(c, title, kit.FontLabel, kit.WeightRegular, tone).Grow(1).Shrink(1).MinWidth(0)
		if len(l.ChangedSince) > 0 {
			d.line(c, tx.IssueChangedSince(), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).Shrink(0)
		} else {
			d.line(c, tx.IssueAutoCertain(), kit.FontCaption, kit.WeightMedium, p.Success).Shrink(0)
		}
	})
	row.OnClick(func() { st.off[key] = on })
}

// tint is a label in a colour.
func (d *pen) tint(c *ui.Context, key any, label string, col ui.Color) {
	ui.Box(c.Key(key)).Height(20).Padding(0, 7).Radius(6).Center().Shrink(0).Background(col.Alpha(.12)).Children(func() {
		d.line(c, label, kit.FontCaption, kit.WeightMedium, col)
	})
}

// turnsChoice shows the turns of a card. They are changed by their first and
// their last one.
func (d *pen) turnsChoice(c *ui.Context, a *ChatArgs, st *autoState, cd *autoCard) {
	tx := d.tx
	menu, word := d.autoKey(a, cd, "turns"), d.turnsWord(cd.From, cd.To)
	b := ui.ButtonBase(c.Key("turns")).Height(d.reach(22)).Padding(0, 5).Margin(0, 0, 0, -5).Radius(6).AlignItems(ui.Center).Shrink(0).KeepFocus().
		Role(ui.RolePopUpButton).Label(word).Tooltip(tx.IssueAutoTurnsHint())
	if b.Pressed() || kit.TouchHover(c, b) || d.ctl.menu(menu).open {
		b.Background(d.p.Text.Alpha(.06))
	}
	b.Children(func() { d.line(c, word, kit.FontCaption, kit.WeightMedium, d.tones.Tertiary).FontFeatures("tnum") })
	b.OnClick(func() { d.ctl.openMenu(menu) })
	turns := func(now int, off func(int) bool, pick func(int)) func() []item {
		return func() []item {
			var out []item
			for i, t := range st.got.Turns {
				n := i + 1
				out = append(out, item{label: itoa(int64(n)) + "  " + t.Text, check: n == now, off: off(n), do: func() { pick(n); cd.changed = true }})
			}
			return out
		}
	}
	d.picker(c, b, picker{key: menu, title: word, width: 220, items: func(string) []item {
		return []item{
			{label: tx.IssueAutoFrom(cd.From), subWidth: 300, sub: turns(cd.From, func(n int) bool { return n > cd.To }, func(n int) { cd.From = n })},
			{label: tx.IssueAutoTo(cd.To), subWidth: 300, sub: turns(cd.To, func(n int) bool { return n < cd.From }, func(n int) { cd.To = n })},
		}
	}})
}

// autoTaskPicker chooses the task of a card.
func (d *pen) autoTaskPicker(c *ui.Context, key string, a *ChatArgs, cd *autoCard) picker {
	tx := d.tx
	write := func(title string) {
		if title == "" {
			title = cd.Name
		}
		if title == "" {
			title = a.Session.Title
		}
		cd.Issue, cd.fresh, cd.changed = agentproto.IssueRef{Title: title}, true, true
	}
	return picker{key: key, title: tx.IssueTakeUp(), width: 350, field: tx.IssueTakeUpHint(), enter: write, items: func(find string) []item {
		take := func(t *task) { cd.Issue, cd.fresh, cd.changed = t.Ref(), false, true }
		but := func(t *task) bool { return t.ID == cd.Issue.ID }
		in := d.ctl.sameProject(tx, a.Project)
		found := d.taskItems(c, find, 8, func(t *task) bool { return but(t) || find == "" && !in(t) }, take)
		if len(found) == 0 && find == "" {
			found = d.taskItems(c, "", 8, but, take)
		}
		label := tx.IssuesNew()
		if find != "" {
			label = tx.IssueNewNamed(find)
		}
		if len(found) > 0 {
			found = append(found, item{line: true})
		}
		return append(found, item{mark: func() { kit.NewTabIcon.StandardView(c, d.tones.Secondary) }, label: label, do: func() { write(find) }})
	}}
}

// autoFoot says what the turns to come are for, and has the answer to the
// proposal.
func (d *pen) autoFoot(c *ui.Context, a *ChatArgs, st *autoState) {
	p, tx, ctl := d.p, d.tx, d.ctl
	d.rule(c, "foot-line")
	ui.Column(c.Key("foot")).FillWidth().Padding(12, 16, 16, 16).Gap(10).Shrink(0).Children(func() {
		if len(st.cards) > 0 {
			d.laterRow(c, a, st)
		}
		if slices.ContainsFunc(st.cards, func(cd *autoCard) bool { return cd.Issue.ID == "" && cd.chosen() }) {
			home := st.home
			if home == "" {
				home = ctl.host.ChatLink(a.Session).Device
			}
			menu := "auto:" + a.Session.ID + ":home"
			ui.Row(c.Key("home")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				d.line(c, tx.IssueAutoHome(), kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Shrink(0)
				b := d.choice(c, "home", menu, tx.IssueAutoHome(), func() {
					computerIcon.DrawView(c, 13, d.tones.Tertiary, sfsymbols.Medium, true).Shrink(0)
					d.line(c, ctl.host.DeviceLabel(home), kit.FontLabel, kit.WeightMedium, p.Text).Grow(1)
				}).Grow(1).Basis(0)
				d.picker(c, b, picker{key: menu, title: tx.IssueAutoHome(), width: 240, end: true, items: func(string) []item {
					return d.homeItems(c, home, func(host string) { st.home = host })
				}})
			})
		}
		if st.fault != "" {
			d.text(c, st.fault, kit.FontLabel, kit.WeightRegular, p.Danger).LineHeight(1.5).Selectable()
		}
		ui.Row(c.Key("answer")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			d.line(c, tx.IssueAutoWhole(), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).Grow(1).Shrink(1).MinWidth(0)
			no := tx.IssueReject()
			if len(st.cards) == 0 {
				no = tx.IssueDialogClose()
			}
			d.quiet(c, "reject", no).OnClick(func() { ctl.dropAutomatic(a.Session.ID) })
			if len(st.cards) > 0 {
				d.accent(c, "accept", tx.IssueAutoAccept(), "", st.saving, st.ready()).OnClick(func() { ctl.acceptAutomatic(tx, a.Session) })
			}
		})
	})
}

// laterRow chooses the task of the turns to come.
func (d *pen) laterRow(c *ui.Context, a *ChatArgs, st *autoState) {
	tx := d.tx
	now := a.Session.Issue
	at := st.laterChoice(now)
	set := func(id int) func() { return func() { st.later, st.laterSet = id, true } }
	menu := "auto:" + a.Session.ID + ":later"
	ui.Row(c.Key("later")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		d.line(c, tx.IssueAutoLater(), kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Shrink(0)
		b := d.choice(c, "later", menu, tx.IssueAutoLater(), func() {
			switch cd := st.card(at); {
			case at == laterNow:
				d.taskWords(c, now.IssueRef, false)
			case cd != nil && cd.Issue.ID == "" && cd.chosen():
				kit.TaskIcon.DrawView(c, 12, d.tones.Tertiary, sfsymbols.Medium, true).Shrink(0)
				d.line(c, cd.Issue.Title, kit.FontLabel, kit.WeightMedium, d.p.Text).Grow(1).Shrink(1).MinWidth(0)
			case cd != nil:
				d.taskWords(c, cd.Issue, cd.fresh)
			default:
				d.line(c, tx.IssueNone(), kit.FontLabel, kit.WeightMedium, d.tones.Secondary).Grow(1)
			}
		}).Grow(1).Basis(0)
		d.picker(c, b, picker{key: menu, title: tx.IssueAutoLater(), width: 320, end: true, items: func(string) []item {
			var out []item
			var seen []agentproto.IssueRef
			add := func(id int, ref agentproto.IssueRef) {
				if slices.ContainsFunc(seen, func(o agentproto.IssueRef) bool { return sameTask(o, ref) }) {
					return
				}
				seen = append(seen, ref)
				it := item{label: ref.Title, check: id == at, do: set(id)}
				if ref.ID != "" {
					ct := chatTask{ref: ref, t: d.ctl.look.byID[ref.ID]}
					it.label, it.hint = d.refTitle(ct), d.refName(ct)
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
			return append(out, item{label: tx.IssueNone(), check: at == laterNone, do: set(laterNone)})
		}})
	})
}

// autoDone is what was linked, with the one step that takes it back.
func (d *pen) autoDone(c *ui.Context, a *ChatArgs, st *autoState) {
	p, tx, ctl := d.p, d.tx, d.ctl
	ctl.tasks(tx)
	ui.Column(c.Key("done")).FillWidth().Grow(1).MinHeight(0).Padding(18, 16).Gap(6).Children(func() {
		ui.Row(c.Key("title")).Gap(8).AlignItems(ui.Center).Margin(0, 0, 6, 0).Children(func() {
			mark{kind: pixelart.RingDone}.draw(c, 16, p.Success)
			d.line(c, tx.IssueAutoDone(), kit.FontHeading, kit.WeightStrong, p.Text)
		})
		for _, ref := range st.linked {
			ct := chatTask{ref: ref, t: ctl.look.byID[ref.ID]}
			title := d.refTitle(ct)
			row := ui.ButtonBase(c.Key(ref.ID)).FillWidth().Height(d.reach(34)).Padding(0, 10).Radius(8).Gap(9).Justify(ui.Start).AlignItems(ui.Center).FocusRing(false).Label(title)
			if row.Pressed() || kit.TouchHover(c, row) {
				row.Background(p.Text.Alpha(.04))
			}
			row.Children(func() {
				if ct.t != nil {
					d.ring(c, "ring", ct.t, 16)
				}
				d.line(c, title, kit.FontBody, kit.WeightMedium, p.Text).Grow(1).Shrink(1).MinWidth(0)
				d.line(c, d.refName(ct), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).FontFeatures("tnum").Shrink(0)
			}).OnClick(func() { ctl.host.OpenBeside(a.Session.ID, ref.ID) })
		}
		if st.fault != "" {
			d.text(c, st.fault, kit.FontLabel, kit.WeightRegular, p.Danger).LineHeight(1.5).Selectable()
		}
		ui.Row(c.Key("answer")).Gap(8).Margin(10, 0, 0, 0).Children(func() {
			undo := d.quiet(c, "undo", tx.IssueAutoUndo())
			undo.Disabled(st.saving).OnClick(func() { ctl.undoAutomatic(a.Session.ID) })
			d.quiet(c, "close", tx.IssueDialogClose()).OnClick(func() { ctl.dropAutomatic(a.Session.ID) })
		})
	})
}
