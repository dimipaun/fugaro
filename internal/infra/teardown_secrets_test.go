package infra

import (
	"context"
	"slices"
	"strings"
	"testing"

	"google.golang.org/api/option"
	secretmanager "google.golang.org/api/secretmanager/v1"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/intake"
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
		// unsigned has no created-by annotation.
		unsigned bool
	}{
		{gcp.ProjectSecretID("acme", "token"), mine("fugaro_project", "acme", "fugaro_secret", "token"), true, false},
		{gcp.ProjectSecretID("acme", "token"), mine("fugaro_project", "acme", "fugaro_retired", "token"), true, false},
		{gcp.SecretID(repo, "token"), mine("fugaro_repo", repo, "fugaro_secret", "token"), true, false},
		{"fugaro_p_deploy", labels("fugaro_scope", "shared", "fugaro_workflow_secret", "true"), true, false},
		{"fugaro_u_123_claude-oauth-token", labels("fugaro_scope", "user", "fugaro_owner_sub", "123"), true, false},
		{"fugaro_u_123_claude-oauth-token", labels("fugaro_scope", "user", "fugaro_owner_sub", "456"), false, false},
		{"fugaro_p_deploy", nil, false, false},
		{gcp.ProjectSecretID("borealis", "token"), mine("fugaro_project", "borealis", "fugaro_secret", "token"), false, false},
		{"fugaro_p_deploy", labels("fugaro_scope", "shared", "fugaro_project", "borealis"), false, false},
		{"my-token", mine("fugaro_project", "acme", "fugaro_secret", "token"), false, false},
		{gcp.SecretID(repo, "token"), labels("fugaro_repo", repo, "fugaro_secret", "token"), false, false},
		{"my-token", nil, false, false},
		{"fugaro_p_deploy", labels("fugaro_scope", "shared"), false, true},
		{"fugaro_u_123_claude-oauth-token", labels("fugaro_scope", "user", "fugaro_owner_sub", "123"), false, true},
	} {
		signed := map[string]string{intake.AnnotationCreatedBy: "a@example.com"}
		if c.unsigned {
			signed = nil
		}
		if got := fugaroSecret("acme", c.id, c.labels, signed); got != c.want {
			t.Errorf("%s %v: %v", c.id, c.labels, got)
		}
	}
}

// The delete reads each secret again: a plan's name alone deletes nothing.
func TestTeardownRechecksASecretBeforeDeletingIt(t *testing.T) {
	ctx := context.Background()
	sm := gcpfake.NewSecrets(t)
	sm.Seed("fugaro_p_deploy", map[string]string{"fugaro_scope": "shared"}, []byte("x"))
	svc, err := secretmanager.NewService(ctx, option.WithEndpoint(sm.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	c := &Clients{Secrets: svc}
	err = deleteSecrets(ctx, c, "acme", "proj-1234", []string{"fugaro_p_gone", "fugaro_p_deploy"})
	if err == nil || !strings.Contains(err.Error(), "changed since it was read") || !slices.Equal(sm.Deleted(), nil) {
		t.Errorf("err %v, deleted %v", err, sm.Deleted())
	}
}
