package pixelart

import (
	"reflect"
	"time"

	"github.com/egoist/mygo/ui"
)

// The expressions of a bot's character: Alma's, with the marks a manga face
// uses for each, drawn in cells and half cells. All of them move in steps, so
// a frame is asked for only when something changes.

// feelStep is the unit the feelings move in.
const feelStep = 100 * time.Millisecond

// botEyes is how the eyes are drawn.
type botEyes uint8

const (
	eyesOpen    botEyes = iota
	eyesSmile           // closed in a smile
	eyesHalf            // heavy lids
	eyesSqueeze         // pressed shut
	eyesHearts
	eyesStare // wide, with pinned pupils
	eyesWink  // one open, one pressed shut
)

// botMouth is a mouth in place of the one a shape has.
type botMouth uint8

const (
	mouthOwn botMouth = iota
	mouthSmile
	mouthFrown
	mouthWave
	mouthCrook
	mouthOpen
	mouthWide
)

// mouthArt draws the mouths, each cell half a cell of the character.
var mouthArt = map[botMouth][]string{
	mouthSmile: {"#...#", ".###."},
	mouthFrown: {".###.", "#...#"},
	mouthWave:  {".#.#.", "#.#.#"},
	mouthCrook: {"....#", "####."},
	mouthOpen:  {".##.", ".##."},
	mouthWide:  {".###.", "#####", ".###."},
}

// markInk is the color of a mark.
type markInk uint8

const (
	inkBody markInk = iota
	inkLight
	inkRed
	inkPink
	inkGold
	inkWater
	inkPaper
)

// botMark is something around the character, or on it: its drawing in half
// cells, and where on the stage it stands.
type botMark struct {
	art   []string
	x, y  float32
	ink   markInk
	alpha float32
}

var (
	artAnger   = []string{".#.#.", "##.##", ".....", "##.##", ".#.#."}
	artDrop    = []string{".#.", ".#.", "###", "###"}
	artStar    = []string{".#.", "###", ".#."}
	artHeart   = []string{".#.#.", "#####", ".###.", "..#.."}
	artNote    = []string{"..##", "..#.", "..#.", "###.", "##.."}
	artPuff    = []string{".##..", "####.", ".####"}
	artSoul    = []string{".###.", "#.#.#", "#####", "#####", "#.#.#"}
	artPlaster = []string{"#.#", ".#.", "#.#"}
	artSnore   = []string{"####", "..#.", ".#..", "####"}
)

// botFeel holds what a feeling adds to a pose.
type botFeel struct {
	eyes  botEyes
	mouth botMouth
	// brows are -1 for angry ones, 1 for sad ones.
	brows int8
	blush bool
	gloom bool
	// tears are how far they have run down, 0 for none.
	tears float32
	// x shakes the character.
	x     float32
	marks []botMark
}

// IsFeeling reports an expression, not what a bot does.
func (m BotMood) IsFeeling() bool { return m >= BotListening }

// poseFeeling is the pose of a feeling at a moment.
func poseFeeling(mood BotMood, at time.Duration) botPose {
	n := int(at / feelStep)
	pose := feelPose(mood, n)
	// It holds until something about it changes.
	ahead := 1
	for ahead < 60 && reflect.DeepEqual(feelPose(mood, n+ahead), pose) {
		ahead++
	}
	pose.next = time.Duration(n+ahead)*feelStep - at
	return pose
}

// stillFeeling shows a feeling without motion, in a moment that has all of it.
func stillFeeling(mood BotMood) botPose { return feelPose(mood, 9) }

// blinks reports a blink at step n.
func blinks(n int) bool { return n%39 == 0 }

// rising is a mark drifting up beside the character: phase tells several
// apart, and it fades in and out on its way.
func rising(art []string, n, phase, over int, x, y float32, ink markInk) botMark {
	u := (n/3 + phase) % over
	m := botMark{art: art, x: x, y: y - float32(u)*.5, ink: ink, alpha: 1}
	if u == 0 || u == over-1 {
		m.alpha = .45
	}
	return m
}

