package cli

//fugaro:labels update,layer

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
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
	plain := strings.Split(retiredLayer(), "profiles:")[0]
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
	plain, _, _ := strings.Cut(retiredLayer(), "profiles:")
	return strings.Replace(plain, layerMergeRounds, "review_rounds: "+rounds+", "+layerMergeRounds, 1)
}

// TestUpdateKeepsThePublishedLayerOverAnUnrecordedStrippedFile: with no
// recorded generation nothing says the file is newer than the bucket, so the
// published keys win over a file this run strips.
func TestUpdateKeepsThePublishedLayerOverAnUnrecordedStrippedFile(t *testing.T) {
	for name, published := range map[string]string{
		"the bucket is clean":          layerAfterUpdate(t, layerNewer("7")),
		"the bucket still has the key": layerNewer("7"),
	} {
		t.Run(name, func(t *testing.T) {
			r := newLocalRetiredRig(t)
			fakeTerminal(t)
			r.b.moveBucket(t, published)
			recordLayer(t, layerNewer("2"), "")
			said := r.converges(t)
			if got := r.b.bucketText(t); got != layerAfterUpdate(t, published) {
				t.Errorf("the update changed the published settings:\n%s", got)
			}
			r.backedUp(t, layerNewer("2"))
			if !strings.Contains(said, "published values won over yours in "+r.path) || !strings.Contains(said, "backup: aurora.repos.yaml.bak-") {
				t.Errorf("no line says the local values were replaced and where they are:\n%s", said)
			}
		})
	}
}

// TestUpdateKeepsALocalOnlyKeyOfAnUnrecordedStrippedFile: published keys win,
// and a key only this file has stays, as in `config pull`.
func TestUpdateKeepsALocalOnlyKeyOfAnUnrecordedStrippedFile(t *testing.T) {
	r := newLocalRetiredRig(t)
	fakeTerminal(t)
	r.b.moveBucket(t, layerAfterUpdate(t, layerNewer("7")))
	recordLayer(t, strings.TrimSuffix(layerNewer("2"), "\n")+"\n  rigor: { default: critical }\n", "")
	r.converges(t)
	got := r.b.bucketText(t)
	if !strings.Contains(got, "review_rounds: 7") || !strings.Contains(got, "default: critical") {
		t.Errorf("a published value or the local-only key is lost:\n%s", got)
	}
}

