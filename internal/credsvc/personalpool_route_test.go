package credsvc

// PL9's service half: the route a person's OWN pool in a project is written and
// read through (personalpool_route.go).
//
// The claim this file exists for is the one no database rule can hold (F61): the
// pool's members and rule are keyed on the subject the service VERIFIED, so a
// member of the project cannot write another person's pool, cannot put a token
// in one, and cannot name a container that is not their own. The record carries
// names and never a value (F19).
//
// Everything here is hermetic in the launcherpool tests' sense: the store is the
// fake Realtime Database over the same rtdb client the service uses, and every
// string is a NAME.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/secretname"
)

// personalPost posts one call of either personal-pool route as the launcher,
// with no run identity (both routes are the launcher class's).
func personalPost(t *testing.T, f *lpFixture, path, body string, mutate ...func(*http.Request)) (*http.Response, []byte) {
	t.Helper()
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.launcherToken()) }
	resp := f.postWith(t, f.http.Client(), path, body, "", "", "",
		append([]func(*http.Request){bearer}, mutate...)...)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading the answer: %v", err)
	}
	return resp, raw
}

// personalRecord reads a principal's pool straight out of the store, which is
// what "nothing was written" is judged by.
func personalRecord(t *testing.T, f *lpFixture, principal routing.Principal, pool string) (PersonalPoolRecord, bool) {
	t.Helper()
	rec, found, err := readPersonalPool(context.Background(), f.dbs, principal, pool)
	if err != nil {
		t.Fatalf("reading the fixture's store: %v", err)
	}
	return rec, found
}

// wantLine holds ONE act of the personal-pool routes to having written exactly
// one line, with the verified caller and the route's own purpose, and with no
// credential, run, repository or job — the shape a credentialless purpose's line
// has. It is wantDesignationLine with the caller as a parameter, because this
// route is answered for two different people in one test.
func wantLine(t *testing.T, s *lpFixture, before int, status, caller string) {
	t.Helper()
	lines := lpAudit(t, s)
	if len(lines) != before+1 {
		t.Fatalf("the route has written %d audit lines, want exactly one more than the %d before it", len(lines), before)
	}
	line := lines[before]
	if line["purpose"] != PurposePoolDesignate || line["status"] != status {
		t.Errorf("the line is %v/%v, want %q/%q", line["purpose"], line["status"], PurposePoolDesignate, status)
	}
	if line["caller"] != caller {
		t.Errorf("the line's caller is %v, want the verified address %q", line["caller"], caller)
	}
	for _, field := range []string{"credential", "tier", "run", "repository", "job"} {
		if got := line[field]; got != "" {
			t.Errorf("the line carries %s = %v, want none: a personal pool touches no credential and no run", field, got)
		}
	}
}

