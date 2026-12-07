package runner

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	jobfence "github.com/dimipaun/fugaro/internal/fence"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/procgroup"
)

// TestMiseFenceKeepsTheRunsNetwork is the runner's half of the fix for the
// sandbox's clone runs of 2026-12-06, which ended infra_error at bootstrap on
//
//	mise install failed (exit 1) for mise.toml: mise ERROR Failed to install
//	core:node@24: error sending request: client error (Connect): dns error:
//	error resolving DNS: failed to lookup address information: Temporary
//	failure in name resolution
//
// each within a second, three times, with provision's one retry failing again a
// tenth of a second later. mise install runs under miseFence, and miseFence is
// the run's namespaces minus the network one: the fence takes away the route
// mise's own resolver sits behind, because a GCP container's resolver is the
// metadata server at 169.254.169.254 and a fence's network namespace has no
// route at all (isolation.go). Nothing else is given back — the PID namespace
// and the fresh /proc stay, so the runner's environment is as unreadable from
// mise as from every other repository-controlled process — and no services of
// mise's own are started in the run's network, which the entry refuses.
//
// The measured half is internal/fence's
// TestTheFenceKeepsTheCallersNetworkWhenAsked: a child started under this very
// argv is in the caller's network namespace and in a PID namespace of its own.
func TestMiseFenceKeepsTheRunsNetwork(t *testing.T) {
	IsolationOff = false
	defer func() { IsolationOff = true }()
	r := &run{d: Deps{Env: []string{ServicesEnv + "=postgres redis"}}}

	got := r.miseFence()
	want := jobfence.Argv(jobfence.Options{KeepNetwork: true})
	if !slices.Equal(got, want) {
		t.Fatalf("miseFence() = %v, want %v", got, want)
	}
	// -Urpf: the user, PID and mount namespaces, and the caller's network.
	// -n is what puts a network namespace of its own in front of the resolver,
	// and an empty route table is what mise's first lookup dies on.
	if len(got) < 2 || got[1] != "-Urpf" {
		t.Fatalf("miseFence() = %v, want the namespaces of a fence with its own network left alone", got)
	}
	for _, ns := range []string{"U", "r", "p", "f"} {
		if !strings.Contains(got[1], ns) {
			t.Errorf("miseFence() = %v, want %s kept: only the network namespace is given back", got, ns)
		}
	}
	if !slices.Contains(got, "--mount-proc") {
		t.Errorf("miseFence() = %v, want --mount-proc: a /proc of its own is what hides the runner's environment", got)
	}
	// No services of its own: this network already carries the runner's.
	if slices.Contains(got, "--services") {
		t.Errorf("miseFence() = %v, want no --services: this fence shares the namespace the runner's services listen in", got)
	}
	// And it is not the fence every other process of the run gets: the two
	// differ by the network namespace alone, which is the whole of the change.
	child := r.childFence()
	if len(child) < 2 || !strings.Contains(child[1], "n") {
		t.Errorf("childFence() = %v, want the network cut for every process that has no download to make", child)
	}
	if !slices.Contains(child, "--services") {
		t.Errorf("childFence() = %v, want the entry's services, which a namespace of its own needs started in it", child)
	}
}

// TestMiseFenceIsNilWhenNotIsolated: a local run has no job identity to lose
// and no fence at all — mise included (D149's shape, `fugaro exec`), and the
// packages whose tests run a runner end to end turn isolation off the same way.
func TestMiseFenceIsNilWhenNotIsolated(t *testing.T) {
	IsolationOff = false
	defer func() { IsolationOff = true }()
	if got := (&run{d: Deps{Local: true}}).miseFence(); got != nil {
		t.Errorf("miseFence() on a local run = %v, want none", got)
	}
	IsolationOff = true
	if got := (&run{}).miseFence(); got != nil {
		t.Errorf("miseFence() with isolation off = %v, want none", got)
	}
}

