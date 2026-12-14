package bots

import (
	"slices"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// IntroState is the introduction that starts the assistant. The desktop shows
// it as a dialog; the phone shows the same view as the Assistant tab.
type IntroState struct {
	Open       bool
	ServerID   string
	AvatarSeed uint64
	Starting   bool
	Err        string
}

// OpenIntro shows the introduction dialog.
func (ctl *Controller) OpenIntro() {
	ctl.prepareIntro()
	ctl.Intro.Open = true
}

// prepareIntro picks where the assistant starts and the face it starts with.
// The local host comes first on a computer; the phone has no host of its
// own, so it starts on the first connected one.
func (ctl *Controller) prepareIntro() {
	st := &ctl.Intro
	ids := ctl.host.ConnectedServerIDs()
	if st.ServerID == "" || !slices.Contains(ids, st.ServerID) {
		st.ServerID = ""
		if len(ids) > 0 {
			st.ServerID = ids[0]
		}
	}
	if st.AvatarSeed == 0 {
		st.AvatarSeed = newAvatarSeed()
	}
	st.Err = ""
}

func (ctl *Controller) closeIntro() {
	if !ctl.Intro.Starting {
		ctl.Intro.Open = false
		ctl.Intro.Err = ""
	}
}

// startAssistant creates the assistant with its defaults: Kong's default
// engine for new sessions, full access like every session, its own folder,
// and decisions for everything. The host adds the brief and heartbeat, and
// the assistant says hello in its chat at once.
func (ctl *Controller) startAssistant(tx locales.Messages) {
	st := &ctl.Intro
	if st.Starting || st.ServerID == "" {
		return
	}
	sid := st.ServerID
	in := agentproto.BotUpsertInput{
		Name:        tx.BotsAssistantName(),
		AvatarSeed:  st.AvatarSeed,
		Main:        true,
		Language:    ctl.host.UILanguage(),
		Profile:     agentproto.NewUserSelectionProfile(ctl.host.DefaultEngine(sid), "", "", ""),
		RuntimeMode: agentproto.RuntimeModeFullAccess,
		DecidesFor:  agentproto.BotDecidesAll,
		QuietHours:  agentproto.DefaultBotQuietHours(),
		Enabled:     true,
	}
	st.Starting = true
	st.Err = ""
	ctl.host.Bots().UpsertAsync(sid, in, func(v agentproto.BotView, err error) {
		if agentchat.IsMainExists(err) {
			// The computer already has an assistant this list missed: load
			// the list again and open that one.
			ctl.host.Bots().RefreshThen(sid, func(err error) {
				ctl.finishIntro(sid, "", err)
			})
			return
		}
		ctl.finishIntro(sid, v.ID, err)
	})
}

// finishIntro closes the introduction and opens the assistant's chat, or
// shows why starting it failed.
func (ctl *Controller) finishIntro(sid, botID string, err error) {
	cur := &ctl.Intro
	cur.Starting = false
	if err != nil {
		cur.Err = ctl.host.FormatError(err)
		return
	}
	cur.Open = false
	cur.AvatarSeed = 0
	if a, ok := ctl.host.Bots().Assistant(); ok && a.ChatSessionID != "" {
		ctl.host.OpenSession(a.ChatSessionID)
	} else if e, ok := ctl.host.Bots().Find(sid, botID); ok && e.ChatSessionID != "" {
		ctl.host.OpenSession(e.ChatSessionID)
	}
}

func (ctl *Controller) renderIntroDialog(c *ui.Context, p kit.Palette) {
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	st := &ctl.Intro
	ui.DialogBase(c.Key("bots-intro-dialog"), &st.Open, func(backdrop, panel ui.Element) {
		scrimAlpha, shadowAlpha, borderAlpha := dialogChrome(t)
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := ctl.host.ConfigureAdaptiveDialog(c, backdrop, panel, 400)
		panel.Column().Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Clip()
		ctl.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{
			Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 14, TopPad: 0, HorizPad: 0, BottomPad: 0,
		})
		if ctl.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
			Key: "bots-intro-dialog", Sheet: sheet, Open: &st.Open, OnDismiss: ctl.closeIntro,
			BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha),
		}) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, ctl.closeIntro)
			ui.Column(c).FillWidth().Padding(30, 28, 24, 28).Children(func() {
				ctl.RenderIntro(c, p)
			})
		})
	})
}