// TestAPersonalPoolServesItsOwnersRun is PL9's interface: the record a person
// writes is a pool the serving lookup and the designation route RESOLVE, so the
// runs that person launches may be served from it. The pool is designated like
// any other; the lookup answers it with the rule the record carries and its
// members as the containers they name; and another person and a service account
// are answered none, because the store is keyed on the subject the service
// verified (R9, R26, D2976).
func TestAPersonalPoolServesItsOwnersRun(t *testing.T) {
	s := newLauncherPools(t, true, lpPools()...)
	const mine = "mine-pool-of-my-own"
	before := len(lpAudit(t, s))
	resp, body := personalPost(t, s, PersonalPoolPath,
		mustBody(t, PersonalPoolRequest{Pool: mine, Rule: "ordered", Members: []string{testPoolCredential}}))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the honest declare is %d, want it written: %s", resp.StatusCode, body)
	}
	wantDesignationLine(t, s, before, StatusOK)

	// The person's own designation names it: the pool is not the project's
	// published block, so the route reads the caller's own store for it.
	before = len(lpAudit(t, s))
	resp, body = s.lpDesignate(t, mustBody(t, PoolDesignateRequest{Pool: mine}))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("designating a pool of one's own is %d, want it written: %s", resp.StatusCode, body)
	}
	wantDesignationLine(t, s, before, StatusOK)

	container, err := secretname.User(lpLauncher().ID, testPoolCredential)
	if err != nil {
		t.Fatalf("the fixture's own container name: %v", err)
	}
	lookup := launcherPools{s: s.server}
	ref, found, err := lookup.LauncherPool(context.Background(), lpLauncher(), "")
	if err != nil || !found {
		t.Fatalf("the lookup answered (%+v, %v, %v), want the person's own pool", ref, found, err)
	}
	if ref.Pool != mine || ref.Rule != routing.RuleOrdered || ref.Project != testProject || ref.Principal != lpLauncher() {
		t.Errorf("the reference is %+v, want the recorded pool, its resolved rule and the project", ref)
	}

	// And it is SERVED: the chain's launcher-pool source is the person's own
	// pool, its rule is the one the record carries, and the member it serves with
	// is the container the name in the record builds for that subject.
	w := s.walk(t, callBody("pool-mine"), lpBinding(lpLauncher(), lpCoverage(), ""))
	step, kept := lpStep(w)
	if !kept {
		t.Fatalf("the chain dropped the person's own pool, want the call served from %q", mine)
	}
	if step.name.Name != mine || step.pool.Rule != routing.RuleOrdered {
		t.Errorf("the source resolved to %+v, want %q and the rule the record carries", step.pool, mine)
	}
	if got := w.picked(t); got.Name != container || got.Tier != creds.TierA {
		t.Errorf("the call was served by %+v, want the caller's own container %q at tier a", got, container)
	}

	// Another person naming the same pool is answered none: the read is keyed on
	// the subject the service verified, so one person's pool is not another's.
	other, otherFound, err := lookup.LauncherPool(context.Background(), lpOtherLauncher(), mine)
	if err != nil || otherFound {
		t.Errorf("another person's lookup answered (%+v, %v, %v), want none: a personal pool is its owner's alone", other, otherFound, err)
	}
	// And a service account's runs draw on the project's pools, never on one of
	// these (D2976, D3181).
	sa, saFound, err := lookup.LauncherPool(context.Background(), saPrincipal(), mine)
	if err != nil || saFound {
		t.Errorf("a service account's lookup answered (%+v, %v, %v), want none", sa, saFound, err)
	}
}

// TestAPersonalPoolCannotShadowAPublishedName pins the boundary between the two
// stores: a personal pool whose name the published block ALSO holds is not
// served. The block's pool of that name is another launcher's, so the lookup
// refuses it (D3176) — and it must not fall through to the store for it, because
// the chain re-reads the published block by NAME and would serve that other
// pool's members instead of the person's own container.
func TestAPersonalPoolCannotShadowAPublishedName(t *testing.T) {
	s := newLauncherPools(t, true, lpPools()...)
	// lpOtherPool is the other person's published pool, and the store holds a
	// pool of this launcher's under the same name — a record a service of the
	// release behind could have written, because the declare route refuses the
	// name today (TestAPersonalPoolCannotShadowACraftPool pins that refusal).
	rec := PersonalPoolRecord{
		Principal: lpLauncher(),
		Project:   testProject,
		Pool:      lpOtherPool,
		Rule:      routing.RuleFailover,
		Members:   []string{testPoolCredential},
	}
	if err := writePersonalPool(context.Background(), s.dbs, rec); err != nil {
		t.Fatalf("writing the fixture's own record: %v", err)
	}
	lookup := launcherPools{s: s.server}
	ref, found, err := lookup.LauncherPool(context.Background(), lpLauncher(), lpOtherPool)
	if err != nil || found {
		t.Fatalf("the lookup answered (%+v, %v, %v), want none: the published pool of that name is not this launcher's", ref, found, err)
	}
	// And a designation of it is refused for the same reason: the route reads
	// the block before the store.
	if resp, body := s.lpDesignate(t, mustBody(t, PoolDesignateRequest{Pool: lpOtherPool})); resp.StatusCode == http.StatusOK {
		t.Errorf("a designation of another person's pool was written: %s", body)
	}
	// The run that names it with --pool falls back rather than being served that
	// pool's member.
	wantFallback(t, s.walk(t, callBody("pool-shadow"), lpBinding(lpLauncher(), lpCoverage(), lpOtherPool)))
}

