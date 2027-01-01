package sidebar

import (
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// paletteFound is what the quick palette shows for what is written in it. It is
// put together anew only when something that it depends on changed.
func (ctl *Controller) paletteFound() *paletteFound {
	windows, blocks, window, block, session := ctl.h.PaletteCacheKey()
	key := paletteKey{
		query: ctl.palette.PaletteQuery, locale: ctl.h.EffectiveLocale(),
		commandsFirst: ctl.palette.PalettePreferCommands, creation: ctl.h.CreationModeEnabled(), dark: kit.IsDark(), semantic: ctl.h.SessionSearchSemanticEnabled(),
		index: ctl.h.IndexRevision(), changes: ctl.h.IndexMutationSeq(), gateways: ctl.h.GatewayStateRev(), search: ctl.h.SessionSearchRev(), tasks: ctl.h.TasksRev(),
		sessions: len(ctl.h.IndexSessions()), projects: len(ctl.h.IndexProjects()), windows: windows, blocks: blocks,
		activeWindow: window, activeBlock: block, activeSession: session,
		scope: ctl.h.SessionSearchScope(), openedBy: ctl.h.SessionSearchOpenedBy(), halfMinute: ui.Current().Now().Unix() / 30,
	}
	if last := &ctl.palette.found; last.valid && last.key == key {
		return last
	}
	sections, flat := ctl.buildQuickPaletteSections(ctl.h.Tx(), key.query)
	ctl.palette.found = paletteFound{valid: true, key: key, sections: sections, flat: flat}
	return &ctl.palette.found
}

// paletteSessionSearchQuery is what a query asks of the search for chats: nothing
// when it is for commands alone.
func paletteSessionSearchQuery(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, ">") {
		return ""
	}
	return raw
}

// paletteAt is the place of the entry that the keys are on.
func (ctl *Controller) paletteAt() int {
	if at := ctl.palette.PaletteHighlight; at < len(ctl.paletteFound().flat) {
		return max(0, at)
	}
	return 0
}

func (ctl *Controller) stepPalette(by int) {
	if n := len(ctl.paletteFound().flat); n > 0 {
		ctl.palette.PaletteHighlight = (ctl.paletteAt() + by + n) % n
	}
}

// runPalette closes the palette and does what the entry at a place is for.
func (ctl *Controller) runPalette(at int) {
	entries := ctl.paletteFound().flat
	if at < 0 || at >= len(entries) {
		return
	}
	run := entries[at].Run
	ctl.CloseQuickPalette()
	if run != nil {
		run()
	}
}

// palettePen draws the quick palette.
type palettePen struct {
	*pen
	tones kit.AgentTones
	sheet bool // from the bottom of a phone
	room  kit.DialogRoom
}

// paletteQuick is how many of the first entries have a key of their own while
// nothing is written.
const paletteQuick = 6

// RenderQuickPaletteOverlay draws the quick palette over the window while it is
// open.
func (ctl *Controller) RenderQuickPaletteOverlay(p kit.Palette) {
	d := ctl.pen(p)
	shadow := s.BoxShadow{Y: 16, Blur: 40, Color: s.RGBA(0, 0, 0, .32)}
	if kit.IsPhoneWorkspace() {
		shadow = s.BoxShadow{Y: -4, Blur: 20, Color: s.RGBA(0, 0, 0, .24)}
	}
	kit.Dialog(live.Field(func() *bool { return &ctl.palette.PaletteOpen }), kit.DialogOpts{
		Key: "quick-palette", Title: d.tx.PaletteTitle(), Width: 540, Radius: 14, Ground: d.surf.PopoverBg, Edge: d.surf.PopoverBorder,
		Shade: .36, Shadow: shadow, High: true, Head: 62, Shut: ctl.CloseQuickPalette,
	}, func(panel ui.Element, room kit.DialogRoom) {
		v := &palettePen{pen: d, tones: kit.AgentChatTones(ctl.h.Material(), d.t, p), sheet: room.Sheet, room: room}
		live.Sync(func() { live.Again(time.Minute / 2) }) // for how long ago chats were
		panel.OverlayShortcut(0, ui.KeyDown, func() { ctl.stepPalette(1) }).
			OverlayShortcut(0, ui.KeyUp, func() { ctl.stepPalette(-1) }).
			OverlayShortcut(0, ui.KeyEnter, func() { ctl.runPalette(ctl.paletteAt()) })
		live.Show(v.unfiltered, func() {
			for i := range paletteQuick {
				panel.OverlayShortcut(ui.Cmd, ui.Key1+ui.Key(i), func() {
					if v.unfiltered() {
						ctl.runPalette(i)
					}
				})
			}
		})
		if v.sheet {
			v.results()
			v.edge()
			v.filters()
			v.field()
			return
		}
		v.field()
		v.edge()
		v.filters()
		v.results()
		if !d.touch {
			v.edge()
			v.hints()
		}
	})
}

