package runner

import (
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
)

func TestRunnerAccountRefusalNamesAllowRepos(t *testing.T) {
	p := servingPolicy([]string{config.DefaultClaudeAccount}, map[string][]string{
		config.DefaultClaudeAccount: {"github/other/repo"},
	})
	notAdmitted := reachRun(t, p).admitStageAccount(context.Background(), p, "review", config.DefaultClaudeAccount, "team-b")
	if notAdmitted == nil {
		t.Fatal("admitStageAccount admitted a repository the account's reach omits")
	}
	unnamed := reachRun(t, p)
	unnamed.spec.Repo = "acme/other" // its slug no longer names the run's repository
	unnamedErr := unnamed.admitStageAccount(context.Background(), p, "review", config.DefaultClaudeAccount, "team-b")
	msgs := map[string]string{
		"admitStageAccount":  notAdmitted.Error(),
		"accountHeldRefusal": accountHeldRefusal("a", "b"),
		"poolSkip":           poolSkipNotAdmitted,
		"skippedMembers":     skippedMembers([]credsvc.Tried{{Name: "belong", Reason: credsvc.ReasonNotAdmitted}}),
	}
	if unnamedErr != nil {
		msgs["admitStageAccount unnamed repo"] = unnamedErr.Error()
	} else {
		t.Error("admitStageAccount did not refuse a repository the policy cannot name")
	}
	for name, m := range msgs {
		if !strings.Contains(m, "allow_repos") || strings.Contains(m, "allow_data_to") {
			t.Errorf("%s = %q; want it to name allow_repos and not allow_data_to", name, m)
		}
		if len(m) > 140 {
			t.Errorf("%s is %d chars; want one line of at most 140: %q", name, len(m), m)
		}
	}
}
