package bots

import (
	"crypto/sha256"
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pixelart"
	"kong/internal/squarepic"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// avatarSide is the size an uploaded picture is scaled to, in pixels.
const avatarSide = 256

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
	ctl  *Controller
	p    kit.Palette
	tx   locales.Messages
	key  string
	look *look
	// width is the room for the shapes, six in a row.
	width    func() float32
	disabled func() bool
	// withLabel shows the field for the line under the name.
	withLabel bool
	// err is what was wrong the last time. A new name clears it.
	err    *string
	submit func()
}

const lookColumns = 6

// lookRoom is the room for the shapes and the colors.
type lookRoom struct {
	cell, shapes         float32
	dot, between, colors float32
}

func (ed lookEditor) room() lookRoom {
	const gap = float32(5)
	var r lookRoom
	width := ed.width()
	r.cell = min(46, (width-gap*(lookColumns-1))/lookColumns)
	r.shapes = r.cell*lookColumns + gap*(lookColumns-1) + .5
	r.dot = 21
	if kit.IsPhoneWorkspace() || kit.UsesTouchControls() {
		r.dot = 26
	}
	// Two lines where one would have them lie on one another.
	n := float32(len(agentproto.BotAvatarColors))
	if (width-n*r.dot)/(n-1) < 3 {
		n = float32((len(agentproto.BotAvatarColors) + 1) / 2)
	}
	r.between = min(8, (width-n*r.dot)/(n-1))
	r.colors = n*r.dot + (n-1)*r.between + .5
	return r
}

// face is the character as the user picks it.
func (ed lookEditor) face() kit.BotFace {
	return kit.BotFace{BotAvatar: ed.look.avatar, Picture: ed.look.picture, ID: ed.key}
}

func (ed lookEditor) render() {
	l := ed.look
	ui.Column().Key(ed.key).Style(s.Width(s.Fill), s.Gap(14), s.Align(s.Center)).Children(func() {
		live.From(ed.face, func(f kit.BotFace) { kit.RenderBotPicture(f, 92) })
		ui.Column().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
			ed.field(lookField{key: "name", label: ed.tx.BotsFieldName(), value: &l.name, limit: agentproto.MaxBotNameRunes, weight: kit.WeightStrong})
			if ed.withLabel {
				ed.field(lookField{key: "label", label: ed.tx.BotsFieldJob(), value: &l.label, limit: agentproto.MaxBotLabelRunes, weight: kit.WeightRegular})
			}
		})
		live.From(ed.room, func(room lookRoom) {
			ui.Row().Key("shapes").Style(s.Width(room.shapes), s.Gap(5), s.Wrap(true)).Role(ui.RoleRadioGroup).Label(ed.tx.BotsShape()).Children(func() {
				for _, shape := range agentproto.BotAvatarShapes {
					ed.shape(shape, room.cell)
				}
			})
			ui.Row().Key("colors").Style(s.Width(room.colors), s.Gap(room.between), s.Wrap(true)).Role(ui.RoleRadioGroup).Label(ed.tx.BotsColor()).Children(func() {
				for _, color := range agentproto.BotAvatarColors {
					ed.color(color, room.dot)
				}
			})
		})
		ed.ownPicture()
	})
}

// lookField is one line of text of a look.
type lookField struct {
	key, label    string
	value         *string
	limit, weight int
}

func (ed lookEditor) field(f lookField) {
	p := ed.p
	h, font := float32(36), kit.FontReading
	if kit.IsPhoneWorkspace() {
		h, font = 44, kit.FontHeading
	}
	ui.TextInputBase(live.Field(func() *string { return f.value })).Placeholder(f.label).MaxLength(f.limit).
		OnChange(func() { *ed.err = "" }).OnSubmit(ed.submit).
		Key(ed.key+"-"+f.key).Label(f.label).Disabled(live.Of(ed.disabled)).
		Style(s.Width(func() float32 { return min(220, ed.width()) }), s.Height(h), s.Padding(0, 12), s.Radius(10), s.FontSize(font), s.FontWeight(s.Weight(f.weight)),
			s.TextAlign(s.Center), s.TextColor(p.Text), s.PlaceholderColor(p.Tertiary), s.Background(p.SurfaceSubtle), s.BorderWidth(1), s.BorderColor(p.Border),
			s.Focused(s.BorderColor(p.Accent.Alpha(.6))))
}

