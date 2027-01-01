package room

import (
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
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

// view is one room as a pane, a card or a line shows it. Its look stays; what
// goes on in the room is read as it is.
type view struct {
	ctrl  *Controller
	args  Args
	p     kit.Palette
	tx    locales.Messages
	tones kit.AgentTones
	e     func() *agentchat.RoomEntry
	st    *paneState
	now   func() time.Time
	names names
}

// Render draws the room pane as a group chat (docs/specs/hive.md 7.2): its
// bar, the conversation, the composer, and the details beside or over it.
func (ctrl *Controller) Render(args Args) {
	known := live.Of(func() bool { _, ok := ctrl.host.Rooms().Room(args.RoomKey); return ok })
	live.Show(known, func() { ctrl.renderPane(args) }, func() { ctrl.renderMissing(args) })
}

func (ctrl *Controller) renderPane(args Args) {
	st := ctrl.pane(args.BlockID, args.RoomKey)
	st.shows++
	ui.OnCleanup(func() { st.shows-- })
	e := live.Of(func() *agentchat.RoomEntry {
		if e, ok := ctrl.host.Rooms().Room(args.RoomKey); ok {
			st.e = e
		}
		return st.e
	})
	v := &view{ctrl: ctrl, args: args, p: args.Palette, tx: args.Tx, tones: ctrl.host.AgentTones(args.Theme, args.Palette),
		e: e, st: st, now: ctrl.now, names: names{e: e, tx: args.Tx}}
	live.Sync(v.follow)

	details := live.Of(func() bool { return st.shown.details })
	closeDetails := func() { st.shown.details = false }
	// Each hive has a view of its own: going from one to another in the same
	// pane hands nothing over, neither a place in the conversation nor motion.
	pane := ui.Row().Key("room-pane-"+args.BlockID+"-"+args.RoomKey).Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0))
	if args.Phone && args.Back != nil {
		// A Bot's room goes back to the Bot's chat, not to the list behind it.
		kit.BackSwipe{Only: func(_, _ float32) bool { return !st.shown.details }, Back: func() {
			kit.PlayTouchHapticLight()
			args.Back()
		}}.Follow(pane)
	}
	pane.Children(func() {
		ui.Column().Key("room-main-"+args.BlockID).Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Height(s.Fill)).Children(func() {
			// On the phone the header above says the room's state and holds
			// its actions; a Bot's room keeps its bar, for the way back.
			if !args.Phone || args.Back != nil {
				v.bar()
				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(v.p.Border))
			}
			v.feed()
			v.foot()
		})
		live.Show(details, func() {
			if args.Phone {
				v.phoneDetails()
				return
			}
			live.Show(v.beside, func() {
				ui.Box().Key("room-details-"+args.BlockID).Style(s.Width(detailsWidth), s.NoShrink(true), s.Height(s.Fill)).Children(func() {
					ui.Box().Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Width(1), s.Background(v.p.Border))
					v.details()
				})
			}, func() {
				// Over the room: the panel from the right, and beside it a scrim
				// that closes it.
				w := live.Of(func() float32 { return min(detailsWidth+40, max(args.PaneW()-48, 260)) })
				ui.ButtonBase().Key("room-details-scrim-"+args.BlockID).Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Right(0), s.ZIndex(7), s.Background(s.Hex("#000000").Alpha(.18))).
					TabStop(false).Label(v.tx.RoomDetailsClose()).OnClick(closeDetails)
				ui.Box().Key("room-details-over-"+args.BlockID).Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Right(0), s.Width(w), s.ZIndex(8), s.Background(v.p.Canvas), s.Shadow(s.BoxShadow{X: -6, Y: 0, Blur: 24, Spread: 0, Color: s.RGBA(10, 12, 24, .16)})).Children(func() {
					ui.Shortcut(0, ui.KeyEscape, closeDetails)
					v.details()
				})
			})
		})
		v.selectionBar(pane)
	})
	v.confirmEnd()
	v.confirmDelete()
	v.confirmBring()
	v.confirmRemove()
}

