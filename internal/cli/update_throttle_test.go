package cli

//fugaro:labels update

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/repofiles"
)

var throttleUntil = time.Date(2026, 12, 22, 14, 5, 0, 0, time.Local)

// limitedRepo answers Bitbucket's rate limit while limited.
type limitedRepo struct {
	*onceRepo
	limited bool
}

func (r limitedRepo) Repository(ctx context.Context) (gitprov.RepoInfo, error) {
	info, err := r.onceRepo.Repository(ctx)
	if r.limited {
		return info, repofiles.Throttled{Until: throttleUntil}
	}
	return info, err
}

// limitedEngine is onceEngine with the named repositories rate-limited.
func limitedEngine(t *testing.T, limited ...string) (*initEngine, map[string]*onceRepo, *bytes.Buffer) {
	t.Helper()
	e, repos := onceEngine(t)
	enrolledReadOpener = func(*cloudEnv) gitprov.Opener {
		return func(_ context.Context, _, repo string) (gitprov.Provider, []string, error) {
			return limitedRepo{repos[repo], strings.Contains(strings.Join(limited, " "), repo)}, nil, nil
		}
	}
	var out bytes.Buffer
	e.r.w = &out
	return e, repos, &out
}

const throttleLine = "Bitbucket rate limit reached for %s; retry after 14:05\n"

func TestThrottleStopsLiftWithOneLine(t *testing.T) {
	e, repos, out := limitedEngine(t, "acme/app")
	repos["acme/admitted"] = &onceRepo{}
	e.lc.Bucket = "file://" + t.TempDir()
	p := &liftPlan{}
	list, _, err := readLiftRepositories(context.Background(), e, e.lc, []string{"github/acme/admitted"})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range list {
		if r.Throttled != nil {
			p.throttled = append(p.throttled, *r.Throttled)
		}
	}
	p.nameUnlisted(nil, list)
	(&liftStage{e: e}).say(p)
	if repos["acme/web"].reads != 0 || repos["acme/admitted"].reads != 0 {
		t.Errorf("lift read on: web %d, admitted %d", repos["acme/web"].reads, repos["acme/admitted"].reads)
	}
	if want := strings.Replace(throttleLine, "%s", "3 repositories", 1); out.String() != want {
		t.Errorf("out = %q, want %q", out, want)
	}
}

func TestThrottledEnrolledReadsPrintOneLine(t *testing.T) {
	e, repos, out := limitedEngine(t, "acme/app", "acme/web")
	ctx := context.Background()
	views, _ := e.repos(ctx)
	e.serviceMoves()
	e.repos(ctx)
	if len(views) != 2 || views[0].Read() || views[1].Read() {
		t.Fatalf("views = %+v", views)
	}
	if repos["acme/web"].reads == 0 {
		t.Error("the enrolled read stopped at the first throttle")
	}
	// Lift, later in the same run, adds no line of its own.
	p := &liftPlan{throttled: []time.Time{throttleUntil}}
	(&liftStage{e: e}).say(p)
	if want := strings.Replace(throttleLine, "%s", "2 repositories", 1); out.String() != want {
		t.Errorf("out = %q, want %q", out, want)
	}
}

func TestThrottledRebuildNamesTheWait(t *testing.T) {
	h, _ := newGuardRig(t, guardCleanYAML, guardState())
	headBucket(t, "plain", "FROM example.invalid/base\nRUN old\n")
	ent := guarded(t, h)
	openCatalogProvider = func([]string, func(string)) (string, gitprov.Opener, error) {
		return "", func(context.Context, string, string) (gitprov.Provider, []string, error) {
			return nil, nil, repofiles.Throttled{Until: throttleUntil}
		}, nil
	}
	bitbucketReadsThrough(t, openCatalogProvider)
	prev := catalogRebuild
	catalogRebuild = func(_ *cobra.Command, _ string, o imageBuildOptions) error {
		return o.head(context.Background(), ent).err
	}
	t.Cleanup(func() { catalogRebuild = prev })
	st := &imagesStage{e: h.s.e}
	_, err := st.catalogOutcome(context.Background(), catalogStaleSet{entries: []catalogStaleEntry{{entry: ent, repo: infra.CatalogCheckRepoSpec{Repo: "acme/app", Slug: "acme-app"}}}}, initflow.Outcome{})
	const want = "plain: the Bitbucket token is rate-limited until 14:05; then "
	if err == nil || !strings.HasPrefix(err.Error(), want) || !strings.HasSuffix(err.Error(), " update") {
		t.Fatalf("err = %v, want %q...update", err, want)
	}
}

func TestThrottledRebuildSubmitsNoBuild(t *testing.T) {
	fb, gcs, _ := catalogBuildCheckout(t, bitbucketYAML, catalogBuildYAML)
	agentSession(t)
	was := checkEndpoints
	checkEndpoints = gcp.Endpoints{CloudBuild: fb.URL + "/", NoAuth: true}
	t.Cleanup(func() { checkEndpoints = was })
	putResubmitRecord(t, gcs, config.Entry{Name: "base"})
	cmd := gateCmd()
	cmd.SetContext(t.Context())
	err := runCatalogResubmit(cmd, "base", imageBuildOptions{lc: fixtureConfig(t), head: func(context.Context, config.Entry) catalogHead {
		return catalogHead{err: throttledRebuild(repofiles.Throttled{})}
	}})
	var throttled *catalogThrottledError
	if !errors.As(err, &throttled) {
		t.Fatalf("err = %v", err)
	}
	if n := buildPosts(fb); n != 0 {
		t.Errorf("%d builds submitted, want none", n)
	}
}
