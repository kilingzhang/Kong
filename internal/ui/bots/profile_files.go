package bots

import (
	"strings"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// renderFiles lists the Bot's files, which are who it is and what it
// remembers. Each opens beside the chat, where the user can edit it.
func (v *profile) renderFiles() {
	ctl, p, tx := v.ctl, v.p, v.tx
	live.From(func() []string { return v.bot().Files }, func(all []string) {
		if len(all) == 0 {
			return
		}
		var files, days []string
		for _, name := range all {
			if strings.HasPrefix(name, agentproto.BotNotesDir+"/") {
				days = append(days, name)
			} else {
				files = append(files, name)
			}
		}
		pagePart{key: "bot-files", title: tx.BotsFiles(), rows: true}.render(p, func() {
			for _, name := range files {
				press(v.fileRow("bot-file-"+name, fileTitle(tx, name), name), func() { v.openFile(name) })
			}
			if len(days) > 0 {
				row := v.fileRow("bot-file-notes", tx.BotsFileNotes(), agentproto.BotNotesDir+"/")
				ctl.host.AttachAdaptiveMenuButtonLazy(p, row, "bot-file-notes-"+pageKey(v.last), tx.BotsFileNotes(), func() []kit.ActionSheetItem {
					var items []kit.ActionSheetItem
					for _, name := range days {
						day := strings.TrimSuffix(strings.TrimPrefix(name, agentproto.BotNotesDir+"/"), ".md")
						items = append(items, kit.ActionSheetItem{Label: day, Run: func() { v.openFile(name) }})
					}
					return items
				})
			}
		})
	})
}

// openFile shows one of the Bot's files beside its chat.
func (v *profile) openFile(name string) {
	if v.phone { // it would cover the file too
		v.ctl.SetProfileOpen(false)
	}
	e := v.bot()
	v.ctl.host.OpenFile(e.ServerID, e.Folder, name)
}

// fileRow is one file of a Bot: what it holds, and what it is called.
func (v *profile) fileRow(key, title, name string) ui.Element {
	p := v.p
	return quietRow(p, key, kit.FileDocIcon, p.Tertiary, func() {
		lineOf(rowLine, func() {
			ui.Text(title).Style(s.FontSize(kit.FontBody), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
			ui.Text(name).Style(s.FontSize(kit.FontLabel), s.Font(v.ctl.host.MonoFontFamily()), s.TextColor(p.Tertiary), s.SingleLine(true), s.NoShrink(true))
		})
	}).Label(title).Description(name).Disabled(live.Of(v.away))
}

// fileTitle says in the user's words what one of a Bot's files holds.
func fileTitle(tx locales.Messages, name string) string {
	switch name {
	case agentproto.BotFileAgents:
		return tx.BotsFileAgents()
	case agentproto.BotFileSoul:
		return tx.BotsFileSoul()
	case agentproto.BotFileIdentity:
		return tx.BotsFileIdentity()
	case agentproto.BotFileUser:
		return tx.BotsFileUser()
	case agentproto.BotFileMemory:
		return tx.BotsFileMemory()
	case agentproto.BotFileHeartbeat:
		return tx.BotsFileHeartbeat()
	case agentproto.BotFileBootstrap:
		return tx.BotsFileBootstrap()
	}
	return name
}
