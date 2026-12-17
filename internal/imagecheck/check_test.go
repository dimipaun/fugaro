package imagecheck

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
)

// mapTree is a Tree over a map of files.
type mapTree map[string]string

func (m mapTree) BlobID(path string) (string, error) {
	data, ok := m[path]
	if !ok {
		return "", fs.ErrNotExist
	}
	return gitBlobID(data), nil
}

func (m mapTree) Glob(pattern string) ([]string, error) {
	var out []string
	for _, p := range slices.Sorted(maps.Keys(m)) {
		if ok, err := doublestar.Match(pattern, p); err != nil {
			return nil, err
		} else if ok {
			out = append(out, p)
		}
	}
	return out, nil
}

func (m mapTree) ReadFile(path string) ([]byte, error) {
	data, ok := m[path]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return []byte(data), nil
}

func (m mapTree) with(path, data string) mapTree {
	out := maps.Clone(m)
	out[path] = data
	return out
}

var (
	digestA      = "sha256:" + strings.Repeat("a", 64)
	digestB      = "sha256:" + strings.Repeat("b", 64)
	digestLatest = "sha256:" + strings.Repeat("c", 64)
	digestOther  = "sha256:" + strings.Repeat("d", 64)
)

var nodeTree = mapTree{
	"package.json":      `{"name":"web"}`,
	"package-lock.json": `{"lockfileVersion":3}`,
	"src/index.ts":      "export {}\n",
}

// baseline is a record of tree built at commit c1 and the inputs of a
// check that finds nothing changed.
func baseline(t *testing.T, now time.Time) Inputs {
	t.Helper()
	cfg := parse(t, webYAML)
	keys, err := KeyFiles(cfg, "web", nodeTree)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := ImageConfigHash(cfg, "web", nodeTree)
	if err != nil {
		t.Fatal(err)
	}
	rec := &Record{
		Version: RecordVersion, Repo: "acme/webapp", Workflow: "web", BuiltAt: now.Add(-24 * time.Hour), BuildID: "b1",
		SourceCommit: "c1", KeyFiles: keys, ImageConfigHash: hash,
		BaseRef: "base:1", BaseDigest: digestA, ImageDigest: digestLatest, TemplateSalt: "salt",
	}
	return Inputs{
		Config: cfg, Workflow: "web", Record: rec, Head: "c1", Tree: nodeTree, BuiltCommitReachable: true,
		Changed: func(string, string, []string) (bool, []string, error) { return false, nil, nil },
		BaseRef: "base:1", BaseDigest: digestA, LatestDigest: digestLatest, TemplateSalt: "salt",
		Now: now, Rebuild: cfg.Workflows["web"].Rebuild.Defaults(),
	}
}

func TestDecideTriggers(t *testing.T) {
	now := time.Date(2026, 9, 29, 5, 30, 0, 0, time.UTC)
	off := false
	cases := []struct {
		name     string
		mod      func(t *testing.T, in *Inputs)
		decision string
		reasons  []string
	}{
		{"nothing changed", func(*testing.T, *Inputs) {}, Skip, nil},
		{"force", func(_ *testing.T, in *Inputs) { in.Force = true }, Rebuild, []string{ReasonForce}},
		{"no record", func(_ *testing.T, in *Inputs) { in.Record = nil }, Rebuild, []string{ReasonNoRecord}},
		{"image config", func(t *testing.T, in *Inputs) {
			in.Config = parse(t, strings.Replace(webYAML, "commands:", "image: { apt: [jq] }, commands:", 1))
		}, Rebuild, []string{ReasonImageConfig}},
		{"template salt", func(_ *testing.T, in *Inputs) { in.TemplateSalt = "new-salt" }, Rebuild, []string{ReasonImageConfig}},
		{"lockfiles", func(_ *testing.T, in *Inputs) {
			in.Tree = nodeTree.with("package-lock.json", `{"lockfileVersion":3,"x":1}`)
		}, Rebuild, []string{ReasonLockfiles}},
		{"lockfiles off", func(_ *testing.T, in *Inputs) {
			in.Tree = nodeTree.with("package-lock.json", `{"lockfileVersion":3,"x":1}`)
			in.Rebuild.Lockfiles = &off
		}, Skip, nil},
		{"base digest", func(_ *testing.T, in *Inputs) { in.BaseDigest = digestB }, Rebuild, []string{ReasonBase}},
		{"base ref", func(_ *testing.T, in *Inputs) { in.BaseRef = "base:2" }, Rebuild, []string{ReasonBase}},
		{"base off", func(_ *testing.T, in *Inputs) { in.BaseDigest = digestB; in.Rebuild.Base = &off }, Skip, nil},
		{"base unknown", func(_ *testing.T, in *Inputs) { in.BaseDigest = "" }, Skip, []string{ReasonBaseUnknown}},
		{"paths", func(_ *testing.T, in *Inputs) {
			in.Head = "c2"
			in.Rebuild.Paths = []string{"packages/**"}
			in.Changed = func(from, to string, globs []string) (bool, []string, error) {
				if from != "c1" || to != "c2" || !slices.Equal(globs, []string{"packages/**"}) {
					return false, nil, errors.New("wrong arguments")
				}
				return true, []string{"packages/a/src/x.ts"}, nil
			}
		}, Rebuild, []string{ReasonPaths}},
		{"paths not asked", func(_ *testing.T, in *Inputs) {
			in.Head = "c2"
			in.Changed = func(string, string, []string) (bool, []string, error) { return false, nil, errors.New("called") }
		}, Skip, nil},
		{"max age", func(_ *testing.T, in *Inputs) { in.Record.BuiltAt = now.Add(-15 * 24 * time.Hour) }, Rebuild, []string{ReasonMaxAge}},
		{"max age off", func(_ *testing.T, in *Inputs) {
			in.Record.BuiltAt = now.Add(-15 * 24 * time.Hour)
			in.Rebuild.MaxAge = config.Duration{Set: true}
		}, Skip, nil},
		{"built commit gone", func(_ *testing.T, in *Inputs) { in.Head = "c2"; in.BuiltCommitReachable = false }, Rebuild, []string{ReasonBuiltCommitGone}},
		{"latest drift", func(_ *testing.T, in *Inputs) { in.LatestDigest = digestOther }, Rebuild, []string{ReasonLatestDrift}},
		{"latest missing", func(_ *testing.T, in *Inputs) { in.LatestDigest = ""; in.LatestMissing = true }, Rebuild, []string{ReasonLatestDrift}},
		{"latest unknown", func(_ *testing.T, in *Inputs) { in.LatestDigest = "" }, Skip, []string{ReasonLatestUnknown}},
		{"two triggers", func(_ *testing.T, in *Inputs) { in.BaseDigest = digestB; in.LatestDigest = digestOther }, Rebuild, []string{ReasonBase, ReasonLatestDrift}},
		{"force and no record", func(_ *testing.T, in *Inputs) { in.Force = true; in.Record = nil }, Rebuild, []string{ReasonForce, ReasonNoRecord}},
		{"a trigger that can't be evaluated", func(_ *testing.T, in *Inputs) {
			in.Head = "c2"
			in.Rebuild.Paths = []string{"packages/**"}
			in.Changed = func(string, string, []string) (bool, []string, error) {
				return false, nil, errors.New("git diff failed")
			}
		}, CheckFailed, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := baseline(t, now)
			c.mod(t, &in)
			d := Decide(context.Background(), in)
			if d.Decision != c.decision || !slices.Equal(d.Reasons, c.reasons) {
				t.Fatalf("Decide = %s %v (error %q), want %s %v", d.Decision, d.Reasons, d.Error, c.decision, c.reasons)
			}
			if d.Workflow != "web" {
				t.Errorf("workflow = %q", d.Workflow)
			}
			if c.decision == CheckFailed && d.Error == "" {
				t.Error("a failed check has no error")
			}
		})
	}
}

