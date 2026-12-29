package groups

import "testing"

func TestMemoryLimit(t *testing.T) {
	for in, want := range map[string]uint64{"10GB": 10 << 30, "512mb": 512 << 20, "50%": 50 << 30} {
		if got, err := memoryLimit(in, 100<<30); err != nil || got != want {
			t.Errorf("%s: %d %v", in, got, err)
		}
	}
	for _, in := range []string{"10", "0%", "100%", "x%", "-1GB"} {
		if _, err := memoryLimit(in, 100<<30); err == nil {
			t.Errorf("%q was taken", in)
		}
	}
}
