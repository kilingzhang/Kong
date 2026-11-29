package voice

import "time"

// Recorder captures microphone audio into a WAV file.
type Recorder interface {
	Start(outWAVPath string) error
	Stop() (durationMs int64, err error)
	Cancel() error
	Level() float32 // normalized smoothed RMS [0..1]
	Elapsed() time.Duration
	Recording() bool
}

// ClampUnitFloat32 clamps a normalized level sample into [0, 1].
func ClampUnitFloat32(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// Supported reports whether this platform supports native voice recording.
func Supported() bool {
	return supported()
}

// NewRecorder constructs a platform voice recorder.
func NewRecorder() Recorder {
	return newPlatformRecorder()
}
