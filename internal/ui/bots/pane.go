package bots

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
)

const (
	// HeaderHeight is the height of the header over a Bot's chat.
	HeaderHeight = float32(54)
	// chatBeside is the least width of a chat with the profile next to it.
	// With less room the profile lies over the chat.
	chatBeside = float32(420)
)

// PaneArgs describe the place of a Bot's chat on the Mac.
type PaneArgs struct {
	// Chat is the session shown, "" for a Bot to be.
	Chat string
	// Width is the room for the chat and the profile.
	Width float32
	// Left and Right are the room the window's own buttons take in the header.
	Left, Right float32
	// Lead draws the sidebar button of a narrow window, if it has one.
	Lead func()
	// Body draws the chat in the given width.
	Body func(width float32)
}

// RenderPane draws a Bot's chat with its header, and the profile next to it.
func (ctl *Controller) RenderPane(c *ui.Context, p kit.Palette, args PaneArgs) {
	_, known := ctl.host.Bots().FindByChat(args.Chat)
	still := kit.MotionDisabled(ctl.host.Motion(), c)
	row := ui.Row(c.Key("bot-pane")).Fill().MinWidth(0).MinHeight(0)
	target := float32(0)
	if ctl.profileOpen && known {
		target = 1
	}
	open := target
	if !still {
		open = row.AnimateTo("profile", target, kit.MotionNavPushAnimForMode(kit.MotionContextMode(c)))
	}
	beside := args.Width <= 0 || args.Width >= chatBeside+leastProfileWidth
	width := ctl.profileWidth(args, beside)
	if !still {
		width = row.AnimateTo("profile-width", width, kit.MotionNavPushAnimForMode(kit.MotionContextMode(c)))
	}
	chatW := args.Width
	if beside {
		chatW = max(0, args.Width-width*open)
	}
	row.Children(func() {
		ui.Column(c.Key("bot-pane-chat")).Grow(1).MinWidth(0).MinHeight(0).FillHeight().Children(func() {
			ctl.renderHeader(c, p, args)
			args.Body(chatW)
		})
		if open < .002 || !known {
			return
		}
		side := ui.Box(c.Key("bot-pane-profile")).Clip().Shrink(0)
		if !beside || !ctl.glass(c) {
			side.Background(p.Canvas)
		}
		if beside {
			side.Width(width * open).FillHeight()
		} else {
			side.Absolute().Top(0).Bottom(0).Right(0).Width(width).ZIndex(8).Translate(width*(1-open), 0).
				Shadow(-6, 0, 24, 0, ui.RGBA(10, 12, 24, .16))
		}
		side.Children(func() {
			ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Width(width).Children(func() {
				ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Width(1).Background(p.Border)
				ctl.RenderProfile(c, p, args.Chat)
			})
		})
	})
}

// profileWidth is how wide the profile is: wider with a routine or a session
// detail, as far as the window has the room. Its tabs are of one width, so that
// nothing moves when the user switches between them.
func (ctl *Controller) profileWidth(args PaneArgs, beside bool) float32 {
	e, ok := ctl.host.Bots().FindByChat(args.Chat)
	if !ok {
		return ProfileWidth
	}
	st := ctl.page(e)
	want := float32(ProfileWidth)
	switch {
	case st.routineID != "":
		want = routineWidth
	case st.edit == nil && st.showsWork():
		want = routineWidth
	}
	room := args.Width - 48
	if beside {
		room = args.Width - chatBeside
	}
	if args.Width <= 0 {
		room = want
	}
	return min(want, max(leastProfileWidth, room))
}

func (ctl *Controller) renderHeader(c *ui.Context, p kit.Palette, args PaneArgs) {
	head := ui.Box(c.Key("bot-pane-header")).FillWidth().Height(HeaderHeight).Shrink(0)
	if kit.PlatformDesktop {
		head.DragWindow()
	}
	head.Children(func() {
		ui.Row(c).Fill().PassThrough().AlignItems(ui.Center).Justify(ui.Center).Padding(0, max(64, 52+args.Right), 0, max(64, args.Left)).Children(func() { ctl.renderNamePill(c, p, args.Chat) })
		if args.Lead != nil {
			ui.Row(c).Absolute().PassThrough().Top(0).Bottom(0).Left(args.Left).AlignItems(ui.Center).Children(args.Lead)
		}
		ui.Row(c).Absolute().PassThrough().Top(0).Bottom(0).Right(12 + args.Right).AlignItems(ui.Center).Children(func() { ctl.renderScreenButton(c, p, args.Chat) })
	})
}

