package infra

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
)

func TestTeardownKnowsOnlyFugarosSecrets(t *testing.T) {
	const repo = "acme-app-0123456789abcdef"
	labels := func(kv ...string) map[string]string {
		m := map[string]string{}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}
	mine := func(extra ...string) map[string]string {
		return labels(append([]string{"fugaro", "managed"}, extra...)...)
	}
	for _, c := range []struct {
		id     string
		labels map[string]string
		want   bool
	}{
		{gcp.ProjectSecretID("acme", "token"), mine("fugaro_project", "acme", "fugaro_secret", "token"), true},
		{gcp.ProjectSecretID("acme", "token"), mine("fugaro_project", "acme", "fugaro_retired", "token"), true},
		{gcp.SecretID(repo, "token"), mine("fugaro_repo", repo, "fugaro_secret", "token"), true},
		{"fugaro_p_deploy", labels("fugaro_scope", "shared", "fugaro_workflow_secret", "true"), true},
		{"fugaro_u_123_claude-oauth-token", labels("fugaro_scope", "user", "fugaro_owner_sub", "123"), true},
		{"fugaro_u_123_claude-oauth-token", labels("fugaro_scope", "user", "fugaro_owner_sub", "456"), false},
		{"fugaro_p_deploy", nil, false},
		{gcp.ProjectSecretID("borealis", "token"), mine("fugaro_project", "borealis", "fugaro_secret", "token"), false},
		{"fugaro_p_deploy", labels("fugaro_scope", "shared", "fugaro_project", "borealis"), false},
		{"my-token", mine("fugaro_project", "acme", "fugaro_secret", "token"), false},
		{gcp.SecretID(repo, "token"), labels("fugaro_repo", repo, "fugaro_secret", "token"), false},
		{"my-token", nil, false},
	} {
		if got := fugaroSecret("acme", c.id, c.labels); got != c.want {
			t.Errorf("%s %v: %v", c.id, c.labels, got)
		}
	}
}
