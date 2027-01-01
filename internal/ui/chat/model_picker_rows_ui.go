package chat

import (
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// modelRowKey tells the rows of the models apart.
type modelRowKey struct{ agent, model string }

func (r composerModelRowItem) key() modelRowKey { return modelRowKey{r.Engine, r.Value} }

// loading reports whether the models that are to show are still being read.
func (m modelPicker) loading() bool {
	l := m.list()
	return l.Query == "" && l.Scope != ComposerScopeFavorites && m.Host.ModelCatalogLoadingForEngine(m.now().Server, l.Scope)
}

// rows are the models, or what there is to do where there are none. high is how
// much of them shows.
func (m modelPicker) rows(high func() float32) {
	rows := live.Of(func() []composerModelRowItem { return m.list().Rows })
	loading := live.Of(m.loading)
	reads := func(top float32) {
		ui.Row().Style(s.Width(s.Fill), s.Padding(top, 10)).Children(func() {
			ui.Text(m.Tx.ExplorerLoading()).Style(s.FontSize(kit.FontLabel), s.TextColor(m.Tones.Tertiary), s.SingleLine(true))
		})
	}
	live.Show(func() bool { return len(rows()) > 0 }, func() {
		row, gap := float32(30), float32(2)
		if m.sheet {
			row, gap = 46, 4
		}
		kit.NearRows(rows, composerModelRowItem.key, row, gap, func(_ modelRowKey, of func() composerModelRowItem) {
			live.From(of, m.row)
		})
		// The default model is there before the others are.
		live.Show(func() bool { r := rows(); return loading() && len(r) == 1 && r[0].Value == "" }, func() { reads(6) })
		live.Show(func() bool { return m.list().Folds }, m.moreButton)
	}, func() {
		live.Show(loading, func() { reads(14) }, func() { m.none(high) })
	})
}

// row is a model with its star.
func (m modelPicker) row(r composerModelRowItem) {
	high, star, end, round, side, gap, size := float32(30), float32(26), float32(12), float32(6), float32(8), float32(6), kit.FontBody
	if m.sheet {
		high, star, end, round, side, gap, size = 46, 44, 8, 10, 10, 8, kit.FontReading
	}
	surf, still := m.surf(), kit.MotionContextDisabled()
	on := live.Of(func() bool { now := m.now(); return r.Engine == now.Agent && r.Value == now.Model })
	ui.Row().Style(s.Width(s.Fill), s.MinHeight(high), s.PaddingRight(end), s.Gap(2)).Children(func() {
		item := ui.ButtonBase().Role(ui.RoleOption).Label(r.Label).AccessSelected(on).Disabled(r.LockedOther).Style(
			s.MinHeight(high), s.Grow(1), s.MinWidth(0), s.Radius(round), s.Padding(0, side), s.Gap(gap), s.Justify(s.Start), s.Disabled(s.Opacity(.42)),
			kit.Hovered(s.Background(surf.RowSelected)), s.When(on, s.Background(surf.RowSelected)), s.Pressed(s.Background(m.P.Pressed)))
		if r.LockedOther {
			item.Tooltip(live.Of(func() string { return m.Tx.ComposerPickerAgentLockedFmt(m.list().Name) }))
		}
		if m.sheet {
			item.Style(s.When(on, s.BorderWidth(.5), s.BorderColor(m.P.Accent.Alpha(.28))))
		}
		kit.ApplyInteractivePressScale(item, .99, 1, still)
		item.Children(func() { m.rowWords(r, on, size) }).OnClick(func() {
			kit.PlayTouchHapticSelection()
			m.Pick(r.Engine, r.Value, m.sheet)
		})
		m.rowStar(r, star)
	})
}

func (m modelPicker) rowWords(r composerModelRowItem, on func() bool, size float32) {
	tone := live.Of(func() s.Color {
		if on() {
			return m.P.Accent
		}
		return m.Tones.Secondary
	})
	ui.Row().Style(s.Width(kit.UIIconSize), s.Height(kit.UIIconSize), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
		switch {
		case r.ShowAgent:
			r.AgentIcon.DrawView(13, tone, 0, false)
		case r.Value == "":
			kit.AgentSparkIcon.StandardView(m.P.Accent)
		default:
			r.AgentIcon.DrawView(12.5, tone, 0, false)
		}
	})
	ui.Text(r.Label).Style(s.FontSize(size), s.Shrink(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"), s.TextColor(m.P.Text), s.When(on, s.FontWeight(kit.WeightStrong)))
	live.Show(on, func() { kit.AgentCheckIcon.StandardView(m.P.Accent).Style(s.NoShrink(true)) })
	ui.Box().Style(s.Grow(1), s.MinWidth(4))
	small := func(text string) ui.Element {
		return ui.Text(text).Style(s.FontSize(kit.FontCaption), s.TextColor(m.Tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
	}
	if r.ShowAgent {
		small(r.AgentLabel)
	}
	can := func(what, label string, icon kit.IconRef) {
		if agentSliceHasModality(r.Modalities, what) {
			ui.Box().Style(s.NoShrink(true)).Label(label).Tooltip(label).Children(func() { icon.StandardView(m.Tones.Tertiary) })
		}
	}
	can("image", m.Tx.AgentModalityVision(), kit.AgentVisionIcon)
	can("audio", m.Tx.AgentModalityAudio(), kit.AudioWaveIcon)
	if r.Hotkey > 0 {
		small(kit.PlatformCmdKeyText("⌘", "Ctrl+") + strconv.Itoa(r.Hotkey)).Style(s.FontFeatures("tnum"))
	}
}

func (m modelPicker) rowStar(r composerModelRowItem, size float32) {
	on := live.Of(func() bool { return m.gwMgr.IsFavoriteEngineModelForServer(m.now().Server, r.Engine, r.Value) })
	label := live.Of(func() string {
		if on() {
			return m.Tx.AgentModelFavoriteRemove()
		}
		return m.Tx.AgentModelFavoriteAdd()
	})
	star := ui.ButtonBase().Label(label).Tooltip(label).AccessSelected(on).Style(s.Width(size), s.Height(size), s.Radius(8), s.NoShrink(true),
		kit.Hovered(s.Background(m.surf().RowHover)), s.Pressed(s.Background(m.P.Pressed)))
	kit.ApplyTouchPressScale(star, .88, kit.MotionContextDisabled())
	star.Children(func() {
		live.Show(on, func() { kit.AgentStarFilledIcon.StandardView(m.P.Accent) }, func() { kit.AgentStarOutlineIcon.StandardView(m.Tones.Tertiary) })
	}).OnClick(func() {
		kit.PlayTouchHapticLight()
		m.gwMgr.ToggleFavoriteEngineModelForServer(m.now().Server, r.Engine, r.Value)
	})
}

// quietButton is a button with only its word, as wide as the list.
func (m modelPicker) quietButton(key string, label func() string, tone s.Color) ui.Element {
	button := ui.ButtonBase().Key(key).Label(label).Style(s.Width(s.Fill), s.MinHeight(kit.WorkspaceControlSize(26)), s.Radius(8), s.Padding(0, 8), s.NoShrink(true),
		kit.Hovered(s.Background(m.surf().RowHover)), s.Pressed(s.Background(m.P.Pressed)), s.Disabled(s.Opacity(.5)))
	kit.ApplyTouchPressScale(button, .97, kit.MotionContextDisabled())
	return button.Children(func() {
		ui.Text(label).Style(s.FontSize(kit.FontLabel), s.TextColor(tone), s.SingleLine(true))
	})
}

func (m modelPicker) moreButton() {
	m.quietButton("model-show-more", live.Of(func() string {
		if m.UI.Expanded {
			return "‹ " + m.Tx.AgentModelShowLess()
		}
		return m.Tx.AgentModelShowMore() + " ›"
	}), m.Tones.Secondary).OnClick(func() {
		kit.PlayTouchHapticSelection()
		m.UI.Expanded = !m.UI.Expanded
	})
}

func (m modelPicker) refreshes() (string, bool) {
	l := m.list()
	return modelPickerCanRefresh(l.Scope, l.Query)
}

// refreshFoot reads the models of the agent anew. It stays in view under them.
func (m modelPicker) refreshFoot() {
	live.Show(func() bool { _, ok := m.refreshes(); return ok }, func() {
		ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.PaddingTop(6), s.BorderWidth(1, 0, 0, 0), s.BorderColor(m.surf().PopoverBorder)).Children(func() {
			m.quietButton("model-refresh", live.Just(m.Tx.ExtCliRefreshModelsAction()), m.Tones.Tertiary).Disabled(live.Of(func() bool {
				agent, _ := m.refreshes()
				return m.Host.ModelCatalogLoadingForEngine(m.now().Server, agent)
			})).OnClick(func() {
				kit.PlayTouchHapticSelection()
				agent, _ := m.refreshes()
				m.refreshModels(m.now().Server, agent)
			})
		})
	})
}

// noModels says why there is nothing to pick, and what can be done about it.
type noModels struct {
	Say string
	// Browse goes from the empty favorites to the models of this agent.
	Browse string
	// Act is what gets the agent going, and Settings leads to its settings.
	Act      string
	Settings bool
}

// why finds out what keeps the models of the agent from being there, and run
// gets it going.
func (m modelPicker) why() (no noModels, run func()) {
	now, l, tx := m.now(), m.list(), m.Tx
	if l.Query != "" {
		return noModels{Say: tx.AgentModelNoMatches()}, nil
	}
	switch l.Scope {
	case ComposerScopeFavorites:
		return noModels{Say: tx.AgentModelFavoritesEmpty(), Browse: now.Agent}, nil
	case agentproto.EngineClaude:
		st, _ := m.Host.ClaudeStatusForServer(now.Server)
		no = noModels{Say: tx.ClaudeStatusAuthRequired(), Settings: true}
		switch {
		case !st.Installed:
			no.Say = tx.ClaudeStatusMissingBinary()
			if now.Server == kit.LocalServerID {
				no.Act = tx.ClaudeBannerInstallAction()
				run = func() { m.gwMgr.InstallExternalCLIBinaryAsync(agentproto.EngineClaude) }
			}
		case st.AuthStatus == agentproto.ClaudeAuthStatusUnauthenticated:
			no.Act = tx.ClaudeBannerSignInAction()
			run = func() {
				m.Host.RunClaudeRPCForServer(now.Server, "provider.auth.login", map[string]any{"driver": agentproto.EngineClaude}, 20*time.Second)
			}
		}
		return no, run
	case agentproto.EngineAntigravity:
		st, _ := m.AntigravityStatusForServer(now.Server)
		no = noModels{Say: tx.AgyStatusAuthRequired(), Settings: true}
		switch {
		case !st.Installed:
			no.Say = tx.AgyStatusMissingBinary()
		case !st.Account.SignedIn:
			no.Act = tx.AgyBannerSignInAction()
			run = func() {
				m.Host.RunAntigravityAuthRPCForServer(now.Server, "provider.auth.login", map[string]any{"driver": agentproto.EngineAntigravity}, 20*time.Second)
			}
		}
		return no, run
	case agentproto.EngineCodex:
		if has, known := m.Host.EngineInstalledStatusForServer(now.Server, agentproto.EngineCodex); known && !has {
			return noModels{Say: tx.CodexStatusMissingBinary(), Settings: true}, nil
		}
	}
	return noModels{Say: tx.AgentModelNoMatches()}, nil
}

// none stands in the middle of the list while there is nothing in it.
func (m modelPicker) none(high func() float32) {
	ui.Column().Key("model-none").Style(s.Width(s.Fill), s.MinHeight(live.Of(func() float32 { return max(48, high()) })), s.Padding(0, 10), s.Gap(8), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		live.From(func() noModels { no, _ := m.why(); return no }, func(no noModels) {
			say := ui.Text(no.Say).Style(s.FontSize(kit.FontLabel), s.TextColor(m.Tones.Secondary), s.TextAlign(s.Center))
			switch {
			case no.Browse != "":
				say.Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium))
				ui.Text(m.Tx.ComposerPickerFavSubtitle()).Style(s.FontSize(kit.FontLabel), s.TextColor(m.Tones.Tertiary), s.TextAlign(s.Center))
				m.noneButton(m.Tx.ComposerPickerBrowseCurrentFmt(m.list().Name), no.Browse, false, func() { m.turnTo(no.Browse) })
			case no.Settings:
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true), s.Justify(s.Center)).Children(func() {
					if no.Act != "" {
						m.noneButton(no.Act, "", true, func() {
							if _, run := m.why(); run != nil {
								run()
							}
						})
					}
					m.noneButton(m.Tx.AgyBannerSettingsAction(), "", false, func() {
						m.UI.Close()
						m.Host.OpenDeviceSettingsForHost(m.now().Server, "agents")
					})
				})
			default:
				say.Style(s.TextColor(m.Tones.Tertiary))
			}
		})
	})
}

