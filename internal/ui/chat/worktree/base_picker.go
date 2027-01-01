package worktree

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// baseMenuState is where the user is in the branch picker while it is open.
type baseMenuState struct {
	query        string
	highlight    int // a row by its place in baseRows, -1 for none
	pendingFocus bool
}

// basePicker draws the control that names the branch a chat runs on, and the
// picker behind it that starts the chat in a worktree instead.
type basePicker struct {
	ControlsArgs
	ctrl       *Controller
	strat      agentproto.WorkspaceStrategy
	base       string
	fromRemote bool // what a new worktree does, also while none is chosen
	sheet      bool
	motionOff  bool
}

// baseRow is one choice of the picker: the last worktree, or a branch.
type baseRow struct {
	previous LastChoice // the last worktree, or none
	branch   kongrpc.FSGitBranchItem
}

func (choice LastChoice) label() string {
	if choice.Branch != "" {
		return choice.Branch
	}
	return kit.RemotePathBase(choice.Path)
}

func (b *basePicker) on() bool { return b.strat.Type != agentproto.WorkspaceStrategyLocal }

func (b *basePicker) reusing() bool {
	return b.strat.Type == agentproto.WorkspaceStrategyExistingWorktree
}

func (b *basePicker) setOn(on bool) {
	ps := b.Picker
	ps.Mode = agentproto.WorkspaceStrategyLocal
	if on {
		ps.Mode = agentproto.WorkspaceStrategyWorktree
		if ps.BaseBranch == "" {
			ps.BaseBranch = b.CurrentBranch()
		}
	}
}

func (b *basePicker) openMenu() {
	ps := b.Picker
	ps.ReposMenuOpen = false
	ps.BaseMenuOpen = true
	ps.baseMenu = baseMenuState{highlight: -1, pendingFocus: true}
	b.ctrl.host.LoadBranches(b.BlockID, b.Project.RootPath)
}

// baseText is what the chat starts from, in words.
func (b *basePicker) baseText() string {
	switch {
	case !b.on():
		return b.baseName()
	case b.reusing():
		return b.Tx.WtModeExistingFmt(LastChoice{Path: b.strat.WorktreePath, Branch: b.strat.Branch}.label())
	case b.strat.StartFromOrigin:
		return b.Tx.WtBaseFromRemoteFmt(b.base)
	}
	return b.Tx.WtBaseFromFmt(b.base)
}

// baseName is what the chat starts from, as Git names it.
func (b *basePicker) baseName() string {
	switch {
	case !b.on() && strings.TrimSpace(b.CurrentBranch()) == "":
		return b.Tx.WtModeNew() // The branch is not known yet, or HEAD is on none.
	case b.reusing():
		return LastChoice{Path: b.strat.WorktreePath, Branch: b.strat.Branch}.label()
	case b.strat.StartFromOrigin && !b.sheet:
		return "origin/" + b.base
	}
	return b.base
}

// renderChip draws the choice in the words of its neighbours: the branch as
// plain text, in the accent color once a worktree is on, with no fill but under
// the pointer or an open picker.
func (b *basePicker) renderChip() {
	anchor := b.renderButton()
	b.renderMenu(anchor)
}

func (b *basePicker) menuKey() string { return "composer-wt-base-menu-" + b.BlockID }

