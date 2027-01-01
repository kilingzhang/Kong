package settings

import (
	"runtime"
	"strconv"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// settingsPageShade is how dark the page is that Settings cover on a phone.
const settingsPageShade = float32(0.36)

// frame is Settings in one window: the list of settings and the page that is
// open, side by side, or one in the place of the other where there is no room
// for both.
type frame struct {
	*Controller
	p  kit.Palette
	m  kit.UIMetrics
	tx locales.Messages
	// over says that they lie over the main window, and not in one of their own.
	over bool

	sidebar, ground, card, search, selected style.Color
}

func (s *Controller) frame(p kit.Palette, m kit.UIMetrics, over bool) *frame {
	f := &frame{Controller: s, p: p, m: m, tx: s.host.Tx(), over: over}
	f.sidebar, f.ground, f.card, f.search, f.selected, _, _, _ = kit.AppSettingsSurfaces(kit.IsDark(), p)
	return f
}

// page is one page of Settings. It goes on showing what it is about while the
// user is already on another, as it leaves or lies beneath.
type page struct {
	*Controller
	at pageRef
	// target is the device whose settings these are (resolveTarget).
	target string
}

// current reports whether the user is on the page.
func (s *page) current() bool { return !s.Nav.ShowCategories && s.currentPage() == s.at }

// RenderView shows Settings in a window of their own.
func (s *Controller) RenderView() {
	t, p, m := s.host.WindowTheme()
	f := s.frame(p, m, false)
	ui.Current().Root().Style(style.Background(f.ground), style.Radius(m.WindowRadius))
	s.host.RegisterShortcuts()
	f.sideBySide()
	s.renderOverlays(p, false)
	s.host.RenderStandaloneChromeOverlays(t, p)
}

// RenderInWindow shows Settings over the main window while they are open: as a
// page of its own on a phone, and as a dialog elsewhere.
func (s *Controller) RenderInWindow(p kit.Palette) {
	_, density, _, _, _ := s.host.AppearanceMirrors()
	m := kit.Metrics(*density == 1)
	f := s.frame(p, m, true)
	open := live.Field(func() *bool { return &s.Window.InWindowOpen })
	if kit.IsPhoneWorkspace() {
		kit.PageDialog(open, kit.PageOpts{
			Title: f.tx.SettingsTitle(), Ground: f.ground, Shade: settingsPageShade, Shut: s.closeInWindow,
			// From a page a swipe goes back to the list.
			Only: func(_, _ float32) bool { return s.Nav.ShowCategories },
		}, func(ui.Element) {
			c := ui.Current()
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), live.Style(func() style.Attr {
				vp := s.host.Viewport()
				top := kit.PhoneTopSafeInset(vp, s.host.PlatformDesktop())
				if s.host.PlatformDesktop() {
					top = max(top, float32(c.TitleBar().Get().Height))
				}
				return style.Padding(top, vp.SafeRight, 0, vp.SafeLeft)
			})).Children(f.oneByOne)
		})
	} else {
		kit.Dialog(open, kit.DialogOpts{
			Key: "settings-in-window", Title: f.tx.SettingsTitle(), Width: 900, Radius: m.WindowRadius,
			Ground: f.ground, Edge: p.Border, Shade: .48, Shut: s.closeInWindow,
			Shadow: style.BoxShadow{Y: 20, Blur: 52, Color: style.RGBA(0, 0, 0, 0.30)},
		}, func(panel ui.Element, _ kit.DialogRoom) {
			panel.Style(style.Height(live.Of(func() float32 {
				vp := s.host.Viewport()
				return min(680, max(280, vp.WindowH-vp.SafeTop-vp.SafeBottom-24))
			})))
			live.Show(func() bool { return s.host.Viewport().UsableW < 680 }, f.oneByOne, func() {
				f.overHeader(pageRef{list: true})
				f.sideBySide()
			})
		})
	}
	live.Show(open.Get, func() { s.renderOverlays(p, true) })
}

// closeInWindow puts away Settings that lie over the main window.
func (s *Controller) closeInWindow() {
	s.Window.InWindowOpen = false
	s.host.CancelShortcutRecording()
	s.host.MarkVisibleActiveSessionRead()
}

// didNavigate is what comes after a step to another page.
func (s *Controller) didNavigate() {
	s.host.ShortcutSettingsDidNavigate()
	if !s.Nav.ShowCategories {
		s.RefreshActiveSettingsTargetData(false)
	}
}

