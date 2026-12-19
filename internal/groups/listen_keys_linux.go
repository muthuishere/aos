package groups

import "errors"

// holdState: Linux has no one way to read the keyboard (X11, Wayland, a console).
func holdState(string) (uint8, bool, error) {
	return 0, false, errors.New("listen --hold is for macOS and Windows; on Linux end the recording with --until instead")
}
