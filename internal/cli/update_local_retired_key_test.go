package cli

//fugaro:labels update,layer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/managed"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// localRetiredRig is an update whose published layer another machine already
// migrated: base, still writing the retired key, is the generation before it.
type localRetiredRig struct {
	*layerRig
	b    *layerMergeRig
	path string
	base int64 // the generation that still writes the key
	gen  int64 // the published, migrated one
}

const retiredLayerComment = "# the owner's own note\n"

func retiredLayer() string { return retiredLayerComment + layerWithRoles("auth: api-key") }

func newLocalRetiredRig(t *testing.T) *localRetiredRig {
	t.Helper()
	r := newLayerRig(t, testProjectLayer)
	b, _ := layerOnGCS(t)
	old := sharedBucketOpener
	t.Cleanup(func() { sharedBucketOpener = old })
	sharedBucketOpener = openRecordBucket
	oldCloud := openCloudBucket
	t.Cleanup(func() { openCloudBucket = oldCloud })
	openCloudBucket = openRecordBucket
	marker := readFileString(t, filepath.Join(r.runs, filepath.FromSlash(infra.ProjectMarkerObject)))
	if _, err := b.b.Create(t.Context(), infra.ProjectMarkerObject, []byte(marker), "application/json"); err != nil {
		t.Fatal(err)
	}
	base := b.moveBucket(t, retiredLayer())
	gen := b.moveBucket(t, layerAfterUpdate(t, retiredLayer()))
	return &localRetiredRig{layerRig: r, b: b, path: localLayerPath(t), base: base, gen: gen}
}

// converges runs one update and checks the local file, the object and the
// record agree, `config status` says so, and a second update changes nothing.
func (r *localRetiredRig) converges(t *testing.T) string {
	t.Helper()
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("one update did not converge: %v\n%s%s", err, out, errOut)
	}
	file, object := readFileString(t, r.path), r.b.bucketText(t)
	if file != object {
		t.Errorf("the local file is not the published layer:\n%s", lineDiff(object, file))
	}
	if strings.Contains(file, "auth:") || !strings.Contains(file, retiredLayerComment) || !strings.Contains(file, "claude-sonnet-5-5") {
		t.Errorf("the update kept the retired key, or lost a comment or another key:\n%s", file)
	}
	r.statusIsClean(t)
	before := r.b.generation(t)
	if o, e, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("the second update: %v\n%s%s", err, o, e)
	}
	if got := readFileString(t, r.path); got != file {
		t.Errorf("the second update rewrote the local file:\n%s", lineDiff(file, got))
	}
	if got := r.b.generation(t); got != before {
		t.Errorf("the second update published again: generation %d, then %d", before, got)
	}
	return out + errOut
}

func (r *localRetiredRig) statusIsClean(t *testing.T) {
	t.Helper()
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if want := strconv.FormatInt(r.b.generation(t), 10); lc.LayerGeneration != want {
		t.Errorf("the recorded generation is %q, want the published %s", lc.LayerGeneration, want)
	}
	s, err := cfgSessionFor(t.Context(), lc)
	if err != nil {
		t.Fatal(err)
	}
	defer s.b.Close()
	st, err := s.status(t.Context(), s.layer)
	if err != nil {
		t.Fatalf("config status: %v", err)
	}
	if st.words() != "up to date" {
		t.Errorf("config status says %q, want up to date", st.words())
	}
}

// backedUp checks that a backup beside the file holds the bytes it had.
func (r *localRetiredRig) backedUp(t *testing.T, want string) {
	t.Helper()
	backups, err := filepath.Glob(r.path + ".bak-*")
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range backups {
		if readFileString(t, b) == want {
			return
		}
	}
	t.Errorf("no backup holds the file as the owner left it: %v", backups)
}

func (r *layerMergeRig) generation(t *testing.T) int64 {
	t.Helper()
	_, gen, err := r.b.Read(t.Context(), config.ReposKey)
	if err != nil {
		t.Fatal(err)
	}
	return gen
}

func (r *localRetiredRig) agentSession(t *testing.T) {
	t.Helper()
	labelled(r.crm, initProject)
	layerRigFile(t, filepath.Join(r.runs, filepath.FromSlash(managed.MarkerObject)), `{"version":1,"gcp_project":"`+initProject+`"}`)
	t.Setenv("CLAUDECODE", "1")
}

// TestUpdateStripsALocalRetiredKeyThePublishedLayerLost: a retired key only
// the local file still writes is taken out by one update (#6736).
func TestUpdateStripsALocalRetiredKeyThePublishedLayerLost(t *testing.T) {
	edit := func(s string) string {
		return strings.Replace(s, layerMergeRounds, "review_rounds: 2, "+layerMergeRounds, 1)
	}
	for name, tc := range map[string]struct {
		local    string
		recorded func(*localRetiredRig) string
		edited   bool
	}{
		"another machine migrated": {retiredLayer(), func(r *localRetiredRig) string { return strconv.FormatInt(r.base, 10) }, false},
		"the file is edited":       {edit(retiredLayer()), func(r *localRetiredRig) string { return strconv.FormatInt(r.base, 10) }, true},
		"the retired value is edited": {
			strings.Replace(edit(retiredLayer()), "api-key", "oauth", 1),
			func(r *localRetiredRig) string { return strconv.FormatInt(r.base, 10) }, true},
		"no recorded generation": {retiredLayer(), func(*localRetiredRig) string { return "" }, false},
		"the key added by hand":  {retiredLayer(), func(r *localRetiredRig) string { return strconv.FormatInt(r.gen, 10) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := newLocalRetiredRig(t)
			fakeTerminal(t)
			recordLayer(t, tc.local, tc.recorded(r))
			r.converges(t)
			r.backedUp(t, tc.local)
			if got := strings.Contains(readFileString(t, r.path), "review_rounds: 2"); got != tc.edited {
				t.Errorf("the owner's edit is in the file: %v, want %v", got, tc.edited)
			}
			if !tc.edited && r.b.generation(t) != r.gen {
				t.Error("an update with no edit published the layer again")
			}
		})
	}
}

// TestUpdateStripsALocalRetiredKeyInAnAgentsSession: the file and the record
// are this machine's own, so a session converges with no step left to a person.
func TestUpdateStripsALocalRetiredKeyInAnAgentsSession(t *testing.T) {
	for name, recorded := range map[string]func(*localRetiredRig) int64{
		"another machine migrated": func(r *localRetiredRig) int64 { return r.base },
		"the key added by hand":    func(r *localRetiredRig) int64 { return r.gen },
	} {
		t.Run(name, func(t *testing.T) {
			r := newLocalRetiredRig(t)
			r.agentSession(t)
			recordLayer(t, retiredLayer(), strconv.FormatInt(recorded(r), 10))
			r.converges(t)
			if r.b.generation(t) != r.gen {
				t.Error("an agent's session published the layer")
			}
		})
	}
}

