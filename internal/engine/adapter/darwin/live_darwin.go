//go:build darwin

// live_darwin.go — what `aos live` needs from macOS beyond the stills:
// capturing into a caller's buffer (no PNG, no file) and a listen-only
// event tap that tells the person's input from synthetic input.
//
// Synthetic events (CGEventPost from aos or any other process) carry the
// poster's pid in kCGEventSourceUnixProcessID; hardware events carry 0
// (measured 2026-12-15: real mouse moves pid=0 state=1, an aos move
// pid=<aos> state=0). The tap only counts pid 0, so aos's own clicks and
// keystrokes never look like the person taking over.

package darwin

/*
#cgo LDFLAGS: -framework ApplicationServices -framework CoreFoundation -lobjc
#include <ApplicationServices/ApplicationServices.h>
#include <pthread.h>
#include <stdatomic.h>
#include <time.h>
#include <dispatch/dispatch.h>

extern void *objc_autoreleasePoolPush(void);
extern void objc_autoreleasePoolPop(void *);

#pragma clang diagnostic ignored "-Wdeprecated-declarations"

// Capture the global point rect into out (w*h*4 bytes, RGBA, top row
// first), scaled to points so one pixel is one screen point.
static int aos_live_capture_inner(double x, double y, int w, int h, unsigned char *out);
static int aos_live_capture(double x, double y, int w, int h, unsigned char *out) {
    void *pool = objc_autoreleasePoolPush();
    int rc = aos_live_capture_inner(x, y, w, h, out);
    objc_autoreleasePoolPop(pool);
    return rc;
}

static int aos_live_capture_inner(double x, double y, int w, int h, unsigned char *out) {
    if (!CGPreflightScreenCaptureAccess()) return -1;
    CGImageRef img = CGWindowListCreateImage(CGRectMake(x, y, w, h),
        kCGWindowListOptionOnScreenOnly, kCGNullWindowID, kCGWindowImageDefault);
    if (!img) return -5;
    CGColorSpaceRef cs = CGColorSpaceCreateDeviceRGB();
    CGContextRef ctx = CGBitmapContextCreate(out, (size_t)w, (size_t)h, 8, (size_t)w * 4, cs,
        kCGImageAlphaPremultipliedLast | kCGBitmapByteOrder32Big);
    CGColorSpaceRelease(cs);
    if (!ctx) { CGImageRelease(img); return -5; }
    CGContextSetInterpolationQuality(ctx, kCGInterpolationLow);
    CGContextDrawImage(ctx, CGRectMake(0, 0, w, h), img);
    CGContextRelease(ctx);
    CGImageRelease(img);
    return 0;
}

static _Atomic long long aos_live_last_ns = 0;
static _Atomic unsigned long long aos_live_count = 0;
static _Atomic long long aos_live_esc_ns = 0;
static _Atomic unsigned long long aos_live_esc2 = 0;
static CFMachPortRef aos_live_port = NULL;
static CFRunLoopRef aos_live_loop = NULL;
static int aos_live_started = 0;
static dispatch_semaphore_t aos_live_ready;

static long long aos_live_now(void) {
    struct timespec t; clock_gettime(CLOCK_REALTIME, &t);
    return (long long)t.tv_sec * 1000000000LL + t.tv_nsec;
}

static CGEventRef aos_live_cb(CGEventTapProxy p, CGEventType t, CGEventRef e, void *u) {
    if (t == kCGEventTapDisabledByTimeout || t == kCGEventTapDisabledByUserInput) {
        if (aos_live_port) CGEventTapEnable(aos_live_port, true);
        return e;
    }
    if (CGEventGetIntegerValueField(e, kCGEventSourceUnixProcessID) != 0) return e;
    long long n = aos_live_now();
    atomic_store(&aos_live_last_ns, n);
    atomic_fetch_add(&aos_live_count, 1);
    if (t == kCGEventKeyDown && CGEventGetIntegerValueField(e, kCGKeyboardEventKeycode) == 53 &&
        !CGEventGetIntegerValueField(e, kCGKeyboardEventAutorepeat)) {
        long long prev = atomic_exchange(&aos_live_esc_ns, n);
        if (n - prev < 600000000LL) { atomic_fetch_add(&aos_live_esc2, 1); atomic_store(&aos_live_esc_ns, 0); }
    }
    return e;
}

static void *aos_live_thread(void *arg) {
    CGEventMask m = CGEventMaskBit(kCGEventMouseMoved) | CGEventMaskBit(kCGEventLeftMouseDown) |
        CGEventMaskBit(kCGEventRightMouseDown) | CGEventMaskBit(kCGEventOtherMouseDown) |
        CGEventMaskBit(kCGEventLeftMouseDragged) | CGEventMaskBit(kCGEventRightMouseDragged) |
        CGEventMaskBit(kCGEventScrollWheel) | CGEventMaskBit(kCGEventKeyDown) | CGEventMaskBit(kCGEventFlagsChanged);
    aos_live_port = CGEventTapCreate(kCGSessionEventTap, kCGHeadInsertEventTap,
        kCGEventTapOptionListenOnly, m, aos_live_cb, NULL);
    if (!aos_live_port) { aos_live_started = -1; dispatch_semaphore_signal(aos_live_ready); return NULL; }
    CFRunLoopSourceRef src = CFMachPortCreateRunLoopSource(NULL, aos_live_port, 0);
    aos_live_loop = CFRunLoopGetCurrent();
    CFRunLoopAddSource(aos_live_loop, src, kCFRunLoopCommonModes);
    CGEventTapEnable(aos_live_port, true);
    aos_live_started = 1;
    dispatch_semaphore_signal(aos_live_ready);
    CFRunLoopRun();
    CGEventTapEnable(aos_live_port, false);
    CFRelease(src);
    CFRelease(aos_live_port);
    aos_live_port = NULL;
    return NULL;
}

// 0 started (or already running), -1 the tap was refused (permission).
static int aos_live_watch_start(void) {
    if (aos_live_started == 1) return 0;
    aos_live_ready = dispatch_semaphore_create(0);
    pthread_t th;
    if (pthread_create(&th, NULL, aos_live_thread, NULL) != 0) return -1;
    pthread_detach(th);
    dispatch_semaphore_wait(aos_live_ready, DISPATCH_TIME_FOREVER);
    return aos_live_started == 1 ? 0 : -1;
}

static void aos_live_watch_stop(void) {
    if (aos_live_started == 1 && aos_live_loop) { CFRunLoopStop(aos_live_loop); aos_live_started = 0; }
}

static long long aos_live_last(void) { return atomic_load(&aos_live_last_ns); }
static unsigned long long aos_live_n(void) { return atomic_load(&aos_live_count); }
static unsigned long long aos_live_esc(void) { return atomic_load(&aos_live_esc2); }
*/
import "C"

