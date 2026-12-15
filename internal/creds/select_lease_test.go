package creds

import (
	"errors"
	"testing"
	"time"
)

func exhaustedBy(t *testing.T, st *fakeStore, cs ...Credential) *ExhaustedUntil {
	t.Helper()
	_, _, err := selector(st, noWindow()).Select(ctx, run, cs)
	var eu *ExhaustedUntil
	if !errors.As(err, &eu) {
		t.Fatalf("selection = %v; want an ExhaustedUntil", err)
	}
	return eu
}

func TestLeaseOnlyWaitIsReported(t *testing.T) {
	st := newFakeStore()
	st.setLease(Run{Slug: run.Slug, ID: "other"}, Lease{Credential: a1.Name, Until: now.Add(10 * time.Minute)})
	eu := exhaustedBy(t, st, a1)
	if !eu.LeaseOnly {
		t.Fatal("a credential held by a lease alone is not reported LeaseOnly")
	}

	// A usage-limit wait is not a lease wait, and carries no holders.
	st = newFakeStore()
	st.setMark(a1.Name, Mark{State: StateExhausted, Since: now, Until: now.Add(time.Hour)})
	eu = exhaustedBy(t, st, a1)
	if eu.LeaseOnly || eu.Holders != nil {
		t.Fatalf("a mark-only wait = LeaseOnly %v, Holders %v; want the zero values", eu.LeaseOnly, eu.Holders)
	}
}

func TestMarkAndLeaseIsNotLeaseOnly(t *testing.T) {
	st := newFakeStore()
	st.setMark(a1.Name, Mark{State: StateExhausted, Since: now, Until: now.Add(time.Hour)})
	st.setLease(Run{Slug: run.Slug, ID: "other"}, Lease{Credential: a1.Name, Until: now.Add(10 * time.Minute)})
	eu := exhaustedBy(t, st, a1)
	if eu.LeaseOnly || eu.Holders != nil {
		t.Fatalf("a mark and a lease = LeaseOnly %v, Holders %v; want the zero values", eu.LeaseOnly, eu.Holders)
	}
}

func TestHoldersNamedForTheEarliestCredential(t *testing.T) {
	st := newFakeStore()
	st.setLease(Run{Slug: run.Slug, ID: "late"}, Lease{Credential: a2.Name, Until: now.Add(30 * time.Minute)})
	st.setLease(Run{Slug: run.Slug, ID: "soon"}, Lease{Credential: a1.Name, Until: now.Add(5 * time.Minute)})
	st.setLease(run, Lease{Credential: a1.Name, Until: now.Add(time.Minute)})
	st.setLease(Run{Slug: run.Slug, ID: "lapsed"}, Lease{Credential: a1.Name, Until: now.Add(-time.Minute)})
	eu := exhaustedBy(t, st, a1, a2)
	if !eu.LeaseOnly || eu.Earliest != a1.Name {
		t.Fatalf("answer = %+v; want LeaseOnly on %s", eu, a1.Name)
	}
	if len(eu.Holders) != 1 || eu.Holders[0].Run != "soon" || eu.Holders[0].Slug != run.Slug {
		t.Fatalf("Holders = %+v; want only run soon's lease on %s", eu.Holders, a1.Name)
	}
}

func TestPoolRuleAnswerCarriesTheLeaseFields(t *testing.T) {
	st := newFakeStore()
	st.setLease(Run{Slug: run.Slug, ID: "soon"}, Lease{Credential: a1.Name, Until: now.Add(5 * time.Minute)})
	_, _, err := picker(st, noWindow()).PickInPool(ctx, ref("ordered"), run, []Credential{a1})
	var eu *ExhaustedUntil
	if !errors.As(err, &eu) || !eu.LeaseOnly || len(eu.Holders) != 1 || eu.Holders[0].Run != "soon" {
		t.Fatalf("pool answer = %v; want a lease-only wait naming run soon", err)
	}
}

func TestReleaseLeaseDropsOnlyThatRunsLease(t *testing.T) {
	db := newFakeDB()
	st := &RTDBStore{DB: db}
	a := Run{Slug: run.Slug, ID: "run-a"}
	b := Run{Slug: run.Slug, ID: "run-b"}
	for _, r := range []Run{a, b} {
		if err := st.SetPlacement(ctx, r, a1.Name, Lease{Credential: a1.Name, Until: now.Add(time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.ReleaseLease(ctx, a); err != nil {
		t.Fatal(err)
	}
	leases, err := st.Leases(ctx, now)
	if err != nil || len(leases) != 1 || leases[0].Run != b.ID {
		t.Fatalf("leases = %+v, %v; want only run-b's", leases, err)
	}
	if name, found, err := st.Current(ctx, a); err != nil || !found || name != a1.Name {
		t.Fatalf("run-a's placement = %q %v %v; want it kept: only the lease is released", name, found, err)
	}
}
