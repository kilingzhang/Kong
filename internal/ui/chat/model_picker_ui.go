package chat

import (
	"strconv"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// modelsComeIn is how other models come in, or the models after the effort.
var modelsComeIn = ui.Animation{Duration: 110 * time.Millisecond, Ease: ui.EaseOut}

// onComputer draws the card of the effort, and in its place the models with
// their agents beside them.
func (m modelPicker) onComputer(panel ui.Element) {
	surf := m.surf()
	size := live.Of(m.listSize)
	panel.Style(s.Radius(16), s.Overflow(s.Clip), s.Background(surf.PopoverBg), s.BorderWidth(1), s.BorderColor(surf.PopoverBorder),
		s.Shadow(s.BoxShadow{Y: 8, Blur: 26, Color: s.RGBA(0, 0, 0, .24)}), live.Style(func() s.Attr {
			if !m.UI.ListOpen {
				return s.Of(s.Direction(s.Vertical), s.Width(276), s.Padding(12, 14, 14, 14), s.Gap(10))
			}
			at := size()
			return s.Of(s.Direction(s.Horizontal), s.Align(s.Stretch), s.Width(at.panel), s.MaxHeight(at.high), s.Padding(0), s.Gap(0), s.Radius(14))
		}))
	slider := m.slider()
	slider.follow()
	slider.shake(panel)
	live.Show(func() bool { return m.UI.ListOpen }, func() {
		m.rail(size)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Padding(7, 6, 7, 8), s.Gap(6), ui.LiveOpacity(m.shows.Get)).Children(func() {
			m.search()
			room := live.Of(func() float32 {
				high := size().high - 52
				if _, ok := m.refreshes(); ok {
					high -= kit.WorkspaceControlSize(26) + 13
				}
				return max(96, high)
			})
			ui.ScrollView().Key("model-picker-scroll").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.MaxHeight(room)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() { m.rows(room) })
			})
			m.refreshFoot()
		})
	}, func() { m.effort(slider) })
}

// modelListSize is how much room the models take on a computer.
type modelListSize struct{ rail, panel, high float32 }

// listSize has every name fit, as far as the window does.
func (m modelPicker) listSize() modelListSize {
	wide := func(text string, size float32, weight s.Weight) float32 {
		return ui.ShapeText(text, s.Of(s.FontSize(size), s.FontWeight(weight)), 0).Width
	}
	l, window := m.list(), ui.Current().Size().Get()
	rail := max(138, wide(m.Tx.AgentModelFavorites(), kit.FontLabel, kit.WeightStrong)+70)
	for _, agent := range l.Agents {
		rail = max(rail, wide(agent.Label, kit.FontLabel, kit.WeightStrong)+70)
	}
	rail = min(rail, 180)
	panel := max(512, rail+374)
	for _, row := range l.Rows {
		need := rail + 148 + wide(row.Label, kit.FontBody, kit.WeightStrong)
		if row.ShowAgent && row.AgentLabel != "" {
			need += wide(row.AgentLabel, kit.FontCaption, kit.WeightRegular) + 6
		}
		for _, can := range []string{"image", "audio"} {
			if agentSliceHasModality(row.Modalities, can) {
				need += 20
			}
		}
		panel = max(panel, need)
	}
	return modelListSize{rail, min(panel, max(512, min(840, window.Width-24))), min(396, max(256, window.Height*.58))}
}

// onPhone draws both in one sheet: the effort over the models, or beside them in
// a low window.
func (m modelPicker) onPhone() {
	slider := m.slider()
	slider.follow()
	searches := live.Of(func() bool { return m.typing.Get() || m.list().Query != "" })
	models := func(top, bottom, least float32) {
		scroll := ui.ScrollView().Key("model-effort-sheet-scroll").ScrollbarAxes(false, true).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
		scroll.Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.Padding(top, 0, bottom, 0), ui.LiveOpacity(m.shows.Get)).Children(func() {
				m.rows(func() float32 {
					if high := scroll.Size().Get().Height; high > 0 {
						return high
					}
					return least
				})
			})
		})
		m.refreshFoot()
	}
	live.Show(func() bool { vp := m.Host.Viewport(); return vp.IsShort() && vp.UsableW >= 540 }, func() {
		ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(14), s.Align(s.Stretch)).Children(func() {
			ui.ScrollView().Key("model-effort-land-left").Style(s.Width(s.Percent(44)), s.MinHeight(0)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(8), s.PaddingBottom(8)).Children(func() { m.effort(slider) })
			})
			ui.Box().Style(s.Width(.5), s.NoShrink(true), s.Background(m.surf().PopoverBorder))
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Gap(8)).Children(func() {
				m.pills()
				m.sheetSearch(searches)
				models(6, 8, 280)
			})
		})
	}, func() {
		ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(8)).Children(func() {
			live.Show(func() bool { return !searches() }, func() {
				m.effort(slider)
				ui.Box().Style(s.Width(s.Fill), s.Height(.5), s.Background(m.surf().PopoverBorder))
				m.pills()
			})
			m.sheetSearch(searches)
		})
		models(6, 14, 380)
	})
}

