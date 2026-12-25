package remotehost

import "context"

// VideoMaker makes light pieces of a video file with the system's own decoder
// and encoder, for a device whose line is too slow for the file as it is.
//
//mygo:native
type VideoMaker interface {
	Look(ctx context.Context, path string) (VideoLook, error)
	Make(ctx context.Context, path string, piece VideoPiece) (VideoMade, error)
}

// VideoLook is what a video file holds. The size is that of the picture held
// upright, however the camera was.
type VideoLook struct {
	DurationUs int64
	Width      int
	Height     int
	FPS        float64
	Audio      bool
}

// VideoPiece names a piece of a video and how to encode it: the pictures from
// FromUs up to ToUs, and the sound from sample AudioFrom up to AudioTo, counted
// at 48 kHz from the start of the file. No sound is made if both are the same.
type VideoPiece struct {
	FromUs    int64
	ToUs      int64
	Width     int
	Height    int
	FPS       int
	VideoBps  int
	AudioFrom int64
	AudioTo   int64
	AudioBps  int
}

// VideoMade is a piece as an MP4 file of H.264 without reordered pictures and
// AAC in stereo at 48 kHz. FirstUs is when its first picture shows in the
// video, and AudioDelay how many samples the encoder put before the sound.
type VideoMade struct {
	MP4        []byte
	FirstUs    int64
	AudioDelay int
}
