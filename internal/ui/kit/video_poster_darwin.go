package kit

import (
	"net/url"
	"path/filepath"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo/ui"
)

// Layout of CoreMedia's CMTime on 64-bit macOS.
type posterTime struct {
	value     int64
	timescale int32
	flags     uint32
	epoch     int64
}

var releasePosterFrame func(objc.ID)

var loadPosterFrameworks = sync.OnceValue(func() bool {
	for _, framework := range []string{"AVFoundation", "AppKit"} {
		if _, err := purego.Dlopen("/System/Library/Frameworks/"+framework+".framework/"+framework, purego.RTLD_LAZY|purego.RTLD_GLOBAL); err != nil {
			return false
		}
	}
	coreGraphics, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_LAZY)
	if err != nil {
		return false
	}
	purego.RegisterLibFunc(&releasePosterFrame, coreGraphics, "CGImageRelease")
	return true
})

// LoadVideoPoster extracts a single preview bitmap from a local path or media URL.
func LoadVideoPoster(source string) ui.ImageSource {
	if !loadPosterFrameworks() {
		return nil
	}
	if filepath.IsAbs(source) {
		source = (&url.URL{Scheme: "file", Path: source}).String()
	}
	class := func(name string) objc.ID { return objc.ID(objc.GetClass(name)) }
	sel := objc.RegisterName
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := class("NSAutoreleasePool").Send(sel("new"))
	defer pool.Send(sel("drain"))

	address := class("NSString").Send(sel("stringWithUTF8String:"), source)
	nativeURL := class("NSURL").Send(sel("URLWithString:"), address)
	if nativeURL == 0 {
		return nil
	}
	asset := class("AVURLAsset").Send(sel("URLAssetWithURL:options:"), nativeURL, objc.ID(0))
	generator := class("AVAssetImageGenerator").Send(sel("assetImageGeneratorWithAsset:"), asset)
	generator.Send(sel("setAppliesPreferredTrackTransform:"), true)
	generator.Send(sel("setMaximumSize:"), struct{ width, height float64 }{352, 198})

	// Copying one frame does not start playback or allocate an AVPlayer.
	frame := generator.Send(sel("copyCGImageAtTime:actualTime:error:"),
		posterTime{timescale: 600, flags: 1}, uintptr(0), uintptr(0))
	if frame == 0 {
		return nil
	}
	defer releasePosterFrame(frame)
	rep := class("NSBitmapImageRep").Send(sel("alloc")).Send(sel("initWithCGImage:"), frame)
	if rep == 0 {
		return nil
	}
	defer rep.Send(sel("release"))
	const pngFileType = 4 // NSBitmapImageFileTypePNG
	data := rep.Send(sel("representationUsingType:properties:"), pngFileType, class("NSDictionary").Send(sel("dictionary")))
	n := int(data.Send(sel("length")))
	ptr := objc.Send[*byte](data, sel("bytes"))
	if ptr == nil || n <= 0 {
		return nil
	}
	bitmap, err := ui.DecodeBitmap(unsafe.Slice(ptr, n))
	if err != nil {
		return nil
	}
	return bitmap
}
