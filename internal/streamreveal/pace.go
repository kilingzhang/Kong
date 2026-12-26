package streamreveal

import (
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	defaultBaseCPS    = 72.0
	streamLagSec      = 0.38
	catchUpLagSec     = 0.10
	rateAccelHz       = 6.0
	catchUpAccelHz    = 14.0
	maxStepSec        = 0.05
	initialStepSec    = 0.016
	settledTailCapSec = 0.28
	softEdgeRunes     = 16.0
	softEdgeColorSpan = 2.2
	softEdgeTintMix   = 0.90
	decodeTailRunes   = 8.0
	decodeTickDur     = 55 * time.Millisecond
	decodeStrength    = 0.78
	pixelTailWidth    = 9.0
	pixelFullSize     = float32(3.5)
	pixelHalfSize     = float32(2.0)
	pixelToneAlpha    = float32(0.65)
	pixelBitsPerChar  = 2
	pixelParticleDur  = 320 * time.Millisecond
	blurInDur         = 460 * time.Millisecond
	blurInMaxRadius   = float32(2.4)
	riseDur           = 500 * time.Millisecond
	riseDist          = float32(5.5)
	riseBlurRadius    = float32(1.5)
	settledFadeFactor = 0.65
	// pixelTailSpan is how many runes the pixel trail covers behind the front.
	pixelTailSpan = 1.0 + pixelTailWidth + 5.0
)

type revealToken struct {
	ByteStart int
	ByteEnd   int
	RuneStart float64
	RuneEnd   float64
	Text      string
	Space     bool
	// Inner is where the text of a link or of code starts in it, and
	// InnerSize how many bytes that is, for one, which comes in whole.
	Inner, InnerSize int
}

type revealGroup struct {
	ByteStart int
	ByteEnd   int
	RuneStart float64
	RuneEnd   float64
	Text      string
	Space     bool

	Inner, InnerSize int
}

// appears is where the front is as the group comes on screen: past it, or at
// the first letter of a link or code, whose other letters it comes to after.
func (g revealGroup) appears() float64 {
	if g.InnerSize > 0 {
		return min(g.RuneStart+1, g.RuneEnd)
	}
	return g.RuneEnd
}

// glyphStart is where the front reaches the glyph at byteOff of the group.
func (g revealGroup) glyphStart(byteOff int) float64 {
	from, size := g.ByteStart, g.ByteEnd-g.ByteStart
	if g.InnerSize > 0 {
		from, size = from+g.Inner, g.InnerSize
	}
	if g.Space || size <= 0 || g.RuneEnd-g.RuneStart <= 1.1 {
		return g.RuneStart
	}
	return g.RuneStart + clamp01(float64(byteOff-from)/float64(size))*(g.RuneEnd-g.RuneStart)
}

// Tracker paces streaming Markdown input across reveal groups and tracks each
// group's reveal timestamp for the active visual effect.
type Tracker struct {
	unit   string
	effect string

	src      string
	groups   []revealGroup
	revealAt []time.Time
	// reached is how far past the front each group has been, so that what
	// has faded in stays when text coming after a pause pulls the front
	// back; the first passed groups are done for good.
	reached          []float64
	passed           int
	totalRunes       float64
	cjkFrac          float64
	startedStreaming bool
	streaming        bool
	rec              float64
	shown            float64
	front            float64
	rate             float64
	visibleGroups    int
	// laid is how many groups are laid out, those the front has not come to
	// unseen (layAhead), and painted that a frame painted them since the
	// window was built last.
	laid    int
	painted bool
	// nextLine is how many groups end with the line of code the front is on,
	// where the next one is laid out, else 0.
	nextLine int
	// wait is how long after the last frame that built the window the next one
	// was asked for.
	wait      time.Duration
	lastTick  time.Time
	settledAt time.Time
	settled   bool
}

// Advance updates pacing and reveal timestamps for the current frame.
func (tr *Tracker) Advance(src string, streaming bool, now time.Time, cfg Config) {
	if now.IsZero() {
		now = time.Now()
	}
	unit := EffectiveUnit(cfg.Effect, cfg.Unit)
	if !tr.startedStreaming && streaming {
		tr.startedStreaming = true
	}

	if !cfg.enabled() || !tr.startedStreaming {
		tr.setInstant(src, unit, cfg.Effect, streaming, now)
		return
	}

	tr.setSource(src, unit, now)
	tr.effect = cfg.Effect
	tr.streaming = streaming
	tr.move(now, cfg, len(tr.groups))
	tr.painted = false
}

