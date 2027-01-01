package translation

import (
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// SelectionPopupOpts configures the translation of selected text over a pane.
type SelectionPopupOpts struct {
	P             kit.Palette
	Secondary     s.Color
	Tertiary      s.Color
	CardBg        s.Color
	CardBorder    s.Color
	PopoverBorder s.Color
	Tx            locales.Messages
	// Key names the pane.
	Key string
	// Popup is what there is to show, nil for nothing.
	Popup   func() *SelectionPopup
	Dismiss func()
	Retry   func()
}

// RenderSelectionPopup renders the translation of the text selected in host
// beside it, or as a sheet on a phone.
func (ctrl *Controller) RenderSelectionPopup(host ui.Element, o SelectionPopupOpts) {
	if ctrl == nil || ctrl.host == nil {
		return
	}
	v := selectionView{SelectionPopupOpts: o, ctrl: ctrl}
	v.P.SurfaceRaised.A = 255
	live.From(ctrl.host.UseAdaptiveSheetViewport, func(sheet bool) {
		if sheet {
			v.sheet()
			return
		}
		v.beside(host)
	})
}

// selectionView draws the translation of selected text.
type selectionView struct {
	SelectionPopupOpts
	ctrl *Controller
	// now is the translation shown, the last one while it leaves.
	now func() SelectionPopup
}

// showing has the view show what it is asked to, and keep it as it leaves.
func (v selectionView) showing() selectionView {
	var last SelectionPopup
	live.Sync(func() {
		if pop := v.Popup(); pop != nil {
			last = *pop
		}
	})
	v.now = live.Memo(func() SelectionPopup { return last })
	return v
}

func (v selectionView) sheet() {
	v = v.showing()
	open := live.Via(func() bool { return v.Popup() != nil }, func(on bool) {
		if !on {
			v.Dismiss()
		}
	})
	kit.Dialog(open, kit.DialogOpts{Key: "sel-tr-dialog-" + v.Key, Title: v.Tx.ExtTransName(), Width: 420, Top: 12, Side: 12, Bottom: 12, Gap: 8,
		Ground: v.P.SurfaceRaised, Edge: v.PopoverBorder, Shade: 0.36, Shadow: s.BoxShadow{Y: 5, Blur: 18, Color: s.RGBA(0, 0, 0, 0.22)}, Head: 56,
	}, func(ui.Element, kit.DialogRoom) { v.content() })
}

// beside shows it below what is selected, or below host when that is not known.
func (v selectionView) beside(host ui.Element) {
	type place struct {
		open bool
		at   ui.Rect
	}
	live.From(func() place {
		pop := v.Popup()
		if pop == nil {
			return place{}
		}
		return place{true, pop.Anchor}
	}, func(now place) {
		if !now.open {
			return
		}
		v, place := v.showing(), ui.Placement{Side: ui.SideBottom, Align: s.Start, EdgeMargin: 10}
		if at := now.at; at.W <= 0 || at.H <= 0 {
			ui.AttachTo(host, place, v.card)
			return
		}
		ui.Overlay(func() {
			selected := ui.Box().Style(s.Position(s.Absolute), s.Left(now.at.X), s.Top(now.at.Y), s.Width(now.at.W), s.Height(now.at.H)).IgnoreInput(true)
			ui.AttachTo(selected, place, v.card)
		})
	})
}

func (v selectionView) card(panel ui.Element) {
	panel.Role(ui.RolePopup).Label(v.Tx.ExtTransName()).Style(s.Width(400), s.MaxWidth(s.Percent(92)), s.Padding(12), s.Radius(12), s.Gap(8),
		s.Background(v.P.SurfaceRaised), s.BorderWidth(0.5), s.BorderColor(v.PopoverBorder),
		s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, kit.MapBoolFloat(kit.IsDark(), 0.38, 0.16))})).
		OnPressOutside(v.Dismiss).OverlayShortcut(0, ui.KeyEscape, v.Dismiss).Children(v.content)
}

func (v selectionView) content() {
	v.heading()
	ui.Row().Style(s.Width(s.Fill), s.Padding(6, 8), s.Radius(7), s.Gap(7), s.Align(s.Stretch), s.Background(v.P.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(v.CardBorder.Alpha(0.75))).Children(func() {
		ui.Box().Style(s.Width(2), s.Radius(1), s.Background(v.P.Accent.Alpha(0.45)), s.NoShrink(true))
		ui.Text(func() string { return v.now().SourceText }).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.4), s.TextColor(v.Secondary), s.MaxLines(3), s.Grow(1), s.MinWidth(0))
	})
	ui.DynamicOn(func() string {
		if now := v.now(); !now.Loading {
			return now.ErrText
		}
		return ""
	}, func(why string) {
		if why != "" {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true)).Children(func() {
				ui.Text(why).Selectable().Style(s.FontSize(kit.FontLabel), s.TextColor(v.P.Danger), s.Grow(1), s.MinWidth(120))
				retryButton(v.P, v.P.SurfaceSubtle, v.CardBorder, v.Tx, v.Retry).Style(s.FontWeight(kit.WeightMedium))
			})
			return
		}
		ui.Show(func() bool { return v.now().Translation != "" }, v.translation)
		ui.Show(func() bool { return v.now().Loading }, func() {
			ui.Row().Style(s.Width(s.Fill), s.Padding(2, 0), s.Gap(8)).Children(func() {
				kit.RenderPixelOrbitSpinner(13, kit.IsDark(), v.P, kit.MotionContextDisabled())
				ui.Text(v.Tx.ChatTransTranslating()).Style(s.FontSize(kit.FontLabel), s.TextColor(v.Secondary), s.SingleLine(true))
			})
		})
	})
}

