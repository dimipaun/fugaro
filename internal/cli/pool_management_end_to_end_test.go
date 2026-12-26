package cli

//fugaro:labels accounts,chain

// pool_management_end_to_end_test.go is I1 of pool-management: the commands that
// edit a person's own pools held to the credentials service's own routes, over
// the rig of personal_pools_default_end_to_end_test.go.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/credsvc"
)

func TestPoolManagementEndToEnd(t *testing.T) {
	f, roots := chainInstallation(t)
	chainMigration(t, f)
	w := chainWorldUp(t, f, roots)
	secrets := &e2ePersonalSecrets{doc: chainBundleDoc(t), tokens: map[string]string{}}
	w.source = secrets
	w.answers()
	ppCLI(t, w, secrets)

	// pools is each of the caller's own pools as "name=member,member".
	pools := func() []string {
		var out []string
		for _, p := range ppOwnPools(t) {
			var members []string
			for _, m := range p.Members {
				members = append(members, m.Name)
			}
			out = append(out, p.Name+"="+strings.Join(members, ","))
		}
		slices.Sort(out)
		return out
	}
	run := func(want []string, printed string, args ...string) {
		t.Helper()
		out, _, err := execute(t, append([]string{"accounts", "pool"}, args...)...)
		if err != nil || !strings.Contains(out, printed) {
			t.Fatalf("accounts pool %v: %v\n%s\nwant it to print %q", args, err, out, printed)
		}
		if got := pools(); !slices.Equal(got, want) {
			t.Fatalf("after pool %v the pools are %v, want %v", args, got, want)
		}
	}

	run([]string{"mine=claude-a1,claude-a2"}, "recorded your pool mine", "add", "mine", "claude-a1", "claude-a2")
	run([]string{"mine=claude-a1,claude-a2", "spare=claude-a3"}, "recorded your pool spare", "add", "spare", "claude-a3")
	run([]string{"mine=claude-a1", "spare=claude-a3"}, "removed claude-a2", "rm", "mine", "claude-a2")
	run([]string{"mine=", "spare=claude-a3,claude-a1"}, "your pool mine is empty", "move", "claude-a1", "--to", "spare")
	run([]string{"mine=", "work=claude-a3,claude-a1"}, "renamed your pool spare to work", "rename", "spare", "work")

	// Two writers at once, at the shipped call: the command tree itself is not
	// safe to run twice in one process.
	var wg sync.WaitGroup
	for _, m := range []string{"claude-a4", "claude-a5"} {
		wg.Go(func() {
			req := credsvc.PersonalPoolEditRequest{Op: "add", Pool: "mine", Members: []string{m}}
			if _, err := accountsPoolPersonalEditDo(context.Background(), intakeTestCredentialsURL, req); err != nil {
				t.Errorf("add %s: %v", m, err)
			}
		})
	}
	wg.Wait()
	if got := pools(); !slices.Equal(got, []string{"mine=claude-a4,claude-a5", "work=claude-a3,claude-a1"}) &&
		!slices.Equal(got, []string{"mine=claude-a5,claude-a4", "work=claude-a3,claude-a1"}) {
		t.Fatalf("after two adds at once the pools are %v, want both kept in mine", got)
	}

	// A service of the release before: the real handler's own 404 for a route it
	// does not serve, after the token is stored.
	older := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == credsvc.PersonalPoolEditPath {
			r.URL.Path += "-not-served"
		}
		w.svc.ServeHTTP(rw, r)
	}))
	t.Cleanup(older.Close)
	// ppCLI's seam calls the current service; aim the shipped call at the older one.
	served := accountsPoolPersonalEditDo
	accountsPoolPersonalEditDo = func(ctx context.Context, _ string, req credsvc.PersonalPoolEditRequest) (credsvc.PersonalPoolEditAnswer, error) {
		var a credsvc.PersonalPoolEditAnswer
		err := personalPoolCall(ctx, older.URL, credsvc.PersonalPoolEditPath, req, "edited", &a, "the edited pools")
		return a, err
	}
	t.Cleanup(func() { accountsPoolPersonalEditDo = served })

	out, _, err := executeStdin(t, e2eValue(t, "sixth")+"\n", "accounts", "add", "claude-a6")
	want := "claude-a6 is stored, then `fugaro accounts pool add mine claude-a6`"
	if err == nil || !strings.Contains(err.Error(), "run `fugaro update`") || !strings.Contains(err.Error(), want) {
		t.Fatalf("accounts add on an older service gave %v\n%s\nwant %q", err, out, want)
	}
	if len(secrets.tokens) != 1 {
		t.Errorf("%d tokens stored, want the one", len(secrets.tokens))
	}
}
