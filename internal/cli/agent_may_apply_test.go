package cli

//fugaro:labels unplaced

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/apply"
)

// TestAgentMayApply is AG5c: the applying commands are a coding agent's
// session's too (D3425). `orchestrator patch` and `orchestrator install`, the
// `apply` chain's catalog build, `managed apply` through the reclassified gate
// (D3427) and the cloud half of `upgrade` all run in a session, and what is
// left standing between a session and any money or permanence is the run's own
// fence — the gate's per-document admission — and never a refusal for being a
// session.
//
// Every subtest drives the command through its own fixture and asserts the work
// landed — the patch applied, the login unit written and loaded, the build
// submitted, the plan applied and its deployer assumed, the refresh's steps
// taken — because "no refusal" is not the acceptance: the command has to get
// past the guard and finish.
//
// What is NOT here is the refusal a session keeps: an apply on a project that
// is not managed is refused to everyone (managed_require.go's fence, pinned by
// TestApplyUnderAgentMarker), and a plan the gate will not admit is refused
// with the gate's own sentence (D55) — the marker changes the confirmation and
// nothing else.
func TestAgentMayApply(t *testing.T) {
	t.Run("orchestrator patch", func(t *testing.T) {
		f := newOrchestratorFixture(t)
		s := seedOrchestratorState(t, f, personDecision("pick-a-repo"))
		path := patchFile(t, goalPatch(t, s.Rev, "ship slice one"))
		agentSession(t)

		out, errOut, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", path)
		if err != nil {
			t.Fatalf("an agent's session may run orchestrator patch: %v\n%s%s", err, out, errOut)
		}
		if got := storedOrchestratorState(t, f).Goal; got != "ship slice one" {
			t.Errorf("the goal that landed is %q, want the patch's own", got)
		}
		// A session is given --json (agentJSON, D3437), so the line that says
		// which class of actor made the write is the document's own field.
		if !strings.Contains(out, `"actor": "session"`) && !strings.Contains(out, "as a session") {
			t.Errorf("the write is not reported as a session's:\n%s", out)
		}
	})

	t.Run("orchestrator install", func(t *testing.T) {
		dir := unitHome(t)
		f := fakeUnitService(t)
		agentSession(t)

		// No line on stdin and no terminal on it: what would have been the typed
		// word is not asked for in a session, and a command that waited for it
		// would hang here rather than write.
		out, _, err := executeStdin(t, "", "orchestrator", "install")
		if err != nil {
			t.Fatalf("an agent's session may run orchestrator install: %v\n%s", err, out)
		}
		u := currentUnit(t)
		if !strings.HasPrefix(u.Path, dir) {
			t.Fatalf("the unit's path %s is not under the person's home", u.Path)
		}
		data, readErr := os.ReadFile(u.Path)
		if readErr != nil {
			t.Fatalf("the login unit was not written in a session: %v", readErr)
		}
		if string(data) != u.Text {
			t.Errorf("%s is not what this release renders:\n--- on disk\n%s\n--- rendered\n%s", u.Path, data, u.Text)
		}
		if len(f.reloads) != 1 || f.reloads[0].Path != u.Path {
			t.Errorf("the service manager was reloaded with %v, want one call for %s", f.reloads, u.Path)
		}
		if strings.Contains(out, "Type install to confirm") {
			t.Errorf("the session was asked for the word a session cannot type:\n%s", out)
		}
	})

	t.Run("apply, the catalog build", func(t *testing.T) {
		fb, _, f := catalogBuildCheckout(t, bitbucketYAML, applyCatalogOneYAML)
		f.appendConfig(t, applyCatalogBaseImage)
		stubCatalogProvider(t, nil)
		owed(t, apply.CatalogBuild, apply.Change{Kind: apply.Resource, Key: apply.ResourceImage})
		agentSession(t)
		noAgentView(t)

		out, errOut, err := executeStdin(t, "", "apply", "--json")
		if err != nil {
			t.Fatalf("an agent's session may run apply: %v\n%s", err, out+errOut)
		}
		if got := buildPosts(fb); got != 1 {
			t.Fatalf("the run submitted %d builds, want the catalog's one entry:\n%s", got, out+errOut)
		}
		doc := applyDocOf(t, out)
		if !slices.Equal(doc.Applied, []string{apply.CatalogBuild}) || len(doc.Pending) != 0 {
			t.Errorf("the run applied %v and left %v owed, want the catalog build answered and nothing owed",
				doc.Applied, applySteps(doc.Pending))
		}
	})

	t.Run("managed apply", func(t *testing.T) {
		r, root, mints := managedOpenGateRig(t)
		agentSession(t)
		managedCleanInventory(t, r)

		out, errOut, _ := execute(t, "managed", "apply", root)
		// The gate admitted the plan, so the run goes on to the steps it guards:
		// the deployer account is assumed through the impersonation API. What is
		// pinned is that the marker is not what stops it — the refusal a session
		// still reads is the gate's own, and this plan is one it admits (D55).
		calls := mints()
		if !slices.ContainsFunc(calls, func(p string) bool { return strings.HasSuffix(p, ":generateAccessToken") }) {
			t.Fatalf("an admitted plan was not applied in a session: mints %v\n%s", calls, out+errOut)
		}
		if strings.Contains(out+errOut, "a coding agent's session") && !strings.Contains(out+errOut, "the gate admitted") {
			t.Errorf("the session was refused for being one:\n%s", out+errOut)
		}
	})

	t.Run("the cloud half of upgrade", func(t *testing.T) {
		r, _ := upgradeRig(t)
		agentSession(t)
		ran := fakeSteps(t, "", nil)

		out, _, err := runCloudStep(t)
		if err != nil {
			t.Fatalf("an agent's session may run the cloud step: %v\n%s", err, out)
		}
		if len(*ran) == 0 || !strings.Contains(out, "fugaro image refresh of") {
			t.Fatalf("the session did not run the refresh: steps %q\n%s", *ran, out)
		}
		if strings.Contains(out, "never applies cloud changes") {
			t.Errorf("the step still refuses the session:\n%s", out)
		}
		if len(r.calls(t)) != 0 || len(r.ar.Requests()) != 0 {
			t.Fatalf("the step reached the cloud outside the refresh: calls %v, requests %v", r.calls(t), r.ar.Requests())
		}
	})
}