// TestDecideFingerprint: the inputs a build would run with are the head,
// the image config hash, the key files and the base digest of this check.
func TestDecideFingerprint(t *testing.T) {
	in := baseline(t, time.Now())
	in.Head, in.BaseDigest = "c9", digestB
	d := Decide(context.Background(), in)
	want := InputsFingerprint{SourceCommit: "c9", ImageConfigHash: in.Record.ImageConfigHash, KeyFiles: in.Record.KeyFiles, BaseDigest: digestB}
	if !d.Inputs.Equal(want) {
		t.Fatalf("fingerprint = %+v, want %+v", d.Inputs, want)
	}
}

// TestCheckBacksOffAfterFailure: a build that failed with the same inputs
// is not paid for again until something changes, or the check is forced.
func TestCheckBacksOffAfterFailure(t *testing.T) {
	now := time.Now()
	for _, status := range []string{"FAILURE", "TIMEOUT", "INTERNAL_ERROR"} {
		t.Run(status, func(t *testing.T) {
			in := baseline(t, now)
			in.BaseDigest = digestB // the base moved: a rebuild is due
			first := Decide(context.Background(), in)
			if first.Decision != Rebuild {
				t.Fatalf("first = %+v", first)
			}
			in.LastCheck = &CheckState{Decision: Rebuild, BuildID: "b2", BuildInputs: &first.Inputs}
			in.LastBuildStatus = status
			if d := Decide(context.Background(), in); d.Decision != RebuildFailedLast || !slices.Equal(d.Reasons, []string{ReasonBase}) {
				t.Fatalf("same inputs after %s = %+v", status, d)
			}

			// A changed input (a new commit) is worth a new build.
			changed := in
			changed.Head = "c2"
			if d := Decide(context.Background(), changed); d.Decision != Rebuild {
				t.Fatalf("changed inputs = %+v", d)
			}
			forced := in
			forced.Force = true
			if d := Decide(context.Background(), forced); d.Decision != Rebuild || !slices.Contains(d.Reasons, ReasonForce) {
				t.Fatalf("forced = %+v", d)
			}
		})
	}
	// A build that ended without failing, yet left the trigger firing
	// (a gate that kept a newer record, say), would do the same again: it
	// backs off too, saying why. An unknown status does not.
	for _, status := range []string{"SUCCESS", "CANCELLED", "EXPIRED", ""} {
		in := baseline(t, now)
		in.BaseDigest = digestB
		fp := Decide(context.Background(), in).Inputs
		in.LastCheck = &CheckState{Decision: Rebuild, BuildID: "b2", BuildInputs: &fp}
		in.LastBuildStatus = status
		d := Decide(context.Background(), in)
		switch {
		case status == "" && d.Decision != Rebuild:
			t.Errorf("after an unknown status: %+v", d)
		case status != "" && (d.Decision != RebuildFailedLast || !slices.Equal(d.Reasons, []string{ReasonBase, ReasonLastBuildIneffective})):
			t.Errorf("after %s: %+v", status, d)
		}
	}

	// A base digest that couldn't be read tonight doesn't make the failed
	// build's inputs look new.
	in := baseline(t, now)
	in.Record.BuiltAt = now.Add(-15 * 24 * time.Hour) // max-age fires
	in.BaseDigest = digestB
	fp := Decide(context.Background(), in).Inputs
	in.LastCheck = &CheckState{Decision: Rebuild, BuildID: "b2", BuildInputs: &fp}
	in.LastBuildStatus = "FAILURE"
	in.BaseDigest = ""
	if d := Decide(context.Background(), in); d.Decision != RebuildFailedLast {
		t.Fatalf("unknown base digest after a failure: %+v", d)
	}
}

