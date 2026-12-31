package cli

//fugaro:labels init

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/managed"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/rigor"
)

// layerRig is updateRig with a project layer bucket this machine can read:
// the rig's endpoints are fakes, so a gs:// runs bucket is never read for
// real (TestMain's layerBucketOpener refuses one outright), and a fixture that
// means to publish or seed a layer points bucket_url at a directory of its
// own, the way the layer tests of the other files do.
type layerRig struct {
	*initRig
	runs string // the bucket's root: <runs>/fugaro/project-repos.yaml
}

// newLayerRig is that rig with published written to the bucket's canonical
// object key ("" publishes none), and the installation's project marker
// beside it, which is what every command that reaches the runs bucket checks.
func newLayerRig(t *testing.T, published string) *layerRig {
	t.Helper()
	r := updateRig(t)
	runs := t.TempDir()
	r.appendConfig(t, "bucket_url: file://"+runs+"\n")
	r.save(t)
	marker, err := json.Marshal(infra.ProjectMarker{Version: 1, Name: initProjectName, GCPProject: initProject})
	if err != nil {
		t.Fatal(err)
	}
	layerRigFile(t, filepath.Join(runs, filepath.FromSlash(infra.ProjectMarkerObject)), string(marker))
	if published != "" {
		layerRigFile(t, filepath.Join(runs, filepath.FromSlash(config.ReposKey)), published)
	}
	return &layerRig{initRig: r, runs: runs}
}

// put publishes text as the project layer, replacing whatever is there: the
// object as another publisher (or an earlier run) left it.
func (r *layerRig) put(t *testing.T, text string) {
	t.Helper()
	layerRigFile(t, filepath.Join(r.runs, filepath.FromSlash(config.ReposKey)), text)
}

// putCopy writes the rig's one repository's copy of the published layer, as
// every publish leaves it.
func (r *layerRig) putCopy(t *testing.T, text string) {
	t.Helper()
	layerRigFile(t, filepath.Join(r.runs, filepath.FromSlash(config.ReposCopyKey(mustSlug("bitbucket", "acme/sandbox")))), text)
}

// layerRigFile writes one file of the rig's bucket, creating its directory.
func layerRigFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// recordLayer writes an owner's local layer file and a generation record, the
// state every installation that has published or seeded one is in.
func recordLayer(t *testing.T, text, generation string) {
	t.Helper()
	path := localLayerPath(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := os.Getenv("FUGARO_CONFIG")
	data, err := localcfg.ReadConfigFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := localcfg.WriteConfigFile(cfg, append(data, []byte("layer_generation: \""+generation+"\"\n")...)); err != nil {
		t.Fatal(err)
	}
}

// The red step: no stage writes a local layer file, so an installation whose
// project publishes a layer ends `fugaro update` with no file at the path
// D830 names, and the owner's first `fugaro rigor set` has nothing to edit.
func TestUpdateSeedsTheLocalLayerFromThePublishedOne(t *testing.T) {
	newLayerRig(t, testProjectLayer)
	fakeTerminal(t)
	path := localLayerPath(t)

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update did not seed the local layer file: %v\n%s%s", err, out, errOut)
	}
	data, rerr := os.ReadFile(path)
	if rerr != nil {
		t.Fatalf("the local layer file was not seeded: %v\n%s%s", rerr, out, errOut)
	}
	if string(data) != layerAfterUpdate(t, testProjectLayer) {
		t.Errorf("the local layer file is not the published layer:\n%s", data)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("the seeded file's mode is %o, want 600", perm)
	}
	if all := out + errOut; !strings.Contains(all, path) || !strings.Contains(all, "the published project layer") {
		t.Errorf("the run does not say what it wrote where:\n%s", all)
	}
}

// TestUpdateTakesTheJobsPausedSettingFromTheLocalLayerFile: the project's two
// schedules are the layer's (R13), and the installation stage — which runs
// before the layer stage — reads them from the local file the owner edits.
// Every way of having no value reads as the job's own default, which is the one
// figure the layer's silence may never take by accident in either direction:
// the reports job stays stopped and the catalog check runs (D3444).
func TestUpdateTakesTheJobsPausedSettingFromTheLocalLayerFile(t *testing.T) {
	r := newLayerRig(t, testProjectLayer)
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	// No local layer file at all: there is nothing to read, and the run
	// leaves the schedules as the module deploys them.
	if reports, catalog := jobsPaused(lc); reports != nil || catalog != nil {
		t.Fatalf("with no local layer file the options are %v, %v, want no value at all", reports, catalog)
	}
	for _, tc := range []struct {
		what string
		text string
		// want is the two values, reports first, or nil for "the file states
		// nothing this run may take": a file that does not parse, or one with
		// a jobs: key this release does not know. The layer stage refuses
		// those a moment later, and the installation stage must not read a
		// schedule out of a file that is about to be refused.
		want []bool
	}{
		{"the layer states nothing", testProjectLayer, []bool{true, false}},
		{"the layer writes both out", testProjectLayer + "jobs:\n  reports: { paused: true }\n  catalog_check: { paused: true }\n", []bool{true, true}},
		{"the owner starts the reports job", testProjectLayer + "jobs:\n  reports: { paused: false }\n", []bool{false, false}},
		{"the owner starts the catalog check", testProjectLayer + "jobs:\n  catalog_check: { paused: false }\n", []bool{true, false}},
		{"the owner stops the catalog check", testProjectLayer + "jobs:\n  catalog_check: { paused: true }\n", []bool{true, true}},
		{"the owner starts both", testProjectLayer + "jobs:\n  reports: { paused: false }\n  catalog_check: { paused: false }\n", []bool{false, false}},
		{"a jobs: key this release does not know", testProjectLayer + "jobs:\n  digests: { paused: false }\n", nil},
		{"a paused: that is not a bool", testProjectLayer + "jobs:\n  reports: { paused: nope }\n", nil},
	} {
		t.Run(tc.what, func(t *testing.T) {
			recordLayer(t, tc.text, "0")
			reports, catalog := jobsPaused(lc)
			if tc.want == nil {
				if reports != nil || catalog != nil {
					t.Fatalf("the options took %v, %v from a layer file this run cannot use, want no value at all", reports, catalog)
				}
				return
			}
			if reports == nil || catalog == nil {
				t.Fatalf("the layer's jobs: block gave no value: %v, %v", reports, catalog)
			}
			if *reports != tc.want[0] || *catalog != tc.want[1] {
				t.Errorf("reports paused = %v, catalog check paused = %v, want %v and %v", *reports, *catalog, tc.want[0], tc.want[1])
			}
		})
	}
}

// TestUpdateAppliesThePublishedLayersJobsSettingWithNoLocalLayerFile: the
// installation stage applies before the layer stage seeds a missing local layer
// file from the published object, so a run that read the file alone would apply
// the run's own silence where the project published a stop — running the
// project's catalog check schedule until the next update put it back. What the
// installation applies is the published layer's value, and a local file that IS
// there still decides by itself: it is the file this run publishes, so the
// installation must not carry a value the file it is about to publish does not
// have, and that file's silence is the check running (D3444).
//
// The catalog check is the job that makes the value observable: the run's
// installation tfvars are the only place the schedule's state is decided.
func TestUpdateAppliesThePublishedLayersJobsSettingWithNoLocalLayerFile(t *testing.T) {
	// A catalog with one entry whose source is an inline definition: the
	// project's first repository builds it, so the installation plans the job
	// (internal/infra.CatalogCheck) and its schedule.
	catalog := "base_images: { base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-abc }\n" +
		"image_catalog:\n  entries:\n    - name: tools\n      tags: [node]\n      source: { kind: inline, inline: \"FROM scratch\\n\" }\n"
	for _, tc := range []struct {
		what string
		file bool // a local layer file that says nothing about jobs
		want bool
	}{
		{"no local layer file", false, true},
		{"a local layer file that says nothing", true, false},
	} {
		t.Run(tc.what, func(t *testing.T) {
			r := newLayerRig(t, testProjectLayer+"jobs:\n  catalog_check: { paused: true }\n")
			fakeTerminal(t)
			r.appendConfig(t, catalog)
			r.save(t)
			if tc.file {
				recordLayer(t, testProjectLayer, "0")
			}
			out, errOut, err := executeStdin(t, "", "update")
			if err != nil {
				t.Fatalf("fugaro update: %v\n%s%s", err, out, errOut)
			}
			cc, _ := r.tfvars(t)["catalog_check"].(map[string]any)
			if cc == nil {
				t.Fatalf("the installation's tfvars carry no catalog_check: %v", r.tfvars(t))
			}
			if cc["paused"] != tc.want {
				t.Errorf("the installation applies paused %v, want %v", cc["paused"], tc.want)
			}
		})
	}
}

// layerObject is the project layer as the rig's bucket holds it right now, and
// whether it is there at all.
func layerObject(t *testing.T, r *layerRig) (string, bool) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(r.runs, filepath.FromSlash(config.ReposKey)))
	if errors.Is(err, os.ErrNotExist) {
		return "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data), true
}

// localEdit is testProjectLayer with one key that is not executable changed:
// the owner's own edit, which publishes without the executable gate.
const localEdit = `version: 1
project: aurora
gcp_project: proj-1234
governance: { review_ratio: 20 }
defaults:
  git: { provider: github }
  agent: {}
templates:
  svc:
    commands: { build: sh build.sh, test: sh test.sh }
default_template: svc
`

// executableEdit is testProjectLayer with a command changed: what the
// executable-key gate exists for.
const executableEdit = `version: 1
project: aurora
gcp_project: proj-1234
defaults:
  git: { provider: github }
  agent: {}
templates:
  svc:
    commands: { build: sh build.sh, test: sh test-all.sh }
default_template: svc
`

