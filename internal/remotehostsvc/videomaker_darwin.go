//go:build darwin && !ios && !android

package remotehostsvc

import (
	"context"
	"time"

	"kong/internal/lightvideo"
	"kong/internal/remotehost"
)

// NewVideoMaker returns the system's own decoder and encoder of video files.
func NewVideoMaker() (lightvideo.Maker, error) {
	maker, err := remotehost.NewVideoMaker()
	if err != nil {
		return nil, err
	}
	return videoMaker{maker}, nil
}

type videoMaker struct{ native remotehost.VideoMaker }

func (m videoMaker) Look(ctx context.Context, path string) (lightvideo.Look, error) {
	look, err := m.native.Look(ctx, path)
	return lightvideo.Look{
		Duration: time.Duration(look.DurationUs) * time.Microsecond,
		Width:    look.Width, Height: look.Height, FPS: look.FPS, Audio: look.Audio,
	}, err
}

func (m videoMaker) Make(ctx context.Context, path string, p lightvideo.Piece) (lightvideo.Made, error) {
	made, err := m.native.Make(ctx, path, remotehost.VideoPiece{
		FromUs: p.From.Microseconds(), ToUs: p.To.Microseconds(),
		Width: p.Width, Height: p.Height, FPS: p.FPS, VideoBps: p.VideoBps,
		AudioFrom: p.AudioFrom, AudioTo: p.AudioTo, AudioBps: p.AudioBps,
	})
	return lightvideo.Made{
		MP4: made.MP4, First: time.Duration(made.FirstUs) * time.Microsecond, AudioDelay: made.AudioDelay,
	}, err
}