func (b *basePicker) renderButton() ui.Element {
	ps := b.Picker
	on := b.on()
	compact := live.Read(func() bool { return ps.CompactNarrow })
	open := live.Of(func() bool { return ps.BaseMenuOpen })
	maxW := float32(200)
	switch {
	case b.sheet:
		maxW = 72
	case compact:
		maxW = 128
	}
	worded := on && !b.sheet && !compact
	icon, color := b.Tones.Secondary, b.Tones.Secondary
	if on {
		icon = b.Palette.Accent
		if !worded {
			color = b.Palette.Text
		}
	}
	full := b.baseText()
	btn := ui.ButtonBase().Key("composer-wt-base-"+b.BlockID).Role(ui.RolePopUpButton).Label(full).AccessSelected(open).
		Style(s.Height(live.Of(b.MetaCtrlH)), s.Padding(0, 4), s.Radius(6), s.Gap(4), s.Align(s.Center), s.MinWidth(0), s.Shrink(1),
			s.Hover(s.Background(b.Palette.Hover)), s.When(open, s.Background(b.Surface.RowSelected), s.Hover(s.Background(b.Surface.RowSelected))), s.Pressed(s.Background(b.Palette.Pressed)))
	if !b.sheet {
		tip := full
		if !on {
			tip = b.Tx.WtModeNew()
		}
		btn.Tooltip(tip)
	}
	kit.ApplyTouchPressScale(btn, 0.96, b.motionOff)
	btn.Children(func() {
		kit.AgentBranchIcon.StandardView(icon).Style(s.NoShrink(true))
		if b.IconOnlyBranch {
			return
		}
		if worded {
			label := b.Tx.WtModeNew()
			if b.reusing() {
				label = b.Tx.WtModeReuse()
			}
			ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(b.Palette.Text), s.SingleLine(true), s.NoShrink(true))
			ui.Text("·").Style(s.FontSize(kit.FontLabel), s.TextColor(b.Tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
		}
		ui.Text(b.baseName()).Style(s.FontSize(kit.FontLabel), s.TextColor(color), s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(maxW), s.MinWidth(0))
		kit.WSChevronDownIcon.DrawView(9, b.Tones.Tertiary, 0, true).Style(s.NoShrink(true))
	})
	btn.OnClick(func() {
		kit.PlayTouchHapticSelection()
		if ps.BaseMenuOpen {
			ps.BaseMenuOpen = false
			return
		}
		b.openMenu()
	})
	return btn
}

// baseRows lists the choices that match query: the current branch, the other
// branches by their last commit, then the last worktree.
func baseRows(previous LastChoice, branches []kongrpc.FSGitBranchItem, current, query string) []baseRow {
	q := strings.ToLower(strings.TrimSpace(query))
	matches := func(name string) bool { return strings.Contains(strings.ToLower(name), q) }
	rows := make([]baseRow, 0, len(branches)+2)
	if current != "" && matches(current) {
		item := kongrpc.FSGitBranchItem{Name: current}
		if i := slices.IndexFunc(branches, func(br kongrpc.FSGitBranchItem) bool { return br.Name == current }); i >= 0 {
			item = branches[i]
		}
		item.Current = true
		rows = append(rows, baseRow{branch: item})
	}
	for _, br := range branches {
		if br.Name != current && matches(br.Name) {
			br.Current = false
			rows = append(rows, baseRow{branch: br})
		}
	}
	if previous.Path != "" && matches(previous.label()) {
		rows = append(rows, baseRow{previous: previous})
	}
	return rows
}

func (b *basePicker) previous() LastChoice {
	if b.reusing() && b.strat.WorktreePath != "" {
		return LastChoice{Path: b.strat.WorktreePath, Branch: b.strat.Branch}
	}
	last, _ := b.ctrl.LastForProject(b.Project.ID)
	return last
}

func (b *basePicker) selected(row baseRow) bool {
	if row.previous.Path != "" {
		return b.reusing()
	}
	return b.strat.Type == agentproto.WorkspaceStrategyWorktree && row.branch.Name == b.base
}

func (b *basePicker) pick(row baseRow) {
	ps := b.Picker
	kit.PlayTouchHapticSelection()
	if row.previous.Path != "" {
		ps.Mode = agentproto.WorkspaceStrategyExistingWorktree
		ps.ExistingPath = row.previous.Path
		ps.ExistingBranch = row.previous.Branch
	} else {
		ps.Mode = agentproto.WorkspaceStrategyWorktree
		ps.BaseBranch = row.branch.Name
	}
	ps.BaseMenuOpen = false
}

func (b *basePicker) renderMenu(anchor ui.Element) {
	ps, surf := b.Picker, b.Surface
	kit.PhonePopoverOrSheet(anchor, kit.PhonePopoverSheetOpts{
		Key: b.menuKey(), Open: live.Field(func() *bool { return &ps.BaseMenuOpen }), Title: b.Tx.WtModeReuse(), SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder, Place: kit.PickerPlace,
	}, func(panel ui.Element, sheet bool) {
		in := *b
		in.sheet = sheet
		in.renderMenuBody(panel, anchor)
	})
}

func (b *basePicker) renderMenuBody(panel, anchor ui.Element) {
	st, surf := &b.Picker.baseMenu, b.Surface
	ui.Shortcut(0, ui.KeyEscape, func() { b.Picker.BaseMenuOpen = false })
	list := live.Of(func() BranchList { return b.ctrl.host.PaneBranches(b.BlockID, b.Project.RootPath) })
	rows := live.Of(func() []baseRow { return baseRows(b.previous(), list().Branches, b.CurrentBranch(), st.query) })
	branches, previous := live.Two(func() (branches, previous []baseRow) {
		all := rows()
		if n := len(all); n > 0 && all[n-1].previous.Path != "" {
			return all[:n-1], all[n-1:]
		}
		return all, nil
	})
	live.Sync(func() { st.highlight = min(st.highlight, len(rows())-1) })
	if b.sheet {
		b.renderSwitchRow("wt-on-", b.Tx.WtModeReuse(), b.Tx.MobileNewTaskWorktreeDesc(), b.on(), b.setOn)
	} else {
		kit.StylePickerPanel(panel, surf, b.Tx.WtModeReuse(), 288)
		kit.PickerPanelRoom(panel, anchor, live.Just[float32](320))
		ui.Row().Key("wt-on-row-"+b.BlockID).Style(s.Width(s.Fill), s.Height(38), s.NoShrink(true), s.Padding(0, 14), s.BorderColor(surf.PopoverBorder), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			b.renderSwitchLine("wt-on-", nil, b.Tx.WtModeReuse(), b.Tx.MobileNewTaskWorktreeDesc(), b.on(), b.setOn)
		})
	}
	live.Show(func() bool { return len(list().Branches) > 6 || st.query != "" }, func() {
		b.renderSearch(rows)
	})
	if b.sheet {
		b.renderSheetBody(branches, previous, list)
		return
	}
	b.renderSection(b.Tx.WtPickerNewFrom())
	b.renderBranchList(branches, 6)
	live.View(func() { b.renderListState(live.Read(branches), live.Read(list)) })
	live.View(func() { b.renderFooter(live.Read(previous), live.Read(func() int { return len(branches()) })) })
}