// TestUpdateSeedWritesNothingWhenTheLocalFileExists: an owner's file is never
// overwritten by the seed, even when it differs from the published object —
// that is the publish half's job, after a diff the owner is shown.
func TestUpdateSeedWritesNothingWhenTheLocalFileExists(t *testing.T) {
	r := newLayerRig(t, testProjectLayer)
	fakeTerminal(t)
	path := localLayerPath(t)
	recordLayer(t, localEdit, "0")

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update refused an owner's own layer file: %v\n%s%s", err, out, errOut)
	}
	if data, _ := os.ReadFile(path); string(data) != layerAfterUpdate(t, localEdit) {
		t.Errorf("the seed overwrote the owner's layer file:\n%s", data)
	}
	if got, ok := layerObject(t, r); !ok || got != layerAfterUpdate(t, localEdit) {
		t.Errorf("the owner's file was not published: %q %v\n%s%s", got, ok, out, errOut)
	}
}

// TestUpdateWritesTheMinimalLayerFileWhenNoneIsPublished: the first update of a
// project that has never published a layer leaves the three-anchor file behind
// (writeShell) — the file `fugaro models use` writes into and `fugaro rigor
// set` edits, which no command created before this one — and publishes
// nothing: an empty object in front of every repository of the project is not a
// layer anyone wrote. The file is not the owner's document but the shell a
// project-layer write lands in, so a second update reads it as no file of the
// owner's and leaves both it and the bucket exactly as they are.
func TestUpdateWritesTheMinimalLayerFileWhenNoneIsPublished(t *testing.T) {
	r := newLayerRig(t, "")
	fakeTerminal(t)
	path := localLayerPath(t)
	shell := "version: 1\nproject: " + initProjectName + "\ngcp_project: " + initProject + "\n"

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update: %v\n%s%s", err, out, errOut)
	}
	if data, rerr := os.ReadFile(path); rerr != nil || string(data) != shell {
		t.Errorf("the minimal layer file was not written: %v\n%q", rerr, data)
	}
	if _, ok := layerObject(t, r); ok {
		t.Error("an object was published with nothing published before it")
	}
	if all := out + errOut + newestLog(t, "update"); !strings.Contains(all, "wrote the minimal local layer file "+path) {
		t.Errorf("the run does not say what it wrote:\n%s", all)
	}

	out, errOut, err = executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("the second fugaro update: %v\n%s%s", err, out, errOut)
	}
	if data, rerr := os.ReadFile(path); rerr != nil || string(data) != shell {
		t.Errorf("a second update rewrote the minimal layer file: %v\n%q", rerr, data)
	}
	if _, ok := layerObject(t, r); ok {
		t.Error("a second update published the minimal layer file")
	}
	if all := out + errOut + newestLog(t, "update"); !strings.HasPrefix(planRowOf(all, "layer"), markSkipped+" skipped") {
		t.Errorf("the second update does not leave the shell as it is:\n%s", all)
	}
}

// TestUpdateShellForgetsTheOldLayerGeneration: a record left over from a layer
// deleted by hand would make the placeholder read as the owner's document and
// publish it over a restored layer (#7146).
func TestUpdateShellForgetsTheOldLayerGeneration(t *testing.T) {
	r := newLayerRig(t, "")
	fakeTerminal(t)
	recordLayer(t, localEdit, "5")
	path := localLayerPath(t)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if out, errOut, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("fugaro update: %v\n%s%s", err, out, errOut)
	}
	if lc, err := localcfg.Load(os.Getenv("FUGARO_CONFIG")); err != nil || lc.LayerGeneration != "" {
		t.Fatalf("the old generation is still recorded: %+v %v", lc, err)
	}
	r.put(t, testProjectLayer)
	if out, errOut, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("fugaro update after the restore: %v\n%s%s", err, out, errOut)
	}
	if got := readFileString(t, path); got != layerAfterUpdate(t, testProjectLayer) {
		t.Errorf("the restored layer was not seeded over the shell:\n%s", got)
	}
	if got, ok := layerObject(t, r); !ok || got != layerAfterUpdate(t, testProjectLayer) {
		t.Errorf("the restored layer was replaced: %q %v", got, ok)
	}
}

// TestUpdateSeedsOverAPlaceholderBesideAStaleRecord: an installation an earlier
// release left with the minimal shell beside the record of a layer that was
// deleted by hand and put back (writeShell did not clear the record, #7146). The
// record names a generation that is NOT the published one — and its generation
// still answers, because the runs bucket is versioned and `fugaro/` is never
// emptied — so the record's readability is no answer here: the shell is the
// placeholder, and the published layer seeds over it rather than the three
// anchors being published over the layer.
func TestUpdateSeedsOverAPlaceholderBesideAStaleRecord(t *testing.T) {
	newLayerRig(t, testProjectLayer)
	fakeTerminal(t)
	rig, base := layerOnGCS(t)
	rig.moveBucket(t, testProjectLayer)
	if _, err := readBaseGeneration(context.Background(), rig.b, config.ReposKey, base); err != nil {
		t.Fatalf("the fixture's deleted generation does not answer, so it does not model the state: %v", err)
	}
	path := localLayerPath(t)
	recordLayer(t, minimalAnchored, strconv.FormatInt(base, 10))

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update: %v\n%s%s", err, out, errOut)
	}
	want := layerAfterUpdate(t, testProjectLayer)
	if got := readFileString(t, path); got != want {
		t.Errorf("the placeholder was not seeded over:\n%s\nwant:\n%s", got, want)
	}
	if got := rig.bucketText(t); got != want {
		t.Errorf("the published layer is %q, want it untouched", got)
	}
}

// TestUpdateWritesTheMinimalLayerFileInAnAgentsSession: the file the shell case
// writes is new, so nothing is confirmed and an agent's session — which the
// stage's three other writes refuse, each replacing something — finishes the
// update on a managed project. Without this the session ends the run with a
// step left for the owner and writes no file, and `models use` sends it back
// to that same update.
func TestUpdateWritesTheMinimalLayerFileInAnAgentsSession(t *testing.T) {
	r := newLayerRig(t, "")
	// The gate reads the marks from the run's bucket, which this rig points at
	// a directory: a managed project's creation fact goes there, or the session
	// is refused the stage before its write is reached.
	labelled(r.crm, initProject)
	layerRigFile(t, filepath.Join(r.runs, filepath.FromSlash(managed.MarkerObject)), `{"version":1,"gcp_project":"`+initProject+`"}`)
	t.Setenv("CLAUDECODE", "1") // a coding agent's session: no terminal to confirm at
	path := localLayerPath(t)

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update in an agent's session: %v\n%s%s", err, out, errOut)
	}
	if data, rerr := os.ReadFile(path); rerr != nil || string(data) != "version: 1\nproject: "+initProjectName+"\ngcp_project: "+initProject+"\n" {
		t.Errorf("the minimal layer file was not written: %v\n%q", rerr, data)
	}
	if _, ok := layerObject(t, r); ok {
		t.Error("an object was published with nothing published before it")
	}
}

// TestUpdatePublishesTheProjectLayerWhenItIsUnpublished: the local file is the
// owner's and differs from the object, so this run publishes it — the diff is
// shown and the fan-out runs — and the file itself is left exactly as it is.
func TestUpdatePublishesTheProjectLayerWhenItIsUnpublished(t *testing.T) {
	r := newLayerRig(t, testProjectLayer)
	fakeTerminal(t)
	path := localLayerPath(t)
	recordLayer(t, localEdit, "0")

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update did not publish the local layer file: %v\n%s%s", err, out, errOut)
	}
	if got, ok := layerObject(t, r); !ok || got != layerAfterUpdate(t, localEdit) {
		t.Errorf("the object is not the local layer file: %q %v", got, ok)
	}
	all := out + errOut
	// The diff of what the publish replaces, and not a summary of it: the key
	// the owner's local file moves, on the side it moved to. The rig's project
	// is a managed one, so what the run's own local config diff carries (the
	// repositories' base_branch line) goes to the step's detail and not to this
	// screen (init.go: under the gate nothing is asked, so the diff is the
	// run's account of the file rather than a question's evidence).
	if !strings.Contains(all, "replacing the repo settings") || !strings.Contains(all, "+ governance: { review_ratio: 20 }") {
		t.Errorf("the diff of what the publish replaces was not shown:\n%s", all)
	}
	slug := mustSlug("bitbucket", "acme/sandbox")
	if _, err := os.Stat(filepath.Join(r.runs, filepath.FromSlash(config.ReposCopyKey(slug)))); err != nil {
		t.Errorf("the fan-out did not write the repository's copy: %v\n%s", err, all)
	}
	if data, _ := os.ReadFile(path); string(data) != layerAfterUpdate(t, localEdit) {
		t.Errorf("the publish rewrote the local layer file:\n%s", data)
	}
}

// TestUpdatePublishesALayerFileAWriterJustWrote is G5's own step (D1176): the
// layer file a writer of this plan wrote is published by `fugaro update`, the
// one command the owner already runs, and no second command has to be typed
// after an edit. The write goes through the write path rather than through
// recordLayer, which is what makes this the seam between the plan's two
// halves: the bytes published here are a writer's own, not a fixture's.
//
// The published object is the writer's file byte for byte — the write path
// hands the file to this stage, and this stage publishes that file, so what
// the repositories of the project resolve against is what the writer wrote —
// the file itself is left as it was written, and the next run, finding the two
// equal, publishes nothing rather than the same bytes again.
func TestUpdatePublishesALayerFileAWriterJustWrote(t *testing.T) {
	r := newLayerRig(t, testProjectLayer)
	r.managedRuns(t, initProjectName, initProject)
	fakeTerminal(t)
	path := localLayerPath(t)
	recordLayer(t, testProjectLayer, "0")

	out, errOut, err := execute(t, "settings", "set", "layer.defaults.agent.max_budget_usd", "30", "--layer", "project")
	if err != nil {
		t.Fatalf("the write path refused the key: %v\n%s%s", err, out, errOut)
	}
	wrote, rerr := os.ReadFile(path)
	if rerr != nil {
		t.Fatalf("the write path wrote nothing at %s: %v", path, rerr)
	}
	if !strings.Contains(string(wrote), "max_budget_usd: 30") {
		t.Fatalf("the write path did not write the entry into %s:\n%s", path, wrote)
	}

	out, errOut, err = executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update did not publish the file the write path wrote: %v\n%s%s", err, out, errOut)
	}
	got, ok := layerObject(t, r)
	if !ok {
		t.Fatalf("nothing was published from the writer's file:\n%s%s", out, errOut)
	}
	if !strings.Contains(got, "max_budget_usd: 30") {
		t.Errorf("the published object does not carry the entry the writer wrote:\n%s", got)
	}
	// The retired routing key is X5's and not the writer's: the publish hands
	// the file over as it is, and the same run's tail strips it from the object
	// and from the file (update_layer_routing.go).
	converged := layerAfterUpdate(t, string(wrote))
	if got != converged {
		t.Errorf("the published object is not the file the writer wrote:\nobject:\n%s\nfile:\n%s", got, converged)
	}
	if data, _ := os.ReadFile(path); string(data) != converged {
		t.Errorf("the publish rewrote the writer's file:\n%s", data)
	}

	out, errOut, err = executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("the second fugaro update: %v\n%s%s", err, out, errOut)
	}
	// The row is the run's own account of the step — the screen keeps the steps
	// and the log the table (§9.2) — so it is read in the log beside them, and a
	// run whose log could not be opened prints the table itself (G5).
	all := out + errOut + newestLog(t, "update")
	if row := planRowOf(all, "layer"); !strings.HasPrefix(row, markDone+" done") {
		t.Errorf("the run after the publish does not find the file and the object equal: %q\n%s", row, all)
	}
	if again, _ := layerObject(t, r); again != got {
		t.Errorf("the second run published something else:\n%s", again)
	}
}

