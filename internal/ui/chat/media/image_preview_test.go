package media

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/gif"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestImagePreviewFullResolutionPreservesZoomAndOfflineThumbnail(t *testing.T) {
	ctr := New(newFakeHost())
	thumb := ui.NewBitmap(makeTestRGBA(72, 36))
	full := ui.NewBitmap(makeTestRGBA(288, 144))
	var look *pictureLook
	opts := ImagePreviewOpenOpts{Label: "image.png", Src: thumb, Width: 288, Height: 144, Size: 100}
	opts.LoadFullRes = func(context.Context) (ui.ImageSource, int64, []byte) {
		st := &ctr.ImagePreview
		if !st.Open || st.Src != thumb {
			t.Fatal("the thumbnail should be shown while the original loads")
		}
		look = st.look
		look.zoom.Set(2)
		return full, 300, nil
	}
	ctr.OpenImagePreview(opts)
	st := &ctr.ImagePreview
	if st.Src != full || st.Width != 288 || st.Height != 144 || st.Size != 300 || st.look != look || st.Zoom() != 2 {
		t.Fatalf("the original did not preserve the active zoom and scroll: %+v", st)
	}
	ctr.CloseImagePreview()
	if st.Open || st.Src != nil {
		t.Fatal("closing retained the decoded original")
	}
	opts.LoadFullRes = func(context.Context) (ui.ImageSource, int64, []byte) { return nil, 0, nil }
	ctr.OpenImagePreview(opts)
	if st.Src != thumb || st.Size != 100 || st.Zoom() != 1 {
		t.Fatal("an unavailable original should leave the thumbnail open")
	}
	ctr.CloseImagePreview()
}

func TestImagePreviewCancelsClosedOrReplacedOpening(t *testing.T) {
	for _, action := range []string{"close", "replace"} {
		t.Run(action, func(t *testing.T) {
			ctr := New(newFakeHost())
			thumb := ui.NewBitmap(makeTestRGBA(50, 25))
			full := ui.NewBitmap(makeTestRGBA(200, 100))
			reopen := ImagePreviewOpenOpts{Label: "reopened.png", Src: thumb}
			var request context.Context
			ctr.OpenImagePreview(ImagePreviewOpenOpts{
				Label: "original.png", Src: thumb,
				LoadFullRes: func(ctx context.Context) (ui.ImageSource, int64, []byte) {
					request = ctx
					if action == "close" {
						ctr.CloseImagePreview()
					} else {
						ctr.OpenImagePreview(reopen)
					}
					return full, 300, nil
				},
			})
			if request.Err() != context.Canceled {
				t.Fatal("the old request is still running")
			}
			// Simulate a result that was already queued before cancellation.
			ctr.applyImagePreviewFullResolution(request, full, 300, nil)
			st := &ctr.ImagePreview
			if action == "close" && (st.Open || st.Src != nil) {
				t.Fatal("late result reopened a closed preview")
			}
			if action == "replace" && (!st.Open || st.Src != thumb || st.Label != reopen.Label) {
				t.Fatal("late result replaced the new preview's thumbnail")
			}
			ctr.CloseImagePreview()
		})
	}
}

// movingPicture is a GIF of two frames.
func movingPicture(t *testing.T, w, h int) []byte {
	t.Helper()
	palette := color.Palette{color.Black, color.White}
	first := image.NewPaletted(image.Rect(0, 0, w, h), palette)
	second := image.NewPaletted(first.Rect, palette)
	second.SetColorIndex(4, 4, 1)
	var encoded bytes.Buffer
	if err := gif.EncodeAll(&encoded, &gif.GIF{Image: []*image.Paletted{first, second}, Delay: []int{10, 10}}); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}

func TestImagePreviewGIFKeepsPlaybackDuringUpgrade(t *testing.T) {
	ctr := New(newFakeHost())
	t.Cleanup(ctr.CloseImagePreview)
	encoded := movingPicture(t, 40, 20)
	thumb := ui.NewBitmap(makeTestRGBA(20, 10))
	full := ui.NewBitmap(makeTestRGBA(40, 20))
	var player *ui.VideoPlayer
	ctr.OpenImagePreview(ImagePreviewOpenOpts{
		Src: thumb, GIFData: encoded,
		LoadFullRes: func(context.Context) (ui.ImageSource, int64, []byte) {
			player = ctr.ImagePreview.GIFPlayer
			return full, int64(len(encoded)), encoded
		},
	})
	st := &ctr.ImagePreview
	if player == nil || st.GIFPlayer != player || st.Width != 40 || st.Height != 20 || st.Src != full {
		t.Fatal("the original interrupted GIF playback")
	}
}
