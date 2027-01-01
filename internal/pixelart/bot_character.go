package pixelart

import (
	"hash/fnv"
	"math"
	"slices"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
)

// BotMood is what a bot's character acts out.
type BotMood uint8

const (
	// BotAtRest blinks and glances around now and then.
	BotAtRest BotMood = iota
	// BotThinking looks up, with dots above its head.
	BotThinking
	// BotWorking bobs, its eyes on the work.
	BotWorking
	// BotNeedsYou hops with an exclamation mark.
	BotNeedsYou
	// BotDone jumps once with sparks, and then rests.
	BotDone
	// BotAsleep is faded with its eyes closed: its computer is offline.
	BotAsleep

	// What follows are expressions (bot_feelings.go).

	// BotListening looks at what the user writes.
	BotListening
	// BotSpeaking moves its mouth.
	BotSpeaking
	BotHappy
	BotShy
	BotAngry
	BotRelaxed
	BotEmbarrassed
	BotNervous
	BotScared
	BotTired
	BotExhausted
	BotCrying
	BotWronged
	BotHurt
	BotFond
	BotSmitten
	BotLoving
	// BotSleeping sleeps in its bed, and wakes for a message.
	BotSleeping
)

// BotFeelings are the expressions, in order.
func BotFeelings() []BotMood {
	var out []BotMood
	for m := BotListening; m <= BotSleeping; m++ {
		out = append(out, m)
	}
	return out
}

// BotCharacter is what RenderBotCharacter draws.
type BotCharacter struct {
	Shape, Color string // names; an unknown one draws a blue robot
	// Picture replaces the drawing with the user's own picture.
	Picture ui.ImageSource
	// Size is the side of the character. A multiple of nine keeps its pixels
	// sharp.
	Size float32
	Mood BotMood
	// Since is when BotDone began.
	Since time.Time
	// Seed keeps several characters from blinking in step.
	Seed string
	// Signal colors the exclamation mark.
	Signal style.Color
	Dark   bool
	// Still, when given, tells while the mood is drawn without motion.
	Still func() bool
	// RestAt is when it stops moving, so a figure nobody looks at draws
	// nothing. Zero keeps it going.
	RestAt time.Time
	// MarksOnly leaves out the character, which something else draws.
	MarksOnly bool
}

// botEyeRows are the rows of a shape that hold its eyes, row 3 for the shapes
// not listed. Eye cells in other rows are a mouth.
var botEyeRows = map[string][]int{
	"robot": {3, 4}, "ghost": {2, 3}, "sprout": {5}, "alien": {4, 5}, "mushroom": {6},
}

const (
	botBlinkEvery  = 3900 * time.Millisecond
	botBlinkFor    = 130 * time.Millisecond
	botGlanceEvery = 1300 * time.Millisecond
	botDotEvery    = 260 * time.Millisecond
	botPonderEvery = 900 * time.Millisecond
	botBobEvery    = 190 * time.Millisecond
	botReadEvery   = 300 * time.Millisecond
	botHopEvery    = 1700 * time.Millisecond
	botJumpFor     = 900 * time.Millisecond
	botFrame       = time.Second / 30
)

// BotDoneFor is how long BotDone lasts before the character rests.
const BotDoneFor = 1300 * time.Millisecond

// botPose is one moment of a character: how far the body and the eyes are
// moved, in cells, and what shows around it. next is how long it holds, 0 for
// good.
type botPose struct {
	y, lookX, lookY float32
	shut            bool
	dots            int
	mark            bool
	spark           float32 // 0 to 1 while sparks fly, -1 otherwise
	next            time.Duration
	feel            botFeel
}

// stillBotPose shows a mood without motion.
func stillBotPose(mood BotMood) botPose {
	if mood.IsFeeling() {
		return stillFeeling(mood)
	}
	pose := botPose{spark: -1}
	switch mood {
	case BotThinking:
		pose.lookY, pose.dots = -.5, 3
	case BotNeedsYou:
		pose.mark = true
	case BotAsleep:
		pose.shut = true
	}
	return pose
}

