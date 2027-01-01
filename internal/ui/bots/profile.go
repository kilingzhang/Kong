package bots

import (
	"bytes"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The profile is everything about a Bot beside its chat: how it looks, its
// screen, its routines, and whether it may notify. On the Mac it is a column
// next to the chat, on the phone a page from below.

const (
	// ProfileWidth is the width of the profile next to a chat, and
	// leastProfileWidth what it takes where the window is short of room.
	ProfileWidth      = float32(320)
	leastProfileWidth = float32(290)
	// routineWidth is its width with a routine or a session detail, which has
	// more to read and to write.
	routineWidth = float32(400)
)

// pageState is what one Bot's profile shows: the Bot, or one of its routines.
type pageState struct {
	routineID string // empty shows the Bot
	sub       string // the page of the Bot that shows in place of it: subToday, subCare, and the rest
	today     todayState
	memory    memoryState
	care      careState
	life      lifeState
	faceTapAt time.Time // the first tap of what may be a double one
	edit      *look     // the user changes how it looks
	saving    bool
	editErr   string
	// scrolls is the place in each page the user came through, by its level,
	// so that Back shows the page before as it was left.
	scrolls [4]ui.ScrollState
	testing []string // routines whose test run is starting
	// drafts are the routines the user is changing, and wholeText unfolds a
	// long instruction.
	drafts    map[string]*routineEdit
	wholeText bool

	// profileTab switches between the Bot's profile and its work sessions.
	profileTab int
	workQuery  string
	workMore   int // how many times the user asked for more of the archive
	workScroll ui.ScrollState
	// workDetailID shows one work session live in the sidebar; workDraft is the
	// message the user is typing there.
	workDetailID string
	workDraft    string

	detail        agentproto.BotRoutineDetail
	detailFor     string // what detail was loaded for
	detailLoading string
}

// spot is the page of the profile that shows: the Bot itself with nothing set.
type spot struct {
	routine string // the routine
	draft   bool   // it is being changed
	look    bool   // the user changes how the Bot looks
	sub     string // subToday, subCare, and the rest
	work    string // one of its sessions
}

func (st *pageState) spot() spot {
	at := spot{routine: st.routineID, draft: st.drafts[st.routineID] != nil, look: st.edit != nil, sub: st.sub}
	if st.profileTab == profileTabSessions {
		at.work = st.workDetailID
	}
	return at
}

// before is the page that Back leads to. The Bot itself has none.
func (at spot) before() (spot, bool) {
	switch {
	case at.draft:
		at.draft = false
	case at.routine != "":
		at.routine = ""
	case at.look:
		at.look = false
	case at.sub != "":
		at.sub = ""
	case at.work != "":
		at.work = ""
	default:
		return at, false
	}
	return at, true
}

// name tells the pages apart.
func (at spot) name() string {
	switch {
	case at.draft:
		return "draft/" + at.routine
	case at.routine != "":
		return "routine/" + at.routine
	case at.look:
		return "look"
	case at.sub != "":
		return at.sub
	case at.work != "":
		return "work/" + at.work
	}
	return ""
}

// level is how deep the page lies in the profile.
func (at spot) level() int {
	switch {
	case at.draft:
		return 3
	case at.routine != "" || at.look:
		return 2
	case at.sub != "":
		return 1
	}
	return 0
}

// showsWork reports whether one work session shows in place of their list.
func (at spot) showsWork() bool { return at.level() == 0 && at.work != "" }

// showRoutine switches between the Bot and one of its routines.
func (st *pageState) showRoutine(id string) {
	st.routineID, st.detail, st.detailFor, st.wholeText = id, agentproto.BotRoutineDetail{}, "", false
	if id != "" {
		st.toTop()
	}
}

// place is how far the page that shows is scrolled, and toTop shows its start.
func (st *pageState) place() *ui.ScrollState { return &st.scrolls[st.spot().level()] }

func (st *pageState) toTop() { st.place().ScrollTo(0, 0) }

// stepBack goes back one page within the profile, as its Back and Cancel
// buttons do. It reports false on the Bot itself, which has none before it.
func (ctl *Controller) stepBack(tx locales.Messages, st *pageState) bool {
	switch at := st.spot(); {
	case at.draft:
		ctl.leaveDraft(tx, st, st.drafts[st.routineID])
	case at.routine != "":
		st.showRoutine("")
	case at.look:
		if !st.saving {
			st.edit = nil
		}
	case at.sub != "":
		st.sub = ""
	case at.work != "":
		ctl.closeWorkDetail(st)
	default:
		return false
	}
	return true
}

// changedLook reports whether the user changed how the Bot looks, which its
// form alone keeps or drops.
func (ctl *Controller) changedLook(e agentchat.BotEntry, st *pageState) bool {
	l := st.edit
	return l != nil && (st.saving || l.name != e.Name || l.label != e.Label || l.avatar != e.Avatar || !bytes.Equal(l.picture, ctl.host.Bots().Picture(e)))
}

func pageKey(e agentchat.BotEntry) string { return e.ServerID + "/" + e.ID }

func (ctl *Controller) page(e agentchat.BotEntry) *pageState {
	st := ctl.pages[pageKey(e)]
	if st == nil {
		st = &pageState{drafts: map[string]*routineEdit{}}
		ctl.pages[pageKey(e)] = st
	}
	return st
}

// SetProfileOpen opens the profile beside the chats, or closes it. It opens on
// the Bot itself, not on a routine looked at earlier.
func (ctl *Controller) SetProfileOpen(open bool) {
	if ctl.profileOpen == open {
		return
	}
	ctl.profileOpen = open
	if e, ok := ctl.shownBot(); ok {
		st := ctl.page(e)
		if st.routineID != "" {
			st.showRoutine("")
		}
		if st.edit != nil && !st.saving {
			st.edit = nil
		}
		if open {
			st.profileTab, st.sub = profileTabInfo, ""
			for i := range st.scrolls {
				st.scrolls[i].ScrollTo(0, 0)
			}
		} else {
			ctl.closeWorkDetail(st)
		}
	}
	if !open {
		ctl.syncWorkPreview("")
	}
}

// ToggleProfile opens or closes the profile of the Bot the user looks at, and
// reports whether there is one.
func (ctl *Controller) ToggleProfile() bool {
	_, ok := ctl.shownBot()
	if ok {
		ctl.SetProfileOpen(!ctl.profileOpen)
	}
	return ok
}

// showProfile opens a Bot's chat with its profile.
func (ctl *Controller) showProfile(e agentchat.BotEntry) {
	if ctl.host.ShownChat() != e.ChatSessionID {
		ctl.host.OpenSession(e.ChatSessionID)
	}
	ctl.SetProfileOpen(true)
}

// editLook opens the profile to change the name and the picture.
func (ctl *Controller) editLook(e agentchat.BotEntry) {
	ctl.showProfile(e)
	st := ctl.page(e)
	st.showRoutine("")
	st.profileTab = profileTabInfo
	ctl.closeWorkDetail(st)
	st.editErr = ""
	st.edit = &look{name: e.Name, label: e.Label, avatar: e.Avatar, picture: ctl.host.Bots().Picture(e)}
	st.toTop()
}

// profile draws the pages of one Bot's profile.
type profile struct {
	ctl  *Controller
	p    kit.Palette
	tx   locales.Messages
	st   *pageState
	last agentchat.BotEntry // the Bot as it was last known
	// phone tells that the profile covers the chat.
	phone bool
}

func (ctl *Controller) newProfile(p kit.Palette, tx locales.Messages, e agentchat.BotEntry) *profile {
	return &profile{ctl: ctl, p: p, tx: tx, st: ctl.page(e), last: e, phone: kit.IsPhoneWorkspace()}
}

// bot is the Bot as it is now.
func (v *profile) bot() agentchat.BotEntry {
	if e, ok := v.ctl.host.Bots().Find(v.last.ServerID, v.last.ID); ok {
		v.last = e
	}
	return v.last
}

// away reports that the Bot's computer cannot be reached.
func (v *profile) away() bool { return v.bot().Offline }

// RenderProfile draws the profile of the Bot whose chat it is. The caller gives
// it its place.
func (ctl *Controller) RenderProfile(p kit.Palette, chat func() string) {
	tx := ctl.host.Tx()
	ui.DynamicOn(live.Of(func() string {
		e, ok := ctl.host.Bots().FindByChat(chat())
		if !ok {
			return ""
		}
		return pageKey(e)
	}), func(key string) {
		if e, ok := ctl.host.Bots().FindByChat(ui.Untrack(chat)); ok && key != "" {
			v := ctl.newProfile(p, tx, e)
			live.Sync(v.followWork)
			ui.DynamicOn(live.Of(v.st.spot), v.render)
		}
	})
}

// render draws the page at.
func (v *profile) render(at spot) {
	level := at.level()
	ui.Column().Key("bot-profile-"+pageKey(v.last)).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		switch {
		case level > 0:
			v.renderPage(at)
		case at.work != "":
			v.renderWorkDetail(at.work)
		default:
			v.renderTabsBar()
			ui.DynamicOn(live.Of(func() int { return v.st.profileTab }), func(tab int) {
				if tab == profileTabSessions {
					v.renderWorkList()
				} else {
					v.renderInfo()
				}
			})
		}
		if at.draft {
			v.renderRoutineSave(v.st.drafts[at.routine])
		}
		v.renderButtons(at)
	})
}

