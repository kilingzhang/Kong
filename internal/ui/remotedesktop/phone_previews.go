package remotedesktop

import (
	"bytes"
	"context"
	"image/jpeg"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// Holding an icon on the bar shows its windows as pictures above the bar. The
// finger slides to one and lets go to open it. Letting go beside them leaves
// them open for a tap.

const (
	// rdPhoneMostWindows is how many pictures fit without scrolling.
	rdPhoneMostWindows = 9
	// rdPhonePictureFresh is how long a picture counts as the window's looks.
	rdPhonePictureFresh = 4 * time.Second
)

// rdPhonePictureH is the height of the pictures that stand perRow side by side:
// the fewer they are, the more of its window each one shows.
func rdPhonePictureH(perRow int) float32 {
	switch perRow {
	case 1:
		return 190
	case 2:
		return 122
	}
	return 83
}

// rdPhoneItem is one picture above the bar: a window, or one of the
// computer's screens.
type rdPhoneItem struct {
	key   rdPictureKey
	title string
	icon  *ui.Bitmap
	on    bool // what the phone shows now
}

func (r *Controller) phoneItems(st *remoteDesktopState, id string) []rdPhoneItem {
	var items []rdPhoneItem
	if id == rdSlotComputer {
		number := 0
		for _, d := range st.displays {
			if d.MadeByKong() {
				continue
			}
			number++
			items = append(items, rdPhoneItem{
				key:   rdPictureKey{display: d.ID},
				title: rdDisplayTitle(d, r.host.Tx().RemoteDesktopPhoneComputer()+" "+itoa(uint64(number))),
				on:    st.target.Kind == "display" && st.target.DisplayID == d.ID && !r.remoteDesktopIsAppMode(st),
			})
		}
		if len(items) < 2 {
			return nil // nothing to choose from
		}
		return items
	}
	for _, g := range rdOpenApps(st) {
		if g.key != id {
			continue
		}
		icon := r.remoteDesktopAppIconBitmap(st, g.key, g.iconPNG)
		active := st.appLib.activeAppWindow
		for _, w := range g.windows[:min(len(g.windows), rdPhoneMostWindows)] {
			items = append(items, rdPhoneItem{
				key: rdPictureKey{window: w.ID}, title: kit.FirstNonEmptyString(w.Title, g.appName), icon: icon,
				on: active != nil && active.ID == w.ID && r.remoteDesktopIsAppMode(st),
			})
		}
	}
	return items
}

// openPhoneItem shows what a picture above the bar stands for.
func (r *Controller) openPhoneItem(st *remoteDesktopState, key rdPictureKey) {
	r.closePhonePanel(st)
	kit.PlayTouchHapticLight()
	if key.window == 0 {
		if d, ok := rdDisplayByID(st.displays, key.display); ok {
			r.remoteDesktopShowScreen(d)
		}
		return
	}
	for _, w := range st.windows {
		if w.ID == key.window {
			r.remoteDesktopShowApp(w)
			return
		}
	}
}

// remoteDesktopShowScreen shows one of the computer's own screens as a whole.
func (r *Controller) remoteDesktopShowScreen(d kongproto.RemoteHostDisplay) {
	st := r.remoteDesktopState()
	if r.remoteDesktopIsAppMode(st) {
		st.phone.screen = d.ID // the display made for apps gives way to it
		r.remoteDesktopSetViewMode(rdViewModeDesktop)
	}
	st.phone.screen = 0
	if target := (kongproto.RemoteHostTarget{Kind: "display", DisplayID: d.ID}); st.target != target {
		r.startRemoteDesktopTarget(target, false)
	}
}

// bindPhoneHold opens an icon's windows once the finger rests on it, and
// follows the finger from there.
func (r *Controller) bindPhoneHold(st *remoteDesktopState, b ui.Element, id string) {
	if id == rdSlotAllApps {
		return
	}
	c, hold := ui.Current(), &st.phone.hold
	b.DragAxis().OnPointer(func(ev ui.PointerEvent) {
		following := hold.open == id && hold.taken
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button == 0 {
				hold.pressed, hold.at, hold.taken = id, c.Now(), false
			}
		case ui.PointerMove:
			switch {
			case following:
				if picked := hold.itemAt(ev.Window); picked != hold.picked {
					hold.picked = picked
					if picked >= 0 {
						kit.PlayTouchHapticSelection()
					}
					return
				}
			case hold.pressed == id && !b.LayoutBounds().Contains(ev.Window):
				hold.pressed = "" // it left before the windows came
				return
			}
			live.Quiet()
		default:
			hold.pressed = ""
			if !following {
				return
			}
			picked := hold.picked
			hold.picked = -1
			if ev.Kind == ui.PointerCancel {
				hold.taken = false
			} else if items := r.phoneItems(st, id); picked >= 0 && picked < len(items) {
				r.openPhoneItem(st, items[picked].key)
			}
		}
	})
}

