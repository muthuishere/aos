package sys

import (
	"os"
	"strconv"
)

// SudoUser is the person who ran aos with sudo; ok is false without sudo.
// macOS keeps their HOME under sudo, so anything aos creates there as root
// would be a file they can no longer change.
func SudoUser() (uid, gid int, ok bool) {
	return sudoUser(os.Geteuid(), os.Getenv("SUDO_UID"), os.Getenv("SUDO_GID"))
}

func sudoUser(euid int, uidText, gidText string) (uid, gid int, ok bool) {
	uid, err := strconv.Atoi(uidText)
	if err != nil || uid == 0 || euid != 0 {
		return 0, 0, false
	}
	gid, err = strconv.Atoi(gidText)
	if err != nil {
		gid = -1 // leave the group as it is
	}
	return uid, gid, true
}
