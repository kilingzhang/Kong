package translation

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// PaneChat is the chat a pane shows.
type PaneChat struct {
	SessionID string
	// Engine is the agent it runs, or would.
	Engine      string
	HasMessages bool
}

// SideOrbOpts configures rendering of the floating chat translation orb and popover.
type SideOrbOpts struct {
	P          kit.Palette
	Secondary  s.Color
	Tertiary   s.Color
	CardBorder s.Color
	Tx         locales.Messages
	BlockID    string
	Pane       *PaneState
	Chat       func() PaneChat
	// BottomOffset is how far from the foot of the pane it stands.
	BottomOffset func() float32
}

// SideOrbVisible reports whether the floating chat translation orb should show for sessionID.
func (ctrl *Controller) SideOrbVisible(sessionID string, hasPane, hasMessages bool) bool {
	return ctrl != nil && ctrl.host != nil && hasPane && hasMessages && ctrl.PrefsForSession(sessionID).Enabled &&
		(sessionID == "" || !ctrl.host.IsSubagentSession(sessionID))
}

// SideOrbSize returns the floating orb diameter in points for pointer vs touch input.
func SideOrbSize() float32 {
	if kit.UsesTouchControls() {
		return 42
	}
	return 36
}

// RenderSideOrb renders the floating circular translation orb and its quick popover.
func (ctrl *Controller) RenderSideOrb(o SideOrbOpts) {
	if ctrl == nil || ctrl.host == nil || o.Pane == nil {
		return
	}
	v := orbView{SideOrbOpts: o, ctrl: ctrl, dark: kit.IsDark(), touch: kit.UsesTouchControls()}
	v.now = live.Memo(v.facts)
	live.Show(func() bool {
		at := o.Chat()
		return ctrl.SideOrbVisible(at.SessionID, true, at.HasMessages)
	}, v.orb)
}

// orbView draws the orb of a pane and what it opens.
type orbView struct {
	SideOrbOpts
	ctrl        *Controller
	dark, touch bool
	now         func() orbFacts
}

// orbFacts are the settings of a chat's translation, as its orb shows them.
type orbFacts struct {
	PaneChat
	agent string // what the agent is called
	mode  string
	// on says that the chat is translated, ownChoice that this was chosen for
	// it alone.
	on, ownChoice bool
	agentOn       bool
	learning      bool
}

func (v orbView) facts() orbFacts {
	at := v.Chat()
	tp := v.ctrl.PrefsForSession(at.SessionID)
	return orbFacts{
		PaneChat: at, agent: EngineDisplayLabel(at.Engine), mode: tp.ReadingMode, learning: tp.LearningEnabled,
		on: v.ctrl.EnabledFor(at.SessionID, at.Engine), ownChoice: v.ctrl.ScopeSource(at.SessionID, at.Engine) == "session",
		agentOn: v.ctrl.AgentEnabled(sessionServerID(at.SessionID), at.Engine),
	}
}

func (v orbView) on() bool     { return v.now().on }
func (v orbView) failed() bool { return v.Pane.Err != "" }

// name tells how the chat is translated.
func (v orbView) name() string {
	now, state := v.now(), v.Tx.ChatTransOff()
	if now.on {
		state = v.Tx.ChatTransOn()
	}
	scope := now.agent
	if now.ownChoice {
		scope = v.Tx.ChatTransScopeSession()
	}
	return v.Tx.ChatTransLabel() + ": " + state + " · " + scope + " · " + ReadingModeLabel(v.Tx, now.mode)
}

// commit changes the translation settings of the chat's computer.
func (v orbView) commit(change func(*kongproto.NodeTranslationServiceConfig)) {
	v.ctrl.CommitPluginConfig(sessionServerID(v.Chat().SessionID), change)
}

