package shell

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func (ctl *Controller) renderDeveloperSandboxSection(p kit.Palette, card s.Color) {
	tx := ctl.host.Tx()
	running := func() int { return len(ctl.host.FakeAgentSessionIDs()) }
	kit.SettingsHeading(p, tx.DevSandboxHeading(), true)
	kit.SettingsCard(card, func() {
		kit.SettingsRow(p, tx.DevSandboxTitle(), live.Of(func() string {
			if n := running(); n > 0 {
				return tx.DevSandboxActiveFmt(n)
			}
			return tx.DevSandboxDesc()
		}), func() {
			ui.Row().Style(s.Gap(8)).Children(func() {
				live.Show(func() bool { return running() > 0 }, func() {
					kit.SettingsDangerButton("dev-sandbox-reset", p, tx.DevSandboxResetAction()).OnClick(ctl.host.ResetFakeAgentSessions)
				})
				kit.SettingsSwitch(live.Field(ctl.host.FakeAgentSandboxFlag)).Label(tx.DevSandboxTitle()).OnChange(func() {
					on := *ctl.host.FakeAgentSandboxFlag()
					if !on {
						ctl.host.ClearFakeEngineComposerOverrides()
					}
					ctl.host.PreferencesChanged()
					if on {
						ctl.host.RefreshFakeProviderStatusAsync()
					}
				})
			})
		})
	})
}
