package bots

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // pictures the user uploads
	"image/png"

	"github.com/egoist/mygo/ui"
	"golang.org/x/image/draw"
	"kong/internal/agentproto"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/locales"
)

// avatarSide is the size an uploaded picture is scaled to, in pixels.
const avatarSide = 256

// avatarPicture cuts an uploaded picture to a square PNG small enough to send.
func avatarPicture(data []byte) ([]byte, error) {
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	side := min(b.Dx(), b.Dy())
	if side == 0 {
		return nil, errors.New("empty picture")
	}
	x, y := b.Min.X+(b.Dx()-side)/2, b.Min.Y+(b.Dy()-side)/2
	dst := image.NewRGBA(image.Rect(0, 0, avatarSide, avatarSide))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, image.Rect(x, y, x+side, y+side), draw.Src, nil)
	var out bytes.Buffer
	err = png.Encode(&out, dst)
	return out.Bytes(), err
}

// look is how a Bot looks and what it is called, while the user picks.
type look struct {
	name    string
	label   string
	avatar  agentproto.BotAvatar
	picture []byte // an uploaded picture, sent when the user is done
}

func (l *look) usePicture(pic []byte) {
	l.picture, l.avatar.Image = pic, ""
	if len(pic) > 0 {
		l.avatar.Image = fmt.Sprintf("%x", sha256.Sum256(pic))
	}
}

// lookEditor draws the fields of a look: the picture large, the name under it,
// the shapes, the colors, and the way to a picture of one's own.
type lookEditor struct {
	key  string
	look *look
	// width is the room for the shapes, six in a row.
	width    float32
	disabled bool
	// withLabel shows the field for the line under the name.
	withLabel bool
	// err is what was wrong the last time. A new name clears it.
	err    *string
	submit func()
}

const lookColumns = 6

func (ctl *Controller) renderLook(c *ui.Context, p kit.Palette, tx locales.Messages, ed lookEditor) {
	l := ed.look
	still := kit.MotionDisabled(ctl.host.Motion(), c)
	ui.Column(c.Key(ed.key)).FillWidth().Gap(14).AlignItems(ui.Center).Children(func() {
		kit.RenderBotPicture(c, kit.BotFace{BotAvatar: l.avatar, Picture: l.picture, ID: ed.key, Still: still}, 92)
		ui.Column(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ctl.renderLookField(c, p, ed, lookField{key: "name", label: tx.BotsFieldName(), value: &l.name, limit: agentproto.MaxBotNameRunes, weight: 600})
			if ed.withLabel {
				ctl.renderLookField(c, p, ed, lookField{key: "label", label: tx.BotsFieldJob(), value: &l.label, limit: agentproto.MaxBotLabelRunes, weight: 400})
			}
		})
		const gap = float32(5)
		cell := min(46, (ed.width-gap*(lookColumns-1))/lookColumns)
		ui.Row(c.Key("shapes")).Width(cell*lookColumns + gap*(lookColumns-1) + .5).Gap(gap).Wrap().Role(ui.RoleRadioGroup).Label(tx.BotsShape()).Children(func() {
			for _, shape := range agentproto.BotAvatarShapes {
				ctl.renderShape(c, p, tx, ed, shape, cell)
			}
		})
		dot := float32(21)
		if kit.IsPhoneWorkspace(c) || kit.UsesTouchControls(c) {
			dot = 26
		}
		ui.Row(c.Key("colors")).Gap(min(8, (ed.width-10*dot)/9)).Role(ui.RoleRadioGroup).Label(tx.BotsColor()).Children(func() {
			for _, color := range agentproto.BotAvatarColors {
				ctl.renderColor(c, p, tx, ed, color, dot)
			}
		})
		ctl.renderOwnPicture(c, p, tx, ed)
	})
}

// lookField is one line of text of a look.
type lookField struct {
	key, label    string
	value         *string
	limit, weight int
}