func (v orbView) orb() {
	size, right := SideOrbSize(), float32(18)
	if live.Read(v.ctrl.host.CompactDockedComposer) {
		right = 12
	}
	open := live.Field(func() *bool { return &v.Pane.ScopeMenuOpen })
	orb := ui.ButtonBase().Key("trans-orb-"+v.BlockID).Label(live.Of(v.name)).Tooltip(live.Of(v.name)).KeepFocus().Style(
		s.Position(s.Absolute), s.Right(right), s.Bottom(live.Of(func() float32 { return max(6, v.BottomOffset()) })), s.ZIndex(27),
		s.Width(size), s.Height(size), s.Radius(size/2), s.Align(s.Center), s.Justify(s.Center),
		s.TextColor(v.Secondary), s.When(live.Of(v.on), s.TextColor(v.P.Accent)))
	if !kit.ApplyMobileFloatingPillGlass(orb, v.P, size/2, orb) {
		shadow := s.Shadow(s.BoxShadow{Y: 4, Blur: 14, Color: s.RGBA(0, 0, 0, kit.MapBoolFloat(v.dark, 0.34, 0.12))})
		orb.Style(shadow, kit.Hovered(shadow), s.Pressed(shadow))
	}
	if !kit.MotionContextDisabled() && !v.touch {
		orb.Style(s.Pressed(s.Scale(0.93)))
	}
	orb.Children(func() {
		live.Show(func() bool { return v.Pane.Busy }, func() {
			kit.RenderPixelOrbitSpinner(15, v.dark, v.P, kit.MotionContextDisabled())
		}, func() { kit.GlobeIcon.StandardView(s.Color{}) })
		live.From(func() s.Color {
			switch {
			case v.failed():
				return v.P.Danger
			case v.on():
				return v.P.Accent
			}
			return s.Color{}
		}, func(color s.Color) {
			if color.IsSet() {
				kit.RenderBadgeDot(6, 1, color, v.P.SurfaceRaised).Style(s.Position(s.Absolute), s.Top(2), s.Right(2))
			}
		})
	})
	kit.BindTouchClick(orb, func() {
		kit.PlayTouchHapticLight()
		open.Set(!open.Get())
	})
	v.popover(orb, open)
}

// popover opens the settings that matter in a chat over its orb.
func (v orbView) popover(orb ui.Element, open *ui.Signal[bool]) {
	kit.PhonePopoverOrSheet(orb, kit.PhonePopoverSheetOpts{
		Key: "trans-orb-sheet-" + v.BlockID, Open: open, Title: v.Tx.ExtTransName(),
		SheetBg: v.P.SurfaceRaised, BorderCol: v.CardBorder, DragHeaderHeight: 56,
		Place: ui.Placement{Side: ui.SideTop, Align: s.End, Offset: 10, EdgeMargin: 10},
	}, func(panel ui.Element, sheet bool) {
		panel.Style(s.Gap(10))
		if !sheet {
			kit.ApplyPillSurfaceSolid(panel, v.P, 14, ui.Element{}).Style(s.Width(276), s.Padding(12, 14),
				s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, kit.MapBoolFloat(v.dark, 0.38, 0.14))}))
		}
		panel.Children(func() {
			v.heading()
			hairline(v.CardBorder.Alpha(0.75))
			v.modes()
			v.switches()
			hairline(v.CardBorder.Alpha(0.65))
			v.settings(sheet, open)
		})
	})
}

func hairline(color s.Color) {
	ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Background(color), s.NoShrink(true))
}

func (v orbView) heading() {
	ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
		ui.Text(v.Tx.ExtTransName()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(v.P.Text), s.SingleLine(true))
		ui.Row().Style(s.Gap(5), s.TextColor(v.Tertiary)).Children(func() {
			live.From(v.on, func(on bool) {
				if on {
					kit.RenderStatusDot(6, v.P.Accent)
					return
				}
				kit.RenderStatusDot(6, v.Tertiary.Alpha(0.55))
			})
			ui.Text(live.Of(func() string {
				if now := v.now(); now.on {
					return v.Tx.ChatTransStatusSessionOnFmt(ReadingModeLabel(v.Tx, now.mode))
				}
				return v.Tx.ChatTransStatusSessionOff()
			})).Style(s.FontSize(kit.FontCaption), s.SingleLine(true), s.MinWidth(0),
				s.When(live.Of(v.on), s.TextColor(v.Secondary), s.FontWeight(kit.WeightMedium)))
		})
	})
}

