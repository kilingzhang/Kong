package bots

import (
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// The page "What you care about": what Kong learned from what the user wrote,
// each with the words it was learned from. The user can add to the list, change
// it, let something rest, or take it off. It is one list for all Bots.

// careState is what a Bot's page knows of the list.
type careState struct {
	view    agentproto.BotInterestsView
	loaded  bool
	failed  bool
	have    string // what the view was loaded for
	loading bool
	open    string // the interest that is unfolded
}

const (
	careLook        = time.Minute     // how often an open page looks again
	careLookReading = 3 * time.Second // and while Kong reads
)

// loadCare keeps the list up to date. It changes at night, from any of the
// user's computers, and as they change it on another Bot's page.
func (v *profile) loadCare() {
	ctl, e, k := v.ctl, v.bot(), &v.st.care
	want := strconv.FormatInt(e.LatestAtMs, 10) + " " + strconv.Itoa(ctl.careTurn)
	if v.st.sub == subCare {
		step := careLook
		if k.view.Reading {
			step = careLookReading
		}
		want += " " + ui.Current().Now().Truncate(step).String()
		live.Again(step)
	}
	if k.loading || k.have == want || e.Offline {
		return
	}
	k.loading = true
	turn := ctl.careTurn
	ctl.host.Bots().InterestsAsync(e.ServerID, e.ID, func(view agentproto.BotInterestsView, err error) {
		k.loading, k.have, k.failed = false, want, err != nil
		// What was asked before the user changed something would undo it here.
		if err == nil && turn == ctl.careTurn {
			k.view, k.loaded = view, true
		}
	})
}

// careGist is how much is on the user's mind.
func careGist(tx locales.Messages, v agentproto.BotInterestsView) string {
	n := 0
	for _, it := range v.Interests {
		if it.State == agentproto.InterestActive {
			n++
		}
	}
	if n == 0 {
		return tx.BotsMemoryNothing()
	}
	return tx.BotsMemoryCount(n)
}

// parts are the interests that count now, and those that rest.
func (k *careState) parts() (active, resting []agentproto.Interest) {
	list := k.view.Interests
	i := slices.IndexFunc(list, func(it agentproto.Interest) bool { return it.State != agentproto.InterestActive })
	if i < 0 {
		i = len(list)
	}
	return list[:i], list[i:]
}

func (v *profile) renderCarePage() {
	c, ctl, p, tx, k := ui.Current(), v.ctl, v.p, v.tx, &v.st.care
	live.Sync(v.loadCare)
	live.From(func() string {
		switch {
		case k.failed:
			return tx.BotsCareFailed()
		case k.view.Off:
			return tx.BotsCareOff()
		}
		return tx.BotsCareNote()
	}, func(note string) { pageHead(p, "bot-care-title", tx.BotsCare(), note) })
	type news struct {
		text string
		tone s.Color
	}
	ui.Column().Key("bot-care-top").Style(s.Width(s.Fill), s.Gap(headGap)).Children(func() {
		ui.Row().Key("actions").Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			half := s.Of(s.Grow(1), s.Basis(0))
			kit.ChatButton("bot-care-add", tx.BotsCareAdd(), false).Style(half).Disabled(live.Of(v.away)).OnClick(func() { ctl.editCare(v.bot(), agentproto.Interest{}) })
			live.Show(func() bool { return k.view.Reader != "" && !k.view.Off }, func() {
				kit.ChatButton("bot-care-read", tx.BotsCareReadNow(), false).Style(half).Disabled(live.Of(func() bool { return v.away() || k.view.Reading })).OnClick(func() { ctl.readCare(tx, v.bot(), v.st) })
			})
		})
		live.From(func() news {
			switch view := k.view; {
			case view.Reading:
				return news{tx.BotsCareReading(), p.Tertiary}
			case view.Error != "" && !view.Off:
				return news{tx.BotsCareReadFailed(view.Error), p.Danger}
			case view.ReadMs > 0:
				return news{tx.BotsCareReadAt(kit.ChatTime(tx, time.UnixMilli(view.ReadMs), c.Now())), p.Tertiary}
			}
			return news{}
		}, func(now news) {
			if now.text != "" {
				ui.Text(now.text).Key("bot-care-state").Style(s.FontSize(kit.FontLabel), s.LineHeight(1.4), s.FontFeatures("tnum"), s.TextColor(now.tone), s.Padding(0, pageInset), s.MaxLines(4), s.Ellipsis("…")).Selectable()
			}
		})
	})
	active := func() []agentproto.Interest { list, _ := k.parts(); return list }
	resting := func() []agentproto.Interest { _, list := k.parts(); return list }
	for _, part := range []struct {
		pagePart
		list func() []agentproto.Interest
	}{
		{pagePart{key: "bot-care-active", title: tx.BotsCareActive(), rows: true}, active},
		{pagePart{key: "bot-care-resting", title: tx.BotsCareResting(), note: tx.BotsCareRestingNote(), rows: true}, resting},
	} {
		live.Show(func() bool { return len(part.list()) > 0 }, func() {
			part.render(p, func() {
				live.Each(part.list, func(it agentproto.Interest) string { return it.ID }, func(_ string, now func() agentproto.Interest) { v.renderCare(live.Read(now)) })
			})
		})
	}
	live.Show(func() bool { return k.loaded && len(k.view.Interests) == 0 }, func() {
		ui.Text(tx.BotsCareEmpty()).Key("bot-care-empty").Style(s.FontSize(kit.FontBody), s.LineHeight(1.45), s.TextColor(p.Tertiary), s.Padding(0, pageInset))
	})
}