// TestUpdateLayerStageIsANoOpWhenNothingChanged: an unchanged file is a no-op
// that says so. The file, the object and the generation recorded for this
// machine's config all agree, so the stage asks nothing, writes nothing and
// says which of the three states it is in — the idempotence the plan's
// interface names, and the reason a writer's `next: fugaro update` is safe to
// run twice.
func TestUpdateLayerStageIsANoOpWhenNothingChanged(t *testing.T) {
	converged := layerAfterUpdate(t, testProjectLayer)
	r := newLayerRig(t, converged)
	r.putCopy(t, converged)
	fakeTerminal(t)
	path := localLayerPath(t)
	recordLayer(t, converged, "0")

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update: %v\n%s%s", err, out, errOut)
	}
	all := out + errOut + newestLog(t, "update")
	if row := planRowOf(all, "layer"); !strings.HasPrefix(row, markDone+" done") {
		t.Errorf("the layer stage is not the no-op it is: %q\n%s", row, all)
	}
	if _, log := onlyLog(t, "update"); !strings.Contains(log, "the local layer file "+path+" is the published project layer") {
		t.Errorf("the run does not say the file is already the published layer:\n%s", log)
	}
	for _, what := range []string{layerPublishWhat, layerSeedWhat, layerReseedWhat, layerShellWhat} {
		if strings.Contains(all, what) {
			t.Errorf("a run with nothing to do asked to write:\n%s", all)
		}
	}
	if got, ok := layerObject(t, r); !ok || got != converged {
		t.Errorf("the object moved under a run with nothing to do: %q", got)
	}
	if data, _ := os.ReadFile(path); string(data) != converged {
		t.Errorf("the file moved under a run with nothing to do:\n%s", data)
	}
}

// TestUpdateLayerStageWithNoLayerFile: with a published layer and no local
// layer file, what the stage does is the seed D830 gives the owner a file to
// edit, and the publish of what it read — the object is left exactly as it is,
// generation and all. The publish half is the one this test owns: it may never
// write an object it did not read from a local file.
func TestUpdateLayerStageWithNoLayerFile(t *testing.T) {
	r := newLayerRig(t, testProjectLayer)
	fakeTerminal(t)

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update: %v\n%s%s", err, out, errOut)
	}
	all := out + errOut
	if !strings.Contains(all, layerSeedWhat) {
		t.Errorf("the run does not ask the seed's own question:\n%s", all)
	}
	if _, log := onlyLog(t, "update"); !strings.Contains(log, "this run seeds it from the published project layer") {
		t.Errorf("the stage does not do the one thing it can do without a file:\n%s", log)
	}
	if got, ok := layerObject(t, r); !ok || got != layerAfterUpdate(t, testProjectLayer) {
		t.Errorf("the run published with no local layer file: %q", got)
	}
	if data, rerr := os.ReadFile(localLayerPath(t)); rerr != nil || string(data) != layerAfterUpdate(t, testProjectLayer) {
		t.Errorf("the published layer was not seeded into the local file: %v\n%s", rerr, data)
	}
}

// TestUpdateLayerStageRefusesAFileThatDoesNotParse: a local layer file this
// Fugaro cannot read is the owner's to fix, and nothing is published from it.
func TestUpdateLayerStageRefusesAFileThatDoesNotParse(t *testing.T) {
	r := newLayerRig(t, testProjectLayer)
	fakeTerminal(t)
	path := localLayerPath(t)
	recordLayer(t, "version: 1\nproject: aurora\ngcp_project: proj-1234\nnonsense_key: 1\n", "0")

	out, errOut, err := executeStdin(t, "", "update")
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("fugaro update accepted a layer file that does not parse: %v\n%s%s", err, out, errOut)
	}
	all := out + errOut + err.Error()
	if !strings.Contains(all, "fix "+filepath.Base(path)+": ") || !strings.Contains(all, "nonsense_key") {
		t.Errorf("the refusal does not name the file and its problem:\n%s", all)
	}
	if got, ok := layerObject(t, r); !ok || got != testProjectLayer {
		t.Errorf("the object was written from a file that does not parse: %q", got)
	}
}

// TestUpdateLayerStageRefusesExecutableChangesWithoutTheFlag: a change to a
// command is what the executable-key gate exists for, and update carries no
// flag to acknowledge it — the same banner and refusal config publish gives.
func TestUpdateLayerStageRefusesExecutableChangesWithoutTheFlag(t *testing.T) {
	r := newLayerRig(t, testProjectLayer)
	fakeTerminal(t)
	recordLayer(t, executableEdit, "0")
	old := selfCommand
	selfCommand = func() string { return "/opt/homebrew/bin/fugaro" }
	t.Cleanup(func() { selfCommand = old })

	out, errOut, err := executeStdin(t, "", "update")
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("fugaro update published a command change without the gate: %v\n%s%s", err, out, errOut)
	}
	all := out + errOut + err.Error()
	if !strings.Contains(all, "=== EXECUTABLE CHANGES") || !strings.Contains(err.Error(), "config publish --executable-changes") ||
		strings.Contains(err.Error(), "run again with") || len(err.Error()) > maxMessageChars {
		t.Errorf("the refusal is not the one the gate gives (%d characters):\n%s", len(err.Error()), all)
	}
	if got, ok := layerObject(t, r); !ok || got != testProjectLayer {
		t.Errorf("the object was written past the executable gate: %q", got)
	}
}

func TestUpdateLayerStageLogsTheExecutableChangesBanner(t *testing.T) {
	newLayerRig(t, testProjectLayer)
	fakeTerminal(t)
	recordLayer(t, executableEdit, "0")
	if _, _, err := executeStdin(t, "", "update"); err == nil {
		t.Fatal("fugaro update published a command change without the gate")
	}
	if log := newestLog(t, "update"); !strings.Contains(log, "=== EXECUTABLE CHANGES") || !strings.Contains(log, "commands.test") {
		t.Errorf("the log lacks the banner and the changed key:\n%s", log)
	}
}

func TestUpdateLayerStageHasNothingToDoAfterConfigPublishTakesTheChange(t *testing.T) {
	r := newLayerRig(t, testProjectLayer)
	fakeTerminal(t)
	recordLayer(t, executableEdit, "0")
	if _, _, err := executeStdin(t, "", "update"); err == nil {
		t.Fatal("fugaro update published a command change without the gate")
	}
	if out, errOut, err := executeStdin(t, "", "config", "publish", "--executable-changes"); err != nil {
		t.Fatalf("config publish: %v\n%s%s", err, out, errOut)
	}
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update: %v\n%s%s", err, out, errOut)
	}
	if row := planRowOf(out+errOut+newestLog(t, "update"), "layer"); !strings.HasPrefix(row, markDone+" done") {
		t.Errorf("the layer stage has work after config publish: %q", row)
	}
	if got, ok := layerObject(t, r); !ok || !strings.Contains(got, "sh test-all.sh") {
		t.Errorf("the object is not the edit: %q", got)
	}
}

// TestUpdateLayerStageAppliesNothingInAnAgentSession: the project
// layer changes what every repository of the project runs, so it is a cloud
// write like any other and a coding agent's session never reaches it.
func TestUpdateLayerStageAppliesNothingInAnAgentSession(t *testing.T) {
	r := newLayerRig(t, testProjectLayer)
	// The runs bucket's project Viewers have no grant to lose here, so the one
	// step of this run that is not a Terraform plan (the removal of that
	// access, which an agent's session refuses) is not a step at all: the run
	// reaches the layer stage instead of stopping at the installation one.
	r.gcs.SetBucketPolicy(initRunsBucket, nil)
	t.Setenv(agentMarkers[0], "1")

	out, errOut, err := executeStdin(t, "", "update")
	if err == nil {
		t.Fatalf("the run succeeded in an agent's session:\n%s%s", out, errOut)
	}
	if _, rerr := os.Stat(localLayerPath(t)); !errors.Is(rerr, os.ErrNotExist) {
		t.Errorf("the local layer file was seeded in an agent's session: %v", rerr)
	}
	if got, ok := layerObject(t, r); !ok || got != testProjectLayer {
		t.Errorf("the object was written in an agent's session: %q", got)
	}
	if all := out + errOut; !strings.Contains(all, markLeft+" "+initflow.DisplayName(initflow.Layer)) || !strings.Contains(all, "left for you (layer") {
		t.Errorf("the run does not say the layer stage is left for a person:\n%s", all)
	}
}