// TestAPersonalPoolMemberIsNotABundleEntryOfItsName is the boundary between a
// member and the bundle. A personal pool's member is a container of its owner's
// own, and the name it holds may be the bare name of a credential the PROJECT's
// bundle carries — the fixture's own `team-token` is one. R6's fall would serve
// that entry for a member whose container is not there, which is another
// credential entirely, so the candidate says it is a container
// (creds.Credential.Container) and the read refuses instead.
func TestAPersonalPoolMemberIsNotABundleEntryOfItsName(t *testing.T) {
	ctx := context.Background()
	container, err := secretname.User(lpLauncher().ID, testPoolCredential)
	if err != nil {
		t.Fatalf("the fixture's own container name: %v", err)
	}
	absent, err := secretname.User(lpLauncher().ID, testSecondPoolCredential)
	if err != nil {
		t.Fatalf("the fixture's second container name: %v", err)
	}
	value := fakeCred(t, "member")
	s := newLauncherPools(t, true, lpPools()...).withContainers(t, map[string]string{container: value})
	b, err := s.server.cfg.Bundles.Load(ctx)
	if err != nil {
		t.Fatalf("loading the fixture's bundle: %v", err)
	}
	// Both bare names really are bundle credentials: without them this test
	// could pass on a document that had nothing to fall back to.
	for _, name := range []string{testPoolCredential, testSecondPoolCredential} {
		if _, ok := entryFor(b, creds.Credential{Name: name, Tier: creds.TierA}); !ok {
			t.Fatalf("the fixture's bundle holds no %q, so the fall this test is about is not reachable", name)
		}
	}

	// A member whose container is there is served from it, at the tier the
	// person's own token is served at.
	e, ok, err := s.server.resolveEntry(ctx, b, creds.Credential{Name: container, Tier: creds.TierA, Container: true})
	if err != nil || !ok {
		t.Fatalf("the member's read answered (%v, %v), want the container's own value", ok, err)
	}
	if e.Value() != value || e.Tier != creds.TierA {
		t.Errorf("the member was served by %+v, want %q at tier a", e, value)
	}

	// A member whose container is NOT there is refused, and it is not the
	// bundle's entry of that name: the same name WITHOUT the mark is exactly
	// what falls to it (R6, unchanged), which is what makes the difference a
	// fact rather than the absence of a fall.
	if _, ok, err := s.server.resolveEntry(ctx, b, creds.Credential{Name: absent, Tier: creds.TierA, Container: true}); !errors.Is(err, ErrPersonalTokenAbsent) {
		t.Errorf("a member whose container is not there answered (%v, %v), want ErrPersonalTokenAbsent: the bundle holds a credential of that bare name", ok, err)
	}
	if _, ok, err := s.server.resolveEntry(ctx, b, creds.Credential{Name: absent, Tier: creds.TierA}); err != nil || !ok {
		t.Errorf("the same name without the mark answered (%v, %v), want R6's fall to the bundle's entry — that fall is what the mark refuses", ok, err)
	}
}

