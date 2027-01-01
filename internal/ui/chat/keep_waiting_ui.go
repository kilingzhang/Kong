package chat

import (
	"math"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// keepWaitingChoices are the waits the menu beside Keep waiting offers.
var keepWaitingChoices = []time.Duration{
	15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 4 * time.Hour, 8 * time.Hour,
}

// keepWaitingLeast is the shortest wait of the user's own. Work has to be
// silent this long before Kong says so, so a shorter one would change nothing.
const keepWaitingLeast = 10 * time.Minute

// ownWait is the wait that is typed in the menu.
type ownWait struct {
	text string
	unit int // 0 minutes, 1 hours
}

// wait reads what is typed. ok is false for a wait Kong cannot keep.
func (m *ownWait) wait() (d time.Duration, ok bool) {
	n, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(m.text), ",", "."), 64)
	if err != nil || !(n > 0 && n <= agentproto.MaxStallWait.Minutes()) {
		return 0, false
	}
	unit := time.Minute
	if m.unit == 1 {
		unit = time.Hour
	}
	d = time.Duration(math.Round(n*unit.Minutes())) * time.Minute
	return d, d >= keepWaitingLeast && d <= agentproto.MaxStallWait
}

// keepWaitingTime is the wait the button gives: the one picked last.
func (a *Controller) keepWaitingTime() time.Duration {
	if m := a.prefs.Interface.KeepWaitingMinutes; m > 0 {
		return time.Duration(m) * time.Minute
	}
	return agentproto.DefaultStallWait
}

// keepWaiting waits d longer for the silent work of a session, and has the
// button offer d from now on.
func (a *Controller) keepWaiting(sessionID string, d time.Duration) {
	if a.keepWaitingTime() != d {
		a.prefs.Interface.KeepWaitingMinutes = int(d / time.Minute)
		a.Host.PreferencesChanged()
	}
	a.agentExtendTurnStall(sessionID, d)
}

// keepsWaiting is the button that waits on, with a menu of other waits.
func (cp chatPane) keepsWaiting() noticeAction {
	d := cp.keepWaitingTime()
	return noticeAction{
		Label: cp.Tx.AgentTurnStallContinueButton(keepWaitingShort(cp.Tx, d)), Variant: kit.NoticeActionWarningTint,
		Run: func() { cp.keepWaiting(cp.sid(), cp.keepWaitingTime()) }, MoreHint: cp.Tx.AgentKeepWaitingMore(), More: cp.keepWaitingPanel,
	}
}

// keepWaitingShort is a wait as the button shows it: 30m, 2h, 1h 30m.
func keepWaitingShort(tx locales.Messages, d time.Duration) string {
	if d >= time.Hour && d%time.Hour == 0 {
		return tx.SidebarRelativeHours(strconv.Itoa(int(d / time.Hour)))
	}
	return kit.FormatSidebarDuration(tx, d)
}

func keepWaitingName(tx locales.Messages, d time.Duration) string {
	if d < time.Hour {
		return tx.AgentKeepWaitingMinutes(int(d / time.Minute))
	}
	return tx.AgentKeepWaitingHours(int(d / time.Hour))
}

func keepWaitingUntil(tx locales.Messages, now time.Time, d time.Duration) string {
	end := now.Add(d)
	if end.YearDay() != now.YearDay() {
		return tx.AgentKeepWaitingUntilTomorrow(end.Format("15:04"))
	}
	return tx.AgentKeepWaitingUntil(end.Format("15:04"))
}

// keepWaitingPanel is the choice of how much longer to wait: a line for each
// usual wait with the time it ends, and one of the user's own.
func (cp chatPane) keepWaitingPanel(anchor ui.Element, open *ui.Signal[bool]) {
	surf, title, key := cp.surf(), cp.Tx.AgentKeepWaitingTitle(), "keep-waiting-"+cp.Blk.ID
	own := live.Keep[ownWait](key)
	pick := func(d time.Duration) {
		open.Set(false)
		cp.keepWaiting(cp.sid(), d)
	}
	kit.PhonePopoverOrSheet(anchor, kit.PhonePopoverSheetOpts{
		Key: key, Open: open, Title: title, SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder, Place: kit.PickerPlace,
	}, func(panel ui.Element, sheet bool) {
		size, edge := kit.FontBody, float32(14)
		head := ui.Text(title).Role(ui.RoleHeading).Style(s.FontWeight(kit.WeightStrong), s.SingleLine(true), s.NoShrink(true))
		if sheet {
			size, edge = kit.FontHeading, 12
			head.Style(s.FontSize(kit.FontHeading), s.TextColor(cp.P.Text), s.Padding(0, edge, 8, edge))
		} else {
			kit.StylePickerPanel(panel, surf, title, 300)
			least := min(400, 122+(kit.WorkspaceControlSize(30)+2)*float32(len(keepWaitingChoices)))
			kit.PickerPanelRoom(panel, anchor, live.Just(least))
			head.Style(s.FontSize(kit.FontCaption), s.TextColor(cp.Tones.Tertiary), s.Padding(9, edge, 0, edge))
		}
		now := live.Every(time.Minute, nil)
		cp.keepWaitingLines(sheet, size, now, pick)
		ui.Box().Style(s.Height(1), s.NoShrink(true), s.Background(surf.PopoverBorder))
		cp.keepWaitingOwn(own, size, edge, now, pick)
	})
}

