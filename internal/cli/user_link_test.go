package cli

//fugaro:labels user

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/gcpfake"
)

const (
	linkAdmin = "user:root@example.com"
	linkAna   = "user:ana@example.com"
	linkBob   = "user:bob@example.com"
	linkBBID  = "557058:00000000-0000-0000-0000-000000000001"
	linkBBID2 = "00000000000000000000abcd"

	linkCountsOnce = "Linked. It counts once they are an operator or admin: fugaro user grant\n"
)

// linkRig is an installation run by linkAdmin, whose map holds rows.
func linkRig(t *testing.T, rows []accesslib.Account, grants ...accesslib.Grant) *gcpfake.RTDB {
	t.Helper()
	stubSelfCommand(t)
	_, db := userPairRig(t, userPairLists{}, append([]accesslib.Grant{userStored(t, linkAdmin, accesslib.RoleAdmin, "project")}, grants...)...)
	userPairAs(t, linkAdmin)
	setLinked(db, rows...)
	return db
}

func setLinked(db *gcpfake.RTDB, rows ...accesslib.Account) {
	if len(rows) > 0 {
		db.Set(accesslib.PathAccounts, map[string]any{"accounts": rows})
	}
}

func linked(t *testing.T, db *gcpfake.RTDB) []accesslib.Account {
	t.Helper()
	cl, err := newBudgetClient(t.Context(), db.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	got, err := accesslib.ReadAccounts(t.Context(), cl)
	if err != nil {
		t.Fatal(err)
	}
	return got.List
}

func wantLinked(t *testing.T, db *gcpfake.RTDB, want ...accesslib.Account) {
	t.Helper()
	if got := linked(t, db); !slices.Equal(got, want) {
		t.Errorf("the map holds %+v, want %+v", got, want)
	}
}

func TestUserLink(t *testing.T) {
	bob := accesslib.Account{User: linkBob, GitHub: "1002"}
	for name, tc := range map[string]struct {
		rows   []accesslib.Account
		grants []accesslib.Grant
		member string
		args   []string
		want   []accesslib.Account
		out    string
	}{
		"github": {
			args: []string{"--github", "1001"},
			want: []accesslib.Account{{User: linkAna, GitHub: "1001"}},
			out:  linkAna + ": github 1001\n" + linkCountsOnce,
		},
		"bitbucket": {
			args: []string{"--bitbucket", linkBBID},
			want: []accesslib.Account{{User: linkAna, Bitbucket: linkBBID}},
			out:  linkAna + ": bitbucket " + linkBBID + "\n" + linkCountsOnce,
		},
		"both, beside another person": {
			rows: []accesslib.Account{bob},
			args: []string{"--github", "1001", "--bitbucket", linkBBID2},
			want: []accesslib.Account{bob, {User: linkAna, GitHub: "1001", Bitbucket: linkBBID2}},
			out:  linkAna + ": github 1001, bitbucket " + linkBBID2 + "\n" + linkCountsOnce,
		},
		"a relink keeps the other host": {
			rows: []accesslib.Account{{User: linkAna, GitHub: "1001", Bitbucket: linkBBID}},
			args: []string{"--github", "1003"},
			want: []accesslib.Account{{User: linkAna, GitHub: "1003", Bitbucket: linkBBID}},
			out:  linkAna + ": github 1003, bitbucket " + linkBBID + "\n" + linkCountsOnce,
		},
		"a relink replaces every row of the person": {
			rows:   []accesslib.Account{{User: "user:Ana@example.com", GitHub: "1001"}, bob, {User: linkAna, GitHub: "1004", Bitbucket: linkBBID}},
			member: "user:ANA@example.com",
			args:   []string{"--github", "1003"},
			want:   []accesslib.Account{bob, {User: "user:ANA@example.com", GitHub: "1003", Bitbucket: linkBBID}},
			out:    "user:ANA@example.com: github 1003, bitbucket " + linkBBID + "\n" + linkCountsOnce,
		},
		"an operator of one repository, in the roster's spelling": {
			grants: []accesslib.Grant{userStored(t, "user:Ana@example.com", accesslib.RoleOperator, "github/acme/api")},
			args:   []string{"--github", "1001"},
			want:   []accesslib.Account{{User: "user:Ana@example.com", GitHub: "1001"}},
			out:    "user:Ana@example.com: github 1001\nLinked.\n",
		},
		"a viewer": {
			grants: []accesslib.Grant{userStored(t, linkAna, accesslib.RoleViewer, "project")},
			args:   []string{"--github", "1001"},
			want:   []accesslib.Account{{User: linkAna, GitHub: "1001"}},
			out:    linkAna + ": github 1001\n" + linkCountsOnce,
		},
	} {
		t.Run(name, func(t *testing.T) {
			db := linkRig(t, tc.rows, tc.grants...)
			member := tc.member
			if member == "" {
				member = linkAna
			}
			out, errOut, err := userCommand(t, append([]string{"link", member}, tc.args...)...)
			if err != nil {
				t.Fatalf("%v\n%s%s", err, out, errOut)
			}
			if out != tc.out {
				t.Errorf("printed:\n%swant:\n%s", out, tc.out)
			}
			wantLinked(t, db, tc.want...)
		})
	}

	// A budget admin this machine names gets no role from it: only a stored grant counts.
	t.Run("a budget admin with no grant", func(t *testing.T) {
		stubSelfCommand(t)
		userPairRig(t, userPairLists{budgetAdmins: []string{linkAna}})
		userPairAs(t, linkAna)
		out, errOut, err := userCommand(t, "link", linkAna, "--github", "1001")
		if err != nil || !strings.HasSuffix(out, linkCountsOnce) {
			t.Errorf("%v\n%s%s", err, out, errOut)
		}
	})

	t.Run("a budget admin in another case, with a lesser grant", func(t *testing.T) {
		stubSelfCommand(t)
		userPairRig(t, userPairLists{budgetAdmins: []string{"user:Root@example.com"}}, userStored(t, linkAdmin, accesslib.RoleViewer, "project"))
		userPairAs(t, linkAdmin)
		if out, errOut, err := userCommand(t, "link", linkAna, "--github", "1001"); err != nil {
			t.Errorf("%v\n%s%s", err, out, errOut)
		}
	})

	for name, tc := range map[string]struct {
		other []accesslib.Account
		want  []accesslib.Account
		err   string
	}{
		"a lost race keeps the other admin's link": {
			other: []accesslib.Account{bob},
			want:  []accesslib.Account{bob, {User: linkAna, GitHub: "1001"}},
		},
		"a lost race to the same ID": {
			other: []accesslib.Account{{User: linkBob, GitHub: "1001"}},
			want:  []accesslib.Account{{User: linkBob, GitHub: "1001"}},
			err:   "already linked to " + linkBob,
		},
	} {
		t.Run(name, func(t *testing.T) {
			db := linkRig(t, nil)
			stampedRead, releaseRead := db.HoldNext(accesslib.PathAccounts)
			stampedWrite, releaseWrite := db.HoldNext(accesslib.PathAccounts)
			done := make(chan struct{})
			var err error
			go func() {
				defer close(done)
				_, _, err = userCommand(t, "link", linkAna, "--github", "1001")
			}()
			userPairWait(t, stampedRead, releaseRead, done, "read")
			releaseRead()
			userPairWait(t, stampedWrite, releaseWrite, done, "write")
			setLinked(db, tc.other...)
			releaseWrite()
			<-done
			if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
				t.Errorf("the link ended with %v, want %q", err, tc.err)
			}
			wantLinked(t, db, tc.want...)
		})
	}
}

