//go:build windows

// live_windows.go — what `aos live` needs from Windows beyond the stills:
// capturing into a caller's buffer (no PNG, no file) and low-level mouse
// and keyboard hooks that tell the person's input from injected input
// (LLMHF_INJECTED / LLKHF_INJECTED are set on SendInput events, aos's
// own or any other program's).

package windows

import (
	"errors"
	"fmt"
	"image"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/muthuishere/aos/internal/engine/core"
)

var (
	liveKernel32            = windows.NewLazySystemDLL("kernel32.dll")
	procLiveGetModuleHandle = liveKernel32.NewProc("GetModuleHandleW")
	procLiveSetHook         = user32.NewProc("SetWindowsHookExW")
	procLiveUnhook          = user32.NewProc("UnhookWindowsHookEx")
	procLiveCallNext        = user32.NewProc("CallNextHookEx")
	procLiveGetMessage      = user32.NewProc("GetMessageW")
	procLivePostThreadMsg   = user32.NewProc("PostThreadMessageW")
)

// CaptureImageInto captures bounds (virtual-desktop pixels) into dst,
// which must be bounds.W x bounds.H.
func (a *Adapter) CaptureImageInto(bounds core.Rect, dst *image.RGBA) error {
	if dst == nil || dst.Rect.Dx() != bounds.W || dst.Rect.Dy() != bounds.H || dst.Stride != bounds.W*4 {
		return errors.New("capture: destination image does not match the rect")
	}
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return fmt.Errorf("GetDC failed")
	}
	defer procReleaseDC.Call(0, screenDC)
	memDC, _, _ := procCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return fmt.Errorf("CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(memDC)
	bmi := bitmapInfoHeader{
		Size:     uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		Width:    int32(bounds.W),
		Height:   -int32(bounds.H),
		Planes:   1,
		BitCount: 32,
	}
	var bits unsafe.Pointer
	bitmap, _, _ := procCreateDIBSection.Call(memDC, uintptr(unsafe.Pointer(&bmi)), 0,
		uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bitmap == 0 || bits == nil {
		return fmt.Errorf("CreateDIBSection failed")
	}
	defer procDeleteObject.Call(bitmap)
	prev, _, _ := procSelectObject.Call(memDC, bitmap)
	defer procSelectObject.Call(memDC, prev)
	ok, _, err := procBitBlt.Call(memDC, 0, 0, uintptr(bounds.W), uintptr(bounds.H),
		screenDC, uintptr(bounds.X), uintptr(bounds.Y), srcCopy|captureBlt)
	if ok == 0 {
		return fmt.Errorf("BitBlt failed: %v", err)
	}
	n := bounds.W * bounds.H * 4
	bgra := unsafe.Slice((*byte)(bits), n)
	pix := dst.Pix[:n]
	for i := 0; i < n; i += 4 {
		pix[i] = bgra[i+2]
		pix[i+1] = bgra[i+1]
		pix[i+2] = bgra[i]
		pix[i+3] = 0xFF
	}
	return nil
}

const (
	whKeyboardLL     = 13
	whMouseLL        = 14
	wmQuit           = 0x0012
	wmSysKeyDown     = 0x0104
	wmSysKeyUp       = 0x0105
	llmhfInjected    = 0x01
	llmhfLowInjected = 0x02
	llkhfInjected    = 0x10
	llkhfLowInjected = 0x02
	vkEscape         = 0x1B
)

var (
	liveOnce     sync.Once
	liveMouseCB  uintptr
	liveKeyCB    uintptr
	liveLastNs   atomic.Int64
	liveCount    atomic.Uint64
	liveEsc2     atomic.Uint64
	liveEscNs    int64 // hook thread only
	liveEscDown  bool  // hook thread only
	liveRunning  atomic.Bool
	liveThreadID atomic.Uint32
)

func liveHuman() {
	liveLastNs.Store(time.Now().UnixNano())
	liveCount.Add(1)
}

func liveMouseProc(code int, wparam, lparam uintptr) uintptr {
	if code >= 0 && lparam != 0 {
		// MSLLHOOKSTRUCT: POINT pt (8), DWORD mouseData (4), DWORD flags.
		flags := (*(**msllHook)(unsafe.Pointer(&lparam))).flags
		if flags&(llmhfInjected|llmhfLowInjected) == 0 {
			liveHuman()
		}
	}
	r, _, _ := procLiveCallNext.Call(0, uintptr(code), wparam, lparam)
	return r
}

func liveKeyProc(code int, wparam, lparam uintptr) uintptr {
	if code >= 0 && lparam != 0 {
		// KBDLLHOOKSTRUCT: DWORD vkCode, DWORD scanCode, DWORD flags.
		kb := *(**kbdllHook)(unsafe.Pointer(&lparam))
		vk, flags := kb.vkCode, kb.flags
		if flags&(llkhfInjected|llkhfLowInjected) == 0 {
			liveHuman()
			if vk == vkEscape {
				switch wparam {
				case wmKeyDown, wmSysKeyDown:
					if !liveEscDown {
						now := time.Now().UnixNano()
						if now-liveEscNs < int64(600*time.Millisecond) {
							liveEsc2.Add(1)
							liveEscNs = 0
						} else {
							liveEscNs = now
						}
					}
					liveEscDown = true
				case wmKeyUp, wmSysKeyUp:
					liveEscDown = false
				}
			}
		}
	}
	r, _, _ := procLiveCallNext.Call(0, uintptr(code), wparam, lparam)
	return r
}

type msllHook struct {
	pt        [2]int32
	mouseData uint32
	flags     uint32
	time      uint32
	extra     uintptr
}

type kbdllHook struct {
	vkCode   uint32
	scanCode uint32
	flags    uint32
	time     uint32
	extra    uintptr
}

type liveMsg struct {
	hwnd    uintptr
	message uint32
	wparam  uintptr
	lparam  uintptr
	time    uint32
	pt      [2]int32
	private uint32
}

// StartHumanInputWatch installs the hooks on a dedicated thread. poll
// returns the person's last input (Unix ns), their input count and how
// many times Escape was pressed twice in a row.
func (a *Adapter) StartHumanInputWatch() (poll func() (int64, uint64, uint64), stop func(), err error) {
	liveOnce.Do(func() {
		liveMouseCB = syscall.NewCallback(liveMouseProc)
		liveKeyCB = syscall.NewCallback(liveKeyProc)
	})
	if liveRunning.Load() {
		return livePoll, liveStop, nil
	}
	ready := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		mod, _, _ := procLiveGetModuleHandle.Call(0)
		mh, _, e1 := procLiveSetHook.Call(whMouseLL, liveMouseCB, mod, 0)
		if mh == 0 {
			ready <- fmt.Errorf("SetWindowsHookEx(mouse): %v", e1)
			return
		}
		kh, _, e2 := procLiveSetHook.Call(whKeyboardLL, liveKeyCB, mod, 0)
		if kh == 0 {
			procLiveUnhook.Call(mh)
			ready <- fmt.Errorf("SetWindowsHookEx(keyboard): %v", e2)
			return
		}
		liveThreadID.Store(windows.GetCurrentThreadId())
		liveRunning.Store(true)
		ready <- nil
		var m liveMsg
		for {
			r, _, _ := procLiveGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(r) <= 0 {
				break
			}
		}
		procLiveUnhook.Call(kh)
		procLiveUnhook.Call(mh)
		liveRunning.Store(false)
	}()
	if err := <-ready; err != nil {
		return nil, nil, err
	}
	return livePoll, liveStop, nil
}

func livePoll() (int64, uint64, uint64) {
	return liveLastNs.Load(), liveCount.Load(), liveEsc2.Load()
}

func liveStop() {
	if tid := liveThreadID.Load(); tid != 0 && liveRunning.Load() {
		procLivePostThreadMsg.Call(uintptr(tid), wmQuit, 0, 0)
	}
}
