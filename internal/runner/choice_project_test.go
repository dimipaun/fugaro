package runner

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// choiceRun is an admitted bitbucket run whose account "team" is bounded by a
// project pattern, holding the service's answer.
func choiceRun(t *testing.T, answer string) (*run, *projectRoute) {
	t.Helper()
	route := &projectRoute{answer: answer}
	r := bitbucketProjectRun(t, projectpolicy.DefaultJobShapeName, []string{"bitbucket/acme/*"}, route)
	r.projPolicy.policy.Accounts = map[string]projectpolicy.Account{"team": {AllowDataTo: corePattern}}
	if err := r.admissionCheck(context.Background()); err != nil {
		t.Fatal(err)
	}
	return r, route
}

func TestAccountChoiceProjectPattern(t *testing.T) {
	ctx := context.Background()
	for answer, want := range map[string]bool{inCore: true, inArchive: false, inNone: false} {
		r, route := choiceRun(t, answer)
		walk, err := r.stageAccountCandidates(ctx)
		if err != nil || slices.Contains(walk, "team") != want {
			t.Errorf("answer %s: walk = %v, %v, want team listed: %v", answer, walk, err, want)
		}
		if err := r.admitStageAccount(ctx, r.projPolicy.policy, "review", "team", "other"); (err == nil) != want {
			t.Errorf("answer %s: the repointed stage: %v, want admitted: %v", answer, err, want)
		}
		if route.asks != 1 {
			t.Errorf("answer %s: asks = %d, want the one held answer", answer, route.asks)
		}
	}
	r, _ := choiceRun(t, inCore)
	boom := errors.New("boom")
	r.projects = &runProjects{err: boom}
	if walk, err := r.stageAccountCandidates(ctx); !errors.Is(err, boom) {
		t.Errorf("walk = %v, %v, want the resolver's error", walk, err)
	}
	if err := r.admitStageAccount(ctx, r.projPolicy.policy, "review", "team", "other"); !errors.Is(err, boom) {
		t.Errorf("the repointed stage: %v, want the resolver's error", err)
	}
}

func TestPoolChoiceProjectPattern(t *testing.T) {
	ctx := context.Background()
	member := config.PoolMember{Name: "team", Type: config.CredentialTypeClaudeOAuth}
	for answer, want := range map[string]bool{inCore: true, inArchive: false, inNone: false} {
		r, _ := choiceRun(t, answer)
		if admits, why, err := r.poolMemberAdmits(ctx, member); err != nil || admits != want {
			t.Errorf("answer %s: admits = %v %q %v, want %v", answer, admits, why, err, want)
		}
	}
	r, _ := choiceRun(t, inCore)
	boom := errors.New("boom")
	r.projects = &runProjects{err: boom}
	if admits, _, err := r.poolMemberAdmits(ctx, member); admits || !errors.Is(err, boom) {
		t.Errorf("admits = %v, %v, want the resolver's error", admits, err)
	}
}

// The token block alone names a project here, so only proxiedBitbucket can
// report the missing answer: allow_repos admits without one.
func TestProxiedProjectAskUnanswered(t *testing.T) {
	r := bitbucketProjectRun(t, projectpolicy.DefaultJobShapeName, []string{"bitbucket/acme/*"}, &projectRoute{answer: "{}"})
	r.projPolicy.policy.BitbucketToken = &projectpolicy.BitbucketToken{AllowRepos: corePattern, Proxy: true}
	err := r.admissionCheck(context.Background())
	if err == nil || !strings.Contains(err.Error(), "did not answer") {
		t.Fatalf("err = %v, want the unanswered repository", err)
	}
}

// inCore answers UUID {u}: a pin to another one holds the key to its old project.
func TestChoiceHoldsPins(t *testing.T) {
	ctx := context.Background()
	member := config.PoolMember{Name: "team", Type: config.CredentialTypeClaudeOAuth}
	for pin, want := range map[string]bool{"{u}": true, "{other}": false} {
		r, _ := choiceRun(t, inCore)
		r.projPolicy.policy.BitbucketProjectPins = projectpolicy.ProjectPins{"acme/core": pin}
		walk, err := r.stageAccountCandidates(ctx)
		if err != nil || slices.Contains(walk, "team") != want {
			t.Errorf("pin %s: walk = %v, %v, want team listed: %v", pin, walk, err, want)
		}
		if err := r.admitStageAccount(ctx, r.projPolicy.policy, "review", "team", "other"); (err == nil) != want {
			t.Errorf("pin %s: the repointed stage: %v, want admitted: %v", pin, err, want)
		}
		if admits, why, err := r.poolMemberAdmits(ctx, member); err != nil || admits != want {
			t.Errorf("pin %s: admits = %v %q %v, want %v", pin, admits, why, err, want)
		}
	}
}
