package cli

//fugaro:labels orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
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
	task                  string
}

func newDaemonVerify(t *testing.T) *daemonVerify {
	t.Helper()
	f := &daemonVerify{cloudFixture: newCloudFixture(t), run: daemonReviewRun, slug: appSlug, pr: 7, head: strings.Repeat("a", 40), base: "main", task: task.Digest([]byte("the task the daemon wrote"))}
	svc := fixBriefVerifyStart()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != credsvc.VerifyPath || r.Header.Get("Authorization") != "Bearer "+labelIdentity {
			t.Errorf("%s was called without the daemon's own identity", r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		var req credsvc.VerifyRequest
		// The sign route signs under the default account, whatever the task names.
		if err := json.Unmarshal(body, &req); err != nil || req.Account != config.DefaultClaudeAccount {
			t.Errorf("the verify names account %q, want the default: %v", req.Account, err)
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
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
	f.sign(t, by, data)
}

// sign stores both signatures of data, made by run by of the intent's task.
func (f *daemonVerify) sign(t *testing.T, by string, data []byte) {
	t.Helper()
	putReviewSignature(t, f.cloudFixture, daemonReviewRun, appSlug, by, data)
	putBuildObject(t, f.cloudFixture, f.object(runner.ReviewTaskSignName), []byte(fixBriefSignTask(appSlug, by, data, f.task)+"\n"))
}

func (f *daemonVerify) verify(t *testing.T) (runner.ReviewArtifact, error) {
	t.Helper()
	b, err := blob.OpenBucket(context.Background(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	return verifyDaemonReview(context.Background(), &localcfg.Config{}, f.id, b, f.run, f.slug, f.pr, f.head, f.base, f.task)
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
	f.sign(t, daemonReviewRun, data)
	f.refuses(t, "no base")
	f.base = "main"
	f.refuses(t, "no base")
}

func TestArtifactCarriesTaskDigestTheDaemonWrote(t *testing.T) {
	f := newDaemonVerify(t)
	if _, err := f.verify(t); err != nil {
		t.Fatalf("the intent's own task: %v", err)
	}
	written := f.task
	for _, bad := range []string{"", strings.TrimPrefix(written, "sha256:")} {
		f.task = bad
		f.refuses(t, "no task digest")
	}
	f.task = task.Digest([]byte("a task somebody rewrote"))
	if err := f.refuses(t, "the task the daemon wrote"); errors.Is(err, runner.ErrReviewVerifyUnavailable) {
		t.Errorf("another task reads as an outage: %v", err)
	}

	// A run of the release behind states no task.
	f = newDaemonVerify(t)
	b, err := blob.OpenBucket(context.Background(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.Delete(context.Background(), f.object(runner.ReviewTaskSignName)); err != nil {
		t.Fatal(err)
	}
	if err := f.refuses(t, "which task"); errors.Is(err, runner.ErrReviewVerifyUnavailable) {
		t.Errorf("an unstated task reads as an outage: %v", err)
	} else if said := err.Error(); len(said) > 100 || !strings.Contains(said, "its job image is probably older") || !strings.Contains(said, "`fugaro update`") {
		// A person reads the first 100 characters (orchestrator.reviewEnded).
		t.Errorf("a review by an older image says %q", said)
	}
}

// Only a read that failed may pass on a later try: an object that is missing or
// not one a reader takes never will.
func TestDaemonTellsAnOutageFromARefusal(t *testing.T) {
	t.Run("storage", func(t *testing.T) {
		f := newDaemonVerify(t)
		b, err := blob.OpenBucket(context.Background(), f.bucket)
		if err != nil {
			t.Fatal(err)
		}
		_ = b.Close()
		_, err = verifyDaemonReview(context.Background(), &localcfg.Config{}, f.id, b, f.run, f.slug, f.pr, f.head, f.base, f.task)
		if !errors.Is(err, runner.ErrReviewVerifyUnavailable) {
			t.Errorf("a bucket that cannot be read: %v", err)
		}
	})
	t.Run("policy", func(t *testing.T) {
		f := newDaemonVerify(t)
		b, err := blob.OpenBucket(context.Background(), f.bucket)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		lc := &localcfg.Config{Budget: &localcfg.Budget{RTDBURL: "http://127.0.0.1:1"}, Endpoints: localcfg.Endpoints{NoAuth: true}}
		_, err = verifyDaemonReview(context.Background(), lc, f.id, b, f.run, f.slug, f.pr, f.head, f.base, f.task)
		if !errors.Is(err, runner.ErrReviewVerifyUnavailable) {
			t.Errorf("a policy that cannot be read: %v", err)
		}
	})
	t.Run("no access to the bucket", func(t *testing.T) {
		f := newDaemonVerify(t)
		g := gcpfake.NewGCS(t)
		g.AddBucket("runs", 1, nil)
		g.AnswerMissingAs403("runs", "runs/")
		_, err := verifyDaemonReview(context.Background(), &localcfg.Config{}, f.id, g.Bucket(t, "runs").Bucket, f.run, f.slug, f.pr, f.head, f.base, f.task)
		if err == nil || errors.Is(err, runner.ErrReviewVerifyUnavailable) {
			t.Errorf("a refusal for good reads as an outage: %v", err)
		}
	})
	t.Run("a service of the release behind", func(t *testing.T) {
		f := newDaemonVerify(t)
		now, err := url.Parse(f.id.url)
		if err != nil {
			t.Fatal(err)
		}
		proxy := httputil.NewSingleHostReverseProxy(now)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			if bytes.Contains(body, []byte("task_digest")) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":"request_refused"}`)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			proxy.ServeHTTP(w, r)
		}))
		t.Cleanup(srv.Close)
		f.id.url = srv.URL
		err = f.refuses(t, "the credentials service is older than Fugaro and cannot check its task, run `fugaro update`")
		if errors.Is(err, runner.ErrReviewVerifyUnavailable) {
			t.Errorf("a refusal for good reads as an outage: %v", err)
		}
	})
	t.Run("missing", func(t *testing.T) {
		f := newDaemonVerify(t)
		f.run = daemonOtherRun
		if err := f.refuses(t, "no review artifact"); errors.Is(err, runner.ErrReviewVerifyUnavailable) {
			t.Errorf("a missing review reads as an outage: %v", err)
		}
	})
}