// body is the part of a page that scrolls, with parts one below the other.
func (v *profile) body(at spot, top, gap float32, parts func()) {
	scroll := ui.ScrollView().Key("bot-profile-body-"+at.name()).TrackScroll(&v.st.scrolls[at.level()]).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
	scroll.Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(top, pageEdge, 24, pageEdge), s.Gap(gap)).Children(parts)
	})
}

// renderInfo shows what the Bot is: who it is, its screen, its routines, and
// whether it may notify.
func (v *profile) renderInfo() {
	v.body(spot{}, 20, sectionGap, func() {
		v.renderIdentity()
		v.renderPageRows()
		v.renderPreview()
		v.renderRoutines()
		v.renderFiles()
		v.renderNotifications()
	})
}

// The pages of a Bot that its profile opens.
const (
	subToday  = "today"
	subCare   = "care"
	subMemory = "memory"
	subLife   = "life"
)

// renderPageRows opens the pages of the Bot: its day, what the user cares about,
// what it remembers, and how it is.
func (v *profile) renderPageRows() {
	live.Sync(func() {
		v.loadToday()
		v.loadCare()
		v.loadMemory()
		v.loadLife()
	})
	live.From(v.pageLinks, func(links []pageLink) {
		if len(links) == 0 {
			return
		}
		quietCard("bot-pages").Style(s.Overflow(s.Clip)).Children(func() {
			for i, l := range links {
				if i > 0 {
					ui.Box().Key("bot-page-line-"+l.sub).Style(s.Width(s.Fill), s.Height(1), s.Background(v.p.Text.Alpha(.06)))
				}
				v.pageRow(l)
			}
		})
	})
}

