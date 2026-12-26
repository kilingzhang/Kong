package bots

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// A Bot works with its own pages in the background. The profile shows its
// screen small; the full view covers the window, to look closely or to take
// over.

// screenView is the full view of one of a Bot's screens.
type screenView struct {
	open    bool
	grown   bool // the view has begun to grow
	closing bool
	chat    string // whose Bot it is
	session string // the session whose screen shows
	from    ui.Rect
	stages  map[string]*stageState
}

// OpenScreen opens the full view on a screen, and takes control right away
// when the user asked for that.
func (ctl *Controller) OpenScreen(chatSessionID, screenSessionID string, take bool) {
	e, ok := ctl.host.Bots().FindByChat(chatSessionID)
	if !ok || e.Offline {
		return
	}
	v := &ctl.screen
	*v = screenView{open: true, chat: chatSessionID, session: screenSessionID, stages: map[string]*stageState{}}
	list := ctl.host.Bots().Screens(e.ServerID, e.ID)
	if scr, ok := v.pick(list); ok && take && !scr.User {
		ctl.takeScreen(e, scr, v.stage(scr.SessionID), true)
	}
}

// closeScreen shrinks the full view back into the preview.
func (ctl *Controller) closeScreen() { ctl.screen.closing = true }

// pick returns the screen the view shows. It stays with one until that is closed.
func (v *screenView) pick(list []agentproto.BotScreen) (agentproto.BotScreen, bool) {
	for _, scr := range list {
		if scr.SessionID == v.session {
			return scr, true
		}
	}
	if len(list) == 0 {
		return agentproto.BotScreen{}, false
	}
	v.session = list[0].SessionID
	return list[0], true
}

func (v *screenView) stage(sessionID string) *stageState {
	if v.stages[sessionID] == nil {
		v.stages[sessionID] = &stageState{}
	}
	return v.stages[sessionID]
}

// takeScreen takes a screen over for the user, or hands it back to the Bot.
func (ctl *Controller) takeScreen(e agentchat.BotEntry, scr agentproto.BotScreen, sg *stageState, user bool) {
	sg.keys.open = false
	ctl.host.Bots().TakeScreenAsync(e.ServerID, scr.SessionID, user, func(err error) {
		switch {
		case err != nil:
			ctl.toastError(ctl.host.Tx(nil).BotsScreen(), err)
		case user:
			sg.focus = true
		default:
			// The Bot goes on in its chat.
			ctl.closeScreen()
		}
	})
}

func screenTitle(tx locales.Messages, e agentchat.BotEntry, scr agentproto.BotScreen) string {
	name := kit.FirstNonEmptyString(scr.Title, agentproto.SiteName(scr.URL))
	where := tx.BotsComputerWork()
	if scr.SessionID == e.BotView.ChatSessionID {
		where = tx.BotsComputerChat()
	}
	if name == "" {
		return where
	}
	return where + " · " + name
}

type screenBitmap struct {
	server, session string
	bitmap          *ui.Bitmap
	rev             uint64
}

// picture returns what is on a screen now, ready to draw.
func (ctl *Controller) picture(e agentchat.BotEntry, sessionID string, closely bool) (agentchat.ScreenPicture, *ui.Bitmap) {
	pic := ctl.host.Bots().LookAtScreen(e.ServerID, sessionID, closely)
	if pic.Image == nil {
		return pic, nil
	}
	if ctl.bitmaps == nil {
		ctl.bitmaps = map[string]*screenBitmap{}
	}
	key := e.ServerID + "/" + sessionID
	b := ctl.bitmaps[key]
	switch {
	case b == nil:
		// Old pictures go when their screens are closed.
		for old := range ctl.bitmaps {
			if _, ok := ctl.host.Bots().Screen(ctl.bitmaps[old].server, ctl.bitmaps[old].session); !ok {
				delete(ctl.bitmaps, old)
			}
		}
		b = &screenBitmap{server: e.ServerID, session: sessionID, bitmap: ui.NewBitmap(pic.Image), rev: pic.Rev}
		ctl.bitmaps[key] = b
	case b.rev != pic.Rev:
		b.rev = pic.Rev
		b.bitmap.Update(pic.Image)
	}
	return pic, b.bitmap
}

