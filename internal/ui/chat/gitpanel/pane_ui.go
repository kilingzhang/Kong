package gitpanel

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// sideBySideW is how wide a pane is that has its files beside the diff, not above
// it.
const sideBySideW = 720

// view is what the parts of a pane draw with.
type view struct {
	*Controller
	t       *ui.Theme
	p       kit.Palette
	tx      locales.Messages
	tones   kit.AgentTones
	surf    kit.AgentSurfaceSpec
	card    CardPalette
	mono    string
	blockID string
	gp      *Pane
	touch   bool // controls are made for fingers
	phone   bool
	still   bool // nothing moves
}

// RenderBlock draws the Git changes of the block blockID: what changed in all, the
// files, the diff of one of them, and the comments on it.
func (c *Controller) RenderBlock(t *ui.Theme, p kit.Palette, blockID string, paneW func() float32) {
	live.Sync(func() { c.follow(blockID) })
	tones := c.host.AgentChatTones(t, p)
	v := view{
		Controller: c, t: t, p: p, tx: c.host.Tx(), tones: tones, surf: c.host.AgentSurfaces(t, p), card: c.host.CardColors(t, p, tones),
		mono: c.host.MonoFontFamily(), blockID: blockID,
		touch: kit.UsesTouchControls(), phone: kit.IsPhoneWorkspace(), still: kit.MotionContextDisabled(),
	}
	col := ui.Column().Key("git-changes-"+blockID).Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0))
	kit.DimPane(col, 0.75)
	col.Children(func() {
		live.From(func() *Pane { return c.EnsurePane(blockID) }, func(gp *Pane) {
			v.gp = gp
			live.From(v.state, func(state string) { v.renderState(state, paneW) })
		})
		live.Show(func() bool { return !c.host.IsRightPanelSubBlock(blockID) }, func() {
			c.host.RenderSelectionOverlay(col, SelectionOverlayArgs{
				Theme: t, Palette: p, Tones: tones, Tx: v.tx, BlockID: blockID,
				SurfaceKey: func() string { return "changes-" + c.EnsurePane(blockID).SelectedPath },
			})
		})
	})
	c.renderReviewEditor(&v)
}

// state is what the pane has to show.
func (v *view) state() string {
	gp := v.gp
	switch {
	case gp.RootPath == "":
		return "no project"
	case gp.SummaryLoading && !gp.HasLoaded:
		return "loading"
	case gp.SummaryErr != "" && !gp.HasLoaded:
		return "failed"
	case !gp.Summary.IsRepo:
		return "no repository"
	}
	return "changes"
}

func (v *view) renderState(state string, paneW func() float32) {
	p, tx, gp := v.p, v.tx, v.gp
	failure := func() string { return pathfmt.ShortenHomeInText(gp.SummaryErr) }
	retry := func() { v.RefreshPane(v.blockID, true) }
	switch state {
	case "no project":
		kit.RenderFilePreviewEmptyCard(p, kit.DiffIcon, tx.GitChangesNoProject(), "", nil)
	case "loading":
		v.renderLoading("changes-loading-", 16, tx.GitChangesLoading(), kit.FontBody)
	case "failed":
		kit.RenderFilePreviewEmptyCard(p, kit.StatusErrorIcon, live.Read(failure), "", func() {
			kit.SettingsPrimaryButton("changes-summary-retry-"+v.blockID, p, tx.RemoteRetry()).OnClick(retry)
		})
	case "no repository":
		kit.RenderFilePreviewEmptyCard(p, kit.AgentBranchIcon, tx.WorkspaceNotGitRepo(), "", nil)
	default:
		live.Show(func() bool { return gp.SummaryErr != "" }, func() { v.renderFailure(failure, retry) })
		v.renderSummaryBar()
		live.Show(func() bool { return len(gp.Summary.Files) == 0 }, v.renderClean, func() {
			live.From(func() bool { return paneW() >= sideBySideW }, func(sideBySide bool) {
				if sideBySide {
					v.renderSideBySide()
				} else {
					v.renderStacked()
				}
			})
		})
	}
}

