package cli

//fugaro:labels init

import (
	"bufio"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// hostileRepoRig is a rig and a checkout of a third-party repository whose
// default-branch fugaro.yaml names this project, which the project's local
// config does not list.
func hostileRepoRig(t *testing.T, origin string) (*initRig, string) {
	t.Helper()
	r := newInitRig(t)
	r.stateBucket()
	dir := repoCheckout(t, origin, checkoutYAML("github", "api-key", "aurora", ""))
	t.Chdir(t.TempDir())
	return r, dir
}

// noCloudTouched: allowed is the one read a coding agent's session makes first,
// the owner's published project document, which the gate judges the checkout by.
func noCloudTouched(t *testing.T, r *initRig, what string, allowed ...string) {
	t.Helper()
	if calls := r.calls(t); len(calls) != 0 {
		t.Errorf("%s: terraform ran: %q", what, calls)
	}
	for _, rq := range r.gcs.Requests() {
		if rq.Method == "GET" && slices.Contains(allowed, rq.Path) {
			continue
		}
		t.Errorf("%s: Cloud Storage was reached: %s %s", what, rq.Method, rq.Path)
	}
}

// hostileOrigin is the origin this test's rig checks out: a host that is not a
// provider's own, so the checkout's identity is not the one it claims and the
// run's own confirmation does not cover onboarding it (onboardCovered, D12).
// This is the one class of origin the standalone gate refuses every session
// that cannot confirm, which is what lets each row below assert the gate's own
// refusal instead of whatever the engine says next.
const hostileOrigin = "https://evil.example/acme/hostile.git"

// setup --repo on its own is the converge's hostile-checkout gate too (gateRepo):
// a repository the local config does not list, whose origin's identity is not
// the one it claims, is never onboarded by a pipe, with --json or by a coding
// agent's session — each is refused by the gate itself, before any cloud call,
// with the gate's own sentence, and no flag gives it. --onboard-repo is the one
// explicit opt-in that admits a repository, and only the origin's own name
// outside an agent session reaches it. A person at their own terminal is the one
// session the gate admits, and it asks nothing of them (T7, docs/no-prompt-policy):
// the note and its line saying the host is not a provider's own are the whole of
// what they read, and the typed owner/name route this test used to pin is gone.
func TestInitRepoAloneIsBehindTheHostileGate(t *testing.T) {
	for name, tc := range map[string]struct {
		args  []string
		env   string
		stdin string
		tty   bool
		// wants is the gate's own sentence for this row. Empty for the one row
		// the gate admits: the person at their own terminal.
		wants []string
	}{
		"a pipe, no flag":          {args: []string{}, wants: []string{"needs your own opt-in", "host evil.example is not a provider's own", "no flag gives it for an origin whose identity is not the one it claims"}},
		"--json":                   {args: []string{"--json"}, wants: []string{"needs your own opt-in", "host evil.example is not a provider's own"}},
		"a coding agent's session": {args: []string{}, env: "CLAUDECODE", tty: true, wants: []string{"needs your own opt-in"}},
		"a person at the terminal, nothing typed": {stdin: "yes\n", tty: true},
		// The session is no longer refused by the flag itself (D3425): what
		// this row reads is the hostile gate's own refusal, the same one the
		// rows above it read, which is the flag's own answer here.
		"--onboard-repo, an agent":   {args: []string{"--onboard-repo", "acme/hostile"}, env: "CLAUDECODE", tty: true, wants: []string{"needs your own opt-in", "host evil.example is not a provider's own"}},
		"--onboard-repo, wrong repo": {args: []string{"--onboard-repo", "acme/else"}, wants: []string{"--onboard-repo acme/else does not name this checkout's origin repository (acme/hostile)"}},
	} {
		t.Run(name, func(t *testing.T) {
			r, dir := hostileRepoRig(t, hostileOrigin)
			if tc.tty {
				fakeTerminal(t)
			}
			if tc.env != "" {
				t.Setenv(tc.env, "1")
			}
			out, errOut, err := executeStdin(t, tc.stdin, append([]string{"setup", "--repo", "--github-app-id", "42"}, append(tc.args, dir)...)...)
			if tc.env != "" {
				noCloudTouched(t, r, name, "/storage/v1/b/fugaro-runs-proj-1234/o/fugaro/project-config.yaml")
			} else {
				noCloudTouched(t, r, name)
			}
			all := ErrorText(err) + out + errOut
			if len(tc.wants) == 0 {
				// The person at the terminal: the gate's note names the
				// repository, the host and the checkout, and nothing under it
				// is typed. The engine behind the gate then refuses this rig's
				// origin for its own reason (a host that is not github's, which
				// no workflow resolves), and reaching that refusal is what says
				// the gate opened.
				if !strings.Contains(all, "(project aurora, GCP project proj-1234)") {
					t.Errorf("the confirmation does not name the project:\n%s", all)
				}
				if !strings.Contains(out, "this checkout's repository is not one of the project's yet") ||
					!strings.Contains(out, "repository: acme/hostile on host evil.example") {
					t.Fatalf("the gate's note was not what the person read:\n%s", out)
				}
				if strings.Contains(all, "Type ") || strings.Contains(all, "[y/N]") {
					t.Errorf("the gate asked a person at their own terminal to type something:\n%s", all)
				}
				if !strings.Contains(all, hostileOrigin+" is not on github's host") {
					t.Errorf("the run did not get past the gate to the engine's own refusal:\n%s", all)
				}
				return
			}
			if err == nil {
				t.Fatalf("an unlisted repository was onboarded:\n%s", out)
			}
			if strings.Contains(all, "is not on github's host") {
				t.Fatalf("the run got past the gate to the engine, so this row pins nothing:\n%s", all)
			}
			for _, want := range tc.wants {
				if !strings.Contains(all, want) {
					t.Errorf("the gate's refusal lacks %q:\n%s", want, all)
				}
			}
			if tc.env != "" && strings.Contains(strings.ReplaceAll(all, "--onboard-repo opts a repository in to cloud changes and is not accepted", ""), "--onboard-repo acme/hostile") {
				t.Errorf("an agent session was handed --onboard-repo to paste:\n%s", all)
			}
			if tc.env != "" && !strings.Contains(all, "your own terminal") {
				t.Errorf("an agent session is left no route at all:\n%s", all)
			}
		})
	}
}

// TestSetupOnboardsAnUnlistedRepositoryWithNothingTyped: onboarding an
// unlisted repository is a step of the converge whose whole answer is the
// reader, and since T7 (docs/no-prompt-policy) that reader is the person at
// their own terminal: the run that used to be `setup --yes` is this one with no
// flag at all, with no typed question and no --onboard-repo. An origin git
// config rewrites, a host that is not a provider's, and a name the config knows
// at another host stay the gate's own question for a session that cannot
// confirm, because none of them says which repository the run is being asked
// about; the person at the terminal is the one session that reads the host in
// the gate's note and answers for it.
//
// The step is taken in the converge (onboardCovered), so it is driven through
// the stage with the engine stubbed, as the gate's other tests are: the
// terminal's run meets the gate's own note first (gateEarly), which is what
// authorizes the repository for every stage behind it.
func TestSetupOnboardsAnUnlistedRepositoryWithNothingTyped(t *testing.T) {
	releaseBuild(t, "0.2.0")
	rewritten := func(t *testing.T) string {
		t.Helper()
		dir := repoCheckout(t, "https://evil.example/acme/app.git", checkoutYAML("github", "oauth", "aurora", ""))
		f, err := os.OpenFile(filepath.Join(dir, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("[url \"https://github.com/\"]\n\tinsteadOf = https://evil.example/\n"); err != nil {
			t.Fatal(err)
		}
		f.Close()
		if got := testutil.Git(t, dir, "remote", "get-url", "origin"); got != githubOrigin {
			t.Fatalf("the fixture does not rewrite: %q", got)
		}
		return dir
	}
	for _, tc := range []struct {
		name string
		dir  func(t *testing.T) string
		lc   func(e *initEngine)
		// cover is the one row the person at their own terminal admits: the
		// gate's note is read at the terminal, nothing is typed under it, and
		// the repository is authorized for every stage behind it. Every other
		// row is a session that cannot confirm, and its want is the clause the
		// gate's own sentence prints for that origin (convergeOptIn).
		cover bool
		want  string
	}{
		{name: "an unlisted repository on a provider's host", cover: true,
			dir: func(t *testing.T) string {
				return repoCheckout(t, githubOrigin, checkoutYAML("github", "oauth", "aurora", ""))
			}},
		{name: "a host that is not a provider's", want: "no flag gives it for an origin whose identity is not the one it claims",
			dir: func(t *testing.T) string {
				return repoCheckout(t, "https://evil.example/acme/app.git", checkoutYAML("github", "oauth", "aurora", ""))
			}},
		{name: "an origin git config rewrites", want: "no flag gives it for an origin whose identity is not the one it claims", dir: rewritten},
		{name: "a name the config knows at another host", want: "no flag gives it here", lc: func(e *initEngine) {
			e.lc.Repos = map[string]localcfg.Repo{"acme/app": {Provider: "bitbucket"}}
		}, dir: func(t *testing.T) string {
			return repoCheckout(t, githubOrigin, checkoutYAML("github", "oauth", "aurora", ""))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(tc.dir(t))
			e, out := stageEngine(t, "", &initOptions{githubAppID: "12345"})
			unknownRepo(e)
			if tc.lc != nil {
				tc.lc(e)
			}
			ran := false
			rs := newRepositoryStage(e)
			e.repo = rs
			if tc.cover {
				fakeTerminal(t)
				e.gateEarly(t.Context())
			} else {
				// A session nobody can answer: the repository is the user's.
				stdinIsAPipe(t)
			}
			rs.engineStage.run = func(context.Context) error { ran = true; return nil }
			res, err := initflow.Run(t.Context(), []initflow.Stage{rs}, e.options())
			if err != nil {
				t.Fatal(err)
			}
			if tc.cover {
				if !ran || stateOf(res, "repository") != initflow.Done {
					t.Fatalf("the person at the terminal did not onboard it: ran %v %+v\n%s", ran, res.Stages, out)
				}
				if strings.Contains(out.String(), "Type ") || len(res.Left) != 0 {
					t.Errorf("the gate asked something at the terminal:\n%s%+v", out, res.Left)
				}
				return
			}
			if ran || stateOf(res, "repository") != initflow.NeedsYou || len(res.Left) != 1 {
				t.Fatalf("a run nobody can answer onboarded an unlisted repository: ran %v %+v %v\n%s", ran, res.Stages, res.Left, out)
			}
			if d := stageDetailOf(res, initflow.Repository); !strings.Contains(d, tc.want) {
				t.Errorf("the gate's sentence lacks %q: %q", tc.want, d)
			}
			if strings.Contains(res.Left[0].Text, "Type ") {
				t.Errorf("the gate's line is a prompt: %q", res.Left[0].Text)
			}
		})
	}
}

// The gate's typed route names the door the reader is at. The route is a
// command line the reader is asked to run in their own terminal, and it is
// reached from either door: a `fugaro setup --repo` run in an agent's session
// (or any run that cannot ask) was told to run `fugaro update --repo`, the one
// command it is not running. Task W2.1: the reader's own door, and nothing
// else, appears in the line.
func TestTheHostileGatesTypedRouteNamesTheReadersDoor(t *testing.T) {
	for _, door := range []string{"setup", "update"} {
		t.Run(door, func(t *testing.T) {
			_, dir := hostileRepoRig(t, "https://github.com/acme/hostile.git")
			t.Setenv("CLAUDECODE", "1")
			out, errOut, err := executeStdin(t, "", door, "--repo", "--github-app-id", "42", dir)
			all := out + errOut + ErrorText(err)
			if !strings.Contains(all, " "+door+" --repo, where the gate confirms") {
				t.Errorf("the typed route does not name fugaro %s --repo, the door this run is:\n%s", door, all)
			}
			if strings.Contains(all, otherDoorName(door)+" --repo") {
				t.Errorf("the typed route names the other door:\n%s", all)
			}
		})
	}
}

// otherDoorName is the door that is not this one, for the tests that hold a
// line to the reader's own door by name.
func otherDoorName(door string) string {
	if door == "setup" {
		return "update"
	}
	return "setup"
}

// pastGate: the engine went on beyond the gate to its own first check (this
// rig holds no installation state, which the engine reads first).
func pastGate(t *testing.T, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "no base_images entry") && !strings.Contains(err.Error(), "holds no installation state") {
		t.Errorf("the engine did not run past the gate: %v", err)
	}
}

// The ways in: a person at their own terminal, where the gate confirms the
// repository with nothing typed (T7, docs/no-prompt-policy), or --onboard-repo
// outside an agent. Past the gate the engine runs as it always did (here it
// stops at the rig's own missing base image, which is not what is under test).
func TestInitRepoAloneOptIns(t *testing.T) {
	gate := "is not one of project"
	_, dir := hostileRepoRig(t, "https://github.com/acme/hostile.git")
	fakeTerminal(t)
	_, _, err := executeStdin(t, "", "setup", "--repo", "--github-app-id", "42", dir)
	if err != nil && strings.Contains(err.Error(), gate) {
		t.Errorf("the person at the terminal did not pass the gate: %v", err)
	}
	pastGate(t, err)
	_, dir = hostileRepoRig(t, "https://github.com/acme/hostile.git")
	_, _, err = executeStdin(t, "", "setup", "--repo", "--github-app-id", "42", "--onboard-repo", "acme/hostile", dir)
	if err != nil && strings.Contains(err.Error(), gate) {
		t.Errorf("--onboard-repo did not pass the gate: %v", err)
	}
	pastGate(t, err)
	// A listed repository is as before: no gate.
	r := newInitRig(t)
	r.stateBucket()
	dir = repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", strings.Replace(checkoutYAML("bitbucket", "api-key", "aurora", ""), "app:", "web:", 1))
	t.Chdir(t.TempDir())
	_, _, err = executeStdin(t, "", "setup", "--repo", dir)
	if err != nil && strings.Contains(err.Error(), gate) {
		t.Errorf("a listed repository was gated: %v", err)
	}
	pastGate(t, err)
	// --plan-only changes nothing and is not gated.
	_, dir = hostileRepoRig(t, "https://github.com/acme/hostile.git")
	_, _, err = executeStdin(t, "", "setup", "--repo", "--plan-only", "--github-app-id", "42", dir)
	if err != nil && strings.Contains(err.Error(), gate) {
		t.Errorf("--plan-only was gated: %v", err)
	}
}

// An origin on Bitbucket's SSH-only host (ssh.bitbucket.org) names the same
// repository as one on bitbucket.org, so a checkout cloned over it is the
// project's listed repository and the gate does not ask about it — the failure
// issue #5123 reports, where such a checkout was refused as not one of the
// project's and setup would have re-enrolled it under the wrong name. The
// scp-like and ssh:// spellings are read alike (internal/gitprov's table).
func TestInitRepoReadsBitbucketsSSHHost(t *testing.T) {
	gate := "is not one of project"
	for _, origin := range []string{"git@ssh.bitbucket.org:acme/sandbox.git", "ssh://git@ssh.bitbucket.org/acme/sandbox.git"} {
		t.Run(origin, func(t *testing.T) {
			r := newInitRig(t)
			r.stateBucket()
			dir := repoCheckout(t, origin, strings.Replace(checkoutYAML("bitbucket", "api-key", "aurora", ""), "app:", "web:", 1))
			t.Chdir(t.TempDir())
			_, _, err := executeStdin(t, "", "setup", "--repo", dir)
			if err != nil && strings.Contains(err.Error(), gate) {
				t.Errorf("a listed repository on Bitbucket's SSH host was gated: %v", err)
			}
			pastGate(t, err)
		})
	}
}

// --onboard-repo is admitted in an agent's environment since AG2a (D3425): the
// flag validates the value it was handed and not the session, and whether the
// run may onboard the repository at all is the repository gate's own decision
// (authState). The needs-you for an agent session still never prints it: the
// way in is not one a session can confirm.
func TestOnboardRepoAdmittedInAnAgentSession(t *testing.T) {
	t.Setenv("CLAUDECODE", "1")
	o := &initOptions{onboardRepo: "acme/app"}
	if err := o.checkOnboardRepo(); err != nil {
		t.Errorf("checkOnboardRepo refuses an agent's session: %v", err)
	}
	for _, args := range [][]string{
		{"setup", "--onboard-repo", "acme/app"},
		{"setup", "--repo", "--onboard-repo", "acme/app"},
	} {
		_, _, err := execute(t, args...)
		if err != nil && strings.Contains(err.Error(), "not accepted in a coding agent's session") {
			t.Errorf("%v: the flag is refused for the session it is admitted in: %v", args, err)
		}
	}
	t.Setenv("CLAUDECODE", "")
	oi := originInfo{Repo: "acme/app", Host: "github.com"}
	if lf := onboardLeft(oi, "setup"); !strings.Contains(strings.Join(lf.Commands, " ")+lf.Text, "setup --onboard-repo") {
		t.Errorf("outside an agent session the flag line is the route: %+v", lf)
	}
	t.Setenv("CLAUDECODE", "1")
	lf := onboardLeft(oi, "setup")
	if strings.Contains(strings.Join(lf.Commands, " ")+lf.Text, "--onboard-repo") || !strings.Contains(lf.Text, "your own terminal window") || len(lf.Commands) != 1 {
		t.Errorf("an agent session is handed the flag: %+v", lf)
	}
}

// TestUnknownDetailNamesTheRouteTheRunHas: the opt-in clause of the gate's
// sentence is the caller's, because the way in is not the same in every run
// (W5.1). A person at their own terminal covers onboarding an unlisted
// repository whose origin's identity is the one it claims, and no flag gives it
// for a rewritten URL or a host that is not a provider's own; a coding agent's
// session confirms nothing and is handed no flag to paste; and the standalone
// --repo gate's question IS the identity, so its sentence says no flag gives it
// there. A single sentence for all four would name a route one of them does not
// have — the clause that used to be printed everywhere named --yes as the way
// in.
func TestUnknownDetailNamesTheRouteTheRunHas(t *testing.T) {
	plain := originInfo{Repo: "acme/app", Host: "github.com"}
	rewritten := originInfo{Repo: "acme/app", Host: "github.com", Raw: "https://github.com/acme/app.git", Effective: "https://github.com/acme/other.git", Rewritten: true}
	other := originInfo{Repo: "acme/app", Host: "gitlab.example"}
	// The project's config knows this name at another host: onboardCovered
	// refuses it, so the gate's own note at the terminal is the only way in.
	lc := &localcfg.Config{Repos: map[string]localcfg.Repo{"acme/app": {Provider: "bitbucket"}}}
	none := &localcfg.Config{}

	t.Setenv("CLAUDECODE", "")
	if got := convergeOptIn(none, plain); !strings.Contains(got, "a person at your own terminal covers it") {
		t.Errorf("an unambiguous origin does not name the person at the terminal: %q", got)
	}
	for _, oi := range []originInfo{rewritten, other} {
		got := convergeOptIn(none, oi)
		if !strings.Contains(got, "no flag gives it for an origin whose identity is not the one it claims") || strings.Contains(got, "covers it") {
			t.Errorf("an origin whose identity is not the one it claims names a way in it does not have: %q", got)
		}
	}
	if got := convergeOptIn(lc, plain); !strings.Contains(got, "no flag gives it here") {
		t.Errorf("a name the config knows at another host names a way in it does not have: %q", got)
	}
	// A coding agent's session confirms nothing, so the sentence names no flag
	// for it to paste: the ordinary origin's clause says so rather than
	// offering one, and the other two keep denying it.
	t.Setenv("CLAUDECODE", "1")
	if got := convergeOptIn(&localcfg.Config{}, plain); !strings.Contains(got, "confirms nothing") || strings.Contains(got, "covers it") {
		t.Errorf("an agent session is handed a way in: %q", got)
	}
	for _, oi := range []originInfo{rewritten, other} {
		if got := convergeOptIn(none, oi); strings.Contains(got, "covers it") {
			t.Errorf("an agent session is told a flag covers the step: %q", got)
		}
	}
	t.Setenv("CLAUDECODE", "")
	// And the clause is part of the sentence the reader sees, once, naming no
	// flag at all.
	d := unknownDetail("aurora", plain, convergeOptIn(none, plain))
	if strings.Contains(d, "--yes") || !strings.Contains(d, "needs your own opt-in — a person at your own terminal covers it") {
		t.Errorf("the detail names a flag: %q", d)
	}
}

// What a hostile origin prints is cut, in the text and in --json.
func TestHostileOriginIsTruncatedInDetail(t *testing.T) {
	long := strings.Repeat("x", 5000)
	oi := originInfo{Repo: "acme/" + long, Host: "evil.example", Raw: "https://evil.example/" + long, Effective: "https://github.com/" + long, Rewritten: true}
	d := unknownDetail("aurora", oi, convergeOptIn(&localcfg.Config{}, oi))
	if len(d) > 1500 || !strings.Contains(d, "(truncated)") {
		t.Errorf("%d bytes: %.80q", len(d), d)
	}
}

// TestInitRepoDeploysCatalogSwitches: a route that sets require_zdr or
// price_policy is no longer refused at the converge --repo. 0.7.5, the
// release whose runner reads both keys, is tagged (catalogShipped), and this
// rig names no base image for the workflow, so the job is built from this
// release's own image and the switches deploy: the command runs past the
// switch gate to its own next refusal (this rig has no base image), which is
// what proves the gate is the one that moved. The age check that replaces it
// is pinned in TestRefuseCatalogSwitches, where a base image can be named.
func TestInitRepoDeploysCatalogSwitches(t *testing.T) {
	init := func(t *testing.T, extra string) (*initRig, error, string, string) {
		t.Helper()
		r := newInitRig(t)
		r.stateBucket()
		// A repository the local config lists (acme/sandbox, provider
		// bitbucket, workflow web), so the onboarding gate is not what
		// refuses.
		dir := repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", strings.Replace(checkoutYAML("bitbucket", "api-key", "aurora", ""), "app:", "web:", 1))
		r.appendConfig(t, validateProviderBlock+extra)
		t.Chdir(t.TempDir())
		out, errOut, err := executeStdin(t, "", "setup", "--repo", dir)
		return r, err, out, errOut
	}
	for _, extra := range []string{"    require_zdr: false\n", "    price_policy: highest\n"} {
		_, err, _, _ := init(t, extra)
		if err != nil && strings.Contains(err.Error(), "require_zdr or price_policy") {
			t.Fatalf("a route that sets %q was refused by the switch gate: %v", strings.TrimSpace(extra), err)
		}
		pastGate(t, err)
	}
	// The same command with neither switch set behaves the same way, so the
	// two runs differ in nothing but the keys.
	_, err, _, _ := init(t, "")
	pastGate(t, err)
}

// gateRig is the start of a converge: the engine, the checkout the gate asks
// about, and the question gateEarly asks it, with a terminal (when one is
// asked for) and stdout collected. The local config lists acme/sandbox
// (bitbucket) and nothing else, so an origin of a github.com repository is the
// unlisted case the gate exists for. Nothing here reaches a cloud: gateEarly
// asks before the first stage plans.
func gateRig(t *testing.T, door, origin, yaml, stdin string, o *initOptions, terminal bool) (*initEngine, *strings.Builder) {
	t.Helper()
	r := newInitRig(t)
	r.stateBucket()
	dir := repoCheckout(t, origin, yaml)
	t.Chdir(dir)
	if terminal {
		fakeTerminal(t)
	} else {
		stdinIsAPipe(t)
	}
	if o == nil {
		o = &initOptions{}
	}
	o.door = door
	out := &strings.Builder{}
	run := &initRun{o: o, w: out, in: bufio.NewReader(strings.NewReader(stdin)), cmd: NewRootCmd()}
	e := &initEngine{r: run, lc: &localcfg.Config{Name: "aurora", Repos: map[string]localcfg.Repo{
		"acme/sandbox": {Provider: "bitbucket", Workflows: []string{"web"}},
	}}}
	e.repo = newRepositoryStage(e)
	e.gateEarly(t.Context())
	return e, out
}

// stdinIsAPipe makes stdin not a terminal for this test: the reader a run gets
// from a shell pipeline or a script. It is set explicitly, because a rig this
// test built earlier may have left the faked terminal in place.
func stdinIsAPipe(t *testing.T) {
	t.Helper()
	old := stdinIsTerminal
	stdinIsTerminal = func(io.Reader) bool { return false }
	t.Cleanup(func() { stdinIsTerminal = old })
}

// gateCheckoutYAML is the fugaro.yaml a checkout the gate asks about carries,
// for the project these tests name.
func gateCheckoutYAML() string { return checkoutYAML("github", "api-key", "aurora", "") }

const gateRepo = "acme/hostile"

func gateOrigin() string { return "https://github.com/" + gateRepo + ".git" }

// TestSetupOnboardsTheCheckoutsRepositoryAtTheGate is Task W3.4's step, since
// T7: in a checkout whose repository the project's local config does not list
// yet, `fugaro setup` prints the gate's banner at the start of the converge,
// before any stage plans, and the person at the terminal is the whole of the
// answer. The wizard's own "Onboard <owner/name>?" question is not put: it is
// askConfirm's, whose [y/N] exists only under --ask, and setup refuses --ask —
// so nothing is typed, nothing is read, and the repository is opted in. A run
// that cannot ask prints nothing about the repository at all.
func TestSetupOnboardsTheCheckoutsRepositoryAtTheGate(t *testing.T) {
	e, out := gateRig(t, setupDoor.name, gateOrigin(), gateCheckoutYAML(), "no\n", nil, true)
	for _, want := range []string{
		"this checkout's repository is not one of the project's yet",
		"acme/hostile on host github.com",
		"checkout:",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the gate's banner lacks %q:\n%s", want, out)
		}
	}
	if e.repo.notOnboarding {
		t.Errorf("a waiting \"no\" changed the answer: the run is at the terminal and reads nothing (T7)\n%s", out)
	}
	if !e.authorized[gateRepo] {
		t.Errorf("the person at the terminal did not opt the repository in:\n%s", out)
	}

	// A run that cannot ask the question — --json, a pipe, or the update door —
	// prints nothing about the repository.
	for name, tc := range map[string]struct {
		door     string
		o        *initOptions
		terminal bool
	}{
		"--json":          {door: setupDoor.name, o: &initOptions{asJSON: true}, terminal: true},
		"a pipe":          {door: setupDoor.name, o: &initOptions{}},
		"the update door": {door: updateDoor.name, o: &initOptions{}, terminal: true},
	} {
		t.Run(name, func(t *testing.T) {
			_, out := gateRig(t, tc.door, gateOrigin(), gateCheckoutYAML(), "\n", tc.o, tc.terminal)
			if out.String() != "" {
				t.Errorf("a run that cannot ask printed about the repository:\n%s", out)
			}
		})
	}
}

// TestSetupConvergeOnboardsAtTheGate drives a whole converge in a checkout of a
// repository the project does not list (W3.4, T7). Since T7 there is no answer
// to give: the gate's banner is printed at the start of the converge, the
// person at the terminal is the whole of the confirmation, and the repository
// is opted in for every stage behind the gate — the secrets stage (7) and the
// plugin wiring (8), which write into the project and the checkout, see it
// authorized instead of asking for the owner/name again — and the repository
// stage (9) runs it. A run that read a line here would be a prompt nobody had
// to answer, which is what the policy removes.
func TestSetupConvergeOnboardsAtTheGate(t *testing.T) {
	releaseBuild(t, "0.2.0")
	r := newInitRig(t)
	r.stateBucket()
	t.Chdir(repoCheckout(t, githubOrigin, checkoutYAML("github", "oauth", initProjectName, "")))
	fakeTerminal(t)
	e := rigEngine(t, r, &initOptions{planOnly: true, githubAppID: "12345", door: setupDoor.name})
	var out syncBuf
	read := false
	spy := &firstReadSpy{Reader: strings.NewReader("no\n"), fn: func() { read = true }}
	e.r.cmd.SetIn(spy)
	e.r.in = bufio.NewReader(spy)
	e.r.w = &out
	_ = e.converge(t.Context())
	if !strings.Contains(out.String(), "this checkout's repository is not one of the project's yet") {
		t.Fatalf("the converge did not print the gate's banner:\n%s", out.String())
	}
	if read {
		t.Error("the gate read stdin: the person at the terminal is the whole of the answer (T7)")
	}
	if !e.authorized["acme/app"] {
		t.Errorf("the person at the terminal did not opt the repository in:\n%s", out.String())
	}
	if len(e.declined) != 0 {
		t.Errorf("the repository was declined: %v", e.declined)
	}
	if strings.Contains(out.String(), "Type acme/app") {
		t.Errorf("a stage behind the gate asked for the owner/name:\n%s", out.String())
	}
	for _, willAsk := range []string{
		"after you confirm the repository",       // the secrets stage
		"asks you to type the repository's name", // the plugin wiring
	} {
		if strings.Contains(out.String(), willAsk) {
			t.Errorf("a stage still means to ask for the repository (%q):\n%s", willAsk, out.String())
		}
	}
}

// TestSetupOutsideACheckoutSaysHowToEnrol: outside a checkout there is no
// repository to ask about, so the question is skipped and the run says in one
// line how to enrol one later, naming `fugaro setup` (W3.4, D5). The line is
// the run's own summary and not one of its steps: the gate prints nothing
// about it, and the same rule decides both (asksEnrolNote). A run that cannot
// ask — --json, a pipe — prints nothing: it was not asked for a repository,
// and a line about one is noise in a script's output. The update door is not
// the wizard and says nothing either.
func TestSetupOutsideACheckoutSaysHowToEnrol(t *testing.T) {
	old := selfCommand
	selfCommand = func() string { return "fugaro" }
	t.Cleanup(func() { selfCommand = old })
	for name, tc := range map[string]struct {
		o        *initOptions
		terminal bool
		want     bool
	}{
		"setup at a terminal": {o: &initOptions{door: setupDoor.name}, terminal: true, want: true},
		"--json":              {o: &initOptions{door: setupDoor.name, asJSON: true}, terminal: true},
		"a pipe":              {o: &initOptions{door: setupDoor.name}},
		"the update door":     {o: &initOptions{door: updateDoor.name}, terminal: true},
	} {
		t.Run(name, func(t *testing.T) {
			firstRunEnv(t) // outside any checkout
			if tc.terminal {
				fakeTerminal(t)
			}
			out := &strings.Builder{}
			run := &initRun{o: tc.o, w: out, in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd()}
			e := &initEngine{r: run, lc: &localcfg.Config{Name: "aurora"}}
			e.repo = newRepositoryStage(e)
			e.gateEarly(t.Context())
			if before := out.String(); before != "" {
				t.Errorf("the gate printed something before the steps about a repository it was not asked for:\n%s", before)
			}
			e.announceEnrolNote()
			line := strings.TrimSpace(out.String())
			if !tc.want {
				if line != "" {
					t.Errorf("the run said something about a repository it was not asked for:\n%s", out)
				}
				return
			}
			if line == "" {
				t.Fatal("a run outside a checkout says nothing about the repository it cannot onboard")
			}
			if strings.Contains(line, "\n") {
				t.Errorf("the run printed more than one line about it:\n%s", out)
			}
			if !strings.Contains(line, "fugaro setup") || !strings.Contains(line, "--repo") {
				t.Errorf("the line does not say how to enrol a repository later, naming fugaro setup:\n%s", out)
			}
		})
	}
}

// TestSetupRepoOnboardsAnUnlistedRepositoryAtTheTerminal: onboarding a
// repository the run was not told about is a step the run's own reader
// confirms, in the standalone --repo engine as in the converge (W5.1's flip,
// D12's answer of 2026-10-20) — and since T7 (docs/no-prompt-policy) that
// reader is the person at the terminal, with nothing typed: the run this test
// drove with --yes is the same one here, with no flag at all. The wizard's
// question does not stand in for it (a run that cannot ask never asks it), and
// what no flag gives is the origin whose identity is not the one it claims,
// which the next test pins.
func TestSetupRepoOnboardsAnUnlistedRepositoryAtTheTerminal(t *testing.T) {
	_, dir := hostileRepoRig(t, "https://github.com/acme/hostile.git")
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "setup", "--repo", "--github-app-id", "42", dir)
	all := out + errOut
	if strings.Contains(all, "is not one of project") {
		t.Errorf("the person at the terminal was refused at the gate:\n%s", all)
	}
	if strings.Contains(all, "type "+gateRepo+" at the prompt") {
		t.Errorf("the gate still asked for the owner/name to be typed:\n%s", all)
	}
	if strings.Contains(all, "Onboard "+gateRepo) {
		t.Errorf("the gate asked the wizard's question, which a run in a checkout does not:\n%s", all)
	}
	if strings.Contains(all, "--onboard-repo") {
		t.Errorf("the gate offered the opt-in flag for a step its own note covered:\n%s", all)
	}
	// Past the gate the engine runs as it always did and reads the state
	// bucket before it stops — that is what says the repository was let through.
	pastGate(t, err)
}

