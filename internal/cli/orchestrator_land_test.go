package cli

//fugaro:labels orchestrator

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// landBot is the fake host, with the account Fugaro opens pull requests as.
type landBot struct{ *fake.Provider }

func (landBot) BotAccount(context.Context) (gitprov.BotAccount, error) {
	return gitprov.BotAccount{ID: "42"}, nil
}

type runReadFixture struct {
	*triageFixture
	item orchestrator.WorkItem
}

// newRunReadFixture is one failed item whose run opened pull request 7 and left
// it a draft. Nothing here writes a pull-request index.
func newRunReadFixture(t *testing.T) *runReadFixture {
	t.Helper()
	tf := newTriageFixture(t, nil)
	f := &runReadFixture{triageFixture: tf}
	f.item = orchestrator.WorkItem{ID: "wi-1", Repo: "acme/app", RunID: triageRunID}
	f.run(t, triageRunID, nil, func(r *runstore.Record) { r.Outcome = runstore.OutcomeDraft })
	return f
}

// run writes one run on the pull request.
func (f *runReadFixture) run(t *testing.T, id string, spec func(*task.Spec), rec func(*runstore.Record)) {
	t.Helper()
	s := &task.Spec{Version: 1, RunID: id, Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x", RequestedBy: "someone@example.com"}
	if spec != nil {
		spec(s)
	}
	r := &runstore.Record{
		Version: 1, RunID: id, Repo: "acme/app", Workflow: "web", Status: runstore.StatusSucceeded, Stage: "finalize",
		StartedAt: orchestratorTestNow.Add(-3 * time.Hour), CostUSD: 2,
		Rigor: &runstore.RigorRecord{Level: rigor.Pro},
		PR:    &runstore.PRRef{Number: triagePRNumber},
	}
	if rec != nil {
		rec(r)
	}
	store := runstore.Open(f.d.env.bucket.Bucket, appSlug, id)
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.PutFile(context.Background(), "task.json", raw, "application/json"); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteRecord(context.Background(), r); err != nil {
		t.Fatal(err)
	}
}

type landFixture struct {
	*runReadFixture
	l *orchestratorLand
	// file is fugaro.yaml at the base's tip, and fileErr the read's own failure.
	file    string
	fileErr error
}

func newLandFixture(t *testing.T) *landFixture {
	t.Helper()
	rf := newRunReadFixture(t)
	isolateCache(t)
	publishedLayer(t, rf.cloudFixture, "")
	f := &landFixture{runReadFixture: rf, fileErr: github.ErrFileNotFound}
	prev := readRepoConfigAtRef
	readRepoConfigAtRef = func(_ context.Context, _ *cloudEnv, repo, ref string) ([]byte, error) {
		if repo != "acme/app" || ref != "base-tip" {
			t.Errorf("read fugaro.yaml of %s at %s", repo, ref)
		}
		return []byte(f.file), f.fileErr
	}
	t.Cleanup(func() { readRepoConfigAtRef = prev })
	rf.triage.open = gitprov.Static(landBot{rf.prov})
	f.l = &orchestratorLand{orchestratorTriage: rf.triage, lc: rf.d.lc, slugOf: rf.d.repoSlug, bots: map[string]string{}}
	f.prov.State.LandReads = map[string]gitprov.LandRead{triageHeadSHA: {BaseSHA: "base-tip", Checks: gitprov.LandChecksPass}}
	f.policy(t, "in-job", "")
	f.run(t, triageRunID, nil, func(r *runstore.Record) {
		at := orchestratorTestNow.Add(-time.Hour)
		r.Outcome, r.PushedHead, r.FinishedAt = runstore.OutcomeReady, triageHeadSHA, &at
	})
	return f
}

func (f *landFixture) policy(t *testing.T, landing, more string) {
	t.Helper()
	publishPolicy(t, f.launchBudgetFixture, fmt.Sprintf(`{"version":%d,"landing_policy":%q%s}`, projectpolicy.Version, landing, more))
}

func TestLandFactsAreReadFromTheRunAndTheHost(t *testing.T) {
	ctx := context.Background()
	f := newLandFixture(t)
	got, err := f.l.LandFacts(ctx, "acme/app", triageRunID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Outcome != runstore.OutcomeReady || got.PushedHead != triageHeadSHA || !got.PushedAt.Equal(orchestratorTestNow.Add(-time.Hour)) || got.TestsPassed {
		t.Errorf("the record's part is %+v", got)
	}
	if got.ReadErr != nil || got.Read.PR.Number != triagePRNumber || got.Read.BaseSHA != "base-tip" || !slices.Equal(got.Authors, []string{"42"}) {
		t.Errorf("the host's part is %+v", got)
	}
	if !got.SecurityRead || got.RepoSecurity != nil {
		t.Errorf("a repository with no fugaro.yaml at the base: read %v, %+v", got.SecurityRead, got.RepoSecurity)
	}

	f.fileErr = errors.New("no answer")
	if _, err := f.l.LandFacts(ctx, "acme/app", triageRunID); err == nil {
		t.Error("an unread fugaro.yaml is a fact")
	}
	f.fileErr, f.file = nil, "version: ["
	if got, err := f.l.LandFacts(ctx, "acme/app", triageRunID); err == nil && got.SecurityRead {
		t.Error("a fugaro.yaml nobody can read counts as read")
	}

	f.fileErr = github.ErrFileNotFound
	f.prov.State.LandReads = nil
	if got, err := f.l.LandFacts(ctx, "acme/app", triageRunID); err != nil || got.ReadErr == nil {
		t.Errorf("a read in part hides what failed: %v, %v", got.ReadErr, err)
	}

	// A merged one still says where its head is, and nothing more is asked.
	f.prov.State.PRs[0].State = gitprov.PRMerged
	if got, err := f.l.LandFacts(ctx, "acme/app", triageRunID); err != nil || got.Read.PR.State != gitprov.PRMerged || got.Read.PR.HeadSHA != triageHeadSHA {
		t.Errorf("a merged pull request reads %+v, %v", got.Read.PR, err)
	}
	if got, err := f.l.LandFacts(ctx, "acme/app", "20261108-090000-ffff"); err != nil || got.Outcome != "" || got.Read.PR.Number != 0 {
		t.Errorf("a run with no record reads %+v, %v", got, err)
	}
}

// The rigor is the base branch's and the project's word for the files that
// changed. The run's own record may only raise it.
func TestLandFactsReadTheRigor(t *testing.T) {
	const file = minimalAnchored
	area := "  rigor:\n    areas:\n      - name: money\n        match: 'pay/**'\n        level: critical\n"
	for name, tc := range map[string]struct {
		file, defaults string
		fileErr        error
		record, task   rigor.Rigor
		pin            orchestrator.Digest
		path           string
		want           rigor.Rigor
	}{
		"nothing says":                                         {file: file, want: rigor.Pro},
		"the project":                                          {file: file, defaults: "  rigor:\n    default: critical\n", want: rigor.Critical},
		"the project, and no file":                             {fileErr: github.ErrFileNotFound, defaults: "  rigor:\n    default: critical\n", want: rigor.Critical},
		"the project, for the repository":                      {file: file, defaults: "  rigor:\n    repos:\n      acme/app: critical\n", want: rigor.Critical},
		"an area that it touches":                              {file: file, defaults: area, path: "pay/a.go", want: rigor.Critical},
		"an area that it does not":                             {file: file, defaults: area, path: "src/a.go", want: rigor.Pro},
		"a critical area, and a lower level of the repository": {file: file, defaults: "  rigor:\n    repos:\n      acme/app: pro\n" + strings.TrimPrefix(area, "  rigor:\n"), path: "pay/a.go", want: rigor.Critical},
		"no file on Bitbucket":                                 {fileErr: bitbucket.ErrFileNotFound, want: rigor.Pro},
		"the task alone":                                       {file: file, task: rigor.Critical, want: rigor.Critical},
		"a task that was changed":                              {file: file, pin: "sha256:0", want: ""},
		"the record alone":                                     {file: file, record: rigor.Critical, want: rigor.Critical},
		"a record that says less":                              {file: file, defaults: "  rigor:\n    default: critical\n", record: rigor.POC, want: rigor.Critical},
		"a file nobody can read":                               {file: "version: [", want: ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := newLandFixture(t)
			publishedLayer(t, f.cloudFixture, strings.Replace(testProjectLayer, "defaults:\n", "defaults:\n"+tc.defaults, 1))
			f.l.lc.RunsBucket = "fugaro-runs-proj-1234"
			f.file, f.fileErr = tc.file, tc.fileErr
			if tc.path == "" {
				tc.path = "src/a.go"
			}
			f.prov.State.LandReads = map[string]gitprov.LandRead{triageHeadSHA: {BaseSHA: "base-tip", Paths: []string{tc.path}, PathsComplete: true}}
			f.run(t, triageRunID, func(s *task.Spec) { s.Rigor = tc.task }, func(r *runstore.Record) {
				r.Outcome, r.PushedHead, r.Rigor = runstore.OutcomeReady, triageHeadSHA, nil
				if tc.record != "" {
					r.Rigor = &runstore.RigorRecord{Level: tc.record}
				}
			})
			_, digest, err := runstore.Open(f.d.env.bucket.Bucket, appSlug, triageRunID).ReadTaskDigest(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			// The second pin is the opener's.
			pins := []orchestrator.TaskPin{{RunID: triageRunID, Digest: orchestrator.Digest(digest)}, {RunID: triageRunID, Digest: cmp.Or(tc.pin, orchestrator.Digest(digest))}}
			if got, err := f.l.LandFacts(context.Background(), "acme/app", triageRunID, pins...); err != nil || got.Rigor != tc.want {
				t.Errorf("the rigor is %q, want %q: %v", got.Rigor, tc.want, err)
			}
		})
	}
}

func TestLandStandingStopsEveryLanding(t *testing.T) {
	ctx := context.Background()
	f := newLandFixture(t)
	standing := func() (projectpolicy.LandingPolicy, string) {
		t.Helper()
		p, stopped, err := f.l.LandStanding(ctx, "acme/app")
		if err != nil {
			t.Fatal(err)
		}
		return p, stopped
	}
	if p, stopped := standing(); p != projectpolicy.LandingInJob || stopped != "" {
		t.Errorf("standing %q, stopped by %q", p, stopped)
	}
	for path, node := range map[string]any{
		budget.PathKillGlobal:        map[string]any{"on": true},
		budget.PathKillRepo(appSlug): map[string]any{"on": true},
		budget.PathHoldGlobal:        budget.Hold{On: true, Reason: "a freeze"},
		budget.PathHoldRepo(appSlug): budget.Hold{On: true, Reason: "a freeze"},
	} {
		f.db.Set(path, node)
		if _, stopped := standing(); stopped == "" {
			t.Errorf("%s does not stop a landing", path)
		}
		f.db.Set(path, nil)
	}
	f.policy(t, "in-job", `,"orchestrator_enabled":false`)
	if _, stopped := standing(); stopped == "" {
		t.Error("a landing goes on with the orchestrator off")
	}
	f.db.DenyRead(budget.PathKillGlobal)
	if _, _, err := f.l.LandStanding(ctx, "acme/app"); err == nil {
		t.Error("an unread kill switch counts as off")
	}
}

func TestLandMergesThroughTheHostItIsOn(t *testing.T) {
	ctx := context.Background()
	m := orchestrator.LandMerge{Repo: "acme/app", Number: triagePRNumber, HeadSHA: triageHeadSHA, Base: "main", Branch: "fugaro/" + triageRunID}
	f := newLandFixture(t)
	if out, err := f.l.Merge(ctx, m); err != nil || out != gitprov.MergeDone || f.prov.State.PRs[0].State != gitprov.PRMerged {
		t.Errorf("GitHub: %q, %v", out, err)
	}

	status, body := http.StatusOK, `{"repository":"acme/app","number":7,"outcome":"already-merged"}`
	var sent creds.BitbucketMergeRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil || r.URL.Path != creds.BitbucketMergePath {
			t.Errorf("asked %s: %v", r.URL.Path, err)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	withLabelIdentity(t)
	f.l.identity = orchestratorIdentity{account: "orch@example.invalid", url: srv.URL}
	repo := f.d.env.lc.Repos["acme/app"]
	repo.Provider = gitprov.KindBitbucket
	f.d.env.lc.Repos["acme/app"] = repo
	if out, err := f.l.Merge(ctx, m); err != nil || out != gitprov.MergeAlready {
		t.Errorf("Bitbucket: %q, %v", out, err)
	}
	if want := (creds.BitbucketMergeRequest{Repository: m.Repo, Number: m.Number, HeadSHA: m.HeadSHA, Base: m.Base, Branch: m.Branch}); sent != want {
		t.Errorf("sent %+v, want %+v", sent, want)
	}
	for reason, refused := range map[string]bool{"host-refused": true, "not-permitted": true, "merge-queue": true, "other-author": true, "draft": true,
		"head-moved": false, "base-changed": false, "unread": false, "rate-limited": false, "a-new-word": false} {
		status, body = http.StatusBadRequest, `{"error":"request_refused","reason":"`+reason+`"}`
		if _, err := f.l.Merge(ctx, m); err == nil || errors.Is(err, gitprov.ErrMergeRefused) != refused {
			t.Errorf("%s: %v, want a lasting refusal %v", reason, err, refused)
		}
	}
}

// What a person reads of a refused GitHub merge names what to change.
func TestLandMergeRefusalNamesTheCause(t *testing.T) {
	for reason, want := range map[string]string{creds.MergeReasonNotGranted: "Administration", creds.MergeReasonMayBypass: "bypass",
		creds.MergeReasonBypassUnknown: "does not say", creds.MergeReasonRulesForbidden: "free plan", "no-app-key": "no GitHub App key", "bad-app-key": "GitHub App key"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprintf(w, `{"error":%q,"reason":%q}`, creds.MergeRefusedCode, reason)
		}))
		mint := &creds.ServiceMergeMint{URL: srv.URL, AppID: "12345", IDToken: func(context.Context) (string, error) { return "id", nil }}
		_, err := mint.MintMerge(t.Context(), "acme/app", 7, triageHeadSHA)
		srv.Close()
		// A setup that refuses is no outage, and must not hold the launches.
		if k := orchestrator.ErrKind(err).Kind; k != orchestrator.FailureWork {
			t.Errorf("%s counts as %s", reason, k)
		}
		got := landMergeError(err)
		if !errors.Is(got, gitprov.ErrMergeRefused) || !strings.Contains(got.Error(), want) {
			t.Errorf("%s: %v", reason, got)
		}
		if says := strings.TrimPrefix(got.Error(), gitprov.ErrMergeRefused.Error()+": "); len(says) > 90 { // what the question has room for
			t.Errorf("%s: %d characters", reason, len(says))
		}
	}
}