// TestAnAgentsSessionLeavesThePublishedRetiredKey: where the published copy
// still writes the key, a session strips its own file, leaves the object to the
// owner, and the owner's one update then converges.
func TestAnAgentsSessionLeavesThePublishedRetiredKey(t *testing.T) {
	r := newLocalRetiredRig(t)
	r.gen = r.b.moveBucket(t, retiredLayer())
	r.agentSession(t)
	recordLayer(t, retiredLayer(), strconv.FormatInt(r.gen, 10))
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil || !strings.Contains(out+errOut, "still writes defaults."+retiredAuthKey) {
		t.Errorf("the owner's step is not named: %v\n%s%s", err, out, errOut)
	}
	if r.b.generation(t) != r.gen {
		t.Error("an agent's session published the layer")
	}
	if got := readFileString(t, r.path); got != layerAfterUpdate(t, retiredLayer()) {
		t.Errorf("the session left the local file as:\n%s", got)
	}
	t.Setenv("CLAUDECODE", "")
	fakeTerminal(t)
	r.converges(t)
}

// TestUpdateStripsALocalRetiredKeyNeverPublished: the file loses the key, and
// its first publish meets the ordinary gate on executable keys.
func TestUpdateStripsALocalRetiredKeyNeverPublished(t *testing.T) {
	plain := strings.Split(retiredLayer(), "templates:")[0]
	for name, tc := range map[string]struct {
		local   string
		refused bool
	}{"no commands": {plain, false}, "commands": {retiredLayer(), true}} {
		t.Run(name, func(t *testing.T) {
			r := newLayerRig(t, "")
			fakeTerminal(t)
			recordLayer(t, tc.local, "")
			out, errOut, err := executeStdin(t, "", "update")
			want := layerAfterUpdate(t, tc.local)
			if got := readFileString(t, localLayerPath(t)); got != want {
				t.Errorf("the local file:\n%s", lineDiff(want, got))
			}
			got, published := layerObject(t, r)
			if tc.refused {
				if err == nil || published || !strings.Contains(out+errOut+err.Error(), "config publish --executable-changes") {
					t.Errorf("a first publish of commands went ahead, or named no fix: %v\n%s%s", err, out, errOut)
				}
				return
			}
			if err != nil || got != want {
				t.Errorf("one update did not publish the file: %v\n%s%s", err, out, errOut)
			}
		})
	}
}

// TestUpdateRefusesALocalLayerWrongBeyondTheRetiredKey: what is left wrong is
// the cause the update names, and the retired key is not.
func TestUpdateRefusesALocalLayerWrongBeyondTheRetiredKey(t *testing.T) {
	r := newLocalRetiredRig(t)
	fakeTerminal(t)
	recordLayer(t, retiredLayer()+"nonsense: 1\n", strconv.FormatInt(r.base, 10))
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil {
		t.Fatalf("an invalid local file was accepted:\n%s%s", out, errOut)
	}
	if !strings.Contains(err.Error(), "nonsense") || strings.Contains(err.Error(), "auth") {
		t.Errorf("the refusal does not name its real cause: %v", err)
	}
	if r.b.generation(t) != r.gen {
		t.Error("a refused file was published")
	}
}

// TestJobsPausedReadsPastALocalRetiredKey: the installation's options are read
// before the update strips the file, and a stopped schedule must stay stopped.
func TestJobsPausedReadsPastALocalRetiredKey(t *testing.T) {
	r := newLayerRig(t, "")
	text := retiredLayer() + "jobs:\n  catalog_check: { paused: true }\n"
	recordLayer(t, text, "0")
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, catalog := jobsPaused(lc); catalog == nil || !*catalog {
		t.Error("the file's stopped catalog check was read as no answer")
	}
	if got := readFileString(t, localLayerPath(t)); got != text {
		t.Errorf("a read changed the file:\n%s", lineDiff(text, got))
	}
}

// layerNewer is retiredLayer as another machine left it: a newer value, and no
// commands, so that no gate on them is what protects the bucket below.
func layerNewer(rounds string) string {
	plain, _, _ := strings.Cut(retiredLayer(), "templates:")
	return strings.Replace(plain, layerMergeRounds, "review_rounds: "+rounds+", "+layerMergeRounds, 1)
}

// TestUpdateStillRefusesARealLayerConflict: a retired key hides no other key
// changed on both sides, at the pin and at the publish.
func TestUpdateStillRefusesARealLayerConflict(t *testing.T) {
	r := newLocalRetiredRig(t)
	fakeTerminal(t)
	theirs := layerAfterUpdate(t, layerNewer("7"))
	r.b.moveBucket(t, theirs)
	recordLayer(t, layerNewer("2"), strconv.FormatInt(r.base, 10))
	_, _, err := executeStdin(t, "", "update")
	if err == nil || !strings.Contains(err.Error(), "layer changed here and in the bucket (defaults.agent.review_rounds)") {
		t.Errorf("the pin did not refuse the conflict: %v", err)
	}
	if got := readFileString(t, r.path); got != layerNewer("2") {
		t.Errorf("a refused update changed the file:\n%s", got)
	}

	// The publish answers for itself, for a run the pin did not judge.
	l, ps := config.ParseProjectRepos([]byte(layerAfterUpdate(t, layerNewer("2"))), config.ReposAnchor{})
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := publishRepos(t.Context(), io.Discard, r.b.b, l, false, nil, layerRecord{lc: lc, file: r.path}, nil); err == nil || !strings.Contains(err.Error(), "another publisher changed 1 key") {
		t.Errorf("the publish did not refuse the conflict: %v", err)
	}
	if got := r.b.bucketText(t); got != theirs {
		t.Errorf("a refused conflict changed the bucket:\n%s", got)
	}
}

// TestUpdateMovesAndStripsInOneRun: the settings are still under their old
// names and the local file holds the key; one update moves and strips.
func TestUpdateMovesAndStripsInOneRun(t *testing.T) {
	clean := layerAfterUpdate(t, retiredLayer())
	for name, tc := range map[string]struct {
		old      []string // the old object's generations; the first is the recorded one
		current  string   // the object under its new name
		recorded bool
		oldFile  bool
		want     string
	}{
		"old object with the key":               {[]string{retiredLayer()}, "", true, true, clean},
		"old object with the key, file renamed": {[]string{retiredLayer()}, "", true, false, clean},
		"old object clean, older record":        {[]string{retiredLayer(), clean}, "", true, true, clean},
		"old object clean, file renamed":        {[]string{retiredLayer(), clean}, "", true, false, clean},
		"key back in the old object":            {[]string{clean, retiredLayer()}, "", true, true, clean},
		"old object, no record":                 {[]string{clean}, "", false, true, clean},
		"old object, no record, file renamed":   {[]string{clean}, "", false, false, clean},
		"new object":                            {nil, clean, false, true, clean},
	} {
		t.Run(name, func(t *testing.T) {
			r := newLocalRetiredRig(t)
			fakeTerminal(t)
			ctx := t.Context()
			if err := r.b.b.Delete(ctx, config.ReposKey); err != nil {
				t.Fatal(err)
			}
			recorded := ""
			for i, text := range tc.old {
				if i == 0 {
					gen, err := r.b.b.Create(ctx, legacyReposKey, []byte(text), "application/yaml")
					if err != nil {
						t.Fatal(err)
					}
					if tc.recorded {
						recorded = strconv.FormatInt(gen, 10)
					}
					continue
				}
				r.b.putLegacy(t, text)
			}
			if tc.current != "" {
				if _, err := r.b.b.Create(ctx, config.ReposKey, []byte(tc.current), "application/yaml"); err != nil {
					t.Fatal(err)
				}
			}
			recordLayer(t, retiredLayer(), recorded)
			if tc.oldFile {
				if err := os.Rename(r.path, legacyPath(t)); err != nil {
					t.Fatal(err)
				}
			}
			if said := r.converges(t); strings.Contains(said, "nothing was published") || strings.Contains(said, "aurora.repos.yaml still writes") {
				t.Errorf("an update that worked warned that it did not:\n%s", said)
			}
			if got := r.b.bucketText(t); got != tc.want {
				t.Errorf("the published settings:\n%s", lineDiff(tc.want, got))
			}
			if _, err := r.b.text(t, legacyReposKey); err == nil {
				t.Error("the old object is still there")
			}
		})
	}
}