// TestDecideWaitsForRunningBuild: a build of the same inputs that hasn't
// finished is not submitted a second time.
func TestDecideWaitsForRunningBuild(t *testing.T) {
	in := baseline(t, time.Now())
	in.BaseDigest = digestB
	fp := Decide(context.Background(), in).Inputs
	in.LastCheck = &CheckState{Decision: Rebuild, BuildID: "b2", BuildInputs: &fp}
	in.LastBuildStatus = "WORKING"
	if d := Decide(context.Background(), in); d.Decision != Skip || !slices.Contains(d.Reasons, ReasonBuildRunning) {
		t.Fatalf("Decide = %+v", d)
	}
}

func TestLatestDriftTrigger(t *testing.T) {
	in := baseline(t, time.Now())
	if d := Decide(context.Background(), in); d.Decision != Skip {
		t.Fatalf("latest at the record's digest: %+v", d)
	}
	// Another build promoted latest after this record was written (a
	// promote race): the record no longer describes what runs.
	in.LatestDigest = digestOther
	if d := Decide(context.Background(), in); d.Decision != Rebuild || !slices.Equal(d.Reasons, []string{ReasonLatestDrift}) {
		t.Fatalf("drifted latest: %+v", d)
	}
}

func TestMatchPaths(t *testing.T) {
	got := MatchPaths([]string{"packages/**", "docs/*.md"}, []string{"README.md", "packages/a/src/x.ts", "docs/a.md", "docs/sub/b.md"})
	if !slices.Equal(got, []string{"packages/a/src/x.ts", "docs/a.md"}) {
		t.Fatalf("MatchPaths = %v", got)
	}
}

