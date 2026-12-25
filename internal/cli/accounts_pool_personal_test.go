package cli

//fugaro:labels accounts

// accounts_pool_personal_test.go is PL9's own file: the pools a person keeps for
// themselves in a project, and the token that goes into one.
//
// Neither command takes a principal from the caller. A personal pool is recorded
// at the installation's credentials service through a route keyed on the subject
// the person's own Google ID token carries (credsvc.PersonalPoolPath), and the
// token is written into the project's per-user container for that subject through
// the intake (intake.ScopeUser) — so no field of either call can name whose pool
// it is, and a member is a container of the caller's own or it is refused there
// (R9, R26).

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/intake"
	"github.com/dimipaun/fugaro/internal/routing"
)

// poolSeen is one personal-pool call the commands made, as the fake below
// recorded it.
type poolSeen struct {
	URL string
	Req credsvc.PersonalPoolRequest
}

// fakePersonalPool replaces the one seam the declare call goes through. No test
// mints an identity token or reaches a service.
func fakePersonalPool(t *testing.T, answer credsvc.PersonalPoolRecord) *[]poolSeen {
	t.Helper()
	seen := &[]poolSeen{}
	prev := accountsPoolPersonalDo
	accountsPoolPersonalDo = func(_ context.Context, url string, req credsvc.PersonalPoolRequest) (credsvc.PersonalPoolRecord, error) {
		*seen = append(*seen, poolSeen{URL: url, Req: req})
		if answer.Pool == "" {
			answer.Pool = req.Pool
		}
		if answer.Rule == "" {
			answer.Rule = routing.Rule(req.Rule).RuleOrDefault("")
		}
		answer.Members = req.Members
		return answer, nil
	}
	t.Cleanup(func() { accountsPoolPersonalDo = prev })
	return seen
}

// fakePersonalPoolRead replaces the read seam with one pool the caller has
// declared, holding members.
func fakePersonalPoolRead(t *testing.T, pool string, members []string) *int {
	t.Helper()
	calls := new(int)
	prev := accountsPoolPersonalReadDo
	accountsPoolPersonalReadDo = func(_ context.Context, _, name string) (credsvc.PersonalPoolRecord, bool, error) {
		*calls++
		if name != pool {
			return credsvc.PersonalPoolRecord{}, false, nil
		}
		return credsvc.PersonalPoolRecord{
			Principal: routing.Principal{Kind: routing.PrincipalPerson, ID: "102938475610293847561"},
			Project:   "aurora",
			Pool:      pool,
			Rule:      routing.RuleFailover,
			Members:   members,
		}, true, nil
	}
	t.Cleanup(func() { accountsPoolPersonalReadDo = prev })
	return calls
}