// pageLink opens a page of the Bot and says in short what is there.
type pageLink struct {
	sub   string
	icon  kit.IconRef
	title string
	gist  string
	tone  s.Color
}

func (v *profile) pageLinks() []pageLink {
	p, tx, st := v.p, v.tx, v.st
	var links []pageLink
	if st.today.loaded {
		tone := p.Muted
		if len(st.today.data.Waiting) > 0 {
			tone = p.Text
		}
		links = append(links, pageLink{subToday, kit.CalendarIcon, tx.BotsToday(), todayGist(tx, st.today.data), tone})
	}
	if st.care.loaded {
		links = append(links, pageLink{subCare, kit.AgentGoalIcon, tx.BotsCare(), careGist(tx, st.care.view), p.Muted})
	}
	if st.memory.loaded {
		links = append(links, pageLink{subMemory, kit.BrainIcon, tx.BotsMemory(), memoryGist(tx, st.memory.data), p.Muted})
	}
	if st.life.loaded {
		links = append(links, pageLink{subLife, kit.HeartIcon, tx.BotsLife(), lifeGist(tx, v.bot(), st.life.data.Trip), p.Muted})
	}
	return links
}

func (v *profile) pageRow(l pageLink) {
	p, st := v.p, v.st
	row := ui.ButtonBase().Key("bot-page-"+l.sub).Label(l.title).Description(l.gist).
		Style(s.Width(s.Fill), s.MinWidth(0), s.MinHeight(kit.WorkspaceControlSize(42)), s.Padding(8, cardPad), s.Gap(markGap), s.Align(s.Center))
	fills(row, p.Hover, p.Pressed)
	kit.ApplyHoverColorTransition(row)
	row.Children(func() {
		rowMark(l.icon, p.Muted)
		ui.Text(l.title).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))
		ui.Text(l.gist).Style(s.FontSize(kit.FontBody), s.TextColor(l.tone), s.TextAlign(s.End), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
		kit.ChevronRightIcon.DrawView(11, p.Tertiary, 0, true).Style(s.NoShrink(true))
	})
	press(row, func() {
		st.sub = l.sub
		st.toTop()
	})
}