// The daemon takes the policy of the published node and of nothing else. Only a
// node that was read and lacks the key takes the default.
func TestLandPolicyIsTheCyclesOwn(t *testing.T) {
	f := newLandFixture(t)
	if f.d.tick.Land.Host == nil {
		t.Fatal("the daemon lands through nothing")
	}
	// What this machine's file says is not published.
	f.d.lc.LandingPolicy, f.l.lc.LandingPolicy = projectpolicy.LandingInJob, projectpolicy.LandingInJob
	wants := func(when string, want projectpolicy.LandingPolicy) {
		t.Helper()
		f.d.refreshCaps(context.Background())
		if got := f.d.tick.Land.Policy; got != want {
			t.Errorf("%s: the tick's policy is %q, want %q", when, got, want)
		}
		if got, _, err := f.l.LandStanding(context.Background(), "acme/app"); err != nil || got != want {
			t.Errorf("%s: it lands under %q, %v; want %q", when, got, err, want)
		}
	}
	f.policy(t, "signed-all", "")
	wants("a stored value", projectpolicy.LandingSignedAll)
	f.policy(t, "signed-by-two", "")
	wants("a newer release's value", projectpolicy.LandingManual)
	publishPolicy(t, f.launchBudgetFixture, fmt.Sprintf(`{"version":%d}`, projectpolicy.Version))
	wants("a node without the key", projectpolicy.LandingSignedSensitive)
	f.db.Set(projectpolicy.PathShared(), nil)
	wants("no node", projectpolicy.LandingManual)
	f.db.Set(projectpolicy.PathShared(), "not a policy")
	if got, _, err := f.l.LandStanding(context.Background(), "acme/app"); err == nil {
		t.Errorf("a node nobody can read lands under %q", got)
	}
}
