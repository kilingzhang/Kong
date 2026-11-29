package main

import (
	"kong/internal/agentproto"
	"kong/internal/client/prefs"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func (a *app) fakeAgentSessionIDs() []string {
	if a == nil {
		return nil
	}
	var ids []string
	for _, s := range a.agent.index.Sessions {
		if s.IsSubagent() {
			continue
		}
		if sid, _ := splitServerEntityID(s.ID); sid != localServerID {
			continue
		}
		if s.EffectiveEngine() == agentproto.EngineFake {
			ids = append(ids, s.ID)
		}
	}
	return ids
}

func (a *app) clearFakeEngineComposerOverrides() {
	if a == nil {
		return
	}
	for pid, sel := range a.prefs.Composer.Projects {
		if agentproto.NormalizeEngine(sel.Engine) == agentproto.EngineFake {
			a.setComposerSelectionForProjectFull(pid, prefs.ComposerProjectSelection{})
		}
	}
	if a.layout == nil {
		return
	}
	for _, blk := range a.layout.Blocks {
		if blk == nil || blk.Kind != blockKindAgentChat {
			continue
		}
		pv := a.agent.ensurePaneView(blk.ID)
		if agentproto.NormalizeEngine(pv.pickerUI.engineOverride) != agentproto.EngineFake {
			continue
		}
		if blk.SessionID != "" {
			if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.EffectiveEngine() == agentproto.EngineFake {
				continue
			}
		}
		pv.pickerUI.engineOverride = ""
		pv.pickerUI.modelOverride = ""
		pv.pickerUI.effortOverride = ""
		pv.composerSelApplied = paneComposerProjectSelection(pv)
	}
}

func (a *app) resetFakeAgentSessions() {
	ids := a.fakeAgentSessionIDs()
	if len(ids) > 0 {
		a.agentDeleteSessions(ids)
	}
}

func (a *app) renderDeveloperSandboxSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	ids := a.fakeAgentSessionIDs()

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
							a.resetFakeAgentSessions()
						})
				}
				kit.SettingsSwitchKeyed(c.Key("dev-fake-agent-sandbox-switch"), &a.prefs.Developer.FakeAgentSandbox).
					Label(tx.DevSandboxTitle()).
					OnChange(func() {
						if a.prefs.Developer.FakeAgentSandbox {
							a.preferencesChanged()
							a.refreshFakeProviderStatusForServerAsync(localServerID)
						} else {
							a.clearFakeEngineComposerOverrides()
							a.preferencesChanged()
						}
					})
			})
		})
	})
}
