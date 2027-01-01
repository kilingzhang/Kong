package settings

import (
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

var defaultOpenerPresetExts = []string{"md", "txt", "json", "yaml", "toml", "go", "py", "ts", "log", "csv"}

// FileAssociationStatus mirrors the OS default handler state for one file extension.
type FileAssociationStatus struct {
	Extension       string
	UTI             string
	DefaultAppName  string
	DefaultBundleID string
	IsKongDefault   bool
	CanSetDefault   bool
}

type DefaultOpenerState struct {
	ExtInput    string
	Presets     map[string]FileAssociationStatus
	PresetsInit bool
	Current     FileAssociationStatus
	HasCurrent  bool
	// WaitingExt is the extension macOS has been asked about and has not
	// answered yet.
	WaitingExt string
	Notice     defaultOpenerNotice
}

type defaultOpenerNotice int

const (
	defaultOpenerNoticeNone defaultOpenerNotice = iota
	// The extension could not be read.
	defaultOpenerNoticeUnreadable
	// macOS answered, and another app is still the default.
	defaultOpenerNoticeKept
)

func (s *Controller) ensureDefaultOpenerLoaded() {
	if s.DefaultOpener.Presets == nil {
		s.DefaultOpener.Presets = make(map[string]FileAssociationStatus)
	}
	if !s.DefaultOpener.PresetsInit {
		s.DefaultOpener.PresetsInit = true
		s.refreshDefaultOpenerPresets()
	}
}

func (s *Controller) refreshDefaultOpenerPresets() {
	if s.DefaultOpener.Presets == nil {
		s.DefaultOpener.Presets = make(map[string]FileAssociationStatus)
	}
	for _, ext := range defaultOpenerPresetExts {
		if info, err := s.host.InspectFileExtensionDefault(ext); err == nil {
			s.DefaultOpener.Presets[ext] = info
		}
	}
	if strings.TrimSpace(s.DefaultOpener.ExtInput) != "" {
		s.inspectDefaultOpenerInput()
	}
}

func (s *Controller) inspectDefaultOpenerInput() {
	raw := strings.TrimSpace(s.DefaultOpener.ExtInput)
	s.DefaultOpener.Notice = defaultOpenerNoticeNone
	if raw == "" {
		s.DefaultOpener.HasCurrent = false
		return
	}
	info, err := s.host.InspectFileExtensionDefault(raw)
	if err != nil {
		s.DefaultOpener.HasCurrent = false
		s.DefaultOpener.Notice = defaultOpenerNoticeUnreadable
		return
	}
	s.showDefaultOpenerStatus(info)
}

func (s *Controller) showDefaultOpenerStatus(info FileAssociationStatus) {
	s.DefaultOpener.Current = info
	s.DefaultOpener.HasCurrent = true
	s.storeDefaultOpenerPreset(info)
}

func (s *Controller) storeDefaultOpenerPreset(info FileAssociationStatus) {
	if _, isPreset := s.DefaultOpener.Presets[info.Extension]; isPreset {
		s.DefaultOpener.Presets[info.Extension] = info
	}
}

// setDefaultOpenerFromInput asks macOS to open the typed extension with Kong.
// macOS may ask the user first, so the answer arrives later.
func (s *Controller) setDefaultOpenerFromInput() {
	if s.DefaultOpener.WaitingExt != "" {
		return
	}
	s.inspectDefaultOpenerInput()
	current := s.DefaultOpener.Current
	if !s.DefaultOpener.HasCurrent || current.IsKongDefault || !current.CanSetDefault {
		return
	}
	ext := current.Extension
	s.DefaultOpener.WaitingExt = ext
	go func() {
		info, err := s.host.SetKongDefaultForExtension(ext)
		s.host.PostHubUIUpdate(func() {
			s.DefaultOpener.WaitingExt = ""
			if err == nil {
				s.storeDefaultOpenerPreset(info)
			}
			// The user may have looked up another extension in the meantime.
			if s.DefaultOpener.HasCurrent && s.DefaultOpener.Current.Extension == ext {
				if err == nil {
					s.DefaultOpener.Current = info
				}
				s.DefaultOpener.Notice = defaultOpenerNoticeNone
				if !s.DefaultOpener.Current.IsKongDefault {
					s.DefaultOpener.Notice = defaultOpenerNoticeKept
				}
			}
			s.host.InvalidateAllWindows()
		})
	}()
}

func (s *page) defaultOpenerSummaryCard(p kit.Palette, card style.Color) {
	if !s.onMac() {
		return
	}
	tx := s.host.Tx()
	kit.SettingsCardGap()
	kit.SettingsCard(card, func() {
		kit.SettingsDrillRow("general-default-opener-row", p, tx.DefaultOpenerTitle(), tx.DefaultOpenerRowDesc(), "", func() {
			s.NavigateSubpage("default_opener")
			s.refreshDefaultOpenerPresets()
		})
	})
}

func (s *page) generalDefaultOpenerSubpage(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	st := &s.DefaultOpener
	live.Sync(s.ensureDefaultOpenerLoaded)

	kit.SettingsCard(card, func() {
		ui.Row().Style(style.Width(style.Fill), style.Padding(12, 16), style.Gap(10)).Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
				ui.Text(tx.DefaultOpenerIntroTitle()).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text))
				ui.Text(tx.DefaultOpenerIntroDesc()).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.MaxLines(4))
			})
			kit.SettingsButton("default-opener-refresh", p, tx.DefaultOpenerRefresh()).OnClick(s.refreshDefaultOpenerPresets)
		})
	})

	kit.SettingsHeading(p, tx.DefaultOpenerExtLabel())
	kit.SettingsCard(card, func() {
		ui.Column().Style(style.Width(style.Fill), style.Padding(12, 16), style.Gap(10)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
				kit.SettingsTextField("default-opener-ext-input", live.Field(func() *string { return &st.ExtInput }), tx.DefaultOpenerExtLabel(), tx.DefaultOpenerExtPlaceholder(), 0).
					OnSubmit(s.inspectDefaultOpenerInput).
					Style(style.Grow(1), style.MinWidth(0), style.Font(s.host.MonoFontFamily()))
				kit.SettingsButton("default-opener-check", p, tx.DefaultOpenerCheck()).OnClick(s.inspectDefaultOpenerInput)
				kit.SettingsPrimaryButton("default-opener-set", p, tx.DefaultOpenerSetDefault()).Disabled(live.Of(func() bool {
					return st.WaitingExt != "" || strings.TrimSpace(st.ExtInput) == "" || st.HasCurrent && (!st.Current.CanSetDefault || st.Current.IsKongDefault)
				})).OnClick(s.setDefaultOpenerFromInput)
			})
			live.Show(func() bool { return st.HasCurrent }, func() {
				live.From(func() FileAssociationStatus { return st.Current }, func(info FileAssociationStatus) { s.defaultOpenerStatusLine(p, tx, info) })
			})
			live.From(func() openerRemark { return st.remark(tx) }, func(r openerRemark) {
				if r.text == "" {
					return
				}
				color := p.Muted
				if r.wrong {
					color = p.Danger
				}
				ui.Text(r.text).Style(style.FontSize(kit.FontLabel), style.TextColor(color), style.MaxLines(4))
			})
		})
	})

	kit.SettingsHeading(p, tx.DefaultOpenerPresetsHeading())
	kit.SettingsCard(card, func() {
		for i, ext := range defaultOpenerPresetExts {
			if i > 0 {
				kit.SettingsRule(p)
			}
			s.defaultOpenerPresetRow(p, tx, ext)
		}
	})
}

