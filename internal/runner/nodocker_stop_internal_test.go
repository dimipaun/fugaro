package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/verify"
)

// needsDockerCmd fails the way a tool does that finds no Docker daemon. No
// failure message of these tests prints it, or what it prints.
const needsDockerCmd = "echo 'Cannot connect to the Docker daemon'; exit 1"

func TestNoDockerServedVerifyStopsTheStage(t *testing.T) {
	for _, tc := range []struct {
		name, test string
		env        []string
		stops      bool
	}{
		{"a match", needsDockerCmd, []string{}, true},
		{"a pass", "echo 'Cannot connect to the Docker daemon'", []string{}, false},
		{"a job with a daemon", needsDockerCmd, []string{"DOCKER_HOST=unix:///var/run/docker.sock"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newServed(t, tc.test)
			f.r.d.Env = tc.env
			var cause error
			f.r.haltStage = func(err error) { cause = err }
			if _, err := f.ask(verify.Request{Kind: verify.KindTest}); err != nil {
				t.Fatal("the served verify was refused")
			}
			if !tc.stops {
				if cause != nil || f.r.stoppedForEnvironment() || f.r.failure() != "" {
					t.Fatalf("the stage was stopped: cause %v, reason %q", cause, f.r.failure())
				}
				return
			}
			if !errors.Is(cause, errEnvironment) || !f.r.stoppedForEnvironment() {
				t.Fatalf("the stage was cancelled with %v, want errEnvironment", cause)
			}
			if got := f.r.failureClass(); got != failure.Environment {
				t.Errorf("class = %q, want %q", got, failure.Environment)
			}
			if want := "The tests need Docker, which this job does not have: make the repository's tests run without it."; f.r.failure() != want {
				t.Errorf("reason = %q, want %q", f.r.failure(), want)
			}
		})
	}
}

// Every caller returns at a match; the stage's own check holds for one that
// would not.
func TestNoDockerStartsNoStage(t *testing.T) {
	f := newServed(t, "true")
	f.r.d.Env = []string{}
	f.r.rec = &runstore.Record{}
	f.r.d.Agent = agentFunc(func() { t.Error("an agent started after the match") })
	if !f.r.stopForDocker(verify.Record{Kind: verify.KindTest, NoDocker: new(string)}) {
		t.Fatal("the match was not recorded")
	}
	if _, ok, err := f.r.stage(context.Background(), "review_first", agent.Request{}, stageOpts{Skippable: true}); ok || !errors.Is(err, errEnvironment) {
		t.Fatalf("stage = %v, %v; want errEnvironment", ok, err)
	}
}

type agentFunc func()

func (f agentFunc) Run(context.Context, agent.Request) (agent.Result, error) {
	f()
	return agent.Result{}, nil
}

// A recipe holds one check step today; two pin that the gate returns at the
// match and runs no later one.
func TestNoDockerGateReturnsAtTheMatch(t *testing.T) {
	f := newServed(t, "touch ran-test")
	f.r.d.Env = []string{}
	f.r.verifySettings.Build = needsDockerCmd
	g, err := f.r.runGate(context.Background(), []recipe.Step{{Command: recipe.CheckBuild}, {Command: recipe.CheckTest}})
	if !errors.Is(err, errEnvironment) || g.Clean || g.Fixed {
		t.Fatalf("clean %v, fixed %v, err %v; want errEnvironment", g.Clean, g.Fixed, err)
	}
	if _, err := os.Stat(filepath.Join(f.repo, "ran-test")); err == nil {
		t.Error("the step after the match ran")
	}
	if want := "The build needs Docker, "; !strings.HasPrefix(f.r.failure(), want) {
		t.Errorf("reason = %q, want it to start %q", f.r.failure(), want)
	}
}

