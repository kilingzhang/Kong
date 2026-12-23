package settings

import (
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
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
	Err         string
}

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
	if raw == "" {
		s.DefaultOpener.HasCurrent = false
		s.DefaultOpener.Err = ""
		return
	}
	info, err := s.host.InspectFileExtensionDefault(raw)
	if err != nil {
		s.DefaultOpener.HasCurrent = false
		s.DefaultOpener.Err = err.Error()
		return
	}
	s.DefaultOpener.Current = info
	s.DefaultOpener.HasCurrent = true
	s.DefaultOpener.Err = ""
	if s.DefaultOpener.Presets == nil {
		s.DefaultOpener.Presets = make(map[string]FileAssociationStatus)
	}
	if _, isPreset := s.DefaultOpener.Presets[info.Extension]; isPreset {
		s.DefaultOpener.Presets[info.Extension] = info
	}
}

func (s *Controller) setDefaultOpenerForExt(raw string) {
	info, err := s.host.SetKongDefaultForExtension(raw)
	if err != nil {
		s.DefaultOpener.Err = err.Error()
		if info.Extension != "" {
			s.DefaultOpener.Current = info
			s.DefaultOpener.HasCurrent = true
		}
		return
	}
	s.DefaultOpener.Current = info
	s.DefaultOpener.HasCurrent = true
	s.DefaultOpener.Err = ""
	if s.DefaultOpener.Presets == nil {
		s.DefaultOpener.Presets = make(map[string]FileAssociationStatus)
	}
	if _, isPreset := s.DefaultOpener.Presets[info.Extension]; isPreset {
		s.DefaultOpener.Presets[info.Extension] = info
	}
}

func (s *Controller) defaultOpenerSummaryCard(c *ui.Context, p kit.Palette, card ui.Color) {
	if !s.host.PlatformDesktop() || runtime.GOOS != "darwin" {
		return
	}
	tx := s.host.Tx(c)
	kit.SettingsCardGap(c)
	kit.SettingsCard(c, card, func() {
		kit.SettingsDrillRow(c, "general-default-opener-row", p, tx.DefaultOpenerTitle(), tx.DefaultOpenerRowDesc(), "", func() {
			s.NavigateSubpage("default_opener")
			s.refreshDefaultOpenerPresets()
		})
	})
}

func (s *Controller) generalDefaultOpenerSubpage(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	s.ensureDefaultOpenerLoaded()

	kit.SettingsCard(c, card, func() {
		ui.Row(c).FillWidth().Padding(12, 16).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, tx.DefaultOpenerIntroTitle()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text)
				ui.Text(c, tx.DefaultOpenerIntroDesc()).FontSize(kit.FontLabel).TextColor(p.Muted).MaxLines(4)
			})
			kit.SettingsButton(c, "default-opener-refresh", p, tx.DefaultOpenerRefresh()).
				OnClick(func() { s.refreshDefaultOpenerPresets() })
		})
	})

	kit.SettingsHeading(c, p, tx.DefaultOpenerExtLabel())
	kit.SettingsCard(c, card, func() {
		ui.Column(c).FillWidth().Padding(12, 16).Gap(10).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				in := ui.TextInputBase(c.Key("default-opener-ext-input"), &s.DefaultOpener.ExtInput).
					Grow(1).MinWidth(0).Height(30).Padding(0, 10, 0, 10).Radius(6).
					Background(p.Pane).Border(1, p.Border).
					Font(s.host.MonoFontFamily()).FontSize(kit.FontBody).TextColor(p.Text).
					Placeholder(tx.DefaultOpenerExtPlaceholder()).PlaceholderColor(p.Tertiary).
					Label(tx.DefaultOpenerExtLabel()).SingleLine()
				in.OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEnter {
						s.inspectDefaultOpenerInput()
						return true
					}
					return false
				})
				kit.SettingsButton(c, "default-opener-check", p, tx.DefaultOpenerCheck()).
					OnClick(func() { s.inspectDefaultOpenerInput() })
				canApply := strings.TrimSpace(s.DefaultOpener.ExtInput) != "" &&
					(!s.DefaultOpener.HasCurrent || (s.DefaultOpener.Current.CanSetDefault && !s.DefaultOpener.Current.IsKongDefault))
				kit.SettingsPrimaryButton(c, "default-opener-set", p, tx.DefaultOpenerSetDefault()).
					Disabled(!canApply).
					OnClick(func() {
						s.setDefaultOpenerForExt(s.DefaultOpener.ExtInput)
					})
			})
			if s.DefaultOpener.HasCurrent {
				s.renderDefaultOpenerStatusLine(c, p, tx, s.DefaultOpener.Current)
			}
			if s.DefaultOpener.Err != "" {
				ui.Text(c, s.DefaultOpener.Err).FontSize(kit.FontLabel).TextColor(p.Danger).MaxLines(3)
			}
		})
	})

	kit.SettingsHeading(c, p, tx.DefaultOpenerPresetsHeading())
	kit.SettingsCard(c, card, func() {
		for i, ext := range defaultOpenerPresetExts {
			if i > 0 {
				kit.SettingsRule(c, p)
			}
			info, ok := s.DefaultOpener.Presets[ext]
			if !ok {
				info = FileAssociationStatus{Extension: ext}
			}
			s.renderDefaultOpenerPresetRow(c, p, tx, info)
		}
	})
}

func (s *Controller) renderDefaultOpenerStatusLine(c *ui.Context, p kit.Palette, tx locales.Messages, info FileAssociationStatus) {
	statusText := defaultOpenerStatusText(tx, info)
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "."+info.Extension).Font(s.host.MonoFontFamily()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text)
		if info.UTI != "" {
			ui.Text(c, "("+info.UTI+")").Font(s.host.MonoFontFamily()).FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine().Ellipsis("…")
		}
		ui.Box(c).Grow(1)
		col := p.Muted
		if info.IsKongDefault {
			col = p.Accent
		}
		ui.Text(c, statusText).FontSize(kit.FontLabel).TextColor(col).SingleLine().Ellipsis("…")
	})
	if !info.CanSetDefault {
		ui.Text(c, tx.DefaultOpenerBundleRequired()).FontSize(kit.FontCaption).TextColor(p.Muted).MaxLines(2)
	}
}

func (s *Controller) renderDefaultOpenerPresetRow(c *ui.Context, p kit.Palette, tx locales.Messages, info FileAssociationStatus) {
	ext := info.Extension
	detail := defaultOpenerStatusText(tx, info)
	kit.SettingsRow(c, p, "."+ext, detail, func() {
		if info.IsKongDefault {
			ui.Text(c, tx.DefaultOpenerAlreadyDefault()).FontSize(kit.FontLabel).TextColor(p.Accent).SingleLine()
			return
		}
		kit.SettingsButton(c, "default-opener-preset-"+ext, p, tx.DefaultOpenerSetDefault()).
			Disabled(!info.CanSetDefault).
			OnClick(func() {
				s.DefaultOpener.ExtInput = ext
				s.setDefaultOpenerForExt(ext)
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