// follow keeps the pane with the room, with what was asked of it from
// elsewhere, and with the time.
func (v *view) follow() {
	ctrl, st, key, e := v.ctrl, v.st, v.args.RoomKey, v.e()
	ctrl.host.Rooms().Watch(key)
	if draft, ok := ctrl.drafts[key]; ok {
		delete(ctrl.drafts, key)
		st.composer.write(draft)
	}
	if ctrl.askDelete[key] {
		delete(ctrl.askDelete, key)
		st.confirmDelete = true
	}
	if ctrl.askEnd[key] {
		delete(ctrl.askEnd, key)
		st.confirmEnd = true
	}
	if !st.shown.details {
		// They open at their top.
		st.detailsScroll.ScrollTo(0, 0)
	}

	f := &st.feed
	if e.Starting && f.landedAt.IsZero() {
		f.landedAt = v.now()
		// The person goes on writing where the message box went.
		st.composer.focus = !kit.UsesTouchControls()
	}
	if e.ReadSeq != f.lastSeq {
		// What was there when the pane opened stands; what comes later
		// appears softly.
		if f.lastSeq > 0 && v.now().Sub(f.freshAt) > freshFor {
			f.freshSeq, f.came = f.lastSeq, nil
		}
		f.freshAt, f.lastSeq = v.now(), e.ReadSeq
	}
	v.sentLands()
	if f.reveal != 0 {
		if left := revealFor - v.now().Sub(f.revealAt); left > 0 {
			live.Again(left)
		} else {
			f.reveal = 0
		}
	}
	if d := v.turns(); d > 0 {
		live.Again(d)
	}
}

// beside reports that the details stand beside the conversation, not over it.
func (v *view) beside() bool { return !v.args.Phone && v.args.PaneW() >= detailsBeside }

// renderMissing says why a room does not show: its computer is not
// connected, or the room is gone.
func (ctrl *Controller) renderMissing(args Args) {
	p, tx := args.Palette, args.Tx
	ui.Column().Key("room-missing-"+args.BlockID).Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.Padding(24)).Children(func() {
		kit.AgentCollabIcon.View(22, p.Tertiary)
		ui.Text(tx.RoomMissingTitle()).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
		ui.Text(tx.RoomMissingDesc()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted), s.TextAlign(s.Center), s.MaxWidth(360))
	})
}

// still reports whether motion is off.
func (v *view) still() bool { return kit.MotionDisabled(v.ctrl.host.Motion()) }

// ---- The bar ----

