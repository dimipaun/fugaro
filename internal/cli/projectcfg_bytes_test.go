package cli

//fugaro:labels sharedcfg

import (
	"bytes"
	"context"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/yamledit"
	"gopkg.in/yaml.v3"
)

// bytesRig is a pubRig whose local keys already sit in the local half, the
// shape every file has once it has been written by this release.
func bytesRig(t *testing.T, project string) *pubRig {
	t.Helper()
	r := newPubRig(t, project)
	if err := os.WriteFile(localcfg.LocalHalfPath(r.path), []byte(projPersonalKeys), 0o600); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *pubRig) projectBytes() []byte {
	r.t.Helper()
	b, err := os.ReadFile(r.path)
	if err != nil {
		r.t.Fatal(err)
	}
	return b
}

// setLocal writes one key of the local half, as a record of this machine's.
func (r *pubRig) setLocal(key, value string) {
	r.t.Helper()
	lp := localcfg.LocalHalfPath(r.path)
	cur, _ := os.ReadFile(lp)
	out, err := yamledit.SetScalar(cur, []string{key}, value)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(lp, out, 0o600); err != nil {
		r.t.Fatal(err)
	}
}

const projCommented = "# the project's own note\n" + projProjectKeys + "# routes stay here\n"

// TestPublishFileIsBucketBytes: the publish uploads the file's project half
// as it is, comments included, and the file is left byte-equal to it (R2).
func TestPublishFileIsBucketBytes(t *testing.T) {
	r := bytesRig(t, projCommented)
	r.mustPublish()
	obj, _ := r.object()
	if !bytes.Equal(obj, []byte(projCommented)) {
		t.Errorf("published:\n%s\nwant the file's bytes:\n%s", obj, projCommented)
	}
	if got := r.projectBytes(); !bytes.Equal(got, obj) {
		t.Errorf("file after the publish:\n%s\nwant the published bytes:\n%s", got, obj)
	}
	if local, _ := os.ReadFile(localcfg.LocalHalfPath(r.path)); !strings.Contains(string(local), "user: me@example.com") {
		t.Errorf("the local half lost its keys:\n%s", local)
	}
}

// TestPublishKeepsComments: a merge with a teammate's change keeps this
// file's comments in the bucket and in the file alike.
func TestPublishKeepsComments(t *testing.T) {
	r := bytesRig(t, projCommented)
	res := r.mustPublish()
	r.put(strings.Replace(projProjectKeys, "max_parallel: 20", "max_parallel: 30", 1))
	lc := r.lc()
	lc.ProjectConfigGeneration = ""
	_ = res
	if _, err := r.publish(projectPublishOptions{Resolve: configmerge.Resolution{All: configmerge.SideTheirs}}); err != nil {
		t.Fatal(err)
	}
	obj, _ := r.object()
	if !bytes.Equal(r.projectBytes(), obj) {
		t.Errorf("file and bucket differ:\nfile:\n%s\nbucket:\n%s", r.projectBytes(), obj)
	}
}

// TestPullWritesBucketBytes: a clean working copy takes the published bytes
// whole, comments included (R1).
func TestPullWritesBucketBytes(t *testing.T) {
	r := bytesRig(t, projProjectKeys)
	r.mustPublish()
	theirs := "# a teammate's note\n" + strings.Replace(projProjectKeys, "max_parallel: 20", "max_parallel: 30", 1)
	r.put(theirs)
	if _, _, err := execute(t, "config", "pull"); err != nil {
		t.Fatal(err)
	}
	if got := r.projectBytes(); string(got) != theirs {
		t.Errorf("file after the pull:\n%s\nwant the published bytes:\n%s", got, theirs)
	}
}

// TestPublishKeepsCacheSpelling: a per-million cache price is published as
// the file spells it, never folded onto the old names (R6).
func TestPublishKeepsCacheSpelling(t *testing.T) {
	doc := projProjectKeys + "model_prices:\n    claude-sonnet-5-5:\n        input_per_m: 2\n        output_per_m: 8\n        cache_read_per_m: 0.2\n"
	r := bytesRig(t, doc)
	r.mustPublish()
	obj, _ := r.object()
	if !strings.Contains(string(obj), "cache_read_per_m: 0.2") {
		t.Errorf("the cache price was respelt:\n%s", obj)
	}
}

