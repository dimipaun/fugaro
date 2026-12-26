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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"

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

// editSeen is one edit call the commands made.
type editSeen struct {
	URL string
	Req credsvc.PersonalPoolEditRequest
}

// fakePersonalPoolEdit replaces the one seam an edit goes through. It answers
// pools as given, or, with none, the pool the request names holding its members.
func fakePersonalPoolEdit(t *testing.T, pools ...credsvc.PersonalPoolRecord) *[]editSeen {
	t.Helper()
	seen := &[]editSeen{}
	prev := accountsPoolPersonalEditDo
	accountsPoolPersonalEditDo = func(_ context.Context, url string, req credsvc.PersonalPoolEditRequest) (credsvc.PersonalPoolEditAnswer, error) {
		*seen = append(*seen, editSeen{URL: url, Req: req})
		if len(pools) != 0 {
			return credsvc.PersonalPoolEditAnswer{Pools: pools}, nil
		}
		return credsvc.PersonalPoolEditAnswer{Pools: []credsvc.PersonalPoolRecord{{
			Pool: req.Pool, Rule: routing.Rule(req.Rule).RuleOrDefault(""), Members: req.Members,
		}}}, nil
	}
	t.Cleanup(func() { accountsPoolPersonalEditDo = prev })
	return seen
}

// editCommand is a command as personalPoolEdit is handed one.
func editCommand(out *bytes.Buffer) *cobra.Command {
	cmd := &cobra.Command{Use: "pool"}
	cmd.SetContext(context.Background())
	cmd.SetOut(out)
	cmd.SetErr(out)
	return cmd
}

// TestPersonalPoolAddSendsOneEdit: `pool add` sends what it names in one edit
// and never a whole list, so two writers keep both changes (#6832).
func TestPersonalPoolAddSendsOneEdit(t *testing.T) {
	intakeFixture(t)
	whole := fakePersonalPool(t, credsvc.PersonalPoolRecord{})
	fakePersonalPoolRead(t, "mine", []string{"one", "two"})
	edits := fakePersonalPoolEdit(t, credsvc.PersonalPoolRecord{Pool: "mine", Rule: routing.RuleFailover, Members: []string{"one", "two", "three"}})
	out, _, err := execute(t, "accounts", "pool", "add", "mine", "three", "--rule", "ordered")
	if err != nil {
		t.Fatalf("accounts pool add: %v\n%s", err, out)
	}
	if len(*whole) != 0 || len(*edits) != 1 {
		t.Fatalf("%d whole writes and %d edits, want none and one", len(*whole), len(*edits))
	}
	got := (*edits)[0]
	want := credsvc.PersonalPoolEditRequest{Op: "add", Pool: "mine", Rule: "ordered", Members: []string{"three"}}
	if got.URL != intakeTestCredentialsURL || !reflect.DeepEqual(got.Req, want) {
		t.Errorf("sent %#v to %s, want %#v", got.Req, got.URL, want)
	}
	if !strings.Contains(out, "one, two, three") {
		t.Errorf("the answer does not name what the pool walks now:\n%s", out)
	}
}

// TestAccountsAddJoinsThePoolByAnEdit: a token joins its pool by one add.
func TestAccountsAddJoinsThePoolByAnEdit(t *testing.T) {
	intakeFixture(t)
	whole := fakePersonalPool(t, credsvc.PersonalPoolRecord{})
	fakePersonalPoolRead(t, "mine", []string{"one"})
	edits := fakePersonalPoolEdit(t, credsvc.PersonalPoolRecord{Pool: "mine", Members: []string{"one", "two"}})
	fakeIntakeCalls(t, func(c secretsIntakeCall) {
		if a, ok := c.Out.(*intake.SecretAnswer); ok {
			*a = intake.SecretAnswer{ID: "fugaro_u_102938475610293847561_two", Version: "1"}
		}
	})
	out, _, err := executeStdin(t, addToken()+"\n", "accounts", "add", "two")
	if err != nil {
		t.Fatalf("accounts add two: %v\n%s", err, out)
	}
	want := credsvc.PersonalPoolEditRequest{Op: "add", Pool: "mine", Members: []string{"two"}}
	if len(*whole) != 0 || len(*edits) != 1 || !reflect.DeepEqual((*edits)[0].Req, want) {
		t.Fatalf("whole writes %v, edits %v, want the one edit %#v", *whole, *edits, want)
	}
	if !strings.Contains(out, "one, two") {
		t.Errorf("the answer does not name what the pool walks now:\n%s", out)
	}
}

