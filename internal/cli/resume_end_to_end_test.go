package cli

//fugaro:labels resume

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/backend"
	batchpkg "github.com/dimipaun/fugaro/internal/backend/batch"
	"github.com/dimipaun/fugaro/internal/backend/docker"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// The resume of a run that reads another repository, end to end: the real
// daemon's launcher or `fugaro resume`, and the real grant, launch, ticket,
// registration, cancel and claim routes of the installation's service, over a
// socket. The platforms and Google's keys are the only fakes.

const (
	resumeContext = "acme/lib"
	resumePR      = 7
)

type resumeWorld struct {
	*joinWorld
	chain  string // the paused run
	warned bytes.Buffer
}

// newResumeWorld is the join world with its other calls sent to the same
// service: the grant, the ticket and the cancel.
func newResumeWorld(t *testing.T, f *cloudFixture, mutate ...func(*credsvc.Config)) *resumeWorld {
	t.Helper()
	f.iam.AddSigner("fugaro-signer@proj-1234.iam.gserviceaccount.com")
	prevSigner := credsvc.IdentitySignerFor
	credsvc.IdentitySignerFor = func(_ context.Context, email string) (token.Signer, error) {
		return token.NewIAMSigner(email, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "fixture"}), token.WithIAMEndpoint(f.iam.URL))
	}
	t.Cleanup(func() { credsvc.IdentitySignerFor = prevSigner })

	w := &resumeWorld{joinWorld: newJoinWorldOn(t, f, fileEnv, mutate...)}
	w.chain = w.now.UTC().Add(-2*time.Hour).Format("20060102-150405") + "-abcd"
	// A person may read the other repository and launch this one.
	lib, err := accesslib.ParseScope("github/" + resumeContext)
	if err != nil {
		t.Fatal(err)
	}
	grants, err := accesslib.Encode([]accesslib.Grant{
		joinGrant(t, "user:"+joinLauncher, accesslib.RoleOperator),
		{User: "user:" + joinLauncher, Role: accesslib.RoleViewer, Scope: lib},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.budget.DB.Set(accesslib.PathNode, json.RawMessage(grants))

	at := w.svc.address()
	person := func(context.Context, string) (personMint, error) {
		return personMint{Token: w.tokenFor(joinLauncher, at)}, nil
	}
	prevGrant, prevSlip, prevLaunch, prevTicket, prevCancel, prevWarn := slipGrant, slipIdentity, launchIdentity, launchAskTicket, cancelPauseDo, launchWarn
	t.Cleanup(func() {
		slipGrant, slipIdentity, launchIdentity, launchAskTicket, cancelPauseDo, launchWarn = prevGrant, prevSlip, prevLaunch, prevTicket, prevCancel, prevWarn
	})
	slipGrant = func(ctx context.Context, _ string, req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		return slipGrantOverService(ctx, at, req)
	}
	launchAskTicket = func(ctx context.Context, i *launchIssuer, req identitywire.TicketRequest) (identitywire.TicketResponse, error) {
		return i.askRetry(ctx, req)
	}
	slipIdentity, launchIdentity, launchWarn = person, person, &w.warned
	accessRunAs(t, "user:"+joinLauncher)
	// `fugaro cancel` mints through gcloud.
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")
	t.Setenv("CLOUDSDK_CONFIG", t.TempDir())
	(&personGcloudStub{configOut: personGcloudLoggedIn, tokenOut: w.tokenFor(joinLauncher, at)}).use(t)
	cancelPauseDo = func(ctx context.Context, _ string, req credsvc.PauseCancelRequest) error {
		return cancelPauseOver(ctx, at, req)
	}
	return w
}

// paused launches a run that reads the other repository, as the person, and
// leaves it suspended and due.
func (w *resumeWorld) paused(t *testing.T, mutate ...func(*task.Spec)) {
	t.Helper()
	spec := &task.Spec{Version: 1, RunID: w.chain, Repo: "acme/app", Ref: "main", Workflow: "web",
		Task: "do the thing", Title: "Do the thing", RequestedBy: joinLauncher, ContextRepos: []string{resumeContext}}
	for _, m := range mutate {
		m(spec)
	}
	if err := w.store(t, w.chain).CreateTask(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if _, err := w.launch(spec); err != nil {
		t.Fatalf("the first launch: %v\n%s", err, w.audit.buf.String())
	}
	if l, err := w.store(t, w.chain).ReadLaunch(context.Background()); err == nil && l.Execution != "" {
		w.f.run.SetState(l.Execution, backend.StateSucceeded)
	}
	rec := prRecord(w.chain, "", resumePR, 1)
	rec.Status, rec.Outcome = runstore.StatusPaused, runstore.OutcomeNone
	if err := w.store(t, w.chain).WriteRecord(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	node := runstore.PauseNode{Launcher: joinSub, ResumeAt: w.now.Add(-time.Hour).UnixMilli(), Chain: w.chain}
	raw, err := node.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	w.f.budget.DB.Set(runstore.PauseNodePath(appSlug, w.chain), json.RawMessage(raw))
	w.f.budget.DB.Set(creds.PathPause(appSlug, w.chain), creds.Pause{
		Launcher: routing.Principal{Kind: routing.PrincipalPerson, ID: joinSub}, ResumeAt: node.ResumeAt, Chain: w.chain})

	// A daemon has no checkout, so it names a slip's sources from the project's
	// table. It is set here because the first launch would need a pool under it.
	raw, err = os.ReadFile(os.Getenv("FUGARO_CONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "table.yaml")
	if err := os.WriteFile(path, append(raw, poolOnlyTable...), 0o600); err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	lc.CredentialsService.URL = w.svc.address()
	w.env.lc = lc
	// No config file can hold the harness's http address, so a launch reads none.
	w.env.ofLaunch = true
}

func (w *resumeWorld) store(t *testing.T, run string) *runstore.Store {
	t.Helper()
	return runstore.Open(w.env.bucket.Bucket, appSlug, run)
}

// daemon is one try of the resident orchestrator at the pause.
func (w *resumeWorld) daemon() (string, error) {
	l := &orchestratorPauseLauncher{env: w.env, warn: io.Discard, now: func() time.Time { return w.now },
		identity: func(_ context.Context, url string) (string, error) { return w.tokenFor(joinOrchestSA, url), nil }}
	return l.Resume(context.Background(), orchestrator.ResumeRequest{Slug: appSlug, Run: w.chain, Node: runstore.PauseNode{Launcher: joinSub}})
}

// resumer is the one run every try is of: the index names it and the service's
// record is granted to it.
func (w *resumeWorld) resumer(t *testing.T) string {
	t.Helper()
	e, err := runstore.ReadResumeIndex(context.Background(), w.env.bucket.Bucket, appSlug, w.chain)
	if err != nil || e == nil {
		t.Fatalf("the resume index: %+v, %v", e, err)
	}
	if held, err := pauseHolderOf(context.Background(), w.db, appSlug, w.chain); err != nil || held != e.Resumer {
		t.Fatalf("the pause is granted to %q (%v), want the run the index names, %s", held, err, e.Resumer)
	}
	return e.Resumer
}

// claim is the run's first call: its ticket for its identity. It answers the
// repositories the identity may read.
func (w *resumeWorld) claim(t *testing.T, bearer string, req identitywire.ClaimRequest) (int, []string) {
	t.Helper()
	req.Nonce = strings.Repeat("n", 43)
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	hreq, err := http.NewRequest(http.MethodPost, w.svc.address()+identitywire.ClaimPath, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := http.DefaultClient.Do(hreq)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Logf("the claim: %d %s", resp.StatusCode, body)
		return resp.StatusCode, nil
	}
	var ans identitywire.ClaimResponse
	if err := json.Unmarshal(body, &ans); err != nil {
		t.Fatal(err)
	}
	payload, err := tokenPayload(ans.Token)
	if err != nil {
		t.Fatal(err)
	}
	inner, _ := json.Marshal(payload["claims"])
	claims := map[string]json.RawMessage{}
	if err := json.Unmarshal(inner, &claims); err != nil {
		t.Fatal(err)
	}
	var reads []string
	if raw := claims[token.ClaimContextRepos]; len(raw) > 0 {
		if err := json.Unmarshal(raw, &reads); err != nil {
			t.Fatal(err)
		}
	}
	return resp.StatusCode, reads
}

func (w *resumeWorld) jobToken() string {
	return w.tokenFor(credsvc.ProfileJobAccount("proj-1234"), w.svc.address())
}

// continues holds the resumed run's stored task to the paused run's chain.
func (w *resumeWorld) continues(t *testing.T, run string) {
	t.Helper()
	ts, err := w.store(t, run).ReadTask(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ts.Resumes != w.chain || ts.Branch != "fugaro/"+w.chain || ts.PR != resumePR || !slices.Equal(ts.ContextRepos, []string{resumeContext}) {
		t.Errorf("the resumed run's task = %+v, want the paused run's branch, pull request and context repository", ts)
	}
}

func onlyContext(t *testing.T, code int, got []string) {
	t.Helper()
	if code != http.StatusOK || !slices.Equal(got, []string{resumeContext}) {
		t.Errorf("the resumed run's identity: %d, reads %v, want 200 and %s", code, got, resumeContext)
	}
}

// TestAContextRunResumesEndToEnd: the daemon's first start is refused by the
// platform, its next is of the same run, and that run claims an identity that
// reads what the paused one read.
func TestAContextRunResumesEndToEnd(t *testing.T) {
	w := newResumeWorld(t, newCloudFixture(t))
	w.paused(t)
	before := len(w.be.starts())

	w.be.failWith(errors.Join(backend.ErrRejected, errors.New("quota")))
	if _, err := w.daemon(); !errors.Is(err, backend.ErrRejected) && (err == nil || !strings.Contains(err.Error(), "nothing started")) {
		t.Fatalf("a start the platform refused: %v\n%s", err, w.audit.buf.String())
	}
	first := w.resumer(t)
	w.be.failWith(nil)
	run, err := w.daemon()
	if err != nil {
		t.Fatalf("the second try: %v\n%s", err, w.audit.buf.String())
	}
	if run != first || w.resumer(t) != first {
		t.Fatalf("the second try is of %s, want the first's %s", run, first)
	}
	w.continues(t, run)

	starts := w.be.starts()[before:]
	if len(starts) != 2 || starts[1].RunID != run {
		t.Fatalf("the platform saw %+v, want two starts of %s", starts, run)
	}
	env := joinEnvMap(starts[1].Env)
	if env[envSlip] == "" {
		t.Error("the resumed run has no slip")
	}
	code, reads := w.claim(t, w.jobToken(), identitywire.ClaimRequest{Ticket: env[identitywire.TicketEnv]})
	onlyContext(t, code, reads)
	if old := joinEnvMap(starts[0].Env)[identitywire.TicketEnv]; old != "" {
		if code, _ := w.claim(t, w.jobToken(), identitywire.ClaimRequest{Ticket: old}); code == http.StatusOK {
			t.Error("the ticket of the start that was refused is claimed too")
		}
	}
}

// TestAContextRunResumesWhereOnlyTheProjectLayerNamesTheModels: neither
// fugaro.yaml nor the local config names a model, and the daemon has no
// checkout. The layer's models resolve only over the file at the ref; without
// them the resume takes no grant, marks no pause and is refused at its launch.
func TestAContextRunResumesWhereOnlyTheProjectLayerNamesTheModels(t *testing.T) {
	w := newResumeWorld(t, newCloudFixture(t))
	layer := "version: 1\nproject: aurora\ngcp_project: proj-1234\ndefaults:\n  agent:\n    models:\n      coder: claude-sonnet-5-5\n"
	w.paused(t, func(s *task.Spec) {
		s.ProjectLayer = &task.ProjectLayer{SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(layer))), YAML: layer}
	})
	w.env.lc.Crafts = config.Crafts{}
	// A layer applies to a file that names its project and GCP project.
	read := readRepoConfigAtRef
	readRepoConfigAtRef = func(ctx context.Context, e *cloudEnv, repo, ref string) ([]byte, error) {
		data, err := read(ctx, e, repo, ref)
		return []byte(strings.Replace(string(data), "project: aurora\n", "project: aurora\ngcp_project: proj-1234\n", 1)), err
	}
	t.Cleanup(func() { readRepoConfigAtRef = read })
	run, err := w.daemon()
	if err != nil {
		t.Fatalf("the daemon's resume: %v\n%s\n%s", err, w.warned.String(), w.audit.buf.String())
	}
	w.continues(t, run)
	starts := w.be.starts()
	code, reads := w.claim(t, w.jobToken(), identitywire.ClaimRequest{Ticket: joinEnvMap(starts[len(starts)-1].Env)[identitywire.TicketEnv]})
	onlyContext(t, code, reads)
}

// TestAContextPauseA049DaemonDroppedResumesAfterTheUpdate: that daemon leaves the
// pause overdue with no holder, no index and no task. The update does not wait for
// it, and the new daemon's first tick starts it with its repositories.
func TestAContextPauseA049DaemonDroppedResumesAfterTheUpdate(t *testing.T) {
	w := newResumeWorld(t, newCloudFixture(t))
	w.paused(t)
	figures := func() pauseCounts {
		return pauseFigures(context.Background(), w.env.bucket, w.db, nil, w.now)
	}
	fig := figures()
	if err := errors.Join(fig.unread, fig.holderUnread); err != nil {
		t.Fatal(err)
	}
	if fig.paused != 1 {
		t.Fatalf("%d paused, want 1", fig.paused)
	}
	if want := "the updated orchestrator resumes it by itself"; !strings.Contains(pauseOverdueLine(fig.overdue), want) {
		t.Errorf("the update's line %q, want %q in it", pauseOverdueLine(fig.overdue), want)
	}

	before := len(w.be.starts())
	run, err := w.daemon()
	if err != nil {
		t.Fatalf("the tick after the update: %v\n%s", err, w.audit.buf.String())
	}
	w.continues(t, run)
	starts := w.be.starts()[before:]
	if len(starts) != 1 || starts[0].RunID != run {
		t.Fatalf("the platform saw %+v, want one start of %s", starts, run)
	}
	code, reads := w.claim(t, w.jobToken(), identitywire.ClaimRequest{Ticket: joinEnvMap(starts[0].Env)[identitywire.TicketEnv]})
	onlyContext(t, code, reads)
	if fig := figures(); fig.paused != 0 || len(fig.overdue) != 0 {
		t.Errorf("after the resume: %+v, want no pause", fig)
	}
}

// TestAStrandedPauseIsCancelledAndFollowedUp: a resume that never started is
// ended by `fugaro cancel`, its ticket claims nothing, and once its launch claim
// has aged out the pull request takes a follow-up.
func TestAStrandedPauseIsCancelledAndFollowedUp(t *testing.T) {
	w := newResumeWorld(t, newCloudFixture(t))
	w.paused(t)
	before := len(w.be.starts())
	// An outcome nobody knows: the claim stays, and so may the ticket.
	w.be.failWith(errors.New("the connection dropped"))
	if _, err := w.daemon(); err == nil || !strings.Contains(err.Error(), "is unknown") {
		t.Fatalf("a start nobody heard of: %v\n%s", err, w.audit.buf.String())
	}
	stranded := w.resumer(t)
	w.be.failWith(nil)
	ticket := joinEnvMap(w.be.starts()[before].Env)[identitywire.TicketEnv]

	if out, _, err := execute(t, "cancel", w.chain); err != nil {
		t.Fatalf("cancel: %v\n%s\n%s", err, out, w.audit.buf.String())
	}
	if code, _ := w.claim(t, w.jobToken(), identitywire.ClaimRequest{Ticket: ticket}); code == http.StatusOK {
		t.Error("the resumer of a cancelled pause claimed an identity")
	}

	followUp := func() error {
		_, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--title", "Finish the thing", "finish the thing")
		return err
	}
	if err := followUp(); err == nil || !strings.Contains(err.Error(), "still launching") {
		t.Errorf("a follow-up while the resume's launch may still be going: %v, want it refused", err)
	}
	raw, _ := json.Marshal(runstore.Claim{Holder: "dead/1/1", At: time.Now().Add(-2 * claimTTL)})
	if err := w.store(t, stranded).PutFile(context.Background(), "launching", raw, "application/json"); err != nil {
		t.Fatal(err)
	}
	starts := len(w.be.starts())
	if _, err := w.daemon(); err == nil || len(w.be.starts()) != starts {
		t.Errorf("the daemon's try at a cancelled pause: %v, %d new starts, want it refused", err, len(w.be.starts())-starts)
	}
	if err := followUp(); err != nil {
		t.Fatalf("the follow-up: %v\n%s", err, w.audit.buf.String())
	}
	if got := w.be.starts()[starts:]; len(got) != 1 || got[0].RunID == stranded || got[0].RunID == w.chain {
		t.Errorf("the follow-up started %+v, want one new run", got)
	}
}

// TestAPersonCannotTakeOverTheOrchestratorsAttempt: the refusal says what may be
// wrong and names the cancel, and that cancel works.
func TestAPersonCannotTakeOverTheOrchestratorsAttempt(t *testing.T) {
	w := newResumeWorld(t, newCloudFixture(t))
	w.paused(t)
	w.be.failWith(errors.Join(backend.ErrRejected, errors.New("quota")))
	if _, err := w.daemon(); err == nil {
		t.Fatal("a start the platform refused is reported as resumed")
	}
	w.be.failWith(nil)
	starts := len(w.be.starts())
	w.env.identity = nil
	var out bytes.Buffer
	err := resumeRun(context.Background(), w.env, &resumeOptions{}, w.chain, &out, &out, nil)
	if err == nil || !strings.Contains(err.Error(), "another caller began it") || !strings.Contains(err.Error(), "`fugaro cancel "+w.chain+"`") {
		t.Fatalf("the person's resume: %v\n%s", err, w.audit.buf.String())
	}
	wantShortLine(t, err)
	if len(w.be.starts()) != starts {
		t.Error("the refused resume started a job")
	}
	if out, _, err := execute(t, "cancel", w.chain); err != nil {
		t.Errorf("the cancel it names: %v\n%s", err, out)
	}
}

// TestAContextRunResumesOnBatchAndLocally: the daemon's resume on Cloud Batch goes
// through the launch route and is claimed by the run's own VM alone; the person's
// own machine takes the ticket route, where the grant comes before the ticket.
func TestAContextRunResumesOnBatchAndLocally(t *testing.T) {
	ctx := context.Background()
	t.Run("the daemon on Batch", func(t *testing.T) {
		bf := gcpfake.NewBatch(t)
		bf.Project, bf.Region = "proj-1234", "us-east5"
		f := newCloudFixture(t, "batch: "+bf.URL+"/")
		f.appendConfig(t, batchBlockOptedIn)
		t.Setenv(envBatchEnabled, credsvc.BatchOnValue)
		cf := fakeVMLinkClients(t, bf)
		var link *credsvc.VMJobLink
		prevOpen := openBatchBackendFn
		t.Cleanup(func() { openBatchBackendFn = prevOpen })
		openBatchBackendFn = func(ctx context.Context, o batchpkg.Options) (*batchpkg.Backend, error) {
			o.Endpoints = batchpkg.Endpoints{Batch: bf.URL + "/", NoAuth: true}
			return batchpkg.New(ctx, o)
		}
		w := newResumeWorld(t, f, func(c *credsvc.Config) {
			link, _ = c.Identity.VMIdentity.(*credsvc.VMJobLink)
			// The service reads the deployed job off the real Cloud Run backend.
			c.Backend = c.Backend.(*joinBackend).Backend
		})
		if link == nil {
			t.Fatal("the service was built with no link from a VM to its Batch job")
		}
		link.Keys = w.google.jobs
		w.paused(t)

		openers := cloudOpeners(w.env.lc, gcp.Options{})
		be, err := backend.Open(ctx, backend.CloudBatch, openers)
		if err != nil {
			t.Fatal(err)
		}
		w.env.be = be
		f.run.SetJob(gcp.ProfileJobName("standard", joinEntry), nil, "us-east5-docker.pkg.dev/proj-1234/fugaro/base@sha256:abc")
		if err := w.env.bucket.WriteAll(ctx, "fugaro/project-config.yaml", []byte("name: aurora\n"+batchBlockOptedIn), nil); err != nil {
			t.Fatal(err)
		}
		run, err := w.daemon()
		if err != nil {
			t.Fatalf("the resume: %v\n%s", err, w.audit.buf.String())
		}
		if run != w.resumer(t) || len(bf.Creates()) != 1 {
			t.Fatalf("resumed as %s with %d jobs, want the index's run and one job", run, len(bf.Creates()))
		}
		w.continues(t, run)
		rec := w.record(t, &task.Spec{RunID: run})
		if l, err := w.store(t, run).ReadLaunch(ctx); err != nil || l.Execution != string(rec.Job) {
			t.Errorf("launch.json names %+v (%v), want the whole name of the run's Batch job, %s", l, err, rec.Job)
		}
		vmToken := w.tokenFor(identitywire.BatchJobAccount("proj-1234"), w.svc.address())
		const zone = "us-east5-b"
		cf.AddInstance(zone, "run-vm", map[string]string{"batch-job-uid": rec.JobID})
		cf.AddInstance(zone, "other-vm", map[string]string{"batch-job-uid": "another-job"})
		attest := func(vm string) identitywire.Attestation {
			return identitywire.Attestation(w.google.jobs.sign(t, map[string]any{
				"iss": "https://accounts.google.com", "iat": w.now.Unix(), "exp": w.now.Add(time.Hour).Unix(),
				"google": map[string]any{"compute_engine": map[string]any{"instance_id": cf.InstanceID(zone, vm), "instance_name": vm,
					"project_id": "proj-1234", "zone": "projects/1/zones/" + zone}},
			}))
		}
		vars, _ := at(bf.Creates()[0].Job, "taskGroups", 0, "taskSpec", "environment", "variables").(map[string]any)
		ticket, _ := vars[identitywire.TicketEnv].(string)
		if code, _ := w.claim(t, vmToken, identitywire.ClaimRequest{Ticket: ticket, Attestation: attest("other-vm")}); code != credsvc.StatusUnverified {
			t.Errorf("another job's VM claimed the run: %d, want %d", code, credsvc.StatusUnverified)
		}
		job := bf.Creates()[0].JobID
		bf.SetUID(job, "another-job")
		if code, _ := w.claim(t, vmToken, identitywire.ClaimRequest{Ticket: ticket, Attestation: attest("other-vm")}); code != credsvc.StatusUnverified {
			t.Errorf("a VM of a job created again under the run's name claimed it: %d, want %d", code, credsvc.StatusUnverified)
		}
		bf.SetUID(job, rec.JobID)
		code, reads := w.claim(t, vmToken, identitywire.ClaimRequest{Ticket: ticket, Attestation: attest("run-vm")})
		onlyContext(t, code, reads)
	})
	t.Run("the person on this machine", func(t *testing.T) {
		f := newCloudFixture(t)
		w := newResumeWorld(t, f)
		w.paused(t)
		d := w.runsLocally(t)
		var out bytes.Buffer
		if err := resumeRun(ctx, w.env, &resumeOptions{}, w.chain, &out, &out, nil); err != nil {
			t.Fatalf("the resume: %v\n%s\n%s", err, out.String(), w.audit.buf.String())
		}
		run := w.resumer(t)
		if len(d.env) != 1 {
			t.Fatalf("docker started %d containers, want one: %s%s", len(d.env), out.String(), w.warned.String())
		}
		w.continues(t, run)
		// A local run's calls reach the service as the person, through the relay.
		code, reads := w.claim(t, w.tokenFor(joinLauncher, w.svc.address()), identitywire.ClaimRequest{Ticket: joinEnvMap(d.env[0])[identitywire.TicketEnv]})
		onlyContext(t, code, reads)
	})
}

// runsLocally makes this machine take the person's next launch.
func (w *resumeWorld) runsLocally(t *testing.T) *localFakeDocker {
	t.Helper()
	projectJobCheckoutYAML(t, localYAML)
	w.env.lc.LocalRuns.MaxJobs = 1
	// The launch is the person's own, not a service's.
	w.env.identity = nil
	w.f.budget.DB.Set(projectpolicy.PathShared(), json.RawMessage(`{"version":16,"allow_repos":["*"],"local_runs":{"mode":"no-secrets"},"job_shapes":{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h"}}}`))
	digest := "sha256:" + strings.Repeat("a", 64)
	job := gcp.ProfileJobName("standard", joinEntry)
	w.f.run.SetJob(job, nil, "us-east5-docker.pkg.dev/proj-1234/"+gcp.SharedRegistryRepoID()+"/catalog-"+joinEntry+"@"+digest)
	w.f.run.SetJobTimeout(job, projectJobTimeout+backend.TaskTimeoutSlack)
	w.env.policy = policyReadOnce{}
	d := &localFakeDocker{}
	prevRun, prevRelay, prevArch, prevToken := localDocker, localRelayEnsure, localArch, localPullToken
	t.Cleanup(func() {
		localDocker, localRelayEnsure, localArch, localPullToken = prevRun, prevRelay, prevArch, prevToken
	})
	localDocker, localArch = docker.Runner(d.run), "amd64"
	localPullToken = func(context.Context) (string, error) { return "t", nil }
	localRelayEnsure = func(context.Context, *cloudEnv) (string, string, error) {
		return "127.0.0.1:4567", joinLauncher, nil
	}
	return d
}