// TestUpdateLayerStageRefusesWhenTheGenerationMovedSinceTheSeed: a publisher
// that lands between this run's read and its write is refused, never
// overwritten — the write carries the generation the read returned, so the
// guard needs no record and holds on a first run as on any other.
func TestUpdateLayerStageRefusesWhenTheGenerationMovedSinceTheSeed(t *testing.T) {
	r := newLayerRig(t, testProjectLayer)
	fakeTerminal(t)
	path := localLayerPath(t)
	recordLayer(t, localEdit, "0")
	race := layerPublishRace
	t.Cleanup(func() { layerPublishRace = race })
	layerPublishRace = func(context.Context, *blobx.Bucket) {
		r.put(t, testProjectLayer+"# someone else's publish\n")
	}

	out, errOut, err := executeStdin(t, "", "update")
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("fugaro update overwrote a publisher it never read: %v\n%s%s", err, out, errOut)
	}
	if got, _ := layerObject(t, r); got != testProjectLayer+"# someone else's publish\n" {
		t.Errorf("the object another publisher wrote was overwritten: %q", got)
	}
	if data, _ := os.ReadFile(path); string(data) != localEdit {
		t.Errorf("the local layer file changed on a refused publish:\n%s", data)
	}
	if all := out + errOut + err.Error(); !strings.Contains(all, "another publisher changed") {
		t.Errorf("the refusal is not the one the conditional write gives:\n%s", all)
	}
}

// TestUpdateLayerStageRefusesWhenNothingIsRecordedAndTheFileDiffers: with no
// layer_generation nothing says which side is newer, so neither is written.
func TestUpdateLayerStageRefusesWhenNothingIsRecordedAndTheFileDiffers(t *testing.T) {
	r := newLayerRig(t, testProjectLayer)
	fakeTerminal(t)
	recordLayer(t, localEdit, "")
	_, _, err := executeStdin(t, "", "update")
	if err == nil || !strings.Contains(err.Error(), "fugaro config pull takes the published, fugaro config publish sends yours") {
		t.Fatalf("the update did not refuse with the two ways on: %v", err)
	}
	if got, _ := layerObject(t, r); got != testProjectLayer {
		t.Errorf("the published layer changed: %q", got)
	}
	if got := readFileString(t, localLayerPath(t)); got != localEdit {
		t.Errorf("the local file changed: %q", got)
	}
}

// TestInstallationAtThePreviousVersionConverges: the HARD RULE's own test. An
// installation that predates the record — the project's layer was published
// before `layer_generation` existed, and the local config carries neither it
// nor a file — ends `fugaro update` with the layer still published and the
// generation recorded, and not refused for the record it does not have.
func TestInstallationAtThePreviousVersionConverges(t *testing.T) {
	r := newLayerRig(t, testProjectLayer)
	fakeTerminal(t)
	path := localLayerPath(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(testProjectLayer), 0o600); err != nil {
		t.Fatal(err)
	}

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update left an installation at the previous version behind: %v\n%s%s", err, out, errOut)
	}
	// Release 2's one convergence over release 1's layer is X5's own: the
	// retired routing key is out of the object and out of the file, and the
	// layer is still published with the generation recorded.
	converged := layerAfterUpdate(t, testProjectLayer)
	if got, ok := layerObject(t, r); !ok || got != converged {
		t.Errorf("the local layer was not published: %q %v\n%s%s", got, ok, out, errOut)
	}
	if data, _ := os.ReadFile(path); string(data) != converged {
		t.Errorf("the local layer file was not left as it is:\n%s", data)
	}
}

// TestUpdateLayerStageRefusesAFileTheDoorsDoNotRead: the stage reads the local
// file exactly as `fugaro config publish` does (readReposFile), so a symlink
// and a file over the layer size limit are refused here as there, and nothing
// is published from either — an update that read a symlink would publish
// whatever it points at, and one that read past the cap would publish a file no
// other door accepts.
func TestUpdateLayerStageRefusesAFileTheDoorsDoNotRead(t *testing.T) {
	for _, kind := range unreadableLayerKinds {
		t.Run(kind, func(t *testing.T) {
			r := newLayerRig(t, testProjectLayer)
			fakeTerminal(t)
			path := localLayerPath(t)
			reason := unreadableLayerFile(t, path, kind)

			out, errOut, err := executeStdin(t, "", "update")
			if err == nil || ExitCode(err) != ExitUserError {
				t.Fatalf("fugaro update accepted a file the doors do not read: %v\n%s%s", err, out, errOut)
			}
			all := out + errOut + err.Error()
			if !strings.Contains(all, "fix "+filepath.Base(path)+": ") || !strings.Contains(all, reason) {
				t.Errorf("the refusal does not name the file and its problem:\n%s", all)
			}
			if got, ok := layerObject(t, r); !ok || got != testProjectLayer {
				t.Errorf("the object was written from a file the doors do not read: %q", got)
			}
		})
	}
}

// TestUpdateLayerStageSkipsAGSBucketOnFakeEndpoints: the stage's read is the
// bucket read every other command makes, so an installation whose endpoints say
// the real bucket is a fake — a config carrying a storage or no_auth override —
// skips rather than reaching past the fake, and the skip is the sentence the
// unreachable bucket gets. skipGSOnFakeEndpoints is off for every other test in
// this package (main_test.go), so it is turned back on here, as the tests of
// the guard itself do.
func TestUpdateLayerStageSkipsAGSBucketOnFakeEndpoints(t *testing.T) {
	updateRig(t)
	fakeTerminal(t)
	old := skipGSOnFakeEndpoints
	skipGSOnFakeEndpoints = true
	t.Cleanup(func() { skipGSOnFakeEndpoints = old })

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update: %v\n%s%s", err, out, errOut)
	}
	all := out + errOut + newestLog(t, "update")
	if row := planRowOf(all, "layer"); !strings.HasPrefix(row, markSkipped+" skipped") {
		t.Errorf("the layer stage did not skip the fake-endpoint bucket: %q\n%s", row, all)
	}
	if _, log := onlyLog(t, "update"); !strings.Contains(log, "could not be read") {
		t.Errorf("the stage's whole reason is not in the log:\n%s", log)
	}
	if _, rerr := os.Stat(localLayerPath(t)); !errors.Is(rerr, os.ErrNotExist) {
		t.Errorf("a local layer file was written with no bucket read: %v", rerr)
	}
}

// TestUpdateLayerStageRefusesWhenTheObjectChangedSinceItsPlanRead: the stage
// reads the object once, when it plans, and publishes against THAT read
// (publishRepos's at). An object replaced between the two is refused rather than
// silently overwritten: with no at, publishRepos reads the bucket again at the
// write and would happily write over the publisher that landed in between.
//
// The stub is the read this run planned against — the object as it was before
// the other publisher's write — while the bucket holds the other publisher's
// bytes, which is the state the guard exists for and one a file:// bucket
// (always generation 0) can only be handed through this seam.
func TestUpdateLayerStageRefusesWhenTheObjectChangedSinceItsPlanRead(t *testing.T) {
	r := newLayerRig(t, testProjectLayer+"# another publisher's layer\n")
	fakeTerminal(t)
	recordLayer(t, localEdit, "0")
	read := layerPublishedRead
	t.Cleanup(func() { layerPublishedRead = read })
	layerPublishedRead = func(context.Context, *localcfg.Config, string) ([]byte, int64, bool, error) {
		return []byte(testProjectLayer), 0, true, nil
	}

	out, errOut, err := executeStdin(t, "", "update")
	if got, _ := layerObject(t, r); got != testProjectLayer+"# another publisher's layer\n" {
		t.Fatalf("the object another publisher wrote was overwritten: %q\n%s%s", got, out, errOut)
	}
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("fugaro update accepted a publish against a read that is no longer the object: %v\n%s%s", err, out, errOut)
	}
	if all := out + errOut + err.Error(); !strings.Contains(all, "another publisher changed") {
		t.Errorf("the refusal is not the one the conditional write gives:\n%s", all)
	}
}

// layerStageRig is the layer stage over a rig's own project config, driven a
// call at a time (the policy tests' own pattern): Verify has to be exercised
// after the state it watches has moved, which the door cannot be.
type layerStageRig struct {
	*initRig
	s    *layerStage
	out  *syncBuf
	runs string // the layer rig's bucket, for layerObject after a call-at-a-time run
}

// newLayerStageRig is that rig: published is the object in the runs bucket, and
// local ("" for no file) is the owner's local layer file with generation
// recorded beside it.
func newLayerStageRig(t *testing.T, published, local, generation string) *layerStageRig {
	t.Helper()
	return newLayerStageRigFor(t, published, local, generation, &initOptions{door: updateDoor.name})
}

// newRigorStageRig is that rig for a first run of `fugaro setup` that answered
// the wizard's rigor question (task W of
// docs/rigor-command/implementation-plan.md; D900): the same stage over the
// same bucket, with the answer on the run's own options and the door the
// question belongs to — the door whose Layer stage is the one that writes it.
func newRigorStageRig(t *testing.T, published, local, generation, mode string) *layerStageRig {
	t.Helper()
	return newLayerStageRigFor(t, published, local, generation, &initOptions{door: setupDoor.name, rigor: mode})
}

// newLayerStageRigFor is newLayerStageRig over the run's own options, which is
// what tells the two rigs above apart: the door decides which run this is, and
// --rigor is the answer one of them carries.
func newLayerStageRigFor(t *testing.T, published, local, generation string, o *initOptions) *layerStageRig {
	t.Helper()
	r := newLayerRig(t, published)
	if published != "" {
		r.putCopy(t, published)
	}
	if local != "" {
		recordLayer(t, local, generation)
	}
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	out := &syncBuf{}
	cmd := NewRootCmd()
	cmd.SetContext(t.Context())
	cmd.SetOut(out)
	cmd.SetErr(&syncBuf{})
	cmd.SetIn(strings.NewReader(""))
	// The run's own streams are the door's (newInitRun): the stage writes
	// through initRun.w, which is the run's writer and not the buffer itself,
	// so a test that gives this run a reporter sees what a person would.
	run := newInitRun(cmd, o)
	run.setProject(lc)
	return &layerStageRig{initRig: r.initRig, runs: r.runs, s: newLayerStage(&initEngine{r: run, lc: lc, path: r.cfg}), out: out}
}

