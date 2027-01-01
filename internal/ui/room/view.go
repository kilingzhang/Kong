package room

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	// detailsWidth is the details panel's width; detailsBeside the least pane
	// width that keeps it beside the room rather than over it.
	detailsWidth  = float32(304)
	detailsBeside = float32(860)
	// barHeight is the height of the hive's bar, and of the panel's beside it.
	barHeight = float32(46)
	// quietAfter is how long a busy member goes without a sign of work before
	// the room says so (docs/specs/hive.md 7.2).
	quietAfter = 90 * time.Second
)

// view is one frame of one room pane.
type view struct {
	ctrl  *Controller
	args  Args
	p     kit.Palette
	tx    locales.Messages
	tones kit.AgentTones
	e     *agentchat.RoomEntry
	st    *paneState
	now   time.Time
	names names
	// beside says the details stand beside the conversation, not over it.
	beside bool
}

// Render draws the room pane as a group chat (docs/specs/hive.md 7.2): its
// bar, the conversation, the composer, and the details beside or over it.
func (ctrl *Controller) Render(c *ui.Context, args Args) {
	rooms := ctrl.host.Rooms()
	e, ok := rooms.Room(args.RoomKey)
	if !ok {
		ctrl.renderMissing(c, args)
		return
	}
	rooms.Watch(args.RoomKey)
	st := ctrl.pane(args.BlockID, args.RoomKey)
	if draft, ok := ctrl.drafts[args.RoomKey]; ok {
		delete(ctrl.drafts, args.RoomKey)
		st.composer.write(draft)
	}
	if ctrl.askDelete[args.RoomKey] {
		delete(ctrl.askDelete, args.RoomKey)
		st.confirmDelete = true
	}
	if ctrl.askEnd[args.RoomKey] {
		delete(ctrl.askEnd, args.RoomKey)
		st.confirmEnd = true
	}
	v := &view{ctrl: ctrl, args: args, p: args.Palette, tx: args.Tx, e: e, st: st, now: ctrl.now(),
		tones: ctrl.host.AgentTones(args.Theme, args.Palette), names: names{e: e, tx: args.Tx}}
	beside := !args.Phone && args.PaneW >= detailsBeside
	v.beside = beside
	if find := ctrl.jumps[args.RoomKey]; find != nil && len(e.Records) > 0 {
		delete(ctrl.jumps, args.RoomKey)
		v.show(find(e))
	}
	// Each hive has a view of its own: going from one to another in the same
	// pane hands nothing over, neither a place in the conversation nor motion.
	pane := ui.Row(c.Key("room-pane-" + args.BlockID + "-" + e.Key)).Fill().MinWidth(0).MinHeight(0)
	if args.Phone && args.Back != nil && !st.shown.details {
		// A Bot's room goes back to the Bot's chat, not to the list behind it.
		if _, back := (kit.BackSwipe{Offset: &st.swipe, Width: args.PaneW}).Follow(c, pane); back {
			kit.PlayTouchHapticLight(c)
			args.Back()
		}
	}
	pane.Children(func() {
		defer v.selectionBar(c, pane)
		ui.Column(c.Key("room-main-" + args.BlockID)).Grow(1).MinWidth(0).MinHeight(0).FillHeight().Children(func() {
			// On the phone the header above says the room's state and holds
			// its actions; a Bot's room keeps its bar, for the way back.
			if !args.Phone || args.Back != nil {
				v.bar(c)
				ui.Box(c).FillWidth().Height(1).Shrink(0).Background(v.p.Border)
			}
			v.feed(c)
			v.foot(c)
		})
		if !st.shown.details {
			st.detailsScroll = ui.ScrollState{}
			return
		}
		if args.Phone {
			v.phoneDetails(c)
			return
		}
		if beside {
			ui.Box(c.Key("room-details-" + args.BlockID)).Width(detailsWidth).Shrink(0).FillHeight().Children(func() {
				ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Width(1).Background(v.p.Border)
				v.details(c)
			})
			return
		}
		// Over the room: the panel from the right, and beside it a scrim
		// that closes it.
		w := min(detailsWidth+40, max(args.PaneW-48, 260))
		scrim := ui.ButtonBase(c.Key("room-details-scrim-" + args.BlockID)).Absolute().Top(0).Bottom(0).Left(0).Right(0).ZIndex(7).
			Background(ui.Hex("#000000").Alpha(.18)).TabStop(false).Label(v.tx.RoomDetailsClose())
		scrim.OnClick(func() { st.shown.details = false })
		ui.Box(c.Key("room-details-over-"+args.BlockID)).Absolute().Top(0).Bottom(0).Right(0).Width(w).ZIndex(8).
			Background(v.p.Canvas).Shadow(-6, 0, 24, 0, ui.RGBA(10, 12, 24, .16)).Children(func() {
			c.OnShortcut(0, ui.KeyEscape, func() { st.shown.details = false })
			v.details(c)
		})
	})
	if st.confirmEnd {
		v.confirmEnd(c)
	}
	if st.confirmDelete {
		v.confirmDelete(c)
	}
	if st.confirmBring {
		v.confirmBring(c)
	}
	if st.confirmRemove.open {
		v.removeDialog(c)
	}
}