// TestAPersonCreatesTheirOwnPool is PL9's red step: `fugaro accounts pool add
// --personal <name>` records a pool of the caller's OWN at the installation's
// credentials service, with its rule and its members — and the flags a config
// pool has, and the config itself, are none of its business.
func TestAPersonCreatesTheirOwnPool(t *testing.T) {
	intakeFixture(t)
	want := credsvc.PersonalPoolRecord{
		Principal: routing.Principal{Kind: routing.PrincipalPerson, ID: "102938475610293847561"},
		Project:   "aurora",
	}
	seen := fakePersonalPool(t, want)
	fakePersonalPoolRead(t, "other", nil)

	out, _, err := execute(t, "accounts", "pool", "add", "mine", "--rule", "round-robin", "one", "two")
	if err != nil {
		t.Fatalf("accounts pool add --personal: %v\n%s", err, out)
	}
	if len(*seen) != 1 {
		t.Fatalf("the command made %d calls, want one", len(*seen))
	}
	got := (*seen)[0]
	if got.URL != intakeTestCredentialsURL {
		t.Errorf("the pool was recorded at %s, want the installation's own credentials service (%s): the address is read from the project's config and never from a flag", got.URL, intakeTestCredentialsURL)
	}
	if got.Req.Pool != "mine" || got.Req.Rule != "round-robin" || strings.Join(got.Req.Members, ",") != "one,two" {
		t.Errorf("the call sent %#v, want the pool, its rule and its members in order", got.Req)
	}
	if !strings.Contains(out, "mine") || !strings.Contains(out, "one, two") {
		t.Errorf("the answer does not name the pool and the members it walks:\n%s", out)
	}
	// The wire carries names and no value (F19), and no field a principal could
	// be written in: whose pool it is, is the subject the service verified.
	body, err := json.Marshal(got.Req)
	if err != nil {
		t.Fatalf("marshalling the request: %v", err)
	}
	if strings.Contains(string(body), "principal") {
		t.Errorf("the request carries a principal: %s", body)
	}

	// A flag left out is the pool's own field, which is the idiom the config
	// sibling has: naming a rule alone keeps the members the pool walks, and
	// naming a member alone keeps its rule. A pool the caller has not declared has
	// nothing to keep, and a new one has to state its members.
	fakePersonalPoolRead(t, "mine", []string{"one", "two"})
	*seen = (*seen)[:0]
	if _, _, err := execute(t, "accounts", "pool", "add", "mine", "--rule", "ordered"); err != nil {
		t.Fatalf("setting the rule alone: %v", err)
	}
	if len(*seen) != 1 {
		t.Fatalf("setting the rule alone made %d calls, want one", len(*seen))
	}
	if got := (*seen)[0].Req; got.Rule != "ordered" || strings.Join(got.Members, ",") != "one,two" {
		t.Errorf("setting the rule alone sent %#v, want the members the pool already walks", got)
	}
	*seen = (*seen)[:0]
	if _, _, err := execute(t, "accounts", "pool", "add", "mine", "three"); err != nil {
		t.Fatalf("setting the members alone: %v", err)
	}
	if len(*seen) != 1 {
		t.Fatalf("setting the members alone made %d calls, want one", len(*seen))
	}
	if got := (*seen)[0].Req; got.Rule != string(routing.RuleFailover) || strings.Join(got.Members, ",") != "one,two,three" {
		t.Errorf("setting the members alone sent %#v, want the rule and the members the pool already has, then three", got)
	}
	*seen = (*seen)[:0]
	if _, _, err := execute(t, "accounts", "pool", "add", "fresh"); err == nil {
		t.Error("a pool with no members and no record behind it was declared")
	} else if !strings.Contains(err.Error(), "at least one container") {
		t.Errorf("the refusal does not say what a new pool has to state: %v", err)
	}
	if len(*seen) != 0 {
		t.Errorf("a refused call reached the service: %#v", *seen)
	}

	// The flags a personal pool has no field for are refused rather than ignored,
	// and each refusal comes before anything is sent.
	*seen = (*seen)[:0]
	for _, args := range [][]string{
		{"accounts", "pool", "add", "mine", "--owner", "person@example.invalid"},
		{"accounts", "pool", "add", "mine", "--allow-user", "person@example.invalid"},
		{"accounts", "pool", "add", "mine", "--service-account", "sa@proj.iam.gserviceaccount.com"},
		{"accounts", "pool", "add", "mine", "--strategy", "failover"},
		{"accounts", "pool", "add", "mine", "--layer", "local"},
		{"accounts", "pool", "add", "mine", "--rule", "sideways"},
		{"accounts", "pool", "add", "mine", "Not_A_Member"},
		{"accounts", "pool", "add", "Not_A_Pool"},
	} {
		if _, _, err := execute(t, args...); err == nil {
			t.Errorf("%v was accepted", args)
		}
	}
	if len(*seen) != 0 {
		t.Errorf("a refused call reached the service: %#v", *seen)
	}

	// And the person's own session is the whole of who may run it: an agent's
	// session and a run's own process are refused before a byte is sent.
	for _, env := range []string{"CLAUDECODE", "FUGARO_RUN"} {
		t.Run(env, func(t *testing.T) {
			intakeFixture(t)
			t.Setenv(env, "1")
			seen := fakePersonalPool(t, want)
			if _, _, err := execute(t, "accounts", "pool", "add", "mine", "one"); err == nil {
				t.Fatalf("a personal pool was recorded with %s set", env)
			} else if !strings.Contains(err.Error(), env) {
				t.Errorf("the refusal does not name the marker that refused it: %v", err)
			}
			if len(*seen) != 0 {
				t.Errorf("%s reached the service: the refusal is the client's own and it comes first", env)
			}
		})
	}
}