// careKind is the name of a kind and its mark.
func careKind(tx locales.Messages, kind string) (string, kit.IconRef) {
	switch kind {
	case agentproto.InterestProject:
		return tx.BotsCareProject(), kit.AgentFolderIcon
	case agentproto.InterestQuestion:
		return tx.BotsCareQuestion(), kit.AgentSearchIcon
	case agentproto.InterestWorry:
		return tx.BotsCareWorry(), kit.FeedbackIcon
	case agentproto.InterestPlan:
		return tx.BotsCarePlan(), kit.AgentPlanIcon
	}
	return tx.BotsCareTopic(), kit.NotebookIcon
}

// renderCare is one interest. A press unfolds why Kong thinks so and what the
// user can do with it.
func (v *profile) renderCare(it agentproto.Interest) {
	c, ctl, p, tx, st, k := ui.Current(), v.ctl, v.p, v.tx, v.st, &v.st.care
	open := live.Of(func() bool { return k.open == it.ID })
	kind, icon := careKind(tx, it.Kind)
	note := live.Of(func() string {
		note := kind
		if n := len(it.Days); n > 1 {
			note += " · " + tx.BotsCareDays(n)
		}
		note += " · " + kit.ChatListTime(tx, it.LastMs(), c.Now())
		if it.BotID != "" {
			note += " · " + tx.BotsCareJust(v.bot().Name)
		}
		return note
	})
	ui.Column().Key("bot-care-"+it.ID).Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
		row := quietRow(p, "open", icon, p.Tertiary, func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				tone := p.Text
				if it.State != agentproto.InterestActive {
					tone = p.Muted
				}
				ui.Text(it.Subject).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.LineHeight(1.38), s.TextColor(tone))
				lineOf(rowNote, func() {
					ui.Text(note).Style(s.FontSize(kit.FontLabel), s.FontFeatures("tnum"), s.TextColor(p.Tertiary), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
				})
			})
			ui.Row().Key("chevron").Style(s.Height(rowLine), s.Align(s.Center), s.NoShrink(true)).Children(func() { kit.RenderFoldChevron(12, .78, open, p.Tertiary) })
		}).Label(it.Subject).Description(note).Expanded(open)
		press(row, func() {
			if k.open == it.ID {
				k.open = ""
			} else {
				k.open = it.ID
			}
		})
		ctl.host.AttachAdaptiveContextMenuLazy(p, row, "bot-care-menu-"+it.ID, it.Subject, func() []kit.ActionSheetItem {
			label, state := careTurnTo(tx, it)
			return []kit.ActionSheetItem{
				{Label: tx.BotsRoutineEdit(), Run: func() { ctl.editCare(v.bot(), it) }},
				{Label: label, Run: func() { ctl.setCareState(tx, v.bot(), st, it, state) }},
				{Separator: true},
				{Label: tx.BotsCareRemove(), Destructive: true, Run: func() { ctl.askRemoveCare(tx, v.bot(), st, it) }},
			}
		})
		still := kit.MotionContextDisabled()
		kit.Reveal("more", still, open, func() {
			body := ui.Column().Key("why").Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(2, 0, 10, pageInset+markWidth+markGap), s.Gap(8))
			body.Children(func() { v.renderCareWhy(it) })
			kit.FadesOut(body, still)
		})
	})
}