// noneButton is one of its buttons. agent is the one it leads to.
func (m modelPicker) noneButton(label, agent string, main bool, run func()) {
	surf, tone := m.surf(), m.P.Text
	button := ui.ButtonBase().Label(label).Style(s.Height(kit.WorkspaceControlSize(26)), s.Padding(0, 12), s.Radius(8), s.Gap(5))
	if main {
		tone = m.P.AccentOnSolid
		button.Style(s.Background(m.P.Accent))
	} else {
		button.Style(s.Background(surf.SegmentTrackBg), s.BorderWidth(.5), s.BorderColor(surf.PopoverBorder), kit.Hovered(s.Background(surf.RowHover)), s.Pressed(s.Background(m.P.Pressed)))
	}
	kit.ApplyTouchPressScale(button, .96, kit.MotionContextDisabled())
	button.Children(func() {
		if agent != "" {
			kit.EngineBrandIcon(agent).DrawView(12, m.P.Accent, 0, false).Style(s.NoShrink(true))
		}
		ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(tone), s.SingleLine(true))
		if agent != "" {
			kit.AgentChevronRight.StandardView(m.Tones.Tertiary).Style(s.NoShrink(true))
		}
	}).OnClick(func() {
		kit.PlayTouchHapticSelection()
		run()
	})
}

