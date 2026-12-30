package groups

import (
	"errors"
	"io"
	"log"
	"os"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
)

// escReader reads whether Esc is down now, from the X server. Under Wayland that is only while an
// XWayland window has the keyboard.
func escReader() (down func() (bool, error), stop func()) {
	c, code, err := x11Esc()
	if err != nil {
		return func() (bool, error) { return false, err }, func() {}
	}
	return func() (bool, error) {
		r, err := xproto.QueryKeymap(c).Reply()
		if err != nil {
			return false, err
		}
		return r.Keys[code/8]&(1<<(code%8)) != 0, nil
	}, c.Close
}

// x11Esc connects to the X display and finds the key that means Escape on this keyboard.
func x11Esc() (*xgb.Conn, xproto.Keycode, error) {
	if os.Getenv("DISPLAY") == "" {
		return nil, 0, errors.New("no X display")
	}
	// xgb logs a missing ~/.Xauthority to stderr; that is not an error here.
	xgb.Logger = log.New(io.Discard, "", 0)
	c, err := xgb.NewConn()
	if err != nil {
		return nil, 0, err
	}
	const escape = 0xff1b // XK_Escape
	s := xproto.Setup(c)
	m, err := xproto.GetKeyboardMapping(c, s.MinKeycode, byte(s.MaxKeycode-s.MinKeycode+1)).Reply()
	if err == nil {
		for i, sym := range m.Keysyms {
			if sym == escape {
				return c, s.MinKeycode + xproto.Keycode(i/int(m.KeysymsPerKeycode)), nil
			}
		}
		err = errors.New("no Esc key")
	}
	c.Close()
	return nil, 0, err
}
