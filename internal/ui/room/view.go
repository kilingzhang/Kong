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
	if ctrl.askDelete[args.RoomKey] {
		delete(ctrl.askDelete, args.RoomKey)
		st.confirmDelete = true
	}
	v := &view{ctrl: ctrl, args: args, p: args.Palette, tx: args.Tx, e: e, st: st, now: ctrl.now(),
		tones: ctrl.host.AgentTones(args.Theme, args.Palette), names: names{e: e, tx: args.Tx}}
	beside := !args.Phone && args.PaneW >= detailsBeside
	ui.Row(c.Key("room-pane-" + args.BlockID)).Fill().MinWidth(0).MinHeight(0).Children(func() {
		ui.Column(c.Key("room-main-" + args.BlockID)).Grow(1).MinWidth(0).MinHeight(0).FillHeight().Children(func() {
			v.bar(c)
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
		ui.Text(c, tx.RoomMissingTitle()).FontSize(14).FontWeight(600).TextColor(p.Text)
		ui.Text(c, tx.RoomMissingDesc()).FontSize(12.5).TextColor(p.Muted).TextAlign(ui.Center).MaxWidth(360)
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
					v.avatar(c, m, 24, true)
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
			v.ctrl.host.AttachMenu(c, p, more, "room-more-menu-"+v.args.BlockID, e.Title, func() []kit.ActionSheetItem {
				var items []kit.ActionSheetItem
				if e.Live() {
					items = append(items, kit.ActionSheetItem{Label: tx.RoomEnd(), Destructive: true, Run: func() { st.confirmEnd = true }})
				}
				if e.Bot == "" {
					items = append(items, kit.ActionSheetItem{Label: tx.RoomDelete(), Destructive: true, Run: func() { st.confirmDelete = true }})
				}
				return items
			})
		}
	})
}