// searchField is the field for a name, which says as much about what it finds
// as fits.
func (m modelPicker) searchField(high, size float32) *ui.TextInputElement {
	in := ui.TextInputBase(live.Field(func() *string { return &m.UI.Query }))
	in.Key("model-picker-search").Label(m.Tx.AgentModelSearchPlaceholder()).Style(s.Grow(1), s.MinWidth(0), s.Height(high), s.FontSize(size),
		s.TextColor(m.P.Text), s.PlaceholderColor(m.Tones.Tertiary))
	in.Placeholder(live.Of(func() string {
		all, short := m.Tx.ComposerPickerSearchAllPlaceholder(), m.Tx.AgentModelSearchPlaceholder()
		room := in.Size().Get().Width
		if !m.now().CanSwitch || room > 0 && ui.ShapeText(all, s.Of(s.FontSize(size)), 0).Width > room-4 {
			return short
		}
		return all
	}))
	return in
}

// search is the field over the models on a computer, ready to be written in.
func (m modelPicker) search() {
	box := ui.Row().Key("model-picker-search-box").Style(s.Width(s.Fill), s.Height(28), s.NoShrink(true), s.Padding(0, 6), s.Gap(6),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.surf().PopoverBorder), s.FocusWithin(s.BorderColor(m.P.Accent)))
	box.Children(func() {
		kit.AgentSearchIcon.StandardView(m.Tones.Tertiary).Style(s.NoShrink(true))
		in := m.searchField(24, kit.FontBody)
		ui.Current().Post(func() { in.Focus() })
	})
}