// move moves the front on to now, over the first limit groups.
func (tr *Tracker) move(now time.Time, cfg Config, limit int) {
	streaming := tr.streaming
	if tr.totalRunes == 0 {
		tr.settled = !streaming
		tr.shown = 0
		tr.front = 0
		tr.visibleGroups = len(tr.groups)
		tr.lastTick = now
		return
	}

	if !streaming && tr.settledAt.IsZero() {
		tr.settledAt = now
	} else if streaming {
		tr.settledAt = time.Time{}
	}

	dt := initialStepSec
	if !tr.lastTick.IsZero() {
		longest := maxStepSec
		if !tr.painted {
			// Only the frames that build the window move it on: what was laid
			// out is out of view, or the front is in a row of a table.
			longest = max(longest, tr.wait.Seconds())
		}
		dt = min(max(now.Sub(tr.lastTick).Seconds(), 0), longest)
	}
	tr.lastTick = now

	scale := float64(max(cfg.MotionScale, 0.5))
	baseCPS := (defaultBaseCPS * scale) / (1.0 + 0.70*tr.cjkFrac)
	lag := streamLagSec / scale
	accel := rateAccelHz
	if !streaming {
		// Smoothly complete any buffered tail once the stream closes without
		// stalling scroll-anchor settlement.
		baseCPS = defaultBaseCPS * scale * 1.4
		lag = catchUpLagSec / scale
		accel = catchUpAccelHz
	}

	tr.rec = tr.totalRunes
	remaining := tr.rec - tr.shown
	if remaining < 0 {
		remaining = 0
	}
	target := baseCPS * 0.45
	if !streaming {
		target = baseCPS * 1.65
	}
	if lag > 0 {
		if catchUp := remaining / lag; catchUp > target {
			target = catchUp
		}
	}
	tr.rate += (target - tr.rate) * min(1.0, dt*accel)
	tr.shown = min(tr.rec, tr.shown+tr.rate*dt)
	if tr.rec-tr.shown < 0.5 {
		tr.shown = tr.rec
	}
	if limit < len(tr.groups) {
		laid := 0.0
		if limit > 0 {
			laid = tr.groups[limit-1].RuneEnd
		}
		tr.shown = min(tr.shown, max(laid, 0))
	}

	vis := min(tr.countVisibleGroups(tr.shown), limit)
	for k := tr.visibleGroups; k < vis; k++ {
		if k < len(tr.revealAt) && tr.revealAt[k].IsZero() {
			tr.revealAt[k] = now
		}
	}
	tr.visibleGroups = vis

	allShown := vis >= len(tr.groups) && tr.shown >= tr.totalRunes
	if !allShown {
		tr.front = tr.shown
	} else {
		advanceRate := max(tr.rate, baseCPS)
		if !streaming {
			advanceRate = max(advanceRate, defaultBaseCPS*scale*3.2)
		}
		tr.front += advanceRate * dt
	}

	tr.settled = allShown && tr.isEffectFinished(now, cfg)
	if tr.settled {
		tr.front = tr.totalRunes + 1e6
	}
	tr.noteReached(cfg.Effect)
}

// noteReached keeps the farthest the front came for each group.
func (tr *Tracker) noteReached(effect string) {
	span := frontSpan(effect)
	for k := tr.passed; k < tr.visibleGroups && k < len(tr.reached); k++ {
		tr.reached[k] = max(tr.reached[k], tr.front)
		if k == tr.passed && tr.reached[k]-tr.groups[k].RuneEnd >= span {
			tr.reached[k] = math.Inf(1)
			tr.passed++
		}
	}
}

// frontSpan is how far the front goes past a glyph until its effect ends.
func frontSpan(effect string) float64 {
	switch effect {
	case EffectSoftEdge:
		return softEdgeRunes * softEdgeColorSpan
	case EffectDecode:
		return decodeTailRunes
	case EffectPixelTrail:
		return pixelTailSpan
	}
	return 0
}

