package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
	"strings"
)

func (a *app) renderSettingsContent(c *ui.Context, p kit.Palette, m kit.UIMetrics, inWindow, stacked bool) {
	tx := a.tx(c)
	sidebar, contentBg, card, search, selected, _, _, _ := kit.AppSettingsSurfaces(c.Theme().Dark, p)
	s := &a.settings
	c.OnShortcut(ui.Cmd, ui.KeyF, func() { s.searchHandle.Focus(c) })
	if !inWindow {
		a.registerShortcuts(c)
	}
	c.OnShortcut(ui.Alt, ui.KeyLeft, func() { s.moveHistory(-1); a.shortcutSettingsDidNavigate(); a.refreshActiveSettingsTargetData(false) })
	c.OnShortcut(ui.Alt, ui.KeyRight, func() { s.moveHistory(1); a.shortcutSettingsDidNavigate(); a.refreshActiveSettingsTargetData(false) })

	rootRow := ui.Row(c.Key("settings-content-row")).Fill().AlignItems(ui.Stretch)
	if stacked {
		rootRow.Clip()
	}
	availBackW := max(float32(280), a.viewport.UsableW)
	nav, navProgress := a.computeSettingsStackNav(c, rootRow, stacked)
	sc := &settingsNavRenderCtx{
		p: p, m: m, tx: tx, s: s, nav: nav,
		sidebar: sidebar, contentBg: contentBg, card: card, search: search, selected: selected,
		availBackW: availBackW, navProgress: navProgress,
		inWindow: inWindow, stacked: stacked,
	}

	rootRow.Children(func() {
		if !stacked || s.showCategories {
			catEl := a.renderSettingsCategorySidebar(c, sc, "", true)
			if stacked && nav.animating && nav.dir < 0 {
				catEl.Translate(-availBackW*0.22*navProgress, 0)
			}
		}
		if stacked && s.showCategories {
			if nav.animating && nav.dir < 0 && navProgress > 0.01 {
				ui.Box(c.Key("settings-pop-scrim")).Absolute().Fill().IgnoreInput(true).
					Background(ui.RGBA(0, 0, 0, 0.14*navProgress))
			}
			return
		}
		if !stacked {
			sepColor := p.Text.Alpha(.08)
			if c.Preferences().HighContrast {
				sepColor = p.Border
			}
			ui.Box(c).Width(1).FillHeight().Shrink(0).Background(sepColor)
		}
		var underlayWrap ui.Element
		hasUnderlay := stacked && s.subpage == ""
		if hasUnderlay {
			underlayWrap = ui.Column(c.Key("settings-stack-underlay")).Absolute().Fill().ZIndex(0).IgnoreInput(true)
		}
		a.renderSettingsDetailColumn(c, sc, underlayWrap, hasUnderlay)
	})
}

func (a *app) renderSettingsOverlays(c *ui.Context, p kit.Palette) {
	a.serverConfirmation(c, p)
	a.serverUpdateOverlay(c, p)
	a.serverPairingDialog(c, p)
	a.serverP2PDiagnosticsDialog(c, p)
	a.pinPairingDialog(c, p)
	a.cloudImportDialog(c, p)
	if a.targetSupportsSSHOutbound(a.effectiveSettingsTarget()) {
		a.remoteSSHImportDialog(c, p)
	}
	if a.targetSupportsTailscale(a.effectiveSettingsTarget()) {
		a.tailnetSignInDialog(c, p)
	}
	a.codexBinaryConfirmation(c, p)
	a.antigravityBinaryConfirmation(c, p)
	a.externalCLIUninstallConfirmation(c, p)
	a.settingsResetConfirmation(c, p)
	a.renderThemeEditorDialog(c)
	a.archiveDeleteConfirmation(c, p)
	if !a.settings.inWindowOpen {
		t := c.Theme()
		a.renderOrphanWorktreeDeleteModal(c, t, p, a.agentChatTones(t, p), a.agentSurfaces(t, p), a.tx(c))
	}
	a.scheduledTasksOverlays(c, p)
}

func settingsCategoryAvailable(_ settingsCategory) bool {
	return true
}

func settingsCategoryIcon(c *ui.Context, category settingsCategory, size float32) {
	if size <= 24 {
		t := c.Theme()
		glyph := size * .68
		ui.Box(c).Size(size, size).Radius(6).Shrink(0).Center().
			Background(t.Text.Alpha(.055)).Border(.5, t.Text.Alpha(.085)).Children(func() {
			if category.id == "archive" {
				kit.AgentArchiveIcon.View(c, glyph, t.Text.Mix(t.TextMuted, .28))
				return
			}
			if category.id == "worktrees" {
				kit.AgentBranchIcon.View(c, glyph, t.Text.Mix(t.TextMuted, .28))
				return
			}
			ui.Image(c, kit.KubaiIcon(category.id)).Size(glyph, glyph)
		})
		return
	}
	if category.id == "archive" || category.id == "worktrees" {
		t := c.Theme()
		ic := kit.AgentArchiveIcon
		if category.id == "worktrees" {
			ic = kit.AgentBranchIcon
		}
		ui.Box(c).Size(size, size).Radius(7).Shrink(0).Center().
			Background(t.Text.Alpha(.065)).Border(.5, t.Text.Alpha(.095)).Children(func() {
			ic.View(c, size*0.64, t.Text.Mix(t.TextMuted, .22))
		})
		return
	}
	ui.Image(c, kit.KubaiIcon(category.id)).Size(size, size).Shrink(0)
}

