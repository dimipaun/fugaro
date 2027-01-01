package cli

//fugaro:labels orchestrator

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// The daemon reads a pull request for landing and for the next move through its
// own opener, with the token the service really gives it: a fake host knows the
// account Fugaro opens pull requests as, and hid that the daemon did not.
func TestLandFactsThroughTheDaemonsOwnOpener(t *testing.T) {
	const base = "3333333333333333333333333333333333333333"
	exportedGitKeys(t)
	withLabelIdentity(t)
	slug, state := `,"app_slug":"fugaro-aurora"`, `"state":"open"`
	pull := func() string {
		return fmt.Sprintf(`{"number":%d,%s,"user":{"id":42,"login":"fugaro-aurora[bot]"},"changed_files":1,"mergeable":true,
			"head":{"ref":"fugaro/%s--x","sha":%q,"repo":{"full_name":"acme/app"}},"base":{"ref":"main","sha":"stale"}}`, triagePRNumber, state, triageRunID, triageHeadSHA)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const api = "/api/repos/acme/app/"
		if strings.HasPrefix(r.URL.Path, "/api/") && r.Header.Get("Authorization") != "Bearer minted-read-token" {
			t.Errorf("%s was not read with the minted token", r.URL.Path)
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/github/read-token":
			fmt.Fprintf(w, `{"token":"minted-read-token","expires_at":%q,"repository":"acme/app"%s}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339), slug)
		case "GET /api/users/fugaro-aurora[bot]":
			io.WriteString(w, `{"id":42,"login":"fugaro-aurora[bot]","type":"Bot"}`)
		case fmt.Sprintf("GET %spulls/%d", api, triagePRNumber):
			io.WriteString(w, pull())
		case "GET " + api + "pulls":
			io.WriteString(w, "["+pull()+"]")
		case "GET " + api + "commits/heads/main":
			fmt.Fprintf(w, `{"sha":%q}`, base)
		case "GET " + api + "compare/" + base + "..." + triageHeadSHA:
			fmt.Fprintf(w, `{"base_commit":{"sha":%q},"total_commits":1,"commits":[{"parents":[{"sha":"1"}]}],"files":[{"filename":"a.go","status":"modified"}]}`, base)
		case "GET " + api + "commits/" + triageHeadSHA + "/check-runs":
			io.WriteString(w, `{"total_count":1,"check_runs":[{"status":"completed","conclusion":"success"}]}`)
		case "GET " + api + "commits/" + triageHeadSHA + "/status":
			io.WriteString(w, `{"statuses":[]}`)
		case "POST /api/graphql":
			fmt.Fprintf(w, `{"data":{"repository":{"pullRequest":{"headRefOid":%q,"reviewDecision":null},"object":{"history":{"nodes":[{"statusCheckRollup":null}]}}}}}`, triageHeadSHA)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	prev := serviceReadGitHubAPIURL
	serviceReadGitHubAPIURL = srv.URL + "/api"
	t.Cleanup(func() { serviceReadGitHubAPIURL = prev })

	ctx := context.Background()
	f := newLandFixture(t)
	repoConfig := readRepoConfigAtRef
	readRepoConfigAtRef = func(ctx context.Context, e *cloudEnv, repo, ref string) ([]byte, error) {
		if ref != base {
			t.Errorf("fugaro.yaml was read at %s", ref)
		}
		return repoConfig(ctx, e, repo, "base-tip")
	}
	f.d.lc.CredentialsService = &localcfg.CredentialsService{URL: srv.URL}
	holdOrchestratorWorkdir(t, f.d.lc.GCPProject, true)
	reopen := func() {
		f.triage.open = orchestratorTriageOpener(f.d)
		clear(f.triage.opened)
		clear(f.l.bots)
	}
	reopen()

	got, err := f.l.LandFacts(ctx, "acme/app", triageRunID)
	if err != nil || got.ReadErr != nil {
		t.Fatalf("%v, %v", err, got.ReadErr)
	}
	if !slices.Equal(got.Authors, []string{"42"}) || got.Read.PR.AuthorID != "42" || got.Read.Checks != gitprov.LandChecksPass || !got.Read.PathsComplete || !got.SecurityRead {
		t.Errorf("the facts are %+v", got)
	}
	f.db.Set(budget.PathProject, f.d.lc.Name)
	f.db.Set(budget.PathMode, budget.ModeObserve)
	stalled, err := orchestratorJudge{f.l}.StalledFacts(ctx, f.stalledAsk(t, triageRunID))
	if err != nil || stalled.PRUnknown != "" || stalled.Land.Read.PR.Number != triagePRNumber || !slices.Equal(stalled.Land.Authors, []string{"42"}) {
		t.Errorf("the next move's facts are %+v, %v", stalled, err)
	}
	state = `"state":"closed","merged":true,"merged_at":"2026-11-08T09:00:00Z"`
	if got, err = f.l.LandFacts(ctx, "acme/app", triageRunID); err != nil || got.Read.PR.State != gitprov.PRMerged || !slices.Equal(got.Authors, []string{"42"}) {
		t.Errorf("merged: %+v, %v", got, err)
	}

	// A service of the release behind names no App: the cause is said, and what was
	// read is still there. The next mint may name it.
	slug = ""
	reopen()
	got, err = f.l.LandFacts(ctx, "acme/app", triageRunID)
	if err == nil || !strings.Contains(err.Error(), "fugaro update") || got.Read.PR.Number != triagePRNumber {
		t.Errorf("an older service: %+v, %v", got.Read.PR, err)
	}
}