// RenderPhoneHeader draws the name and the screen button in the phone's
// navigation bar, after the back button.
func (ctl *Controller) RenderPhoneHeader(c *ui.Context, p kit.Palette, chatSessionID string) {
	ui.Row(c).Grow(1).MinWidth(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() { ctl.renderNamePill(c, p, chatSessionID) })
	ui.Row(c).Width(44).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() { ctl.renderScreenButton(c, p, chatSessionID) })
}

// renderNamePill says whose chat this is and opens the profile.
func (ctl *Controller) renderNamePill(c *ui.Context, p kit.Palette, chatSessionID string) {
	e, known := ctl.host.Bots().FindByChat(chatSessionID)
	m := ctl.meeting()
	if !known && m == nil {
		return
	}
	h, font, face := float32(36), kit.FontReading, kit.BotFace{}
	if kit.IsPhoneWorkspace(c) {
		h, font = 38, kit.FontHeading
	}
	name := e.Name
	if known {
		face = ctl.Face(c, e)
		// The chat below acts out its work. Up here it is how the bot feels.
		switch face.Mood {
		case pixelart.BotThinking, pixelart.BotWorking, pixelart.BotSpeaking, pixelart.BotNeedsYou, pixelart.BotDone:
			face.Mood = pixelart.BotAtRest
		}
	} else {
		face, name = m.face(ctl, c), m.title(ctl.host.Tx(c))
	}
	pill := ui.ButtonBase(c.Key("bot-name")).Height(h).Padding(0, 14, 0, 9).Radius(h/2).Gap(9).AlignItems(ui.Center).MinWidth(0).MaxWidthPercent(100).
		Background(p.SurfaceRaised).Shadow(0, 1, 2, 0, ui.RGBA(23, 25, 38, .05)).Label(name)
	if ctl.glass(c) && c.Theme().Dark {
		pill.Background(p.Text.Alpha(.08)).Shadow(0, 0, 0, 0, ui.Transparent)
	}
	if known {
		pill.Tooltip(ctl.host.Tx(c).BotsProfileOpen(name)).Expanded(ctl.profileOpen)
	}
	if known && (pill.Pressed() || kit.TouchHover(c, pill)) {
		pill.Border(1, p.BorderStrong)
	} else {
		pill.Border(1, p.Border)
	}
	kit.ApplyHoverColorTransition(c, pill)
	if known {
		kit.ApplyTouchPressScale(c, pill, .97, kit.MotionDisabled(ctl.host.Motion(), c))
	}
	pill.Children(func() {
		kit.RenderBotFace(c, face, 18)
		ui.Text(c, name).FontSize(font).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0)
	})
	kit.BindTouchClick(c, pill, func() {
		if known {
			ctl.host.TouchHapticSelection(c)
			ctl.SetProfileOpen(!ctl.profileOpen)
		}
	})
}

// renderScreenButton lights up in the Bot's color while it uses a page, and
// opens the profile, which shows the page.
func (ctl *Controller) renderScreenButton(c *ui.Context, p kit.Palette, chatSessionID string) {
	e, known := ctl.host.Bots().FindByChat(chatSessionID)
	if !known {
		return
	}
	tx, still := ctl.host.Tx(c), kit.MotionDisabled(ctl.host.Motion(), c)
	tone, tip := p.Muted, tx.BotsScreen()
	scr, used := ctl.usedScreen(e)
	if used {
		tone = pixelart.BotInk(e.Avatar.Color, c.Theme().Dark)
		tip = kit.FirstNonEmptyString(ctl.screenPlace(tx, e, scr), tip)
	}
	toggle := func() {
		ctl.host.TouchHapticSelection(c)
		ctl.SetProfileOpen(!ctl.profileOpen)
	}
	if kit.IsPhoneWorkspace(c) { // round, like the back button across from it
		kit.PhoneTopBarIconButton(c, kit.PhoneTopBarIconButtonOpts{
			Key: "bot-screen-button", Label: tx.BotsScreen(), Tooltip: tip, Palette: p, DisableMotion: still, OnClick: toggle,
			RenderIcon: func(fg ui.Color) {
				if used {
					fg = tone
				}
				kit.ScreenIcon.StandardView(c, fg)
			},
		})
		return
	}
	side := ctl.host.TouchControlSize(c, 32)
	btn := ui.ButtonBase(c.Key("bot-screen-button")).Size(side, side).Radius(9).Center().Shrink(0).Label(tx.BotsScreen())
	if !used && (btn.Pressed() || kit.TouchHover(c, btn)) {
		tone = p.Text
	}
	switch {
	case btn.Pressed():
		btn.Background(p.Pressed)
	case ctl.profileOpen, kit.TouchHover(c, btn):
		btn.Background(p.Hover)
	}
	btn.Tooltip(tip)
	kit.ApplyHoverColorTransition(c, btn)
	kit.ApplyTouchPressScale(c, btn, .92, still)
	btn.Children(func() { kit.ScreenIcon.StandardView(c, tone) })
	kit.BindTouchClick(c, btn, toggle)
}