func TestNoDockerReason(t *testing.T) {
	const (
		rest   = " Docker, which this job does not have: make the repository's tests run without it."
		secret = "planted value-1234"
	)
	r := &run{}
	r.addSecret(secret)
	long := "com.acme.platform.integration.storage.CustomerRepositoryTest.savesACustomer"
	for _, tc := range []struct {
		name, test string
		kind       verify.Kind
		want       string // before rest, or a suffix of it after "…"
	}{
		{"a test", "com.x.FooTest.saves", verify.KindTest, "com.x.FooTest.saves needs"},
		{"a class that never started", "com.x.FooTest.initializationError", verify.KindTest, "com.x.FooTest needs"},
		{"a package that died", "probe/dead.[no test results]", verify.KindTest, "probe/dead needs"},
		{"no test", "", verify.KindTest, "The tests need"},
		{"a blank name", " \n\t", verify.KindTest, "The tests need"},
		{"a build", "", verify.KindBuild, "The build needs"},
		{"a lint", "", verify.KindLint, "The lint needs"},
		{"control characters", "a\nb\tc\x1b[31md\u202ee", verify.KindTest, `a b c\u001b[31md\u202ee needs`},
		{"a secret", "T.uses " + secret, verify.KindTest, "T.uses [REDACTED] needs"},
		{"a secret split by a line break", "T.uses planted\nvalue-1234", verify.KindTest, "T.uses [REDACTED] needs"},
		{"a long name keeps the test", long, verify.KindTest, "CustomerRepositoryTest.savesACustomer needs"},
		{"a very long name keeps the test", strings.Repeat("é", 400) + ".saves", verify.KindTest, "é.saves needs"},
	} {
		got := r.noDockerReason(verify.Record{Kind: tc.kind, NoDocker: &tc.test})
		if clipped := strings.HasPrefix(got, "…"); clipped != (len(tc.test) > 60) {
			t.Errorf("%s: %q is clipped: %v", tc.name, got, clipped)
		} else if ok := got == tc.want+rest; !ok && !(clipped && strings.HasSuffix(got, tc.want+rest)) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want+rest)
		}
		if n := utf8.RuneCountInString(got); n > 140 {
			t.Errorf("%s: %d characters", tc.name, n)
		}
		if strings.ContainsFunc(got, unicode.IsControl) || strings.Contains(got, "value-1234") {
			t.Errorf("%s: %q holds a control character or the secret", tc.name, got)
		}
	}
}

// A new verify of the runner's cannot leave the rule out.
func TestEveryRunnerVerifyReadsNoDocker(t *testing.T) {
	everyRunnerVerifyHas(t, "stopForDocker(")
	everyRunnerVerifyHas(t, "watchMemory(")
}

// memoryFiles points the runner at dir's kernel files, writing those named.
func memoryFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, data := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	SetMemoryRoot(t, root)
	return root
}

const (
	oomControl = "sys/fs/cgroup/memory/memory.oom_control"
	// killMore has the kernel count one more kill, in cgroup v1's file.
	killMore = "f=%s; read -r _ n < $f; echo \"oom_kill $((n+1))\" > $f; "
)

// cases is a shell line that writes a report; a name starting "-" failed.
func reportCases(ids ...string) string {
	out := "mkdir -p build/r; echo '<testsuite>"
	for _, id := range ids {
		name, failed := strings.CutPrefix(id, "-")
		body := ""
		if failed {
			body = "<failure/>"
		}
		out += `<testcase classname="p" name="` + name + `">` + body + `</testcase>`
	}
	return out + "</testsuite>' > build/r/TEST.xml; "
}

func memoryServed(t *testing.T, report string) (f *servedFixture, cause *error) {
	t.Helper()
	root := memoryFiles(t, map[string]string{oomControl: "under_oom 0\noom_kill 0\n"})
	f = newServed(t, fmt.Sprintf(killMore, filepath.Join(root, oomControl))+report+"exit 1")
	f.r.verifySettings.Reports = []string{"build/r/*.xml"}
	cause = new(error)
	f.r.haltStage = func(err error) { *cause = err }
	return f, cause
}

func TestMemoryKillServed(t *testing.T) {
	for name, report := range map[string]string{
		"no report":                  "",
		"a cut-off test":             reportCases("-B", "-[incomplete]"),
		"a package that didn't":      reportCases("A", "-[build failed]"),
		"a report naming no failure": reportCases("A"),
	} {
		t.Run(name, func(t *testing.T) {
			f, cause := memoryServed(t, report)
			resp, err := f.ask(verify.Request{Kind: verify.KindTest})
			if err != nil || !strings.HasSuffix(resp.Summary, "\nthe tests ran out of memory") || *cause != nil {
				t.Fatalf("first: %q, %v, cause %v", resp.Summary, err, *cause)
			}
			if _, err := f.ask(verify.Request{Kind: verify.KindTest}); err != nil {
				t.Fatal(err)
			}
			if !errors.Is(*cause, errEnvironment) || f.r.failureClass() != failure.Environment || !strings.HasPrefix(f.r.failure(), "The tests ran out of memory") {
				t.Fatalf("second: cause %v, class %q, reason %q", *cause, f.r.failureClass(), f.r.failure())
			}
		})
	}
}

