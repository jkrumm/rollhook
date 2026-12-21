//go:build !linux

package server

// hostPrivileges has nothing to drop: the image, and so the start as root, is Linux. The client verbs run on a
// developer machine, where "rollhook serve" keeps the user that started it.
func hostPrivileges() privileges {
	return privileges{geteuid: func() int { return -1 }}
}
