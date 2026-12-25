package bots

import (
	"slices"
	"strconv"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// MenuItems lists what the user can do with a bot, the same everywhere.
func (ctl *Controller) MenuItems(tx locales.Messages, e agentchat.BotEntry) []kit.ActionSheetItem {
	b := ctl.host.Bots()
	item := func(label string, run func()) kit.ActionSheetItem {
		return kit.ActionSheetItem{Label: label, Disabled: e.Offline, Run: run}
	}
	var items []kit.ActionSheetItem
	if !e.Primary && !e.Hidden {
		label, pinned := tx.BotsPin(), !e.Pinned
		if e.Pinned {
			label = tx.BotsUnpin()
		}
		items = append(items, item(label, func() { ctl.update(e, agentproto.BotUpsertInput{Pinned: &pinned}) }))
	}
	if e.UnreadCount > 0 {
		items = append(items, item(tx.AgentMarkSessionRead(), func() { ctl.host.SetSessionUnread(e.ChatSessionID, false) }))
	} else if e.State != agentproto.BotStateWorking && !e.NeedsUser() && e.LatestAtMs > 0 {
		items = append(items, item(tx.BotsMarkUnread(), func() { ctl.host.SetSessionUnread(e.ChatSessionID, true) }))
	}
	if len(items) > 0 {
		items = append(items, kit.ActionSheetItem{Separator: true})
	}
	items = append(items,
		item(tx.BotsEditLook(), func() { ctl.editLook(e) }),
		item(tx.BotsAgent(), func() { ctl.OpenAgent(e) }),
		item(tx.BotsCheckInNow(), func() { ctl.checkInNow(tx, e) }),
		item(tx.BotsCheckIns(), func() { ctl.OpenCheckIn(e) }),
		item(tx.BotsVoice(), func() { ctl.OpenVoice(e) }),
		item(tx.BotsStartOver(), func() { ctl.askStartOver(tx, e) }),
		item(tx.BotsDuplicate(), func() { ctl.duplicate(tx, e) }),
	)
	items = append(items, ctl.sectionMoves(tx, e, item)...)
	items = append(items, kit.ActionSheetItem{Separator: true})
	if e.Primary && len(b.All()) > 1 {
		items = append(items, kit.ActionSheetItem{Label: tx.BotsReplacePrimary(), Run: ctl.OpenChooseMain})
	}
	if !e.Primary || e.Hidden {
		hide, hidden := tx.BotsHide(), !e.Hidden
		if e.Hidden {
			hide = tx.BotsShow()
		}
		items = append(items, item(hide, func() { ctl.update(e, agentproto.BotUpsertInput{Hidden: &hidden}) }))
	}
	return append(items, kit.ActionSheetItem{Label: tx.BotsDelete(), Destructive: true, Disabled: e.Offline, Run: func() { ctl.askDelete(tx, e) }})
}

// sectionMoves lists the sections a bot can move to.
func (ctl *Controller) sectionMoves(tx locales.Messages, e agentchat.BotEntry, item func(string, func()) kit.ActionSheetItem) []kit.ActionSheetItem {
	if e.Primary || e.Hidden {
		return nil
	}
	var items []kit.ActionSheetItem
	if e.Section != "" && !e.Pinned {
		items = append(items, item(tx.BotsMoveOut(e.Section), func() { ctl.moveToSection(tx, e, "") }))
	}
	for _, sec := range ctl.host.Bots().Roster().Sections {
		if !strings.EqualFold(sec.Name, e.Section) || e.Pinned {
			items = append(items, item(tx.BotsMoveTo(sec.Name), func() { ctl.moveToSection(tx, e, sec.Name) }))
		}
	}
	return append(items, item(tx.BotsMoveToNewSection(), func() {
		ctl.askSection(tx, tx.BotsMoveToNewSection(), "", func(name string) { ctl.moveToSection(tx, e, name) })
	}))
}

// sectionMenuItems lists what the user can do with a section of the list.
func (ctl *Controller) sectionMenuItems(tx locales.Messages, name string) []kit.ActionSheetItem {
	return []kit.ActionSheetItem{
		{Label: tx.BotsSectionRename(), Run: func() {
			ctl.askSection(tx, tx.BotsSectionRename(), name, func(to string) { ctl.arrange(tx, ctl.host.Bots().Roster().RenameSection(name, to)) })
		}},
		{Label: tx.BotsSectionRemove(), Run: func() { ctl.arrange(tx, ctl.host.Bots().Roster().RenameSection(name, "")) }},
	}
}

// update changes one bot and says so when it fails.
func (ctl *Controller) update(e agentchat.BotEntry, in agentproto.BotUpsertInput) {
	in.ID = e.ID
	ctl.host.Bots().UpsertAsync(e.ServerID, in, func(_ agentproto.BotView, err error) {
		if err != nil {
			ctl.toastError(e.Name, err)
		}
	})
}

// arrange saves new places for bots and says so when it fails.
func (ctl *Controller) arrange(tx locales.Messages, places agentchat.BotPlaces) {
	ctl.host.Bots().ArrangeAsync(places, func(err error) { ctl.toastError(tx.BotsTitle(), err) })
}

func (ctl *Controller) moveToSection(tx locales.Messages, e agentchat.BotEntry, section string) {
	ctl.arrange(tx, ctl.host.Bots().Roster().MoveToSection(e, section))
}

// duplicate copies a bot and opens the copy's chat.
func (ctl *Controller) duplicate(tx locales.Messages, e agentchat.BotEntry) {
	b := ctl.host.Bots()
	base := []rune(tx.BotsCopyName(e.Name))
	name := string(base[:min(len(base), agentproto.MaxBotNameRunes-3)])
	for n, first := 2, name; b.NameTaken(name, ""); n++ {
		name = first + " " + strconv.Itoa(n)
	}
	b.DuplicateAsync(e.ServerID, e.ID, name, func(v agentproto.BotView, err error) {
		if err != nil {
			ctl.toastError(e.Name, err)
			return
		}
		if copied, ok := b.Find(e.ServerID, v.ID); ok {
			ctl.host.OpenSession(copied.ChatSessionID)
		}
	})
}

// askStartOver asks before a bot's conversation begins again.
func (ctl *Controller) askStartOver(tx locales.Messages, e agentchat.BotEntry) {
	ctl.confirm = confirmState{open: true, title: tx.BotsStartOverTitle(e.Name), desc: tx.BotsStartOverDesc(), label: tx.BotsStartOver(),
		run: func(done func()) {
			ctl.host.Bots().NewChatAsync(e.ServerID, e.ID, func(err error) {
				done()
				if err != nil {
					ctl.toastError(e.Name, err)
					return
				}
				ctl.host.OpenSession(e.ChatSessionID)
			})
		}}
}

func (ctl *Controller) askDelete(tx locales.Messages, e agentchat.BotEntry) {
	ctl.confirm = confirmState{open: true, title: tx.BotsDeleteConfirmTitle(e.Name), desc: tx.BotsDeleteConfirmDesc(), label: tx.BotsDeleteAction(), danger: true,
		run: func(done func()) {
			shown := ctl.host.ShownChat() == e.ChatSessionID
			ctl.host.Bots().DeleteAsync(e.ServerID, e.ID, func(err error) {
				done()
				if err != nil {
					ctl.toastError(e.Name, err)
					return
				}
				if main, ok := ctl.host.Bots().Primary(); ok && shown {
					ctl.host.OpenSession(main.ChatSessionID)
				}
			})
		}}
}

// routineMenuItems lists what the user can do with a routine.
func (ctl *Controller) routineMenuItems(tx locales.Messages, e agentchat.BotEntry, r agentproto.BotRoutineView) []kit.ActionSheetItem {
	toggle := tx.BotsRoutineResume()
	if r.Enabled {
		toggle = tx.BotsRoutinePause()
	}
	return []kit.ActionSheetItem{
		{Label: toggle, Disabled: e.Offline, Run: func() { ctl.enableRoutine(e, r, !r.Enabled) }},
		{Label: tx.BotsRoutineTest(), Disabled: e.Offline || r.Running, Run: func() { ctl.testRoutine(tx, e, r) }},
		{Label: tx.BotsRoutineEdit(), Disabled: e.Offline, Run: func() { ctl.editRoutine(e, r) }},
		{Separator: true},
		{Label: tx.BotsRoutineDelete(), Destructive: true, Disabled: e.Offline, Run: func() { ctl.askDeleteRoutine(tx, e, r) }},
	}
}

func (ctl *Controller) enableRoutine(e agentchat.BotEntry, r agentproto.BotRoutineView, on bool) {
	ctl.host.Bots().EnableRoutineAsync(e, r.ID, on, func(err error) {
		if err != nil {
			ctl.toastError(r.Name, err)
		}
	})
}

// testRoutine runs a routine once now. Its result lands in the bot's chat.
func (ctl *Controller) testRoutine(tx locales.Messages, e agentchat.BotEntry, r agentproto.BotRoutineView) {
	st := ctl.page(e)
	if slices.Contains(st.testing, r.ID) {
		return
	}
	st.testing = append(st.testing, r.ID)
	ctl.host.Bots().TestRoutineAsync(e.ServerID, r.ID, func(err error) {
		st.testing = slices.DeleteFunc(st.testing, func(id string) bool { return id == r.ID })
		if err != nil {
			ctl.host.QueueToast("error", tx.BotsRoutineTestFailed(), runError(tx, ctl.host.FormatError(err)))
		}
	})
}

func (ctl *Controller) askDeleteRoutine(tx locales.Messages, e agentchat.BotEntry, r agentproto.BotRoutineView) {
	ctl.confirm = confirmState{open: true, title: tx.BotsRoutineDeleteTitle(r.Name), desc: tx.BotsRoutineDeleteDesc(), label: tx.BotsDeleteAction(), danger: true,
		run: func(done func()) {
			ctl.host.Bots().DeleteRoutineAsync(e.ServerID, r.ID, func(err error) {
				done()
				if err != nil {
					ctl.toastError(r.Name, err)
					return
				}
				st := ctl.page(e)
				delete(st.drafts, r.ID)
				if st.routineID == r.ID {
					st.showRoutine("")
				}
			})
		}}
}