// computerView draws one screen.
type computerView struct {
	ctl   *Controller
	p     kit.Palette
	tx    locales.Messages
	e     agentchat.BotEntry
	scr   agentproto.BotScreen
	mine  bool // what the user does here goes to the page
	sg    *stageState
	phone bool
}

// renderScreen draws the full view over the window. While it shows, the keys
// are its own, so none of them gets into the chat behind it.
func (ctl *Controller) renderScreen(c *ui.Context, p kit.Palette) {
	st := &ctl.screen
	e, ok := ctl.host.Bots().FindByChat(st.chat)
	var scr agentproto.BotScreen
	var list []agentproto.BotScreen
	if ok && !e.Offline {
		list = ctl.host.Bots().Screens(e.ServerID, e.ID)
		scr, ok = st.pick(list)
	}
	if !ok || e.Offline {
		// The page is gone, so there is nothing to look at.
		*st = screenView{}
		return
	}
	winW, winH := c.Size()
	if box := ctl.previewBox.Bounds(c); box.W > 40 && ctl.profileOpen {
		st.from = box
	} else if st.from.W == 0 {
		st.from = ui.Rect{X: winW * .35, Y: winH * .4, W: winW * .3, H: winH * .3}
	}
	ui.Overlay(c, func() {
		layer := ui.Column(c.Key("bot-screen-view")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Canvas).Clip().Modal()
		target := float32(1)
		if st.closing {
			target = 0
		}
		at := target
		if !kit.MotionDisabled(ctl.host.Motion(), c) {
			if !st.grown {
				st.grown = true
				layer.Jump("grown", 0)
			}
			at = layer.AnimateTo("grown", target, kit.MotionNavPushAnimForMode(kit.MotionContextMode(c)))
		}
		if st.closing && at < .01 {
			*st = screenView{}
			c.Invalidate()
			return
		}
		if at < .999 {
			shrink := 1 - at
			layer.TransformOrigin(0, 0).Translate(st.from.X*shrink, st.from.Y*shrink).
				Scale(1-shrink*(1-st.from.W/max(winW, 1)), 1-shrink*(1-st.from.H/max(winH, 1))).Opacity(min(1, .3+at)).Radius(13 * shrink)
		}
		v := &computerView{
			ctl: ctl, p: p, tx: ctl.host.Tx(c), e: e, scr: scr, mine: scr.User && !scr.Elsewhere, sg: st.stage(scr.SessionID), phone: kit.IsPhoneWorkspace(c),
		}
		if v.phone && !st.closing {
			// The page takes the finger while the user has control, and a
			// picture larger than the view moves with it.
			swipe := kit.BackSwipe{Offset: &ctl.screenSwipe}
			if v.mine || v.sg.zoom > 1 {
				swipe.Edge = kit.BackSwipeEdge
			}
			x, back := swipe.Follow(c, layer)
			if x > 0 {
				layer.Shadow(-6, 0, 24, 0, ui.RGBA(10, 12, 24, .16))
			}
			if back {
				kit.PlayTouchHapticLight(c)
				*st = screenView{}
				c.Invalidate()
				return
			}
		}
		layer.Children(func() {
			if !v.mine {
				c.OnWindowShortcut(0, ui.KeyEscape, ctl.closeScreen)
			}
			v.renderBar(c, list)
			if v.mine && !v.phone {
				v.renderTools(c)
			}
			v.renderStage(c)
			if v.phone {
				v.renderPhoneBar(c)
			}
		})
	})
}

func (v *computerView) send(e agentproto.BotScreenEvent) {
	v.ctl.host.Bots().UseScreen(v.e.ServerID, v.scr.SessionID, e)
}

func (v *computerView) hairline(c *ui.Context) {
	ui.Box(c).FillWidth().Height(1).Shrink(0).Background(v.p.Border)
}

