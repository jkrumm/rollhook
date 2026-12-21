package server

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
)

const (
	// unprivilegedID is the uid and gid the server runs as: the user of the image's files (/data, /tmp, /app).
	unprivilegedID = 999
	// defaultDockerSocket is where the Docker client looks when DOCKER_HOST is unset.
	defaultDockerSocket = "/var/run/docker.sock"
)

// privileges is what dropPrivileges asks of the operating system, so a test can record the calls.
type privileges struct {
	geteuid   func() int
	socketGID func(path string) (int, error)
	setgroups func(gids []int) error
	setgid    func(gid int) error
	setuid    func(uid int) error
}

// dropPrivileges is the first thing "rollhook serve" does. The image starts as root so that the server can read the
// group of the Docker socket itself, instead of the operator putting its id in compose (group_add and DOCKER_GID).
// Started as uid 0 it makes that group the only supplementary group, sets gid and uid to 999 and only then returns;
// a failure is an error, so the server never keeps running as root. Started as any other user (user: in compose) it
// changes nothing.
func dropPrivileges() error {
	return dropPrivilegesWith(hostPrivileges(), os.Getenv("DOCKER_HOST"))
}

func dropPrivilegesWith(p privileges, dockerHost string) error {
	if p.geteuid() != 0 {
		return nil
	}
	groups := []int{}
	socket, unix := dockerSocketPath(dockerHost)
	if unix {
		gid, err := p.socketGID(socket)
		if err != nil {
			// The daemon is not reachable, and /ready says so; that is no reason to keep root.
			slog.Warn("docker socket not found, dropping privileges without its group", "socket", socket, "err", err)
		} else {
			groups = append(groups, gid)
		}
	}
	// The order matters: setuid first would take away the right to change the groups.
	if err := p.setgroups(groups); err != nil {
		return fmt.Errorf("drop privileges: set groups %v: %w", groups, err)
	}
	if err := p.setgid(unprivilegedID); err != nil {
		return fmt.Errorf("drop privileges: set gid %d: %w", unprivilegedID, err)
	}
	if err := p.setuid(unprivilegedID); err != nil {
		return fmt.Errorf("drop privileges: set uid %d: %w", unprivilegedID, err)
	}
	slog.Info("dropped root privileges", "uid", unprivilegedID, "gid", unprivilegedID, "groups", groups)
	return nil
}

// dockerSocketPath is the unix socket DOCKER_HOST names ("unix:///path", unset means the default socket). Any other
// endpoint (tcp, ssh) has no socket file whose group could be read.
func dockerSocketPath(dockerHost string) (string, bool) {
	if dockerHost == "" {
		return defaultDockerSocket, true
	}
	path, ok := strings.CutPrefix(dockerHost, "unix://")
	return path, ok && path != ""
}
