package bots

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// A Bot works with its own pages in the background. The profile shows its
// screen small; the full view covers the window, to look closely or to take
// over.

// screenView is the full view of one of a Bot's screens.
type screenView struct {
	open    bool
	swept   bool   // it goes at once, without shrinking back into the preview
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
func (ctl *Controller) closeScreen() { ctl.screen.open = false }

// dropScreen takes the full view away at once.
func (ctl *Controller) dropScreen() { ctl.screen.open, ctl.screen.swept = false, true }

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
	if v.stages == nil {
		v.stages = map[string]*stageState{}
	}
	if v.stages[sessionID] == nil {
		v.stages[sessionID] = &stageState{}
	}
	return v.stages[sessionID]
}

// followScreen has the view go once there is nothing to look at any more.
func (ctl *Controller) followScreen() {
	st := &ctl.screen
	if !st.open {
		return
	}
	e, ok := ctl.host.Bots().FindByChat(st.chat)
	if ok && !e.Offline {
		_, ok = st.pick(ctl.host.Bots().Screens(e.ServerID, e.ID))
	}
	if !ok || e.Offline {
		ctl.dropScreen()
	}
}

// takeScreen takes a screen over for the user, or hands it back to the Bot.
func (ctl *Controller) takeScreen(e agentchat.BotEntry, scr agentproto.BotScreen, sg *stageState, user bool) {
	sg.keys.open = false
	ctl.host.Bots().TakeScreenAsync(e.ServerID, scr.SessionID, user, func(err error) {
		switch {
		case err != nil:
			ctl.toastError(ctl.host.Tx().BotsScreen(), err)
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

// screenBitmap is the picture of a screen, ready to draw.
type screenBitmap struct {
	server, session string
	bitmap          *ui.Bitmap
	rev             uint64
	// width and height are the page's own size, and pointer is where the Bot
	// points, if it does.
	width, height float32
	pointer       *agentproto.BotPointer
}

func screenKey(serverID, sessionID string) string { return serverID + "/" + sessionID }

// lookAt keeps the pictures of a screen coming while a view shows them. closely
// asks for every one.
func (ctl *Controller) lookAt(e agentchat.BotEntry, sessionID string, closely bool) {
	pic := ctl.host.Bots().LookAtScreen(e.ServerID, sessionID, closely)
	if pic.Image == nil {
		return
	}
	if ctl.bitmaps == nil {
		ctl.bitmaps = map[string]*screenBitmap{}
	}
	key := screenKey(e.ServerID, sessionID)
	b := ctl.bitmaps[key]
	switch {
	case b == nil:
		// Old pictures go when their screens are closed.
		for old, b := range ctl.bitmaps {
			if _, ok := ctl.host.Bots().Screen(b.server, b.session); !ok {
				delete(ctl.bitmaps, old)
			}
		}
		b = &screenBitmap{server: e.ServerID, session: sessionID, bitmap: ui.NewBitmap(pic.Image), rev: pic.Rev}
		ctl.bitmaps[key] = b
	case b.rev != pic.Rev:
		b.rev = pic.Rev
		b.bitmap.Update(pic.Image)
	}
	b.width, b.height, b.pointer = pic.Width, pic.Height, pic.Pointer
}

// bitmap is what is on a screen now, nil until the first picture is here.
func (ctl *Controller) bitmap(serverID, sessionID string) *ui.Bitmap {
	if b := ctl.bitmaps[screenKey(serverID, sessionID)]; b != nil {
		return b.bitmap
	}
	return nil
}

// renderScreen draws the full view over the window. While it shows, the keys
// are its own, so none of them gets into the chat behind it.
func (ctl *Controller) renderScreen(p kit.Palette, tx locales.Messages) {
	c, st := ui.Current(), &ctl.screen
	live.Sync(ctl.followScreen)
	open := live.Of(func() bool { return st.open })
	at := ui.NewAnimated(kit.BoolToFloat(st.open), kit.Sharing(kit.MotionNavPushAnimForMode(kit.MotionContextMode())))
	ui.Watch(open, func(open, _ bool) {
		to := kit.BoolToFloat(open)
		if kit.MotionContextDisabled() || !open && st.swept {
			at.Jump(to)
			return
		}
		if at.Target() == to {
			return
		}
		st.from = ctl.previewBox.LayoutBounds()
		if win := c.Size().Peek(); st.from.W <= 40 || !ctl.profileOpen {
			st.from = ui.Rect{X: win.Width * .35, Y: win.Height * .4, W: win.Width * .3, H: win.Height * .3}
		}
		at.Set(to)
	})
	ui.Show(func() bool { return open() || at.Get() >= .01 }, func() {
		ui.Overlay(func() { ctl.renderScreenLayer(p, tx, at) })
	})
}

func (ctl *Controller) renderScreenLayer(p kit.Palette, tx locales.Messages, at *ui.Animated) {
	c, st := ui.Current(), &ctl.screen
	layer := ui.Column().Key("bot-screen-view").TabStop(false).FocusRing(false).
		Style(s.Position(s.Absolute), s.Insets(0), s.Background(p.Canvas), s.Overflow(s.Clip), s.Origin(0, 0), s.Dynamic(func() s.Attr {
			at := at.Get()
			if at >= .999 {
				return s.Attr{}
			}
			shrink, win := 1-at, c.Size().Get()
			return s.Of(s.X(st.from.X*shrink), s.Y(st.from.Y*shrink),
				s.ScaleX(1-shrink*(1-st.from.W/max(win.Width, 1))), s.ScaleY(1-shrink*(1-st.from.H/max(win.Height, 1))),
				s.Opacity(min(1, .3+at)), s.Radius(13*shrink))
		}))
	layer.Modal()
	layer.Focus()
	if kit.IsPhoneWorkspace() {
		// The page takes the finger while the user has control, and a picture
		// larger than the view moves with it.
		swiped := kit.BackSwipe{
			Only: func(x, _ float32) bool { return !ctl.screenHeld() || x <= c.SafeArea().Peek().Left+kit.BackSwipeEdge },
			Back: func() {
				kit.PlayTouchHapticLight()
				ctl.dropScreen()
			},
		}.Follow(layer)
		layer.Style(s.When(func() bool { return swiped.X() > 0 }, s.Shadow(s.BoxShadow{X: -6, Blur: 24, Color: s.RGBA(10, 12, 24, .16)})))
	}
	type shown struct {
		chat, session string
		stage         *stageState
	}
	layer.Children(func() {
		ui.DynamicOn(live.Of(func() shown { return shown{st.chat, st.session, st.stage(st.session)} }), func(at shown) {
			(&computerView{ctl: ctl, p: p, tx: tx, phone: kit.IsPhoneWorkspace(), chat: at.chat, session: at.session, sg: at.stage}).render()
		})
	})
}

// screenHeld reports that a finger on the picture belongs to the picture.
func (ctl *Controller) screenHeld() bool {
	st := &ctl.screen
	e, _ := ctl.host.Bots().FindByChat(st.chat)
	scr, _ := ctl.host.Bots().Screen(e.ServerID, st.session)
	return st.stage(st.session).held(scr) != stageWatched
}

// computerView draws one screen.
type computerView struct {
	ctl           *Controller
	p             kit.Palette
	tx            locales.Messages
	phone         bool
	chat, session string
	sg            *stageState
	// e and screen are the Bot and its screen as they were last known, which
	// the view shows on its way out.
	e      agentchat.BotEntry
	screen agentproto.BotScreen
}

func (v *computerView) bot() agentchat.BotEntry {
	if e, ok := v.ctl.host.Bots().FindByChat(v.chat); ok {
		v.e = e
	}
	return v.e
}

func (v *computerView) scr() agentproto.BotScreen {
	if scr, ok := v.ctl.host.Bots().Screen(v.bot().ServerID, v.session); ok {
		v.screen = scr
	}
	return v.screen
}

// all are the Bot's screens.
func (v *computerView) all() []agentproto.BotScreen {
	e := v.bot()
	return v.ctl.host.Bots().Screens(e.ServerID, e.ID)
}

// mine reports that what the user does here goes to the page.
func (v *computerView) mine() bool { scr := v.scr(); return scr.User && !scr.Elsewhere }

func (v *computerView) send(e agentproto.BotScreenEvent) {
	v.ctl.host.Bots().UseScreen(v.bot().ServerID, v.session, e)
}

func (v *computerView) render() {
	live.Show(func() bool { return !v.mine() }, func() { ui.Shortcut(0, ui.KeyEscape, v.ctl.closeScreen) })
	v.renderBar()
	if !v.phone {
		live.Show(v.mine, v.renderTools)
	}
	v.renderStage()
	if v.phone {
		live.Sync(v.followKeyboard)
		live.Show(v.mine, v.renderPhoneBar)
	}
}

func (v *computerView) hairline() {
	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(v.p.Border))
}

// screenUse says who uses the page, and for what.
type screenUse struct{ lead, rest string }

func (v *computerView) use() screenUse {
	e, scr := v.bot(), v.scr()
	switch {
	case scr.User && scr.Elsewhere:
		return screenUse{v.tx.BotsComputerElsewhere(v.tx.BotsScreenPlace(scr.Browser, v.ctl.host.ServerLabel(e.ServerID))), v.tx.BotsComputerElsewhereNote()}
	case scr.User && scr.Ask != "":
		return screenUse{v.tx.BotsComputerYours(), scr.Ask}
	case scr.User:
		return screenUse{v.tx.BotsComputerYours(), v.tx.BotsComputerYoursNote(e.Name)}
	case scr.Ask != "":
		return screenUse{e.Name, scr.Ask}
	}
	if step := v.ctl.host.BotNow(e.ChatSessionID).Step; step != "" && v.session == e.BotView.ChatSessionID {
		return screenUse{e.Name, step}
	}
	return screenUse{e.Name, agentproto.SiteName(scr.URL)}
}

// renderBar has the way back, who uses the page, and the button to take over
// or hand back. It is tinted while the user has control.
func (v *computerView) renderBar() {
	c, ctl, p, tx := ui.Current(), v.ctl, v.p, v.tx
	row := ui.Row().Key("bot-screen-bar").Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(11), s.NoShrink(true), s.Align(s.Center),
		live.Style(func() s.Attr {
			left, top, h := float32(12), float32(0), float32(54)
			if v.phone {
				top, h = kit.PhoneTopSafeInset(ctl.host.Viewport(), kit.PlatformDesktop), 62
			} else if bar := c.TitleBar().Get(); bar.Left > 0 {
				left = bar.Left + 10
			}
			return s.Of(s.Height(h+top), s.Padding(top, 12, 0, left))
		}),
		s.Background(live.Of(func() s.Color {
			if v.scr().User {
				return p.AccentContainer
			}
			return p.Pane
		})))
	if !v.phone {
		row.DragWindow()
	}
	row.Children(func() {
		press(quietButton(p, "bot-screen-back-to-chat", tx.BotsScreenClose(), kit.BackIcon), ctl.closeScreen)
		ctl.ShowFace(v.bot, func(f kit.BotFace) { kit.RenderBotFace(f, 27) })
		live.From(v.use, v.renderUse)
		live.Show(func() bool { return len(v.all()) > 1 }, func() {
			btn := quietButton(p, "bot-screen-which", tx.BotsComputerWhich(), kit.RDMoreIcon)
			ctl.host.AttachAdaptiveMenuButtonLazy(p, btn, "bot-screen-which-menu", tx.BotsComputerWhich(), v.screensMenu)
		})
		type control struct{ user, asked bool }
		live.From(func() control { scr := v.scr(); return control{scr.User, scr.Ask != ""} }, func(now control) {
			label := tx.BotsComputerTake()
			if now.user {
				label = tx.BotsComputerHandBack()
			}
			press(kit.ChatButton("bot-screen-control", label, now.user || now.asked).
				Disabled(live.Of(func() bool { return ctl.host.Bots().TakingScreen(v.bot().ServerID, v.session) })), func() {
				ctl.takeScreen(v.bot(), v.scr(), v.sg, !now.user)
			})
		})
	})
	v.hairline()
}

func (v *computerView) renderUse(now screenUse) {
	p := v.p
	ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Justify(s.Center)).Label(now.lead + ". " + now.rest).Children(func() {
		if v.phone {
			// The request is the reason to be here, so it gets two lines.
			ui.Text(now.lead).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"))
			ui.Text(now.rest).Style(s.FontSize(kit.FontBody), s.LineHeight(1.25), s.TextColor(p.Muted), s.MaxLines(2), s.Ellipsis("…"))
			return
		}
		ui.RichText(func() {
			ui.Text(now.lead+"  ").Style(s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
			ui.Text(now.rest).Style(s.TextColor(p.Muted))
		}).Style(s.FontSize(kit.FontReading), s.MaxLines(2), s.Ellipsis("…"), s.MinWidth(0))
	})
}

// screensMenu leads to the Bot's other screens.
func (v *computerView) screensMenu() []kit.ActionSheetItem {
	var items []kit.ActionSheetItem
	for _, scr := range v.all() {
		items = append(items, kit.ActionSheetItem{
			Label: screenTitle(v.tx, v.bot(), scr), Checked: scr.SessionID == v.session,
			Run: func() { v.ctl.screen.session = scr.SessionID },
		})
	}
	return items
}

// renderTools is the slim row of a browser while the user has control: back,
// forward, reload, the address, and the pages.
func (v *computerView) renderTools() {
	ui.Row().Key("bot-screen-tools").Style(s.Width(s.Fill), s.MinWidth(0), s.Height(40), s.Padding(0, 12), s.Gap(4), s.NoShrink(true), s.Align(s.Center)).Children(func() {
		v.navButtons()
		v.renderAddress()
	})
	live.From(func() []agentproto.BotScreenTab { return v.scr().Tabs }, v.renderTabs)
	v.hairline()
}

func (v *computerView) navButtons() {
	nav := func(key, label, do string, icon kit.IconRef) {
		quietButton(v.p, "bot-screen-"+key, label, icon).OnClick(func() { v.send(agentproto.BotScreenEvent{Do: do}) })
	}
	nav("back", v.tx.NavBack(), "back", kit.NavBackIcon)
	nav("forward", v.tx.NavForward(), "forward", kit.NavForwardIcon)
	nav("reload", v.tx.RpBrowserReload(), "reload", kit.RefreshIcon)
}

func (v *computerView) renderAddress() {
	sg := v.sg
	in := kit.SettingsTextField("bot-screen-address", live.Field(func() *string { return &sg.address }), v.tx.BotsComputerAddress(), v.tx.BotsComputerAddress(), 0)
	in.OnSubmit(func() {
		v.send(agentproto.BotScreenEvent{Do: "open", Text: sg.address})
		sg.focus = true
	}).Style(s.Grow(1), s.MinWidth(0), s.FontSize(kit.FontBody))
	live.Sync(func() {
		if !in.Focused() {
			sg.address = v.scr().URL
		}
	})
}

// renderTabs lists the pages when there is more than one.
func (v *computerView) renderTabs(tabs []agentproto.BotScreenTab) {
	if len(tabs) < 2 {
		return
	}
	p := v.p
	ui.ScrollView().Key("bot-screen-tabs").Style(s.Overflow(s.ScrollX), s.Width(s.Fill), s.NoShrink(true)).Children(func() {
		ui.Row().Style(s.Padding(0, 12, 7, 12), s.Gap(4), s.Align(s.Center)).Children(func() {
			for i, tab := range tabs {
				name := kit.FirstNonEmptyString(tab.Title, agentproto.SiteName(tab.URL))
				btn := ui.ButtonBase().Key(i).Label(name).AccessSelected(tab.Active).
					Style(s.Height(kit.WorkspaceControlSize(26)), s.MaxWidth(200), s.Padding(0, 10), s.Radius(8), s.Align(s.Center), s.NoShrink(true))
				tone := p.Muted
				if tab.Active {
					tone = p.Text
					btn.Style(s.Background(p.Pressed))
				} else {
					btn.Style(kit.Hovered(s.Background(p.Hover)))
					btn.OnClick(func() { v.send(agentproto.BotScreenEvent{Do: "tab", Tab: i + 1}) })
				}
				btn.Children(func() {
					ui.Text(name).Style(s.FontSize(kit.FontLabel), s.TextColor(tone), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
				})
			}
			quietButton(p, "bot-screen-tab-close", v.tx.RpTabClose(), kit.CloseIcon).OnClick(func() { v.send(agentproto.BotScreenEvent{Do: "close"}) })
		})
	})
}

// renderPhoneBar has the buttons under the page, where a thumb reaches them.
func (v *computerView) renderPhoneBar() {
	c, sg := ui.Current(), v.sg
	v.hairline()
	ui.Row().Key("bot-screen-phone-bar").Style(s.Width(s.Fill), s.Gap(8), s.NoShrink(true), s.Align(s.Center), live.Style(func() s.Attr {
		bottom, keyboard := kit.PhoneBottomInsets(v.ctl.host.Viewport())
		if keyboard {
			// The view lies over the whole window, so it makes room for the keyboard itself.
			bottom = c.SafeArea().Get().Bottom
		}
		return s.Padding(8, 14, 8+bottom, 14)
	})).Children(func() {
		v.navButtons()
		ui.Spacer()
		keyboard := kit.SettingsIconButton("bot-screen-keyboard", v.p, v.tx.BotsComputerKeyboard(), kit.RDKeyboardIcon).
			AccessSelected(live.Of(func() bool { return sg.keys.open })).KeepFocus()
		press(keyboard, func() { sg.setKeyboard(!sg.keys.open) })
	})
	live.Show(func() bool { return sg.keys.open }, v.renderPhoneKeyboard)
}
