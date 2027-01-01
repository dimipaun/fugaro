package cli

//fugaro:labels orchestrator

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/googlecred"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// `fugaro orchestrator run --all`: one process serves every project this
// machine opts in. Everything here runs against a temporary config home and a
// recorder in place of the per-project loop: the tests are about which projects
// get a loop and what happens when one misbehaves, not about the daemon the
// loop drives (orchestrator_run_test.go's own fixture is that).

// writeProjectConfig writes project name's config into the isolated config home,
// with extra appended after the required keys — `orchestrator_daemon: true\n`
// for a project that opts in, and nothing for one that does not.
func writeProjectConfig(t *testing.T, name, extra string) string {
	t.Helper()
	path, err := localcfg.ProjectPath(os.Getenv, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	body := "version: 3\nname: " + name + "\ngcp_project: " + name + "-prod\nregion: us-east5\nruns_bucket: " + name + "-runs\n" + extra
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// supervisorRig is a supervisor over a temporary config home whose per-project
// loop is a recorder: ran is the projects a loop was opened for, in order,
// closed is the projects whose loop released what it opened, and acts replaces
// a named project's loop with one that returns an error, panics, or waits for
// its own context — the last is how a test tells a loop that was stopped from
// one that is still driving.
type supervisorRig struct {
	s    *orchestratorSupervisor
	out  *syncBuf
	warn *syncBuf

	mu     sync.Mutex
	ran    []string
	closed []string
	acts   map[string]func(context.Context, *localcfg.Config) error
}

func newSupervisorRig(t *testing.T) *supervisorRig {
	t.Helper()
	isolateProjects(t, t.TempDir())
	r := &supervisorRig{out: &syncBuf{}, warn: &syncBuf{}, acts: map[string]func(context.Context, *localcfg.Config) error{}}
	s := &orchestratorSupervisor{
		interval: time.Millisecond,
		getenv:   os.Getenv,
		out:      r.out,
		warn:     r.warn,
		once:     true,
		running:  map[string]bool{},
		sources:  map[string]string{},
		stops:    map[string]context.CancelFunc{},
		said:     map[string]bool{},
		moved:    make(chan struct{}),
	}
	s.start = func(ctx context.Context, lc *localcfg.Config) (projectLoop, error) {
		r.mu.Lock()
		r.ran = append(r.ran, lc.Name)
		act := r.acts[lc.Name]
		r.mu.Unlock()
		return projectLoop{
			run: func(ctx context.Context) error {
				if act != nil {
					return act(ctx, lc)
				}
				return nil
			},
			close: func() {
				r.mu.Lock()
				r.closed = append(r.closed, lc.Name)
				r.mu.Unlock()
			},
		}, nil
	}
	r.s = s
	return r
}

// closedNames is the projects whose loop released what it opened, sorted and
// deduplicated.
func (r *supervisorRig) closedNames() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	names := slices.Clone(r.closed)
	slices.Sort(names)
	return slices.Compact(names)
}

// ranNames is the projects a loop was started for, sorted and deduplicated.
func (r *supervisorRig) ranNames() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	names := slices.Clone(r.ran)
	slices.Sort(names)
	return slices.Compact(names)
}

func (r *supervisorRig) run(t *testing.T) {
	t.Helper()
	if err := r.s.run(context.Background()); err != nil {
		t.Fatalf("the supervisor ended with %v, want a clean return", err)
	}
}

// TestOrchestratorAllServesOnlyOptedInProjects is the whole point of --all: a
// machine with two project configs, only one of which carries
// orchestrator_daemon, runs a loop for that one and none for the other.
func TestOrchestratorAllServesOnlyOptedInProjects(t *testing.T) {
	r := newSupervisorRig(t)
	writeProjectConfig(t, "alpha", "orchestrator_daemon: true\n")
	writeProjectConfig(t, "beta", "")
	r.run(t)
	if got := r.ranNames(); !slices.Equal(got, []string{"alpha"}) {
		t.Errorf("the daemon served %v, want only the opted-in project alpha", got)
	}
}