// followPhoneHold opens the windows of the icon that a finger rests on.
func (r *Controller) followPhoneHold(st *remoteDesktopState) {
	hold := &st.phone.hold
	if hold.pressed == "" {
		return
	}
	if left := rdPhoneHoldAfter - ui.Current().Now().Sub(hold.at); left > 0 {
		live.Again(left)
		return
	}
	id := hold.pressed
	hold.pressed = ""
	if len(r.phoneItems(st, id)) > 0 {
		r.openPhonePanel(st, rdPhoneWindows)
		hold.open, hold.picked, hold.taken = id, -1, true
		kit.PlayTouchHapticLight()
	}
}

func (h *rdHoldState) itemAt(at ui.Point) int {
	for i, item := range h.items {
		if b := item.LayoutBounds(); b.W > 0 && b.Contains(at) {
			return i
		}
	}
	return -1
}

func (r *Controller) renderPhoneWindows(st *remoteDesktopState, a rdPhoneArgs) {
	hold := &st.phone.hold
	items := live.Memo(func() []rdPhoneItem { return r.phoneItems(st, hold.open) })
	keys := func() []rdPictureKey {
		out := make([]rdPictureKey, len(items()))
		for i, item := range items() {
			out[i] = item.key
		}
		return out
	}
	live.Sync(func() {
		if len(items()) == 0 {
			st.phone.closePanel()
			return
		}
		r.askPhonePictures(st, keys())
	})
	r.renderPhoneDim(st)
	ui.Column().Key("rd-phone-windows").Style(s.Position(s.Absolute), s.Left(8), s.Right(8), s.Bottom(8), s.Padding(12, 12, 10, 12), s.Gap(12), s.Radius(20),
		s.Background(a.ch.popBg), s.BorderWidth(1), s.BorderColor(a.ch.popBorder), s.Shadow(s.BoxShadow{Y: 16, Blur: 40, Color: s.RGBA(0, 0, 0, 0.5)})).Children(func() {
		live.From(keys, func(keys []rdPictureKey) {
			hold.items = make([]ui.Element, len(keys))
			perRow := min(3, len(keys))
			if len(keys) == 4 {
				perRow = 2
			}
			for from := 0; from < len(keys); from += perRow {
				ui.Row().Style(s.Width(s.Fill), s.Gap(9), s.Align(s.Start)).Children(func() {
					for i := from; i < from+perRow; i++ {
						if i < len(keys) {
							hold.items[i] = r.renderPhoneWindow(st, a, i, keys[i], rdPhonePictureH(perRow), func() rdPhoneItem {
								if now := items(); i < len(now) {
									return now[i]
								}
								return rdPhoneItem{key: keys[i]}
							})
						} else if from > 0 {
							ui.Box().Style(s.Grow(1), s.Basis(0))
						}
					}
				})
			}
		})
	})
}

