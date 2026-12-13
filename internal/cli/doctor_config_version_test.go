package cli

//fugaro:labels doctor,update,validate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/versionstamp"
)

// doctor_config_version_test.go is CV2's tests (D3423): the deprecation notice
// all three surfaces print for a fugaro.yaml written at a version inside its
// window — `doctor`'s row, `fugaro update`'s line, and `validate`'s warning.
//
// The table is CV1's own (config.SupportedVersions), and this release opens
// version 1's window in it (T7, R8): a version-1 file earns the notice, and a
// version-2 one does not. The notice waits for the installation (R7): it prints
// only once the required-CLI stamp has reached the release that opened the
// window, which stampAnswers drives without a database.

// v1Deprecation is the release this release's table records as the one that
// opened version 1's window, read once so every assertion names the same
// release the notice waits for.
func v1Deprecation() string {
	v, _ := deprecatedVersion(1)
	return v.DeprecatedIn
}

// v1Notice is the one line all three surfaces print for a version-1 file.
func v1Notice() string {
	v, _ := deprecatedVersion(1)
	return configVersionNotice(v)
}

// stampAnswers points the notice's stamp seam at one answer, so a test drives
// the gate (R7) with no database: the reader the notice builds — for any
// surface — returns exactly this.
func stampAnswers(t *testing.T, min string) {
	t.Helper()
	was := newStampSource
	newStampSource = func(versionstamp.Options) versionstamp.Source { return fixedStamp{min: min} }
	t.Cleanup(func() { newStampSource = was })
}

// fixedStamp is one answered stamp: found at min, from the database.
type fixedStamp struct{ min string }

func (s fixedStamp) Required(context.Context, versionstamp.Query) (versionstamp.Result, error) {
	return versionstamp.Result{Found: true, Origin: versionstamp.OriginDatabase,
		Stamp: versionstamp.Stamp{Schema: versionstamp.SchemaVersion, Min: s.min}}, nil
}

// v2File is the same repository written at version 2: refreshYAML with the
// version bumped and its commands as lists, which is what a repository's own
// conversion writes. It is derived rather than written out because a
// version-2 file must not name the retired key (internal/config's RA25 sweep),
// and refreshYAML's own line is already the one allow-listed fixture of a
// repository still writing it.
func v2File() string {
	return strings.NewReplacer(
		"version: 1", "version: 2",
		"build: sh build.sh", "build: [sh build.sh]",
		"test: sh test.sh", "test: [sh test.sh]",
	).Replace(refreshYAML)
}