// renderMissing says why a room does not show: its computer is not
// connected, or the room is gone.
func (ctrl *Controller) renderMissing(c *ui.Context, args Args) {
	p, tx := args.Palette, args.Tx
	ui.Column(c.Key("room-missing-" + args.BlockID)).Fill().AlignItems(ui.Center).Justify(ui.Center).Gap(6).Padding(24).Children(func() {
		kit.AgentCollabIcon.View(c, 22, p.Tertiary)
		ui.Text(c, tx.RoomMissingTitle()).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text)
		ui.Text(c, tx.RoomMissingDesc()).FontSize(kit.FontBody).TextColor(p.Muted).TextAlign(ui.Center).MaxWidth(360)
	})
}

// still reports whether motion is off.
func (v *view) still(c *ui.Context) bool { return kit.MotionDisabled(v.ctrl.host.Motion(), c) }

// ---- The bar ----

// bar is the hive as a group chat's head: its picture and how it goes, which
// open the details, the tasks as a small ring, and pause or go on. The pane's
// header above it already says the chat's title.
func (v *view) bar(c *ui.Context) {
	p, tx, e, st := v.p, v.tx, v.e, v.st
	// The picture stands in line with the title above it and the characters
	// below, and the menu with the last of the buttons above.
	padL := v.side() - 5
	if v.args.Back != nil {
		padL = 6
	}
	ui.Row(c.Key("room-bar-"+v.args.BlockID)).FillWidth().Height(barHeight).Shrink(0).Padding(0, 5, 0, padL).Gap(2).AlignItems(ui.Center).Children(func() {
		if back := v.args.Back; back != nil {
			v.iconButton(c, "room-back", kit.BackIcon, tx.RoomBackToChat(), false).OnClick(back)
		}
		head := ui.ButtonBase(c.Key("room-details-"+v.args.BlockID)).MinWidth(0).Shrink(1).Height(38).Padding(0, 10, 0, 5).Radius(11).Gap(9).
			AlignItems(ui.Center).Justify(ui.Start).Label(tx.RoomDetails()).Expanded(st.shown.details)
		switch {
		case head.Pressed():
			head.Background(p.Pressed)
		case kit.TouchHover(c, head) || st.shown.details:
			head.Background(p.Hover)
		}
		kit.ApplyHoverColorTransition(c, head)
		head.Children(func() {
			v.picture(c)
			text, waiting := v.status(false)
			tone := v.tones.Secondary
			if waiting {
				tone = kit.WaitingColor(c.Theme().Dark)
			}
			ui.Column(c).MinWidth(0).Shrink(1).Children(func() {
				if v.args.Back != nil {
					ui.Text(c, kit.FirstNonEmptyString(v.ctrl.title(e), tx.RoomOpenTitle())).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0)
				}
				ui.Text(c, text).FontSize(kit.FontBody).TextColor(tone).SingleLine().Ellipsis("…").MinWidth(0)
			})
		})
		head.OnClick(func() { st.shown.details, st.shown.member = !st.shown.details, "" })
		ui.Box(c).Grow(1)
		if e.Starting {
			// There is nothing to stop or look into yet.
			return
		}
		v.tasksRing(c)
		if e.Live() {
			if e.State == agentproto.RoomStatePaused {
				v.barButton(c, "room-resume", kit.PlayIcon, tx.RoomGoOn(), func(done func()) { v.ctrl.host.Rooms().Resume(e.Key, v.doneErr(done)) })
			} else {
				v.barButton(c, "room-pause", kit.PauseIcon, tx.RoomPause(), func(done func()) { v.ctrl.host.Rooms().Pause(e.Key, v.doneErr(done)) })
			}
		}
		// A Bot's room is the Bot's work: it ends with the Bot's say, and
		// stays to back the Bot's card.
		if e.Bot == "" || e.Live() {
			more := v.iconButton(c, "room-more", kit.RDMoreIcon, tx.RoomMore(), false)
			v.ctrl.host.AttachMenu(c, p, more, "room-more-menu-"+v.args.BlockID, v.ctrl.title(e), func() []kit.ActionSheetItem {
				return v.moreItems()
			})
		}
	})
}

