//go:build !darwin

package groups

import machine "github.com/muthuishere/aos/events"

func screenLocked() (bool, error) { return machine.Locked() }
