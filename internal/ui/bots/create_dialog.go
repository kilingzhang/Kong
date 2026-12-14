package bots

import (
	"math/rand/v2"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// newAvatarSeed picks a non-zero seed; zero asks the server to pick.
func newAvatarSeed() uint64 {
	for {
		if v := rand.Uint64(); v != 0 {
			return v
		}
	}
}

// OpenCreate opens the create dialog for serverID, or the local host when empty.
func (ctl *Controller) OpenCreate(serverID string) {
	ids := ctl.host.ConnectedServerIDs()
	sid := kit.NormalizeServerID(serverID)
	if serverID == "" || !slices.Contains(ids, sid) {
		sid = kit.LocalServerID
		if len(ids) > 0 && !slices.Contains(ids, sid) {
			sid = ids[0]
		}
	}
	template := agentproto.BotTemplateChiefOfStaff
	for _, e := range ctl.host.Bots().All() {
		if e.Template == agentproto.BotTemplateChiefOfStaff {
			template = agentproto.BotTemplateBlank
			break
		}
	}
	ctl.Create = CreateState{
		Open:     true,
		ServerID: sid,
		Engine:   agentproto.EngineCodex,
	}
	ctl.Create.Picker.Reset(agentproto.EngineCodex)
	ctl.Create.AvatarSeed = newAvatarSeed()
	ctl.Create.pendingTemplate = template
	ctl.Create.pendingTemplateApply = true
}

// applyTemplate switches the template, replacing the name and role the user has not edited.
func (ctl *Controller) applyTemplate(tx locales.Messages, template string) {
	st := &ctl.Create
	name, role, decides := "", "", agentproto.BotDecidesOwnWork
	if template == agentproto.BotTemplateChiefOfStaff {
		name, role, decides = tx.BotsTemplateChief(), tx.BotsTemplateChiefRole(), agentproto.BotDecidesAll
	}
	if st.Name == st.autoName {
		st.Name = name
	}
	if st.Role == st.autoRole {
		st.Role = role
	}
	st.autoName, st.autoRole = name, role
	st.Template = template
	st.DecidesFor = decides
}

func (ctl *Controller) closeCreate() {
	if ctl.Create.Saving {
		return
	}
	if ctl.Create.Picker.Open {
		ctl.Create.Picker.Close()
		return
	}
	ctl.Create.Open = false
	ctl.Create.Err = ""
}

func (ctl *Controller) submitCreate(tx locales.Messages) {
	st := &ctl.Create
	if st.Saving {
		return
	}
	name := agentproto.NormalizeBotName(st.Name)
	if name == "" {
		st.Err = tx.BotsNameRequired()
		return
	}
	st.Err = ""
	st.Saving = true
	in := agentproto.BotUpsertInput{
		Name:        name,
		Role:        strings.TrimSpace(st.Role),
		AvatarSeed:  st.AvatarSeed,
		Profile:     agentproto.NewUserSelectionProfile(st.Engine, st.Model, st.Effort, st.ServiceTier),
		ProjectID:   st.ProjectID,
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		DecidesFor:  st.DecidesFor,
		QuietHours:  agentproto.DefaultBotQuietHours(),
		Enabled:     true,
		Template:    st.Template,
	}
	sid := st.ServerID
	ctl.host.Bots().UpsertAsync(sid, in, func(v agentproto.BotView, err error) {
		cur := &ctl.Create
		cur.Saving = false
		if err != nil {
			if agentchat.IsNameTaken(err) {
				cur.Err = tx.BotsNameTaken()
			} else {
				cur.Err = ctl.host.FormatError(err)
			}
			return
		}
		cur.Open = false
		if e, ok := ctl.host.Bots().Find(sid, v.ID); ok && e.ChatSessionID != "" {
			ctl.host.OpenSession(e.ChatSessionID)
		}
	})
}

// RenderOverlays draws the create, delete, and runtime mode dialogs.
func (ctl *Controller) RenderOverlays(c *ui.Context, p kit.Palette) {
	if ctl.Create.Open {
		ctl.renderCreateDialog(c, p)
	}
	if ctl.Delete.Open {
		ctl.renderDeleteDialog(c, p)
	}
	if ctl.Raise.Open {
		ctl.renderRaiseDialog(c, p)
	}
}

func dialogChrome(t *ui.Theme) (scrim, shadow, border float32) {
	scrim, shadow, border = .30, .26, .12
	if t.Dark {
		scrim, shadow, border = .58, .54, .16
	}
	return
}

func formField(c *ui.Context, p kit.Palette, label string, content func()) {
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(p.Text)
		content()
	})
}