func (s *Controller) stepHistory(delta int) {
	s.moveHistory(delta)
	s.didNavigate()
}

// goBack is what the Back button and a swipe do.
func (s *Controller) goBack() {
	kit.PlayTouchHapticLight()
	s.navigateUp()
	s.didNavigate()
}

func (f *frame) shortcuts() {
	ui.Shortcut(ui.Alt, ui.KeyLeft, func() { f.stepHistory(-1) })
	ui.Shortcut(ui.Alt, ui.KeyRight, func() { f.stepHistory(1) })
}

// sideBySide shows the list beside the open page.
func (f *frame) sideBySide() {
	f.shortcuts()
	ui.Row().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0), style.Align(style.Stretch)).Children(func() {
		f.list(false)
		ui.Box().Style(style.Width(1), style.NoShrink(true), style.Background(f.rule(.08)))
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Background(f.ground), style.Overflow(style.Clip)).Children(func() {
			f.header()
			ui.DynamicOn(live.Of(f.currentPage), func(at pageRef) { f.page(at, false) })
			f.problem(f.m.SettingsTitleRowHeight+1, 24)
		})
	})
}

// oneByOne shows the list or the open page, which comes in over it.
func (f *frame) oneByOne() {
	f.shortcuts()
	kit.SwipeLevels[pageRef]{
		At: func() pageRef {
			if f.Nav.ShowCategories {
				return pageRef{list: true}
			}
			return f.currentPage()
		},
		From: func(at pageRef) (pageRef, bool) {
			if at.list {
				return at, false
			}
			return f.pageAbove(at), true
		},
		Header: f.overHeader,
		Draw: func(at pageRef) {
			if at.list {
				f.list(true)
			} else {
				f.page(at, true)
			}
		},
		Back: f.goBack, Foot: live.Just(float32(0)), Ground: f.ground,
	}.Show()
	f.problem(f.overHeaderHeight()+8.5, 16)
}

// rule is the color of a line between two parts, as strong as alpha says.
func (f *frame) rule(alpha float32) style.Color {
	if kit.HighContrast() {
		return f.p.Border
	}
	return f.p.Text.Alpha(alpha)
}

// page shows what is on a page, which scrolls.
func (f *frame) page(at pageRef, alone bool) {
	ui.DynamicOn(live.Of(func() string { return f.resolveTarget(at.target) }), func(target string) {
		room := style.Padding(18, 24, 34, 24)
		if alone {
			room = style.Of(style.Padding(18, 16, 0, 16), style.PaddingBottom(live.Of(func() float32 {
				vp := f.host.Viewport()
				if vp.KeyboardOpen {
					return max(34, vp.SafeBottom+20)
				}
				return max(34, vp.HWBottom+2)
			})))
		}
		ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).TrackScroll(f.scrollOf(at)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), room, style.Align(style.Center)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.MaxWidth(680)).Children(func() {
					(&page{Controller: f.Controller, at: at, target: target}).render(f.p, f.card)
				})
			})
		})
	})
}

func (s *page) render(p kit.Palette, card style.Color) {
	switch s.at.category() {
	case "general":
		s.generalSettings(p, card)
	case "appearance":
		s.appearanceSettings(p, card)
	case "bots":
		s.botsSettings(p, card)
	case "agents":
		s.agentsSettings(p, card)
	case "sessions":
		s.sessionsSettings(p, card)
	case "scheduled_tasks":
		s.scheduledTasksSettings(p, card)
	case "tools":
		s.toolsSettings(p, card)
	case "devices":
		s.host.RenderDevicesCategory(p, card, s.at.subpage)
	case "advanced":
		s.advancedSettings(p, card)
	}
}

func (s *Controller) renderOverlays(p kit.Palette, over bool) {
	s.host.RenderSettingsOverlaysExtra(p, over)
	s.uninstallConfirmation(p)
	s.renderThemeEditorDialog(p)
	if s.schedulesInSettings() {
		s.scheduledTasksOverlays(p)
	}
	s.resetConfirmation(p)
	s.archiveDeleteConfirmation(p)
	s.archiveRestoreConfirmation(p)
	s.importMemoryDialog(p)
}