// TestPersonalPoolEditCallOfEachOp: each op is one call, and a --from left out
// is the one pool that lists the account.
func TestPersonalPoolEditCallOfEachOp(t *testing.T) {
	rec := func(pool string, members ...string) credsvc.PersonalPoolRecord {
		return credsvc.PersonalPoolRecord{Pool: pool, Rule: routing.RuleFailover, Members: members}
	}
	listed := []credsvc.PersonalPoolRecord{rec("mine", "one", "two"), rec("other", "two", "three"), rec("spare")}
	for _, tc := range []struct {
		name, want, fails string
		req, sent         credsvc.PersonalPoolEditRequest
		answer            []credsvc.PersonalPoolRecord
	}{
		{name: "add", req: credsvc.PersonalPoolEditRequest{Op: "add", Pool: "mine", Members: []string{"four"}},
			answer: []credsvc.PersonalPoolRecord{rec("mine", "one", "four")}, want: "recorded your pool mine (failover) walking one, four"},
		{name: "remove", req: credsvc.PersonalPoolEditRequest{Op: "remove", Pool: "mine", Members: []string{"two"}},
			answer: []credsvc.PersonalPoolRecord{rec("mine", "one")}, want: "removed two from your pool mine, which walks one"},
		{name: "rename", req: credsvc.PersonalPoolEditRequest{Op: "rename", Pool: "mine", To: "work"},
			answer: []credsvc.PersonalPoolRecord{rec("work", "one")}, want: "renamed your pool mine to work"},
		{name: "move", req: credsvc.PersonalPoolEditRequest{Op: "move", Pool: "mine", To: "spare", Members: []string{"one"}},
			answer: []credsvc.PersonalPoolRecord{rec("spare", "one"), rec("mine", "two")}, want: "moved one from your pool mine to spare, which walks one"},
		{name: "move without from", req: credsvc.PersonalPoolEditRequest{Op: "move", To: "spare", Members: []string{"three"}},
			sent:   credsvc.PersonalPoolEditRequest{Op: "move", Pool: "other", To: "spare", Members: []string{"three"}},
			answer: []credsvc.PersonalPoolRecord{rec("other", "two"), rec("spare", "three")}, want: "moved three from your pool other to spare"},
		{name: "move without from, two pools", req: credsvc.PersonalPoolEditRequest{Op: "move", To: "spare", Members: []string{"two"}}, fails: "mine, other"},
		{name: "move without from, no pool", req: credsvc.PersonalPoolEditRequest{Op: "move", To: "spare", Members: []string{"four"}}, fails: "no pool of yours lists four"},
		{name: "move without from, already there", req: credsvc.PersonalPoolEditRequest{Op: "move", To: "other", Members: []string{"three"}}, fails: "already in your pool other"},
		{name: "bad target", req: credsvc.PersonalPoolEditRequest{Op: "rename", Pool: "mine", To: "Not_A_Pool"}, fails: "pool's name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			intakeFixture(t)
			prev := accountsPoolPersonalListDo
			accountsPoolPersonalListDo = func(context.Context, string) ([]credsvc.PersonalPoolRecord, error) { return listed, nil }
			t.Cleanup(func() { accountsPoolPersonalListDo = prev })
			edits := fakePersonalPoolEdit(t, tc.answer...)
			var out bytes.Buffer
			err := personalPoolEdit(editCommand(&out), tc.req)
			if tc.fails != "" {
				if err == nil || !strings.Contains(err.Error(), tc.fails) || len(*edits) != 0 {
					t.Fatalf("got %v after %d edits, want a refusal with %q and none", err, len(*edits), tc.fails)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			sent := tc.sent
			if sent.Op == "" {
				sent = tc.req
			}
			if len(*edits) != 1 || !reflect.DeepEqual((*edits)[0].Req, sent) {
				t.Fatalf("edits %#v, want the one %#v", *edits, sent)
			}
			if !strings.Contains(out.String(), tc.want) || strings.Contains(out.String(), "is empty") {
				t.Errorf("printed %q, want %q and no empty-pool line", out.String(), tc.want)
			}
		})
	}
}

// TestPersonalPoolRenameAnsweredWithNoPool: an answer without the new name is
// not reported as a rename.
func TestPersonalPoolRenameAnsweredWithNoPool(t *testing.T) {
	var out bytes.Buffer
	err := writePersonalPoolEdit(&out, credsvc.PersonalPoolEditRequest{Op: "rename", Pool: "mine", To: "work"},
		credsvc.PersonalPoolEditAnswer{Pools: []credsvc.PersonalPoolRecord{}})
	if err == nil || !strings.Contains(err.Error(), "does not name pool work") || out.Len() != 0 {
		t.Errorf("got %v and printed %q, want a refusal and nothing", err, out.String())
	}
}

// TestPersonalPoolEditSaysAPoolIsEmpty: D5133's line, for the pool an edit
// left empty.
func TestPersonalPoolEditSaysAPoolIsEmpty(t *testing.T) {
	const line = "your pool mine is empty: your runs use another source until you add an account\n"
	empty := credsvc.PersonalPoolRecord{Pool: "mine", Members: []string{}}
	for _, tc := range []struct {
		req    credsvc.PersonalPoolEditRequest
		answer []credsvc.PersonalPoolRecord
	}{
		{credsvc.PersonalPoolEditRequest{Op: "remove", Pool: "mine", Members: []string{"one"}}, []credsvc.PersonalPoolRecord{empty}},
		{credsvc.PersonalPoolEditRequest{Op: "move", Pool: "mine", To: "spare", Members: []string{"one"}},
			[]credsvc.PersonalPoolRecord{{Pool: "spare", Members: []string{"one"}}, empty}},
	} {
		t.Run(tc.req.Op, func(t *testing.T) {
			intakeFixture(t)
			fakePersonalPoolEdit(t, tc.answer...)
			var out bytes.Buffer
			if err := personalPoolEdit(editCommand(&out), tc.req); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), line) {
				t.Errorf("printed %q, want the line %q", out.String(), line)
			}
		})
	}
}

