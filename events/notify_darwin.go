package events

import "strings"

func notify(title, body string, sound bool) error {
	_, err := output("osascript", "-e", notifyScript(title, body, sound))
	return err
}

// notifyScript is the AppleScript that posts the notification on macOS.
func notifyScript(title, body string, sound bool) string {
	script := "display notification " + appleString(body) + " with title " + appleString(title)
	if sound {
		script += ` sound name "default"`
	}
	return script
}

func appleString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
