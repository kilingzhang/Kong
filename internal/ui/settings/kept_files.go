package settings

import (
	"slices"
	"strconv"

	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
)

// keptFilesSection lets the user choose how much of other computers' files
// stays on this device.
func (s *Controller) keptFilesSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	files := &s.host.Prefs().Files
	kit.SettingsHeading(c, p, tx.KeptFilesHeading())
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.KeptFilesLimitTitle(), tx.KeptFilesLimitDesc(), func() {
			chosen := strconv.Itoa(files.KeepGB)
			amounts := prefs.KeepGBChoices
			if !slices.Contains(amounts, files.KeepGB) {
				amounts = slices.Sorted(slices.Values(append(slices.Clone(amounts), files.KeepGB)))
			}
			options := make([]kit.SelectOption, len(amounts))
			for i, gb := range amounts {
				options[i] = kit.SelectOption{Value: strconv.Itoa(gb), Label: tx.KeptFilesSizeFmt(gb)}
			}
			kit.SettingsSelect(c.Key("kept-files-limit"), &chosen, options).
				MinWidth(110).Label(tx.KeptFilesLimitTitle()).OnChange(func() {
				files.KeepGB, _ = strconv.Atoi(chosen)
				s.host.PreferencesChanged()
			})
		})
		kit.SettingsRule(c, p)
		used, known := s.host.KeptFilesUse()
		amount := ""
		if known {
			amount = kit.FormatBytesIEC(uint64(used))
		}
		kit.SettingsRow(c, p, tx.KeptFilesUsedTitle(), amount, func() {
			clear := kit.SettingsButton(c, "kept-files-clear", p, tx.KeptFilesClear()).
				Disabled(used == 0).
				OnClick(s.host.ClearKeptFiles)
			if used == 0 {
				clear.Opacity(0.45)
			}
		})
	})
}