func (v *palettePen) unfiltered() bool { return strings.TrimSpace(v.ctl.palette.PaletteQuery) == "" }

func (v *palettePen) edge() {
	ui.Box().Style(wide, stays, s.Height(.5), s.Background(v.surf.PopoverBorder))
}

// field is where the user writes what to look for. On a phone it stands on the
// keyboard, under the results, where a thumb is.
func (v *palettePen) field() {
	st, p := &v.ctl.palette.PaletteQuery, v.p
	round := func(size, radius float32, label string, press func()) ui.Element {
		btn := ui.ButtonBase().Label(label).Style(s.Width(size), s.Height(size), s.Radius(radius), centre, stays, s.Pressed(s.Background(p.Pressed)))
		kit.ApplyTouchPressScale(btn, .92, v.still)
		btn.Children(func() { kit.CloseIcon.StandardView(v.tones.Secondary) })
		kit.BindTouchClick(btn, func() {
			kit.PlayTouchHapticLight()
			press()
		})
		return btn
	}
	leave := func(radius float32) ui.Element {
		return round(40, radius, v.tx.NotifDismiss(), v.ctl.CloseQuickPalette).Tooltip(v.tx.NotifDismiss())
	}
	write := func() (focused func() bool) {
		kit.AgentSearchIcon.StandardView(v.tones.Secondary).Style(stays)
		query := live.Field(func() *string { return st })
		in := ui.TextInputBase(query).Placeholder(v.tx.PaletteSearchPlaceholder())
		in.OnChange(func() {
			v.ctl.palette.PaletteHighlight = 0
			v.ctl.h.SessionSearchQueryChanged(paletteSessionSearchQuery(query.Peek()), in.Composing())
		})
		in.OnTextKey(func(k ui.TextKey) bool {
			switch {
			case k.Key == ui.KeyDown:
				v.ctl.stepPalette(1)
			case k.Key == ui.KeyUp:
				v.ctl.stepPalette(-1)
			case k.Key == ui.KeyEnter && k.Mods == 0:
				v.ctl.runPalette(v.ctl.paletteAt())
			default:
				return false
			}
			return true
		})
		in.Label(v.tx.PaletteSearchPlaceholder()).Style(s.Grow(1), s.MinWidth(0), s.FontSize(kit.FontReading), s.TextColor(p.Text), s.PlaceholderColor(v.tones.Tertiary))
		live.Sync(func() {
			if v.ctl.palette.PalettePendingFocus {
				v.ctl.palette.PalettePendingFocus = false
				if !v.touch || v.sheet {
					in.Focus()
				}
			}
		})
		live.Show(func() bool { return *st != "" }, func() {
			size := float32(20)
			if v.touch {
				size = 32
			}
			round(size, size/2, v.tx.SidebarSearchClear(), func() {
				*st, v.ctl.palette.PaletteHighlight = "", 0
				v.ctl.h.SessionSearchQueryChanged("", false)
				in.Focus()
			}).Style(kit.Hovered(s.Background(v.surf.RowHover)))
		})
		return in.Focused
	}
	if !v.sheet {
		ui.Row().Style(s.Height(44), stays, s.Padding(0, 14), s.Gap(10)).Children(func() {
			write()
			if v.touch {
				live.Show(func() bool { return *st == "" }, func() { leave(8) })
			}
		})
		return
	}
	foot := live.Of(func() float32 {
		if vp := v.ctl.h.Viewport(); !vp.KeyboardOpen && vp.SafeBottom > 0 {
			return 4
		}
		return 10
	})
	ui.Row().Style(wide, stays, s.Padding(8, 14, 0), s.PaddingBottom(foot), s.Gap(8)).Children(func() {
		box := ui.Row().Style(
			s.Grow(1), s.MinWidth(0), s.Height(40), s.Padding(0, 12), s.Radius(10), s.Gap(8),
			s.Background(v.surf.SegmentTrackBg), s.BorderWidth(.5), s.BorderColor(v.surf.PopoverBorder),
		)
		box.Children(func() { box.Style(s.When(write(), s.BorderWidth(1), s.BorderColor(p.Accent.Alpha(.75)))) })
		leave(20).Style(s.Background(v.surf.SegmentTrackBg), s.BorderWidth(.5), s.BorderColor(v.surf.PopoverBorder))
	})
}

