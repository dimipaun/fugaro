package credsvc

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/routing"
)

// sourcesWithoutAdmit are the three single-credential kinds as the A6
// migration writes them: no admit list at all.
func sourcesWithoutAdmit() []routing.Source {
	return []routing.Source{
		{Kind: routing.KindAnthropic},
		{Kind: routing.KindProvider, Provider: "acme"},
		{Kind: routing.KindVertex},
	}
}

func TestChainSourceGatedByAllowRepos(t *testing.T) {
	for _, src := range sourcesWithoutAdmit() {
		t.Run(string(src.Kind), func(t *testing.T) {
			s := chainFixture(t, nil)
			for _, repo := range []string{testRepo, testOtherRepo} {
				if !sourceAdmits(s.policy.shared, repo) {
					t.Errorf("%s with no admit list refuses %s, want it served: allow_repos is the gate (D4209)", src.Kind, repo)
				}
			}
		})
	}
}

func TestChainSourceRefusesOutsideAllowRepos(t *testing.T) {
	s := chainFixture(t, nil)
	s.policy.shared.AllowRepos = []string{testOtherRepo}
	if sourceAdmits(s.policy.shared, testRepo) {
		t.Errorf("%s is admitted, which allow_repos does not admit", testRepo)
	}
	if sourceAdmits(nil, testRepo) {
		t.Error("a nil policy admits a repository, want the fail-closed refusal")
	}
	if sourceAdmits(s.policy.shared, "") {
		t.Error("an empty repository is admitted")
	}

	table := routing.Table{{Match: testModel, Chain: []routing.Source{chainKey()}}}
	s = chainFixture(t, table)
	s.policy.shared.AllowRepos = []string{testOtherRepo}
	paidOnTheChain(t, s)
	s.policy.shared.AllowRepos = []string{testOtherRepo}
	w := s.walk(t, callBody("outside"), chainBinding(coverage(table[0].Chain...), ""))
	wantChainSkipped(t, w.plan, ReasonNotAdmitted)
}

func TestChainSourceServesEveryAdmittedRepo(t *testing.T) {
	key := routing.Source{Kind: routing.KindAnthropic}
	table := routing.Table{{Match: testModel, Chain: []routing.Source{key}}}
	s := chainFixture(t, table)
	paidOnTheChain(t, s)
	installTable(t, table)
	w := s.walk(t, callBody("admitted"), chainBinding(coverage(key), ""))
	if got := w.picked(t); got.Tier != creds.TierB {
		t.Errorf("a key source with no admit list served %q (tier %s), want the repository's paid key", got.Name, got.Tier)
	}
}