// renderSwitchRow draws a setting of the phone sheet. Its words flip the switch too.
func (b *basePicker) renderSwitchRow(key, title, detail string, on bool, set func(bool)) {
	ui.Row().Key(key+b.BlockID).Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(0, 12), s.Gap(10), s.Align(s.Center)).Children(func() {
		words := ui.ButtonBase().Key(key+"words-"+b.BlockID).Style(s.Direction(s.Vertical), s.Grow(1), s.MinWidth(0), s.Padding(8, 0), s.Gap(1), s.Align(s.Start)).TabStop(false).KeepFocus().Label(title)
		words.Children(func() {
			ui.Text(title).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightMedium), s.TextColor(b.Palette.Text), s.SingleLine(true))
			ui.Text(detail).Style(s.FontSize(kit.FontBody), s.TextColor(b.Tones.Tertiary), s.MaxLines(2))
		})
		words.OnClick(func() {
			kit.PlayTouchHapticSelection()
			set(!on)
		})
		next := live.Copy(func() bool { return on })
		kit.SettingsSwitch(next).Key(key + "switch-" + b.BlockID).Label(title).Style(s.NoShrink(true)).KeepFocus().OnChange(func() {
			set(next.Get())
		})
	})
}

// renderSwitchLine draws a setting of the popover on one line.
func (b *basePicker) renderSwitchLine(key string, lead func(), title, detail string, on bool, set func(bool)) {
	ui.Row().Key(key+b.BlockID).Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center)).Children(func() {
		words := ui.ButtonBase().Key(key+"words-"+b.BlockID).Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Gap(8), s.Align(s.Center), s.Justify(s.Start)).TabStop(false).KeepFocus().Label(title).Tooltip(detail)
		words.Children(func() {
			if lead != nil {
				lead()
			}
			ui.Text(title).Style(s.FontSize(kit.FontBody), s.TextColor(b.Palette.Text), s.SingleLine(true))
		})
		words.OnClick(func() { set(!on) })
		next := live.Copy(func() bool { return on })
		kit.SettingsSwitch(next).Key(key + "switch-" + b.BlockID).Label(title).Style(s.NoShrink(true)).KeepFocus().OnChange(func() {
			set(next.Get())
		})
	})
}