// bar is the hive as a group chat's head: its picture and how it goes, which
// open the details, the tasks as a small ring, and pause or go on. The pane's
// header above it already says the chat's title.
func (v *view) bar() {
	p, tx, e, st := v.p, v.tx, v.e, v.st
	// The picture stands in line with the title above it and the characters
	// below, and the menu with the last of the buttons above.
	padL := v.side() - 5
	if v.args.Back != nil {
		padL = 6
	}
	ui.Row().Key("room-bar-"+v.args.BlockID).Style(s.Width(s.Fill), s.Height(barHeight), s.NoShrink(true), s.Padding(0, 5, 0, padL), s.Gap(2), s.Align(s.Center)).Children(func() {
		if v.args.Back != nil {
			v.iconButton("room-back", kit.BackIcon, tx.RoomBackToChat()).OnClick(v.args.Back)
		}
		open := live.Of(func() bool { return st.shown.details })
		head := ui.ButtonBase().Key("room-details-"+v.args.BlockID).Style(s.MinWidth(0), s.Shrink(1), s.Height(38), s.Padding(0, 10, 0, 5), s.Radius(11), s.Gap(9), s.Align(s.Center), s.Justify(s.Start),
			s.When(open, s.Background(p.Hover)), kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).Label(tx.RoomDetails()).Expanded(open)
		kit.ApplyHoverColorTransition(head)
		head.Children(func() {
			v.picture()
			text, waiting := live.Two(func() (string, bool) { return v.status(false) })
			ui.Column().Style(s.MinWidth(0), s.Shrink(1)).Children(func() {
				if v.args.Back != nil {
					ui.Text(live.Of(func() string { return kit.FirstNonEmptyString(v.ctrl.title(e()), tx.RoomOpenTitle()) })).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
				}
				ui.Text(text).Style(s.FontSize(kit.FontBody), s.TextColor(v.tones.Secondary), s.When(waiting, s.TextColor(kit.WaitingColor(kit.IsDark()))), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
			})
		})
		head.OnClick(func() { st.shown.details, st.shown.member = !st.shown.details, "" })
		ui.Box().Style(s.Grow(1))
		live.Show(func() bool { return !e().Starting }, func() {
			v.tasksRing()
			live.Show(func() bool { return e().Live() }, func() {
				live.Show(func() bool { return e().State == agentproto.RoomStatePaused }, func() {
					v.barButton("room-resume", kit.PlayIcon, tx.RoomGoOn(), v.ctrl.host.Rooms().Resume)
				}, func() {
					v.barButton("room-pause", kit.PauseIcon, tx.RoomPause(), v.ctrl.host.Rooms().Pause)
				})
			})
			// A Bot's room is the Bot's work: it ends with the Bot's say, and
			// stays to back the Bot's card.
			live.Show(func() bool { return e().Bot == "" || e().Live() }, func() {
				more := v.iconButton("room-more", kit.RDMoreIcon, tx.RoomMore())
				v.ctrl.host.AttachMenu(p, more, "room-more-menu-"+v.args.BlockID, live.Read(func() string { return v.ctrl.title(e()) }), v.moreItems)
			})
		})
	})
}

// picture is the hive's picture. The characters of one that just started come
// into it from the message box it started in.
func (v *view) picture() {
	var flights []*ui.Transition
	if e := v.e(); e.Starting && !v.still() {
		for _, m := range v.activeMembers() {
			flights = append(flights, kit.HiveFaceFlight(e.ID, m.Name))
		}
	}
	live.From(func() []agentproto.BotAvatar { return Looks(v.e()) }, func(looks []agentproto.BotAvatar) {
		kit.RenderHivePicture(looks, 28, flights...)
	})
}

// moreItems are the group's menu: its chat as it was before, then ending
// or deleting the group.
func (v *view) moreItems() []kit.ActionSheetItem {
	var items []kit.ActionSheetItem
	if home := v.e().Home; home != "" {
		chat := kit.AgentSideChatIcon
		items = append(items, kit.ActionSheetItem{Label: v.tx.RoomOpenFullChat(), Icon: &chat, Run: func() { v.ctrl.host.OpenSession(home) }},
			kit.ActionSheetItem{Separator: true})
	}
	return append(items, removals(v.tx, v.e(), v.st)...)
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
func (v *view) statePill() {
	live.From(func() string { return v.e().State }, func(state string) {
		// Blue while the room works, as the sidebar shows running chats; green
		// once it is done.
		p, tone := v.p, v.p.Info
		switch state {
		case agentproto.RoomStatePaused:
			tone = p.Warning
		case agentproto.RoomStateFinished:
			tone = p.Success
		case agentproto.RoomStateEnded:
			tone = p.Tertiary
		}
		ui.Row().Key("room-state-"+v.args.BlockID).Style(s.Height(22), s.Padding(0, 9, 0, 7), s.Radius(11), s.Gap(6), s.Align(s.Center), s.NoShrink(true), s.Background(tone.Alpha(.12))).Children(func() {
			kit.RenderStatusDot(7, tone)
			ui.Text(stateLabel(v.tx, state)).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(tone), s.SingleLine(true))
		})
	})
}

func (v *view) iconButton(key string, icon kit.IconRef, label string) ui.Element {
	p := v.p
	side := kit.WorkspaceControlSize(28)
	btn := ui.ButtonBase().Key(key+"-"+v.args.BlockID).Style(s.Width(side), s.Height(side), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.TextColor(p.Muted),
		kit.Hovered(s.Background(p.Hover), s.TextColor(p.Text)), s.Pressed(s.Background(p.Pressed), s.TextColor(p.Text))).Label(label).Tooltip(label)
	kit.ApplyHoverColorTransition(btn)
	kit.ApplyTouchPressScale(btn, .92, v.still())
	btn.Children(func() { icon.View(15, s.Color{}) })
	return btn
}

// barButton runs something with the room, once at a time.
func (v *view) barButton(key string, icon kit.IconRef, label string, run func(room string, done func(error))) {
	btn := v.iconButton(key, icon, label)
	btn.Disabled(live.Of(func() bool { return v.st.busy[key] }))
	btn.OnClick(func() { v.once(key, run) })
}

// once runs something with the room, once at a time, and says what went wrong.
func (v *view) once(key string, run func(room string, done func(error))) {
	if v.st.busy[key] {
		return
	}
	v.st.busy[key] = true
	run(v.e().Key, func(err error) {
		delete(v.st.busy, key)
		v.ctrl.fail(v.tx, err)
	})
}

func (v *view) activeMembers() []agentproto.RoomMember {
	return slices.DeleteFunc(slices.Clone(v.e().Members), func(m agentproto.RoomMember) bool { return m.Left })
}

// ---- The conversation ----

// line is a line of the conversation's list: a row of it, or what stands
// before the first and after the last.
type line struct {
	key int64
	row feedRow
	// after says that the same speaker goes on from the row above. That it goes
	// on in the one below is asked with saysMore: a message stays as it is, with
	// the words selected in it, when its speaker says more.
	after bool
	// timed says that the time shows above it, after a pause, and top is the
	// room above it.
	timed bool
	top   float32
}

// The lines that are no row, in place of the record a row shows.
const (
	earlierLine = int64(-1)
	nowLine     = int64(-2)
)

// rows is the conversation, worked out again only when the room changes.
func (v *view) rows() []feedRow {
	f := &v.st.feed
	from := feedFrom{rev: v.ctrl.host.Rooms().Rev(), tx: v.tx, fromChat: v.fromChat()}
	if f.rows == nil || f.from != from {
		f.rows, f.from = buildChatFeed(v.e(), from.tx, from.fromChat), from
		f.lines = linesOf(v.shown(f.rows))
		f.more = speakersGoOn(f.lines)
	}
	return f.rows
}

// lines are those of the list, none while the room's records are not here.
func (v *view) lines() []line {
	v.rows()
	return v.st.feed.lines
}

// saysMore tells while the speaker of a row goes on in the one below it.
func (v *view) saysMore(seq int64) func() bool {
	return live.Of(func() bool {
		v.rows()
		return v.st.feed.more[seq]
	})
}

// speakersGoOn names the rows whose speaker goes on in the one below.
func speakersGoOn(lines []line) map[int64]bool {
	on := map[int64]bool{}
	for i := 1; i < len(lines); i++ {
		if lines[i].after {
			on[lines[i-1].key] = true
		}
	}
	return on
}

// linesOf puts rows in a list, with what stands around them.
func linesOf(rows []feedRow) []line {
	if len(rows) == 0 {
		return nil
	}
	out := make([]line, 0, len(rows)+2)
	out = append(out, line{key: earlierLine})
	for i, r := range rows {
		l := line{key: r.seq, row: r}
		switch {
		case i == 0 || kit.ChatTimeShows(rows[i-1].atMs, r.atMs):
			l.timed = true
		case follows(rows[i-1], r):
			l.top = kit.BotBubbleGap
		case !r.bubble() && !rows[i-1].bubble():
			l.top = 3
		default:
			l.top = 12
		}
		l.after = i > 0 && follows(rows[i-1], r)
		out = append(out, l)
	}
	return append(out, line{key: nowLine})
}

// feed draws the conversation, and over its end the way back there.
func (v *view) feed() {
	wrap := ui.Column().Key("room-feed-wrap-"+v.args.BlockID).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
	if !v.touch() {
		// On a touch screen a long press on a message offers to copy it.
		v.selectable(wrap)
	}
	wrap.Children(func() {
		live.Show(func() bool { return len(v.lines()) > 0 }, func() { v.conversation(wrap) }, func() {
			ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.Justify(s.Center), s.Padding(40, v.side())).Children(func() {
				ui.Text(v.tx.RoomLoading()).Style(s.FontSize(kit.FontBody), s.TextColor(v.p.Muted))
			})
		})
	})
}