// openCategory opens the category at index from the list.
func (s *Controller) openCategory(index int) {
	kit.PlayTouchHapticSelection()
	s.Navigate(index)
	s.Nav.ShowCategories = false
	s.didNavigate()
	if Categories[index].ID == "agents" {
		if target := s.EffectiveSettingsTarget(); s.host.HasControlBackendFor(target) {
			s.AutoCheckCLIRuntimesForServerAsync(target)
		}
	}
}

// foundCategories are the places in Categories of those the search finds.
func (s *Controller) foundCategories(tx locales.Messages) []int {
	var found []int
	for i, category := range Categories {
		if s.Matches(category, tx) {
			found = append(found, i)
		}
	}
	return found
}

// list is the list of settings, with a search box over it. alone says that it
// has the whole width, in the place of the pages.
func (f *frame) list(alone bool) {
	side := ui.Column().Style(style.Width(SidebarWidth), style.NoShrink(true), style.Background(f.sidebar))
	room := style.Padding(4, 10, 14, 10)
	if alone {
		side = side.Style(style.Width(style.Fill), style.Grow(1), style.NoShrink(false), style.MinHeight(0), style.Background(f.ground))
		room = style.Of(style.Padding(8, 16, 0, 16), style.PaddingBottom(live.Of(func() float32 {
			vp := f.host.Viewport()
			if vp.KeyboardOpen {
				return max(20, vp.SafeBottom+14)
			}
			return max(20, vp.HWBottom)
		})))
	}
	side.Children(func() {
		f.searchBox(alone)
		found := live.Memo(func() []int { return f.foundCategories(f.tx) })
		ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).TrackScroll(&f.Nav.ListScroll).Children(func() {
			rows := ui.Column().Style(style.Width(style.Fill), room, style.Gap(2)).Role(ui.RoleTabList).Label(f.tx.SettingsCategoriesLabel())
			if alone {
				rows.Style(style.Gap(live.Of(func() float32 {
					if f.Nav.Query == "" {
						return 12
					}
					return 2
				})))
			}
			rows.Children(func() {
				live.Show(func() bool { return len(found()) == 0 }, func() {
					ui.Text(f.tx.SettingsNoMatches()).Style(style.FontSize(kit.FontLabel), style.TextColor(f.p.Muted), style.Padding(12, 4))
				})
				if alone {
					f.groups(found)
					return
				}
				live.Each(found, func(i int) int { return i }, func(i int, _ func() int) {
					row := f.category(i, false)
					if Categories[i].GapBefore {
						row.Style(style.MarginTop(live.Of(func() float32 {
							if f.Nav.Query == "" {
								return 12
							}
							return 0
						})))
					}
				})
			})
		})
	})
}

// groups are the settings that are found, each group of them on a card.
func (f *frame) groups(found func() []int) {
	groups := live.Memo(func() [][]int {
		var groups [][]int
		for _, i := range found() {
			if len(groups) == 0 || f.Nav.Query == "" && Categories[i].GapBefore {
				groups = append(groups, nil)
			}
			groups[len(groups)-1] = append(groups[len(groups)-1], i)
		}
		return groups
	})
	live.Each(groups, func(g []int) int { return g[0] }, func(first int, group func() []int) {
		ui.Column().Key("settings-cat-grp-"+strconv.Itoa(first)).Style(style.Width(style.Fill), style.Radius(12), style.Overflow(style.Clip),
			style.Background(f.card), style.BorderWidth(0.5), style.BorderColor(f.p.Border.Alpha(0.65))).Children(func() {
			live.Each(group, func(i int) int { return i }, func(i int, _ func() int) {
				live.Show(func() bool { return group()[0] != i }, func() {
					ui.Box().Style(style.Height(0.5), style.MarginLeft(52), style.Background(f.p.Border.Alpha(0.55)))
				})
				f.category(i, true)
			})
		})
	})
}

type settingsCategoryMatchKey struct{}