func (b *basePicker) renderSection(title string) {
	padX := float32(14)
	if b.sheet {
		padX = 12
	}
	ui.Text(title).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(b.Tones.Tertiary), s.SingleLine(true), s.Padding(9, padX, 3, padX), s.NoShrink(true))
}

func (b *basePicker) renderSearch(rows func() []baseRow) {
	st := &b.Picker.baseMenu
	rowH, fontSize, clearSize := float32(34), kit.FontBody, float32(20)
	row := ui.Row().Key("wt-base-search-box-"+b.BlockID).Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(6), s.Align(s.Center), s.Padding(0, 12))
	if b.sheet {
		rowH, fontSize, clearSize = 42, kit.FontHeading, 32
		row.Style(s.Radius(10), s.Background(b.Surface.SegmentTrackBg))
	} else {
		row.Style(s.BorderColor(b.Surface.PopoverBorder), s.BorderWidth(0, 0, 1, 0))
	}
	row.Style(s.Height(rowH)).Children(func() {
		kit.AgentSearchIcon.StandardView(b.Tones.Tertiary).Style(s.NoShrink(true))
		in := kit.AsTyped(ui.TextInputBase(live.Field(func() *string { return &st.query })))
		in.Placeholder(b.Tx.WtPickerSearch()).Key("wt-base-search-"+b.BlockID).Style(s.Grow(1), s.MinWidth(0), s.Height(rowH-4), s.FontSize(fontSize), s.TextColor(b.Palette.Text), s.PlaceholderColor(b.Tones.Tertiary)).
			Label(b.Tx.WtPickerSearch())
		if st.pendingFocus && !b.sheet {
			in.Focus()
		}
		st.pendingFocus = false
		in.OnChange(func() {
			st.highlight = -1
			if strings.TrimSpace(st.query) != "" {
				st.highlight = 0
			}
		})
		in.OnTextKey(func(k ui.TextKey) bool { return b.searchKey(rows(), k) })
		live.Show(func() bool { return st.query != "" }, func() {
			clr := ui.ButtonBase().Key("wt-base-search-clear-"+b.BlockID).Style(s.Width(clearSize), s.Height(clearSize), s.Radius(clearSize/2), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.Hover(s.Background(b.Surface.RowHover)), s.Pressed(s.Background(b.Surface.RowHover))).
				KeepFocus().Label(b.Tx.SidebarSearchClear())
			clr.Children(func() { kit.CloseIcon.StandardView(b.Tones.Tertiary) })
			clr.OnClick(func() { st.query, st.highlight = "", -1 })
		})
	})
}

func (b *basePicker) searchKey(rows []baseRow, k ui.TextKey) bool {
	st, n := &b.Picker.baseMenu, len(rows)
	switch {
	case k.Key == ui.KeyEscape:
		b.Picker.BaseMenuOpen = false
	case n == 0:
		return false
	case k.Key == ui.KeyDown:
		st.highlight = (st.highlight + 1) % n
	case k.Key == ui.KeyUp:
		st.highlight = (max(st.highlight, 0) - 1 + n) % n
	case k.Key == ui.KeyEnter && st.highlight >= 0:
		b.pick(rows[st.highlight])
	default:
		return false
	}
	return true
}