// TestUpdateStopsWhenAnUnrecordedFileCannotBeMerged: the file keeps the key, so
// neither this update nor the next publishes it over the bucket.
func TestUpdateStopsWhenAnUnrecordedFileCannotBeMerged(t *testing.T) {
	r := newLocalRetiredRig(t)
	fakeTerminal(t)
	published := layerAfterUpdate(t, layerNewer("7")) + "nonsense: 1\n"
	r.b.moveBucket(t, published)
	recordLayer(t, layerNewer("2"), "")
	for range 2 {
		out, errOut, err := executeStdin(t, "", "update")
		if err == nil {
			t.Errorf("the update went on:\n%s%s", out, errOut)
		}
		if got := r.b.bucketText(t); got != published {
			t.Fatalf("the older file was published:\n%s", got)
		}
		if got := readFileString(t, r.path); got != layerNewer("2") {
			t.Fatalf("the file was changed:\n%s", got)
		}
	}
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
		"old object newer, no record":           {[]string{layerAfterUpdate(t, layerNewer("7"))}, "", false, true, layerAfterUpdate(t, layerNewer("7"))},
		"old object newer, no record, renamed":  {[]string{layerAfterUpdate(t, layerNewer("7"))}, "", false, false, layerAfterUpdate(t, layerNewer("7"))},
		"new object":                            {nil, clean, false, true, clean},
		"new object with the key, newer":        {nil, layerNewer("7"), false, true, layerAfterUpdate(t, layerNewer("7"))},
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
			local := retiredLayer()
			if strings.Contains(tc.want, "review_rounds") {
				local = layerNewer("2")
			}
			recordLayer(t, local, recorded)
			if tc.oldFile {
				if err := os.Rename(r.path, legacyPath(t)); err != nil {
					t.Fatal(err)
				}
			}
			if said := r.converges(t); strings.Contains(said, "nothing was published") || strings.Contains(said, "layer file still writes") {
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

// TestAFailedRecordPutsTheRetiredKeyBack: merged and unrecorded, the file would
// be one the next update publishes.
func TestAFailedRecordPutsTheRetiredKeyBack(t *testing.T) {
	r := newLocalRetiredRig(t)
	r.b.moveBucket(t, layerAfterUpdate(t, layerNewer("7")))
	recordLayer(t, layerNewer("2"), "")
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	e := &initEngine{r: &initRun{o: &initOptions{}, w: &out, lc: lc}, lc: lc}
	// The config's directory takes no backup, so the record is refused.
	dir := filepath.Dir(r.cfg)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	e.stripTheLocalLayerFile(t.Context())
	if !strings.Contains(out.String(), "still writes") {
		t.Errorf("the failed record is not said:\n%s", out.String())
	}
	if got := readFileString(t, r.path); got != layerNewer("2") {
		t.Errorf("the file was left merged with no record:\n%s", got)
	}
}

// TestAnAgentsSessionKeepsAnUnrecordedFile: with the key still published, a
// session cannot merge, so the file waits for the owner's update.
func TestAnAgentsSessionKeepsAnUnrecordedFile(t *testing.T) {
	r := newLocalRetiredRig(t)
	r.b.moveBucket(t, layerNewer("7"))
	r.agentSession(t)
	recordLayer(t, layerNewer("2"), "")
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil || !strings.Contains(out+errOut, "the published copy still writes it") {
		t.Errorf("the cause is not named: %v\n%s%s", err, out, errOut)
	}
	if got := readFileString(t, r.path); got != layerNewer("2") {
		t.Errorf("the file was changed:\n%s", got)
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
	if got := (&initRun{}).publishedJobsPaused(t.Context(), lc, spec); !got.CatalogCheck.Paused {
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

// TestAFailedStripIsSafeInTheNextUpdate: the first update stops with the file
// unmerged, so no generation is recorded for it, and the next one merges it.
func TestAFailedStripIsSafeInTheNextUpdate(t *testing.T) {
	for name, tc := range map[string]struct {
		extra string
		fail  func(*testing.T, *localRetiredRig) (fix func())
	}{
		"the backup fails": {fail: func(t *testing.T, r *localRetiredRig) func() {
			dir := filepath.Dir(r.path)
			if err := os.Chmod(dir, 0o500); err != nil {
				t.Fatal(err)
			}
			restore := func() { _ = os.Chmod(dir, 0o700) }
			t.Cleanup(restore)
			return restore
		}},
		"the write fails": {fail: func(t *testing.T, _ *localRetiredRig) func() {
			old := writeStrippedLayer
			restore := func() { writeStrippedLayer = old }
			t.Cleanup(restore)
			writeStrippedLayer = func(string, []byte) error { return errors.New("disk full") }
			return restore
		}},
		"the merge fails, and the owner fixes the file": {extra: "nonsense: 1\n", fail: func(t *testing.T, r *localRetiredRig) func() {
			return func() {
				if err := os.WriteFile(r.path, []byte(strings.Replace(readFileString(t, r.path), "nonsense: 1\n", "", 1)), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newLocalRetiredRig(t)
			fakeTerminal(t)
			r.b.moveBucket(t, layerNewer("7"))
			local := layerNewer("2") + tc.extra
			recordLayer(t, local, "")
			fix := tc.fail(t, r)
			if out, errOut, err := executeStdin(t, "", "update"); err == nil {
				t.Errorf("the first update went on:\n%s%s", out, errOut)
			}
			if got := readFileString(t, r.path); got != local {
				t.Errorf("the first update changed the file:\n%s", got)
			}
			if lc, err := localcfg.Load(r.cfg); err != nil || lc.LayerGeneration != "" {
				t.Errorf("a generation is recorded for a file that was not merged: %v, %v", lc, err)
			}
			fix()
			r.converges(t)
			if got := r.b.bucketText(t); !strings.Contains(got, "review_rounds: 7") {
				t.Errorf("the second update published the older file:\n%s", got)
			}
		})
	}
}

// TestTheStrippedFileLineIsTrueAndShort: values are said to be replaced only
// where some were, and the backup is named beside the file it is in.
func TestTheStrippedFileLineIsTrueAndShort(t *testing.T) {
	r := newLocalRetiredRig(t)
	fakeTerminal(t)
	respelled := strings.Replace(retiredLayer(), "agent: { ", "agent: {   ", 1)
	recordLayer(t, respelled, "")
	said := r.converges(t)
	if strings.Contains(said, "won over yours") || !strings.Contains(said, "rewrote "+r.path) {
		t.Errorf("a respelled file is said to have lost values:\n%s", said)
	}
	const file, backup = "/Users/owner/.config/fugaro/projects/aurora.repos.yaml", "aurora.repos.yaml.bak-20261225T000000Z"
	for _, line := range []string{
		fmt.Sprintf(layerRoutingFileLine, file, projectRetiredKeyNames(), backup),
		fmt.Sprintf(layerRoutingMergedLine, file, backup),
	} {
		if len(line) > 140 {
			t.Errorf("%d characters: %s", len(line), line)
		}
	}
}
