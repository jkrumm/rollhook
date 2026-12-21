//go:build linux

package server

import (
	"fmt"
	"os"
	"syscall"
)

// hostPrivileges is the real thing. Since Go 1.16 the syscall package applies setgroups, setgid and setuid to every
// thread of the process (the binary is built without cgo).
func hostPrivileges() privileges {
	return privileges{
		geteuid: os.Geteuid,
		socketGID: func(path string) (int, error) {
			info, err := os.Stat(path)
			if err != nil {
				return 0, err
			}
			st, ok := info.Sys().(*syscall.Stat_t)
			if !ok {
				return 0, fmt.Errorf("no owner information for %s", path)
			}
			return int(st.Gid), nil
		},
		setgroups: syscall.Setgroups,
		setgid:    syscall.Setgid,
		setuid:    syscall.Setuid,
	}
}
