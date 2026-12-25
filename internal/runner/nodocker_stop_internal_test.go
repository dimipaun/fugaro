package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/failure"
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
				if cause != nil || f.r.stoppedForDocker() || f.r.failure() != "" {
					t.Fatalf("the stage was stopped: cause %v, reason %q", cause, f.r.failure())
				}
				return
			}
			if !errors.Is(cause, errNoDocker) || !f.r.stoppedForDocker() {
				t.Fatalf("the stage was cancelled with %v, want errNoDocker", cause)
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
	if _, ok, err := f.r.stage(context.Background(), "review_first", agent.Request{}, stageOpts{Skippable: true}); ok || !errors.Is(err, errNoDocker) {
		t.Fatalf("stage = %v, %v; want errNoDocker", ok, err)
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
	if !errors.Is(err, errNoDocker) || g.Clean || g.Fixed {
		t.Fatalf("clean %v, fixed %v, err %v; want errNoDocker", g.Clean, g.Fixed, err)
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
}