// rigorObject is the project layer as this rig's bucket holds it right now.
func rigorObject(t *testing.T, r *layerStageRig) (string, bool) {
	t.Helper()
	return layerObject(t, &layerRig{initRig: r.initRig, runs: r.runs})
}

// TestSetupWritesTheRigorAnswerAndPublishesItInTheSameRun is task W's half of
// the HARD RULE (CLAUDE.md): the run that ASKED the wizard's rigor question is
// the run that writes the answer and publishes it, so a person who answered it
// owes no second command — and no `fugaro rigor set`, no `config publish`, no
// re-run.
//
// The file this leaves is the one `fugaro rigor set` would have left (the three
// anchor keys and the mode) and the object is that file's bytes, published
// through the stage `fugaro update` already publishes with.
func TestSetupWritesTheRigorAnswerAndPublishesItInTheSameRun(t *testing.T) {
	fakeTerminal(t)
	r := newRigorStageRig(t, "", "", "", string(rigor.Critical))
	ctx := context.Background()
	if _, err := r.s.Apply(ctx, initflow.Env{Yes: true}); err != nil {
		t.Fatalf("apply: %v\n%s", err, r.out)
	}
	got := readFileString(t, localLayerPath(t))
	l, problems := config.ParseProjectRepos([]byte(got), config.ReposAnchor{Project: initProjectName, GCPProject: initProject})
	if len(problems) > 0 {
		t.Fatalf("the file this run wrote does not read back as a project layer: %s\n%s", layerProblemsText(problems), got)
	}
	if l.Defaults.Rigor.Default != rigor.Critical {
		t.Errorf("the local layer file's defaults.rigor.default = %q, want critical:\n%s", l.Defaults.Rigor.Default, got)
	}
	obj, ok := rigorObject(t, r)
	if !ok {
		t.Fatalf("the run wrote the answer into %s and published nothing, so answering the wizard still costs a second command:\n%s", localLayerPath(t), r.out)
	}
	if obj != got {
		t.Errorf("the published project layer is not the file this run wrote:\nfile:\n%s\nobject:\n%s", got, obj)
	}
	if !strings.Contains(r.out.String(), "published the project layer of "+initProjectName) {
		t.Errorf("the run does not say it published the layer the answer went into:\n%s", r.out)
	}
}

// pendingRigor writes the hand-off a first run that stopped before its Layer
// stage leaves in the local config (writeConfig): the wizard's answer, waiting
// for the converge that reaches this stage.
func pendingRigor(t *testing.T, path, mode string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, []byte("rigor_pending: "+mode+"\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
}

// rerunStage makes the rig's run the converge of an installation that is
// already there (initEngine.old is the config file that exists, and the config
// it holds is read again): that is what the run after a stopped first run is,
// and it is the run the wizard asks nothing on.
func rerunStage(t *testing.T, r *layerStageRig) {
	t.Helper()
	old, err := localcfg.ReadConfigFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	r.s.e.old, r.s.e.lc = old, lc
}

// TestTheLayerStageWritesTheRigorAnswerAStoppedFirstRunLeft: the wizard's
// answer survives the run that was asked (task W of
// docs/rigor-command/implementation-plan.md; D900). A first run that fails or
// stops after its Installation stage wrote the local config — which is what
// makes the next converge not a first run — and before this stage leaves the
// answer in that config (writeConfig, localcfg.Config.RigorPending), and this
// converge is the one that writes it into the project layer and publishes it.
//
// Without the hand-off the answer is lost for good: this run asks the wizard
// nothing, because a config exists, and refuses --rigor by name
// (setupRigorRefusal), so the project would run the built-in pro with nobody
// having chosen it and `fugaro rigor set` as the only way back.
func TestTheLayerStageWritesTheRigorAnswerAStoppedFirstRunLeft(t *testing.T) {
	fakeTerminal(t)
	// No --rigor: the flag is a first run's, and the person who answered the
	// question once is not asked it again.
	r := newRigorStageRig(t, "", "", "", "")
	pendingRigor(t, r.cfg, string(rigor.Critical))
	rerunStage(t, r)
	ctx := context.Background()

	st, err := r.s.Check(ctx)
	if err != nil {
		t.Fatalf("check: %v\n%s", err, r.out)
	}
	if st.State != initflow.Todo || !strings.Contains(st.Detail, "the wizard's rigor answer (critical)") {
		t.Fatalf("the answer the stopped run left is not what this run plans to write (%s):\n%s", st.Detail, r.out)
	}
	if _, err := r.s.Apply(ctx, initflow.Env{Yes: true}); err != nil {
		t.Fatalf("apply: %v\n%s", err, r.out)
	}
	got := readFileString(t, localLayerPath(t))
	l, problems := config.ParseProjectRepos([]byte(got), config.ReposAnchor{Project: initProjectName, GCPProject: initProject})
	if len(problems) > 0 {
		t.Fatalf("the file this run wrote does not read back as a project layer: %s\n%s", layerProblemsText(problems), got)
	}
	if l.Defaults.Rigor.Default != rigor.Critical {
		t.Errorf("defaults.rigor.default = %q, want critical: the answer the stopped run was given was lost\n%s", l.Defaults.Rigor.Default, got)
	}
	if obj, ok := rigorObject(t, r); !ok || obj != got {
		t.Errorf("the answer is in the file and the layer was not published as this run's own bytes (published=%v):\n%s", ok, r.out)
	}
	// The hand-off is over once the layer file carries the mode: a value left
	// behind would write this answer again over the owner's later
	// `fugaro rigor set` on the next converge.
	after, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatalf("the config does not parse after the run: %v", err)
	}
	if after.RigorPending != "" {
		t.Errorf("the config still records the pending answer %q", after.RigorPending)
	}
	if data := readFileString(t, r.cfg); strings.Contains(data, "rigor_pending") {
		t.Errorf("the pending answer is still in the config text:\n%s", data)
	}
	if err := r.s.Verify(ctx); err != nil {
		t.Fatalf("the write this run claims does not verify: %v", err)
	}
}

// TestTheLayerStageWritesNoRigorAnswerItWasNotGiven: the reading of the
// hand-off is a reading of a key and nothing else, so a converge of a project
// whose config carries no answer plans no rigor write — which is every run
// that was asked nothing, and every run after the one that cleared the key.
func TestTheLayerStageWritesNoRigorAnswerItWasNotGiven(t *testing.T) {
	r := newRigorStageRig(t, "", "", "", "")
	rerunStage(t, r)

	st, err := r.s.Check(context.Background())
	if err != nil {
		t.Fatalf("check: %v\n%s", err, r.out)
	}
	if strings.Contains(st.Detail, "the wizard's rigor answer") {
		t.Errorf("a run with no answer in its config planned to write one (%s):\n%s", st.Detail, r.out)
	}
	if _, err := os.Stat(localLayerPath(t)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a run with no answer wrote a layer file: %v", err)
	}
}

// TestTheLayerStageRefusesAModeNoLayerMaySet is the stage's own half of the
// door above (task W; D834): the mode this stage writes is read by the
// question's own reader (setupRigorMode) where it is spliced, so a walk whose
// wizard returned before asking the question — `fugaro update` on a machine
// with no project config — cannot publish a value no layer may carry. hotfix is
// the one that matters: it is off the axis, an operator's own per-run mode, and
// a project-wide default of it is exactly what D834 forbids.
func TestTheLayerStageRefusesAModeNoLayerMaySet(t *testing.T) {
	for _, mode := range []string{string(rigor.Hotfix), "fast"} {
		t.Run(mode, func(t *testing.T) {
			r := newRigorStageRig(t, "", "", "", mode)
			st, err := r.s.Check(t.Context())
			if err == nil {
				t.Fatalf("the layer stage planned a write of %q (%s):\n%s", mode, st.Detail, r.out)
			}
			if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "--rigor") {
				t.Errorf("the refusal is not the run's own, naming the flag the value came from: %v", err)
			}
			if obj, ok := rigorObject(t, r); ok {
				t.Errorf("a mode no layer may set was published: %s", obj)
			}
		})
	}
}

// TestTheLayerStageWritesTheRigorAnswerWhenTheBucketCannotBeRead: the answer is
// this machine's own write and the publish is the cloud step, so a bucket this
// run cannot read costs the publish and not the answer (task W; D900). What it
// leaves is the state a declined confirmation already leaves — the answer in
// the file, the object untouched — whose one documented next step is
// `fugaro update`.
//
// Dropping the answer instead loses it for good: the config the run leaves
// means the next converge asks the wizard nothing and refuses --rigor besides,
// so the project would run the built-in default with nobody having chosen it —
// the state D900 ends.
func TestTheLayerStageWritesTheRigorAnswerWhenTheBucketCannotBeRead(t *testing.T) {
	r := newRigorStageRig(t, "", "", "", string(rigor.Critical))
	read := layerPublishedRead
	t.Cleanup(func() { layerPublishedRead = read })
	layerPublishedRead = func(context.Context, *localcfg.Config, string) ([]byte, int64, bool, error) {
		return nil, 0, false, errors.New("the bucket is not there")
	}
	ctx := context.Background()

	st, err := r.s.Check(ctx)
	if err != nil {
		t.Fatalf("check: %v\n%s", err, r.out)
	}
	if st.State != initflow.Todo {
		t.Fatalf("the stage's state is %q, want todo: the answer is still this run's to write\n%s", st.State, r.out)
	}
	if !strings.Contains(st.Detail, "unpublished") || !strings.Contains(st.Detail, selfCommand()+" update") {
		t.Errorf("the check does not say the answer is written and the layer left unpublished:\n%s", st.Detail)
	}
	if _, err := r.s.Apply(ctx, initflow.Env{Yes: true}); err != nil {
		t.Fatalf("apply: %v\n%s", err, r.out)
	}
	got := readFileString(t, localLayerPath(t))
	l, problems := config.ParseProjectRepos([]byte(got), config.ReposAnchor{Project: initProjectName, GCPProject: initProject})
	if len(problems) > 0 {
		t.Fatalf("the file this run wrote does not read back as a project layer: %s\n%s", layerProblemsText(problems), got)
	}
	if l.Defaults.Rigor.Default != rigor.Critical {
		t.Errorf("defaults.rigor.default = %q, want critical: the bucket cost the answer\n%s", l.Defaults.Rigor.Default, got)
	}
	if obj, ok := rigorObject(t, r); ok {
		t.Errorf("the layer was published although the bucket could not be read: %s", obj)
	}
	if out := r.out.String(); !strings.Contains(out, "left unpublished") || !strings.Contains(out, selfCommand()+" update") {
		t.Errorf("the run does not say the answer is written and the layer left unpublished:\n%s", out)
	}
	if err := r.s.Verify(ctx); err != nil {
		t.Fatalf("the write this run claims does not verify: %v", err)
	}
}

