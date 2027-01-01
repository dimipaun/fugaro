package cli

//fugaro:labels access

import (
	"context"
	"errors"
	"slices"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

const projectRepo = proxiedRepo

var projectSecret = config.ProjectSecret{AllowDataTo: []string{"workspace-a/core/*"}}

func projectSecretConfig(name string) *localcfg.Config {
	secrets := map[string]config.ProjectSecret{name: projectSecret}
	return &localcfg.Config{
		Repos:           map[string]localcfg.Repo{projectRepo: {Provider: "bitbucket"}},
		ProjectSecrets:  secrets,
		WorkflowSecrets: secrets,
	}
}

func TestValidateWorkflowSecretProjectPattern(t *testing.T) {
	lc := projectSecretConfig("npm-token")
	for name, tc := range map[string]struct {
		f       *fakeProjects
		offline bool
		want    bool
		note    bool
	}{
		"in the project":  {f: &fakeProjects{keys: map[string]string{projectCanon: "CORE"}}, want: true},
		"another project": {f: &fakeProjects{keys: map[string]string{projectCanon: "archive"}}},
		"failed lookup":   {f: &fakeProjects{err: errors.New("boom")}, want: true, note: true},
		"offline":         {f: &fakeProjects{}, offline: true, want: true, note: true},
	} {
		useFakeProjects(t, tc.f)
		var note []config.Problem
		got := workflowSecretAdmitted(context.Background(), lc, "bitbucket", projectRepo, tc.offline, &note)("npm-token")
		if got != tc.want || (len(note) == 1) != tc.note {
			t.Errorf("%s: admitted %v, note %v", name, got, note)
		}
		if tc.offline && len(tc.f.asked) != 0 {
			t.Errorf("%s: asked %v", name, tc.f.asked)
		}
	}
}

func TestSecretReachProjectPattern(t *testing.T) {
	for key, want := range map[string]bool{"core": true, "archive": false} {
		useFakeProjects(t, &fakeProjects{keys: map[string]string{projectCanon: key}})
		p := &copyPlan{lc: projectSecretConfig(config.AnthropicSecret)}
		if got, err := p.projectKeyReaches(context.Background(), projectRepo); err != nil || got != want {
			t.Errorf("project %s: reaches %v, %v", key, got, err)
		}
	}
	useFakeProjects(t, &fakeProjects{err: errors.New("boom")})
	p := &copyPlan{lc: projectSecretConfig(config.AnthropicSecret)}
	if got, err := p.projectKeyReaches(context.Background(), projectRepo); got || err == nil {
		t.Errorf("failed lookup: reaches %v, %v", got, err)
	}

	secrets := map[string]config.ProjectSecret{config.AnthropicSecret: projectSecret}
	for _, allow := range [][]string{nil, {"bitbucket/workspace-a/*"}} {
		accounts, warns, err := projectpolicy.DeriveOwnAccountsAdmitting(nil, secrets, nil, allow)
		if err != nil || len(warns) != 0 {
			t.Fatalf("derive: %v, %v", warns, err)
		}
		got := accounts[config.AnthropicKeyAccount].AllowDataTo
		if want := []string{"bitbucket/workspace-a/core/*"}; !slices.Equal(got, want) {
			t.Errorf("allow_repos %v: published %v, want %v", allow, got, want)
		}
	}
}

func TestSettingsAccessProjectPattern(t *testing.T) {
	in := accesslib.Input{AllowRepos: settingsAccessEveryRepo, Grants: []accesslib.Grant{{
		User: accessOperator, Role: accesslib.RoleAdmin,
		Scope: accesslib.Scope{Kind: accesslib.ScopeRepos, Repos: []string{"bitbucket/workspace-a/core/*"}},
	}}}
	userPairAs(t, accessOperator)
	for name, tc := range map[string]struct {
		f  *fakeProjects
		ok bool
	}{
		"in the project":  {&fakeProjects{keys: map[string]string{projectCanon: "core"}}, true},
		"another project": {&fakeProjects{keys: map[string]string{projectCanon: "archive"}}, false},
		"failed lookup":   {&fakeProjects{err: errors.New("boom")}, false},
	} {
		useFakeProjects(t, tc.f)
		err := settingsAccessJudge(context.Background(), &localcfg.Config{}, in, newBBProjects(&localcfg.Config{}), accesslib.ActionManageRepo, "settings set",
			func() (string, error) { return projectCanon, nil })
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v, want allowed %v", name, err, tc.ok)
		}
	}
}

// A published pin holds both readers to its project though the key still
// matches.
func TestSecretReachAndSettingsAccessHoldPins(t *testing.T) {
	grant := accesslib.Grant{User: accessOperator, Role: accesslib.RoleAdmin,
		Scope: accesslib.Scope{Kind: accesslib.ScopeRepos, Repos: []string{"bitbucket/workspace-a/core/*"}}}
	userPairAs(t, accessOperator)
	for uuid, want := range map[string]bool{"{p1}": true, "{p9}": false} {
		f := &fakeProjects{keys: map[string]string{projectCanon: "core"}, repoUUIDs: map[string]string{projectCanon: uuid}}
		useFakeProjects(t, f)
		lb := newLaunchBudget(t, "enforce")
		publishPolicy(t, lb, `{"version":16,"allow_repos":["*"],"bitbucket_project_pins":{"workspace-a%2Fcore":"{p1}"}}`)
		lc := fileEnv(t, lb.cloudFixture).lc
		cfg := projectSecretConfig(config.AnthropicSecret)
		lc.Repos, lc.ProjectSecrets = cfg.Repos, cfg.ProjectSecrets

		p := &copyPlan{lc: lc}
		if got, err := p.projectKeyReaches(context.Background(), projectRepo); err != nil || got != want {
			t.Errorf("UUID %s: reaches %v, %v, want %v", uuid, got, err, want)
		}
		in := accesslib.Input{AllowRepos: settingsAccessEveryRepo, Grants: []accesslib.Grant{grant},
			ProjectPins: map[string]string{"workspace-a/core": "{p1}"}}
		err := settingsAccessJudge(context.Background(), &localcfg.Config{}, in, newBBProjects(lc), accesslib.ActionManageRepo, "settings set",
			func() (string, error) { return projectCanon, nil })
		if (err == nil) != want {
			t.Errorf("UUID %s: settings access %v, want allowed %v", uuid, err, want)
		}
	}
}
