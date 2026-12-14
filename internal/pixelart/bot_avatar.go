package pixelart

import "github.com/egoist/mygo/ui"

// Bot avatar cell kinds.
const (
	BotCellEmpty uint8 = iota
	BotCellBody
	BotCellAccent
)

// BotAvatarGrid is a 9x9 pixel face, rows top to bottom.
type BotAvatarGrid [9][9]uint8

// BotAvatarPalette picks the body and accent colors for a seed from the theme accents.
type BotAvatarPalette struct {
	Body   ui.Color
	Accent ui.Color
}

type botRand struct{ state uint64 }

// next is splitmix64, so every seed maps to the same face on every platform.
func (r *botRand) next() uint64 {
	r.state += 0x9E3779B97F4A7C15
	z := r.state
	z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
	z = (z ^ (z >> 27)) * 0x94D049BB133111EB
	return z ^ (z >> 31)
}

func (r *botRand) n(k int) int { return int(r.next() % uint64(k)) }

func (r *botRand) chance(num, den int) bool { return r.n(den) < num }

// BotAvatarFor builds the face for seed. The left half is drawn from the seed
// and mirrored, and the head always has two eyes so every seed reads as a face.
func BotAvatarFor(seed uint64) BotAvatarGrid {
	var g BotAvatarGrid
	r := &botRand{state: seed}
	set := func(row, d int, v uint8) {
		if row < 0 || row > 8 || d < 0 || d > 4 {
			return
		}
		g[row][4-d] = v
		g[row][4+d] = v
	}

	top := 1 + r.n(2)
	bottom := 7
	if top == 1 && r.chance(1, 3) {
		bottom = 8
	}
	halfW := 3 + r.n(2)
	roundTop := r.chance(2, 3)
	roundChin := r.chance(1, 2)
	for row := top; row <= bottom; row++ {
		w := halfW
		if (row == top && roundTop) || (row == bottom && roundChin) {
			w--
		}
		for d := 0; d <= w; d++ {
			set(row, d, BotCellBody)
		}
	}

	switch r.n(4) {
	case 0:
		// Single antenna, with a tip when there is room above.
		set(top-1, 0, BotCellAccent)
		if top >= 2 {
			set(top-2, 0, BotCellAccent)
		}
	case 1:
		// Two ears at the head's outer top corners.
		set(top-1, halfW-1, BotCellBody)
	case 2:
		// A crest of three cells.
		for d := 0; d <= 1; d++ {
			set(top-1, d, BotCellAccent)
		}
	}

	eyeRow := top + 1 + r.n(2)
	eyeDX := 1 + r.n(2)
	if eyeDX >= halfW {
		eyeDX = halfW - 1
	}
	eye := BotCellEmpty
	if r.chance(1, 3) {
		eye = BotCellAccent
	}
	set(eyeRow, eyeDX, eye)
	if r.chance(1, 3) && eyeRow+1 < bottom-1 {
		set(eyeRow+1, eyeDX, eye)
	}

	mouthRow := bottom - 1
	if mouthRow <= eyeRow+1 {
		mouthRow = eyeRow + 2
	}
	if mouthRow < bottom || (mouthRow == bottom && !roundChin) {
		mouthW := r.n(3)
		if mouthW >= halfW-1 {
			mouthW = halfW - 2
		}
		mouth := BotCellAccent
		if eye == BotCellAccent {
			mouth = BotCellEmpty
		}
		for d := 0; d <= mouthW; d++ {
			set(mouthRow, d, mouth)
		}
	}

	// Speckles on the plain body, mirrored like the rest.
	for row := top; row <= bottom; row++ {
		for d := 1; d <= 4; d++ {
			if g[row][4-d] == BotCellBody && row != eyeRow && row != mouthRow && r.chance(1, 7) {
				set(row, d, BotCellAccent)
			}
		}
	}
	return g
}

// BotAvatarColors picks two distinct theme accents for seed.
func BotAvatarColors(seed uint64, p Palette) BotAvatarPalette {
	accents := [3]ui.Color{p.Primary, p.Secondary, p.Tertiary}
	h := seed ^ (seed >> 29) ^ (seed >> 47)
	body := int(h % 3)
	accent := (body + 1 + int((h>>8)&1)) % 3
	return BotAvatarPalette{Body: accents[body], Accent: accents[accent]}
}

// RenderBotAvatar draws the face for seed in a size x size box. Dimmed faces
// stand for bots that are disabled or on an offline host.
func RenderBotAvatar(c *ui.Context, seed uint64, size float32, p Palette, dimmed bool) ui.Element {
	grid := BotAvatarFor(seed)
	cols := BotAvatarColors(seed, p)
	bodyA, accentA := float32(0.92), float32(0.95)
	if dimmed {
		bodyA, accentA = 0.38, 0.42
	}
	body := cols.Body.Alpha(bodyA)
	accent := cols.Accent.Alpha(accentA)
	el := ui.Box(c).Size(size, size).Shrink(0)
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		cell := r.W / 9
		px := max(float32(1), cell*0.9)
		off := (cell - px) * 0.5
		for row := 0; row < 9; row++ {
			for col := 0; col < 9; col++ {
				var colr ui.Color
				switch grid[row][col] {
				case BotCellBody:
					colr = body
				case BotCellAccent:
					colr = accent
				default:
					continue
				}
				pt.Fill(ui.Rect{
					X: r.X + float32(col)*cell + off,
					Y: r.Y + float32(row)*cell + off,
					W: px,
					H: px,
				}, colr, 0)
			}
		}
	})
	return el
}