// selectable lets the person select and copy the text in el, which holds no
// other selectable part.
func (v *view) selectable(el ui.Element) ui.Element {
	el.Selectable()
	v.ctrl.host.AttachSelection(v.args, el)
	return el
}

// selectionBar draws what the person can do with the text they selected in
// the pane.
func (v *view) selectionBar(pane ui.Element) {
	live.From(func() bool { return v.e().State == agentproto.RoomStateEnded }, func(ended bool) {
		quote := v.quote
		if ended {
			quote = nil
		}
		v.ctrl.host.RenderSelectionBar(v.args, pane, quote)
	})
}

// quote puts a quote at the end of the message being written. The names in it
// call nobody.
func (v *view) quote(text string) {
	before := strings.TrimRight(v.st.composer.draft, " \n")
	if before != "" {
		before += "\n\n"
	}
	v.st.composer.write(before + callsNobody(v.tx, text, v.e().Members) + "\n")
}

// appears reports a line that came in just now, after the pane opened, the
// first time it is drawn.
func (v *view) appears(seq int64) bool {
	f := &v.st.feed
	if f.came[seq] {
		return false
	}
	lands := v.now().Sub(f.landedAt) < landsFor
	if !lands && (f.freshSeq == 0 || seq <= f.freshSeq || v.now().Sub(f.freshAt) > freshFor) {
		return false
	}
	if f.came == nil {
		f.came = map[int64]bool{}
	}
	f.came[seq] = true
	return true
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
func (v *view) conversation(wrap ui.Element) {
	f := &v.st.feed
	f.list = live.List(v.lines, func(l line) int64 { return l.key }, func(l line, at ui.ListRow) { v.line(l, at.Index()) }).FollowEnd()
	if !v.still() {
		f.list.FollowAnimation(kit.MotionDisclosureAnimForMode(kit.MotionContextMode()))
	}
	f.list.Label(v.tx.RoomConversation()).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Padding(8, v.side(), 14, v.side()))
	f.list.Key("room-feed-" + v.args.BlockID).TrackScroll(&f.scroll)

	live.Sync(func() {
		if v.ctrl.host.Selecting(v.args.BlockID) {
			// What comes in does not pull the text away the person selected.
			f.list.HoldPlace()
		}
		if find := v.ctrl.jumps[v.args.RoomKey]; find != nil {
			delete(v.ctrl.jumps, v.args.RoomKey)
			v.show(find(v.e()))
		}
	})
	last := live.Of(func() int64 { return v.e().ReadSeq })
	ui.Watch(func() int64 {
		if seq := f.seen.Get(); seq > 0 && !f.list.AtEnd() {
			return seq
		}
		return last()
	}, func(seq, _ int64) { f.seen.Set(seq) })
	v.jumpPill(wrap)
}