// TestUpdateMovesEffortsOutOfAFileThatOnlyDiffersByThem: the bucket already
// lost the level efforts, so the file loses them too and the crafts take them.
func TestUpdateMovesEffortsOutOfAFileThatOnlyDiffersByThem(t *testing.T) {
	for name, recorded := range map[string]func(*localRetiredRig) int64{
		"an older record":  func(r *localRetiredRig) int64 { return r.base },
		"a current record": func(r *localRetiredRig) int64 { return r.b.generation(t) },
	} {
		t.Run(name, func(t *testing.T) {
			r := newLocalRetiredRig(t)
			local := retiredLayerComment + levelEffortLayer()
			r.base = r.b.moveBucket(t, local)
			lc, err := localcfg.Load(r.cfg)
			if err != nil {
				t.Fatal(err)
			}
			r.b.moveBucket(t, string(migrateLevelEffort([]byte(local), lc).layer))
			recordLayer(t, local, strconv.FormatInt(recorded(r), 10))

			r.agentSession(t)
			if out, errOut, err := executeStdin(t, "", "update"); err == nil {
				t.Errorf("an agent's session finished with the efforts still in the file:\n%s%s", out, errOut)
			}
			if got := readFileString(t, r.path); got != local {
				t.Errorf("an agent's session changed the file:\n%s", got)
			}

			t.Setenv("CLAUDECODE", "")
			fakeTerminal(t)
			r.converges(t)
			if c := craftsOfConfig(t); c.Review.Effort != "low" || c.SeniorReview.Effort != "high" {
				t.Errorf("the efforts did not reach the crafts: %+v", c)
			}
		})
	}
}

// TestTheInstallationReadsTheSchedulesOfTheFileAsItStands: the run renames or
// merges the file after its options were read, and before the schedules apply.
func TestTheInstallationReadsTheSchedulesOfTheFileAsItStands(t *testing.T) {
	r := newLocalRetiredRig(t)
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	spec := infra.InstallationSpec{CatalogCheck: &infra.CatalogCheckSpec{}}
	stopped := retiredLayerComment + testProjectLayer + "jobs:\n  catalog_check: { paused: true }\n"
	gen := r.b.moveBucket(t, stopped)
	recordLayer(t, stopped, strconv.FormatInt(gen, 10))
	if got, _ := (&initRun{}).publishedJobsPaused(t.Context(), lc, spec); !got.CatalogCheck.Paused {
		t.Error("the schedule the file stops would run until the next update")
	}
}

// layerNewerWith is layerNewer with an edit no published copy has.
func layerNewerWith(rounds string) string {
	return strings.TrimSuffix(layerNewer(rounds), "\n") + "\n  rigor: { default: critical }\n"
}

// TestUpdateMergesAFileOlderThanABucketWithTheKey: the bucket still writes the
// key and moved past what this file holds, so the rewrite of the object may not
// make the file look current: the two are merged.
func TestUpdateMergesAFileOlderThanABucketWithTheKey(t *testing.T) {
	clean := func(s string) string { return layerAfterUpdate(t, s) }
	for name, tc := range map[string]struct {
		base, local, published string
		edited                 bool
	}{
		"both hold the key":                {layerNewer("2"), layerNewer("2"), layerNewer("7"), false},
		"both hold the key, edited here":   {layerNewer("2"), layerNewerWith("2"), layerNewer("7"), true},
		"only the bucket holds it":         {layerNewer("2"), clean(layerNewer("2")), layerNewer("7"), false},
		"only the bucket holds it, edited": {layerNewer("2"), clean(layerNewerWith("2")), layerNewer("7"), true},
		"the key is back in the bucket":    {clean(layerNewer("2")), clean(layerNewer("2")), layerNewer("7"), false},
		"the key is back, edited here":     {clean(layerNewer("2")), clean(layerNewerWith("2")), layerNewer("7"), true},
		"the key is back in both":          {clean(layerNewer("7")), layerNewer("7"), layerNewer("7"), false},
	} {
		t.Run(name, func(t *testing.T) {
			r := newLocalRetiredRig(t)
			fakeTerminal(t)
			base := r.b.moveBucket(t, tc.base)
			r.b.moveBucket(t, tc.published)
			recordLayer(t, tc.local, strconv.FormatInt(base, 10))
			r.converges(t)
			got := r.b.bucketText(t)
			if !strings.Contains(got, "review_rounds: 7") {
				t.Errorf("the newer published value is lost:\n%s", got)
			}
			if strings.Contains(got, "default: critical") != tc.edited {
				t.Errorf("the local edit is published: want %v:\n%s", tc.edited, got)
			}
		})
	}
}

// TestUpdateRefusesAConflictWithABucketThatHoldsTheKey: neither this update nor
// the next settles a key changed on both sides by itself.
func TestUpdateRefusesAConflictWithABucketThatHoldsTheKey(t *testing.T) {
	r := newLocalRetiredRig(t)
	fakeTerminal(t)
	base := r.b.moveBucket(t, layerNewer("2"))
	r.b.moveBucket(t, layerNewer("7"))
	recordLayer(t, layerNewer("3"), strconv.FormatInt(base, 10))
	for range 2 {
		out, errOut, err := executeStdin(t, "", "update")
		if err == nil || !strings.Contains(out+errOut+err.Error(), "defaults.agent.review_rounds") {
			t.Errorf("the conflict is not refused by its key: %v\n%s%s", err, out, errOut)
		}
		if got := r.b.bucketText(t); !strings.Contains(got, "review_rounds: 7") {
			t.Fatalf("the published value is lost:\n%s", got)
		}
		if got := readFileString(t, r.path); !strings.Contains(got, "review_rounds: 3") {
			t.Fatalf("the local value is lost:\n%s", got)
		}
	}
}

