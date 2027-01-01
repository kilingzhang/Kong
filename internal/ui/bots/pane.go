package bots

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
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
	Chat func() string
	// Width is the room for the chat and the profile.
	Width func() float32
	// Left and Right are the room the window's own buttons take in the header.
	Left, Right func() float32
	// Lead draws the sidebar button of a narrow window, if it has one.
	Lead func()
	// Body draws the chat in the given width.
	Body func(width func() float32)
}

// RenderPane draws a Bot's chat with its header, and the profile next to it.
func (ctl *Controller) RenderPane(p kit.Palette, args PaneArgs) {
	live.Else(&args.Left, 0)
	live.Else(&args.Right, 0)
	still, anim := kit.MotionContextDisabled(), kit.MotionNavPushAnimForMode(kit.MotionContextMode())
	known := live.Of(func() bool {
		_, ok := ctl.host.Bots().FindByChat(args.Chat())
		return ok
	})
	beside := func() bool { return args.Width() <= 0 || args.Width() >= chatBeside+leastProfileWidth }
	open := kit.Moving(func() float32 { return kit.BoolToFloat(ctl.profileOpen && known()) }, kit.Sharing(anim), still)
	width := kit.Moving(func() float32 { return ctl.profileWidth(args.Chat(), args.Width(), beside()) }, anim, still)
	ui.Row().Key("bot-pane").Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0)).Children(func() {
		ui.Column().Key("bot-pane-chat").Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Height(s.Fill)).Children(func() {
			ctl.renderHeader(p, args)
			args.Body(func() float32 {
				if beside() {
					return max(0, args.Width()-width.Get()*open.Get())
				}
				return args.Width()
			})
		})
		ui.Show(func() bool { return known() && open.Get() >= .002 }, func() {
			glass := ctl.glass()
			ui.Box().Key("bot-pane-profile").Style(s.Overflow(s.Clip), s.NoShrink(true), live.Style(func() s.Attr {
				if beside() {
					at := s.Of(s.Width(width.Get()*open.Get()), s.Height(s.Fill))
					if !glass {
						at = s.Of(at, s.Background(p.Canvas))
					}
					return at
				}
				return s.Of(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Right(0), s.Width(width.Get()), s.ZIndex(8), s.X(width.Get()*(1-open.Get())),
					s.Background(p.Canvas), s.Shadow(s.BoxShadow{X: -6, Blur: 24, Color: s.RGBA(10, 12, 24, .16)}))
			})).Children(func() {
				ui.Box().Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Width(width.Get)).Children(func() {
					ui.Box().Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Width(1), s.Background(p.Border))
					ctl.RenderProfile(p, args.Chat)
				})
			})
		})
	})
}

// profileWidth is how wide the profile is: wider with a routine or a session
// detail, as far as the window has the room. Its tabs are of one width, so that
// nothing moves when the user switches between them.
func (ctl *Controller) profileWidth(chat string, window float32, beside bool) float32 {
	e, ok := ctl.host.Bots().FindByChat(chat)
	if !ok {
		return ProfileWidth
	}
	want := float32(ProfileWidth)
	if at := ctl.page(e).spot(); at.routine != "" || !at.look && at.showsWork() {
		want = routineWidth
	}
	room := window - 48
	if beside {
		room = window - chatBeside
	}
	if window <= 0 {
		room = want
	}
	return min(want, max(leastProfileWidth, room))
}

func (ctl *Controller) renderHeader(p kit.Palette, args PaneArgs) {
	head := ui.Box().Key("bot-pane-header").Style(s.Width(s.Fill), s.Height(HeaderHeight), s.NoShrink(true))
	if kit.PlatformDesktop {
		head.DragWindow()
	}
	left, right := live.Of(args.Left), live.Of(args.Right)
	head.Children(func() {
		ui.Row().PassThrough(true).Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Dynamic(func() s.Attr { return s.Padding(0, max(64, 52+right()), 0, max(64, left())) })).Children(func() {
			ctl.renderNamePill(p, args.Chat)
		})
		if args.Lead != nil {
			ui.Row().PassThrough(true).Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(left), s.Align(s.Center)).Children(args.Lead)
		}
		ui.Row().PassThrough(true).Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Right(func() float32 { return 12 + right() }), s.Align(s.Center)).Children(func() {
			ctl.renderScreenButton(p, args.Chat)
		})
	})
}

// RenderPhoneHeader draws the name and the screen button in the phone's
// navigation bar, after the back button.
func (ctl *Controller) RenderPhoneHeader(p kit.Palette, chat func() string) {
	ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Justify(s.Center), s.Align(s.Center)).Children(func() { ctl.renderNamePill(p, chat) })
	ui.Row().Style(s.Width(44), s.NoShrink(true), s.Justify(s.Center), s.Align(s.Center)).Children(func() { ctl.renderScreenButton(p, chat) })
}