// effort draws how hard the agent thinks, with what else there is to say about
// its model.
func (m modelPicker) effort(slider effortSlider) {
	size := float32(26)
	if m.sheet {
		size = 40
	}
	body := func() {
		ui.Row().Key("effort-header").Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			if m.sheet {
				ui.Row().Style(s.MinWidth(56), s.Gap(2), s.NoShrink(true)).Children(func() {
					m.fastButton(size)
					m.resetButton(size)
				})
			} else {
				m.fastButton(size)
			}
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(2)).Children(func() {
				slider.title(func() string { return kit.FirstNonEmptyString(slider.label(), m.modelName()) })
				m.modelLine()
			})
			if m.sheet {
				m.doneButton()
			} else {
				m.resetButton(size)
			}
		})
		live.Show(func() bool { return slider.last() > 0 }, func() {
			ui.Column().Key("effort-slider-wrap").Style(s.Width(s.Fill), s.Gap(4), s.When(live.Of(m.locked), s.Opacity(.55))).Children(slider.render)
			live.Show(m.locked, func() {
				ui.Row().Style(s.Width(s.Fill), s.Padding(4, 8), s.Radius(6), s.Background(m.P.AccentContainer), s.BorderWidth(.5), s.BorderColor(m.P.Accent.Alpha(.28))).Children(func() {
					ui.Text(m.Tx.ClaudeEffortLockedByUltrathink()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(m.P.AccentOnContainer),
						s.TextAlign(s.Center), s.Width(s.Fill), s.MinWidth(0))
				})
			})
		}, func() {
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center), s.Padding(2, 4, 0, 4)).Children(func() {
				ui.Text(m.Tx.ComposerPickerEffortAuto()).Style(s.FontSize(kit.FontCaption), s.TextColor(m.Tones.Tertiary), s.SingleLine(true), s.Ellipsis("…"))
			})
		})
	}
	if m.sheet {
		ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(body)
	} else {
		body()
	}
	m.switchRow()
}

// headButton is one of the small buttons beside the name of the effort.
func (m modelPicker) headButton(key, label string, size float32) ui.Element {
	return ui.ButtonBase().Key(key).Label(label).Style(s.Width(size), s.Height(size), s.Radius(7), s.NoShrink(true), s.Pressed(s.Background(m.P.Pressed)))
}

func (m modelPicker) fastButton(size float32) {
	known := live.Of(func() bool { known, _ := m.fastMode(); return known })
	why := live.Of(func() string { _, why := m.fastMode(); return why })
	on := live.Of(func() bool { return m.now().Fast && why() == "" })
	live.Show(known, func() {
		label := m.Tx.AgentFastMode()
		button := m.headButton("fast-mode-btn", label, size).AccessSelected(on).Disabled(live.Of(func() bool { return why() != "" })).
			Tooltip(live.Of(func() string { return kit.FirstNonEmptyString(why(), label) })).
			Style(s.Disabled(s.Opacity(.38)), s.When(on, s.Background(m.P.AccentContainer), s.Hover(s.Background(m.P.AccentContainer))), s.When(live.Of(func() bool { return !on() }), kit.Hovered(s.Background(m.surf().RowHover))))
		over := kit.Over(button)
		button.Children(func() {
			live.Show(on, func() { kit.AgentBoltIcon.StandardView(m.P.Accent) }, func() {
				kit.AgentBoltOutlineIcon.StandardView(live.Of(func() s.Color {
					if over() && why() == "" {
						return m.Tones.Secondary
					}
					return m.Tones.Tertiary
				}))
			})
		}).OnClick(func() {
			kit.PlayTouchHapticSelection()
			m.PickFast(!on())
		})
	}, func() {
		if !m.sheet { // the name stays in the middle
			ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true))
		}
	})
}

