//go:build windows

package main

import (
	"bytes"
	"image"
	"image/png"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/remoteview/mfdec"
)

func loadAgentToolVideoPoster(source string) ui.ImageSource {
	clean := strings.TrimSpace(source)
	if clean == "" {
		return nil
	}
	dec, err := mfdec.NewDecoder()
	if err != nil {
		return nil
	}
	defer func() { _ = dec.Close() }()

	frame, err := dec.ExtractPoster(clean, 352, 198)
	if err != nil || frame.Width <= 0 || frame.Height <= 0 {
		return nil
	}
	need := frame.Width * frame.Height * 4
	if len(frame.RGBA) < need {
		return nil
	}
	img := &image.NRGBA{
		Pix:    frame.RGBA[:need],
		Stride: frame.Width * 4,
		Rect:   image.Rect(0, 0, frame.Width, frame.Height),
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil
	}
	bitmap, err := ui.DecodeBitmap(buf.Bytes())
	if err != nil {
		return nil
	}
	return bitmap
}