func TestCheckStateRoundTrip(t *testing.T) {
	at := time.Date(2026, 9, 29, 5, 30, 0, 0, time.UTC)
	s := CheckState{Version: CheckVersion, CheckedAt: at, Decision: Rebuild, Reasons: []string{ReasonBase}, BuildID: "b1",
		BuildInputs: &InputsFingerprint{SourceCommit: "c1", KeyFiles: map[string]string{"a": "1"}}, LastBuildStatus: "QUEUED", LastBuildAt: &at}
	data, err := s.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"checked_at"`, `"decision"`, `"reasons"`, `"build_id"`, `"build_inputs"`, `"last_build_status"`, `"last_build_at"`} {
		if !strings.Contains(string(data), key) {
			t.Errorf("check.json lacks %s: %s", key, data)
		}
	}
	back, err := ParseCheckState(data)
	if err != nil || back.BuildID != "b1" || !back.BuildInputs.Equal(*s.BuildInputs) || !back.LastBuildAt.Equal(at) {
		t.Fatalf("round trip = %+v, %v", back, err)
	}
	if CheckKey("s", "w") != "builds/s/w/check.json" {
		t.Errorf("CheckKey = %s", CheckKey("s", "w"))
	}
}

// catalogInputs is one catalog entry's state as the daily check reads it
// (PIC4): the copy tonight, the record of the last build of it, and the
// base the entry would be built from.
func catalogInputs(now time.Time) CatalogInputs {
	return CatalogInputs{
		Entry:            "agent",
		DefinitionSHA256: strings.Repeat("a", 64),
		Record: &CatalogRecordState{
			DefinitionSHA256: strings.Repeat("a", 64),
			SourceCommit:     "c1",
			BaseRef:          "base:1", BaseDigest: digestA,
			Epoch: BaseEpoch, BuiltAt: now.Add(-2 * time.Hour),
		},
		BaseRef: "base:1", BaseDigest: digestA,
		Epoch:  BaseEpoch,
		MaxAge: 24 * time.Hour,
		Now:    now,
	}
}

// TestCheckTriggersOnACatalogDefinitionChange: the daily check's one new
// trigger. A catalog entry whose copied definition is not the one its last
// build read is rebuilt; a copy that did not change is not, and an entry
// with no record is built. The trigger is what makes a rebuild of an entry
// possible at all when neither its definition nor its base has moved (F4),
// since an entry has no commits of its own to watch. How often such a
// rebuild runs is the schedule's business (PIC7), not this decision's.
func TestCheckTriggersOnACatalogDefinitionChange(t *testing.T) {
	now := time.Date(2026, 11, 3, 5, 30, 0, 0, time.UTC)
	cases := []struct {
		name     string
		mod      func(*CatalogInputs)
		decision string
		reasons  []string
	}{
		{"the copy did not change", func(*CatalogInputs) {}, Skip, nil},
		{"the definition changed", func(in *CatalogInputs) {
			in.DefinitionSHA256 = strings.Repeat("b", 64)
		}, Rebuild, []string{ReasonCatalogDefinition}},
		{"no record", func(in *CatalogInputs) { in.Record = nil }, Rebuild, []string{ReasonNoRecord}},
		{"force", func(in *CatalogInputs) { in.Force = true }, Rebuild, []string{ReasonForce}},
		{"force, with nothing changed", func(in *CatalogInputs) {
			in.Force = true
			in.MaxAge = 0
		}, Rebuild, []string{ReasonForce}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := catalogInputs(now)
			tc.mod(&in)
			got := DecideCatalog(in)
			if got.Entry != "agent" || got.Decision != tc.decision || !slices.Equal(got.Reasons, tc.reasons) {
				t.Fatalf("decided %s %v, want %s %v", got.Decision, got.Reasons, tc.decision, tc.reasons)
			}
		})
	}
}

// catalogContextInputs is catalogInputs for an entry that names a build
// context: the digest the copy staged and the one the entry's last build
// recorded are the same value, so nothing about the context has moved.
func catalogContextInputs(now time.Time) CatalogInputs {
	in := catalogInputs(now)
	in.ContextSHA256 = strings.Repeat("e", 64)
	in.Record.ContextCommit, in.Record.ContextSHA256 = "c2", in.ContextSHA256
	return in
}

// TestDecideCatalogFiresOnAContextChange: a catalog entry whose build context
// moved is rebuilt. The digest is the one the copy staged beside the
// Dockerfile, read from the bucket and never from the repository (D1401), so
// the check learns the context moved without a credential. The context is its
// own reason and not the definition's (D1402): a night when both moved records
// both, in the order they are evaluated, so an operator can tell a Dockerfile
// edit from a repository edit.
func TestDecideCatalogFiresOnAContextChange(t *testing.T) {
	now := time.Date(2026, 11, 3, 5, 30, 0, 0, time.UTC)
	in := catalogContextInputs(now)
	in.ContextSHA256 = strings.Repeat("f", 64)
	if got := DecideCatalog(in); got.Decision != Rebuild || !slices.Equal(got.Reasons, []string{ReasonCatalogContext}) {
		t.Fatalf("a moved context: %s %v", got.Decision, got.Reasons)
	}
	in = catalogContextInputs(now)
	in.DefinitionSHA256 = strings.Repeat("b", 64)
	in.ContextSHA256 = strings.Repeat("f", 64)
	if got := DecideCatalog(in); got.Decision != Rebuild || !slices.Equal(got.Reasons, []string{ReasonCatalogDefinition, ReasonCatalogContext}) {
		t.Fatalf("a changed definition and a moved context: %s %v", got.Decision, got.Reasons)
	}
}

// TestDecideCatalogDoesNotFireOnAnUnchangedContext: a staged digest the last
// build recorded is no change, and the back-off's fingerprint carries it, so
// the decision of a night when nothing moved is a skip and two runs of the
// same inputs are the same build — a context that moved and moved back is one
// rebuild and not two.
func TestDecideCatalogDoesNotFireOnAnUnchangedContext(t *testing.T) {
	now := time.Date(2026, 11, 3, 5, 30, 0, 0, time.UTC)
	in := catalogContextInputs(now)
	got := DecideCatalog(in)
	if got.Decision != Skip || len(got.Reasons) != 0 {
		t.Fatalf("an unchanged context: %s %v", got.Decision, got.Reasons)
	}
	if !got.Inputs.Equal(DecideCatalog(in).Inputs) {
		t.Fatalf("two runs of one unchanged context fingerprint differently: %+v", got.Inputs)
	}
	moved := in
	moved.ContextSHA256 = strings.Repeat("f", 64)
	if got.Inputs.Equal(DecideCatalog(moved).Inputs) {
		t.Fatalf("a moved context fingerprints as the unchanged one (%+v), so the back-off would count it as the same build", got.Inputs)
	}
}

// catalogTemplateInputs is catalogInputs for an entry whose last build ran the
// template a rebuild would run: the salt the check knows is the one the record
// carries, so the engine's own way of building has not moved.
func catalogTemplateInputs(now time.Time) CatalogInputs {
	in := catalogInputs(now)
	salt := gcp.TemplateSaltV2Prefix + strings.Repeat("d", 64)
	in.TemplateSalt, in.Record.TemplateSalt = salt, salt
	return in
}

// TestDecideCatalogFiresOnATemplateChange: an engine-side change to how a
// catalog image is built reaches the entries the release behind built. The salt
// covers the embedded build template, and the copied definition and the context
// are the same bytes either way, so without this trigger a release that adds a
// build step rebuilds every workflow image and no catalog entry at all (F33,
// D1402's second half). A caller that states no salt fires nothing: it has
// nothing to compare a record with, which is the workflow check's own rule.
func TestDecideCatalogFiresOnATemplateChange(t *testing.T) {
	now := time.Date(2026, 11, 3, 5, 30, 0, 0, time.UTC)
	in := catalogTemplateInputs(now)
	if got := DecideCatalog(in); got.Decision != Skip || len(got.Reasons) != 0 {
		t.Fatalf("an unchanged template: %s %v", got.Decision, got.Reasons)
	}
	// The fingerprint carries the salt, so the back-off tells a failed build of
	// the old template from one of the new, and a template that moved and moved
	// back is the inputs the last build already ran with.
	moved := in
	moved.TemplateSalt = gcp.TemplateSaltV2Prefix + strings.Repeat("e", 64)
	got := DecideCatalog(moved)
	if got.Decision != Rebuild || !slices.Equal(got.Reasons, []string{ReasonCatalogTemplate}) {
		t.Fatalf("a changed template: %s %v", got.Decision, got.Reasons)
	}
	if got.Inputs.Equal(DecideCatalog(in).Inputs) {
		t.Fatalf("a changed template fingerprints as the unchanged one (%+v), so the back-off would count it as the same build", got.Inputs)
	}
	none := catalogInputs(now)
	none.Record.TemplateSalt = gcp.TemplateSaltV2Prefix + strings.Repeat("d", 64)
	if got := DecideCatalog(none); got.Decision != Skip || len(got.Reasons) != 0 {
		t.Fatalf("a caller that states no template: %s %v", got.Decision, got.Reasons)
	}
}

// TestCheckRebuildsACatalogImageOnABaseChange: an entry reuses the base and
// max-age triggers per entry. The base trigger is the base-image epoch, which a
// change to the base image's own files moves (D3446) — not the base's digest,
// which moves on a rebuild within a release (D3445) — and an image older than
// the entry's max-age is rebuilt. The base release is the reason of its own
// (ReasonBaseRelease, read by the caller off the job's base), not this one.
func TestCheckRebuildsACatalogImageOnABaseChange(t *testing.T) {
	now := time.Date(2026, 11, 3, 5, 30, 0, 0, time.UTC)
	in := catalogInputs(now)
	in.Epoch = BaseEpoch + 1
	if got := DecideCatalog(in); got.Decision != Rebuild || !slices.Equal(got.Reasons, []string{ReasonBase}) {
		t.Fatalf("a moved epoch: %s %v", got.Decision, got.Reasons)
	}
	// A record written before the epoch existed states none, which is stale
	// too (D3445): the entry is rebuilt once and records the epoch it ran
	// under.
	in = catalogInputs(now)
	in.Record.Epoch = 0
	if got := DecideCatalog(in); got.Decision != Rebuild || !slices.Equal(got.Reasons, []string{ReasonBase}) {
		t.Fatalf("a record with no epoch: %s %v", got.Decision, got.Reasons)
	}
	// A new base release, or the base rebuilt at another digest within the same
	// epoch, is not a rebuild: the fugaro in the base is what moved, and a job
	// upgrades itself.
	in = catalogInputs(now)
	in.BaseDigest = digestB
	if got := DecideCatalog(in); got.Decision != Skip || len(got.Reasons) != 0 {
		t.Fatalf("a moved base digest: %s %v", got.Decision, got.Reasons)
	}
	in = catalogInputs(now)
	in.BaseRef = "base:2"
	if got := DecideCatalog(in); got.Decision != Skip || len(got.Reasons) != 0 {
		t.Fatalf("a changed base ref: %s %v", got.Decision, got.Reasons)
	}
	in = catalogInputs(now)
	in.BaseDigest = ""
	if got := DecideCatalog(in); got.Decision != Skip || len(got.Reasons) != 0 {
		t.Fatalf("an unreadable base digest: %s %v", got.Decision, got.Reasons)
	}
	in = catalogInputs(now)
	in.Record.BuiltAt = now.Add(-25 * time.Hour)
	if got := DecideCatalog(in); got.Decision != Rebuild || !slices.Equal(got.Reasons, []string{ReasonMaxAge}) {
		t.Fatalf("an image past its max-age: %s %v", got.Decision, got.Reasons)
	}
	// Two triggers at once are recorded in the order they are evaluated.
	in = catalogInputs(now)
	in.DefinitionSHA256 = strings.Repeat("b", 64)
	in.Record.BuiltAt = now.Add(-25 * time.Hour)
	if got := DecideCatalog(in); got.Decision != Rebuild || !slices.Equal(got.Reasons, []string{ReasonCatalogDefinition, ReasonMaxAge}) {
		t.Fatalf("a changed definition and an old image: %s %v", got.Decision, got.Reasons)
	}
	// The definition is evaluated before the epoch, so a night when both moved
	// records both in that order: the epoch runs after the definition
	// comparison and appends to what it recorded, never ahead of it.
	in = catalogInputs(now)
	in.DefinitionSHA256 = strings.Repeat("b", 64)
	in.Epoch = BaseEpoch + 1
	if got := DecideCatalog(in); got.Decision != Rebuild || !slices.Equal(got.Reasons, []string{ReasonCatalogDefinition, ReasonBase}) {
		t.Fatalf("a changed definition and a moved epoch: %s %v", got.Decision, got.Reasons)
	}
}

// TestCheckRebuildsACatalogImageOnAnEarlierReleaseBase: the base-release
// trigger. A record whose own base names an earlier release than the base a
// rebuild would be built FROM holds a runner older than the launcher's stamp, so
// the nightly check rebuilds the entry with no hand step (the 2026-12-04
// incident, D3446's 2026-12-05 amendment). A record on the job's own release,
// one NEWER than it (a newer CLI built it before the job was redeployed), and
// either release unreadable, leaves it a skip: unknown is not older.
func TestCheckRebuildsACatalogImageOnAnEarlierReleaseBase(t *testing.T) {
	now := time.Date(2026, 11, 3, 5, 30, 0, 0, time.UTC)
	in := catalogInputs(now)
	in.RecordRelease, in.BaseRelease = "0.33.1", "0.34.0"
	if got := DecideCatalog(in); got.Decision != Rebuild || !slices.Equal(got.Reasons, []string{ReasonBaseRelease}) {
		t.Fatalf("an entry built FROM an earlier release's base: %s %v", got.Decision, got.Reasons)
	}
	in = catalogInputs(now)
	in.RecordRelease, in.BaseRelease = "0.34.0", "0.34.0"
	if got := DecideCatalog(in); got.Decision != Skip || len(got.Reasons) != 0 {
		t.Fatalf("an entry on the job's own base release: %s %v", got.Decision, got.Reasons)
	}
	// A record NEWER than the job's base (an entry built by a newer CLI before
	// the job was redeployed) is not rebuilt: a build FROM the older base would
	// put back the runner the trigger exists to replace.
	in = catalogInputs(now)
	in.RecordRelease, in.BaseRelease = "0.34.0", "0.33.1"
	if got := DecideCatalog(in); got.Decision != Skip || len(got.Reasons) != 0 {
		t.Fatalf("an entry newer than the job's base release: %s %v", got.Decision, got.Reasons)
	}
	// The record's base names no release of ours — a custom base — so the
	// trigger is left out, as it is when the job's own base names none.
	in = catalogInputs(now)
	in.RecordRelease, in.BaseRelease = "", "0.34.0"
	if got := DecideCatalog(in); got.Decision != Skip || len(got.Reasons) != 0 {
		t.Fatalf("a record whose base names no release: %s %v", got.Decision, got.Reasons)
	}
	in = catalogInputs(now)
	in.RecordRelease, in.BaseRelease = "0.33.1", ""
	if got := DecideCatalog(in); got.Decision != Skip || len(got.Reasons) != 0 {
		t.Fatalf("a job base that names no release: %s %v", got.Decision, got.Reasons)
	}
}

// TestCheckRebuildsACatalogImageWhenABakedRepositoriesLockfilesMoved: the
// fourth trigger an entry reuses (reconciliation §4). A baked entry's
// dependency files are what the workflow check's lockfiles trigger watches,
// and an entry has no checkout of its own: the caller reads them from the
// baked repository's tree and says so here, so a moved lockfile is a rebuild
// and a night when nothing moved is not.
func TestCheckRebuildsACatalogImageWhenABakedRepositoriesLockfilesMoved(t *testing.T) {
	now := time.Date(2026, 11, 3, 5, 30, 0, 0, time.UTC)
	in := catalogInputs(now)
	in.Lockfiles = true
	if got := DecideCatalog(in); got.Decision != Rebuild || !slices.Equal(got.Reasons, []string{ReasonLockfiles}) {
		t.Fatalf("moved lockfiles: %s %v", got.Decision, got.Reasons)
	}
	in = catalogInputs(now)
	in.Lockfiles = true
	in.DefinitionSHA256 = strings.Repeat("b", 64)
	if got := DecideCatalog(in); got.Decision != Rebuild || !slices.Equal(got.Reasons, []string{ReasonCatalogDefinition, ReasonLockfiles}) {
		t.Fatalf("a changed definition and moved lockfiles: %s %v", got.Decision, got.Reasons)
	}
}

// catalogLastCheck records on in the last check the scheduled run wrote for
// these inputs: the build it submitted, what that build ran with, and — as
// the caller reads it from Cloud Build — the status of that build.
func catalogLastCheck(in *CatalogInputs, status string) {
	inputs := *in
	inputs.Record = nil
	fp := DecideCatalog(inputs).Inputs
	in.LastCheck = &CatalogCheckState{
		Version: CatalogCheckVersion, Decision: Rebuild,
		BuildID: "b1", BuildInputs: &fp, LastBuildStatus: status,
	}
	in.LastBuildStatus = status
}

// TestCheckCatalogEntryIsBackedOffAfterAFailedBuild: the back-off the
// scheduled catalog check reuses from the daily check (D1148). An entry whose
// last build of these very inputs failed is rebuild-failed-last, not a
// rebuild: without this, an entry whose Dockerfile cannot build would be paid
// for on every scheduled run, because a failed build writes no record and the
// max-age trigger keeps firing. A build that is still running leaves it a
// skip, and a build of *other* inputs is no back-off at all.
func TestCheckCatalogEntryIsBackedOffAfterAFailedBuild(t *testing.T) {
	now := time.Date(2026, 11, 3, 5, 30, 0, 0, time.UTC)

	// A failed build of tonight's inputs, with no record since: the entry is
	// paused rather than rebuilt.
	in := catalogInputs(now)
	in.Record = nil
	catalogLastCheck(&in, "FAILURE")
	if got := DecideCatalog(in); got.Decision != RebuildFailedLast || !slices.Equal(got.Reasons, []string{ReasonNoRecord}) {
		t.Fatalf("a failed last build: %s %v, want %s", got.Decision, got.Reasons, RebuildFailedLast)
	}

	// The same, on an entry that has a record: the max-age trigger fires, and
	// the back-off holds it back.
	in = catalogInputs(now)
	in.Record.BuiltAt = now.Add(-25 * time.Hour)
	catalogLastCheck(&in, "TIMEOUT")
	if got := DecideCatalog(in); got.Decision != RebuildFailedLast || !slices.Equal(got.Reasons, []string{ReasonMaxAge}) {
		t.Fatalf("a failed last build past max-age: %s %v", got.Decision, got.Reasons)
	}

	// Still running: a skip, so two runs never build the same entry at once.
	in = catalogInputs(now)
	in.Record.BuiltAt = now.Add(-25 * time.Hour)
	catalogLastCheck(&in, "WORKING")
	if got := DecideCatalog(in); got.Decision != Skip || !slices.Equal(got.Reasons, []string{ReasonMaxAge, ReasonBuildRunning}) {
		t.Fatalf("a running last build: %s %v", got.Decision, got.Reasons)
	}

	// A final build that did not fail and did not clear the trigger: the
	// entry is backed off too, and the note says why.
	in = catalogInputs(now)
	in.Record.BuiltAt = now.Add(-25 * time.Hour)
	catalogLastCheck(&in, "SUCCESS")
	if got := DecideCatalog(in); got.Decision != RebuildFailedLast || !slices.Equal(got.Reasons, []string{ReasonMaxAge, ReasonLastBuildIneffective}) {
		t.Fatalf("an ineffective last build: %s %v", got.Decision, got.Reasons)
	}

	// The inputs moved: the back-off no longer applies, and the entry is
	// rebuilt.
	in = catalogInputs(now)
	in.Record.BuiltAt = now.Add(-25 * time.Hour)
	catalogLastCheck(&in, "FAILURE")
	in.BaseDigest = digestB
	if got := DecideCatalog(in); got.Decision != Rebuild {
		t.Fatalf("a failed build of other inputs: %s %v", got.Decision, got.Reasons)
	}

	// A forced run ignores the back-off, as the workflow check's does.
	in = catalogInputs(now)
	in.Record = nil
	in.Force = true
	catalogLastCheck(&in, "FAILURE")
	if got := DecideCatalog(in); got.Decision != Rebuild {
		t.Fatalf("a forced run: %s %v", got.Decision, got.Reasons)
	}
}

// TestCheckCatalogDecidesEveryEntryOfTheCatalog: the scheduled check's one
// pass (CheckCatalog, D1148). It decides every entry the catalog holds, in
// the catalog's own order, and an entry that is a prebuilt image has nothing
// to build and is passed over — so a project with one catalog gets one
// scheduled check, not one scheduler per entry.
func TestCheckCatalogDecidesEveryEntryOfTheCatalog(t *testing.T) {
	now := time.Date(2026, 11, 3, 5, 30, 0, 0, time.UTC)
	cat := &config.Catalog{Entries: []config.Entry{
		{Name: "agent", Source: config.Source{Kind: config.SourceDockerfile, Repo: "o/r", Path: "Dockerfile"}},
		{Name: "tools", Source: config.Source{Kind: config.SourceDockerfile, Repo: "o/r", Path: "tools/Dockerfile"}},
		{Name: "pinned", Source: config.Source{Kind: config.SourceImage, Image: "ghcr.io/o/image:1"}},
	}}
	unchanged := catalogInputs(now)
	unchanged.Entry = "agent"
	moved := catalogInputs(now)
	moved.Entry, moved.Epoch = "tools", BaseEpoch+1
	got, err := CheckCatalog(cat, map[string]CatalogInputs{"agent": unchanged, "tools": moved})
	if err != nil {
		t.Fatalf("CheckCatalog: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("decided %d entries, want 2 (the prebuilt image is passed over): %+v", len(got), got)
	}
	if got[0].Entry != "agent" || got[0].Decision != Skip {
		t.Errorf("agent: %s %v, want %s", got[0].Decision, got[0].Reasons, Skip)
	}
	if got[1].Entry != "tools" || got[1].Decision != Rebuild || !slices.Equal(got[1].Reasons, []string{ReasonBase}) {
		t.Errorf("tools: %s %v, want %s (%s)", got[1].Decision, got[1].Reasons, Rebuild, ReasonBase)
	}
	// An entry with no inputs read for it is a failure to decide, not a
	// silent skip: the check never guesses what an entry's definition is.
	if _, err := CheckCatalog(cat, map[string]CatalogInputs{"agent": unchanged}); err == nil {
		t.Fatal("CheckCatalog decided an entry it had no inputs for")
	}
}

// TestCatalogCheckStateRoundTrips: the entry's check.json is what the next
// run's back-off reads, so it round-trips through the same bytes the bucket
// holds, and a document with no version is refused rather than read as one.
func TestCatalogCheckStateRoundTrips(t *testing.T) {
	now := time.Date(2026, 11, 3, 5, 30, 0, 0, time.UTC)
	at := now.Add(-time.Hour)
	s := &CatalogCheckState{
		Version: CatalogCheckVersion, CheckedAt: now, Decision: RebuildFailedLast,
		Reasons: []string{ReasonBase}, BuildID: "b1", LastBuildStatus: "FAILURE", LastBuildAt: &at,
		BuildInputs: &CatalogInputsFingerprint{DefinitionSHA256: strings.Repeat("a", 64), BaseRef: "base:1", BaseDigest: digestA},
	}
	data, err := s.Marshal()
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	back, err := ParseCatalogCheckState(data)
	if err != nil || back.BuildID != "b1" || back.LastBuildStatus != "FAILURE" || back.BuildInputs == nil || !back.BuildInputs.Equal(*s.BuildInputs) {
		t.Fatalf("round trip = %+v, %v", back, err)
	}
	if _, err := ParseCatalogCheckState([]byte(`{"decision":"skip"}`)); err == nil {
		t.Fatal("a check state with no version parsed")
	}
	if got, want := CatalogCheckKey("s", "agent"), "builds/s/catalog/agent/check.json"; got != want {
		t.Errorf("CatalogCheckKey = %q, want %q", got, want)
	}
}

// The downloads digests of two lists of an entry's external files, as
// gcp.DownloadsSHA256 writes them.
var (
	downloadsA = strings.Repeat("5", 64)
	downloadsB = strings.Repeat("6", 64)
)

func TestCatalogStaleOnDownloadsChange(t *testing.T) {
	now := time.Date(2026, 11, 3, 5, 30, 0, 0, time.UTC)
	in := catalogInputs(now)
	in.DownloadsSHA256, in.Record.DownloadsSHA256 = downloadsA, downloadsA
	if got := DecideCatalog(in); got.Decision != Skip || len(got.Reasons) != 0 {
		t.Fatalf("unchanged downloads: %s %v", got.Decision, got.Reasons)
	}
	for name, mod := range map[string]func(*CatalogInputs){
		"changed":  func(in *CatalogInputs) { in.DownloadsSHA256 = downloadsB },
		"added":    func(in *CatalogInputs) { in.Record.DownloadsSHA256 = "" },
		"all gone": func(in *CatalogInputs) { in.DownloadsSHA256 = "" },
	} {
		in := catalogInputs(now)
		in.DownloadsSHA256, in.Record.DownloadsSHA256 = downloadsA, downloadsA
		mod(&in)
		if got := DecideCatalog(in); got.Decision != Rebuild || !slices.Equal(got.Reasons, []string{ReasonDownloads}) {
			t.Errorf("downloads %s: %s %v, want %s %v", name, got.Decision, got.Reasons, Rebuild, []string{ReasonDownloads})
		}
	}
}

func TestCatalogStaleRecordWithoutDownloadsFieldFresh(t *testing.T) {
	// A record the release before wrote: every field this check read then,
	// and no downloads_sha256.
	old := []byte(`{"version":1,"entry":"agent","source_commit":"c1","context_commit":"","context_sha256":"","definition_generation":7,"definition_sha256":"` +
		strings.Repeat("a", 64) + `","template_salt":"","epoch":` + strconv.Itoa(BaseEpoch) +
		`,"base_ref":"base:1","base_digest":"` + digestA + `","image":"img","content_tag":"t","image_digest":"` + digestB +
		`","build_id":"b0","built_at":"2026-11-03T03:30:00Z"}`)
	rec, err := ParseCatalogRecordState(old)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 3, 5, 30, 0, 0, time.UTC)
	in := catalogInputs(now)
	in.Record = rec
	if got := DecideCatalog(in); got.Decision != Skip || len(got.Reasons) != 0 {
		t.Fatalf("an old record for an entry with no downloads: %s %v, want a skip", got.Decision, got.Reasons)
	}
	in.DownloadsSHA256 = downloadsA
	if got := DecideCatalog(in); got.Decision != Rebuild || !slices.Equal(got.Reasons, []string{ReasonDownloads}) {
		t.Fatalf("an old record for an entry that now has downloads: %s %v", got.Decision, got.Reasons)
	}
}

