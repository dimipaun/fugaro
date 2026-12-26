package cli

//fugaro:labels run

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/testreg"
)

// fakeActions is GitHub Actions with one red CI run of acme/app whose report
// fails TestA, behind the token the mint stand-in hands out.
func fakeActions(t *testing.T, token string) {
	t.Helper()
	var report bytes.Buffer
	zw := zip.NewWriter(&report)
	w, err := zw.Create("junit.xml")
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(w, `<testsuite name="p"><testcase classname="p" name="TestA"><failure/></testcase></testsuite>`)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/blob" {
			_, _ = w.Write(report.Bytes())
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/repos/acme/app/actions/workflows/ci/runs":
			if r.URL.Query().Get("event") != "push" {
				fmt.Fprint(w, `{"workflow_runs":[]}`)
				return
			}
			fmt.Fprint(w, `{"workflow_runs":[{"id":1,"head_sha":"abc1234","event":"push","status":"completed","conclusion":"failure","created_at":"2026-09-27T01:00:00Z","head_repository":{"full_name":"acme/app"}}]}`)
		case "/repos/acme/app/actions/runs/1/artifacts":
			fmt.Fprintf(w, `{"artifacts":[{"id":5,"name":"fugaro-junit","size_in_bytes":%d}]}`, report.Len())
		case "/repos/acme/app/actions/artifacts/5/zip":
			http.Redirect(w, r, "/blob", http.StatusFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	was := serviceReadGitHubAPIURL
	serviceReadGitHubAPIURL = srv.URL
	t.Cleanup(func() { serviceReadGitHubAPIURL = was })
}

func TestKnownFailuresEndToEnd(t *testing.T) {
	const id = "20260927-100000-abcd"
	f := newCloudFixture(t)
	projectJobCheckoutYAML(t, projectJobRepoYAML+"    known_failures: { workflow: ci, max: 2 }\n")
	mint := startReadMintStandInTLS(t)
	f.appendConfig(t, "credentials_service: { url: "+mint.url+" }\n")
	was := serviceReadIdentity
	serviceReadIdentity = func(context.Context, string, string) (personMint, error) {
		return personMint{Token: identityTokenFixture}, nil
	}
	t.Cleanup(func() { serviceReadIdentity = was })
	fakeActions(t, mint.token)

	if _, errOut, err := execute(t, "run", "--repo", "acme/app", "--ref", "main", "--run-id", id, "Add a feature"); err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	k := readSpec(t, f, id).KnownFailures
	if k == nil || k.Commit != "abc1234" || !slices.Equal(k.Tests, []string{"p.TestA"}) {
		t.Fatalf("known_failures = %+v", k)
	}
	if !slices.Contains(mint.paths, "/v1/github/person-actions-token") {
		t.Fatalf("minted at %v", mint.paths)
	}
}

// daemonKnownFailures is a profiles installation whose repository document, read
// at the ref, has known_failures at max 2.
func daemonKnownFailures(t *testing.T) *launcherProfilesFixture {
	t.Helper()
	f := newLauncherProfilesFixture(t)
	was := readRepoConfigAtRef
	readRepoConfigAtRef = func(context.Context, *cloudEnv, string, string) ([]byte, error) {
		return []byte(projectJobRepoYAML + "    known_failures: { workflow: ci, max: 2 }\n"), nil
	}
	t.Cleanup(func() { readRepoConfigAtRef = was })
	return f
}

// daemonCIRead swaps the reader for one answering the current *tests.
func daemonCIRead(t *testing.T, tests *[]string) {
	t.Helper()
	was := readKnownFailures
	readKnownFailures = func(context.Context, *cloudEnv, string, string, string) (testreg.Failures, error) {
		return testreg.Failures{Commit: "abc1234", RanAt: time.Unix(1, 0).UTC(), Tests: *tests}, nil
	}
	t.Cleanup(func() { readKnownFailures = was })
}

func TestKnownFailuresDaemonLaunch(t *testing.T) {
	f := daemonKnownFailures(t)
	tests := []string{"a", "b", "c"}
	daemonCIRead(t, &tests)
	ctx := context.Background()
	l := f.launcher(t)
	spec := orchestrator.Spec{ItemID: "wi-1", Title: "land it", Repo: "acme/app", Recipe: "standard", Brief: "Do it."}

	var held *orchestrator.LaunchHeld
	if err := l.CheckLaunch(ctx, spec); !errors.As(err, &held) || !held.CycleGoesOn || !strings.Contains(held.By, "3 failing CI tests") || len(err.Error()) > 140 {
		t.Fatalf("over the limit: %v", err)
	}
	l.newCycle()
	tests = []string{"a"}
	if err := l.CheckLaunch(ctx, spec); err != nil {
		t.Fatal(err)
	}
	const id = "20261109-101500-abcd"
	if _, err := l.Launch(ctx, spec, id); err != nil {
		t.Fatal(err)
	}
	ts, err := f.runStore(t, id).ReadTask(ctx)
	if err != nil || ts.KnownFailures == nil || !slices.Equal(ts.KnownFailures.Tests, []string{"a"}) {
		t.Fatalf("task %+v, %v", ts, err)
	}
}

// The daemon mints its CI read as the orchestrator, not as the person.
func TestKnownFailuresDaemonIdentity(t *testing.T) {
	mint := startReadMintStandIn(t)
	fakeActions(t, mint.token)
	f := daemonKnownFailures(t)
	l := f.launcher(t)
	l.env.lc.CredentialsService.URL = mint.url
	l.env.ciIdentity = func(context.Context, string) (string, error) { return identityTokenFixture, nil }
	got, err := readKnownFailures(context.Background(), l.env, "acme/app", "ci", "main")
	if err != nil || !slices.Equal(got.Tests, []string{"p.TestA"}) || !slices.Equal(mint.auth, []string{"Bearer " + identityTokenFixture}) {
		t.Fatalf("%+v, %v, auth %d", got, err, len(mint.auth))
	}
}

// An over-limit resume starts nothing and is tried again with a backoff.
func TestKnownFailuresDaemonResume(t *testing.T) {
	pf := daemonKnownFailures(t)
	tests := []string{}
	daemonCIRead(t, &tests)
	ctx := context.Background()
	f := &daemonFixture{launcherFixture: pf.launcherFixture, ctx: ctx, cancel: func() {}}
	d, _ := f.daemon(t, "")
	p := f.seedPausedRun(t, "20261109-101500-abcd", 9, time.Now().Add(-time.Hour))
	tick := f.tickFor(t, d)
	pauses := f.pauses(t, d, map[int]orchestrator.MergeState{9: orchestrator.MergeOpen})
	tests = []string{"a", "b", "c"}

	pass := func() orchestrator.ResumeOutcome {
		out, err := orchestrator.ResumePauses(ctx, pauses, tick.Resume, tick.Caps, false, time.Now())
		if err != nil || out.Resumed != 0 {
			t.Fatalf("resumed %d, %v", out.Resumed, err)
		}
		return out
	}
	if out := pass(); len(out.Refused) != 1 || !strings.Contains(out.Refused[0].Error(), "then resume") {
		t.Fatalf("refused %v", out.Refused)
	}
	if by := f.resumedRun(t, p.run); by != "" {
		t.Fatalf("a task was written for %s", by)
	}
	pass() // the first retry is the next tick's, and says nothing new
	if out := pass(); len(out.Refused) != 0 {
		t.Fatalf("no backoff: %v", out.Refused)
	}
}

// One cycle reads a repository's CI once, errors included, and its reads share
// one short budget; the next cycle reads again.
func TestKnownFailuresDaemonReadsOncePerCycle(t *testing.T) {
	f := daemonKnownFailures(t)
	var reads int
	var readErr error
	was := readKnownFailures
	readKnownFailures = func(ctx context.Context, _ *cloudEnv, _, _, _ string) (testreg.Failures, error) {
		reads++
		if d, ok := ctx.Deadline(); !ok || time.Until(d) > ciCycleBudget {
			t.Errorf("the read is not held to the cycle's budget: %v", time.Until(d))
		}
		return testreg.Failures{Tests: []string{"a", "b", "c"}}, readErr
	}
	t.Cleanup(func() { readKnownFailures = was })
	ctx := context.Background()
	l := f.launcher(t)

	check := func(item string) error {
		return l.CheckLaunch(ctx, orchestrator.Spec{ItemID: item, Title: "land it", Repo: "acme/app", Recipe: "standard", Brief: "Do it."})
	}
	l.newCycle()
	var held *orchestrator.LaunchHeld
	for _, item := range []string{"wi-1", "wi-2", "wi-3"} {
		if err := check(item); !errors.As(err, &held) {
			t.Fatalf("%s: %v", item, err)
		}
	}
	if reads != 1 {
		t.Fatalf("%d reads in one cycle, want 1", reads)
	}
	l.newCycle()
	readErr = errors.New("403 Forbidden")
	for _, item := range []string{"wi-1", "wi-2"} {
		if err := check(item); err != nil {
			t.Fatal(err)
		}
	}
	if reads != 2 {
		t.Fatalf("%d reads after a second cycle that fails, want 2", reads)
	}
}