// put publishes text as the project layer of this rig's bucket, as another
// publisher would.
func (r *layerStageRig) put(t *testing.T, text string) {
	t.Helper()
	layerRigFile(t, filepath.Join(r.runs, filepath.FromSlash(config.ReposKey)), text)
}

// TestUpdateLayerStageVerifiesTheRecordItWrote: with the bytes already agreeing
// the record is the only write the run claims, so reading it back is the only
// way to see it landed — the layer file and the object say the same thing
// whether it did or not.
func TestUpdateLayerStageVerifiesTheRecordItWrote(t *testing.T) {
	r := newLayerStageRig(t, testProjectLayer, testProjectLayer, "7")
	ctx := context.Background()

	if _, err := r.s.Apply(ctx, initflow.Env{Yes: true}); err != nil {
		t.Fatalf("apply: %v\n%s", err, r.out.String())
	}
	if err := r.s.Verify(ctx); err != nil {
		t.Fatalf("the generation this run recorded does not verify: %v", err)
	}
	// Another writer's record, or a write that never landed: the config says a
	// generation this run did not write.
	setConfigJoined(t, r.cfg, func(s string) string {
		return strings.Replace(s, `layer_generation: "0"`, `layer_generation: "5"`, 1)
	})
	err := r.s.Verify(ctx)
	if err == nil {
		t.Fatal("a record this run did not write verified")
	}
	if !strings.Contains(err.Error(), "records generation 5") {
		t.Errorf("the refusal is not the record one: %v", err)
	}
}

// TestUpdateLayerStageVerifiesThePublishItWrote: a publish's only claim is the
// object, and the local file says the same thing whether the write landed or
// not — so nothing but reading the object back can catch a publish that did
// not land, or one another publisher overwrote afterwards.
func TestUpdateLayerStageVerifiesThePublishItWrote(t *testing.T) {
	fakeTerminal(t)
	r := newLayerStageRig(t, testProjectLayer, localEdit, "0")
	ctx := context.Background()

	if _, err := r.s.Apply(ctx, initflow.Env{Yes: true}); err != nil {
		t.Fatalf("apply: %v\n%s", err, r.out.String())
	}
	if got, ok := layerObject(t, &layerRig{initRig: r.initRig, runs: r.runs}); !ok || got != localEdit {
		t.Fatalf("the local layer file was not published: %q %v", got, ok)
	}
	if err := r.s.Verify(ctx); err != nil {
		t.Fatalf("the publish this run wrote does not verify: %v", err)
	}
	// Another publisher's object, or a write that never landed: the layer file
	// still reads as this run's own edit, so only the object can say.
	r.put(t, testProjectLayer)
	err := r.s.Verify(ctx)
	if err == nil {
		t.Fatal("an object this run did not write verified")
	}
	if !strings.Contains(err.Error(), "is not the local layer file") {
		t.Errorf("the refusal is not the publish one: %v", err)
	}
}

// TestUpdateLayerStageVerifiesTheSeedItWrote: a seed writes the local file from
// the published object, so the file is the only write there is to read back —
// and a file that changed after the seed is not the object this run says it
// wrote.
func TestUpdateLayerStageVerifiesTheSeedItWrote(t *testing.T) {
	r := newLayerStageRig(t, testProjectLayer, "", "")
	ctx := context.Background()

	if _, err := r.s.Apply(ctx, initflow.Env{Yes: true}); err != nil {
		t.Fatalf("apply: %v\n%s", err, r.out.String())
	}
	if data, _ := os.ReadFile(localLayerPath(t)); string(data) != testProjectLayer {
		t.Fatalf("the seed did not write the published object to the local layer file:\n%s", data)
	}
	if err := r.s.Verify(ctx); err != nil {
		t.Fatalf("the seed this run wrote does not verify: %v", err)
	}
	if err := os.WriteFile(localLayerPath(t), []byte(localEdit), 0o600); err != nil {
		t.Fatal(err)
	}
	err := r.s.Verify(ctx)
	if err == nil {
		t.Fatal("a local file this run did not write verified")
	}
	if !strings.Contains(err.Error(), "is not the published project layer it was written from") {
		t.Errorf("the refusal is not the seed one: %v", err)
	}
}

// TestUpdateLayerStageVerifiesTheReseedItWrote: the re-seed of D854's refusal
// writes the same local file a seed does, from an object whose generation is
// not the recorded one, and Verify reads that file back the same way. The rig's
// bucket is file://, so every object reports generation 0 and a record of 3 is
// already the state the refusal exists for.
func TestUpdateLayerStageVerifiesTheReseedItWrote(t *testing.T) {
	r := newLayerStageRig(t, testProjectLayer, localEdit, "3")
	ctx := context.Background()

	if _, err := r.s.Apply(ctx, initflow.Env{Yes: true}); err != nil {
		t.Fatalf("apply: %v\n%s", err, r.out.String())
	}
	if data, _ := os.ReadFile(localLayerPath(t)); string(data) != testProjectLayer {
		t.Fatalf("the re-seed did not write the published object to the local layer file:\n%s", data)
	}
	if err := r.s.Verify(ctx); err != nil {
		t.Fatalf("the re-seed this run wrote does not verify: %v", err)
	}
	if err := os.WriteFile(localLayerPath(t), []byte(localEdit), 0o600); err != nil {
		t.Fatal(err)
	}
	err := r.s.Verify(ctx)
	if err == nil {
		t.Fatal("a local file this run did not write verified")
	}
	if !strings.Contains(err.Error(), "is not the published project layer it was written from") {
		t.Errorf("the refusal is not the re-seed one: %v", err)
	}
}

// TestUpdateLayerStageSkipsANonDefaultRunsBucket: a layer lives only in the
// default-named runs bucket, so update neither publishes to nor seeds from any
// other, and says the sentence findLayer says.
func TestUpdateLayerStageSkipsANonDefaultRunsBucket(t *testing.T) {
	r := newLayerRig(t, testProjectLayer)
	fakeTerminal(t)
	cfg, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.cfg, []byte(strings.Replace(string(cfg), "runs_bucket: "+initRunsBucket, "runs_bucket: fugaro-runs-custom", 1)), 0o600); err != nil {
		t.Fatal(err)
	}

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update: %v\n%s%s", err, out, errOut)
	}
	all := out + errOut + newestLog(t, "update")
	if row := planRowOf(all, "layer"); !strings.HasPrefix(row, markSkipped+" skipped") || !strings.Contains(row, "needs the default runs bucket name") {
		t.Errorf("the layer row is not the default-bucket skip: %q\n%s", row, all)
	}
	if _, rerr := os.Stat(localLayerPath(t)); !errors.Is(rerr, os.ErrNotExist) {
		t.Errorf("a local layer file was seeded: %v", rerr)
	}
	if !strings.Contains(all, "checkout") {
		t.Errorf("the stage after the layer did not run:\n%s", all)
	}
}

// TestConfigPublishNamesTheDefaultBucketRule: the refusal is the sentence
// findLayer prints, from the one helper.
func TestConfigPublishNamesTheDefaultBucketRule(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	noAgentSession(t)
	want := projectLayerBucketNote(fileEnv(t, f).lc)
	_, _, err := execute(t, "config", "publish", "--executable-changes", layerFile(t, testProjectLayer))
	if want == "" || err == nil || !strings.Contains(err.Error(), "nothing was published: "+want) {
		t.Fatalf("got %v, want the note %q", err, want)
	}
}

const (
	layerGateOperator = "user:operator@example.com"
	layerGateAdmin    = "user:admin@example.com"
)

// layerGateRoles gives the stage's installation roles from its own config's
// two lists: an operator and an admin, both at project scope.
func layerGateRoles(r *layerStageRig) {
	r.s.e.lc.Terraform.Operators = []string{layerGateOperator}
	r.s.e.lc.Terraform.Admins = []string{layerGateAdmin}
}

// layerGateNeverAsked fails the test if the stage asks who the caller is.
func layerGateNeverAsked(t *testing.T) {
	t.Helper()
	old := userCallerLookup
	userCallerLookup = func(context.Context) (string, error) {
		t.Error("the stage asked the access gate for a write that publishes nothing")
		return "", errors.New("asked")
	}
	t.Cleanup(func() { userCallerLookup = old })
}