// projectWithBudget writes aurora's project config with a Realtime Database, so
// the notice has one to read the required-CLI stamp from.
func projectWithBudget(t *testing.T) {
	t.Helper()
	path := writeProject(t, "aurora", "proj-1234")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("budget: { mode: enforce, per_run_usd: 5, rtdb_url: https://aurora-default-rtdb.firebaseio.com }\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestConfigVersionNoticeNamesCommandLists: the line names the file, the version
// as the branch wrote it, the version to write, and the change that version 2
// makes — a workflow's commands as lists — in one sentence under 140
// characters.
func TestConfigVersionNoticeNamesCommandLists(t *testing.T) {
	line := v1Notice()
	for _, want := range []string{repoNoticeYAMLFile, "version 1", "version: 2", "commands as lists"} {
		if !strings.Contains(line, want) {
			t.Errorf("the notice does not name %q: %q", want, line)
		}
	}
	if len(line) >= 140 {
		t.Errorf("the notice is %d characters, and a line a person reads is under 140: %q", len(line), line)
	}
}

// TestConfigVersionNoticeWaitsForStamp: the notice prints only once the
// installation's required CLI has reached the release that opened the window
// (R7) — below it, a version-1 file earns no row; at it and above, one.
func TestConfigVersionNoticeWaitsForStamp(t *testing.T) {
	for name, tc := range map[string]struct {
		min  string
		want bool
	}{
		"below this release": {min: "0.39.2"},
		"at this release":    {min: v1Deprecation(), want: true},
		"above this release": {min: "0.41.0", want: true},
	} {
		t.Run(name, func(t *testing.T) {
			_, _ = doctorPolicyRig(t, nil, "")
			root := repoCheckout(t, githubOrigin, refreshYAML)
			t.Chdir(root)
			stampAnswers(t, tc.min)
			_, ok := repoNoticeDoctorChecks(t, root)[repoYAMLVersionCheckID]
			if ok != tc.want {
				t.Errorf("with the required CLI at %s, the version-1 notice fired=%v, want %v", tc.min, ok, tc.want)
			}
		})
	}
}

// TestNoticeReadsPastTheStampTheDoorGuardCached: the update's own notice is not
// answered by the value the door guard's Fresh read cached before this run
// raised the stamp (R7). The cache here is the real one — the real source, the
// real cache file — because the fake the other tests replace the seam with
// bypasses it, which is exactly why they never saw this: warm the cache with the
// pre-raise value as the door guard does, raise the node as the stage does, and
// the notice must see the raise rather than the entry from before it.
func TestNoticeReadsPastTheStampTheDoorGuardCached(t *testing.T) {
	_, db := doctorPolicyRig(t, doctorPolicy(nil), "")
	lc := &localcfg.Config{Name: "aurora", Budget: &localcfg.Budget{RTDBURL: db.URL},
		Endpoints: localcfg.Endpoints{NoAuth: true}}
	seedStamp(t, db, "0.39.2")
	// The door guard's read, verbatim: Fresh, so it writes the pre-raise stamp
	// into the cache the notice then reads. Now is the clock the notice reads
	// with, so the entry is young enough to answer it — the whole point.
	now := budgetNow()
	src := newStampSource(versionstamp.Options{Open: stampOpen})
	if _, err := src.Required(t.Context(), versionstamp.Query{
		URL: db.URL, NoAuth: true, Fresh: true, Now: now}); err != nil {
		t.Fatal(err)
	}
	// The cache now holds the pre-raise value and answers a read with it: that
	// is the state the notice would be misled by without the fix.
	if got, err := src.Required(t.Context(), versionstamp.Query{
		URL: db.URL, NoAuth: true, Now: now}); err != nil || got.Origin != versionstamp.OriginCache {
		t.Fatalf("the door guard's read left no cache entry to be misread: %+v err=%v", got, err)
	}
	// The stamp stage's write: the node is raised to this release, and nothing
	// refreshes the cache.
	seedStamp(t, db, v1Deprecation())

	res := noticeStamp(t.Context(), lc, false)
	dep, _ := deprecatedVersion(1)
	if !noticeWindowOpen(dep, res) {
		t.Fatalf("the notice reads the stamp the door guard cached (%s, origin %s) instead of the one this run raised: `update` names no repository in the run that opened the window",
			res.Stamp.Min, res.Origin)
	}
}

// TestDoctorNamesDeprecatedVersion: a repository whose default branch is written
// at version 1 earns one row from doctor naming the file and the version, with
// the migration as its fix — and a version-2 file, which is current, earns none.
func TestDoctorNamesDeprecatedVersion(t *testing.T) {
	_, _ = doctorPolicyRig(t, nil, "")
	root := repoCheckout(t, githubOrigin, refreshYAML)
	t.Chdir(root)
	stampAnswers(t, v1Deprecation())

	checks := repoNoticeDoctorChecks(t, root)
	c, ok := checks[repoYAMLVersionCheckID]
	if !ok {
		t.Fatalf("doctor reports no %s on a checkout whose default branch is written at v1, inside its window: %+v", repoYAMLVersionCheckID, checks)
	}
	if c.OK {
		t.Fatalf("%s = %+v, want a finding: the window is open on the file's own version", repoYAMLVersionCheckID, c)
	}
	if c.Severity != "warning" || c.Class != doctorClassActionable {
		t.Errorf("%s is %q/%q, want a warning in the actionable class: the file reads today and the release after the window refuses it", repoYAMLVersionCheckID, c.Severity, c.Class)
	}
	// The one sentence the update and validate print for the same file,
	// verbatim: U6a's rule, read for the notice beside its two.
	want := "acme/app: " + v1Notice()
	if !strings.Contains(c.Problem, want) {
		t.Errorf("%s does not carry the line `fugaro update` prints, %q:\n%s", repoYAMLVersionCheckID, want, c.Problem)
	}
	for _, what := range []string{repoNoticeYAMLFile, "version 1", "version: 2", "commands as lists"} {
		if !strings.Contains(c.Problem, what) {
			t.Errorf("%s does not name %q:\n%s", repoYAMLVersionCheckID, what, c.Problem)
		}
	}
	if !strings.Contains(c.Fix, repoNoticeYAMLFile) || !strings.Contains(c.Fix, "version:") {
		t.Errorf("%s's fix does not name the file's own edit: %q", repoYAMLVersionCheckID, c.Fix)
	}
	// Nothing is written: the version line is the repository's own change
	// (spec §1), and doctor writes no working tree.
	if got := convergeRead(t, filepath.Join(root, repoNoticeYAMLFile)); got != refreshYAML {
		t.Errorf("%s after doctor:\n%s\nwant it left as the repository committed it", repoNoticeYAMLFile, got)
	}

	// A version-2 file is current and earns nothing: the window covers only the
	// version the table marks deprecated.
	root2 := repoCheckout(t, githubOrigin, v2File())
	t.Chdir(root2)
	if c, ok := repoNoticeDoctorChecks(t, root2)[repoYAMLVersionCheckID]; ok {
		t.Errorf("doctor reports %s = %+v on a version-2 file, whose version is current", repoYAMLVersionCheckID, c)
	}
}

// TestDoctorNamesDeprecatedVersionOnADevBuild: the gate is the installation's
// required-CLI stamp, and not this binary's version. A `dev` build has nothing
// to compare with and so skips cli-below-required, but the notice is the
// installation's own fact — `update` and `validate` print it on the same
// machine — so doctor names the repository too (R7).
func TestDoctorNamesDeprecatedVersionOnADevBuild(t *testing.T) {
	_, _ = doctorPolicyRig(t, nil, "")
	root := repoCheckout(t, githubOrigin, refreshYAML)
	t.Chdir(root)
	stampAnswers(t, v1Deprecation())
	useVersion(t, "dev")

	if _, ok := repoNoticeDoctorChecks(t, root)[repoYAMLVersionCheckID]; !ok {
		t.Errorf("doctor on a dev build names no repository whose fugaro.yaml is on version 1, and `update` and `validate` name it")
	}
}

// TestUpdateNamesDeprecatedVersion: the other surface, off the update's own step
// over the same views (noticeRepoValues). The line is the one doctor's row and
// validate's warning carry, and the run writes nothing.
func TestUpdateNamesDeprecatedVersion(t *testing.T) {
	root := repoCheckout(t, githubOrigin, refreshYAML)
	t.Chdir(root)
	e, out := checkoutEngine(t, nil)
	e.lc.Budget = &localcfg.Budget{RTDBURL: "https://example.invalid/"}
	stampAnswers(t, v1Deprecation())

	e.noticeRepoValues(t.Context())

	seen := out.String()
	want := "acme/app: " + string(initflow.RepoNeedsYou) + ": " + v1Notice()
	if !strings.Contains(seen, want) {
		t.Fatalf("the run printed no deprecation notice, want %q:\n%s", want, seen)
	}
	if got := convergeRead(t, filepath.Join(root, repoNoticeYAMLFile)); got != refreshYAML {
		t.Errorf("%s after the step:\n%s\nwant it left exactly as the release behind wrote it", repoNoticeYAMLFile, got)
	}
}

// TestValidateNamesVersion1: validate's half — the same line, as a warning on
// stderr, while the file still validates (a version inside its window reads).
func TestValidateNamesVersion1(t *testing.T) {
	isolateProjects(t, t.TempDir())
	projectWithBudget(t)
	path := writeConfig(t, strings.Replace(cliPinnedYAML, "project: aurora\n", "project: aurora\ngcp_project: proj-1234\n", 1))
	stampAnswers(t, v1Deprecation())

	out, errOut, err := execute(t, "validate", path)
	if err != nil {
		t.Fatalf("validate refused a version-1 file:\n%s%s", out, errOut)
	}
	want := "warning: " + v1Notice()
	if !strings.Contains(errOut, want) {
		t.Errorf("validate printed no version-1 notice, want %q:\n%s", want, errOut)
	}
}
