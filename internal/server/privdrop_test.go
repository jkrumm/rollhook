package server

import (
	"errors"
	"reflect"
	"testing"
)

// fakeHost records the calls of dropPrivilegesWith in order.
type fakeHost struct {
	euid  int
	gid   int
	gidOK bool
	fail  string
	calls []string
}

func (f *fakeHost) privileges() privileges {
	step := func(name string) error {
		f.calls = append(f.calls, name)
		if f.fail == name {
			return errors.New("operation not permitted")
		}
		return nil
	}
	return privileges{
		geteuid: func() int { return f.euid },
		socketGID: func(path string) (int, error) {
			f.calls = append(f.calls, "stat "+path)
			if !f.gidOK {
				return 0, errors.New("no such file")
			}
			return f.gid, nil
		},
		setgroups: func(gids []int) error { return step("setgroups") },
		setgid:    func(int) error { return step("setgid") },
		setuid:    func(int) error { return step("setuid") },
	}
}

func TestDropPrivilegesNotRootChangesNothing(t *testing.T) {
	f := &fakeHost{euid: 999, gidOK: true}
	if err := dropPrivilegesWith(f.privileges(), ""); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 0 {
		t.Fatalf("calls = %v, want none", f.calls)
	}
}

func TestDropPrivilegesRootTakesTheSocketGroup(t *testing.T) {
	for host, socket := range map[string]string{
		"":                               "/var/run/docker.sock",
		"unix:///run/user/1/docker.sock": "/run/user/1/docker.sock",
	} {
		f := &fakeHost{euid: 0, gid: 988, gidOK: true}
		if err := dropPrivilegesWith(f.privileges(), host); err != nil {
			t.Fatal(err)
		}
		want := []string{"stat " + socket, "setgroups", "setgid", "setuid"}
		if !reflect.DeepEqual(f.calls, want) {
			t.Fatalf("DOCKER_HOST=%q: calls = %v, want %v", host, f.calls, want)
		}
	}
}

func TestDropPrivilegesPassesTheIDs(t *testing.T) {
	var groups []int
	var gid, uid int
	p := privileges{
		geteuid:   func() int { return 0 },
		socketGID: func(string) (int, error) { return 988, nil },
		setgroups: func(g []int) error { groups = g; return nil },
		setgid:    func(g int) error { gid = g; return nil },
		setuid:    func(u int) error { uid = u; return nil },
	}
	if err := dropPrivilegesWith(p, ""); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(groups, []int{988}) || gid != 999 || uid != 999 {
		t.Fatalf("groups=%v gid=%d uid=%d, want [988] 999 999", groups, gid, uid)
	}
}

func TestDropPrivilegesWithoutASocketFileHasNoGroup(t *testing.T) {
	for _, host := range []string{"tcp://socket-proxy:2375", "ssh://host", "unix://"} {
		f := &fakeHost{euid: 0, gidOK: true}
		if err := dropPrivilegesWith(f.privileges(), host); err != nil {
			t.Fatal(err)
		}
		want := []string{"setgroups", "setgid", "setuid"}
		if !reflect.DeepEqual(f.calls, want) {
			t.Fatalf("DOCKER_HOST=%q: calls = %v, want %v", host, f.calls, want)
		}
	}
}

func TestDropPrivilegesMissingSocketStillDrops(t *testing.T) {
	f := &fakeHost{euid: 0, gidOK: false}
	if err := dropPrivilegesWith(f.privileges(), ""); err != nil {
		t.Fatal(err)
	}
	want := []string{"stat /var/run/docker.sock", "setgroups", "setgid", "setuid"}
	if !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls = %v, want %v", f.calls, want)
	}
}

func TestDropPrivilegesFailureIsAnErrorAndStopsTheSequence(t *testing.T) {
	for _, fail := range []string{"setgroups", "setgid", "setuid"} {
		f := &fakeHost{euid: 0, gid: 988, gidOK: true, fail: fail}
		err := dropPrivilegesWith(f.privileges(), "")
		if err == nil {
			t.Fatalf("%s failing: no error, the server would keep running as root", fail)
		}
		if last := f.calls[len(f.calls)-1]; last != fail {
			t.Fatalf("%s failing: last call %q, the sequence went on", fail, last)
		}
	}
}