// TestAPersonalPoolCannotShadowACraftPool pins the other half of the boundary
// the lookup keeps: a name the node holds in `craft_pools` ALONE. The lookup
// resolves a launcher's pool against `model_routing.pools`, and the CHAIN
// resolves a named pool against `craft_pools` (planSource's namedPool) — so a
// guard that asked only the first block would let a personal pool of that name
// through, and the chain would then serve the published pool's members to a
// person who is not its principal. A record written by a service of the release
// behind is what the store holds here; the declare route refuses the name today
// as well.
func TestAPersonalPoolCannotShadowACraftPool(t *testing.T) {
	s := newLauncherPools(t, true, lpPools()...)
	s.withCraftPool(t, lpPool(lpCraftOnlyPool, testOtherLauncherAccount,
		lpPoolPrincipal(routing.PrincipalPerson, testOtherLauncherSub), testPoolCredential, testSecondPoolCredential))
	rec := PersonalPoolRecord{
		Principal: lpLauncher(),
		Project:   testProject,
		Pool:      lpCraftOnlyPool,
		Rule:      routing.RuleFailover,
		Members:   []string{testPoolCredential},
	}
	if err := writePersonalPool(context.Background(), s.dbs, rec); err != nil {
		t.Fatalf("writing the fixture's own record: %v", err)
	}

	lookup := launcherPools{s: s.server}
	ref, found, err := lookup.LauncherPool(context.Background(), lpLauncher(), lpCraftOnlyPool)
	if err != nil || found {
		t.Fatalf("the lookup answered (%+v, %v, %v), want none: the node's craft pool of that name is not this launcher's", ref, found, err)
	}
	// The run that names it falls back rather than being served that pool's
	// members, which is what the chain's own read of `craft_pools` would do.
	wantFallback(t, s.walk(t, callBody("pool-craft"), lpBinding(lpLauncher(), lpCoverage(), lpCraftOnlyPool)))

	before := len(lpAudit(t, s))
	resp, body := personalPost(t, s, PersonalPoolPath,
		mustBody(t, PersonalPoolRequest{Pool: lpCraftOnlyPool, Members: []string{testPoolCredential}}))
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("declaring a pool under a name the node publishes was served: %s", body)
	}
	if e := refusal(t, resp.StatusCode, body); !strings.Contains(e.Message, personalPoolPublishedName) {
		t.Errorf("the refusal %q does not say %q", e.Message, personalPoolPublishedName)
	}
	wantDesignationLine(t, s, before, ErrorRequestRefused)
}