// renderPage draws the routine page, the routine form, the look editor, or a
// page of the Bot.
func (v *profile) renderPage(at spot) {
	top, gap := float32(12), float32(0)
	if at.routine != "" || !at.look {
		top = 4
		v.renderRoutineBar(at)
	}
	var parts func()
	switch {
	case at.draft:
		parts = func() { v.renderRoutineEdit(v.st.drafts[at.routine]) }
	case at.routine != "":
		gap, parts = sectionGap, func() { v.renderRoutinePage(at.routine) }
	case at.look:
		parts = v.renderEditLook
	case at.sub == subCare:
		gap, parts = sectionGap, v.renderCarePage
	case at.sub == subMemory:
		gap, parts = sectionGap, v.renderMemoryPage
	case at.sub == subLife:
		gap, parts = sectionGap, v.renderLifePage
	default:
		gap, parts = sectionGap, v.renderTodayPage
	}
	v.body(at, top, gap, parts)
}

// Everything in the profile stands on the same lines. What has a surface begins
// pageEdge from the side: a card, a field, a button, a row under the pointer.
// Text begins pageInset within that, whether there is a surface or not. Marks
// have a column of markWidth there, and the text beside them begins markGap later.
const (
	pageEdge  = float32(12)
	pageInset = float32(10)
	cardPad   = pageInset - 1 // within a surface whose own line takes 1
	markWidth = float32(16)
	markGap   = float32(8)
)

// And everything keeps the same distances: sectionGap from one part of a page to
// the next, headGap from a heading to a surface below it. A row has rowPad above
// and below its text. Its surface shows only under the pointer, so it is the text
// that keeps sectionGap, and the row itself begins rowTop below its heading.
const (
	sectionGap = float32(20)
	headGap    = float32(8)
	rowTop     = float32(4)
	rowPad     = float32(7)
	rowLine    = float32(18) // the first line of a row, which its mark is level with
	rowNote    = float32(16) // the quiet line below it
)

// pagePart is a part of a page: a heading, and rows or surfaces below it.
type pagePart struct {
	key, title string
	note       string // stands at the end of the heading
	rows       bool   // what is below are rows
}

func (part pagePart) render(p kit.Palette, body func()) {
	ui.Column().Key(part.key).Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
		ui.Box().Key("head").Style(s.Width(s.Fill), s.Padding(0, pageInset)).Children(func() { sectionTitle(p, part.title, part.note) })
		list := ui.Column().Key("body").Style(s.Width(s.Fill), s.MinWidth(0))
		if part.rows {
			list.Style(s.Gap(1), s.Margin(rowTop, 0, -rowPad, 0))
		} else {
			list.Style(s.Gap(headGap), s.Margin(headGap, 0, 0, 0))
		}
		list.Children(body)
	})
}

// pageHead is the title of a page and what there is to say about it.
func pageHead(p kit.Palette, key, title, note string) {
	ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(4), s.Padding(0, pageInset)).Children(func() {
		ui.Text(title).Style(s.FontSize(kit.FontTitle), s.FontWeight(kit.WeightStrong), s.LineHeight(1.3), s.TextColor(p.Text), s.MaxLines(3), s.Ellipsis("…")).Selectable()
		if note != "" {
			ui.Text(note).Style(s.FontSize(kit.FontBody), s.LineHeight(1.45), s.TextColor(p.Muted))
		}
	})
}

// rowMark is the mark in front of a row, level with its first line.
func rowMark(icon kit.IconRef, tone s.Color) {
	ui.Box().Key("mark").Style(s.Width(markWidth), s.Height(rowLine), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() { icon.DrawView(14, tone, 0, true) })
}

// quietRow is a row that opens something: its mark, and body beside it. It has a
// surface only under the pointer.
func quietRow(p kit.Palette, key string, icon kit.IconRef, tone s.Color, body func()) ui.Element {
	row := ui.ButtonBase().Key(key).Style(s.Width(s.Fill), s.MinWidth(0), s.MinHeight(kit.WorkspaceControlSize(rowLine+2*rowPad)), s.Radius(9), s.Padding(rowPad, pageInset), s.Align(s.Center))
	fills(row, p.Hover, p.Pressed)
	kit.ApplyHoverColorTransition(row)
	row.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(markGap), s.Align(s.Start)).Children(func() {
			rowMark(icon, tone)
			body()
		})
	})
	return row
}

// lineOf is a line of a row, with what it says in the middle of its height.
func lineOf(height float32, body func()) {
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Height(height), s.Gap(8), s.Align(s.Center)).Children(body)
}

// barHeight is the height of the bars at the top of the profile. Next to a chat
// they are as high as its header, so that both stand on one line.
func barHeight() float32 { return max(HeaderHeight, kit.WorkspaceControlSize(30)+18) }