// TestPersonalPoolEditOnAnOlderService: a service without the route answers a
// typed 404, which is judged by its status: the fix, not the route list.
func TestPersonalPoolEditOnAnOlderService(t *testing.T) {
	intakeFixture(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		credsvc.WriteWireError(w, http.StatusNotFound, credsvc.WireError{Error: "not_found", Message: "this service serves POST " + strings.Repeat("/v1/x, ", 100)})
	}))
	defer srv.Close()
	prev := accountsPoolPersonalIdentity
	accountsPoolPersonalIdentity = func(context.Context, string, string) (personMint, error) { return personMint{Token: "t"}, nil }
	t.Cleanup(func() { accountsPoolPersonalIdentity = prev })

	_, err := accountsPoolPersonalEditDo(context.Background(), srv.URL, credsvc.PersonalPoolEditRequest{Op: "add", Pool: "mine"})
	if err == nil || !strings.Contains(err.Error(), "run `fugaro update`") || len(err.Error()) > 140 {
		t.Errorf("got %v, want one short line naming fugaro update", err)
	}
}

// TestPersonalPoolEditRefusesAnAgentSession: refused before any call, the list
// read included.
func TestPersonalPoolEditRefusesAnAgentSession(t *testing.T) {
	for _, env := range []string{"CLAUDECODE", "FUGARO_RUN"} {
		t.Run(env, func(t *testing.T) {
			intakeFixture(t)
			t.Setenv(env, "1")
			prev := accountsPoolPersonalListDo
			accountsPoolPersonalListDo = func(context.Context, string) ([]credsvc.PersonalPoolRecord, error) {
				t.Error("the pools were listed")
				return nil, nil
			}
			t.Cleanup(func() { accountsPoolPersonalListDo = prev })
			edits := fakePersonalPoolEdit(t)
			var out bytes.Buffer
			err := personalPoolEdit(editCommand(&out), credsvc.PersonalPoolEditRequest{Op: "move", To: "other", Members: []string{"one"}})
			if err == nil || !strings.Contains(err.Error(), env) || len(*edits) != 0 {
				t.Errorf("got %v after %d edits, want a refusal naming %s and none", err, len(*edits), env)
			}
		})
	}
}

