package cli

//fugaro:labels sharedcfg

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

const guardKey = "secret_rotation_days: 30\n"

// guardRig is a machine that published the moved key, then a teammate's
// publishes, each by the named release, that lack it.
func guardRig(t *testing.T, writers ...string) (*pubRig, *bytes.Buffer) {
	t.Helper()
	r := bytesRig(t, projProjectKeys+guardKey)
	r.mustPublish()
	by := map[int64]string{}
	for _, w := range writers {
		r.put(strings.Replace(projProjectKeys, "region: us-east5", "region: us-east5\n", 1) + "# " + w + "\n")
		_, gen := r.object()
		by[gen] = w
	}
	stubWriters(t, by, nil)
	return r, &bytes.Buffer{}
}

func stubWriters(t *testing.T, by map[int64]string, err error) {
	old := projectVersions
	projectVersions = func(ctx context.Context, b *blobx.Bucket) ([]blobx.Generation, error) {
		if err != nil {
			return nil, err
		}
		vs, lerr := old(ctx, b)
		for i := range vs {
			vs[i].Metadata = map[string]string{"fugaro-version": by[vs[i].Generation]}
		}
		return vs, lerr
	}
	t.Cleanup(func() { projectVersions = old })
}

// publishChange publishes a change of this machine's own, so the merge runs.
func publishChange(t *testing.T, r *pubRig, warn *bytes.Buffer) []byte {
	t.Helper()
	r.edit("max_parallel: 20", "max_parallel: 25")
	if _, err := r.publish(projectPublishOptions{Warn: func(m string) { warn.WriteString(m + "\n") }}); err != nil {
		t.Fatal(err)
	}
	obj, _ := r.object()
	return obj
}

// TestOldWriterDeletionKept: a release before the move dropped the key as
// personal; the merge keeps it and names the key and the writer (R12).
func TestOldWriterDeletionKept(t *testing.T) {
	r, warn := guardRig(t, "0.44.0")
	if obj := publishChange(t, r, warn); !strings.Contains(string(obj), guardKey) {
		t.Errorf("the key was deleted:\n%s", obj)
	}
	if !strings.Contains(warn.String(), "kept secret_rotation_days: Fugaro 0.44.0 published without it") {
		t.Errorf("warn = %q", warn)
	}
}

func TestUnknownWriterDeletionKept(t *testing.T) {
	r, warn := guardRig(t, "")
	if obj := publishChange(t, r, warn); !strings.Contains(string(obj), guardKey) || !strings.Contains(warn.String(), "an unknown Fugaro") {
		t.Errorf("warn = %q:\n%s", warn, obj)
	}
}

func TestDevWriterDeletionKept(t *testing.T) {
	r, warn := guardRig(t, "dev")
	if obj := publishChange(t, r, warn); !strings.Contains(string(obj), guardKey) {
		t.Errorf("the key was deleted:\n%s", obj)
	}
}

// TestPostMoveDeletionStands: a release at or after the move meant it.
func TestPostMoveDeletionStands(t *testing.T) {
	r, warn := guardRig(t, moveRelease)
	if obj := publishChange(t, r, warn); strings.Contains(string(obj), "secret_rotation_days") || warn.Len() > 0 {
		t.Errorf("warn = %q:\n%s", warn, obj)
	}
}

// TestPostMoveDeletionStandsAfterOldPublish: only the first generation after
// the base that lacks the key is judged.
func TestPostMoveDeletionStandsAfterOldPublish(t *testing.T) {
	r, warn := guardRig(t, "0.46.1", "0.44.0")
	if obj := publishChange(t, r, warn); strings.Contains(string(obj), "secret_rotation_days") {
		t.Errorf("the deletion did not stand:\n%s", obj)
	}
}

func TestGuardKeepsOursWhenListFails(t *testing.T) {
	r, warn := guardRig(t, moveRelease)
	stubWriters(t, nil, errors.New("permission denied"))
	if obj := publishChange(t, r, warn); !strings.Contains(string(obj), guardKey) {
		t.Errorf("the key was deleted:\n%s", obj)
	}
	if !strings.Contains(warn.String(), "kept secret_rotation_days: the project config's versions could not be listed") {
		t.Errorf("warn = %q", warn)
	}
}

// TestOldWriterDeletionKeptOnPull: a pull with no change of this machine's
// keeps the key in the file too.
func TestOldWriterDeletionKeptOnPull(t *testing.T) {
	r, _ := guardRig(t, "0.44.0")
	out, errOut, err := execute(t, "config", "pull")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(r.projectBytes()), guardKey) {
		t.Errorf("the pull deleted the key:\n%s", r.projectBytes())
	}
	if !strings.Contains(errOut, "kept secret_rotation_days") {
		t.Errorf("stderr = %q", errOut)
	}
	if want := "the next publish sends:\n  secret_rotation_days: added 30\n"; !strings.Contains(out, want) {
		t.Errorf("the pull does not list the kept key:\n%s", out)
	}
}