// barLine parts a bar from what is below it.
func barLine(p kit.Palette) ui.Element {
	return ui.Box().Style(s.Position(s.Absolute), s.Bottom(0), s.Left(0), s.Right(0), s.Height(1), s.Background(p.Border))
}

// renderButtons puts the menu and the close button over the corner.
func (v *profile) renderButtons(at spot) {
	ctl, p, tx := v.ctl, v.p, v.tx
	ui.Row().Key("bot-profile-buttons").Style(s.Position(s.Absolute), s.Top(0), s.Right(pageEdge), s.Height(barHeight()), s.Gap(2), s.Align(s.Center)).Children(func() {
		// The menu is the routine's on its page, while there is one: the Bot's
		// own would look like it.
		live.From(func() string {
			e := v.bot()
			switch i := findRoutine(e, at.routine); {
			case at.showsWork(), at.look, at.draft, at.routine != "" && i < 0:
				return ""
			case i >= 0:
				return e.Routines[i].Name
			}
			return e.Name
		}, func(name string) {
			if name == "" {
				return
			}
			more := quietButton(p, "bot-profile-more", tx.BotsMoreActions(name), kit.RDMoreIcon)
			ctl.host.AttachAdaptiveMenuButtonLazy(p, more, "bot-profile-menu-"+pageKey(v.last)+at.routine, name, func() []kit.ActionSheetItem {
				e := v.bot()
				if i := findRoutine(e, at.routine); i >= 0 {
					return ctl.routineMenuItems(tx, e, e.Routines[i])
				}
				return ctl.MenuItems(tx, e)
			})
		})
		press(quietButton(p, "bot-profile-close", tx.BotsProfileClose(), kit.CloseIcon), func() { ctl.SetProfileOpen(false) })
	})
}

// quietButton is an icon that gets a surface only under the pointer.
func quietButton(p kit.Palette, key, label string, icon kit.IconRef) ui.Element {
	side := kit.WorkspaceControlSize(30)
	b := ui.ButtonBase().Key(key).Label(label).Tooltip(label).
		Style(s.Width(side), s.Height(side), s.Radius(9), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
	lights(fills(b, p.Hover, p.Pressed), p.Muted, p.Text)
	kit.ApplyHoverColorTransition(b)
	kit.ApplyTouchPressScale(b, .92, false)
	return b.Children(func() { icon.DrawView(14, s.Color{}, 0, true) })
}

// doubleTapTime is how long a tap on the face waits for a second one.
const doubleTapTime = 300 * time.Millisecond

// tapFace pats the Bot on a double tap. A single one is to
// change how it looks, once no second one came.
func (v *profile) tapFace() {
	if v.st.faceTapAt.IsZero() {
		v.st.faceTapAt = ui.Current().Now()
		return
	}
	v.st.faceTapAt = time.Time{}
	kit.PlayTouchHapticSelection()
	v.ctl.Pat(v.bot())
}

func (v *profile) settleFaceTap() {
	if v.st.faceTapAt.IsZero() {
		return
	}
	if left := doubleTapTime - ui.Current().Now().Sub(v.st.faceTapAt); left > 0 {
		live.Again(left)
		return
	}
	v.st.faceTapAt = time.Time{}
	v.ctl.editLook(v.bot())
}

func (v *profile) renderIdentity() {
	ctl, p, tx := v.ctl, v.p, v.tx
	live.Sync(func() {
		ctl.watch(v.bot())
		v.settleFaceTap()
	})
	type identity struct{ name, role, note string }
	ui.Column().Key("bot-identity").Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
		face := ui.ButtonBase().Key("bot-profile-face").Label(tx.BotsEditLook()).Tooltip(tx.BotsEditLook()).Disabled(live.Of(v.away)).Style(s.Radius(kit.BotPictureRadius(92)))
		kit.ApplyTouchPressScale(face, .96, false)
		face.Children(func() {
			live.From(func() kit.BotFace { return ctl.Face(v.bot()) }, func(f kit.BotFace) { kit.RenderBotPicture(f, 92) })
		})
		face.OnClick(v.tapFace)
		live.From(func() identity {
			e := v.bot()
			role := e.Label
			if role == "" && e.Primary {
				role = tx.BotsMainRole()
			}
			return identity{e.Name, role, ctl.hostNote(tx, e)}
		}, func(is identity) {
			middle := s.Of(s.TextAlign(s.Center), s.MaxLines(2))
			ui.Text(is.name).Style(middle, s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.Ellipsis("…"), s.Margin(12, 0, 0, 0)).Selectable()
			if is.role != "" {
				ui.Text(is.role).Style(middle, s.FontSize(kit.FontBody), s.TextColor(p.Muted), s.Ellipsis("…"), s.Margin(2, 0, 0, 0))
			}
			if is.note != "" {
				ui.Text(is.note).Style(middle, s.FontSize(kit.FontBody), s.TextColor(p.Tertiary), s.Margin(2, 0, 0, 0))
			}
		})
	})
}

