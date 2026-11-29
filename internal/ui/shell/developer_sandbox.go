package shell

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func (ctl *Controller) renderDeveloperSandboxSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := ctl.host.Messages(c)
	ids := ctl.host.FakeAgentSessionIDs()

	desc := tx.DevSandboxDesc()
	if len(ids) > 0 {
		desc = tx.DevSandboxActiveFmt(len(ids))
	}

	kit.SettingsHeading(c, p, tx.DevSandboxHeading(), true)
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.DevSandboxTitle(), desc, func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if len(ids) > 0 {
					kit.SettingsDangerButton(c, "dev-sandbox-reset", p, tx.DevSandboxResetAction()).
						OnClick(func() {
							ctl.host.ResetFakeAgentSessions()
						})
				}
				kit.SettingsSwitchKeyed(c.Key("dev-fake-agent-sandbox-switch"), ctl.host.FakeAgentSandboxFlag()).
					Label(tx.DevSandboxTitle()).
					OnChange(func() {
						if *ctl.host.FakeAgentSandboxFlag() {
							ctl.host.PreferencesChanged()
							ctl.host.RefreshFakeProviderStatusAsync()
						} else {
							ctl.host.ClearFakeEngineComposerOverrides()
							ctl.host.PreferencesChanged()
						}
					})
			})
		})
	})
}