// line draws a line of the conversation, the i'th of them.
func (v *view) line(l line, i int) {
	appears, lands := v.appears(l.key), v.now().Sub(v.st.feed.landedAt) < landsFor
	whole := ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center))
	if appears && lands {
		kit.RiseIn(whole, 16, landStep*time.Duration(i), v.still())
	}
	whole.Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.MaxWidth(kit.BotChatColumn)).Children(func() {
			switch l.key {
			case earlierLine:
				v.earlier()
			case nowLine:
				v.ending()
			default:
				v.row(l, appears && !lands)
			}
		})
	})
}

// earlier leads from the group to what was said in its chat before it
// became a group (docs/specs/hive.md 7.2).
func (v *view) earlier() {
	p, tx := v.p, v.tx
	live.Show(v.fromChat, func() {
		ui.ButtonBase().Key("room-earlier-"+v.args.BlockID).Style(s.AlignSelf(s.Center), s.Padding(4, 10), s.Radius(12), s.Gap(6), s.Align(s.Center), s.Margin(4, 0, 6, 0), s.Background(p.Text.Alpha(.04)), kit.Hovered(s.Background(p.Hover))).Label(tx.RoomEarlierInChat()).Children(func() {
			ui.Text(tx.RoomEarlierInChat()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true))
			kit.WSChevronDownIcon.View(10, p.Muted)
		}).OnClick(func() { v.ctrl.host.OpenSession(v.e().Home) })
	})
}

