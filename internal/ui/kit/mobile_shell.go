package kit

import (
	"slices"
	"strconv"

	"github.com/egoist/mygo/ui"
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

type phoneModalUnderlayKey struct{}

type phoneModalUnderlayEntry struct {
	key         string
	prog        float32
	lateOverlay bool
}

type phoneModalUnderlayState struct {
	entries     []phoneModalUnderlayEntry
	prevEntries []phoneModalUnderlayEntry
	// left is how far the page still is behind for a sheet that has closed, which
	// the page comes forward with (SheetLeaves).
	left float32
}

// bringPageForward starts the page forward from where a dialog that has closed
// had it.
func (st *phoneModalUnderlayState) bringPageForward(c *ui.Context, from float32) {
	if from > st.left && !MotionContextDisabled(c) {
		st.left = c.Root().Jump(phonePageComesForward, from)
		c.AnimationFrame()
	}
}

const phonePageComesForward = "phone-page-comes-forward"

func BeginPhoneModalUnderlayFrame(c *ui.Context) {
	if c == nil {
		return
	}
	st := ui.Local(c.Root(), phoneModalUnderlayKey{}, func() phoneModalUnderlayState {
		return phoneModalUnderlayState{}
	})
	was := float32(0)
	for _, entry := range st.prevEntries {
		if entry.lateOverlay && !slices.ContainsFunc(st.entries, func(e phoneModalUnderlayEntry) bool { return e.key == entry.key }) {
			was = max(was, entry.prog)
		}
	}
	st.prevEntries = append(st.prevEntries[:0], st.entries...)
	st.entries = st.entries[:0]
	st.bringPageForward(c, was)
	if st.left > 0 {
		st.left = c.Root().AnimateTo(phonePageComesForward, 0, ui.Animation{Duration: sheetLeaves, Ease: MotionEaseOut})
	}
}

func ResetPhoneModalUnderlayProgress(c *ui.Context) {
	if c == nil {
		return
	}
	st := ui.Local(c.Root(), phoneModalUnderlayKey{}, func() phoneModalUnderlayState {
		return phoneModalUnderlayState{}
	})
	st.entries = st.entries[:0]
}

func setPhoneModalUnderlayEntry(c *ui.Context, key string, prog float32, lateOverlay bool) {
	if c == nil || key == "" {
		return
	}
	if prog <= 0.001 {
		ClearPhoneModalUnderlayProgress(c, key)
		return
	}
	if prog > 1 {
		prog = 1
	}
	st := ui.Local(c.Root(), phoneModalUnderlayKey{}, func() phoneModalUnderlayState {
		return phoneModalUnderlayState{}
	})
	for i := range st.entries {
		if st.entries[i].key == key {
			st.entries[i].prog = prog
			st.entries[i].lateOverlay = lateOverlay
			return
		}
	}
	st.entries = append(st.entries, phoneModalUnderlayEntry{key: key, prog: prog, lateOverlay: lateOverlay})
}

func SetPhoneModalUnderlayProgress(c *ui.Context, key string, prog float32) {
	setPhoneModalUnderlayEntry(c, key, prog, false)
}

func SetPhoneOverlayUnderlayProgress(c *ui.Context, key string, prog float32) {
	setPhoneModalUnderlayEntry(c, key, prog, true)
}

func ClearPhoneModalUnderlayProgress(c *ui.Context, key string) {
	if c == nil || key == "" {
		return
	}
	st := ui.Local(c.Root(), phoneModalUnderlayKey{}, func() phoneModalUnderlayState {
		return phoneModalUnderlayState{}
	})
	was := float32(0) // how far a dialog, which goes on its own, had the page behind
	others := func(entries []phoneModalUnderlayEntry) []phoneModalUnderlayEntry {
		out := entries[:0]
		for _, entry := range entries {
			if entry.key != key {
				out = append(out, entry)
			} else if entry.lateOverlay {
				was = max(was, entry.prog)
			}
		}
		return out
	}
	st.entries, st.prevEntries = others(st.entries), others(st.prevEntries)
	st.bringPageForward(c, was)
}

func MaxPhoneModalUnderlayProgress(c *ui.Context) float32 {
	if c == nil {
		return 0
	}
	st := ui.Local(c.Root(), phoneModalUnderlayKey{}, func() phoneModalUnderlayState {
		return phoneModalUnderlayState{}
	})
	best := st.left
	for _, entry := range st.entries {
		if entry.prog > best {
			best = entry.prog
		}
	}
	for _, entry := range st.prevEntries {
		if entry.lateOverlay && entry.prog > best {
			best = entry.prog
		}
	}
	return max(float32(0), min(float32(1), best))
}

// MobileBackdropFrozen reports whether an active mobile modal sheet covers
// and dims the underlying root page.
func MobileBackdropFrozen(c *ui.Context) bool {
	if c == nil {
		return false
	}
	if MaxPhoneModalUnderlayProgress(c) > 0.005 {
		return true
	}
	st := ui.Local(c.Root(), phoneModalUnderlayKey{}, func() phoneModalUnderlayState {
		return phoneModalUnderlayState{}
	})
	for _, entry := range st.prevEntries {
		if entry.prog > 0.005 {
			return true
		}
	}
	return false
}

func ApplyCupertinoUnderlayTransform(c *ui.Context, el ui.Element, prog float32) {
	if !el.Valid() || prog <= 0.005 || MotionContextDisabled(c) {
		return
	}
	if prog > 1 {
		prog = 1
	}
	scale := 1 - 0.055*prog
	el.Cache()
	el.Scale(scale, scale).Translate(0, -6*prog).Radius(18).Clip()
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
func PhonePageCanvas(dark bool, p Palette) ui.Color {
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
func PhoneCardSurface(dark bool, p Palette) (bg, border ui.Color) {
	bg = p.SurfaceRaised
	if !dark {
		if bg.A == 0 {
			bg = ui.Hex("#ffffff")
		}
		// Translucent frosted white card lets the soft ambient backdrop breathe
		// subtly through while keeping text razor-sharp and zero-pass at 120Hz.
		return bg.Alpha(0.78), ui.RGBA(255, 255, 255, 0.88)
	}
	if bg.A == 0 {
		bg = p.SurfaceSubtle
	}
	return bg.Alpha(0.72), ui.RGBA(255, 255, 255, 0.13)
}

// PhoneCardOpaqueSurface returns the fully opaque (A=255) visual match for a
// phone card over PhonePageCanvas, used by sliding swipe rows so underlying
// action tiles never bleed through.
func PhoneCardOpaqueSurface(dark bool, p Palette) ui.Color {
	cardBg, _ := PhoneCardSurface(dark, p)
	canvas := PhonePageCanvas(dark, p)
	alpha := float32(cardBg.A) / 255
	out := canvas.Mix(ui.RGB(cardBg.R, cardBg.G, cardBg.B), alpha)
	out.A = 255
	return out
}

// PhoneCardPressedSurface returns an opaque pressed card fill so pressed or
// swiped phone cards never become translucent and bleed underlying layers.
func PhoneCardPressedSurface(dark bool, p Palette) ui.Color {
	cardBg := PhoneCardOpaqueSurface(dark, p)
	var out ui.Color
	if dark {
		out = cardBg.Mix(ui.Hex("#ffffff"), 0.09)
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
		el.Shadow(0, 2, 10, 0, ui.RGBA(0, 0, 0, 0.22))
		return
	}
	el.Shadow(0, 2, 10, 0, ui.RGBA(20, 26, 48, 0.055))
}

// PhoneHomeTopBarScrollHairline renders the 0.5pt bottom divider shared by all
// phone home top bars once their body scrolls past rest.
func PhoneHomeTopBarScrollHairline(c *ui.Context, key string, p Palette) {
	ui.Box(c.Key(key)).Absolute().Left(0).Right(0).Bottom(0).
		Height(0.5).Background(p.Border.Alpha(0.65)).IgnoreInput(true)
}

// PhoneHomeTopBarTitleOpts configures the unified brand mark + page title
// shared by all phone home tabs.
type PhoneHomeTopBarTitleOpts struct {
	Key           string
	Title         string
	Theme         *ui.Theme
	Palette       Palette
	Running       bool
	DisableMotion bool
	Height        float32
	OnClick       func()
}

// PhoneHomeTopBarTitle renders the shared 18pt cosmic pixel Kong mark beside
// the 20pt bold tab title so all phone home tabs keep a single brand identity.
func PhoneHomeTopBarTitle(c *ui.Context, opts PhoneHomeTopBarTitleOpts) ui.Element {
	dark := opts.Theme != nil && opts.Theme.Dark
	renderInner := func() {
		RenderPixelKongMark(c, 18, dark, opts.Palette, opts.Running, opts.DisableMotion)
		ui.Text(c, opts.Title).FontSize(phoneTopBarTitleSize(c)).FontWeight(WeightStrong).TextColor(opts.Palette.Text).SingleLine()
	}
	if opts.OnClick != nil {
		h := opts.Height
		if h <= 0 {
			h = PhoneTopBarRowHeight
		}
		btn := ui.ButtonBase(c.Key(opts.Key)).Height(h).Padding(0, 6, 0, 0).Radius(8).
			AlignItems(ui.Center).TabStop(false).FocusRing(false).Label(opts.Title)
		btn.Children(func() {
			vis := ui.Row(c).Gap(8).AlignItems(ui.Center)
			ApplyTouchPressScaleTarget(c, btn, vis, 0.95, opts.DisableMotion)
			vis.Children(renderInner)
		})
		btn.OnClick(opts.OnClick)
		return btn
	}
	row := ui.Row(c.Key(opts.Key)).Gap(8).AlignItems(ui.Center)
	row.Children(renderInner)
	return row
}

// PhoneHomeTopBarPage is one of the pages of a phone home tab that has
// several.
type PhoneHomeTopBarPage struct {
	Title string
	// On says this page shows. OnClick turns to it, or leads back to its top.
	On      bool
	OnClick func()
}

// PhoneHomeTopBarPages renders the brand mark and, in place of the one title,
// the names of a tab's pages in their order: the one that shows as the title,
// the others quieter. Key and Title of opts are not used.
func PhoneHomeTopBarPages(c *ui.Context, opts PhoneHomeTopBarTitleOpts, pages []PhoneHomeTopBarPage) ui.Element {
	dark := opts.Theme != nil && opts.Theme.Dark
	h := opts.Height
	if h <= 0 {
		h = PhoneTopBarRowHeight
	}
	size := phoneTopBarTitleSize(c)
	// The names come before the gaps to the buttons, and before the mark.
	row := ui.Row(c.Key(opts.Key)).Gap(4).AlignItems(ui.Center).Shrink(1).MinWidth(0).Margin(0, -10, 0, 0)
	w, _ := c.Size()
	if w < 300 {
		row.Margin(0, -10, 0, -4)
	}
	row.Children(func() {
		if w >= 300 {
			RenderPixelKongMark(c, 18, dark, opts.Palette, opts.Running, opts.DisableMotion).Shrink(0)
		}
		for i, page := range pages {
			tone := opts.Palette.Text
			if !page.On {
				tone = tone.Alpha(.34)
			}
			btn := ui.ButtonBase(c.Key(i)).Height(h).Padding(0, 4).Radius(8).AlignItems(ui.Center).
				TabStop(false).FocusRing(false).Label(page.Title).AccessSelected(page.On)
			if page.On {
				btn.Shrink(0)
			} else {
				btn.Shrink(1).MinWidth(0) // it shortens before it runs under the buttons
			}
			btn.Children(func() {
				vis := ui.Row(c).AlignItems(ui.Center).MinWidth(0)
				ApplyTouchPressScaleTarget(c, btn, vis, 0.95, opts.DisableMotion)
				vis.Children(func() {
					ui.Text(c, page.Title).FontSize(size).FontWeight(WeightStrong).TextColor(tone).SingleLine().Ellipsis("…").MinWidth(0)
				})
			})
			btn.OnClick(page.OnClick)
		}
	})
	return row
}

// PhoneTopBarIconButtonOpts configures a ghost icon action in a phone home top bar.
type PhoneTopBarIconButtonOpts struct {
	Key           string
	Label         string
	Tooltip       string
	Icon          IconRef
	RenderIcon    func(fg ui.Color)
	Size          float32
	Palette       Palette
	DisableMotion bool
	Disabled      bool
	OnClick       func()
}

// PhoneTopBarIconButton renders a unified circular Liquid Glass icon button
// with a 44pt touch target across all phone home tabs.
func PhoneTopBarIconButton(c *ui.Context, opts PhoneTopBarIconButtonOpts) ui.Element {
	size := opts.Size
	if size <= 0 {
		size = MinTouchTarget
	}
	tip := opts.Tooltip
	if tip == "" {
		tip = opts.Label
	}
	p := opts.Palette
	btn := ui.ButtonBase(c.Key(opts.Key)).Size(size, size).Radius(size / 2).Center().Shrink(0).
		Label(opts.Label).Tooltip(tip).Disabled(opts.Disabled)
	fg := p.Muted
	if btn.Pressed() {
		fg = p.Text
	} else if TouchHover(c, btn) {
		fg = p.Text
	}
	btn.Children(func() {
		visSize := max(float32(36), size-6)
		vis := ui.Box(c).Size(visSize, visSize).Radius(visSize / 2).Center()
		usedGlass := ApplyMobileControlGlass(c, vis, p, MobileControlGlassOpts{Radius: visSize / 2, Interactive: true, Pressed: btn.Pressed(), IsDesktop: PlatformDesktop, GlassMaterial: MobileGlassContextActive(c)})
		if !usedGlass {
			if btn.Pressed() {
				vis.Background(p.Pressed)
			} else if TouchHover(c, btn) {
				vis.Background(p.Hover)
			}
		}
		ApplyTouchPressScaleTarget(c, btn, vis, 0.88, opts.DisableMotion)
		vis.Children(func() {
			if opts.RenderIcon != nil {
				opts.RenderIcon(fg)
				return
			}
			opts.Icon.StandardView(c, fg)
		})
	})
	if opts.OnClick != nil {
		BindTouchClick(c, btn, opts.OnClick)
	}
	return btn
}

// PhoneTopBarUtilityItem configures one icon action inside a phone home top-bar
// utilities capsule, so a tab-specific control can share the same glass pill.
type PhoneTopBarUtilityItem struct {
	Key     string
	Label   string
	Icon    IconRef
	OnClick func()
	// Busy shows a spinner in place of the icon, and takes no press.
	Busy bool
	// Active marks an icon whose setting is on, such as a filter.
	Active bool
	// Attach hangs a menu on the button.
	Attach func(btn ui.Element)
}

// PhoneHomeTopBarUtilitiesOpts configures the shared theme + settings utilities
// pinned to the trailing edge of every phone home tab top bar.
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

// phoneTopBarHasRoom reports whether the bar has room for all its buttons beside
// titles in full size. A phone whose interface is scaled up has not.
func phoneTopBarHasRoom(c *ui.Context) bool {
	w, _ := c.Size()
	return w >= 360
}

func phoneTopBarTitleSize(c *ui.Context) float32 {
	if phoneTopBarHasRoom(c) {
		return FontDisplay
	}
	return FontTitle
}

// PhoneHomeTopBarUtilities renders the shared theme-toggle and settings icons
// inside one sleek iOS 26 Liquid Glass capsule pill, flush with the 14pt page rail.
func PhoneHomeTopBarUtilities(c *ui.Context, opts PhoneHomeTopBarUtilitiesOpts) {
	themeIcon := AgentMoonIcon
	if opts.Theme != nil && opts.Theme.Dark {
		themeIcon = AgentSunIcon
	}
	p := opts.Palette
	itemSize := opts.ButtonSize
	if itemSize < MinTouchTarget {
		itemSize = MinTouchTarget
	}
	pillH := itemSize
	pillR := pillH / 2
	capsule := ui.Row(c.Key(opts.KeyPrefix+"-utilities-capsule")).
		Height(pillH).Padding(0, 3).Gap(2).AlignItems(ui.Center).Shrink(0)
	if !ApplyMobileControlGlass(c, capsule, p, MobileControlGlassOpts{Radius: pillR, Interactive: true, Pressed: false, IsDesktop: PlatformDesktop, GlassMaterial: MobileGlassContextActive(c)}) {
		dark := opts.Theme != nil && opts.Theme.Dark
		cardBg, cardBorder := PhoneCardSurface(dark, p)
		capsule.Radius(pillR).Background(cardBg).Border(0.5, cardBorder)
		ApplyPhoneCardElevation(capsule, dark)
	}
	renderItem := func(item PhoneTopBarUtilityItem) {
		btn := ui.ButtonBase(c.Key(item.Key)).Size(itemSize, itemSize).Radius(itemSize / 2).Center().Shrink(0).
			Label(item.Label).Tooltip(item.Label).Disabled(item.Busy).AccessSelected(item.Active)
		fg := p.Muted
		if item.Active {
			fg = p.Accent
		}
		if btn.Pressed() {
			btn.Background(p.Text.Alpha(0.12))
		} else if TouchHover(c, btn) {
			btn.Background(p.Text.Alpha(0.06))
		}
		if !item.Active && (btn.Pressed() || TouchHover(c, btn)) {
			fg = p.Text
		}
		btn.Children(func() {
			vis := ui.Box(c).Center()
			ApplyTouchPressScaleTarget(c, btn, vis, 0.86, opts.DisableMotion)
			vis.Children(func() {
				if item.Busy {
					RenderPixelOrbitSpinner(c, 14, opts.Theme != nil && opts.Theme.Dark, p, opts.DisableMotion)
					return
				}
				item.Icon.StandardView(c, fg)
			})
		})
		if item.OnClick != nil {
			BindTouchClick(c, btn, item.OnClick)
		}
		if item.Attach != nil {
			item.Attach(btn)
		}
	}
	capsule.Children(func() {
		for _, item := range opts.LeadingItems {
			renderItem(item)
		}
		// Settings has the appearance too.
		if phoneTopBarHasRoom(c) || len(opts.LeadingItems) == 0 {
			renderItem(PhoneTopBarUtilityItem{Key: opts.KeyPrefix + "-theme-toggle", Label: opts.Tx.SidebarToggleAppearance(), Icon: themeIcon, OnClick: opts.OnToggleTheme})
		}
		renderItem(PhoneTopBarUtilityItem{Key: opts.KeyPrefix + "-settings-btn", Label: opts.Tx.SidebarOpenSettings(), Icon: SettingsIcon, OnClick: opts.OnOpenSettings})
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

// PhoneBottomInsets computes effective bottom hardware safe inset and keyboard-open
// status for phone dock and scroll-clearance layouts.
func PhoneBottomInsets(c *ui.Context, vp ViewportProfile) (hwBottom float32, kbOpen bool) {
	var safeBottom float32
	if c != nil {
		_, _, safeBottom, _ = c.SafeArea()
	}
	kbOpen = vp.KeyboardOpen || safeBottom >= KeyboardIMEThreshold
	hwBottom = vp.HWBottom
	if !kbOpen && safeBottom > hwBottom {
		hwBottom = safeBottom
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