func (m modelPicker) resetButton(size float32) {
	own := live.Of(func() bool { return m.now().Own })
	button := m.headButton("model-reset-btn", m.Tx.AgentResetModelEffort(), size).Tooltip(m.Tx.AgentResetModelEffort()).
		Disabled(live.Of(func() bool { return !own() })).Style(s.Disabled(s.Opacity(.32)), kit.Hovered(s.Background(m.surf().RowHover)))
	over, down := kit.Over(button), kit.Down(button)
	button.Children(func() {
		kit.AgentResetIcon.StandardView(live.Of(func() s.Color {
			switch {
			case !own():
			case down():
				return m.P.Text
			case over():
				return m.Tones.Secondary
			}
			return m.Tones.Tertiary
		}))
	}).OnClick(func() {
		kit.PlayTouchHapticSelection()
		m.Reset()
	})
}

func (m modelPicker) doneButton() {
	done := ui.ButtonBase().Key("model-sheet-done").Label(m.Tx.AgentImageEditorDone()).Style(
		s.Height(38), s.Padding(0, 14), s.Radius(19), s.NoShrink(true), s.Background(m.P.AccentContainer), s.Pressed(s.Background(m.P.Pressed)))
	kit.ApplyTouchPressScale(done, .95, kit.MotionContextDisabled())
	done.Children(func() {
		ui.Text(m.Tx.AgentImageEditorDone()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(m.P.AccentOnContainer), s.SingleLine(true))
	}).OnClick(func() {
		kit.PlayTouchHapticLight()
		m.UI.Close()
	})
}

// modelLine names the model, and on a computer goes to the others.
func (m modelPicker) modelLine() {
	name := live.Of(m.modelName)
	says := func() {
		live.From(func() string { return m.now().Agent }, func(agent string) {
			kit.EngineBrandIcon(agent).DrawView(11.5, m.Tones.Secondary, 0, false).Style(s.NoShrink(true))
		})
		ui.Text(name).Style(s.FontSize(kit.FontLabel), s.TextColor(m.Tones.Secondary), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
	}
	if m.sheet {
		ui.Row().Style(s.Gap(4), s.MaxWidth(s.Percent(100))).Children(says)
		return
	}
	high, side, round := float32(22), float32(7), float32(6)
	if kit.UsesTouchControls() {
		high, side, round = 32, 10, 8
	}
	button := ui.ButtonBase().Key("model-drill").Label(name).Style(s.Height(high), s.Padding(0, side), s.Radius(round), s.Gap(4), s.MinWidth(0), s.MaxWidth(s.Percent(100)),
		kit.Hovered(s.Background(m.surf().RowHover)), s.Pressed(s.Background(m.P.Pressed)))
	kit.ApplyInteractivePressScale(button, .98, 1, kit.MotionContextDisabled())
	button.Children(func() {
		says()
		kit.AgentChevronRight.StandardView(m.Tones.Tertiary).Style(s.NoShrink(true))
	}).OnClick(func() {
		scope := m.now().Agent
		if m.list().Usable > 0 {
			scope = ComposerScopeFavorites
		}
		m.UI.ListOpen, m.UI.Query, m.UI.Scope = true, "", scope
		m.EnsureModelCatalogForScopeAsync(m.now().Server, scope)
		m.comesIn()
	})
}

// switchRow has what only some models can.
func (m modelPicker) switchRow() {
	switches := live.Of(m.switches)
	live.Show(func() bool { return len(switches()) > 0 }, func() {
		ui.Row().Key("claude-extra-toggles").Style(s.Width(s.Fill), s.Wrap(true), s.Gap(5), s.Justify(s.Center), s.PaddingTop(2)).Children(func() {
			live.Each(switches, func(x modelSwitch) string { return x.Key }, func(_ string, now func() modelSwitch) {
				label, on, surf := live.Of(func() string { return now().Label }), live.Of(func() bool { return now().On }), m.surf()
				button := ui.ButtonBase().Label(label).AccessSelected(on).Style(s.Height(22), s.Padding(0, 8), s.Radius(6),
					s.Background(surf.SegmentTrackBg), s.BorderWidth(.5), s.BorderColor(surf.PopoverBorder), s.Hover(s.Background(surf.RowHover)), s.Pressed(s.Background(m.P.Pressed)),
					kit.Holds(on, s.Background(m.P.AccentContainer), s.BorderColor(m.P.Accent.Alpha(.35))))
				button.Children(func() {
					ui.Text(label).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.SingleLine(true), s.TextColor(live.Of(func() s.Color {
						if on() {
							return m.P.AccentOnContainer
						}
						return m.Tones.Secondary
					})))
				}).OnClick(func() { now().Run() })
			})
		})
	})
}

