package kit

import (
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
	"kong/locales"
)

// PhoneRootTab selects the active top-level phone home tab in the bottom dock,
// which shows them in its own order.
type PhoneRootTab uint8

const (
	// PhoneTabSessions is the zero value: the phone's home opens on it.
	PhoneTabSessions PhoneRootTab = iota
	PhoneTabBots
	PhoneTabTasks
	PhoneTabUsage
)

// PhoneModalKind identifies mutually exclusive phone modal sheets.
type PhoneModalKind uint8

const (
	PhoneModalNone PhoneModalKind = iota
	PhoneModalNewTask
)

// PhoneSessionPage is one of the pages of the phone's Sessions tab, in the
// order they stand beside each other.
type PhoneSessionPage uint8

const (
	// PhonePagePulse is the zero value: the tab opens on it.
	PhonePagePulse PhoneSessionPage = iota
	PhonePageAll
	PhonePageSettled
	PhonePageCount
)

// MobileApprovalCardItem summarizes one pending approval request across connected hosts for its card on Pulse.
type MobileApprovalCardItem struct {
	SessionID    string
	SessionTitle string
	HostLabel    string
	Branch       string
	IsWorktree   bool
	Engine       string
	RequestID    string
	Kind         string
	// Asks says that it waits for an answer, not for a yes or no.
	Asks           bool
	Title          string
	Summary        string
	CommandPreview string
	RiskDanger     bool
	QueueLen       int
}

// MobileResidentRDInfo mirrors an open remote desktop session for its card on Pulse without lateral imports.
type MobileResidentRDInfo struct {
	Key              string
	HostID           string
	Label            string
	Phase            string
	Tier             string
	Controlling      bool
	Active           bool
	PiP              bool
	ReconnectAttempt int
}

const (
	PhoneTopBarRowHeight float32 = 44
	// PhoneCardRadius follows the DESIGN.md Fibonacci 13pt card radius across all phone tabs.
	PhoneCardRadius float32 = 13
	// PhoneTopBarActionGap spaces adjacent top-bar glass controls across all phone home tabs.
	PhoneTopBarActionGap float32 = 8
	// PhoneTopBarActionRightBleed keeps top-bar glass pills flush with the 14pt card edge below.
	PhoneTopBarActionRightBleed float32 = 0
	PhoneDockHeight             float32 = 52
	// PhoneDockCompactHeight is the home dock on a short (landscape)
	// phone, where icons sit beside their labels as in iOS's compact tab
	// bar so the list keeps its height.
	PhoneDockCompactHeight float32 = 40
	// PhoneDockCompactMaxWidth caps the landscape tab pill so the five tabs
	// keep their icon beside the label without stretching across a wide
	// phone in landscape.
	PhoneDockCompactMaxWidth float32 = 572
)

// PhonePageCanvas returns the recessed iOS insetGrouped page backdrop behind
// elevated phone cards so cards carry clear physical depth instead of sitting
// flat on a near-identical canvas.
func PhonePageCanvas(dark bool, p Palette) s.Color {
	if dark {
		bg := p.Canvas
		bg.A = 255
		return bg
	}
	bg := p.SurfaceSubtle
	if bg.A == 0 || bg == p.SurfaceRaised || bg == p.Canvas {
		bg = p.Canvas.Mix(p.Text, 0.045)
	}
	bg.A = 255
	return bg
}

// PhoneCardSurface returns the shared frosted card fill and luminous 0.5pt rim
// for the cards of every phone home tab.
func PhoneCardSurface(dark bool, p Palette) (bg, border s.Color) {
	bg = p.SurfaceRaised
	if !dark {
		if bg.A == 0 {
			bg = s.Hex("#ffffff")
		}
		// Translucent frosted white card lets the soft ambient backdrop breathe
		// subtly through while keeping text razor-sharp and zero-pass at 120Hz.
		return bg.Alpha(0.78), s.RGBA(255, 255, 255, 0.88)
	}
	if bg.A == 0 {
		bg = p.SurfaceSubtle
	}
	return bg.Alpha(0.72), s.RGBA(255, 255, 255, 0.13)
}