// TestAPersonCreatesTheirOwnPool is PL9's red step: `fugaro accounts pool add
// --personal <name>` records a pool of the caller's OWN at the installation's
// credentials service, with its rule and its members — and the flags a config
// pool has, and the config itself, are none of its business.
func TestAPersonCreatesTheirOwnPool(t *testing.T) {
	intakeFixture(t)
	seen := fakePersonalPoolEdit(t)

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
	if got.Req.Op != "add" || got.Req.Pool != "mine" || got.Req.Rule != "round-robin" || strings.Join(got.Req.Members, ",") != "one,two" {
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

	// A flag left out is not sent: the service keeps the pool's own.
	for _, tc := range []struct {
		args          []string
		rule, members string
	}{
		{[]string{"mine", "--rule", "ordered"}, "ordered", ""},
		{[]string{"mine", "three"}, "", "three"},
	} {
		*seen = (*seen)[:0]
		if _, _, err := execute(t, append([]string{"accounts", "pool", "add"}, tc.args...)...); err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		if len(*seen) != 1 {
			t.Fatalf("%v made %d calls, want one", tc.args, len(*seen))
		}
		if got := (*seen)[0].Req; got.Rule != tc.rule || strings.Join(got.Members, ",") != tc.members {
			t.Errorf("%v sent %#v", tc.args, got)
		}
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
			seen := fakePersonalPoolEdit(t)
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

// `pool set` replaces what the caller's own pool walks and keeps its rule (D5111).
func TestPersonalPoolSet(t *testing.T) {
	intakeFixture(t)
	seen := fakePersonalPool(t, credsvc.PersonalPoolRecord{})
	fakePersonalPoolRead(t, "mine", []string{"one", "two"})
	if out, _, err := execute(t, "accounts", "pool", "set", "mine", "two", "one"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(*seen) != 1 {
		t.Fatalf("%d calls, want one", len(*seen))
	}
	if got := (*seen)[0].Req; strings.Join(got.Members, ",") != "two,one" || got.Rule != string(routing.RuleFailover) {
		t.Errorf("sent %#v, want two,one by the rule the pool has", got)
	}
	for _, tc := range []struct {
		name, env, want string
		args            []string
	}{
		{"an unknown pool", "", "`fugaro accounts pool add fresh one`", []string{"set", "fresh", "one"}},
		{"an empty list", "", "`fugaro accounts pool rm mine ACCOUNT...`", []string{"set", "mine"}},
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
			edits := fakePersonalPoolEdit(t)
			fakePersonalPoolRead(t, "mine", []string{"one", "two"})
			_, _, err := execute(t, append([]string{"accounts", "pool"}, tc.args...)...)
			if err == nil || !strings.Contains(err.Error(), tc.want) || len(*seen)+len(*edits) != 0 {
				t.Errorf("got %v after %d calls, want a refusal with %q and none", err, len(*seen), tc.want)
			}
		})
	}
}

// TestAccountsAddDefaultsToYourOwnPoolMine: with no --pool and no --shared the
// token goes to the caller's own container and joins their pool mine (D4761).
func TestAccountsAddDefaultsToYourOwnPoolMine(t *testing.T) {
	intakeFixture(t)
	seen := fakePersonalPoolEdit(t)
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
	if d := (*seen)[0].Req; d.Pool != "mine" || strings.Join(d.Members, ",") != "two" {
		t.Errorf("the pool was declared as %#v, want an add of two to mine", d)
	}
}

// TestAccountsAddCreatesMineWhenMissing: a first token makes the pool, with the
// account as its one member.
func TestAccountsAddCreatesMineWhenMissing(t *testing.T) {
	intakeFixture(t)
	seen := fakePersonalPoolEdit(t)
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
	if d := (*seen)[0].Req; d.Pool != "mine" || d.Op != "add" || d.Rule != "" || strings.Join(d.Members, ",") != "two" {
		t.Errorf("the new pool was declared as %#v, want an add of two to mine", d)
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
// pool is only ever the caller's own — the edit call has no field a principal
// could be written in, and a pool the caller has not declared is one nothing is
// stored for.
func TestNobodyElseFillsAPersonalPool(t *testing.T) {
	intakeFixture(t)
	seen := fakePersonalPoolEdit(t)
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
		t.Fatalf("the pool was read %d times, want once: a service that cannot answer refuses before the paste", *read)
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
	if declared.Op != "add" || declared.Pool != "mine" || strings.Join(declared.Members, ",") != "two" {
		t.Errorf("the pool was edited as %#v, want an add of the new member alone", declared)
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