func (f *frame) category(index int, alone bool) ui.Element {
	p, category := f.p, Categories[index]
	title := categoryTitle(f.tx, category.ID)
	high, side, radius, icon := f.m.SettingsCategoryRow, float32(10), float32(8), float32(22)
	if alone {
		side, radius, icon = 14, 0, 26
	}
	if alone || kit.UsesTouchControls() {
		high = max(high, 48)
	}
	open := live.Of(func() bool { return !alone && f.highlightedCategory() == index })
	row := ui.ButtonBase().Key(category.ID).Label(title).Role(ui.RoleTab).AccessSelected(open).
		Style(style.Width(style.Fill), style.MinHeight(high), style.Padding(6, side), style.Radius(radius), style.Gap(12), style.Justify(style.Start),
			kit.Hovered(style.Background(p.Hover)), style.Pressed(style.Background(p.Pressed)), kit.Holds(open, style.Background(style.Transparent)))
	kit.ApplyHoverColorTransition(row)
	kit.ApplyTouchPressScale(row, 0.985, kit.MotionContextDisabled())
	weight := style.FontWeight(live.Of(func() style.Weight {
		if open() {
			return kit.WeightStrong
		}
		return kit.WeightRegular
	}))
	if alone {
		weight = style.FontWeight(kit.WeightMedium)
	}
	kit.HoldSelection(row, func() {
		ui.Show(open, func() {
			glide := ui.Box().Style(style.Position(style.Absolute), style.Insets(0), style.Radius(radius), style.Background(f.selected)).IgnoreInput(true)
			kit.ApplySharedSelectionMatch(glide, settingsCategoryMatchKey{})
		})
		categoryIcon(category, icon)
		ui.Text(title).Style(style.FontSize(kit.FontBody), weight, style.TextColor(p.Text), style.SingleLine(true), style.Grow(1))
		if category.ID == "devices" {
			// Devices always opens on this device's list.
			kit.RenderStatusDot(6, live.Of(func() style.Color {
				if f.host.PlatformDesktop() || f.host.HasIngressGatewayTarget() {
					return f.deviceDotColor(p, kit.LocalServerID)
				}
				return p.Muted.Alpha(.45)
			}))
		}
		if alone {
			kit.ForwardIcon.StandardView(p.Muted.Alpha(0.7))
		}
	})
	return row.OnClick(func() { f.openCategory(index) })
}

func (f *frame) searchBox(alone bool) {
	p, tx := f.p, f.tx
	top := ui.Box().Style(style.NoShrink(true))
	switch {
	case !f.over:
		top.DragWindow().Style(style.Height(live.Of(func() float32 {
			if runtime.GOOS != "darwin" && ui.Current().TitleBar().Get().Left == 0 {
				return 14
			}
			return 46
		})))
	case alone:
		top.Style(style.Height(12))
	default:
		top.Style(style.Height(13))
	}
	margin, side, radius, font := style.Margin(2, 12, 8, 12), float32(9), float32(8), kit.FontBody
	if alone {
		margin, side, radius = style.Margin(0, 16, 8, 16), 11, 10
		if kit.UsesTouchControls() {
			font = kit.FontReading
		}
	}
	box := ui.Row().Style(style.Height(kit.WorkspaceControlSize(f.m.SettingsSearchHeight)), margin, style.Padding(0, side), style.Gap(6), style.Radius(radius),
		style.NoShrink(true), style.Background(f.search), style.BorderWidth(1), style.BorderColor(p.Text.Alpha(.09)))
	kit.ApplyHoverColorTransition(box)
	box.Children(func() {
		kit.SearchIcon.StandardView(p.Muted)
		in := ui.TextInputBase(live.Field(func() *string { return &f.Nav.Query })).Placeholder(tx.SettingsSearchPlaceholder()).OnSubmit(func() {
			if found := f.foundCategories(tx); len(found) > 0 {
				f.openCategory(found[0])
			}
		})
		in.Label(tx.SettingsSearchPlaceholder()).Style(style.Grow(1), style.MinWidth(0), style.FontSize(font), style.TextColor(p.Text), style.PlaceholderColor(p.Muted))
		box.Style(kit.Holds(in.Focused, style.BorderColor(p.Accent.Alpha(.55))))
		ui.Shortcut(ui.Cmd, ui.KeyF, func() { in.Focus() })
		live.Show(func() bool { return f.Nav.Query != "" }, func() {
			size := kit.WorkspaceControlSize(18)
			out := ui.ButtonBase().Label(tx.SettingsClearSearch()).Style(style.Width(size), style.Height(size), style.Radius(9), style.NoShrink(true),
				kit.Hovered(style.Background(p.Hover)), style.Pressed(style.Background(p.Pressed)),
				kit.ComesAndGoes(ui.Animation{Duration: 115 * time.Millisecond, Ease: kit.MotionEaseOut}, 90*time.Millisecond),
				style.Enter(style.Scale(.8), style.Opacity(0)), style.Exit(style.Scale(.8), style.Opacity(0)))
			out.Children(func() { kit.CloseIcon.StandardView(p.Muted) })
			out.OnClick(func() {
				kit.PlayTouchHapticLight()
				f.Nav.Query = ""
				in.Focus()
			})
		})
	})
}