// picture is the hive's picture. The characters of one that just started come
// into it from the message box it started in.
func (v *view) picture(c *ui.Context) {
	var from []ui.ElementTransition
	if v.e.Starting && !v.still(c) {
		for _, m := range v.activeMembers() {
			from = append(from, kit.HiveFaceFlight(c, v.e.ID, m.Name))
		}
	}
	kit.RenderHivePicture(c, Looks(v.e), 28, from...)
}

// moreItems are the group's menu: its chat as it was before, then ending
// or deleting the group.
func (v *view) moreItems() []kit.ActionSheetItem {
	var items []kit.ActionSheetItem
	if home := v.e.Home; home != "" {
		chat := kit.AgentSideChatIcon
		items = append(items, kit.ActionSheetItem{Label: v.tx.RoomOpenFullChat(), Icon: &chat, Run: func() { v.ctrl.host.OpenSession(home) }},
			kit.ActionSheetItem{Separator: true})
	}
	return append(items, removals(v.tx, v.e, v.st)...)
}

// removals are the menu entries that end or delete a room.
func removals(tx locales.Messages, e *agentchat.RoomEntry, st *paneState) []kit.ActionSheetItem {
	var items []kit.ActionSheetItem
	stop, trash := kit.AgentStopIcon, kit.AgentTrashIcon
	// A finished hive ends too: that hands its chat back as a plain chat.
	if e.State != agentproto.RoomStateEnded {
		items = append(items, kit.ActionSheetItem{Label: tx.RoomEnd(), Icon: &stop, Destructive: true, Run: func() { st.confirmEnd = true }})
	}
	if e.Bot == "" {
		items = append(items, kit.ActionSheetItem{Label: tx.RoomDelete(), Icon: &trash, Destructive: true, Run: func() { st.confirmDelete = true }})
	}
	return items
}

// stateLabel says how the room is: working, paused, reviewing, finished, ended.
func stateLabel(tx locales.Messages, state string) string {
	switch state {
	case agentproto.RoomStatePaused:
		return tx.RoomStatePaused()
	case agentproto.RoomStateReviewing:
		return tx.RoomStateReviewing()
	case agentproto.RoomStateFinished:
		return tx.RoomStateFinished()
	case agentproto.RoomStateEnded:
		return tx.RoomStateEnded()
	}
	return tx.RoomStateWorking()
}

// statePill says how the room is: working, paused, reviewing, finished, ended.
func (v *view) statePill(c *ui.Context) {
	p, tx, e := v.p, v.tx, v.e
	// Blue while the room works, as the sidebar shows running chats; green
	// once it is done.
	tone, label := p.Info, stateLabel(tx, e.State)
	switch e.State {
	case agentproto.RoomStatePaused:
		tone = p.Warning
	case agentproto.RoomStateFinished:
		tone = p.Success
	case agentproto.RoomStateEnded:
		tone = p.Tertiary
	}
	ui.Row(c.Key("room-state-"+v.args.BlockID)).Height(22).Padding(0, 9, 0, 7).Radius(11).Gap(6).AlignItems(ui.Center).Shrink(0).
		Background(tone.Alpha(.12)).Children(func() {
		kit.RenderStatusDot(c, 7, tone)
		ui.Text(c, label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tone).SingleLine()
	})
}

