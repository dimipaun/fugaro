package credsvc

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

type repoAnswer struct{ status int }

func (a *repoAnswer) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: a.status,
		Body:       io.NopCloser(strings.NewReader(`{"project":{"uuid":"{p}","key":"CORE"}}`)),
	}, nil
}

// projectServer is an installation whose every list names project core alone.
func projectServer(t *testing.T, answer *repoAnswer) (*fakePolicy, func() *Server) {
	project := []string{"bitbucket/acme/core/*"}
	policy := &fakePolicy{shared: &projectpolicy.Policy{
		AllowRepos:     project,
		JobShapes:      map[string]projectpolicy.JobShape{projectpolicy.DefaultJobShapeName: {}},
		BitbucketToken: &projectpolicy.BitbucketToken{AllowRepos: []string{"bitbucket/acme/*"}},
	}, sharedFound: true}
	doc := config.BitbucketSecret + ": " + fakeCred(t, "bb") + "\n"
	// No Selector: the legacy bundle entry serves, and projects holds the answers.
	return policy, func() *Server {
		client := &http.Client{Transport: answer}
		return &Server{
			cfg: Config{
				Policy:  policy,
				Bundles: &BundleLoader{Source: &scriptedSource{docs: [][]byte{[]byte(doc)}}},
				Client:  client,
			},
			projects: bitbucketTokens{client: client},
		}
	}
}

func TestAdmitsResolverErrorRefuses(t *testing.T) {
	const repo = "bitbucket/acme/app"
	project := []string{"bitbucket/acme/core/*"}
	answer := &repoAnswer{}
	policy, newServer := projectServer(t, answer)
	ctx := context.Background()
	for _, c := range []struct {
		status int
		ok     bool
		failed bool
	}{
		{http.StatusOK, true, false},
		{http.StatusForbidden, false, false},
		{http.StatusInternalServerError, false, true},
		{http.StatusTooManyRequests, false, true},
	} {
		answer.status = c.status
		ok, err := newServer().admits(ctx, nil, project, repo)
		if ok != c.ok || (err != nil) != c.failed {
			t.Errorf("admits on %d = %v, %v", c.status, ok, err)
		}
		ok, err = newServer().policyAdmits(ctx, policy.shared, "", repo)
		if ok != c.ok || (err != nil) != c.failed {
			t.Errorf("policyAdmits on %d = %v, %v", c.status, ok, err)
		}
	}
	// A plain pattern reads nothing.
	reads := policy.sharedReads
	if ok, err := newServer().admits(ctx, nil, []string{"bitbucket/acme/*"}, repo); !ok || err != nil || policy.sharedReads != reads {
		t.Errorf("plain pattern: %v, %v", ok, err)
	}
}
