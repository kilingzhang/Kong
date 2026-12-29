package chat

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// keepWaitingChoices are the waits the menu beside Keep waiting offers.
var keepWaitingChoices = []time.Duration{
	15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 4 * time.Hour, 8 * time.Hour,
}

// keepWaitingLeast is the shortest wait of the user's own. Work has to be
// silent this long before Kong says so, so a shorter one would change nothing.
const keepWaitingLeast = 10 * time.Minute

// keepWaitingMenu is the open menu and the wait being typed in it.
type keepWaitingMenu struct {
	open bool
	text string
	unit int // 0 minutes, 1 hours
}

// custom reads the wait being typed. ok is false for one Kong cannot wait.
func (m *keepWaitingMenu) custom() (d time.Duration, ok bool) {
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

func (a *Controller) keepWaitingAction(b agentComposerBannerCtx, key string) agentBannerAction {
	d := a.keepWaitingTime()
	return agentBannerAction{
		Key: key + b.BlockID, Label: b.Tx.AgentTurnStallContinueButton(keepWaitingShort(b.Tx, d)), Primary: true,
		OnClick:   func() { a.keepWaiting(b.Sess.ID, d) },
		MenuLabel: b.Tx.AgentKeepWaitingMore(),
		Menu: func(c *ui.Context, anchor ui.Element, m *keepWaitingMenu) {
			a.renderKeepWaitingMenu(c, b, anchor, m)
		},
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

// renderKeepWaitingMenu is the choice of how much longer to wait: a line for
// each usual wait with the time it ends, and one of the user's own.
func (a *Controller) renderKeepWaitingMenu(c *ui.Context, b agentComposerBannerCtx, anchor ui.Element, m *keepWaitingMenu) {
	surf, title, key := a.Host.AgentSurfaces(b.T, b.P), b.Tx.AgentKeepWaitingTitle(), "keep-waiting-menu-"+b.BlockID
	if !m.open && !kit.PhoneSheetShown(c, key) {
		return
	}
	pick := func(d time.Duration) {
		m.open = false
		a.keepWaiting(b.Sess.ID, d)
	}
	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{
		Key: key, Open: &m.open, Title: title, SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder,
	}, func(panel ui.Element, sheet bool) {
		rowH, padX, size := kit.WorkspaceControlSize(c, 30), float32(8), kit.FontBody
		edge, heading := float32(14), kit.FontCaption
		if sheet {
			rowH, padX, size = 48, 12, kit.FontHeading
			edge, heading = 12, kit.FontHeading
		} else {
			kit.StylePickerPanel(c, panel, surf, title, 300)
			kit.PlacePickerPanel(c, panel, anchor, min(400, 122+(rowH+2)*float32(len(keepWaitingChoices))))
		}
		head := ui.Text(c, title).FontSize(heading).FontWeight(kit.WeightStrong).SingleLine().Shrink(0).Role(ui.RoleHeading)
		if sheet {
			head.TextColor(b.P.Text).Padding(0, edge, 8, edge)
		} else {
			head.TextColor(b.Tones.Tertiary).Padding(9, edge, 0, edge)
		}
		now, current := c.Now(), a.keepWaitingTime()
		lines := ui.Column(c.Key(key + "-choices")).FillWidth().Shrink(0).Gap(2)
		if sheet {
			lines.Padding(4, 0)
		} else {
			lines.Padding(5, 6)
		}
		lines.Children(func() {
			for i, d := range keepWaitingChoices {
				name, until := keepWaitingName(b.Tx, d), keepWaitingUntil(b.Tx, now, d)
				row := ui.ButtonBase(c.Key(i)).FillWidth().Height(rowH).Shrink(0).Padding(0, padX).Radius(7).Gap(12).
					AlignItems(ui.Center).Justify(ui.Start).Label(name).Description(until).AccessSelected(d == current)
				switch {
				case row.Pressed():
					row.Background(b.P.Pressed)
				case d == current:
					row.Background(surf.RowSelected)
				case kit.TouchHover(c, row):
					row.Background(b.P.Hover)
				}
				kit.ApplyTouchPressScale(c, row, .985, a.Host.AgentMotionDisabled(c))
				row.Children(func() {
					text := ui.Text(c, name).FontSize(size).TextColor(b.P.Text).SingleLine().Grow(1).MinWidth(0)
					if d == current {
						text.FontWeight(kit.WeightStrong)
					}
					ui.Text(c, until).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(b.Tones.Tertiary).SingleLine().Shrink(0)
				})
				row.OnClick(func() {
					a.Host.TouchHapticSelection(c)
					pick(d)
				})
			}
		})
		ui.Box(c).Height(1).FillWidth().Background(surf.PopoverBorder).Shrink(0)
		ui.Column(c.Key(key+"-own")).FillWidth().Shrink(0).Padding(9, edge, 12, edge).Gap(8).Children(func() {
			d, ok := m.custom()
			says := b.Tx.AgentKeepWaitingRange()
			if ok {
				says = keepWaitingUntil(b.Tx, now, d)
			}
			ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Text(c, b.Tx.AgentKeepWaitingCustom()).FontSize(size).TextColor(b.P.Text).SingleLine().Grow(1)
				ui.Text(c, says).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(b.Tones.Tertiary).SingleLine().Shrink(0)
			})
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				start := func() {
					if ok {
						pick(d)
					}
				}
				kit.SettingsTextField(c, key+"-text", &m.text, b.Tx.AgentKeepWaitingCustom(), "90", 56).OnSubmit(start)
				kit.SegmentedControlBase(c, key+"-unit", ui.Animation{}, 8, false, &m.unit, b.Tx.BotsUnitMinutes(), b.Tx.BotsUnitHours())
				ui.Box(c).Grow(1)
				kit.SettingsPrimaryButton(c, key+"-start", b.P, b.Tx.AgentKeepWaitingStart()).Disabled(!ok).OnClick(start)
			})
		})
	})
}