func drop(n int, x float32) botMark {
	return botMark{art: artDrop, x: x, y: 2.5 + float32(n/4%4)*.5, ink: inkWater, alpha: 1}
}

// feelPose is a feeling at step n.
func feelPose(mood BotMood, n int) botPose {
	pose := botPose{spark: -1, shut: blinks(n)}
	f := &pose.feel
	shake := float32(0)
	if n%2 == 1 {
		shake = .25
	}
	switch mood {
	case BotListening:
		// The user writes below it.
		pose.lookY = .5
		if n%24 < 2 {
			pose.y = .25 // a nod
		}
	case BotSpeaking:
		f.mouth = [...]botMouth{mouthOpen, mouthWide, mouthOpen, mouthSmile, mouthWide, mouthOpen, mouthSmile}[n/2%7]
	case BotHappy:
		f.eyes, f.mouth, f.blush = eyesSmile, mouthSmile, true
		pose.y = -.5 * float32(n/4%2)
		for i, at := range [][2]float32{{.25, 3.5}, {12.25, 2.5}, {12.25, 7}} {
			star := botMark{art: artStar, x: at[0], y: at[1], ink: inkGold, alpha: 1}
			if (n/4+i)%3 == 0 {
				star.alpha = .45
			}
			f.marks = append(f.marks, star)
		}
	case BotShy:
		f.mouth, f.blush = mouthSmile, true
		pose.lookX, pose.lookY = .5, .5
		if n%36 >= 30 { // a peek at the user
			pose.lookX, pose.lookY = 0, 0
		}
	case BotAngry:
		f.mouth, f.brows = mouthFrown, -1
		if n%36 >= 26 { // hmph
			pose.lookX = .5
		}
		vein := botMark{art: artAnger, x: 11, y: .75, ink: inkRed, alpha: 1}
		if n/4%2 == 1 {
			vein.y -= .25
		}
		f.marks = append(f.marks, vein)
	case BotRelaxed:
		f.eyes, f.mouth, f.blush = eyesHalf, mouthSmile, true
		if n%40 >= 20 {
			pose.y = -.25
		}
		f.marks = append(f.marks, rising(artNote, n, 0, 9, 11.5, 5, inkBody))
	case BotEmbarrassed:
		f.mouth, f.blush = mouthCrook, true
		pose.lookX = -.5
		f.marks = append(f.marks, drop(n, 11.25))
	case BotNervous:
		f.mouth = mouthWave
		pose.lookX = [...]float32{-.5, .5, 0, -.5, 0, .5}[n/4%6]
		f.x = shake * .5
		f.marks = append(f.marks, drop(n, 11.25))
	case BotScared:
		f.eyes, f.mouth, f.gloom = eyesStare, mouthWide, true
		f.x = shake
		f.marks = append(f.marks, drop(n, 11.25))
	case BotTired:
		f.eyes = eyesHalf
		if yawn := n % 80; yawn >= 64 {
			f.eyes, f.mouth, pose.shut = eyesOpen, mouthWide, true
		} else {
			u := n / 4 % 6
			f.marks = append(f.marks, botMark{art: artPuff, x: 10.5 + float32(u)*.25, y: 7.5 - float32(u)*.25, ink: inkLight, alpha: 1 - float32(u)*.15})
			if n%40 >= 30 { // it nearly drops off
				pose.y = .5
			}
		}
	case BotExhausted:
		f.eyes, f.gloom, f.mouth = eyesHalf, true, mouthOpen
		pose.y, pose.lookY = .5, .25
		f.marks = append(f.marks, rising(artSoul, n, 0, 10, 11, 6, inkLight))
	case BotCrying:
		f.eyes, f.mouth, f.blush = eyesSqueeze, mouthWide, true
		f.tears = 1.5 + float32(n/2%3)*.5
		f.x = shake * .5
	case BotWronged:
		f.mouth, f.brows, f.blush = mouthFrown, 1, true
		f.tears = .5
		pose.lookY = .5
		if n%40 >= 32 { // did you notice?
			pose.lookY = 0
		}
	case BotHurt:
		f.eyes, f.mouth, f.brows = eyesWink, mouthWave, 1
		f.marks = append(f.marks, botMark{art: artPlaster, ink: inkPaper, alpha: 1}) // on its cheek
		f.x = shake * .5 * float32(n/10%2)
	case BotFond:
		f.mouth, f.blush = mouthSmile, true
		if n%30 >= 15 {
			pose.y = -.25
		}
		f.marks = append(f.marks, rising(artHeart, n, 0, 9, 11.25, 5, inkPink))
	case BotSmitten:
		f.eyes, f.mouth, f.blush = eyesHearts, mouthOpen, true
		pose.shut = false
		f.marks = append(f.marks, rising(artHeart, n, 0, 9, 11.25, 5, inkPink), rising(artHeart, n, 4, 9, .25, 5.5, inkPink))
	case BotLoving:
		f.eyes, f.mouth, f.blush = eyesSmile, mouthSmile, true
		if n%20 >= 10 {
			pose.y = -.25
		}
		f.marks = append(f.marks, rising(artHeart, n, 0, 9, 11.25, 5, inkPink), rising(artHeart, n, 3, 9, .25, 5.5, inkPink), rising(artHeart, n, 6, 9, 11.5, 8, inkPink))
	case BotSleeping:
		pose.shut = true
		if n%40 >= 20 {
			pose.y = .25 // it breathes
		}
		f.marks = append(f.marks, rising(artSnore, n/2, 0, 8, 10.75, 3.25, inkBody))
	}
	if f.eyes != eyesOpen {
		pose.shut = false
	}
	return pose
}

