package cli

//fugaro:labels update

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

type groupLine struct {
	done bool // no mark: every step on the line changed and none warned
	text string
}

var groupLineRE = regexp.MustCompile(`^(.+?) (` + strings.Join(summaryGroupOrder, "|") + `)  +(.+)$`)

func summaryGroupLines(screen string) map[string]groupLine {
	out := map[string]groupLine{}
	_, block, _ := strings.Cut(screen, " SUMMARY ")
	for _, l := range strings.Split(block, "\n") {
		if m := groupLineRE.FindStringSubmatch(l); m != nil {
			out[m[2]] = groupLine{done: m[1] == " ", text: m[3]}
		}
	}
	return out
}

// versionChangeScreen is one update of an installation a release behind in
// everything the summary names: the policy node, the base pin, a catalog entry,
// the credentials service, the required CLI, the plugin and a version 1
// fugaro.yaml.
func versionChangeScreen(t *testing.T) string {
	t.Helper()
	r, _, _ := catalogStaleRig(t, releaseBehindBuild(), thisReleaseBuild())
	r.db.Set(projectpolicy.PathShared(), v7Node())
	// Rules and admin list are current: nothing about them is this release's change.
	gen, _ := rules.Generate()
	r.db.SetRules(gen)
	r.db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	setAdminList(t, rigBucket(t, r), nil)
	publishCredentialsImage(t, r.imagesRig, convergeRelease)
	seedCredentialsService(t, r.imagesRig, oldCredentialsRef(convergePrev))
	seedRepoClaimDeploy(t, r.imagesRig)
	seedUpdateStamp(t, r.db, convergePrev)
	r.script["show -json"] = r.script["show"]
	r.script["plan@installation"] = map[string]any{"exit": 2}
	r.setPlanAt(t, "installation", installationCredentialsPlan("update", r.credentialsRefAt(convergeRelease))...)
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service": credentialsServiceOutput(),
		"intake":              intakeServiceOutput(),
	})}
	r.save(t)
	currentRelease(t)
	publishedSeam(t, true)
	clearAgentMarkers(t)
	fakeTerminal(t)
	isolateGateCredentials(t)
	out, errOut, err := executeScreen(t, "aurora\n", "update")
	if err != nil {
		t.Fatalf("exit %d:\n%s\n%s", ExitCode(err), out, errOut)
	}
	return out
}

func TestVersionChangeSummaryIsExact(t *testing.T) {
	out := versionChangeScreen(t)
	if strings.Contains(out, "policy node's generation") {
		t.Errorf("the policy generation record is on the screen, not in the log:\n%s", out)
	}
	got := summaryGroupLines(out)
	// This fixture has no recorded locations, layer file, default profile or
	// review-signing key, so its first update writes each: real changes, named. Its
	// config has no app key either, so the public service's step warns.
	want := map[string]string{
		initflow.GroupInfrastructure: "1 cloud resource updated, data locations recorded",
		initflow.GroupImages:         "base " + convergePrev + " → " + convergeRelease + ", 1 catalog image build started, 1 catalog image rebuilt",
		initflow.GroupCredentials: fmt.Sprintf("policy migrated to version %d, credentials service updated, generated the review-signing key for account default, required CLI %s → %s, wrote the minimal layer file, Deploying the mobile service, raised the orchestrator state",
			projectpolicy.Version, convergePrev, convergeRelease),
		initflow.GroupRepositories: "updated acme/app's settings",
		initflow.GroupMachine:      "plugin " + convergeRelease,
	}
	for g, text := range want {
		if got[g].text != text {
			t.Errorf("%s = %q, want %q:\n%s", g, got[g].text, text, out)
		}
	}
	if len(got) != len(want) {
		t.Errorf("group lines %v, want only %d groups:\n%s", got, len(want), out)
	}
	for _, item := range []string{"run /reload-plugins in open Claude Code sessions", "acme/app: fugaro.yaml is version 1"} {
		if !strings.Contains(out, item) {
			t.Errorf("Next lacks %q:\n%s", item, out)
		}
	}
}

func TestNoopUpdateNamesNoChange(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	// The fake does not record the pinned add that real claude would.
	r.claude.Write(t, "marketplaces.json", ourMarketAt("v"+convergeRelease))
	out, errOut, err := executeScreen(t, "aurora\n", "update")
	if err != nil {
		t.Fatalf("the repeat update failed: %v\n%s\n%s", err, out, errOut)
	}
	for g, l := range summaryGroupLines(out) {
		for _, change := range []string{"cloud resource", "base ", "catalog image", "migrated", "service updated",
			"required CLI", "plugin ", "locations", "Onboarding", "on new base", "named the values"} {
			if strings.Contains(l.text, change) {
				t.Errorf("a repeat update's %s line names a change, %q:\n%s", g, l.text, out)
			}
		}
	}
}

func TestNoGroupLineIsAStepTitle(t *testing.T) {
	out := versionChangeScreen(t)
	// D4445's four stages, which fall back to their name.
	allowed := []string{initflow.Rules, initflow.Project, initflow.Unit, initflow.ImageMapRetire}
	names := initflow.Names()
	for name := range tailSummaries {
		names = append(names, name)
	}
	// shortcut: a marked line may name a warned step by its title, so only unmarked lines are read.
	for g, l := range summaryGroupLines(out) {
		if !l.done {
			continue
		}
		items := strings.Split(l.text, ", ")
		for _, name := range names {
			if !slices.Contains(allowed, name) && slices.Contains(items, initflow.DisplayName(name)) {
				t.Errorf("the %s line shows the title of step %q:\n%s", g, name, out)
			}
		}
	}
}
