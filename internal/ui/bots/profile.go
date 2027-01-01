package bots

import (
	"bytes"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/locales"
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
	workSearch ui.Handle
	workRows   ui.ListState
	// workDetailID shows one work session live in the sidebar; workDraft is the
	// message the user is typing there.
	workDetailID string
	workDraft    string
	workInput    ui.Handle

	detail        agentproto.BotRoutineDetail
	detailFor     string // what detail was loaded for
	detailLoading string
}

// showRoutine switches between the Bot and one of its routines.
func (st *pageState) showRoutine(id string) {
	st.routineID, st.detail, st.detailFor, st.wholeText = id, agentproto.BotRoutineDetail{}, "", false
	if id != "" {
		*st.place() = ui.ScrollState{}
	}
}

// place is how far the page that shows is scrolled.
func (st *pageState) place() *ui.ScrollState {
	switch {
	case st.drafts[st.routineID] != nil:
		return &st.scrolls[3]
	case st.routineID != "" || st.edit != nil:
		return &st.scrolls[2]
	case st.sub != "":
		return &st.scrolls[1]
	}
	return &st.scrolls[0]
}

// stepBack goes back one page within the profile, as its Back and Cancel
// buttons do. It reports false on the Bot itself, which has none before it.
func (ctl *Controller) stepBack(tx locales.Messages, st *pageState) bool {
	switch {
	case st.drafts[st.routineID] != nil:
		ctl.leaveDraft(tx, st, st.drafts[st.routineID])
	case st.routineID != "":
		st.showRoutine("")
	case st.edit != nil:
		if !st.saving {
			st.edit = nil
		}
	case st.sub != "":
		st.sub = ""
	case st.showsWork():
		ctl.closeWorkDetail(st)
	default:
		return false
	}
	return true
}

// shows names the page of the profile that shows.
func (st *pageState) shows() string {
	switch {
	case st.drafts[st.routineID] != nil:
		return "draft/" + st.routineID
	case st.routineID != "":
		return "routine/" + st.routineID
	case st.edit != nil:
		return "look"
	case st.sub != "":
		return st.sub
	case st.showsWork():
		return "work/" + st.workDetailID
	}
	return ""
}

// renderBefore draws the page stepBack leads to, for a finger that pulls the
// one that shows away from over it.
func (ctl *Controller) renderBefore(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState) {
	routine, sub, edit, work, draft := st.routineID, st.sub, st.edit, st.workDetailID, st.drafts[st.routineID]
	switch {
	case draft != nil:
		delete(st.drafts, routine)
	case routine != "":
		st.routineID = ""
	case edit != nil:
		st.edit = nil
	case sub != "":
		st.sub = ""
	default:
		st.workDetailID = ""
	}
	ctl.renderProfileLevel(c, p, tx, e, st, ctl.host.BotWorkSessions(e.ServerID, e.ID))
	st.routineID, st.sub, st.edit, st.workDetailID = routine, sub, edit, work
	if draft != nil {
		st.drafts[routine] = draft
	}
}

// changedLook reports whether the user changed how the Bot looks, which its
// form alone keeps or drops.
func (ctl *Controller) changedLook(e agentchat.BotEntry, st *pageState) bool {
	l := st.edit
	return l != nil && (st.saving || l.name != e.Name || l.label != e.Label || l.avatar != e.Avatar || !bytes.Equal(l.picture, ctl.host.Bots().Picture(e)))
}