// Show puts all of src in place at once, so that a later Advance reveals only
// the text that came after it.
func (tr *Tracker) Show(src string, streaming bool, now time.Time, cfg Config) {
	tr.startedStreaming = tr.startedStreaming || streaming
	tr.setInstant(src, EffectiveUnit(cfg.Effect, cfg.Unit), cfg.Effect, streaming, now)
}

func (tr *Tracker) setInstant(src, unit, effect string, streaming bool, now time.Time) {
	tr.setSource(src, unit, now)
	tr.effect = effect
	tr.streaming = streaming
	tr.rec = tr.totalRunes
	tr.shown = tr.totalRunes
	tr.front = tr.totalRunes + 1e6
	tr.visibleGroups = len(tr.groups)
	for i := range tr.revealAt {
		if tr.revealAt[i].IsZero() {
			tr.revealAt[i] = now.Add(-2 * time.Second)
		}
		tr.reached[i] = math.Inf(1)
	}
	tr.passed, tr.laid = len(tr.groups), len(tr.groups)
	tr.settled = true
	tr.lastTick = now
}

// setSource groups src, keeping the groups on screen as they are: what comes
// after them only adds groups, so nothing shown is taken back. Where src
// changed under them, as a link whose address just ended or a correction, the
// changed text takes the place of what showed there at once.
func (tr *Tracker) setSource(src, unit string, now time.Time) {
	if tr.src == src && tr.unit == unit {
		return
	}
	shownEnd, laidEnd := tr.shownByteEnd(), tr.laidByteEnd()
	same := commonPrefix(tr.src, src)
	keep := tr.visibleGroups
	if tr.unit != unit {
		keep = 0
	}
	for keep > 0 && tr.groups[keep-1].ByteEnd > same {
		keep--
	}
	from, runes := 0, 0.0
	if keep > 0 {
		from, runes = tr.groups[keep-1].ByteEnd, tr.groups[keep-1].RuneEnd
	}
	tr.src, tr.unit = src, unit
	tr.groups, tr.revealAt, tr.reached = tr.groups[:keep], tr.revealAt[:keep], tr.reached[:keep]
	for _, g := range groupTokens(tokenizeMarkdownAware(src[from:]), unit) {
		g.ByteStart, g.ByteEnd = g.ByteStart+from, g.ByteEnd+from
		g.RuneStart, g.RuneEnd = g.RuneStart+runes, g.RuneEnd+runes
		tr.groups = append(tr.groups, g)
		tr.revealAt = append(tr.revealAt, time.Time{})
		tr.reached = append(tr.reached, math.Inf(-1))
	}
	tr.visibleGroups, tr.passed = keep, min(tr.passed, keep)
	for tr.visibleGroups < len(tr.groups) && tr.groups[tr.visibleGroups].ByteEnd <= shownEnd {
		tr.revealAt[tr.visibleGroups] = now.Add(-2 * time.Second)
		tr.reached[tr.visibleGroups] = math.Inf(1)
		tr.visibleGroups++
	}
	for tr.laid = tr.visibleGroups; tr.laid < len(tr.groups) && tr.groups[tr.laid].ByteEnd <= laidEnd; {
		tr.laid++
	}
	tr.totalRunes = 0
	if n := len(tr.groups); n > 0 {
		tr.totalRunes = tr.groups[n-1].RuneEnd
	}
	shown := 0.0
	if tr.visibleGroups > 0 {
		shown = tr.groups[tr.visibleGroups-1].appears()
	}
	if same < shownEnd || tr.shown > tr.totalRunes {
		tr.shown = shown
	}
	tr.shown = max(tr.shown, shown)
	tr.cjkFrac = cjkRatio(src)
}

// commonPrefix returns how many bytes a and b start with alike, up to a
// whole rune.
func commonPrefix(a, b string) int {
	if strings.HasPrefix(b, a) {
		return len(a)
	}
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	for n > 0 && n < len(b) && !utf8.RuneStart(b[n]) {
		n--
	}
	return n
}

func (tr *Tracker) countVisibleGroups(shown float64) int {
	n := tr.visibleGroups
	for n < len(tr.groups) && tr.groups[n].appears() <= shown+1e-6 {
		n++
	}
	if n == 0 && len(tr.groups) > 0 && shown > 0 {
		// Never hold back the very first token on frame 0 once text starts arriving.
		return 1
	}
	return n
}