func formNote(c *ui.Context, p kit.Palette, text string) {
	ui.Text(c, text).FontSize(11.5).TextColor(p.Muted)
}

func (ctl *Controller) renderCreateDialog(c *ui.Context, p kit.Palette) {
	tx := ctl.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	st := &ctl.Create
	if st.pendingTemplateApply {
		st.pendingTemplateApply = false
		ctl.applyTemplate(tx, st.pendingTemplate)
	}
	ui.DialogBase(c.Key("bots-create-dialog"), &st.Open, func(backdrop, panel ui.Element) {
		scrimAlpha, shadowAlpha, borderAlpha := dialogChrome(t)
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, maxBodyH := ctl.host.ConfigureAdaptiveDialog(c, backdrop, panel, 520)
		panel.Column().Background(popupColor).
			Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(0).Clip()
		ctl.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha)})
		if ctl.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
			Key: "bots-create-dialog", Sheet: sheet, Open: &st.Open, OnDismiss: ctl.closeCreate,
			BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha),
		}) {
			return
		}
		if !sheet {
			_, winH := c.Size()
			maxBodyH = max(float32(240), min(float32(470), winH-170))
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, ctl.closeCreate)
			ui.Column(c).FillWidth().Padding(14, 20, 10, 20).Gap(3).Shrink(0).Children(func() {
				ui.Text(c, tx.BotsCreateDialogTitle()).FontSize(15).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.BotsCreateDialogDesc()).FontSize(12).TextColor(p.Muted)
			})
			kit.SettingsRule(c, p)
			ui.Scroll(c.Key("bots-create-scroll")).TrackScroll(&st.Scroll).MaxHeight(maxBodyH).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Padding(12, 20, 14, 20).Gap(12).Children(func() {
					if st.Err != "" {
						ui.Box(c.Key("bots-create-err")).FillWidth().Padding(8, 10).Radius(8).
							Background(p.Danger.Alpha(.10)).Border(1, p.Danger.Alpha(.30)).Children(func() {
							ui.Text(c, st.Err).FontSize(12).TextColor(p.Danger).Selectable()
						})
					}
					ctl.renderTemplateChoice(c, p, tx)
					ctl.renderCreateIdentity(c, p, tx)
					ctl.renderCreatePlacement(c, p, tx)
				})
			})
			kit.SettingsRule(c, p)
			ui.Row(c).FillWidth().Padding(12, 20).Gap(8).Justify(ui.End).AlignItems(ui.Center).Shrink(0).Children(func() {
				kit.SettingsButton(c, "bots-create-cancel", p, tx.BotsCancel()).Disabled(st.Saving).OnClick(ctl.closeCreate)
				label := tx.BotsCreateAction()
				if st.Saving {
					label = tx.BotsCreating()
				}
				kit.SettingsPrimaryButton(c, "bots-create-submit", p, label).
					Disabled(st.Saving || agentproto.NormalizeBotName(st.Name) == "").
					OnClick(func() { ctl.submitCreate(tx) })
			})
		})
	})
}

func (ctl *Controller) renderTemplateChoice(c *ui.Context, p kit.Palette, tx locales.Messages) {
	st := &ctl.Create
	t := c.Theme()
	card := func(key, template, title, desc string) {
		selected := st.Template == template
		b := ui.ButtonBase(c.Key(key)).Grow(1).Basis(0).MinWidth(0).Padding(10, 12).Radius(10).Gap(4).
			Column().AlignItems(ui.Start).Label(title).Description(desc).AccessSelected(selected).Disabled(st.Saving)
		bg := t.Text.Alpha(.035)
		border := t.Text.Alpha(.10)
		switch {
		case selected:
			bg = p.Accent.Alpha(.10)
			border = p.Accent.Alpha(.55)
		case b.Pressed():
			bg = t.Text.Alpha(.08)
		case kit.TouchHover(c, b):
			bg = t.Text.Alpha(.06)
		}
		b.Background(bg).Border(1, border)
		kit.ApplyHoverColorTransition(c, b)
		b.Children(func() {
			ui.Text(c, title).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine()
			ui.Text(c, desc).FontSize(11.5).TextColor(p.Muted).MaxLines(3)
		})
		b.OnClick(func() {
			ctl.host.TouchHapticSelection(c)
			ctl.applyTemplate(tx, template)
		})
	}
	ui.Row(c.Key("bots-create-templates")).FillWidth().Gap(8).AlignItems(ui.Stretch).Children(func() {
		card("bots-create-template-chief", agentproto.BotTemplateChiefOfStaff, tx.BotsTemplateChief(), tx.BotsTemplateChiefDesc())
		card("bots-create-template-blank", agentproto.BotTemplateBlank, tx.BotsTemplateBlank(), tx.BotsTemplateBlankDesc())
	})
}