// TestAFailedStripIsSafeInTheNextUpdate: the generation is recorded before the
// file is stripped, so an update that stops between the two leaves a file the
// next one merges, wherever the bucket moved meanwhile.
func TestAFailedStripIsSafeInTheNextUpdate(t *testing.T) {
	const path = "/Users/owner/.config/fugaro/projects/aurora.repos.yaml"
	for name, fail := range map[string]func(string, []byte) error{
		"the write fails": func(string, []byte) error {
			return &os.PathError{Op: "open", Path: path, Err: errors.New("no space left on device")}
		},
		"killed after the write": func(p string, b []byte) error {
			_ = writeFileAtomic(p, b)
			return errors.New("killed")
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newLocalRetiredRig(t)
			fakeTerminal(t)
			r.b.moveBucket(t, layerNewer("2"))
			recordLayer(t, layerNewer("2"), "")
			old := writeStrippedLayer
			t.Cleanup(func() { writeStrippedLayer = old })
			writeStrippedLayer = fail
			out, errOut, _ := executeStdin(t, "", "update")
			writeStrippedLayer = old
			_, line, said := strings.Cut(out+errOut, "aurora.repos.yaml still writes")
			line, _, _ = strings.Cut(line, "\n")
			if !said || len("warning: aurora.repos.yaml still writes"+line) > 140 {
				t.Errorf("the failed strip is not said in one short line: %q\n%s%s", line, out, errOut)
			}
			r.b.moveBucket(t, layerAfterUpdate(t, layerNewer("7")))
			r.converges(t)
			if got := r.b.bucketText(t); !strings.Contains(got, "review_rounds: 7") {
				t.Errorf("the second update published the older file:\n%s", got)
			}
		})
	}
}

// failsAStage makes the installation's plan fail until the returned func runs.
func (r *localRetiredRig) failsAStage(t *testing.T) (fix func()) {
	t.Helper()
	plan, had := r.script["plan"]
	r.script["plan"] = map[string]any{"exit": 1, "stderr": "Error: quota exceeded"}
	r.save(t)
	return func() {
		delete(r.script, "plan")
		if had {
			r.script["plan"] = plan
		}
		r.save(t)
	}
}

// TestAStrippedFileIsRecordedBeforeAStageFails: a file equal to the published
// copy is recorded as it is stripped. A stage then fails and the bucket moves:
// the next update merges, and does not publish the older file.
func TestAStrippedFileIsRecordedBeforeAStageFails(t *testing.T) {
	for name, published := range map[string]string{
		"the bucket is clean":          layerAfterUpdate(t, layerNewer("2")),
		"the bucket still has the key": layerNewer("2"),
	} {
		t.Run(name, func(t *testing.T) {
			r := newLocalRetiredRig(t)
			fakeTerminal(t)
			r.b.moveBucket(t, published)
			recordLayer(t, layerNewer("2"), "")
			fix := r.failsAStage(t)
			if out, errOut, err := executeStdin(t, "", "update"); err == nil {
				t.Fatalf("no stage failed:\n%s%s", out, errOut)
			}
			if got := readFileString(t, r.path); got != layerAfterUpdate(t, layerNewer("2")) {
				t.Fatalf("the first update did not strip the file:\n%s", got)
			}
			fix()
			r.b.moveBucket(t, layerAfterUpdate(t, layerNewer("7")))
			r.converges(t)
			if got := r.b.bucketText(t); !strings.Contains(got, "review_rounds: 7") {
				t.Errorf("the older file was published:\n%s", got)
			}
		})
	}
}

// refuses runs update twice and checks that each run names keys and the two
// ways on, and leaves the file's text, the object and the record as they were.
func (r *localRetiredRig) refuses(t *testing.T, local, published, keys string) {
	t.Helper()
	for range 2 {
		out, errOut, err := executeStdin(t, "", "update")
		if err == nil {
			t.Fatalf("the update went on:\n%s%s", out, errOut)
		}
		if msg := err.Error(); !strings.Contains(msg, "("+keys+"): fugaro config pull takes the published, fugaro config publish sends yours") || len(msg) > 140 {
			t.Errorf("the refusal is long or does not name the keys %s (%d): %s", keys, len(msg), msg)
		}
		if got := readFileString(t, r.path); got != local {
			t.Errorf("the refusal changed the file:\n%s", lineDiff(local, got))
		}
		if got := r.b.bucketText(t); got != published {
			t.Errorf("the refusal changed the object:\n%s", lineDiff(published, got))
		}
		if lc, err := localcfg.Load(r.cfg); err != nil || lc.LayerGeneration != "" {
			t.Errorf("the refusal recorded a generation: %v", err)
		}
	}
}

// TestUpdateRefusesAnUnrecordedFileThatDiffers: nothing says which side is
// newer, so neither wins. Both named commands work from there, and the update
// after each converges on the side the person took.
func TestUpdateRefusesAnUnrecordedFileThatDiffers(t *testing.T) {
	clean := func(s string) string { return layerAfterUpdate(t, s) }
	const rounds, rigor = "defaults.agent.review_rounds", "defaults.rigor"
	for name, tc := range map[string]struct {
		local, published, keys string
		oldFile, oldObject     bool
	}{
		"clean on both sides":          {clean(layerNewer("2")), clean(layerNewer("7")), rounds, false, false},
		"the key here":                 {layerNewer("2"), clean(layerNewer("7")), rounds, false, false},
		"the key in the bucket":        {clean(layerNewer("2")), layerNewer("7"), rounds, false, false},
		"the key on both sides":        {layerNewer("2"), layerNewer("7"), rounds, false, false},
		"only a key of this file":      {layerNewerWith("7"), clean(layerNewer("7")), rigor, false, false},
		"only a key of the bucket":     {layerNewer("7"), clean(layerNewerWith("7")), rigor, false, false},
		"a conflict and a key of ours": {layerNewerWith("2"), clean(layerNewer("7")), rounds + " and 1 more", false, false},
		"a file under its old name":    {clean(layerNewer("2")), clean(layerNewer("7")), rounds, true, false},
		"an object under its old name": {clean(layerNewer("2")), clean(layerNewer("7")), rounds, false, true},
		"both under their old names":   {layerNewer("2"), clean(layerNewer("7")), rounds, true, true},
	} {
		for _, way := range []string{"pull", "publish"} {
			t.Run(name+", "+way, func(t *testing.T) {
				r := newLocalRetiredRig(t)
				fakeTerminal(t)
				r.b.moveBucket(t, tc.published)
				if tc.oldObject {
					if err := r.b.b.Delete(t.Context(), config.ReposKey); err != nil {
						t.Fatal(err)
					}
					if _, err := r.b.b.Create(t.Context(), legacyReposKey, []byte(tc.published), "application/yaml"); err != nil {
						t.Fatal(err)
					}
				}
				recordLayer(t, tc.local, "")
				if tc.oldFile {
					if err := os.Rename(r.path, legacyPath(t)); err != nil {
						t.Fatal(err)
					}
				}
				r.refuses(t, tc.local, tc.published, tc.keys)
				if out, errOut, err := executeStdin(t, "", "config", way); err != nil {
					t.Fatalf("config %s does not work from the refusal: %v\n%s%s", way, err, out, errOut)
				}
				want := clean(tc.published)
				if way == "publish" {
					want = clean(tc.local)
				} else {
					r.backedUp(t, tc.local)
				}
				r.converges(t)
				if got := r.b.bucketText(t); got != want {
					t.Errorf("the side the person took is not the published one:\n%s", lineDiff(want, got))
				}
			})
		}
	}
}

// TestUpdateRefusesBeforeItAppliesAnything: no Terraform root is planned.
func TestUpdateRefusesBeforeItAppliesAnything(t *testing.T) {
	r := newLocalRetiredRig(t)
	fakeTerminal(t)
	r.failsAStage(t)
	published := layerAfterUpdate(t, layerNewer("7"))
	r.b.moveBucket(t, published)
	recordLayer(t, layerNewer("2"), "")
	r.refuses(t, layerNewer("2"), published, "defaults.agent.review_rounds")
}

