package worktree

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

// baseMenuState is where the user is in the branch picker while it is open.
type baseMenuState struct {
	query        string
	highlight    int // a row by its place in baseRows, -1 for none
	shown        int // the row last scrolled into view
	pendingFocus bool
	scroll       ui.ScrollState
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
	previous *LastChoice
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
			ps.BaseBranch = b.CurrentBranch
		}
	}
}

func (b *basePicker) openMenu() {
	ps := b.Picker
	ps.ReposMenuOpen = false
	ps.BaseMenuOpen = true
	ps.baseMenu = baseMenuState{highlight: -1, shown: -1, pendingFocus: true}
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
	case !b.on() && strings.TrimSpace(b.CurrentBranch) == "":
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
func (b *basePicker) renderChip(c *ui.Context) {
	anchor := b.renderButton(c)
	if b.Picker.BaseMenuOpen || kit.PhoneSheetShown(c, b.menuKey()) {
		b.renderMenu(c, anchor)
	}
}

func (b *basePicker) menuKey() string { return "composer-wt-base-menu-" + b.BlockID }

func (b *basePicker) renderButton(c *ui.Context) ui.Element {
	ps, on, full := b.Picker, b.on(), b.baseText()
	maxW, icon, color := float32(200), b.Tones.Secondary, b.Tones.Secondary
	switch {
	case b.sheet:
		maxW = 72 // Leaves the permission control in view.
	case ps.CompactNarrow:
		maxW = 128
	}
	worded := on && !b.sheet && !ps.CompactNarrow
	if on {
		icon = b.Palette.Accent
		if !worded {
			color = b.Palette.Text
		}
	}
	btn := ui.ButtonBase(c.Key("composer-wt-base-"+b.BlockID)).Role(ui.RolePopUpButton).Label(full).
		Height(b.MetaCtrlH).Padding(0, 4).Radius(6).Gap(4).AlignItems(ui.Center).MinWidth(0).Shrink(1).AccessSelected(ps.BaseMenuOpen)
	if !b.sheet {
		tip := full
		if !on {
			tip = b.Tx.WtModeNew()
		}
		btn.Tooltip(tip)
	}
	switch {
	case btn.Pressed():
		btn.Background(b.Palette.Pressed)
	case ps.BaseMenuOpen:
		btn.Background(b.Surface.RowSelected)
	case kit.TouchHover(c, btn):
		btn.Background(b.Palette.Hover)
	}
	kit.ApplyTouchPressScale(c, btn, 0.96, b.motionOff)
	btn.Children(func() {
		kit.AgentBranchIcon.StandardView(c, icon).Shrink(0)
		if b.IconOnlyBranch {
			return
		}
		if worded {
			label := b.Tx.WtModeNew()
			if b.reusing() {
				label = b.Tx.WtModeReuse()
			}
			ui.Text(c, label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(b.Palette.Text).SingleLine().Shrink(0)
			ui.Text(c, "·").FontSize(kit.FontLabel).TextColor(b.Tones.Tertiary).SingleLine().Shrink(0)
		}
		ui.Text(c, b.baseName()).FontSize(kit.FontLabel).TextColor(color).SingleLine().Ellipsis("…").MaxWidth(maxW).MinWidth(0)
		kit.WSChevronDownIcon.DrawView(c, 9, b.Tones.Tertiary, 0, true).Shrink(0)
	})
	btn.OnClick(func() {
		b.ctrl.host.TouchHapticSelection(c)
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
func baseRows(previous *LastChoice, branches []kongrpc.FSGitBranchItem, current, query string) []baseRow {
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
	if previous != nil && matches(previous.label()) {
		rows = append(rows, baseRow{previous: previous})
	}
	return rows
}

func (b *basePicker) previous() *LastChoice {
	if b.reusing() && b.strat.WorktreePath != "" {
		return &LastChoice{Path: b.strat.WorktreePath, Branch: b.strat.Branch}
	}
	if last, ok := b.ctrl.LastForProject(b.Project.ID); ok {
		return &last
	}
	return nil
}

func (b *basePicker) selected(row baseRow) bool {
	if row.previous != nil {
		return b.reusing()
	}
	return b.strat.Type == agentproto.WorkspaceStrategyWorktree && row.branch.Name == b.base
}

func (b *basePicker) pick(c *ui.Context, row baseRow) {
	ps := b.Picker
	b.ctrl.host.TouchHapticSelection(c)
	if row.previous != nil {
		ps.Mode = agentproto.WorkspaceStrategyExistingWorktree
		ps.ExistingPath = row.previous.Path
		ps.ExistingBranch = row.previous.Branch
	} else {
		ps.Mode = agentproto.WorkspaceStrategyWorktree
		ps.BaseBranch = row.branch.Name
	}
	ps.BaseMenuOpen = false
	c.Invalidate()
}

// placeMenu puts the picker under the chip, where it leaves the message in
// view, or above it when too few branches would fit there.
func placeMenu(c *ui.Context, panel, anchor ui.Element) {
	const full, least, edge = float32(440), float32(320), float32(18)
	_, winH := c.Size()
	at := anchor.LayoutBounds()
	if below := winH - at.Y - at.H - edge; below >= least {
		panel.MaxHeight(min(full, below)).Margin(6, 0, 0, 0).AttachTo(anchor, ui.AnchorBottomStart, ui.AnchorTopStart)
		return
	}
	panel.MaxHeight(min(full, max(least, at.Y-edge))).Margin(0, 0, 6, 0).AttachTo(anchor, ui.AnchorTopStart, ui.AnchorBottomStart)
}

func (b *basePicker) renderMenu(c *ui.Context, anchor ui.Element) {
	ps, surf := b.Picker, b.Surface
	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{
		Key: b.menuKey(), Open: &ps.BaseMenuOpen, Title: b.Tx.WtModeReuse(), SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder,
	}, func(panel ui.Element, sheet bool) {
		c.OnWindowShortcut(0, ui.KeyEscape, func() { ps.BaseMenuOpen = false })
		b.sheet = sheet
		list := b.ctrl.host.PaneBranches(b.BlockID, b.Project.RootPath)
		rows := baseRows(b.previous(), list.Branches, b.CurrentBranch, ps.baseMenu.query)
		ps.baseMenu.highlight = min(ps.baseMenu.highlight, len(rows)-1)
		if !sheet {
			shadow := ui.RGBA(15, 15, 22, 0.14)
			if b.Theme.Dark {
				shadow = ui.RGBA(0, 0, 0, 0.44)
			}
			panel.Column().Clip().Width(288).Padding(0).Gap(0).Radius(10).
				Background(surf.PopoverBg).Border(1, surf.PopoverBorder).Shadow(0, 10, 28, -2, shadow).
				AttachEdgeMargin(10).Label(b.Tx.WtModeReuse())
			placeMenu(c, panel, anchor)
			ui.Row(c.Key("wt-on-row-"+b.BlockID)).FillWidth().Height(38).Shrink(0).Padding(0, 14).
				BorderWidth(0, 0, 1, 0).BorderColor(surf.PopoverBorder).Children(func() {
				b.renderSwitchLine(c, "wt-on-", nil, b.Tx.WtModeReuse(), b.Tx.MobileNewTaskWorktreeDesc(), b.on(), b.setOn)
			})
		} else {
			b.renderSwitchRow(c, "wt-on-", b.Tx.WtModeReuse(), b.Tx.MobileNewTaskWorktreeDesc(), b.on(), b.setOn)
		}
		if len(list.Branches) > 6 || ps.baseMenu.query != "" {
			b.renderSearch(c, rows)
		}
		branches := rows
		var previous []baseRow
		if n := len(rows); n > 0 && rows[n-1].previous != nil {
			branches, previous = rows[:n-1], rows[n-1:]
		}
		if sheet {
			b.renderSheetBody(c, branches, previous, list)
			return
		}
		b.renderSection(c, b.Tx.WtPickerNewFrom())
		b.renderBranchList(c, branches, 6)
		b.renderListState(c, branches, list)
		b.renderFooter(c, previous, len(branches))
	})
}

// renderSwitchRow draws a setting of the phone sheet. Its words flip the switch too.
func (b *basePicker) renderSwitchRow(c *ui.Context, key, title, detail string, on bool, set func(bool)) {
	ui.Row(c.Key(key+b.BlockID)).FillWidth().Shrink(0).Padding(0, 12).Gap(10).AlignItems(ui.Center).Children(func() {
		words := ui.ButtonBase(c.Key(key+"words-"+b.BlockID)).Column().Grow(1).MinWidth(0).Padding(8, 0).Gap(1).
			AlignItems(ui.Start).TabStop(false).KeepFocus().Label(title)
		words.Children(func() {
			ui.Text(c, title).FontSize(kit.FontHeading).FontWeight(kit.WeightMedium).TextColor(b.Palette.Text).SingleLine()
			ui.Text(c, detail).FontSize(kit.FontBody).TextColor(b.Tones.Tertiary).MaxLines(2)
		})
		words.OnClick(func() {
			b.ctrl.host.TouchHapticSelection(c)
			set(!on)
		})
		next := on
		c.Key(key + "switch-" + b.BlockID)
		if kit.SettingsSwitchKeyed(c, &next).Label(title).Shrink(0).KeepFocus().Changed() {
			set(next)
		}
	})
}

// renderSwitchLine draws a setting of the popover on one line.
func (b *basePicker) renderSwitchLine(c *ui.Context, key string, lead func(), title, detail string, on bool, set func(bool)) {
	ui.Row(c.Key(key + b.BlockID)).FillWidth().FillHeight().AlignItems(ui.Center).Children(func() {
		words := ui.ButtonBase(c.Key(key + "words-" + b.BlockID)).Grow(1).MinWidth(0).FillHeight().Gap(8).
			AlignItems(ui.Center).Justify(ui.Start).TabStop(false).KeepFocus().Label(title).Tooltip(detail)
		words.Children(func() {
			if lead != nil {
				lead()
			}
			ui.Text(c, title).FontSize(kit.FontBody).TextColor(b.Palette.Text).SingleLine()
		})
		words.OnClick(func() { set(!on) })
		next := on
		c.Key(key + "switch-" + b.BlockID)
		if kit.SettingsSwitchKeyed(c, &next).Label(title).Shrink(0).KeepFocus().Changed() {
			set(next)
		}
	})
}

func (b *basePicker) renderSection(c *ui.Context, title string) {
	padX := float32(14)
	if b.sheet {
		padX = 12
	}
	ui.Text(c, title).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(b.Tones.Tertiary).SingleLine().Padding(9, padX, 3, padX).Shrink(0)
}

func (b *basePicker) renderSearch(c *ui.Context, rows []baseRow) {
	st := &b.Picker.baseMenu
	rowH, fontSize := float32(34), kit.FontBody
	row := ui.Row(c.Key("wt-base-search-box-" + b.BlockID)).FillWidth().Shrink(0).Gap(6).AlignItems(ui.Center)
	if b.sheet {
		rowH, fontSize = 42, kit.FontHeading
		row.Padding(0, 12).Radius(10).Background(b.Surface.SegmentTrackBg)
	} else {
		row.Padding(0, 12).BorderWidth(0, 0, 1, 0).BorderColor(b.Surface.PopoverBorder)
	}
	row.Height(rowH).Children(func() {
		kit.AgentSearchIcon.StandardView(c, b.Tones.Tertiary).Shrink(0)
		in := ui.TextInputBase(c.Key("wt-base-search-"+b.BlockID), &st.query).Grow(1).MinWidth(0).Height(rowH - 4).
			FontSize(fontSize).TextColor(b.Palette.Text).PlaceholderColor(b.Tones.Tertiary).
			Placeholder(b.Tx.WtPickerSearch()).Label(b.Tx.WtPickerSearch())
		if st.pendingFocus && !b.sheet {
			st.pendingFocus = false
			in.Focus()
		}
		in.OnChange(func() {
			st.shown, st.highlight = -1, -1
			st.scroll = ui.ScrollState{}
			if strings.TrimSpace(st.query) != "" {
				st.highlight = 0
			}
		})
		in.OnTextKey(func(k ui.TextKey) bool { return b.searchKey(c, rows, k) })
		if st.query == "" {
			return
		}
		size := float32(20)
		if b.sheet {
			size = 32
		}
		clr := ui.ButtonBase(c.Key("wt-base-search-clear-"+b.BlockID)).Size(size, size).Radius(size / 2).Center().Shrink(0).
			KeepFocus().Label(b.Tx.SidebarSearchClear())
		if clr.Pressed() || kit.TouchHover(c, clr) {
			clr.Background(b.Surface.RowHover)
		}
		clr.Children(func() { kit.CloseIcon.StandardView(c, b.Tones.Tertiary) })
		clr.OnClick(func() { st.query, st.highlight, st.shown = "", -1, -1 })
	})
}

func (b *basePicker) searchKey(c *ui.Context, rows []baseRow, k ui.TextKey) bool {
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
		b.pick(c, rows[st.highlight])
	default:
		return false
	}
	return true
}

// renderSheetBody draws the last worktree above the scrolling branches, in
// reach of the thumb however many branches there are.
func (b *basePicker) renderSheetBody(c *ui.Context, branches, previous []baseRow, list BranchList) {
	if len(previous) > 0 {
		b.renderSection(c, b.Tx.WtPickerContinue())
		b.renderRow(c, previous[0], len(branches))
	}
	b.renderSection(c, b.Tx.WtPickerNewFrom())
	b.renderBranchList(c, branches, 0)
	b.renderListState(c, branches, list)
	if !b.reusing() {
		ui.Box(c).Height(1).FillWidth().Background(b.Surface.PopoverBorder).Shrink(0)
		b.renderSwitchRow(c, "wt-base-remote-", b.Tx.WtStartFromRemote(), b.Tx.WtStartFromRemoteDesc(), b.fromRemote, b.setStartFromRemote)
	}
}

func (b *basePicker) setStartFromRemote(on bool) { b.Picker.StartFromRemote = &on }

// renderFooter draws what is not a branch as single rows under the list, as
// the project picker does with Open a Folder.
func (b *basePicker) renderFooter(c *ui.Context, previous []baseRow, index int) {
	if len(previous) == 0 && b.reusing() {
		return
	}
	ui.Box(c).Height(1).FillWidth().Background(b.Surface.PopoverBorder).Shrink(0)
	ui.Column(c.Key("wt-base-footer-"+b.BlockID)).FillWidth().Shrink(0).Padding(5, 6).Gap(1).Children(func() {
		if len(previous) > 0 {
			b.renderRow(c, previous[0], index)
		}
		if b.reusing() {
			return
		}
		ui.Row(c.Key("wt-base-remote-row-"+b.BlockID)).FillWidth().Height(b.rowHeight()).Padding(0, 8).Children(func() {
			b.renderSwitchLine(c, "wt-base-remote-", func() {
				kit.RefreshIcon.StandardView(c, b.Tones.Secondary).Shrink(0)
			}, b.Tx.WtStartFromRemote(), b.Tx.WtStartFromRemoteDesc(), b.fromRemote, b.setStartFromRemote)
		})
	})
}

// renderListState says why the list is empty or short.
func (b *basePicker) renderListState(c *ui.Context, branches []baseRow, list BranchList) {
	switch {
	case len(branches) == 0 && !list.Loading && list.Err == "":
		b.renderNote(c, func() {
			ui.Text(c, b.Tx.WorkspaceBranchesEmpty()).FontSize(kit.FontLabel).TextColor(b.Tones.Tertiary)
		})
	case list.Loading && len(list.Branches) == 0:
		b.renderNote(c, func() {
			kit.RenderPixelOrbitSpinner(c, 13, b.Theme.Dark, b.Palette, b.motionOff)
			ui.Text(c, b.Tx.MobileNewTaskBranchesLoading()).FontSize(kit.FontLabel).TextColor(b.Tones.Tertiary)
		})
	case list.Err != "":
		b.renderNote(c, func() {
			ui.Text(c, list.Err).FontSize(kit.FontLabel).TextColor(b.Palette.Danger).MaxLines(2).Grow(1).MinWidth(0)
			retry := ui.ButtonBase(c.Key("wt-base-retry-"+b.BlockID)).Height(kit.WorkspaceControlSize(c, 26)).Padding(0, 8).Radius(6).
				Center().Shrink(0).Background(b.Surface.SegmentTrackBg).Label(b.Tx.MobileNewTaskBranchesRetry())
			retry.Children(func() {
				ui.Text(c, b.Tx.MobileNewTaskBranchesRetry()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(b.Palette.Text).SingleLine()
			})
			retry.OnClick(func() { b.ctrl.host.LoadBranches(b.BlockID, b.Project.RootPath) })
		})
	}
}

func (b *basePicker) renderNote(c *ui.Context, build func()) {
	ui.Row(c.Key("wt-base-note-"+b.BlockID)).FillWidth().Shrink(0).Padding(4, 14, 10, 14).Gap(8).AlignItems(ui.Center).Children(build)
}

func (b *basePicker) rowHeight() float32 {
	if b.sheet {
		return 48
	}
	return 30
}

func (b *basePicker) renderBranchList(c *ui.Context, rows []baseRow, pad float32) {
	if len(rows) == 0 {
		return
	}
	const gap = float32(2)
	st, rowH := &b.Picker.baseMenu, b.rowHeight()
	scroll := ui.Scroll(c.Key("wt-base-scroll-"+b.BlockID)).FillWidth().Grow(1).Shrink(1).MinHeight(0).
		TrackScroll(&st.scroll).ScrollbarAxes(false, !b.sheet)
	viewH := scroll.LayoutBounds().H
	if viewH <= 0 {
		viewH = 420
	}
	first, last, top, bottom, virtual := kit.VirtualRowRange(st.scroll.Y, viewH, 0, rowH, gap, len(rows), 200)
	// The row the keyboard went to has to exist to be scrolled to.
	if at := st.highlight; virtual && at >= 0 && at < len(rows) && (at < first || at >= last) {
		first, last, top, bottom = 0, len(rows), 0, 0
	}
	scroll.Children(func() {
		ui.Column(c).FillWidth().Padding(0, pad, 6, pad).Gap(gap).Role(ui.RoleListBox).Children(func() {
			if top > 0 {
				ui.Box(c.Key("wt-base-pad-top")).FillWidth().Height(top).Shrink(0)
			}
			for i := first; i < last; i++ {
				b.renderRow(c, rows[i], i)
			}
			if bottom > 0 {
				ui.Box(c.Key("wt-base-pad-bottom")).FillWidth().Height(bottom).Shrink(0)
			}
		})
	})
}

func (b *basePicker) renderRow(c *ui.Context, r baseRow, index int) {
	st, surf := &b.Picker.baseMenu, b.Surface
	name, label, icon, key := r.branch.Name, r.branch.Name, kit.AgentBranchIcon, "wt-base-opt-"+b.BlockID+"-"+r.branch.Name
	if r.previous != nil {
		name, icon, key = r.previous.label(), kit.ClockIcon, "wt-opt-prev-"+b.BlockID
		label = b.Tx.WtModePreviousFmt(name)
	}
	selected, highlighted := b.selected(r), st.highlight == index
	padX, radius, fontSize := float32(8), float32(7), kit.FontBody
	if b.sheet {
		padX, radius, fontSize = 12, 10, kit.FontHeading
	}
	row := ui.ButtonBase(c.Key(key)).FillWidth().Height(b.rowHeight()).Shrink(0).Padding(0, padX).Radius(radius).Gap(8).
		AlignItems(ui.Center).Justify(ui.Start).Label(label).AccessSelected(selected)
	if !b.sheet {
		row.Tooltip(name)
	}
	if highlighted && st.shown != index {
		st.shown = index
		row.ScrollIntoView()
	}
	switch {
	case row.Pressed():
		row.Background(b.Palette.Pressed)
	case selected:
		row.Background(surf.RowSelected)
	case highlighted || kit.TouchHover(c, row):
		row.Background(surf.RowHover)
	}
	kit.ApplyTouchPressScale(c, row, 0.985, b.motionOff)
	row.Children(func() {
		if r.previous != nil && !b.sheet {
			icon.StandardView(c, b.Tones.Secondary).Shrink(0)
		}
		tag := ""
		if r.branch.Current {
			tag = b.Tx.WtBadgeCurrent()
		} else if r.branch.IsDefault {
			tag = b.Tx.WtBadgeDefault()
		}
		if r.previous != nil && !b.sheet {
			// Without a heading over it, the row says itself what it is.
			ui.Text(c, b.Tx.WtPickerContinue()).FontSize(fontSize).TextColor(b.Palette.Text).SingleLine().Shrink(0)
			ui.Text(c, name).FontSize(kit.Smaller(fontSize)).TextColor(b.Tones.Tertiary).SingleLine().Ellipsis("…").TextAlign(ui.End).Grow(1).MinWidth(0)
		} else {
			text := ui.Text(c, name).FontSize(fontSize).TextColor(b.Palette.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if selected {
				text.FontWeight(kit.WeightStrong)
			}
		}
		if tag != "" {
			ui.Text(c, tag).FontSize(kit.Smaller(fontSize)).TextColor(b.Tones.Tertiary).SingleLine().Shrink(0)
		}
		if r.previous != nil && !b.sheet && !selected && !highlighted {
			return
		}
		// The mark keeps its room in every branch's row, so the tags line up.
		ui.Row(c).Width(14).Shrink(0).Center().Children(func() {
			if selected {
				kit.AgentCheckIcon.StandardView(c, b.Palette.Accent).Shrink(0)
			} else if highlighted && !b.sheet {
				ui.Text(c, "↵").FontSize(kit.FontCaption).TextColor(b.Tones.Tertiary).SingleLine()
			}
		})
	})
	row.OnClick(func() { b.pick(c, r) })
}
