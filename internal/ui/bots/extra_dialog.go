package bots

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// CreateState is the draft of an extra bot: a bot for a separate job beside
// the assistant. It starts with blank instructions and no routines.
type CreateState struct {
	Open        bool
	ServerID    string
	Name        string
	Role        string
	AvatarSeed  uint64
	Engine      string
	Model       string
	Effort      string
	ServiceTier string
	// ProjectID is raw on ServerID. Empty means the bot's own folder.
	ProjectID string
	Picker    kit.ModelPickerUI
	Saving    bool
	Err       string
	Scroll    ui.ScrollState
}

// OpenCreate opens the extra bot dialog for serverID, or the first connected
// host when serverID is empty or gone.
func (ctl *Controller) OpenCreate(serverID string) {
	ids := ctl.host.ConnectedServerIDs()
	sid := kit.NormalizeServerID(serverID)
	if serverID == "" || !slices.Contains(ids, sid) {
		sid = kit.LocalServerID
		if len(ids) > 0 && !slices.Contains(ids, sid) {
			sid = ids[0]
		}
	}
	engine := ctl.host.DefaultEngine(sid)
	ctl.Create = CreateState{Open: true, ServerID: sid, Engine: engine, AvatarSeed: newAvatarSeed()}
	ctl.Create.Picker.Reset(engine)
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
	name := normalizedName(st.Name)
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
		Language:    ctl.host.UILanguage(),
		Profile:     agentproto.NewUserSelectionProfile(st.Engine, st.Model, st.Effort, st.ServiceTier),
		ProjectID:   st.ProjectID,
		RuntimeMode: agentproto.RuntimeModeFullAccess,
		DecidesFor:  agentproto.BotDecidesOwnWork,
		QuietHours:  agentproto.DefaultBotQuietHours(),
		Enabled:     true,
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

func (ctl *Controller) renderCreateDialog(c *ui.Context, p kit.Palette) {
	tx := ctl.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	st := &ctl.Create
	ui.DialogBase(c.Key("bots-create-dialog"), &st.Open, func(backdrop, panel ui.Element) {
		scrimAlpha, shadowAlpha, borderAlpha := dialogChrome(t)
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, maxBodyH := ctl.host.ConfigureAdaptiveDialog(c, backdrop, panel, 480)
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
			maxBodyH = max(float32(240), min(float32(440), winH-170))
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
					Disabled(st.Saving || normalizedName(st.Name) == "").
					OnClick(func() { ctl.submitCreate(tx) })
			})
		})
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
				st.Engine = ctl.host.DefaultEngine(st.ServerID)
				st.Model, st.Effort, st.ServiceTier = "", "", ""
				st.Picker.Reset(st.Engine)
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
}