// TestAFirstPublishThatLostItsRaceIsRefused: an update stripped the file of a
// project that had published nothing, a stage failed, and a teammate published.
func TestAFirstPublishThatLostItsRaceIsRefused(t *testing.T) {
	r := newLocalRetiredRig(t)
	fakeTerminal(t)
	if err := r.b.b.Delete(t.Context(), config.ReposKey); err != nil {
		t.Fatal(err)
	}
	recordLayer(t, layerNewer("2"), "")
	fix := r.failsAStage(t)
	if out, errOut, err := executeStdin(t, "", "update"); err == nil {
		t.Fatalf("no stage failed:\n%s%s", out, errOut)
	}
	fix()
	published := layerAfterUpdate(t, layerNewer("7"))
	if _, err := r.b.b.Create(t.Context(), config.ReposKey, []byte(published), "application/yaml"); err != nil {
		t.Fatal(err)
	}
	r.refuses(t, layerAfterUpdate(t, layerNewer("2")), published, "defaults.agent.review_rounds")
}

// TestAnAgentsSessionRefusesAnUnrecordedFile: as the owner's update does; the
// pull it names is one the session can run.
func TestAnAgentsSessionRefusesAnUnrecordedFile(t *testing.T) {
	r := newLocalRetiredRig(t)
	published := layerAfterUpdate(t, layerNewer("7"))
	r.b.moveBucket(t, published)
	r.agentSession(t)
	recordLayer(t, layerNewer("2"), "")
	r.refuses(t, layerNewer("2"), published, "defaults.agent.review_rounds")
	if out, errOut, err := executeStdin(t, "", "config", "pull"); err != nil {
		t.Fatalf("a session cannot pull: %v\n%s%s", err, out, errOut)
	}
	r.converges(t)
}

// TestFormattingAloneIsNoDifference: an unrecorded file that differs only in
// spelling, comments and the retired key is recorded, and never refused.
func TestFormattingAloneIsNoDifference(t *testing.T) {
	r := newLocalRetiredRig(t)
	fakeTerminal(t)
	recordLayer(t, "# another comment\n"+strings.Replace(retiredLayer(), "agent: { ", "agent: {   ", 1), "")
	said := r.converges(t)
	if !strings.Contains(said, "rewrote "+r.path+" without defaults."+retiredAuthKey) {
		t.Errorf("no line says the file was rewritten:\n%s", said)
	}
	if !strings.Contains(readFileString(t, r.path), "# another comment") {
		t.Error("the file lost its own comment")
	}
	line := fmt.Sprintf(layerRoutingFileLine, "/Users/owner/.config/fugaro/projects/aurora.repos.yaml", projectRetiredKeyNames(), "aurora.repos.yaml.bak-20261225T000000Z")
	if len(line) > 140 {
		t.Errorf("%d characters: %s", len(line), line)
	}
}

// TestAFailedRecordStopsTheUpdate: unrecorded, the file is left as it was.
func TestAFailedRecordStopsTheUpdate(t *testing.T) {
	r := newLocalRetiredRig(t)
	recordLayer(t, retiredLayer(), "")
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	e := &initEngine{r: &initRun{o: &initOptions{door: updateDoor.name}, w: io.Discard, lc: lc}, lc: lc}
	// The config's directory takes no backup, so the record is refused.
	dir := filepath.Dir(r.cfg)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := e.stripTheLocalLayerFile(t.Context()); err == nil || !strings.Contains(err.Error(), "generation") {
		t.Errorf("the failed record is not the error: %v", err)
	}
	if got := readFileString(t, r.path); got != retiredLayer() {
		t.Errorf("the file was stripped with no record:\n%s", got)
	}
}

func TestFewKeysFitsItsRoom(t *testing.T) {
	change := func(keys ...string) (out []configmerge.Change) {
		for _, k := range keys {
			out = append(out, configmerge.Change{Path: strings.Split(k, ".")})
		}
		return out
	}
	for want, in := range map[string][]configmerge.Change{
		"a.b, c":                           change("a.b", "c"),
		"a.b, c.d.e.f.g.h.i.j and 2 more":  change("a.b", "c.d.e.f.g.h.i.j", "kkkkkkkk", "l"),
		"...eview_cycle_limit and 11 more": change(append([]string{"defaults.governance.review_cycle_limit"}, strings.Split("abcdefghijk", "")...)...),
	} {
		if got := fewKeys(in, 32); got != want || len(got) > 32 {
			t.Errorf("fewKeys = %q (%d), want %q", got, len(got), want)
		}
	}
}

// TestUpdateNamesWhatThePublishedSettingsNeed: settings a teammate published
// may only lack an entry here, or be a newer release's. Neither is a reason to
// replace them, and the named way on works.
func TestUpdateNamesWhatThePublishedSettingsNeed(t *testing.T) {
	newer := layerAfterUpdate(t, layerNewer("7"))
	t.Run("an entry missing here", func(t *testing.T) {
		r := newLocalRetiredRig(t)
		fakeTerminal(t)
		published := newer + "templates:\n  svc:\n    secrets: [{ name: nexus-username, env: NEXUS_USERNAME }]\n"
		r.b.moveBucket(t, published)
		recordLayer(t, layerNewer("2"), "")
		_, _, err := executeStdin(t, "", "update")
		if err == nil || !strings.Contains(err.Error(), "add workflow_secrets.nexus-username") || strings.Contains(err.Error(), "fugaro config") || len(err.Error()) > 140 {
			t.Fatalf("the refusal does not name the missing entry alone: %v", err)
		}
		r.appendConfig(t, "workflow_secrets:\n  nexus-username: { allow_data_to: [acme/sandbox] }\n")
		if out, errOut, err := executeStdin(t, "", "config", "pull"); err != nil {
			t.Fatalf("config pull with the entry added: %v\n%s%s", err, out, errOut)
		}
		r.converges(t)
		if got := r.b.bucketText(t); got != published {
			t.Errorf("the teammate's settings changed:\n%s", lineDiff(published, got))
		}
	})
	t.Run("a key this release does not read", func(t *testing.T) {
		r := newLocalRetiredRig(t)
		fakeTerminal(t)
		r.b.moveBucket(t, newer+"brand_new_key: 1\n")
		recordLayer(t, layerNewer("2"), "")
		_, _, err := executeStdin(t, "", "update")
		if err == nil || !strings.Contains(err.Error(), "brand_new_key") || !strings.Contains(err.Error(), "upgrade fugaro") || strings.Contains(err.Error(), "publish yours") || len(err.Error()) > 140 {
			t.Fatalf("the refusal does not name the key and the upgrade: %v", err)
		}
		if out, errOut, err := executeStdin(t, "", "config", "rollback", strconv.FormatInt(r.gen, 10), "--document", "layer", "--executable-changes"); err != nil {
			t.Fatalf("the named rollback: %v\n%s%s", err, out, errOut)
		}
		if out, errOut, err := executeStdin(t, "", "config", "pull"); err != nil {
			t.Fatalf("config pull after the rollback: %v\n%s%s", err, out, errOut)
		}
		r.converges(t)
	})
}

