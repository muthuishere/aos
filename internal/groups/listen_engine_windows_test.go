package groups

import "testing"

// The slot table must agree with the indices `aos say` uses, which are known
// to work on real machines.
func TestSapiSlotsAgreeWithSay(t *testing.T) {
	for _, c := range []struct {
		iface, method string
		say           int
	}{
		{"ISpObjectToken", "GetStringValue", dkGetStringValue},
		{"ISpObjectToken", "OpenKey", dkOpenKey},
		{"ISpObjectTokenCategory", "SetId", catSetID},
		{"ISpObjectTokenCategory", "EnumTokens", catEnumTokens},
		{"IEnumSpObjectTokens", "Item", enumItem},
		{"IEnumSpObjectTokens", "GetCount", enumGetCount},
	} {
		if got := sapiSlot(c.iface, c.method); got != c.say {
			t.Errorf("%s::%s: table says %d, say_windows.go uses %d", c.iface, c.method, got, c.say)
		}
	}
}

// Needs a real Windows desktop; skipped where no recogniser is installed.
func TestSapiProbe(t *testing.T) {
	names, err := sapiProbe()
	if err != nil {
		t.Skip("no built-in recogniser here: ", err)
	}
	t.Log(names)
}