// rail are the agents beside the models on a computer.
func (m modelPicker) rail(size func() modelListSize) {
	surf := m.surf()
	ui.Column().Key("model-picker-rail").Style(s.Width(live.Of(func() float32 { return size().rail })), s.NoShrink(true), s.Padding(7, 6), s.Gap(4),
		s.Background(m.P.SurfaceSubtle.Alpha(.45)), s.BorderWidth(0, 1, 0, 0), s.BorderColor(surf.PopoverBorder)).Children(func() {
		back := live.Of(func() string {
			if effort := kit.AgentEffortLabel(m.Tx, m.now().Effort); effort != "" {
				return m.Tx.ComposerPickerBackEffortFmt(effort)
			}
			return m.Tx.ComposerPickerBackEffort()
		})
		ui.ButtonBase().Key("model-back-effort").Label(back).Style(s.Width(s.Fill), s.Height(26), s.NoShrink(true), s.Padding(0, 6), s.Radius(6), s.Gap(3), s.Justify(s.Start),
			s.Hover(s.Background(surf.RowHover)), s.Pressed(s.Background(m.P.Pressed))).Children(func() {
			kit.RenderDisclosureChevron(11, .85, 180, m.Tones.Tertiary)
			ui.Text(back).Style(s.FontSize(kit.FontLabel), s.TextColor(m.Tones.Secondary), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
		}).OnClick(func() { m.UI.ListOpen, m.UI.Query = false, "" })
		ui.Box().Style(s.Height(1), s.NoShrink(true), s.Margin(1, 2), s.Background(surf.PopoverBorder))

		favorites := live.Of(func() int { return len(m.list().Favorites) })
		m.railRow("model-tab-fav", m.Tx.AgentModelFavorites(), ComposerScopeFavorites, nil, func(on func() bool) {
			m.star(on, func(on bool) s.Color {
				switch {
				case on:
					return m.P.Accent
				case favorites() > 0:
					return m.P.Accent.Alpha(.85)
				}
				return m.Tones.Tertiary
			})
		}, func() { m.count(favorites) })
		ui.Text(m.Tx.ComposerPickerAgentsSection()).Style(s.Padding(5, 8, 1, 8), s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(m.Tones.Tertiary), s.SingleLine(true))
		ui.ScrollView().Key("model-picker-agent-scroll").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.MaxHeight(live.Of(func() float32 { return max(84, size().high-106) }))).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				live.Each(func() []ComposerAgentSpec { return m.list().Agents }, agentSpecID, func(id string, agent func() ComposerAgentSpec) {
					spec, current := live.Read(agent), live.Of(func() bool { return m.now().Agent == id })
					m.railRow("composer-agent-rail-"+id, spec.Label, id, m.lockedOut(id), func(on func() bool) {
						spec.Icon.DrawView(13, live.Of(func() s.Color {
							if on() {
								return m.P.Accent
							}
							return m.Tones.Secondary
						}), 0, false)
					}, func() {
						live.Show(current, func() { kit.RenderStatusDot(6, m.P.Accent) })
					})
				})
			})
		})
	})
}

func agentSpecID(a ComposerAgentSpec) string { return a.ID }

// shown reports whether the models of an agent show, or the favorites.
func (m modelPicker) shown(scope string) func() bool {
	return live.Of(func() bool { l := m.list(); return l.Scope == scope && l.Query == "" })
}

// lockedOut reports whether the chat cannot go to an agent.
func (m modelPicker) lockedOut(agent string) func() bool {
	return live.Of(func() bool { now := m.now(); return !now.CanSwitch && now.Agent != agent })
}

// star is the star of the favorites, full once there are any.
func (m modelPicker) star(on func() bool, tone func(on bool) s.Color) {
	full := live.Of(func() bool { return on() || len(m.list().Favorites) > 0 })
	live.From(full, func(full bool) {
		icon := kit.AgentStarOutlineIcon
		if full {
			icon = kit.AgentStarFilledIcon
		}
		icon.StandardView(live.Of(func() s.Color { return tone(on()) }))
	})
}

