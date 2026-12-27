package cli

//fugaro:labels image

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/apply"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// This file is AP4's own claim about a management command that runs its
// chain: `fugaro image add` alone leaves the project's jobs running the image
// it built, and `--no-apply` is the one way to save the entry without it. The
// three arms of the agent refusal are the mutation check the plan asks for:
// delete imageAddAgentRefusal and they write the entry instead (nothing else
// in this world refuses an --inline entry to a coding agent — that is the
// point of D1573).

// entryDockerfile writes an entry's definition somewhere of the test's own, as
// the person `--inline` reads it: the fixture's own definition is a constant, so
// a test can tell this copy from any other.
func entryDockerfile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "entry.Dockerfile")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// configOnDisk is the project config as the command left it.
func configOnDisk(t *testing.T) string {
	t.Helper()
	return string(readJoined(t, os.Getenv("FUGARO_CONFIG")))
}

// imageAddChainWorld is the machine AP4's chain runs on: an applied
// installation of aurora (the repository root plans and applies, the policy
// stage publishes into the budget database the build's lease is priced from,
// update_switch_test.go's world), with what a catalog build needs beside it —
// the Cloud Build fake the entry is submitted to, the runs bucket it records
// into, and a checkout of the listed acme/sandbox, so the redeploy the chain
// owes has a repository to redeploy (D1574).
func imageAddChainWorld(t *testing.T) (*initRig, *gcpfake.Build) {
	t.Helper()
	// applyWorld is the installation every chain runs on: an applied
	// installation, the rules generation this binary deploys, and a policy
	// node this machine's config may publish over (a publish that loosens the
	// node is the owner's typed confirmation, which a chain has no terminal
	// for).
	r, db := applyWorld(t)
	r.budget = db
	// An applied installation whose repository plan has nothing to change:
	// update --repo of the listed acme/sandbox runs to its end (repoReady).
	r.repoReady(t)
	// The base image is a release that reads the policy's image_catalog key:
	// the entry this test adds is judged against it (imageCatalogSkew), and
	// repoReady's own pin is a release from before the key existed.
	cfg := strings.Replace(configOnDisk(t), "fugaro-base:0.4.0", "fugaro-base:0.20.0", 1)
	if err := os.WriteFile(r.cfg, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	// The lease a build takes before it is submitted (D1543) is priced against
	// this database's caps, and the price lookup is this package's own book.
	// The caps are written as the whole of config/limits, which is the node the
	// deployed rules' marker lives under (budget.PathLimits,
	// projectpolicy.PathRulesMarker), so the marker applyWorld set is written
	// again here: the policy stage refuses to publish under rules it cannot
	// read a marker for.
	buildBudgetCaps(db)
	stubBuildPricer(t)
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)

	fb := gcpfake.NewBuild(t)
	fb.AddRegistry(initProject, "us-east5", gcp.SharedRegistryRepoID())
	// The Cloud Build endpoint is one of the endpoints the rig's config already
	// names, so it goes into that block rather than beside it (a top-level
	// cloud_build is not a key this config has).
	data, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "no_auth: true }") {
		t.Fatalf("the rig's endpoints block has changed shape:\n%s", data)
	}
	cfg = strings.Replace(string(data), "no_auth: true }", "cloud_build: "+fb.URL+"/, no_auth: true }", 1)
	if err := os.WriteFile(r.cfg, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	// bucket_url names a bucket other than the runs bucket, and one on GCS:
	// that is what makes the record bucket (the runs bucket) a bucket this
	// machine reads through openRecordBucket rather than through the bucket
	// the config itself points at (recordReadURL, cloud.go).
	bucketURL := "gs://fugaro-layer-" + initProject
	r.appendConfig(t, "bucket_url: "+bucketURL+"\n")
	// And the installation's credentials service, which is where a catalog
	// entry's build reads the git credential it clones with (IS8, D3330): the
	// request names no secret of its own any more, so a submit on a machine
	// whose config records no address is refused rather than billed for a
	// build that would fail at its credential step.
	r.appendConfig(t, "credentials_service: { url: "+catalogBuildServiceURL+" }\n")
	// A gs:// bucket_url is opened by gocloud, which wants credentials it never
	// uses, and the project-name check is answered from its cache as a check
	// made a moment ago is (setBucketURL, image_test.go).
	adc := filepath.Join(t.TempDir(), "adc.json")
	if err := os.WriteFile(adc, []byte(`{"type":"authorized_user","client_id":"x","client_secret":"y","refresh_token":"z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", adc)
	if err := localcfg.SaveNameCheck(os.Getenv, initProjectName, localcfg.NameCheck{
		GCPProject: initProject, RunsBucket: bucketURL, CheckedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	// The runs bucket those records live in, served by a GCS fake: what a
	// submission pins is the copy's object generation, which a file:// bucket
	// has none of (catalogBuildCheckoutFor).
	gcs := gcpfake.NewGCS(t)
	prev := openRecordBucket
	openRecordBucket = func(_ context.Context, u string) (*blobx.Bucket, error) {
		if u != "gs://"+initRunsBucket {
			t.Errorf("the record bucket was opened as %s, want the runs bucket", u)
		}
		return gcs.Bucket(t, initRunsBucket), nil
	}
	t.Cleanup(func() { openRecordBucket = prev })

	t.Chdir(repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", checkoutYAML("bitbucket", "oauth", "aurora", "")))
	return r, fb
}

// repoFact is one key of the repository root's tfvars: the spec the next apply
// of that root deploys, which is where the image a job runs is fixed (F7).
func repoFact(t *testing.T, slug, key string) json.RawMessage {
	t.Helper()
	wd, err := infra.RepoWorkdir(os.Getenv, initProject, slug)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(wd, "gcp", "roots", "repo", infra.VarsFile))
	if err != nil {
		t.Fatalf("the repository root wrote no tfvars, so its redeploy did not run: %v", err)
	}
	var doc struct {
		Repo map[string]json.RawMessage `json:"repo"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	raw, ok := doc.Repo[key]
	if !ok {
		t.Fatalf("the repository root's spec has no repo.%s: %s", key, b)
	}
	return raw
}

// deployedImage is the image the repository root's own tfvars gives the
// workflow job: what the redeploy pinned, read where the plan reads it.
func deployedImage(t *testing.T, workflow string) string {
	t.Helper()
	var workflows map[string]struct {
		Image string `json:"image"`
	}
	if err := json.Unmarshal(repoFact(t, mustSlug("bitbucket", "acme/sandbox"), "workflows"), &workflows); err != nil {
		t.Fatal(err)
	}
	ws, ok := workflows[workflow]
	if !ok {
		t.Fatalf("the repository root's spec has no workflow %q, only %v", workflow, workflows)
	}
	return ws.Image
}

// deployedDigest is the digest the deployed job's own reference resolves to:
// a job's image is a tag and not a digest (D1152), so what says which build a
// job will run is what the tag it carries points at.
func deployedDigest(fb *gcpfake.Build, deployed string) string {
	i := strings.LastIndex(deployed, ":")
	if i < 0 {
		return ""
	}
	return fb.Tag(deployed[:i], deployed[i+1:])
}

// TestImageAddNoApplyLeavesPending: `--no-apply` saves the change and runs none
// of its steps (D1565). What is written is the entry alone; the record beside
// the project config holds the steps that make it live — the catalog build,
// the redeploy and the publication — and the answer says so in D1562's words
// and names the one command that finishes the job.
func TestImageAddNoApplyLeavesPending(t *testing.T) {
	catalogFixture(t)
	df := entryDockerfile(t, catalogBuildInline)

	out, errOut, err := executeStdin(t, "", "image", "add", "extra", "--inline", df, "--no-apply")
	if err != nil {
		t.Fatalf("image add --no-apply: %v\n%s", err, out+errOut)
	}
	if got := configOnDisk(t); !strings.Contains(got, "name: extra") {
		t.Errorf("the entry was not written:\n%s", got)
	}
	if strings.Contains(out, "now available to your jobs") {
		t.Errorf("a run that applied nothing says the entry is live:\n%s", out)
	}
	for _, want := range []string{"saved, not live yet", "fugaro apply"} {
		if !strings.Contains(out+errOut, want) {
			t.Errorf("the answer lacks %q:\n%s", want, out+errOut)
		}
	}
	steps, ok := apply.Steps(apply.Change{Kind: apply.Resource, Key: apply.ResourceImage})
	if !ok {
		t.Fatal("the table declares no steps for an image change")
	}
	got, want := record(t).Names(), slices.Clone(steps)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("the record owes %v, want the change's steps %v", got, want)
	}
}

// TestAgentMayEditImages is AG4b's image half (D3425): an entry's source decides
// where the project's jobs are built from, and a coding agent's session writes
// one like any other, so no flag draws the agent refusal.
func TestAgentMayEditImages(t *testing.T) {
	df := entryDockerfile(t, catalogBuildInline)
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"an inline definition", []string{"image", "add", "extra", "--inline", df}},
		{"the default entry", []string{"image", "add", "extra", "--default"}},
		{"a prebuilt image", []string{"image", "add", "extra", "--image", "docker.io/library/node:22"}},
		{"a Dockerfile read from a branch", []string{"image", "add", "extra", "--dockerfile", "acme/app:.fugaro/app.Dockerfile", "--branch", "release-1.0"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalogFixture(t)
			t.Setenv("CLAUDECODE", "1") // a coding agent's session

			out, errOut, err := execute(t, tc.args...)
			got := out + errOut + ErrorText(err)
			if strings.Contains(got, initflow.AgentRefusal("CLAUDECODE")) {
				t.Errorf("an agent's session was refused %s:\n%s", strings.Join(tc.args, " "), got)
			}
		})
	}
}

