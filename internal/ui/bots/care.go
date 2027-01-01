package bots

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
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
func (ctl *Controller) loadCare(c *ui.Context, e agentchat.BotEntry, st *pageState) {
	k := &st.care
	want := strconv.FormatInt(e.LatestAtMs, 10) + " " + strconv.Itoa(ctl.careTurn)
	if st.sub == subCare {
		step := careLook
		if k.view.Reading {
			step = careLookReading
		}
		want += " " + c.Now().Truncate(step).String()
		c.After(step)
	}
	if k.loading || k.have == want || e.Offline {
		return
	}
	k.loading = true
	turn := ctl.careTurn
	ctl.host.Bots().InterestsAsync(e.ServerID, e.ID, func(v agentproto.BotInterestsView, err error) {
		k.loading, k.have, k.failed = false, want, err != nil
		// What was asked before the user changed something would undo it here.
		if err == nil && turn == ctl.careTurn {
			k.view, k.loaded = v, true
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

func (ctl *Controller) renderCarePage(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState) {
	ctl.loadCare(c, e, st)
	k := &st.care
	note := tx.BotsCareNote()
	switch {
	case k.failed:
		note = tx.BotsCareFailed()
	case k.view.Off:
		note = tx.BotsCareOff()
	}
	pageHead(c, p, "bot-care-title", tx.BotsCare(), note)
	ui.Column(c.Key("bot-care-top")).FillWidth().Gap(headGap).Children(func() {
		ui.Row(c.Key("actions")).FillWidth().Gap(8).Children(func() {
			kit.ChatButton(c, "bot-care-add", tx.BotsCareAdd(), false).Grow(1).Basis(0).Disabled(e.Offline).OnClick(func() { ctl.editCare(e, agentproto.Interest{}) })
			if k.view.Reader != "" && !k.view.Off {
				kit.ChatButton(c, "bot-care-read", tx.BotsCareReadNow(), false).Grow(1).Basis(0).Disabled(e.Offline || k.view.Reading).OnClick(func() { ctl.readCare(tx, e, st) })
			}
		})
		text, tone := "", p.Tertiary
		switch v := k.view; {
		case v.Reading:
			text = tx.BotsCareReading()
		case v.Error != "" && !v.Off:
			text, tone = tx.BotsCareReadFailed(v.Error), p.Danger
		case v.ReadMs > 0:
			text = tx.BotsCareReadAt(kit.ChatTime(tx, time.UnixMilli(v.ReadMs), c.Now()))
		}
		if text != "" {
			ui.Text(c.Key("bot-care-state"), text).FontSize(kit.FontLabel).LineHeight(1.4).FontFeatures("tnum").TextColor(tone).Padding(0, pageInset).MaxLines(4).Ellipsis("…").Selectable()
		}
	})
	resting := slices.IndexFunc(k.view.Interests, func(it agentproto.Interest) bool { return it.State != agentproto.InterestActive })
	if resting < 0 {
		resting = len(k.view.Interests)
	}
	for _, s := range []struct {
		key, title, note string
		list             []agentproto.Interest
	}{
		{"active", tx.BotsCareActive(), "", k.view.Interests[:resting]},
		{"resting", tx.BotsCareResting(), tx.BotsCareRestingNote(), k.view.Interests[resting:]},
	} {
		if len(s.list) == 0 {
			continue
		}
		pagePart{key: "bot-care-" + s.key, title: s.title, note: s.note, rows: true}.render(c, p, func() {
			for _, it := range s.list {
				ctl.renderCare(c, p, tx, e, st, it)
			}
		})
	}
	if k.loaded && len(k.view.Interests) == 0 {
		ui.Text(c.Key("bot-care-empty"), tx.BotsCareEmpty()).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Tertiary).Padding(0, pageInset)
	}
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
func (ctl *Controller) renderCare(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState, it agentproto.Interest) {
	k := &st.care
	open := k.open == it.ID
	kind, icon := careKind(tx, it.Kind)
	note := kind
	if n := len(it.Days); n > 1 {
		note += " · " + tx.BotsCareDays(n)
	}
	note += " · " + kit.ChatListTime(tx, it.LastMs(), c.Now())
	if it.BotID != "" {
		note += " · " + tx.BotsCareJust(e.Name)
	}
	ui.Column(c.Key("bot-care-" + it.ID)).FillWidth().MinWidth(0).Children(func() {
		row := ctl.quietRow(c, p, "open", icon, p.Tertiary, func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				tone := p.Text
				if it.State != agentproto.InterestActive {
					tone = p.Muted
				}
				ui.Text(c, it.Subject).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).LineHeight(1.38).TextColor(tone)
				lineOf(c, rowNote, func() {
					ui.Text(c, note).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(p.Tertiary).SingleLine().Ellipsis("…").MinWidth(0)
				})
			})
			angle := float32(0)
			if open {
				angle = 90
			}
			ui.Row(c.Key("chevron")).Height(rowLine).AlignItems(ui.Center).Shrink(0).Children(func() { kit.RenderDisclosureChevron(c, 12, .78, angle, p.Tertiary) })
		}).Label(it.Subject).Description(note).Expanded(open)
		kit.BindTouchClick(c, row, func() {
			ctl.host.TouchHapticSelection(c)
			if k.open = it.ID; open {
				k.open = ""
			}
		})
		ctl.host.AttachAdaptiveContextMenuLazy(c, p, row, "bot-care-menu-"+it.ID, it.Subject, func() []kit.ActionSheetItem {
			label, state := careTurnTo(tx, it)
			return []kit.ActionSheetItem{
				{Label: tx.BotsRoutineEdit(), Run: func() { ctl.editCare(e, it) }},
				{Label: label, Run: func() { ctl.setCareState(tx, e, st, it, state) }},
				{Separator: true},
				{Label: tx.BotsCareRemove(), Destructive: true, Run: func() { ctl.askRemoveCare(tx, e, st, it) }},
			}
		})
		still := kit.MotionDisabled(ctl.host.Motion(), c)
		var why func()
		if open {
			why = func() {
				body := ui.Column(c.Key("why")).FillWidth().MinWidth(0).Padding(2, 0, 10, pageInset+markWidth+markGap).Gap(8)
				body.Children(func() { ctl.renderCareWhy(c, p, tx, e, st, it) })
				kit.FadesOut(c, body, still)
			}
		}
		kit.Reveal(c, "more", still, why)
	})
}