// usedScreen is the screen a Bot, or the user in its place, works on now.
func (ctl *Controller) usedScreen(e agentchat.BotEntry) (agentproto.BotScreen, bool) {
	list := ctl.host.Bots().Screens(e.ServerID, e.ID)
	if e.Offline || len(list) == 0 {
		return agentproto.BotScreen{}, false
	}
	return list[0], e.State == agentproto.BotStateWorking || list[0].User || list[0].Ask != ""
}

// phonePull is the profile while a swipe to the left brings it in: how far it
// is in, and whether it got there, for the page not to come up from below too.
type phonePull struct {
	x    float32
	came bool
}

// HasPhoneProfile reports whether the shown chat's Bot has a profile to open.
func (ctl *Controller) HasPhoneProfile() bool {
	_, known := ctl.host.Bots().FindByChat(ctl.host.ShownChat())
	return known && !ctl.profileOpen
}

// PullPhoneProfile shows the profile x into the screen from the right, and opens
// it once it is there.
func (ctl *Controller) PullPhoneProfile(x float32, there bool) {
	ctl.pull = phonePull{x: x, came: there || ctl.pull.came}
	if there {
		ctl.SetProfileOpen(true)
	}
}

// renderPhoneProfile is the profile as a page over the whole window, which a
// button brings from below and a finger from the right.
func (ctl *Controller) renderPhoneProfile(c *ui.Context, p kit.Palette) {
	chat := ctl.host.ShownChat()
	e, known := ctl.host.Bots().FindByChat(chat)
	target := float32(0)
	if ctl.profileOpen && known {
		target = 1
	}
	winW, winH := c.Size()
	ui.Overlay(c, func() {
		page := ui.Box(c.Key("bot-phone-profile")).Absolute().Left(0).Right(0).Top(0).Bottom(0)
		at := target
		if !kit.MotionDisabled(ctl.host.Motion(), c) {
			at = page.AnimateTo("up", target, kit.MotionSheetAnimForMode(kit.MotionContextMode(c)))
		}
		if ctl.pull.came {
			at, ctl.pull = page.Jump("up", 1), phonePull{}
		}
		pull := ctl.pull.x
		if at < .002 && pull < .5 || !known {
			page.IgnoreInput(true)
			return
		}
		vp := ctl.host.Viewport()
		if at < .002 { // still under the finger
			page.IgnoreInput(true).AccessHidden(true).Translate(winW-pull, 0).
				Shadow(-10, 0, 24, 0, ui.RGBA(0, 0, 0, 0.24*pull/max(1, winW)))
		} else {
			// The page itself takes the focus, so no field brings up the keyboard.
			page.Modal().TabStop(false).FocusRing(false).Translate(0, winH*(1-at))
		}
		st, tx := ctl.page(e), ctl.host.Tx(c)
		inside := func(el ui.Element) ui.Element {
			return el.Background(p.Canvas).Padding(kit.PhoneTopSafeInset(vp, kit.PlatformDesktop), vp.SafeRight, 0, vp.SafeLeft)
		}
		page.Children(func() {
			if at >= .002 {
				c.OnWindowShortcut(0, ui.KeyEscape, func() { ctl.SetProfileOpen(false) })
			}
			// A swipe to the right goes back one page, and from the Bot itself
			// to its chat.
			shows := st.shows()
			front := inside(ui.Box(c.Key("bot-phone-page-" + pageKey(e) + "/" + shows)).Fill().ZIndex(1))
			swipe := kit.BackSwipe{Offset: &ctl.profileSwipe}
			x, back := float32(0), false
			if !ctl.changedLook(e, st) {
				x, back = swipe.Follow(c, front)
			}
			front.Children(func() {
				ui.Box(c).Grow(1).FillWidth().FillHeight().Children(func() { ctl.RenderProfile(c, p, chat) })
			})
			var under func()
			if shows != "" {
				under = func() {
					inside(ui.Box(c).Fill()).Children(func() {
						ui.Box(c).Grow(1).FillWidth().FillHeight().Children(func() { ctl.renderBefore(c, p, tx, e, st) })
					})
				}
			}
			swipe.Beneath(c, "bot-phone-page", x, under)
			if !back {
				return
			}
			kit.PlayTouchHapticLight(c)
			if !ctl.stepBack(tx, st) {
				ctl.SetProfileOpen(false)
				page.Jump("up", 0)
			}
			c.Invalidate()
		})
	})
}