func (ctl *Controller) renderLookField(c *ui.Context, p kit.Palette, ed lookEditor, f lookField) {
	h, font := float32(36), float32(14)
	if kit.IsPhoneWorkspace(c) {
		h, font = 44, 16
	}
	in := ui.TextInputBase(c.Key(ed.key+"-"+f.key), f.value).Width(min(220, ed.width)).Height(h).Padding(0, 12).Radius(10).
		FontSize(font).FontWeight(f.weight).TextAlign(ui.Center).TextColor(p.Text).PlaceholderColor(p.Tertiary).Placeholder(f.label).Label(f.label).
		MaxLength(f.limit).Disabled(ed.disabled).Background(p.SurfaceSubtle)
	if in.Focused() {
		in.Border(1, p.Accent.Alpha(.6))
	} else {
		in.Border(1, p.Border)
	}
	if in.Changed() {
		*ed.err = ""
	}
	if in.Submitted() {
		ed.submit()
	}
}

func (ctl *Controller) renderShape(c *ui.Context, p kit.Palette, tx locales.Messages, ed lookEditor, shape string, cell float32) {
	l := ed.look
	picked := l.avatar.Image == "" && shape == l.avatar.Shape
	btn := ui.ButtonBase(c.Key(shape)).Size(cell, cell).Radius(13).Center().Shrink(0).Role(ui.RoleRadio).Checked(picked).
		Label(tx.BotsShapeName(shape)).Disabled(ed.disabled)
	switch {
	case picked:
		btn.Background(p.Text.Alpha(.09))
	case btn.Pressed():
		btn.Background(p.Pressed)
	case kit.TouchHover(c, btn):
		btn.Background(p.Hover)
	}
	btn.Children(func() {
		sprite := float32(27)
		if cell < 38 {
			sprite = 18
		}
		kit.RenderBotFace(c, kit.BotFace{BotAvatar: agentproto.BotAvatar{Shape: shape, Color: l.avatar.Color}, Still: true}, sprite)
	})
	btn.OnClick(func() {
		ctl.host.TouchHapticSelection(c)
		l.usePicture(nil)
		l.avatar.Shape = shape
	})
}

func (ctl *Controller) renderColor(c *ui.Context, p kit.Palette, tx locales.Messages, ed lookEditor, color string, dot float32) {
	l := ed.look
	picked := l.avatar.Image == "" && color == l.avatar.Color
	ink := pixelart.BotInk(color, c.Theme().Dark)
	btn := ui.ButtonBase(c.Key(color)).Size(dot, dot).Radius(7).Shrink(0).Role(ui.RoleRadio).Checked(picked).Background(ink).
		Label(tx.BotsColorName(color)).Tooltip(tx.BotsColorName(color)).Disabled(ed.disabled)
	if kit.TouchHover(c, btn) && !picked {
		btn.Background(ink.Mix(ui.Hex("#ffffff"), .18))
	}
	kit.ApplyTouchPressScale(c, btn, .9, kit.MotionDisabled(ctl.host.Motion(), c))
	if picked {
		btn.DrawOver(func(pt *ui.Painter, r ui.Rect) {
			pt.Stroke(ui.Rect{X: r.X - 4, Y: r.Y - 4, W: r.W + 8, H: r.H + 8}, p.Text, 10.5, 1.75)
		})
	}
	btn.OnClick(func() {
		ctl.host.TouchHapticSelection(c)
		l.usePicture(nil)
		l.avatar.Color = color
	})
}

// renderOwnPicture is the quiet way to a picture of the user's own.
func (ctl *Controller) renderOwnPicture(c *ui.Context, p kit.Palette, tx locales.Messages, ed lookEditor) {
	label := tx.BotsPictureUpload()
	if ed.look.avatar.Image != "" {
		label = tx.BotsPictureOther()
	}
	btn := ui.ButtonBase(c.Key(ed.key+"-upload")).Padding(3, 8).Radius(7).Center().Label(label).Disabled(ed.disabled)
	tone := p.Muted
	if btn.Pressed() || kit.TouchHover(c, btn) {
		btn.Background(p.Hover)
		tone = p.Text
	}
	btn.Children(func() { ui.Text(c, label).FontSize(12.5).TextColor(tone).SingleLine() })
	btn.OnClick(func() {
		ctl.host.PickPicture(func(data []byte) {
			pic, err := avatarPicture(data)
			if err != nil {
				ctl.host.QueueToast("error", tx.BotsPictureFailed(), tx.BotsPictureUnreadable())
				return
			}
			ed.look.usePicture(pic)
		})
	})
}