func TestUserLinkRefusals(t *testing.T) {
	// Two people hold 1005, which Holder would call nobody.
	rows := []accesslib.Account{{User: linkBob, GitHub: "1002", Bitbucket: linkBBID}, {User: linkAdmin, GitHub: "1005"}, {User: linkBob, GitHub: "1005"}}
	for name, tc := range map[string]struct {
		caller string
		grants []accesslib.Grant
		args   []string
		want   string
	}{
		"no account":              {args: []string{"link", linkAna}, want: "pass --github or --bitbucket"},
		"an empty ID":             {args: []string{"link", linkAna, "--github", " ", "--bitbucket", linkBBID2}, want: "--github is empty"},
		"no person":               {args: []string{"link", "ana@example.com", "--github", "1001"}, want: "ana@example.com is not a person: write user:EMAIL"},
		"another person's ID":     {args: []string{"link", linkAna, "--github", "1002"}, want: "already linked to " + linkBob},
		"another's on Bitbucket":  {args: []string{"link", linkAna, "--github", "1001", "--bitbucket", linkBBID}, want: "already linked to " + linkBob},
		"an ID two people hold":   {args: []string{"link", linkAna, "--github", "1005"}, want: "already linked to "},
		"a person in two cases":   {args: []string{"link", linkAna, "--github", "1001"}, want: "two spellings", grants: []accesslib.Grant{userStored(t, linkAna, accesslib.RoleViewer, "project"), userStored(t, "user:Ana@example.com", accesslib.RoleAdmin, "project")}},
		"a project operator":      {caller: linkBob, args: []string{"link", linkAna, "--github", "1001"}, want: "only a project admin", grants: []accesslib.Grant{userStored(t, linkBob, accesslib.RoleOperator, "project")}},
		"a repository admin":      {caller: linkBob, args: []string{"link", linkAna, "--github", "1001"}, want: "only a project admin", grants: []accesslib.Grant{userStored(t, linkBob, accesslib.RoleAdmin, "github/acme/api")}},
		"an unlink by a stranger": {caller: linkBob, args: []string{"unlink", linkAdmin}, want: "only a project admin", grants: []accesslib.Grant{userStored(t, "user:Bob@example.com", accesslib.RoleAdmin, "all-repos")}},
	} {
		t.Run(name, func(t *testing.T) {
			db := linkRig(t, rows, tc.grants...)
			if tc.caller != "" {
				userPairAs(t, tc.caller)
			}
			_, _, err := userCommand(t, tc.args...)
			if err == nil || ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("ended with %v, want a refusal saying %q", err, tc.want)
			}
			wantLinked(t, db, rows...)
		})
	}

	for _, args := range [][]string{{"link", linkAna, "--github", "1001", "--bitbucket", linkBBID2, "--repo", "acme/app", "--ask", "--project", "p; rm"}, {"unlink", linkBob}, {"unlink", linkBob, "--config", "/etc/p.yaml"}} {
		t.Run("an agent's session, "+strings.Join(args, " "), func(t *testing.T) {
			db := linkRig(t, rows)
			t.Setenv("CLAUDECODE", "1")
			_, _, err := userCommand(t, args...)
			line := "fugaro user " + strings.Replace(strings.Join(args, " "), "p; rm", "'p; rm'", 1)
			if err == nil || !strings.Contains(err.Error(), "Run: "+line+". ") {
				t.Errorf("the refusal is %v, want the line to run: %s", err, line)
			}
			wantLinked(t, db, rows...)
		})
	}

	// Nobody places this caller, so the database's own check answers.
	for _, denied := range []bool{false, true} {
		t.Run("a caller nobody places", func(t *testing.T) {
			db := linkRig(t, nil)
			userPairAs(t, linkBob)
			if denied {
				db.Deny(accesslib.PathAccounts)
			}
			_, _, err := userCommand(t, "link", linkAna, "--github", "1001")
			if denied != (err != nil) || denied && ExitCode(err) != ExitUserError {
				t.Errorf("denied %v: %v", denied, err)
			}
			if denied && err.Error() != "no link was changed: only a project admin with roles/firebasedatabase.admin can link people" {
				t.Errorf("the database's refusal reads: %v", err)
			}
		})
	}

	t.Run("an unreadable map", func(t *testing.T) {
		db := linkRig(t, nil)
		db.Set(accesslib.PathAccounts, map[string]any{"accounts": []any{map[string]any{"user": linkBob, "github": "bob"}}})
		before, _ := json.Marshal(db.Value(accesslib.PathAccounts))
		if _, _, err := userCommand(t, "link", linkAna, "--github", "1001"); err == nil {
			t.Error("a map that cannot be read was written over")
		}
		if after, _ := json.Marshal(db.Value(accesslib.PathAccounts)); string(after) != string(before) {
			t.Errorf("the map holds %s, want %s", after, before)
		}
	})
}