func (v *view) iconButton(c *ui.Context, key string, icon kit.IconRef, label string, on bool) ui.Element {
	p := v.p
	side := v.ctrl.host.TouchControlSize(c, 28)
	btn := ui.ButtonBase(c.Key(key+"-"+v.args.BlockID)).Size(side, side).Radius(8).Center().Shrink(0).Label(label).Tooltip(label).Expanded(on)
	tone := p.Muted
	switch {
	case btn.Pressed():
		btn.Background(p.Pressed)
		tone = p.Text
	case on || kit.TouchHover(c, btn):
		btn.Background(p.Hover)
		tone = p.Text
	}
	kit.ApplyHoverColorTransition(c, btn)
	kit.ApplyTouchPressScale(c, btn, .92, v.still(c))
	btn.Children(func() { icon.View(c, 15, tone) })
	return btn
}

// barButton runs an action once at a time.
func (v *view) barButton(c *ui.Context, key string, icon kit.IconRef, label string, run func(done func())) {
	btn := v.iconButton(c, key, icon, label, false)
	busy := v.st.busy[key]
	btn.Disabled(busy)
	btn.OnClick(func() {
		if v.st.busy[key] {
			return
		}
		v.st.busy[key] = true
		run(func() { delete(v.st.busy, key) })
	})
}

// doneErr reports a failed call and frees its button.
func (v *view) doneErr(done func()) func(error) {
	return func(err error) {
		done()
		v.ctrl.fail(v.tx, err)
	}
}

func (v *view) activeMembers() []agentproto.RoomMember {
	var out []agentproto.RoomMember
	for _, m := range v.e.Members {
		if !m.Left {
			out = append(out, m)
		}
	}
	return out
}

// ---- The conversation ----

// rows is the conversation, worked out again only when the room changes.
func (v *view) rows() []feedRow {
	rev := v.ctrl.host.Rooms().Rev()
	if v.st.feed.rev != rev || v.st.feed.tx != v.tx || v.st.feed.rows == nil {
		v.st.feed.rows, v.st.feed.rev, v.st.feed.tx = buildChatFeed(v.e, v.tx, v.fromChat()), rev, v.tx
	}
	return v.st.feed.rows
}

// feed draws the conversation, and over its end the way back there.
func (v *view) feed(c *ui.Context) {
	f, seq := &v.st.feed, v.e.ReadSeq
	if v.e.Starting && f.landedAt.IsZero() {
		f.landedAt = v.now
		// The person goes on writing where the message box went.
		v.st.composer.focus = !kit.UsesTouchControls(c)
	}
	if seq != f.lastSeq {
		// What was there when the pane opened stands; what comes later
		// appears softly, but not again when the person scrolls back to it.
		if f.lastSeq > 0 && v.now.Sub(f.freshAt) > freshFor {
			f.freshSeq = f.lastSeq
		}
		f.freshAt, f.lastSeq = v.now, seq
	}
	if f.seen == 0 || f.list.AtEnd() {
		f.seen = seq
	}
	wrap := ui.Column(c.Key("room-feed-wrap-" + v.args.BlockID)).Grow(1).FillWidth().MinHeight(0)
	if !v.touch(c) {
		// On a touch screen a long press on a message offers to copy it.
		v.selectable(c, wrap)
	}
	wrap.Children(func() {
		v.conversation(c, v.shown(v.rows()))
		// A sliver of conversation has no place for the button.
		if wrap.Bounds().H >= jumpNeeds {
			v.jumpPill(c)
		}
	})
}

// selectable lets the person select and copy the text in el, which holds no
// other selectable part.
func (v *view) selectable(c *ui.Context, el ui.Element) ui.Element {
	el.Selectable()
	v.ctrl.host.AttachSelection(c, v.args, el)
	return el
}

// selectionBar draws what the person can do with the text they selected in
// the pane.
func (v *view) selectionBar(c *ui.Context, pane ui.Element) {
	quote := v.quote
	if v.e.State == agentproto.RoomStateEnded {
		quote = nil
	}
	v.ctrl.host.RenderSelectionBar(c, v.args, pane, quote)
}

