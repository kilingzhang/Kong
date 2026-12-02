package kit

import (
	"image"
	"net/url"
	"path/filepath"
	"runtime"
	"structs"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo/ui"
)

// Layout of CoreMedia's CMTime and CoreGraphics' CGSize/CGRect on 64-bit Apple platforms.
type posterTime struct {
	_         structs.HostLayout
	value     int64
	timescale int32
	flags     uint32
	epoch     int64
}

type posterSize struct {
	_      structs.HostLayout
	width  float64
	height float64
}

type posterRect struct {
	_          structs.HostLayout
	x, y, w, h float64
}

const (
	cgPremultipliedLast = 1
	cgByteOrder32Big    = 4 << 12
)

var (
	cgImageRelease              func(uintptr)
	cgImageGetWidth             func(uintptr) uintptr
	cgImageGetHeight            func(uintptr) uintptr
	cgColorSpaceCreateDeviceRGB func() uintptr
	cgColorSpaceRelease         func(uintptr)
	cgBitmapContextCreate       func(data unsafe.Pointer, width, height, bitsPerComponent, bytesPerRow, space uintptr, bitmapInfo uint32) uintptr
	cgContextDrawImage          func(ctx uintptr, rect posterRect, image uintptr)
	cgContextRelease            func(uintptr)
)

var loadPosterFrameworks = sync.OnceValue(func() bool {
	for _, framework := range []string{"Foundation", "AVFoundation"} {
		if _, err := purego.Dlopen("/System/Library/Frameworks/"+framework+".framework/"+framework, purego.RTLD_LAZY|purego.RTLD_GLOBAL); err != nil {
			return false
		}
	}
	coreGraphics, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_LAZY)
	if err != nil {
		return false
	}
	for _, fn := range []struct {
		ptr  any
		name string
	}{
		{&cgImageRelease, "CGImageRelease"},
		{&cgImageGetWidth, "CGImageGetWidth"},
		{&cgImageGetHeight, "CGImageGetHeight"},
		{&cgColorSpaceCreateDeviceRGB, "CGColorSpaceCreateDeviceRGB"},
		{&cgColorSpaceRelease, "CGColorSpaceRelease"},
		{&cgBitmapContextCreate, "CGBitmapContextCreate"},
		{&cgContextDrawImage, "CGContextDrawImage"},
		{&cgContextRelease, "CGContextRelease"},
	} {
		sym, err := purego.Dlsym(coreGraphics, fn.name)
		if err != nil || sym == 0 {
			return false
		}
		purego.RegisterFunc(fn.ptr, sym)
	}
	return true
})

func posterRGBAFromCGImage(frame uintptr) *image.RGBA {
	if frame == 0 {
		return nil
	}
	w, h := int(cgImageGetWidth(frame)), int(cgImageGetHeight(frame))
	if w <= 0 || h <= 0 || w > 4096 || h > 4096 {
		return nil
	}
	pix := make([]byte, w*h*4)
	space := cgColorSpaceCreateDeviceRGB()
	if space == 0 {
		return nil
	}
	defer cgColorSpaceRelease(space)

	ctx := cgBitmapContextCreate(unsafe.Pointer(&pix[0]), uintptr(w), uintptr(h), 8, uintptr(w*4), space, cgPremultipliedLast|cgByteOrder32Big)
	if ctx == 0 {
		return nil
	}
	cgContextDrawImage(ctx, posterRect{w: float64(w), h: float64(h)}, frame)
	cgContextRelease(ctx)
	runtime.KeepAlive(pix)
	return &image.RGBA{Pix: pix, Stride: w * 4, Rect: image.Rect(0, 0, w, h)}
}

// LoadVideoPoster extracts a single preview bitmap from a local path or media URL.
func LoadVideoPoster(source string) ui.ImageSource {
	if source == "" || !loadPosterFrameworks() {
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
	if address == 0 {
		return nil
	}
	nativeURL := class("NSURL").Send(sel("URLWithString:"), address)
	if nativeURL == 0 {
		return nil
	}
	asset := class("AVURLAsset").Send(sel("URLAssetWithURL:options:"), nativeURL, objc.ID(0))
	if asset == 0 {
		return nil
	}
	generator := class("AVAssetImageGenerator").Send(sel("assetImageGeneratorWithAsset:"), asset)
	if generator == 0 {
		return nil
	}
	generator.Send(sel("setAppliesPreferredTrackTransform:"), true)
	generator.Send(sel("setMaximumSize:"), posterSize{width: 352, height: 198})

	// Copying one frame does not start playback or allocate an AVPlayer.
	frame := generator.Send(sel("copyCGImageAtTime:actualTime:error:"),
		posterTime{timescale: 600, flags: 1}, uintptr(0), uintptr(0))
	if frame == 0 {
		return nil
	}
	defer cgImageRelease(uintptr(frame))
	img := posterRGBAFromCGImage(uintptr(frame))
	if img == nil {
		return nil
	}
	return ui.NewBitmap(img)
}