// The workspace keeps this project's roles, and not its people's git accounts.
func TestUserLinkOnALinkedProject(t *testing.T) {
	r, db := userPairRig(t, userPairLists{}, userStored(t, linkAdmin, accesslib.RoleAdmin, "project"))
	r.appendConfig(t, wu18Pin("workspace-alpha", "ws-project-alpha"))
	wu10Seams(t, wu8Rig(t, wu10LinkedMirror(t)))
	userPairAs(t, linkAdmin)
	out, errOut, err := userCommand(t, "link", linkAna, "--github", "1001")
	want := linkAna + ": github 1001\nLinked. It counts once they are an operator or admin: `fugaro workspace user grant ADDRESS PROJECT ROLE`\n"
	if err != nil || out != want {
		t.Fatalf("%v\n%sgot:\n%swant:\n%s", err, errOut, out, want)
	}
	wantLinked(t, db, accesslib.Account{User: linkAna, GitHub: "1001"})
	if out, errOut, err := userCommand(t, "unlink", linkAna); err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	wantLinked(t, db)
}

func TestUserUnlink(t *testing.T) {
	bob := accesslib.Account{User: linkBob, GitHub: "1002"}
	db := linkRig(t, []accesslib.Account{{User: "user:Ana@example.com", GitHub: "1001"}, bob, {User: linkAna, Bitbucket: linkBBID}})
	for _, want := range []string{"Unlinked user:ana@example.com.\n", "user:ana@example.com is not linked: nothing was written\n"} {
		out, errOut, err := userCommand(t, "unlink", linkAna)
		if err != nil || out != want {
			t.Errorf("%v\n%sprinted %q, want %q", err, errOut, out, want)
		}
		wantLinked(t, db, bob)
	}
}

