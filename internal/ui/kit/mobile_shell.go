package kit

import (
	"strconv"

	"github.com/egoist/mygo/ui"
)

// PhoneRootTab selects the active top-level phone home tab in the bottom dock.
type PhoneRootTab uint8

const (
	// PhoneTabSessions is 0 so phone roots with zero pending approvals open on Sessions by default.
	PhoneTabSessions PhoneRootTab = iota
	PhoneTabPulse
	PhoneTabNodes
	PhoneTabUsage
)

// PhoneModalKind identifies mutually exclusive phone modal sheets.
type PhoneModalKind uint8

const (
	PhoneModalNone PhoneModalKind = iota
	PhoneModalNewTask
)

// PhoneSessionFilter selects the active phone Sessions status filter pill.
type PhoneSessionFilter uint8

const (
	PhoneFilterAll PhoneSessionFilter = iota
	PhoneFilterUnread
	PhoneFilterRunning
	PhoneFilterApproval
	PhoneFilterSettled
)

// MobileApprovalCardItem summarizes one pending approval request across connected hosts for PhonePulseTab.
type MobileApprovalCardItem struct {
	SessionID      string
	SessionTitle   string
	HostLabel      string
	Branch         string
	Engine         string
	RequestID      string
	Kind           string
	Title          string
	Summary        string
	CommandPreview string
	RiskDanger     bool
	QueueLen       int
}

// MobileHostCardItem summarizes one local or mesh peer host for PhoneNodesTab.
type MobileHostCardItem struct {
	ID             string
	HostID         string
	Label          string
	Platform       string
	Chip           string
	MemoryLabel    string
	TransportLabel string
	Online         bool
	Connecting     bool
	IsLocal        bool
	RDActive       bool
	RunningCount   int
}

// MobileResidentRDInfo mirrors active remote desktop residency state for workspace/nodes UI without lateral imports.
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
}

func BeginPhoneModalUnderlayFrame(c *ui.Context) {
	if c == nil {
		return
	}
	st := ui.Local(c.Root(), phoneModalUnderlayKey{}, func() phoneModalUnderlayState {
		return phoneModalUnderlayState{}
	})
	st.prevEntries = append(st.prevEntries[:0], st.entries...)
	st.entries = st.entries[:0]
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
	out := st.entries[:0]
	for _, entry := range st.entries {
		if entry.key != key {
			out = append(out, entry)
		}
	}
	st.entries = out
	prevOut := st.prevEntries[:0]
	for _, entry := range st.prevEntries {
		if entry.key != key {
			prevOut = append(prevOut, entry)
		}
	}
	st.prevEntries = prevOut
}

func MaxPhoneModalUnderlayProgress(c *ui.Context) float32 {
	if c == nil {
		return 0
	}
	st := ui.Local(c.Root(), phoneModalUnderlayKey{}, func() phoneModalUnderlayState {
		return phoneModalUnderlayState{}
	})
	var best float32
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
	PhoneDockHeight      float32 = 52
	// PhoneDockCompactHeight is the home dock on a short (landscape)
	// phone, where icons sit beside their labels as in iOS's compact tab
	// bar so the list keeps its height.
	PhoneDockCompactHeight float32 = 40
	// PhoneDockCompactMaxWidth caps the landscape tab pill so four tabs
	// do not stretch across a wide phone in landscape.
	PhoneDockCompactMaxWidth float32 = 460
)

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
// the island while keeping SafeTop < 50 devices intact.
func PhoneTopSafeInset(vp ViewportProfile, desktop bool) float32 {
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
