//go:build linux

package fence

import (
	"fmt"
	"net"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// hostsPath is the file every name resolver inside the fence consults first.
const hostsPath = "/etc/hosts"

// startEgress gives a fence's own network namespace the allowed hosts: it
// bind-mounts a copy of /etc/hosts mapping each to 127.1.0.N, and listens on
// 127.1.0.N:<port> for every declared port, relaying each accepted connection
// to the runner's socket (R3). It is the fence's side only: the runner's
// listener on the far side of the socket is what enforces the list, so a
// fenced process that writes straight to the socket gets nothing extra (F9).
//
// A bind that fails fails the fence: a fence that cannot resolve the hosts the
// owner listed would send every fenced command into the resolution failure this
// exists to fix, and one line naming the cause is better than that.
func startEgress(dir string, list []string, socket string) error {
	hosts := planEgress(list)
	if len(hosts) == 0 {
		return nil
	}
	if err := bindEgressHosts(dir, hosts); err != nil {
		return err
	}
	for _, h := range hosts {
		for _, port := range h.ports {
			addr := net.JoinHostPort(h.addr, port)
			ln, err := net.Listen("tcp", addr)
			if err != nil {
				return fmt.Errorf("fence: egress: listening on %s: %w", addr, err)
			}
			go acceptEgress(ln, socket, h.host+":"+port)
		}
	}
	return nil
}

// bindEgressHosts writes a copy of /etc/hosts with the egress mapping appended
// and bind-mounts it over the original, so the child's resolver finds each
// allowed host on the fence's loopback (R3). The copy lives in dir, the fence's
// own temporary directory, for the fence's life.
func bindEgressHosts(dir string, hosts []egressHost) error {
	data, err := os.ReadFile(hostsPath)
	if err != nil {
		return fmt.Errorf("fence: hosts: %w", err)
	}
	copy := filepath.Join(dir, "hosts")
	if err := os.WriteFile(copy, egressHostsFile(data, hosts), 0o644); err != nil {
		return fmt.Errorf("fence: hosts: %w", err)
	}
	if err := unix.Mount(copy, hostsPath, "", unix.MS_BIND, ""); err != nil {
		return fmt.Errorf("fence: hosts: %w", err)
	}
	return nil
}

// acceptEgress relays every connection the fence's listener accepts to the
// runner's socket, tagged with the target it stands for. The listener lives
// for the entry's life, which is the child's: the entry is the namespace's
// init and does not return until the child does.
func acceptEgress(ln net.Listener, socket, target string) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			_ = relayConn(conn, socket, target)
		}()
	}
}