// TestFirstSharedValueTheirsWins: a moved key the base lacks, held with two
// values, takes the published one and lists this machine's, never a conflict.
func TestFirstSharedValueTheirsWins(t *testing.T) {
	r := bytesRig(t, projProjectKeys+guardKey)
	r.mustPublish()
	r.put(projProjectKeys + "secret_rotation_days: 60\n")
	r.edit("secret_rotation_days: 30", "secret_rotation_days: 45")
	var out bytes.Buffer
	if _, err := r.publish(projectPublishOptions{Out: &out}); err == nil {
		t.Fatal("a key the base held is an ordinary conflict")
	}
	r = bytesRig(t, projProjectKeys)
	r.mustPublish()
	r.put(projProjectKeys + "secret_rotation_days: 60\n")
	r.edit("max_parallel: 20", "max_parallel: 20\nsecret_rotation_days: 45")
	out.Reset()
	if _, err := r.publish(projectPublishOptions{Out: &out}); err != nil {
		t.Fatal(err)
	}
	if obj, _ := r.object(); !strings.Contains(string(obj), "secret_rotation_days: 60") {
		t.Errorf("published:\n%s", obj)
	}
	if !strings.Contains(out.String(), "kept the published secret_rotation_days; this machine's 45 was not published") {
		t.Errorf("out = %q", out.String())
	}
}

const (
	intakeOurs   = "intake:\n    url: https://fugaro-intake-ours.run.app\n"
	intakeTheirs = "intake:\n    url: https://fugaro-intake-theirs.run.app\n"
)

// TestConvergeKeysResolveOursOnlyWhenRead: a converge that read the intake
// from the cloud this run publishes its own; one that did not stops on the
// conflict (R5).
func TestConvergeKeysResolveOursOnlyWhenRead(t *testing.T) {
	for _, read := range []bool{false, true} {
		r := bytesRig(t, projProjectKeys+"intake:\n    url: https://fugaro-intake-base.run.app\n")
		r.mustPublish()
		r.put(projProjectKeys + intakeTheirs)
		r.edit("fugaro-intake-base", "fugaro-intake-ours")
		o := projectPublishOptions{}
		if read {
			o.ConvergeRead = map[string]bool{"intake": true}
		}
		_, err := r.publish(o)
		obj, _ := r.object()
		switch {
		case read && (err != nil || !strings.Contains(string(obj), "fugaro-intake-ours")):
			t.Errorf("read: %v\n%s", err, obj)
		case !read && !errors.As(err, new(*projectConflictError)):
			t.Errorf("not read: want a conflict, got %v", err)
		}
	}
}

// TestFreshConvergeKeyBeatsFirstPublish: R5 wins over R15 for a key the
// converge read this run.
func TestFreshConvergeKeyBeatsFirstPublish(t *testing.T) {
	r := bytesRig(t, projProjectKeys)
	r.mustPublish()
	r.put(projProjectKeys + intakeTheirs)
	r.edit("max_parallel: 20", "max_parallel: 20\n"+strings.TrimSuffix(intakeOurs, "\n"))
	if _, err := r.publish(projectPublishOptions{ConvergeRead: map[string]bool{"intake": true}}); err != nil {
		t.Fatal(err)
	}
	if obj, _ := r.object(); !strings.Contains(string(obj), "fugaro-intake-ours") {
		t.Errorf("published:\n%s", obj)
	}
}

// TestInitMarksTheKeysItReadFromTheCloud: the converge's publish resolves to
// ours exactly the keys this run set from the installation's own record (R5).
func TestInitMarksTheKeysItReadFromTheCloud(t *testing.T) {
	r := &initRun{o: &initOptions{planOnly: true}, w: &strings.Builder{},
		in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd()}
	lc, err := newProjectConfig("aurora", "proj-1234", "us-east5")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "aurora.yaml")
	if err := r.writeConfig(t.Context(), lc, infra.InstallationSpec{StateBucket: "fugaro-state-proj-1234"},
		infra.InstallationOutputs{}, path, nil, true); err != nil {
		t.Fatal(err)
	}
	if want := map[string]bool{"credentials_service": true, "intake": true}; !maps.Equal(r.convergeRead, want) {
		t.Errorf("after the config write: %v, want %v", r.convergeRead, want)
	}
	if _, err := r.writeRecordedLocations(&localcfg.Locations{}, path); err != nil {
		t.Fatal(err)
	}
	if !r.convergeRead["locations"] || len(r.convergeRead) != 3 {
		t.Errorf("after the locations write: %v, want locations added", r.convergeRead)
	}
}

// TestGuardAloneStillPublishes: a key the guard keeps is a change to the
// bucket even when this machine changed nothing else, so the publish writes
// it rather than recording the bucket's generation as already holding it.
func TestGuardAloneStillPublishes(t *testing.T) {
	r, warn := guardRig(t, "0.44.0")
	_, before := r.object()
	res, err := r.publish(projectPublishOptions{Warn: func(m string) { warn.WriteString(m + "\n") }})
	if err != nil {
		t.Fatal(err)
	}
	if obj, gen := r.object(); !res.Written || gen == before || !strings.Contains(string(obj), guardKey) {
		t.Errorf("written=%v, generation %d (was %d):\n%s", res.Written, gen, before, obj)
	}
}
