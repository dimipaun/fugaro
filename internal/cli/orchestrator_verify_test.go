package cli

//fugaro:labels orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
)

const (
	daemonReviewRun = "20261231-110000-aaaa"
	daemonOtherRun  = "20261231-120000-bbbb"
)

// daemonVerify is one signed review in the runs bucket, the service that checks
// it, and what the intent expects of it.
type daemonVerify struct {
	*cloudFixture
	id                    orchestratorIdentity
	run, slug, head, base string
	pr                    int
}

func newDaemonVerify(t *testing.T) *daemonVerify {
	t.Helper()
	f := &daemonVerify{cloudFixture: newCloudFixture(t), run: daemonReviewRun, slug: appSlug, pr: 7, head: strings.Repeat("a", 40), base: "main"}
	svc := fixBriefVerifyStart()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != credsvc.VerifyPath || r.Header.Get("Authorization") != "Bearer "+labelIdentity {
			t.Errorf("%s was called without the daemon's own identity", r.URL.Path)
		}
		svc.srv.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	withLabelIdentity(t)
	f.id = orchestratorIdentity{account: "orch@example.invalid", url: srv.URL}
	putReviewTask(t, f.cloudFixture, daemonReviewRun, "acme-personal")
	f.review(t, daemonReviewRun, daemonReviewRun)
	return f
}

// review stores, as the daemon's review run, the artifact that names run of,
// signed by run by.
func (f *daemonVerify) review(t *testing.T, of, by string) {
	t.Helper()
	art := fixFirstArtifact(of)
	art.Verdict, art.Issues = "ship", []runner.ReviewIssue{}
	data := putReviewObject(t, f.cloudFixture, daemonReviewRun, art)
	putReviewSignature(t, f.cloudFixture, daemonReviewRun, appSlug, by, data)
}

func (f *daemonVerify) verify(t *testing.T) (runner.ReviewArtifact, error) {
	t.Helper()
	b, err := blob.OpenBucket(context.Background(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	return verifyDaemonReview(context.Background(), &localcfg.Config{}, f.id, b, f.run, f.slug, f.pr, f.head, f.base)
}

func (f *daemonVerify) refuses(t *testing.T, why string) error {
	t.Helper()
	art, err := f.verify(t)
	if err == nil || art.Verdict != "" {
		t.Fatalf("verified %+v, %v; want a refusal and no verdict", art, err)
	}
	if !strings.Contains(err.Error(), why) {
		t.Errorf("the refusal is %q, want it to name %q", err, why)
	}
	return err
}

func (f *daemonVerify) object(name string) string {
	return "runs/" + appSlug + "/" + daemonReviewRun + "/" + runstore.ArtifactPrefix + name
}

func TestDaemonRefusesAnotherRunsReview(t *testing.T) {
	f := newDaemonVerify(t)
	art, err := f.verify(t)
	if err != nil || art.Verdict != "ship" || art.ReviewRun != daemonReviewRun {
		t.Fatalf("the intent's own review: %+v, %v", art, err)
	}

	// Another run's genuine review, copied with its signature.
	f.review(t, daemonOtherRun, daemonOtherRun)
	f.refuses(t, "signature")
	// The intent's run signed an artifact that names another.
	f.review(t, daemonOtherRun, daemonReviewRun)
	f.refuses(t, "review_run")
	f.review(t, daemonReviewRun, daemonReviewRun)
	f.run = daemonOtherRun
	f.refuses(t, "no review artifact")
}

func TestDaemonRefusesAnotherRunsReviewByField(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*daemonVerify)
		why    string
	}{
		"pull request": {func(f *daemonVerify) { f.pr = 8 }, "pr"},
		"head":         {func(f *daemonVerify) { f.head = strings.Repeat("b", 40) }, "head_sha"},
		"repository":   {func(f *daemonVerify) { f.slug = "another" }, "no review artifact"},
		"no run":       {func(f *daemonVerify) { f.run = "" }, "no run"},
		"no slug":      {func(f *daemonVerify) { f.slug = "" }, "no repository"},
		"no number":    {func(f *daemonVerify) { f.pr = 0 }, "no pull request"},
		"no head":      {func(f *daemonVerify) { f.head = "" }, "no head"},
		"no service":   {func(f *daemonVerify) { f.id.url = "" }, "identity"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDaemonVerify(t)
			tc.change(f)
			f.refuses(t, tc.why)
		})
	}
}

func TestDaemonRefusesAnotherRunsReviewUnreadable(t *testing.T) {
	t.Run("no signature", func(t *testing.T) {
		f := newDaemonVerify(t)
		putBuildObject(t, f.cloudFixture, f.object(runner.ReviewSignName), nil)
		f.refuses(t, "no signature")
	})
	t.Run("changed after it was signed", func(t *testing.T) {
		f := newDaemonVerify(t)
		art := fixFirstArtifact(daemonReviewRun)
		art.Overview = "rewritten"
		putReviewObject(t, f.cloudFixture, daemonReviewRun, art)
		if err := f.refuses(t, "signature"); errors.Is(err, runner.ErrReviewVerifyUnavailable) {
			t.Error("a rejected signature reads as an outage")
		}
	})
	t.Run("service down", func(t *testing.T) {
		f := newDaemonVerify(t)
		f.id.url = "http://127.0.0.1:1"
		if err := f.refuses(t, "could not be reached"); !errors.Is(err, runner.ErrReviewVerifyUnavailable) {
			t.Errorf("an outage reads as a rejection: %v", err)
		}
	})
}

func TestDaemonRefusesAnotherBase(t *testing.T) {
	f := newDaemonVerify(t)
	f.base = "release"
	f.refuses(t, "base")
	f.base = ""
	f.refuses(t, "no base")

	// An artifact that names no base must not pass for an intent that has none.
	art := fixFirstArtifact(daemonReviewRun)
	art.Base = ""
	data, err := json.Marshal(storedReviewArtifact(art))
	if err != nil {
		t.Fatal(err)
	}
	putBuildObject(t, f.cloudFixture, f.object(runner.ReviewArtifactName), data)
	putReviewSignature(t, f.cloudFixture, daemonReviewRun, appSlug, daemonReviewRun, data)
	f.refuses(t, "no base")
	f.base = "main"
	f.refuses(t, "no base")
}