// showsWork reports whether one work session shows in place of their list.
func (st *pageState) showsWork() bool {
	return st.profileTab == profileTabSessions && st.workDetailID != ""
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
	if e, ok := ctl.host.Bots().FindByChat(ctl.host.ShownChat()); ok {
		st := ctl.page(e)
		if st.routineID != "" {
			st.showRoutine("")
		}
		if st.edit != nil && !st.saving {
			st.edit = nil
		}
		if open {
			st.profileTab, st.sub, st.scrolls = profileTabInfo, "", [4]ui.ScrollState{}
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
	_, ok := ctl.host.Bots().FindByChat(ctl.host.ShownChat())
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
	*st.place() = ui.ScrollState{}
}

// RenderProfile draws the profile of the Bot whose chat is chatSessionID. The
// caller gives it its place.
func (ctl *Controller) RenderProfile(c *ui.Context, p kit.Palette, chatSessionID string) {
	e, ok := ctl.host.Bots().FindByChat(chatSessionID)
	if !ok {
		return
	}
	tx := ctl.host.Tx(c)
	st := ctl.page(e)
	list := ctl.host.BotWorkSessions(e.ServerID, e.ID)
	preview := ""
	if st.drafts[st.routineID] == nil && st.routineID == "" && st.edit == nil && st.showsWork() {
		if w, ok := findWorkSession(list, st.workDetailID); ok {
			preview = w.ID
		} else {
			st.workDetailID, st.workDraft, st.workInput = "", "", ui.Handle{}
		}
	}
	ctl.syncWorkPreview(preview)
	ctl.renderProfileLevel(c, p, tx, e, st, list)
}

// renderProfileLevel draws the page of the profile that st says.
func (ctl *Controller) renderProfileLevel(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState, list []WorkSession) {
	width := leastProfileWidth
	if kit.IsPhoneWorkspace(c) {
		width, _ = c.Size()
	}
	draft := st.drafts[st.routineID]
	detail, hasDetail := WorkSession{}, false
	if st.showsWork() {
		detail, hasDetail = findWorkSession(list, st.workDetailID)
	}
	ui.Column(c.Key("bot-profile-" + pageKey(e))).Fill().Children(func() {
		plain := st.edit == nil && draft == nil && st.routineID == "" && st.sub == ""
		switch {
		case plain && !hasDetail:
			ctl.renderProfileTabsBar(c, p, tx, e, st, workActiveCount(list))
			if st.profileTab == profileTabSessions {
				ctl.renderWorkList(c, p, tx, e, st, list)
			} else {
				ctl.renderProfileInfo(c, p, tx, e, st)
			}
		case plain:
			ctl.renderWorkDetail(c, p, tx, e, st, detail)
		default:
			ctl.renderProfilePage(c, p, tx, e, st, draft, width)
		}

		if draft != nil {
			ctl.renderRoutineSave(c, p, tx, e, st, draft)
		}
		ctl.renderProfileButtons(c, p, tx, e, st, hasDetail)
	})
}

// renderProfileInfo shows what the Bot is: who it is, its screen, its routines,
// and whether it may notify.
func (ctl *Controller) renderProfileInfo(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState) {
	body := ui.Scroll(c.Key("bot-profile-body-")).TrackScroll(st.place()).FillWidth().Grow(1).MinHeight(0)
	body.Children(func() {
		ui.Column(c).FillWidth().Padding(20, pageEdge, 24, pageEdge).Gap(sectionGap).Children(func() {
			ctl.renderIdentity(c, p, tx, e, st)
			ctl.renderPageRows(c, p, tx, e, st)
			ctl.renderPreview(c, p, tx, e)
			ctl.renderRoutines(c, p, tx, e, st)
			ctl.renderFiles(c, p, tx, e)
			ctl.renderNotifications(c, p, tx, e)
		})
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
func (ctl *Controller) renderPageRows(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState) {
	ctl.loadToday(c, e, st)
	ctl.loadCare(c, e, st)
	ctl.loadMemory(c, e, st)
	ctl.loadLife(c, e, st)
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
		links = append(links, pageLink{subLife, kit.HeartIcon, tx.BotsLife(), lifeGist(tx, e, st.life.data.Trip), p.Muted})
	}
	if len(links) == 0 {
		return
	}
	quietCard(c, "bot-pages").Clip().Children(func() {
		for i, l := range links {
			if i > 0 {
				ui.Box(c.Key("bot-page-line-" + l.sub)).FillWidth().Height(1).Background(p.Text.Alpha(.06))
			}
			ctl.pageRow(c, p, st, l)
		}
	})
}

// pageLink opens a page of the Bot and says in short what is there.
type pageLink struct {
	sub   string
	icon  kit.IconRef
	title string
	gist  string
	tone  ui.Color
}

func (ctl *Controller) pageRow(c *ui.Context, p kit.Palette, st *pageState, l pageLink) {
	row := ui.ButtonBase(c.Key("bot-page-"+l.sub)).Row().FillWidth().MinWidth(0).MinHeight(ctl.host.TouchControlSize(c, 42)).Padding(8, cardPad).Gap(markGap).
		AlignItems(ui.Center).Label(l.title).Description(l.gist)
	if row.Pressed() {
		row.Background(p.Pressed)
	} else if kit.TouchHover(c, row) {
		row.Background(p.Hover)
	}
	kit.ApplyHoverColorTransition(c, row)
	row.Children(func() {
		rowMark(c, l.icon, p.Muted)
		ui.Text(c, l.title).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Shrink(0)
		ui.Text(c, l.gist).FontSize(kit.FontBody).TextColor(l.tone).TextAlign(ui.End).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		kit.ChevronRightIcon.DrawView(c, 11, p.Tertiary, 0, true).Shrink(0)
	})
	kit.BindTouchClick(c, row, func() {
		ctl.host.TouchHapticSelection(c)
		st.sub = l.sub
		*st.place() = ui.ScrollState{}
	})
}

// renderProfilePage draws the routine page, the routine form, or the look editor.
func (ctl *Controller) renderProfilePage(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState, draft *routineEdit, width float32) {
	top := float32(12)
	if st.routineID != "" || st.sub != "" && st.edit == nil {
		top = 4
		ctl.renderRoutineBar(c, p, tx, e, st)
	}
	body := ui.Scroll(c.Key("bot-profile-body-" + st.shows())).TrackScroll(st.place()).FillWidth().Grow(1).MinHeight(0)
	body.Children(func() {
		ui.Column(c).FillWidth().Padding(top, pageEdge, 24, pageEdge).Children(func() {
			switch {
			case draft != nil:
				ctl.renderRoutineEdit(c, p, tx, e, st, draft)
			case st.routineID != "":
				ui.Column(c).FillWidth().Gap(sectionGap).Children(func() { ctl.renderRoutinePage(c, p, tx, e, st) })
			case st.edit != nil:
				ctl.renderEditLook(c, p, tx, e, st, width-2*pageEdge)
			case st.sub == subCare:
				ui.Column(c.Key("bot-care-page")).FillWidth().Gap(sectionGap).Children(func() { ctl.renderCarePage(c, p, tx, e, st) })
			case st.sub == subMemory:
				ui.Column(c.Key("bot-memory-page")).FillWidth().Gap(sectionGap).Children(func() { ctl.renderMemoryPage(c, p, tx, e, st) })
			case st.sub == subLife:
				ui.Column(c.Key("bot-life-page")).FillWidth().Gap(sectionGap).Children(func() { ctl.renderLifePage(c, p, tx, e, st) })
			default:
				ui.Column(c.Key("bot-today-page")).FillWidth().Gap(sectionGap).Children(func() { ctl.renderTodayPage(c, p, tx, e, st) })
			}
		})
	})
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

func (s pagePart) render(c *ui.Context, p kit.Palette, body func()) {
	ui.Column(c.Key(s.key)).FillWidth().MinWidth(0).Children(func() {
		ui.Box(c.Key("head")).FillWidth().Padding(0, pageInset).Children(func() { sectionTitle(c, p, s.title, s.note) })
		list := ui.Column(c.Key("body")).FillWidth().MinWidth(0)
		if s.rows {
			list.Gap(1).Margin(rowTop, 0, -rowPad, 0)
		} else {
			list.Gap(headGap).Margin(headGap, 0, 0, 0)
		}
		list.Children(body)
	})
}

// pageHead is the title of a page and what there is to say about it.
func pageHead(c *ui.Context, p kit.Palette, key, title, note string) {
	ui.Column(c.Key(key)).FillWidth().Gap(4).Padding(0, pageInset).Children(func() {
		ui.Text(c, title).FontSize(kit.FontTitle).FontWeight(kit.WeightStrong).LineHeight(1.3).TextColor(p.Text).MaxLines(3).Ellipsis("…").Selectable()
		if note != "" {
			ui.Text(c, note).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Muted)
		}
	})
}

// rowMark is the mark in front of a row, level with its first line.
func rowMark(c *ui.Context, icon kit.IconRef, tone ui.Color) {
	ui.Box(c.Key("mark")).Size(markWidth, rowLine).Center().Shrink(0).Children(func() { icon.DrawView(c, 14, tone, 0, true) })
}

// quietRow is a row that opens something: its mark, and body beside it. It has a
// surface only under the pointer.
func (ctl *Controller) quietRow(c *ui.Context, p kit.Palette, key string, icon kit.IconRef, tone ui.Color, body func()) ui.Element {
	row := ui.ButtonBase(c.Key(key)).Row().FillWidth().MinWidth(0).MinHeight(ctl.host.TouchControlSize(c, rowLine+2*rowPad)).Radius(9).Padding(rowPad, pageInset).AlignItems(ui.Center)
	if row.Pressed() {
		row.Background(p.Pressed)
	} else if kit.TouchHover(c, row) {
		row.Background(p.Hover)
	}
	kit.ApplyHoverColorTransition(c, row)
	row.Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(markGap).AlignItems(ui.Start).Children(func() {
			rowMark(c, icon, tone)
			body()
		})
	})
	return row
}

// lineOf is a line of a row, with what it says in the middle of its height.
func lineOf(c *ui.Context, height float32, body func()) {
	ui.Row(c).FillWidth().MinWidth(0).Height(height).Gap(8).AlignItems(ui.Center).Children(body)
}

// barHeight is the height of the bars at the top of the profile. Next to a chat
// they are as high as its header, so that both stand on one line.
func (ctl *Controller) barHeight(c *ui.Context) float32 {
	return max(HeaderHeight, ctl.host.TouchControlSize(c, 30)+18)
}

// renderProfileButtons puts the menu and the close button over the corner.
func (ctl *Controller) renderProfileButtons(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState, compact bool) {
	ui.Row(c.Key("bot-profile-buttons")).Absolute().Top(0).Right(pageEdge).Height(ctl.barHeight(c)).Gap(2).AlignItems(ui.Center).Children(func() {
		name, items := e.Name, func() []kit.ActionSheetItem { return ctl.MenuItems(tx, e) }
		i := st.openRoutine(e)
		gone := st.routineID != "" && i < 0 // the Bot's menu would look like the routine's
		if i >= 0 {
			r := e.Routines[i]
			name, items = r.Name, func() []kit.ActionSheetItem { return ctl.routineMenuItems(tx, e, r) }
		}
		if !compact && st.edit == nil && st.drafts[st.routineID] == nil && !gone {
			more := ctl.quietButton(c, p, "bot-profile-more", tx.BotsMoreActions(name), kit.RDMoreIcon)
			ctl.host.AttachAdaptiveMenuButtonLazy(c, p, more, "bot-profile-menu-"+pageKey(e)+st.routineID, name, items)
		}
		ctl.quietButton(c, p, "bot-profile-close", tx.BotsProfileClose(), kit.CloseIcon).OnClick(func() {
			ctl.host.TouchHapticSelection(c)
			ctl.SetProfileOpen(false)
		})
	})
}

// quietButton is an icon that gets a surface only under the pointer.
func (ctl *Controller) quietButton(c *ui.Context, p kit.Palette, key, label string, icon kit.IconRef) ui.Element {
	side := ctl.host.TouchControlSize(c, 30)
	b := ui.ButtonBase(c.Key(key)).Size(side, side).Radius(9).Center().Shrink(0).Label(label).Tooltip(label)
	tone := p.Muted
	switch {
	case b.Pressed():
		b.Background(p.Pressed)
		tone = p.Text
	case kit.TouchHover(c, b):
		b.Background(p.Hover)
		tone = p.Text
	}
	kit.ApplyHoverColorTransition(c, b)
	kit.ApplyTouchPressScale(c, b, .92, kit.MotionDisabled(ctl.host.Motion(), c))
	b.Children(func() { icon.DrawView(c, 14, tone, 0, true) })
	return b
}

// doubleTapTime is how long a tap on the face waits for a second one.
const doubleTapTime = 300 * time.Millisecond

// tapFace pats the Bot on a double tap. A single one is to
// change how it looks, once no second one came.
func (ctl *Controller) tapFace(c *ui.Context, e agentchat.BotEntry, st *pageState) {
	if st.faceTapAt.IsZero() {
		st.faceTapAt = c.Now()
		return
	}
	st.faceTapAt = time.Time{}
	ctl.host.TouchHapticSelection(c)
	ctl.Pat(c, e)
}

func (ctl *Controller) settleFaceTap(c *ui.Context, e agentchat.BotEntry, st *pageState) {
	if st.faceTapAt.IsZero() {
		return
	}
	if left := doubleTapTime - c.Now().Sub(st.faceTapAt); left > 0 {
		c.After(left)
		return
	}
	st.faceTapAt = time.Time{}
	ctl.editLook(e)
}

func (ctl *Controller) renderIdentity(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState) {
	ui.Column(c.Key("bot-identity")).FillWidth().AlignItems(ui.Center).Children(func() {
		face := ui.ButtonBase(c.Key("bot-profile-face")).Radius(kit.BotPictureRadius(92)).Label(tx.BotsEditLook()).Tooltip(tx.BotsEditLook()).Disabled(e.Offline)
		kit.ApplyTouchPressScale(c, face, .96, kit.MotionDisabled(ctl.host.Motion(), c))
		face.Children(func() { kit.RenderBotPicture(c, ctl.Face(c, e), 92) })
		face.OnClick(func() { ctl.tapFace(c, e, st) })
		ctl.settleFaceTap(c, e, st)
		ui.Text(c, e.Name).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).TextAlign(ui.Center).MaxLines(2).Ellipsis("…").Margin(12, 0, 0, 0).Selectable()
		role := e.Label
		if role == "" && e.Primary {
			role = tx.BotsMainRole()
		}
		if role != "" {
			ui.Text(c, role).FontSize(kit.FontBody).TextColor(p.Muted).TextAlign(ui.Center).MaxLines(2).Ellipsis("…").Margin(2, 0, 0, 0)
		}
		if note := ctl.hostNote(tx, e); note != "" {
			ui.Text(c, note).FontSize(kit.FontBody).TextColor(p.Tertiary).TextAlign(ui.Center).MaxLines(2).Margin(2, 0, 0, 0)
		}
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
func (ctl *Controller) renderEditLook(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState, width float32) {
	save := func() { ctl.saveLook(tx, e, st) }
	ui.Column(c.Key("bot-edit-look")).FillWidth().Padding(26, 0, 0, 0).Gap(16).AlignItems(ui.Center).Children(func() {
		ctl.renderLook(c, p, tx, lookEditor{key: "bot-look", look: st.edit, width: min(width, 301), disabled: st.saving || e.Offline, withLabel: true, err: &st.editErr, submit: save})
		dialogError(c, p, "bot-look-err", st.editErr)
		ui.Row(c).Gap(8).Children(func() {
			kit.ChatButton(c, "bot-look-cancel", tx.BotsCancel(), false).Disabled(st.saving).OnClick(func() { st.edit = nil })
			kit.ChatButton(c, "bot-look-save", tx.BotsSave(), true).Disabled(st.saving || e.Offline).OnClick(save)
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
func sectionTitle(c *ui.Context, p kit.Palette, title, note string) {
	ui.Row(c).FillWidth().MinWidth(0).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Muted).SingleLine().Shrink(0)
		ui.Spacer(c)
		if note != "" {
			ui.Text(c, note).FontSize(kit.FontLabel).TextColor(p.Tertiary).SingleLine().Ellipsis("…").MinWidth(0)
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
func (ctl *Controller) renderPreview(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry) {
	list := ctl.host.Bots().Screens(e.ServerID, e.ID)
	open := len(list) > 0 && !e.Offline
	var scr agentproto.BotScreen
	place := ""
	if open {
		scr = list[0]
		place = ctl.screenPlace(tx, e, scr)
	}
	pagePart{key: "bot-screen", title: tx.BotsScreen(), note: place}.render(c, p, func() {
		card := ui.ButtonBase(c.Key("bot-screen-open")).Bind(&ctl.previewBox).FillWidth().AspectRatio(1.6).Radius(13).Clip().Center().
			Background(p.Text.Alpha(.03)).Label(tx.BotsComputerOpen()).Disabled(!open)
		if !open {
			card.DimDisabled(false).Border(1, p.Border).Children(func() {
				ui.Column(c).Gap(12).AlignItems(ui.Center).Children(func() {
					face := ctl.Face(c, e)
					face.Mood = pixelart.BotAsleep
					kit.RenderBotFace(c, face, 36)
					ui.Text(c, tx.BotsScreenNone()).FontSize(kit.FontBody).TextColor(p.Tertiary)
				})
			})
			return
		}
		card.Description(screenTitle(tx, e, scr)).Border(1, p.BorderStrong)
		if card.Pressed() || kit.TouchHover(c, card) {
			card.Border(1, p.Accent)
		}
		kit.ApplyHoverColorTransition(c, card)
		card.Children(func() {
			if _, bm := ctl.picture(e, scr.SessionID, false); bm != nil {
				ui.Image(c, bm).Fill().Fit(ui.Cover)
			} else {
				kit.RenderPixelOrbitSpinner(c, 14, c.Theme().Dark, p, kit.MotionDisabled(ctl.host.Motion(), c))
			}
		})
		kit.BindTouchClick(c, card, func() {
			ctl.host.TouchHapticSelection(c)
			ctl.OpenScreen(e.ChatSessionID, scr.SessionID, false)
		})
	})
}

// renderRoutines lists what the Bot does by itself, and when it does it next.
func (ctl *Controller) renderRoutines(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState) {
	zone := ctl.zone(c.Now())
	pagePart{key: "bot-routines", title: tx.BotsRoutines(), rows: len(e.Routines) > 0}.render(c, p, func() {
		if len(e.Routines) == 0 {
			ui.Text(c, tx.BotsRoutinesEmpty(e.Name)).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Tertiary).Padding(0, pageInset)
		}
		for _, r := range e.Routines {
			ctl.renderRoutineRow(c, p, tx, e, st, r, zone)
		}
	})
}

func (ctl *Controller) renderRoutineRow(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState, r agentproto.BotRoutineView, zone string) {
	state, failing := routineState(tx, r, zone, c.Now())
	ui.Box(c.Key("bot-routine-" + r.ID)).FillWidth().MinWidth(0).Children(func() {
		row := ctl.quietRow(c, p, "open", kit.ClockIcon, p.Tertiary, func() {
			name, sub := p.Text, p.Tertiary
			if !r.Enabled {
				name = p.Muted
			}
			if failing {
				sub = p.Danger
			}
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				lineOf(c, rowLine, func() {
					ui.Text(c, r.Name).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(name).SingleLine().Ellipsis("…").MinWidth(0)
				})
				lineOf(c, rowNote, func() {
					ui.Text(c, state).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(sub).SingleLine().Ellipsis("…").MinWidth(0)
				})
			})
			ui.Box(c).Size(ctl.host.TouchControlSize(c, 30)-pageInset, 1).Shrink(0) // room for the button
		}).Label(r.Name).Description(state)
		// The button shows under the pointer, and always where there is none.
		button := row.Hovered() || kit.EffectiveNoHover(c) || kit.IsPhoneWorkspace(c)
		kit.BindTouchClick(c, row, func() {
			ctl.host.TouchHapticSelection(c)
			st.showRoutine(r.ID)
		})
		ctl.host.AttachAdaptiveContextMenuLazy(c, p, row, "bot-routine-menu-"+r.ID, r.Name, func() []kit.ActionSheetItem {
			return ctl.routineMenuItems(tx, e, r)
		})
		label, icon := tx.BotsRoutineResume(), kit.PlayIcon
		if r.Enabled {
			label, icon = tx.BotsRoutinePause(), kit.PauseIcon
		}
		// It stands right below the close button of the profile.
		ui.Row(c.Key("toggle")).Absolute().PassThrough().Top(0).Bottom(0).Right(0).AlignItems(ui.Center).Children(func() {
			toggle := ctl.quietButton(c, p, "bot-routine-on-"+r.ID, label, icon).Disabled(e.Offline)
			if !button && !toggle.Hovered() && !toggle.Focused() {
				toggle.Opacity(0)
			}
			toggle.OnClick(func() {
				ctl.host.TouchHapticSelection(c)
				ctl.enableRoutine(e, r, !r.Enabled)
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

// renderFiles lists the Bot's files, which are who it is and what it
// remembers. Each opens beside the chat, where the user can edit it.
func (ctl *Controller) renderFiles(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry) {
	var files, days []string
	for _, name := range e.Files {
		if strings.HasPrefix(name, agentproto.BotNotesDir+"/") {
			days = append(days, name)
		} else {
			files = append(files, name)
		}
	}
	if len(e.Files) == 0 {
		return
	}
	// On the phone the profile covers the chat, and so the file.
	phone := kit.IsPhoneWorkspace(c)
	open := func(name string) { ctl.openBotFile(phone, e, name) }
	pagePart{key: "bot-files", title: tx.BotsFiles(), rows: true}.render(c, p, func() {
		for _, name := range files {
			row := ctl.fileRow(c, p, "bot-file-"+name, fileTitle(tx, name), name).Disabled(e.Offline)
			kit.BindTouchClick(c, row, func() {
				ctl.host.TouchHapticSelection(c)
				open(name)
			})
		}
		if len(days) > 0 {
			row := ctl.fileRow(c, p, "bot-file-notes", tx.BotsFileNotes(), agentproto.BotNotesDir+"/").Disabled(e.Offline)
			ctl.host.AttachAdaptiveMenuButtonLazy(c, p, row, "bot-file-notes-"+pageKey(e), tx.BotsFileNotes(), func() []kit.ActionSheetItem {
				var items []kit.ActionSheetItem
				for _, name := range days {
					day := strings.TrimSuffix(strings.TrimPrefix(name, agentproto.BotNotesDir+"/"), ".md")
					items = append(items, kit.ActionSheetItem{Label: day, Run: func() { open(name) }})
				}
				return items
			})
		}
	})
}

func (ctl *Controller) openBotFile(phone bool, e agentchat.BotEntry, name string) {
	if phone {
		ctl.SetProfileOpen(false)
	}
	ctl.host.OpenFile(e.ServerID, e.Folder, name)
}

// fileRow is one file of a Bot: what it holds, and what it is called.
func (ctl *Controller) fileRow(c *ui.Context, p kit.Palette, key, title, name string) ui.Element {
	return ctl.quietRow(c, p, key, kit.FileDocIcon, p.Tertiary, func() {
		lineOf(c, rowLine, func() {
			ui.Text(c, title).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			ui.Text(c, name).FontSize(kit.FontLabel).Font(ctl.host.MonoFontFamily()).TextColor(p.Tertiary).SingleLine().Shrink(0)
		})
	}).Label(title).Description(name)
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

// renderNotifications is the switch for a Bot's notifications.
func (ctl *Controller) renderNotifications(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry) {
	refused := ctl.host.AlertsRefused() && !e.NotificationsOff
	ui.Column(c.Key("bot-notifications")).FillWidth().Padding(0, pageInset).Gap(6).Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).MinHeight(24).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.BotsNotifications()).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Grow(1).MinWidth(0)
			if refused {
				kit.SettingsButton(c, "bot-notifications-settings", p, tx.BotsNotificationsOpenSettings()).OnClick(ctl.host.OpenAlertSettings)
				return
			}
			on := !e.NotificationsOff
			kit.SettingsSwitchKeyed(c.Key("bot-notifications-on"), &on).Label(tx.BotsNotifications()).Description(tx.BotsNotificationsNote()).Disabled(e.Offline).OnChange(func() {
				ctl.host.TouchHapticSelection(c)
				ctl.host.Bots().SetNotificationsOffAsync(e, !on, func(err error) { ctl.toastError(e.Name, err) })
			})
		})
		if refused {
			ui.Text(c, tx.BotsNotificationsOffNote()).FontSize(kit.FontLabel).LineHeight(1.4).TextColor(p.Tertiary)
		}
	})
}
