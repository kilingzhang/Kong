package bots

import (
	"math/rand/v2"
	"slices"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// meeting is a Bot the user is about to get. It says hello in its chat and
// asks how it looks and what it is called. Until the user is done with that,
// no computer knows about it.
type meeting struct {
	look
	main     bool // it becomes the main Bot
	serverID string
	saving   bool
	err      string
}

// mainAvatar is the face a new main Bot starts with.
var mainAvatar = agentproto.BotAvatar{Shape: "cat", Color: "violet"}

// MeetNew opens the chat of a Bot to be. The first one is the main Bot.
func (ctl *Controller) MeetNew() {
	if m := ctl.meet; m == nil || m.main {
		if _, ok := ctl.host.Bots().Primary(); ok {
			ctl.meet = &meeting{look: look{avatar: agentproto.BotAvatarFor(rand.Uint64())}}
		}
	}
	ctl.host.OpenMeeting()
}

// Meeting reports whether the chat without a Bot has a Bot to be in it: one
// the user asked for, or the main Bot while there is none.
func (ctl *Controller) Meeting() bool { return ctl.meeting() != nil }

func (ctl *Controller) meeting() *meeting {
	b := ctl.host.Bots()
	if !b.AnyLoaded() {
		return nil
	}
	_, hasMain := b.Primary()
	switch {
	case ctl.meet != nil && ctl.meet.main && hasMain && !ctl.meet.saving:
		ctl.meet = nil
	case ctl.meet == nil && !hasMain:
		ctl.meet = &meeting{main: true, look: look{name: ctl.host.Tx(nil).BotsAssistantName(), avatar: mainAvatar}}
	}
	m := ctl.meet
	if m == nil {
		return nil
	}
	if ids := ctl.host.ConnectedServerIDs(); !slices.Contains(ids, m.serverID) {
		m.serverID = ""
		if e, ok := b.Primary(); ok && !e.Offline {
			m.serverID = e.ServerID
		} else if len(ids) > 0 {
			m.serverID = ids[0]
		}
	}
	return m
}

// title is what a Bot to be is called in the list and above its chat.
func (m *meeting) title(tx locales.Messages) string {
	if name := agentproto.NormalizeBotName(m.name); name != "" {
		return name
	}
	return tx.BotsNewBot()
}

func (m *meeting) face(ctl *Controller, c *ui.Context) kit.BotFace {
	return kit.BotFace{BotAvatar: m.avatar, Picture: m.picture, ID: "meeting", Still: kit.MotionDisabled(ctl.host.Motion(), c)}
}

// renderMeetTile stands in for the main Bot until there is one.
func (r *roster) renderMeetTile(c *ui.Context) {
	m := r.ctl.meeting()
	if m == nil || !m.main {
		return
	}
	tile := ui.ButtonBase(c.Key("bots-tile-meet")).Column().Width(r.size.tile).Radius(14).Padding(8, 2, 7, 2).Gap(7).AlignItems(ui.Center).Shrink(0).Label(m.title(r.tx))
	r.paint(c, tile, r.shown == "")
	tile.Children(func() {
		kit.RenderBotPicture(c, m.face(r.ctl, c), r.size.tilePicture)
		r.renderTileName(c, m.title(r.tx), false)
		if r.phone {
			r.renderPill(c, r.tx.BotsSayHello())
		}
	})
	kit.BindTouchClick(c, tile, func() {
		r.ctl.host.TouchHapticSelection(c)
		r.ctl.MeetNew()
	})
}

// renderMeetRow is the Bot to be in the list.
func (r *roster) renderMeetRow(c *ui.Context, m *meeting) {
	row := ui.ButtonBase(c.Key("bots-row-meet")).Row().FillWidth().MinWidth(0).MinHeight(r.size.row).Radius(13).Padding(8, r.size.rowPad).Gap(r.size.rowGap).
		AlignItems(ui.Center).Shrink(0).Label(m.title(r.tx)).Description(r.tx.BotsSayHello())
	r.paint(c, row, r.shown == "")
	row.Children(func() {
		kit.RenderBotPicture(c, m.face(r.ctl, c), r.size.rowPicture)
		r.renderRowText(c, rowText{name: m.title(r.tx), nameTone: r.p.Text, line: r.tx.BotsSayHello()})
	})
	kit.BindTouchClick(c, row, func() {
		r.ctl.host.TouchHapticSelection(c)
		r.ctl.host.OpenMeeting()
	})
	r.ctl.host.AttachAdaptiveContextMenuLazy(c, r.p, row, "bots-meet-menu", m.title(r.tx), func() []kit.ActionSheetItem {
		return []kit.ActionSheetItem{{Label: r.tx.BotsMeetDrop(), Destructive: true, Disabled: m.saving, Run: r.ctl.dropMeeting}}
	})
}

// dropMeeting forgets the Bot to be and goes back to the main Bot.
func (ctl *Controller) dropMeeting() {
	ctl.meet = nil
	if e, ok := ctl.host.Bots().Primary(); ok && ctl.host.InMeeting() {
		ctl.host.OpenSession(e.ChatSessionID)
	}
}

// RenderMeeting draws the chat of a Bot to be.
func (ctl *Controller) RenderMeeting(c *ui.Context, p kit.Palette) {
	m := ctl.meeting()
	if m == nil {
		return
	}
	tx := ctl.host.Tx(c)
	phone := kit.IsPhoneWorkspace(c)
	_, winH := c.Size()
	minH := winH - 140
	ui.Scroll(c.Key("bots-meet")).TrackScroll(&ctl.meetScroll).Grow(1).FillWidth().MinHeight(0).Children(func() {
		side := float32(22)
		if phone {
			side = 14
		}
		ui.Row(c).FillWidth().MinHeight(max(0, minH)).Justify(ui.Center).AlignItems(ui.End).Padding(20, side, 26, side).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(kit.BotChatColumn).MinWidth(0).Children(func() {
				hello, ask := tx.BotsMeetHello(), tx.BotsMeetAsk()
				if m.main {
					hello, ask = tx.BotsMeetMainHello(), tx.BotsMeetMainAsk()
				}
				// The picture beside what it says follows what the user picks.
				face := m.face(ctl, c)
				face.Still = true
				kit.RenderSpeaker(c, false, func() { kit.RenderBotPicture(c, face, kit.SpeakerSide) }, func() {
					ctl.say(c, "hello", hello, false, true)
					ctl.say(c, "ask", ask, true, false)
				})
				// The user fills in the card, so it stands on their side.
				kit.RenderSpeaker(c, true, nil, func() { ctl.renderMeetCard(c, p, tx, m, phone) })
			})
		})
	})
}