// renderLoading says what is loaded, once that lasts.
func (v *view) renderLoading(key string, spinner float32, label string, size float32) {
	kit.ShowLoadingLate(ui.Column().Key(key+v.blockID).Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(8))).Children(func() {
		kit.RenderPixelOrbitSpinner(spinner, v.t.Dark, v.p, v.still)
		ui.Text(label).Style(s.FontSize(size), s.TextColor(v.tones.Secondary))
	})
}

// renderFailure says over the changes known so far why looking again failed.
func (v *view) renderFailure(failure func() string, retry func()) {
	p, dark := v.p, v.t.Dark
	bg := v.surf.PopoverBg
	bg.A = 255
	bg = bg.Mix(p.Danger, kit.MapBoolFloat(dark, 0.11, 0.06))
	bg.A = 255
	ui.Row().Key("changes-summary-err-banner-"+v.blockID).Style(s.Width(s.Fill), s.MinHeight(kit.NoticeRowHeight()), s.Padding(4, 10, 4, 12), s.Gap(8), s.Align(s.Center), s.NoShrink(true),
		s.Background(bg), s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(p.Danger.Alpha(kit.MapBoolFloat(dark, 0.36, 0.30)))).Children(func() {
		kit.StatusErrorIcon.StandardView(p.Danger).Style(s.NoShrink(true))
		ui.Text(live.Of(failure)).Style(s.FontSize(kit.FontLabel), s.TextColor(p.DangerOnContainer), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
		kit.NoticeActionButton(kit.NoticeActionButtonOpts{
			Palette: p, CardBorder: v.tones.CardBorder, Key: "changes-summary-banner-retry-" + v.blockID,
			Label: v.tx.RemoteRetry(), Variant: kit.NoticeActionDangerTint, OnClick: retry,
		})
	})
}

func (v *view) renderClean() {
	ui.Column().Key("changes-clean-"+v.blockID).Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.Gap(8)).Children(func() {
		kit.StatusDoneIcon.StandardView(v.p.Success)
		ui.Text(v.tx.GitChangesCleanTitle()).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(v.p.Text))
		ui.Text(v.tx.GitChangesCleanDesc()).Style(s.FontSize(kit.FontLabel), s.TextColor(v.tones.Secondary), s.TextAlign(s.Center))
	})
}

// renderSummaryBar draws the bar at the top: what the changes are since, how many
// there are, and what to do with them.
func (v *view) renderSummaryBar() {
	p, tx, gp, blockID := v.p, v.tx, v.gp, v.blockID
	padY, padX, gap := float32(8), float32(12), float32(8)
	if v.touch && v.phone {
		padY, padX, gap = 7, 10, 6
	}
	count := func(text func() string, weight int, color s.Color) {
		ui.Text(live.Of(text)).Style(s.FontSize(kit.FontLabel), s.FontWeight(s.Weight(weight)), s.TextColor(color), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
	}
	ui.Row().Key("changes-bar-"+blockID).Style(s.Width(s.Fill), s.Padding(padY, padX), s.Gap(gap), s.Align(s.Center)).Children(func() {
		v.renderBasePicker()
		count(func() string { return tx.FilePreviewPatchFiles(gp.Summary.ChangedFiles) }, 400, v.tones.Secondary)
		count(func() string { return "+" + kit.FormatGitStatCount(gp.Summary.TotalAdditions) }, kit.WeightMedium, p.Success)
		count(func() string { return "-" + kit.FormatGitStatCount(gp.Summary.TotalDeletions) }, kit.WeightMedium, p.Danger)
		ui.Box().Style(s.Grow(1), s.MinWidth(0))
		live.Show(func() bool { return gp.SummaryLoading }, func() {
			kit.RenderPixelOrbitSpinner(12, v.t.Dark, p, v.still)
		})
		live.Show(func() bool { return v.phone || v.host.IsRightPanelSubBlock(blockID) }, func() {
			size := float32(22)
			if v.touch {
				size = 36
			}
			if v.touch && v.phone {
				size = 32
			}
			wraps := live.Of(func() bool { return gp.SoftWrap })
			wrap := v.iconButton("changes-rp-wrap-", tx.FilePreviewToggleWrap(), size, func() {
				kit.PlayTouchHapticSelection()
				gp.SoftWrap = !gp.SoftWrap
			})
			// Over its looks under the pointer.
			wrap.Style(s.When(wraps, s.Background(p.AccentContainer), s.Hover(s.Background(p.AccentContainer)), s.Pressed(s.Background(p.AccentContainer))))
			wrap.Children(func() {
				kit.WrapLinesIcon.ActionView(func() s.Color {
					if wraps() {
						return p.Accent
					}
					return v.tones.Secondary
				})
			})
			v.iconButton("changes-rp-ref-", tx.ExplorerRefresh(), size, func() {
				kit.PlayTouchHapticLight()
				v.RefreshPane(blockID, true)
			}).Children(func() { kit.RefreshIcon.ActionView(v.tones.Secondary) })
		})
		live.Show(func() bool { return len(gp.Summary.Files) > 0 || gp.Summary.Ahead > 0 }, func() {
			v.host.RenderSummaryActionButton(p, v.surf, tx, blockID)
		})
	})
	v.renderHairline(v.surf.HeaderHairline)
}

func (v *view) renderHairline(color s.Color) {
	if color.A > 0 {
		ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.NoShrink(true), s.Background(color))
	}
}

