package credsvc

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

func TestForwardStillGatesAllowRepos(t *testing.T) {
	shared := &projectpolicy.Policy{AllowRepos: []string{testRepo}}
	for _, allow := range [][]string{nil, {testOtherRepoPath}} {
		p := projectpolicy.Provider{ModelProvider: config.ModelProvider{AllowDataTo: allow}}
		if _, why := providerRepoAllowed(shared, "p", p, testRepo); why != "" {
			t.Errorf("allow_data_to %v: admitted repo refused: %s", allow, why)
		}
		if _, why := providerRepoAllowed(shared, "p", p, testOtherRepo); why == "" {
			t.Errorf("allow_data_to %v: repo outside allow_repos served", allow)
		}
	}
}

func TestTheOfferingGatesAllowRepos(t *testing.T) {
	s, _ := projectEntrySvc(t,
		strings.Replace(projectEntryPolicy(routedBudget(testModel, routedModel), projectEntryProvider(routedProvider, "")),
			`"allow_repos": ["`+testRepo+`", "`+testOtherRepo+`"]`, `"allow_repos": ["`+testRepo+`"]`, 1),
		projectEntryBundle(t, routedProvider))
	b, err := ParseBundle(projectEntryBundle(t, routedProvider))
	if err != nil {
		t.Fatal(err)
	}
	name := projectEntryKeyFor(t, routedProvider)
	has := func(repoPath, canonical string) bool {
		return slices.ContainsFunc(ownNamedEntries(nil, s.policy.shared, b, testSlug(t, repoPath), canonical),
			func(c creds.Credential) bool { return c.Name == name })
	}
	if !has(testRepoPath, testRepo) {
		t.Error("an admitted repository is not offered the project entry")
	}
	if has(testOtherRepoPath, testOtherRepo) {
		t.Error("a repository outside allow_repos is offered the project entry")
	}
}