// hostNote says where a Bot lives, when that is worth saying.
func (ctl *Controller) hostNote(tx locales.Messages, e agentchat.BotEntry) string {
	switch {
	case e.Offline:
		return tx.BotsHostAsleep(ctl.host.ServerLabel(e.ServerID))
	case e.HostLabel != "":
		return tx.BotsHostTooltipLine(e.HostLabel)
	}
	return ""
}

// renderEditLook changes the name, the line under it, and the picture.
func (v *profile) renderEditLook() {
	c, ctl, p, tx, st := ui.Current(), v.ctl, v.p, v.tx, v.st
	edit := st.edit
	save := func() { ctl.saveLook(tx, v.bot(), st) }
	off := live.Of(func() bool { return st.saving || v.away() })
	width := func() float32 {
		w := leastProfileWidth
		if v.phone {
			w = c.Size().Get().Width
		}
		return min(w-2*pageEdge, 301)
	}
	ui.Column().Key("bot-edit-look").Style(s.Width(s.Fill), s.Padding(26, 0, 0, 0), s.Gap(16), s.Align(s.Center)).Children(func() {
		lookEditor{ctl: ctl, p: p, tx: tx, key: "bot-look", look: edit, width: width, disabled: off, withLabel: true, err: &st.editErr, submit: save}.render()
		dialogError(p, "bot-look-err", func() string { return st.editErr })
		ui.Row().Style(s.Gap(8)).Children(func() {
			kit.ChatButton("bot-look-cancel", tx.BotsCancel(), false).Disabled(live.Of(func() bool { return st.saving })).OnClick(func() { st.edit = nil })
			kit.ChatButton("bot-look-save", tx.BotsSave(), true).Disabled(off).OnClick(save)
		})
	})
}

// saveLook sends what the user changed, the uploaded picture first, since the
// shape shows only without one.
func (ctl *Controller) saveLook(tx locales.Messages, e agentchat.BotEntry, st *pageState) {
	l, b := st.edit, ctl.host.Bots()
	if l == nil || st.saving {
		return
	}
	in := agentproto.BotUpsertInput{ID: e.ID}
	changed := false
	if name := agentproto.NormalizeBotName(l.name); name != e.Name {
		switch {
		case name == "":
			st.editErr = tx.BotsNameRequired()
			return
		case b.NameTaken(name, e.ID):
			st.editErr = tx.BotsNameTaken()
			return
		}
		in.Name, changed = &name, true
	}
	if l.label != e.Label {
		in.Label, changed = &l.label, true
	}
	shape := agentproto.BotAvatar{Shape: l.avatar.Shape, Color: l.avatar.Color}
	if l.avatar.Image == "" && (shape.Shape != e.Avatar.Shape || shape.Color != e.Avatar.Color) {
		in.Avatar, changed = &shape, true
	}
	st.saving, st.editErr = true, ""
	done := func(err error) {
		st.saving = false
		if err != nil {
			st.editErr = ctl.botError(tx, err)
			return
		}
		st.edit = nil
	}
	rest := func() {
		if !changed {
			done(nil)
			return
		}
		b.UpsertAsync(e.ServerID, in, func(_ agentproto.BotView, err error) { done(err) })
	}
	if l.avatar.Image == e.Avatar.Image {
		rest()
		return
	}
	b.SetPictureAsync(e.ServerID, e.ID, l.picture, func(err error) {
		if err != nil {
			done(err)
			return
		}
		rest()
	})
}

// sectionTitle heads a part of the profile, with a word at its end.
func sectionTitle(p kit.Palette, title, note string) {
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.Text(title).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.Muted), s.SingleLine(true), s.NoShrink(true))
		ui.Spacer()
		if note != "" {
			ui.Text(note).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Tertiary), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
		}
	})
}

// screenPlace says where a Bot's page is open: "Keel, on this Mac".
func (ctl *Controller) screenPlace(tx locales.Messages, e agentchat.BotEntry, scr agentproto.BotScreen) string {
	if scr.Browser == "" {
		return ""
	}
	host := ctl.host.ServerLabel(e.ServerID)
	if host == "" {
		return scr.Browser
	}
	return tx.BotsScreenPlace(scr.Browser, host)
}