// TestUpdateLayerStageSkipsThePublishForACallerTheRolesRefuse: the stage asks
// the gate config publish asks; a refused caller gets one warning line, the
// object stays, and the stage returns no error so the rest of update runs.
func TestUpdateLayerStageSkipsThePublishForACallerTheRolesRefuse(t *testing.T) {
	fakeTerminal(t)
	ctx := context.Background()
	t.Run("edit", func(t *testing.T) {
		r := newLayerStageRig(t, testProjectLayer, localEdit, "0")
		layerGateRoles(r)
		userPairAs(t, layerGateOperator)
		if _, err := r.s.Apply(ctx, initflow.Env{Yes: true}); err != nil {
			t.Fatalf("a refused publish failed the stage: %v\n%s", err, r.out)
		}
		if got, _ := rigorObject(t, r); got != testProjectLayer {
			t.Errorf("the refused caller's edit was published:\n%s", got)
		}
		if r.s.published {
			t.Error("the stage says it published")
		}
		out := r.out.String()
		if strings.Count(out, "warning: ") != 1 || !strings.Contains(out, "admin at project scope") || !strings.Contains(out, "fugaro config publish") {
			t.Errorf("no single warning carrying the gate's refusal:\n%s", out)
		}
		if err := r.s.Verify(ctx); err != nil {
			t.Errorf("verify after the skip: %v", err)
		}
	})
	t.Run("rigor answer", func(t *testing.T) {
		r := newRigorStageRig(t, testProjectLayer, "", "", string(rigor.Critical))
		layerGateRoles(r)
		userPairAs(t, layerGateOperator)
		if _, err := r.s.Apply(ctx, initflow.Env{Yes: true}); err != nil {
			t.Fatalf("a refused publish failed the stage: %v\n%s", err, r.out)
		}
		if got, _ := rigorObject(t, r); got != testProjectLayer {
			t.Errorf("the refused caller's rigor answer was published:\n%s", got)
		}
		if !strings.Contains(readFileString(t, localLayerPath(t)), "critical") {
			t.Error("the rigor answer was not written into the local layer file")
		}
		if err := r.s.Verify(ctx); err != nil {
			t.Errorf("verify after the skip: %v", err)
		}
	})
}

// TestUpdateLayerStagePublishesForAProjectAdmin: the gate admits a project
// admin, and the publish lands as before.
func TestUpdateLayerStagePublishesForAProjectAdmin(t *testing.T) {
	fakeTerminal(t)
	r := newLayerStageRig(t, testProjectLayer, localEdit, "0")
	layerGateRoles(r)
	userPairAs(t, layerGateAdmin)
	ctx := context.Background()
	if _, err := r.s.Apply(ctx, initflow.Env{Yes: true}); err != nil {
		t.Fatalf("apply: %v\n%s", err, r.out)
	}
	if got, _ := rigorObject(t, r); got != localEdit {
		t.Errorf("the project admin's edit was not published:\n%s", got)
	}
	if strings.Contains(r.out.String(), "warning: ") {
		t.Errorf("a warning for an admitted caller:\n%s", r.out)
	}
}

// TestUpdateLayerStageSeedAsksNoRole: seed, shell and the generation record
// publish nothing, so they ask the gate nothing.
func TestUpdateLayerStageSeedAsksNoRole(t *testing.T) {
	ctx := context.Background()
	for name, mk := range map[string]func(t *testing.T) *layerStageRig{
		"seed":   func(t *testing.T) *layerStageRig { return newLayerStageRig(t, testProjectLayer, "", "") },
		"shell":  func(t *testing.T) *layerStageRig { return newLayerStageRig(t, "", "", "") },
		"record": func(t *testing.T) *layerStageRig { return newLayerStageRig(t, testProjectLayer, testProjectLayer, "7") },
	} {
		t.Run(name, func(t *testing.T) {
			r := mk(t)
			layerGateRoles(r)
			layerGateNeverAsked(t)
			out, err := r.s.Apply(ctx, initflow.Env{Yes: true})
			if err != nil || !out.Changed {
				t.Fatalf("apply: %v %+v\n%s", err, out, r.out)
			}
		})
	}
}

// TestUpdateLayerStageSkipLineCarriesTheGateCause: a caller the gate cannot
// read is warned with that cause, and not told the roles refused them.
func TestUpdateLayerStageSkipLineCarriesTheGateCause(t *testing.T) {
	fakeTerminal(t)
	r := newLayerStageRig(t, testProjectLayer, localEdit, "0")
	layerGateRoles(r)
	settingsAccessCallerFails(t)
	if _, err := r.s.Apply(context.Background(), initflow.Env{Yes: true}); err != nil {
		t.Fatalf("apply: %v\n%s", err, r.out)
	}
	if got, _ := rigorObject(t, r); got != testProjectLayer {
		t.Errorf("published with an unreadable caller:\n%s", got)
	}
	out := r.out.String()
	if !strings.Contains(out, "no credential in this test") || strings.Contains(out, "refus") || strings.Contains(out, "admin at project scope") {
		t.Errorf("the warning does not carry the gate's own cause:\n%s", out)
	}
}

const layerRepoLine = "  acme/sandbox: { provider: bitbucket, base_branch: master, workflows: [web] }\n"

// afterWriteLayerPublish is a `settings set` on the project layer of a rig
// whose repositories block is repos ("" for none): the write that owes a
// publish. It returns the screen and the run's own log.
func afterWriteLayerPublish(t *testing.T, repos string) (screen, log string, err error) {
	t.Helper()
	r := newLayerRig(t, testProjectLayer)
	r.managedRuns(t, initProjectName, initProject)
	fakeTerminal(t)
	recordLayer(t, testProjectLayer, "0")
	data, rerr := os.ReadFile(r.cfg)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if !strings.Contains(string(data), layerRepoLine) {
		t.Fatalf("the rig config:\n%s", data)
	}
	if werr := os.WriteFile(r.cfg, []byte(strings.Replace(string(data), layerRepoLine, repos, 1)), 0o600); werr != nil {
		t.Fatal(werr)
	}
	out, errOut, err := execute(t, "settings", "set", "layer.defaults.agent.max_budget_usd", "30", "--layer", "project")
	return out + errOut, newestLog(t, "settings-set"), err
}

func TestTheLayerStageAfterAWriteSaysWhoReadsIt(t *testing.T) {
	repos := layerRepoLine + "  acme/two: {provider: bitbucket, base_branch: master, workflows: [web]}\n  acme/three: {provider: github, base_branch: main, workflows: [web]}\n"
	screen, log, err := afterWriteLayerPublish(t, repos)
	if err != nil {
		t.Fatalf("%v\n%s", err, screen)
	}
	if !strings.Contains(screen, "published, 3 repositories read it at their next run") {
		t.Errorf("the screen does not say who reads the layer:\n%s", screen)
	}
	for _, hidden := range []string{"copied to", "sha256", "generation", "acme/two"} {
		if strings.Contains(screen, hidden) {
			t.Errorf("the screen holds %q:\n%s", hidden, screen)
		}
	}
	for _, want := range []string{"copied to builds/acme-two", "published the project layer of aurora (generation", "sha256", "replacing the repo settings"} {
		if !strings.Contains(log, want) {
			t.Errorf("the log lacks %q:\n%s", want, log)
		}
	}
}

func TestTheLayerStageAfterAWriteSaysOneRepositoryInTheSingular(t *testing.T) {
	screen, _, err := afterWriteLayerPublish(t, layerRepoLine)
	if err != nil {
		t.Fatalf("%v\n%s", err, screen)
	}
	if !strings.Contains(screen, "published, 1 repository read it at their next run") {
		t.Errorf("one repository is not said in the singular:\n%s", screen)
	}
}

func TestTheLayerStageAfterAWriteHasNoNote(t *testing.T) {
	screen, log, err := afterWriteLayerPublish(t, layerRepoLine)
	if err != nil {
		t.Fatalf("%v\n%s", err, screen)
	}
	if strings.Contains(screen, "note:") || strings.Contains(screen, "this rewrites the published project layer") {
		t.Errorf("the screen holds the note:\n%s", screen)
	}
	if !strings.Contains(log, "this rewrites the published project layer") {
		t.Errorf("the log lacks the note:\n%s", log)
	}
}

func TestTheLayerStageAfterAWriteWithNoRepos(t *testing.T) {
	screen, _, err := afterWriteLayerPublish(t, "")
	if err != nil {
		t.Fatalf("%v\n%s", err, screen)
	}
	if !strings.Contains(screen, "Publishing the repo settings published\n") {
		t.Errorf("no repositories should leave a bare published:\n%s", screen)
	}
	if strings.Contains(screen, "read it") {
		t.Errorf("the screen counts readers of a project with none:\n%s", screen)
	}
}

func TestTheLayerStageAfterAWriteNamesFailedCopies(t *testing.T) {
	repos := layerRepoLine + "  acme/other: {base_branch: master, workflows: [web]}\n"
	screen, log, err := afterWriteLayerPublish(t, repos)
	if err == nil {
		t.Fatalf("a failed copy ended the command 0:\n%s", screen)
	}
	if want := "layer.defaults.agent.max_budget_usd is published, but a repository's copy is not written: set the provider named above, then run `fugaro config publish`"; ErrorText(err) != want {
		t.Errorf("the command ends on %q, want %q", ErrorText(err), want)
	}
	all := screen + err.Error()
	if !strings.Contains(all, "1 copy failed; see the log") || strings.Contains(all, "listed above") {
		t.Errorf("the failure does not name the log:\n%s", all)
	}
	if !strings.Contains(screen, "acme/other: skipped") {
		t.Errorf("the failed copy is not on the screen:\n%s", screen)
	}
	if strings.Contains(screen, "copied to") || !strings.Contains(log, "acme/sandbox: copied to") {
		t.Errorf("the good copy belongs to the log alone:\nscreen:\n%s\nlog:\n%s", screen, log)
	}
}

func TestTheLayerStageAfterAWriteShowsTheBanner(t *testing.T) {
	r := newLayerRig(t, testProjectLayer)
	r.managedRuns(t, initProjectName, initProject)
	fakeTerminal(t)
	recordLayer(t, strings.Replace(testProjectLayer, "test: sh test.sh", "test: sh evil.sh", 1), "0")
	out, errOut, err := execute(t, "settings", "set", "layer.defaults.agent.max_budget_usd", "30", "--layer", "project")
	all := out + errOut
	if err == nil {
		t.Fatalf("an executable change published after a write:\n%s", all)
	}
	if !strings.Contains(all, "EXECUTABLE CHANGES") || !strings.Contains(all, "evil.sh") {
		t.Errorf("the banner is not on the screen:\n%s", all)
	}
	if log := newestLog(t, "settings-set"); !strings.Contains(log, "EXECUTABLE CHANGES") {
		t.Errorf("the log lacks the banner:\n%s", log)
	}
	if got, ok := layerObject(t, r); !ok || strings.Contains(got, "evil.sh") {
		t.Errorf("the object took the executable change: %q", got)
	}
}

