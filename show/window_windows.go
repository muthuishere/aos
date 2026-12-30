package show

import (
	"errors"
	"os/exec"
)

const defaultPosition = "bottom-right"

func hideConsole(*exec.Cmd) {}

func prepare() (screen, error) { return screen{W: 1440, H: 900, Scale: 1}, nil }

func showWindow(view, func(), <-chan struct{}) (string, error) {
	return "", errors.New("not built yet")
}