// say draws one of a Bot's bubbles outside its real chat.
func (ctl *Controller) say(c *ui.Context, key, text string, after, before bool) {
	_, tone := kit.BubbleColors(c.Theme().Dark, false)
	b := kit.RenderChatBubble(c, "bots-meet-"+key, kit.ChatBubble{After: after, Before: before, Glass: ctl.glass(c)})
	if after {
		b.Margin(kit.BotBubbleGap, 0, 0, 0)
	}
	font := float32(14)
	if kit.IsPhoneWorkspace(c) {
		font = 16
	}
	b.Children(func() { ui.Text(c, text).FontSize(font).LineHeight(1.43).TextColor(tone).Selectable() })
}

func (ctl *Controller) renderMeetCard(c *ui.Context, p kit.Palette, tx locales.Messages, m *meeting, phone bool) {
	width := float32(301)
	if phone {
		winW, _ := c.Size()
		width = min(width, winW-60-kit.SpeakerSide-kit.SpeakerGap)
	}
	kit.RenderBotCard(c, "bots-meet-card").AlignSelf(ui.End).Margin(kit.BotTurnGap, 0, 0, 0).Padding(20, 16, 18, 16).Gap(14).AlignItems(ui.Center).Children(func() {
		ctl.renderLook(c, p, tx, lookEditor{key: "bots-meet-look", look: &m.look, width: width, disabled: m.saving, err: &m.err, submit: func() { ctl.finishMeeting(tx) }})
		ids := ctl.host.ConnectedServerIDs()
		if len(ids) > 1 {
			// The user decides which computer it lives on, since one that
			// stays on makes the better home.
			ui.Row(c.Key("bots-meet-home")).Gap(9).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.BotsFieldHome()).FontSize(12.5).TextColor(p.Muted).SingleLine()
				ctl.hostPicker(c, tx, "bots-meet-host", &m.serverID, ids).MinWidth(150).Disabled(m.saving)
			})
		}
		if len(ids) == 0 {
			ui.Text(c, tx.BotsIntroNoComputer()).FontSize(12.5).TextColor(p.Muted).TextAlign(ui.Center)
		}
		dialogError(c, p, "bots-meet-err", m.err)
		label := tx.BotsMeetDone()
		if m.saving {
			label = tx.BotsMeetSaving()
		}
		kit.ChatButton(c, "bots-meet-done", label, true).Disabled(m.saving || m.serverID == "").OnClick(func() {
			ctl.host.TouchHapticSelection(c)
			ctl.finishMeeting(tx)
		})
		if m.main && len(ctl.host.Bots().All()) > 0 {
			kit.ChatButton(c, "bots-meet-choose", tx.BotsIntroChoose(), false).Disabled(m.saving).OnClick(ctl.OpenChooseMain)
		}
	})
}

