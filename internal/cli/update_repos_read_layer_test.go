package cli

//fugaro:labels update,doctor

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

const (
	templatedYAML  = "version: 1\nproject: aurora\ngcp_project: proj-1234\ngit: { provider: github, base_branch: main }\nworkflows:\n  web: { template: svc }\n"
	unanchoredYAML = "version: 1\nproject: aurora\ngit: { provider: github, base_branch: main }\nworkflows:\n  web: { commands: { build: sh b.sh, test: sh t.sh } }\n"
)

func stubLayerRead(t *testing.T, layer *config.ProjectRepos, err error) *int {
	t.Helper()
	old := enrolledLayerRead
	t.Cleanup(func() { enrolledLayerRead = old })
	calls := 0
	enrolledLayerRead = func(context.Context, *localcfg.Config) (*config.ProjectRepos, string, error) {
		calls++
		return layer, "", err
	}
	return &calls
}

func publishedTestLayer(t *testing.T) *config.ProjectRepos {
	t.Helper()
	l, ps := config.ParseProjectRepos([]byte(testProjectLayer), config.ReposAnchor{Project: "aurora", GCPProject: "proj-1234"})
	if len(ps) > 0 {
		t.Fatalf("layer: %v", ps)
	}
	return l
}

func layerRepos(t *testing.T) (*localcfg.Config, map[string]gitprov.Provider) {
	t.Helper()
	lc := enrolledLC(map[string]localcfg.Repo{
		"acme/app":  {Provider: gitprov.KindGitHub, BaseBranch: "main"},
		"acme/free": {Provider: gitprov.KindGitHub, BaseBranch: "main"},
	})
	return lc, map[string]gitprov.Provider{
		"github/acme/app":  held("acme/app", nil, templatedYAML),
		"github/acme/free": held("acme/free", nil, unanchoredYAML),
	}
}

func layerViewOf(views []repoView, repo string) repoView {
	for _, v := range views {
		if v.Repo == repo {
			return v
		}
	}
	return repoView{}
}

func TestEnrolledReadResolvesATemplateFromThePublishedLayer(t *testing.T) {
	lc, repos := layerRepos(t)
	stubEnrolledRead(t, nil, enrolledFakeOpener(repos))
	calls := stubLayerRead(t, publishedTestLayer(t), nil)

	views, _ := readEnrolledRepos(context.Background(), enrolledIn{LC: lc, PublishedLayer: true})
	if v := layerViewOf(views, "acme/app"); !v.Read() || v.Cfg == nil {
		t.Fatalf("acme/app = %+v, want it read over the published layer", v)
	}
	if *calls != 1 {
		t.Errorf("the layer was read %d times, want once per list read", *calls)
	}
}

func TestEnrolledReadKeepsAnUnanchoredFileWithoutTheLayer(t *testing.T) {
	lc, repos := layerRepos(t)
	stubEnrolledRead(t, nil, enrolledFakeOpener(repos))
	stubLayerRead(t, publishedTestLayer(t), nil)

	views, _ := readEnrolledRepos(context.Background(), enrolledIn{LC: lc, PublishedLayer: true})
	if v := layerViewOf(views, "acme/free"); !v.Read() {
		t.Fatalf("acme/free = %+v, want it read: no gcp_project takes no layer", v)
	}
}

func TestEnrolledReadNamesAFailedLayerRead(t *testing.T) {
	lc, repos := layerRepos(t)
	stubEnrolledRead(t, nil, enrolledFakeOpener(repos))
	stubLayerRead(t, nil, errors.New("bucket unreachable"))

	views, _ := readEnrolledRepos(context.Background(), enrolledIn{LC: lc, PublishedLayer: true})
	v := layerViewOf(views, "acme/app")
	if v.Read() || !strings.Contains(v.Unread, "project layer") || !strings.Contains(v.Unread, "bucket unreachable") || strings.Contains(v.Unread, "its fugaro.yaml is not valid") {
		t.Fatalf("acme/app unread = %q, want the failed layer read named, not the file", v.Unread)
	}
	if len(v.Unread) > 140 {
		t.Errorf("reason is %d characters", len(v.Unread))
	}
	if f := layerViewOf(views, "acme/free"); !f.Read() {
		t.Errorf("acme/free = %+v, want it read: it needs no layer", f)
	}
}

func TestDoctorReadsReposOverTheLayer(t *testing.T) {
	_, root := doctorCleanRig(t, nil)
	t.Chdir(root)
	var got []enrolledIn
	old := enrolledReposImpl
	enrolledReposImpl = func(_ context.Context, in enrolledIn) ([]repoView, []string) {
		got = append(got, in)
		return nil, nil
	}
	t.Cleanup(func() { enrolledReposImpl = old })

	repoNoticeDoctorChecks(t, root)
	if len(got) == 0 {
		t.Fatal("doctor read no enrolled list")
	}
	for _, in := range got {
		if !in.PublishedLayer {
			t.Errorf("doctor read the list with %+v, want PublishedLayer", in)
		}
	}
}

func TestUpdateCheckReadsNoLayerFromTheBucket(t *testing.T) {
	_, repos := layerRepos(t)
	stubEnrolledRead(t, nil, enrolledFakeOpener(repos))
	calls := stubLayerRead(t, publishedTestLayer(t), nil)
	var got enrolledIn
	stubEnrolledRepos(t, func(_ context.Context, in enrolledIn) ([]repoView, []string) {
		got = in
		return nil, nil
	})
	u := &stepCtx{w: &strings.Builder{}, check: &checkLocal{lc: checkFixtureConfig(), path: "/cfg/aurora.yaml"}}
	checkCloudStep(context.Background(), u)
	if got.PublishedLayer {
		t.Error("update --check asked for the published layer")
	}

	lc, _ := layerRepos(t)
	readEnrolledRepos(context.Background(), enrolledIn{LC: lc, ReposFile: "/does/not/exist"})
	if *calls != 0 {
		t.Errorf("a read without PublishedLayer made %d layer reads", *calls)
	}
}
