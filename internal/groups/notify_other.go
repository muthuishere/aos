//go:build !windows

package groups

import (
	"errors"

	machine "github.com/muthuishere/aos/events"
	"github.com/muthuishere/aos/internal/cli"
)

func postNotification(title, body string, sound bool) error {
	err := machine.Notify(title, body, sound)
	if noNotifier != nil && errors.Is(err, noNotifier) {
		return &cli.ExitError{Code: 2, Message: "`notify`: " + err.Error()}
	}
	return err
}

func runNotifyHold(*cli.Ctx, []string) error { return errUnsupported }