// pillFace is the character in the pill. The chat below acts out the Bot's work.
// Up here it is how the Bot feels.
func (ctl *Controller) pillFace(chat string) kit.BotFace {
	e, known := ctl.host.Bots().FindByChat(chat)
	if !known {
		if m := ctl.meeting(); m != nil {
			return m.face()
		}
		return kit.BotFace{}
	}
	face := ctl.Face(e)
	switch face.Mood {
	case pixelart.BotThinking, pixelart.BotWorking, pixelart.BotSpeaking, pixelart.BotNeedsYou, pixelart.BotDone:
		face.Mood = pixelart.BotAtRest
	}
	return face
}

// renderNamePill says whose chat this is and opens the profile.
func (ctl *Controller) renderNamePill(p kit.Palette, chat func() string) {
	tx := ctl.host.Tx()
	h, font := float32(36), kit.FontReading
	if kit.IsPhoneWorkspace() {
		h, font = 38, kit.FontHeading
	}
	live.Sync(func() {
		if e, known := ctl.host.Bots().FindByChat(chat()); known {
			ctl.watch(e)
		}
	})
	type whose struct {
		shows, known bool
		name         string
	}
	live.From(func() whose {
		if e, known := ctl.host.Bots().FindByChat(chat()); known {
			return whose{true, true, e.Name}
		}
		if m := ctl.meeting(); m != nil {
			return whose{true, false, m.title(tx)}
		}
		return whose{}
	}, func(w whose) {
		if !w.shows {
			return
		}
		pill := ui.ButtonBase().Key("bot-name").Style(s.Height(h), s.Padding(0, 14, 0, 9), s.Radius(h/2), s.Gap(9), s.Align(s.Center), s.MinWidth(0), s.MaxWidth(s.Percent(100)),
			s.Background(p.SurfaceRaised), s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: s.RGBA(23, 25, 38, .05)}), s.BorderWidth(1), s.BorderColor(p.Border)).Label(w.name)
		if ctl.glass() && kit.IsDark() {
			pill.Style(s.Background(p.Text.Alpha(.08)), s.Shadow(s.BoxShadow{}))
		}
		if w.known {
			pill.Tooltip(tx.BotsProfileOpen(w.name)).Expanded(live.Of(func() bool { return ctl.profileOpen })).
				Style(kit.Hovered(s.BorderColor(p.BorderStrong)), s.Pressed(s.BorderColor(p.BorderStrong)))
			kit.ApplyTouchPressScale(pill, .97, false)
			press(pill, func() { ctl.SetProfileOpen(!ctl.profileOpen) })
		}
		kit.ApplyHoverColorTransition(pill)
		pill.Children(func() {
			live.From(func() kit.BotFace { return ctl.pillFace(chat()) }, func(f kit.BotFace) { kit.RenderBotFace(f, 18) })
			ui.Text(w.name).Style(s.FontSize(font), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
		})
	})
}