// renderCareWhy is what an interest is about, the user's words it was learned
// from, and what can be done with it.
func (ctl *Controller) renderCareWhy(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState, it agentproto.Interest) {
	line := func(key, text string) {
		ui.Text(c.Key(key), text).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Muted).Padding(0, pageInset, 0, 0).Selectable()
	}
	if it.About != "" {
		line("about", it.About)
	}
	if len(it.Quotes) == 0 {
		line("yours", tx.BotsCareYours())
	} else {
		// The row's surface is wider than its text, which stands level with
		// what is above it.
		ui.Column(c.Key("quotes")).FillWidth().MinWidth(0).Gap(1).Margin(0, 0, 0, -pageInset).Children(func() {
			for i := len(it.Quotes) - 1; i >= 0; i-- {
				ctl.renderCareQuote(c, p, tx, i, it.Quotes[i])
			}
		})
	}
	ui.Row(c.Key("do")).FillWidth().MinWidth(0).Gap(6).Wrap().Children(func() {
		label, state := careTurnTo(tx, it)
		kit.ChatButton(c, "edit", tx.BotsRoutineEdit(), false).Disabled(e.Offline).OnClick(func() { ctl.editCare(e, it) })
		kit.ChatButton(c, "turn", label, false).Disabled(e.Offline).OnClick(func() { ctl.setCareState(tx, e, st, it, state) })
		kit.ChatButton(c, "remove", tx.BotsCareRemove(), false).Disabled(e.Offline).OnClick(func() { ctl.askRemoveCare(tx, e, st, it) })
	})
}

