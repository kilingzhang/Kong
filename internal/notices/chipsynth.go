package notices

import (
	"math"
	"strings"
)

const chipSampleRate = 44100

type chipWave uint8

const (
	wavePulse12 chipWave = iota
	wavePulse25
	waveSquare
	waveTriangle
	waveNoise
)

type chipNote struct {
	start     float64
	duration  float64
	startMidi float64
	endMidi   float64
	wave      chipWave
	gain      float64
}

type chipCue struct {
	level float64
	notes []chipNote
}

func (c chipCue) duration() float64 {
	var maxEnd float64
	for _, n := range c.notes {
		if end := n.start + n.duration; end > maxEnd {
			maxEnd = end
		}
	}
	return maxEnd
}

var chipCues = map[string]chipCue{
	"attention": {
		level: 0.66,
		notes: []chipNote{
			{0.000, 0.075, 79, 79, wavePulse25, 0.62},
			{0.072, 0.125, 86, 86, wavePulse25, 0.66},
			{0.112, 0.085, 86, 86, waveTriangle, 0.18},
		},
	},
	"warning": {
		level: 0.58,
		notes: []chipNote{
			{0.000, 0.080, 69, 69, wavePulse12, 0.74},
			{0.110, 0.080, 69, 69, wavePulse12, 0.74},
			{0.110, 0.080, 76, 76, waveTriangle, 0.12},
		},
	},
	"error": {
		level: 0.64,
		notes: []chipNote{
			{0.000, 0.075, 67, 67, waveSquare, 0.54},
			{0.060, 0.075, 63, 63, wavePulse25, 0.56},
			{0.120, 0.150, 60, 57, waveSquare, 0.48},
			{0.120, 0.150, 60, 57, waveNoise, 0.12},
		},
	},
	"success": {
		level: 0.62,
		notes: []chipNote{
			{0.000, 0.080, 72, 72, waveTriangle, 0.48},
			{0.045, 0.080, 76, 76, waveTriangle, 0.50},
			{0.090, 0.080, 79, 79, waveTriangle, 0.52},
			{0.135, 0.150, 84, 84, wavePulse25, 0.56},
			{0.165, 0.100, 88, 88, waveTriangle, 0.12},
		},
	},
	"ready": {
		level: 0.52,
		notes: []chipNote{
			{0.000, 0.070, 76, 76, waveTriangle, 0.66},
			{0.060, 0.135, 79, 79, wavePulse12, 0.46},
			{0.085, 0.095, 84, 84, waveTriangle, 0.12},
		},
	},
	"loading": {
		level: 0.46,
		notes: []chipNote{
			{0.000, 0.045, 72, 72, wavePulse12, 0.46},
			{0.035, 0.045, 76, 76, wavePulse12, 0.48},
			{0.070, 0.045, 79, 79, wavePulse12, 0.50},
			{0.105, 0.075, 84, 84, wavePulse25, 0.52},
		},
	},
	"tap": {
		level: 0.28,
		notes: []chipNote{
			{0.000, 0.030, 84, 84, wavePulse12, 0.60},
		},
	},
}

// RenderChipSound synthesizes mono 44.1 kHz float32 PCM samples in [-1, 1] for one named cue.
func RenderChipSound(name string) ([]float32, bool) {
	cue, ok := chipCues[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return nil, false
	}
	frames := max(1, int(math.Ceil(cue.duration()*float64(chipSampleRate))))
	mixed := make([]float64, frames)
	noiseState := uint32(0x7A5B1D3F)

	for _, note := range cue.notes {
		start := max(0, int(math.Round(note.start*float64(chipSampleRate))))
		count := max(1, int(math.Round(note.duration*float64(chipSampleRate))))
		attack := min(0.004, note.duration*0.25)
		release := min(0.018, note.duration*0.35)
		phase := 0.0
		noisePhase := 0.0
		heldNoise := 1.0

		for offset := 0; offset < count; offset++ {
			sampleIndex := start + offset
			if sampleIndex >= frames {
				break
			}
			elapsed := float64(offset) / float64(chipSampleRate)
			progress := float64(offset) / float64(max(1, count-1))
			midi := note.startMidi + (note.endMidi-note.startMidi)*progress
			freq := 440.0 * math.Pow(2.0, (midi-69.0)/12.0)
			increment := freq / float64(chipSampleRate)

			attackEnv := 1.0
			if attack > 0 {
				attackEnv = min(1.0, elapsed/attack)
			}
			releaseStart := note.duration - release
			releaseEnv := 1.0
			if release > 0 && elapsed > releaseStart {
				releaseEnv = max(0.0, (note.duration-elapsed)/release)
			}
			env := attackEnv * releaseEnv

			var value float64
			switch note.wave {
			case wavePulse12:
				if phase < 0.125 {
					value = 1
				} else {
					value = -1
				}
			case wavePulse25:
				if phase < 0.25 {
					value = 1
				} else {
					value = -1
				}
			case waveSquare:
				if phase < 0.5 {
					value = 1
				} else {
					value = -1
				}
			case waveTriangle:
				value = 1.0 - 4.0*math.Abs(phase-0.5)
			case waveNoise:
				noisePhase += increment
				if noisePhase >= 1 {
					noisePhase -= math.Floor(noisePhase)
					noiseState ^= noiseState << 13
					noiseState ^= noiseState >> 17
					noiseState ^= noiseState << 5
					if noiseState&1 == 0 {
						heldNoise = 1
					} else {
						heldNoise = -1
					}
				}
				value = heldNoise
			}

			mixed[sampleIndex] += value * env * note.gain
			phase += increment
			phase -= math.Floor(phase)
		}
	}

	var peak float64
	for _, s := range mixed {
		if a := math.Abs(s); a > peak {
			peak = a
		}
	}
	scale := 0.0
	if peak > 0 {
		scale = cue.level / peak
	}
	out := make([]float32, frames)
	for i, s := range mixed {
		v := max(-1.0, min(1.0, s*scale))
		out[i] = float32(v)
	}
	return out, true
}