// barText says who uses the page, and for what.
func (v *computerView) barText() (lead, rest string) {
	name := v.e.Name
	switch {
	case v.scr.User && v.scr.Elsewhere:
		return v.tx.BotsComputerElsewhere(v.tx.BotsScreenPlace(v.scr.Browser, v.ctl.host.ServerLabel(v.e.ServerID))), v.tx.BotsComputerElsewhereNote()
	case v.scr.User:
		rest = v.scr.Ask
		if rest == "" {
			rest = v.tx.BotsComputerYoursNote(name)
		}
		return v.tx.BotsComputerYours(), rest
	case v.scr.Ask != "":
		return name, v.scr.Ask
	}
	if step := v.ctl.host.BotNow(v.e.ChatSessionID).Step; step != "" && v.scr.SessionID == v.e.BotView.ChatSessionID {
		return name, step
	}
	return name, agentproto.SiteName(v.scr.URL)
}

// renderBar has the way back, who uses the page, and the button to take over
// or hand back. It is tinted while the user has control.
func (v *computerView) renderBar(c *ui.Context, list []agentproto.BotScreen) {
	p := v.p
	left, top, h := float32(12), float32(0), float32(54)
	if v.phone {
		top, h = kit.PhoneTopSafeInset(v.ctl.host.Viewport(), kit.PlatformDesktop), 62
	} else if bar := c.TitleBar(); bar.Left > 0 {
		left = bar.Left + 10
	}
	row := ui.Row(c.Key("bot-screen-bar")).FillWidth().MinWidth(0).Height(h+top).Padding(top, 12, 0, left).Gap(11).Shrink(0).AlignItems(ui.Center)
	if v.scr.User {
		row.Background(p.AccentContainer)
	} else {
		row.Background(p.Pane)
	}
	if !v.phone {
		row.DragWindow()
	}
	row.Children(func() {
		v.ctl.quietButton(c, p, "bot-screen-back-to-chat", v.tx.BotsScreenClose(), kit.BackIcon).OnClick(func() {
			v.ctl.host.TouchHapticSelection(c)
			v.ctl.closeScreen()
		})
		kit.RenderBotFace(c, v.ctl.Face(c, v.e), 27)
		lead, rest := v.barText()
		ui.Column(c).Grow(1).MinWidth(0).Justify(ui.Center).Label(lead + ". " + rest).Children(func() {
			if v.phone {
				// The request is the reason to be here, so it gets two lines.
				ui.Text(c, lead).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…")
				ui.Text(c, rest).FontSize(kit.FontBody).LineHeight(1.25).TextColor(p.Muted).MaxLines(2).Ellipsis("…")
				return
			}
			ui.RichText(c, ui.Span{Text: lead + "  ", Weight: kit.WeightStrong, Color: p.Text}, ui.Span{Text: rest, Color: p.Muted}).FontSize(kit.FontReading).MaxLines(2).Ellipsis("…").MinWidth(0)
		})
		if len(list) > 1 {
			btn := v.ctl.quietButton(c, p, "bot-screen-which", v.tx.BotsComputerWhich(), kit.RDMoreIcon)
			v.ctl.host.AttachAdaptiveMenuButtonLazy(c, p, btn, "bot-screen-which-menu", v.tx.BotsComputerWhich(), func() []kit.ActionSheetItem {
				items := make([]kit.ActionSheetItem, 0, len(list))
				for _, scr := range list {
					items = append(items, kit.ActionSheetItem{Label: screenTitle(v.tx, v.e, scr), Checked: scr.SessionID == v.scr.SessionID, Run: func() { v.ctl.screen.session = scr.SessionID }})
				}
				return items
			})
		}
		label := v.tx.BotsComputerTake()
		if v.scr.User {
			label = v.tx.BotsComputerHandBack()
		}
		kit.ChatButton(c, "bot-screen-control", label, v.scr.User || v.scr.Ask != "").
			Disabled(v.ctl.host.Bots().TakingScreen(v.e.ServerID, v.scr.SessionID)).OnClick(func() {
			v.ctl.host.TouchHapticSelection(c)
			v.ctl.takeScreen(v.e, v.scr, v.sg, !v.scr.User)
		})
	})
	v.hairline(c)
}

// renderTools is the slim row of a browser while the user has control: back,
// forward, reload, the address, and the pages.
func (v *computerView) renderTools(c *ui.Context) {
	ui.Row(c.Key("bot-screen-tools")).FillWidth().MinWidth(0).Height(40).Padding(0, 12).Gap(4).Shrink(0).AlignItems(ui.Center).Children(func() {
		v.navButtons(c)
		v.renderAddress(c)
	})
	v.renderTabs(c)
	v.hairline(c)
}

