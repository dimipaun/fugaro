package cli

//fugaro:labels launch,config

// template_secrets_e2e_test.go is B6's launch half: the owner declares a
// workflow secret in the local config, a project-layer template names it, and a
// repository whose file names only that template reaches a launch that passes
// while the record admits it and is refused, with the one line that admits it,
// when the record leaves it out (B0's template key, B2's publish gate and B3's
// launch refusal, end to end).

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// templateSecretName is the one workflow secret the template declares and the
// record is asked about: the logical name version 2 asks by and the unit the
// allow-list is written in.
const templateSecretName = "deploy-token"

// templateSecretWorkflowYAML is the checkout's fugaro.yaml: svc starts from the
// layer's svc template and declares no secret of its own, so the name reaches
// the launch only through the template.
const templateSecretWorkflowYAML = minimalAnchored + "workflows:\n  svc: { template: svc }\n"

// templateSecretLayer is testProjectLayer whose svc template declares the one
// workflow secret this test's record is asked about: the declaration a
// repository names by template alone.
func templateSecretLayer(t *testing.T) string {
	t.Helper()
	const svc = "  svc:\n    commands: { build: sh build.sh, test: sh test.sh }\n"
	out := strings.Replace(testProjectLayer, svc,
		svc+"    secrets: [{ name: "+templateSecretName+", env: DEPLOY_TOKEN }]\n", 1)
	if out == testProjectLayer {
		t.Fatalf("the project layer fixture no longer carries %q", svc)
	}
	return out
}

// templateSecretWorld is a launch fixture of launchSecretRepo whose svc workflow
// names the layer's svc template alone: the template declares templateSecretName,
// the repository declares nothing. The layer is published by fugaro config
// publish — so B2's gate runs over it — and the owner's local config declares
// the workflow_secrets entry that gate requires.
func templateSecretWorld(t *testing.T) (*cloudFixture, *gcpfake.RTDB) {
	t.Helper()
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, "")
	noAgentSession(t)
	f.appendConfig(t, "  "+launchSecretRepo+": { provider: github, base_branch: main, workflows: [svc] }\n")
	f.appendConfig(t, "workflow_secrets:\n  "+templateSecretName+": { allow_data_to: ["+launchSecretRepo+"] }\n")
	if _, _, err := execute(t, "config", "publish", "--executable-changes", layerFile(t, templateSecretLayer(t))); err != nil {
		t.Fatalf("config publish: %v", err)
	}
	layerCheckout(t, f, templateSecretWorkflowYAML)
	f.run.AddJob(testutil.JobNamed(mustSlug("github", launchSecretRepo), "svc"), "2", "4Gi")
	writeBuildRecord(t, f, mustSlug("github", launchSecretRepo), "svc", releaseIdentity)
	return f, f.budget.DB
}

// TestTemplateSecretLaunchesAndRefuses is B6's launch half. A repository that
// names only the layer's template — declaring no secret of its own — launches
// while the record's rule for the template's secret admits it, and is refused,
// before anything starts, when the rule leaves it out. The name is the
// template's the whole way: the repository's file never carries it.
func TestTemplateSecretLaunchesAndRefuses(t *testing.T) {
	f, db := templateSecretWorld(t)

	seedLaunchSecretRule(t, db, templateSecretName, creds.ProjectSecretRule{Repos: []string{launchSecretRepo}})
	if _, _, err := execute(t, "run", "--run-id", "20261213-100000-aaaa", "A task"); err != nil {
		t.Fatalf("a covered repository's launch: %v", err)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want 1", n)
	}

	seedLaunchSecretRule(t, db, templateSecretName, creds.ProjectSecretRule{Repos: []string{"acme/web"}})
	_, _, err := execute(t, "run", "--run-id", "20261213-100001-bbbb", "A task")
	if ExitCode(err) != ExitUserError || err == nil ||
		!strings.Contains(err.Error(), "secrets allow "+templateSecretName+" "+launchSecretRepo) {
		t.Fatalf("err = %v, want exit 1 naming `fugaro secrets allow %s %s`", err, templateSecretName, launchSecretRepo)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want 1: the refusal is the launch's, before anything starts", n)
	}
}
