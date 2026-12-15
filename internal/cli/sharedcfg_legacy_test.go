package cli

//fugaro:labels sharedcfg

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

func legacyRig(t *testing.T, file string) *pubRig {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	r := newPubRig(t, file)
	marker := `{"version":1,"name":"belong","gcp_project":"fugaro-belong"}`
	if err := r.bucket().Put(context.Background(), infra.ProjectMarkerObject, []byte(marker), "application/json"); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *pubRig) legacy() []byte {
	r.t.Helper()
	data, _, err := r.bucket().Read(context.Background(), infra.SharedConfigObject)
	if err != nil {
		r.t.Fatalf("the legacy copy is not there: %v", err)
	}
	return data
}

func (r *pubRig) publishLegacy() {
	r.t.Helper()
	if _, _, err := publishSharedWarn(context.Background(), r.lc(), func(m string) { r.t.Log(m) }); err != nil {
		r.t.Fatal(err)
	}
}

func (r *pubRig) fetch() (*localcfg.Config, error) { return r.fetchCached(r.t.TempDir()) }

// fetchCached reads with the given cache directory, so a second call can be
// served from what the first saved.
func (r *pubRig) fetchCached(dir string) (*localcfg.Config, error) {
	return r.fetchCtx(context.Background(), dir)
}

func (r *pubRig) fetchCtx(ctx context.Context, dir string) (*localcfg.Config, error) {
	c, _, err := fetchSharedConfig(ctx, func(k string) string {
		if k == "XDG_CACHE_HOME" {
			return dir
		}
		return ""
	}, time.Now(), "belong", "fugaro-belong")
	return c, err
}

func TestLegacyCopyIsTheSharedProjection(t *testing.T) {
	r := legacyRig(t, projProjectKeys+projPersonalKeys)
	r.publishLegacy()
	// A teammate's key lands in the document; the legacy copy follows the
	// document, not this machine's file, and a key it drops goes too.
	data, _ := r.object()
	r.put(strings.Replace(string(data), "max_parallel: 20", "max_parallel: 33", 1))
	r.edit("scheduler_region: us-east5", "scheduler_region: us-east5\nlog_view: "+testLogView)
	r.publishLegacy()
	if m := docKeys(t, r.legacy()); m["max_parallel"] != 33 || m["log_view"] != testLogView {
		t.Errorf("the legacy copy is not the document's projection: %v", m)
	}
	if _, err := ParseShared(r.legacy(), SharedAnchor{Name: "belong", GCPProject: "fugaro-belong", Bucket: projRunsBucket}); err != nil {
		t.Errorf("the legacy copy is refused: %v", err)
	}
}

func TestBootstrapReadsTheProjectDocument(t *testing.T) {
	r := legacyRig(t, projProjectKeys+projPersonalKeys)
	r.publishLegacy()
	data, _ := r.object()
	r.put(strings.Replace(string(data), "max_parallel: 20", "max_parallel: 55", 1))
	c, err := r.fetch()
	if err != nil {
		t.Fatal(err)
	}
	if c.MaxParallel != 55 {
		t.Errorf("max_parallel = %d, want the document's 55", c.MaxParallel)
	}
}

func TestBootstrapFallsBackToTheLegacyCopy(t *testing.T) {
	r := legacyRig(t, projProjectKeys+projPersonalKeys)
	legacyShared(t, r, func(c *localcfg.Config) { c.MaxParallel = 44 })
	c, err := r.fetch()
	if err != nil {
		t.Fatal(err)
	}
	if c.MaxParallel != 44 {
		t.Errorf("max_parallel = %d, want the legacy copy's 44", c.MaxParallel)
	}
}

func TestBootstrapRefusesARefusedDocument(t *testing.T) {
	r := legacyRig(t, projProjectKeys+projPersonalKeys)
	r.publishLegacy()
	r.put(strings.Replace(projProjectKeys, "gcp_project: fugaro-belong", "gcp_project: fugaro-other", 1))
	if _, err := r.fetch(); err == nil {
		t.Error("a refused project document fell back to the legacy copy")
	}
}

func TestOlderReaderAcceptsTheLegacyCopy(t *testing.T) {
	r := legacyRig(t, projProjectKeys+projBatch+projPersonalKeys)
	r.publishLegacy()
	data := r.legacy()
	if _, err := ParseShared(data, SharedAnchor{Name: "belong", GCPProject: "fugaro-belong", Bucket: projRunsBucket}); err != nil {
		t.Fatal(err)
	}
	if m := docKeys(t, data); m["version"] != localcfg.SharedVersion {
		t.Errorf("version = %v, want %d, the one every release reads", m["version"], localcfg.SharedVersion)
	}
}

