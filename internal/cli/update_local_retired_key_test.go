package cli

//fugaro:labels update,layer

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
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