func (v selectionView) heading() {
	ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		kit.GlobeIcon.StandardView(v.P.Accent)
		ui.Text(v.Tx.ExtTransName()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(v.P.Text), s.SingleLine(true))
		ui.Box().Style(s.Padding(1, 6), s.Radius(5), s.Background(v.P.Accent.Alpha(0.12)), s.NoShrink(true)).Children(func() {
			ui.Text(func() string {
				if v.now().Direction == "zh_to_en" {
					return "中文 → EN"
				}
				return "EN → 中文"
			}).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(v.P.Accent), s.SingleLine(true))
		})
		ui.Box().Style(s.Grow(1))
		live.Show(func() bool { return v.ctrl.host.IsTextSpeakable(v.english()) }, v.speak)
		ui.Show(func() bool { now := v.now(); return !now.Loading && now.Translation != "" }, v.copy)
		v.button("close", live.Just(v.Tx.UsageClose()), func() { kit.CloseIcon.StandardView(v.Secondary) }, v.Dismiss)
	})
}

// button is a small button at the head, bare at rest.
func (v selectionView) button(key string, label func() string, content, act func()) ui.Element {
	return ui.ButtonBase().Key(key).Label(label).Tooltip(label).Style(s.Width(24), s.Height(24), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		kit.Hovered(s.Background(v.P.Hover)), s.Pressed(s.Background(v.P.Pressed))).Children(content).OnClick(act)
}

// english is what there is in English to read out, the text or its translation.
func (v selectionView) english() string {
	now := v.now()
	switch {
	case now.Direction != "zh_to_en":
		return now.SourceText
	case now.Loading:
		return ""
	}
	return now.Translation
}

func (v selectionView) speak() {
	speaking := live.Of(func() bool { return v.ctrl.host.IsSpeakingText(v.english()) })
	btn := v.button("speak", func() string {
		if speaking() {
			return v.Tx.ChatSelectionStopSpeakingTip()
		}
		return v.Tx.ChatSelectionSpeak()
	}, func() {
		ui.Show(speaking, func() { kit.SpeakerMutedIcon.StandardView(s.Color{}) }, func() { kit.SpeakerLoudIcon.StandardView(s.Color{}) })
	}, func() { v.ctrl.host.ToggleSpeakText(v.english(), "en-US") })
	btn.Style(s.TextColor(v.Secondary), s.Background(v.P.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(v.CardBorder),
		kit.Holds(speaking, s.TextColor(v.P.AccentOnContainer), s.Background(v.P.AccentContainer), s.BorderColor(v.P.Accent.Alpha(0.30))))
}

func (v selectionView) copy() {
	copied, copy := kit.CopySays()
	label := func() string {
		if copied() {
			return v.Tx.ServerCopied()
		}
		return v.Tx.ServerCopy()
	}
	ui.ButtonBase().Key("copy").Label(label).Tooltip(label).Style(s.Height(24), s.Padding(0, 8), s.Radius(6), s.Gap(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.Background(v.P.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(v.CardBorder), s.TextColor(v.Secondary)).Children(func() {
		kit.SwappingIcon(copied, func() { kit.CopyIcon.StandardView(s.Color{}) }, func() { kit.CheckIcon.StandardView(v.P.Accent) })
		ui.Text(label).Style(s.FontSize(kit.FontCaption), s.SingleLine(true))
	}).OnClick(func() { copy(v.now().Translation) })
}

func (v selectionView) translation() {
	host := v.ctrl.host
	size, line := live.Pair(func() (float32, float32) { return host.ContentFontSize(), host.ProseLineHeight() })
	ui.ScrollView().Style(s.Width(s.Fill), s.MinWidth(0), s.MaxHeight(320)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(8)).Children(func() {
			ui.Text(func() string { return v.now().Translation }).Selectable().Style(s.FontSize(size), s.LineHeight(line), s.TextColor(v.P.Text), s.Width(s.Fill), s.MinWidth(0))
			live.From(func() []agentproto.TranslationPhrase {
				if now := v.now(); !now.Loading {
					return now.Phrases
				}
				return nil
			}, func(phrases []agentproto.TranslationPhrase) {
				if len(phrases) == 0 {
					return
				}
				ground := v.CardBg.Alpha(kit.MapBoolFloat(kit.IsDark(), 0.72, 0.56))
				ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.MarginTop(4), s.Padding(9, 11), s.Radius(9), s.Gap(7), s.Background(ground), s.BorderWidth(0.5), s.BorderColor(v.CardBorder.Alpha(0.75))).Children(func() {
					ui.Text(v.Tx.ChatTransExpressionsFmt(strconv.Itoa(len(phrases)))).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(v.Secondary))
					phraseLook{p: v.P, secondary: v.Secondary, tertiary: v.Tertiary, border: v.CardBorder, size: kit.FontLabel, gap: 2, between: 5, line: 1.45}.list(phrases)
				})
			})
		})
	})
}
