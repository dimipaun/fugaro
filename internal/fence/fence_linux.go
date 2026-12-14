//go:build linux

package fence

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// loopbackUp brings this namespace's loopback up. A fresh network namespace has
// one and it is down, so nothing a child binds to 127.0.0.1 — the entry's
// services above all — answers until it is up.
func loopbackUp() error {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("fence: loopback: %w", err)
	}
	defer unix.Close(fd)
	ifr, err := unix.NewIfreq("lo")
	if err != nil {
		return fmt.Errorf("fence: loopback: %w", err)
	}
	if err := unix.IoctlIfreq(fd, unix.SIOCGIFFLAGS, ifr); err != nil {
		return fmt.Errorf("fence: loopback: %w", err)
	}
	ifr.SetUint16(ifr.Uint16() | unix.IFF_UP)
	if err := unix.IoctlIfreq(fd, unix.SIOCSIFFLAGS, ifr); err != nil {
		return fmt.Errorf("fence: bringing loopback up: %w", err)
	}
	return nil
}

// runIDs are the runner's own uid and gid, which `unshare -r` mapped to 0 in
// this namespace.
type runIDs struct{ uid, gid int }

// realIDs reads them off the second column of this namespace's own id maps.
func realIDs() (runIDs, error) {
	uid, err := mappedHostID("/proc/self/uid_map")
	if err != nil {
		return runIDs{}, err
	}
	gid, err := mappedHostID("/proc/self/gid_map")
	if err != nil {
		return runIDs{}, err
	}
	return runIDs{uid, gid}, nil
}

func mappedHostID(path string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("fence: %w", err)
	}
	fields := strings.Fields(string(data))
	if len(fields) < 3 {
		return 0, fmt.Errorf("fence: %s is not an id map: %q", path, data)
	}
	id, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0, fmt.Errorf("fence: %s: %w", path, err)
	}
	return id, nil
}

// nestedUser puts a child in a user namespace of its own that maps the run's
// uid and gid back to this namespace's 0, with setgroups denied: the child
// keeps every other namespace of the fence and holds no capability in them.
func nestedUser(ids runIDs) *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		Cloneflags:                 syscall.CLONE_NEWUSER,
		UidMappings:                []syscall.SysProcIDMap{{ContainerID: ids.uid, HostID: 0, Size: 1}},
		GidMappings:                []syscall.SysProcIDMap{{ContainerID: ids.gid, HostID: 0, Size: 1}},
		GidMappingsEnableSetgroups: false,
	}
}