// PhoneCardOpaqueSurface returns the fully opaque (A=255) visual match for a
// phone card over PhonePageCanvas, used by sliding swipe rows so underlying
// action tiles never bleed through.
func PhoneCardOpaqueSurface(dark bool, p Palette) s.Color {
	cardBg, _ := PhoneCardSurface(dark, p)
	canvas := PhonePageCanvas(dark, p)
	alpha := float32(cardBg.A) / 255
	out := canvas.Mix(s.RGB(cardBg.R, cardBg.G, cardBg.B), alpha)
	out.A = 255
	return out
}

// PhoneCardPressedSurface returns an opaque pressed card fill so pressed or
// swiped phone cards never become translucent and bleed underlying layers.
func PhoneCardPressedSurface(dark bool, p Palette) s.Color {
	cardBg := PhoneCardOpaqueSurface(dark, p)
	var out s.Color
	if dark {
		out = cardBg.Mix(s.Hex("#ffffff"), 0.09)
	} else {
		out = cardBg.Mix(p.Text, 0.055)
	}
	out.A = 255
	return out
}

// ApplyPhoneCardElevation adds a restrained iOS ambient shadow to elevated phone
// cards in light mode so frosted cards float crisply above the mist backdrop.
func ApplyPhoneCardElevation(el ui.Element, dark bool) {
	if dark {
		el.Style(s.Shadow(s.BoxShadow{X: 0, Y: 2, Blur: 10, Spread: 0, Color: s.RGBA(0, 0, 0, 0.22)}))
		return
	}
	el.Style(s.Shadow(s.BoxShadow{X: 0, Y: 2, Blur: 10, Spread: 0, Color: s.RGBA(20, 26, 48, 0.055)}))
}

// PhoneHomeTopBarScrollHairline is the thin line under the top bar of a phone's
// home tab once what is under it is scrolled.
func PhoneHomeTopBarScrollHairline(p Palette) ui.Element {
	return ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0), s.Height(0.5), s.Background(p.Border.Alpha(0.65))).IgnoreInput(true)
}

// PhoneHomeTopBarTitleOpts is the mark and the title of a phone's home tab.
type PhoneHomeTopBarTitleOpts struct {
	Key     string
	Title   string
	Theme   *ui.Theme
	Palette Palette
	// Running tells whether anything works, which the mark shows.
	Running       func() bool
	DisableMotion bool
	Height        float32
	OnClick       func()
}

// PhoneHomeTopBarTitle is Kong's mark beside the title of a phone's home tab.
func PhoneHomeTopBarTitle(opts PhoneHomeTopBarTitleOpts) ui.Element {
	inner := func() {
		RenderPixelKongMark(18, opts.Theme.Dark, opts.Palette, opts.Running, opts.DisableMotion)
		ui.Text(opts.Title).Style(s.FontSize(phoneTopBarTitleSize()), s.FontWeight(s.Weight(WeightStrong)), s.TextColor(opts.Palette.Text), s.SingleLine(true))
	}
	if opts.OnClick == nil {
		return ui.Row().Key(opts.Key).Style(s.Gap(8), s.Align(s.Center)).Children(inner)
	}
	if opts.Height <= 0 {
		opts.Height = PhoneTopBarRowHeight
	}
	btn := ui.ButtonBase().Key(opts.Key).Style(s.Height(opts.Height), s.Padding(0, 6, 0, 0), s.Radius(8), s.Align(s.Center)).
		TabStop(false).FocusRing(false).Label(opts.Title).OnClick(opts.OnClick)
	return btn.Children(func() {
		vis := ui.Row().Style(s.Gap(8), s.Align(s.Center))
		ApplyTouchPressScaleTarget(btn, vis, 0.95, opts.DisableMotion)
		vis.Children(inner)
	})
}

// PhoneHomeTopBarPage is one of the pages of a phone home tab that has
// several.
type PhoneHomeTopBarPage struct {
	Title string
	// On tells whether this page shows. OnClick turns to it, or leads back to its
	// top.
	On      func() bool
	OnClick func()
}

