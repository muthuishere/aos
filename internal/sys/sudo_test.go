package sys

import "testing"

func TestSudoUser(t *testing.T) {
	for _, tc := range []struct {
		euid     int
		uid, gid string
		wantUID  int
		wantGID  int
		ok       bool
	}{
		{0, "501", "20", 501, 20, true},
		{0, "501", "", 501, -1, true},
		{0, "", "", 0, 0, false},
		{0, "0", "0", 0, 0, false},
		{501, "501", "20", 0, 0, false}, // left over in a shell that is not root
	} {
		uid, gid, ok := sudoUser(tc.euid, tc.uid, tc.gid)
		if uid != tc.wantUID || gid != tc.wantGID || ok != tc.ok {
			t.Errorf("%+v: got %d %d %v", tc, uid, gid, ok)
		}
	}
}
