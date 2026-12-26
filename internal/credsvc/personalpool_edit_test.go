package credsvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/routing"
)

// hookDB runs beforePut ahead of every conditional write; an error from it
// stops the write, which is how a test stops a call at each one.
type hookDB struct {
	creds.DB
	beforePut func(path string) error
}

func (h *hookDB) PutIfMatch(ctx context.Context, path, etag string, v any) error {
	if h.beforePut != nil {
		if err := h.beforePut(path); err != nil {
			return err
		}
	}
	return h.DB.PutIfMatch(ctx, path, etag, v)
}

func editCall(t *testing.T, f *lpFixture, req PersonalPoolEditRequest, mutate ...func(*http.Request)) (int, []byte) {
	t.Helper()
	resp, body := personalPost(t, f, PersonalPoolEditPath, mustBody(t, req), mutate...)
	return resp.StatusCode, body
}

func editOK(t *testing.T, f *lpFixture, req PersonalPoolEditRequest) PersonalPoolEditAnswer {
	t.Helper()
	before := len(lpAudit(t, f))
	status, body := editCall(t, f, req)
	if status != http.StatusOK {
		t.Fatalf("%+v answered %d: %s", req, status, body)
	}
	wantDesignationLine(t, f, before, StatusOK)
	var a PersonalPoolEditAnswer
	if err := json.Unmarshal(body, &a); err != nil {
		t.Fatal(err)
	}
	return a
}

func editRefused(t *testing.T, f *lpFixture, req PersonalPoolEditRequest, says string) {
	t.Helper()
	before := len(lpAudit(t, f))
	nodes := personalNodes(f)
	status, body := editCall(t, f, req)
	if status == http.StatusOK {
		t.Fatalf("%+v was served: %s", req, body)
	}
	if e := refusal(t, status, body); !strings.Contains(e.Message, says) {
		t.Errorf("%+v: refusal %q does not say %q", req, e.Message, says)
	}
	wantDesignationLine(t, f, before, ErrorRequestRefused)
	if got := personalNodes(f); !reflect.DeepEqual(got, nodes) {
		t.Errorf("a refused call wrote: %v, was %v", got, nodes)
	}
}

func personalNodes(f *lpFixture) any { return f.db.Value(pathPersonalPools) }

func wantMembers(t *testing.T, f *lpFixture, pool string, members ...string) {
	t.Helper()
	rec, found := personalRecord(t, f, lpLauncher(), pool)
	if !found || strings.Join(rec.Members, ",") != strings.Join(members, ",") {
		t.Errorf("pool %q is (%+v, %v), want members %v", pool, rec, found, members)
	}
}

func TestPersonalPoolEditTwoAddsKeepBoth(t *testing.T) {
	f := newLauncherPools(t, true, lpPools()...)
	f.declares(t, lpLauncher(), "mine", "first")
	raced := false
	other := f.dbs
	f.server.cfg.DB = &hookDB{DB: f.dbs, beforePut: func(string) error {
		if !raced {
			raced = true
			rec := PersonalPoolRecord{Principal: lpLauncher(), Project: testProject, Pool: "mine", Rule: routing.RuleFailover, Members: []string{"first", "theirs"}}
			return writePersonalPool(context.Background(), other, rec)
		}
		return nil
	}}
	a := editOK(t, f, PersonalPoolEditRequest{Op: "add", Pool: "mine", Members: []string{"ours"}})
	wantMembers(t, f, "mine", "first", "theirs", "ours")
	if len(a.Pools) != 1 || len(a.Pools[0].Members) != 3 {
		t.Errorf("answer %+v", a)
	}
}