// sheetSearch is the field on a phone. While it is used, only the models show.
func (m modelPicker) sheetSearch(searches func() bool) {
	surf := m.surf()
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.NoShrink(true)).Children(func() {
		ui.Row().Key("model-picker-search-box").Style(s.Grow(1), s.MinWidth(0), s.Height(38), s.Padding(0, 10), s.Radius(10), s.Gap(6), s.Background(surf.SegmentTrackBg),
			s.BorderWidth(1), s.BorderColor(surf.PopoverBorder.Alpha(.65)), s.FocusWithin(s.BorderColor(m.P.Accent.Alpha(.75)))).Children(func() {
			kit.AgentSearchIcon.StandardView(m.Tones.Tertiary).Style(s.NoShrink(true))
			in := m.searchField(34, kit.FontReading)
			in.OnTextKey(func(k ui.TextKey) bool {
				if k.Key != ui.KeyEscape || strings.TrimSpace(m.UI.Query) == "" {
					return false
				}
				m.UI.Query = ""
				ui.Current().Blur()
				return true
			})
			in.OnFocus(func(on bool) { m.typing.Set(on) })
			live.Show(func() bool { return m.UI.Query != "" }, func() {
				ui.ButtonBase().Label(m.Tx.SidebarSearchClear()).KeepFocus().Style(s.Size(28, 28), s.Radius(14), s.NoShrink(true), s.Pressed(s.Background(m.P.Pressed))).Children(func() {
					kit.CloseIcon.DrawView(12, m.Tones.Tertiary, 0, false)
				}).OnClick(func() {
					kit.PlayTouchHapticLight()
					m.UI.Query = ""
				})
			})
		})
		live.Show(searches, func() {
			cancel := ui.ButtonBase().Key("model-picker-search-cancel").Label(m.Tx.AgentRenameCancel()).Style(s.Height(38), s.Padding(0, 6), s.Radius(8), s.NoShrink(true), s.Pressed(s.Background(m.P.Pressed)))
			kit.ApplyTouchPressScale(cancel, .96, kit.MotionContextDisabled())
			cancel.Children(func() {
				ui.Text(m.Tx.AgentRenameCancel()).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightMedium), s.TextColor(m.P.Accent), s.SingleLine(true))
			}).OnClick(func() {
				kit.PlayTouchHapticLight()
				m.UI.Query = ""
				ui.Current().Blur()
			})
		})
	})
}
