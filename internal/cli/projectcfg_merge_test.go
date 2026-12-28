package cli

//fugaro:labels sharedcfg

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/agentenv"
	"github.com/dimipaun/fugaro/internal/apply"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

const testLogView = "projects/fugaro-belong/locations/us-east5/buckets/fugaro-runs/views/fugaro-runs"

const (
	projRunsBucket = "fugaro-runs-fugaro-belong"
	projBatch      = `batch:
    image: us-east5-docker.pkg.dev/fugaro-belong/fugaro/edgeweb:1
    machine_type: e2-standard-4
    boot_image: projects/fugaro-belong/global/images/family/fugaro-base-1
    network: projects/fugaro-belong/global/networks/fugaro-runs
    subnetwork: projects/fugaro-belong/regions/us-east5/subnetworks/fugaro-runs
    service_account: fugaro-batch@fugaro-belong.iam.gserviceaccount.com
    opt_in: in
`
	projProjectKeys = `version: 3
name: belong
gcp_project: fugaro-belong
region: us-east5
runs_bucket: fugaro-runs-fugaro-belong
registry_host: us-east5-docker.pkg.dev/fugaro-belong
scheduler_region: us-east5
max_parallel: 20
`
	projPersonalKeys = `user: me@example.com
commit_name: Me
commit_email: me@example.com
layer_generation: "5"
policy_generation: "7"
endpoints:
    no_auth: true
`
)

// pubRig is a working copy of the project config beside a fake runs
// bucket that keeps object generations, the world a merging publish runs in.
type pubRig struct {
	t    *testing.T
	g    *gcpfake.GCS
	path string
}