// poseBot is the pose of a mood at a moment. at is any steady clock, age how
// long the mood has lasted.
func poseBot(mood BotMood, at, age time.Duration) botPose {
	if mood.IsFeeling() {
		return poseFeeling(mood, at)
	}
	pose := stillBotPose(mood)
	if mood == BotDone && age >= BotDoneFor {
		mood = BotAtRest
	}
	until := func(every time.Duration) time.Duration { return every - at%every }
	switch mood {
	case BotAtRest:
		blink := at % botBlinkEvery
		pose.shut = blink < botBlinkFor
		pose.next = botBlinkEvery - blink
		if pose.shut {
			pose.next = botBlinkFor - blink
		}
		n := at / botGlanceEvery
		pose.lookX = botGlance(n)
		for botGlance(n) == pose.lookX {
			n++
		}
		pose.next = min(pose.next, n*botGlanceEvery-at)
	case BotThinking:
		pose.dots = int(at/botDotEvery) % 4
		pose.lookX = -.5
		if at/botPonderEvery%2 == 1 {
			pose.lookX = .5
		}
		pose.next = min(until(botDotEvery), until(botPonderEvery))
	case BotWorking:
		if at/botBobEvery%2 == 1 {
			pose.y = -.5
		}
		pose.lookX = [...]float32{-.5, 0, .5, 0}[at/botReadEvery%4]
		pose.lookY = .25
		pose.next = min(until(botBobEvery), until(botReadEvery))
	case BotNeedsYou:
		hop := at % botHopEvery
		for _, step := range []struct {
			end time.Duration
			y   float32
		}{{110 * time.Millisecond, -.6}, {240 * time.Millisecond, -1.2}, {340 * time.Millisecond, -.6}, {botHopEvery, 0}} {
			if hop < step.end {
				pose.y, pose.next = step.y, step.end-hop
				break
			}
		}
	case BotDone:
		pose.feel = botFeel{eyes: eyesSmile, mouth: mouthSmile}
		if age < botJumpFor {
			pose.y = -float32(math.Abs(math.Sin(2*math.Pi*float64(age)/float64(botJumpFor)))) * 1.6
		}
		pose.spark = float32(age) / float32(BotDoneFor)
		pose.next = botFrame
	}
	return pose
}

// botGlance is where a resting bot looks in its nth stretch of time: ahead,
// and now and then to a side.
func botGlance(n time.Duration) float32 {
	switch n % 7 {
	case 2:
		return -.5
	case 4:
		return .5
	}
	return 0
}

// RenderBotCharacter draws a bot's character acting out its mood. The dots,
// the mark, the sparks and the jumps reach past its box, which stays in place.
func RenderBotCharacter(s BotCharacter) ui.Element {
	c := ui.Current()
	still := live.Of(func() bool {
		return s.Still != nil && s.Still() || c.Instant()
	})
	seed := fnv.New32a()
	_, _ = seed.Write([]byte(s.Seed + s.Shape + s.Color))
	offset := time.Duration(seed.Sum32()%uint32(botBlinkEvery/time.Millisecond)) * time.Millisecond
	cell := s.Size / 9
	box := ui.Box().Style(style.Width(s.Size), style.Height(s.Size), style.NoShrink(true))
	box.Children(func() {
		stage := ui.Box().Style(style.Position(style.Absolute), style.Left(-2*cell), style.Top(-3*cell), style.Width(14*cell), style.Height(13*cell)).IgnoreInput(true).AccessHidden(true)
		if s.Mood == BotAsleep && s.Picture != nil {
			stage.Style(style.Opacity(.42))
		}
		ui.Watch(still, func(_, _ bool) { stage.Repaint() })
		stage.Draw(func(pt *ui.Painter, r ui.Rect) {
			pose := stillBotPose(s.Mood)
			if now := pt.Now(); !ui.Untrack(still) && (s.RestAt.IsZero() || now.Before(s.RestAt)) {
				pose = poseBot(s.Mood, time.Duration(now.UnixNano())+offset, now.Sub(s.Since))
				if pose.next > 0 {
					pt.RepaintAfter(pose.next)
				}
			}
			s.draw(pt, r, pose)
		})
	})
	return box
}

// draw paints one pose on a stage of 14 by 13 cells, the character two cells
// from its left and three from its top.
func (s BotCharacter) draw(pt *ui.Painter, r ui.Rect, pose botPose) {
	cell := r.W / 14
	// Moves end on device pixels, so a moving character stays as sharp as a still one.
	snap := func(v float32) float32 {
		unit := float64(cell * max(pt.Scale(), 1))
		return float32(math.Round(float64(v)*unit) / unit)
	}
	pose.y, pose.lookX, pose.lookY = snap(pose.y), snap(pose.lookX), snap(pose.lookY)
	put := func(cx, cy, w, h float32, fill style.Color) {
		pt.Fill(ui.Rect{X: r.X + cx*cell, Y: r.Y + cy*cell, W: w * cell, H: h * cell}, fill, 0)
	}
	inks := inksOf(s.Color, s.Dark)
	if s.Mood == BotAsleep {
		inks = inks.faded(s.Dark)
	}
	switch {
	case s.MarksOnly:
	case s.Picture != nil:
		face := ui.Rect{X: r.X + 2*cell, Y: r.Y + (3+pose.y)*cell, W: 9 * cell, H: 9 * cell}
		pt.Clip(face, 2.5*cell, func() { pt.Image(s.Picture, face, ui.Cover) })
	default:
		drawBotShape(s.Shape, pose, inks, s.Dark, put)
	}
	if s.Mood != BotAsleep {
		drawMarks(s.Shape, pose, inks, s.Dark, put)
	}
	for i := range pose.dots {
		put(4.5+float32(i)*1.75, .6, 1, 1, inks.body)
	}
	if pose.mark {
		put(11.8, 1.2, 1.2, 2.6, s.Signal)
		put(11.8, 4.5, 1.2, 1.2, s.Signal)
	}
	if pose.spark >= 0 {
		out := min(1, pose.spark*float32(BotDoneFor)/float32(400*time.Millisecond))
		fade := 1 - max(0, (pose.spark-.54)/.46)
		for _, at := range [][2]float32{{.6, 2.4}, {11.8, 1.8}, {11.2, 5}} {
			dx := out * .6
			if at[0] < 6 {
				dx = -out * .4
			}
			put(at[0]+dx, at[1]-out*.7, .8, .8, inks.lighter.Alpha(fade))
		}
	}
}

