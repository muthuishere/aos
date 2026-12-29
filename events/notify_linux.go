package events

import "errors"

// notify uses notify-send (libnotify), else the freedesktop notification service over D-Bus directly.
// The desktop's own notification sound applies.
func notify(title, body string, _ bool) error {
	if has("notify-send") {
		_, err := output("notify-send", notifySendArgs(title, body)...)
		return err
	}
	if has("gdbus") {
		_, err := output("gdbus", "call", "--session",
			"--dest=org.freedesktop.Notifications", "--object-path=/org/freedesktop/Notifications",
			"--method=org.freedesktop.Notifications.Notify",
			"aos", "0", "", title, body, "[]", "{}", "-1")
		return err
	}
	return ErrNoNotifier
}

// ErrNoNotifier says that this machine has nothing to post a notification with.
var ErrNoNotifier = errors.New("a notification needs notify-send (libnotify) or gdbus; install libnotify-bin")