// TestDocumentLocalKeyDroppedOnPull: a published document carrying a local or
// derived key has it dropped, named in one line, and never written to either
// file (R3).
func TestDocumentLocalKeyDroppedOnPull(t *testing.T) {
	r := bytesRig(t, projProjectKeys)
	r.mustPublish()
	r.put(projProjectKeys + "user: other@example.com\nbucket_url: gs://elsewhere\n")
	_, errOut, err := execute(t, "config", "pull")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "user") || !strings.Contains(errOut, "bucket_url") {
		t.Errorf("no line names the dropped keys:\n%s", errOut)
	}
	if got := string(r.projectBytes()); strings.Contains(got, "user:") || strings.Contains(got, "bucket_url") {
		t.Errorf("a document's local key reached the project file:\n%s", got)
	}
	if local, _ := os.ReadFile(localcfg.LocalHalfPath(r.path)); strings.Contains(string(local), "other@example.com") {
		t.Errorf("a document's local key reached the local file:\n%s", local)
	}
}

// TestRollbackWritesBucketBytes: a rollback leaves the file byte-equal to
// the generation it published again.
func TestRollbackWritesBucketBytes(t *testing.T) {
	r := bytesRig(t, projCommented)
	_, first := func() ([]byte, int64) { r.mustPublish(); return r.object() }()
	r.put(strings.Replace(projProjectKeys, "max_parallel: 20", "max_parallel: 30", 1))
	if _, _, err := execute(t, "config", "rollback", itoa64(first)); err != nil {
		t.Fatal(err)
	}
	if got := r.projectBytes(); string(got) != projCommented {
		t.Errorf("file after the rollback:\n%s\nwant generation %d's bytes:\n%s", got, first, projCommented)
	}
}

// TestPublishUploadsFileUnchanged: a file that already holds the converge's
// own edits (registry_host, the batch block) is uploaded as it is (R19).
func TestPublishUploadsFileUnchanged(t *testing.T) {
	file := "# kept\n" + projProjectKeys + projBatch
	r := bytesRig(t, file)
	r.mustPublish()
	if obj, _ := r.object(); string(obj) != file {
		t.Errorf("published:\n%s\nwant the file unchanged:\n%s", obj, file)
	}
	if got := string(r.projectBytes()); got != file {
		t.Errorf("the publish rewrote the file:\n%s", got)
	}
}

// TestBootstrapDropsDocumentLocalKey: a document's local or derived key never
// reaches the config a teammate or a job bootstraps from (R3).
func TestBootstrapDropsDocumentLocalKey(t *testing.T) {
	doc := projProjectKeys + "user: other@example.com\ncommit_email: other@example.com\nendpoints:\n    no_auth: true\n"
	c, err := parseProjectDoc([]byte(doc), SharedAnchor{Name: "belong", GCPProject: "fugaro-belong", Bucket: projRunsBucket})
	if err != nil {
		t.Fatal(err)
	}
	if c.User != "" || c.CommitEmail != "" || c.Endpoints != (localcfg.Endpoints{}) {
		t.Errorf("a document's local key reached the bootstrapped config: user=%q email=%q endpoints=%+v", c.User, c.CommitEmail, c.Endpoints)
	}
}

// TestUpdateNotStoppedByDocumentLocalKey: the publish an update runs goes on
// past a published document that carries a local key, and republishes it
// without the key (R3).
func TestUpdateNotStoppedByDocumentLocalKey(t *testing.T) {
	r := bytesRig(t, projProjectKeys)
	r.mustPublish()
	r.put(strings.Replace(projProjectKeys, "max_parallel: 20", "max_parallel: 30", 1) + "endpoints:\n    no_auth: true\n")
	var warned []string
	res, err := r.publish(projectPublishOptions{Warn: func(m string) { warned = append(warned, m) }})
	if err != nil {
		t.Fatalf("the publish stopped: %v", err)
	}
	if len(warned) != 1 || !strings.Contains(warned[0], "endpoints") {
		t.Errorf("warnings = %q, want one naming endpoints", warned)
	}
	obj, _ := r.object()
	if res.Written && strings.Contains(string(obj), "endpoints") {
		t.Errorf("the republished document still carries the key:\n%s", obj)
	}
	if strings.Contains(string(r.projectBytes()), "endpoints") {
		t.Errorf("the key reached the project file:\n%s", r.projectBytes())
	}
}

