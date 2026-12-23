//go:build docker

package docker

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/fence"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// fence.Probe's own command, in the base image, under exactly the launch's flags
// (F5; Check 1420 settles them).
func TestFenceProbeUnderDocker(t *testing.T) {
	img := testutil.BaseImageOf(t, "base")
	f := &fakeDocker{}
	if _, err := newBackend(f).Launch(context.Background(), launchSpec()); err != nil {
		t.Fatal(err)
	}
	args := slices.DeleteFunc(slices.Clone(f.calls[0]), func(a string) bool { return a == "-d" })
	args[slices.Index(args, "--platform")+1] = testutil.DockerPlatform(t)
	args[len(args)-1] = img
	// The launch removed its copy of the profile.
	profile := filepath.Join(t.TempDir(), "seccomp.json")
	if err := os.WriteFile(profile, f.profile, 0o600); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(args, func(a string) bool { return strings.HasPrefix(a, "seccomp=") })
	args[i] = "seccomp=" + profile
	// The fake's env is not the docker CLI's here: drop the values' names.
	for i := slices.Index(args, "-e"); i >= 0; i = slices.Index(args, "-e") {
		args = slices.Delete(args, i, i+2)
	}
	args[slices.Index(args, "--name")+1] += "-probe"
	// The probe, then the real entry: loopback, passwd bind and nested user
	// namespace.
	args = append(args, fence.Namespaces()...)
	testutil.Docker(t, append(args, "fugaro", fence.EntryArg, "--", "true")...)
}
