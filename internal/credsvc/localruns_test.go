package credsvc

import (
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

func TestLocalRunsListsPinned(t *testing.T) {
	routes := []string{
		"/v1/identity/claim", "/v1/storage/token", "/v1/github/installation-token", "/v1/github/context-tokens", "/v1/slip/claim",
		"/v1/messages", "/v1/messages/count_tokens", "/v1/messages/ready", "/v1/provider/v1/messages", "/v1/provider/v1/messages/count_tokens",
		"/v1/workspace/keep-warm", "/v1/bitbucket/proxy/", "/v1/bitbucket/run-projects", "/v1/followup/trust", "/pause", "/v1/workflow-secrets",
	}
	if got := LocalRunRoutes(); !slices.Equal(got, routes) {
		t.Errorf("routes = %q", got)
	}
	headers := []string{"X-Fugaro-Person-Proxy", "X-Fugaro-Person-Identity", "X-Fugaro-Build"}
	if got := LocalRunRefusedHeaders(); !slices.Equal(got, headers) {
		t.Errorf("headers = %q", got)
	}
}

func TestLocalRunsRoutes(t *testing.T) {
	for _, path := range []string{"/v1/identity/claim", "/v1/messages", "/pause", BitbucketProxyPrefix + "acme/app.git/info/refs"} {
		if !LocalRunRoute(path, projectpolicy.LocalRunsNoSecrets) {
			t.Errorf("%s is refused", path)
		}
	}
	for _, path := range []string{SignPath, VerifyPath, SlipPath, GitHubReadPath, MergeMintPath, BitbucketMergePath, BitbucketDraftPath, "/v1/identity/ticket",
		WorkflowSecretsPath, "/v1/messages/", BitbucketProxyPrefix + "../act"} {
		if LocalRunRoute(path, projectpolicy.LocalRunsNoSecrets) {
			t.Errorf("%s is admitted", path)
		}
	}
	if !LocalRunRoute(WorkflowSecretsPath, projectpolicy.LocalRunsAll) {
		t.Error("workflow secrets are refused under all")
	}
}
