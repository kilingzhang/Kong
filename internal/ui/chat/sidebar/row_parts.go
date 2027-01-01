package sidebar

import (
	"strconv"
	"strings"
	"time"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// twoLines is what the row of a chat says: its title and how it is, then where it
// works and with whom.
func (r *chatRow) twoLines(f rowFacts) {
	r.titleLine(f)
	ui.Row().Style(wide, stays, s.Height(r.metaHigh), s.Margin(1, 0, 0, 0), middle, s.Gap(5), s.MinWidth(0)).Children(func() {
		ui.Row().Style(s.Grow(1), s.Shrink(20), s.MinWidth(0), s.Height(r.metaHigh), s.Overflow(s.Clip), middle, s.Gap(5)).Children(func() { r.whereabouts(f) })
		if f.pending > 0 {
			r.pendingBadge(f, 5, 3, 9)
		}
		r.agent(f)
	})
}

// titleLine is the first of two lines.
func (r *chatRow) titleLine(f rowFacts) {
	ui.Row().Style(wide, stays, s.Height(r.titleHigh), middle, s.Gap(6), s.MinWidth(0), s.PaddingRight(func() float32 { return r.roomForActs() - r.padH })).Children(func() {
		r.newsMark(f)
		r.titleText(f)
		live.Show(func() bool { return !r.acts() }, func() { r.end(f) })
	})
}

// oneLine says the same in one line, with less of it.
func (r *chatRow) oneLine(f rowFacts) {
	if !r.inProject {
		r.projectBadge(f)
	}
	r.newsMark(f)
	r.botMark(f)
	ui.Row().Style(takes, middle).Children(func() {
		r.titleText(f)
		if f.owner != "" {
			in := r.tx.HelperInOwner(f.owner)
			r.line(in, r.metaSize, kit.WeightRegular, r.tones.Meta).Style(s.MarginLeft(6), s.Shrink(3)).Tooltip(in)
		}
	})
	live.Show(func() bool { return !r.acts() }, func() { r.shortEnd(f) })
}

// settledLine is the row of a chat that is over: quiet, until the pointer is on
// it.
func (r *chatRow) settledLine(f rowFacts) {
	live.Show(func() bool { return r.open() || r.over() }, func() { r.projectBadge(f) }, func() {
		kit.RenderMutedProjectMonogram(r.p, f.project, r.badge, r.badgeRadius)
	})
	ui.Row().Style(takes, middle, s.Gap(6)).Children(func() {
		if f.urgent() {
			tone, tip := r.newsTone(f), r.newsTip(f)
			ui.Box().Style(s.Width(5), s.Height(5), s.Radius(1.5), s.Background(tone), stays).Label(tip).Tooltip(tip)
		}
		r.botMark(f)
		ui.Row().Style(takes, middle).Children(func() { r.titleText(f) })
		ui.Row().Style(stays, middle, s.Gap(4)).Children(func() {
			r.forkMark(f)
			// With one computer picked as the filter, only a chat sent elsewhere
			// has something to add.
			apart := f.devices.Files != "" && (f.devices.Sent() || live.Read(func() bool { return len(r.ctl.search.MachineFilterIDs) != 1 }))
			if apart {
				r.agentsDevice(f)
			}
			if r.touch {
				ui.Box().Style(s.MinWidth(max(r.reopenSize()-4, r.metaSize*2.1)))
				return
			}
			ui.Row().Style(stays, middle, s.Gap(4), s.When(r.reopens, s.Opacity(0))).AccessHidden(r.reopens).Children(func() {
				age := r.age()
				if apart {
					live.Show(func() bool { return age() != "" }, func() {
						r.line("·", r.metaSize, kit.WeightRegular, r.tones.Meta.Alpha(.55)).Style(stays)
					})
				}
				ui.Row().Style(s.MinWidth(max(r.reopenSize()-4, r.metaSize*2.1)), stays, middle, s.Justify(s.End)).Children(func() {
					r.line(age, r.metaSize, kit.WeightRegular, r.tones.Meta).Style(digits, stays)
				})
			})
		})
	})
}

// titleText is the title, stronger the more the chat asks for the user.
func (r *chatRow) titleText(f rowFacts) {
	type look struct {
		tone    s.Color
		weight  int
		pending bool
	}
	marked := r.marked
	live.Else(&marked, false)
	settled := r.density == settledRow
	ui.Row().Style(takes, middle).Children(func() {
		live.From(func() look {
			l := look{tone: r.tones.TitleRecede, weight: kit.WeightMedium, pending: r.now().TitlePending && !settled}
			calls := marked() || r.open() && !r.phone || f.pending > 0
			switch {
			case calls || r.over():
				l.tone = r.tones.TitleActive
			case f.urgent() && settled:
				l.tone = r.tones.Section
			case f.urgent():
				l.tone = r.tones.TitleActive
			case f.failed:
				l.tone = r.tones.TitleFailed
			case settled:
				l.tone = r.tones.Meta
			case r.phone:
				l.tone = r.tones.TitleActive
			}
			switch {
			case r.phone && (f.urgent() || f.running):
				l.weight = kit.WeightStrong
			case !r.phone && !calls && !f.urgent() && !f.failed:
				l.weight = kit.WeightRegular
			}
			return l
		}, func(l look) {
			text := r.ctl.h.RenderSessionTitleMarkdown(SessionTitleMarkdownOpts{
				Session: *ui.Untrack(r.now), Source: r.title, FontSize: r.titleSize, FontWeight: l.weight, MaxLines: 1, TextColor: l.tone,
			}).Style(gives)
			if l.pending {
				text.Style(s.Opacity(.55))
			}
		})
	})
}

func (r *chatRow) newsTone(f rowFacts) s.Color {
	switch f.news {
	case newsFailure:
		return r.states.Failed
	case newsPlan:
		return r.states.PlanReady
	}
	return r.states.Completed
}

func (r *chatRow) newsTip(f rowFacts) string {
	if f.news == newsFailure {
		return r.tx.AgentUnreadErrorBadgeTooltip()
	}
	return r.tx.AgentUnreadBadgeTooltip()
}

// newsMark is the dot of a chat with something new.
func (r *chatRow) newsMark(f rowFacts) {
	if f.urgent() {
		kit.RenderStatusDot(6, r.newsTone(f)).Label(r.newsTip(f)).Tooltip(r.newsTip(f))
	}
}

func (r *chatRow) projectBadge(f rowFacts) {
	kit.RenderProjectMonogram(kit.ProjectMonogramOpts{Dark: r.t.Dark, P: r.p, Name: f.project, Size: r.badge, Radius: r.badgeRadius})
}

// botMark is the face of the Bot that started the chat, in a row of one line.
func (r *chatRow) botMark(f rowFacts) {
	if f.fromBot && f.owner == "" {
		ui.Box().Style(stays).Tooltip(r.tx.SidebarFromBot(f.bot.Name)).Children(func() { kit.RenderBotPicture(f.bot.Face, 14) })
	}
}

func (r *chatRow) forkMark(f rowFacts) {
	if !f.fork {
		return
	}
	ui.Box().Style(s.Width(r.mark), s.Height(r.mark), centre, stays).Children(func() {
		kit.AgentForkIcon.StandardView(r.quietTone)
	})
}

// quietTone is that of the small marks at the end of a row.
func (r *chatRow) quietTone() s.Color {
	if r.open() || r.over() {
		return r.tones.TitleRecede
	}
	return r.tones.Section
}

// end is the end of the title's line: how long the chat has been at work or how
// long ago it was, how it is, and room for its pin.
func (r *chatRow) end(f rowFacts) {
	ui.Row().Style(s.Height(r.titleHigh), stays, middle, s.Justify(s.End), s.Gap(4)).Children(func() {
		r.marks(f)
		if r.phone && !f.pinned {
			// At the end of every row, so that they stand under each other.
			ui.Box().Style(s.Width(r.mark), s.Height(r.mark), centre, stays).Children(func() {
				kit.RenderDisclosureChevron(12, .72, 0, r.tones.Meta.Alpha(.55))
			})
		}
	})
}

// shortEnd is the end of a row of one line: what waits for the user or the other
// computer, then the same.
func (r *chatRow) shortEnd(f rowFacts) {
	ui.Row().Style(stays, middle, s.Gap(4)).Children(func() {
		switch {
		case f.pending > 0:
			r.pendingBadge(f, 4, 2.5, 8)
		case f.devices.Sent():
			r.agentsDevice(f)
		}
		r.marks(f)
	})
}

// marks are how the chat is, whether it is a fork, and room for its pin, which is
// a button of its own beside that of the row (pinButton).
func (r *chatRow) marks(f rowFacts) {
	if !f.running {
		r.state(f)
	}
	if help := f.helpShort; help != "" && r.density == shortRow && r.room == nil && f.pending == 0 {
		r.line(help, r.metaSize, kit.WeightRegular, r.tones.Meta).Style(digits, stays)
	}
	r.forkMark(f)
	if f.pinned {
		ui.Box().Style(s.Width(r.mark), s.Height(r.mark), stays)
	}
	if f.running {
		state := r.state(f)
		ui.Watch(func() float32 { return state.Size().Get().Width }, func(w, _ float32) {
			if w > 0 {
				r.endW.Set(w)
			}
		})
	}
}

// state is how a chat is, or how long ago it was.
func (r *chatRow) state(f rowFacts) ui.Element {
	tx, now := r.tx, ui.Current().Now
	word := func(text string, tone s.Color) { r.line(text, r.metaSize, kit.WeightMedium, tone).Style(stays) }
	row := ui.Row().Style(stays, middle, s.Gap(4), s.Justify(s.End))
	return row.Children(func() {
		switch {
		case f.running:
			gone := r.since(live.Of(func() int64 { return r.facts().since }))
			r.line(func() string { return kit.FormatSidebarDuration(tx, gone()) }, r.metaSize, kit.WeightMedium, r.states.Running).Style(digits, stays)
			if f.goal {
				kit.AgentGoalIcon.StandardView(r.states.Running).Label(tx.AgentGoalTitle()).Tooltip(tx.AgentGoalTitle()).Style(stays)
			}
			ui.Box().Style(s.Width(r.mark), s.Height(r.mark), centre, stays).Children(func() {
				kit.RenderPixelOrbitSpinner(11, r.t.Dark, kit.SidebarStatusSpritePalette(r.states.Running), r.still)
			})
		case f.waiting:
			// Work in the background that has gone quiet.
			row.Tooltip(live.Of(func() string {
				silent := max(time.Minute, now().Sub(time.UnixMilli(r.facts().since)))
				return tx.AgentBackgroundTaskStalledTooltip(kit.FormatSidebarDuration(tx, silent))
			}))
			kit.RenderStatusDot(6, r.states.Pending)
			word(tx.SidebarWaiting(), r.states.Pending)
		case f.stuck:
			row.Tooltip(live.Of(func() string { return r.ctl.h.FormatTurnStallText(tx, now(), r.now().TurnStall) }))
			kit.RenderStatusDot(6, r.states.Pending)
			word(tx.SidebarStalled(), r.states.Pending)
		case f.news == newsFailure:
			word(tx.SidebarUnreadFailure(), r.states.Failed)
			row.Tooltip(r.age())
		case f.news == newsPlan:
			word(tx.SidebarStatusPlanReady(), r.states.PlanReady)
			row.Tooltip(r.age())
		case f.news == newsResult:
			word(tx.SidebarUnreadResult(), r.states.Completed)
			row.Tooltip(r.age())
		default:
			r.line(r.age(), r.metaSize, kit.WeightRegular, r.tones.Meta).Style(digits, stays)
		}
	})
}

// age is how long ago something last happened in the chat.
func (r *chatRow) age() func() string {
	now := ui.Current().Now
	return live.Of(func() string {
		sess := r.now()
		at := max(sess.UpdatedAt, sess.CreatedAt)
		if r.room != nil {
			at = max(sess.UpdatedAt, r.room().ChangedMs)
		}
		return kit.FormatRelativeAge(r.tx, now(), at)
	})
}

// whereabouts are the start of the second line: where the chat works, or what others do
// for it, which says more than its branch.
func (r *chatRow) whereabouts(f rowFacts) {
	note, tip := f.help, ""
	switch {
	case f.owner != "":
		note = r.tx.HelperInOwner(f.owner)
		tip = note
	case note != "" && f.pending > 0:
		note, tip = f.helpShort, note
	}
	says := func(before string) ui.Element {
		el := r.line(before+note, r.metaSize, kit.WeightRegular, r.tones.Meta).Style(digits, s.Shrink(1), s.Y(-.75))
		if tip != "" {
			el.Tooltip(tip)
		}
		return el
	}
	checkout := func(shrink float32) {
		kit.RenderSessionCheckoutTag(kit.SessionCheckoutTagOpts{
			Dark: r.t.Dark, Palette: r.p, Display: f.checkout, FontSize: r.metaSize, IconSize: max(10, r.metaSize-1), PillHeight: max(14, r.metaSize+3),
			LabelColor: r.tones.Meta, Shrink: shrink, TextTranslateY: -.75, Tooltip: kit.SessionCheckoutTooltip(r.tx, f.checkout),
		})
	}
	hasCheckout := f.checkout.Label != "" || f.checkout.IsWorktree
	bot := func() {
		if !f.fromBot || f.owner != "" {
			return
		}
		ui.Row().Style(middle, s.Gap(3.5), s.MaxWidth(96), gives).Tooltip(r.tx.SidebarFromBot(f.bot.Name)).Children(func() {
			kit.RenderBotPicture(f.bot.Face, max(13, r.metaSize+2))
			if f.bot.Name != "" {
				r.line(f.bot.Name, kit.Smaller(r.metaSize), kit.WeightMedium, r.tones.Meta).Style(s.Y(-.5))
			}
		})
	}
	project := func() {
		r.projectBadge(f)
		if f.semantic {
			ui.Box().Style(s.Padding(0, 4), s.Radius(4), s.Background(r.p.Accent.Alpha(.14)), stays).Children(func() {
				r.line(r.tx.SidebarSearchSemanticTag(), kit.FontMicro, kit.WeightStrong, r.p.Accent)
			})
		}
	}
	switch words := strings.TrimSpace(f.words); {
	case words != "":
		if f.owner != "" {
			words = note + " · " + words
		}
		project()
		bot()
		r.line(words, r.metaSize, kit.WeightRegular, r.tones.Meta).Style(s.Grow(1), s.Y(-.75)).Tooltip(words)
	case f.branchOnly:
		bot()
		if note != "" {
			says("")
		} else if hasCheckout {
			checkout(1)
		}
	case f.owner != "":
		// The badge names the project; the words are for the owner.
		project()
		says("")
	default:
		project()
		name := r.line(f.projectShown, r.metaSize, kit.WeightRegular, r.tones.Meta).Style(s.Y(-.75))
		switch {
		case note != "":
			name.Style(s.MinWidth(28), s.MaxWidth(116), s.Shrink(4))
			bot()
			says("·  ")
		case hasCheckout || f.fromBot:
			// Two computers take up much of a narrow row. The branch gives way
			// first, then the project.
			name.Style(s.MaxWidth(116), s.Shrink(kit.BoolToFloat(f.devices.Sent())))
			bot()
			if hasCheckout && f.devices.Sent() {
				checkout(8)
			} else if hasCheckout {
				checkout(1)
			}
		default:
			name.Style(s.Shrink(1))
		}
	}
}

// agent is the end of the second line: the agent, and the computer when it is
// another one.
func (r *chatRow) agent(f rowFacts) {
	if f.devices.Files != "" {
		o := kit.SessionDevicesOpts{
			Devices: f.devices, Dark: r.t.Dark, FontSize: r.metaSize, Color: r.tones.Meta, NameMaxWidth: 112, TextOffsetY: -.75,
			// One whole name next to what waits says more than two cut ones.
			AgentOnly: f.pending > 0,
		}
		shrink := float32(0)
		if f.devices.Sent() {
			o.NameMaxWidth = 76
		} else if f.pending > 0 {
			o.NameMaxWidth, shrink = 60, 1
		}
		kit.RenderSessionDevices(r.tx, o).Style(s.Shrink(shrink))
		return
	}
	ui.Box().Style(s.Width(r.mark), s.Height(r.metaHigh), centre, stays).Children(func() {
		kit.EngineBrandIcon(f.engine).DrawView(13.5, func() s.Color {
			return kit.EngineBrandColor(f.engine, r.t.Dark, r.tones.Meta, r.open() || r.over(), false)
		}, 0, false).Label(f.engineLabel).Tooltip(f.engineLabel).Style(s.Y(.25))
	})
}

// agentsDevice names the computer the agent of a chat runs on. One line has no
// room for another computer with the files, which the tooltip adds.
func (r *chatRow) agentsDevice(f rowFacts) {
	kit.RenderSessionDevices(r.tx, kit.SessionDevicesOpts{
		Devices: f.devices, Dark: r.t.Dark, FontSize: r.metaSize, Color: r.tones.Meta, NameMaxWidth: 64, AgentOnly: true,
	}).Style(stays)
}

// pendingBadge counts what waits for the user.
func (r *chatRow) pendingBadge(f rowFacts, padH, gap, beacon float32) {
	tone, ground := r.states.Pending, r.states.PendingBackground
	if f.risky {
		tone, ground = r.states.Failed, r.states.Failed.Alpha(.14)
	}
	words := r.tx.AgentSidebarPendingBadge(f.pending)
	if !f.approval && f.pending == 1 {
		words = r.tx.SidebarStatusAwaitingInput()
	}
	tip := words
	if r.room != nil {
		words, tip = strconv.Itoa(f.pending), r.tx.RoomSidebarWaitingFmt(f.pending)
	}
	ui.Row().Style(s.Padding(1, padH), s.Radius(99), s.Gap(gap), middle, stays, s.Background(ground), s.BorderWidth(.5), s.BorderColor(tone.Alpha(.26))).Tooltip(tip).Children(func() {
		kit.RenderPixelPendingBeacon(beacon, tone)
		r.line(words, kit.FontMicro, kit.WeightMedium, tone).Style(digits)
	})
}

// tip is what a row of one line leaves out.
func (r *chatRow) tip() string {
	f := r.facts()
	if r.room != nil {
		return f.help
	}
	if words := strings.TrimSpace(f.words); words != "" {
		return words
	}
	out := f.projectShown
	if f.help != "" {
		out += " · " + f.help
	}
	if f.fromBot && f.bot.Name != "" {
		out += " · " + r.tx.SidebarFromBot(f.bot.Name)
	}
	switch {
	case f.devices.Sent():
		out += " · " + f.devices.Tooltip(r.tx)
	case f.devices.Files != "":
		out += " · " + f.devices.Files
	}
	return out
}

// roomForActs is how much room the end of the row leaves for its buttons.
func (r *chatRow) roomForActs() float32 {
	room := r.padH
	if r.acts() {
		room += 68
		if r.facts().pinned {
			room += r.mark + 4
		}
	}
	return room
}

// pinButton unpins the chat. It is no part of the row's own button, which would
// hide it from who can't see it.
func (r *chatRow) pinButton() {
	running := live.Of(func() bool { return r.facts().running && !r.acts() })
	live.Show(func() bool { return r.facts().pinned }, func() {
		btn := ui.ButtonBase().Label(r.tx.AgentUnpinSession()).Tooltip(r.tx.AgentUnpinSession()).
			Style(s.Position(s.Absolute), s.Top(r.padV+(r.titleHigh-r.mark)/2), s.Width(r.mark), s.Height(r.mark), s.Radius(4), centre)
		btn.Style(
			s.Right(func() float32 {
				if running() {
					return r.padH + r.endW.Get() + 4
				}
				return r.padH
			}),
			s.When(func() bool { return running() && r.endW.Get() == 0 }, s.Opacity(0)),
		)
		kit.ApplyHoverColorTransition(r.lit(btn, r.quietTone, r.p.Hover))
		over, down := kit.Over(btn), kit.Down(btn)
		btn.Children(func() {
			live.Show(func() bool { return over() || down() }, func() { kit.AgentPinSlashIcon.StandardView(s.Color{}) }, func() { kit.AgentPinIcon.StandardView(s.Color{}) })
		})
		btn.OnClick(func() { r.ctl.h.SetSessionPinned(r.id, false) })
	})
}

// settleButton puts the chat away, or takes it back, while the pointer is on the
// row.
func (r *chatRow) settleButton() {
	live.Show(r.acts, func() {
		live.From(func() rowPlace { return r.facts().rowPlace }, func(f rowPlace) {
			label, icon, right := r.tx.AgentSettleSession(), kit.AgentSettleCheckIcon, r.padH
			if f.settled {
				label, icon = r.tx.AgentReopenSession(), kit.AgentResetIcon
			}
			if f.pinned {
				right += r.mark + 4
			}
			btn := ui.ButtonBase().Label(label).Style(s.Position(s.Absolute), s.Right(right), s.Top(r.padV), s.Height(r.titleHigh), s.Padding(0, 5), s.Radius(5), s.Gap(3), centre)
			kit.ApplySubtleFadeEnterExit(r.lit(btn, r.tones.Section, r.p.Hover), 0)
			btn.Children(func() {
				icon.StandardView(s.Color{}).Style(stays)
				r.line(label, kit.FontCaption, kit.WeightRegular, s.Color{}).Style(stays)
			})
			btn.OnClick(func() { r.ctl.h.ToggleSessionSettled(r.id) })
		})
	})
}

func (r *chatRow) reopenSize() float32 { return min(r.high, kit.WorkspaceControlSize(20)) }

// reopenButton takes a chat that is over back, in place of when that was.
func (r *chatRow) reopenButton(row ui.Element) {
	size := r.reopenSize()
	btn := ui.ButtonBase().Label(r.tx.AgentReopenSession()).Tooltip(r.tx.AgentReopenSession()).
		Style(s.Position(s.Absolute), s.Right(4), s.Top((r.high-size)/2), s.Width(size), s.Height(size), s.Radius(5), centre, kit.Hovered(s.Background(r.p.Hover)), s.Pressed(s.Background(r.p.Pressed)))
	btn.Style(s.When(func() bool { return !(r.touch || r.over() || row.Focused() || btn.Focused()) }, s.Opacity(0)))
	ui.Watch(func() bool { return r.touch || r.over() || row.Focused() || btn.Focused() }, func(on, _ bool) { r.reopening.Set(on) })
	btn.Children(func() { kit.AgentResetIcon.StandardView(r.tones.Section) })
	btn.OnClick(func() { r.ctl.h.SetSessionSettled(r.id, false) })
}

func (r *chatRow) reopens() bool { return r.reopening.Get() }