// filters say where the search for chats looks, once there is something to look
// for.
func (v *palettePen) filters() {
	query := func() string { return v.ctl.palette.PaletteQuery }
	live.Show(func() bool { return paletteSessionSearchQuery(query()) != "" }, func() {
		high := kit.WorkspaceControlSize(30)
		if v.touch {
			high = 38
		}
		ui.Row().Style(wide, s.Height(high), stays, s.Padding(0, 14), s.Gap(8)).Children(func() {
			v.searchChips(searchChips{
				query: query, high: high - 8, radius: 7, pad: 9, size: kit.FontLabel,
				ground: v.surf.SegmentTrackBg, over: v.surf.RowHover, tone: v.tones.Secondary, quiet: v.tones.Tertiary,
			})
		})
		v.edge()
	})
}

// paletteLine is a line of the list: an entry with its place among them, or the
// heading of a section.
type paletteLine struct {
	head  string
	at    int
	entry PaletteEntry
}

func (l paletteLine) key() string {
	if l.head != "" {
		return "head:" + l.head
	}
	return l.entry.Key
}

func (f *paletteFound) lines() []paletteLine {
	lines, at := make([]paletteLine, 0, len(f.flat)+len(f.sections)), 0
	for _, sec := range f.sections {
		lines = append(lines, paletteLine{head: sec.title})
		for _, entry := range sec.entries {
			lines = append(lines, paletteLine{at: at, entry: entry})
			at++
		}
	}
	return lines
}

func (v *palettePen) results() {
	const gap = float32(4)
	ctl := v.ctl
	most := func() float32 { return 340 }
	if v.sheet {
		most = func() float32 {
			room := v.room.Height() - 52
			if !v.unfiltered() {
				room -= 38
			}
			return max(180, room)
		}
	}
	lines := live.Memo(func() []paletteLine { return ctl.paletteFound().lines() })
	live.Show(func() bool { return len(lines()) == 0 }, func() {
		ui.Row().Style(s.Padding(22, 18, 28), s.Gap(8), centre, stays).Children(func() {
			kit.RenderPixelPlanetBadge(16, v.t.Dark, v.p)
			v.line(v.tx.PaletteNoMatches(), kit.FontBody, kit.WeightRegular, v.tones.Tertiary)
		})
	}, func() {
		list := live.List(lines, paletteLine.key, func(l paletteLine, _ ui.ListRow) {
			if l.head != "" {
				ui.Row().Style(s.Height(22), s.Padding(2, 10, 0)).Children(func() {
					v.line(l.head, kit.FontCaption, kit.WeightStrong, v.tones.Tertiary)
				})
				return
			}
			v.entry(l.at, l.entry)
		}).EstimatedRowHeight(v.high(PaletteEntryCommand)+gap).RowStyle(s.PaddingBottom(gap)).
			Style(wide, s.Grow(1), s.MinHeight(0), s.MaxHeight(live.Of(most)), s.Padding(6, 6, 6-gap))
		// What is found for something else shows from its first on.
		type mark struct {
			query string
			at    int
		}
		ui.Watch(live.Of(func() mark { return mark{ctl.palette.PaletteQuery, ctl.paletteAt()} }), func(now, was mark) {
			i := slices.IndexFunc(lines(), func(l paletteLine) bool { return l.head == "" && l.at == now.at })
			switch {
			case now == was:
			case now.at == 0:
				list.ScrollTo(0, 0)
			case i >= 0:
				list.ScrollTo(i, 0)
			}
		})
		list.FocusRing(false).TabStop(false)
	})
}