// header is the row over the open page that stands beside the list: where the
// user is, and the way back and forward.
func (f *frame) header() {
	p, tx := f.p, f.tx
	c := ui.Current()
	header := ui.Row().Style(style.Width(style.Fill), style.Height(f.m.SettingsTitleRowHeight), style.NoShrink(true), style.Padding(0, 24), style.Gap(12))
	if !f.over {
		header.DragWindow().Style(style.PaddingRight(func() float32 {
			if right := float32(c.TitleBar().Get().Right); right > 0 {
				return max(24, right+12)
			}
			return 24
		}))
	}
	header.Children(func() {
		ui.Row().Style(style.Width(55), style.Height(26), style.Radius(7), style.NoShrink(true), style.Background(f.card), style.BorderWidth(1), style.BorderColor(p.Text.Alpha(.10))).Children(func() {
			kit.SettingsHistoryButton(kit.SettingsHistoryBtnOpts{Key: "history-back", Label: tx.SettingsBack(), Icon: kit.BackIcon, Palette: p,
				Disabled: live.Of(func() bool { return f.Nav.Position == 0 }), Action: func() { f.stepHistory(-1) }})
			ui.Box().Style(style.Width(1), style.Height(12), style.Background(p.Text.Alpha(.10)))
			kit.SettingsHistoryButton(kit.SettingsHistoryBtnOpts{Key: "history-forward", Label: tx.SettingsForward(), Icon: kit.ForwardIcon, Palette: p,
				Disabled: live.Of(func() bool { return f.Nav.Position+1 >= len(f.Nav.History) }), Action: func() { f.stepHistory(1) }})
		})
		ui.Row().Style(style.Gap(4), style.Shrink(1), style.MinWidth(0)).Children(func() {
			live.Each(func() []headerCrumb { return f.headerPath(tx, f.currentPage()) }, func(cr headerCrumb) string { return cr.key }, func(_ string, now func() headerCrumb) {
				live.From(now, f.crumb)
			})
			ui.Text(live.Of(func() string { return f.pageTitle(tx, f.currentPage()) })).
				Style(style.FontSize(kit.FontHeading), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text), style.SingleLine(true), style.NoShrink(true))
		})
		ui.Box().Style(style.Grow(1))
		live.Show(func() bool { at := f.currentPage(); return at.category() == "general" && at.subpage == "shortcuts" }, f.host.ShortcutConfigurationMenu)
	})
	ui.Box().Style(style.Height(1), style.Width(style.Fill), style.NoShrink(true), style.Background(f.rule(.065)))
}

// headerCrumb is one step of the path before the page title.
type headerCrumb struct {
	key, title string
	// device is the one a device's step stands for, which shows a menu of the
	// devices. The others go to a page.
	device string
	to     pageRef
}

// headerPath is the path before the page title: Devices › {device} first
// when the page is on a device path, then the category and the page above
// for a subpage.
func (s *Controller) headerPath(tx locales.Messages, at pageRef) []headerCrumb {
	var out []headerCrumb
	step := func(key string, to pageRef) {
		out = append(out, headerCrumb{key: key, title: s.pageTitle(tx, to), to: to})
	}
	if device, ok := s.shownDevice(at); ok {
		step("devices", pageRef{index: CategoryIndex("devices")})
		out = append(out, headerCrumb{key: "device", title: s.deviceName(tx, device), device: device})
	}
	if at.subpage == "" {
		return out
	}
	step("parent-"+at.category(), pageRef{index: at.index, target: at.target})
	if parent := subpageParent(at.subpage); parent != "" {
		step("sub-"+parent, pageRef{index: at.index, subpage: parent, target: at.target})
	}
	return out
}

