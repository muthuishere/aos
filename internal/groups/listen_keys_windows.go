package groups

import "golang.org/x/sys/windows"

var procGetAsyncKeyState = windows.NewLazySystemDLL("user32.dll").NewProc("GetAsyncKeyState")

func vkDown(vk uintptr) bool {
	r, _, _ := procGetAsyncKeyState.Call(vk)
	return r&0x8000 != 0
}

// escReader reads whether Esc is down now.
func escReader() (down func() (bool, error), stop func()) {
	return func() (bool, error) { return vkDown(0x1B), nil }, func() {}
}

// holdState reads the keyboard as it is now: no hook, nothing taken from other apps.
func holdState(key string) (mods uint8, down bool, err error) {
	for vk, m := range map[uintptr]uint8{0x11: modCtrl, 0x12: modAlt, 0x10: modShift, 0x5B: modCmd, 0x5C: modCmd} {
		if vkDown(vk) {
			mods |= m
		}
	}
	if key != "" {
		down = vkDown(holdVK(key))
	}
	return mods, down, nil
}

// holdVK is the virtual-key code of a --hold key (parseHoldKeys already checked it).
func holdVK(key string) uintptr {
	switch {
	case key == "space":
		return 0x20
	case len(key) == 1 && key[0] >= 'a' && key[0] <= 'z':
		return uintptr(key[0] - 'a' + 'A')
	case len(key) == 1:
		return uintptr(key[0])
	}
	n := 0
	for _, c := range key[1:] {
		n = n*10 + int(c-'0')
	}
	return uintptr(0x70 + n - 1) // F1 = 0x70
}