// PhoneHomeTopBarPages renders the brand mark and, in place of the one title,
// the names of a tab's pages in their order: the one that shows as the title,
// the others quieter. Title and OnClick of opts are not used.
func PhoneHomeTopBarPages(opts PhoneHomeTopBarTitleOpts, pages []PhoneHomeTopBarPage) ui.Element {
	if opts.Height <= 0 {
		opts.Height = PhoneTopBarRowHeight
	}
	// The names come before the gaps to the buttons, and before the mark.
	size, mark, left := phoneTopBarTitleSize(), !ScaledUpPhone(), float32(0)
	if !mark {
		left = -4
	}
	return ui.Row().Key(opts.Key).Style(s.Gap(4), s.Align(s.Center), s.Shrink(1), s.MinWidth(0), s.Margin(0, -10, 0, left)).Children(func() {
		if mark {
			RenderPixelKongMark(18, opts.Theme.Dark, opts.Palette, opts.Running, opts.DisableMotion).Style(s.NoShrink(true))
		}
		for i, page := range pages {
			on := live.Of(page.On)
			btn := ui.ButtonBase().Key(i).Style(s.Height(opts.Height), s.Padding(0, 4), s.Radius(8), s.Align(s.Center)).
				TabStop(false).FocusRing(false).Label(page.Title).AccessSelected(on).OnClick(page.OnClick)
			// Another page's name shortens before it runs under the buttons.
			btn.Style(s.Shrink(1), s.MinWidth(0), s.When(on, s.Shrink(0), s.MinWidth(s.Auto)))
			btn.Children(func() {
				vis := ui.Row().Style(s.Align(s.Center), s.MinWidth(0))
				ApplyTouchPressScaleTarget(btn, vis, 0.95, opts.DisableMotion)
				vis.Children(func() {
					ui.Text(page.Title).Style(s.FontSize(size), s.FontWeight(s.Weight(WeightStrong)), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0),
						s.TextColor(opts.Palette.Text.Alpha(.34)), s.When(on, s.TextColor(opts.Palette.Text)))
				})
			})
		}
	})
}

// PhoneTopBarIconButtonOpts is a round button in the top bar of a phone.
type PhoneTopBarIconButtonOpts struct {
	Key     string
	Label   string
	Tooltip string
	Icon    IconRef
	// RenderIcon draws it in place of Icon, in the color fg at rest.
	RenderIcon func(fg s.Color)
	// Tone is the color of Icon at rest, the muted one by default.
	Tone          s.Color
	Size          float32
	Palette       Palette
	DisableMotion bool
	Disabled      func() bool
	OnClick       func()
}