// deleteDesc says what stays once the hive is deleted: the chat it grew in
// (or the Bot's chat) and its branch, when it has them.
func (v *view) deleteDesc() string {
	chat, branch := v.e().Home == "" || v.fromChat(), v.e().Branch != ""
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
	home, ok := v.ctrl.host.FindSession(v.e().Home)
	return ok && home.Lineage.Kind != agentproto.LineageKindRoomMember
}

// changeActions are View changes and, with own copies, Merge into my branch.
// Until a task changed a file there is nothing to view or merge.
func (v *view) changeActions(where string) {
	tx, e, st := v.tx, v.e, v.st
	live.Show(func() bool {
		return e().Mode != agentproto.RoomModeEach && e().Branch != "" && len(v.changedFiles()) != 0
	}, func() {
		// Kept whole: a row too narrow for them beside its words puts them below.
		ui.Row().Key("changes-"+where).Style(s.NoShrink(true), s.MaxWidth(s.Percent(100)), s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
			show := kit.ChatButton("room-diff-"+where+"-"+v.args.BlockID, tx.RoomViewChanges(), false).Disabled(live.Of(func() bool { return st.busy["diff"] }))
			kit.BindTouchClick(show, func() {
				title := tx.RoomDiffTitleFmt(v.ctrl.title(e()))
				st.busy["diff"] = true
				v.ctrl.host.Rooms().Diff(e().Key, func(d agentproto.RoomDiff, err error) {
					delete(st.busy, "diff")
					if err != nil {
						v.ctrl.fail(tx, err)
						return
					}
					if len(d.Files) == 0 {
						v.ctrl.host.QueueToast("info", tx.RoomNoChanges(), "")
						return
					}
					v.ctrl.host.ShowDiff(v.args.BlockID, title, d)
				})
			})
			// The branch there is to merge into, while there is something to merge.
			live.From(func() string {
				if e().Files != agentproto.RoomFilesOwn || e().BroughtAll() {
					return ""
				}
				return e().BaseBranch
			}, func(branch string) {
				if branch == "" {
					return
				}
				merge := kit.ChatButton("room-bring-"+where+"-"+v.args.BlockID, tx.RoomBringFmt(branch), true).Disabled(live.Of(func() bool { return st.busy["bring"] }))
				kit.BindTouchClick(merge, func() { st.confirmBring = true })
			})
		})
	})
}

// changeNote says what became of merging the changes, when it did not simply
// go in.
func (v *view) changeNote() {
	live.From(func() string {
		if v.e().BroughtAll() {
			return ""
		}
		return v.st.bringConflict
	}, func(conflict string) {
		if conflict != "" {
			ui.Text(conflict).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.4), s.TextColor(v.p.Warning), s.MinWidth(0))
		}
	})
	live.Show(func() bool { return v.e().BroughtAll() && v.e().Brought.Commit == "" }, func() {
		ui.Text(v.tx.RoomBringNothing()).Style(s.FontSize(kit.FontLabel), s.TextColor(v.tones.Secondary), s.MinWidth(0))
	})
}

func (v *view) fileChips(files []agentproto.RoomFile) {
	if len(files) == 0 {
		return
	}
	p := v.p
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
		for i, f := range files {
			ui.Row().Key(i).Style(s.Height(24), s.Padding(0, 8, 0, 6), s.Radius(7), s.Gap(5), s.Align(s.Center), s.MinWidth(0), s.Background(p.SurfaceSubtle), s.BorderWidth(1), s.BorderColor(p.Border)).Tooltip(f.Path).Children(func() {
				kit.FileDocIcon.View(12, p.Muted).Style(s.NoShrink(true))
				ui.Text(kit.FirstNonEmptyString(f.Name, f.Path)).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(220))
			})
		}
	})
}

