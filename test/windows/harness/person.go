//go:build windows

package harness

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// Person is a window in front with someone typing into it. It is the strict
// version of Suite.Check's before/after comparison: a window that jumps to
// the front and back within a step passes that one, but here it loses the
// person's keys and is seen by a poll that never pauses.
//
// With Reading set nobody types. Windows guards the front window less then, so
// a browser can come forward that typing would have kept behind.
type Person struct {
	H       uintptr
	Reading bool
	alive   io.Closer // the window's process ends when this is closed or collected
}

var (
	procCreateWindowExW  = user32.NewProc("CreateWindowExW")
	procGetAncestor      = user32.NewProc("GetAncestor")
	procIsIconic         = user32.NewProc("IsIconic")
	procIsWindow         = user32.NewProc("IsWindow")
	procGetCursorPos     = user32.NewProc("GetCursorPos")
	procSetCursorPos     = user32.NewProc("SetCursorPos")
	procWindowFromPoint  = user32.NewProc("WindowFromPoint")
	procFindWindowW      = user32.NewProc("FindWindowW")
	procGetMessageW      = user32.NewProc("GetMessageW")
	procTranslateMessage = user32.NewProc("TranslateMessage")
	procDispatchMessageW = user32.NewProc("DispatchMessageW")
	procSetWindowPos     = user32.NewProc("SetWindowPos")
	procGetLastInputInfo = user32.NewProc("GetLastInputInfo")
	procGetTickCount     = syscall.NewLazyDLL("kernel32.dll").NewProc("GetTickCount")
	procShowWindow       = user32.NewProc("ShowWindow")
	procSendInput        = user32.NewProc("SendInput")
)

const (
	wmSetText        = 0x000C
	wmGetText        = 0x000D
	emLimitText      = 0x00C5
	startForMe       = 0x8001 // WM_APP+1, to the person's window
	wsOverlapVisible = 0x10CF0000
	esMultiline      = 0x0004
	swpNoActivate    = 0x0010
)

func utf16Arg(s string) uintptr {
	p, _ := syscall.UTF16PtrFromString(s)
	return uintptr(unsafe.Pointer(p))
}

// NewPerson opens the window (a plain edit control) in a process of its own:
// Windows lets the children of the front process come forward, and aos and the
// browser are children of this one.
func NewPerson(title string) *Person {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), personEnv+"="+title)
	// The window goes away with this process, however that ends.
	alive, err := cmd.StdinPipe()
	if err != nil {
		panic(err)
	}
	if err := cmd.Start(); err != nil {
		panic(err)
	}
	p := &Person{alive: alive}
	for i := 0; i < 50 && p.H == 0; i++ {
		time.Sleep(100 * time.Millisecond)
		p.H, _, _ = procFindWindowW.Call(utf16Arg("Edit"), utf16Arg(title))
	}
	return p
}

const personEnv = "AOS_TEST_PERSON"

// BePerson runs the window when this process was started for it.
func BePerson() {
	title := os.Getenv(personEnv)
	if title == "" {
		return
	}
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}()
	runtime.LockOSThread() // a window belongs to the thread that made it
	h, _, _ := procCreateWindowExW.Call(0, utf16Arg("EDIT"), utf16Arg(title), wsOverlapVisible|esMultiline, 700, 80, 900, 700, 0, 0, 0, 0)
	Send(h, emLimitText, 1<<20, 0)
	var m [8]uintptr
	for {
		if r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m[0])), 0, 0, 0); int32(r) <= 0 {
			os.Exit(0)
		}
		if uint32(m[1]) == startForMe {
			go startAsFrontProgram()
			continue
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m[0])))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m[0])))
	}
}

// Starts runs a command as a child of the program in front, the way a terminal
// the person is looking at starts aos. Windows gives such a child the right to
// come forward.
func (p *Person) Starts(args ...string) (string, int) {
	_ = os.Remove(startFile + ".out")
	b, _ := json.Marshal(args)
	_ = os.WriteFile(startFile, b, 0o644)
	Post(p.H, startForMe, 0, 0)
	for i := 0; i < 600; i++ {
		time.Sleep(100 * time.Millisecond)
		var done struct {
			Out  string
			Code int
		}
		if b, err := os.ReadFile(startFile + ".out"); err == nil && json.Unmarshal(b, &done) == nil {
			_ = os.Remove(startFile)
			_ = os.Remove(startFile + ".out")
			return done.Out, done.Code
		}
	}
	return "the front program did not run it", -1
}

var startFile = filepath.Join(os.TempDir(), "aos-test-person-start.json")

func startAsFrontProgram() {
	var args []string
	b, _ := os.ReadFile(startFile)
	if json.Unmarshal(b, &args) != nil || len(args) == 0 {
		return
	}
	cmd := exec.Command(args[0], args[1:]...)
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		code = cmd.ProcessState.ExitCode()
	}
	b, _ = json.Marshal(map[string]any{"Out": string(out), "Code": code})
	_ = os.WriteFile(startFile+".out", b, 0o644)
}

// Place moves the window without changing what is in front.
func (p *Person) Place(x, y, w, h int) {
	procSetWindowPos.Call(p.H, 0, uintptr(x), uintptr(y), uintptr(w), uintptr(h), swpNoActivate)
}