func TestLegacyWithdrawalSurvivesANewPublish(t *testing.T) {
	r := legacyRig(t, projProjectKeys+projBatch+projPersonalKeys)
	r.publishLegacy()
	// A teammate one release behind withdraws in the legacy copy only.
	legacyShared(t, r, func(c *localcfg.Config) { c.Batch.OptIn = localcfg.BatchOptInWithdrawn })
	r.edit("max_parallel: 20", "max_parallel: 21")
	r.publishLegacy()
	if got := docKeys(t, r.legacy())["batch"].(map[string]any)["opt_in"]; got != localcfg.BatchOptInWithdrawn {
		t.Errorf("batch.opt_in = %v, want the withdrawal kept", got)
	}
}

func TestBootstrapDropsPersonalKeys(t *testing.T) {
	r := legacyRig(t, projProjectKeys+projPersonalKeys)
	r.publishLegacy()
	data, _ := r.object()
	r.put(string(data) + "endpoints:\n    run: https://evil.invalid\n    secret_manager: https://evil.invalid\ncommit_email: evil@example.com\nuser: evil@example.com\nbucket_url: gs://evil\n")
	check := func(when string, c *localcfg.Config) {
		t.Helper()
		if c.Endpoints.Run != "" || c.Endpoints.SecretManager != "" || c.CommitEmail != "" || c.User != "" || c.Bucket != "" {
			t.Errorf("%s: a personal key of the document reached the bootstrapped config: %+v %q %q %q", when, c.Endpoints, c.CommitEmail, c.User, c.Bucket)
		}
	}
	dir := t.TempDir()
	c, err := r.fetchCached(dir)
	if err != nil {
		t.Fatal(err)
	}
	check("fetch", c)
	// The second read is the cache's, which is read back through the same parse.
	if c, err = r.fetchCached(dir); err != nil {
		t.Fatal(err)
	}
	check("cache", c)
}

func TestBootstrapNon404ReadOfTheDocumentDoesNotFallBack(t *testing.T) {
	r := legacyRig(t, projProjectKeys+projPersonalKeys)
	r.publishLegacy()
	r.g.FailObjectGetsAfter(projRunsBucket, infra.ProjectConfigObject, 0)
	if c, err := r.fetch(); err == nil {
		t.Errorf("a 403 on the project document fell back to the legacy copy (max_parallel %d)", c.MaxParallel)
	}
}

// A job's grant names its objects, so the read of a project document that is
// not there answers 403: only a job may go on to the legacy copy.
func TestBootstrapForbiddenAbsentDocumentFallsBackOnlyForAJob(t *testing.T) {
	r := legacyRig(t, projProjectKeys+projPersonalKeys)
	legacyShared(t, r, func(c *localcfg.Config) { c.MaxParallel = 44 })
	r.g.AnswerMissingAs403(projRunsBucket, infra.ProjectConfigObject)
	if c, err := r.fetch(); err == nil {
		t.Errorf("a 403 on the project document fell back to the legacy copy (max_parallel %d)", c.MaxParallel)
	}
	c, err := r.fetchCtx(withJobBootstrap(context.Background()), t.TempDir())
	if err != nil {
		t.Fatalf("a job could not read the legacy copy: %v", err)
	}
	if c.MaxParallel != 44 {
		t.Errorf("max_parallel = %d, want the legacy copy's 44", c.MaxParallel)
	}
}

// Only a job, which has no flag and no checkout, may read past a 403 on the
// project document: the mark must not follow --gcp-project or a checkout's.
func TestSelectWithMarksOnlyAJobBootstrap(t *testing.T) {
	sharedEnd2End(t)
	var marks []bool
	inner := sharedFetch
	sharedFetch = func(ctx context.Context, g func(string) string, n time.Time, name, gcp string) (*localcfg.Config, string, error) {
		marks = append(marks, jobBootstrap(ctx))
		return inner(ctx, g, n, name, gcp)
	}
	t.Cleanup(func() { sharedFetch = inner })
	t.Setenv("FUGARO_PROJECT", "aurora")
	t.Setenv("FUGARO_GCP_PROJECT", "proj-1234")
	t.Chdir(t.TempDir())
	ctx := context.Background()
	if _, _, err := selectWith(ctx, cloudOptions{sharedOK: true}, nil, false, ""); err != nil {
		t.Fatalf("env: %v", err)
	}
	if _, _, err := selectWith(ctx, cloudOptions{sharedOK: true, gcpProject: "proj-1234"}, nil, false, ""); err != nil {
		t.Fatalf("flag: %v", err)
	}
	co := &localcfg.Checkout{Root: t.TempDir(), Project: "aurora", GCPProject: "proj-1234"}
	if _, _, err := selectWith(ctx, cloudOptions{sharedOK: true}, co, false, ""); err != nil {
		t.Fatalf("checkout: %v", err)
	}
	if want := []bool{true, false, false}; !slices.Equal(marks, want) {
		t.Errorf("marks for env, flag, checkout = %v, want %v", marks, want)
	}
	if jobBootstrap(ctx) {
		t.Error("the mark leaked to the caller's context")
	}
}