func (v *computerView) navButtons(c *ui.Context) {
	nav := func(key, label, do string, icon kit.IconRef) {
		v.ctl.quietButton(c, v.p, "bot-screen-"+key, label, icon).Disabled(!v.mine).OnClick(func() { v.send(agentproto.BotScreenEvent{Do: do}) })
	}
	nav("back", v.tx.NavBack(), "back", kit.NavBackIcon)
	nav("forward", v.tx.NavForward(), "forward", kit.NavForwardIcon)
	nav("reload", v.tx.RpBrowserReload(), "reload", kit.RefreshIcon)
}

func (v *computerView) renderAddress(c *ui.Context) {
	sg := v.sg
	in := kit.SettingsTextField(c, "bot-screen-address", &sg.address, v.tx.BotsComputerAddress(), v.tx.BotsComputerAddress(), 0).Grow(1).MinWidth(0).FontSize(kit.FontBody)
	if !in.Focused() {
		sg.address = v.scr.URL
	}
	in.OnSubmit(func() {
		v.send(agentproto.BotScreenEvent{Do: "open", Text: sg.address})
		sg.focus = true
	})
}

// renderTabs lists the pages when there is more than one.
func (v *computerView) renderTabs(c *ui.Context) {
	if len(v.scr.Tabs) < 2 {
		return
	}
	p := v.p
	ui.ScrollHorizontal(c.Key("bot-screen-tabs")).FillWidth().Shrink(0).Children(func() {
		ui.Row(c).Padding(0, 12, 7, 12).Gap(4).AlignItems(ui.Center).Children(func() {
			for i, tab := range v.scr.Tabs {
				name := kit.FirstNonEmptyString(tab.Title, agentproto.SiteName(tab.URL))
				btn := ui.ButtonBase(c.Key(i)).Height(v.ctl.host.TouchControlSize(c, 26)).MaxWidth(200).Padding(0, 10).Radius(8).AlignItems(ui.Center).Shrink(0).
					Label(name).AccessSelected(tab.Active)
				tone := p.Muted
				if tab.Active {
					btn.Background(p.Pressed)
					tone = p.Text
				} else if kit.TouchHover(c, btn) {
					btn.Background(p.Hover)
				}
				btn.Children(func() {
					ui.Text(c, name).FontSize(kit.FontLabel).TextColor(tone).SingleLine().Ellipsis("…").MinWidth(0)
				})
				btn.OnClick(func() {
					if !tab.Active {
						v.send(agentproto.BotScreenEvent{Do: "tab", Tab: i + 1})
					}
				})
			}
			v.ctl.quietButton(c, p, "bot-screen-tab-close", v.tx.RpTabClose(), kit.CloseIcon).OnClick(func() { v.send(agentproto.BotScreenEvent{Do: "close"}) })
		})
	})
}

// renderPhoneBar has the buttons under the page, where a thumb reaches them.
func (v *computerView) renderPhoneBar(c *ui.Context) {
	if !v.mine {
		return
	}
	sg := v.sg
	bottom, keyboard := kit.PhoneBottomInsets(c, v.ctl.host.Viewport())
	if keyboard {
		// The view lies over the whole window, so it makes room for the keyboard itself.
		_, _, bottom, _ = c.SafeArea()
	}
	v.hairline(c)
	ui.Row(c.Key("bot-screen-phone-bar")).FillWidth().Padding(8, 14, 8+bottom, 14).Gap(8).Shrink(0).AlignItems(ui.Center).Children(func() {
		v.navButtons(c)
		ui.Spacer(c)
		kit.SettingsIconButton(c, "bot-screen-keyboard", v.p, v.tx.BotsComputerKeyboard(), kit.RDKeyboardIcon).AccessSelected(sg.keys.open).KeepFocus().OnClick(func() {
			v.ctl.host.TouchHapticSelection(c)
			sg.setKeyboard(!sg.keys.open)
		})
	})
	v.renderPhoneKeyboard(c)
}