func (f *frame) crumb(cr headerCrumb) {
	p := f.p
	btn := ui.ButtonBase().Label(cr.title).Style(style.Height(26), style.Padding(0, 6), style.Radius(6), style.Gap(6), style.NoShrink(true), kit.Hovered(style.Background(p.Hover)))
	kit.ApplyHoverColorTransition(btn)
	word := style.Of(style.FontSize(kit.FontReading), style.TextColor(p.Muted), style.SingleLine(true))
	btn.Children(func() {
		if cr.device == "" {
			ui.Text(cr.title).Style(word, style.NoShrink(true))
			return
		}
		kit.RenderStatusDot(6, live.Of(func() style.Color { return f.deviceDotColor(p, cr.device) }))
		ui.Text(cr.title).Style(word, style.MaxWidth(180), style.Shrink(1), style.MinWidth(0))
		kit.ChevronUpDown.StandardView(p.Muted.Alpha(.7)).Style(style.NoShrink(true))
	})
	if cr.device != "" {
		btn.Style(style.NoShrink(false), style.Shrink(1), style.MinWidth(0)).
			PopoverMenuButton(func(m *ui.Menu) { f.deviceMenu(m, cr.device) }, kit.SettingsMenuLook(p))
	} else {
		btn.OnClick(func() {
			f.goTo(cr.to)
			f.didNavigate()
		})
	}
	kit.ForwardIcon.StandardView(p.Muted.Alpha(.55))
}

// deviceMenu fills the menu of the path's device step: the devices to show
// this page for, and the page of current.
func (f *frame) deviceMenu(m *ui.Menu, current string) {
	for _, dev := range f.host.ReachableDevices(f.tx, f.p) {
		on := dev.ServerID == current
		// Another device's settings are read from it, so it has to be
		// online; this device's are always here.
		offline := !on && !dev.Online && dev.ServerID != kit.LocalServerID
		item := m.Item(dev.Name).ID(dev.ServerID).Checked(on).Disabled(offline).
			Trailing(kit.FirstNonEmptyString(dev.Badge, dev.Status)).
			Content(func(ui.MenuItemContent) {
				ui.Row().Style(style.Gap(8), style.MinWidth(0)).Children(func() {
					kit.RenderStatusDot(6, dev.Dot)
					ui.Text(dev.Name).Style(style.SingleLine(true), style.Shrink(1), style.MinWidth(0))
				})
			})
		if offline {
			item.Tooltip(f.tx.DevicesSettingsWhenOnline(dev.Name))
		}
		item.OnClick(func() {
			if on {
				return
			}
			kit.PlayTouchHapticSelection()
			f.switchPathDevice(dev.ServerID)
			f.host.ShortcutSettingsDidNavigate()
			f.RefreshActiveSettingsTargetData(true)
		})
	}
	m.Separator()
	m.Item(f.tx.ChatDevicePage()).ID("device-page").OnClick(func() {
		f.openDevicePage(current)
		f.host.ShortcutSettingsDidNavigate()
	})
}

// overHeaderHeight is how high the header is of Settings over the main window.
func (f *frame) overHeaderHeight() float32 {
	high := kit.WorkspaceControlSize(44)
	switch {
	case kit.IsPhoneWorkspace():
		return max(high, 54)
	case kit.UsesTouchControls():
		return max(high, 52)
	}
	return high
}

// overHeader is the header of Settings over the main window: the name of what
// shows beneath, the way back from a page, and Done.
func (f *frame) overHeader(at pageRef) {
	p, tx, high := f.p, f.tx, f.overHeaderHeight()
	left := float32(10)
	if at.list {
		left = 16
	}
	title := style.Of(style.FontSize(kit.FontTitle), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text), style.SingleLine(true))
	ui.Row().Style(style.Width(style.Fill), style.Height(high), style.NoShrink(true), style.Padding(0, 16, 0, left), style.Gap(8)).Children(func() {
		if at.list {
			ui.Text(tx.SettingsTitle()).Style(title, style.Grow(1), style.MinWidth(0))
		} else {
			f.backButton(at)
			name := live.Of(func() string { return f.pageTitle(tx, at) })
			// Names whose settings these are, unless the Back button already does.
			whose := live.Of(func() string {
				device, ok := f.shownDevice(at)
				if _, fromPage := f.pathDevice(at); !ok || fromPage && at.subpage == "" {
					return ""
				}
				return f.deviceName(tx, device)
			})
			top := ui.ButtonBase().Label(name).TabStop(false).FocusRing(false).
				Style(style.Direction(style.Vertical), style.Grow(1), style.Basis(0), style.MinWidth(0), style.Height(high))
			kit.ApplyTouchPressScale(top, 0.97, kit.MotionContextDisabled())
			top.Children(func() {
				ui.Text(name).Style(title, style.MaxWidth(style.Percent(100)))
				live.Show(func() bool { return whose() != "" }, func() {
					ui.Text(whose).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.SingleLine(true), style.MaxWidth(style.Percent(100)))
				})
			})
			kit.BindTouchClick(top, func() {
				if scroll := f.scrollOf(at); scroll.Y() > 1 {
					kit.PlayTouchHapticLight()
					kit.GlideToTop(scroll)
				}
			})
		}
		kit.SettingsHeaderActionButton("settings-done", p, tx.SettingsDone()).OnClick(f.closeInWindow)
	})
	ui.Box().Style(style.Width(style.Fill), style.Height(0.5), style.NoShrink(true), style.Background(p.Border))
}

