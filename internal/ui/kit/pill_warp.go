package kit

import (
	"math"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type pillWarpStar struct {
	uX, uY float32
	size   float32
	layer  float32
	hue    uint8
	phase  float32
	speed  float32
}

// PillWarpState holds animated state for a Starship Warp Capsule button.
type PillWarpState struct {
	stars        [22]pillWarpStar
	lastTick     time.Time
	awake        *ui.Signal[bool] // while it moves
	hovered      bool
	pressed      bool
	highContr    bool
	mx, my       float32
	smx, smy     float32
	energy       float32
	phase        float32
	warpOffset   float32
	pressFlash   float32
	holdElapsed  float32
	holdCharge   float32
	releaseBurst float32
}

type pillWarpDrawCfg struct {
	p         Palette
	faceBase  style.Color
	primary   style.Color
	secondary style.Color
	tertiary  style.Color
	warning   style.Color
	radius    float32
	dark      bool
}

func newPillWarpState() *PillWarpState {
	st := &PillWarpState{}
	seed := uint32('D') * 9973
	nextRng := func() float32 {
		seed += 0x6D2B79F5
		t := seed
		t = (t ^ (t >> 15)) * (t | 1)
		t ^= t + (t^(t>>7))*(t|61)
		return float32((t^(t>>14))>>0) / 4294967296.0
	}
	for i := range st.stars {
		uX := nextRng()
		uY := nextRng()
		size := float32(2)
		if nextRng() < 0.30 {
			size = 3
		}
		layer := float32(1.0)
		if nextRng() < 0.40 {
			layer = 0.45
		}
		hue := uint8(nextRng() * 4)
		if hue > 3 {
			hue = 3
		}
		st.stars[i] = pillWarpStar{
			uX:    uX,
			uY:    uY,
			size:  size,
			layer: layer,
			hue:   hue,
			phase: nextRng() * math.Pi * 2,
			speed: 0.7 + nextRng()*1.4,
		}
	}
	return st
}

func pillMod32(v, m float32) float32 {
	if m <= 0 {
		return 0
	}
	r := float32(math.Mod(float64(v), float64(m)))
	if r < 0 {
		r += m
	}
	return r
}

func pillWarpHueColor(hue uint8, primary, secondary, tertiary, warning style.Color) style.Color {
	switch hue {
	case 0:
		return primary
	case 1:
		return secondary
	case 2:
		return tertiary
	default:
		return warning
	}
}

// RenderPillPixelKongIcon draws Kong's ringed planet in seven by seven pixels,
// which moves with the stars of the pill it is in.
func RenderPillPixelKongIcon(boxSize, iconSize float32, p Palette, st *PillWarpState) ui.Element {
	dark, still := IsDark(), MotionContextDisabled()
	primary, secondary, tertiary := PixelAccents(dark, p)
	warning := p.Warning
	if warning.A == 0 {
		warning = Colors(dark).Warning
	}
	icon := ui.Box().Style(style.Width(boxSize), style.Height(boxSize), style.NoShrink(true)).IgnoreInput(true).AccessHidden(true)
	repaintOn(icon, st.awake.Get)
	return icon.Draw(func(pt *ui.Painter, box ui.Rect) {
		if ui.Untrack(st.awake.Get) {
			pt.RepaintNext()
		}
		var rows = [7]string{
			"..CC..T",
			".A...ST",
			"C......",
			"V.....V",
			"V....VC",
			".V..CC.",
			"..VCC..",
		}
		cell := iconSize / 7
		px := float32(math.Round(float64(cell)))
		if px < 1.5 {
			px = cell
		}
		ox := box.X + float32(math.Round(float64((box.W-cell*7)/2)))
		oy := box.Y + float32(math.Round(float64((box.H-cell*7)/2)))
		pulse := !still && st.energy > 0.15 && math.Sin(float64(st.phase*6)) > 0.2
		od := float32(0)
		spinAngle := float64(0)
		if !still {
			od = max(st.holdCharge, st.releaseBurst*0.70)
			if od > 0.04 {
				spinAngle = float64(st.phase * (4.2 + 5.0*od))
			}
		}
		twinkleCol := tertiary
		if pulse {
			twinkleCol = tertiary.Mix(style.Hex("#ffffff"), 0.72)
		}
		for r := 0; r < 7; r++ {
			for col := 0; col < 7; col++ {
				ch := rows[r][col]
				if ch == '.' {
					continue
				}
				var fill style.Color
				switch ch {
				case 'A':
					fill = warning
				case 'V':
					fill = secondary
				case 'S':
					fill = tertiary
				case 'T':
					fill = twinkleCol
				default:
					fill = primary
				}
				if od > 0.04 && (ch == '#' || ch == 'V' || ch == 'S') {
					theta := math.Atan2(float64(r-3), float64(col-3))
					wave := float32(0.5 + 0.5*math.Cos(theta-spinAngle))
					hotCol := tertiary.Mix(style.Hex("#ffffff"), 0.55*od)
					fill = fill.Mix(hotCol, od*wave*0.85)
				}
				x := ox + float32(math.Round(float64(float32(col)*cell)))
				y := oy + float32(math.Round(float64(float32(r)*cell)))
				pt.Fill(ui.Rect{X: x, Y: y, W: px, H: px}, fill, 0)
			}
		}
	})
}

// AttachPillStarshipWarp draws the warp capsule behind and over btn, a pill of a
// corner radius: its stars wake as the mouse comes over it, and stream while it
// is held. What it returns moves the mark that RenderPillPixelKongIcon draws in
// btn.
func AttachPillStarshipWarp(btn ui.Element, p Palette, radius float32) *PillWarpState {
	dark, still, mode := IsDark(), MotionContextDisabled(), MotionContextMode()
	primary, secondary, tertiary := PixelAccents(dark, p)
	warning := p.Warning
	if warning.A == 0 {
		warning = Colors(dark).Warning
	}
	cfg := pillWarpDrawCfg{
		p: p, faceBase: pillFace(p, pillGlass(), false),
		primary: primary, secondary: secondary, tertiary: tertiary, warning: warning,
		radius: radius, dark: dark,
	}
	st := newPillWarpState()
	st.highContr = HighContrast()
	st.awake = ui.NewSignal(false)
	st.follow(btn, still)

	btn.Draw(func(pt *ui.Painter, box ui.Rect) {
		if box.W < 24 || box.H < 16 {
			return
		}
		if !still && !ui.Untrack(WorkspaceResizeMoving) {
			st.step(pt, box, mode)
		}
		inner := ui.Rect{X: box.X + 0.5, Y: box.Y + 0.5, W: max(0, box.W-1), H: max(0, box.H-1)}
		innerRad := max(0, radius-0.5)
		pxShift, pyShift := st.smx*5.5, st.smy*2.5
		pt.Clip(inner, innerRad, func() {
			drawPillWarpNebulaAndLattice(pt, box, inner, innerRad, st, cfg, pxShift)
			drawPillWarpStarStreaks(pt, box, inner, st, cfg, pxShift, pyShift)
		})
	})
	btn.DrawOver(func(pt *ui.Painter, box ui.Rect) {
		drawPillWarpSpecularOver(pt, box, st, cfg)
	})
	return st
}

// follow has the stars follow the pointer over btn.
func (st *PillWarpState) follow(btn ui.Element, still bool) {
	if still {
		return
	}
	wakes := func() {
		st.awake.Set(true)
		btn.Repaint()
	}
	if !UsesTouchControls() {
		btn.OnHover(func(in bool) {
			st.hovered = in
			wakes()
		})
		btn.OnPointerMove(func(x, y float32) {
			if !ui.Untrack(WorkspaceResizeMoving) {
				st.mx, st.my = x, y
			}
		})
	}
	btn.OnPress(func(down bool) {
		switch {
		case down:
			st.pressFlash = 1.0
			st.warpOffset += 46
			st.holdElapsed = 0
		case st.holdCharge > 0.15:
			st.releaseBurst = st.holdCharge
			st.pressFlash = max(st.pressFlash, min(float32(1.0), 0.55+0.45*st.holdCharge))
			st.warpOffset += 84 * st.holdCharge
		}
		st.pressed = down
		wakes()
	})
}

// step moves the stars on to now, and asks for the next frame while they move.
func (st *PillWarpState) step(pt *ui.Painter, box ui.Rect, mode MotionMode) {
	now := pt.Now()
	var dt float64
	if st.lastTick.IsZero() {
		if st.hovered || st.pressed || st.pressFlash > 0.01 {
			dt = 1.0 / 60.0
			st.lastTick = now
		}
	} else {
		dt = now.Sub(st.lastTick).Seconds()
		st.lastTick = now
		if dt <= 0 {
			dt = 1.0 / 60.0
		} else if dt > 0.05 {
			dt = 0.05
		}
	}
	if dt > 0 {
		targetEnergy := float32(0)
		eRate := float32(4.2)
		if st.hovered || st.pressed {
			targetEnergy = 1.0
			eRate = 9.0
		}
		stepE := min(float32(1), float32(dt)*eRate)
		st.energy += (targetEnergy - st.energy) * stepE
		if math.Abs(float64(targetEnergy-st.energy)) < 0.005 {
			st.energy = targetEnergy
		}

		targetMx, targetMy := float32(0), float32(0)
		if st.hovered && box.W > 0 && box.H > 0 {
			targetMx = clamp01f(st.mx/box.W)*2 - 1
			targetMy = clamp01f(st.my/box.H)*2 - 1
		}
		stepM := min(float32(1), float32(dt)*10.0)
		st.smx += (targetMx - st.smx) * stepM
		st.smy += (targetMy - st.smy) * stepM
		if !st.hovered {
			if math.Abs(float64(st.smx)) < 0.004 {
				st.smx = 0
			}
			if math.Abs(float64(st.smy)) < 0.004 {
				st.smy = 0
			}
		}

		st.pressFlash = max(float32(0), st.pressFlash-float32(dt)*2.4)
		if st.pressed {
			st.holdElapsed += float32(dt)
			st.holdCharge = clamp01f((st.holdElapsed - 0.06) / 0.76)
		} else {
			st.holdElapsed = 0
			st.holdCharge = max(float32(0), st.holdCharge-float32(dt)*8.5)
		}
		st.releaseBurst = max(float32(0), st.releaseBurst-float32(dt)*2.8)
		boost := max(st.holdCharge, st.releaseBurst*0.75)
		if st.energy > 0.005 || boost > 0.005 {
			mScale := float32(1.0)
			switch mode {
			case MotionNatural:
				mScale = 0.85
			case MotionSnappy:
				mScale = 1.08
			case MotionOverdrive:
				mScale = 1.28
			}
			accel := boost * (0.35 + 0.65*boost)
			st.phase += float32(dt) * (0.75 + 0.55*st.energy + 2.8*boost) * mScale
			st.warpOffset += float32(dt) * (14 + 82*st.energy + 420*accel) * mScale
		}
	}

	awake := st.hovered || st.pressed || st.energy > 0.005 ||
		st.holdCharge > 0.005 || st.releaseBurst > 0.005 ||
		math.Abs(float64(st.smx)) > 0.004 || math.Abs(float64(st.smy)) > 0.004 ||
		st.pressFlash > 0.01
	if awake {
		pt.RepaintNext()
		return
	}
	st.lastTick = time.Time{}
	st.awake.Set(false)
}

func drawPillWarpNebulaAndLattice(pt *ui.Painter, box, inner ui.Rect, innerRad float32, st *PillWarpState, cfg pillWarpDrawCfg, pxShift float32) {
	p, secondary, tertiary := cfg.p, cfg.secondary, cfg.tertiary
	dark := cfg.dark
	od := max(st.holdCharge, st.releaseBurst*0.72)
	if !st.highContr {
		gridShift := float32(0)
		latAlpha := float32(0.032)
		if dark {
			latAlpha = 0.038
		}
		if od > 0.02 {
			gridShift = pillMod32(st.warpOffset*0.35, 16)
			latAlpha += od * 0.042
		}
		latticeCol := p.Text.Alpha(latAlpha)
		if dark {
			latticeCol = style.RGBA(255, 255, 255, min(float32(0.11), latAlpha))
		}
		startGx := float32(16) - gridShift
		for gx := startGx; gx < box.W; gx += 16 {
			if gx < 1 {
				continue
			}
			pt.Fill(ui.Rect{X: box.X + gx, Y: box.Y, W: 1, H: box.H}, latticeCol, 0)
		}
		midY := float32(math.Round(float64(box.H * 0.5)))
		pt.Fill(ui.Rect{X: box.X, Y: box.Y + midY, W: box.W, H: 1}, latticeCol, 0)
	}

	nebulaCx := 0.66 + (pxShift*0.6)/max(1, box.W)
	glowAlpha := float32(0.062)
	if dark {
		glowAlpha = 0.145
	}
	if st.highContr {
		glowAlpha *= 0.45
	}
	glowAlpha *= 0.45 + 0.55*st.energy + 0.90*od
	nebRadius := min(72, max(44, box.W*0.26)) * (1 + 0.32*od)
	nebInner := secondary.Mix(tertiary, 0.35*od)
	nebMid := tertiary.Mix(style.Hex("#ffffff"), 0.28*od)
	pt.FillRadialGradient(inner, ui.RadialGradient{
		Center: ui.Point{X: nebulaCx, Y: 0.5},
		Radius: nebRadius,
		Stops: []ui.GradientStop{
			{Color: nebInner.Alpha(glowAlpha), At: 0},
			{Color: nebMid.Alpha(glowAlpha * 0.48), At: 0.55},
			{Color: nebInner.Alpha(0), At: 1},
		},
	}, innerRad)

	if od > 0.08 && !st.highContr {
		if od > 0.12 {
			coreAlpha := float32(0.12)
			if dark {
				coreAlpha = 0.26
			}
			coreAlpha *= od
			pt.FillRadialGradient(inner, ui.RadialGradient{
				Center: ui.Point{X: nebulaCx, Y: 0.5},
				Radius: min(36, box.H*0.95) * (0.65 + 0.55*od),
				Stops: []ui.GradientStop{
					{Color: style.Hex("#ffffff").Alpha(coreAlpha * 0.85), At: 0},
					{Color: tertiary.Alpha(coreAlpha), At: 0.45},
					{Color: tertiary.Alpha(0), At: 1},
				},
			}, innerRad)
		}

		cxNeb := box.X + box.W*nebulaCx
		cyNeb := box.Y + box.H*0.5
		for w := 0; w < 2; w++ {
			wp := pillMod32(st.phase*0.85+float32(w)*0.5, 1.0)
			ringA := (1 - wp) * od * 0.44
			if dark {
				ringA = (1 - wp) * od * 0.62
			}
			if ringA <= 0.02 {
				continue
			}
			rx := max(float32(6), wp*box.W*0.48)
			ry := max(float32(4), wp*box.H*0.62)
			ringCol := tertiary.Mix(style.Hex("#ffffff"), (1-wp)*0.65).Alpha(ringA)
			for k := 0; k < 16; k++ {
				ang := float64(k) * 2 * math.Pi / 16
				sx := float32(math.Round(float64(cxNeb+float32(math.Cos(ang))*rx))) - 1
				sy := float32(math.Round(float64(cyNeb+float32(math.Sin(ang))*ry))) - 1
				pt.Fill(ui.Rect{X: sx, Y: sy, W: 2, H: 2}, ringCol, 0)
			}
		}
		if od > 0.35 {
			sparkA := float32(0.35+0.55*od) * float32(0.75+0.25*math.Sin(float64(st.phase*18)))
			if !dark {
				sparkA *= 0.85
			}
			pt.Fill(ui.Rect{
				X: float32(math.Round(float64(cxNeb))) - 1,
				Y: float32(math.Round(float64(cyNeb))) - 1,
				W: 2,
				H: 2,
			}, tertiary.Mix(style.Hex("#ffffff"), 0.80).Alpha(sparkA), 0)
		}
	}
}

func drawPillWarpStarStreaks(pt *ui.Painter, box, inner ui.Rect, st *PillWarpState, cfg pillWarpDrawCfg, pxShift, pyShift float32) {
	faceBase, primary, secondary, tertiary, warning := cfg.faceBase, cfg.primary, cfg.secondary, cfg.tertiary, cfg.warning
	dark := cfg.dark
	od := max(st.holdCharge, st.releaseBurst*0.72)
	xMin := float32(14)
	spanW := max(float32(28), box.W-28)
	labelMaxX := box.W - 10
	ySpan := max(float32(6), box.H-10.5)
	for i := range st.stars {
		s := st.stars[i]
		lx := xMin + pillMod32(s.uX*spanW+st.warpOffset*(0.40+s.layer*0.85), spanW) + pxShift*s.layer
		lyBase := 4.5 + s.uY*ySpan
		ly := lyBase + (box.H*0.5-lyBase)*(0.20*od) + pyShift*s.layer
		twinkle := float32(0.66 + 0.34*math.Sin(float64(st.phase*s.speed*2.1+s.phase)))
		baseAlpha := float32(0.56 + 0.16*st.energy + 0.22*od)
		if dark {
			baseAlpha = 0.70 + 0.16*st.energy + 0.22*od
		}
		alpha := min(float32(0.98), baseAlpha) * twinkle * (0.45 + 0.55*s.layer)
		if st.highContr {
			alpha *= 0.40
		}
		if lx > 26 && lx < labelMaxX {
			if ly > 6.5 && ly < box.H-7.5 {
				alpha *= max(float32(0.14), 0.18-0.04*od)
			} else {
				alpha *= 0.48
			}
		}
		col := pillWarpHueColor(s.hue, primary, secondary, tertiary, warning)
		segs := 1
		if st.energy > 0.52 {
			segs = 3
		} else if st.energy > 0.12 {
			segs = 2
		}
		if st.pressFlash > 0.25 && segs == 3 {
			segs = 4
		}
		if od > 0.05 {
			segs = max(segs, min(8, 3+int(od*5.2)))
		}
		ry := box.Y + float32(math.Round(float64(ly)))
		baseX := box.X + float32(math.Round(float64(lx)))
		hotHead := tertiary.Mix(style.Hex("#ffffff"), 0.72*od)
		for k := 0; k < segs; k++ {
			segCol := col
			if k == 0 && od > 0.12 {
				segCol = col.Mix(hotHead, 0.55*od)
			} else if k == 1 && od > 0.45 {
				segCol = col.Mix(tertiary, 0.35*od)
			}
			falloff := float32(0.28)
			if segs > 3 {
				falloff = 0.82 / float32(segs)
			}
			ka := alpha * max(float32(0.10), 1-float32(k)*falloff)
			pt.Fill(ui.Rect{
				X: baseX - float32(k)*(s.size+1),
				Y: ry,
				W: s.size,
				H: s.size,
			}, segCol.Alpha(ka), 0)
		}
	}

	if !st.highContr && od > 0.08 && box.W > 96 {
		scrimCol := faceBase
		scrimCol.A = 255
		scrimAlpha := float32(0.44 + 0.18*od)
		if dark {
			scrimAlpha = 0.30 + 0.16*od
		}
		scrimRect := ui.Rect{
			X: box.X + 24,
			Y: inner.Y,
			W: min(108, inner.W-30),
			H: inner.H,
		}
		if scrimRect.W > 12 {
			pt.FillGradient(scrimRect, ui.LinearGradient{
				Angle: 90,
				Stops: []ui.GradientStop{
					{Color: scrimCol.Alpha(scrimAlpha), At: 0},
					{Color: scrimCol.Alpha(scrimAlpha * 0.72), At: 0.70},
					{Color: scrimCol.Alpha(0), At: 1},
				},
			}, 0)
		}
	}
}

func drawPillWarpSpecularOver(pt *ui.Painter, box ui.Rect, st *PillWarpState, cfg pillWarpDrawCfg) {
	primary, secondary, tertiary, radius, dark := cfg.primary, cfg.secondary, cfg.tertiary, cfg.radius, cfg.dark
	if box.W < 24 || box.H < 16 {
		return
	}
	inner := ui.Rect{
		X: box.X + 0.5,
		Y: box.Y + 0.5,
		W: max(0, box.W-1),
		H: max(0, box.H-1),
	}
	innerRad := max(0, radius-0.5)
	pt.Clip(inner, innerRad, func() {
		od := max(st.holdCharge, st.releaseBurst*0.75)

		sheenAlpha := float32(0.10 + 0.12*st.energy + 0.16*st.pressFlash + 0.08*od)
		if dark {
			sheenAlpha = 0.032 + 0.052*st.energy + 0.14*st.pressFlash + 0.12*od
		}
		if st.highContr {
			sheenAlpha *= 0.45
		}
		sheenCx := box.X + box.W*0.50 + st.smx*(box.W*0.22) + st.pressFlash*(box.W*0.36)
		bandHalfW := max(float32(46), box.W*0.26)
		sheenRect := ui.Rect{
			X: sheenCx - bandHalfW,
			Y: inner.Y,
			W: bandHalfW * 2,
			H: inner.H,
		}
		pt.FillGradient(sheenRect, ui.LinearGradient{
			Angle: 112,
			Stops: []ui.GradientStop{
				{Color: style.RGBA(255, 255, 255, 0), At: 0},
				{Color: style.RGBA(255, 255, 255, sheenAlpha), At: 0.5},
				{Color: style.RGBA(255, 255, 255, 0), At: 1},
			},
		}, 0)

		if od > 0.05 && !st.highContr {
			sweepPos := pillMod32(st.phase*1.35, 1.0)
			sweepW := float32(54)
			sweepRect := ui.Rect{
				X: box.X - sweepW*0.6 + sweepPos*(box.W+sweepW*1.2) - sweepW*0.5,
				Y: inner.Y,
				W: sweepW,
				H: inner.H,
			}
			wingA := float32(0.13 * od)
			coreA := float32(0.11 * od)
			if dark {
				wingA = 0.22 * od
				coreA = 0.30 * od
			}
			pt.FillGradient(sweepRect, ui.LinearGradient{
				Angle: 115,
				Stops: []ui.GradientStop{
					{Color: secondary.Alpha(0), At: 0},
					{Color: secondary.Alpha(wingA), At: 0.28},
					{Color: style.Hex("#ffffff").Alpha(coreA), At: 0.50},
					{Color: tertiary.Alpha(wingA), At: 0.72},
					{Color: primary.Alpha(0), At: 1},
				},
			}, 0)
		}

		crestInset := min(box.W*0.18, max(float32(8), radius*0.55))
		topA := float32(0.88 + 0.10*st.energy)
		botA := float32(0.45 + 0.12*st.energy)
		if dark {
			topA = 0.16 + 0.08*st.energy + 0.10*st.pressFlash
			botA = 0.07 + 0.04*st.energy
		}
		crestW := max(0, box.W-2*crestInset)
		pt.Fill(ui.Rect{
			X: box.X + crestInset,
			Y: box.Y + 0.5,
			W: crestW,
			H: 1,
		}, style.RGBA(255, 255, 255, min(float32(1.0), topA)), 0)
		botInset := crestInset + 4
		if box.W > 2*botInset+4 {
			botW := box.W - 2*botInset
			pt.Fill(ui.Rect{
				X: box.X + botInset,
				Y: box.Y + box.H - 1.25,
				W: botW,
				H: 0.75,
			}, style.RGBA(255, 255, 255, min(float32(1.0), botA)), 0)
			if od > 0.03 && !st.highContr {
				botChargeW := botW * od
				if botChargeW > 2 {
					pt.FillGradient(ui.Rect{
						X: box.X + botInset,
						Y: box.Y + box.H - 1.25,
						W: botChargeW,
						H: 0.75,
					}, ui.LinearGradient{
						Angle: 0,
						Stops: []ui.GradientStop{
							{Color: primary.Alpha(0), At: 0},
							{Color: secondary.Alpha(0.58 * od), At: 0.55},
							{Color: tertiary.Alpha(0.85 * od), At: 0.85},
							{Color: style.Hex("#ffffff").Alpha(0.92 * od), At: 1},
						},
					}, 0)
				}
			}
		}
		if od > 0.03 && !st.highContr && crestW > 2 {
			topChargeW := crestW * od
			if topChargeW > 2 {
				pt.FillGradient(ui.Rect{
					X: box.X + crestInset,
					Y: box.Y + 0.5,
					W: topChargeW,
					H: 1,
				}, ui.LinearGradient{
					Angle: 0,
					Stops: []ui.GradientStop{
						{Color: primary.Alpha(0), At: 0},
						{Color: secondary.Alpha(0.75 * od), At: 0.45},
						{Color: tertiary.Alpha(0.95 * od), At: 0.85},
						{Color: style.Hex("#ffffff").Alpha(0.98 * od), At: 1},
					},
				}, 0)
			}
		}
	})
}
