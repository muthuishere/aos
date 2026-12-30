package show

import (
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The parts of Win32 that window_windows.go uses.

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	callWindowProc                = user32.NewProc("CallWindowProcW")
	createWindowEx                = user32.NewProc("CreateWindowExW")
	defWindowProc                 = user32.NewProc("DefWindowProcW")
	destroyWindow                 = user32.NewProc("DestroyWindow")
	dispatchMessage               = user32.NewProc("DispatchMessageW")
	enableWindow                  = user32.NewProc("EnableWindow")
	getAsyncKeyState              = user32.NewProc("GetAsyncKeyState")
	getCapture                    = user32.NewProc("GetCapture")
	getCursorPos                  = user32.NewProc("GetCursorPos")
	getDlgCtrlID                  = user32.NewProc("GetDlgCtrlID")
	getForegroundWindow           = user32.NewProc("GetForegroundWindow")
	getMessage                    = user32.NewProc("GetMessageW")
	getMonitorInfo                = user32.NewProc("GetMonitorInfoW")
	getProcessWindowStation       = user32.NewProc("GetProcessWindowStation")
	getUserObjectInformation      = user32.NewProc("GetUserObjectInformationW")
	loadCursor                    = user32.NewProc("LoadCursorW")
	monitorFromWindow             = user32.NewProc("MonitorFromWindow")
	registerClassEx               = user32.NewProc("RegisterClassExW")
	releaseCapture                = user32.NewProc("ReleaseCapture")
	postMessage                   = user32.NewProc("PostMessageW")
	sendMessage                   = user32.NewProc("SendMessageW")
	setCapture                    = user32.NewProc("SetCapture")
	setLayeredWindowAttributes    = user32.NewProc("SetLayeredWindowAttributes")
	setProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	setThreadDpiAwarenessContext  = user32.NewProc("SetThreadDpiAwarenessContext")
	setTimer                      = user32.NewProc("SetTimer")
	setWindowLongPtr              = user32.NewProc(longPtr())
	setWindowPos                  = user32.NewProc("SetWindowPos")
	setWindowRgn                  = user32.NewProc("SetWindowRgn")
	trackMouseEvent               = user32.NewProc("TrackMouseEvent")
	updateLayeredWindow           = user32.NewProc("UpdateLayeredWindow")
	windowFromPoint               = user32.NewProc("WindowFromPoint")

	closeDesktop     = user32.NewProc("CloseDesktop")
	openInputDesktop = user32.NewProc("OpenInputDesktop")

	combineRgn         = gdi32.NewProc("CombineRgn")
	createCompatibleDC = gdi32.NewProc("CreateCompatibleDC")
	createDIBSection   = gdi32.NewProc("CreateDIBSection")
	createPolygonRgn   = gdi32.NewProc("CreatePolygonRgn")
	createRoundRectRgn = gdi32.NewProc("CreateRoundRectRgn")
	deleteDC           = gdi32.NewProc("DeleteDC")
	deleteObject       = gdi32.NewProc("DeleteObject")
	selectObject       = gdi32.NewProc("SelectObject")

	getModuleHandle  = kernel32.NewProc("GetModuleHandleW")
	getDpiForMonitor = windows.NewLazySystemDLL("shcore.dll").NewProc("GetDpiForMonitor")
	dwmFlush         = windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmFlush")
)

// longPtr: 32-bit Windows only has the old name.
func longPtr() string {
	if unsafe.Sizeof(uintptr(0)) == 4 {
		return "SetWindowLongW"
	}
	return "SetWindowLongPtrW"
}

const (
	wsPopup        = 0x80000000
	wsChild        = 0x40000000
	wsVisible      = 0x10000000
	wsDisabled     = 0x08000000
	wsClipSiblings = 0x04000000
	wsClipChildren = 0x02000000
	ssNoPrefix     = 0x80

	wsExTopmost     = 0x00000008
	wsExTransparent = 0x00000020
	wsExToolWindow  = 0x00000080
	wsExLayered     = 0x00080000
	wsExNoActivate  = 0x08000000

	wmClose          = 0x0010
	wmMouseActivate  = 0x0021
	bmClick          = 0x00F5
	wmKeyFirst       = 0x0100
	wmKeyLast        = 0x0109
	wmCommand        = 0x0111
	wmTimer          = 0x0113
	wmMouseMove      = 0x0200
	wmLButtonDown    = 0x0201
	wmLButtonUp      = 0x0202
	wmLButtonDblClk  = 0x0203
	wmCaptureChanged = 0x0215
	wmMouseLeave     = 0x02A3

	bnClicked    = 0
	maNoActivate = 3
	vkEscape     = 0x1B
	idcArrow     = 32512
	tmeLeave     = 2
	lwaAlpha     = 2
	ulwAlpha     = 2
	rgnOr        = 2
	rgnDiff      = 4
	windingFill  = 2
	uoiFlags     = 1
	wsfVisible   = 1

	swpNoSize     = 0x0001
	swpNoMove     = 0x0002
	swpNoActivate = 0x0010
	swpShowWindow = 0x0040

	monitorDefaultToPrimary = 1
	desktopReadObjects      = 1

	gwlpWndProc  = ^uintptr(3) // -4
	perMonitorV2 = ^uintptr(3) // -4
	perMonitor   = ^uintptr(2) // -3
	hwndTopmost  = ^uintptr(0) // -1
)

type rect struct{ Left, Top, Right, Bottom int32 }

type point32 struct{ X, Y int32 }

type wndClassEx struct {
	Size, Style            uint32
	Proc                   uintptr
	ClassExtra, WndExtra   int32
	Instance, Icon, Cursor uintptr
	Background             uintptr
	MenuName, ClassName    *uint16
	IconSmall              uintptr
}

type message struct {
	Window         uintptr
	ID             uint32
	WParam, LParam uintptr
	Time           uint32
	At             point32
	_              uint32
}

func utf16(s string) *uint16 {
	p, _ := windows.UTF16PtrFromString(strings.ReplaceAll(s, "\x00", ""))
	return p
}