// high is how high an entry of a kind is.
func (v *palettePen) high(kind PaletteEntryKind) float32 {
	high := float32(34)
	if kind == PaletteEntrySession {
		high = 36
	}
	if v.touch {
		return high + 10
	}
	return kit.WorkspaceControlSize(high)
}

func (v *palettePen) entry(at int, e PaletteEntry) {
	marked := live.Of(func() bool { return v.ctl.paletteAt() == at })
	label, chat := e.Title, e.Kind == PaletteEntrySession
	if chat {
		label = cleanAgentLabel(label)
	}
	// A resting pointer must not read as a second selection while the keyboard
	// moves the highlight.
	btn := ui.ButtonBase().Role(ui.RoleOption).Label(label).AccessSelected(marked).Tooltip(e.tooltip).Style(
		wide, s.Height(v.high(e.Kind)), s.Radius(8), s.Padding(0, 12), s.Gap(9), s.Justify(s.Start),
		kit.Hovered(s.Background(v.surf.RowHover)), s.Pressed(s.Background(v.p.Pressed)),
	).OnClick(tapped(func() { v.ctl.runPalette(at) }))
	down := kit.Down(btn)
	btn.Style(kit.Holds(func() bool { return marked() && !down() }, s.Background(v.surf.RowSelected)))
	kit.ApplyTouchPressScale(btn, .985, v.still)
	btn.Children(func() {
		v.entryMark(e, label)
		v.entryTitle(e, marked)
		v.entryEnd(at, e)
	})
	if e.sessionCopyID != "" {
		c := ui.Current()
		v.ctl.h.AttachAdaptiveContextMenuLazy(v.p, btn, "palette-entry-actions-"+e.Key, label, func() []kit.ActionSheetItem {
			return []kit.ActionSheetItem{{Label: v.tx.AgentCopySessionID(), Icon: &kit.CopyIcon, Run: func() { c.WriteClipboard(e.sessionCopyID) }}}
		})
	}
}

// entryMark is the badge of the project an entry is of, or an icon.
func (v *palettePen) entryMark(e PaletteEntry, label string) {
	badge := func(name string) {
		kit.RenderProjectMonogram(kit.ProjectMonogramOpts{Dark: v.t.Dark, P: v.p, Name: name, Size: 20, Radius: 5, ErrState: e.danger})
	}
	icon := kit.AgentSquarePenIcon
	switch {
	case e.Kind == PaletteEntrySession && e.projectName != "":
		badge(e.projectName)
		return
	case e.Kind == PaletteEntrySession, e.Kind == PaletteEntryProject && e.Key != paletteAddProject:
		badge(label)
		return
	case e.Kind == PaletteEntryProject:
		icon = kit.AgentFolderPlusIcon
	case e.Kind == PaletteEntryTerminal:
		icon = kit.TerminalIcon
	case e.Kind == PaletteEntryTask:
		icon = kit.TaskIcon
	}
	if e.Kind == PaletteEntryTerminal || e.Kind == PaletteEntryTask {
		ui.Box().Style(s.Width(20), s.Height(20), centre, stays).Children(func() { icon.StandardView(v.tones.Secondary) })
		return
	}
	icon.StandardView(v.tones.Secondary).Style(stays)
}

