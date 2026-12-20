package cli

//fugaro:labels sharedcfg

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/yamledit"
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