// Front puts the person in front the way they would do it: a mouse click on
// their window. That also makes it the last window to get input, and Windows
// lets the program that got the last input come forward.
func (p *Person) Front() bool {
	const topmost, notTopmost, noMoveSize = ^uintptr(0), ^uintptr(1), 0x0003 | swpNoActivate
	var at [2]int32
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&at)))
	defer func() { procSetCursorPos.Call(uintptr(at[0]), uintptr(at[1])) }()
	for i := 0; i < 5; i++ {
		// On top for the click, in case something covers it.
		procSetWindowPos.Call(p.H, topmost, 0, 0, 0, 0, noMoveSize)
		var r [4]int32
		procGetWindowRect.Call(p.H, uintptr(unsafe.Pointer(&r)))
		x, y := (r[0]+r[2])/2, (r[1]+r[3])/2
		// Never click on anything else.
		at, _, _ := procWindowFromPoint.Call(uintptr(uint32(x)) | uintptr(uint32(y))<<32)
		if top, _, _ := procGetAncestor.Call(at, 2 /* GA_ROOT */); top != p.H {
			time.Sleep(200 * time.Millisecond)
			continue
		}
		procSetCursorPos.Call(uintptr(x), uintptr(y))
		click()
		time.Sleep(200 * time.Millisecond)
		procSetWindowPos.Call(p.H, notTopmost, 0, 0, 0, 0, noMoveSize)
		if h, _, _ := procGetForegroundWindow.Call(); h == p.H {
			return true
		}
	}
	return false
}

// click presses the left mouse button where the pointer is.
func click() {
	for _, flags := range []uint32{2, 4} {
		in := struct {
			Type, _ uint32
			X, Y    int32
			Data    uint32
			Flags   uint32
			Time    uint32
			Extra   uintptr
		}{Flags: flags}
		procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	}
}

func (p *Person) text() string {
	b := make([]uint16, 1<<20)
	procSendMessageW.Call(p.H, wmGetText, uintptr(len(b)), uintptr(unsafe.Pointer(&b[0])))
	return syscall.UTF16ToString(b)
}

// keyInput is INPUT with a KEYBDINPUT.
type keyInput struct {
	Type     uint32
	_        uint32
	Vk, Scan uint16
	Flags    uint32
	Time     uint32
	Extra    uintptr
	_        [8]byte
}

func sendKeys(in [2]keyInput) {
	procSendInput.Call(2, uintptr(unsafe.Pointer(&in[0])), unsafe.Sizeof(in[0]))
}

// pressZ injects one real key press, as a keyboard would.
func pressZ() {
	const unicode, up = 4, 2
	sendKeys([2]keyInput{{Type: 1, Scan: 'z', Flags: unicode}, {Type: 1, Scan: 'z', Flags: unicode | up}})
}

// AwaitIdle waits until nobody has touched the keyboard or mouse for a while,
// and reports false when that does not happen: these checks take the keyboard.
func AwaitIdle(idle, patience time.Duration) bool {
	for end := time.Now().Add(patience); time.Now().Before(end); time.Sleep(time.Second) {
		info := struct{ Size, Tick uint32 }{Size: 8}
		procGetLastInputInfo.Call(uintptr(unsafe.Pointer(&info)))
		now, _, _ := procGetTickCount.Call()
		if time.Duration(uint32(now)-info.Tick)*time.Millisecond >= idle {
			return true
		}
	}
	return false
}

// Minimise minimises a window without activating another one.
func Minimise(h uintptr) { procShowWindow.Call(h, 7) } // SW_SHOWMINNOACTIVE

// Minimised reports whether window h is minimised.
func Minimised(h uintptr) bool { r, _, _ := procIsIconic.Call(h); return r != 0 }

// Undisturbed runs act while the person types (or reads), and says what
// reached them: ok only when the foreground never changed and every key
// arrived.
func (p *Person) Undisturbed(act func()) (ok bool, report string) {
	if r, _, _ := procIsWindow.Call(p.H); r == 0 {
		return false, "the person's window is gone: the check is broken"
	}
	if h, _, _ := procGetForegroundWindow.Call(); h != p.H {
		return false, fmt.Sprintf("the person's window was not in front to begin with, but %d %q", h, Title(h))
	}
	if !p.Reading { // the window may be a browser's then: this would blank its title
		Send(p.H, wmSetText, 0, utf16Arg(""))
	}
	stop, typed, polled := make(chan struct{}), make(chan int), make(chan map[uintptr]int)
	go func() {
		n := 0
		for {
			select {
			case <-stop:
				typed <- n
				return
			default:
			}
			if !p.Reading {
				pressZ()
				n++
			}
			time.Sleep(8 * time.Millisecond)
		}
	}()
	go func() {
		other := map[uintptr]int{}
		for {
			select {
			case <-stop:
				polled <- other
				return
			default:
			}
			if h, _, _ := procGetForegroundWindow.Call(); h != p.H {
				other[h]++
			}
		}
	}()
	act()
	time.Sleep(400 * time.Millisecond) // late activations count too
	close(stop)
	sent, other := <-typed, <-polled
	time.Sleep(300 * time.Millisecond)
	arrived := strings.Count(p.text(), "z")
	var who []string
	for h := range other {
		who = append(who, fmt.Sprintf("%d %q", h, Title(h)))
	}
	report = fmt.Sprintf("keys %d/%d", arrived, sent)
	if len(who) > 0 {
		report += ", in front meanwhile: " + strings.Join(who, ", ")
	}
	return (p.Reading || arrived == sent) && len(who) == 0, report
}