func TestCatalogStaleRetriesAfterDownloadsChange(t *testing.T) {
	now := time.Date(2026, 11, 3, 5, 30, 0, 0, time.UTC)

	// The last build of these inputs failed: backed off.
	in := catalogInputs(now)
	in.DownloadsSHA256 = downloadsA
	catalogLastCheck(&in, "FAILURE")
	if got := DecideCatalog(in); got.Decision != RebuildFailedLast {
		t.Fatalf("a failed build of the same downloads: %s %v, want %s", got.Decision, got.Reasons, RebuildFailedLast)
	}
	// Only the downloads moved since: a build of other inputs, retried.
	in.DownloadsSHA256 = downloadsB
	if got := DecideCatalog(in); got.Decision != Rebuild || !slices.Equal(got.Reasons, []string{ReasonDownloads}) {
		t.Fatalf("a downloads-only change after a failed build: %s %v, want %s", got.Decision, got.Reasons, Rebuild)
	}

	// A check.json the release before wrote stays the same inputs for an
	// entry with no downloads, so its back-off still holds.
	oldCheck := []byte(`{"version":1,"checked_at":"2026-11-03T03:30:00Z","decision":"rebuild","reasons":["max-age"],"build_id":"b1","build_inputs":{"definition_sha256":"` +
		strings.Repeat("a", 64) + `","base_ref":"base:1","base_digest":"` + digestA + `"},"last_build_status":"FAILURE"}`)
	st, err := ParseCatalogCheckState(oldCheck)
	if err != nil {
		t.Fatal(err)
	}
	in = catalogInputs(now)
	in.Record.BuiltAt = now.Add(-25 * time.Hour)
	in.LastCheck, in.LastBuildStatus = st, "FAILURE"
	got := DecideCatalog(in)
	if !got.Inputs.Equal(*st.BuildInputs) || got.Decision != RebuildFailedLast {
		t.Fatalf("an old check.json: %s %v, inputs %+v, want backed off on %+v", got.Decision, got.Reasons, got.Inputs, *st.BuildInputs)
	}
	b, err := json.Marshal(got.Inputs)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"definition_sha256":"` + strings.Repeat("a", 64) + `","base_ref":"base:1","base_digest":"` + digestA + `"}`; string(b) != want {
		t.Fatalf("the inputs of an entry with no downloads encode as\n%s\nwant\n%s", b, want)
	}
}
