package sidebar

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/live"
	"kong/locales"
)

// shelf is a part of the list of chats.
type shelf uint8

const (
	shelfWaiting shelf = iota // of the phone
	shelfAttention
	shelfPinned
	shelfRecents
	shelfRunning
	shelfProject
	// Those from here on stand at the end of the list.
	shelfWorking
	shelfScheduled
	shelfOlder
	shelfSettled
)

// sectionID names a section of the list: a shelf, or the chats of a project.
type sectionID struct {
	shelf   shelf
	project string
}

// section is a part of the list with its rows, of which each is a chat or a
// folder of chats.
type section struct {
	id   sectionID
	rows []SessionFamily
	// group is the project the rows are of, nil for a shelf.
	group *projectSidebarGroup
}

// shows is what stands under the header of the sidebar.
type shows uint8

const (
	showsList shows = iota
	showsFound
	showsNoProjects
)

// blank is why the list has no rows.
type blank uint8

const (
	notBlank blank = iota
	// blankAll says that there are no chats, and blankFilter that the filter
	// leaves none.
	blankAll
	blankFilter
)

// list is what the list of chats shows, as follow put it together.
type list struct {
	// open is the chat whose row shows as the open one: the open chat, or the one
	// it works for.
	open     string
	sections []section
	settled  []SessionFamily
	counts   desktopTriageCounts
	blank    blank
}

func (ctl *Controller) searching() bool {
	return !ctl.h.UsesPhoneSessionRoot() && strings.TrimSpace(*ctl.searchQuery) != ""
}

func (ctl *Controller) shows() shows {
	switch {
	case !ctl.h.HasRemoteHosts() && len(ctl.h.IndexProjects()) == 0:
		return showsNoProjects
	case ctl.searching():
		return showsFound
	}
	return showsList
}

// follow keeps the list in step with the chats.
func (ctl *Controller) follow() {
	now := ui.Current().Now()
	// How long ago a chat was, and which count as older, change by the minute.
	live.Again(now.Truncate(time.Minute).Add(time.Minute).Sub(now))
	ctl.list.open = ctl.h.ActiveSidebarSessionID()
	if ctl.searching() {
		ctl.FamilyBuckets(now) // which also notes the hives
		return
	}
	ctl.list.open = cmp.Or(ctl.h.SessionRows().Row(ctl.list.open), ctl.list.open)
	ctl.arrange(now)
	ctl.openFolderOfChat()
}

// arrange sorts the chats into the sections of the list.
func (ctl *Controller) arrange(now time.Time) {
	l, sh, phone := &ctl.list, ctl.shelves, ctl.h.UsesPhoneSessionRoot()
	working, pinned, recents, scheduled, older, settled, _ := ctl.FamilyBuckets(now)
	if !phone {
		working, recents, older = ctl.KeepActiveFamilyOutOfFoldedDrawers(l.open, working, recents, older)
		recents = ctl.KeepActiveSidebarRecentFamilies(l.open, recents)
		l.counts = ctl.computeDesktopTriageCounts(working, pinned, recents, scheduled)
	}
	l.sections, l.settled, l.blank = nil, settled, notBlank
	add := func(of shelf, rows []SessionFamily) {
		if len(rows) > 0 {
			l.sections = append(l.sections, section{id: sectionID{shelf: of}, rows: rows})
		}
	}
	filter := sh.Triage.Filter
	if phone {
		filter = DesktopFilterAll
	}
	switch {
	case !phone && sh.Triage.GroupMode == SidebarGroupByProject:
		groups := ctl.buildDesktopProjectGroups(now, shelves{working: working, pinned: pinned, recents: recents, scheduled: scheduled, older: older})
		for i := range groups {
			l.sections = append(l.sections, section{id: sectionID{shelfProject, groups[i].id}, rows: groups[i].families, group: &groups[i]})
		}
	case filter == DesktopFilterAttention:
		add(shelfAttention, ctl.desktopAttentionFamilies(working, pinned, recents, scheduled))
	case filter == DesktopFilterRunning:
		add(shelfRunning, ctl.desktopRunningFamilies(working, pinned, recents, scheduled))
	case ctl.isHideIdle():
		attention, read, running := ctl.focusedBuckets(now, nil, working, pinned, recents, scheduled, older)
		add(shelfAttention, attention)
		add(shelfRecents, read)
		add(shelfRunning, running)
	default:
		add(shelfPinned, pinned)
		add(shelfRecents, recents)
		add(shelfWorking, working)
		add(shelfScheduled, scheduled)
	}
	if filter != DesktopFilterAll || ctl.isHideIdle() {
		if len(l.sections) == 0 {
			l.blank = blankFilter
		}
		return
	}
	add(shelfOlder, older)
	if len(l.sections)+len(settled) == 0 {
		l.blank = blankAll
	}
	if len(settled) > 0 || sh.SettledExpanded {
		l.sections = append(l.sections, section{id: sectionID{shelf: shelfSettled}, rows: settled})
	}
	// A drawer that goes away comes back folded.
	for _, of := range []struct {
		shelf shelf
		open  *bool
	}{{shelfWorking, &sh.WorkingExpanded}, {shelfScheduled, &sh.ScheduledExpanded}, {shelfOlder, &sh.OlderExpanded}} {
		*of.open = *of.open && slices.ContainsFunc(l.sections, func(sec section) bool { return sec.id.shelf == of.shelf })
	}
}