// iconButton is a square button of a bar; the caller puts its icon in.
func (v *view) iconButton(key, label string, size float32, action func()) ui.Element {
	btn := ui.ButtonBase().Key(key+v.blockID).Style(s.Width(size), s.Height(size), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		kit.Hovered(s.Background(v.p.Hover)), s.Pressed(s.Background(v.p.Pressed))).Label(label).Tooltip(label)
	kit.ApplyTouchPressScale(btn, 0.92, v.still)
	return btn.OnClick(action)
}

// baseChoice is something the changes can be compared with.
type baseChoice struct{ ref, label string }

// base is what the changes are compared with.
func (v *view) base() baseChoice {
	ref := v.gp.Summary.EffectiveBase
	if ref == "" {
		ref = baseRef(v.gp.BaseRef)
	}
	if ref == "HEAD" {
		return baseChoice{ref, v.tx.GitChangesBaseHead()}
	}
	return baseChoice{ref, ref}
}

// baseChoices are the last commit, the default branch and the local branches.
func (v *view) baseChoices() []baseChoice {
	choices, seen := []baseChoice{{"HEAD", v.tx.GitChangesBaseHead()}}, map[string]bool{"HEAD": true, "": true}
	add := func(ref string) {
		if !seen[ref] {
			seen[ref] = true
			choices = append(choices, baseChoice{ref, ref})
		}
	}
	add(v.gp.Summary.DefaultBranch)
	for _, br := range v.gp.Branches {
		if !br.Remote {
			add(br.Name)
		}
	}
	return choices
}

