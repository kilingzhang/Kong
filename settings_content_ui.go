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
				agentArchiveIcon.View(c, glyph, t.Text.Mix(t.TextMuted, .28))
				return
			}
			if category.id == "worktrees" {
				agentBranchIcon.View(c, glyph, t.Text.Mix(t.TextMuted, .28))
				return
			}
			ui.Image(c, kubaiIcon(category.id)).Size(glyph, glyph)
		})
		return
	}
	if category.id == "archive" || category.id == "worktrees" {
		t := c.Theme()
		ic := agentArchiveIcon
		if category.id == "worktrees" {
			ic = agentBranchIcon
		}
		ui.Box(c).Size(size, size).Radius(7).Shrink(0).Center().
			Background(t.Text.Alpha(.065)).Border(.5, t.Text.Alpha(.095)).Children(func() {
			ic.View(c, size*0.64, t.Text.Mix(t.TextMuted, .22))
		})
		return
	}
	ui.Image(c, kubaiIcon(category.id)).Size(size, size).Shrink(0)
}

func settingsHistoryButton(c *ui.Context, opts settingsHistoryBtnOpts) {
	key, label, icon, disabled, action, p, disableMotion :=
		opts.key, opts.label, opts.icon, opts.disabled, opts.action, opts.p, opts.disableMotion
	b := ui.ButtonBase(c.Key(key)).Size(27, 26).Shrink(0).Center().Radius(6).Label(label).Disabled(disabled)
	if b.Hovered() && !disabled {
		b.Background(p.Hover)
	}
	pressTarget := float32(1)
	if b.Pressed() && !disabled {
		b.Background(p.Pressed)
		pressTarget = 0.94
	}
	var pressScale float32 = 1
	if disableMotion {
		pressScale = b.Jump("pill-press", pressTarget)
	} else {
		pressScale = b.AnimateTo("pill-press", pressTarget, pillPressAnim)
	}
	if pressScale != 1 {
		b.Scale(pressScale, pressScale)
	}
	color := p.Text
	if disabled {
		color = p.Muted.Alpha(.45)
	}
	b.Children(func() { icon.StandardView(c, color) })
	b.OnClick(action)
}

func settingsCard(c *ui.Context, color ui.Color, body func()) {
	t := c.Theme()
	border := t.Text.Alpha(.075)
	if t.Dark {
		border = t.Text.Alpha(.085)
	}
	if c.Preferences().HighContrast {
		border = t.Border
	}
	ui.Column(c).FillWidth().Radius(13).Background(color).Border(1, border).Padding(2, 16).Children(body)
}

func settingsBleedCard(c *ui.Context, color ui.Color, body func()) {
	t := c.Theme()
	border := t.Text.Alpha(.075)
	if t.Dark {
		border = t.Text.Alpha(.085)
	}
	if c.Preferences().HighContrast {
		border = t.Border
	}
	ui.Column(c).FillWidth().Radius(13).Clip().Background(color).Border(1, border).Padding(2, 0).Children(body)
}

func settingsCardGap(c *ui.Context) {
	ui.Box(c).Height(13)
}

func settingsRow(c *ui.Context, p kit.Palette, title, detail string, control func()) {
	row := ui.Row(c).MinHeight(kit.Metrics(false).SettingsRowHeight).Padding(9, 0).Gap(16).AlignItems(ui.Center)
	labelMinW := float32(0)
	if kit.IsPhoneWorkspace(c) {
		row.Wrap().GapX(16).GapY(8)
		labelMinW = 176
	}
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(labelMinW).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(13).TextColor(p.Text)
			if detail != "" {
				ui.Text(c, detail).FontSize(11.5).TextColor(p.Muted)
			}
		})
		if control != nil {
			control()
		}
	})
}

func settingsRule(c *ui.Context, p kit.Palette) {
	color := p.Text.Alpha(.075)
	if c.Preferences().HighContrast {
		color = p.Border
	}
	ui.Box(c).Height(1).FillWidth().Shrink(0).Background(color)
}

func settingsHeading(c *ui.Context, p kit.Palette, title string, first ...bool) {
	m := kit.Metrics(false)
	top := m.SettingsHeadingTop
	if len(first) > 0 && first[0] {
		top = 0
	}
	ui.Text(c, title).FontSize(13).TextColor(p.Text).FontWeight(600).Margin(top, 0, m.SettingsHeadingGap, 0)
}