// renderPreview shows the Bot's screen small. Pressing it opens the full view,
// which grows out of it.
func (v *profile) renderPreview() {
	ctl, p, tx := v.ctl, v.p, v.tx
	type small struct {
		open                  bool
		place, title, session string
	}
	live.From(func() small {
		e := v.bot()
		list := ctl.host.Bots().Screens(e.ServerID, e.ID)
		if e.Offline || len(list) == 0 {
			return small{}
		}
		return small{true, ctl.screenPlace(tx, e, list[0]), screenTitle(tx, e, list[0]), list[0].SessionID}
	}, func(now small) {
		pagePart{key: "bot-screen", title: tx.BotsScreen(), note: now.place}.render(p, func() {
			card := ui.ButtonBase().Key("bot-screen-open").Ref(&ctl.previewBox).Label(tx.BotsComputerOpen()).Disabled(!now.open).
				Style(s.Width(s.Fill), s.AspectRatio(1.6), s.Radius(13), s.Overflow(s.Clip), s.Align(s.Center), s.Justify(s.Center), s.Background(p.Text.Alpha(.03)), s.BorderWidth(1))
			if !now.open {
				card.DimDisabled(false).Style(s.BorderColor(p.Border)).Children(func() {
					ui.Column().Style(s.Gap(12), s.Align(s.Center)).Children(func() {
						live.From(func() kit.BotFace {
							face := ctl.Face(v.bot())
							face.Mood = pixelart.BotAsleep
							return face
						}, func(f kit.BotFace) { kit.RenderBotFace(f, 36) })
						ui.Text(tx.BotsScreenNone()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Tertiary))
					})
				})
				return
			}
			card.Description(now.title).Style(s.BorderColor(p.BorderStrong), kit.Hovered(s.BorderColor(p.Accent)), s.Pressed(s.BorderColor(p.Accent)))
			kit.ApplyHoverColorTransition(card)
			live.Sync(func() { ctl.lookAt(v.bot(), now.session, false) })
			card.Children(func() {
				live.From(func() *ui.Bitmap { return ctl.bitmap(v.last.ServerID, now.session) }, func(bm *ui.Bitmap) {
					if bm == nil {
						kit.RenderPixelOrbitSpinner(14, kit.IsDark(), p, kit.MotionContextDisabled())
						return
					}
					ui.Image(bm).Fit(ui.Cover).Style(s.Width(s.Fill), s.Height(s.Fill))
				})
			})
			press(card, func() { ctl.OpenScreen(v.bot().ChatSessionID, now.session, false) })
		})
	})
}

// renderRoutines lists what the Bot does by itself, and when it does it next.
func (v *profile) renderRoutines() {
	p, tx := v.p, v.tx
	none := live.Of(func() bool { return len(v.bot().Routines) == 0 })
	live.From(none, func(none bool) {
		pagePart{key: "bot-routines", title: tx.BotsRoutines(), rows: !none}.render(p, func() {
			if none {
				ui.Text(live.Of(func() string { return tx.BotsRoutinesEmpty(v.bot().Name) })).Style(s.FontSize(kit.FontBody), s.LineHeight(1.45), s.TextColor(p.Tertiary), s.Padding(0, pageInset))
				return
			}
			live.Each(func() []agentproto.BotRoutineView { return v.bot().Routines }, func(r agentproto.BotRoutineView) string { return r.ID }, v.renderRoutineRow)
		})
	})
}