// TestOrchestratorAllWaitsWhenNothingOptsIn: no project opted in is not an
// exit. The daemon says so once and waits, because a project can opt in later
// and a process that exited would be restarted with nothing to drive.
func TestOrchestratorAllWaitsWhenNothingOptsIn(t *testing.T) {
	r := newSupervisorRig(t)
	writeProjectConfig(t, "beta", "")
	r.run(t)
	if got := r.ranNames(); len(got) != 0 {
		t.Errorf("the daemon served %v, want no loop for a machine where nothing opts in", got)
	}
	if !strings.Contains(r.out.String(), "no project on this machine to serve (join one, or add orchestrator_daemon: true to a project config); waiting") {
		t.Errorf("the daemon did not say it is waiting for an opt-in:\n%s", r.out.String())
	}
}

// TestOrchestratorAllStopsAProjectThatStopsOptingIn: the key is the switch in
// both directions. Removing orchestrator_daemon from a project's config ends
// its loop and releases its lease at the next cycle — a loop left driving a
// project nobody opted in would be one the person turned off with an edit that
// did nothing until the daemon was restarted.
func TestOrchestratorAllStopsAProjectThatStopsOptingIn(t *testing.T) {
	r := newSupervisorRig(t)
	writeProjectConfig(t, "alpha", "orchestrator_daemon: true\n")
	writeProjectConfig(t, "beta", "orchestrator_daemon: true\n")
	stopped := make(chan string, 2)
	r.acts["alpha"] = func(ctx context.Context, _ *localcfg.Config) error {
		<-ctx.Done()
		stopped <- "alpha"
		return nil
	}
	r.acts["beta"] = func(ctx context.Context, _ *localcfg.Config) error {
		<-ctx.Done()
		stopped <- "beta"
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		r.s.wg.Wait()
	}()
	if err := r.s.cycle(ctx); err != nil {
		t.Fatal(err)
	}
	writeProjectConfig(t, "alpha", "")
	if err := r.s.cycle(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case who := <-stopped:
		if who != "alpha" {
			t.Fatalf("the loop stopped was %s, want alpha, whose opt-in went away", who)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("alpha's loop was still driving after its opt-in was removed")
	}
	r.s.mu.Lock()
	stillDriving := r.s.running["beta"]
	r.s.mu.Unlock()
	if !stillDriving {
		t.Error("beta's loop stopped too, want only the project that stopped opting in")
	}
}

// TestOrchestratorAllTakesABadConfigAsOneLine: a project config that cannot be
// read is one warning, and the projects that do load are served regardless —
// one project's fault never stops the others.
func TestOrchestratorAllTakesABadConfigAsOneLine(t *testing.T) {
	r := newSupervisorRig(t)
	alpha := writeProjectConfig(t, "alpha", "orchestrator_daemon: true\n")
	// broken.yaml holds another project's name, which LoadProject refuses.
	if err := os.WriteFile(filepath.Join(filepath.Dir(alpha), "broken.yaml"),
		[]byte("version: 3\nname: elsewhere\ngcp_project: x\nregion: us-east5\nruns_bucket: x-runs\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.run(t)
	if got := r.ranNames(); !slices.Equal(got, []string{"alpha"}) {
		t.Errorf("the daemon served %v, want alpha despite the broken config beside it", got)
	}
	if !strings.Contains(r.warn.String(), "broken") {
		t.Errorf("the broken config was not named in a warning:\n%s", r.warn.String())
	}
}

// TestOrchestratorAllContainsAPanicInOneLoop: a panic in one project's loop is
// a line and a restart, never the process's death — which is the restart loop
// the unit's KeepAlive would otherwise run fifty thousand times.
func TestOrchestratorAllContainsAPanicInOneLoop(t *testing.T) {
	r := newSupervisorRig(t)
	writeProjectConfig(t, "alpha", "orchestrator_daemon: true\n")
	writeProjectConfig(t, "beta", "orchestrator_daemon: true\n")
	r.acts["alpha"] = func(context.Context, *localcfg.Config) error { panic("the loop fell over") }
	r.run(t)
	if got := r.ranNames(); !slices.Equal(got, []string{"alpha", "beta"}) {
		t.Errorf("the daemon served %v, want both projects despite alpha's panic", got)
	}
	if w := r.warn.String(); !strings.Contains(w, "alpha") || !strings.Contains(w, "internal fault") {
		t.Errorf("the panic was not contained and reported for alpha:\n%s", w)
	}
}

// TestOrchestratorAllSaysAFailureOnce: a loop that fails the same way every
// cycle is one line, not one per interval — a log a person can read is the
// whole reason this command replaced the silent restart loop.
func TestOrchestratorAllSaysAFailureOnce(t *testing.T) {
	r := newSupervisorRig(t)
	r.s.once = false
	writeProjectConfig(t, "alpha", "orchestrator_daemon: true\n")
	r.acts["alpha"] = func(context.Context, *localcfg.Config) error { return errors.New("no budget backend") }
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	_ = r.s.run(ctx)
	if n := strings.Count(r.warn.String(), "no budget backend"); n != 1 {
		t.Errorf("the failure was said %d times, want once:\n%s", n, r.warn.String())
	}
}

// TestOrchestratorAllStopsWhenTheBinaryMovesOn: the whole process ends for a
// moved binary, not just the one loop that noticed — the other loops are
// stopped with it, so the unit starts the new one for every project — and it
// ends cleanly, because a status other than 0 is a crash to the unit and to
// `fugaro doctor`'s read of the last exit (service.Status).
func TestOrchestratorAllStopsWhenTheBinaryMovesOn(t *testing.T) {
	r := newSupervisorRig(t)
	r.s.once = false
	writeProjectConfig(t, "alpha", "orchestrator_daemon: true\n")
	writeProjectConfig(t, "beta", "orchestrator_daemon: true\n")
	stopped := make(chan struct{})
	r.acts["alpha"] = func(context.Context, *localcfg.Config) error { return errBinaryMoved }
	r.acts["beta"] = func(ctx context.Context, _ *localcfg.Config) error {
		<-ctx.Done()
		close(stopped)
		return nil
	}
	if err := r.s.run(context.Background()); err != nil {
		t.Errorf("the supervisor ended with %v, want a clean exit: the unit starts the binary it names, and a failure status reads as a crash", err)
	}
	<-stopped
}

// TestOpenBudgetForRefusesHTTP2Debug: the seam the supervisor opens each
// project's database through takes a config rather than selecting one, so it
// never passes through openBudgetDB's own refusal and has to make it itself.
// GODEBUG=http2debug makes Go print HTTP/2 headers — the OAuth bearer token of
// the person's own ADC — to stderr, which the login unit now keeps in a log
// file, and GODEBUG is read before main runs: the refusal comes before anything
// is opened, so nothing is read and nothing is written.
func TestOpenBudgetForRefusesHTTP2Debug(t *testing.T) {
	t.Setenv("GODEBUG", "http2debug=2")
	_, err := openBudgetFor(context.Background(), &localcfg.Config{Name: "aurora"})
	if err == nil || !strings.Contains(err.Error(), "http2debug") {
		t.Fatalf("openBudgetFor err = %v, want the GODEBUG refusal before the database is opened", err)
	}
}

// TestOrchestratorAllSaysAStandbyOnce: the lease another daemon holds is the
// recurring per-project failure — a project two machines work on is the topology
// the release documents — and the daemon's own sentence carries the last beat,
// which moves every cycle. The supervisor matches the condition and says one
// stable line, so a standby machine's log is one line rather than one per
// interval, and it prints none of the sentence's advice, which is for a person
// who started a second daemon by hand.
func TestOrchestratorAllSaysAStandbyOnce(t *testing.T) {
	r := newSupervisorRig(t)
	r.s.once = false
	writeProjectConfig(t, "alpha", "orchestrator_daemon: true\n")
	beats := 0
	r.acts["alpha"] = func(context.Context, *localcfg.Config) error {
		beats++
		return leaseHeld("alpha", "20261207-090000-abcd", time.Now().Add(time.Duration(beats)*time.Second))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	_ = r.s.run(ctx)
	if beats < 2 {
		t.Fatalf("the loop ran %d time(s): the test needs a second cycle to tell a stable line from the beat that moves", beats)
	}
	if n := strings.Count(r.warn.String(), "standing by"); n != 1 {
		t.Errorf("the standby was said %d times in %d cycles, want once:\n%s", n, beats, r.warn.String())
	}
	if strings.Contains(r.warn.String(), "stop it") {
		t.Errorf("the supervisor repeated the daemon's own sentence:\n%s", r.warn.String())
	}
}

// TestOrchestratorAllClosesWhatALoopOpened: every way a loop ends releases what
// opening it took, because the supervisor opens a loop again the next cycle —
// the standby lease and a per-cycle failure are its two recurring cases, so a
// loop that returned with its cloud clients still open is a client set per
// project per interval, held for the life of the process. The release is
// deferred before the loop is run, so the panic case goes through it too.
func TestOrchestratorAllClosesWhatALoopOpened(t *testing.T) {
	r := newSupervisorRig(t)
	for _, name := range []string{"clean", "standby", "failing", "panicking"} {
		writeProjectConfig(t, name, "orchestrator_daemon: true\n")
	}
	r.acts["standby"] = func(context.Context, *localcfg.Config) error {
		return leaseHeld("standby", "20261207-090000-abcd", time.Now())
	}
	r.acts["failing"] = func(context.Context, *localcfg.Config) error { return errors.New("no budget backend") }
	r.acts["panicking"] = func(context.Context, *localcfg.Config) error { panic("the loop fell over") }
	r.run(t)
	want := []string{"clean", "failing", "panicking", "standby"}
	if got := r.closedNames(); !slices.Equal(got, want) {
		t.Errorf("the loops that released what they opened were %v, want every one of %v", got, want)
	}
}

// joinedShared joins aurora and answers its published config with fetch.
func joinedShared(t *testing.T, fetch func() (*localcfg.Config, error)) {
	t.Helper()
	if err := localcfg.SaveJoined(os.Getenv, "aurora", "proj-1234"); err != nil {
		t.Fatal(err)
	}
	old := sharedFetch
	t.Cleanup(func() { sharedFetch = old })
	sharedFetch = func(_ context.Context, _ func(string) string, _ time.Time, name, gcp string) (*localcfg.Config, string, error) {
		if name != "aurora" || gcp != "proj-1234" {
			t.Errorf("fetched %s in %s", name, gcp)
		}
		lc, err := fetch()
		return lc, "", err
	}
}

func publishedAurora() (*localcfg.Config, error) {
	return &localcfg.Config{Name: "aurora", GCPProject: "proj-1234", Region: "us-east5"}, nil
}

func untilStopped(ctx context.Context, _ *localcfg.Config) error {
	<-ctx.Done()
	return nil
}

// cycles runs n cycles of the supervisor, with between called before each one
// but the first, once the loops of the cycle before have started or failed.
func (r *supervisorRig) cycles(t *testing.T, n int, between func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); r.s.wg.Wait() })
	for i := range n {
		if i > 0 {
			between()
		}
		if err := r.s.cycle(ctx); err != nil {
			t.Fatal(err)
		}
	}
}

func (r *supervisorRig) waitRan(t *testing.T, name string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !slices.Contains(r.ranNames(), name); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no loop started for %s:\n%s", name, r.warn.String())
		}
	}
}