// hostPicker chooses the computer a new Bot lives on.
func (ctl *Controller) hostPicker(c *ui.Context, tx locales.Messages, key string, value *string, ids []string) ui.Element {
	opts := make([]kit.SelectOption, 0, len(ids))
	for _, sid := range ids {
		opts = append(opts, kit.SelectOption{Value: sid, Label: ctl.host.ServerLabel(sid)})
	}
	return kit.SettingsSelect(c.Key(key), value, opts).Label(tx.BotsFieldHome())
}

// finishMeeting creates the Bot as the user made it and opens its chat, where
// it goes on by itself.
func (ctl *Controller) finishMeeting(tx locales.Messages) {
	m, b := ctl.meet, ctl.host.Bots()
	if m == nil || m.saving || m.serverID == "" {
		return
	}
	name := agentproto.NormalizeBotName(m.name)
	switch {
	case name == "":
		m.err = tx.BotsNameRequired()
		return
	case b.NameTaken(name, ""):
		m.err = tx.BotsNameTaken()
		return
	}
	m.err, m.saving = "", true
	sid, lang, avatar := m.serverID, ctl.host.UILanguage(), m.avatar
	avatar.Image = "" // the picture follows once there is a Bot to give it to
	profile := agentproto.NewUserSelectionProfile(ctl.host.DefaultEngine(sid), "", "", "")
	in := agentproto.BotUpsertInput{Name: &name, Avatar: &avatar, Primary: m.main, Language: &lang, Profile: &profile}
	done := func(e agentchat.BotEntry, ok bool, err error) {
		m.saving = false
		if err != nil {
			m.err = ctl.botError(tx, err)
			return
		}
		shown := ctl.host.InMeeting()
		ctl.meet = nil
		if ok && shown {
			ctl.host.OpenSession(e.ChatSessionID)
		}
	}
	b.UpsertAsync(sid, in, func(v agentproto.BotView, err error) {
		if agentchat.IsPrimaryExists(err) {
			// The computer already has a main Bot that this list missed.
			b.RefreshThen(sid, func(err error) {
				e, ok := b.Primary()
				done(e, ok, err)
			})
			return
		}
		e, ok := b.Find(sid, v.ID)
		done(e, ok, err)
		if err == nil && len(m.picture) > 0 {
			b.SetPictureAsync(sid, v.ID, m.picture, func(err error) {
				if err != nil {
					ctl.toastError(tx.BotsPictureFailed(), err)
				}
			})
		}
	})
}
