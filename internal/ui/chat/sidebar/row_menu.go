package sidebar

import (

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// The menu of a session row.

func (s *Controller) buildSidebarSessionPinMenuItems(sess agentproto.Session, tx locales.Messages) []kit.ActionSheetItem {
	pinLbl, pinShort := tx.AgentPinSession(), tx.SessionMenuPin()
	pinMenuIc := kit.AgentPinIcon
	if sess.PinnedAt != nil {
		pinLbl, pinShort = tx.AgentUnpinSession(), tx.SessionMenuUnpin()
		pinMenuIc = kit.AgentPinSlashIcon
	}
	items := []kit.ActionSheetItem{{
		Label: pinLbl,
		Quick: 3,
		Short: pinShort,
		Icon:  &pinMenuIc,
		Run:   func() { s.h.ToggleSessionPin(sess.ID) },
	}}
	if sess.PinnedAt == nil {
		return items
	}
	canUp, canDown := s.h.PinnedSessionMoveBounds(sess.ID)
	moveUpIc := kit.RDChevronUpIcon
	moveDownIc := kit.RDChevronDownIcon
	return append(items,
		kit.ActionSheetItem{
			Label: tx.AgentMovePinUp(),
			Icon:  &moveUpIc,
			Run: func() {
				if canUp {
					s.h.MovePinnedSession(sess.ID, -1)
				} else {
					s.h.ShowActionBlockedToast(tx.AgentMovePinUp(), tx.AgentPinMoveBlockedTop())
				}
			},
		},
		kit.ActionSheetItem{
			Label: tx.AgentMovePinDown(),
			Icon:  &moveDownIc,
			Run: func() {
				if canDown {
					s.h.MovePinnedSession(sess.ID, 1)
				} else {
					s.h.ShowActionBlockedToast(tx.AgentMovePinDown(), tx.AgentPinMoveBlockedBottom())
				}
			},
		},
	)
}

func (s *Controller) buildSidebarSessionMenuItems(c *ui.Context, rc *sidebarRowRenderCtx) []kit.ActionSheetItem {
	tx, sess, proj := rc.tx, rc.sess, rc.proj
	keyPrefix := rc.keyPrefix
	hasProj := rc.flags.hasProj
	singleProjFiltered, turnRunning := rc.work.singleProjFiltered, rc.work.turnRunning
	services := c.Services()
	settleIc := kit.AgentSettleCheckIcon
	if sess.SettledAt != nil {
		settleIc = kit.AgentResetIcon
	}
	filterIc := kit.AgentListFilterIcon
	copyMenuIc := kit.CopyIcon
	sessionMenuItems := s.buildSidebarSessionPinMenuItems(sess, tx)
	// A folder has more chats to read, and so has the row of a schedule.
	var unreadIDs []string
	if rc.rowRole == rowFamilyParent || s.helpers(sess.ID).Unread {
		unreadIDs = agentproto.ResolveSessionFamilyUnreadIDs(s.h.IndexSessions(), s.h.SidebarSessionGroups(), sess.ID)
	}
	hasUnreadChildren := len(unreadIDs) > 1 || (len(unreadIDs) == 1 && unreadIDs[0] != sess.ID)
	addMarkFamilyRead := func() {
		markReadIc := kit.AgentMarkReadIcon
		sessionMenuItems = append(sessionMenuItems, kit.ActionSheetItem{
			Label: tx.AgentMarkFamilyRead(),
			Icon:  &markReadIc,
			Run: func() {
				s.h.SetSessionUnread(sess.ID, false)
			},
		})
	}
	if !turnRunning {
		settleLbl := tx.AgentSettleSession()
		if sess.SettledAt != nil {
			settleLbl = tx.AgentReopenSession()
		}
		sessionMenuItems = append(sessionMenuItems, kit.ActionSheetItem{
			Label: settleLbl,
			Quick: 1,
			Icon:  &settleIc,
			Run: func() {
				s.h.ToggleSessionSettled(sess.ID)
			},
		})
		if hasUnreadChildren {
			addMarkFamilyRead()
			if !sess.HasUnread {
				unreadIc := kit.AgentMarkUnreadIcon
				sessionMenuItems = append(sessionMenuItems, kit.ActionSheetItem{
					Label: tx.AgentMarkSessionUnread(),
					Icon:  &unreadIc,
					Run: func() {
						s.h.SetSessionUnread(sess.ID, true)
					},
				})
			}
		} else {
			unreadLbl, unreadShort := tx.AgentMarkSessionUnread(), tx.SessionMenuUnread()
			unreadIc := kit.AgentMarkUnreadIcon
			if sess.HasUnread {
				unreadLbl, unreadShort = tx.AgentMarkSessionRead(), tx.SessionMenuRead()
				unreadIc = kit.AgentMarkReadIcon
			}
			sessionMenuItems = append(sessionMenuItems, kit.ActionSheetItem{
				Label: unreadLbl,
				Quick: 4,
				Short: unreadShort,
				Icon:  &unreadIc,
				Run: func() {
					s.h.ToggleSessionUnread(sess.ID)
				},
			})
		}
	} else if hasUnreadChildren {
		addMarkFamilyRead()
	}
	if _, isGrouped := s.isGroupedChildSession(sess.ID); isGrouped {
		removeFolderIc := kit.AgentFolderRemoveIcon
		sessionMenuItems = append(sessionMenuItems, kit.ActionSheetItem{
			Label: tx.SidebarFamilyRemoveFromFolder(),
			Icon:  &removeFolderIc,
			Run: func() {
				s.h.SetSidebarSessionGroup(sess.ID, "")
			},
		})
	}
	if hasProj {
		filterLbl := tx.SidebarFilterByProject(kit.ProjectDisplayName(tx, proj))
		if singleProjFiltered {
			filterLbl = tx.SidebarShowAllProjects()
		}
		projID := proj.ID
		sessionMenuItems = append(sessionMenuItems, kit.ActionSheetItem{
			Label: filterLbl,
			Icon:  &filterIc,
			Run: func() {
				if singleProjFiltered {
					s.h.ClearProjectFilter()
				} else {
					s.h.SetSingleProjectFilter(projID)
				}
			},
		})
	}
	if hasProj && proj.RootPath != "" {
		rootPath := proj.RootPath
		sessionMenuItems = append(sessionMenuItems, kit.ActionSheetItem{
			Label: tx.AgentCopyPath(),
			Icon:  &copyMenuIc,
			Run: func() {
				services.WriteClipboard(rootPath)
				s.h.QueueToast("success", tx.ServerCopied(), "")
			},
		})
	}
	if copyID := s.h.SessionCopyID(sess); copyID != "" {
		sessionMenuItems = append(sessionMenuItems, kit.ActionSheetItem{
			Label: tx.AgentCopySessionID(),
			Icon:  &copyMenuIc,
			Run: func() {
				services.WriteClipboard(copyID)
				s.h.QueueToast("success", tx.ServerCopied(), "")
			},
		})
	}
	sessionMenuItems = append(sessionMenuItems, s.buildSidebarSessionTailMenuItems(sess, tx, keyPrefix, turnRunning)...)
	return sessionMenuItems
}

func (s *Controller) buildSidebarSessionTailMenuItems(sess agentproto.Session, tx locales.Messages, keyPrefix string, turnRunning bool) []kit.ActionSheetItem {
	renameIc := kit.WSEditIcon
	regenIc := kit.AgentSparkIcon
	forkIc := kit.AgentForkIcon
	archiveIc := kit.AgentArchiveIcon
	regenLbl := tx.AgentRegenerateTitle()
	if sess.TitlePending {
		regenLbl = tx.AgentRegeneratingTitle()
	}
	items := []kit.ActionSheetItem{
		{
			Label: tx.AgentRenameSession(),
			Icon:  &renameIc,
			Run: func() {
				s.search.RenamingSessionID = sess.ID
				s.search.RenamingSessionSource = keyPrefix
				// The field edits the title the user reads. It keeps the stored
				// value as the unchanged baseline, so confirming a legacy title
				// that still carries wire text stores the readable form.
				s.search.RenameOriginalTitle = sess.Title
				s.search.RenameDraft = s.h.SessionTitleText(sess.Title)
			},
		},
		{
			Label: regenLbl,
			Icon:  &regenIc,
			Run: func() {
				if reason := s.h.TitleRegenBlockedReason(tx, sess); reason != "" {
					s.h.ShowActionBlockedToast(tx.AgentRegenerateTitle(), reason)
				} else {
					s.h.RegenerateSessionTitle(sess.ID)
				}
			},
		},
		{
			Label: tx.AgentTurnForkAction(),
			Icon:  &forkIc,
			Run: func() {
				s.h.ForkSession(sess.ID, "")
			},
		},
	}
	if item, ok := s.showInListItem(tx, &sess); ok {
		items = append(items, item)
	}
	if !turnRunning {
		items = append(items,
			kit.ActionSheetItem{Separator: true},
			kit.ActionSheetItem{
				Label:       tx.AgentArchiveSession(),
				Quick:       2,
				Short:       tx.CatArchive(),
				Icon:        &archiveIc,
				Destructive: true,
				Run: func() {
					s.h.RequestArchiveWithCheck(sess.ID)
				},
			},
		)
	}
	return items
}

// showInListItem takes a chat that works for something else into the user's list,
// or out of it.
func (s *Controller) showInListItem(tx locales.Messages, sess *agentproto.Session) (kit.ActionSheetItem, bool) {
	if !agentproto.MayShowInList(sess) || sess.ArchivedAt != nil {
		return kit.ActionSheetItem{}, false
	}
	icon, label, show := kit.AgentListPlusIcon, tx.HelperShowInList(), true
	if agentproto.InUserList(sess) {
		icon, label, show = kit.AgentListMinusIcon, tx.HelperTakeOutOfList(), false
	}
	return kit.ActionSheetItem{Label: label, Icon: &icon, Run: func() { s.h.SetSessionShowInSessions(sess.ID, show) }}, true
}