// renderCareQuote is something the user wrote, which opens the chat they wrote
// it in.
func (ctl *Controller) renderCareQuote(c *ui.Context, p kit.Palette, tx locales.Messages, i int, q agentproto.InterestQuote) {
	when := kit.ChatListTime(tx, q.AtMs, c.Now())
	b := ui.ButtonBase(c.Key("quote-"+strconv.Itoa(i))).Column().FillWidth().MinWidth(0).Padding(5, pageInset).Radius(8).AlignItems(ui.Start).
		Label(tx.BotsCareOpenChat()).Description(q.Text)
	if b.Pressed() {
		b.Background(p.Pressed)
	} else if kit.TouchHover(c, b) {
		b.Background(p.Hover)
	}
	kit.ApplyHoverColorTransition(c, b)
	b.Children(func() {
		ui.Text(c, tx.BotsCareQuote(q.Text)).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Text).MaxLines(4).Ellipsis("…")
		ui.Text(c, when).FontSize(kit.FontLabel).LineHeight(1.4).FontFeatures("tnum").TextColor(p.Tertiary).SingleLine()
	})
	kit.BindTouchClick(c, b, func() {
		ctl.host.TouchHapticSelection(c)
		for _, e := range ctl.host.Bots().All() {
			if q.BotID != "" && e.ID == q.BotID {
				if kit.IsPhoneWorkspace(c) {
					ctl.SetProfileOpen(false) // it covers the chat
				}
				ctl.host.OpenSession(e.ChatSessionID)
				return
			}
		}
		ctl.openChatAnywhere(c, q.SessionID)
	})
}

// openChatAnywhere opens a chat of the user, and says so when it is gone.
func (ctl *Controller) openChatAnywhere(c *ui.Context, rawSessionID string) {
	if !ctl.host.OpenSessionAnywhere(rawSessionID) {
		ctl.host.QueueToast("info", ctl.host.Tx(c).BotsChatGone(), "")
		return
	}
	if kit.IsPhoneWorkspace(c) {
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

func (ctl *Controller) renderCareEdit(c *ui.Context, p kit.Palette) {
	tx := ctl.host.Tx(c)
	st := &ctl.care
	cancel := func() {
		if !st.saving {
			ctl.care = careEdit{}
		}
	}
	save := func() { ctl.saveCare(tx) }
	fresh := st.was.ID == ""
	ctl.dialog(c, dialogSpec{key: "bots-care", open: &st.open, width: 380, close: cancel, body: func(float32) {
		title, desc := tx.BotsCareEditTitle(), ""
		if fresh {
			title, desc = tx.BotsCareAdd(), tx.BotsCareAddNote()
		}
		dialogTitle(c, p, title, desc)
		formField(c, p, tx.BotsCareSubject(), func() {
			in := kit.SettingsTextField(c, "bots-care-subject", &st.subject, tx.BotsCareSubject(), tx.BotsCareSubjectHint(), 0).FillWidth().MaxLength(agentproto.MaxInterestSubjectRunes).Disabled(st.saving)
			if !kit.UsesTouchControls(c) && !kit.IsPhoneWorkspace(c) {
				in.AutoFocus()
			}
			if in.Changed() {
				st.err = ""
			}
			if in.Submitted() {
				save()
			}
		})
		formField(c, p, tx.BotsCareAbout(), func() {
			kit.SettingsTextArea(c, "bots-care-about", &st.about, tx.BotsCareAbout(), 64, 140).MaxLength(agentproto.MaxInterestAboutRunes).Disabled(st.saving)
		})
		formField(c, p, tx.BotsCareKind(), func() {
			opts := make([]kit.SelectOption, 0, len(agentproto.InterestKinds))
			for _, kind := range agentproto.InterestKinds {
				name, _ := careKind(tx, kind)
				opts = append(opts, kit.SelectOption{Value: kind, Label: name})
			}
			kit.SettingsSelect(c.Key("bots-care-kind"), &st.kind, opts).Label(tx.BotsCareKind()).FillWidth().Disabled(st.saving)
		})
		if fresh {
			ui.Row(c.Key("bots-care-only")).FillWidth().MinWidth(0).MinHeight(ctl.host.TouchControlSize(c, 32)).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, tx.BotsCareOnly(st.bot.Name)).FontSize(kit.FontBody).TextColor(p.Text)
					ui.Text(c, tx.BotsCareOnlyNote()).FontSize(kit.FontLabel).LineHeight(1.4).TextColor(p.Muted)
				})
				kit.SettingsSwitchKeyed(c.Key("bots-care-only-on"), &st.only).Label(tx.BotsCareOnly(st.bot.Name)).Disabled(st.saving)
			})
		}
		dialogError(c, p, "bots-care-err", st.err)
		ui.Row(c).Gap(8).FillWidth().Children(func() {
			ctl.dialogButtons(c,
				kit.SettingsButton(c, "bots-care-cancel", p, tx.BotsCancel()).Disabled(st.saving).OnClick(cancel),
				kit.SettingsPrimaryButton(c, "bots-care-ok", p, tx.BotsSave()).Disabled(st.saving || strings.TrimSpace(st.subject) == "").OnClick(save))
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
