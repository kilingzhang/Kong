package sidebar

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// The menu of a chat's row.

// pinMenu pins the chat, or takes its pin off and moves it among the others.
func (ctl *Controller) pinMenu(tx locales.Messages, sess agentproto.Session) []kit.ActionSheetItem {
	pin := kit.ActionSheetItem{Label: tx.AgentPinSession(), Quick: 3, Short: tx.SessionMenuPin(), Icon: &kit.AgentPinIcon, Run: func() { ctl.h.ToggleSessionPin(sess.ID) }}
	if sess.PinnedAt == nil {
		return []kit.ActionSheetItem{pin}
	}
	pin.Label, pin.Short, pin.Icon = tx.AgentUnpinSession(), tx.SessionMenuUnpin(), &kit.AgentPinSlashIcon
	up, down := ctl.h.PinnedSessionMoveBounds(sess.ID)
	move := func(label string, icon *kit.IconRef, by int, can bool, why string) kit.ActionSheetItem {
		return kit.ActionSheetItem{Label: label, Icon: icon, Run: func() {
			if can {
				ctl.h.MovePinnedSession(sess.ID, by)
			} else {
				ctl.h.ShowActionBlockedToast(label, why)
			}
		}}
	}
	return []kit.ActionSheetItem{
		pin,
		move(tx.AgentMovePinUp(), &kit.RDChevronUpIcon, -1, up, tx.AgentPinMoveBlockedTop()),
		move(tx.AgentMovePinDown(), &kit.RDChevronDownIcon, 1, down, tx.AgentPinMoveBlockedBottom()),
	}
}

// chatMenu is what can be done with a chat. One that is busy can't be put away.
func (ctl *Controller) chatMenu(tx locales.Messages, sess agentproto.Session, sp rowSpec, busy bool) []kit.ActionSheetItem {
	c := ui.Current()
	items := ctl.pinMenu(tx, sess)
	add := func(label string, icon *kit.IconRef, run func()) {
		items = append(items, kit.ActionSheetItem{Label: label, Icon: icon, Run: run})
	}
	if !busy {
		settle := kit.ActionSheetItem{Label: tx.AgentSettleSession(), Quick: 1, Icon: &kit.AgentSettleCheckIcon, Run: func() { ctl.h.ToggleSessionSettled(sess.ID) }}
		if sess.SettledAt != nil {
			settle.Label, settle.Icon = tx.AgentReopenSession(), &kit.AgentResetIcon
		}
		items = append(items, settle)
	}
	items = append(items, ctl.readMenu(tx, sess, sp, busy)...)
	if _, grouped := ctl.isGroupedChildSession(sess.ID); grouped {
		add(tx.SidebarFamilyRemoveFromFolder(), &kit.AgentFolderRemoveIcon, func() { ctl.h.SetSidebarSessionGroup(sess.ID, "") })
	}
	copies := func(label, text string) {
		add(label, &kit.CopyIcon, func() {
			c.WriteClipboard(text)
			ctl.h.QueueToast("success", tx.ServerCopied(), "")
		})
	}
	if proj, ok := ctl.h.FindProject(sess.ProjectID); ok {
		if ids := ctl.search.ProjectFilterIDs; len(ids) == 1 && ids[proj.ID] {
			add(tx.SidebarShowAllProjects(), &kit.AgentListFilterIcon, ctl.h.ClearProjectFilter)
		} else {
			add(tx.SidebarFilterByProject(kit.ProjectDisplayName(tx, proj)), &kit.AgentListFilterIcon, func() { ctl.h.SetSingleProjectFilter(proj.ID) })
		}
		if proj.RootPath != "" {
			copies(tx.AgentCopyPath(), proj.RootPath)
		}
	}
	if id := ctl.h.SessionCopyID(sess); id != "" {
		copies(tx.AgentCopySessionID(), id)
	}
	add(tx.AgentRenameSession(), &kit.WSEditIcon, func() {
		// The field edits the title the user reads. It keeps the stored
		// value as the unchanged baseline, so confirming a legacy title
		// that still carries wire text stores the readable form.
		ctl.search.RenamingSessionID, ctl.search.RenamingSessionSource = sess.ID, sp.prefix
		ctl.search.RenameOriginalTitle = sess.Title
		ctl.search.RenameDraft = ctl.h.SessionTitleText(sess.Title)
	})
	title := tx.AgentRegenerateTitle()
	if sess.TitlePending {
		title = tx.AgentRegeneratingTitle()
	}
	add(title, &kit.AgentSparkIcon, func() {
		if reason := ctl.h.TitleRegenBlockedReason(tx, sess); reason != "" {
			ctl.h.ShowActionBlockedToast(tx.AgentRegenerateTitle(), reason)
		} else {
			ctl.h.RegenerateSessionTitle(sess.ID)
		}
	})
	add(tx.AgentTurnForkAction(), &kit.AgentForkIcon, func() { ctl.h.ForkSession(sess.ID, "") })
	if item, ok := ctl.showInListItem(tx, &sess); ok {
		items = append(items, item)
	}
	if !busy {
		items = append(items, kit.ActionSheetItem{Separator: true}, kit.ActionSheetItem{
			Label: tx.AgentArchiveSession(), Quick: 2, Short: tx.CatArchive(), Icon: &kit.AgentArchiveIcon, Destructive: true,
			Run: func() { ctl.h.RequestArchiveWithCheck(sess.ID) },
		})
	}
	return items
}

