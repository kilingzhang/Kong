package settings

import (
	"math"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

type loopGuardCountState struct {
	value  float64
	pref   int
	loaded bool
}

func (s *Controller) loopGuardCard(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	f := &s.host.Prefs().Agent
	_, _, _, mMotion, _ := s.host.AppearanceMirrors()
	onChange := s.host.PreferencesChanged

	modeSeg := 0
	if f.LoopGuardMode == kongproto.LoopGuardModeBlock {
		modeSeg = 1
	}

	kit.SettingsHeading(c, p, tx.SessionsLoopGuardHeading())
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.SessionsLoopGuardMode(), tx.SessionsLoopGuardModeDesc(), func() {
			seg := kit.SettingsSegmented(c, "agent-loop-guard-mode", kit.MotionMode(*mMotion), &modeSeg,
				tx.SessionsLoopGuardModeObserve(), tx.SessionsLoopGuardModeBlock()).
				Label(tx.SessionsLoopGuardMode()).
				OnChange(func() {
					next := kongproto.LoopGuardModeObserve
					if modeSeg == 1 {
						next = kongproto.LoopGuardModeBlock
					}
					if f.LoopGuardMode != next {
						f.LoopGuardMode = next
						onChange()
					}
				})
			if kit.IsPhoneWorkspace(c) {
				seg.FillWidth()
			} else {
				seg.MinWidth(150)
			}
		})
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.SessionsLoopGuardCount(), tx.SessionsLoopGuardCountDesc(), func() {
			st := ui.Local(c.Root(), "agent-loop-guard-count-state", func() loopGuardCountState {
				return loopGuardCountState{pref: -1}
			})
			if !st.loaded || st.pref != f.LoopGuardRepeatCount {
				st.value = float64(f.LoopGuardRepeatCount)
				st.pref = f.LoopGuardRepeatCount
				st.loaded = true
			}
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				input := ui.NumberInput(c.Key("agent-loop-guard-count"), &st.value,
					kongproto.MinLoopGuardRepeatCount, kongproto.MaxLoopGuardRepeatCount, 1).
					Width(104).Label(tx.SessionsLoopGuardCount()).
					OnChange(func() {
						next := int(math.Round(st.value))
						next = max(kongproto.MinLoopGuardRepeatCount,
							min(kongproto.MaxLoopGuardRepeatCount, next))
						st.value = float64(next)
						st.pref = next
						if f.LoopGuardRepeatCount != next {
							f.LoopGuardRepeatCount = next
							onChange()
						}
					})
				if !input.Focused() && int(math.Round(st.value)) != f.LoopGuardRepeatCount {
					st.value = float64(f.LoopGuardRepeatCount)
					st.pref = f.LoopGuardRepeatCount
				}
				ui.Text(c, tx.SessionsLoopGuardCountUnit()).FontSize(12).TextColor(p.Muted)
			})
		})
	})
}