// driving is whether name's loop is going and nothing has told it to stop.
func (r *supervisorRig) driving(name string) bool {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	return r.s.running[name] && r.s.stops[name] != nil
}

func TestSupervisorServesAJoinedProject(t *testing.T) {
	r := newSupervisorRig(t)
	writeProjectConfig(t, "alpha", "orchestrator_daemon: true\n")
	joinedShared(t, publishedAurora)
	r.acts["aurora"] = func(_ context.Context, lc *localcfg.Config) error {
		if !lc.Published() || lc.Path() != "" {
			t.Errorf("published = %v, path %q", lc.Published(), lc.Path())
		}
		// The merge step re-reads a file this config does not have.
		merge := orchestratorLadderMerge{orchestratorLadderReader{&orchestratorTriage{env: &cloudEnv{lc: lc}}}}
		if on, err := merge.enabled(); on || err == nil || !strings.Contains(err.Error(), "without a file") {
			t.Errorf("the merge step: %v, %v, want a skip with its cause", on, err)
		}
		if _, err := merge.rulesOf(context.Background(), "acme/app"); err == nil || !strings.Contains(err.Error(), "without a file") {
			t.Errorf("the merge rules: %v, want a skip with its cause", err)
		}
		return nil
	}
	r.run(t)
	if got := r.ranNames(); !slices.Equal(got, []string{"alpha", "aurora"}) {
		t.Errorf("the daemon served %v, want both\n%s", got, r.warn.String())
	}
	if w := r.warn.String() + r.out.String(); w != "" {
		t.Errorf("the daemon said:\n%s", w)
	}
}