// renderCareWhy is what an interest is about, the user's words it was learned
// from, and what can be done with it.
func (v *profile) renderCareWhy(it agentproto.Interest) {
	ctl, tx, st := v.ctl, v.tx, v.st
	line := func(key, text string) {
		ui.Text(text).Key(key).Style(s.FontSize(kit.FontBody), s.LineHeight(1.45), s.TextColor(v.p.Muted), s.Padding(0, pageInset, 0, 0)).Selectable()
	}
	if it.About != "" {
		line("about", it.About)
	}
	if len(it.Quotes) == 0 {
		line("yours", tx.BotsCareYours())
	} else {
		// The row's surface is wider than its text, which stands level with
		// what is above it.
		ui.Column().Key("quotes").Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(1), s.Margin(0, 0, 0, -pageInset)).Children(func() {
			for i := len(it.Quotes) - 1; i >= 0; i-- {
				v.renderCareQuote(i, it.Quotes[i])
			}
		})
	}
	ui.Row().Key("do").Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6), s.Wrap(true)).Children(func() {
		label, state := careTurnTo(tx, it)
		do := func(key, label string, run func()) {
			kit.ChatButton(key, label, false).Disabled(live.Of(v.away)).OnClick(run)
		}
		do("edit", tx.BotsRoutineEdit(), func() { ctl.editCare(v.bot(), it) })
		do("turn", label, func() { ctl.setCareState(tx, v.bot(), st, it, state) })
		do("remove", tx.BotsCareRemove(), func() { ctl.askRemoveCare(tx, v.bot(), st, it) })
	})
}

// renderCareQuote is something the user wrote, which opens the chat they wrote
// it in.
func (v *profile) renderCareQuote(i int, q agentproto.InterestQuote) {
	c, ctl, p, tx := ui.Current(), v.ctl, v.p, v.tx
	b := ui.ButtonBase().Key("quote-"+strconv.Itoa(i)).Label(tx.BotsCareOpenChat()).Description(q.Text).
		Style(s.Direction(s.Vertical), s.Width(s.Fill), s.MinWidth(0), s.Padding(5, pageInset), s.Radius(8), s.Align(s.Start))
	fills(b, p.Hover, p.Pressed)
	kit.ApplyHoverColorTransition(b)
	b.Children(func() {
		ui.Text(tx.BotsCareQuote(q.Text)).Style(s.FontSize(kit.FontBody), s.LineHeight(1.45), s.TextColor(p.Text), s.MaxLines(4), s.Ellipsis("…"))
		ui.Text(live.Of(func() string { return kit.ChatListTime(tx, q.AtMs, c.Now()) })).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.4), s.FontFeatures("tnum"), s.TextColor(p.Tertiary), s.SingleLine(true))
	})
	press(b, func() {
		for _, e := range ctl.host.Bots().All() {
			if q.BotID != "" && e.ID == q.BotID {
				if v.phone {
					ctl.SetProfileOpen(false) // it covers the chat
				}
				ctl.host.OpenSession(e.ChatSessionID)
				return
			}
		}
		ctl.openChatAnywhere(q.SessionID)
	})
}

// openChatAnywhere opens a chat of the user, and says so when it is gone.
func (ctl *Controller) openChatAnywhere(rawSessionID string) {
	if !ctl.host.OpenSessionAnywhere(rawSessionID) {
		ctl.host.QueueToast("info", ctl.host.Tx().BotsChatGone(), "")
		return
	}
	if kit.IsPhoneWorkspace() {
		ctl.SetProfileOpen(false) // it covers the chat
	}
}

