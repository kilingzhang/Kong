package bots

import (
	"math/rand/v2"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// meeting is a Bot the user is about to get. It says hello in its chat and
// asks how it looks and what it is called. Until the user is done with that,
// no computer knows about it and the list does not show it. Going to another
// Bot forgets it.
type meeting struct {
	look
	main     bool   // it becomes the main Bot
	from     string // the chat the user came from
	serverID string
	saving   bool
	err      string
}

// mainAvatar is the face a new main Bot starts with.
var mainAvatar = agentproto.BotAvatar{Shape: "cat", Color: "violet"}

// MeetNew opens the chat of a Bot to be. The first one is the main Bot.
func (ctl *Controller) MeetNew() {
	_, hasMain := ctl.host.Bots().Primary()
	if !hasMain || ctl.host.InMeeting() {
		ctl.host.OpenMeeting()
		return
	}
	from := ctl.host.ShownChat()
	ctl.host.OpenMeeting()
	ctl.meet = &meeting{from: from, look: look{avatar: agentproto.BotAvatarFor(rand.Uint64())}}
}

// Meeting reports whether the chat without a Bot has a Bot to be in it: one
// the user asked for, or the main Bot while there is none.
func (ctl *Controller) Meeting() bool { return ctl.meeting() != nil }

// meeting is the Bot to be. It is made and forgotten as someone asks for it.
func (ctl *Controller) meeting() *meeting {
	b := ctl.host.Bots()
	if !b.AnyLoaded() {
		return nil
	}
	_, hasMain := b.Primary()
	switch {
	case ctl.meet != nil && ctl.meet.main && hasMain && !ctl.meet.saving:
		ctl.meet = nil
	case ctl.meet != nil && !ctl.meet.main && !ctl.meet.saving && ctl.host.ShownChat() != "":
		ctl.meet = nil
	case ctl.meet == nil && !hasMain:
		ctl.meet = &meeting{main: true, look: look{name: ctl.host.Tx().BotsAssistantName(), avatar: mainAvatar}}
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

// title is what a Bot to be is called above its chat, and the main Bot to be
// in the list.
func (m *meeting) title(tx locales.Messages) string {
	if name := agentproto.NormalizeBotName(m.name); name != "" {
		return name
	}
	return tx.BotsNewBot()
}

func (m *meeting) face() kit.BotFace {
	return kit.BotFace{BotAvatar: m.avatar, Picture: m.picture, ID: "meeting"}
}

// renderMeetTile stands in for the main Bot until there is one.
func (r *roster) renderMeetTile() {
	type tile struct {
		shows, chosen bool
		title         string
	}
	live.From(func() tile {
		m := r.ctl.meeting()
		if m == nil || !m.main {
			return tile{}
		}
		return tile{shows: true, chosen: r.shown() == "", title: m.title(r.tx)}
	}, func(t tile) {
		if !t.shows {
			return
		}
		el := ui.ButtonBase().Key("bots-tile-meet").Style(r.tileStyle()).Label(t.title)
		r.paint(el, t.chosen)
		el.Children(func() {
			live.From(func() kit.BotFace {
				if m := r.ctl.meeting(); m != nil {
					return m.face()
				}
				return kit.BotFace{}
			}, func(f kit.BotFace) { kit.RenderBotPicture(f, r.size.tilePicture) })
			r.renderTileName(t.title, false)
			if r.phone {
				r.renderPill(r.tx.BotsSayHello())
			}
		})
		press(el, r.ctl.MeetNew)
	})
}

// cancelMeeting forgets the Bot to be and goes back to the chat the user came
// from, or to the main Bot.
func (ctl *Controller) cancelMeeting(m *meeting) {
	b := ctl.host.Bots()
	e, ok := b.FindByChat(m.from)
	if !ok {
		e, ok = b.Primary()
	}
	ctl.meet = nil
	if ok {
		ctl.host.OpenSession(e.ChatSessionID)
	}
}

// RenderMeeting draws the chat of a Bot to be.
func (ctl *Controller) RenderMeeting(p kit.Palette) {
	c, tx, phone := ui.Current(), ctl.host.Tx(), kit.IsPhoneWorkspace()
	side := float32(22)
	if phone {
		side = 16 // as in the chat it becomes
	}
	live.View(func() {
		m := live.Which(ctl.meeting)
		if m == nil {
			return
		}
		ui.ScrollView().Key("bots-meet").TrackScroll(&ctl.meetScroll).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.MinHeight(func() float32 { return max(0, c.Size().Get().Height-140) }), s.Justify(s.Center), s.Align(s.End), s.Padding(20, side, 26, side)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.MaxWidth(kit.BotChatColumn), s.MinWidth(0)).Children(func() {
					hello, ask := tx.BotsMeetHello(), tx.BotsMeetAsk()
					if m.main {
						hello, ask = tx.BotsMeetMainHello(), tx.BotsMeetMainAsk()
					}
					// The picture beside what it says follows what the user picks.
					kit.RenderSpeaker(false, func() {
						live.From(m.face, func(f kit.BotFace) {
							f.Still = true
							kit.RenderBotPicture(f, kit.SpeakerSide)
						})
					}, func() {
						ctl.say("hello", hello, false, true)
						ctl.say("ask", ask, true, false)
					})
					ctl.renderMeetCard(p, tx, m, phone)
				})
			})
		})
	})
}