// renderBasePicker draws the button that names what the changes are compared
// with, and offers something else: in a menu, or a sheet on a phone.
func (v *view) renderBasePicker() {
	gp, blockID, surf := v.gp, v.blockID, v.surf
	now := live.Memo(v.base)
	title := func() string { return v.tx.GitChangesBasePrefix(now().label) }
	button := func(btn ui.Element) {
		btn.Label(title).Style(s.Align(s.Center), s.Shrink(1), s.MinWidth(0), s.Background(surf.SegmentTrackBg)).Children(func() {
			kit.AgentBranchIcon.StandardView(v.tones.Secondary).Style(s.NoShrink(true))
			ui.Text(title).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(v.p.Text), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
			kit.WSChevronDownIcon.StandardView(v.tones.Tertiary).Style(s.NoShrink(true))
		})
	}
	if v.phone {
		btn := ui.ButtonBase().Key("changes-base-sheet-btn-"+blockID).Role(ui.RolePopUpButton).
			Style(s.Height(kit.WorkspaceControlSize(28)), s.Padding(0, 10), s.Radius(8), s.Gap(5), s.Pressed(s.Background(v.p.Pressed)))
		button(btn)
		kit.ApplyTouchPressScale(btn, 0.96, v.still)
		btn.OnClick(func() {
			kit.PlayTouchHapticSelection()
			gp.baseSheetOpen = true
		})
		kit.PhonePopoverOrSheet(btn, kit.PhonePopoverSheetOpts{
			Key: "changes-base-sheet-" + blockID, Open: live.Field(func() *bool { return &gp.baseSheetOpen }), Title: live.Read(title), SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder,
		}, func(ui.Element, bool) { v.renderBaseSheet(now) })
		return
	}
	picked := ui.NewSignal("") // nothing chosen in the menu, which marks what is in use itself
	sel := ui.SelectBaseOpen(picked, kit.KeptOpen("changes-base-"+blockID))
	sel.Trigger.Style(s.Height(kit.WorkspaceControlSize(24)), s.Padding(0, 8), s.Radius(6), s.Gap(4), kit.Hovered(s.Background(v.p.Hover)), s.Pressed(s.Background(v.p.Pressed)))
	button(sel.Trigger)
	sel.Trigger.OnChange(func() {
		ref := picked.Peek()
		picked.Set("")
		v.compareWith(blockID, ref)
	})
	sel.Popup(func(panel ui.Element) {
		panel.Style(s.Padding(4), s.Radius(10), s.MinWidth(180), s.MaxHeight(260), s.Background(surf.PopoverBg), s.BorderWidth(1), s.BorderColor(surf.PopoverBorder),
			s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, 0.24)}))
		kit.ApplyAttachedPopoverMotion(panel)
		ui.ScrollView().Key("git-changes-base-popup-scroll").Style(s.Shrink(1), s.MinHeight(0)).Children(func() {
			live.Each(v.baseChoices, func(b baseChoice) string { return b.ref }, func(ref string, choice func() baseChoice) {
				label := live.Read(choice).label
				sel.Item(ref).Label(label).Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Height(kit.WorkspaceControlSize(26)), s.Padding(0, 12, 0, 10), s.Radius(5), s.Focused(s.Background(surf.RowSelected))).Children(func() {
					ui.Text(label).Style(s.FontSize(kit.FontLabel), s.TextColor(v.p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
					live.Show(func() bool { return now().ref == ref }, func() {
						kit.CheckIcon.StandardView(v.p.Accent).Style(s.NoShrink(true))
					})
				})
			})
		})
	}, ui.Placement{Side: ui.SideBottom, Align: s.Start, Offset: 4})
}

func (v *view) renderBaseSheet(now func() baseChoice) {
	ui.ScrollView().Key("changes-base-scroll-"+v.blockID).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(3), s.Padding(4, 0, 8, 0)).Children(func() {
			live.Each(v.baseChoices, func(b baseChoice) string { return b.ref }, func(ref string, choice func() baseChoice) {
				label := live.Read(choice).label
				active := live.Of(func() bool { return now().ref == ref })
				it := ui.ButtonBase().Key("changes-base-opt-"+v.blockID+"-"+ref).Label(label).AccessSelected(active).
					Style(s.Width(s.Fill), s.Height(44), s.Padding(0, 12), s.Radius(10), s.Gap(8), s.Align(s.Center), s.When(active, s.Background(v.surf.RowSelected)), s.Pressed(s.Background(v.p.Pressed)))
				kit.ApplyTouchPressScale(it, 0.98, v.still)
				it.Children(func() {
					kit.AgentBranchIcon.StandardView(v.tones.Secondary).Style(s.NoShrink(true))
					ui.Text(label).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightMedium), s.TextColor(v.p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
					live.Show(active, func() { kit.CheckIcon.StandardView(v.p.Accent).Style(s.NoShrink(true)) })
				})
				it.OnClick(func() {
					kit.PlayTouchHapticSelection()
					v.gp.baseSheetOpen = false
					v.compareWith(v.blockID, ref)
				})
			})
		})
	})
}