// statePill says how the room is: working, paused, reviewing, finished, ended.
func (v *view) statePill(c *ui.Context) {
	p, tx, e := v.p, v.tx, v.e
	// Blue while the room works, as the sidebar shows running chats; green
	// once it is done.
	tone, label := p.Info, tx.RoomStateWorking()
	switch e.State {
	case agentproto.RoomStatePaused:
		tone, label = p.Warning, tx.RoomStatePaused()
	case agentproto.RoomStateReviewing:
		tone, label = p.Info, tx.RoomStateReviewing()
	case agentproto.RoomStateFinished:
		tone, label = p.Success, tx.RoomStateFinished()
	case agentproto.RoomStateEnded:
		tone, label = p.Tertiary, tx.RoomStateEnded()
	}
	ui.Row(c.Key("room-state-"+v.args.BlockID)).Height(22).Padding(0, 9, 0, 7).Radius(11).Gap(6).AlignItems(ui.Center).Shrink(0).
		Background(tone.Alpha(.12)).Children(func() {
		ui.Box(c).Size(7, 7).Radius(4).Background(tone)
		ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(tone).SingleLine()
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
		v.st.feed.rows, v.st.feed.rev, v.st.feed.tx = buildFeed(v.e, v.tx), rev, v.tx
	}
	return v.st.feed.rows
}

// feed draws the conversation and keeps it at its end while the person
// reads the end.
func (v *view) feed(c *ui.Context) {
	p, st, e := v.p, v.st, v.e
	rows := v.rows()
	if sc := &st.feed.scroll; !sc.Scrolling() {
		switch {
		case st.feed.following:
			// The feed's own glide to its end ended.
			st.feed.following, st.feed.pinned = false, true
		case sc.MaxY == st.feed.lastMaxY && sc.Y != st.feed.lastY:
			// Only the person's own scrolling lets go of the end, or takes
			// the feed back to it.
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
	if st.feed.following {
		// The glide aims at the end as the last frame laid it out, and its
		// last step asks for no frame after it: ask for one, so the feed
		// still reaches an end that grew on the way.
		c.Invalidate()
	}
	ui.Scroll(c.Key("room-feed-" + v.args.BlockID)).TrackScroll(&st.feed.scroll).Grow(1).FillWidth().MinHeight(0).Label(v.tx.RoomConversation()).Children(func() {
		ui.Column(c).FillWidth().AlignItems(ui.Center).Padding(14, 20, 16, 20).Children(func() {
			ui.Column(c.Key("room-feed-col")).FillWidth().MaxWidth(contentMax).Children(func() {
				if len(rows) == 0 {
					ui.Row(c).FillWidth().Justify(ui.Center).Padding(32, 0).Children(func() {
						ui.Text(c, v.tx.RoomLoading()).FontSize(12.5).TextColor(p.Muted)
					})
					return
				}
				for i := range rows {
					v.row(c, rows, i)
				}
			})
		})
	})
}

// sameGroup reports whether row i follows a row of the same member closely
// enough to leave out its name and logo.
func sameGroup(rows []feedRow, i int) bool {
	if i == 0 {
		return false
	}
	a, b := rows[i-1], rows[i]
	if a.author != b.author || !memberKind(a.kind) || !memberKind(b.kind) {
		return false
	}
	return time.Duration(b.atMs-a.atMs)*time.Millisecond < groupGap
}

// memberKind reports whether a row stands under a member's logo and name.
func memberKind(k rowKind) bool {
	return k == rowMember || k == rowStep || k == rowTaskDone || k == rowQuestion
}

func (v *view) row(c *ui.Context, rows []feedRow, i int) {

	r := rows[i]
	grouped := sameGroup(rows, i)
	top := float32(14)
	switch {
	case i == 0:
		top = 0
	case grouped:
		top = 4
	case r.kind == rowSystem || r.kind == rowWarn:
		top = 10
	}
	ui.Box(c.Key(r.seq)).FillWidth().Margin(top, 0, 0, 0).Children(func() {
		switch r.kind {
		case rowPerson:
			v.personRow(c, r)
		case rowMember:
			v.memberRow(c, r, grouped, func() { v.message(c, r) })
		case rowStep:
			v.memberRow(c, r, grouped, func() { v.stepLine(c, r) })
		case rowTaskDone:
			v.memberRow(c, r, grouped, func() { v.taskDoneCard(c, r) })
		case rowQuestion:
			v.memberRow(c, r, grouped, func() { v.questionCard(c, r) })
		case rowFinished:
			v.finishedCard(c, r)
		case rowWarn:
			v.centerLine(c, r, true)
		default:
			v.centerLine(c, r, false)
		}
	})
}

// clock is a time of day, the same in every language.
func clock(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).Format("15:04")
}

func (v *view) personRow(c *ui.Context, r feedRow) {
	p := v.p
	ui.Column(c).FillWidth().AlignItems(ui.End).Gap(4).Children(func() {
		if r.to != "" && r.to != agentproto.RoomAuthorPerson {
			ui.Text(c, v.tx.RoomToFmt(v.names.of(r.to))).FontSize(11).TextColor(p.Muted).SingleLine()
		}
		bubble := ui.Column(c).MaxWidthPercent(82).MaxWidth(560).MinWidth(0).Shrink(1).Padding(8, 12).Radius(14).Background(v.tones.UserBubbleBg).Tooltip(clock(r.atMs))
		bubble.Children(func() {
			v.markdown(c, r.text, p.Text, 14, 0)
			v.fileChips(c, r.files)
		})
	})
}

// memberRow puts a member's logo and name before the first of its rows in a
// group, and keeps the rest of the group under it.
func (v *view) memberRow(c *ui.Context, r feedRow, grouped bool, body func()) {
	p := v.p
	m, known := v.e.Member(r.author)
	ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Start).Children(func() {
		ui.Box(c).Width(avatarSize).Shrink(0).Children(func() {
			if !grouped {
				if known {
					v.avatar(c, m, avatarSize, false)
				} else {
					ui.Box(c).Size(avatarSize, avatarSize).Radius(avatarSize / 2).Center().Background(p.SurfaceSubtle).Children(func() {
						kit.AgentCollabIcon.View(c, 14, p.Muted)
					})
				}
			}
		})
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(3).Children(func() {
			if !grouped {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Baseline).Children(func() {
					ui.Text(c, v.names.of(r.author)).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine().Shrink(0)
					if known && m.ComputerName != "" && v.multiComputer() {
						ui.Text(c, m.ComputerName).FontSize(11.5).TextColor(p.Tertiary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					}
					ui.Text(c, clock(r.atMs)).FontSize(11).TextColor(p.Tertiary).SingleLine().Shrink(0)
				})
			}
			body()
		})
	})
}

// multiComputer reports whether the members are on more than one computer,
// so that naming each one's computer says something.
func (v *view) multiComputer() bool {
	first := ""
	for _, m := range v.e.Members {
		name := kit.FirstNonEmptyString(m.Computer, m.ComputerName)
		if first == "" {
			first = name
		} else if name != first {
			return true
		}
	}
	return false
}

func (v *view) message(c *ui.Context, r feedRow) {
	p := v.p
	if r.to != "" {
		label := "@" + v.names.of(r.to)
		ui.Box(c).Padding(1, 7).Radius(6).Background(p.Accent.Alpha(.12)).AlignSelf(ui.Start).Children(func() {
			ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(p.Accent).SingleLine()
		})
	}
	v.markdown(c, r.text, p.Text, 14, 0)
	v.fileChips(c, r.files)
}

func (v *view) stepLine(c *ui.Context, r feedRow) {
	p := v.p
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(5, 5).Radius(3).Background(p.Tertiary).Shrink(0)
		text := r.text
		if t := v.names.task(r.task); r.task != "" && t != "" {
			text = t + " · " + text
		}
		ui.Text(c, text).FontSize(12.5).TextColor(v.tones.Secondary).Shrink(1).MinWidth(0)
	})
}