func (ctl *Controller) renderCreateIdentity(c *ui.Context, p kit.Palette, tx locales.Messages) {
	st := &ctl.Create
	t := c.Theme()
	ui.Row(c).FillWidth().Gap(12).AlignItems(ui.End).Children(func() {
		av := ui.ButtonBase(c.Key("bots-create-avatar")).Size(44, 44).Radius(10).Center().Shrink(0).
			Label(tx.BotsRandomize()).Tooltip(tx.BotsRandomize()).Disabled(st.Saving)
		bg := t.Text.Alpha(.045)
		if av.Pressed() {
			bg = t.Text.Alpha(.09)
		} else if kit.TouchHover(c, av) {
			bg = t.Text.Alpha(.07)
		}
		av.Background(bg).Border(1, t.Text.Alpha(.08))
		av.Children(func() {
			kit.RenderPixelBotAvatar(c, st.AvatarSeed, 30, t.Dark, p, false)
		})
		av.OnClick(func() {
			ctl.host.TouchHapticSelection(c)
			st.AvatarSeed = newAvatarSeed()
		})
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			formField(c, p, tx.BotsFieldName(), func() {
				kit.SettingsTextField(c, "bots-create-name", &st.Name, tx.BotsFieldName(), tx.BotsFieldNamePlaceholder(), 0).
					FillWidth().Disabled(st.Saving)
			})
		})
	})
	formField(c, p, tx.BotsFieldRole(), func() {
		kit.SettingsTextField(c, "bots-create-role", &st.Role, tx.BotsFieldRole(), tx.BotsFieldRolePlaceholder(), 0).
			FillWidth().Disabled(st.Saving)
	})
}

func (ctl *Controller) renderCreatePlacement(c *ui.Context, p kit.Palette, tx locales.Messages) {
	st := &ctl.Create
	if ids := ctl.host.ConnectedServerIDs(); len(ids) > 1 {
		opts := make([]kit.SelectOption, 0, len(ids))
		for _, sid := range ids {
			opts = append(opts, kit.SelectOption{Value: sid, Label: ctl.host.ServerLabel(sid)})
		}
		formField(c, p, tx.BotsFieldHome(), func() {
			sel := kit.SettingsSelect(c.Key("bots-create-host"), &st.ServerID, opts).
				Label(tx.BotsFieldHome()).FillWidth().Disabled(st.Saving)
			sel.OnChange(func() {
				st.ProjectID = ""
				st.Model, st.Effort, st.ServiceTier = "", "", ""
				st.Picker.Close()
			})
		})
	}
	ctl.host.RenderModelRuntimeFields(c, p, tx, kit.ModelRuntimeFieldsOpts{
		Key:         "bots-create",
		ServerID:    st.ServerID,
		Engine:      &st.Engine,
		Model:       &st.Model,
		Effort:      &st.Effort,
		ServiceTier: &st.ServiceTier,
		Picker:      &st.Picker,
		Disabled:    st.Saving,
	})
	formField(c, p, tx.BotsFieldProject(), func() {
		kit.SettingsSelect(c.Key("bots-create-project"), &st.ProjectID, ctl.projectOptions(tx, st.ServerID)).
			Label(tx.BotsFieldProject()).FillWidth().Disabled(st.Saving)
	})
	formField(c, p, tx.BotsFieldDecidesFor(), func() {
		kit.SettingsSelect(c.Key("bots-create-decides"), &st.DecidesFor, decidesForOptions(tx)).
			Label(tx.BotsFieldDecidesFor()).FillWidth().Disabled(st.Saving)
		formNote(c, p, tx.BotsDecidesForDesc())
	})
}