func TestPersonalPoolEditAddAndRemove(t *testing.T) {
	f := newLauncherPools(t, true, lpPools()...)
	editRefused(t, f, PersonalPoolEditRequest{Op: "add", Pool: "mine"}, "at least one member")
	editOK(t, f, PersonalPoolEditRequest{Op: "add", Pool: "mine", Members: []string{"a", "b"}})
	editOK(t, f, PersonalPoolEditRequest{Op: "add", Pool: "mine", Members: []string{"a"}})
	wantMembers(t, f, "mine", "a", "b")
	a := editOK(t, f, PersonalPoolEditRequest{Op: "add", Pool: "mine", Rule: "ordered"})
	if a.Pools[0].Rule != routing.RuleOrdered {
		t.Errorf("rule %v", a.Pools[0].Rule)
	}
	editRefused(t, f, PersonalPoolEditRequest{Op: "remove", Pool: "mine", Members: []string{"zed"}}, "does not list")
	editRefused(t, f, PersonalPoolEditRequest{Op: "remove", Pool: "gone", Members: []string{"a"}}, personalPoolNoSuchPool)
	a = editOK(t, f, PersonalPoolEditRequest{Op: "remove", Pool: "mine", Members: []string{"a", "b"}})
	if a.Pools[0].Members == nil || len(a.Pools[0].Members) != 0 {
		t.Errorf("want members [], got %#v", a.Pools[0].Members)
	}
	wantMembers(t, f, "mine")
}

func TestPersonalPoolEditRefusesABadRequest(t *testing.T) {
	f := newLauncherPools(t, true, lpPools()...)
	f.declares(t, lpLauncher(), "mine", "a")
	for _, c := range []struct {
		req  PersonalPoolEditRequest
		says string
	}{
		{PersonalPoolEditRequest{Op: "add", Members: []string{"a"}}, "names no pool"},
		{PersonalPoolEditRequest{Op: "add", Pool: "mine", To: "x", Members: []string{"a"}}, "takes no"},
		{PersonalPoolEditRequest{Op: "remove", Pool: "mine", Rule: "ordered", Members: []string{"a"}}, "takes no"},
		{PersonalPoolEditRequest{Op: "remove", Pool: "mine"}, "names no member"},
		{PersonalPoolEditRequest{Op: "rename", Pool: "mine", To: "x", Members: []string{"a"}}, "takes no"},
		{PersonalPoolEditRequest{Op: "rename", Pool: "mine"}, "no pool to"},
		{PersonalPoolEditRequest{Op: "move", Pool: "mine", To: "a b", Members: []string{"a"}}, "no pool to"},
		{PersonalPoolEditRequest{Op: "move", Pool: "mine", To: "mine", Members: []string{"a"}}, "same pool"},
		{PersonalPoolEditRequest{Op: "add", Pool: "mine", Rule: "nope"}, "no rule"},
		{PersonalPoolEditRequest{Op: "add", Pool: "mine", Members: []string{"b", "b"}}, "listed twice"},
		{PersonalPoolEditRequest{Op: "add", Pool: "mine", Members: []string{"a b"}}, personalPoolMemberForeign},
		{PersonalPoolEditRequest{Op: "add", Pool: lpOtherPool, Members: []string{"a"}}, personalPoolPublishedName},
		{PersonalPoolEditRequest{Op: "move", Pool: "mine", To: lpOtherPool, Members: []string{"a"}}, personalPoolPublishedName},
		{PersonalPoolEditRequest{Op: "rename", Pool: "mine", To: lpOtherPool}, personalPoolPublishedName},
	} {
		editRefused(t, f, c.req, c.says)
	}
}

func TestPersonalPoolEditMoveIsOneWrite(t *testing.T) {
	f := newLauncherPools(t, true, lpPools()...)
	f.declares(t, lpLauncher(), "from", "a", "b")
	f.declares(t, lpLauncher(), "to", "b")
	editRefused(t, f, PersonalPoolEditRequest{Op: "move", Pool: "from", To: "nope", Members: []string{"a"}}, "no pool to move into")
	editRefused(t, f, PersonalPoolEditRequest{Op: "move", Pool: "from", To: "to", Members: []string{"z"}}, "does not list")
	writes := 0
	f.server.cfg.DB = &hookDB{DB: f.dbs, beforePut: func(string) error { writes++; return nil }}
	a := editOK(t, f, PersonalPoolEditRequest{Op: "move", Pool: "from", To: "to", Members: []string{"a", "b"}})
	if writes != 1 {
		t.Errorf("%d writes, want 1", writes)
	}
	if len(a.Pools) != 2 {
		t.Errorf("answer %+v", a)
	}
	wantMembers(t, f, "from")
	wantMembers(t, f, "to", "b", "a")
}