// TestAPersonalPoolIsKeyedOnTheVerifiedSubject is PL9's service half: the pool a
// person declares is written under the subject the service verified, its members
// are the names of containers of their OWN (a name outside the grammar a
// container carries is refused), and another person's call of the same pool's
// name is another record — the first one untouched. Every refusal here is after
// the caller was verified, so each owes exactly one audit line and no value.
func TestAPersonalPoolIsKeyedOnTheVerifiedSubject(t *testing.T) {
	s := newLauncherPools(t, true, lpPools()...)
	const mine = "mine-pool-of-my-own"

	t.Run("the caller's own pool is written and read back", func(t *testing.T) {
		before := len(lpAudit(t, s))
		resp, body := personalPost(t, s, PersonalPoolPath,
			mustBody(t, PersonalPoolRequest{Pool: mine, Rule: "ordered", Members: []string{testPoolCredential, testSecondPoolCredential}}))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the honest declare is %d, want it written: %s", resp.StatusCode, body)
		}
		if got := resp.Header.Get("Cache-Control"); got != "no-store" {
			t.Errorf("Cache-Control = %q, want no-store: the answer is the caller's own state", got)
		}
		var rec PersonalPoolRecord
		if err := json.Unmarshal(body, &rec); err != nil {
			t.Fatalf("the answer is not a personal pool: %v (%s)", err, body)
		}
		want := PersonalPoolRecord{
			Principal: lpLauncher(),
			Project:   testProject,
			Pool:      mine,
			Rule:      routing.RuleOrdered,
			Members:   []string{testPoolCredential, testSecondPoolCredential},
		}
		if rec.Principal != want.Principal || rec.Project != want.Project || rec.Pool != want.Pool ||
			rec.Rule != want.Rule || strings.Join(rec.Members, ",") != strings.Join(want.Members, ",") {
			t.Errorf("the answer is %+v, want %+v", rec, want)
		}
		// The record is keyed on the caller's SUBJECT and holds the project the
		// service derived, never anything the request said.
		back, found := personalRecord(t, s, lpLauncher(), mine)
		if !found || back.Principal != lpLauncher() || back.Pool != mine {
			t.Errorf("the store holds (%+v, %v), want the record the answer named", back, found)
		}
		wantDesignationLine(t, s, before, StatusOK)

		before = len(lpAudit(t, s))
		resp, body = personalPost(t, s, PersonalPoolGetPath, mustBody(t, PersonalPoolGetRequest{Pool: mine}))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the read is %d, want the record: %s", resp.StatusCode, body)
		}
		var got PersonalPoolRecord
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatalf("the read's answer is not a personal pool: %v", err)
		}
		if got.Principal != lpLauncher() || got.Pool != mine {
			t.Errorf("the read answered %+v, want the caller's own record", got)
		}
		wantDesignationLine(t, s, before, StatusOK)
	})

	t.Run("another person's pool of the same name is another record", func(t *testing.T) {
		before := len(lpAudit(t, s))
		resp, body := personalPost(t, s, PersonalPoolPath,
			mustBody(t, PersonalPoolRequest{Pool: mine, Members: []string{testPoolCredential}}),
			func(r *http.Request) {
				r.Header.Set("Authorization", "Bearer "+s.launcherToken(func(c map[string]any) {
					c["sub"], c["email"] = testOtherLauncherSub, testOtherLauncherAccount
				}))
			})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the second person's declare is %d, want it written: %s", resp.StatusCode, body)
		}
		var rec PersonalPoolRecord
		if err := json.Unmarshal(body, &rec); err != nil {
			t.Fatalf("the answer is not a personal pool: %v", err)
		}
		if rec.Principal != lpOtherLauncher() {
			t.Errorf("the answer's principal is %+v, want the caller the service verified", rec.Principal)
		}
		if other, found := personalRecord(t, s, lpOtherLauncher(), mine); !found || other.Principal != lpOtherLauncher() {
			t.Errorf("the second person's pool is (%+v, %v), want their own record", other, found)
		}
		// The first person's pool is exactly what it was: one name, two nodes.
		if first, found := personalRecord(t, s, lpLauncher(), mine); !found ||
			strings.Join(first.Members, ",") != testPoolCredential+","+testSecondPoolCredential {
			t.Errorf("the first person's pool is (%+v, %v), want it untouched", first, found)
		}
		// The line is the OTHER caller's: an act is recorded under the identity
		// the service verified, which is what makes the two records two.
		wantLine(t, s, before, StatusOK, testOtherLauncherAccount)
	})

	refusals := []struct {
		name string
		path string
		body string
		says string
	}{
		{"a member that is not a container's name", PersonalPoolPath,
			mustBody(t, PersonalPoolRequest{Pool: mine, Members: []string{"Not_A_Member"}}), personalPoolMemberForeign},
		{"a member listed twice", PersonalPoolPath,
			mustBody(t, PersonalPoolRequest{Pool: mine, Members: []string{"one", "one"}}), "listed twice"},
		{"a rule this release does not serve", PersonalPoolPath,
			mustBody(t, PersonalPoolRequest{Pool: mine, Rule: "sideways"}), "names no rule this release serves pools by"},
		{"a body naming a principal", PersonalPoolPath,
			`{"pool":"` + mine + `","principal":"` + testOtherLauncherSub + `"}`,
			"the principal is the one the service verified"},
		{"a pool that is not a name", PersonalPoolPath, `{"pool":"a b c"}`, "the call names no pool"},
		{"a pool the caller has not declared", PersonalPoolGetPath,
			mustBody(t, PersonalPoolGetRequest{Pool: "never-declared"}), personalPoolNoSuchPool},
	}
	for _, tc := range refusals {
		t.Run(tc.name, func(t *testing.T) {
			before := len(lpAudit(t, s))
			held, was := personalRecord(t, s, lpLauncher(), mine)
			resp, body := personalPost(t, s, tc.path, tc.body)
			if resp.StatusCode == http.StatusOK {
				t.Fatalf("the call was served: %d %s", resp.StatusCode, body)
			}
			if e := refusal(t, resp.StatusCode, body); e.Error != ErrorRequestRefused {
				t.Errorf("the refusal's type is %q, want %q", e.Error, ErrorRequestRefused)
			} else if !strings.Contains(e.Message, tc.says) {
				t.Errorf("the refusal %q does not say %q", e.Message, tc.says)
			}
			wantDesignationLine(t, s, before, ErrorRequestRefused)
			if got, found := personalRecord(t, s, lpLauncher(), mine); found != was || got.Pool != held.Pool {
				t.Errorf("the store holds (%+v, %v), want the record before the refusal (%+v, %v)", got, found, held, was)
			}
		})
	}

	t.Run("a call presenting a run identity", func(t *testing.T) {
		before := len(lpAudit(t, s))
		resp, body := personalPost(t, s, PersonalPoolPath, mustBody(t, PersonalPoolRequest{Pool: mine}),
			func(r *http.Request) { r.Header.Set(HeaderRunIdentity, s.runToken()) })
		if resp.StatusCode == http.StatusOK {
			t.Fatalf("a call presenting a run identity was served: %d %s", resp.StatusCode, body)
		}
		if e := refusal(t, resp.StatusCode, body); e.Error != ErrorRequestRefused {
			t.Errorf("the refusal's type is %q, want %q", e.Error, ErrorRequestRefused)
		} else if !strings.Contains(e.Message, personalPoolNoRunIdentity) {
			t.Errorf("the refusal %q does not say %q", e.Message, personalPoolNoRunIdentity)
		}
		wantDesignationLine(t, s, before, ErrorRequestRefused)
	})

	// A service account's call is refused on BOTH routes: a personal pool is one
	// PERSON's own, and a service account's runs are served from a project pool
	// an admin fills (D3181). The account's token is one the launcher class
	// verifies — it is the same bearer the grant route answers — so the refusal
	// is this route's own and not the class's.
	t.Run("a service account's call", func(t *testing.T) {
		// The launcher class must ADMIT the account's own token for this
		// refusal to be the route's, which is what this fixture wires
		// (LauncherServiceAccounts) and the one above does not.
		sa := newServiceAccountPools(t, true, lpPools()...)
		bearer := func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+sa.jobToken(func(c map[string]any) {
				c["email"], c["sub"] = testRosterServiceAccount, testRosterServiceAccountSub
			}))
		}
		for _, tc := range []struct{ name, path, body string }{
			{"the declare route", PersonalPoolPath, mustBody(t, PersonalPoolRequest{Pool: mine, Members: []string{testPoolCredential}})},
			{"the read route", PersonalPoolGetPath, mustBody(t, PersonalPoolGetRequest{Pool: mine})},
		} {
			t.Run(tc.name, func(t *testing.T) {
				before := len(lpAudit(t, sa))
				resp, body := personalPost(t, sa, tc.path, tc.body, bearer)
				if resp.StatusCode == http.StatusOK {
					t.Fatalf("a service account's call was served: %d %s", resp.StatusCode, body)
				}
				if e := refusal(t, resp.StatusCode, body); e.Error != ErrorRequestRefused {
					t.Errorf("the refusal's type is %q, want %q", e.Error, ErrorRequestRefused)
				} else if !strings.Contains(e.Message, personalPoolNotAPerson) {
					t.Errorf("the refusal %q does not say %q", e.Message, personalPoolNotAPerson)
				}
				wantLine(t, sa, before, ErrorRequestRefused, testRosterServiceAccount)
				if _, found := personalRecord(t, sa, lpLauncher(), mine); found {
					t.Errorf("a service account's call wrote the store")
				}
			})
		}
	})

	// The operator's switches, which these routes read themselves because they
	// are answered ahead of the shared parse that reads them for every other
	// route: a stopped service decides nothing, so a pool is neither written nor
	// read back while it is stopped.
	t.Run("a stopped service", func(t *testing.T) {
		before := len(lpAudit(t, s))
		held, was := personalRecord(t, s, lpLauncher(), mine)
		s.kills.global = true
		resp, body := personalPost(t, s, PersonalPoolPath, mustBody(t, PersonalPoolRequest{Pool: mine, Members: []string{testPoolCredential}}))
		if resp.StatusCode != StatusUnavailable {
			t.Fatalf("a stopped service answered %d, want %d: %s", resp.StatusCode, StatusUnavailable, body)
		}
		if e := refusal(t, resp.StatusCode, body); e.Error != ErrorStateUnavailable {
			t.Errorf("the refusal's type is %q, want %q", e.Error, ErrorStateUnavailable)
		}
		wantDesignationLine(t, s, before, ErrorStateUnavailable)
		s.kills.global = false
		if got, found := personalRecord(t, s, lpLauncher(), mine); found != was || got.Pool != held.Pool {
			t.Errorf("the store holds (%+v, %v), want the record before the switch (%+v, %v)", got, found, held, was)
		}
	})
}

