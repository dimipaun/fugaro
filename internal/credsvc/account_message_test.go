package credsvc

import (
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// The accounts' own lists are retired (D4200), so a refusal must not send the
// operator to a command that no longer exists.
func TestNoAccountServesNamesNoRemovedCommand(t *testing.T) {
	for name, doc := range map[string]string{
		"project admits the repository": testPolicyDocAccounts("auto", ownerAccounts(testRepo)),
		"project does not admit it":     testPolicyDocAllowRepos(`["`+testOtherRepo+`"]`, ownerAccounts(testRepo)),
	} {
		t.Run(name, func(t *testing.T) {
			msg := (&Server{}).noAccountServesMessage(context.Background(), decodeTestPolicy(t, doc), testRepo)
			for _, gone := range []string{"accounts allow", "accounts deny", "allow_data_to"} {
				if strings.Contains(msg, gone) {
					t.Errorf("message names %q: %s", gone, msg)
				}
			}
			if !strings.Contains(msg, projectpolicy.RepoName(testRepo)) {
				t.Errorf("message does not name the repository: %s", msg)
			}
			if len(msg) > 140 {
				t.Errorf("message is %d characters, want 140 at most: %s", len(msg), msg)
			}
		})
	}
}