// quote puts a quote at the end of the message being written. The names in it
// call nobody.
func (v *view) quote(text string) {
	before := strings.TrimRight(v.st.composer.draft, " \n")
	if before != "" {
		before += "\n\n"
	}
	v.st.composer.write(before + callsNobody(v.tx, text, v.e.Members) + "\n")
}

// fresh reports a record that came in just now, after the pane opened.
func (v *view) fresh(seq int64) bool {
	f := &v.st.feed
	return f.freshSeq > 0 && seq > f.freshSeq && v.now.Sub(f.freshAt) <= freshFor
}

// side is the space beside the conversation and the composer.
func (v *view) side() float32 {
	if v.args.Phone {
		return 12
	}
	return 20
}

// conversation is the scrolling part of the feed: the way to what was said
// before, the rows, and what goes on now. A hive may say thousands of things,
// so only the rows in view are drawn.
func (v *view) conversation(c *ui.Context, rows []feedRow) {
	f := &v.st.feed
	if len(rows) == 0 {
		ui.Row(c).FillWidth().Grow(1).Justify(ui.Center).Padding(40, v.side()).Children(func() {
			ui.Text(c, v.tx.RoomLoading()).FontSize(kit.FontBody).TextColor(v.p.Muted)
		})
		return
	}
	v.backLands(c)
	n := len(rows) + 2
	f.list.FollowEnd, f.list.FollowAnimation = true, nil
	if v.ctrl.host.Selecting(v.args.BlockID) {
		// What comes in does not pull the text away the person selected.
		f.list.HoldPlace()
	}
	if !v.still(c) {
		f.glide = kit.MotionDisclosureAnimForMode(kit.MotionContextMode(c))
		f.list.FollowAnimation = &f.glide
	}
	f.list.Key = func(i int) any {
		switch i {
		case 0:
			return "earlier"
		case n - 1:
			return "now"
		}
		return rows[i-1].seq
	}
	feed := ui.List(c.Key("room-feed-"+v.args.BlockID), &f.list, n, func(i int) {
		line := ui.Column(c).FillWidth().MinWidth(0).AlignItems(ui.Center)
		if v.now.Sub(f.landedAt) < landsFor {
			kit.RiseIn(c, line, 16, landStep*time.Duration(i), v.still(c))
		}
		line.Children(func() {
			ui.Column(c).FillWidth().MinWidth(0).MaxWidth(kit.BotChatColumn).Children(func() {
				switch i {
				case 0:
					v.earlier(c)
				case n - 1:
					v.ending(c, rows)
				default:
					v.row(c, rows, i-1)
				}
			})
		})
	})
	// Drawn anew, as when a panel opens beside the hive, the list still knows
	// the message it showed, or that it showed the end. The offset of before
	// would take it elsewhere: the messages wrap at another width now.
	ui.Local(feed, feedPlace{}, func() bool {
		f.scroll.Y = 0
		return true
	})
	feed.TrackScroll(&f.scroll).Grow(1).FillWidth().MinHeight(0).Padding(8, v.side(), 14, v.side()).Label(v.tx.RoomConversation())
}

// feedPlace marks the list of a conversation that has its place.
type feedPlace struct{}

// earlier leads from the group to what was said in its chat before it
// became a group (docs/specs/hive.md 7.2).
func (v *view) earlier(c *ui.Context) {
	p, tx, e := v.p, v.tx, v.e
	if !v.fromChat() {
		return
	}
	btn := ui.ButtonBase(c.Key("room-earlier-"+v.args.BlockID)).AlignSelf(ui.Center).Padding(4, 10).Radius(12).Gap(6).AlignItems(ui.Center).
		Margin(4, 0, 6, 0).Label(tx.RoomEarlierInChat())
	if kit.TouchHover(c, btn) {
		btn.Background(p.Hover)
	} else {
		btn.Background(p.Text.Alpha(.04))
	}
	btn.Children(func() {
		ui.Text(c, tx.RoomEarlierInChat()).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine()
		kit.WSChevronDownIcon.View(c, 10, p.Muted)
	})
	btn.OnClick(func() { v.ctrl.host.OpenSession(e.Home) })
}

