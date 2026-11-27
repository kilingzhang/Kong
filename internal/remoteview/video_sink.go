package remoteview

import "github.com/egoist/mygo/ui"

// FrameSink is an optional interface implemented by Services that deliver
// decoded video frames to a MyGo GPU *ui.Bitmap via UpdateYUV instead of an
// OS-native child view from Service.Surface().
type FrameSink interface {
	AttachFrameSink(onFrame func())
	ApplyLatestFrame(bmp *ui.Bitmap) (w, h int, updated bool)
	SupportsCodec(codec string) bool
}

// SupportsHEVC reports whether the local platform's active remote desktop
// video decoder supports HEVC streams.
func SupportsHEVC() bool { return supportsHEVC() }