// RenderIntro draws the introduction: a face, what the assistant does, Start,
// and where it will run.
func (ctl *Controller) RenderIntro(c *ui.Context, p kit.Palette) {
	tx := ctl.host.Tx(c)
	t := c.Theme()
	st := &ctl.Intro
	if st.AvatarSeed == 0 || st.ServerID == "" {
		ctl.prepareIntro()
	}
	ui.Column(c.Key("bots-intro")).FillWidth().Gap(14).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(76, 76).Radius(18).Center().Shrink(0).
			Background(t.Text.Alpha(.045)).Border(1, t.Text.Alpha(.08)).Children(func() {
			kit.RenderPixelBotAvatar(c, st.AvatarSeed, 54, t.Dark, p, false)
		})
		ui.Text(c, tx.BotsIntroTitle()).FontSize(19).FontWeight(650).TextColor(p.Text).TextAlign(ui.Center)
		ui.Column(c).Gap(6).AlignItems(ui.Center).Children(func() {
			for _, line := range []string{tx.BotsIntroWatch(), tx.BotsIntroBrief(), tx.BotsIntroNeedsYou()} {
				ui.Text(c, line).FontSize(13).TextColor(p.Muted).TextAlign(ui.Center)
			}
		})
		if st.Err != "" {
			ui.Box(c.Key("bots-intro-err")).FillWidth().Padding(8, 10).Radius(8).
				Background(p.Danger.Alpha(.10)).Border(1, p.Danger.Alpha(.30)).Children(func() {
				ui.Text(c, st.Err).FontSize(12).TextColor(p.Danger).Selectable()
			})
		}
		label := tx.BotsIntroStart()
		if st.Starting {
			label = tx.BotsIntroStarting()
		}
		kit.SettingsPrimaryButton(c, "bots-intro-start", p, label).
			MinWidth(160).MinHeight(ctl.host.TouchControlSize(c, 34)).Margin(6, 0, 0, 0).
			Disabled(st.Starting || st.ServerID == "").OnClick(func() {
			ctl.host.TouchHapticSelection(c)
			ctl.startAssistant(tx)
		})
		ctl.renderIntroFootnote(c, p, tx)
	})
}

func (ctl *Controller) renderIntroFootnote(c *ui.Context, p kit.Palette, tx locales.Messages) {
	st := &ctl.Intro
	if st.ServerID == "" {
		formNote(c, p, tx.BotsIntroNoComputer())
		return
	}
	engine := ctl.host.EngineLabel(tx, ctl.host.DefaultEngine(st.ServerID))
	ids := ctl.host.ConnectedServerIDs()
	if len(ids) <= 1 {
		ui.Text(c, tx.BotsIntroFootnote(ctl.host.ServerLabel(st.ServerID), engine)).
			FontSize(11.5).TextColor(p.Muted).TextAlign(ui.Center).MaxWidth(320)
		return
	}
	// With several computers the host is a picker, so the assistant can live
	// on the one that stays on.
	opts := make([]kit.SelectOption, 0, len(ids))
	for _, sid := range ids {
		opts = append(opts, kit.SelectOption{Value: sid, Label: ctl.host.ServerLabel(sid)})
	}
	ui.Column(c).Gap(6).AlignItems(ui.Center).Children(func() {
		kit.SettingsSelect(c.Key("bots-intro-host"), &st.ServerID, opts).Label(tx.BotsFieldHome()).
			MinWidth(180).Disabled(st.Starting)
		ui.Text(c, tx.BotsIntroFootnoteHost(engine)).FontSize(11.5).TextColor(p.Muted).TextAlign(ui.Center).MaxWidth(320)
	})
}