// TestAFailedCraftsWriteKeepsTheEfforts: the file loses its level efforts only
// once the crafts hold them.
func TestAFailedCraftsWriteKeepsTheEfforts(t *testing.T) {
	r := newLocalRetiredRig(t)
	fakeTerminal(t)
	local := retiredLayerComment + levelEffortLayer()
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	gen := r.b.moveBucket(t, string(migrateLevelEffort([]byte(local), lc).layer))
	recordLayer(t, local, strconv.FormatInt(gen, 10))
	old := writeEffortCrafts
	t.Cleanup(func() { writeEffortCrafts = old })
	writeEffortCrafts = func(string, *localcfg.Config, map[string]string) error { return errors.New("disk full") }
	if _, _, err := executeStdin(t, "", "update"); err == nil {
		t.Fatal("the failed write is no error")
	}
	writeEffortCrafts = old
	if got := readFileString(t, r.path); got != local {
		t.Errorf("the file lost the efforts nothing else holds:\n%s", got)
	}
	if said := r.converges(t); !strings.Contains(said, "backup: aurora.repos.yaml.bak-") {
		t.Errorf("the backup is not named:\n%s", said)
	}
	if c := craftsOfConfig(t); c.Review.Effort != "low" || c.SeniorReview.Effort != "high" {
		t.Errorf("the efforts did not reach the crafts: %+v", c)
	}
}

// TestASeedCutShortIsRecorded: a file seeded from the published copy is
// recorded as it is written, so an update that stops there is no refusal later.
func TestASeedCutShortIsRecorded(t *testing.T) {
	newer := layerAfterUpdate(t, layerNewer("7"))
	shell := func(lc *localcfg.Config) string { return string(layerRigorShell(lc)) }
	for name, tc := range map[string]struct {
		published string
		local     func(*localcfg.Config) string
		pending   string
	}{
		"an effort move":               {retiredLayerComment + levelEffortLayer(), nil, ""},
		"a rigor answer":               {newer, nil, "rigor_pending: critical\n"},
		"a rigor answer after a shell": {newer, shell, "rigor_pending: critical\n"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newLocalRetiredRig(t)
			fakeTerminal(t)
			r.b.moveBucket(t, tc.published)
			lc, err := localcfg.Load(r.cfg)
			if err != nil {
				t.Fatal(err)
			}
			if tc.local != nil {
				recordLayer(t, tc.local(lc), "")
			}
			r.appendConfig(t, tc.pending)
			old := layerPublishRace
			t.Cleanup(func() { layerPublishRace = old })
			layerPublishRace = func(ctx context.Context, b *blobx.Bucket) {
				old(ctx, b)
				data, gen, err := b.Read(ctx, config.ReposKey)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := b.ReplaceIfType(ctx, config.ReposKey, append(data, "# a teammate\n"...), "application/yaml", gen, nil); err != nil {
					t.Fatal(err)
				}
			}
			if out, errOut, err := executeStdin(t, "", "update"); err == nil {
				t.Fatalf("the publish was not cut short:\n%s%s", out, errOut)
			}
			layerPublishRace = old
			r.converges(t)
			got := r.b.bucketText(t)
			if !strings.Contains(got, retiredLayerComment) || (tc.pending != "") != strings.Contains(got, "default: critical") {
				t.Errorf("the published settings or the answer are lost:\n%s", got)
			}
		})
	}
}

// TestARefusalChangesNoLocalFile: the update refuses at its head, before the
// steps that rewrite this machine's own config.
func TestARefusalChangesNoLocalFile(t *testing.T) {
	r := newLocalRetiredRig(t)
	fakeTerminal(t)
	r.b.moveBucket(t, layerAfterUpdate(t, layerNewer("7")))
	recordLayer(t, layerNewer("2"), "")
	r.appendConfig(t, "pause: { mode: off }\n")
	before := readFileString(t, r.cfg)
	if _, _, err := executeStdin(t, "", "update"); err == nil {
		t.Fatal("the update went on")
	}
	if got := readFileString(t, r.cfg); got != before {
		t.Errorf("a refused update rewrote the config:\n%s", lineDiff(before, got))
	}
}

// TestPlanOnlyReadsPastALocalRetiredKey: a real update succeeds from here.
func TestPlanOnlyReadsPastALocalRetiredKey(t *testing.T) {
	r := newLocalRetiredRig(t)
	fakeTerminal(t)
	recordLayer(t, retiredLayer(), strconv.FormatInt(r.gen, 10))
	if out, errOut, err := executeStdin(t, "", "update", "--plan-only"); err != nil {
		t.Errorf("the plan fails: %v\n%s%s", err, out, errOut)
	}
	if got := readFileString(t, r.path); got != retiredLayer() {
		t.Errorf("a plan changed the file:\n%s", got)
	}
}

// TestPullWithNoRecord: a pull says what it did with the file, and what status
// names from that state is what works.
func TestPullWithNoRecord(t *testing.T) {
	for _, flag := range []string{"", "--ours"} {
		t.Run("pull "+flag, func(t *testing.T) {
			r := newLocalRetiredRig(t)
			fakeTerminal(t)
			r.b.moveBucket(t, layerAfterUpdate(t, layerNewer("7")))
			recordLayer(t, layerNewerWith("2"), "")
			args := []string{"config", "pull"}
			cleanStatus := func() (string, string, error) {
				if err := os.WriteFile(r.path, []byte(layerAfterUpdate(t, layerNewerWith("2"))), 0o600); err != nil {
					t.Fatal(err)
				}
				defer func() { _ = os.WriteFile(r.path, []byte(layerNewerWith("2")), 0o600) }()
				return executeStdin(t, "", "config", "status")
			}
			if flag != "" {
				args = append(args, flag)
			} else if out, _, err := cleanStatus(); err != nil || !strings.Contains(out, "differs from the published copy (fugaro config pull or fugaro config publish)") {
				t.Errorf("status does not name what works: %v\n%s", err, out)
			}
			out, errOut, err := executeStdin(t, "", args...)
			if err != nil {
				t.Fatalf("the pull: %v\n%s%s", err, out, errOut)
			}
			if replaced := strings.Contains(out, "replaced "+r.path+" with the published settings (backup at "); replaced != (flag == "") {
				t.Errorf("said to replace the file: %v\n%s", replaced, out)
			}
			r.backedUp(t, layerNewerWith("2"))
			if got := readFileString(t, r.path); strings.Contains(got, "default: critical") != (flag != "") || strings.Contains(got, "auth:") {
				t.Errorf("the pulled file:\n%s", got)
			}
			r.converges(t)
		})
	}
}

// TestAnUnrecordedWriteIsNotRefusedByTheNextUpdate: a write into a file equal
// to the published copy records it first, whatever kind of value it sets.
func TestAnUnrecordedWriteIsNotRefusedByTheNextUpdate(t *testing.T) {
	for name, args := range map[string][]string{
		"a scalar": {"rigor", "set", "critical"},
		"a list":   {"rigor", "set", "critical", "--area", "billing/**", "--name", "billing"},
	} {
		for key, published := range map[string]string{"clean": layerAfterUpdate(t, layerNewer("7")), "with the key": layerNewer("7")} {
			t.Run(name+", bucket "+key, func(t *testing.T) {
				r := newLocalRetiredRig(t)
				fakeTerminal(t)
				r.b.moveBucket(t, published)
				recordLayer(t, layerAfterUpdate(t, layerNewer("7")), "")
				if out, errOut, err := executeStdin(t, "", args...); err != nil {
					t.Fatalf("the write: %v\n%s%s", err, out, errOut)
				}
				r.converges(t)
				if got := r.b.bucketText(t); !strings.Contains(got, "critical") || !strings.Contains(got, "review_rounds: 7") {
					t.Errorf("the write or a published value is lost:\n%s", got)
				}
			})
		}
	}
}

