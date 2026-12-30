package groups

import (
	"errors"
	"testing"
)

func TestWatchEsc(t *testing.T) {
	run := func(states ...bool) (pressed, reads int) {
		watchEsc(nil, func() (bool, error) {
			if reads == len(states) {
				return false, errors.New("end of the test")
			}
			reads++
			return states[reads-1], nil
		}, func() { pressed++ })
		return pressed, reads
	}
	if p, n := run(false, false, true, true); p != 1 || n != 3 {
		t.Errorf("a press: %d calls after %d reads", p, n)
	}
	if p, _ := run(true, true, false); p != 0 {
		t.Error("an Esc held from before the drawing closed it")
	}
	if p, _ := run(true, false, true); p != 1 {
		t.Error("the next press should close it")
	}
	quit := make(chan struct{})
	close(quit)
	watchEsc(quit, func() (bool, error) { return false, nil }, func() { t.Error("not pressed") })
}