func (tr *Tracker) shownByteEnd() int {
	if tr.visibleGroups <= 0 || len(tr.groups) == 0 {
		return 0
	}
	if tr.visibleGroups >= len(tr.groups) {
		return len(tr.src)
	}
	return tr.groups[tr.visibleGroups-1].ByteEnd
}

func (tr *Tracker) Active() bool {
	return !tr.settled
}

func (tr *Tracker) Revealing() bool {
	return !tr.settled
}

func (tr *Tracker) effectDurations(cfg Config) (blurDur, riseDurVal, particleDur time.Duration) {
	scale := float64(max(cfg.MotionScale, 0.5))
	mul := 1.0 / scale
	if !tr.streaming {
		mul *= settledFadeFactor
	}
	scaleDur := func(base time.Duration) time.Duration {
		d := time.Duration(float64(base) * mul)
		if !tr.streaming && d > time.Duration(settledTailCapSec*float64(time.Second)) {
			d = time.Duration(settledTailCapSec * float64(time.Second))
		}
		return max(d, 40*time.Millisecond)
	}
	return scaleDur(blurInDur), scaleDur(riseDur), scaleDur(pixelParticleDur)
}

func (tr *Tracker) isEffectFinished(now time.Time, cfg Config) bool {
	switch cfg.Effect {
	case EffectSoftEdge:
		return tr.front >= tr.totalRunes+softEdgeRunes*softEdgeColorSpan
	case EffectDecode:
		return tr.front >= tr.totalRunes+decodeTailRunes
	case EffectPixelTrail:
		if tr.front < tr.totalRunes+pixelTailSpan {
			return false
		}
		_, _, pDur := tr.effectDurations(cfg)
		return tr.allGroupsOlderThan(now, pDur)
	case EffectBlurIn:
		bDur, _, _ := tr.effectDurations(cfg)
		return tr.allGroupsOlderThan(now, bDur)
	case EffectRise:
		_, rDur, _ := tr.effectDurations(cfg)
		return tr.allGroupsOlderThan(now, rDur)
	default:
		return true
	}
}

func (tr *Tracker) allGroupsOlderThan(now time.Time, dur time.Duration) bool {
	for i := tr.visibleGroups - 1; i >= 0; i-- {
		g := tr.groups[i]
		if g.Space {
			continue
		}
		t0 := tr.revealAt[i]
		if t0.IsZero() || now.Sub(t0) < dur {
			return false
		}
		// Earlier visible groups revealed at or before this one.
		break
	}
	return true
}

// activeByteStart returns the earliest source byte offset still animating so
// completely settled earlier Markdown blocks skip custom reveal work.
func (tr *Tracker) activeByteStart(now time.Time, cfg Config) int {
	if tr.settled || len(tr.groups) == 0 {
		return len(tr.src)
	}
	shownEnd := tr.shownByteEnd()
	switch cfg.Effect {
	case EffectSoftEdge, EffectDecode:
		return tr.byteCutoffByFront(shownEnd)
	case EffectPixelTrail:
		byFront := tr.byteCutoffByFront(shownEnd)
		_, _, pDur := tr.effectDurations(cfg)
		byAge := tr.byteCutoffByAge(now, pDur, shownEnd)
		return min(byFront, byAge)
	case EffectBlurIn:
		bDur, _, _ := tr.effectDurations(cfg)
		return tr.byteCutoffByAge(now, bDur, shownEnd)
	case EffectRise:
		_, rDur, _ := tr.effectDurations(cfg)
		return tr.byteCutoffByAge(now, rDur, shownEnd)
	default:
		return shownEnd
	}
}

func (tr *Tracker) byteCutoffByFront(maxByte int) int {
	if tr.passed < tr.visibleGroups {
		return min(tr.groups[tr.passed].ByteStart, maxByte)
	}
	return maxByte
}

func (tr *Tracker) byteCutoffByAge(now time.Time, dur time.Duration, maxByte int) int {
	for i := 0; i < tr.visibleGroups; i++ {
		g := tr.groups[i]
		if g.Space {
			continue
		}
		t0 := tr.revealAt[i]
		if t0.IsZero() || now.Sub(t0) < dur {
			return min(g.ByteStart, maxByte)
		}
	}
	return maxByte
}