// backButton leads from the page at to the one above, and names that.
func (f *frame) backButton(at pageRef) {
	p, tx := f.p, f.tx
	back := ui.ButtonBase().Key("settings-stack-back").Label(tx.NavBack()).Style(style.MinHeight(kit.WorkspaceControlSize(36)), style.NoShrink(true))
	over, down := kit.Over(back), kit.Down(back)
	back.Children(func() {
		pill := ui.Row().Style(style.Height(32), style.Padding(0, 10, 0, 6), style.Radius(16), style.Gap(4), style.Dynamic(func() style.Attr {
			switch {
			case down():
				return style.Background(p.Pressed)
			case over():
				return style.Background(p.Hover)
			}
			return style.Attr{}
		}))
		kit.ApplyInteractivePressScaleTarget(back, pill, kit.DesktopPressScaleFromTouch(0.94), 0.94, kit.MotionContextDisabled())
		pill.Children(func() {
			kit.NavBackIcon.StandardView(p.Accent)
			ui.Text(live.Of(func() string {
				above := f.pageAbove(at)
				if device, ok := f.pathDevice(at); ok && at.subpage == "" {
					return f.deviceName(tx, device)
				}
				return f.pageTitle(tx, above)
			})).Style(style.FontSize(kit.FontReading), style.FontWeight(kit.WeightMedium), style.TextColor(p.Accent), style.SingleLine(true), style.MaxWidth(110))
		})
	})
	kit.BindTouchClick(back, f.goBack)
}

// problem says over the page what went wrong with a setting.
func (f *frame) problem(top, side float32) {
	p, tx := f.p, f.tx
	text := live.Of(func() string { return pathfmt.ShortenHomeInText(f.host.SettingsErrorText(tx)) })
	live.Show(func() bool { return text() != "" }, func() {
		ui.Row().Style(style.Position(style.Absolute), style.Left(0), style.Right(0), style.Top(top), style.ZIndex(30), style.Justify(style.Center), style.Padding(8, side),
			kit.ComesAndGoes(ui.Animation{Duration: 175 * time.Millisecond, Ease: kit.MotionEaseOut}, 120*time.Millisecond),
			style.Enter(style.Y(-10), style.Scale(.98), style.Opacity(0)), style.Exit(style.Y(-8), style.Opacity(0))).PassThrough(true).Children(func() {
			ui.Row().Key("settings-error-banner").Style(style.Width(style.Fill), style.MaxWidth(680), style.Padding(8, 12), style.Radius(9), style.Gap(8),
				style.Background(f.card), style.BorderWidth(1), style.BorderColor(p.Danger.Alpha(.32)), style.Shadow(style.BoxShadow{Y: 6, Blur: 18, Color: style.RGBA(0, 0, 0, 0.12)})).Children(func() {
				ui.Text(text).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Danger), style.Grow(1), style.MinWidth(0)).Selectable()
				size := kit.WorkspaceControlSize(20)
				out := ui.ButtonBase().Label(tx.NotifDismiss()).Tooltip(tx.NotifDismiss()).Style(style.Width(size), style.Height(size), style.Radius(7), style.NoShrink(true),
					kit.Hovered(style.Background(p.Hover)), style.Pressed(style.Background(p.Pressed)))
				kit.ApplyTouchPressScale(out, 0.92, kit.MotionContextDisabled())
				out.Children(func() { kit.CloseIcon.StandardView(p.Danger) })
				kit.BindTouchClick(out, func() {
					kit.PlayTouchHapticLight()
					f.host.ClearSettingsError()
				})
			})
		})
	})
}