// TestABrokenSettingsFileKeepsTheSchedules: a paused catalog check and a
// running reports job, both away from their defaults, and a file no update can
// read: nothing is applied. A file under its old name is renamed first, and
// still no schedule is.
func TestABrokenSettingsFileKeepsTheSchedules(t *testing.T) {
	const jobs = "jobs:\n  catalog_check: { paused: true }\n  reports: { paused: false }\n"
	const catalog = "base_images: { base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-abc }\n" +
		"image_catalog:\n  entries:\n    - name: tools\n      tags: [node]\n      source: { kind: inline, inline: \"FROM scratch\\n\" }\n"
	long := strings.Repeat("x", 200)
	for name, tc := range map[string]struct {
		text, problem string
		symlink, old  bool
	}{
		"an unknown key":          {text: "nonsense: 1\n", problem: "nonsense"},
		"no YAML":                 {text: "a: [\n", problem: "line"},
		"a long problem":          {text: long + ": 1\n", problem: "xxx"},
		"a symlink":               {symlink: true, problem: "regular file"},
		"a file with an old name": {text: "nonsense: 1\n", problem: "nonsense", old: true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newLocalRetiredRig(t)
			fakeTerminal(t)
			r.appendConfig(t, catalog)
			published := layerAfterUpdate(t, retiredLayer()) + jobs
			gen := strconv.FormatInt(r.b.moveBucket(t, published), 10)
			recordLayer(t, published, gen)
			if out, errOut, err := executeStdin(t, "", "update"); err != nil {
				t.Fatalf("the update before: %v\n%s%s", err, out, errOut)
			}
			schedules := func() string {
				v := r.tfvars(t)
				c, _ := v["catalog_check"].(map[string]any)
				p, _ := v["reports"].(map[string]any)
				return fmt.Sprint(c["paused"], p["paused"])
			}
			if got := schedules(); got != "true false" {
				t.Fatalf("the schedules start as %s", got)
			}

			if err := os.WriteFile(r.path, []byte(published+tc.text), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.symlink {
				if err := os.Rename(r.path, r.path+".real"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(r.path+".real", r.path); err != nil {
					t.Fatal(err)
				}
			}
			if tc.old {
				if err := os.Rename(r.path, legacyPath(t)); err != nil {
					t.Fatal(err)
				}
			}
			applies := len(r.ran(t, "apply"))
			out, errOut, err := executeStdin(t, "", "update")
			if err == nil {
				t.Fatalf("a broken file was accepted:\n%s%s", out, errOut)
			}
			if got := len(r.ran(t, "apply")); got != applies {
				t.Errorf("the update applied %d roots", got-applies)
			}
			if tc.old {
				return // the rebuilt workdir has no tfvars: no root was planned
			}
			if got := schedules(); got != "true false" {
				t.Errorf("the update changed the schedules to %s", got)
			}
			msg := err.Error()
			if !strings.Contains(msg, "fix "+filepath.Base(r.path)+": ") || !strings.Contains(msg, tc.problem) || len([]rune(msg)) > 140 || strings.Contains(msg, "\n") {
				t.Errorf("the refusal is long, or names no file or problem (%d): %s", len([]rune(msg)), msg)
			}
		})
	}
}

// TestNoDoorPlansTheSchedulesOfABrokenFile: every apply of the installation's
// root plans from these inputs, also where no update refused the file first.
func TestNoDoorPlansTheSchedulesOfABrokenFile(t *testing.T) {
	r := newLayerRig(t, "")
	recordLayer(t, "nonsense: 1\n", "0")
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	spec := infra.InstallationSpec{CatalogCheck: &infra.CatalogCheckSpec{}}
	// A regression here drops the read that refuses the file, and the run then
	// walks on to the cloud it was given no client for: recovered so the test
	// fails on the missing guard instead of panicking past it.
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("the root is planned from a broken file: the guard was skipped (%v)", r)
		}
	}()
	if _, _, _, _, err := (&initRun{}).installationPlanInputs(t.Context(), nil, lc, spec, false); err == nil || !strings.Contains(err.Error(), "nonsense") {
		t.Errorf("the root is planned from a broken file: %v", err)
	}
}

// TestSetupRefusesAnUnrecordedFileBeforeItAppliesAnything: as update does.
func TestSetupRefusesAnUnrecordedFileBeforeItAppliesAnything(t *testing.T) {
	r := newLocalRetiredRig(t)
	fakeTerminal(t)
	r.failsAStage(t)
	r.b.moveBucket(t, layerAfterUpdate(t, layerNewer("7")))
	recordLayer(t, layerNewer("2"), "")
	plans := len(r.ran(t, "plan"))
	out, errOut, err := executeStdin(t, "", "setup")
	if err == nil || !strings.Contains(err.Error(), "fugaro config pull") {
		t.Fatalf("setup did not refuse on the settings: %v\n%s%s", err, out, errOut)
	}
	if got := len(r.ran(t, "plan")); got != plans {
		t.Errorf("setup planned %d roots before refusing", got-plans)
	}
}

// TestAPendingSetupRefusesAnUnrecordedFileBeforeItPlans: setup_pending is a
// first run with a local config, so config pull works and the published
// schedules are not planned over.
func TestAPendingSetupRefusesAnUnrecordedFileBeforeItPlans(t *testing.T) {
	r := newLocalRetiredRig(t)
	fakeTerminal(t)
	r.failsAStage(t)
	r.appendConfig(t, "setup_pending: installation\n")
	r.b.moveBucket(t, layerAfterUpdate(t, layerNewer("7"))+"jobs:\n  catalog_check: { paused: true }\n  reports: { paused: true }\n")
	recordLayer(t, layerNewer("2"), "")
	plans := len(r.ran(t, "plan"))
	out, errOut, err := executeStdin(t, "", "setup", "--gcp-project", initProject, "--rigor", "startup", "--budget", "100", "--budget-currency", "USD", "--billing-account", "000000-000000-000000")
	if err == nil || !strings.Contains(err.Error(), "fugaro config pull") {
		t.Fatalf("setup did not refuse on the settings: %v\n%s%s", err, out, errOut)
	}
	if got := len(r.ran(t, "plan")); got != plans {
		t.Errorf("setup planned %d roots before refusing", got-plans)
	}
}

