package credsvc

import (
	"encoding/json"
	"testing"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/task"
)

func slugOf(t *testing.T, repo string) string {
	slug, err := task.Slug(gitprov.KindGitHub, repo)
	if err != nil {
		t.Fatal(err)
	}
	return slug
}

func TestLabelRefusalCarriesItsReason(t *testing.T) {
	for _, tc := range []struct{ name, body, reason, repository string }{
		{"unknown repository", labelBody("acme/elsewhere", creds.LabelActionList, "", 0, ""), "unknown-repository", slugOf(t, "acme/elsewhere")},
		{"unreadable call", `{`, "bad-request", ""},
		{"foreign label", labelBody(testRepoPath, creds.LabelActionEnsure, "bug", 0, ""), "bad-request", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := labelRouteSvc(t)
			_, body := s.labelCall(t, tc.body)
			var e WireError
			if err := json.Unmarshal(body, &e); err != nil || e.Reason != tc.reason {
				t.Errorf("answer %s, want reason %q", body, tc.reason)
			}
			line := s.onlyAuditLine(t)
			if got := auditField(line, "reason"); got != tc.reason {
				t.Errorf("audit reason %q, want %q", got, tc.reason)
			}
			if got := auditField(line, "repository"); got != tc.repository {
				t.Errorf("audit repository %q, want %q", got, tc.repository)
			}
		})
	}
}