// entryTitle says what an entry is, and whose or why it was found.
func (v *palettePen) entryTitle(e PaletteEntry, marked func() bool) {
	size := kit.FontBody
	if v.touch {
		size = kit.FontReading
	}
	title := s.Of(s.Grow(1), s.Shrink(1), s.MinWidth(0))
	if e.subtitle != "" || e.owner != "" {
		title = gives
	}
	if e.Kind == PaletteEntrySession && e.sess != nil {
		live.From(func() bool { return e.active || marked() }, func(strong bool) {
			weight := kit.WeightRegular
			if strong {
				weight = kit.WeightStrong
			}
			v.ctl.h.RenderSessionTitleMarkdown(SessionTitleMarkdownOpts{Session: *e.sess, Source: e.Title, FontSize: size, FontWeight: weight, MaxLines: 1, TextColor: v.p.Text}).Style(title)
		})
	} else {
		v.line(e.Title, size, kit.WeightRegular, v.p.Text).Style(title, s.When(func() bool { return e.active || marked() }, s.FontWeight(kit.WeightStrong)))
	}
	if e.owner != "" {
		in := v.tx.HelperInOwner(e.owner)
		v.line(in, kit.FontLabel, kit.WeightRegular, v.tones.Tertiary).Style(s.MaxWidth(s.Percent(35)), stays).Tooltip(in)
	}
	switch {
	case e.subtitle != "":
		v.line(e.subtitle, kit.FontLabel, kit.WeightRegular, v.tones.Tertiary).Style(takes)
	case e.owner != "":
		ui.Spacer()
	}
}

// entryEnd has what stands at the end of an entry: a tag, how long ago or its
// keys, and the key of the first ones.
func (v *palettePen) entryEnd(at int, e PaletteEntry) {
	tag := func(text string, tone s.Color, room float32) {
		ui.Box().Style(s.Padding(1, 6), s.Radius(4), s.Background(v.surf.SegmentTrackBg), stays).Children(func() {
			v.line(text, kit.FontCaption, kit.WeightRegular, tone).Style(s.MaxWidth(room))
		})
	}
	switch {
	case e.tag != "":
		tag(e.tag, v.tones.Secondary, 400)
	case e.Kind == PaletteEntrySession && e.projectName != "":
		tag(e.projectName, v.tones.Tertiary, 110)
	}
	if e.badge != "" && !(v.touch && e.Kind == PaletteEntryCommand) {
		tone := v.tones.Tertiary
		if e.running {
			tone = v.p.Accent
		}
		v.line(e.badge, kit.FontCaption, kit.WeightRegular, tone).Style(digits, stays)
	}
	if !v.touch && at < paletteQuick {
		live.Show(v.unfiltered, func() {
			ui.Box().Style(s.Padding(1, 5), s.Radius(4), s.Background(v.surf.SegmentTrackBg), s.BorderWidth(.5), s.BorderColor(v.surf.PopoverBorder), stays).Children(func() {
				v.line(kit.PlatformCmdKeyText("⌘", "Ctrl+")+strconv.Itoa(at+1), kit.FontCaption, kit.WeightRegular, v.tones.Secondary).Style(digits)
			})
		})
	}
}

// hints name the keys of the palette.
func (v *palettePen) hints() {
	ui.Row().Style(s.Height(32), stays, s.Padding(0, 14), s.Gap(8)).Children(func() {
		for _, hint := range []string{v.tx.PaletteHintNavigate(), v.tx.PaletteHintConfirm(), v.tx.PaletteHintClose()} {
			v.hint(hint)
		}
	})
}

// hint names a key.
func (d *pen) hint(text string) {
	tone := kit.AgentChatTones(d.ctl.h.Material(), d.t, d.p).Secondary
	ui.Box().Style(s.Padding(2, 6), s.Radius(5), s.Background(d.surf.SegmentTrackBg), s.BorderWidth(.5), s.BorderColor(d.surf.PopoverBorder), stays).Children(func() {
		d.line(text, kit.FontCaption, kit.WeightRegular, tone)
	})
}
