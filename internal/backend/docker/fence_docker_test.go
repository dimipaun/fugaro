//go:build docker

package docker

import (
	"context"
	"slices"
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
	// The fake's env is not the docker CLI's here: drop the values' names.
	for i := slices.Index(args, "-e"); i >= 0; i = slices.Index(args, "-e") {
		args = slices.Delete(args, i, i+2)
	}
	args[slices.Index(args, "--name")+1] += "-probe"
	testutil.Docker(t, append(append(args, fence.Namespaces()...), "true")...)
}