// renderScreenButton lights up in the Bot's color while it uses a page, and
// opens the profile, which shows the page.
func (ctl *Controller) renderScreenButton(p kit.Palette, chat func() string) {
	tx := ctl.host.Tx()
	type screen struct {
		known, used bool
		color       string
		place       string
	}
	toggle := func() { ctl.SetProfileOpen(!ctl.profileOpen) }
	live.From(func() screen {
		e, known := ctl.host.Bots().FindByChat(chat())
		if !known {
			return screen{}
		}
		scr, used := ctl.usedScreen(e)
		if !used {
			return screen{known: true}
		}
		return screen{true, true, e.Avatar.Color, ctl.screenPlace(tx, e, scr)}
	}, func(now screen) {
		if !now.known {
			return
		}
		rest, lit := p.Muted, p.Text
		if now.used {
			rest = pixelart.BotInk(now.color, kit.IsDark())
			lit = rest
		}
		tip := kit.FirstNonEmptyString(now.place, tx.BotsScreen())
		if kit.IsPhoneWorkspace() { // round, like the back button across from it
			kit.PhoneTopBarIconButton(kit.PhoneTopBarIconButtonOpts{
				Key: "bot-screen-button", Label: tx.BotsScreen(), Tooltip: tip, Palette: p,
				OnClick: func() {
					kit.PlayTouchHapticSelection()
					toggle()
				},
				RenderIcon: func(fg s.Color) {
					if now.used {
						fg = rest
					}
					kit.ScreenIcon.StandardView(fg)
				},
			})
			return
		}
		side := kit.WorkspaceControlSize(32)
		btn := ui.ButtonBase().Key("bot-screen-button").Style(s.Width(side), s.Height(side), s.Radius(9), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			s.When(live.Of(func() bool { return ctl.profileOpen }), s.Background(p.Hover))).Label(tx.BotsScreen()).Tooltip(tip)
		lights(fills(btn, p.Hover, p.Pressed), rest, lit)
		kit.ApplyHoverColorTransition(btn)
		kit.ApplyTouchPressScale(btn, .92, false)
		btn.Children(func() { kit.ScreenIcon.StandardView(s.Color{}) })
		press(btn, toggle)
	})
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

// shownBot is the Bot whose chat the user looks at.
func (ctl *Controller) shownBot() (agentchat.BotEntry, bool) {
	return ctl.host.Bots().FindByChat(ctl.host.ShownChat())
}

// HasPhoneProfile reports whether the shown chat's Bot has a profile to open.
func (ctl *Controller) HasPhoneProfile() bool {
	_, known := ctl.shownBot()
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
func (ctl *Controller) renderPhoneProfile(p kit.Palette, tx locales.Messages) {
	c := ui.Current()
	open := live.Of(func() bool {
		_, known := ctl.shownBot()
		return ctl.profileOpen && known
	})
	pulled := live.Of(func() float32 {
		if _, known := ctl.shownBot(); known {
			return ctl.pull.x
		}
		return 0
	})
	swept := false // a finger took the page away
	up := ui.NewAnimated(kit.BoolToFloat(ui.Untrack(open)), kit.Sharing(kit.MotionSheetAnimForMode(kit.MotionContextMode())))
	ui.Watch(open, func(on, _ bool) {
		at := kit.BoolToFloat(on)
		if ctl.pull.came || swept || kit.MotionContextDisabled() {
			up.Jump(at)
		} else {
			up.Set(at)
		}
		ctl.pull, swept = phonePull{}, false
	})
	stands := func() bool { return up.Get() >= .002 }
	aside := func() bool { return !stands() } // still under the finger
	ui.Show(func() bool { return stands() || pulled() >= .5 }, func() {
		ui.Overlay(func() {
			page := ui.Box().Key("bot-phone-profile").Style(s.Position(s.Absolute), s.Insets(0), s.Dynamic(func() s.Attr {
				size := c.Size().Get()
				if stands() {
					return s.Y(size.Height * (1 - up.Get()))
				}
				return s.Of(s.X(size.Width-pulled()), s.Shadow(s.BoxShadow{X: -10, Blur: 24, Color: s.RGBA(0, 0, 0, .24*pulled()/max(1, size.Width))}))
			})).IgnoreInput(aside).AccessHidden(aside).TabStop(false).FocusRing(false)
			page.Children(func() {
				ui.Show(stands, func() { ui.Shortcut(0, ui.KeyEscape, func() { ctl.SetProfileOpen(false) }) })
				ui.DynamicOn(live.Of(func() string {
					e, known := ctl.shownBot()
					if !known {
						return ""
					}
					return pageKey(e)
				}), func(string) {
					if e, known := ctl.shownBot(); known {
						ctl.phonePages(ctl.newProfile(p, tx, e), func() {
							swept = true
							ctl.SetProfileOpen(false)
						})
					}
				})
			})
			ui.Watch(stands, func(on, _ bool) {
				if on { // The page itself takes the focus, so no field brings up the keyboard.
					page.Modal()
					page.Focus()
				}
			})
		})
	})
}

// phonePages are the pages of the profile on the phone. A swipe to the right goes
// back one page, and from the Bot itself to its chat, which leave does.
func (ctl *Controller) phonePages(v *profile, leave func()) {
	inside := func(el ui.Element) ui.Element {
		return el.Style(s.Background(v.p.Canvas), live.Style(func() s.Attr {
			vp := ctl.host.Viewport()
			return s.Padding(kit.PhoneTopSafeInset(vp, kit.PlatformDesktop), vp.SafeRight, 0, vp.SafeLeft)
		}))
	}
	live.Sync(v.followWork)
	ui.DynamicOn(live.Of(v.st.spot), func(at spot) {
		all := s.Of(s.Width(s.Fill), s.Height(s.Fill))
		front := inside(ui.Box().Key("bot-phone-page-"+pageKey(v.bot())+"/"+at.name())).Style(all, s.ZIndex(1))
		swiped := kit.BackSwipe{
			Only: func(_, _ float32) bool { return !ctl.changedLook(v.bot(), v.st) },
			Back: func() {
				kit.PlayTouchHapticLight()
				if !ctl.stepBack(v.tx, v.st) {
					leave()
				}
			},
		}.Follow(front)
		front.Children(func() {
			ui.Box().Style(s.Grow(1), all).Children(func() { v.render(at) })
		})
		var under func()
		if before, ok := at.before(); ok {
			under = func() {
				inside(ui.Box()).Style(all).Children(func() {
					ui.Box().Style(s.Grow(1), all).Children(func() { v.render(before) })
				})
			}
		}
		swiped.Beneath(under)
	})
}
