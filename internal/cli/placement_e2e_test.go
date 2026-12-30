package cli

//fugaro:labels local

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/docker"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// localFakeDocker is the docker CLI of a Desktop with 64 GiB and the runs it was
// asked to start.
type localFakeDocker struct {
	runs   []string // container names
	argv   [][]string
	env    [][]string
	labels []string
	verbs  []string
	mu     sync.Mutex
}

func (d *localFakeDocker) run(_ context.Context, env []string, stdout, _ io.Writer, args ...string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.verbs = append(d.verbs, args[0])
	switch args[0] {
	case "context":
		io.WriteString(stdout, "unix:///d.sock\n")
	case "info":
		if strings.Contains(args[len(args)-1], "OperatingSystem") {
			io.WriteString(stdout, "Docker Desktop\n")
		} else {
			io.WriteString(stdout, "68719476736\n")
		}
	case "ps":
		io.WriteString(stdout, strings.Join(d.runs, "\n"))
	case "inspect":
		var out []string
		for i, name := range d.runs {
			out = append(out, `{"Name":"/`+name+`","Config":{"Labels":{`+d.labels[i]+`}},"HostConfig":{"Memory":4294967296},"State":{"Status":"running"}}`)
		}
		io.WriteString(stdout, "["+strings.Join(out, ",")+"]")
	case "run":
		d.argv, d.env = append(d.argv, args), append(d.env, env)
		var labels []string
		for i, a := range args {
			switch a {
			case "--name":
				d.runs = append(d.runs, args[i+1])
			case "--label":
				k, v, _ := strings.Cut(args[i+1], "=")
				labels = append(labels, `"`+k+`":"`+v+`"`)
			}
		}
		d.labels = append(d.labels, strings.Join(labels, ","))
	}
	return nil
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

const localYAML = `version: 1
project: aurora
git:
  provider: github
  base_branch: main
agent:
  review_rounds: 2
workflows:
  web:
    checkout: clone
    commands:
      build: sh build.sh
      test: sh test.sh
    resources: { cpu: 2, memory: 4Gi }
    timeouts: { total: 5m, stage: 2m, verify: 1m, finalize_reserve: 30s }
`

// localWorld is an installation whose first launch runs on this machine.
type localWorld struct {
	f       *cloudFixture
	d       *localFakeDocker
	route   *routeFake
	job     string
	asked   []identitywire.TicketRequest
	granted []string // the account of every slip asked for
	warned  bytes.Buffer
}

func newLocalWorld(t *testing.T) *localWorld {
	t.Helper()
	f := newCloudFixture(t)
	writeBuildRecord(t, f, appSlug, "web", releaseIdentity)
	projectJobCheckoutYAML(t, localYAML)
	f.appendConfig(t, "local_runs:\n  max_jobs: 1\n")
	// The route serves the cloud launches; the local one asks its own ticket.
	w := &localWorld{f: f, d: &localFakeDocker{}, route: serveRoute(t, okStart), job: gcp.ProfileJobName("standard", projectJobMappedEntry)}
	launchAskTicket = func(_ context.Context, _ *launchIssuer, req identitywire.TicketRequest) (identitywire.TicketResponse, error) {
		w.asked = append(w.asked, req)
		return identitywire.TicketResponse{Ticket: strings.Repeat("t", 32), ExpiresAt: time.Now().Add(time.Hour)}, nil
	}
	prevRun, prevRelay, prevArch, prevToken := localDocker, localRelayEnsure, localArch, localPullToken
	localPullToken = func(context.Context) (string, error) { return "t", nil }
	prevSlip := slipGrant
	slipGrant = func(_ context.Context, _ string, req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		w.granted = append(w.granted, req.Account)
		return credsvc.SlipGrantResponse{}, errSlipRouteAbsent
	}
	t.Cleanup(func() { slipGrant = prevSlip })
	localDocker, localArch = docker.Runner(w.d.run), "amd64"
	localRelayEnsure = func(context.Context, *cloudEnv) (string, string, error) {
		return "127.0.0.1:4567", "someone@example.com", nil
	}
	t.Cleanup(func() {
		localDocker, localRelayEnsure, localArch, localPullToken = prevRun, prevRelay, prevArch, prevToken
	})
	f.budget.DB.Set(projectpolicy.PathShared(), json.RawMessage(withLaunchJob(`{"version":16,"allow_repos":["*"],"local_runs":{"mode":"no-secrets"}}`)))
	f.run.SetJob(w.job, nil, "us-east5-docker.pkg.dev/proj-1234/"+gcp.SharedRegistryRepoID()+"/catalog-"+projectJobMappedEntry+":latest")
	f.run.SetJobTimeout(w.job, projectJobTimeout+backend.TaskTimeoutSlack)
	key, err := gcp.CatalogRecordKey(projectJobMappedEntry)
	if err != nil {
		t.Fatal(err)
	}
	writeBucketFile(t, f, key, `{"imageDigest":"sha256:`+strings.Repeat("a", 64)+`","image_digest":"sha256:`+strings.Repeat("a", 64)+`"}`)

	prevWarn := launchWarn
	launchWarn = &w.warned
	t.Cleanup(func() { launchWarn = prevWarn })
	return w
}

func TestLocalPlacementEndToEnd(t *testing.T) {
	w := newLocalWorld(t)
	f, d, route, job := w.f, w.d, w.route, w.job
	launch := func(id string) string {
		t.Helper()
		_, errOut, err := execute(t, "run", "--repo", "acme/app", "--run-id", id, "do the thing")
		if err != nil {
			t.Fatalf("%v\n%s", err, errOut)
		}
		return errOut + w.warned.String()
	}
	const first, second = "20261222-100000-aaaa", "20261222-100001-bbbb"
	out := launch(first)
	if len(d.argv) != 1 || len(w.asked) != 1 || w.asked[0].Placement != identitywire.PlacementLocal || len(route.reqs) != 0 {
		t.Fatalf("the first launch is not local (docker %d, asks %+v, route %d, %s/%s):\n%s", len(d.argv), w.asked, len(route.reqs), runtime.GOOS, runtime.GOARCH, out)
	}
	if env := strings.Join(d.env[0], "\n"); !strings.Contains(env, "FUGARO_CREDENTIALS_SERVICE_URL=http://host.docker.internal:4567\n") {
		t.Errorf("the container is not pointed at the relay:\n%s", env)
	}
	if img := d.argv[0][len(d.argv[0])-1]; !strings.Contains(img, "@sha256:") {
		t.Errorf("image %q is not named by digest", img)
	}
	b, err := blob.OpenBucket(context.Background(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	l, err := runstore.Open(b, appSlug, first).ReadLaunch(context.Background())
	if err != nil || l.Backend != backend.DockerLocal {
		t.Fatalf("launch.json = %+v, %v", l, err)
	}
	if len(w.granted) != 1 || w.granted[0] != "someone@example.com" {
		t.Errorf("a local run's slip is granted to %q, not to the person", w.granted)
	}
	// Retrying the same run reads its local record back.
	launch(first)
	if len(d.argv) != 1 {
		t.Fatal("a repeated run ID started a second container")
	}

	out = launch(second)
	if len(d.argv) != 1 || len(route.reqs) == 0 || !strings.Contains(out, "max_jobs is 1") {
		t.Fatalf("the second launch did not go to the cloud:\n%s", out)
	}

	env := fileEnv(t, f)
	if _, err := env.checkExecution(t.Context(), nil, l.Execution, appSlug, first); err != nil {
		t.Fatalf("this machine's run is not followed: %v", err)
	}
	if _, errOut, err := execute(t, "logs", first); err != nil {
		t.Fatalf("logs: %v\n%s", err, errOut)
	}
	if !slices.Contains(d.verbs, "logs") {
		t.Errorf("logs did not read docker: %v", d.verbs)
	}

	// The container's own run label is what lets its output be read.
	labels := d.labels[0]
	d.labels[0] = strings.Replace(labels, appSlug+"/"+first, appSlug+"/another", 1)
	if _, _, err := execute(t, "logs", first); err == nil || !strings.Contains(err.Error(), "another run") {
		t.Errorf("logs read another run's container: %v", err)
	}
	d.labels[0] = labels

	// Once the container is gone the kept log is read, this run's only (#7176).
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	kept := filepath.Join(state, "fugaro", "local-logs")
	if err := os.MkdirAll(kept, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{first, second} {
		if err := os.WriteFile(filepath.Join(kept, "fugaro-"+id+".log"), []byte("2026-09-27T10:00:00Z line of "+id+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runs, runLabels := d.runs, d.labels
	d.runs, d.labels = nil, nil
	if out, errOut, err := execute(t, "logs", first); err != nil || !strings.Contains(out, "line of "+first) {
		t.Errorf("the kept log: %v\n%s%s", err, out, errOut)
	}
	forgedLaunch := *l
	forgedLaunch.Execution = strings.Replace(l.Execution, first, second, 1)
	launchKey := "runs/" + appSlug + "/" + first + "/launch.json"
	writeLaunch := func(l runstore.Launch) {
		data, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		writeBucketFile(t, f, launchKey, string(data))
	}
	writeLaunch(forgedLaunch)
	if out, _, err := execute(t, "logs", first); err == nil || strings.Contains(out, "line of "+second) {
		t.Errorf("a record naming another run's container read its log: %v\n%s", err, out)
	}
	writeLaunch(*l)
	d.runs, d.labels = runs, runLabels

	// A record naming any other execution never takes cancel off the container.
	for name, forged := range map[string]string{
		"another machine":   strings.Replace(l.Execution, "/machines/"+localMachineName()+"/", "/machines/other-mac/", 1),
		"a cloud execution": "projects/proj-1234/locations/us-east5/jobs/" + job + "/executions/" + job + "-zzzzz",
		"a container":       l.Execution + "x",
	} {
		if err := runstore.Open(b, appSlug, first).WriteRecord(context.Background(), &runstore.Record{Version: 1, RunID: first,
			Repo: "acme/app", Status: runstore.StatusRunning, Execution: forged}); err != nil {
			t.Fatal(err)
		}
		d.verbs = nil
		if out, errOut, err := execute(t, "cancel", first, "--now"); err != nil || !slices.Contains(d.verbs, "stop") {
			t.Errorf("cancel with a record naming %s did not stop the container: %v %v\n%s%s", name, d.verbs, err, out, errOut)
		}
	}

	// Two launches that both saw room start one container between them.
	d.runs, d.labels = nil, nil
	w.warned.Reset()
	launchWarn = &lockedWriter{w: &w.warned}
	var wg sync.WaitGroup
	var took atomic.Int32
	spec := &task.Spec{Version: 1, RunID: first, Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x"}
	for range 2 {
		e := fileEnv(t, f)
		cloudJob := &launchProjectJob{Name: job, ProfileJob: true}
		wg.Go(func() {
			l := e.placeLocally(context.Background(), appSlug, spec, cloudJob, false)
			if l == nil {
				return
			}
			took.Add(1)
			time.Sleep(50 * time.Millisecond)
			d.run(context.Background(), nil, io.Discard, io.Discard, "run", "--name", "one", "--label", "fugaro.run=x")
			l.release()
		})
	}
	wg.Wait()
	if took.Load() != 1 {
		t.Fatalf("%d launches took the machine's one place:\n%s", took.Load(), w.warned.String())
	}

	// A local ticket the service refuses sends the launch to the cloud.
	d.runs, d.labels = nil, nil
	launchWarn = &w.warned
	launchAskTicket = func(context.Context, *launchIssuer, identitywire.TicketRequest) (identitywire.TicketResponse, error) {
		return identitywire.TicketResponse{}, errLaunchTicketRefused
	}
	routed, started := len(route.reqs), len(d.argv)
	out = launch("20261222-100002-cccc")
	if len(d.argv) != started || len(route.reqs) == routed || !strings.Contains(out, "refused a local run's ticket") {
		t.Fatalf("a refused local ticket did not go to the cloud:\n%s", out)
	}
}

// The first grant names the person the container runs as; the cloud run is
// another account's, so it takes its own.
func TestALocalRefusalAfterTheGrantFallsBack(t *testing.T) {
	w := newLocalWorld(t)
	var steps []string
	slipGrant = func(_ context.Context, _ string, req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		steps = append(steps, "grant "+req.Run+" "+req.Account)
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	}
	launchAskTicket = func(_ context.Context, _ *launchIssuer, req identitywire.TicketRequest) (identitywire.TicketResponse, error) {
		steps = append(steps, "ticket "+string(req.Placement)+" "+req.Resumes)
		return identitywire.TicketResponse{}, errLaunchTicketRefused
	}
	env := fileEnv(t, w.f)
	env.personResume = true
	spec := raceSpec(t, env)
	spec.Resumes, spec.ContextRepos = pausedID, []string{"acme/lib"}
	if _, err := launchRun(context.Background(), env, appSlug, spec, time.Now()); err != nil {
		t.Fatalf("%v\n%s", err, w.warned.String())
	}
	want := []string{"grant " + spec.RunID + " someone@example.com", "ticket local " + pausedID,
		"grant " + spec.RunID + " " + identitywire.ProfileJobAccountID + "@proj-1234.iam.gserviceaccount.com"}
	if !slices.Equal(steps, want) {
		t.Errorf("the resume did %q, want %q", steps, want)
	}
	if n := len(w.route.reqs); len(w.d.argv) != 0 || n != 2 || w.route.reqs[n-1].Slip != fakeSlipID {
		t.Errorf("%d containers and the route's calls are %+v, want a probe and one start with the slip", len(w.d.argv), w.route.reqs)
	}
}

func TestPlaceLocallyNeedsDockerIsCloud(t *testing.T) {
	d := &localFakeDocker{}
	prev := localDocker
	localDocker = d.run
	t.Cleanup(func() { localDocker = prev })
	var warned bytes.Buffer
	prevWarn := launchWarn
	launchWarn = &warned
	t.Cleanup(func() { launchWarn = prevWarn })
	f := newCloudFixture(t)
	projectJobCheckoutYAML(t, strings.Replace(localYAML, "    checkout: clone\n", "    checkout: clone\n    needs: [docker]\n", 1))
	f.appendConfig(t, "local_runs:\n  max_jobs: 1\n")
	f.budget.DB.Set(projectpolicy.PathShared(), json.RawMessage(withLaunchJob(`{"version":16,"allow_repos":["*"],"local_runs":{"mode":"no-secrets"}}`)))
	env := fileEnv(t, f)
	spec := raceSpec(t, env)
	spec.Ref = "main"
	if env.placeLocally(t.Context(), appSlug, spec, nil, false) != nil || !strings.Contains(warned.String(), "needs Docker") {
		t.Errorf("a docker workflow: %q", warned.String())
	}
}
