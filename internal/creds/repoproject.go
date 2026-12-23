package creds

// The two project routes' wire (docs/bitbucket-project-patterns/contract.md):
// a run asks for its own repositories' projects, a person for the repositories
// and pins they name. These are the service's decode and encode targets too.

import "context"

const (
	// RunProjectsPath is the run route.
	RunProjectsPath = "/v1/bitbucket/run-projects"
	// PersonProjectsPath is the person route.
	PersonProjectsPath = "/v1/bitbucket/projects"
)

// A failed or unbudgeted lookup is never "none": that repository is left out of
// the answer, and a client's resolver returns an error for an asked repository
// that is missing.

// RepositoryProject is one repository's project: a canonical
// "bitbucket/<ws>/<slug>", with no key and UUID where the answer is "none".
type RepositoryProject struct {
	Repository string `json:"repository"`
	Key        string `json:"key,omitempty"`
	UUID       string `json:"uuid,omitempty"`
}

// RunProjectsRequest is empty: the run identity alone names the repositories.
type RunProjectsRequest struct{}

// RunProjectsAnswer holds the signed repository and the signed context list.
type RunProjectsAnswer struct {
	Repositories []RepositoryProject `json:"repositories,omitempty"`
}

// PinQuestion asks for the UUID of project "<ws>/<key>", proved by one
// repository of it.
type PinQuestion struct {
	Project    string `json:"project"`
	Repository string `json:"repository"`
}

// PersonProjectsRequest names canonical repositories, and pins to learn: at
// most 256 of the two together.
type PersonProjectsRequest struct {
	Repositories []string      `json:"repositories,omitempty"`
	Pins         []PinQuestion `json:"pins,omitempty"`
}

// PersonProjectsAnswer answers each named repository, and each pin whose
// repository is in that project, spelled as bitbucket_project_pins is.
type PersonProjectsAnswer struct {
	Repositories []RepositoryProject `json:"repositories,omitempty"`
	Pins         map[string]string   `json:"pins,omitempty"`
}

// RunProjectsClient asks the run route.
type RunProjectsClient interface {
	RunProjects(ctx context.Context) (RunProjectsAnswer, error)
}

// PersonProjectsClient asks the person route.
type PersonProjectsClient interface {
	PersonProjects(ctx context.Context, req PersonProjectsRequest) (PersonProjectsAnswer, error)
}