// careTurnTo is what the user can turn an interest to, and what that is called.
func careTurnTo(tx locales.Messages, it agentproto.Interest) (label, state string) {
	if it.State == agentproto.InterestActive {
		return tx.BotsCareRest(), agentproto.InterestResting
	}
	return tx.BotsCareWake(), agentproto.InterestActive
}

// takeCare shows an interest as it is saved.
func (ctl *Controller) takeCare(st *pageState, it agentproto.Interest) {
	list := slices.Clone(st.care.view.Interests)
	if i := slices.IndexFunc(list, func(have agentproto.Interest) bool { return have.ID == it.ID }); i >= 0 {
		list[i] = it
	} else {
		list = append(list, it)
	}
	slices.SortStableFunc(list, agentproto.CompareInterests)
	st.care.view.Interests = list
	ctl.careTurn++
}

func (ctl *Controller) setCareState(tx locales.Messages, e agentchat.BotEntry, st *pageState, it agentproto.Interest, state string) {
	ctl.host.Bots().SaveInterestAsync(e.ServerID, agentproto.BotInterestSaveInput{ID: it.ID, State: &state}, func(saved agentproto.Interest, err error) {
		if err != nil {
			ctl.toastError(tx.BotsCare(), err)
			return
		}
		if st.care.open == it.ID {
			st.care.open = "" // it goes to the other part of the page
		}
		ctl.takeCare(st, saved)
	})
}

func (ctl *Controller) askRemoveCare(tx locales.Messages, e agentchat.BotEntry, st *pageState, it agentproto.Interest) {
	ctl.confirm = confirmState{open: true, title: tx.BotsCareRemoveTitle(), desc: tx.BotsCareRemoveDesc(it.Subject), label: tx.BotsCareRemove(), danger: true,
		run: func(done func()) {
			ctl.host.Bots().RemoveInterestAsync(e.ServerID, it.ID, func(err error) {
				done()
				if err != nil {
					ctl.toastError(tx.BotsCare(), err)
					return
				}
				st.care.view.Interests = slices.DeleteFunc(slices.Clone(st.care.view.Interests), func(have agentproto.Interest) bool { return have.ID == it.ID })
				ctl.careTurn++
			})
		}}
}

// readCare has Kong read what the user wrote now instead of at night.
func (ctl *Controller) readCare(tx locales.Messages, e agentchat.BotEntry, st *pageState) {
	st.care.view.Reading, st.care.view.Error = true, ""
	ctl.careTurn++
	ctl.host.Bots().ReadInterestsAsync(e.ServerID, func(err error) {
		if err != nil {
			st.care.view.Reading = false
			ctl.toastError(tx.BotsCare(), err)
		}
		ctl.careTurn++
	})
}

// careEdit is the dialog that adds an interest or changes one.
type careEdit struct {
	open    bool
	bot     agentchat.BotEntry
	was     agentproto.Interest // no ID for a new one
	subject string
	about   string
	kind    string
	only    bool // only this Bot knows it
	saving  bool
	err     string
}

func (ctl *Controller) editCare(e agentchat.BotEntry, it agentproto.Interest) {
	if it.Kind == "" {
		it.Kind = agentproto.InterestTopic
	}
	ctl.care = careEdit{open: true, bot: e, was: it, subject: it.Subject, about: it.About, kind: it.Kind}
}

