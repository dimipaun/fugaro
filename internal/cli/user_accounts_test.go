package cli

//fugaro:labels user

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/testutil"
)

const (
	pickApp = "github/acme/app"
	pickWS  = "bitbucket/ws/one"
	anyone  = "Anyone can be on this list: check the ID with the person"
)

var (
	pickPeople = []creds.PersonCheckAccount{
		{ID: "1001", Handle: "ana", Name: "Ana Silva"},
		{ID: "1002", Handle: "bob", Name: "Sam Lee"},
		{ID: "1003", Handle: "sam", Name: "Sam Lee"},
		// One person's handle is another's display name.
		{ID: "1004", Handle: "kim", Name: "ana"},
		{ID: "1005"},
		{Handle: "ghost"},
	}
	pickMembers = []creds.PersonCheckAccount{{ID: linkBBID, Handle: "ana.s", Name: "Ana \x1b[31mSilva\n"}, {ID: linkBBID2, Handle: "bob", Name: "Bob"}}
)

// standAccounts is a credentials service that lists answers by repository, and
// what it was asked.
func standAccounts(t *testing.T, answers map[string]creds.PersonCheckAnswer) *[]string {
	t.Helper()
	asked := &[]string{}
	standPersonCheck(t, func(w http.ResponseWriter, r *http.Request) {
		var req creds.PersonCheckRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Check != creds.PersonCheckGitAccounts {
			t.Errorf("the service was asked %+v, %v", req, err)
		}
		*asked = append(*asked, req.Repository)
		ans, ok := answers[req.Repository]
		if !ok {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_ = json.NewEncoder(w).Encode(ans)
	})
	return asked
}

// pickRig is linkRig for a project of these repositories, each "provider/owner/name".
func pickRig(t *testing.T, rows []accesslib.Account, repos ...string) *gcpfake.RTDB {
	t.Helper()
	stubSelfCommand(t)
	r, db := userPairRig(t, userPairLists{}, userStored(t, linkAdmin, accesslib.RoleAdmin, "project"))
	lines := "repos:\n"
	for _, repo := range repos {
		provider, name, _ := strings.Cut(repo, "/")
		lines += "  " + name + ": { provider: " + provider + ", base_branch: main, workflows: [web] }\n"
	}
	const was = "repos:\n  acme/sandbox: { provider: bitbucket, base_branch: master, workflows: [web] }\n"
	cfg := readFileString(t, r.cfg)
	if !strings.Contains(cfg, was) {
		t.Fatalf("the rig's config has no repos block to replace:\n%s", cfg)
	}
	if err := os.WriteFile(r.cfg, []byte(strings.Replace(cfg, was, lines, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	userPairAs(t, linkAdmin)
	setLinked(db, rows...)
	return db
}

func TestPickByName(t *testing.T) {
	answers := map[string]creds.PersonCheckAnswer{pickApp: {Accounts: pickPeople}, pickWS: {Accounts: pickMembers, Partial: true}}
	for name, tc := range map[string]struct {
		args   []string
		want   accesslib.Account // the row written; zero is a refusal
		shown  string            // in the first line printed
		err    string
		errOut []string
		asked  []string
	}{
		"a handle":     {args: []string{"--github", "bob"}, want: accesslib.Account{GitHub: "1002"}, shown: "github 1002 (bob, Sam Lee)", asked: []string{pickApp}},
		"another case": {args: []string{"--github", " ANA silva "}, want: accesslib.Account{GitHub: "1001"}, shown: "github 1001 (ana, Ana Silva)", asked: []string{pickApp}},
		"a name on a private partial list": {args: []string{"--bitbucket", "Bob"}, want: accesslib.Account{Bitbucket: linkBBID2}, shown: "bitbucket " + linkBBID2 + " (bob, Bob)",
			errOut: []string{"Newcomers may be missing"}, asked: []string{pickWS}},
		"a host's escapes are not printed": {args: []string{"--bitbucket", "ana.s"}, want: accesslib.Account{Bitbucket: linkBBID}, shown: "(ana.s, Ana Silva)", asked: []string{pickWS}},
		"an ID is never looked up":         {args: []string{"--github", "1009", "--bitbucket", linkBBID}, want: accesslib.Account{GitHub: "1009", Bitbucket: linkBBID}, shown: "github 1009, bitbucket " + linkBBID + "\n"},
		"an ID and a name":                 {args: []string{"--github", "1009", "--bitbucket", "bob"}, want: accesslib.Account{GitHub: "1009", Bitbucket: linkBBID2}, shown: "github 1009, bitbucket " + linkBBID2 + " (bob, Bob)", asked: []string{pickWS}},
		"none":                             {args: []string{"--github", "ana s"}, err: "no github account is called ana s", errOut: []string{"1001", "1005\n"}, asked: []string{pickApp}},
		"the other host's ID":              {args: []string{"--bitbucket", "1001"}, err: "no bitbucket account is called 1001", asked: []string{pickWS}},
		"two display names":                {args: []string{"--github", "sam lee"}, err: "2 github accounts are called sam lee: pass the account ID", errOut: []string{"1002  bob", "1003  sam"}, asked: []string{pickApp}},
		"a handle that is another's name":  {args: []string{"--github", "ana"}, err: "2 github accounts are called ana", errOut: []string{"1001", "1004"}, asked: []string{pickApp}},
		"an account with no ID":            {args: []string{"--github", "ghost"}, err: "no valid ID: pass the account ID", asked: []string{pickApp}},
		"one host refused writes neither":  {args: []string{"--github", "bob", "--bitbucket", "nobody"}, err: "no bitbucket account is called nobody", asked: []string{pickApp, pickWS}},
	} {
		t.Run(name, func(t *testing.T) {
			db := pickRig(t, nil, pickApp, pickWS)
			asked := standAccounts(t, answers)
			out, errOut, err := userCommand(t, append([]string{"link", linkAna}, tc.args...)...)
			if tc.err != "" {
				if err == nil || ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), tc.err) || len(err.Error()) > 140 {
					t.Errorf("ended with %v, want a short refusal saying %q", err, tc.err)
				}
				wantLinked(t, db)
			} else {
				if err != nil {
					t.Fatalf("%v\n%s%s", err, out, errOut)
				}
				if first, _, _ := strings.Cut(out, "Linked."); !strings.Contains(first, tc.shown) {
					t.Errorf("printed %q, want %q in it", first, tc.shown)
				}
				tc.want.User = linkAna
				wantLinked(t, db, tc.want)
			}
			for _, want := range tc.errOut {
				if !strings.Contains(errOut, want) {
					t.Errorf("stderr has no %q:\n%s", want, errOut)
				}
			}
			if !slices.Equal(*asked, tc.asked) {
				t.Errorf("the service was asked about %v, want %v", *asked, tc.asked)
			}
		})
	}
}

// Anyone can open a pull request on a public repository under a name of their choice.
func TestAPublicPartialListTakesNoName(t *testing.T) {
	db := pickRig(t, nil, pickWS)
	standAccounts(t, map[string]creds.PersonCheckAnswer{pickWS: {Accounts: pickMembers, Partial: true, Public: true}})
	for _, name := range []string{"bob", "Bob", "nobody"} {
		_, errOut, err := userCommand(t, "link", linkAna, "--bitbucket", name)
		if err == nil || !strings.Contains(err.Error(), "a name picks nobody") || !strings.Contains(errOut, linkBBID2) {
			t.Errorf("%s: %v\n%s", name, err, errOut)
		}
	}
	wantLinked(t, db)
	if _, _, err := userCommand(t, "link", linkAna, "--bitbucket", linkBBID2); err != nil {
		t.Errorf("an ID: %v", err)
	}
}

func TestAPublicPartialListWarns(t *testing.T) {
	for _, open := range []bool{true, false} {
		pickRig(t, nil, pickWS)
		standAccounts(t, map[string]creds.PersonCheckAnswer{pickWS: {Accounts: pickMembers, Partial: true, Public: open}})
		_, candidates, _ := userCommand(t, "link", linkAna, "--bitbucket", "nobody")
		list, _, err := userCommand(t, "accounts")
		if err != nil {
			t.Fatal(err)
		}
		menu, _, err := pickAsk(t, "\n", "link", linkAna, "--ask")
		if err != nil {
			t.Fatal(err)
		}
		for name, text := range map[string]string{"candidates": candidates, "user accounts": list, "menu": menu} {
			if strings.Contains(text, anyone) != open || !strings.Contains(text, "Newcomers may be missing") {
				t.Errorf("public %v, %s:\n%s", open, name, text)
			}
		}
	}
}

func TestEachHostFindsItsOwnRepository(t *testing.T) {
	const other = "github/acme/api"
	answers := map[string]creds.PersonCheckAnswer{pickApp: {Accounts: pickPeople}, other: {Accounts: pickPeople}, pickWS: {Accounts: pickMembers}}
	both := []string{"--github", "bob", "--bitbucket", "bob"}
	for name, tc := range map[string]struct {
		repos  []string
		origin string
		args   []string
		asked  []string
		err    string
	}{
		"each host's only one":      {repos: []string{pickApp, pickWS}, asked: []string{pickApp, pickWS}},
		"--repo decides its host":   {repos: []string{pickApp, other, pickWS}, args: []string{"--repo", "acme/api"}, asked: []string{other, pickWS}},
		"--repo with its provider":  {repos: []string{pickApp, other, pickWS}, args: []string{"--repo", other}, asked: []string{other, pickWS}},
		"--repo beats the checkout": {repos: []string{pickApp, other, pickWS}, origin: "https://github.com/acme/app.git", args: []string{"--repo", other}, asked: []string{other, pickWS}},
		"the checkout's":            {repos: []string{pickApp, other, pickWS}, origin: "https://github.com/acme/api.git", asked: []string{other, pickWS}},
		"a checkout of no project":  {repos: []string{pickApp, pickWS}, origin: "https://github.com/else/where.git", asked: []string{pickApp, pickWS}},
		"several":                   {repos: []string{pickApp, other, pickWS}, err: "has 2 github repositories: pass --repo"},
		"--repo for the other host": {repos: []string{pickApp, other, pickWS}, args: []string{"--repo", pickWS}, err: "has 2 github repositories: pass --repo"},
		"no repository there":       {repos: []string{pickApp}, asked: []string{pickApp}, err: "has no bitbucket repository on this machine: pass the account ID"},
		"an unknown --repo":         {repos: []string{pickApp, pickWS}, args: []string{"--repo", "else/where"}, err: "names no git host for --repo else/where"},
	} {
		t.Run(name, func(t *testing.T) {
			db := pickRig(t, nil, tc.repos...)
			if tc.origin != "" {
				testutil.Git(t, ".", "init", "-q")
				testutil.Git(t, ".", "remote", "add", "origin", tc.origin)
			}
			asked := standAccounts(t, answers)
			_, errOut, err := userCommand(t, slices.Concat([]string{"link", linkAna}, both, tc.args)...)
			if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
				t.Fatalf("ended with %v, want %q\n%s", err, tc.err, errOut)
			}
			if tc.err != "" {
				wantLinked(t, db)
			}
			if several := strings.Contains(tc.err, "has 2"); several != strings.Contains(errOut, "  --repo "+other+"\n  --repo "+pickApp+"\n") {
				t.Errorf("the --repo choices:\n%s", errOut)
			}
			if !slices.Equal(*asked, tc.asked) {
				t.Errorf("the service was asked about %v, want %v", *asked, tc.asked)
			}
		})
	}
}

func TestALongNameIsCut(t *testing.T) {
	pickRig(t, nil, pickApp)
	long := strings.Repeat("x", 61)
	standAccounts(t, map[string]creds.PersonCheckAnswer{pickApp: {Accounts: []creds.PersonCheckAccount{{ID: "1001", Handle: long, Name: long}}}})
	menu, _, err := pickAsk(t, "\n", "link", linkAna, "--ask")
	if err != nil {
		t.Fatal(err)
	}
	if cut := long[:60] + "..."; !strings.Contains(menu, "  1  1001  "+cut+"  "+cut+"\n") {
		t.Errorf("the menu is not one short row:\n%s", menu)
	}
}

// pickAsk runs a `user` command at a terminal where a person types stdin.
func pickAsk(t *testing.T, stdin string, args ...string) (string, string, error) {
	t.Helper()
	terminal(t, true)
	cmd := newUserCmd()
	cmd.SetIn(strings.NewReader(stdin))
	return userCommandOn(t, cmd, args...)
}

func TestPickWithAsk(t *testing.T) {
	const other = "github/acme/api"
	two := []string{pickApp, pickWS}
	for name, tc := range map[string]struct {
		repos  []string
		stdin  string
		args   []string
		want   accesslib.Account
		out    string
		errOut string
		err    string
	}{
		"a number for each host": {repos: two, stdin: "2\n1\n", want: accesslib.Account{GitHub: "1002", Bitbucket: linkBBID}, out: "  2  1002  bob  Sam Lee\n"},
		"empty for one":          {repos: two, stdin: "\n2\n", want: accesslib.Account{Bitbucket: linkBBID2}, out: "Number of ana@example.com's github account, empty for none: "},
		"empty for both":         {repos: two, stdin: "\n\n", out: "Nobody was linked."},
		"end of input":           {repos: two, out: "Nobody was linked."},
		"out of range":           {repos: two, stdin: "7\n1\n", err: "7 is not a number on the list"},
		"zero":                   {repos: two, stdin: "0\n", err: "0 is not a number on the list"},
		"a name":                 {repos: two, stdin: "bob\n", err: "bob is not a number on the list"},
		"an account with no ID":  {repos: two, stdin: "6\n", err: "no valid ID"},
		"only the other host":    {repos: two, stdin: "1\n", args: []string{"--github", "1009"}, want: accesslib.Account{GitHub: "1009", Bitbucket: linkBBID}},
		"an undecided host":      {repos: []string{pickApp, other, pickWS}, stdin: "1\n", want: accesslib.Account{Bitbucket: linkBBID}, errOut: "has 2 github repositories: pass --repo"},
		"no host to ask":         {repos: []string{pickApp, other}, err: "has 2 github repositories: pass --repo"},
	} {
		t.Run(name, func(t *testing.T) {
			db := pickRig(t, nil, tc.repos...)
			standAccounts(t, map[string]creds.PersonCheckAnswer{pickApp: {Accounts: pickPeople}, pickWS: {Accounts: pickMembers}})
			out, errOut, err := pickAsk(t, tc.stdin, append([]string{"link", linkAna, "--ask"}, tc.args...)...)
			if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
				t.Fatalf("ended with %v, want %q", err, tc.err)
			}
			if !strings.Contains(out, tc.out) || !strings.Contains(errOut, tc.errOut) {
				t.Errorf("printed:\n%s%swant %q and %q", out, errOut, tc.out, tc.errOut)
			}
			if tc.want == (accesslib.Account{}) {
				wantLinked(t, db)
				return
			}
			tc.want.User = linkAna
			wantLinked(t, db, tc.want)
		})
	}

	// Refused before anything is read.
	for _, agent := range []bool{true, false} {
		pickRig(t, nil, two...)
		asked := standAccounts(t, nil)
		want := "--ask needs a person at a terminal"
		if agent {
			t.Setenv("CLAUDECODE", "1")
			want = "Run: fugaro user link " + linkAna + " --ask. "
		}
		in := &unreadStdin{}
		cmd := newUserCmd()
		cmd.SetIn(in)
		if _, _, err := userCommandOn(t, cmd, "link", linkAna, "--ask"); err == nil || !strings.Contains(err.Error(), want) || len(*asked) != 0 {
			t.Errorf("agent %v: %v, and the service was asked %v", agent, err, *asked)
		}
		t.Setenv("CLAUDECODE", "")
	}
}