// S3: the list and remove routes (D4767, D4768).

func TestPersonalPoolListAnswersOnlyTheCallersPools(t *testing.T) {
	s := newLauncherPools(t, true, lpPools()...)
	s.declares(t, lpLauncher(), "zeta", testPoolCredential)
	s.declares(t, lpLauncher(), "alpha")
	s.declares(t, lpOtherLauncher(), "theirs", testPoolCredential)

	before := len(lpAudit(t, s))
	resp, body := personalPost(t, s, PersonalPoolListPath, mustBody(t, PersonalPoolListRequest{}))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the list is %d: %s", resp.StatusCode, body)
	}
	var ans PersonalPoolListAnswer
	if err := json.Unmarshal(body, &ans); err != nil {
		t.Fatalf("the answer is not a list: %v", err)
	}
	if len(ans.Pools) != 2 || ans.Pools[0].Pool != "alpha" || ans.Pools[1].Pool != "zeta" {
		t.Fatalf("the list is %+v, want the caller's two pools by name, the empty one included", ans.Pools)
	}
	if strings.Contains(string(body), "theirs") {
		t.Errorf("the list names another person's pool: %s", body)
	}
	wantDesignationLine(t, s, before, StatusOK)
}

func TestPersonalPoolRmRemovesOnlyTheCallersPool(t *testing.T) {
	s := newLauncherPools(t, true, lpPools()...)
	s.declares(t, lpLauncher(), "mine", testPoolCredential)
	s.declares(t, lpOtherLauncher(), "mine", testPoolCredential)

	before := len(lpAudit(t, s))
	resp, body := personalPost(t, s, PersonalPoolRmPath, mustBody(t, PersonalPoolRmRequest{Pool: "mine"}))
	var ans PersonalPoolRmAnswer
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &ans) != nil || !ans.Removed || ans.Pool != "mine" {
		t.Fatalf("the removal is %d %s, want removed", resp.StatusCode, body)
	}
	wantDesignationLine(t, s, before, StatusOK)
	if _, found := personalRecord(t, s, lpLauncher(), "mine"); found {
		t.Errorf("the caller's pool is still there")
	}
	if _, found := personalRecord(t, s, lpOtherLauncher(), "mine"); !found {
		t.Errorf("another person's pool of the same name was removed")
	}

	before = len(lpAudit(t, s))
	resp, body = personalPost(t, s, PersonalPoolRmPath, mustBody(t, PersonalPoolRmRequest{Pool: "mine"}))
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &ans) != nil || ans.Removed {
		t.Fatalf("removing a pool the caller does not hold is %d %s, want removed:false", resp.StatusCode, body)
	}
	wantDesignationLine(t, s, before, StatusOK)
}