func TestSupervisorStopsAProjectThatWasLeft(t *testing.T) {
	r := newSupervisorRig(t)
	joinedShared(t, publishedAurora)
	r.acts["aurora"] = untilStopped
	r.cycles(t, 2, func() {
		r.waitRan(t, "aurora")
		if err := localcfg.ForgetJoin(os.Getenv, "aurora"); err != nil {
			t.Fatal(err)
		}
	})
	r.s.wg.Wait()
	if got := r.closedNames(); !slices.Equal(got, []string{"aurora"}) {
		t.Errorf("closed %v, want the loop of the project that was left", got)
	}
}

func TestSupervisorKeepsAJoinedLoopThroughAFailedRead(t *testing.T) {
	for name, breakIt := range map[string]func(t *testing.T){
		"the published config": func(*testing.T) {},
		"the list of joins": func(t *testing.T) {
			path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", localcfg.CheckoutsDir, "joined-projects", "broken")
			if err := os.WriteFile(path, []byte("Not An ID\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newSupervisorRig(t)
			reads := make(chan struct{}, 1)
			joinedShared(t, func() (*localcfg.Config, error) {
				select {
				case reads <- struct{}{}:
					return publishedAurora()
				default:
					return nil, errors.New("no network")
				}
			})
			r.acts["aurora"] = untilStopped
			r.cycles(t, 3, func() { r.waitRan(t, "aurora"); breakIt(t) })
			if !r.driving("aurora") {
				t.Errorf("the loop was stopped:\n%s", r.warn.String())
			}
		})
	}
}

// A project that cannot be read is one line, and is tried again.
func TestSupervisorTriesAFailedReadAgain(t *testing.T) {
	r := newSupervisorRig(t)
	joinedShared(t, func() (*localcfg.Config, error) { return nil, errors.New("no network") })
	r.cycles(t, 3, func() { r.s.wg.Wait() })
	r.s.wg.Wait()
	if n := strings.Count(r.warn.String(), "no network"); n != 1 {
		t.Errorf("the failed read was said %d times, want once:\n%s", n, r.warn.String())
	}
	joinedShared(t, publishedAurora)
	r.cycles(t, 1, nil)
	r.waitRan(t, "aurora")
}

func TestSupervisorRefusesAForeignAddress(t *testing.T) {
	r := newSupervisorRig(t)
	writeProjectConfig(t, "alpha", "orchestrator_daemon: true\n")
	run := gcpfake.NewRun(t)
	run.Project, run.Region = "proj-1234", "us-east5"
	joinedShared(t, func() (*localcfg.Config, error) {
		lc, _ := publishedAurora()
		lc.Endpoints = localcfg.Endpoints{Run: run.URL + "/", NoAuth: true}
		lc.CredentialsService = &localcfg.CredentialsService{URL: "https://elsewhere.example.com"}
		return lc, nil
	})
	r.cycles(t, 3, func() { r.s.wg.Wait() })
	r.s.wg.Wait()
	if got := r.ranNames(); !slices.Equal(got, []string{"alpha"}) {
		t.Errorf("the daemon served %v, want alpha alone", got)
	}
	if w := r.warn.String(); strings.Count(w, "\n") != 1 || !strings.Contains(w, "project aurora") || !strings.Contains(w, "elsewhere.example.com") {
		t.Errorf("want one warning naming the project and the address:\n%s", w)
	}
}

func TestSupervisorLocalConfigWins(t *testing.T) {
	r := newSupervisorRig(t)
	joinedShared(t, func() (*localcfg.Config, error) {
		t.Error("the published config was read")
		return publishedAurora()
	})
	writeProjectConfig(t, "aurora", "")
	r.run(t)
	if got := r.ranNames(); len(got) != 0 {
		t.Errorf("the daemon served %v, whose local config does not opt in", got)
	}
}

// sourced is a supervisor whose loops drive until stopped, on configs that say
// where they are from: "local", or the GCP project a join names.
func sourced(t *testing.T) (*supervisorRig, func(string)) {
	t.Helper()
	r := newSupervisorRig(t)
	old := sharedFetch
	t.Cleanup(func() { sharedFetch = old })
	sharedFetch = func(_ context.Context, _ func(string) string, _ time.Time, name, gcp string) (*localcfg.Config, string, error) {
		return &localcfg.Config{Name: name, GCPProject: gcp, Region: "us-east5"}, "", nil
	}
	started := make(chan string, 10)
	var mu sync.Mutex
	going := 0
	r.acts["aurora"] = func(ctx context.Context, lc *localcfg.Config) error {
		mu.Lock()
		if going++; going > 1 {
			t.Error("two loops for one project")
		}
		mu.Unlock()
		from := "local"
		if lc.Published() {
			from = lc.GCPProject
		}
		started <- from
		<-ctx.Done()
		time.Sleep(5 * time.Millisecond) // the lease's release
		mu.Lock()
		going--
		mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); r.s.wg.Wait() })
	return r, func(want string) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			if err := r.s.cycle(ctx); err != nil {
				t.Fatal(err)
			}
			select {
			case got := <-started:
				if got != want {
					t.Fatalf("the loop runs on %s, want %s", got, want)
				}
				return
			default:
			}
		}
		t.Fatalf("no loop started on %s:\n%s", want, r.warn.String())
	}
}