func (v *view) markdown(text func() string, tone s.Color, size float32, lines int) {
	v.ctrl.host.RenderMarkdown(MarkdownOpts{
		BlockID: v.args.BlockID, Source: func() string { return keepLines(text(), false) }, Tone: tone, FontSize: size, MaxLines: lines,
	}).Style(s.Width(s.Fill), s.MinWidth(0))
}

// ---- Confirmations ----

func (v *view) confirmEnd() {
	tx, st := v.tx, v.st
	v.ctrl.confirm(v.p, tx, "room-end-"+v.args.BlockID, &st.confirmEnd, func() confirmSpec {
		return confirmSpec{
			title: tx.RoomEndTitle(), desc: tx.RoomEndDesc(), ok: tx.RoomEnd(), danger: true, busy: st.busy["end"],
			run: func() {
				st.busy["end"] = true
				v.ctrl.host.Rooms().End(v.e().Key, func(err error) {
					delete(st.busy, "end")
					st.confirmEnd = false
					v.ctrl.fail(tx, err)
					if err == nil {
						v.backToChat()
					}
				})
			},
		}
	})
}

// backToChat hands the chat of a hive that ended back to the lead's own
// transcript (docs/specs/hive.md 3).
func (v *view) backToChat() {
	// The person followed the members' work in the hive, so their chats do not
	// come back as unread once they fold under it.
	for _, m := range v.e().Members {
		if !m.Left && m.SessionID != "" {
			v.ctrl.host.MarkRead(m.SessionID)
		}
	}
	if v.e().Home != "" {
		v.ctrl.host.OpenSession(v.e().Home)
	}
}

// openedFrom is the chat that opened the room, "" when it is not there to go
// back to.
func (v *view) openedFrom() string {
	m, _ := v.e().Member(v.e().Opener)
	if sess, ok := v.ctrl.host.FindSession(m.SessionID); ok && sess.Lineage.Kind != agentproto.LineageKindRoomMember && sess.ArchivedAt == nil {
		return sess.ID
	}
	return ""
}

// confirmDelete deletes the room, then goes back to the chat that opened
// it, or else to a new chat in the room's project.
func (v *view) confirmDelete() {
	tx, st := v.tx, v.st
	v.ctrl.confirm(v.p, tx, "room-delete-"+v.args.BlockID, &st.confirmDelete, func() confirmSpec {
		return confirmSpec{
			title: tx.RoomDeleteTitle(), desc: v.deleteDesc(), ok: tx.RoomDelete(), danger: true, busy: st.busy["delete"],
			run: func() {
				back, project := v.openedFrom(), v.e().ProjectID
				st.busy["delete"] = true
				v.ctrl.host.Rooms().Delete(v.e().Key, func(err error) {
					delete(st.busy, "delete")
					st.confirmDelete = false
					switch {
					case err != nil:
						v.ctrl.fail(tx, err)
					case back != "":
						v.ctrl.host.OpenSession(back)
					default:
						v.ctrl.host.NewChat(project, v.args.BlockID)
					}
				})
			},
		}
	})
}

func (v *view) confirmBring() {
	tx, st := v.tx, v.st
	v.ctrl.confirm(v.p, tx, "room-bring-"+v.args.BlockID, &st.confirmBring, func() confirmSpec {
		return confirmSpec{
			title: tx.RoomBringFmt(v.e().BaseBranch), desc: tx.RoomBringDescFmt(v.e().BaseBranch), ok: tx.RoomBringOK(), busy: st.busy["bring"],
			run: func() {
				v.bringIn(func(err error) {
					st.confirmBring = false
					v.ctrl.fail(tx, err)
				})
			},
		}
	})
}

// bringIn merges the hive's work into the person's branch. Brought in, the room
// records it and shows it from there; bringConflict says what stood in the way.
func (v *view) bringIn(done func(error)) {
	st, tx := v.st, v.tx
	st.busy["bring"] = true
	v.ctrl.host.Rooms().Bring(v.e().Key, func(res agentchat.RoomBringResult, err error) {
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