func TestPersonalPoolRmClearsItsDesignationAtomically(t *testing.T) {
	s := newLauncherPools(t, true, lpPools()...)
	s.declares(t, lpLauncher(), "mine", testPoolCredential)
	s.declares(t, lpLauncher(), "other", testPoolCredential)
	s.designates(t, lpLauncher(), testProject, "mine")
	s.designates(t, lpOtherLauncher(), testProject, "mine")

	if resp, body := personalPost(t, s, PersonalPoolRmPath, mustBody(t, PersonalPoolRmRequest{Pool: "mine"})); resp.StatusCode != http.StatusOK {
		t.Fatalf("the removal is %d: %s", resp.StatusCode, body)
	}
	if _, found := s.designation(t, lpLauncher()); found {
		t.Errorf("the designation of the removed pool survived")
	}
	if _, found := s.designation(t, lpOtherLauncher()); !found {
		t.Errorf("another person's designation was cleared")
	}

	s.declares(t, lpLauncher(), "mine", testPoolCredential)
	s.designates(t, lpLauncher(), testProject, "other")
	if resp, body := personalPost(t, s, PersonalPoolRmPath, mustBody(t, PersonalPoolRmRequest{Pool: "mine"})); resp.StatusCode != http.StatusOK {
		t.Fatalf("the second removal is %d: %s", resp.StatusCode, body)
	}
	if d, found := s.designation(t, lpLauncher()); !found || d.Pool != "other" {
		t.Errorf("a designation of another pool is (%+v, %v), want it kept", d, found)
	}
}