// renderSheetBody draws the last worktree above the scrolling branches, in
// reach of the thumb however many branches there are.
func (b *basePicker) renderSheetBody(branches, previous func() []baseRow, list func() BranchList) {
	live.Show(func() bool { return len(previous()) > 0 }, func() {
		b.renderSection(b.Tx.WtPickerContinue())
		b.renderRow(live.Read(func() baseRow { return previous()[0] }), live.Of(func() int { return len(branches()) }))
	})
	b.renderSection(b.Tx.WtPickerNewFrom())
	b.renderBranchList(branches, 0)
	live.View(func() { b.renderListState(live.Read(branches), live.Read(list)) })
	if !b.reusing() {
		ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(b.Surface.PopoverBorder), s.NoShrink(true))
		b.renderSwitchRow("wt-base-remote-", b.Tx.WtStartFromRemote(), b.Tx.WtStartFromRemoteDesc(), b.fromRemote, b.setStartFromRemote)
	}
}

func (b *basePicker) setStartFromRemote(on bool) { b.Picker.StartFromRemote = &on }

// renderFooter draws what is not a branch as single rows under the list, as
// the project picker does with Open a Folder.
func (b *basePicker) renderFooter(previous []baseRow, index int) {
	if len(previous) == 0 && b.reusing() {
		return
	}
	ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(b.Surface.PopoverBorder), s.NoShrink(true))
	ui.Column().Key("wt-base-footer-"+b.BlockID).Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(5, 6), s.Gap(1)).Children(func() {
		if len(previous) > 0 {
			b.renderRow(previous[0], live.Just(index))
		}
		if b.reusing() {
			return
		}
		ui.Row().Key("wt-base-remote-row-"+b.BlockID).Style(s.Width(s.Fill), s.Height(b.rowHeight()), s.Padding(0, 8)).Children(func() {
			b.renderSwitchLine("wt-base-remote-", func() {
				kit.RefreshIcon.StandardView(b.Tones.Secondary).Style(s.NoShrink(true))
			}, b.Tx.WtStartFromRemote(), b.Tx.WtStartFromRemoteDesc(), b.fromRemote, b.setStartFromRemote)
		})
	})
}

// renderListState says why the list is empty or short.
func (b *basePicker) renderListState(branches []baseRow, list BranchList) {
	switch {
	case len(branches) == 0 && !list.Loading && list.Err == "":
		b.renderNote(func() {
			ui.Text(b.Tx.WorkspaceBranchesEmpty()).Style(s.FontSize(kit.FontLabel), s.TextColor(b.Tones.Tertiary))
		})
	case list.Loading && len(list.Branches) == 0:
		b.renderNote(func() {
			kit.RenderPixelOrbitSpinner(13, b.Theme.Dark, b.Palette, b.motionOff)
			ui.Text(b.Tx.MobileNewTaskBranchesLoading()).Style(s.FontSize(kit.FontLabel), s.TextColor(b.Tones.Tertiary))
		})
	case list.Err != "":
		b.renderNote(func() {
			ui.Text(list.Err).Style(s.FontSize(kit.FontLabel), s.TextColor(b.Palette.Danger), s.MaxLines(2), s.Grow(1), s.MinWidth(0))
			retry := ui.ButtonBase().Key("wt-base-retry-"+b.BlockID).Style(s.Height(kit.WorkspaceControlSize(26)), s.Padding(0, 8), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(b.Surface.SegmentTrackBg)).Label(b.Tx.MobileNewTaskBranchesRetry())
			retry.Children(func() {
				ui.Text(b.Tx.MobileNewTaskBranchesRetry()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(b.Palette.Text), s.SingleLine(true))
			})
			retry.OnClick(func() { b.ctrl.host.LoadBranches(b.BlockID, b.Project.RootPath) })
		})
	}
}

func (b *basePicker) renderNote(build func()) {
	ui.Row().Key("wt-base-note-"+b.BlockID).Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(4, 14, 10, 14), s.Gap(8), s.Align(s.Center)).Children(build)
}

func (b *basePicker) rowHeight() float32 {
	if b.sheet {
		return 48
	}
	return 30
}