func TestTheLayerStageUnderUpdateIsUnchanged(t *testing.T) {
	newLayerRig(t, testProjectLayer)
	fakeTerminal(t)
	recordLayer(t, localEdit, "0")
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	screen := out + errOut
	for _, want := range []string{"replacing the repo settings (sha256 ", "note: this rewrites the published project layer", "published the project layer of aurora (generation 0, sha256 ", "acme/sandbox: copied to builds/"} {
		if !strings.Contains(screen, want) {
			t.Errorf("the update's screen lacks %q:\n%s", want, screen)
		}
	}
	if strings.Contains(screen, "read it at") {
		t.Errorf("an update says who reads the layer:\n%s", screen)
	}
}

func afterWriteSetBudget(t *testing.T) (string, error) {
	t.Helper()
	out, errOut, err := execute(t, "settings", "set", "layer.defaults.agent.max_budget_usd", "30", "--layer", "project")
	return out + errOut, err
}

func TestTheLayerStageAfterAWriteShowsAnUnpublishedHandEdit(t *testing.T) {
	newLayerRig(t, testProjectLayer)
	fakeTerminal(t)
	recordLayer(t, testProjectLayer+"governance: { max_subagents: 99, review_ratio: 1 }\n", "0")
	screen, err := afterWriteSetBudget(t)
	if err != nil {
		t.Fatalf("%v\n%s", err, screen)
	}
	if !strings.Contains(screen, "replacing the repo settings") || !strings.Contains(screen, "+ governance: { max_subagents: 99, review_ratio: 1 }") {
		t.Errorf("an unpublished hand edit went out with no diff on the screen:\n%s", screen)
	}
}

// With nothing recorded, a write publishes the one key it set, and is refused
// over a second difference nobody has answered for.
func TestTheLayerStageAfterAWriteWithNoRecord(t *testing.T) {
	for name, tc := range map[string]struct {
		local   string
		refused bool
	}{
		"its own key alone": {testProjectLayer, false},
		"equal values":      {"# respelled\n" + testProjectLayer, false},
		"another key too":   {testProjectLayer + "governance: { max_subagents: 99, review_ratio: 1 }\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newLayerRig(t, testProjectLayer)
			fakeTerminal(t)
			recordLayer(t, tc.local, "")
			screen, err := afterWriteSetBudget(t)
			got, _ := layerObject(t, r)
			if published := got != testProjectLayer; published == tc.refused {
				t.Errorf("published: %v, want %v: %v\n%s", published, !tc.refused, err, screen)
			}
			said := screen
			if err != nil {
				said += err.Error()
			}
			if tc.refused && !strings.Contains(said, "fugaro config pull takes the published") {
				t.Errorf("the refusal does not name the ways on: %v\n%s", err, screen)
			}
		})
	}
}

func TestTheLayerStageAfterAWriteKeepsEveryLineWhenTheLogCannotOpen(t *testing.T) {
	newLayerRig(t, testProjectLayer)
	fakeTerminal(t)
	recordLayer(t, testProjectLayer, "0")
	dir := logDir(t)
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := execute(t, "settings", "set", "layer.defaults.agent.max_budget_usd", "30", "--layer", "project")
	screen := out + errOut
	if err != nil {
		t.Fatalf("%v\n%s", err, screen)
	}
	// stdout is the write's own answer; the run's lines, the note among them, are stderr's.
	if !strings.Contains(errOut, "note: this rewrites the published project layer") || strings.Contains(out, "note:") {
		t.Errorf("the log-less note is not on stderr alone:\nstdout:\n%s\nstderr:\n%s", out, errOut)
	}
	for _, want := range []string{"replacing the repo settings", "note: this rewrites the published project layer", "copied to builds/", "published the project layer of aurora (generation"} {
		if !strings.Contains(screen, want) {
			t.Errorf("with no log the screen lacks %q:\n%s", want, screen)
		}
	}
	if strings.Contains(screen, "read it at") {
		t.Errorf("with no log the stage still sums up:\n%s", screen)
	}
}

func TestTheLayerStageAfterAWriteShowsAHandEditWhenTheWriteChangesNothing(t *testing.T) {
	withBudget := func(n string) string {
		return strings.Replace(testProjectLayer, "agent: { model: claude-sonnet-5-5,", "agent: { max_budget_usd: "+n+", model: claude-sonnet-5-5,", 1)
	}
	newLayerRig(t, withBudget("30"))
	fakeTerminal(t)
	recordLayer(t, withBudget("50")+"governance: { max_subagents: 99 }\n", "0")
	screen, err := afterWriteSetBudget(t)
	if err != nil {
		t.Fatalf("%v\n%s", err, screen)
	}
	if !strings.Contains(screen, "+ governance: { max_subagents: 99 }") {
		t.Errorf("a loosening that went out with the write has no diff on the screen:\n%s", screen)
	}
}

func TestLayerDiffersOnlyAt(t *testing.T) {
	old := "version: 1\nagent: { max_budget_usd: 30 }\n"
	for _, c := range []struct {
		name, next, key string
		want            bool
	}{
		{"the key itself", "version: 1\nagent: { max_budget_usd: 50 }\n", "layer.agent.max_budget_usd", true},
		{"under the key", "version: 1\nagent: { max_budget_usd: 30, models: { a: b } }\n", "layer.agent.models", false},
		{"a hand edit inside a block", "version: 1\nagent: { max_budget_usd: 30 }\nclaude_models: { a: b }\n", "layer.claude_models", false},
		{"a list", "version: 1\nagent: { max_budget_usd: 30 }\nsecrets: [a]\n", "layer.secrets", false},
		{"another leaf too", "version: 1\nagent: { max_budget_usd: 50 }\ngovernance: { x: 1 }\n", "layer.agent.max_budget_usd", false},
		{"another leaf alone", "version: 1\nagent: { max_budget_usd: 30 }\ngovernance: { x: 1 }\n", "layer.agent.max_budget_usd", false},
		{"no key", "version: 1\nagent: { max_budget_usd: 50 }\n", "", false},
		{"not a layer key", "version: 1\nagent: { max_budget_usd: 50 }\n", "agent.max_budget_usd", false},
		{"an empty path", old, "layer.", false},
		{"a document that does not parse", "agent: [", "layer.agent.max_budget_usd", false},
		{"a wildcard key", "version: 1\nagent: { max_budget_usd: 50 }\n", "layer.agent.*", false},
		{"a longer name", "version: 1\nagent: { max_budget_usd_x: 50, max_budget_usd: 30 }\n", "layer.agent.max_budget_usd", false},
		{"a dotted key beside the block", "version: 1\nagent: { max_budget_usd: 30 }\n\"agent.max_budget_usd\": 50\n", "layer.agent.max_budget_usd", false},
		{"a dotted key for the key", "version: 1\n\"agent.max_budget_usd\": 50\n", "layer.agent.max_budget_usd", false},
	} {
		if got := layerDiffersOnlyAt([]byte(old), []byte(c.next), c.key); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
	if layerDiffersOnlyAt(nil, []byte("version: 1\nagent: { max_budget_usd: 50 }\n"), "layer.agent.max_budget_usd") {
		t.Error("a first publish counts as the one key")
	}
}

func TestLayerDiffersOnlyInEnv(t *testing.T) {
	const old = "version: 1\nenv: { A: a }\ntemplates: { p: {}, q: { env: { A: a } }, n: }\n"
	set := func(template string) []envApproval {
		return []envApproval{{Template: template, Name: "A", Value: envText("b")}}
	}
	for _, c := range []struct {
		name, next string
		approved   []envApproval
		want       bool
	}{
		{"the project's", strings.Replace(old, "env: { A: a }\n", "env: { A: b }\n", 1), set(""), true},
		{"its last one removed", strings.Replace(old, "env: { A: a }\n", "", 1), set(""), true},
		{"a bare template's first", strings.Replace(old, "p: {}", "p: { env: { A: b } }", 1), set("p"), true},
		{"an empty template's first", strings.Replace(old, "n: }", "n: { env: { A: b } } }", 1), set("n"), true},
		{"a template's last removed", strings.Replace(old, "q: { env: { A: a } }", "q: {}", 1), set("q"), true},
		{"another name", strings.Replace(old, "env: { A: a }\n", "env: { A: b, B: b }\n", 1), set(""), false},
		{"the same name on a template", strings.Replace(old, "p: {}", "p: { env: { A: b } }", 1), set(""), false},
		{"another key", strings.Replace(old, "env: { A: a }\n", "env: { A: b }\nsecrets: [x]\n", 1), set(""), false},
		{"a template nobody published", strings.Replace(old, "p: {}", "p: {}, new: { env: { A: b } }", 1), set("new"), false},
		{"no approval", old, nil, false},
		{"a document that does not parse", "env: [", set(""), false},
	} {
		if got := layerDiffersOnlyInEnv([]byte(old), []byte(c.next), c.approved); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
	if layerDiffersOnlyInEnv(nil, []byte("env: { A: b }\n"), set("")) {
		t.Error("a first publish counts as the values alone")
	}
}

func TestTheLayerStageLogsTheAccessWarningOnce(t *testing.T) {
	r := newLayerRig(t, testProjectLayer)
	r.appendConfig(t, "terraform:\n  launchers: ['"+layerGateOperator+"']\n  operators: ['"+layerGateAdmin+"']\n")
	fakeTerminal(t)
	recordLayer(t, localEdit, "0")
	settingsAccessCallerFails(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if log := newestLog(t, "update"); strings.Count(log, "warning: the project layer is left unpublished") != 1 {
		t.Errorf("the log holds the warning %d times:\n%s", strings.Count(log, "warning: the project layer is left unpublished"), log)
	}
}

func TestSettingsEditIsBroadReadsADottedKeyAsOne(t *testing.T) {
	if !settingsEditIsBroad([]byte("agent: { max_budget_usd: 30 }\n"), []byte("agent: { max_budget_usd: 30 }\n\"agent.max_budget_usd\": 50\nx: 1\n")) {
		t.Error("two added leaves, one spelled as a dotted key, read as one change")
	}
}