func TestPersonalPoolRoutesRefuseAnOwnerField(t *testing.T) {
	s := newLauncherPools(t, true, lpPools()...)
	s.declares(t, lpLauncher(), "mine", testPoolCredential)
	for _, tc := range []struct{ path, body string }{
		{PersonalPoolListPath, `{"owner":"` + testOtherLauncherSub + `"}`},
		{PersonalPoolRmPath, `{"pool":"mine","owner":"` + testOtherLauncherSub + `"}`},
		{PersonalPoolRmPath, `{"pool":"mine","principal":"` + testOtherLauncherSub + `"}`},
	} {
		before := len(lpAudit(t, s))
		resp, body := personalPost(t, s, tc.path, tc.body)
		if resp.StatusCode == http.StatusOK {
			t.Fatalf("%s served a body with an owner field: %s", tc.path, body)
		}
		wantDesignationLine(t, s, before, ErrorRequestRefused)
	}
	if _, found := personalRecord(t, s, lpLauncher(), "mine"); !found {
		t.Errorf("a refused call removed the pool")
	}
}

func TestPersonalPoolRoutesRefuseEveryOtherClass(t *testing.T) {
	s := newLauncherPools(t, true, lpPools()...)
	s.declares(t, lpLauncher(), "mine", testPoolCredential)
	sa := newServiceAccountPools(t, true, lpPools()...)
	sa.declares(t, lpLauncher(), "mine", testPoolCredential)
	classes := []struct {
		name string
		f    *lpFixture
		mut  func(*lpFixture) func(*http.Request)
	}{
		{"service account", sa, func(f *lpFixture) func(*http.Request) {
			return func(r *http.Request) {
				r.Header.Set("Authorization", "Bearer "+f.jobToken(func(c map[string]any) {
					c["email"], c["sub"] = testRosterServiceAccount, testRosterServiceAccountSub
				}))
			}
		}},
		{"run identity", s, func(f *lpFixture) func(*http.Request) {
			return func(r *http.Request) { r.Header.Set(HeaderRunIdentity, f.runToken()) }
		}},
		{"job", s, func(f *lpFixture) func(*http.Request) {
			return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.jobToken()) }
		}},
		{"orchestrator", s, func(f *lpFixture) func(*http.Request) {
			return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.orchestratorToken()) }
		}},
	}
	for _, c := range classes {
		for _, tc := range []struct{ path, body string }{
			{PersonalPoolListPath, mustBody(t, PersonalPoolListRequest{})},
			{PersonalPoolRmPath, mustBody(t, PersonalPoolRmRequest{Pool: "mine"})},
		} {
			resp, body := personalPost(t, c.f, tc.path, tc.body, c.mut(c.f))
			if resp.StatusCode == http.StatusOK {
				t.Errorf("%s was served on %s: %s", c.name, tc.path, body)
			}
			if strings.Contains(string(body), testPoolCredential) {
				t.Errorf("%s's refusal on %s names a member: %s", c.name, tc.path, body)
			}
		}
	}
	if _, found := personalRecord(t, s, lpLauncher(), "mine"); !found {
		t.Errorf("a refused class removed the pool")
	}
	if _, found := personalRecord(t, sa, lpLauncher(), "mine"); !found {
		t.Errorf("a service account removed a person's pool")
	}
}

func TestPersonalPoolRoutesHonourTheStopSwitches(t *testing.T) {
	s := newLauncherPools(t, true, lpPools()...)
	s.declares(t, lpLauncher(), "mine", testPoolCredential)
	s.kills.global = true
	for _, tc := range []struct{ path, body string }{
		{PersonalPoolListPath, mustBody(t, PersonalPoolListRequest{})},
		{PersonalPoolRmPath, mustBody(t, PersonalPoolRmRequest{Pool: "mine"})},
	} {
		before := len(lpAudit(t, s))
		resp, body := personalPost(t, s, tc.path, tc.body)
		if resp.StatusCode != StatusUnavailable {
			t.Fatalf("%s answered %d while stopped, want %d: %s", tc.path, resp.StatusCode, StatusUnavailable, body)
		}
		wantDesignationLine(t, s, before, ErrorStateUnavailable)
	}
	s.kills.global = false
	if _, found := personalRecord(t, s, lpLauncher(), "mine"); !found {
		t.Errorf("a stopped service removed the pool")
	}
}