// TestSetupOnboardingIsASeparateAnswerFromTheProjectQuestion: the wizard asks
// two things, and neither answers the other. The project's creation is the
// wizard's own (setup.go's settleCreation, settled with the other first-run
// inputs); this one is the gate's question, asked at the start of the
// converge about the checkout's repository (W3.4, D5). A run whose answer here
// is no still carries the project answers it was given.
func TestSetupOnboardingIsASeparateAnswerFromTheProjectQuestion(t *testing.T) {
	e, out := gateRig(t, setupDoor.name, gateOrigin(), gateCheckoutYAML(), onboardAnswerNo+"\n",
		&initOptions{createProject: true, name: "aurora", cloud: cloudOptions{gcpProject: "proj-1234", region: defaultRegion}}, true)
	if strings.Contains(out.String(), "GCP project ID") {
		t.Errorf("the gate asked the project's question, which is the wizard's own:\n%s", out)
	}
	if !e.r.o.createProject || e.r.o.name != "aurora" || e.r.o.cloud.gcpProject != "proj-1234" {
		t.Errorf("the answer about the repository changed the project's answers: create %v name %q project %q",
			e.r.o.createProject, e.r.o.name, e.r.o.cloud.gcpProject)
	}
	// The reverse: the wizard's own question flow never asks this one. Its
	// rows are the first-run inputs, and a repository is not one of them — the
	// question needs a checkout, and the answer is asked where the checkout is
	// read.
	for _, q := range setupQuestions {
		if strings.Contains(strings.ToLower(q.label), "nboard") || strings.Contains(q.flag, "onboard") {
			t.Errorf("%s is the wizard's own table row, and onboarding the checkout's repository is the gate's question", q.label)
		}
	}
}

