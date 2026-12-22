package config

import "testing"

func TestAllowDataToProjectForm(t *testing.T) {
	entry := func(r string) map[string]ProjectSecret {
		return map[string]ProjectSecret{BitbucketSecret: {AllowDataTo: []string{r}}}
	}
	workflow := func(r string) map[string]ProjectSecret {
		return map[string]ProjectSecret{"db-password": {AllowDataTo: []string{r}}}
	}
	for _, r := range []string{"ws/CORE/*", "ws/core/api-*", "ws/core/app"} {
		if ps := ValidateProjectSecrets(entry(r)); len(ps) != 0 {
			t.Errorf("project_secrets %q refused: %v", r, ps)
		}
		if ps := ValidateWorkflowSecrets(workflow(r)); len(ps) != 0 {
			t.Errorf("workflow_secrets %q refused: %v", r, ps)
		}
	}
	for _, r := range []string{"*/core/*", "ws/*/app", "ws/co*/app", "ws//app", "ws/../app", "ws/core/a*b*c*", "ws/core/a/b"} {
		if len(ValidateProjectSecrets(entry(r))) == 0 {
			t.Errorf("project_secrets %q accepted", r)
		}
		if len(ValidateWorkflowSecrets(workflow(r))) == 0 {
			t.Errorf("workflow_secrets %q accepted", r)
		}
	}
}

func TestAllowsDataProjectOnlyBitbucket(t *testing.T) {
	secrets := map[string]ProjectSecret{"s": {AllowDataTo: []string{"Ws/Core/api-*"}}}
	in := RepoProject{Key: "CORE", UUID: "{u1}"}
	pinned := map[string]string{"ws/core": "{U1}"}
	for _, c := range []struct {
		name, repo, provider string
		project              RepoProject
		pins                 map[string]string
		want                 bool
	}{
		{"key", "ws/api-a", "bitbucket", in, nil, true},
		{"github", "ws/api-a", "github", in, nil, false},
		{"other repo", "ws/web", "bitbucket", in, nil, false},
		{"other workspace", "x/api-a", "bitbucket", in, nil, false},
		{"other project", "ws/api-a", "bitbucket", RepoProject{Key: "OLD", UUID: "{u2}"}, nil, false},
		{"unknown project", "ws/api-a", "bitbucket", RepoProject{}, nil, false},
		{"pin", "ws/api-a", "bitbucket", in, pinned, true},
		{"reused key", "ws/api-a", "bitbucket", RepoProject{Key: "CORE", UUID: "{u2}"}, pinned, false},
		{"renamed key", "ws/api-a", "bitbucket", RepoProject{Key: "NEW", UUID: "{u1}"}, pinned, true},
		{"empty pin", "ws/api-a", "bitbucket", RepoProject{Key: "CORE"}, map[string]string{"ws/core": ""}, false},
	} {
		if got := AllowedForProjectSecretIn(secrets, "s", c.repo, c.provider, c.project, c.pins); got != c.want {
			t.Errorf("%s: project secret = %v, want %v", c.name, got, c.want)
		}
		if got := AllowedForWorkflowSecretIn(secrets, "s", c.repo, c.provider, c.project, c.pins); got != c.want {
			t.Errorf("%s: workflow secret = %v, want %v", c.name, got, c.want)
		}
	}
	// Without the project, the entry is neither a project pattern nor a path.
	for _, repo := range []string{"ws/api-a", "Ws/Core/api-a"} {
		if secrets["s"].AllowsData(repo) {
			t.Errorf("AllowsData(%q) admitted by a project entry", repo)
		}
	}
}

func TestBitbucketTokenCoverageUnchanged(t *testing.T) {
	const r = "ws/core/*"
	if invalidAllowDataToEntry(r) == "" {
		t.Fatal("the shared entry rule takes a project: bitbucket_tokens and claude_accounts would too")
	}
	if _, msg := bitbucketCoverageForm(r); msg == "" {
		t.Fatal("bitbucket_tokens coverage took a project entry")
	}
}