func isCJK(r rune) bool {
	return (r >= 0x4E00 && r <= 0x9FFF) ||
		(r >= 0x3400 && r <= 0x4DBF) ||
		(r >= 0x3000 && r <= 0x303F) ||
		(r >= 0x3040 && r <= 0x30FF) ||
		(r >= 0xAC00 && r <= 0xD7AF) ||
		(r >= 0xFF00 && r <= 0xFFEF)
}

func isLeadingMarkdownMarker(r rune) bool {
	switch r {
	case '*', '_', '`', '~', '#':
		return true
	}
	return false
}

func isClosingCJKPunct(r rune) bool {
	switch r {
	case '，', '。', '、', '；', '：', '！', '？', '”', '’', '）', '》', '」', '』', '】':
		return true
	}
	return false
}

func isPhraseEnd(r rune) bool {
	switch r {
	case ',', '.', ';', ':', '!', '?', '，', '。', '；', '：', '！', '？', '、':
		return true
	}
	return false
}

// tokenizeMarkdownAware segments src into whitespace and word/character atoms
// while tracking UTF-8 byte offsets and rune pacing weights.
func tokenizeMarkdownAware(src string) []revealToken {
	if src == "" {
		return nil
	}
	tokens := make([]revealToken, 0, len(src)/3)
	runePos := 0.0
	i := 0
	for i < len(src) {
		r, size := utf8.DecodeRuneInString(src[i:])
		if unicode.IsSpace(r) {
			j := i + size
			for j < len(src) {
				nr, ns := utf8.DecodeRuneInString(src[j:])
				if !unicode.IsSpace(nr) {
					break
				}
				j += ns
			}
			// Whitespace advances gently (0.5 weight per space group or 1 per newline block)
			// so blank lines don't stall typing cadence.
			w := 0.45
			tokens = append(tokens, revealToken{
				ByteStart: i,
				ByteEnd:   j,
				RuneStart: runePos,
				RuneEnd:   runePos + w,
				Text:      src[i:j],
				Space:     true,
			})
			runePos += w
			i = j
			continue
		}
		if isCJK(r) {
			j := i + size
			tokens = append(tokens, revealToken{
				ByteStart: i,
				ByteEnd:   j,
				RuneStart: runePos,
				RuneEnd:   runePos + 1,
				Text:      src[i:j],
			})
			runePos += 1
			i = j
			continue
		}
		if text, size, end, ok := wholeAt(src, i); ok && size > 0 && end > 0 {
			// A link or code comes in whole, with its icon, and its letters
			// after: an address never shows, nor holds up what comes next.
			runes := float64(utf8.RuneCountInString(src[text : text+size]))
			tokens = append(tokens, revealToken{
				ByteStart: i,
				ByteEnd:   end,
				RuneStart: runePos,
				RuneEnd:   runePos + runes,
				Text:      src[i:end],
				Inner:     text - i,
				InnerSize: size,
			})
			runePos += runes
			i = end
			continue
		}
		j := i + size
		rc := 1.0
		for j < len(src) {
			nr, ns := utf8.DecodeRuneInString(src[j:])
			if unicode.IsSpace(nr) || isCJK(nr) {
				break
			}
			if nr == '[' || nr == '`' {
				if _, size, end, ok := wholeAt(src, j); ok && size > 0 && end > 0 {
					break
				}
			}
			j += ns
			rc += 1
		}
		tokens = append(tokens, revealToken{
			ByteStart: i,
			ByteEnd:   j,
			RuneStart: runePos,
			RuneEnd:   runePos + rc,
			Text:      src[i:j],
		})
		runePos += rc
		i = j
	}
	return tokens
}