func TestMemoryKillInTheGate(t *testing.T) {
	f, _ := memoryServed(t, "")
	steps := []recipe.Step{{Command: recipe.CheckTest}}
	if g, err := f.r.runGate(context.Background(), steps); err != nil || len(g.Failures) != 1 || f.r.stoppedForEnvironment() {
		t.Fatalf("first: %+v, %v; want a red gate and no stop", g, err)
	}
	if _, err := f.r.runGate(context.Background(), steps); !errors.Is(err, errEnvironment) || f.r.failureClass() != failure.Environment {
		t.Fatalf("second: %v, class %q; want errEnvironment", err, f.r.failureClass())
	}
}

// A report run's last verify is its only attempt, so its first kill stops it.
func TestMemoryKillInAReportRun(t *testing.T) {
	for _, final := range []bool{false, true} {
		f, _ := memoryServed(t, "")
		f.r.digest = true
		f.r.verifyOnce(context.Background(), verify.KindTest, "the digest", final)
		if f.r.countedKills() != 1 || f.r.stoppedForEnvironment() != final {
			t.Fatalf("final %v: %d kills, stopped %v", final, f.r.countedKills(), f.r.stoppedForEnvironment())
		}
	}
}

func TestMemoryKillBesideAFailedTest(t *testing.T) {
	f, cause := memoryServed(t, reportCases("-A"))
	for range 2 {
		if resp, err := f.ask(verify.Request{Kind: verify.KindTest}); err != nil || strings.Contains(resp.Summary, "memory") {
			t.Fatalf("%q, %v", resp.Summary, err)
		}
	}
	if *cause != nil || f.r.countedKills() != 0 {
		t.Fatalf("counted %d, cause %v", f.r.countedKills(), *cause)
	}
}

func TestMemoryUnreadable(t *testing.T) {
	memoryFiles(t, nil)
	if _, _, ok := readMemory(); ok {
		t.Fatal("read a count from no file")
	}
	f := newServed(t, "exit 1")
	for range 2 {
		resp, err := f.ask(verify.Request{Kind: verify.KindTest})
		if err != nil || strings.Contains(resp.Summary, "memory") {
			t.Fatalf("%q, %v", resp.Summary, err)
		}
	}
	if f.r.stoppedForEnvironment() || f.r.countedKills() != 0 {
		t.Fatal("an unreadable counter changed the run")
	}
	memoryFiles(t, map[string]string{"proc/vmstat": "oom_kill 3\n", "sys/fs/cgroup/memory/memory.max_usage_in_bytes": "42\n"})
	if kills, peak, ok := readMemory(); kills != 3 || peak != 42 || !ok {
		t.Fatalf("readMemory = %d, %d, %v", kills, peak, ok)
	}
}

func TestMemoryReasonNamesALargerProfile(t *testing.T) {
	long := strings.Repeat("x", 40)
	for name, tc := range map[string]struct {
		job      string
		profiles map[string]string
		want     string
	}{
		"one larger": {"standard", map[string]string{"standard": "8Gi", "small": "4Gi", "huge": "32Gi", "large": "16Gi"},
			" (8Gi, job profile standard): give the workflow a larger job_profile, such as large."},
		"none larger": {"standard", map[string]string{"standard": "8Gi"},
			" (8Gi, job profile standard): give the workflow a larger job_profile."},
		"no profile job": {"", map[string]string{"standard": "8Gi", "large": "16Gi"},
			": give the workflow a larger job_profile."},
		"names too long for both": {long, map[string]string{long: "8Gi", long + "y": "16Gi"},
			" (8Gi, job profile " + long + "): give the workflow a larger job_profile."},
	} {
		t.Run(name, func(t *testing.T) {
			p := policyOf(map[string]config.JobProfile{})
			for n, m := range tc.profiles {
				p.Profiles[n] = projectpolicy.Profile{JobProfile: config.JobProfile{Memory: m}}
			}
			r := &run{job: jobTriple{Profile: tc.job}}
			r.projPolicy.done, r.projPolicy.policy, r.projPolicy.found = true, p, true
			if got := r.memoryReason(context.Background()); got != "The tests ran out of memory"+tc.want || utf8.RuneCountInString(got) > 140 {
				t.Errorf("reason = %q (%d)", got, utf8.RuneCountInString(got))
			}
			limit := r.memoryLimit(context.Background())
			if (tc.job == "") != (limit == nil) || limit != nil && *limit != 8<<30 {
				t.Errorf("limit = %v", limit)
			}
		})
	}
}