func TestUserLsShowsAccounts(t *testing.T) {
	doc := func(t *testing.T) []accesslib.Account {
		t.Helper()
		out, errOut, err := userCommand(t, "ls", "--json")
		if err != nil {
			t.Fatalf("%v\n%s", err, errOut)
		}
		var d struct {
			GitAccounts []accesslib.Account `json:"git_accounts"`
		}
		if err := json.Unmarshal([]byte(out), &d); err != nil {
			t.Fatal(err)
		}
		if d.GitAccounts == nil {
			t.Errorf("git_accounts is not an array:\n%s", out)
		}
		return d.GitAccounts
	}
	t.Run("nobody is linked", func(t *testing.T) {
		linkRig(t, nil)
		if got := doc(t); len(got) != 0 {
			t.Errorf("git_accounts = %+v, want none", got)
		}
	})
	// Bob's role is gone and his link is not.
	rows := []accesslib.Account{{User: linkAna, GitHub: "1001", Bitbucket: linkBBID}, {User: linkBob, GitHub: "1002"}}
	linkRig(t, rows, userStored(t, "user:Ana@example.com", accesslib.RoleOperator, "project"), userStored(t, "user:Ana@example.com", accesslib.RoleAdmin, "github/acme/api"))
	if got := doc(t); !slices.Equal(got, rows) {
		t.Errorf("git_accounts = %+v, want %+v", got, rows)
	}
	out, errOut, err := userCommand(t, "ls")
	want := "git accounts:\n  " + linkAna + ": github 1001, bitbucket " + linkBBID + "\n  " + linkBob + ": github 1002\n  " + linkAdmin + ": not linked\n"
	if err != nil || !strings.Contains(out, want) {
		t.Errorf("%v\n%sgot:\n%swant in it:\n%s", err, errOut, out, want)
	}
}