// feltShape is where a shape keeps its face: the middle and the top of its
// mouth in cells. light is a mouth on a lighter part, keeps one whose own
// drawing there is a nose that stays.
type feltShape struct {
	mouth        float32
	light, keeps bool
}

var feltShapes = map[string]feltShape{
	"robot": {mouth: 6, light: true}, "cat": {mouth: 6}, "ghost": {mouth: 5}, "sprout": {mouth: 7}, "rocket": {mouth: 4.25},
	"bear": {mouth: 7, light: true, keeps: true}, "fox": {mouth: 6.5, light: true}, "owl": {mouth: 5}, "alien": {mouth: 7},
	"mushroom": {mouth: 7, light: true}, "octopus": {mouth: 4.75}, "star": {mouth: 5},
}

// eyeBox is one eye of a shape, in cells.
type eyeBox struct {
	x, y, w, h float32
	light      bool
}

// eyesOf finds the left and the right eye in a drawing.
func eyesOf(grid [9]string, rows []int) [2]eyeBox {
	var out [2]eyeBox
	for _, row := range rows {
		for col := range 9 {
			cell := grid[row][col]
			if cell != 'o' && cell != 'O' {
				continue
			}
			e := &out[0]
			if col > 4 {
				e = &out[1]
			}
			x, y := float32(col), float32(row)
			if e.w == 0 {
				*e = eyeBox{x: x, y: y, w: 1, h: 1, light: cell == 'O'}
				continue
			}
			right := max(e.x+e.w, x+1)
			e.x = min(e.x, x)
			e.w, e.h = right-e.x, y+1-e.y
		}
	}
	return out
}

// mark is the color of a mark, the same on every character but for its own ink.
func (k botCellInks) mark(ink markInk, dark bool) ui.Color {
	pick := func(light, night string) ui.Color {
		if dark {
			return ui.Hex(night)
		}
		return ui.Hex(light)
	}
	switch ink {
	case inkLight:
		return k.lighter
	case inkRed:
		return pick("#e5484d", "#ff6369")
	case inkPink:
		return pick("#ff4f78", "#ff6f91")
	case inkGold:
		return pick("#e8a90c", "#ffd34d")
	case inkWater:
		return pick("#4db2f5", "#8fd4ff")
	case inkPaper:
		return pick("#f6d9b6", "#f6d9b6")
	}
	return k.body
}