// say draws one of a Bot's bubbles outside its real chat.
func (ctl *Controller) say(key, text string, after, before bool) {
	_, tone := kit.BubbleColors(kit.IsDark(), false)
	b := kit.RenderChatBubble("bots-meet-"+key, kit.ChatBubble{After: after, Before: before, Glass: ctl.glass()})
	if after {
		b.Style(s.Margin(kit.BotBubbleGap, 0, 0, 0))
	}
	font := kit.FontReading
	if kit.IsPhoneWorkspace() {
		font = kit.FontHeading
	}
	b.Children(func() {
		ui.Text(text).Style(s.FontSize(font), s.LineHeight(1.43), s.TextColor(tone)).Selectable()
	})
}

func (ctl *Controller) renderMeetCard(p kit.Palette, tx locales.Messages, m *meeting, phone bool) {
	c := ui.Current()
	width := func() float32 {
		if phone {
			return min(301, c.Size().Get().Width-60)
		}
		return 301
	}
	saving := live.Of(func() bool { return m.saving })
	kit.RenderBotCard("bots-meet-card").Style(s.Margin(kit.BotTurnGap, 0, 0, 0), s.Padding(20, 16, 18, 16), s.Gap(14), s.Align(s.Center)).Children(func() {
		lookEditor{ctl: ctl, p: p, tx: tx, key: "bots-meet-look", look: &m.look, width: width, disabled: saving, err: &m.err, submit: func() { ctl.finishMeeting(tx) }}.render()
		live.Show(func() bool { return len(ctl.host.ConnectedServerIDs()) > 1 }, func() {
			// The user decides which computer it lives on, since one that
			// stays on makes the better home.
			ui.Row().Key("bots-meet-home").Style(s.Gap(9), s.Align(s.Center)).Children(func() {
				ui.Text(tx.BotsFieldHome()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted), s.SingleLine(true))
				kit.SettingsSelect(live.Field(func() *string { return &m.serverID }), ctl.homes).Key("bots-meet-host").Label(tx.BotsFieldHome()).Style(s.MinWidth(150)).Disabled(saving)
			})
		})
		live.Show(func() bool { return len(ctl.host.ConnectedServerIDs()) == 0 }, func() {
			ui.Text(tx.BotsIntroNoComputer()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted), s.TextAlign(s.Center))
		})
		dialogError(p, "bots-meet-err", func() string { return m.err })
		ui.Row().Key("bots-meet-buttons").Style(s.Gap(8)).Children(func() {
			// The phone has its back button for this.
			if !m.main && !phone {
				kit.ChatButton("bots-meet-cancel", tx.BotsCancel(), false).Disabled(saving).OnClick(func() { ctl.cancelMeeting(m) })
			}
			live.From(saving, func(busy bool) {
				label := tx.BotsMeetDone()
				if busy {
					label = tx.BotsMeetSaving()
				}
				kit.ChatButton("bots-meet-done", label, true).Disabled(live.Of(func() bool { return busy || m.serverID == "" })).OnClick(func() {
					kit.PlayTouchHapticSelection()
					ctl.finishMeeting(tx)
				})
			})
		})
		if m.main {
			live.Show(func() bool { return len(ctl.host.Bots().All()) > 0 }, func() {
				kit.ChatButton("bots-meet-choose", tx.BotsIntroChoose(), false).Disabled(saving).OnClick(ctl.OpenChooseMain)
			})
		}
	})
}

// homes are the computers a new Bot can live on.
func (ctl *Controller) homes() []kit.SelectOption {
	return ctl.computers(ctl.host.ConnectedServerIDs())
}

func (ctl *Controller) computers(ids []string) []kit.SelectOption {
	var opts []kit.SelectOption
	for _, sid := range ids {
		opts = append(opts, kit.SelectOption{Value: sid, Label: ctl.host.ServerLabel(sid)})
	}
	return opts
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
		// The user may have gone on to something else in the meantime, also to
		// yet another new Bot.
		shown := ctl.meet == m && ctl.host.InMeeting()
		m.saving = false
		if err != nil {
			m.err = ctl.botError(tx, err)
			if !shown {
				ctl.host.QueueToast("error", tx.BotsMeetFailed(name), m.err)
			}
			return
		}
		if ctl.meet == m {
			ctl.meet = nil
		}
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
