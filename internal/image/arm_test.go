package image

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var (
	armX86 = "sha256:" + strings.Repeat("a", 64)
	armARM = "sha256:" + strings.Repeat("b", 64)
	armNew = "sha256:" + strings.Repeat("c", 64)
)

const armImage = "us-east5-docker.pkg.dev/p/r/catalog-go"

type armFake struct {
	calls  []string
	amd64  []string // what each AMD64Digest read answers, the last repeating
	passed bool

	cloneMode os.FileMode // clone.sh as the clone build saw it
	credMode  os.FileMode
}

func (f *armFake) run(_ context.Context, c Cmd) error {
	args := strings.Join(c.Args, " ")
	f.calls = append(f.calls, args)
	if strings.Contains(args, "--target checkout") {
		info, err := os.Stat(filepath.Join(c.Args[len(c.Args)-1], "clone.sh"))
		if err != nil {
			return err
		}
		f.cloneMode = info.Mode().Perm()
		for _, a := range c.Args {
			if src, ok := strings.CutPrefix(a, "id=git-credentials,src="); ok {
				cred, err := os.Stat(src)
				if err != nil {
					return err
				}
				f.credMode = cred.Mode().Perm()
			}
		}
	}
	if strings.HasSuffix(args, "image selftest") {
		rep := Report{Passed: f.passed}
		for _, n := range rootCheckNames {
			rep.Checks = append(rep.Checks, Check{Name: n, OK: true})
		}
		return json.NewEncoder(c.Stdout).Encode(rep)
	}
	return nil
}

func (f *armFake) Digest(context.Context, string) (string, error) { return armARM, nil }

func (f *armFake) AMD64Digest(context.Context, string) (string, error) {
	d := f.amd64[0]
	if len(f.amd64) > 1 {
		f.amd64 = f.amd64[1:]
	}
	return d, nil
}

func (f *armFake) publish(recorded string) error {
	return ArmBuild{
		Image: armImage, Amd64: armX86, Base: "base", RepoURL: "https://github.com/a/b.git",
		Log: io.Discard, Run: f.run, Registry: f,
		Recorded: func(context.Context) (string, error) { return recorded, nil },
	}.Publish(context.Background())
}

func (f *armFake) latestWrites() []string {
	var out []string
	for _, c := range f.calls {
		if strings.Contains(c, "imagetools create") && strings.Contains(c, "--tag "+armImage+":latest ") {
			out = append(out, c)
		}
	}
	return out
}

func TestArmHalfKeepsRecordedDigest(t *testing.T) {
	f := &armFake{amd64: []string{armX86}, passed: true}
	if err := f.publish(armX86); err != nil {
		t.Fatal(err)
	}
	want := []string{"buildx imagetools create --tag " + armImage + ":latest " + armImage + "@" + armX86 + " " + armImage + "@" + armARM}
	if got := f.latestWrites(); !slices.Equal(got, want) {
		t.Fatalf("latest writes %q, want %q", got, want)
	}
}

func TestArmHalfTagsChildren(t *testing.T) {
	f := &armFake{amd64: []string{armX86}, passed: true}
	if err := f.publish(armX86); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(f.calls, "\n")
	for _, want := range []string{"push " + armImage + ":latest-arm64", "--tag " + armImage + ":latest-amd64 --prefer-index=false " + armImage + "@" + armX86} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in\n%s", want, all)
		}
	}
}

func TestArmHalfSkipsWhenLatestMoved(t *testing.T) {
	f := &armFake{amd64: []string{armNew}, passed: true}
	if err := f.publish(armX86); err == nil || len(f.latestWrites()) != 0 {
		t.Fatalf("err %v, latest writes %q", err, f.latestWrites())
	}
}

func TestArmHalfRestoresOnRace(t *testing.T) {
	// A build recorded a newer image, and our index overwrote its promotion.
	f := &armFake{amd64: []string{armX86}, passed: true}
	err := f.publish(armNew)
	w := f.latestWrites()
	if err == nil || len(w) != 2 || !strings.HasSuffix(w[1], "--tag "+armImage+":latest --prefer-index=false "+armImage+"@"+armNew) {
		t.Fatalf("err %v, latest writes %q", err, w)
	}
	// Somebody wrote latest after us: it is left alone.
	f = &armFake{amd64: []string{armX86, armNew}, passed: true}
	if err := f.publish(armX86); err != nil || len(f.latestWrites()) != 1 {
		t.Fatalf("err %v, latest writes %q", err, f.latestWrites())
	}
}

func TestArmHalfSmokeFailureSkips(t *testing.T) {
	f := &armFake{amd64: []string{armX86}}
	if err := f.publish(armX86); err == nil {
		t.Fatal("published an image that failed its smoke test")
	}
	if all := strings.Join(f.calls, "\n"); strings.Contains(all, "push ") || strings.Contains(all, "imagetools") {
		t.Fatalf("pushed or tagged:\n%s", all)
	}
}

// The clone step runs as user 1000 and COPY leaves the file root's (#7076).
func TestArmHalfCloneScriptIsReadable(t *testing.T) {
	f := &armFake{amd64: []string{armX86}, passed: true}
	if err := f.publish(armX86); err != nil {
		t.Fatal(err)
	}
	if f.cloneMode&0o004 == 0 {
		t.Fatalf("clone.sh mode %o", f.cloneMode)
	}
	if f.credMode != 0o600 {
		t.Fatalf("credential mode %o", f.credMode)
	}
}