func settingsHeadingRow(c *ui.Context, p kit.Palette, title string, trailing func(), first ...bool) {
	m := kit.Metrics(false)
	top := m.SettingsHeadingTop
	if len(first) > 0 && first[0] {
		top = 0
	}
	ui.Row(c).FillWidth().Margin(top, 0, m.SettingsHeadingGap, 0).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(13).TextColor(p.Text).FontWeight(600)
		if trailing != nil {
			trailing()
		}
	})
}

func settingsFootnote(c *ui.Context, p kit.Palette, text string) {
	ui.Text(c, text).FontSize(11.5).TextColor(p.Muted).Margin(8, 0, 0, 0)
}

func settingsTagBadge(c *ui.Context, p kit.Palette, label string, monoFont ...string) {
	t := c.Theme()
	ui.Row(c).Height(18).Padding(0, 6).Radius(5).AlignItems(ui.Center).Shrink(0).
		Background(p.SurfaceSubtle).Border(0.5, t.Text.Alpha(.10)).Children(func() {
		txt := ui.Text(c, label).FontSize(10.5).FontWeight(500).TextColor(p.Muted).SingleLine()
		if len(monoFont) > 0 && monoFont[0] != "" {
			txt.Font(monoFont[0])
		}
	})
}

func settingsDisclosureCustomRow(c *ui.Context, key string, p kit.Palette, label string, onClick func(), body func()) {
	minH := kit.Metrics(false).SettingsRowHeight
	if kit.UsesTouchControls(c) {
		minH = max(minH, 48)
	}
	// Inset hover pill inside settingsCard (Padding(2, 16), Radius(13)):
	// Margin(3, -10) without FillWidth lets Column stretch expand symmetrically
	// to 6px from the card edges, keeping 3px clearance from settingsRule
	// hairlines, concentric 8px corners, and exact text/control alignment.
	row := ui.ButtonBase(c.Key(key)).Label(label).AlignSelf(ui.Stretch).MinHeight(minH-6).
		Margin(3, -10).Padding(6, 10).Radius(8).Gap(10).AlignItems(ui.Center).Justify(ui.Start)
	if row.Pressed() {
		row.Background(p.Pressed)
	} else if kit.TouchHover(c, row) {
		row.Background(p.Hover)
	}
	kit.ApplyTouchPressScale(c, row, 0.985, c.Preferences().ReduceMotion)
	row.Children(func() {
		body()
		kit.ForwardIcon.StandardView(c, p.Muted)
	})
	row.OnClick(func() {
		kit.PlayTouchHapticSelection(c)
		if onClick != nil {
			onClick()
		}
	})
}

func settingsDrillRow(c *ui.Context, key string, p kit.Palette, title, detail, summary string, onClick func()) {
	settingsDisclosureCustomRow(c, key, p, title, onClick, func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(13).TextColor(p.Text).SingleLine().Ellipsis("…")
			if detail != "" {
				ui.Text(c, detail).FontSize(11.5).TextColor(p.Muted)
			}
		})
		if summary != "" {
			ui.Text(c, summary).FontSize(12).TextColor(p.Muted).SingleLine().Shrink(0)
		}
	})
}

func (a *app) settingsAdvancedSubpageRow(c *ui.Context, p kit.Palette, card ui.Color, key, subpage, hint string) {
	tx := a.tx(c)
	settingsCardGap(c)
	settingsCard(c, card, func() {
		settingsDrillRow(c, "settings-advanced-subpage-"+key, p, tx.SettingsAdvancedOptions(), hint, "", func() {
			a.settings.navigateSubpage(subpage)
		})
	})
}

func settingsUnavailable(c *ui.Context, label string) {
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	h := kit.WorkspaceControlSize(c, 26)
	padX := float32(12)
	r := float32(7)
	fontSize := float32(12)
	if kit.UsesTouchControls(c) {
		h = max(h, 38)
		padX = 14
		r = 9
		fontSize = 13.5
	}
	b := ui.ButtonBase(c).Label(label).Height(h).MinWidth(104).Padding(0, padX).Radius(r).Center().Shrink(0).
		Background(trackColor).Border(1, t.Text.Alpha(.09)).Disabled(true)
	b.Children(func() {
		ui.Text(c, label).FontSize(fontSize).SingleLine().TextColor(t.Text.Alpha(.45))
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