func (s *page) defaultOpenerStatusLine(p kit.Palette, tx locales.Messages, info FileAssociationStatus) {
	mono := style.Font(s.host.MonoFontFamily())
	ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
		ui.Text("."+info.Extension).Style(mono, style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text))
		if info.UTI != "" {
			ui.Text("("+info.UTI+")").Style(mono, style.FontSize(kit.FontCaption), style.TextColor(p.Tertiary), style.SingleLine(true))
		}
		ui.Box().Style(style.Grow(1))
		color := p.Muted
		if info.IsKongDefault {
			color = p.Accent
		}
		ui.Text(defaultOpenerStatusText(tx, info)).Style(style.FontSize(kit.FontLabel), style.TextColor(color), style.SingleLine(true))
	})
	if !info.CanSetDefault {
		ui.Text(tx.DefaultOpenerBundleRequired()).Style(style.FontSize(kit.FontCaption), style.TextColor(p.Muted), style.MaxLines(2))
	}
}

// openerRemark is what the page says about the extension that was looked up
// last.
type openerRemark struct {
	text  string
	wrong bool
}

func (st *DefaultOpenerState) remark(tx locales.Messages) openerRemark {
	switch {
	case st.HasCurrent && st.WaitingExt == st.Current.Extension:
		return openerRemark{text: tx.DefaultOpenerWaiting()}
	case st.Notice == defaultOpenerNoticeUnreadable:
		return openerRemark{tx.DefaultOpenerUnreadable(), true}
	case st.Notice == defaultOpenerNoticeKept && st.Current.DefaultAppName != "":
		return openerRemark{text: tx.DefaultOpenerKeptFmt(st.Current.DefaultAppName, st.Current.Extension)}
	case st.Notice == defaultOpenerNoticeKept:
		return openerRemark{text: tx.DefaultOpenerKeptNoAppFmt(st.Current.Extension)}
	}
	return openerRemark{}
}

func (s *page) defaultOpenerPresetRow(p kit.Palette, tx locales.Messages, ext string) {
	st := &s.DefaultOpener
	info := live.Of(func() FileAssociationStatus { return st.Presets[ext] })
	kit.SettingsRow(p, "."+ext, func() string {
		if st.WaitingExt == ext {
			return tx.DefaultOpenerWaiting()
		}
		return defaultOpenerStatusText(tx, info())
	}, func() {
		ui.Show(func() bool { return info().IsKongDefault }, func() {
			ui.Text(tx.DefaultOpenerAlreadyDefault()).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Accent), style.SingleLine(true))
		}, func() {
			kit.SettingsButton("default-opener-preset-"+ext, p, tx.DefaultOpenerSetDefault()).
				Disabled(live.Of(func() bool { return !info().CanSetDefault || st.WaitingExt != "" })).
				OnClick(func() {
					st.ExtInput = ext
					s.setDefaultOpenerFromInput()
				})
		})
	})
}

func defaultOpenerStatusText(tx locales.Messages, info FileAssociationStatus) string {
	if info.IsKongDefault {
		return tx.DefaultOpenerAlreadyDefault()
	}
	if info.DefaultAppName != "" {
		return tx.DefaultOpenerCurrentFmt(info.DefaultAppName)
	}
	return tx.DefaultOpenerNoDefault()
}
