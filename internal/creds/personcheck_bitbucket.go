package creds

import (
	"context"
	"strings"
)

// PersonCheckBitbucketProject is one project of a listed workspace: its key and
// UUID, and the canonical names allow_repos admits in it, possibly none.
type PersonCheckBitbucketProject struct {
	Key          string   `json:"key"`
	UUID         string   `json:"uuid"`
	Repositories []string `json:"repositories,omitempty"`
}

// BitbucketRepositories lists workspace through the service: every project, the
// admitted names, and how many listed repositories were not admitted.
func (s *ServicePersonCheck) BitbucketRepositories(ctx context.Context, workspace string) ([]PersonCheckBitbucketProject, int, error) {
	ans, err := s.call(ctx, PersonCheckRequest{Check: PersonCheckBitbucketRepos, Workspace: workspace})
	return ans.BitbucketProjects, ans.NotAdmitted, err
}

// workspaceShape is the client's screen; the service holds the slug rule.
func workspaceShape(ws string) bool {
	return ws != "" && !strings.ContainsAny(ws, "/ \t\r\n")
}
