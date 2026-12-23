package room

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	// contentMax is the widest the conversation and the cards get (DESIGN.md).
	contentMax = float32(840)
	// detailsWidth is the details panel's width; detailsBeside the least pane
	// width that keeps it beside the room rather than over it.
	detailsWidth  = float32(304)
	detailsBeside = float32(860)
	avatarSize    = float32(28)
	// quietAfter is how long a busy member goes without a sign of work before
	// the room says so (docs/specs/hive.md 7.2).
	quietAfter = 90 * time.Second
	// groupGap is how long one member's messages in a row stay one group.
	groupGap = 5 * time.Minute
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

// Render draws the room pane: its bar, the conversation, what waits on the
// person, the two cards and the composer, and the details beside or over it.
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
		st.composer.put = draft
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
	ui.Row(c.Key("room-pane-" + args.BlockID)).Fill().MinWidth(0).MinHeight(0).Children(func() {
		ui.Column(c.Key("room-main-" + args.BlockID)).Grow(1).MinWidth(0).MinHeight(0).FillHeight().Children(func() {
			// On the phone the header above says the room's state and holds
			// its actions; a Bot's room keeps its bar, for the way back.
			if !args.Phone || args.Back != nil {
				v.bar(c)
			}
			v.feed(c)
			v.dock(c)
		})
		if !st.shown.details {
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
		// that closes it. On the phone the panel covers the whole room.
		w := min(detailsWidth+40, max(args.PaneW-48, 260))
		if args.Phone {
			w = args.PaneW
		} else {
			scrim := ui.ButtonBase(c.Key("room-details-scrim-" + args.BlockID)).Absolute().Top(0).Bottom(0).Left(0).Right(0).ZIndex(7).
				Background(ui.Hex("#000000").Alpha(.18)).TabStop(false).Label(v.tx.RoomDetailsClose())
			scrim.OnClick(func() { st.shown.details = false })
		}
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

// bar is the room's state, its members, its progress, and the room's own
// actions: pause or go on, details, and end.
func (v *view) bar(c *ui.Context) {
	p, tx, e, st := v.p, v.tx, v.e, v.st
	padL := float32(16)
	if v.args.Back != nil {
		padL = 8
	}
	ui.Row(c.Key("room-bar-"+v.args.BlockID)).FillWidth().Height(40).Shrink(0).Padding(0, 12, 0, padL).Gap(10).AlignItems(ui.Center).Children(func() {
		if back := v.args.Back; back != nil {
			v.iconButton(c, "room-back", kit.BackIcon, tx.RoomBackToChat(), false).OnClick(back)
		}
		v.statePill(c)
		ui.Row(c).Shrink(1).MinWidth(0).Gap(0).AlignItems(ui.Center).Children(func() {
			shown := 0
			for _, m := range e.Members {
				if m.Left {
					continue
				}
				if shown == 5 {
					ui.Text(c, "+"+strconv.Itoa(len(v.activeMembers())-5)).FontSize(11).TextColor(p.Muted).Margin(0, 0, 0, 6)
					break
				}
				ui.Box(c).Margin(0, 0, 0, float32(min(shown, 1))*-6).Children(func() {
					v.memberButton(c, "bar-"+m.ID, m, func() { v.avatar(c, m, 24, true) })
				})
				shown++
			}
		})
		if len(e.Tasks) > 0 && v.args.PaneW > 420 {
			ui.Text(c, tx.RoomTasksProgressFmt(strconv.Itoa(e.DoneCount()), strconv.Itoa(len(e.Tasks)))).FontSize(12).TextColor(p.Muted).SingleLine().Shrink(0)
		}
		ui.Box(c).Grow(1)
		if e.Live() {
			if e.State == agentproto.RoomStatePaused {
				v.barButton(c, "room-resume", kit.PlayIcon, tx.RoomGoOn(), false, func(done func()) { v.ctrl.host.Rooms().Resume(e.Key, v.doneErr(done)) })
			} else {
				v.barButton(c, "room-pause", kit.PauseIcon, tx.RoomPause(), false, func(done func()) { v.ctrl.host.Rooms().Pause(e.Key, v.doneErr(done)) })
			}
		}
		v.barButton(c, "room-details", kit.InfoIcon, tx.RoomDetails(), st.shown.details, func(done func()) {
			st.shown.details = !st.shown.details
			done()
		})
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

// moreItems are the group's menu: its chat as it was before, then ending
// or deleting the group.
func (v *view) moreItems() []kit.ActionSheetItem {
	var items []kit.ActionSheetItem
	if home := v.e.Home; home != "" {
		items = append(items, kit.ActionSheetItem{Label: v.tx.RoomOpenFullChat(), Run: func() { v.ctrl.host.OpenSession(home) }},
			kit.ActionSheetItem{Separator: true})
	}
	return append(items, removals(v.tx, v.e, v.st)...)
}

// removals are the menu entries that end or delete a room.
func removals(tx locales.Messages, e *agentchat.RoomEntry, st *paneState) []kit.ActionSheetItem {
	var items []kit.ActionSheetItem
	// A finished hive ends too: that hands its chat back as a plain chat.
	if e.State != agentproto.RoomStateEnded {
		items = append(items, kit.ActionSheetItem{Label: tx.RoomEnd(), Destructive: true, Run: func() { st.confirmEnd = true }})
	}
	if e.Bot == "" {
		items = append(items, kit.ActionSheetItem{Label: tx.RoomDelete(), Destructive: true, Run: func() { st.confirmDelete = true }})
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
		ui.Box(c).Size(7, 7).Radius(4).Background(tone)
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
func (v *view) barButton(c *ui.Context, key string, icon kit.IconRef, label string, on bool, run func(done func())) {
	btn := v.iconButton(c, key, icon, label, on)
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

// avatar is a member's agent logo on its agent's tint; a busy one has a dot.
func (v *view) avatar(c *ui.Context, m agentproto.RoomMember, size float32, ring bool) {
	p := v.p
	dark := v.args.Theme.Dark
	tint := kit.EngineBrandColor(m.Agent, dark, p.Accent, true, false)
	box := ui.Box(c).Size(size, size).Radius(size / 2).Center().Shrink(0).Background(p.Canvas.Mix(tint, .16))
	if ring {
		box.Border(1.5, p.Canvas)
	}
	box.Tooltip(m.Name)
	box.Children(func() {
		icon := kit.EngineBrandIcon(m.Agent)
		icon.View(c, kit.EngineBrandOpticalSize(m.Agent, size*.52), tint)
		if v.memberBusy(m) {
			dot := size * .3
			ui.Box(c).Absolute().Right(-1).Bottom(-1).Size(dot, dot).Radius(dot/2).Background(p.Success).Border(1.5, p.Canvas)
		}
	})
}

// ---- The conversation ----

// rows is the conversation, worked out again only when the room changes.
func (v *view) rows() []feedRow {
	rev := v.ctrl.host.Rooms().Rev()
	if v.st.feed.rev != rev || v.st.feed.tx != v.tx || v.st.feed.rows == nil {
		v.st.feed.rows, v.st.feed.rev, v.st.feed.tx = foldRounds(buildChatFeed(v.e, v.tx, v.fromChat())), rev, v.tx
	}
	return v.st.feed.rows
}

// feed draws the conversation and keeps it at its end while the person
// reads the end.
func (v *view) feed(c *ui.Context) {
	st, e := v.st, v.e
	rows := v.rows()
	if sc := &st.feed.scroll; !sc.Scrolling() {
		switch {
		case sc.Y < st.feed.lastY && sc.Y < sc.MaxY:
			// Only the person scrolls back from the end (a smaller feed stops at
			// MaxY). The smallest notch lets go, or the end pulls it back.
			st.feed.following, st.feed.pinned = false, false
		case st.feed.following:
			// The glide to the end ended, or the person's scrolling took over.
			st.feed.following, st.feed.pinned = false, !sc.Active()
		case sc.MaxY == st.feed.lastMaxY && sc.Y != st.feed.lastY:
			// Their own scrolling near the end takes the feed back to it.
			st.feed.pinned = sc.Y >= sc.MaxY-48
		}
		// A feed that follows its end stays there however the conversation
		// or the room for it changes size.
		if st.feed.pinned && sc.Y < sc.MaxY {
			sc.Y = math.MaxFloat32
		}
	}
	st.feed.lastMaxY, st.feed.lastY = st.feed.scroll.MaxY, st.feed.scroll.Y
	// New records take the reader to them once any scroll of theirs ends.
	if e.ReadSeq != st.feed.lastSeq && !st.feed.scroll.Scrolling() {
		if st.feed.pinned {
			if st.feed.lastSeq == 0 || v.still(c) {
				st.feed.scroll.Y = math.MaxFloat32
			} else {
				st.feed.scroll.ScrollTo(0, math.MaxFloat32, kit.MotionDisclosureAnimForMode(kit.MotionContextMode(c)))
				st.feed.following = true
			}
		}
		st.feed.lastSeq = e.ReadSeq
	}
	if st.feed.pinned || st.feed.following || st.feed.seen == 0 {
		st.feed.seen = e.ReadSeq
	}
	if st.feed.following {
		// The glide aims at the end as the last frame laid it out, and its
		// last step asks for no frame after it: ask for one, so the feed
		// still reaches an end that grew on the way.
		c.Invalidate()
	}
	wrap := ui.Column(c.Key("room-feed-wrap-" + v.args.BlockID)).Grow(1).FillWidth().MinHeight(0)
	wrap.Children(func() {
		v.conversation(c, rows)
		// A sliver of conversation has no place for the button.
		if wrap.Bounds().H >= jumpNeeds {
			v.jumpPill(c)
		}
	})
}

// conversation is the scrolling part of the feed.
func (v *view) conversation(c *ui.Context, rows []feedRow) {
	p, st := v.p, v.st
	ui.Scroll(c.Key("room-feed-" + v.args.BlockID)).TrackScroll(&st.feed.scroll).Grow(1).FillWidth().MinHeight(0).Label(v.tx.RoomConversation()).Children(func() {
		ui.Column(c).FillWidth().AlignItems(ui.Center).Padding(14, 20, 16, 20).Children(func() {
			ui.Column(c.Key("room-feed-col")).FillWidth().MaxWidth(contentMax).Children(func() {
				if len(rows) == 0 {
					ui.Row(c).FillWidth().Justify(ui.Center).Padding(32, 0).Children(func() {
						ui.Text(c, v.tx.RoomLoading()).FontSize(12.5).TextColor(p.Muted)
					})
					return
				}
				v.earlier(c)
				for i := range rows {
					v.row(c, rows, i)
				}
			})
		})
	})
}

// earlier leads from the group to what was said in its chat before it
// became a group (docs/specs/hive.md 7.2).
func (v *view) earlier(c *ui.Context) {
	p, tx, e := v.p, v.tx, v.e
	if !v.fromChat() {
		return
	}
	btn := ui.ButtonBase(c.Key("room-earlier-"+v.args.BlockID)).AlignSelf(ui.Center).Padding(4, 10).Radius(12).Gap(6).AlignItems(ui.Center).
		Margin(0, 0, 18, 0).Label(tx.RoomEarlierInChat())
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

// fromChat reports a hive that grew out of one of the person's chats, rather
// than one started fresh, whose first chat Kong made for it.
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

func (v *view) fromChat() bool {
	home, ok := v.ctrl.host.FindSession(v.e.Home)
	return ok && home.Lineage.Kind != agentproto.LineageKindRoomMember
}

// changeActions are View changes and, with own copies, Bring into my branch.
// Until a task changed a file there is nothing to view or bring in.
func (v *view) changeActions(c *ui.Context, where string) {
	p, tx, e, st := v.p, v.tx, v.e, v.st
	if e.Mode == agentproto.RoomModeEach || e.Branch == "" || len(v.changedFiles()) == 0 {
		return
	}
	ui.Row(c.Key("changes-" + where)).FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
		view := kit.SettingsButton(c, "room-diff-"+where+"-"+v.args.BlockID, p, tx.RoomViewChanges()).Disabled(st.busy["diff"])
		view.OnClick(func() {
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
		// Brought in, and nothing came since: the room keeps that, so the
		// button stays away after a restart too.
		brought := e.Brought != nil && e.LastSeq <= e.BroughtSeq
		if e.Files == agentproto.RoomFilesOwn && e.BaseBranch != "" && !brought {
			bring := kit.SettingsPrimaryButton(c, "room-bring-"+where+"-"+v.args.BlockID, p, tx.RoomBringFmt(e.BaseBranch)).Disabled(st.busy["bring"])
			bring.OnClick(func() { st.confirmBring = true })
		}
		switch {
		case st.bringConflict != "" && !brought:
			ui.Text(c, st.bringConflict).FontSize(12).TextColor(p.Warning).Shrink(1).MinWidth(0)
		case brought && e.Brought.Commit == "":
			ui.Text(c, tx.RoomBringNothing()).FontSize(12).TextColor(v.tones.Secondary).Shrink(1).MinWidth(0)
		case brought:
			ui.Text(c, tx.RoomBroughtFmt(shortCommit(e.Brought.Commit), len(e.Brought.Files))).FontSize(12).TextColor(v.tones.Secondary).Shrink(1).MinWidth(0)
		}
	})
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
	v.ctrl.host.RenderMarkdown(c, MarkdownOpts{BlockID: v.args.BlockID, Source: text, Tone: tone, FontSize: size, MaxLines: lines}).FillWidth().MinWidth(0)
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
				// The person followed the members' work in the hive, so their
				// chats do not come back as unread once they fold under it.
				for _, mem := range e.Members {
					if !mem.Left && mem.SessionID != "" {
						v.ctrl.host.MarkRead(mem.SessionID)
					}
				}
				// An ended group hands its chat back to the lead's own
				// transcript (docs/specs/hive.md 3).
				if e.Home != "" {
					v.ctrl.host.OpenSession(e.Home)
				}
			})
		},
	})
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
			st.busy["bring"] = true
			v.ctrl.host.Rooms().Bring(e.Key, func(res agentchat.RoomBringResult, err error) {
				delete(st.busy, "bring")
				st.confirmBring = false
				if err != nil {
					v.ctrl.fail(tx, err)
					return
				}
				// Brought in, the room records it and shows it from there.
				st.bringConflict = ""
				if len(res.Conflicts) > 0 {
					st.bringConflict = tx.RoomBringConflictFmt(strings.Join(res.Conflicts, ", "))
				}
			})
		},
	})
}