// botCellInks are the colors of one avatar's cells. onLight is an eye or a
// mouth on a lighter part.
type botCellInks struct{ body, lighter, darker, eye, onLight style.Color }

func inksOf(color string, dark bool) botCellInks {
	body, ink := BotInk(color, dark), style.Hex("#10131a")
	k := botCellInks{body: body, lighter: body.Mix(style.Hex("#ffffff"), .48), darker: body.Mix(style.Hex("#000000"), .28), eye: ink, onLight: ink}
	if !dark {
		k.eye = style.Hex("#ffffff")
	}
	return k
}

// faded is how the inks look on a sleeping character. They stay opaque, since
// the rows overlap and would show through each other.
func (k botCellInks) faded(dark bool) botCellInks {
	under := style.Hex("#eff1f8")
	if dark {
		under = style.Hex("#181c2a")
	}
	fade := func(c style.Color) style.Color { return c.Mix(under, .58) }
	return botCellInks{body: fade(k.body), lighter: fade(k.lighter), darker: fade(k.darker), eye: fade(k.eye), onLight: fade(k.onLight)}
}

// drawBotShape paints a built-in shape in a pose. Cells of one color that
// touch in a row are one rectangle, and rows overlap a hair, so no seam shows
// at any size.
func drawBotShape(shape string, pose botPose, inks botCellInks, dark bool, put func(x, y, w, h float32, fill style.Color)) {
	if !HasBotShape(shape) {
		shape = "robot"
	}
	grid := botShapes[shape]
	eyeRows := eyeRowsOf(shape)
	// Another mouth takes the place of its own.
	ownMouth := pose.feel.mouth == mouthOwn || feltShapes[shape].keeps
	// The body runs on under the eyes, which move on their own.
	fill := func(row int, cell byte) (style.Color, bool) {
		eyes := slices.Contains(eyeRows, row)
		switch {
		case cell == '#', cell == 'o' && (eyes || !ownMouth):
			return inks.body, true
		case cell == '+', cell == 'O' && (eyes || !ownMouth):
			return inks.lighter, true
		case cell == '-':
			return inks.darker, true
		case cell == 'o':
			return inks.eye, true
		case cell == 'O':
			return inks.onLight, true
		}
		return style.Color{}, false
	}
	const seam = .03
	for row, line := range grid {
		for col := 0; col < 9; {
			color, drawn := fill(row, line[col])
			end := col + 1
			for end < 9 {
				next, also := fill(row, line[end])
				if also != drawn || next != color {
					break
				}
				end++
			}
			if drawn {
				put(2+float32(col)+pose.feel.x, 3+float32(row)+pose.y, float32(end-col), 1+seam, color)
			}
			col = end
		}
	}
	for n, row := range eyeRows {
		for col := range 9 {
			cell := grid[row][col]
			if cell != 'o' && cell != 'O' {
				continue
			}
			color := inks.eye
			if cell == 'O' {
				color = inks.onLight
			}
			if e := pose.feel.eyes; e != eyesOpen && (e != eyesWink || col > 4) {
				continue // drawn with the rest of the face
			}
			x, top := 2+float32(col)+pose.feel.x, 3+float32(row)+pose.y
			switch {
			case !pose.shut:
				put(x+pose.lookX, top+pose.lookY, 1, 1+seam, color)
			case n == len(eyeRows)-1:
				put(x, top+.65, 1, .35, color)
			}
		}
	}
	drawFeltFace(shape, grid, eyeRows, pose, inks, dark, put)
}

// eyeRowsOf are the rows of a shape that hold its eyes.
func eyeRowsOf(shape string) []int {
	if rows := botEyeRows[shape]; rows != nil {
		return rows
	}
	return []int{3}
}