// modes chooses how a translated reply reads.
func (v orbView) modes() {
	height := float32(24)
	if v.touch {
		height = 34
	}
	ui.Row().Style(s.Width(s.Fill), s.Padding(2), s.Radius(8), s.Gap(2), s.Background(v.P.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(v.CardBorder.Alpha(0.6)),
		s.When(live.Of(func() bool { return !v.on() }), s.Opacity(0.45))).Children(func() {
		for _, mode := range []string{prefs.TranslationModeBilingual, prefs.TranslationModeChinese, prefs.TranslationModeEnglish} {
			label, chosen := ReadingModeLabel(v.Tx, mode), func() bool { return v.now().mode == mode }
			ui.ButtonBase().Key("trans-mode-"+mode).Label(label).Style(s.Grow(1), s.Basis(0), s.Height(height), s.Radius(7), s.Align(s.Center), s.Justify(s.Center),
				s.FontSize(kit.FontCaption), s.TextColor(v.Secondary),
				s.When(live.Of(chosen), s.Background(v.P.SurfaceRaised), s.BorderWidth(0.5), s.BorderColor(v.CardBorder), s.TextColor(v.P.Text), s.FontWeight(kit.WeightStrong)),
			).Children(func() { ui.Text(label).Style(s.SingleLine(true)) }).OnClick(func() {
				v.commit(func(tr *kongproto.NodeTranslationServiceConfig) { tr.Plugin.ReadingMode = mode })
			})
		}
	})
}

func (v orbView) switches() {
	ui.Column().Style(s.Width(s.Fill), s.Gap(9)).Children(func() {
		live.Show(func() bool { return v.now().SessionID != "" }, func() {
			v.toggle("session", live.Just(v.Tx.ChatTransSessionToggleLabel()), v.on, func(on bool) {
				now := v.now()
				if on == now.agentOn {
					v.ctrl.ClearSessionOverride(now.SessionID)
					return
				}
				v.ctrl.SetSessionOverride(now.SessionID, on)
			})
		})
		v.toggle("agent", func() string { return v.Tx.ChatTransScopeAgentDefaultFmt(v.now().agent) }, func() bool { return v.now().agentOn }, func(on bool) {
			now := v.now()
			v.ctrl.SetAgentOverride(sessionServerID(now.SessionID), now.Engine, on)
			if now.SessionID != "" && now.ownChoice && now.on == on {
				v.ctrl.ClearSessionOverride(now.SessionID)
			}
		})
		v.toggle("learn", live.Just(v.Tx.ExtTransLearningLabel()), func() bool { return v.now().learning }, func(on bool) {
			v.commit(func(tr *kongproto.NodeTranslationServiceConfig) { tr.Plugin.LearningEnabled = on })
		})
	})
}

func (v orbView) toggle(key string, label func() string, on func() bool, set func(bool)) {
	height := float32(24)
	if v.touch {
		height = 34
	}
	ui.Row().Key("trans-"+key).Style(s.Width(s.Fill), s.MinHeight(height), s.Gap(10), s.Justify(s.SpaceBetween)).Children(func() {
		ui.Text(live.Of(label)).Style(s.FontSize(kit.FontLabel), s.TextColor(v.P.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
		kit.SettingsSwitch(live.Via(on, set)).Label(live.Of(label)).Style(s.NoShrink(true))
	})
}

// settings leads to all there is to set about translation.
func (v orbView) settings(sheet bool, open *ui.Signal[bool]) {
	height, size := float32(26), kit.FontLabel
	if sheet {
		height, size = 38, kit.FontReading
	}
	lit := s.Of(s.Background(v.P.SurfaceSubtle), s.TextColor(v.P.Text))
	ui.ButtonBase().Key("trans-settings").Label(v.Tx.ChatTransSettings()).Style(s.Width(s.Fill), s.Height(height), s.Padding(0, 4), s.Radius(7), s.Gap(6),
		s.Justify(s.Start), s.Align(s.Center), s.FontSize(size), s.TextColor(v.Secondary), kit.Hovered(lit), s.Pressed(lit)).Children(func() {
		kit.SettingsIcon.StandardView(s.Color{})
		ui.Text(v.Tx.ChatTransSettings()).Style(s.SingleLine(true))
	}).OnClick(func() {
		open.Set(false)
		v.ctrl.host.OpenDeviceSettingsSubpage(sessionServerID(v.Chat().SessionID), "tools", "translation")
	})
}