func (b *basePicker) renderBranchList(rows func() []baseRow, pad float32) {
	st := &b.Picker.baseMenu
	list := live.List(rows, func(r baseRow) string { return r.branch.Name }, func(r baseRow, at ui.ListRow) {
		b.renderRow(r, at.Index)
	}).RowHeight(b.rowHeight()).Role(ui.RoleListBox).
		Style(s.Width(s.Fill), s.Shrink(1), s.MinHeight(0), s.Padding(0, pad, 6, pad), s.Gap(2))
	list.Key("wt-base-scroll-"+b.BlockID).ScrollbarAxes(false, !b.sheet)
	ui.Watch(live.Of(func() int { return st.highlight }), func(at, _ int) {
		if at >= 0 && at < len(rows()) {
			list.ScrollTo(at, 0)
		}
	})
	ui.Watch(live.Of(func() string { return st.query }), func(_, _ string) { list.ScrollTo(0, s.Start) })
}

func (b *basePicker) renderRow(r baseRow, index func() int) {
	st, surf := &b.Picker.baseMenu, b.Surface
	name, label, icon, key := r.branch.Name, r.branch.Name, kit.AgentBranchIcon, "wt-base-opt-"+b.BlockID+"-"+r.branch.Name
	if r.previous.Path != "" {
		name, icon, key = r.previous.label(), kit.ClockIcon, "wt-opt-prev-"+b.BlockID
		label = b.Tx.WtModePreviousFmt(name)
	}
	selected := b.selected(r)
	highlighted := live.Of(func() bool { return st.highlight == index() })
	padX, radius, fontSize := float32(8), float32(7), kit.FontBody
	if b.sheet {
		padX, radius, fontSize = 12, 10, kit.FontHeading
	}
	row := ui.ButtonBase().Key(key).Style(s.Width(s.Fill), s.Height(b.rowHeight()), s.NoShrink(true), s.Padding(0, padX), s.Radius(radius), s.Gap(8), s.Align(s.Center), s.Justify(s.Start)).Label(label).AccessSelected(selected)
	if !b.sheet {
		row.Tooltip(name)
	}
	if selected {
		row.Style(s.Background(surf.RowSelected))
	} else {
		row.Style(s.Hover(s.Background(surf.RowHover)), s.When(highlighted, s.Background(surf.RowHover)))
	}
	row.Style(s.Pressed(s.Background(b.Palette.Pressed)))
	kit.ApplyTouchPressScale(row, 0.985, b.motionOff)
	row.Children(func() {
		tag := ""
		if r.branch.Current {
			tag = b.Tx.WtBadgeCurrent()
		} else if r.branch.IsDefault {
			tag = b.Tx.WtBadgeDefault()
		}
		if r.previous.Path != "" && !b.sheet {
			// Without a heading over it, the row says itself what it is.
			icon.StandardView(b.Tones.Secondary).Style(s.NoShrink(true))
			ui.Text(b.Tx.WtPickerContinue()).Style(s.FontSize(fontSize), s.TextColor(b.Palette.Text), s.SingleLine(true), s.NoShrink(true))
			ui.Text(name).Style(s.FontSize(kit.Smaller(fontSize)), s.TextColor(b.Tones.Tertiary), s.SingleLine(true), s.Ellipsis("…"), s.TextAlign(s.End), s.Grow(1), s.MinWidth(0))
		} else {
			text := ui.Text(name).Style(s.FontSize(fontSize), s.TextColor(b.Palette.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
			if selected {
				text.Style(s.FontWeight(kit.WeightStrong))
			}
		}
		if tag != "" {
			ui.Text(tag).Style(s.FontSize(kit.Smaller(fontSize)), s.TextColor(b.Tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
		}
		live.Show(func() bool { return r.previous.Path == "" || b.sheet || selected || highlighted() }, func() {
			// The mark keeps its room in every branch's row, so the tags line up.
			ui.Row().Style(s.Width(14), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				if selected {
					kit.AgentCheckIcon.StandardView(b.Palette.Accent).Style(s.NoShrink(true))
					return
				}
				live.Show(func() bool { return highlighted() && !b.sheet }, func() {
					ui.Text("↵").Style(s.FontSize(kit.FontCaption), s.TextColor(b.Tones.Tertiary), s.SingleLine(true))
				})
			})
		})
	})
	row.OnClick(func() { b.pick(r) })
}