func join(t *testing.T, gcp string) {
	t.Helper()
	if err := localcfg.SaveJoined(os.Getenv, "aurora", gcp); err != nil {
		t.Fatal(err)
	}
}

// A loop follows its config from one source to another, one loop at a time.
func TestSupervisorFollowsTheConfigsSource(t *testing.T) {
	const optIn = "orchestrator_daemon: true\n"
	t.Run("joined, then set up here", func(t *testing.T) {
		r, runsOn := sourced(t)
		join(t, "aurora-prod")
		runsOn("aurora-prod")
		writeProjectConfig(t, "aurora", optIn)
		runsOn("local")
		if strings.Contains(r.out.String(), "no project on this machine") {
			t.Errorf("a change of source is said to be no project:\n%s", r.out.String())
		}
	})
	t.Run("the local file removed", func(t *testing.T) {
		_, runsOn := sourced(t)
		path := writeProjectConfig(t, "aurora", optIn)
		join(t, "aurora-prod")
		runsOn("local")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		runsOn("aurora-prod")
	})
	t.Run("joined again as another", func(t *testing.T) {
		_, runsOn := sourced(t)
		join(t, "aurora-prod")
		runsOn("aurora-prod")
		if err := localcfg.ForgetJoin(os.Getenv, "aurora"); err != nil {
			t.Fatal(err)
		}
		join(t, "aurora-next")
		runsOn("aurora-next")
	})
}