// centerLine is a quiet line in the middle of the conversation.
func (v *view) centerLine(c *ui.Context, r feedRow, warn bool) {
	p := v.p
	ui.Row(c).FillWidth().Justify(ui.Center).Children(func() {
		line := ui.Row(c).MaxWidthPercent(90).Gap(6).AlignItems(ui.Center).Tooltip(clock(r.atMs))
		tone := v.tones.Secondary
		if warn {
			tone = p.WarningOnContainer
			line.Padding(4, 10).Radius(8).Background(p.WarningContainer)
		}
		line.Children(func() {
			ui.Text(c, r.text).FontSize(12).TextColor(tone).TextAlign(ui.Center).Shrink(1).MinWidth(0)
		})
	})
}

// card is the surface of the rows that carry a result or a question.
func (v *view) card(c *ui.Context, key any, accent ui.Color, body func()) {

	card := ui.Column(c.Key(key)).FillWidth().Padding(10, 12).Gap(7).Radius(13).Background(v.tones.CardBg).Border(1, v.tones.CardBorder)
	if accent != (ui.Color{}) {
		card.Border(1, accent.Alpha(.45))
	}
	card.Children(body)
}

func (v *view) taskDoneCard(c *ui.Context, r feedRow) {
	p, tx := v.p, v.tx
	task, _ := v.e.Task(r.task)
	v.card(c, "done-card", ui.Color{}, func() {
		ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
			kit.StatusDoneIcon.View(c, 14, p.Success).Shrink(0)
			ui.Text(c, tx.RoomFinishedTaskFmt(v.names.task(r.task))).FontSize(13).FontWeight(600).TextColor(p.Text).Shrink(1).MinWidth(0)
		})
		if strings.TrimSpace(r.text) != "" {
			v.expandable(c, r.seq, r.text)
		}
		v.checkChips(c, task.Checks)
		switch {
		case len(task.Conflicts) > 0:
			ui.Text(c, tx.RoomMergeConflictFmt(strings.Join(task.Conflicts, ", "))).FontSize(12).TextColor(p.Warning)
		case task.Merged && task.Commit != "":
			ui.Text(c, tx.RoomMergedFmt(shortCommit(task.Commit), len(task.Changed))).FontSize(12).TextColor(v.tones.Secondary)
		}
	})
}

func shortCommit(commit string) string {
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}