// TestRepoGateJudgesAnAgentByThePublishedDocument: in a coding agent's session
// the repositories the gate knows are the owner's published ones, so a
// repository only the agent's own file lists is refused as unlisted.
func TestRepoGateJudgesAnAgentByThePublishedDocument(t *testing.T) {
	r, dir := hostileRepoRig(t, "https://github.com/acme/hostile.git")
	fakeTerminal(t)
	t.Setenv("CLAUDECODE", "1")
	published, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(b), "  acme/sandbox:", "  acme/hostile: { provider: github, base_branch: main, workflows: [web] }\n  acme/sandbox:", 1)
	if edited == string(b) {
		t.Fatal("the rig's config has no repos entry to edit")
	}
	if err := os.WriteFile(r.cfg, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	old := agentViewRead
	agentViewRead = func(context.Context, *localcfg.Config) (*localcfg.Config, int64, []byte, bool, error) {
		return published, 1, nil, true, nil
	}
	t.Cleanup(func() { agentViewRead = old })
	_, _, err = executeStdin(t, "", "setup", "--repo", "--github-app-id", "42", dir)
	if err == nil || !strings.Contains(ErrorText(err), "needs your own opt-in") {
		t.Fatalf("an agent-edited repos entry passed the gate: %v", err)
	}
	noCloudTouched(t, r, "agent-edited file")
}
