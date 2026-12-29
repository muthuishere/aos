package events

import "testing"

func TestParseLocked(t *testing.T) {
	for out, want := range map[string]bool{
		`"IOConsoleLocked" = No`:  false,
		`"IOConsoleLocked" = Yes`: true,
		`"IOConsoleLocked" = No
 "IOConsoleUsers" = ({"CGSSessionScreenIsLocked"=Yes,"kCGSSessionOnConsoleKey"=Yes})`: true,
	} {
		if got, err := parseLocked(out); err != nil || got != want {
			t.Errorf("%s: %v %v", out, got, err)
		}
	}
	if _, err := parseLocked("nothing"); err == nil {
		t.Error("no answer was read as one")
	}
}

func TestParseVMStat(t *testing.T) {
	out := "Mach Virtual Memory Statistics: (page size of 16384 bytes)\nPages free:   10.\nPages active: 5.\nPages inactive:  20.\nPages speculative:  2.\n"
	if n, err := parseVMStat(out); err != nil || n != 32*16384 {
		t.Errorf("%d %v", n, err)
	}
	if _, err := parseVMStat("?"); err == nil {
		t.Error("no answer was read as one")
	}
}
