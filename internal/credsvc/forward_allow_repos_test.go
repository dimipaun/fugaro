package credsvc

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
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
