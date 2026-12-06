package runner

import (
	"slices"
	"strings"
	"testing"

	jobfence "github.com/dimipaun/fugaro/internal/fence"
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