func (ed lookEditor) shape(shape string, cell float32) {
	l, p := ed.look, ed.p
	picked := live.Of(func() bool { return l.avatar.Image == "" && shape == l.avatar.Shape })
	btn := ui.ButtonBase().Key(shape).Style(s.Width(cell), s.Height(cell), s.Radius(13), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
		Role(ui.RoleRadio).Checked(picked).Label(ed.tx.BotsShapeName(shape)).Disabled(live.Of(ed.disabled))
	fills(btn, p.Hover, p.Pressed).Style(kit.Holds(picked, s.Background(p.Text.Alpha(.09))))
	btn.Children(func() {
		sprite := float32(27)
		if cell < 38 {
			sprite = 18
		}
		live.From(func() string { return l.avatar.Color }, func(color string) {
			kit.RenderBotFace(kit.BotFace{BotAvatar: agentproto.BotAvatar{Shape: shape, Color: color}, Still: true}, sprite)
		})
	})
	btn.OnClick(func() {
		kit.PlayTouchHapticSelection()
		l.usePicture(nil)
		l.avatar.Shape = shape
	})
}

func (ed lookEditor) color(color string, dot float32) {
	l := ed.look
	picked := live.Of(func() bool { return l.avatar.Image == "" && color == l.avatar.Color })
	ink := pixelart.BotInk(color, kit.IsDark())
	btn := ui.ButtonBase().Key(color).Style(s.Width(dot), s.Height(dot), s.Radius(7), s.NoShrink(true), s.Background(ink),
		kit.Hovered(s.Background(ink.Mix(s.Hex("#ffffff"), .18))), kit.Holds(picked, s.Background(ink))).
		Role(ui.RoleRadio).Checked(picked).Label(ed.tx.BotsColorName(color)).Tooltip(ed.tx.BotsColorName(color)).Disabled(live.Of(ed.disabled))
	kit.ApplyTouchPressScale(btn, .9, false)
	btn.Children(func() {
		ui.Show(picked, func() {
			ui.Box().Style(s.Position(s.Absolute), s.Insets(-4), s.Radius(10.5), s.BorderWidth(1.75), s.BorderColor(ed.p.Text)).PassThrough(true)
		})
	})
	btn.OnClick(func() {
		kit.PlayTouchHapticSelection()
		l.usePicture(nil)
		l.avatar.Color = color
	})
}

// ownPicture is the quiet way to a picture of the user's own.
func (ed lookEditor) ownPicture() {
	label := live.Of(func() string {
		if ed.look.avatar.Image != "" {
			return ed.tx.BotsPictureOther()
		}
		return ed.tx.BotsPictureUpload()
	})
	btn := ui.ButtonBase().Key(ed.key+"-upload").Style(s.Padding(3, 8), s.Radius(7), s.Align(s.Center), s.Justify(s.Center)).Label(label).Disabled(live.Of(ed.disabled))
	lights(fills(btn, ed.p.Hover, ed.p.Hover), ed.p.Muted, ed.p.Text)
	btn.Children(func() { ui.Text(label).Style(s.FontSize(kit.FontBody), s.SingleLine(true)) })
	btn.OnClick(func() {
		host := ed.ctl.host
		host.PickPicture(func(data []byte) {
			pic, err := squarepic.Make(data, avatarSide)
			if err != nil {
				host.QueueToast("error", ed.tx.BotsPictureFailed(), ed.tx.BotsPictureUnreadable())
				return
			}
			ed.look.usePicture(pic)
		})
	})
}