// TestImageAddPublishesBeforeTheBuild (#7098): the credentials service clones
// an entry's repository only for the published catalog, so the entry is
// published by the time the build's credential step runs. A build that fails
// leaves it published and every step owed, and `fugaro apply` finishes the job
// in the same order.
func TestImageAddPublishesBeforeTheBuild(t *testing.T) {
	r, fb := imageAddChainWorld(t)
	published := func() bool {
		return strings.Contains(fmt.Sprint(r.budget.Value(projectpolicy.PathShared())), "name:extra")
	}
	atCredential := []bool{}
	fb.SetStep("credential", func(string) error {
		atCredential = append(atCredential, published())
		return nil
	})
	fb.FailStep = "build"
	df := entryDockerfile(t, catalogBuildInline)

	out, errOut, err := executeStdin(t, "", "image", "add", "extra", "--inline", df)
	if err == nil {
		t.Fatalf("a build that failed exited 0:\n%s", out+errOut)
	}
	if !slices.Equal(atCredential, []bool{true}) {
		t.Fatalf("the entry was published at the credential step: %v, want one build and true\n%s", atCredential, out+errOut)
	}
	want := []string{initflow.Policy, apply.CatalogBuild, initflow.Repository}
	if got := record(t).Names(); !slices.Equal(got, want) {
		t.Errorf("after the failed build the record owes %v, want %v", got, want)
	}

	fb.FailStep = ""
	out, errOut, err = executeStdin(t, "", "apply", "--json")
	if err != nil {
		t.Fatalf("apply after the failed build: %v\n%s", err, out+errOut)
	}
	if doc := applyDocOf(t, out); !slices.Equal(doc.Applied, want) || len(doc.Pending) != 0 {
		t.Errorf("apply ran %v and left %v, want %v and nothing", doc.Applied, applySteps(doc.Pending), want)
	}
}

// TestImageAddBuildsNothingWhenThePublishFails: the build of an entry nobody
// published could only be refused, so it is not submitted and every step stays
// owed.
func TestImageAddBuildsNothingWhenThePublishFails(t *testing.T) {
	r, fb := imageAddChainWorld(t)
	r.budget.Deny(projectpolicy.PathShared())
	df := entryDockerfile(t, catalogBuildInline)

	out, errOut, err := executeStdin(t, "", "image", "add", "extra", "--inline", df)
	if err == nil {
		t.Fatalf("a publish that failed exited 0:\n%s", out+errOut)
	}
	if n := buildPosts(fb); n != 0 {
		t.Errorf("%d builds were submitted for an entry that is not published", n)
	}
	want := []string{initflow.Policy, apply.CatalogBuild, initflow.Repository}
	if got := record(t).Names(); !slices.Equal(got, want) {
		t.Errorf("the record owes %v, want %v", got, want)
	}
	if !strings.Contains(out, "policy, catalog-build still owed") {
		t.Errorf("the answer does not name the steps still owed:\n%s", out+errOut)
	}
}