// deleteDesc says what stays once the hive is deleted: the chat it grew in
// (or the Bot's chat) and its branch, when it has them.
func (v *view) deleteDesc() string {
	chat, branch := v.e.Home == "" || v.fromChat(), v.e.Branch != ""
	switch {
	case chat && branch:
		return v.tx.RoomDeleteDesc()
	case chat:
		return v.tx.RoomDeleteDescChat()
	case branch:
		return v.tx.RoomDeleteDescBranch()
	}
	return v.tx.RoomDeleteDescPlain()
}

// fromChat reports a hive that grew out of one of the person's chats, rather
// than one started fresh, whose first chat Kong made for it.
func (v *view) fromChat() bool {
	home, ok := v.ctrl.host.FindSession(v.e.Home)
	return ok && home.Lineage.Kind != agentproto.LineageKindRoomMember
}

// changeActions are View changes and, with own copies, Merge into my branch.
// Until a task changed a file there is nothing to view or merge.
func (v *view) changeActions(c *ui.Context, where string) {
	tx, e, st := v.tx, v.e, v.st
	if e.Mode == agentproto.RoomModeEach || e.Branch == "" || len(v.changedFiles()) == 0 {
		return
	}
	merges := e.Files == agentproto.RoomFilesOwn && e.BaseBranch != "" && !e.BroughtAll()
	// Kept whole: a row too narrow for them beside its words puts them below.
	ui.Row(c.Key("changes-" + where)).Shrink(0).MaxWidthPercent(100).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
		show := kit.ChatButton(c, "room-diff-"+where+"-"+v.args.BlockID, tx.RoomViewChanges(), false).Disabled(st.busy["diff"])
		kit.BindTouchClick(c, show, func() {
			st.busy["diff"] = true
			v.ctrl.host.Rooms().Diff(e.Key, func(d agentproto.RoomDiff, err error) {
				delete(st.busy, "diff")
				if err != nil {
					v.ctrl.fail(tx, err)
					return
				}
				if len(d.Files) == 0 {
					v.ctrl.host.QueueToast("info", tx.RoomNoChanges(), "")
					return
				}
				v.ctrl.host.ShowDiff(v.args.BlockID, tx.RoomDiffTitleFmt(v.ctrl.title(e)), d)
			})
		})
		if merges {
			merge := kit.ChatButton(c, "room-bring-"+where+"-"+v.args.BlockID, tx.RoomBringFmt(e.BaseBranch), true).Disabled(st.busy["bring"])
			kit.BindTouchClick(c, merge, func() { st.confirmBring = true })
		}
	})
}

// changeNote says what became of merging the changes, when it did not simply
// go in.
func (v *view) changeNote(c *ui.Context) {
	e, tx := v.e, v.tx
	brought := e.BroughtAll()
	switch {
	case v.st.bringConflict != "" && !brought:
		ui.Text(c, v.st.bringConflict).FontSize(kit.FontLabel).LineHeight(1.4).TextColor(v.p.Warning).MinWidth(0)
	case brought && e.Brought.Commit == "":
		ui.Text(c, tx.RoomBringNothing()).FontSize(kit.FontLabel).TextColor(v.tones.Secondary).MinWidth(0)
	}
}

func (v *view) fileChips(c *ui.Context, files []agentproto.RoomFile) {
	if len(files) == 0 {
		return
	}
	p := v.p
	ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
		for i, f := range files {
			ui.Row(c.Key(i)).Height(24).Padding(0, 8, 0, 6).Radius(7).Gap(5).AlignItems(ui.Center).MinWidth(0).
				Background(p.SurfaceSubtle).Border(1, p.Border).Tooltip(f.Path).Children(func() {
				kit.FileDocIcon.View(c, 12, p.Muted).Shrink(0)
				ui.Text(c, kit.FirstNonEmptyString(f.Name, f.Path)).FontSize(kit.FontLabel).TextColor(p.Text).SingleLine().Ellipsis("…").MaxWidth(220)
			})
		}
	})
}