func (ctl *Controller) renderCareEdit(p kit.Palette, tx locales.Messages) {
	st := &ctl.care
	cancel := func() {
		if !st.saving {
			ctl.care = careEdit{}
		}
	}
	save := func() { ctl.saveCare(tx) }
	saving := live.Of(func() bool { return st.saving })
	type asked struct {
		fresh bool
		name  string // the Bot's
	}
	ctl.dialog(dialogSpec{key: "bots-care", open: func() *bool { return &st.open }, width: 380, close: cancel, body: func(func() float32) {
		live.From(func() asked { return asked{st.was.ID == "", st.bot.Name} }, func(q asked) {
			title, desc := tx.BotsCareEditTitle(), ""
			if q.fresh {
				title, desc = tx.BotsCareAdd(), tx.BotsCareAddNote()
			}
			dialogTitle(p, title, desc)
			subject := live.Field(func() *string { return &st.subject })
			formField(p, tx.BotsCareSubject(), func() {
				in := kit.Sentences(kit.SettingsTextField("bots-care-subject", subject, tx.BotsCareSubject(), tx.BotsCareSubjectHint(), 0)).MaxLength(agentproto.MaxInterestSubjectRunes).
					OnChange(func() { st.err = "" }).OnSubmit(save)
				in.Disabled(saving).Style(s.Width(s.Fill))
				if !kit.UsesTouchControls() && !kit.IsPhoneWorkspace() {
					in.AutoFocus()
				}
			})
			formField(p, tx.BotsCareAbout(), func() {
				kit.SettingsTextArea("bots-care-about", live.Field(func() *string { return &st.about }), tx.BotsCareAbout(), 64, 140).MaxLength(agentproto.MaxInterestAboutRunes).Disabled(saving)
			})
			formField(p, tx.BotsCareKind(), func() {
				kit.SettingsSelect(live.Field(func() *string { return &st.kind }), func() []kit.SelectOption {
					opts := make([]kit.SelectOption, 0, len(agentproto.InterestKinds))
					for _, kind := range agentproto.InterestKinds {
						name, _ := careKind(tx, kind)
						opts = append(opts, kit.SelectOption{Value: kind, Label: name})
					}
					return opts
				}).Key("bots-care-kind").Label(tx.BotsCareKind()).Style(s.Width(s.Fill)).Disabled(saving)
			})
			if q.fresh {
				ui.Row().Key("bots-care-only").Style(s.Width(s.Fill), s.MinWidth(0), s.MinHeight(kit.WorkspaceControlSize(32)), s.Gap(12), s.Align(s.Center)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(tx.BotsCareOnly(q.name)).Style(s.FontSize(kit.FontBody), s.TextColor(p.Text))
						ui.Text(tx.BotsCareOnlyNote()).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.4), s.TextColor(p.Muted))
					})
					kit.SettingsSwitch(live.Field(func() *bool { return &st.only })).Key("bots-care-only-on").Label(tx.BotsCareOnly(q.name)).Disabled(saving)
				})
			}
			dialogError(p, "bots-care-err", func() string { return st.err })
			dialogButtons(func() (no, yes ui.Element) {
				no = kit.SettingsButton("bots-care-cancel", p, tx.BotsCancel()).Disabled(saving).OnClick(cancel)
				yes = kit.SettingsPrimaryButton("bots-care-ok", p, tx.BotsSave()).Disabled(live.Of(func() bool { return st.saving || strings.TrimSpace(st.subject) == "" })).OnClick(save)
				return no, yes
			})
		})
	}})
}

// saveCare saves what the user changed. Words they left alone stay Kong's to
// keep up to date.
func (ctl *Controller) saveCare(tx locales.Messages) {
	st := &ctl.care
	subject, about := strings.TrimSpace(st.subject), strings.TrimSpace(st.about)
	if st.saving || subject == "" {
		return
	}
	in, fresh := agentproto.BotInterestSaveInput{ID: st.was.ID}, st.was.ID == ""
	if fresh || subject != st.was.Subject {
		in.Subject = &subject
	}
	if about != st.was.About {
		in.About = &about
	}
	if kind := st.kind; fresh || kind != st.was.Kind {
		in.Kind = &kind
	}
	if in.Subject == nil && in.About == nil && in.Kind == nil {
		ctl.care = careEdit{}
		return
	}
	if fresh && st.only {
		in.BotID = st.bot.ID
	}
	e := st.bot
	st.saving, st.err = true, ""
	ctl.host.Bots().SaveInterestAsync(e.ServerID, in, func(saved agentproto.Interest, err error) {
		if err != nil {
			ctl.care.saving, ctl.care.err = false, ctl.host.FormatError(err)
			return
		}
		ctl.care = careEdit{}
		page := ctl.page(e)
		if fresh {
			page.care.open = saved.ID
		}
		ctl.takeCare(page, saved)
	})
}
