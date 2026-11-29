package creds

import (
	"reflect"
	"slices"
	"testing"
)

// TestASelectionReachesTheCascadeStateAndNoAuthRecord pins the scope contract
// (C1's rule 2, docs/workspace-service/contract-scope.md): a selection reads the
// cascade's shared state — six methods — and no per-repository auth record is
// among them. A repository's auth is its own configuration and not state a call
// is served out of (D2070 (a)), and in a workspace-mode process (D2980) the
// state handle is the WORKSPACE's database, where a repository's own record is
// not written: a reader able to reach one through the state would answer out of
// the wrong database.
//
// Mutation (run, restore): add a RepoAuth method to creds.CascadeState.
func TestASelectionReachesTheCascadeStateAndNoAuthRecord(t *testing.T) {
	state := reflect.TypeOf((*CascadeState)(nil)).Elem()
	want := []string{"Current", "Leases", "Marks", "RoundRobin", "SetPlacement", "UpdateMark"}
	if got := methodNames(state); !slices.Equal(got, want) {
		t.Errorf("creds.CascadeState's methods are %v, want %v: these six are what a selection reads and writes, and the list IS the contract — a method beside them is a reader a selection can reach", got, want)
	}
	if _, ok := state.MethodByName("RepoAuth"); ok {
		t.Error("creds.CascadeState carries RepoAuth: a repository's auth record is its own configuration and not the state a call is served out of (D2070 (a)), and a workspace's state store is over its own database, so a selection able to reach the record through its state would answer it out of the wrong one")
	}

	sel := reflect.TypeOf(Selector{})
	f, ok := sel.FieldByName("Store")
	if !ok {
		t.Fatal("creds.Selector has no Store field: the cascade's state is where a selection reads every mark, lease and placement from (select.go)")
	}
	if f.Type != state {
		t.Errorf("creds.Selector.Store is %v, want creds.CascadeState (%v): a selection reads the six methods above and nothing else (docs/workspace-service/contract-scope.md, rule 2)", f.Type, state)
	}
}

// methodNames is the method set of one interface in the order reflect presents
// it, which is lexicographic for an interface type: the two lists above are
// therefore compared in one order, and a reader can check them against the
// declarations without sorting anything by hand.
func methodNames(t reflect.Type) []string {
	names := make([]string, 0, t.NumMethod())
	for i := 0; i < t.NumMethod(); i++ {
		names = append(names, t.Method(i).Name)
	}
	return names
}