func TestPersonalPoolEditRenameNeverLeavesADesignationBehind(t *testing.T) {
	for _, designated := range []bool{true, false} {
		for stop := 1; stop <= 4; stop++ {
			f := newLauncherPools(t, true, lpPools()...)
			f.declares(t, lpLauncher(), "old", "a")
			f.declares(t, lpLauncher(), "spare", "b")
			if designated {
				f.designates(t, lpLauncher(), testProject, "old")
			}
			n := 0
			f.server.cfg.DB = &hookDB{DB: f.dbs, beforePut: func(string) error {
				if n++; n == stop {
					return errors.New("stopped")
				}
				return nil
			}}
			req := PersonalPoolEditRequest{Op: "rename", Pool: "old", To: "new"}
			status, body := editCall(t, f, req)
			check := func() {
				if d, found := f.designation(t, lpLauncher()); found {
					if _, ok := personalRecord(t, f, lpLauncher(), d.Pool); !ok {
						t.Errorf("designated %v, stop %d: designation of %q, which is gone", designated, stop, d.Pool)
					}
				}
				_, o := personalRecord(t, f, lpLauncher(), "old")
				_, nw := personalRecord(t, f, lpLauncher(), "new")
				if !o && !nw {
					t.Errorf("stop %d: the account is in neither pool", stop)
				}
			}
			check()
			if status != http.StatusOK {
				f.server.cfg.DB = f.dbs
				if status, body = editCall(t, f, req); status != http.StatusOK {
					t.Fatalf("designated %v, stop %d: the repeat answered %d: %s", designated, stop, status, body)
				}
			}
			check()
			wantMembers(t, f, "new", "a")
			if _, ok := personalRecord(t, f, lpLauncher(), "old"); ok {
				t.Errorf("stop %d: old stayed", stop)
			}
			if d, found := f.designation(t, lpLauncher()); designated && (!found || d.Pool != "new") {
				t.Errorf("stop %d: designation %+v", stop, d)
			}
		}
	}
}

func TestPersonalPoolEditRenameKeepsAnAddMadeMeanwhile(t *testing.T) {
	f := newLauncherPools(t, true, lpPools()...)
	f.declares(t, lpLauncher(), "old", "a")
	f.designates(t, lpLauncher(), testProject, "old")
	raced := false
	f.server.cfg.DB = &hookDB{DB: f.dbs, beforePut: func(path string) error {
		if !raced && strings.HasPrefix(path, "creds/designations") {
			raced = true
			rec := PersonalPoolRecord{Principal: lpLauncher(), Project: testProject, Pool: "old", Rule: routing.RuleFailover, Members: []string{"a", "late"}}
			return writePersonalPool(context.Background(), f.dbs, rec)
		}
		return nil
	}}
	editOK(t, f, PersonalPoolEditRequest{Op: "rename", Pool: "old", To: "new"})
	wantMembers(t, f, "new", "a", "late")
}

// duringRename renames a designated pool old→new and runs meanwhile just before
// the rename's write number at (2 the designation, 3 the drop of old).
func duringRename(t *testing.T, at int, meanwhile func(*lpFixture)) (*lpFixture, int, []byte) {
	t.Helper()
	f := newLauncherPools(t, true, lpPools()...)
	f.declares(t, lpLauncher(), "old", "a", "x")
	f.designates(t, lpLauncher(), testProject, "old")
	n := 0
	f.server.cfg.DB = &hookDB{DB: f.dbs, beforePut: func(string) error {
		if n++; n == at {
			meanwhile(f)
		}
		return nil
	}}
	status, body := editCall(t, f, PersonalPoolEditRequest{Op: "rename", Pool: "old", To: "new"})
	return f, status, body
}

func members(t *testing.T, f *lpFixture, pools ...string) []string {
	t.Helper()
	var all []string
	for _, p := range pools {
		rec, _ := personalRecord(t, f, lpLauncher(), p)
		all = append(all, rec.Members...)
	}
	return all
}

