package settings

import (
	"slices"
	"strconv"

	"github.com/egoist/mygo/style"

	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// keptFilesSection lets the user choose how much of other computers' files
// stays on this device.
func (s *page) keptFilesSection(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	files := &s.host.Prefs().Files
	kit.SettingsHeading(p, tx.KeptFilesHeading())
	kit.SettingsCard(card, func() {
		kit.SettingsRow(p, tx.KeptFilesLimitTitle(), tx.KeptFilesLimitDesc(), func() {
			pick("kept-files-limit", tx.KeptFilesLimitTitle(), func() string { return strconv.Itoa(files.KeepGB) }, func() []kit.SelectOption {
				amounts := prefs.KeepGBChoices
				if !slices.Contains(amounts, files.KeepGB) {
					amounts = slices.Sorted(slices.Values(append(slices.Clone(amounts), files.KeepGB)))
				}
				options := make([]kit.SelectOption, len(amounts))
				for i, gb := range amounts {
					options[i] = kit.SelectOption{Value: strconv.Itoa(gb), Label: tx.KeptFilesSizeFmt(gb)}
				}
				return options
			}, func(chosen string) {
				files.KeepGB, _ = strconv.Atoi(chosen)
				s.host.PreferencesChanged()
			}).Style(style.MinWidth(110))
		})
		kit.SettingsRule(p)
		kit.SettingsRow(p, tx.KeptFilesUsedTitle(), func() string {
			if used, known := s.host.KeptFilesUse(); known {
				return kit.FormatBytesIEC(uint64(used))
			}
			return ""
		}, func() {
			kit.SettingsButton("kept-files-clear", p, tx.KeptFilesClear()).
				Disabled(live.Of(func() bool { used, _ := s.host.KeptFilesUse(); return used == 0 })).
				Style(style.Disabled(style.Opacity(.225))).OnClick(s.host.ClearKeptFiles)
		})
	})
}