// shelves are the chats sorted for the list.
type shelves struct {
	working, pinned, recents, scheduled, older []SessionFamily
}

// openFolderOfChat opens the folder that has the open chat in it, once.
func (ctl *Controller) openFolderOfChat() {
	sh, open := ctl.shelves, ctl.list.open
	if sh.LastAutoExpandedChildID == open {
		return
	}
	sh.LastAutoExpandedChildID = ""
	for _, sec := range ctl.list.sections {
		if !ctl.unfolded(sec.id) {
			continue
		}
		for i := range sec.rows {
			if holdsChild(&sec.rows[i], open) {
				sh.LastAutoExpandedChildID = open
				ctl.ensureFamilyExpanded(sec.rows[i].Parent.ID)
			}
		}
	}
}

func holdsChild(fam *SessionFamily, id string) bool {
	return id != "" && slices.ContainsFunc(fam.Children, func(child agentproto.Session) bool { return child.ID == id })
}

// unfolded reports whether a section shows its rows.
func (ctl *Controller) unfolded(id sectionID) bool {
	sh := ctl.shelves
	switch id.shelf {
	case shelfPinned:
		return ctl.h.UsesPhoneSessionRoot() || ctl.isPinnedDrawerExpanded()
	case shelfWorking:
		return sh.WorkingExpanded
	case shelfScheduled:
		return sh.ScheduledExpanded
	case shelfOlder:
		return sh.OlderExpanded
	case shelfSettled:
		return sh.SettledExpanded
	case shelfProject:
		return !ctl.isProjectGroupCollapsed(id.project)
	}
	return true
}

// fold folds a section, or unfolds it.
func (ctl *Controller) fold(id sectionID) {
	sh := ctl.shelves
	switch id.shelf {
	case shelfPinned:
		ctl.togglePinnedDrawer()
	case shelfWorking:
		sh.WorkingExpanded = !sh.WorkingExpanded
	case shelfScheduled:
		sh.ScheduledExpanded = !sh.ScheduledExpanded
	case shelfOlder:
		sh.OlderExpanded = !sh.OlderExpanded
	case shelfSettled:
		sh.SettledExpanded = !sh.SettledExpanded
	case shelfProject:
		ctl.toggleProjectGroup(id.project)
	}
}

// workPrefix is that of the chats at work.
const workPrefix = "work-sess-"

// prefix is that of the rows of a shelf.
func (of shelf) prefix() string {
	switch of {
	case shelfWaiting:
		return "wait-sess-"
	case shelfAttention:
		return "attn-sess-"
	case shelfPinned:
		return "pin-sess-"
	case shelfRunning, shelfWorking:
		return workPrefix
	case shelfProject:
		return "proj-sess-"
	case shelfScheduled:
		return "sched-sess-"
	case shelfOlder:
		return "older-sess-"
	case shelfSettled:
		return "settled-sess-"
	}
	return "sess-"
}

func (ctl *Controller) shelfTitle(tx locales.Messages, of shelf) string {
	switch of {
	case shelfAttention:
		return tx.SidebarAttentionShelf()
	case shelfPinned:
		return tx.SidebarPinnedShelf()
	case shelfRunning, shelfWorking:
		return tx.SidebarWorkingShelf()
	case shelfScheduled:
		return tx.SidebarScheduledShelf()
	case shelfOlder:
		return tx.SidebarOlderShelf()
	case shelfSettled:
		return tx.SidebarSettledShelf()
	}
	if ctl.isHideIdle() {
		return tx.SidebarRecentlyReadShelf()
	}
	return tx.SidebarRecentsShelf()
}