func (v *profile) renderRoutineRow(id string, routine func() agentproto.BotRoutineView) {
	c, ctl, p, tx := ui.Current(), v.ctl, v.p, v.tx
	type line struct {
		name, state     string
		enabled, failed bool
	}
	live.From(func() line {
		r := routine()
		state, failing := routineState(tx, r, ctl.zone(c.Now()), c.Now())
		return line{r.Name, state, r.Enabled, failing}
	}, func(r line) {
		ui.Box().Key("bot-routine-"+id).Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
			row := quietRow(p, "open", kit.ClockIcon, p.Tertiary, func() {
				name, sub := p.Text, p.Tertiary
				if !r.enabled {
					name = p.Muted
				}
				if r.failed {
					sub = p.Danger
				}
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					lineOf(rowLine, func() {
						ui.Text(r.name).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(name), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
					})
					lineOf(rowNote, func() {
						ui.Text(r.state).Style(s.FontSize(kit.FontLabel), s.FontFeatures("tnum"), s.TextColor(sub), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
					})
				})
				ui.Box().Style(s.Width(kit.WorkspaceControlSize(30)-pageInset), s.Height(1), s.NoShrink(true)) // room for the button
			}).Label(r.name).Description(r.state)
			press(row, func() { v.st.showRoutine(id) })
			ctl.host.AttachAdaptiveContextMenuLazy(p, row, "bot-routine-menu-"+id, r.name, func() []kit.ActionSheetItem {
				return ctl.routineMenuItems(tx, v.bot(), routine())
			})
			label, icon := tx.BotsRoutineResume(), kit.PlayIcon
			if r.enabled {
				label, icon = tx.BotsRoutinePause(), kit.PauseIcon
			}
			// It stands right below the close button of the profile.
			ui.Row().Key("toggle").PassThrough(true).Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Right(0), s.Align(s.Center)).Children(func() {
				toggle := quietButton(p, "bot-routine-on-"+id, label, icon).Disabled(live.Of(v.away))
				// The button shows under the pointer, and always where there is none.
				if !kit.EffectiveNoHover() && !v.phone {
					toggle.Style(s.When(func() bool { return !kit.Over(row)() && !kit.Over(toggle)() && !toggle.Focused() }, s.Opacity(0), s.Disabled(s.Opacity(0))))
				}
				press(toggle, func() { ctl.enableRoutine(v.bot(), routine(), !r.enabled) })
			})
		})
	})
}

// routineState says what a routine row shows under the name, and whether it
// is bad news.
func routineState(tx locales.Messages, r agentproto.BotRoutineView, zone string, now time.Time) (text string, failing bool) {
	switch {
	case r.Running:
		return tx.BotsRunRunning(), false
	case !r.Enabled:
		return tx.BotsRoutinePaused(), false
	case r.WatchError != "":
		return r.WatchError, true
	case r.LastRun != nil && r.LastRun.Status == agentproto.BotRunFailed && r.LastRun.Error != "":
		return runError(tx, r.LastRun.Error), true
	case r.NextRunAtMs > 0 && len(r.Triggers) == 1 && r.Triggers[0].Type == agentproto.BotTriggerSchedule && r.Triggers[0].EveryMinutes == 0:
		return kit.ChatTime(tx, time.UnixMilli(r.NextRunAtMs), now), false
	}
	return kit.BotRoutineWhen(tx, r.BotRoutine, zone), false
}

// runError says why a run failed: Kong's own reasons in the user's language,
// anything else as the engine put it.
func runError(tx locales.Messages, text string) string {
	switch text {
	case agentproto.BotRunErrLimit:
		return tx.BotsRunErrorLimit()
	case agentproto.BotRunErrRestart:
		return tx.BotsRunErrorRestart()
	case agentproto.BotRunErrStopped:
		return tx.BotsRunErrorStopped()
	case agentproto.BotRunErrMissed:
		return tx.BotsRunErrorMissed()
	case agentproto.BotRunErrEngine:
		return tx.BotsRunErrorEngine()
	case agentproto.BotRunErrPassed:
		return tx.BotsRunErrorPassed()
	}
	return text
}

// renderNotifications is the switch for a Bot's notifications.
func (v *profile) renderNotifications() {
	ctl, p, tx := v.ctl, v.p, v.tx
	live.From(func() bool { return ctl.host.AlertsRefused() && !v.bot().NotificationsOff }, func(refused bool) {
		ui.Column().Key("bot-notifications").Style(s.Width(s.Fill), s.Padding(0, pageInset), s.Gap(6)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.MinHeight(24), s.Gap(12), s.Align(s.Center)).Children(func() {
				ui.Text(tx.BotsNotifications()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				if refused {
					kit.SettingsButton("bot-notifications-settings", p, tx.BotsNotificationsOpenSettings()).OnClick(ctl.host.OpenAlertSettings)
					return
				}
				on := live.Copy(func() bool { return !v.bot().NotificationsOff })
				kit.SettingsSwitch(on).Key("bot-notifications-on").Label(tx.BotsNotifications()).Description(tx.BotsNotificationsNote()).Disabled(live.Of(v.away)).OnChange(func() {
					e := v.bot()
					ctl.host.Bots().SetNotificationsOffAsync(e, !on.Peek(), func(err error) { ctl.toastError(e.Name, err) })
				})
			})
			if refused {
				ui.Text(tx.BotsNotificationsOffNote()).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.4), s.TextColor(p.Tertiary))
			}
		})
	})
}