// `pool add` keeps what the caller's own pool walks, `pool set` replaces it, and
// both keep its rule (D5111).
func TestPersonalPoolAddAndSet(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		args       []string
	}{
		{"add", "one,two,three", []string{"add", "mine", "three", "one"}},
		{"add with a rule", "one,two,three", []string{"add", "mine", "three", "--rule", "failover"}},
		{"add one it has", "one,two", []string{"add", "mine", "two"}},
		{"set", "two,one", []string{"set", "mine", "two", "one"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			intakeFixture(t)
			seen := fakePersonalPool(t, credsvc.PersonalPoolRecord{})
			fakePersonalPoolRead(t, "mine", []string{"one", "two"})
			if out, _, err := execute(t, append([]string{"accounts", "pool"}, tc.args...)...); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if len(*seen) != 1 {
				t.Fatalf("%d calls, want one", len(*seen))
			}
			if got := (*seen)[0].Req; strings.Join(got.Members, ",") != tc.want || got.Rule != string(routing.RuleFailover) {
				t.Errorf("sent %#v, want %s by the rule the pool has", got, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		name, env, want string
		args            []string
	}{
		{"an unknown pool", "", "`fugaro accounts pool add fresh one`", []string{"set", "fresh", "one"}},
		{"an empty list", "", "`fugaro accounts pool rm mine`", []string{"set", "mine"}},
		{"set, a member twice", "", "listed twice", []string{"set", "mine", "one", "one"}},
		{"add, a member twice", "", "listed twice", []string{"add", "mine", "one", "one"}},
		{"an agent's session", "CLAUDECODE", "CLAUDECODE", []string{"set", "mine", "one"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			intakeFixture(t)
			if tc.env != "" {
				t.Setenv(tc.env, "1")
			}
			seen := fakePersonalPool(t, credsvc.PersonalPoolRecord{})
			fakePersonalPoolRead(t, "mine", []string{"one", "two"})
			_, _, err := execute(t, append([]string{"accounts", "pool"}, tc.args...)...)
			if err == nil || !strings.Contains(err.Error(), tc.want) || len(*seen) != 0 {
				t.Errorf("got %v after %d calls, want a refusal with %q and none", err, len(*seen), tc.want)
			}
		})
	}
}

// TestAccountsAddDefaultsToYourOwnPoolMine: with no --pool and no --shared the
// token goes to the caller's own container and joins their pool mine (D4761).
func TestAccountsAddDefaultsToYourOwnPoolMine(t *testing.T) {
	intakeFixture(t)
	seen := fakePersonalPool(t, credsvc.PersonalPoolRecord{})
	fakePersonalPoolRead(t, "mine", []string{"one"})
	calls := fakeIntakeCalls(t, func(c secretsIntakeCall) {
		if a, ok := c.Out.(*intake.SecretAnswer); ok {
			*a = intake.SecretAnswer{ID: "fugaro_u_102938475610293847561_two", Version: "3"}
		}
	})
	if out, _, err := executeStdin(t, addToken()+"\n", "accounts", "add", "two"); err != nil {
		t.Fatalf("accounts add two: %v\n%s", err, out)
	}
	if len(*calls) != 1 || len(*seen) != 1 {
		t.Fatalf("got %d intake calls and %d declares, want one each", len(*calls), len(*seen))
	}
	if d := (*seen)[0].Req; d.Pool != "mine" || strings.Join(d.Members, ",") != "one,two" {
		t.Errorf("the pool was declared as %#v, want mine with one,two", d)
	}
}

// TestAccountsAddCreatesMineWhenMissing: a first token makes the pool, with the
// account as its one member.
func TestAccountsAddCreatesMineWhenMissing(t *testing.T) {
	intakeFixture(t)
	seen := fakePersonalPool(t, credsvc.PersonalPoolRecord{})
	fakePersonalPoolRead(t, "other", nil)
	fakeIntakeCalls(t, func(c secretsIntakeCall) {
		if a, ok := c.Out.(*intake.SecretAnswer); ok {
			*a = intake.SecretAnswer{ID: "fugaro_u_102938475610293847561_two", Version: "1"}
		}
	})
	if out, _, err := executeStdin(t, addToken()+"\n", "accounts", "add", "two"); err != nil {
		t.Fatalf("accounts add two: %v\n%s", err, out)
	}
	if len(*seen) != 1 {
		t.Fatalf("the declare made %d calls, want one", len(*seen))
	}
	if d := (*seen)[0].Req; d.Pool != "mine" || d.Rule != string(routing.RuleFailover) || strings.Join(d.Members, ",") != "two" {
		t.Errorf("the new pool was declared as %#v, want mine, failover, two", d)
	}
}

// TestSharedOnlyFlagsNeedShared: a flag only a shared declaration reads is
// refused without --shared, by name (R5), and nothing reaches a service.
func TestSharedOnlyFlagsNeedShared(t *testing.T) {
	intakeFixture(t)
	seen := fakePersonalPool(t, credsvc.PersonalPoolRecord{})
	calls := fakeIntakeCalls(t, nil)
	for flag, args := range map[string][]string{
		"--type":            {"accounts", "add", "two", "--type", "claude-oauth"},
		"--ask":             {"accounts", "add", "two", "--ask"},
		"--owner":           {"accounts", "pool", "add", "p", "one", "--owner", "person@example.invalid"},
		"--allow-user":      {"accounts", "pool", "add", "p", "one", "--allow-user", "person@example.invalid"},
		"--strategy":        {"accounts", "pool", "add", "p", "one", "--strategy", "failover"},
		"--layer":           {"accounts", "pool", "add", "p", "one", "--layer", "local"},
		"--service-account": {"accounts", "pool", "add", "p", "one", "--service-account", "sa@proj.iam.gserviceaccount.com"},
	} {
		_, _, err := executeStdin(t, addToken()+"\n", args...)
		if err == nil || !strings.Contains(err.Error(), "`"+flag+"` is for a shared pool: add `--shared`") {
			t.Errorf("%v: got %v, want the refusal naming %s and --shared", args, err, flag)
		}
	}
	if _, _, err := execute(t, "accounts", "pool", "rm", "p", "--layer", "local"); err == nil || !strings.Contains(err.Error(), "`--layer` is for a shared pool") {
		t.Errorf("rm --layer without --shared: got %v", err)
	}
	if len(*calls) != 0 || len(*seen) != 0 {
		t.Errorf("a refused call reached a service: %#v %#v", *calls, *seen)
	}
}

// TestSharedPoolMineIsRefusedOnWrite: the three shared write paths refuse mine,
// which is a person's own pool (R6).
func TestSharedPoolMineIsRefusedOnWrite(t *testing.T) {
	intakeFixture(t)
	for _, args := range [][]string{
		{"accounts", "pool", "add", "mine", "one", "--shared"},
		{"accounts", "add", "mine", "--shared"},
		{"accounts", "add", "two", "--shared", "--pool", "mine"},
	} {
		_, _, err := executeStdin(t, addToken()+"\n", args...)
		if err == nil || !strings.Contains(err.Error(), "name of your own pool") {
			t.Errorf("%v: got %v, want the refusal of mine", args, err)
		}
	}
}

// TestNobodyElseFillsAPersonalPool: the token a person puts in their own pool is
// stored in THEIR container, through the intake that derives the owner from the
// verified identity and never from anything the request says (R3, R9), and the
// pool is only ever the caller's own — the declare call has no field a principal
// could be written in, and a pool the caller has not declared is one nothing is
// stored for.
func TestNobodyElseFillsAPersonalPool(t *testing.T) {
	intakeFixture(t)
	seen := fakePersonalPool(t, credsvc.PersonalPoolRecord{})
	read := fakePersonalPoolRead(t, "mine", []string{"one"})
	calls := fakeIntakeCalls(t, func(c secretsIntakeCall) {
		if a, ok := c.Out.(*intake.SecretAnswer); ok {
			*a = intake.SecretAnswer{ID: "fugaro_u_102938475610293847561_two", Version: "3"}
		}
	})

	out, _, err := executeStdin(t, addToken()+"\n", "accounts", "add", "two", "--pool", "mine")
	if err != nil {
		t.Fatalf("accounts add --pool mine: %v\n%s", err, out)
	}
	if *read != 1 {
		t.Fatalf("the pool was read %d times, want once: a member is added to the list the pool already walks", *read)
	}
	if len(*calls) != 1 {
		t.Fatalf("the command made %d intake calls, want one", len(*calls))
	}
	call := (*calls)[0]
	if !strings.Contains(call.URL, "fugaro-intake-") {
		t.Errorf("the token was stored at %s, want the installation's own intake service (the credentials service's own address with its label swapped)", call.URL)
	}
	req, ok := call.Call.Body.(intake.CreateRequest)
	if !ok {
		t.Fatalf("the intake call carries %T, want a create request", call.Call.Body)
	}
	if req.Scope != intake.ScopeUser {
		t.Errorf("the token was stored with scope %q, want %q: a pool of your own holds containers of your own (R9)", req.Scope, intake.ScopeUser)
	}
	if req.Pool != "" {
		t.Errorf("the token was stored with pool %q: a per-user container is not a pool member's container", req.Pool)
	}
	if req.Name != "two" {
		t.Errorf("the token was stored as %q, want the name given", req.Name)
	}
	if strings.Contains(out, addToken()) || strings.Contains(call.Call.What, addToken()) {
		t.Errorf("a value reached a line of this command's output:\n%s", out)
	}

	if len(*seen) != 1 {
		t.Fatalf("the declare made %d calls, want one", len(*seen))
	}
	declared := (*seen)[0].Req
	if declared.Pool != "mine" || strings.Join(declared.Members, ",") != "one,two" {
		t.Errorf("the pool was re-declared as %#v, want the members it had plus the new one", declared)
	}
	if declared.Rule != string(routing.RuleFailover) {
		t.Errorf("the re-declare sent rule %q, want the rule the pool already had", declared.Rule)
	}
	if !strings.Contains(out, "two") || !strings.Contains(out, "mine") {
		t.Errorf("the answer does not name the member and the pool:\n%s", out)
	}
}

// TestAccountsAddOwnPoolRefusesAnAgentSession: the default path stores a token
// through the intake with the person's own identity, so an agent's session and a
// run's process are refused before anything is sent.
func TestAccountsAddOwnPoolRefusesAnAgentSession(t *testing.T) {
	for _, env := range []string{"CLAUDECODE", "FUGARO_RUN"} {
		t.Run(env, func(t *testing.T) {
			intakeFixture(t)
			t.Setenv(env, "1")
			seen := fakePersonalPool(t, credsvc.PersonalPoolRecord{})
			calls := fakeIntakeCalls(t, nil)
			_, _, err := executeStdin(t, addToken()+"\n", "accounts", "add", "two")
			if err == nil {
				t.Fatalf("a token was stored with %s set", env)
			}
			if !strings.Contains(err.Error(), env) {
				t.Errorf("the refusal does not name the marker that refused it: %v", err)
			}
			if len(*calls) != 0 || len(*seen) != 0 {
				t.Errorf("%s reached a service: %#v %#v", env, *calls, *seen)
			}
		})
	}
}

func fakePersonalList(t *testing.T, pools []credsvc.PersonalPoolRecord, err error) *int {
	t.Helper()
	calls := 0
	prev := accountsPoolPersonalListDo
	accountsPoolPersonalListDo = func(context.Context, string) ([]credsvc.PersonalPoolRecord, error) {
		calls++
		return pools, err
	}
	t.Cleanup(func() { accountsPoolPersonalListDo = prev })
	return &calls
}

func minePool() credsvc.PersonalPoolRecord {
	return credsvc.PersonalPoolRecord{Pool: "mine", Rule: routing.RuleFailover, Members: []string{"one", "two"}}
}

func TestPoolLsShowsYourOwnPools(t *testing.T) {
	intakeFixture(t)
	fakePersonalList(t, []credsvc.PersonalPoolRecord{minePool()}, nil)
	out, _, err := execute(t, "accounts", "pool", "ls")
	if err != nil {
		t.Fatalf("pool ls: %v\n%s", err, out)
	}
	if !strings.Contains(out, "your own pools") || !strings.Contains(out, "mine") || !strings.Contains(out, "one, two") {
		t.Errorf("your own pools are not listed:\n%s", out)
	}
}

func TestPoolLsJSONKeepsPoolsForTheProject(t *testing.T) {
	intakeFixture(t)
	fakePersonalList(t, []credsvc.PersonalPoolRecord{minePool()}, nil)
	out, _, err := execute(t, "accounts", "pool", "ls", "--json")
	if err != nil {
		t.Fatalf("pool ls --json: %v\n%s", err, out)
	}
	var doc routing.PoolListDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("not a document: %v\n%s", err, out)
	}
	if len(doc.PersonalPools) != 1 || doc.PersonalPools[0].Name != "mine" {
		t.Errorf("personal_pools = %#v, want mine", doc.PersonalPools)
	}
	for _, p := range doc.Pools {
		if p.Name == "mine" {
			t.Errorf("your own pool leaked into pools: %#v", doc.Pools)
		}
	}
}

func TestPoolLsWithoutTheServiceSaysSo(t *testing.T) {
	intakeFixture(t)
	fakePersonalList(t, nil, errors.New("the installation's credentials service could not be reached"))
	out, _, err := execute(t, "accounts", "pool", "ls")
	if err != nil {
		t.Fatalf("pool ls: %v\n%s", err, out)
	}
	if !strings.Contains(out, "your own pools were not read") {
		t.Errorf("no line says your own pools were not read:\n%s", out)
	}
	jout, _, err := execute(t, "accounts", "pool", "ls", "--json")
	if err != nil || strings.Contains(jout, "personal_pools") {
		t.Errorf("json: err %v, key present when unread:\n%s", err, jout)
	}
}

func TestPoolLsInAnAgentSessionSkipsYourOwn(t *testing.T) {
	intakeFixture(t)
	t.Setenv("CLAUDECODE", "1")
	calls := fakePersonalList(t, []credsvc.PersonalPoolRecord{minePool()}, nil)
	out, errOut, err := execute(t, "accounts", "pool", "ls", "--json")
	if err != nil {
		t.Fatalf("pool ls: %v\n%s", err, out)
	}
	if *calls != 0 || !strings.Contains(errOut, "your own pools were not read") || strings.Contains(out, "personal_pools") {
		t.Errorf("calls %d, stderr %q, output:\n%s", *calls, errOut, out)
	}
}

func TestPoolRmRemovesYourOwn(t *testing.T) {
	intakeFixture(t)
	var got []string
	prev := accountsPoolPersonalRmDo
	accountsPoolPersonalRmDo = func(_ context.Context, _, pool string) (bool, error) {
		got = append(got, pool)
		return pool == "mine", nil
	}
	t.Cleanup(func() { accountsPoolPersonalRmDo = prev })
	out, _, err := execute(t, "accounts", "pool", "rm", "mine")
	if err != nil || !strings.Contains(out, "removed your pool mine") {
		t.Fatalf("rm: %v\n%s", err, out)
	}
	if _, _, err := execute(t, "accounts", "pool", "rm", "other"); err == nil {
		t.Error("removing a pool you do not hold succeeded")
	}
	if strings.Join(got, ",") != "mine,other" {
		t.Errorf("calls = %v", got)
	}
}

func TestPoolRmRefusesAnAgentSession(t *testing.T) {
	for _, env := range []string{"CLAUDECODE", "FUGARO_RUN"} {
		t.Run(env, func(t *testing.T) {
			intakeFixture(t)
			t.Setenv(env, "1")
			calls := 0
			prev := accountsPoolPersonalRmDo
			accountsPoolPersonalRmDo = func(context.Context, string, string) (bool, error) { calls++; return true, nil }
			t.Cleanup(func() { accountsPoolPersonalRmDo = prev })
			if _, _, err := execute(t, "accounts", "pool", "rm", "mine"); err == nil || calls != 0 {
				t.Errorf("err %v, calls %d", err, calls)
			}
		})
	}
}
