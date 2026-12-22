package projectpolicy

import "testing"

func TestJobEntryForWorkflowKeyWins(t *testing.T) {
	p := &Policy{
		RepoImages:     RepoImages{"github/acme/app": "repo"},
		WorkflowImages: WorkflowImages{"github/acme/app/web": "web"},
	}
	if got := p.JobEntryFor("github", "Acme/App", "web"); got != "web" {
		t.Fatalf("JobEntryFor = %q, want web: the workflow's key beats the repository's", got)
	}
}

func TestJobEntryForFallsBackToRepoImages(t *testing.T) {
	p := &Policy{
		RepoImages:     RepoImages{"github/acme/app": "repo"},
		WorkflowImages: WorkflowImages{"github/acme/app/web": "", "github/acme/app/api": "api"},
	}
	if got := p.JobEntryFor("github", "acme/app", "web"); got != "repo" {
		t.Fatalf("empty key: JobEntryFor = %q, want repo", got)
	}
	if got := p.JobEntryFor("github", "acme/app", "other"); got != "repo" {
		t.Fatalf("no key: JobEntryFor = %q, want repo", got)
	}
	legacy := &Policy{ImageMap: ImageMap{"acme/app": "old"}}
	if got := legacy.JobEntryFor("github", "acme/app", "web"); got != "old" {
		t.Fatalf("image_map: JobEntryFor = %q, want old", got)
	}
}

func TestJobEntryForFallsBackToTheDefault(t *testing.T) {
	p := &Policy{WorkflowImages: WorkflowImages{"github/acme/app/web": "web"}}
	if got := p.JobEntryFor("github", "acme/other", "web"); got != p.DefaultEntry() {
		t.Fatalf("JobEntryFor = %q, want the default %q", got, p.DefaultEntry())
	}
	if got := (*Policy)(nil).JobEntryFor("github", "acme/app", "web"); got != "" {
		t.Fatalf("nil policy: JobEntryFor = %q, want empty", got)
	}
	if got := p.JobEntryFor("github", "acme/app", "a/b"); got != "" {
		t.Fatalf("workflow with a slash: JobEntryFor = %q, want empty", got)
	}
}

func TestJobEntryForEmptyWorkflow(t *testing.T) {
	p := &Policy{
		RepoImages:     RepoImages{"github/acme/app": "repo"},
		WorkflowImages: WorkflowImages{"github/acme/app/": "x", "github/acme/app/web": "web"},
	}
	if got := p.JobEntryFor("github", "acme/app", ""); got != "repo" {
		t.Fatalf("JobEntryFor = %q, want repo: an empty workflow skips the workflow key", got)
	}
}
