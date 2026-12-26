package sidebar

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

// WorkbenchHostChoice describes a connected host selectable for opening a remote workbench.
type WorkbenchHostChoice struct {
	ServerID string
	Label    string
}

// WorkbenchEntry describes an open independent directory or host workbench.
type WorkbenchEntry struct {
	Key           string
	Mode          string
	ServerID      string
	Title         string
	RootPath      string
	Active        bool
	Running       bool
	Unread        bool
	TerminalCount int
	HasRD         bool
	ChatOpen      bool
	HostOnline    bool
}

func (s *Controller) renderSidebarWorkbenchStrip(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
) {
	items := s.h.OpenWorkbenches()
	if len(items) == 0 {
		return
	}
	sideTones := kit.AgentSidebarTextTones(t, p)
	phoneRoot := s.h.UsesPhoneSessionRoot()
	rowH := float32(28)
	if phoneRoot {
		rowH = 34
	}
	ui.Column(c.Key("sidebar-wb-strip")).FillWidth().Padding(4, 2, 2, 2).Gap(3).Shrink(0).Children(func() {
		ui.Box(c).FillWidth().Height(0.5).Margin(0, 4, 2, 4).Background(p.Border.Alpha(0.55))
		ui.Row(c).FillWidth().Padding(0, 6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.WorkbenchStripHeading()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
				TextColor(sideTones.Section).SingleLine().Grow(1)
		})
		for _, item := range items {
			s.renderSidebarWorkbenchRow(c, p, sideTones, tx, item, rowH)
		}
	})
}

func (s *Controller) renderSidebarWorkbenchRow(
	c *ui.Context,
	p kit.Palette,
	sideTones kit.AgentSidebarTones,
	tx locales.Messages,
	it WorkbenchEntry,
	rowH float32,
) {
	statusCol := p.Muted
	badgeText := tx.WorkbenchStatusBackground()
	switch {
	case it.Running:
		statusCol = p.Accent
		badgeText = tx.WorkbenchStatusForeground()
		if !it.Active {
			badgeText = tx.WorkbenchStatusBackground()
		}
	case it.Active:
		statusCol = p.Success
		badgeText = tx.WorkbenchStatusForeground()
	}
	if it.TerminalCount > 0 && !it.Active {
		badgeText = fmt.Sprintf("%s · %d", badgeText, it.TerminalCount)
	}
	rowIcon := kit.AgentFolderIcon
	if it.Mode == kit.WorkbenchModeHost {
		rowIcon = kit.WSRemoteDesktopIcon
	}
	rowBg := p.SurfaceSubtle.Alpha(0.75)
	rowBorder := p.Border.Alpha(0.65)
	if it.Active {
		rowBg = p.AccentContainer.Alpha(0.35)
		rowBorder = p.Accent.Alpha(0.45)
	}
	ui.Row(c.Key("sidebar-wb-row-"+it.Key)).FillWidth().Height(rowH).Radius(8).
		Padding(0, 4).Gap(3).AlignItems(ui.Center).Background(rowBg).
		Border(0.5, rowBorder).Children(func() {
		focusBtn := ui.ButtonBase(c.Key("sidebar-wb-focus-"+it.Key)).Grow(1).MinWidth(0).Height(rowH-4).
			Padding(0, 5).Radius(6).AlignItems(ui.Center).
			Label(it.Title).Tooltip(kit.FirstNonEmptyString(it.RootPath, it.Title))
		if focusBtn.Hovered() {
			focusBtn.Background(p.Hover)
		}
		focusBtn.Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6.5, 6.5).Radius(3.25).Background(statusCol).Shrink(0)
				rowIcon.StandardView(c, sideTones.TitleRecede).Shrink(0)
				ui.Text(c, it.Title).Grow(1).MinWidth(0).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).
					TextColor(p.Text).SingleLine().Ellipsis("…")
				if it.Unread {
					ui.Box(c).Size(5.5, 5.5).Radius(2.75).Background(p.Accent).Shrink(0)
				}
				ui.Text(c, badgeText).FontSize(kit.FontMicro).TextColor(sideTones.Meta).SingleLine().Shrink(0)
			})
		})
		focusBtn.OnClick(func() {
			s.h.SetCompactSidebarOpen(false)
			s.h.FocusWorkbench(it.Key)
		})

		closeBtn := ui.ButtonBase(c.Key("sidebar-wb-close-"+it.Key)).Size(22, 22).Radius(6).Center().Shrink(0).
			Label(tx.WorkbenchClose()).Tooltip(tx.WorkbenchClose())
		closeFg := sideTones.TitleRecede
		if closeBtn.Hovered() {
			closeBtn.Background(p.DangerContainer)
			closeFg = p.Danger
		}
		closeBtn.Children(func() { kit.CloseIcon.StandardView(c, closeFg) })
		closeBtn.OnClick(func() { s.h.CloseWorkbench(it.Key) })
	})
}

func (s *Controller) renderSidebarOpenFolderButton(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	buttonSize, btnRadius float32,
	disableMotion bool,
	toneFn func(active bool) ui.Color,
) {
	if !s.h.IsDesktopPlatform() || s.h.UseTouchUI(c) {
		return
	}
	openFolderBtn := ui.ButtonBase(c.Key("sidebar-open-folder")).Size(buttonSize, buttonSize).MinWidth(0).Shrink(1).Radius(btnRadius).Center().
		Label(tx.WorkbenchOpenFolder()).Description(tx.WorkbenchOpenFolderTooltip())
	kit.TooltipBeside(c, openFolderBtn, tx.WorkbenchOpenFolderTooltip())
	if openFolderBtn.Pressed() {
		openFolderBtn.Background(p.Pressed)
	} else if kit.TouchHover(c, openFolderBtn) {
		openFolderBtn.Background(p.Hover)
	}
	kit.ApplyTouchPressScale(c, openFolderBtn, 0.92, disableMotion)
	openFolderBtn.Children(func() {
		kit.AgentFolderIcon.StandardView(c, toneFn(kit.TouchHover(c, openFolderBtn) || openFolderBtn.Pressed()))
	})
	remoteChoices := s.h.ConnectedRemoteHostsForWorkbench()
	openFolderBtn.OnClick(func() {
		s.h.SetCompactSidebarOpen(false)
		s.search.ProjectFilterOpen = false
		s.h.OpenFolderForWorkbench(kit.LocalServerID)
	})
	if len(remoteChoices) > 0 {
		s.h.AttachAdaptiveContextMenuLazy(c, p, openFolderBtn, "sidebar-open-folder-menu", tx.WorkbenchOpenFolder(), func() []kit.ActionSheetItem {
			folderIc := kit.AgentFolderIcon
			hostIc := kit.WSRemoteDesktopIcon
			items := []kit.ActionSheetItem{
				{
					Label: tx.WorkbenchOpenFolder(),
					Icon:  &folderIc,
					Run:   func() { s.h.OpenFolderForWorkbench(kit.LocalServerID) },
				},
			}
			for _, host := range remoteChoices {
				hc := host
				items = append(items, kit.ActionSheetItem{
					Label: hc.Label + " — " + tx.WorkbenchOpenFolder(),
					Icon:  &folderIc,
					Run:   func() { s.h.OpenFolderForWorkbench(hc.ServerID) },
				}, kit.ActionSheetItem{
					Label: hc.Label + " — " + tx.WorkbenchOpenHere(),
					Icon:  &hostIc,
					Run:   func() { s.h.OpenHostWorkbench(hc.ServerID, "") },
				})
			}
			return items
		})
	}
}

