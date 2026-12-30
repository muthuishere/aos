package groups

import "time"

// escPoll is short enough to see a quick tap of the key.
const escPoll = 15 * time.Millisecond

// watchEsc calls pressed once, when Esc goes down, and ends then or when quit closes. The key is only
// read: the app in front gets it too. An Esc that is already down at the start does not count. When the
// keyboard cannot be read (Linux without X11) it just ends; the drawing still has its duration.
func watchEsc(quit <-chan struct{}, down func() (bool, error), pressed func()) {
	tick := time.NewTicker(escPoll)
	defer tick.Stop()
	for up := false; ; {
		is, err := down()
		if err != nil {
			return
		}
		if is && up {
			pressed()
			return
		}
		up = !is
		select {
		case <-quit:
			return
		case <-tick.C:
		}
	}
}