// count is how many favorites there are.
func (m modelPicker) count(n func() int) {
	live.Show(func() bool { return n() > 0 }, func() {
		ui.Text(live.Of(func() string { return strconv.Itoa(n()) })).Style(s.FontSize(kit.FontCaption), s.FontFeatures("tnum"), s.TextColor(m.Tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
	})
}

// railRow is a line of the rail. locked is for an agent the chat cannot go to.
func (m modelPicker) railRow(key, label, scope string, locked func() bool, icon func(on func() bool), tail func()) {
	surf, on := m.surf(), m.shown(scope)
	row := ui.ButtonBase().Key(key).Label(label).AccessSelected(on).Style(s.Width(s.Fill), s.Height(28), s.NoShrink(true), s.Padding(0, 8), s.Radius(7), s.Gap(6), s.Justify(s.Start),
		s.Hover(s.Background(surf.RowHover)), s.Pressed(s.Background(m.P.Pressed)), kit.Holds(on, s.Background(surf.SegmentActiveBg)), s.Disabled(s.Opacity(.4)))
	if locked != nil {
		row.Disabled(locked).Tooltip(live.Of(func() string {
			if locked() {
				return m.Tx.ComposerPickerAgentLockedFmt(m.list().Name)
			}
			return ""
		}))
	}
	row.Children(func() {
		ui.Row().Style(s.Width(kit.UIIconSize), s.Height(kit.UIIconSize), s.Justify(s.Center), s.NoShrink(true)).Children(func() { icon(on) })
		ui.Text(label).Style(s.FontSize(kit.FontLabel), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0), s.TextColor(m.Tones.Secondary), s.When(on, s.TextColor(m.P.Text), s.FontWeight(kit.WeightStrong)))
		ui.Box().Style(s.Grow(1))
		tail()
	}).OnClick(func() { m.turnTo(scope) })
}

// pills are the agents in a strip over the models, on a phone. The one that is
// picked comes first.
func (m modelPicker) pills() {
	edge, scroll := m.surf().PopoverBg, &ui.ScrollState{}
	edge.A = 255
	strip := ui.ScrollView().Key("model-sheet-scope-scroll").TrackScroll(scroll).ScrollbarAxes(false, false).Style(s.Overflow(s.ScrollX), s.Margin(0, -14), s.NoShrink(true))
	strip.Children(func() {
		ui.Row().Style(s.Gap(6), s.Padding(2, 16)).Children(func() {
			favorites := live.Of(func() int { return len(m.list().Favorites) })
			m.pill("model-sheet-fav", m.Tx.AgentModelFavorites(), ComposerScopeFavorites, nil, func(on func() bool) { m.star(on, m.pillTone) }, func() { m.count(favorites) })
			live.Each(func() []ComposerAgentSpec {
				agents := m.list().Agents
				out := make([]ComposerAgentSpec, 0, len(agents))
				for _, first := range []bool{true, false} {
					for _, a := range agents {
						if (a.ID == m.now().Agent) == first {
							out = append(out, a)
						}
					}
				}
				return out
			}, agentSpecID, func(id string, agent func() ComposerAgentSpec) {
				spec := live.Read(agent)
				m.pill("model-sheet-ag-"+id, spec.Label, id, m.lockedOut(id), func(on func() bool) {
					spec.Icon.DrawView(13, live.Of(func() s.Color { return m.pillTone(on()) }), 0, false).Style(s.NoShrink(true))
				}, func() {})
			})
		})
	})
	kit.FadeStripEdges(strip, scroll, edge)
}

func (m modelPicker) pillTone(on bool) s.Color {
	if on {
		return m.P.Accent
	}
	return m.Tones.Tertiary
}

func (m modelPicker) pill(key, label, scope string, locked func() bool, icon func(on func() bool), tail func()) {
	surf, on := m.surf(), m.shown(scope)
	pill := ui.ButtonBase().Key(key).Label(label).AccessSelected(on).Style(s.Height(34), s.Padding(0, 12), s.Radius(17), s.Gap(5), s.NoShrink(true),
		s.Background(surf.SegmentTrackBg), s.When(on, s.Background(surf.SegmentActiveBg), s.BorderWidth(1), s.BorderColor(m.P.Accent.Alpha(.35))),
		s.Pressed(s.Background(m.P.Pressed)), s.Disabled(s.Opacity(.42)))
	if locked != nil {
		pill.Disabled(locked)
	}
	kit.ApplyTouchPressScale(pill, .95, kit.MotionContextDisabled())
	pill.Children(func() {
		icon(on)
		ui.Text(label).Style(s.FontSize(kit.FontBody), s.SingleLine(true), s.TextColor(m.Tones.Secondary), s.When(on, s.TextColor(m.P.Text), s.FontWeight(kit.WeightStrong)))
		tail()
	}).OnClick(func() {
		kit.PlayTouchHapticSelection()
		ui.Current().Blur()
		m.turnTo(scope)
	})
}