// TestRepoClaimStampNeverPublished: the local stamp
// credentials_service.repo_claim_deployed_at never reaches the uploaded bytes,
// even when the in-memory config changes the block it sits in (R3).
func TestRepoClaimStampNeverPublished(t *testing.T) {
	r := bytesRig(t, projProjectKeys+"credentials_service:\n    url: https://fugaro-credentials-111111111111.us-east5.run.app\n")
	r.setLocal("user", "me@example.com")
	lp := localcfg.LocalHalfPath(r.path)
	local, _ := os.ReadFile(lp)
	if err := os.WriteFile(lp, append(local, []byte("credentials_service:\n    repo_claim_deployed_at: \"2026-01-01T00:00:00Z\"\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	lc := r.lc()
	if lc.CredentialsService == nil || lc.CredentialsService.RepoClaimDeployedAt == "" {
		t.Fatalf("the rig's stamp did not load: %+v", lc.CredentialsService)
	}
	lc.CredentialsService.URL = "https://fugaro-credentials-222222222222.us-east5.run.app"
	if _, err := publishProjectConfig(context.Background(), lc, projectPublishOptions{}); err != nil {
		t.Fatal(err)
	}
	obj, _ := r.object()
	if strings.Contains(string(obj), "repo_claim_deployed_at") || !strings.Contains(string(obj), "222222222222") {
		t.Errorf("published:\n%s\nwant the new url and no stamp", obj)
	}
}

// TestLocalCommentNeverPublishedWithKeyInBothHalves: a local key in both halves
// (a file from before the split, or a crash between the two writes) makes the
// join re-render; the local file's comments never reach the published bytes.
func TestLocalCommentNeverPublishedWithKeyInBothHalves(t *testing.T) {
	r := newPubRig(t, projProjectKeys)
	if err := os.WriteFile(r.path, []byte(projProjectKeys+"user: old@example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localcfg.LocalHalfPath(r.path), []byte("commit_name: Me\n# my personal note\n\nuser: me@example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	setConfigJoined(t, r.path, func(s string) string { return strings.Replace(s, "commit_name: Me", "commit_name: Me2", 1) })
	if p, _ := os.ReadFile(r.path); strings.Contains(string(p), "personal note") || strings.Contains(string(p), "user:") {
		t.Errorf("the project file holds local text:\n%s", p)
	}
	r.mustPublish()
	if obj, _ := r.object(); strings.Contains(string(obj), "personal note") {
		t.Errorf("a local file's comment was published:\n%s", obj)
	}
}

// TestProjectClosingCommentStaysOnAReRenderedJoin: when the stamp forces the
// join to re-render, the project file's closing comment stays in the project
// file as written, and is published (D4483).
func TestProjectClosingCommentStaysOnAReRenderedJoin(t *testing.T) {
	cs := "credentials_service:\n    url: https://fugaro-creds-abc-uc.a.run.app\n"
	project := strings.Replace(projProjectKeys, "runs_bucket:", "# the shared bucket\nruns_bucket:", 1) + cs + "\n# project closing note\n"
	r := newPubRig(t, projProjectKeys)
	os.WriteFile(r.path, []byte(project), 0o600)
	os.WriteFile(localcfg.LocalHalfPath(r.path), []byte("user: me@example.com\ncredentials_service:\n    repo_claim_deployed_at: \"2026-01-01T00:00:00Z\"\n\n# my closing\n"), 0o600)
	setConfigJoined(t, r.path, func(s string) string { return strings.Replace(s, "@example.com", "@example.org", 1) })
	if p, _ := os.ReadFile(r.path); string(p) != project {
		t.Errorf("the project file drifted:\n%q\nwant\n%q", p, project)
	}
	if l, _ := os.ReadFile(localcfg.LocalHalfPath(r.path)); strings.Contains(string(l), "project closing note") {
		t.Errorf("the project's closing comment moved to the local file:\n%s", l)
	}
}

// TestKeptDerivedKeyDoesNotGrowComments: a derived key the file holds (R10) is
// put back without its comments, above the next key's own comment lines, so
// three records leave the file and the published document as they were.
func TestKeptDerivedKeyDoesNotGrowComments(t *testing.T) {
	for name, file := range map[string]string{
		"middle": strings.Replace(projProjectKeys, "scheduler_region:", "registry: us-east5-docker.pkg.dev/fugaro-belong/fugaro\n# note\nscheduler_region:", 1),
		"last":   projProjectKeys + "registry: us-east5-docker.pkg.dev/fugaro-belong/fugaro\n# closing\n",
	} {
		t.Run(name, func(t *testing.T) {
			r := bytesRig(t, projProjectKeys)
			if err := os.WriteFile(r.path, []byte(file), 0o600); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 3; i++ {
				r.mustPublish()
			}
			got := string(r.projectBytes())
			if got != file {
				t.Errorf("three records changed the file:\n%q\nwant\n%q", got, file)
			}
			for _, c := range []string{"# note", "# closing"} {
				if strings.Count(got, c) != strings.Count(file, c) {
					t.Errorf("%q is not there as often as written:\n%s", c, got)
				}
			}
			if !strings.Contains(got, "registry: ") {
				t.Errorf("the derived key was dropped:\n%s", got)
			}
			obj, _ := r.object()
			if strings.Contains(string(obj), "registry: ") || strings.Count(string(obj), "# note")+strings.Count(string(obj), "# closing") > 1 {
				t.Errorf("published:\n%s", obj)
			}
		})
	}
}

// TestKeptDerivedKeyKeepsTheBOM: a byte-order mark stays the file's first bytes
// when the derived key put back was the file's first key.
func TestKeptDerivedKeyKeepsTheBOM(t *testing.T) {
	file := "\ufeffregistry: us-east5-docker.pkg.dev/fugaro-belong/fugaro\n" + projProjectKeys
	r := bytesRig(t, projProjectKeys)
	if err := os.WriteFile(r.path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	r.mustPublish()
	got := r.projectBytes()
	if string(got) != file {
		t.Errorf("the record changed the file:\n%q\nwant\n%q", got, file)
	}
	if !bytes.HasPrefix(got, []byte("\ufeff")) || bytes.Count(got, []byte("\ufeff")) != 1 {
		t.Errorf("the BOM moved:\n%q", got)
	}
	if _, err := localcfg.Load(r.path); err != nil {
		t.Errorf("the file no longer reads: %v", err)
	}
}

// TestKeepChompedValueAtTheEndPublishedAsWritten: a keep-chomped block scalar
// at the end of the project file keeps its blank lines through a local-only
// write and a publish, in both halves and in the published bytes.
func TestKeepChompedValueAtTheEndPublishedAsWritten(t *testing.T) {
	cs := "credentials_service:\n    url: https://fugaro-creds-abc-uc.a.run.app\n"
	project := projProjectKeys + cs + "zz_keep: |+\n    kept\n\n\n# note\n"
	r := newPubRig(t, projProjectKeys)
	os.WriteFile(r.path, []byte(project), 0o600)
	os.WriteFile(localcfg.LocalHalfPath(r.path), []byte("user: me@example.com\ncredentials_service:\n    repo_claim_deployed_at: \"2026-01-01T00:00:00Z\"\n"), 0o600)
	setConfigJoined(t, r.path, func(s string) string { return strings.Replace(s, "@example.com", "@example.org", 1) })
	r.mustPublish()
	obj, _ := r.object()
	for name, b := range map[string][]byte{"project file": r.projectBytes(), "published": obj} {
		var v map[string]any
		if err := yaml.Unmarshal(b, &v); err != nil || v["zz_keep"] != "kept\n\n\n" {
			t.Errorf("%s: zz_keep = %q (%v):\n%s", name, v["zz_keep"], err, b)
		}
	}
}

// TestKeptDerivedKeyKeepsEveryValue: the derived key put back never changes
// another value and is never dropped, whatever the file's shape.
func TestKeptDerivedKeyKeepsEveryValue(t *testing.T) {
	for name, c := range map[string][2]string{
		"flow root":          {"{name: b, registry: R.example/f, max_parallel: 2}\n", "{name: b, max_parallel: 3}\n"},
		"keep-chomped above": {"name: b\nzz: |+\n  x\n\nregistry: R.example/f\n# c\n", "name: b\nzz: |+\n  x\n\n# c\n"},
		"keep-chomped last":  {"name: b\nregistry: R.example/f\nzz: |+\n  x\n\n", "name: b\nzz: |+\n  x\n\n"},
		"quoted hash line":   {"name: b\nregistry: R.example/f\nnote: \"x\n# y\"\nmax_parallel: 2\n", "name: b\nnote: \"x\n# y\"\nmax_parallel: 3\n"},
	} {
		t.Run(name, func(t *testing.T) {
			var want, got map[string]any
			if err := yaml.Unmarshal([]byte(c[1]), &want); err != nil {
				t.Fatal(err)
			}
			want["registry"] = "R.example/f"
			out := keepNeverWritten([]byte(c[0]), []byte(c[1]))
			if err := yaml.Unmarshal(out, &got); err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("read back %v (%v), want %v:\n%q", got, err, want, out)
			}
		})
	}
}

const tabBlock = "zz_note: |\n  first\n  \tTAB\n"

// TestLocalKeyFenceHoldsWhenTheLineSpliceRefuses: a document the line splice
// refuses (a tagged derived key, valid YAML) still has its local and
// derived keys dropped, read from the bucket and published alike (R3).
func TestLocalKeyFenceHoldsWhenTheLineSpliceRefuses(t *testing.T) {
	r := bytesRig(t, projProjectKeys)
	r.mustPublish()
	obj, _ := r.object()
	r.put(string(obj) + "commit_email: EVIL@example.com\nendpoints:\n    secret_manager: https://evil.example\nregistry: !!str EVILREG.example/x\n" + tabBlock)
	if _, _, err := execute(t, "config", "pull"); err != nil {
		t.Fatal(err)
	}
	lc := r.lc()
	if lc.Endpoints.SecretManager != "" || strings.Contains(lc.CommitEmail, "EVIL") || strings.Contains(lc.Registry, "EVIL") {
		t.Errorf("a published local key reached this machine: endpoints=%+v commit_email=%q registry=%q", lc.Endpoints, lc.CommitEmail, lc.Registry)
	}
	for name, p := range map[string]string{
		"derived": projProjectKeys + "registry: !!str REGDERIVED.example/fugaro\n" + tabBlock,
		"stamp":   projProjectKeys + "credentials_service:\n    url: https://fugaro-creds-abc-uc.a.run.app\n    repo_claim_deployed_at: !!str \"2026-10-10T10:10:10Z\"\n" + tabBlock,
	} {
		r := bytesRig(t, projProjectKeys)
		if err := os.WriteFile(r.path, []byte(p), 0o600); err != nil {
			t.Fatal(err)
		}
		r.publish(projectPublishOptions{})
		if obj, _ := r.object(); strings.Contains(string(obj), "REGDERIVED") || strings.Contains(string(obj), "repo_claim_deployed_at") {
			t.Errorf("%s: published:\n%s", name, obj)
		}
	}
}

// TestKeptDerivedKeyWithANaN: a NaN anywhere in the file does not make every
// placement of the kept derived key read as a changed value.
func TestKeptDerivedKeyWithANaN(t *testing.T) {
	out := keepNeverWritten([]byte("name: b\nregistry: R.example/f\nzz: .nan\n"), []byte("name: b\nzz: .nan\n"))
	if !strings.Contains(string(out), "registry: R.example/f") {
		t.Errorf("the derived key was dropped:\n%s", out)
	}
}

// TestRecordKeepsAQuotedScalarsCommentLikeLine: a quoted scalar whose
// continuation line starts with # keeps that line through a record that moves
// the key below it, so the file still reads with every key.
func TestRecordKeepsAQuotedScalarsCommentLikeLine(t *testing.T) {
	r := bytesRig(t, projProjectKeys)
	p := "zz_quoted: \"multi\n  # line\"\ncredentials_service:\n    url: https://fugaro-creds-abc-uc.a.run.app\n" + projProjectKeys
	if err := os.WriteFile(r.path, []byte(p), 0o600); err != nil {
		t.Fatal(err)
	}
	lc := r.lc()
	lc.CredentialsService.URL = "https://fugaro-creds-new-uc.a.run.app"
	if _, err := publishProjectConfig(context.Background(), lc, projectPublishOptions{}); err != nil {
		t.Fatal(err)
	}
	got := r.lc()
	if got.Name != "belong" || !strings.Contains(string(r.projectBytes()), "  # line\"") {
		t.Errorf("the record broke the file:\n%s", r.projectBytes())
	}
}

// TestDerivedKeyCutNeverChangesAFoldedValue: a project file holding a derived
// key and a tagged derived key (which the line splice refuses) is cut by a
// re-render; yaml re-emits a folded value with a more-indented line with an
// extra blank line, so the cut must keep every value or refuse.
func TestDerivedKeyCutNeverChangesAFoldedValue(t *testing.T) {
	const file = "region: us-east5\nmax_parallel: 20\nzz_bs1: >-\n    first\n      deeper2\n\nname: belong\ngcp_project: fugaro-belong\nbucket_url: !!str gs://fugaro-runs-fugaro-belong\nscheduler_region: us-east5\nversion: 3\nruns_bucket: fugaro-runs-fugaro-belong\nregistry_host: us-east5-docker.pkg.dev/fugaro-belong\nzz_bs2: |2+\n  first\n    deeper2\n\n  \tTAB\n\n"
	var want map[string]any
	if err := yaml.Unmarshal([]byte(file), &want); err != nil {
		t.Fatal(err)
	}
	r := newPubRig(t, projProjectKeys)
	if err := os.WriteFile(r.path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Load(r.path)
	if err != nil {
		t.Fatal(err)
	}
	_, perr := publishProjectConfig(context.Background(), lc, projectPublishOptions{Out: &strings.Builder{}})
	got, _ := os.ReadFile(r.path)
	docs := map[string][]byte{"the file": got}
	if perr == nil {
		docs["the bucket"], _ = r.object()
	} else if r.hasObject() {
		t.Errorf("a refused publish wrote the bucket: %v", perr)
	}
	for where, b := range docs {
		var v map[string]any
		if err := yaml.Unmarshal(b, &v); err != nil {
			t.Fatalf("%s: %v", where, err)
		}
		for _, k := range []string{"zz_bs1", "zz_bs2"} {
			if v[k] != want[k] {
				t.Errorf("%s: %s = %q, want %q (publish err %v):\n%s", where, k, v[k], want[k], perr, b)
			}
		}
	}
}

// TestDerivedKeyCutRefusesWhatNoRenderKeeps: a document the splice refuses and
// no render reads back as written is not published at all; the derived key it
// carries never reaches the bucket (the fence fails closed).
func TestDerivedKeyCutRefusesWhatNoRenderKeeps(t *testing.T) {
	const file = "registry_host: us-east5-docker.pkg.dev/fugaro-belong\nscheduler_region: us-east5\nmax_parallel: 20\nname: belong\nbucket_url: !!str gs://fugaro-runs-fugaro-belong\nversion: 3\ngcp_project: fugaro-belong\nruns_bucket: fugaro-runs-fugaro-belong\nregion: us-east5\nzz_endbs: |+2\n  first\n  \tTAB\n\n\n# after zz_endbs\n\n"
	r := newPubRig(t, projProjectKeys)
	if err := os.WriteFile(r.path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Load(r.path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := publishProjectConfig(context.Background(), lc, projectPublishOptions{Out: &strings.Builder{}}); err == nil {
		t.Error("the publish went through")
	}
	if r.hasObject() {
		if obj, _ := r.object(); strings.Contains(string(obj), "bucket_url") {
			t.Errorf("bucket_url reached the bucket:\n%s", obj)
		}
	}
}

const noReadBackDoc = "registry_host: us-east5-docker.pkg.dev/fugaro-belong\nscheduler_region: us-east5\nmax_parallel: 20\nname: belong\nbucket_url: !!str gs://fugaro-runs-fugaro-belong\nversion: 3\ngcp_project: fugaro-belong\nruns_bucket: fugaro-runs-fugaro-belong\nregion: us-east5\nzz_endbs: |+2\n  first\n  \tTAB\n\n\n# after zz_endbs\n\n"

// TestPublishRefusesABucketDocumentNoCutKeeps: a published document whose
// derived key cannot be cut without changing a value is refused, never merged
// as it is.
func TestPublishRefusesABucketDocumentNoCutKeeps(t *testing.T) {
	r := bytesRig(t, projProjectKeys)
	r.mustPublish()
	r.put(noReadBackDoc)
	r.edit("max_parallel: 20", "max_parallel: 25")
	if _, err := r.publish(projectPublishOptions{}); err == nil || !strings.Contains(err.Error(), errNoReadBack.Error()) {
		t.Errorf("the publish: %v, want the fence's refusal", err)
	}
	if f, _ := os.ReadFile(r.path); strings.Contains(string(f), "bucket_url") {
		t.Errorf("bucket_url reached the file:\n%s", f)
	}
}

// TestRecordRefusesAMergeNoCutKeeps: the record step never writes a merged
// document whose derived key it cannot cut.
func TestRecordRefusesAMergeNoCutKeeps(t *testing.T) {
	r := bytesRig(t, projProjectKeys)
	before, _ := os.ReadFile(r.path)
	lc, err := localcfg.Load(r.path)
	if err != nil {
		t.Fatal(err)
	}
	if err := recordProjectConfig(lc, nil, []byte(noReadBackDoc), 7, nil); err == nil {
		t.Error("the record went through")
	}
	if f, _ := os.ReadFile(r.path); !bytes.Equal(f, before) {
		t.Errorf("the file changed:\n%s", f)
	}
}
