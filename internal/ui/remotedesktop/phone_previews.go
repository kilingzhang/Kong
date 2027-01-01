package remotedesktop

import (
	"bytes"
	"context"
	"image/jpeg"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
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
	open  func()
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
				title: rdDisplayTitle(d, r.host.Msg().RemoteDesktopPhoneComputer()+" "+itoa(uint64(number))),
				on:    st.target.Kind == "display" && st.target.DisplayID == d.ID && !r.remoteDesktopIsAppMode(st),
				open:  func() { r.remoteDesktopShowScreen(d) },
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
		for _, w := range g.windows {
			if len(items) == rdPhoneMostWindows {
				break
			}
			title := w.Title
			if title == "" {
				title = g.appName
			}
			active := st.appLib.activeAppWindow
			items = append(items, rdPhoneItem{
				key: rdPictureKey{window: w.ID}, title: title, icon: icon,
				on:   active != nil && active.ID == w.ID && r.remoteDesktopIsAppMode(st),
				open: func() { r.remoteDesktopShowApp(w) },
			})
		}
	}
	return items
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
func (r *Controller) bindPhoneHold(c *ui.Context, st *remoteDesktopState, b ui.Element, s rdPhoneSlot) {
	if s.id == rdSlotAllApps {
		return
	}
	hold := &st.phone.hold
	var self ui.Handle
	b.Bind(&self)
	b.PointerPosition() // the finger stays with the icon wherever it goes
	if hold.pressed == s.id {
		if hold.at.IsZero() {
			hold.at = c.Now() // the time is known only while drawing
		}
		if left := rdPhoneHoldAfter - c.Now().Sub(hold.at); left > 0 {
			c.After(left)
		} else {
			hold.pressed = ""
			if items := r.phoneItems(st, s.id); len(items) > 0 {
				r.openPhonePanel(st, rdPhoneWindows)
				hold.open, hold.picked, hold.taken = s.id, -1, true
				kit.PlayTouchHapticLight(c)
			}
		}
	}
	b.HandleInput(func(ev ui.InputEvent) bool {
		switch ev.Kind {
		case ui.InputPointerDown:
			if ev.Button != 0 {
				return false
			}
			hold.pressed, hold.at, hold.taken = s.id, time.Time{}, false
			r.host.InvalidateAllWindows()
			return true // the moves and the end come here too
		case ui.InputPointerMove:
			at := self.Bounds(c)
			if hold.open != s.id || !hold.taken {
				if hold.pressed == s.id && (ev.X < 0 || ev.Y < 0 || ev.X > at.W || ev.Y > at.H) {
					hold.pressed = "" // it left before the windows came
				}
				return true
			}
			if picked := hold.itemAt(c, at.X+ev.X, at.Y+ev.Y); picked != hold.picked {
				hold.picked = picked
				if picked >= 0 {
					kit.PlayTouchHapticSelection(c)
				}
				r.host.InvalidateAllWindows()
			}
			return true
		case ui.InputPointerUp:
			hold.pressed = ""
			if hold.open != s.id || !hold.taken {
				return false
			}
			picked := hold.picked
			hold.picked = -1
			if ev.Canceled {
				hold.taken = false
			} else if items := r.phoneItems(st, s.id); picked >= 0 && picked < len(items) {
				r.closePhonePanel(st)
				kit.PlayTouchHapticLight(c)
				items[picked].open()
			}
			r.host.InvalidateAllWindows()
			return true
		}
		return false
	})
}

func (h *rdHoldState) itemAt(c *ui.Context, x, y float32) int {
	for i := range h.items {
		b := h.items[i].Bounds(c)
		if b.W > 0 && x >= b.X && x < b.X+b.W && y >= b.Y && y < b.Y+b.H {
			return i
		}
	}
	return -1
}

func (r *Controller) renderPhoneWindows(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs) {
	hold := &st.phone.hold
	items := r.phoneItems(st, hold.open)
	if len(items) == 0 {
		st.phone.closePanel()
		return
	}
	keys := make([]rdPictureKey, len(items))
	for i := range items {
		keys[i] = items[i].key
	}
	r.askPhonePictures(st, keys)
	if len(hold.items) != len(items) {
		hold.items = make([]ui.Handle, len(items))
	}
	r.renderPhoneDim(c, st)
	perRow := min(3, len(items))
	if len(items) == 4 {
		perRow = 2
	}
	ui.Column(c.Key("rd-phone-windows")).Absolute().Left(8).Right(8).Bottom(8).Padding(12, 12, 10, 12).Gap(12).Radius(20).
		Background(a.ch.popBg).Border(1, a.ch.popBorder).Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
		for from := 0; from < len(items); from += perRow {
			row := items[from:min(len(items), from+perRow)]
			ui.Row(c.Key("rd-phone-windows-" + itoa(uint64(from)))).FillWidth().Gap(9).Children(func() {
				for i, item := range row {
					r.renderPhoneWindow(c, st, a, item, rdPhonePictureAt{&hold.items[from+i], hold.picked == from+i, rdPhonePictureH(perRow)})
				}
				for i := len(row); i < perRow && from > 0; i++ {
					ui.Box(c.Key("rd-phone-window-none-" + itoa(uint64(i)))).Grow(1).Basis(0)
				}
			})
		}
	})
}

// rdPhonePictureAt is the place of one picture above the bar.
type rdPhonePictureAt struct {
	handle *ui.Handle
	picked bool // the finger is on it
	h      float32
}

func (r *Controller) renderPhoneWindow(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs, item rdPhoneItem, at rdPhonePictureAt) {
	key := "rd-phone-window-" + itoa(uint64(item.key.window)) + "-" + itoa(uint64(item.key.display))
	b := ui.ButtonBase(c.Key(key)).Bind(at.handle).Grow(1).Basis(0).MinWidth(0).Label(item.title).AccessSelected(item.on)
	marked := at.picked || (item.on && st.phone.hold.picked < 0) || b.Pressed()
	b.Children(func() {
		ui.Column(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
			frame := ui.Box(c).FillWidth().Height(at.h).Radius(10).Clip().Center().Background(a.ch.pillBg).Border(1, a.ch.popBorder)
			if marked {
				frame.Border(2.5, a.ch.accent)
			}
			frame.Children(func() {
				if pic := st.phone.hold.pictures[item.key]; pic != nil && pic.bmp != nil {
					ui.Image(c, pic.bmp).Fill().Fit(ui.Cover).ObjectPosition(0, 0) // where its title and its text begin
				} else if item.icon != nil {
					ui.Image(c, item.icon).Size(36, 36).Fit(ui.Contain)
				} else {
					kit.WSRemoteDesktopIcon.DrawView(c, 24, a.ch.fgFaint, kit.WSRemoteDesktopIcon.Weight, true)
				}
			})
			col := a.ch.fgMuted
			if marked {
				col = a.ch.fgPrimary
			}
			ui.Text(c, item.title).MaxWidthPercent(100).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(col).SingleLine().Ellipsis("…")
		})
	})
	b.OnClick(func() {
		r.closePhonePanel(st)
		kit.PlayTouchHapticLight(c)
		item.open()
	})
}

// renderPhoneDim darkens the picture under a panel. A tap on it closes the
// panel.
func (r *Controller) renderPhoneDim(c *ui.Context, st *remoteDesktopState) {
	dim := ui.Box(c.Key("rd-phone-dim")).Absolute().Fill().Background(ui.RGBA(0, 0, 0, 0.45))
	dim.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerDown {
			r.closePhonePanel(st)
		}
		return true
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