// TestMiseCallsRunUnderMiseFence is the spawn sites' own half: miseFence() can
// be right while the two calls hand something else to procgroup, so what
// `mise install` and the `mise ls` that follows it are actually started with is
// read back here (miseRun) and pinned — the fence that keeps the run's network,
// and the scrubbed environment provisioning builds (a FUGARO_ prefix rule, so
// no credential Fugaro has today or adds later reaches repository-chosen code).
//
// Mutation (run, restore): put `r.childFence()` back at runMise — the fence
// assertion fails, and the run loses the network its download needs; hand the
// spawn site r.d.Env instead of provisionEnv's — the credential assertions
// fail.
func TestMiseCallsRunUnderMiseFence(t *testing.T) {
	IsolationOff = false
	defer func() { IsolationOff = true }()
	work := t.TempDir()
	r := &run{
		d: Deps{
			WorkDir: work,
			Log:     NewLogger(io.Discard),
			Env: []string{
				"PATH=/usr/bin:/bin",
				"HOME=" + work,
				"ANTHROPIC_API_KEY=model-secret",
				"FUGARO_PROVIDER_KEY_OPENROUTER=provider-secret",
				"FUGARO_GIT_TOKEN=derived-git-secret",
				"GH_TOKEN=planted-gh-secret",
				"GITHUB_TOKEN=job-environment-token",
			},
		},
		providerKind: gitprov.KindGitHub,
		auth:         gitprov.GitAuth{Token: "run-git-token"},
	}
	var calls []procgroup.Cmd
	miseRun = func(_ context.Context, c procgroup.Cmd) (int, error) {
		calls = append(calls, c)
		return 0, nil
	}
	defer func() { miseRun = procgroup.Run }()

	if err := r.miseInstall(context.Background(), []string{"mise.toml"}); err != nil {
		t.Fatalf("miseInstall = %v, want the recorded calls to be a success", err)
	}
	if len(calls) != 2 {
		t.Fatalf("%d mise call(s), want the install and the check that follows it", len(calls))
	}
	for i, want := range [][]string{{"install"}, {"ls", "--current", "--missing"}} {
		if !slices.Equal(calls[i].Args, want) {
			t.Errorf("mise call %d args = %v, want %v", i, calls[i].Args, want)
		}
		if calls[i].Dir != work {
			t.Errorf("mise call %d dir = %q, want the checkout %q", i, calls[i].Dir, work)
		}
		if !slices.Equal(calls[i].Fence, r.miseFence()) {
			t.Errorf("mise call %d fence = %v, want miseFence() = %v: mise install downloads, and a fence of its own has no route to resolve over", i, calls[i].Fence, r.miseFence())
		}
		if slices.Equal(calls[i].Fence, r.childFence()) {
			t.Errorf("mise call %d carries the fence every other repository-controlled process gets: its network namespace reaches no resolver", i)
		}
		if calls[i].Env == nil {
			t.Fatalf("mise call %d was handed the runner's own environment", i)
		}
		env := map[string]string{}
		for _, kv := range calls[i].Env {
			k, v, _ := strings.Cut(kv, "=")
			env[k] = v
		}
		for _, k := range []string{"PATH", "HOME"} {
			if env[k] == "" {
				t.Errorf("mise call %d's environment has no %s, which a tool's install script needs", i, k)
			}
		}
		for _, k := range []string{"ANTHROPIC_API_KEY", "FUGARO_PROVIDER_KEY_OPENROUTER", "FUGARO_GIT_TOKEN", "GH_TOKEN"} {
			if _, ok := env[k]; ok {
				t.Errorf("mise call %d sees %s", i, k)
			}
		}
		for k := range env {
			if strings.HasPrefix(k, "FUGARO_") {
				t.Errorf("mise call %d sees Fugaro's own %s", i, k)
			}
		}
		if got := env["GITHUB_TOKEN"]; got != r.auth.Token {
			t.Errorf("mise call %d's GITHUB_TOKEN = %q, want the run's git token", i, got)
		}
	}
}