// putArt draws half cells with its top left at x, y. Cells that touch in a row
// are one rectangle.
func putArt(art []string, x, y float32, fill ui.Color, put func(x, y, w, h float32, fill ui.Color)) {
	for row, line := range art {
		for col := 0; col < len(line); {
			if line[col] != '#' {
				col++
				continue
			}
			end := col + 1
			for end < len(line) && line[end] == '#' {
				end++
			}
			put(x+float32(col)*.5, y+float32(row)*.5, float32(end-col)*.5, .5, fill)
			col = end
		}
	}
}

// drawFeltFace paints eyes, mouth and what runs over the face of a feeling.
func drawFeltFace(shape string, grid [9]string, eyeRows []int, pose botPose, inks botCellInks, dark bool, put func(x, y, w, h float32, fill ui.Color)) {
	f, at := pose.feel, feltShapes[shape]
	ox, oy := 2+f.x, 3+pose.y
	eyes := eyesOf(grid, eyeRows)
	inkAt := func(light bool) ui.Color {
		if light {
			return inks.onLight
		}
		return inks.eye
	}
	if f.gloom {
		for col := range 9 {
			for row := max(0, eyeRows[0]-2); row < eyeRows[0]; row++ {
				if grid[row][col] == '#' {
					put(ox+float32(col)+.25, oy+float32(row), .5, 1, inks.darker)
				}
			}
		}
	}
	for i, e := range eyes {
		ink, mid, bottom := inkAt(e.light), ox+e.x+e.w/2, oy+e.y+e.h
		kind := f.eyes
		if kind == eyesWink {
			kind = eyesOpen
			if i == 1 {
				kind = eyesSqueeze
			}
		}
		center := oy + e.y + e.h/2
		switch kind {
		case eyesSmile:
			putArt([]string{".#.", "#.#"}, mid-.75, center-.5, ink, put)
		case eyesHalf:
			put(ox+e.x-.25, center, e.w+.5, .35, ink)
			put(ox+e.x+pose.lookX, center, e.w, max(.65, e.h/2), ink)
		case eyesSqueeze:
			art := []string{"##.", "..#", "##."}
			if i == 1 {
				art = []string{".##", "#..", ".##"}
			}
			putArt(art, mid-.75, center-.75, ink, put)
		case eyesHearts:
			heart := ui.Hex("#d3123f")
			if !dark && !e.light {
				heart = ui.Hex("#ffd0dc") // the bodies are as deep as the red
			}
			putArt([]string{"#.#", "###", ".#."}, mid-.75, center-.75, heart, put)
		case eyesStare:
			put(mid-.75, center-.75, 1.5, 1.5, ui.Hex("#ffffff"))
			put(mid-.25, center-.25, .5, .5, ui.Hex("#10131a"))
		}
		out := float32(1) // away from the nose
		if i == 0 {
			out = -1
		}
		if f.brows != 0 {
			// Two half cells, one of them lower: inside for angry, outside for sad.
			low := -out * float32(-f.brows)
			put(mid-.25+low*.5, oy+e.y-.5, .75, .5, ink)
			put(mid-.25-low*.5, oy+e.y-1, .75, .5, ink)
		}
		if f.blush {
			blush := ui.Hex("#ffb0c6")
			if dark || e.light {
				blush = ui.Hex("#ff5c86")
			}
			put(mid-.5+out*.5, bottom+.25, 1, .5, blush.Alpha(.9))
		}
		if f.tears > 0 {
			put(mid-.25+out*.25, bottom, .5, f.tears, inks.mark(inkWater, !dark))
		}
	}
	if art := mouthArt[f.mouth]; art != nil {
		putArt(art, ox+4.5-float32(len(art[0]))*.25, oy+at.mouth, inkAt(at.light), put)
	}
}

// drawMarks paints what stands around the character.
func drawMarks(shape string, pose botPose, inks botCellInks, dark bool, put func(x, y, w, h float32, fill ui.Color)) {
	for _, m := range pose.feel.marks {
		x, y := m.x, m.y
		if m.ink == inkPaper {
			e := eyesOf(botShapes[shape], eyeRowsOf(shape))[0]
			x, y = 2+pose.feel.x+e.x-.5, 3+pose.y+e.y+e.h+.25
		}
		putArt(m.art, x, y, inks.mark(m.ink, dark).Alpha(m.alpha), put)
	}
}