// keepWaitingLines are the usual waits.
func (cp chatPane) keepWaitingLines(sheet bool, size float32, now func() time.Time, pick func(time.Duration)) {
	high, edge := kit.WorkspaceControlSize(30), float32(8)
	lines := ui.Column().Style(s.NoShrink(true), s.Gap(2), s.Padding(5, 6))
	if sheet {
		high, edge = 48, 12
		lines.Style(s.Padding(4, 0))
	}
	current := cp.keepWaitingTime()
	lines.Children(func() {
		for _, d := range keepWaitingChoices {
			name, until := keepWaitingName(cp.Tx, d), live.Of(func() string { return keepWaitingUntil(cp.Tx, now(), d) })
			row := ui.ButtonBase().Label(name).Description(until).AccessSelected(d == current).Style(
				s.Height(high), s.NoShrink(true), s.PaddingX(edge), s.Radius(7), s.Gap(12), s.Justify(s.Start))
			if d == current {
				row.Style(kit.Holds(live.Just(true), s.Background(cp.surf().RowSelected)))
			} else {
				row.Style(kit.Hovered(s.Background(cp.P.Hover)))
			}
			row.Style(s.Pressed(s.Background(cp.P.Pressed)))
			kit.ApplyTouchPressScale(row, .985, kit.MotionContextDisabled())
			row.Children(func() {
				text := ui.Text(name).Style(s.FontSize(size), s.TextColor(cp.P.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				if d == current {
					text.Style(s.FontWeight(kit.WeightStrong))
				}
				ui.Text(until).Style(s.FontSize(kit.FontLabel), s.FontFeatures("tnum"), s.TextColor(cp.Tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
			}).OnClick(func() {
				kit.PlayTouchHapticSelection()
				pick(d)
			})
		}
	})
}

// keepWaitingOwn is where the user types a wait of their own.
func (cp chatPane) keepWaitingOwn(own *ownWait, size, edge float32, now func() time.Time, pick func(time.Duration)) {
	start := func() {
		if d, ok := own.wait(); ok {
			pick(d)
		}
	}
	ui.Column().Style(s.NoShrink(true), s.Padding(9, edge, 12, edge), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Gap(12)).Children(func() {
			ui.Text(cp.Tx.AgentKeepWaitingCustom()).Style(s.FontSize(size), s.TextColor(cp.P.Text), s.SingleLine(true), s.Grow(1))
			ui.Text(live.Of(func() string {
				if d, ok := own.wait(); ok {
					return keepWaitingUntil(cp.Tx, now(), d)
				}
				return cp.Tx.AgentKeepWaitingRange()
			})).Style(s.FontSize(kit.FontLabel), s.FontFeatures("tnum"), s.TextColor(cp.Tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
		})
		ui.Row().Style(s.Gap(8)).Children(func() {
			kit.SettingsTextField("keep-waiting-text", live.Field(func() *string { return &own.text }), cp.Tx.AgentKeepWaitingCustom(), "90", 56).OnSubmit(start)
			kit.SegmentedControlBase("keep-waiting-unit", ui.Animation{}, 8, false, live.Field(func() *int { return &own.unit }), cp.Tx.BotsUnitMinutes(), cp.Tx.BotsUnitHours())
			ui.Box().Style(s.Grow(1))
			kit.SettingsPrimaryButton("keep-waiting-start", cp.P, cp.Tx.AgentKeepWaitingStart()).Disabled(live.Of(func() bool {
				_, ok := own.wait()
				return !ok
			})).OnClick(start)
		})
	})
}
