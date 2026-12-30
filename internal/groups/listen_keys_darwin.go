package groups

/*
#cgo LDFLAGS: -framework ApplicationServices
#include <ApplicationServices/ApplicationServices.h>

static unsigned long long aosModifierFlags(void) {
	return (unsigned long long)CGEventSourceFlagsState(kCGEventSourceStateHIDSystemState);
}
static int aosKeyDown(int code) {
	return CGEventSourceKeyState(kCGEventSourceStateHIDSystemState, (CGKeyCode)code) ? 1 : 0;
}
*/
import "C"

// holdKeyCodes are the macOS virtual key codes of the --hold keys (US layout positions).
var holdKeyCodes = map[string]int{
	"a": 0, "s": 1, "d": 2, "f": 3, "h": 4, "g": 5, "z": 6, "x": 7, "c": 8, "v": 9, "b": 11, "q": 12, "w": 13, "e": 14, "r": 15,
	"y": 16, "t": 17, "1": 18, "2": 19, "3": 20, "4": 21, "6": 22, "5": 23, "9": 25, "7": 26, "8": 28, "0": 29, "o": 31, "u": 32,
	"i": 34, "p": 35, "l": 37, "j": 38, "k": 40, "n": 45, "m": 46, "space": 49,
	"f1": 122, "f2": 120, "f3": 99, "f4": 118, "f5": 96, "f6": 97, "f7": 98, "f8": 100, "f9": 101, "f10": 109, "f11": 103, "f12": 111,
}

// escReader reads whether Esc is down now.
func escReader() (down func() (bool, error), stop func()) {
	return func() (bool, error) { return C.aosKeyDown(53) != 0, nil }, func() {}
}

// holdState reads the keyboard as it is now: no event tap, nothing taken from other apps.
func holdState(key string) (mods uint8, down bool, err error) {
	flags := uint64(C.aosModifierFlags())
	for mask, m := range map[uint64]uint8{0x40000: modCtrl, 0x80000: modAlt, 0x20000: modShift, 0x100000: modCmd, 0x800000: modFn} {
		if flags&mask != 0 {
			mods |= m
		}
	}
	if key != "" {
		down = C.aosKeyDown(C.int(holdKeyCodes[key])) != 0
	}
	return mods, down, nil
}
