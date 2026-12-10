package cli

//fugaro:labels doctor

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// TestDoctorAccountReach pins the one account check: account-reach counts the
// enrolled repositories no account of the project reaches, names no account,
// and is the only account-reach line doctor carries — the profile-account
// coverage check is gone (T8).
func TestDoctorAccountReach(t *testing.T) {
	t.Run("an uncovered repository is one count", func(t *testing.T) {
		lc := doctorReachConfig()
		// acme/other is enrolled and no account reaches it: belong covers only
		// acme/aurora and bmb is taken off the file's accounts.
		delete(lc.ClaudeAccounts, "bmb")
		checks := doctorAccountReachChecks(lc)
		if len(checks) != 1 {
			t.Fatalf("want the one reach line, got %+v", checks)
		}
		c := checks[0]
		if c.ID != "account-reach" || c.Severity != "warning" {
			t.Fatalf("check = %+v", c)
		}
		if !strings.Contains(c.Problem, "1 of this project's enrolled repositories") {
			t.Fatalf("the problem is not the count of uncovered repositories: %s", c.Problem)
		}
		if strings.Contains(c.Problem, "acme/other") {
			t.Fatalf("the problem names a repository, and the count is the whole of it: %s", c.Problem)
		}
		for _, account := range []string{"belong", "bmb"} {
			if strings.Contains(c.Problem, account) || strings.Contains(c.Fix, account) {
				t.Fatalf("the check names the account %q: problem %q, fix %q", account, c.Problem, c.Fix)
			}
		}
		if !strings.Contains(c.Fix, "accounts allow <name> acme/other") {
			t.Fatalf("the fix is not the accounts-allow form: %s", c.Fix)
		}
	})

	t.Run("the problem stays a count with many repositories", func(t *testing.T) {
		lc := &localcfg.Config{
			Repos:          map[string]localcfg.Repo{},
			ClaudeAccounts: map[string]config.ClaudeAccount{"belong": {AllowDataTo: []string{"acme/aurora"}}},
		}
		for _, name := range []string{"aurora", "borealis", "cascade", "delta", "eclipse", "fjord", "glacier", "harbor", "iris", "juno"} {
			lc.Repos["acme/"+name] = localcfg.Repo{}
		}
		checks := doctorAccountReach(lc)
		if len(checks) != 1 {
			t.Fatalf("want the one reach line, got %+v", checks)
		}
		c := checks[0]
		if !strings.Contains(c.Problem, "9 of this project's enrolled repositories") {
			t.Fatalf("the problem is not the count: %s", c.Problem)
		}
		if len(c.Problem) > 140 {
			t.Fatalf("the problem is %d characters, over the ~140 the brief allows: %s", len(c.Problem), c.Problem)
		}
		for name := range lc.Repos {
			if strings.Contains(c.Problem, name) {
				t.Fatalf("the problem lists %q rather than the count: %s", name, c.Problem)
			}
		}
		if !strings.Contains(c.Fix, "accounts allow <name> acme/borealis") {
			t.Fatalf("the fix does not name the first uncovered repository: %s", c.Fix)
		}
	})

	t.Run("every repository reached is silent", func(t *testing.T) {
		if checks := doctorAccountReach(doctorReachConfig()); len(checks) != 0 {
			t.Fatalf("a covered project answers nothing: %+v", checks)
		}
	})

	t.Run("the default account reaches what its entry names", func(t *testing.T) {
		lc := &localcfg.Config{
			Repos: map[string]localcfg.Repo{"acme/aurora": {}},
			ProjectSecrets: map[string]config.ProjectSecret{
				config.ClaudeAccountSecret(config.DefaultClaudeAccount): {AllowDataTo: []string{"acme/aurora"}},
			},
		}
		if checks := doctorAccountReach(lc); len(checks) != 0 {
			t.Fatalf("the default account covers the repository: %+v", checks)
		}
		// The entry reaches another repository, so this one is uncovered.
		lc.ProjectSecrets[config.ClaudeAccountSecret(config.DefaultClaudeAccount)] =
			config.ProjectSecret{AllowDataTo: []string{"acme/elsewhere"}}
		if checks := doctorAccountReach(lc); len(checks) != 1 {
			t.Fatalf("want the one reach line, got %+v", checks)
		}
	})

	t.Run("an account with no list covers nothing", func(t *testing.T) {
		lc := &localcfg.Config{
			Repos:          map[string]localcfg.Repo{"acme/aurora": {}},
			ClaudeAccounts: map[string]config.ClaudeAccount{"empty": {}},
		}
		if checks := doctorAccountReach(lc); len(checks) != 1 {
			t.Fatalf("an empty account list reaches nothing: %+v", checks)
		}
	})

	t.Run("no repository enrolled is silent", func(t *testing.T) {
		lc := doctorReachConfig()
		lc.Repos = nil
		if checks := doctorAccountReachChecks(lc); len(checks) != 0 {
			t.Fatalf("an empty enrolment answers nothing: %+v", checks)
		}
	})

	t.Run("a project with no account is silent", func(t *testing.T) {
		// Nothing to compare a repository against, and a project with no
		// credential at all is doctor's other account checks' to report.
		lc := &localcfg.Config{Repos: map[string]localcfg.Repo{"acme/aurora": {}}}
		if checks := doctorAccountReach(lc); len(checks) != 0 {
			t.Fatalf("a project that defines no account answers nothing: %+v", checks)
		}
	})

	t.Run("the profile-account coverage check is gone", func(t *testing.T) {
		// The profile admits acme/aurora and names bmb, whose own list is
		// acme/other: the old check warned here, and no account-reach line
		// does, because every enrolled repository is reached by some account.
		lc := doctorReachConfig()
		lc.Pools = nil
		lc.Profiles = map[string]config.JobProfile{
			"standard": {AllowRepos: []string{"acme/aurora"}, ClaudeAccounts: []string{"bmb"}},
		}
		checks := doctorAccountReachChecks(lc)
		for _, c := range checks {
			if c.ID == "profile-account-covered" {
				t.Fatalf("the retired check is still produced: %+v", c)
			}
		}
		if len(checks) != 0 {
			t.Fatalf("want no line, got %+v", checks)
		}
	})
}