func newPubRig(t *testing.T, file string) *pubRig {
	t.Helper()
	path := filepath.Join(t.TempDir(), "belong.yaml")
	// The seam's write puts the fixture's local keys (projPersonalKeys) in the
	// local half, where this release keeps them.
	if err := localcfg.WriteConfigFile(path, []byte(file)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FUGARO_CONFIG", path)
	r := &pubRig{t: t, g: gcpfake.NewGCS(t), path: path}
	old := sharedBucketOpener
	sharedBucketOpener = func(context.Context, string) (*blobx.Bucket, error) { return r.g.Bucket(t, projRunsBucket), nil }
	t.Cleanup(func() { sharedBucketOpener = old })
	return r
}

func (r *pubRig) bucket() *blobx.Bucket { return r.g.Bucket(r.t, projRunsBucket) }

func (r *pubRig) lc() *localcfg.Config {
	r.t.Helper()
	lc, err := localcfg.Load(r.path)
	if err != nil {
		r.t.Fatal(err)
	}
	return lc
}

func (r *pubRig) publish(o projectPublishOptions) (projectPublishResult, error) {
	r.t.Helper()
	return publishProjectConfig(context.Background(), r.lc(), o)
}

func (r *pubRig) mustPublish() projectPublishResult {
	r.t.Helper()
	res, err := r.publish(projectPublishOptions{})
	if err != nil {
		r.t.Fatal(err)
	}
	return res
}

func (r *pubRig) object() ([]byte, int64) {
	r.t.Helper()
	data, gen, err := r.bucket().Read(context.Background(), infra.ProjectConfigObject)
	if err != nil {
		r.t.Fatalf("the project document is not there: %v", err)
	}
	return data, gen
}

func (r *pubRig) hasObject() bool {
	_, _, err := r.bucket().Read(context.Background(), infra.ProjectConfigObject)
	return err == nil
}

// put writes the project document as another publisher would.
func (r *pubRig) put(doc string) {
	r.t.Helper()
	b := r.bucket()
	_, gen, err := b.Read(context.Background(), infra.ProjectConfigObject)
	if errors.Is(err, blobx.ErrNotExist) {
		_, err = b.Create(context.Background(), infra.ProjectConfigObject, []byte(doc), "application/yaml")
	} else if err == nil {
		var prev []byte
		prev, _, _ = b.Read(context.Background(), infra.ProjectConfigObject)
		_, err = b.ReplaceIfType(context.Background(), infra.ProjectConfigObject, []byte(doc), "application/yaml", gen, prev)
	}
	if err != nil {
		r.t.Fatal(err)
	}
}

// file is the working copy as a read finds it: the project file with its local
// half joined in, where the personal keys now live.
func (r *pubRig) file() string {
	r.t.Helper()
	data, err := localcfg.ReadConfigFile(r.path)
	if err != nil {
		r.t.Fatal(err)
	}
	return string(data)
}

func (r *pubRig) edit(old, new string) {
	r.t.Helper()
	raw, err := os.ReadFile(r.path)
	if err != nil {
		r.t.Fatal(err)
	}
	s := string(raw)
	// A local key lives in the local half: edit it through the seam.
	if !strings.Contains(s, old) {
		setConfigJoined(r.t, r.path, func(s string) string { return strings.Replace(s, old, new, 1) })
		return
	}
	if err := os.WriteFile(r.path, []byte(strings.Replace(s, old, new, 1)), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func (r *pubRig) versions() int {
	r.t.Helper()
	v, err := r.bucket().ListVersions(context.Background(), infra.ProjectConfigObject)
	if err != nil {
		r.t.Fatal(err)
	}
	return len(v)
}

// docKeys is a document's top-level keys read as a mapping.
func docKeys(t *testing.T, data []byte) map[string]any {
	t.Helper()
	m := map[string]any{}
	if err := yaml.Unmarshal(data, &m); err != nil {
		t.Fatalf("not a mapping: %v\n%s", err, data)
	}
	return m
}

func TestProjectConfigPublishIsConditional(t *testing.T) {
	r := newPubRig(t, projProjectKeys+projPersonalKeys)
	if res := r.mustPublish(); !res.Written || res.Generation == 0 {
		t.Fatalf("the first publish = %+v, want a created object", res)
	}
	_, gen1 := r.object()
	if got := r.lc().ProjectConfigGeneration; got == "" {
		t.Fatal("the generation the publish landed at is not recorded")
	}

	// Another publisher lands between this one's read and its write: the write
	// is conditional on the generation read, so it is refused, re-read and merged.
	r.edit("max_parallel: 20", "max_parallel: 30")
	raced := false
	projectPublishRace = func(context.Context, *blobx.Bucket) {
		if raced {
			return
		}
		raced = true
		data, _ := r.object()
		r.put(strings.Replace(string(data), "scheduler_region: us-east5", "scheduler_region: europe-west1", 1))
	}
	t.Cleanup(func() { projectPublishRace = func(context.Context, *blobx.Bucket) {} })
	res := r.mustPublish()
	if !res.Written || res.Generation <= gen1 {
		t.Fatalf("the publish after the race = %+v, want a newer generation than %d", res, gen1)
	}
	got, _ := r.object()
	m := docKeys(t, got)
	if m["max_parallel"] != 30 || m["scheduler_region"] != "europe-west1" {
		t.Errorf("the document holds %v, want this machine's max_parallel and the other publisher's scheduler_region", m)
	}
	if f := r.file(); !strings.Contains(f, "scheduler_region: europe-west1") {
		t.Errorf("the other publisher's key is not written back into the working copy:\n%s", f)
	}
}

func TestProjectConfigPublishRetriesThenRefuses(t *testing.T) {
	r := newPubRig(t, projProjectKeys+projPersonalKeys)
	r.mustPublish()
	r.edit("max_parallel: 20", "max_parallel: 30")
	n := 0
	projectPublishRace = func(context.Context, *blobx.Bucket) {
		n++
		data, _ := r.object()
		r.put(string(data) + "# " + strings.Repeat("x", n) + "\n")
		r.put(strings.Replace(string(data), "scheduler_region: us-east5", "scheduler_region: "+[]string{"us-east4", "us-west1", "europe-west1", "asia-east1"}[n%4], 1))
	}
	t.Cleanup(func() { projectPublishRace = func(context.Context, *blobx.Bucket) {} })
	_, err := r.publish(projectPublishOptions{})
	if err == nil || !strings.Contains(err.Error(), "another publisher") {
		t.Fatalf("a bucket that moves on every try = %v, want a refusal naming another publisher", err)
	}
	if n != projectConfigTries {
		t.Errorf("the publish tried %d times, want %d", n, projectConfigTries)
	}
}

func TestProjectConfigConflictWritesNothing(t *testing.T) {
	r := newPubRig(t, projProjectKeys+projPersonalKeys)
	r.mustPublish()
	data, gen := r.object()
	r.put(strings.Replace(string(data), "max_parallel: 20", "max_parallel: 40", 1))
	_, theirsGen := r.object()
	r.edit("max_parallel: 20", "max_parallel: 30")
	before := r.file()

	var out strings.Builder
	_, err := r.publish(projectPublishOptions{Out: &out})
	if err == nil || !strings.Contains(err.Error(), "max_parallel too; settle with fugaro apply --ours or --theirs") {
		t.Fatalf("a key changed on both sides = %v, want the conflict refusal", err)
	}
	for _, want := range []string{"max_parallel: base 20, yours 30, published 40"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the conflict listing lacks %q:\n%s", want, out.String())
		}
	}
	if _, g := r.object(); g != theirsGen || g == gen {
		t.Errorf("the object moved to %d, want it left at %d", g, theirsGen)
	}
	if r.file() != before {
		t.Errorf("a conflict wrote the working copy:\n%s", r.file())
	}
	res, err := r.publish(projectPublishOptions{Resolve: configmergeOurs()})
	if err != nil || !res.Written {
		t.Fatalf("--ours = %+v, %v, want the publish", res, err)
	}
	if got, _ := r.object(); docKeys(t, got)["max_parallel"] != 30 {
		t.Errorf("--ours published %s", got)
	}
}

func TestProjectConfigDeletionPublishes(t *testing.T) {
	r := newPubRig(t, projProjectKeys+projPersonalKeys)
	r.mustPublish()
	r.edit("scheduler_region: us-east5", `scheduler_region: ""`)
	if res := r.mustPublish(); !res.Written {
		t.Fatalf("a deletion and a cleared scalar published nothing: %+v", res)
	}
	got, _ := r.object()
	m := docKeys(t, got)
	// The file's bytes are published (D4483): a cleared scalar is published
	// cleared, not left at its old value.
	if v, ok := m["scheduler_region"]; ok && v != "" && v != nil {
		t.Errorf("the cleared key still holds a value:\n%s", got)
	}
}

func TestPersonalKeysNeverLeaveTheMachine(t *testing.T) {
	r := newPubRig(t, projProjectKeys+projPersonalKeys)
	r.mustPublish()
	got, _ := r.object()
	m := docKeys(t, got)
	for _, k := range []string{"user", "commit_name", "commit_email", "endpoints", "layer_generation", "policy_generation", "project_config_generation", "setup_pending"} {
		if _, ok := m[k]; ok {
			t.Errorf("personal key %s was published:\n%s", k, got)
		}
	}
	// What the bucket holds under a personal key does not reach the working copy.
	r.put(string(got) + "user: someone@else.example\ncommit_name: Other\n")
	r.edit("max_parallel: 20", "max_parallel: 25")
	r.mustPublish()
	f := r.file()
	for _, want := range []string{"user: me@example.com", "commit_name: Me", "no_auth: true", "policy_generation: \"7\""} {
		if !strings.Contains(f, want) {
			t.Errorf("the working copy lost %q:\n%s", want, f)
		}
	}
	if strings.Contains(f, "someone@else") {
		t.Errorf("a published personal key overwrote the working copy:\n%s", f)
	}
}

func legacyShared(t *testing.T, r *pubRig, extra func(*localcfg.Config)) {
	t.Helper()
	lc := r.lc()
	extra(lc)
	data, err := lc.Shared().Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := r.bucket().Put(context.Background(), infra.SharedConfigObject, data, "application/yaml"); err != nil {
		t.Fatal(err)
	}
}

func TestFirstPublishAdoptsWithTheUnionMerge(t *testing.T) {
	r := newPubRig(t, projProjectKeys+projPersonalKeys)
	legacyShared(t, r, func(c *localcfg.Config) { c.LogView = testLogView })
	res := r.mustPublish()
	if !res.Written {
		t.Fatalf("the first publish = %+v", res)
	}
	m := docKeys(t, mustObject(r))
	if m["log_view"] != testLogView {
		t.Errorf("the legacy copy's key is not in the document: %v", m)
	}
	if m["scheduler_region"] != "us-east5" {
		t.Errorf("a key both hold is %v, want this machine's", m["scheduler_region"])
	}
	if f := r.file(); !strings.Contains(f, "log_view:") || !strings.Contains(f, "project_config_generation:") {
		t.Errorf("the union is not written back, with its generation:\n%s", f)
	}
}

func mustObject(r *pubRig) []byte { d, _ := r.object(); return d }

func TestSecondPublishAfterAdoptionDeletesNothing(t *testing.T) {
	r := newPubRig(t, projProjectKeys+projPersonalKeys)
	legacyShared(t, r, func(c *localcfg.Config) { c.LogView = testLogView })
	r.mustPublish()
	// A teammate adds a key this machine's file has not seen, then this machine
	// publishes an edit of its own: the key it never held is not a deletion.
	r.put(string(mustObject(r)) + "followup:\n    allow_public: true\n")
	r.edit("scheduler_region: us-east5", "scheduler_region: europe-west1")
	r.mustPublish()
	m := docKeys(t, mustObject(r))
	if m["log_view"] != testLogView || m["followup"] == nil || m["scheduler_region"] != "europe-west1" {
		t.Errorf("the second publish left %v, want both machines' keys", m)
	}
}

func TestAdoptionRaceTheirsWinsAndKeepsABackup(t *testing.T) {
	r := newPubRig(t, projProjectKeys+projPersonalKeys)
	r.put(projProjectKeys + "followup:\n    allow_public: true\n")
	r.edit("scheduler_region: us-east5", "scheduler_region: asia-east1")
	var out strings.Builder
	if _, err := r.publish(projectPublishOptions{Out: &out}); err != nil {
		t.Fatal(err)
	}
	f := r.file()
	if !strings.Contains(f, "scheduler_region: us-east5") || !strings.Contains(f, "allow_public: true") {
		t.Errorf("the published document did not win:\n%s", f)
	}
	if !strings.Contains(out.String(), "kept the published scheduler_region") {
		t.Errorf("the differing key is not listed:\n%s", out.String())
	}
	baks, _ := filepath.Glob(r.path + ".bak-*")
	if len(baks) == 0 {
		t.Fatal("this machine's file is not kept as a backup")
	}
	if data, _ := os.ReadFile(baks[0]); !strings.Contains(string(data), "asia-east1") {
		t.Errorf("the backup is not the machine's own file:\n%s", data)
	}
}

func TestARefusedDocumentIsNeverReplaced(t *testing.T) {
	r := newPubRig(t, projProjectKeys+projPersonalKeys)
	bad := strings.Replace(projProjectKeys, "gcp_project: fugaro-belong", "gcp_project: fugaro-other", 1)
	r.put(bad)
	_, gen := r.object()
	for name, doc := range map[string]string{"a bad value": bad, "over the cap": projProjectKeys + "# " + strings.Repeat("x", projectConfigMaxBytes) + "\n"} {
		r.put(doc)
		_, gen = r.object()
		_, err := r.publish(projectPublishOptions{})
		if err == nil || !strings.Contains(err.Error(), "fugaro config rollback") {
			t.Errorf("%s: publish = %v, want a refusal naming fugaro config rollback", name, err)
		}
		if _, g := r.object(); g != gen {
			t.Errorf("%s: the refused document was replaced", name)
		}
	}
}

func TestLegacyCopyIsNeverMergeInput(t *testing.T) {
	r := newPubRig(t, projProjectKeys+projPersonalKeys)
	r.mustPublish()
	legacyShared(t, r, func(c *localcfg.Config) { c.MaxParallel = 99; c.SchedulerRegion = "asia-east1" })
	r.edit("max_parallel: 20", "max_parallel: 21")
	r.mustPublish()
	m := docKeys(t, mustObject(r))
	if m["max_parallel"] != 21 || m["scheduler_region"] != "us-east5" {
		t.Errorf("the legacy copy fed the merge: %v", m)
	}
}

func TestBatchOptInMergesAsAKey(t *testing.T) {
	r := newPubRig(t, projProjectKeys+projBatch+projPersonalKeys)
	r.mustPublish()
	// A teammate withdraws; this machine's file still says `in` and is
	// unchanged against the base, so the withdrawal stands.
	data := mustObject(r)
	r.put(strings.Replace(string(data), "opt_in: in", "opt_in: withdrawn", 1))
	r.edit("max_parallel: 20", "max_parallel: 21")
	r.mustPublish()
	if got := docKeys(t, mustObject(r))["batch"].(map[string]any)["opt_in"]; got != "withdrawn" {
		t.Errorf("batch.opt_in = %v, want the teammate's withdrawal carried", got)
	}
	if f := r.file(); !strings.Contains(f, "opt_in: withdrawn") {
		t.Errorf("the withdrawal is not written back:\n%s", f)
	}
}

func TestBatchOptInReachesTheDocument(t *testing.T) {
	r := newPubRig(t, projProjectKeys+projBatch+projPersonalKeys)
	r.mustPublish()
	r.edit("opt_in: in", "opt_in: withdrawn")
	if _, _, err := publishSharedOptIn(context.Background(), r.lc(), localcfg.BatchOptInWithdrawn, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if got := docKeys(t, mustObject(r))["batch"].(map[string]any)["opt_in"]; got != "withdrawn" {
		t.Errorf("batch.opt_in = %v, want the explicit writer's value", got)
	}
}

func TestTerraformBlockAndMembersRoundTrip(t *testing.T) {
	terraform := "terraform:\n    state_bucket: belong-state\n    operators: [\"user:a@example.com\"]\n    admins: [\"user:me@example.com\"]\n"
	r := newPubRig(t, projProjectKeys+terraform+projPersonalKeys)
	r.mustPublish()
	got := mustObject(r)
	if !strings.Contains(string(got), "state_bucket: belong-state") || !strings.Contains(string(got), "user:a@example.com") {
		t.Errorf("the terraform block is not published:\n%s", got)
	}
	// A teammate adds an operator; the pull-back carries the list whole.
	// The document is the file's bytes (R1), so the list keeps the fixture's flow style.
	r.put(strings.Replace(string(got), `["user:a@example.com"]`, `["user:a@example.com", "user:b@example.com"]`, 1))
	r.edit("max_parallel: 20", "max_parallel: 22")
	r.mustPublish()
	lc := r.lc()
	if !slices.Equal(lc.Terraform.Operators, []string{"user:a@example.com", "user:b@example.com"}) || lc.Terraform.StateBucket != "belong-state" {
		t.Errorf("the working copy holds terraform %+v after the round trip", lc.Terraform)
	}
}

func TestUnknownKeyIsCarriedThrough(t *testing.T) {
	r := newPubRig(t, projProjectKeys+projPersonalKeys)
	r.mustPublish()
	r.put(string(mustObject(r)) + "a_newer_key:\n    nested: [1, 2]\n")
	r.edit("max_parallel: 20", "max_parallel: 23")
	r.mustPublish()
	m := docKeys(t, mustObject(r))
	if m["a_newer_key"] == nil || m["max_parallel"] != 23 {
		t.Errorf("the document holds %v, want the newer key carried and this machine's edit", m)
	}
	// R1 and R16 of one-project-file: the file is the published document, so it holds the
	// newer key; the strict read must set it aside, not refuse the file.
	if !strings.Contains(r.file(), "a_newer_key") {
		t.Errorf("the working copy dropped a key this release does not know:\n%s", r.file())
	}
	r.lc()
}

func TestMergeEqualToTheirsWritesNothing(t *testing.T) {
	r := newPubRig(t, projProjectKeys+projPersonalKeys)
	r.mustPublish()
	_, gen := r.object()
	n := r.versions()
	res := r.mustPublish()
	if res.Written {
		t.Errorf("a publish with nothing changed wrote: %+v", res)
	}
	if _, g := r.object(); g != gen || r.versions() != n {
		t.Errorf("the object moved with nothing to publish")
	}
}

func TestProjectConfigPublishAtAGenerationLeavesAMovedBucket(t *testing.T) {
	r := newPubRig(t, projProjectKeys+projPersonalKeys)
	r.mustPublish()
	_, pinned := r.object()
	r.put(strings.Replace(string(mustObject(r)), "scheduler_region: us-east5", "scheduler_region: europe-west1", 1))
	r.edit("max_parallel: 20", "max_parallel: 24")
	res, err := r.publish(projectPublishOptions{AtGeneration: pinned})
	if err != nil || !res.Moved || res.Written {
		t.Fatalf("a publish pinned to a past generation = %+v, %v, want Moved and nothing written", res, err)
	}
	res, err = r.publish(projectPublishOptions{AtGeneration: pinned, DryRun: true})
	if err != nil || res.Written {
		t.Fatalf("a dry run wrote: %+v, %v", res, err)
	}
}

func TestCustomRunsBucketPublishesNoDocument(t *testing.T) {
	r := newPubRig(t, strings.Replace(projProjectKeys, "runs_bucket: fugaro-runs-fugaro-belong", "runs_bucket: my-own-bucket", 1)+projPersonalKeys)
	res := r.mustPublish()
	if !res.Skipped || r.hasObject() {
		t.Errorf("a custom runs bucket published a document: %+v", res)
	}
}

func TestProjectDocumentKeepsEveryAnchorCheck(t *testing.T) {
	good := validShared()
	if err := checkProjectDocument([]byte(good), sharedAnchor); err != nil {
		t.Fatalf("the valid fixture is refused: %v", err)
	}
	cases := []struct{ name, from, to string }{
		{"other name", "name: belong", "name: other"},
		{"other gcp project", "gcp_project: fugaro-belong", "gcp_project: fugaro-other"},
		{"other bucket", "runs_bucket: fugaro-runs-fugaro-belong", "runs_bucket: elsewhere"},
		{"registry in another region", "registry_host: us-east5-docker.pkg.dev/fugaro-belong", "registry_host: us-west1-docker.pkg.dev/fugaro-belong"},
		{"foreign base image", "us-east5-docker.pkg.dev/fugaro-belong/fugaro-base/fugaro-base:0.3.1", "evil.example/x:1"},
		{"foreign log view", "log_view: projects/fugaro-belong/", "log_view: projects/evil-proj/"},
		{"foreign batch image", "image: us-east5-docker.pkg.dev/fugaro-belong/fugaro/edgeweb:1", "image: us-east5-docker.pkg.dev/evil-proj/fugaro/edgeweb:1"},
		{"foreign boot image", "boot_image: projects/fugaro-belong/", "boot_image: projects/evil-proj/"},
		{"foreign network", "network: projects/fugaro-belong/", "network: projects/evil-proj/"},
		{"foreign service account", "fugaro-batch@fugaro-belong.", "fugaro-batch@evil-proj."},
		{"foreign secret", "GITHUB_TOKEN: projects/fugaro-belong/", "GITHUB_TOKEN: projects/evil-proj/"},
		{"foreign firebase project", "firebase_project: fugaro-belong", "firebase_project: evil-proj"},
	}
	for _, c := range cases {
		if !strings.Contains(good, c.from) {
			t.Fatalf("%s: the fixture lacks %q", c.name, c.from)
		}
		if err := checkProjectDocument([]byte(strings.Replace(good, c.from, c.to, 1)), sharedAnchor); err == nil {
			t.Errorf("%s: the project document is accepted", c.name)
		}
	}
	// What the shared file refuses and the document may carry (D4101), and what
	// a newer release wrote.
	for name, extra := range map[string]string{
		"terraform":      "terraform:\n    state_bucket: belong-state\n",
		"claude_account": "claude_accounts:\n    main:\n        allow_data_to: [belong/edgeweb]\n",
		"base_branch":    "base_branch: main\n",
		"unknown key":    "a_newer_key: 1\n",
	} {
		if err := checkProjectDocument([]byte(good+extra), sharedAnchor); err != nil {
			t.Errorf("%s: the project document is refused: %v", name, err)
		}
	}
	if err := checkProjectDocument([]byte(strings.Replace(good, "version: 1", "version: 99", 1)), sharedAnchor); err == nil || !strings.Contains(err.Error(), "brew upgrade") {
		t.Errorf("a newer version = %v, want a refusal naming brew upgrade", err)
	}
}

func TestProjectConfigNeverPublishedFromAnAgentSession(t *testing.T) {
	r := newPubRig(t, projProjectKeys+projBatch+projPersonalKeys)
	noTerminal(t)
	t.Setenv("CLAUDECODE", "1")
	res, err := r.publish(projectPublishOptions{})
	if err != nil || res.AgentMarker == "" || res.Written || r.hasObject() {
		t.Fatalf("publishProjectConfig in an agent session = %+v, %v", res, err)
	}
	var said []string
	warn := func(m string) { said = append(said, m) }
	for name, call := range map[string]func() (bool, error){
		"update --publish-config": func() (bool, error) {
			w, _, err := publishSharedWarn(context.Background(), r.lc(), warn)
			return w, err
		},
		"backends opt-out": func() (bool, error) {
			w, _, err := publishSharedOptIn(context.Background(), r.lc(), "withdrawn", warn)
			return w, err
		},
	} {
		said = nil
		if written, err := call(); written || err != nil {
			t.Errorf("%s published from an agent session: %v, %v", name, written, err)
		}
		if len(said) != 1 || !strings.Contains(said[0], "your own terminal") {
			t.Errorf("%s said %q, want one line naming the owner's terminal", name, said)
		}
	}
	if r.hasObject() {
		t.Error("an agent session wrote the project document")
	}
	if _, _, err := r.bucket().Read(context.Background(), infra.SharedConfigObject); err == nil {
		t.Error("an agent session wrote the legacy copy")
	}
	for _, m := range said {
		if len(strings.ReplaceAll(m, selfCommand(), "fugaro")) > 140 {
			t.Errorf("the line is %d characters: %s", len(m), m)
		}
	}
}

func TestOwnersIDETerminalIsNotAnAgent(t *testing.T) {
	r := newPubRig(t, projProjectKeys+projPersonalKeys)
	t.Setenv(agentenv.IDEMarker, "1")
	fakeTerminal(t)
	res, err := r.publish(projectPublishOptions{})
	if err != nil || res.AgentMarker != "" || !res.Written {
		t.Fatalf("the owner's IDE terminal = %+v, %v, want a publish", res, err)
	}
	noTerminal(t)
	if res, _ := r.publish(projectPublishOptions{}); res.AgentMarker == "" {
		t.Error("the IDE marker with no terminal is taken for a person's")
	}
}

func TestPolicyStepPublishesTheDocumentFirst(t *testing.T) {
	_, db := applyWorld(t)
	sharedRuns(t)
	db.Set(projectpolicy.PathShared(), rigDerived(currentPolicyNode()))
	owed(t, initflow.Policy, apply.Change{Kind: apply.Setting, Key: "image_catalog.entries.web.name"})
	out, errOut, err := executeStdin(t, "", "apply", "--json")
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, out+errOut)
	}
	// The rig's budget database is a fake http URL, which no teammate would
	// accept (R13), so the document is set aside with its reason, and the node
	// is still published after it.
	if !strings.Contains(out+errOut, "not publishing the project config") {
		t.Errorf("the policy step did not reach the project document:\n%s", out+errOut)
	}
	if nodeVersionOn(t, db) == 0 {
		t.Error("the node was not published")
	}
}

func TestProjectConfigPublishRefusesOursQuietly(t *testing.T) {
	r := newPubRig(t, projProjectKeys+strings.Replace(projBatch, "fugaro-belong/fugaro/edgeweb", "evil-proj/fugaro/edgeweb", 1)+projPersonalKeys)
	var said []string
	res, err := r.publish(projectPublishOptions{Warn: func(m string) { said = append(said, m) }})
	if err != nil || !res.Skipped || r.hasObject() || len(said) != 1 {
		t.Errorf("a document teammates would refuse = %+v, %v, %q", res, err, said)
	}
}

func configmergeOurs() configmerge.Resolution {
	return configmerge.Resolution{All: configmerge.SideOurs}
}

func TestProjectConfigConflictNeverEchoesAnInvalidDocument(t *testing.T) {
	r := newPubRig(t, projProjectKeys+projPersonalKeys)
	r.mustPublish()
	_, gen1 := r.object()
	good := string(mustObject(r))

	// A published document that is invalid is refused without its values.
	r.put(strings.Replace(good, "scheduler_region: us-east5", "scheduler_region: LEAKEDVALUE", 1))
	r.edit("max_parallel: 20", "max_parallel: 30")
	_, err := r.publish(projectPublishOptions{})
	if err == nil || strings.Contains(err.Error(), "LEAKEDVALUE") || !strings.Contains(err.Error(), "fugaro config rollback") {
		t.Fatalf("an invalid published document = %v, want a refusal that hides its values", err)
	}

	// A base that is invalid has its values hidden in the conflict listing, and
	// the other two stay.
	_, badGen := r.object()
	r.edit("project_config_generation: "+genStr(gen1), "project_config_generation: "+genStr(badGen))
	r.put(strings.Replace(good, "max_parallel: 20", "max_parallel: 40", 1))
	var out strings.Builder
	_, err = r.publish(projectPublishOptions{Out: &out})
	if err == nil {
		t.Fatalf("a conflict was published")
	}
	if !strings.Contains(out.String(), "(hidden: the published document is invalid)") || strings.Contains(out.String(), "LEAKEDVALUE") {
		t.Errorf("the invalid base is not hidden:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "yours 30") || !strings.Contains(out.String(), "published 40") {
		t.Errorf("the valid sides are not shown:\n%s", out.String())
	}
}

func genStr(n int64) string { return strconv.FormatInt(n, 10) }

func TestProjectConfigConflictLinesFitTheBound(t *testing.T) {
	url := func(c string) string { return "https://github.com/acme/" + strings.Repeat(c, 300) + ".git" }
	line := projectConflictLine(configmerge.Conflict{Path: []string{"clone_urls", "acme/app"}, Base: url("b"), Ours: url("o"), Theirs: url("t")}, false)
	if n := len([]rune(line)); n > 140 {
		t.Errorf("a conflict line is %d characters: %s", n, line)
	}
	line = projectConflictLine(configmerge.Conflict{Path: []string{"clone_urls", "acme/app"}, Base: url("b"), Ours: url("o"), Theirs: url("t")}, true)
	if n := len([]rune(line)); n > 140 || strings.Contains(line, "bbbb") {
		t.Errorf("a line with a hidden base is %d characters or shows it: %s", n, line)
	}
}

func TestProjectConfigMergedDocumentIsJudged(t *testing.T) {
	entries := func(prefix string) string {
		var b strings.Builder
		b.WriteString("clone_urls:\n")
		for i := 0; i < 3500; i++ {
			b.WriteString("    acme/" + prefix + strconv.Itoa(i) + ": https://github.com/acme/" + prefix + strconv.Itoa(i) + ".git\n")
		}
		return b.String()
	}
	r := newPubRig(t, projProjectKeys+projPersonalKeys)
	r.mustPublish()
	r.put(string(mustObject(r)) + entries("t"))
	r.edit("max_parallel: 20", "max_parallel: 20\n"+entries("o"))
	_, gen := r.object()
	_, err := r.publish(projectPublishOptions{})
	if err == nil || !strings.Contains(err.Error(), "over the") {
		t.Fatalf("two valid documents that merge past the cap = %v, want a refusal", err)
	}
	if _, g := r.object(); g != gen {
		t.Error("the oversized merge was written")
	}
}

// Each document is valid alone; only their union breaks a cross-key rule (a
// base image on a registry host the other side moved), so the merged
// document's own check is what refuses it.
func TestProjectConfigMergeOfTwoValidDocumentsIsRefusedWhenInvalid(t *testing.T) {
	r := newPubRig(t, projProjectKeys+projPersonalKeys)
	r.mustPublish()
	base, base0 := r.object()
	theirs := strings.NewReplacer(
		"region: us-east5", "region: us-west1",
		"registry_host: us-east5-docker", "registry_host: us-west1-docker",
		"scheduler_region: us-east5", "scheduler_region: us-west1").Replace(string(base))
	r.put(theirs)
	if err := checkProjectDocumentForTest(theirs); err != nil {
		t.Fatalf("their document must be valid alone: %v", err)
	}
	_, gen := r.object()
	r.edit("max_parallel: 20", "max_parallel: 20\nbase_images:\n    base: us-east5-docker.pkg.dev/fugaro-belong/"+infra.BaseRegistry+"/img:1\n")
	_, err := r.publish(projectPublishOptions{})
	if err == nil || !strings.Contains(err.Error(), "merged project config is invalid") {
		t.Fatalf("a merge of two valid documents that is invalid = %v, want the merged-document refusal", err)
	}
	if _, g := r.object(); g != gen {
		t.Error("the invalid merge was written")
	}
	if got := r.lc().ProjectConfigGeneration; got != genStr(base0) {
		t.Errorf("recorded generation = %q, want %q: an invalid merge records none", got, genStr(base0))
	}
}

func checkProjectDocumentForTest(doc string) error {
	return checkProjectDocument([]byte(doc), SharedAnchor{Name: "belong", GCPProject: "fugaro-belong", Bucket: "fugaro-runs-fugaro-belong"})
}

func TestProjectMessagesStayLaconic(t *testing.T) {
	for _, m := range agentenv.Markers {
		if l := strings.ReplaceAll(projectAgentLine(m), selfCommand(), "fugaro"); len(l) > 140 {
			t.Errorf("the agent line for %s is %d characters: %s", m, len(l), l)
		}
	}
	keys := []string{"a", "b", "c", "d", "e", "f", "g"}
	got := (&projectConflictError{keys: keys}).Error()
	if !strings.Contains(got, "a, b, c, d, e and 2 more") || strings.Contains(got, ", f") {
		t.Errorf("a long conflict list is capped: %s", got)
	}
}

const kimiPrices = `model_prices:
    moonshotai/kimi-k3:
        input_per_m: 4.5
        output_per_m: 22.5
        cache_write_5m_per_m: 5.625
        cache_read_per_m: 0.5
        image_tokens: 6000
`

func TestProjectPublishKeepsOneCacheSpellingPerDimension(t *testing.T) {
	// A second row the published node lacks.
	r := newPubRig(t, projProjectKeys+kimiPrices+`    other/model:
        input_per_m: 5
        output_per_m: 10
        cache_read_per_m: 1
`+projPersonalKeys)
	// The published node holds the row under the old names, as every earlier
	// release wrote it: the merge matches it to the file's spelling (R6).
	r.put(projProjectKeys + `model_prices:
    moonshotai/kimi-k3:
        input_per_m: 4.5
        output_per_m: 22.5
        cache_write_5m: 1.25
        cache_read: 0.1111111111111111
        image_tokens: 6000
`)
	r.mustPublish()
	got := string(mustObject(r))
	for _, bad := range []string{"cache_read: ", "cache_write_5m: ", "_mult"} {
		if strings.Contains(got, bad) {
			t.Errorf("the published document carries a second spelling %q:\n%s", bad, got)
		}
	}
	if !strings.Contains(got, "cache_read_per_m: 0.5") || !strings.Contains(got, "cache_write_5m_per_m: 5.625") || !strings.Contains(got, "cache_read_per_m: 1") {
		t.Errorf("the published document lost a price:\n%s", got)
	}
	if err := checkProjectDocumentForTest(got); err != nil {
		t.Errorf("the published document is invalid: %v", err)
	}
}

// 0.42.0 and 0.42.1 published the per-million spelling, and a node may mix
// spellings; a machine with no recorded generation merges against it with a
// base of nothing.
func TestProjectPublishConvergesFromAPerMillionNode(t *testing.T) {
	differs := strings.Replace(kimiPrices, "cache_read_per_m: 0.5", "cache_read_per_m: 0.9", 1)
	for name, c := range map[string]struct {
		ours string
		side configmerge.Side
		want string
	}{
		"same":            {kimiPrices, configmerge.SideOurs, "cache_read_per_m: 0.5"},
		"differs, theirs": {differs, configmerge.SideTheirs, "cache_read_per_m: 0.5"},
	} {
		ours := c.ours
		t.Run(name, func(t *testing.T) {
			r := newPubRig(t, projProjectKeys+ours+projPersonalKeys)
			r.put(projProjectKeys + strings.Replace(kimiPrices, "cache_write_5m_per_m: 5.625", "cache_write_5m_mult: 1.25", 1))
			if _, err := r.publish(projectPublishOptions{Resolve: configmerge.Resolution{All: c.side}}); err != nil {
				t.Fatal(err)
			}
			got := string(mustObject(r))
			if strings.Contains(got, "_mult") || !strings.Contains(got, "cache_write_5m_per_m: 5.625") {
				t.Errorf("a second spelling is left:\n%s", got)
			}
			if !strings.Contains(got, c.want) {
				t.Errorf("want %s:\n%s", c.want, got)
			}
			if err := checkProjectDocumentForTest(got); err != nil {
				t.Errorf("the published document is invalid: %v", err)
			}
		})
	}
}

// A recorded base the bucket lost is passed over only where this machine has
// nothing of its own to send (#7224).
func TestProjectPublishOverAGoneBase(t *testing.T) {
	for name, c := range map[string]struct {
		theirs  string
		refused bool
	}{
		"same settings": {projProjectKeys + kimiPrices, false},
		"another value": {projProjectKeys + strings.Replace(kimiPrices, "cache_read_per_m: 0.5", "cache_read_per_m: 0.9", 1), true},
	} {
		t.Run(name, func(t *testing.T) {
			r := bytesRig(t, projProjectKeys+kimiPrices)
			r.put(c.theirs)
			_, gen := r.object()
			r.setLocal("project_config_generation", "999999999")
			_, err := r.publish(projectPublishOptions{})
			if (err != nil) != c.refused {
				t.Fatalf("err = %v, refused %v", err, c.refused)
			}
			got, after := r.object()
			if after != gen || string(got) != c.theirs {
				t.Errorf("the published document changed (generation %d to %d):\n%s", gen, after, got)
			}
		})
	}
}

// The recorded generation, the merge's base, is a per-million document; a
// teammate then changes the row, in either spelling.
func TestProjectPublishMergesFromAPerMillionBase(t *testing.T) {
	for name, theirs := range map[string]string{
		"old names": projProjectKeys + strings.Replace(kimiPrices, "cache_write_5m_per_m: 5.625\n        cache_read_per_m: 0.5", "cache_write_5m: 1.25\n        cache_read: 0.2", 1),
		"per m":     projProjectKeys + strings.Replace(kimiPrices, "cache_read_per_m: 0.5", "cache_read_per_m: 0.9", 1),
	} {
		t.Run(name, func(t *testing.T) {
			r := bytesRig(t, projProjectKeys+kimiPrices)
			r.put(projProjectKeys + kimiPrices)
			_, gen := r.object()
			r.setLocal("project_config_generation", strconv.FormatInt(gen, 10))
			r.put(theirs)
			if _, err := r.publish(projectPublishOptions{}); err != nil {
				t.Fatal(err)
			}
			got := string(mustObject(r))
			// This file changed nothing, so the published bytes stand as the
			// teammate spelt them (R1); either way one spelling per price.
			perM := strings.Contains(got, "cache_read_per_m: 0.9") && !strings.Contains(got, "cache_read: ")
			old := strings.Contains(got, "cache_read: 0.2") && !strings.Contains(got, "cache_read_per_m")
			if !perM && !old {
				t.Errorf("the teammate's change is not kept in one spelling:\n%s", got)
			}
		})
	}
}

const wholePrices = `model_prices:
    some/model:
        input_per_m: 2
        output_per_m: 8
        cache_read_per_m: 1
        cache_write_5m_per_m: 4
`

// A price respelt onto the file's whole-number per-million spelling carries no
// tag, or the document is refused for an explicit one.
func TestProjectPublishFoldsWholeNumbersWithoutATag(t *testing.T) {
	oldNames := strings.NewReplacer("cache_read_per_m: 1", "cache_read: 0.5", "cache_write_5m_per_m: 4", "cache_write_5m: 2").Replace(wholePrices)
	for name, setup := range map[string]func(r *pubRig){
		"theirs": func(r *pubRig) { r.put(projProjectKeys + oldNames) },
		"base": func(r *pubRig) {
			r.put(projProjectKeys + oldNames)
			_, gen := r.object()
			r.setLocal("project_config_generation", strconv.FormatInt(gen, 10))
			r.put(projProjectKeys + strings.Replace(oldNames, "output_per_m: 8", "output_per_m: 9", 1))
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := bytesRig(t, projProjectKeys+wholePrices)
			setup(r)
			if _, err := r.publish(projectPublishOptions{}); err != nil {
				t.Fatal(err)
			}
			got := string(mustObject(r))
			perM := strings.Contains(got, "cache_read_per_m: 1\n") && !strings.Contains(got, "cache_read: ")
			old := strings.Contains(got, "cache_read: 0.5\n") && !strings.Contains(got, "cache_read_per_m")
			if strings.Contains(got, "!!") || !perM && !old {
				t.Errorf("want one spelling of each price and no tag:\n%s", got)
			}
			if err := checkProjectDocumentForTest(got); err != nil {
				t.Errorf("the published document is invalid: %v", err)
			}
		})
	}
}

// The bucket differs from this machine's file in spelling alone: that is no
// change (R6), so nothing is written and the file takes the published bytes.
func TestProjectPublishRewritesASpellingOnlyDifference(t *testing.T) {
	r := bytesRig(t, projProjectKeys+kimiPrices)
	r.mustPublish()
	respelt := strings.NewReplacer("cache_read_per_m: 0.5", "cache_read: 0.1111111111111111", "cache_write_5m_per_m: 5.625", "cache_write_5m: 1.25").Replace(string(mustObject(r)))
	r.put(respelt)
	_, before := r.object()
	res, err := r.publish(projectPublishOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, after := r.object(); res.Written || after != before {
		t.Errorf("a spelling-only difference was published again: %+v", res)
	}
	if got := string(r.projectBytes()); got != respelt {
		t.Errorf("the file did not take the published bytes:\n%s", got)
	}
}

// A teammate's row this machine lacks is carried as the teammate spelt it.
func TestProjectPublishKeepsATheirsOnlyMultRow(t *testing.T) {
	r := bytesRig(t, projProjectKeys)
	r.put(projProjectKeys + "model_prices:\n    their/model:\n        input_per_m: 2\n        output_per_m: 8\n        cache_read_mult: 0.25\n")
	if _, err := r.publish(projectPublishOptions{}); err != nil {
		t.Fatal(err)
	}
	got := string(mustObject(r))
	if !strings.Contains(got, "cache_read_mult: 0.25") {
		t.Errorf("the teammate's row is not carried:\n%s", got)
	}
	if err := checkProjectDocumentForTest(got); err != nil {
		t.Errorf("the published document is invalid: %v", err)
	}
}

// A per-million price with no positive input_per_m cannot fold: it is left and
// the document check refuses it.
func TestProjectPublishRefusesAPerMillionRowItCannotFold(t *testing.T) {
	for name, input := range map[string]string{"zero": "        input_per_m: 0\n", "missing": ""} {
		t.Run(name, func(t *testing.T) {
			r := newPubRig(t, projProjectKeys+projPersonalKeys)
			r.put(projProjectKeys + "model_prices:\n    their/model:\n" + input + "        output_per_m: 8\n        cache_read_per_m: 1\n")
			_, err := r.publish(projectPublishOptions{})
			if err == nil || !strings.Contains(err.Error(), "published project config is invalid") || r.versions() != 1 {
				t.Errorf("want a refusal and nothing written, got %v", err)
			}
		})
	}
}

// A bucket document 0.42.x wrote in the per-million spelling is the same
// price as this file's row: it is not an unpublished key.
func TestUnpublishedProjectKeysIgnoresTheSpelling(t *testing.T) {
	doc := []byte(projProjectKeys + kimiPrices)
	file, err := localcfg.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := localcfg.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	if keys := unpublishedProjectKeys(file, pub); len(keys) != 0 {
		t.Errorf("unpublished keys = %v, want none", keys)
	}
}

func TestPullKeptPublishedValueSaysReplaced(t *testing.T) {
	a, b := newCfgMachines(t)
	a.edit("max_parallel: 20", "max_parallel: 20\nsecret_rotation_days: 60")
	a.mustPublish()
	b.edit("max_parallel: 20", "max_parallel: 20\nsecret_rotation_days: 45")
	out, err := b.run("config", "pull")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "kept the published secret_rotation_days; this machine's 45 was replaced") {
		t.Errorf("out = %q", out)
	}
}
