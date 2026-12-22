package credsvc

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

func TestLocalRunsRoutes(t *testing.T) {
	for _, path := range []string{"/v1/identity/claim", "/v1/messages", "/pause", BitbucketProxyPrefix + "acme/app.git/info/refs"} {
		if !LocalRunRoute(path, projectpolicy.LocalRunsNoSecrets) {
			t.Errorf("%s is refused", path)
		}
	}
	for _, path := range []string{SignPath, VerifyPath, SlipPath, GitHubReadPath, MergeMintPath, "/v1/identity/ticket",
		WorkflowSecretsPath, "/v1/messages/", BitbucketProxyPrefix + "../act"} {
		if LocalRunRoute(path, projectpolicy.LocalRunsNoSecrets) {
			t.Errorf("%s is admitted", path)
		}
	}
	if !LocalRunRoute(WorkflowSecretsPath, projectpolicy.LocalRunsAll) {
		t.Error("workflow secrets are refused under all")
	}
}