// expandable shows the start of a long text with a way to read all of it.
func (v *view) expandable(c *ui.Context, seq int64, text string) {
	p, st := v.p, v.st
	long := len(text) > 420 || strings.Count(text, "\n") > 6
	open := st.feed.expanded[seq]
	lines := 0
	if long && !open {
		lines = 6
	}
	v.markdown(c, text, p.Text, 13.5, lines)
	if !long {
		return
	}
	label := v.tx.RoomShowMore()
	if open {
		label = v.tx.RoomShowLess()
	}
	btn := ui.ButtonBase(c.Key("more")).AlignSelf(ui.Start).Padding(2, 0).Label(label)
	tone := p.Accent
	if kit.TouchHover(c, btn) {
		tone = p.Accent.Alpha(.8)
	}
	btn.Children(func() { ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(tone) })
	btn.OnClick(func() { st.feed.expanded[seq] = !open })
}

// checkChips shows commands a member ran to check its work, passed or failed.
func (v *view) checkChips(c *ui.Context, checks []agentproto.RoomCheck) {
	if len(checks) == 0 {
		return
	}
	p := v.p
	ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
		for i, ch := range checks {
			tone, icon := p.Success, kit.StatusDoneIcon
			if !ch.Passed {
				tone, icon = p.Danger, kit.StatusErrorIcon
			}
			chip := ui.Row(c.Key(i)).Height(22).Padding(0, 8, 0, 6).Radius(6).Gap(5).AlignItems(ui.Center).MinWidth(0).MaxWidthPercent(100).
				Background(tone.Alpha(.10))
			if out := strings.TrimSpace(ch.Output); out != "" {
				chip.Tooltip(agentproto.TruncateRunes(out, 600))
			}
			chip.Children(func() {
				icon.View(c, 12, tone).Shrink(0)
				ui.Text(c, ch.Command).FontSize(11.5).TextColor(tone).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			})
		}
	})
}

func (v *view) questionCard(c *ui.Context, r feedRow) {
	p, tx := v.p, v.tx
	task, _ := v.e.Task(r.task)
	open := task.State == agentproto.RoomTaskAsking && strings.TrimSpace(task.Question) == strings.TrimSpace(r.text)
	accent := ui.Color{}
	if open {
		accent = p.Accent
	}
	v.card(c, "ask-card", accent, func() {
		ui.Text(c, tx.RoomAsksYouFmt(v.names.task(r.task))).FontSize(12).FontWeight(500).TextColor(v.tones.Secondary)
		v.markdown(c, r.text, p.Text, 14, 0)
		if open {
			ui.Text(c, tx.RoomAnswerBelow()).FontSize(12).TextColor(p.Accent)
		}
	})
}

func (v *view) finishedCard(c *ui.Context, r feedRow) {
	p, tx, e := v.p, v.tx, v.e
	v.card(c, "finished-card", p.Success, func() {
		ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
			kit.AgentSettleCheckIcon.View(c, 15, p.Success).Shrink(0)
			ui.Text(c, tx.RoomFinishedTitle()).FontSize(13.5).FontWeight(600).TextColor(p.Text)
		})
		if strings.TrimSpace(r.text) != "" {
			v.markdown(c, r.text, p.Text, 14, 0)
		}
		v.checkChips(c, e.Checks)
		v.changeActions(c, "feed")
	})
}

// changeActions are View changes and, with own copies, Bring into my branch.
func (v *view) changeActions(c *ui.Context, where string) {
	p, tx, e, st := v.p, v.tx, v.e, v.st
	if e.Mode == agentproto.RoomModeEach || e.Branch == "" {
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
				v.ctrl.host.ShowDiff(v.args.BlockID, tx.RoomDiffTitleFmt(e.Title), d)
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
				ui.Text(c, kit.FirstNonEmptyString(f.Name, f.Path)).FontSize(11.5).TextColor(p.Text).SingleLine().Ellipsis("…").MaxWidth(220)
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
		title: tx.RoomDeleteTitle(), desc: tx.RoomDeleteDesc(), ok: tx.RoomDelete(), danger: true,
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
		title: tx.RoomBringFmt(e.BaseBranch), desc: tx.RoomBringDescFmt(e.Branch, e.BaseBranch), ok: tx.RoomBringOK(),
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