func (v *view) markdown(c *ui.Context, text string, tone ui.Color, size float32, lines int) {
	v.ctrl.host.RenderMarkdown(c, MarkdownOpts{BlockID: v.args.BlockID, Source: keepLines(text, false), Tone: tone, FontSize: size, MaxLines: lines}).FillWidth().MinWidth(0)
}

// ---- Confirmations ----

func (v *view) confirmEnd(c *ui.Context) {
	tx, e, st := v.tx, v.e, v.st
	v.ctrl.confirm(c, v.p, v.tx, confirmSpec{
		key: "room-end-" + v.args.BlockID, open: &st.confirmEnd,
		title: tx.RoomEndTitle(), desc: tx.RoomEndDesc(), ok: tx.RoomEnd(), danger: true,
		busy: st.busy["end"],
		run: func() {
			st.busy["end"] = true
			v.ctrl.host.Rooms().End(e.Key, func(err error) {
				delete(st.busy, "end")
				st.confirmEnd = false
				v.ctrl.fail(tx, err)
				if err != nil {
					return
				}
				v.backToChat()
			})
		},
	})
}

// backToChat hands the chat of a hive that ended back to the lead's own
// transcript (docs/specs/hive.md 3).
func (v *view) backToChat() {
	// The person followed the members' work in the hive, so their chats do not
	// come back as unread once they fold under it.
	for _, m := range v.e.Members {
		if !m.Left && m.SessionID != "" {
			v.ctrl.host.MarkRead(m.SessionID)
		}
	}
	if v.e.Home != "" {
		v.ctrl.host.OpenSession(v.e.Home)
	}
}

// confirmDelete deletes the room, then goes back to the chat that opened
// it, or else to a new chat in the room's project.
func (v *view) confirmDelete(c *ui.Context) {
	tx, e, st := v.tx, v.e, v.st
	back := ""
	for _, m := range e.Members {
		if m.ID != e.Opener {
			continue
		}
		if sess, ok := v.ctrl.host.FindSession(m.SessionID); ok && sess.Lineage.Kind != agentproto.LineageKindRoomMember && sess.ArchivedAt == nil {
			back = sess.ID
		}
	}
	v.ctrl.confirm(c, v.p, v.tx, confirmSpec{
		key: "room-delete-" + v.args.BlockID, open: &st.confirmDelete,
		title: tx.RoomDeleteTitle(), desc: v.deleteDesc(), ok: tx.RoomDelete(), danger: true,
		busy: st.busy["delete"],
		run: func() {
			st.busy["delete"] = true
			v.ctrl.host.Rooms().Delete(e.Key, func(err error) {
				delete(st.busy, "delete")
				st.confirmDelete = false
				if err != nil {
					v.ctrl.fail(tx, err)
					return
				}
				if back != "" {
					v.ctrl.host.OpenSession(back)
					return
				}
				v.ctrl.host.NewChat(e.ProjectID, v.args.BlockID)
			})
		},
	})
}

func (v *view) confirmBring(c *ui.Context) {
	tx, e, st := v.tx, v.e, v.st
	v.ctrl.confirm(c, v.p, v.tx, confirmSpec{
		key: "room-bring-" + v.args.BlockID, open: &st.confirmBring,
		title: tx.RoomBringFmt(e.BaseBranch), desc: tx.RoomBringDescFmt(e.BaseBranch), ok: tx.RoomBringOK(),
		busy: st.busy["bring"],
		run: func() {
			v.bringIn(func(err error) {
				st.confirmBring = false
				v.ctrl.fail(tx, err)
			})
		},
	})
}

// bringIn merges the hive's work into the person's branch. Brought in, the room
// records it and shows it from there; bringConflict says what stood in the way.
func (v *view) bringIn(done func(error)) {
	st, tx := v.st, v.tx
	st.busy["bring"] = true
	v.ctrl.host.Rooms().Bring(v.e.Key, func(res agentchat.RoomBringResult, err error) {
		delete(st.busy, "bring")
		if err == nil {
			st.bringConflict = ""
			if len(res.Conflicts) > 0 {
				st.bringConflict = tx.RoomBringConflictFmt(strings.Join(res.Conflicts, ", "))
			}
		}
		done(err)
	})
}