func (r *Controller) renderPhoneWindow(st *remoteDesktopState, a rdPhoneArgs, i int, key rdPictureKey, h float32, now func() rdPhoneItem) ui.Element {
	hold := &st.phone.hold
	title, on := live.Of(func() string { return now().title }), live.Of(func() bool { return now().on })
	b := ui.ButtonBase().Key("rd-phone-window-" + itoa(uint64(key.window)) + "-" + itoa(uint64(key.display))).Label(title).AccessSelected(on)
	down := kit.Down(b)
	marked := live.Of(func() bool { return hold.picked == i || on() && hold.picked < 0 || down() })
	return b.Style(s.Direction(s.Vertical), s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(7), s.Align(s.Center), rdInk(kit.FontBody, kit.WeightMedium, a.ch.fgMuted),
		kit.Holds(marked, s.TextColor(a.ch.fgPrimary))).
		OnClick(func() { r.openPhoneItem(st, key) }).Children(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(h), s.Radius(10), s.Overflow(s.Clip), rdCenter(), s.Background(a.ch.pillBg),
			s.BorderWidth(1), s.BorderColor(a.ch.popBorder), s.When(marked, s.BorderWidth(2.5), s.BorderColor(a.ch.accent))).Children(func() {
			type looks struct{ picture, icon *ui.Bitmap }
			live.From(func() looks {
				if pic := hold.pictures[key]; pic != nil && pic.bmp != nil {
					return looks{picture: pic.bmp}
				}
				return looks{icon: now().icon}
			}, func(show looks) {
				switch {
				case show.picture != nil:
					// Where its title and its text begin.
					ui.Image(show.picture).Fit(ui.Cover).ObjectPosition(0, 0).Style(rdFill())
				case show.icon != nil:
					ui.Image(show.icon).Fit(ui.Contain).Style(rdSize(36, 36))
				default:
					kit.WSRemoteDesktopIcon.DrawView(24, a.ch.fgFaint, kit.WSRemoteDesktopIcon.Weight, true)
				}
			})
		})
		rdLabel(title).Style(s.MaxWidth(s.Percent(100)))
	})
}

// renderPhoneDim darkens the picture under a panel. A tap on it closes the
// panel.
func (r *Controller) renderPhoneDim(st *remoteDesktopState) {
	ui.Box().Key("rd-phone-dim").Style(rdCover(), s.Background(s.RGBA(0, 0, 0, 0.45))).OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress {
			r.closePhonePanel(st)
		}
	})
}

// askPhonePictures fetches the pictures that are missing or old. They come one
// after another: the road belongs to the computer's own picture first.
func (r *Controller) askPhonePictures(st *remoteDesktopState, keys []rdPictureKey) {
	hold := &st.phone.hold
	if st.client == nil || hold.noPicturesFrom == st.client {
		return
	}
	if hold.pictures == nil {
		hold.pictures = map[rdPictureKey]*rdPhonePicture{}
	}
	var want []rdPictureKey
	for _, k := range keys {
		pic := hold.pictures[k]
		if pic == nil {
			pic = &rdPhonePicture{}
			hold.pictures[k] = pic
		}
		if pic.asked || time.Since(pic.at) < rdPhonePictureFresh {
			continue
		}
		pic.asked = true
		want = append(want, k)
	}
	if len(want) == 0 {
		return
	}
	gen, client := st.gen, st.client
	go func() {
		for i, k := range want {
			bmp, err := fetchPhonePicture(client, k)
			stop := unknownToHost(err)
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if stop {
					cur.phone.hold.noPicturesFrom = client
				}
				for _, done := range want[i:] {
					if pic := cur.phone.hold.pictures[done]; pic != nil && (done == k || stop) {
						pic.asked, pic.at = false, time.Now()
						if done == k && bmp != nil {
							pic.bmp = bmp
						}
					}
				}
			})
			if stop {
				return
			}
		}
	}()
}

// unknownToHost reports whether err means that the computer's Kong is too old
// for a request.
func unknownToHost(err error) bool {
	apiErr, ok := kongproto.AsAPIError(err)
	return ok && (apiErr.Code == kongproto.ErrCodeMethodNotFound || apiErr.Code == kongproto.ErrCodeUnsupportedByPeer ||
		apiErr.Code == kongproto.ErrCodeRemoteHostUnsupported)
}

func fetchPhonePicture(client *kongrpc.Client, k rdPictureKey) (*ui.Bitmap, error) {
	var out kongproto.RemoteHostPreview
	in := kongproto.RemoteHostPreviewInput{WindowID: k.window, DisplayID: k.display, Width: 360}
	if err := client.Call(context.Background(), "remotehost.window.preview", in, &out); err != nil {
		return nil, err
	}
	img, err := jpeg.Decode(bytes.NewReader(out.JPEG))
	if err != nil {
		return nil, err
	}
	return ui.NewBitmap(img), nil
}