func groupTokens(tokens []revealToken, unit string) []revealGroup {
	if len(tokens) == 0 {
		return nil
	}
	if unit == UnitLetter {
		out := make([]revealGroup, 0, len(tokens)*2)
		for _, tk := range tokens {
			if tk.Space || tk.InnerSize > 0 || utf8.RuneCountInString(tk.Text) <= 1 {
				out = append(out, revealGroup(tk))
				continue
			}
			// Keep leading Markdown emphasis/heading/code delimiters paired with
			// the first content glyph so bold/code/heading openers don't stall.
			runes := []rune(tk.Text)
			byteOffs := make([]int, len(runes)+1)
			pos := tk.ByteStart
			for i, r := range runes {
				byteOffs[i] = pos
				pos += utf8.RuneLen(r)
			}
			byteOffs[len(runes)] = pos

			idx := 0
			rOff := tk.RuneStart
			for idx < len(runes) {
				startIdx := idx
				for idx < len(runes)-1 && isLeadingMarkdownMarker(runes[idx]) {
					idx++
				}
				idx++
				rc := float64(idx - startIdx)
				if startIdx != idx-1 && rc > 1 {
					// Keep pacing weight tied to the visible glyph rather than delimiter chars.
					rc = 1
				}
				out = append(out, revealGroup{
					ByteStart: byteOffs[startIdx],
					ByteEnd:   byteOffs[idx],
					RuneStart: rOff,
					RuneEnd:   rOff + rc,
					Text:      tk.Text[byteOffs[startIdx]-tk.ByteStart : byteOffs[idx]-tk.ByteStart],
				})
				rOff += rc
			}
		}
		return out
	}

	// Merge tokens into words (CJK sticks closing punctuation).
	words := make([]revealGroup, 0, len(tokens))
	for _, tk := range tokens {
		if tk.Space {
			words = append(words, revealGroup(tk))
			continue
		}
		firstRune, _ := utf8.DecodeRuneInString(tk.Text)
		if isClosingCJKPunct(firstRune) && len(words) > 0 && !words[len(words)-1].Space {
			last := &words[len(words)-1]
			last.ByteEnd = tk.ByteEnd
			last.RuneEnd = tk.RuneEnd
			last.Text += tk.Text
			continue
		}
		words = append(words, revealGroup(tk))
	}
	if unit == UnitWord {
		return words
	}

	// UnitPhrase: accumulate words until PHRASE_END punctuation, newline, or length >= 3 words with comma/break.
	phrases := make([]revealGroup, 0, len(words)/3+1)
	var cur *revealGroup
	flush := func() {
		if cur != nil {
			phrases = append(phrases, *cur)
			cur = nil
		}
	}
	for _, w := range words {
		if w.Space && strings.ContainsRune(w.Text, '\n') {
			flush()
			phrases = append(phrases, w)
			continue
		}
		if cur == nil {
			cp := w
			cur = &cp
		} else {
			cur.ByteEnd = w.ByteEnd
			cur.RuneEnd = w.RuneEnd
			cur.Text += w.Text
			cur.Space = cur.Space && w.Space
		}
		if !w.Space {
			lastRune, _ := utf8.DecodeLastRuneInString(w.Text)
			if isPhraseEnd(lastRune) {
				flush()
			}
		}
	}
	flush()
	return phrases
}

func easeOut(t float64) float64 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	inv := 1 - t
	return 1 - inv*inv*inv
}

func clamp01(v float64) float64 {
	if v <= 0 {
		return 0
	}
	if v >= 1 {
		return 1
	}
	return v
}

func cjkRatio(src string) float64 {
	var nonSpace, cjk int
	for _, r := range src {
		if unicode.IsSpace(r) {
			continue
		}
		nonSpace++
		if isCJK(r) {
			cjk++
		}
	}
	if nonSpace == 0 {
		return 0
	}
	return float64(cjk) / float64(nonSpace)
}

// PreviewStreamSource returns a token-aligned prefix of src for simulated
// streaming previews at progress in [0, 1], respecting the active chunk unit.
func PreviewStreamSource(src string, progress float64, cfg Config) string {
	if src == "" || progress >= 1 {
		return src
	}
	unit := EffectiveUnit(cfg.Effect, cfg.Unit)
	groups := groupTokens(tokenizeMarkdownAware(src), unit)
	if len(groups) == 0 {
		return src
	}
	total := groups[len(groups)-1].RuneEnd
	if total <= 0 {
		return src
	}
	target := clamp01(progress) * total
	cut := 0
	for _, g := range groups {
		if g.RuneEnd <= target+1e-6 || (cut == 0 && !g.Space) {
			cut = g.ByteEnd
			continue
		}
		if g.RuneEnd > target+1e-6 && cut > 0 {
			break
		}
	}
	if cut <= 0 {
		cut = groups[0].ByteEnd
	}
	if cut > len(src) {
		cut = len(src)
	}
	return src[:cut]
}