func TestPersonalPoolEditRenameLosesNoAccountToAMove(t *testing.T) {
	for _, dir := range [][2]string{{"old", "new"}, {"new", "old"}} {
		for at := 2; at <= 3; at++ {
			f, status, body := duringRename(t, at, func(f *lpFixture) {
				editOK(t, f, PersonalPoolEditRequest{Op: "move", Pool: dir[0], To: dir[1], Members: []string{"x"}})
			})
			if got := members(t, f, "old", "new"); !slices.Contains(got, "x") {
				t.Errorf("%v at %d: x is in neither pool (%v); rename %d %s", dir, at, got, status, body)
			}
		}
	}
}

func TestPersonalPoolEditRenameLosesNoAccountWhenBothNamesGain(t *testing.T) {
	f, _, _ := duringRename(t, 2, func(f *lpFixture) {
		editOK(t, f, PersonalPoolEditRequest{Op: "add", Pool: "old", Members: []string{"one"}})
		editOK(t, f, PersonalPoolEditRequest{Op: "add", Pool: "new", Members: []string{"two"}})
	})
	got := members(t, f, "old", "new")
	for _, m := range []string{"one", "two"} {
		if !slices.Contains(got, m) {
			t.Errorf("%q is in neither pool: %v", m, got)
		}
	}
}

func TestPersonalPoolEditRenameAnswersNoNamelessPool(t *testing.T) {
	_, status, body := duringRename(t, 2, func(f *lpFixture) {
		for _, p := range []string{"old", "new"} {
			if resp, b := personalPost(t, f, PersonalPoolRmPath, mustBody(t, PersonalPoolRmRequest{Pool: p})); resp.StatusCode != http.StatusOK {
				t.Fatalf("rm %s: %s", p, b)
			}
		}
	})
	if status != http.StatusOK || strings.TrimSpace(string(body)) != `{"pools":[]}` {
		t.Errorf("%d %s", status, body)
	}
}

func TestPersonalPoolEditRenameMovesADesignationWrittenMeanwhile(t *testing.T) {
	f := newLauncherPools(t, true, lpPools()...)
	f.declares(t, lpLauncher(), "old", "a")
	f.server.cfg.DB = &hookDB{DB: f.dbs, beforePut: func(path string) error {
		if path == pathPersonalPools+"/"+lpLauncher().ID {
			f.designates(t, lpLauncher(), testProject, "old")
		}
		return nil
	}}
	editOK(t, f, PersonalPoolEditRequest{Op: "rename", Pool: "old", To: "new"})
	if d, _ := f.designation(t, lpLauncher()); d.Pool != "new" {
		t.Errorf("designation %+v", d)
	}
}

func TestPersonalPoolEditRefusesWhileARunIsPaused(t *testing.T) {
	f := newLauncherPools(t, true, lpPools()...)
	f.declares(t, lpLauncher(), "mine", "a")
	f.db.Set(creds.PathPause("acme-app", "paused-run"), map[string]any{"launcher": lpLauncher(), "pool": "mine"})
	editRefused(t, f, PersonalPoolEditRequest{Op: "rename", Pool: "mine", To: "x"}, "paused acme-app paused-run")
}

func TestPersonalPoolEditRefusesARecordNamingAnother(t *testing.T) {
	f := newLauncherPools(t, true, lpPools()...)
	f.db.Set(pathPersonalPools+"/"+lpLauncher().ID+"/mine", PersonalPoolRecord{
		Principal: lpOtherLauncher(), Project: testProject, Pool: "mine", Rule: routing.RuleFailover, Members: []string{"a"}})
	before := personalNodes(f)
	status, body := editCall(t, f, PersonalPoolEditRequest{Op: "add", Pool: "mine", Members: []string{"b"}})
	if status != StatusUnavailable || !reflect.DeepEqual(personalNodes(f), before) {
		t.Errorf("%d %s", status, body)
	}
}

func TestPersonalPoolEditRenameRefusesATakenName(t *testing.T) {
	f := newLauncherPools(t, true, lpPools()...)
	f.declares(t, lpLauncher(), "old", "a")
	f.declares(t, lpLauncher(), "same", "a")
	f.declares(t, lpLauncher(), "diff", "b")
	req := PersonalPoolEditRequest{Op: "rename", Pool: "old", To: "same"}
	editRefused(t, f, req, "already have a pool") // no designation: not the rename's own
	f.designates(t, lpLauncher(), testProject, "old")
	editRefused(t, f, PersonalPoolEditRequest{Op: "rename", Pool: "old", To: "diff"}, "already have a pool")
	editRefused(t, f, PersonalPoolEditRequest{Op: "rename", Pool: "gone", To: "x"}, personalPoolNoSuchPool)
}