func TestUserAccounts(t *testing.T) {
	rows := []accesslib.Account{{User: linkAna, GitHub: "1001"}, {User: linkBob, GitHub: "1002"}, {User: linkAdmin, GitHub: "1002"}}
	answers := map[string]creds.PersonCheckAnswer{pickApp: {Accounts: pickPeople}, pickWS: {Accounts: pickMembers, Partial: true}}

	t.Run("as text, in an agent's session", func(t *testing.T) {
		pickRig(t, rows, pickApp, pickWS)
		standAccounts(t, answers)
		t.Setenv("CLAUDECODE", "1")
		out, errOut, err := userCommand(t, "accounts")
		if err != nil {
			t.Fatalf("%v\n%s", err, errOut)
		}
		for _, want := range []string{
			"github accounts, from github/acme/app:\n  1001  ana    Ana Silva  " + linkAna + "\n",
			"  1002  bob    Sam Lee    " + linkBob + ", " + linkAdmin + "\n",
			"  1003  sam    Sam Lee    not linked\n",
			"bitbucket accounts, from bitbucket/ws/one:\n  " + linkBBID + "  ana.s  Ana Silva  not linked\n",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("no %q in:\n%s", want, out)
			}
		}
	})

	t.Run("as JSON, with a host skipped", func(t *testing.T) {
		pickRig(t, rows, pickApp, "github/acme/api", pickWS)
		standAccounts(t, answers)
		out, errOut, err := userCommand(t, "accounts", "--json")
		if err != nil {
			t.Fatal(err)
		}
		var doc userAccountsDoc
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if len(doc.Hosts) != 1 || doc.Hosts[0].Repository != pickWS || !doc.Hosts[0].Partial || len(doc.Hosts[0].Accounts) != 2 || doc.Hosts[0].Accounts[0].LinkedTo == nil {
			t.Errorf("the document is %s", out)
		}
		if !strings.Contains(errOut, "skipped: ") || !strings.Contains(errOut, "  --repo github/acme/api\n") {
			t.Errorf("stderr:\n%s", errOut)
		}
	})

	const behind = "the credentials service cannot list accounts for you yet: run fugaro update, or pass the account ID"
	for name, tc := range map[string]struct {
		status        int
		message, want string
	}{
		"an older service":          {400, "the request was refused: the call names no check this route answers", behind},
		"an older, strict service":  {400, "the body is not one JSON object of this route's fields", behind},
		"a caller not deployed":     {403, "the caller is not one of this installation's people, so it may not use a person's route", behind},
		"a caller Cloud Run stops":  {403, "", behind},
		"no project admin":          {403, "only a project admin may list a host's accounts", "only a project admin may list a host's accounts"},
		"a host that fails":         {503, "github.com answered 502 to the listing of acme/app's accounts: pass the account ID", "github.com answered 502 to the listing of acme/app's accounts: pass the account ID"},
		"an unreadable roster":      {503, "the project's roster could not be read", "the project's roster could not be read: pass the account ID"},
		"as often as an hour takes": {503, "this service lists accounts 60 times an hour per instance, and has listed as often as that", "this service lists accounts 60 times an hour per instance, and has listed as often as that: pass the account ID"},
	} {
		t.Run(name, func(t *testing.T) {
			db := pickRig(t, nil, pickApp)
			standPersonCheck(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				if tc.message != "" {
					_ = json.NewEncoder(w).Encode(map[string]string{"message": tc.message})
				}
			})
			if _, _, err := userCommand(t, "accounts"); err == nil || err.Error() != tc.want {
				t.Errorf("user accounts: %v, want %q", err, tc.want)
			}
			_, _, err := userCommand(t, "link", linkAna, "--github", "ana")
			if err == nil || err.Error() != "nothing was written: "+tc.want || len(err.Error()) > 140 {
				t.Errorf("user link: %v, want %q", err, tc.want)
			}
			wantLinked(t, db)
		})
	}
}
