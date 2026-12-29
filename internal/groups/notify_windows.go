package groups

import (
	"os"
	"os/exec"

	machine "github.com/muthuishere/aos/events"
	"github.com/muthuishere/aos/internal/cli"
)

// postNotification starts a detached aos (`notify hold`) that owns the notification while it shows, so
// `notify` returns at once.
func postNotification(title, body string, sound bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	args := []string{"notify", "hold", title, body}
	if sound {
		args = append(args, "--sound")
	}
	cmd := exec.Command(exe, args...)
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func runNotifyHold(_ *cli.Ctx, args []string) error {
	set, err := parseArgs(args)
	if err != nil {
		return err
	}
	title, body := "", ""
	if len(set.Rest) > 0 {
		title = set.Rest[0]
	}
	if len(set.Rest) > 1 {
		body = set.Rest[1]
	}
	return machine.Notify(title, body, set.Has("sound"))
}
