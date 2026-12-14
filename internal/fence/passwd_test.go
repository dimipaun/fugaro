package fence

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestRewritePasswdHome pins the rewrite itself: the uid-0 line's home field
// becomes $HOME and every other line is left exactly as it was, so a fence's
// child finds its home where the run's is (#5289, R4).
func TestRewritePasswdHome(t *testing.T) {
	const data = "root:x:0:0:root:/root:/bin/bash\n" +
		"daemon:x:1:1:daemon:/usr/sbin:/usr/sbin/nologin\n" +
		"fugaro:x:1000:1000::/home/fugaro:/bin/sh\n"
	got, err := rewritePasswdHome([]byte(data), 0, "/home/fugaro")
	if err != nil {
		t.Fatalf("rewritePasswdHome: %v", err)
	}
	want := "root:x:0:0:root:/home/fugaro:/bin/bash\n" +
		"daemon:x:1:1:daemon:/usr/sbin:/usr/sbin/nologin\n" +
		"fugaro:x:1000:1000::/home/fugaro:/bin/sh\n"
	if string(got) != want {
		t.Errorf("rewritePasswdHome = %q, want %q", got, want)
	}
	// The uid is the third field, read as a whole: a uid 10 line is not uid 0,
	// and a gecos holding a colon does not shift the home field.
	const tricky = "one:x:10:10::/home/one:/bin/sh\nroot:x:0:0:root,,,:/root:/bin/bash\n"
	got, err = rewritePasswdHome([]byte(tricky), 0, "/run/home")
	if err != nil {
		t.Fatalf("rewritePasswdHome: %v", err)
	}
	want = "one:x:10:10::/home/one:/bin/sh\nroot:x:0:0:root,,,:/run/home:/bin/bash\n"
	if string(got) != want {
		t.Errorf("rewritePasswdHome = %q, want %q", got, want)
	}
}

// TestPasswdHomeIsOnTheRunUsersLine is F16: the home goes on the line of the
// run's uid, and uid 0's line is left alone.
func TestPasswdHomeIsOnTheRunUsersLine(t *testing.T) {
	const data = "root:x:0:0:root:/root:/bin/bash\nfugaro:x:1000:1000::/home/old:/bin/sh\n"
	got, err := rewritePasswdHome([]byte(data), 1000, "/home/fugaro")
	if err != nil {
		t.Fatalf("rewritePasswdHome: %v", err)
	}
	const want = "root:x:0:0:root:/root:/bin/bash\nfugaro:x:1000:1000::/home/fugaro:/bin/sh\n"
	if string(got) != want {
		t.Errorf("rewritePasswdHome = %q, want %q", got, want)
	}
}

// TestRewritePasswdLeavesItAlone is F17: a home the passwd cannot carry, and a
// file with no line for the uid, are refused by name — the entry warns with it and
// runs the child with the passwd it already has.
func TestRewritePasswdLeavesItAlone(t *testing.T) {
	const data = "root:x:0:0:root:/root:/bin/bash\n"
	for _, tc := range []struct {
		name string
		home string
	}{
		{"unset", ""},
		{"relative", "home/fugaro"},
		{"a colon", "/a:b"},
		{"a newline", "/a\nb"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := rewritePasswdHome([]byte(data), 0, tc.home)
			if err == nil {
				t.Fatalf("rewritePasswdHome(%q) accepted a home a passwd line cannot carry: %q", tc.home, got)
			}
			if got != nil {
				t.Errorf("rewritePasswdHome(%q) = %q with the error, want no rewrite", tc.home, got)
			}
		})
	}
	got, err := rewritePasswdHome([]byte("daemon:x:1:1:daemon:/usr/sbin:/usr/sbin/nologin\n"), 0, "/home/fugaro")
	if err == nil || got != nil {
		t.Errorf("rewritePasswdHome with no line for the uid = %q, %v; want it refused", got, err)
	}
}

// passwdLogEnv names the file the child of the bind test writes the uid-0
// home it reads inside the fence to.
const passwdLogEnv = "FUGARO_TEST_FENCE_PASSWD_LOG"

// TestPasswdProbe is that child: it reads /etc/passwd, the file getent passwd
// and every passwd reader consult, and writes its own uid's home down.
func TestPasswdProbe(t *testing.T) {
	path := os.Getenv(passwdLogEnv)
	if path == "" {
		t.Skip("started only as a child of the fence's passwd test")
	}
	data, err := os.ReadFile("/etc/passwd")
	if err != nil {
		t.Fatal(err)
	}
	home := ""
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.SplitN(line, ":", 7)
		if len(fields) >= 7 && fields[2] == strconv.Itoa(os.Getuid()) {
			home = fields[5]
			break
		}
	}
	if err := os.WriteFile(path, []byte(home), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestPasswdBindInFence is R4's measurement: under every fence the entry
// starts, KeepNetwork included, the child reads $HOME as its own uid's home. The
// last case is F17 at the entry: with $HOME unset the fence still runs the
// child, warns once, and leaves the passwd it has.
func TestPasswdBindInFence(t *testing.T) {
	skipWithoutFence(t)
	orig := passwdHomeOf(t, os.Getuid())
	const home = "/home/fugaro"
	for _, tc := range []struct {
		name string
		opts Options
		home string
		want string
		warn bool
	}{
		{"the fence", Options{}, home, home, false},
		{"a fence that keeps the network", Options{KeepNetwork: true}, home, home, false},
		{"an unset home", Options{}, "", orig, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := filepath.Join(t.TempDir(), "passwd")
			child := entryArgvFor(t, tc.opts, []string{"--", os.Args[0], "-test.run=^TestPasswdProbe$"})
			ns := fenceNamespaces(t, tc.opts)
			extra := []string{passwdLogEnv + "=" + log, "HOME=" + tc.home}
			code, stderr := runEntryNS(t, ns, child, os.Getenv("PATH"), filepath.Join(t.TempDir(), "none"), extra)
			if code != 0 {
				t.Fatalf("the entry exited %d, want the probe's own 0: %s", code, stderr)
			}
			if got := strings.TrimSpace(readLog(t, log)); got != tc.want {
				t.Errorf("inside the fence the run user's passwd home is %q, want %q", got, tc.want)
			}
			// The warning is the entry's alone: one line on stderr, and the
			// child ran all the same.
			warned := strings.TrimSpace(stderr)
			if tc.warn != (warned != "") {
				t.Errorf("the entry's stderr is %q, want a warning: %v", stderr, tc.warn)
			}
			if strings.Contains(warned, "\n") {
				t.Errorf("the entry's warning is more than one line: %q", warned)
			}
		})
	}
}

// passwdHomeOf is the home /etc/passwd gives uid; the test is skipped where
// the machine's passwd has no line for it, which is a machine the fence's
// rewrite would also leave alone.
func passwdHomeOf(t *testing.T, uid int) string {
	t.Helper()
	data, err := os.ReadFile("/etc/passwd")
	if err != nil {
		t.Skipf("no passwd file: %v", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.SplitN(line, ":", 7)
		if len(fields) >= 7 && fields[2] == strconv.Itoa(uid) {
			return fields[5]
		}
	}
	t.Skipf("passwd has no line for uid %d", uid)
	return ""
}