func (a *app) settingsAdvancedSubpageRow(c *ui.Context, p kit.Palette, card ui.Color, key, subpage, hint string) {
	tx := a.tx(c)
	kit.SettingsCardGap(c)
	kit.SettingsCard(c, card, func() {
		kit.SettingsDrillRow(c, "settings-advanced-subpage-"+key, p, tx.SettingsAdvancedOptions(), hint, "", func() {
			a.settings.navigateSubpage(subpage)
		})
	})
}

func (a *app) settingsBody(c *ui.Context, p kit.Palette, card ui.Color) {
	s := &a.settings
	catID := settingsCategories[s.selected].id
	a.renderSettingsTargetBanner(c, p, card, a.tx(c))
	resourceProtection := catID == "sessions" && a.targetSupportsResourceProtection(a.effectiveSettingsTarget())
	if resourceProtection && s.subpage == resourceProtectionSettingsPage {
		a.renderResourceProtectionSettings(c, p, card)
		return
	}
	switch catID {
	case "general":
		a.generalSettings(c, p, card)
	case "appearance":
		a.appearanceSettings(c, p, card)
	case "agents":
		a.agentsSettings(c, p, card)
	case "sessions":
		a.sessionsSettings(c, p, card)
	case "scheduled_tasks":
		a.scheduledTasksSettings(c, p, card)
	case "tools":
		a.toolsSettings(c, p, card)
	case "devices":
		a.devicesSettings(c, p, card)
	case "advanced":
		a.advancedSettings(c, p, card)
	}
}

func settingsSubpageParent(subpage string) string {
	switch subpage {
	case "working", "blocked", "error", "done":
		return "notifications"
	default:
		return ""
	}
}

func settingsSubpageDepth(subpage string) int {
	if subpage == "" {
		return 0
	}
	if settingsSubpageParent(subpage) != "" {
		return 2
	}
	return 1
}

func (s *settingsState) navigateUp() {
	if s.subpage == "" {
		s.showCategories = true
		return
	}
	if parent := settingsSubpageParent(s.subpage); parent != "" {
		s.navigateSubpage(parent)
		return
	}
	s.navigate(s.selected)
}

func (s *settingsState) navigateSubpage(page string) {
	if s.subpage == page {
		return
	}
	s.history = append(s.history[:s.position+1], s.selected)
	s.historySubpages = append(s.historySubpages[:s.position+1], page)
	s.position++
	s.subpage = page
}

func (s *settingsState) pageTitle(tx locales.Messages) string {
	return s.subpageTitle(tx, s.subpage)
}

func (s *settingsState) subpageTitle(tx locales.Messages, subpage string) string {
	switch subpage {
	case "":
		return settingsCategoryTitle(tx, settingsCategories[s.selected].id)
	case "notifications":
		return tx.CatNotifications()
	case "working", "blocked", "error", "done":
		return notifStatusTitle(tx, subpage)
	case "shortcuts":
		return tx.CatShortcuts()
	case "updates":
		return tx.UpdatesHeading()
	case "general_advanced", "appearance_advanced", "agents_advanced", "sessions_advanced", "network_advanced", "system_advanced":
		return tx.SettingsAdvancedOptions()
	case "agent_codex":
		return tx.CodexBinTitle()
	case "agent_claude":
		return tx.ClaudeBinTitle()
	case "agent_antigravity":
		return tx.AgyBinTitle()
	case "agent_profiles":
		return tx.SchedProfilesBuiltInHeading()
	case "archive":
		return tx.CatArchive()
	case "import_history":
		return tx.HistoryImportHeading()
	case "worktrees":
		return tx.CatWorktrees()
	case "plugin_artideck":
		return "Artideck"
	case "plugin_translation":
		return tx.ExtTransName()
	case "mobile_devices":
		return tx.DevSettingsHeading()
	case "terminal":
		return tx.CatTerminal()
	case "shared_desktop":
		return tx.RemoteDesktopTitle()
	case "paired_devices":
		return tx.ServerPairedDevices()
	case "tabs":
		return tx.SubpageTabsTitle()
	case "panes":
		return tx.SubpagePanesTitle()
	case "typography":
		return tx.SubpageTypographyTitle()
	case "creative_workshop":
		return tx.CreationSubpageWorkshop()
	case resourceProtectionSettingsPage:
		return tx.ResourceProtectionSettingsTitle()
	default:
		return strings.ToUpper(subpage[:1]) + subpage[1:]
	}
}