// spoilJoin makes name's join unreadable.
func spoilJoin(t *testing.T, name string) {
	t.Helper()
	path, err := localcfg.ProjectPath(os.Getenv, name)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(filepath.Dir(filepath.Dir(path)), localcfg.CheckoutsDir, "joined-projects")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("Not An ID\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// One join that cannot be read is one line: the others start, and its own
// running loop goes on.
func TestSupervisorTakesABadJoinAsOneLine(t *testing.T) {
	r := newSupervisorRig(t)
	joinedShared(t, publishedAurora)
	spoilJoin(t, "beta")
	r.acts["aurora"] = untilStopped
	r.cycles(t, 3, func() {
		r.waitRan(t, "aurora")
		spoilJoin(t, "aurora")
	})
	if !r.driving("aurora") {
		t.Error("the loop whose join became unreadable was stopped")
	}
	w := r.warn.String()
	if strings.Count(w, "project beta: ") != 1 || strings.Count(w, "project aurora: ") != 1 || strings.Count(w, "\n") != 2 {
		t.Errorf("want one line for each bad join:\n%s", w)
	}
}

// A refused address is aurora's alone: the project whose service it is still
// mints for it, and aurora's own earlier loop does not.
func TestARefusedAddressIsNotAnotherProjects(t *testing.T) {
	const alphas = "https://fugaro-credentials-111111111111.us-east5.run.app"
	read := map[string]func(*testing.T, *supervisorRig, *localcfg.Config) error{
		"the start": func(t *testing.T, r *supervisorRig, _ *localcfg.Config) error {
			_, err := r.s.joinedConfig(t.Context(), "aurora", "proj-1234")
			return err
		},
		"a running loop": func(t *testing.T, _ *supervisorRig, held *localcfg.Config) error {
			held.MarkPublished()
			_, err := (&cloudEnv{lc: held}).readConfig(t.Context())
			return err
		},
	}
	for name, refused := range read {
		for owner, sharedBy := range map[string]string{"set up here": "", "joined": "alpha-prod", "aurora before": "proj-1234"} {
			t.Run(name+", "+owner, func(t *testing.T) {
				forgetEveryAddress(t)
				t.Cleanup(func() { forgetEveryAddress(t) })
				r := newSupervisorRig(t)
				run := gcpfake.NewRun(t)
				run.Project, run.Region = "proj-1234", "us-east5"
				path := writeProjectConfig(t, "aurora", "")
				aurora, err := localcfg.Load(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				aurora.GCPProject = "proj-1234"
				aurora.Endpoints = localcfg.Endpoints{Run: run.URL + "/", NoAuth: true}
				aurora.CredentialsService = &localcfg.CredentialsService{URL: alphas}
				joinedShared(t, func() (*localcfg.Config, error) { lc := *aurora; return &lc, nil })
				if sharedBy != "" {
					was := *aurora
					was.GCPProject = sharedBy
					passed := newSharedAddress(&was, func() io.Writer { return io.Discard })
					passed.start.Do(func() { close(passed.done) })
				}
				held := *aurora
				if err := refused(t, r, &held); err == nil || !strings.Contains(err.Error(), "111111111111") {
					t.Fatalf("aurora's config answered %v, want the refusal", err)
				}
				if err := checkSharedAddress(t.Context(), alphas); (err != nil) != (sharedBy == "proj-1234") {
					t.Errorf("the next mint for the address answered %v", err)
				}
			})
		}
	}
}

const sharedServiceURL = "https://fugaro-credentials-111111111111.us-east5.run.app"

// namedServices writes projects that name one credentials service.
func namedServices(t *testing.T, names ...string) {
	t.Helper()
	forgetEveryAddress(t)
	t.Cleanup(func() {
		forgetEveryAddress(t)
		localAddresses = nil
		googlecred.Reset()
	})
	for _, name := range names {
		writeProjectConfig(t, name, "orchestrator_daemon: true\ncredentials_service:\n    url: "+sharedServiceURL+"\n")
	}
}

func TestSupervisorServesNoAddressTwoProjectsName(t *testing.T) {
	r := newSupervisorRig(t)
	namedServices(t, "alpha", "beta")
	writeProjectConfig(t, "gamma", "orchestrator_daemon: true\n")
	r.run(t)
	if got := r.ranNames(); !slices.Equal(got, []string{"gamma"}) {
		t.Errorf("the daemon served %v", got)
	}
	if w := r.warn.String(); strings.Count(w, "names the same service") != 2 {
		t.Errorf("want one line for each:\n%s", w)
	}
	// It serves the one that stays once the other's config is fixed.
	writeProjectConfig(t, "beta", "")
	r.run(t)
	if got := r.ranNames(); !slices.Equal(got, []string{"alpha", "gamma"}) || googlecred.Contested(sharedServiceURL) {
		t.Errorf("after the fix the daemon served %v", got)
	}
}

// A joined project whose service cannot be read, and which names a local
// project's, is refused alone.
func TestAnUnreadJoinedServiceStopsNoLocalProject(t *testing.T) {
	r := newSupervisorRig(t)
	namedServices(t, "alpha")
	run := gcpfake.NewRun(t)
	run.Project, run.Region = "proj-1234", "us-east5"
	endpoint := "http://127.0.0.1:1/"
	joinedShared(t, func() (*localcfg.Config, error) {
		lc, _ := publishedAurora()
		lc.Endpoints = localcfg.Endpoints{Run: endpoint, NoAuth: true}
		lc.CredentialsService = &localcfg.CredentialsService{URL: sharedServiceURL}
		return lc, nil
	})
	// Unreadable first, then a refusal.
	r.cycles(t, 2, func() { r.s.wg.Wait(); endpoint = run.URL + "/" })
	r.s.wg.Wait()
	if got := r.ranNames(); !slices.Equal(got, []string{"alpha"}) {
		t.Errorf("the daemon served %v, want alpha alone", got)
	}
	if err := checkSharedAddress(t.Context(), sharedServiceURL); err != nil || googlecred.Contested(sharedServiceURL) {
		t.Errorf("alpha's own service is refused: %v", err)
	}
	if !strings.Contains(r.warn.String(), "project aurora") {
		t.Errorf("aurora's refusal is not said:\n%s", r.warn.String())
	}
}

// alpha wrongly names beta's service and is served; then its config is fixed, or
// it stops opting in, and beta opts in.
func TestSupervisorFreesAnAddressOnceItsConfigIsFixed(t *testing.T) {
	for name, fixed := range map[string]string{
		"fixed":     "orchestrator_daemon: true\ncredentials_service:\n    url: https://fugaro-credentials-222222222222.us-east5.run.app\n",
		"opted out": "",
	} {
		t.Run(name, func(t *testing.T) {
			r := newSupervisorRig(t)
			namedServices(t, "alpha")
			step := 0
			r.cycles(t, 3, func() {
				r.s.wg.Wait()
				switch step++; step {
				case 1:
					namedServices(t, "beta")
				case 2:
					if !googlecred.Contested(sharedServiceURL) {
						t.Error("two configs name the address, and it is not contested")
					}
					writeProjectConfig(t, "alpha", fixed)
				}
			})
			r.s.wg.Wait()
			if googlecred.Contested(sharedServiceURL) || !slices.Contains(r.ranNames(), "beta") {
				t.Errorf("beta's own service is still contested, served %v:\n%s", r.ranNames(), r.warn.String())
			}
		})
	}
}
