//go:build !darwin && !windows

package show

import (
	"errors"
	"os/exec"
)

const defaultPosition = "top-right"

func hideConsole(*exec.Cmd) {}

func prepare() (screen, error) {
	return screen{}, errors.New("windows that answer are for macOS and Windows")
}

func showWindow(view, func(), <-chan struct{}) (string, error) {
	return "", errors.New("windows that answer are for macOS and Windows")
}