// TestASetupFirstRunDoesNotRefuseTheFileAtItsHead: a machine that holds no
// local config for this project is joining it, and the head's refusal names
// fugaro config pull — which cannot run without a project, so that refusal
// leaves the owner nothing to do. The difference is answered at the Layer
// stage instead, by which time this run's own stages have written the config
// the remedy reads; that stage's refusal is what this test pins after the head
// lets the run through.
func TestASetupFirstRunDoesNotRefuseTheFileAtItsHead(t *testing.T) {
	fakeTerminal(t)
	r := newLayerStageRigFor(t, layerWithRounds("7"), layerWithRounds("2"), "", &initOptions{door: setupDoor.name})
	r.s.e.old = nil // no local config on this machine before this run
	if err := r.s.e.settleUnrecordedLayer(t.Context()); err != nil {
		t.Fatalf("the head of a first setup refused the repo settings file, naming a command that cannot run without a project: %v", err)
	}
	if _, err := r.s.Check(t.Context()); err == nil || !strings.Contains(err.Error(), "fugaro config pull") {
		t.Fatalf("the layer stage no longer answers the difference the head let through: %v", err)
	}
}

// TestUpdateWithNoFileRefusesAFailedReadOfTheSchedules: the defaults would
// overwrite schedules this run cannot read.
func TestUpdateWithNoFileRefusesAFailedReadOfTheSchedules(t *testing.T) {
	r := newLocalRetiredRig(t)
	fakeTerminal(t)
	old, oldShared := layerPublishedRead, sharedBucketOpener
	t.Cleanup(func() { layerPublishedRead, sharedBucketOpener = old, oldShared })
	// The config pin's own read fails too, or it answers for the layer.
	sharedBucketOpener = func(context.Context, string) (*blobx.Bucket, error) {
		return nil, errors.New("googleapi: Error 503: backend unavailable")
	}
	layerPublishedRead = func(context.Context, *localcfg.Config, string) ([]byte, int64, bool, error) {
		return nil, 0, false, errors.New("googleapi: Error 503: backend unavailable")
	}
	// A catalog entry plans the scheduled jobs.
	r.appendConfig(t, "base_images: { base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-abc }\n"+
		"image_catalog:\n  entries:\n    - name: tools\n      tags: [node]\n      source: { kind: inline, inline: \"FROM scratch\\n\" }\n")
	if err := os.Remove(r.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	applies := len(r.ran(t, "apply"))
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil {
		t.Fatalf("the update went on:\n%s%s", out, errOut)
	}
	if msg := err.Error(); !strings.Contains(msg, "503") || len(msg) > 140 || strings.Contains(msg, "\n") {
		t.Errorf("the refusal is long or names no cause (%d): %s", len(msg), msg)
	}
	if got := len(r.ran(t, "apply")); got != applies {
		t.Errorf("the update applied %d roots", got-applies)
	}
}

// TestAShellFileWithAnUnreadableObjectRefusesTheSchedules: the minimal shell is
// not the owner's document, so the project's published schedules are the answer;
// a bucket this run cannot read leaves no value to apply, and the shell's
// defaults would start or stop a schedule the project set otherwise.
func TestAShellFileWithAnUnreadableObjectRefusesTheSchedules(t *testing.T) {
	r := newLocalRetiredRig(t)
	fakeTerminal(t)
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(r.path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.path, layerRigorShell(lc), 0o600); err != nil {
		t.Fatal(err)
	}
	old, oldShared := layerPublishedRead, sharedBucketOpener
	t.Cleanup(func() { layerPublishedRead, sharedBucketOpener = old, oldShared })
	sharedBucketOpener = func(context.Context, string) (*blobx.Bucket, error) {
		return nil, errors.New("googleapi: Error 503: backend unavailable")
	}
	layerPublishedRead = func(context.Context, *localcfg.Config, string) ([]byte, int64, bool, error) {
		return nil, 0, false, errors.New("googleapi: Error 503: backend unavailable")
	}
	r.appendConfig(t, scheduleCatalog)
	applies := len(r.ran(t, "apply"))
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil {
		t.Fatalf("the shell file's default schedules were applied over the unread project's:\n%s%s", out, errOut)
	}
	if msg := err.Error(); !strings.Contains(msg, "503") || len(msg) > 140 || strings.Contains(msg, "\n") {
		t.Errorf("the refusal is long or names no cause (%d): %s", len(msg), msg)
	}
	if got := len(r.ran(t, "apply")); got != applies {
		t.Errorf("the update applied %d roots", got-applies)
	}
}

// TestAPublishedObjectThatDoesNotParseRefusesTheSchedules: no local file, so the
// project's published layer is the schedules' answer; an object this CLI cannot
// read leaves no value, and the defaults would start or stop a schedule the
// project set otherwise.
func TestAPublishedObjectThatDoesNotParseRefusesTheSchedules(t *testing.T) {
	r := newLayerRig(t, "nonsense: 1\n")
	fakeTerminal(t)
	r.appendConfig(t, scheduleCatalog)
	r.save(t)
	applies := len(r.ran(t, "apply"))
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil {
		t.Fatalf("a published object that does not parse gave the default schedules with no error:\n%s%s", out, errOut)
	}
	if msg := err.Error(); !strings.Contains(msg, "published repo settings") || len(msg) > 140 || strings.Contains(msg, "\n") {
		t.Errorf("the refusal is long or names no cause (%d): %s", len(msg), msg)
	}
	if got := len(r.ran(t, "apply")); got != applies {
		t.Errorf("the update applied %d roots", got-applies)
	}
}

// TestPrintVarsRefusesABrokenSettingsFile: --print-vars reads no cloud, so the
// local file is the only schedules' answer; a file it cannot read must not print
// the defaults as if the file stated them.
func TestPrintVarsRefusesABrokenSettingsFile(t *testing.T) {
	r := newLayerRig(t, "")
	fakeTerminal(t)
	r.appendConfig(t, scheduleCatalog)
	r.save(t)
	recordLayer(t, "nonsense: 1\n", "0")
	out, errOut, err := executeStdin(t, "", "update", "--print-vars")
	if err == nil {
		t.Fatalf("--print-vars printed the default schedules of a broken settings file:\n%s%s", out, errOut)
	}
	if strings.Contains(out, "catalog_check") {
		t.Errorf("a document was printed for a broken settings file:\n%s", out)
	}
}

// scheduleCatalog makes the installation plan its two scheduled jobs, so a
// schedule value is observable in the tfvars.
const scheduleCatalog = "base_images: { base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-abc }\n" +
	"image_catalog:\n  entries:\n    - name: tools\n      tags: [node]\n      source: { kind: inline, inline: \"FROM scratch\\n\" }\n"

// TestSchedulesReadAPublishedLayerThroughARetiredKeyAndAnUnknownSecret: neither
// says anything about the schedules, so neither refuses nor gives the defaults.
func TestSchedulesReadAPublishedLayerThroughARetiredKeyAndAnUnknownSecret(t *testing.T) {
	lc := &localcfg.Config{Name: initProjectName, GCPProject: initProject}
	const stopped = "jobs: { catalog_check: { paused: true } }\n"
	for name, doc := range map[string]string{
		"retired key":                          retiredLayer() + stopped,
		"secret this machine has no entry for": stopped + strings.Replace(testProjectLayer, "test: sh test.sh }", "test: sh test.sh }\n    secrets: [{ name: npm-token, env: NPM_TOKEN }]", 1),
	} {
		spec := infra.InstallationSpec{CatalogCheck: &infra.CatalogCheckSpec{}}
		got, err := schedulesFromDoc(spec, []byte(doc), lc)
		if err != nil || !got.CatalogCheck.Paused {
			t.Errorf("%s: paused=%v err=%v", name, got.CatalogCheck.Paused, err)
		}
	}
}