import (
	"errors"
	"fmt"
	"image"
	"unsafe"

	"github.com/muthuishere/aos/internal/engine/core"
)

// CaptureImageInto captures bounds (global points) into dst, which must
// be bounds.W x bounds.H. It allocates nothing per frame.
func (a *Adapter) CaptureImageInto(bounds core.Rect, dst *image.RGBA) error {
	if dst == nil || dst.Rect.Dx() != bounds.W || dst.Rect.Dy() != bounds.H || dst.Stride != bounds.W*4 {
		return errors.New("capture: destination image does not match the rect")
	}
	rc := C.aos_live_capture(C.double(bounds.X), C.double(bounds.Y), C.int(bounds.W), C.int(bounds.H),
		(*C.uchar)(unsafe.Pointer(&dst.Pix[0])))
	switch rc {
	case 0:
		return nil
	case -1:
		return core.ErrScreenCaptureDenied
	default:
		return fmt.Errorf("capture failed (CoreGraphics rc=%d)", int(rc))
	}
}

// StartHumanInputWatch starts the listen-only tap. poll returns the time
// of the person's last input (Unix ns, 0 = none yet), how many inputs the
// person made, and how many times Escape was pressed twice in a row.
func (a *Adapter) StartHumanInputWatch() (poll func() (int64, uint64, uint64), stop func(), err error) {
	if C.aos_live_watch_start() != 0 {
		return nil, nil, errors.New("could not listen for input (grant Accessibility / Input Monitoring to the app running aos)")
	}
	poll = func() (int64, uint64, uint64) {
		return int64(C.aos_live_last()), uint64(C.aos_live_n()), uint64(C.aos_live_esc())
	}
	return poll, func() { C.aos_live_watch_stop() }, nil
}