func TestPersonalPoolEditKeepsAnUnreadableSibling(t *testing.T) {
	f := newLauncherPools(t, true, lpPools()...)
	f.declares(t, lpLauncher(), "mine", "a")
	path := pathPersonalPools + "/" + lpLauncher().ID + "/odd"
	f.db.Set(path, map[string]any{"pool": "odd", "from_a_newer_release": "<x>"})
	want := f.db.Value(path)
	editOK(t, f, PersonalPoolEditRequest{Op: "add", Pool: "mine", Members: []string{"b"}})
	editOK(t, f, PersonalPoolEditRequest{Op: "rename", Pool: "mine", To: "yours"})
	if got := f.db.Value(path); !reflect.DeepEqual(got, want) {
		t.Errorf("the unreadable record is %v, was %v", got, want)
	}
}

func TestPersonalPoolEditRenamesAHiddenPool(t *testing.T) {
	f := newLauncherPools(t, true, lpPools()...)
	f.declares(t, lpLauncher(), lpOtherPool, "a")
	f.designates(t, lpLauncher(), testProject, lpOtherPool)
	// A live run does not block: the name means the published pool.
	writeLiveSlip(t, f, lpOtherPool)
	editOK(t, f, PersonalPoolEditRequest{Op: "rename", Pool: lpOtherPool, To: "mine"})
	wantMembers(t, f, "mine", "a")
	if d, _ := f.designation(t, lpLauncher()); d.Pool != lpOtherPool {
		t.Errorf("the designation moved: %+v", d)
	}
}

func writeLiveSlip(t *testing.T, f *lpFixture, pool string) {
	t.Helper()
	f.db.Set("creds/slips/live-slip", map[string]any{
		"slug": "acme-app", "run": f.now.UTC().Format("20060102-150405") + "-abcd",
		"launcher": lpLauncher(), "pool": pool, "max_runtime": 3600_000_000_000,
		"claim_hash": "h", "claimed": map[string]any{"account": "x", "at": f.now},
	})
}

func TestPersonalPoolEditRefusesWhileARunMayUseIt(t *testing.T) {
	f := newLauncherPools(t, true, lpPools()...)
	f.declares(t, lpLauncher(), "mine", "a")
	writeLiveSlip(t, f, "mine")
	editRefused(t, f, PersonalPoolEditRequest{Op: "rename", Pool: "mine", To: "x"}, "acme-app")
}

func TestPersonalPoolEditRefusesAnothersContainer(t *testing.T) {
	f := newLauncherPools(t, true, lpPools()...)
	f.declares(t, lpOtherLauncher(), "theirs", "a")
	// The body names no owner, so another's pool is simply not there.
	editRefused(t, f, PersonalPoolEditRequest{Op: "remove", Pool: "theirs", Members: []string{"a"}}, personalPoolNoSuchPool)
	for name, mutate := range map[string]func(*http.Request){
		"run identity": func(r *http.Request) { r.Header.Set(HeaderRunIdentity, f.runToken()) },
		"job":          func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.jobToken()) },
	} {
		status, body := editCall(t, f, PersonalPoolEditRequest{Op: "add", Pool: "mine", Members: []string{"a"}}, mutate)
		if status == http.StatusOK {
			t.Errorf("%s was served: %s", name, body)
		}
	}
	sa := newServiceAccountPools(t, true, lpPools()...)
	status, body := editCall(t, sa, PersonalPoolEditRequest{Op: "add", Pool: "mine", Members: []string{"a"}}, func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+sa.jobToken(func(c map[string]any) {
			c["email"], c["sub"] = testRosterServiceAccount, testRosterServiceAccountSub
		}))
	})
	if status == http.StatusOK {
		t.Errorf("a service account was served: %s", body)
	}
	if _, found := personalRecord(t, f, lpLauncher(), "mine"); found {
		t.Error("a refused class wrote")
	}
}
