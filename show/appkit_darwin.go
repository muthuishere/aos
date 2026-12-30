package show

import (
	"errors"
	"fmt"
	"image"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// The few parts of AppKit and CoreGraphics the window needs, through purego, so without cgo.

// nsRect is in AppKit's coordinates: y up, from the bottom left of the main monitor or of the window.
type nsRect struct{ X, Y, W, H float64 }

var (
	poolPush    func() uintptr
	poolPop     func(uintptr)
	cfRelease   func(uintptr)
	sessionInfo func() uintptr
	keyState    func(source int32, key uint16) bool

	colorSpaceNamed func(name objc.ID) uintptr
	dataProvider    func(data objc.ID) uintptr
	imageCreate     func(w, h, bitsPerPart, bitsPerPixel, stride, space uintptr, info uint32, data, decode uintptr, smooth bool, intent int32) uintptr
)

var load = sync.OnceValue(func() error {
	lib := func(path string) uintptr {
		h, err := purego.Dlopen(path, purego.RTLD_GLOBAL|purego.RTLD_NOW)
		if err != nil {
			return 0
		}
		return h
	}
	const dir = "/System/Library/Frameworks/"
	runtime, cf := lib("/usr/lib/libobjc.A.dylib"), lib(dir+"CoreFoundation.framework/CoreFoundation")
	cg, kit := lib(dir+"CoreGraphics.framework/CoreGraphics"), lib(dir+"AppKit.framework/AppKit")
	if runtime == 0 || cf == 0 || cg == 0 || kit == 0 {
		return errors.New("AppKit cannot be loaded")
	}
	purego.RegisterLibFunc(&poolPush, runtime, "objc_autoreleasePoolPush")
	purego.RegisterLibFunc(&poolPop, runtime, "objc_autoreleasePoolPop")
	purego.RegisterLibFunc(&cfRelease, cf, "CFRelease")
	purego.RegisterLibFunc(&sessionInfo, cg, "CGSessionCopyCurrentDictionary")
	purego.RegisterLibFunc(&keyState, cg, "CGEventSourceKeyState")
	purego.RegisterLibFunc(&colorSpaceNamed, cg, "CGColorSpaceCreateWithName")
	purego.RegisterLibFunc(&dataProvider, cg, "CGDataProviderCreateWithCFData")
	purego.RegisterLibFunc(&imageCreate, cg, "CGImageCreate")
	return nil
})

func sel(name string) objc.SEL { return objc.RegisterName(name) }
func cls(name string) objc.ID  { return objc.ID(objc.GetClass(name)) }

// nsString takes every text, also one with a zero byte in it. The caller releases it.
func nsString(s string) objc.ID {
	b := []byte(s + "\x00") // never empty, so that there is an address
	return cls("NSString").Send(sel("alloc")).Send(sel("initWithBytes:length:encoding:"), unsafe.Pointer(&b[0]), uint64(len(s)), uint64(4))
}

// uptime is the clock of NSEvent's timestamps, in seconds.
func uptime() float64 {
	return objc.Send[float64](cls("NSProcessInfo").Send(sel("processInfo")), sel("systemUptime"))
}

// cgImage copies a premultiplied picture; its first row is the top one, as in Go. The caller releases it.
func cgImage(img *image.RGBA) (uintptr, error) {
	if img == nil || img.Rect.Empty() {
		return 0, errors.New("the picture is empty")
	}
	name := nsString("kCGColorSpaceSRGB")
	defer name.Send(sel("release"))
	space := colorSpaceNamed(name)
	if space == 0 {
		return 0, errors.New("there is no sRGB colour space")
	}
	defer cfRelease(space)
	data := cls("NSData").Send(sel("alloc")).Send(sel("initWithBytes:length:"), unsafe.Pointer(&img.Pix[0]), uint64(len(img.Pix)))
	defer data.Send(sel("release"))
	from := dataProvider(data)
	if from == 0 {
		return 0, errors.New("the picture cannot be read")
	}
	defer cfRelease(from)
	const premultipliedLast = 1 // R, G, B, A
	w, h := img.Rect.Dx(), img.Rect.Dy()
	out := imageCreate(uintptr(w), uintptr(h), 8, 32, uintptr(img.Stride), space, premultipliedLast, from, 0, false, 0)
	if out == 0 {
		return 0, fmt.Errorf("a picture of %d by %d cannot be shown", w, h)
	}
	return out, nil
}