// PhoneTopBarIconButton is a round button of glass in the top bar of a phone.
func PhoneTopBarIconButton(opts PhoneTopBarIconButtonOpts) ui.Element {
	size, p := opts.Size, opts.Palette
	if size <= 0 {
		size = MinTouchTarget
	}
	if opts.Tooltip == "" {
		opts.Tooltip = opts.Label
	}
	if opts.Tone == (s.Color{}) {
		opts.Tone = p.Muted
	}
	btn := ui.ButtonBase().Key(opts.Key).Style(s.Width(size), s.Height(size), s.Radius(size/2), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
		Label(opts.Label).Tooltip(opts.Tooltip)
	if opts.Disabled != nil {
		btn.Disabled(live.Of(opts.Disabled))
	}
	btn.Children(func() {
		seen := max(36, size-6)
		vis := ui.Box().Style(s.Width(seen), s.Height(seen), s.Radius(seen/2), s.Align(s.Center), s.Justify(s.Center))
		hover, press := pointed(vis, btn)
		if vis.Style(s.TextColor(opts.Tone), hover(s.TextColor(p.Text)), press(s.TextColor(p.Text))); !ApplyMobileControlGlass(vis, p, seen/2, btn) {
			vis.Style(hover(s.Background(p.Hover)), press(s.Background(p.Pressed)))
		}
		ApplyTouchPressScaleTarget(btn, vis, 0.88, opts.DisableMotion)
		vis.Children(func() {
			if opts.RenderIcon != nil {
				opts.RenderIcon(s.Color{})
				return
			}
			opts.Icon.StandardView(s.Color{})
		})
	})
	if opts.OnClick != nil {
		BindTouchClick(btn, opts.OnClick)
	}
	return btn
}

// PhoneTopBarUtilityItem is one button among those at the end of the top bar of
// a phone's home tab.
type PhoneTopBarUtilityItem struct {
	Key     string
	Label   func() string
	Icon    IconRef
	OnClick func()
	// Busy, when set, tells that a spinner stands in place of the icon, and that
	// it takes no press.
	Busy func() bool
	// Active, when set, tells that what it is for is on, such as a filter.
	Active func() bool
	// Attach hangs a menu on the button.
	Attach func(btn ui.Element)
}

// PhoneHomeTopBarUtilitiesOpts is what stands at the end of the top bar of a
// phone's home tab: its own buttons, then those for the theme and Settings.
type PhoneHomeTopBarUtilitiesOpts struct {
	Theme          *ui.Theme
	Palette        Palette
	Tx             locales.Messages
	KeyPrefix      string
	ButtonSize     float32
	DisableMotion  bool
	LeadingItems   []PhoneTopBarUtilityItem
	OnToggleTheme  func()
	OnOpenSettings func()
}

// phoneTopBarTitleSize is that of the titles beside the buttons of the bar.
func phoneTopBarTitleSize() float32 {
	if look().Narrow {
		return FontTitle
	}
	return FontDisplay
}

// PhoneHomeTopBarUtilities puts them in one capsule.
func PhoneHomeTopBarUtilities(opts PhoneHomeTopBarUtilitiesOpts) {
	dark, p := opts.Theme.Dark, opts.Palette
	size := max(opts.ButtonSize, MinTouchTarget)
	capsule := ui.Row().Key(opts.KeyPrefix+"-utilities-capsule").
		Style(s.Height(size), s.Padding(0, 3), s.Gap(2), s.Align(s.Center), s.NoShrink(true))
	if !ApplyMobileControlGlass(capsule, p, size/2, ui.Element{}) {
		card, border := PhoneCardSurface(dark, p)
		capsule.Style(s.Radius(size/2), s.Background(card), s.BorderWidth(0.5), s.BorderColor(border))
		ApplyPhoneCardElevation(capsule, dark)
	}
	never := func() bool { return false }
	item := func(item PhoneTopBarUtilityItem) {
		busy, active, label := never, never, live.Of(item.Label)
		if item.Busy != nil {
			busy = live.Of(item.Busy)
		}
		if item.Active != nil {
			active = live.Of(item.Active)
		}
		btn := ui.ButtonBase().Key(item.Key).Style(s.Width(size), s.Height(size), s.Radius(size/2), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.TextColor(p.Muted),
			Hovered(s.Background(p.Text.Alpha(0.06)), s.TextColor(p.Text)), s.Pressed(s.Background(p.Text.Alpha(0.12)), s.TextColor(p.Text)),
			s.When(active, s.TextColor(p.Accent), s.Hover(s.TextColor(p.Accent)), s.Pressed(s.TextColor(p.Accent)))).
			Label(label).Tooltip(label).Disabled(busy).AccessSelected(active)
		btn.Children(func() {
			vis := ui.Box().Style(s.Align(s.Center), s.Justify(s.Center))
			ApplyTouchPressScaleTarget(btn, vis, 0.86, opts.DisableMotion)
			vis.Children(func() {
				ui.Show(busy, func() { RenderPixelOrbitSpinner(14, dark, p, opts.DisableMotion) }, func() { item.Icon.StandardView(s.Color{}) })
			})
		})
		BindTouchClick(btn, item.OnClick)
		if item.Attach != nil {
			item.Attach(btn)
		}
	}
	themeIcon := AgentMoonIcon
	if dark {
		themeIcon = AgentSunIcon
	}
	capsule.Children(func() {
		for _, it := range opts.LeadingItems {
			item(it)
		}
		// Settings has the appearance too.
		if !look().Narrow || len(opts.LeadingItems) == 0 {
			item(PhoneTopBarUtilityItem{Key: opts.KeyPrefix + "-theme-toggle", Label: opts.Tx.SidebarToggleAppearance, Icon: themeIcon, OnClick: opts.OnToggleTheme})
		}
		item(PhoneTopBarUtilityItem{Key: opts.KeyPrefix + "-settings-btn", Label: opts.Tx.SidebarOpenSettings, Icon: SettingsIcon, OnClick: opts.OnOpenSettings})
	})
}

// PhoneDockHeightFor returns the home dock height for the viewport.
func PhoneDockHeightFor(vp ViewportProfile) float32 {
	if vp.IsShort() {
		return PhoneDockCompactHeight
	}
	return PhoneDockHeight
}

// PhoneShellBleedInsets returns how far a full-bleed phone root page inside
// shell (which MyGo's root already pads by SafeArea) expands outward to reach
// the physical display edges, stopping at the keyboard top when an IME is open.
func PhoneShellBleedInsets(vp ViewportProfile) (top, right, bottom, left float32) {
	bot := float32(0)
	if !vp.KeyboardOpen && vp.HWBottom > 0 {
		bot = vp.HWBottom
	}
	return max(0, vp.SafeTop), max(0, vp.SafeRight), bot, max(0, vp.SafeLeft)
}

// PhoneTopSafeInset returns adaptive top clearance from physical Y=0 for
// compact 44pt phone headers. Dynamic Island devices report SafeTop ~= 59-62pt;
// pulling the centered 44pt row up by 10pt snugs the title naturally beneath
// the island while keeping SafeTop < 50 devices intact. A phone on its side has
// no inset at the top, where a small gap keeps the bar's glass off the edge.
func PhoneTopSafeInset(vp ViewportProfile, desktop bool) float32 {
	if !desktop && vp.IsShort() {
		return max(float32(4), vp.SafeTop)
	}
	if desktop || vp.SafeTop < 50 {
		return max(float32(0), vp.SafeTop)
	}
	return vp.SafeTop - 10
}

// PhoneDockBottomOffset returns the distance from the physical bottom edge of
// the screen to the floating Liquid Glass home dock pill (20pt on 34pt Home
// Indicator iPhones, 12pt when hwBottom == 0, and tighter on a short
// landscape viewport so the list keeps its height).
func PhoneDockBottomOffset(vp ViewportProfile, hwBottom float32) float32 {
	if hwBottom <= 0 {
		if vp.IsShort() {
			return 8
		}
		return 12
	}
	if vp.IsShort() {
		return max(float32(8), hwBottom-14)
	}
	return max(float32(14), hwBottom-14)
}

// PhoneBottomInsets tells how far the home indicator reaches up into the screen,
// and whether the keyboard is up. A binding that asks follows it.
func PhoneBottomInsets(vp ViewportProfile) (hwBottom float32, kbOpen bool) {
	bottom := ui.Current().SafeArea().Get().Bottom
	kbOpen = vp.KeyboardOpen || bottom >= KeyboardIMEThreshold
	hwBottom = vp.HWBottom
	if !kbOpen && bottom > hwBottom {
		hwBottom = bottom
	}
	return hwBottom, kbOpen
}

// PhoneDockScrollPadBottom returns bottom scroll content padding behind the
// floating home dock so resting shelves clear the dock while scrolled items
// glide underneath it to the screen edge.
func PhoneDockScrollPadBottom(vp ViewportProfile, hwBottom float32, keyboardOpen bool) float32 {
	if keyboardOpen {
		return 12
	}
	gap := float32(16)
	if vp.IsShort() {
		gap = 10
	}
	return PhoneDockBottomOffset(vp, hwBottom) + PhoneDockHeightFor(vp) + gap
}

func MobileBadgeCountText(n int) string {
	if n <= 0 {
		return ""
	}
	if n > 99 {
		return "99+"
	}
	return strconv.Itoa(n)
}