// readMenu marks a chat as read or unread. A folder has more chats to read, and
// so has the row of a schedule.
func (ctl *Controller) readMenu(tx locales.Messages, sess agentproto.Session, sp rowSpec, busy bool) []kit.ActionSheetItem {
	var unread []string
	if sp.role == rowFolder || ctl.helpers(sess.ID).Unread {
		unread = agentproto.ResolveSessionFamilyUnreadIDs(ctl.h.IndexSessions(), ctl.h.SidebarSessionGroups(), sess.ID)
	}
	if len(unread) > 1 || len(unread) == 1 && unread[0] != sess.ID {
		items := []kit.ActionSheetItem{{Label: tx.AgentMarkFamilyRead(), Icon: &kit.AgentMarkReadIcon, Run: func() { ctl.h.SetSessionUnread(sess.ID, false) }}}
		if !busy && !sess.HasUnread {
			items = append(items, kit.ActionSheetItem{Label: tx.AgentMarkSessionUnread(), Icon: &kit.AgentMarkUnreadIcon, Run: func() { ctl.h.SetSessionUnread(sess.ID, true) }})
		}
		return items
	}
	if busy {
		return nil
	}
	item := kit.ActionSheetItem{Label: tx.AgentMarkSessionUnread(), Quick: 4, Short: tx.SessionMenuUnread(), Icon: &kit.AgentMarkUnreadIcon, Run: func() { ctl.h.ToggleSessionUnread(sess.ID) }}
	if sess.HasUnread {
		item.Label, item.Short, item.Icon = tx.AgentMarkSessionRead(), tx.SessionMenuRead(), &kit.AgentMarkReadIcon
	}
	return []kit.ActionSheetItem{item}
}

// showInListItem takes a chat that works for something else into the user's list,
// or out of it.
func (ctl *Controller) showInListItem(tx locales.Messages, sess *agentproto.Session) (kit.ActionSheetItem, bool) {
	if !agentproto.MayShowInList(sess) || sess.ArchivedAt != nil {
		return kit.ActionSheetItem{}, false
	}
	id := sess.ID
	if agentproto.InUserList(sess) {
		return kit.ActionSheetItem{Label: tx.HelperTakeOutOfList(), Icon: &kit.AgentListMinusIcon, Run: func() { ctl.h.SetSessionShowInSessions(id, false) }}, true
	}
	return kit.ActionSheetItem{Label: tx.HelperShowInList(), Icon: &kit.AgentListPlusIcon, Run: func() { ctl.h.SetSessionShowInSessions(id, true) }}, true
}
