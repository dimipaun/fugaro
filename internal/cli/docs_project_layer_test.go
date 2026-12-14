package cli

//fugaro:labels unplaced

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// docsProjectLayerFuture lists the commands docs/project-layer.md deliberately
// names as not yet built (section 10, "Not yet"): a reference to real work that
// does not exist yet, not a typo to flag. `fugaro project policy publish` and
// the rest of the group left this list when they shipped (phase 1 task 1.6);
// `config extract` is still phase 4 of the layered-config plan.
var docsProjectLayerFuture = map[string]bool{"config extract": true}

// cmdHasFlag reports whether c, or an ancestor of c (a persistent flag),
// declares a flag named name.
func cmdHasFlag(c *cobra.Command, name string) bool {
	for cur := c; cur != nil; cur = cur.Parent() {
		if cur.Flags().Lookup(name) != nil || cur.PersistentFlags().Lookup(name) != nil {
			return true
		}
	}
	return false
}

// TestDocsProjectLayerCommandsExist keeps every `fugaro <command...>` and
// every --flag docs/project-layer.md shows real: the command must resolve
// in the cobra tree, and the flag must belong to that command or one of
// its ancestors. Renaming or dropping a flag or a subcommand that the doc
// still names fails this test, instead of leaving the doc describing a
// command line nobody can actually run.
func TestDocsProjectLayerCommandsExist(t *testing.T) {
	data, err := os.ReadFile("../../docs/project-layer.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(data)
	root := NewRootCmd()

	wordRE := regexp.MustCompile(`^[a-z][a-z-]*$`)
	flagRE := regexp.MustCompile(`--([a-z][a-z-]*)`)
	cmdRE := regexp.MustCompile("`(fugaro [^`]*)`")

	for _, m := range cmdRE.FindAllStringSubmatch(doc, -1) {
		fields := strings.Fields(m[1])
		var path []string
		for _, f := range fields[1:] { // fields[0] is "fugaro"
			if !wordRE.MatchString(f) {
				break
			}
			path = append(path, f)
		}
		if len(path) == 0 || docsProjectLayerFuture[strings.Join(path, " ")] {
			continue
		}
		// The doc's own spelling, for the messages below: W2.3 renamed the
		// prose, so every line here names one of the two doors W1.2 retired
		// the old word into and is looked up as it is written.
		named := strings.Join(path, " ")
		c, _, err := root.Find(path)
		if err != nil || c.Name() != path[len(path)-1] {
			t.Errorf("docs/project-layer.md names %q, which is not a command", m[1])
			continue
		}
		for _, fm := range flagRE.FindAllStringSubmatch(m[1], -1) {
			if !cmdHasFlag(c, fm[1]) {
				t.Errorf("docs/project-layer.md's %q names --%s, which fugaro %s has no such flag", m[1], fm[1], named)
			}
		}
	}
}

// TestDocsProjectLayerSaysWhatDoctorReports: doctor reports the policy's
// state (phase 1 task 1.6 part B), and §10's "Not yet" must stop claiming it
// does not — a doc that still lists shipped work as missing sends an
// operator looking for a command they already have.
//
// Mutation (verified, run and restored): remove the "It also reports the
// project's policy" paragraph from §7 and put back the "doctor does not yet
// report the policy's state" clause in §10: this test fails, both ways.
func TestDocsProjectLayerSaysWhatDoctorReports(t *testing.T) {
	doc := readDoc(t, "docs/project-layer.md")
	for _, want := range []string{
		"It also reports the project's policy",
		"a policy **newer than this Fugaro**",
		"a policy **older than this Fugaro**",
		"**empty `allow_repos`** in a published policy",
		"**a repository this machine's config names that the allow-list does not admit**",
		"**deployed rules older than the marker**",
		"**a rules marker below the generation that carries the policy nodes**",
		"**a rules marker below the generation this Fugaro deploys but at or above that one**",
		"**deployed rules newer than this Fugaro**",
		"the nine states that need the operator",
		"`model_prices` one line per model",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/project-layer.md lacks %q", want)
		}
	}
	for _, notWant := range []string{
		"`fugaro doctor` does not yet report the policy's state",
		"`upgrade` does not yet say that a job's environment copy of the ceiling is inert",
	} {
		if strings.Contains(doc, notWant) {
			t.Errorf("docs/project-layer.md still says %q, which shipped", notWant)
		}
	}
}

// TestDocsMultiModelSaysThePolicyGovernsPrices: the prices a run uses come
// from the published policy when there is one (phase 1 task 1.6), which is
// the half of docs/multi-model.md's price section that a reader changing a
// price has to know before they edit the local config and re-run `update`
// for every repository.
//
// It also pins what the node does *not* govern, which the sentence it used to
// carry got wrong: `providers` reaches a run through the job's own environment
// copy — cut to that repository's allow_data_to — and never from the policy
// node, so a provider change is still a reason to re-run `update`. The
// sentence claimed the node governed it (review finding on this change); no
// run reads pp.Providers.
//
// Mutation (verified, run and restored): remove the "In a project that
// publishes a policy, the prices, the ceiling and the routing come from the
// policy" paragraph, or fold `providers` back into that sentence: this test
// fails.
func TestDocsMultiModelSaysThePolicyGovernsPrices(t *testing.T) {
	doc := readDoc(t, "docs/multi-model.md")
	for _, want := range []string{
		"the prices, the ceiling and the routing come from the policy",
		"fugaro project policy publish",
		"rules older than the marker `config/limits/policyRules`",
		"`providers` is the exception, and it is the one that decides what a routed call costs and where it may go",
		"still needs a `fugaro update` for every repository",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/multi-model.md lacks %q", want)
		}
	}
	for _, notWant := range []string{
		"the prices, the providers and the ceiling come from the policy",
	} {
		if strings.Contains(doc, notWant) {
			t.Errorf("docs/multi-model.md still says %q: a run never routes by the policy node's providers", notWant)
		}
	}
}

// TestDocsProjectLayerSaysRoutingIsApplied: a published `routing` block is no
// longer inert. The run rewrites its Claude pins from the published switch
// (`internal/runner/routing.go`, one call in `resolvePolicy`) and
// `fugaro project policy publish` writes the block from the operator's config,
// so the four places that said "decoded but not applied" described the
// *opposite* of what this release does: an operator reading them would publish
// a switch believing their ordinary Claude calls still went to Anthropic.
//
// `providers` stays in that state (a run routes by its job's own copy), so the
// two keys are separate rows now rather than one, which is also what makes the
// difference visible.
//
// Mutation (verified, run and restored): restore any of the four sentences —
// "`providers` and `routing` are decoded, validated and accepted by a run, but
// nothing applies them yet", the joined `providers`, `routing` table row,
// "this release reads and keeps it; phase 1b writes it", or the
// "nothing applies them yet" bullet in §10 — and this test fails, naming it.
func TestDocsProjectLayerSaysRoutingIsApplied(t *testing.T) {
	doc := readDoc(t, "docs/project-layer.md")
	for _, want := range []string{
		"`routing` is **applied**",
		"the run rewrites the Claude pins the published switch names",
		"the run rewrites the Claude pins the switch names — `routing.claude.models` is the opt-in list (D1a) — from the canonical ID (`claude-sonnet-5-5`) to the route's own ID (`anthropic/claude-sonnet-5.5`)",
		"**halts the run** rather than falling back to the direct path",
		"`fugaro project policy publish` writes the block from the operator's own config",
		"`budget.*`, `model_prices`, `allow_repos` and `routing` take effect in this release",
		"A run on a **per-repository** job still routes by the providers its own job carries (`FUGARO_MODEL_PROVIDERS`)",
		"**applied on a shared job**: there a run holds no route table of its own, so it routes by the node's block cut to the repository the run is for",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/project-layer.md lacks %q", want)
		}
	}
	for _, notWant := range []string{
		"`providers` and `routing` are decoded, validated and accepted by a run, but nothing applies them yet",
		"| `providers`, `routing` | decoded and accepted, **not applied**",
		"this release reads and keeps it; phase 1b writes it",
		"**`providers` and `routing` of a published policy**",
		"nothing applies them yet",
	} {
		if strings.Contains(doc, notWant) {
			t.Errorf("docs/project-layer.md still says %q, which this release made false: a published routing switch is applied by every run of the project", notWant)
		}
	}
}

// TestDocsProjectLayerSaysTheSecurityListIsResolved: the page said, in bold,
// that no run reads the two security halves, that the list in force is still
// the engine's own floor of 43 rows and that doctor's finding about a written
// row cannot fire — which the resolution made false (SC9, D1506, D1511). The
// list a run matches a change against, the one `fugaro security paths` prints
// and the one `fugaro doctor` counts are one resolution of the floor, the
// project layer and the repository, so a reader who believed the page would
// write a project-layer row expecting nothing to read it.
//
// The second half is which of those rows doctor measures: a project layer's row
// is shared by every repository of the project, so the page may not claim the
// finding covers it (the review finding on this change — a finding whose fix
// the reader cannot apply is worse than none).
//
// The pinned sentence about `always_level_3` and the per-run request that goes
// with it moved with SC10, which landed both halves: the page said the pair
// "arrives with the forced level" and that `fugaro run` had no `--security`
// request yet, and both are false now — the switch and the request are
// resolution inputs, and the flag is what writes the task's own field. The
// switch's image gate is pinned too: the page named 0.22.0 alone for it, and
// the release whose runner acts on the key is one more, so a page keeping the
// old sentence would tell a project that every job image on 0.22.0 is enough.
//
// Mutation (verified, run and restored): restore the paragraph's bold lead —
// "**0.22.0 decodes and validates both halves; no run reads them yet.**" — and
// the file where the layer is sketched, and this fails naming both.
func TestDocsProjectLayerSaysTheSecurityListIsResolved(t *testing.T) {
	doc := readDoc(t, "docs/project-layer.md")
	for _, want := range []string{
		"the readers resolve them",
		"what a run matches a change against, what `fugaro security paths` prints and what `fugaro doctor` counts are that one resolution",
		"the floor's rows and the repository's as if the project had written none",
		"a layer applies only to a file that names its `project:` and `gcp_project:`",
		"the one row it reports is one **this repository's own file** wrote that matches no path in the base",
		"it is counted like the floor's rows and never measured",
		"a row they refuse is dropped from the list rather than matched as written",
		"`always_level_3` and the per-run request that goes with it turn review level 3 on when the run resolves its levels",
		"Writing `always_level_3` needs one release more: 0.22.0 decodes the key and acts on nothing",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/project-layer.md lacks %q: the page is where a reader learns that both halves are read, and by whom", want)
		}
	}
	for _, notWant := range []string{
		"no run reads them yet",
		"no run reads it yet",
		"is still the engine's own floor of 43 rows",
		"a written row are computed against that same floor",
		"cannot be reported until a run resolves the list from the layers",
		"arrive with the list's resolution (SC9) and the escalation (SC10)",
		"`fugaro run` has no `--security` request today",
		"the per-run request that goes with the switch arrives with the escalation below",
	} {
		if strings.Contains(doc, notWant) {
			t.Errorf("docs/project-layer.md still says %q, which the resolution made false: the floor, the project's rows and the repository's are one list, and a run, `fugaro security paths` and `fugaro doctor` all read it", notWant)
		}
	}
}

// TestDocsProjectLayerShowsEveryFlagOfTheCommandsItShows is the other half of
// TestDocsProjectLayerCommandsExist: that one checks the docs' flags are real,
// and this one checks a real flag is in the docs. A flag an operator needs is
// otherwise invisible — `--remove-routing` was in neither docs/project-layer.md
// nor README.md, and the direction the old test covered cannot see that (review
// finding on this change; CONTRIBUTING requires the docs to move when a flag
// does).
//
// The scope is §7's command table, which is where the flags are shown: for each
// row, every flag the command itself declares must appear in that row. The
// exception is the set this doc does not own: the selection flags every cloud
// command carries (`--config`, `--project`, `--gcp-project`, `--region`), which
// docs/gcp-setup.md documents once for all of them, and `--help`, which is
// cobra's.
//
// Mutation (verified, run and restored): drop `[--remove-routing]` from the
// publish row (or from the command's Use line, which the row copies), and this
// test fails naming --remove-routing.
func TestDocsProjectLayerShowsEveryFlagOfTheCommandsItShows(t *testing.T) {
	const heading = "## 7. Commands"
	// The selection flags addCloudFlags puts on every cloud command: documented
	// once, in docs/gcp-setup.md, not per row here.
	sharedSelectionFlags := map[string]bool{"config": true, "project": true, "gcp-project": true, "region": true, "help": true}
	doc := readDoc(t, "docs/project-layer.md")
	i := strings.Index(doc, heading)
	if i < 0 {
		t.Fatalf("docs/project-layer.md has no %q section", heading)
	}
	section, _, _ := strings.Cut(doc[i+len(heading):], "\n## ")
	root := NewRootCmd()
	cmdRE := regexp.MustCompile("`(fugaro [^`]*)`")
	wordRE := regexp.MustCompile(`^[a-z][a-z-]*$`)
	rows := 0
	for _, line := range strings.Split(section, "\n") {
		if !strings.HasPrefix(line, "| `fugaro ") {
			continue
		}
		rows++
		m := cmdRE.FindStringSubmatch(line)
		var path []string
		for _, f := range strings.Fields(m[1])[1:] {
			if !wordRE.MatchString(f) {
				break
			}
			path = append(path, f)
		}
		if len(path) == 0 || docsProjectLayerFuture[strings.Join(path, " ")] {
			continue
		}
		c, _, err := root.Find(path)
		if err != nil {
			t.Errorf("docs/project-layer.md's %q is not a command: %v", m[1], err)
			continue
		}
		var flags []string
		c.LocalNonPersistentFlags().VisitAll(func(f *pflag.Flag) {
			if !sharedSelectionFlags[f.Name] {
				flags = append(flags, f.Name)
			}
		})
		for _, name := range slices.Sorted(slices.Values(flags)) {
			if !strings.Contains(line, "--"+name) {
				t.Errorf("docs/project-layer.md's %q row does not show --%s: a flag the operator cannot find is a flag they cannot use", m[1], name)
			}
		}
	}
	if rows < 8 {
		t.Fatalf("read %d command rows out of §7: the table has moved, so this check saw nothing", rows)
	}
}

// TestProjectPolicyPublishSaysTheDiffFollowsTheWrite: the publish prints its
// +/~/- diff after the ETag-guarded write, not before it — the diff is a claim
// about the node, and printing it first left an operator reading a change that
// did not happen on a write that failed (the review finding on this change).
// Both texts an operator reads still said "printing what changes first" after
// that ordering changed, because nothing pinned either of them; this is the
// pin, over the command's own Long and the §7 row that documents it.
//
// Mutation (verified, run and restored): put "printing what changes first" back
// in either text and this fails naming it.
func TestProjectPolicyPublishSaysTheDiffFollowsTheWrite(t *testing.T) {
	for _, tc := range []struct{ what, text string }{
		{"the publish command's help", newProjectPolicyPublishCmd().Long},
		{"the publish row of docs/project-layer.md", readDoc(t, "docs/project-layer.md")},
	} {
		if strings.Contains(tc.text, "printing what changes first") {
			t.Errorf("%s still says the diff is printed before the write: the diff follows the write, so a write that failed prints no diff", tc.what)
		}
		if !strings.Contains(tc.text, "diff follows the write") {
			t.Errorf("%s does not say when the diff is printed: name that the diff follows the write, so a failed write prints none", tc.what)
		}
		if !strings.Contains(tc.text, "prints no diff") {
			t.Errorf("%s does not say what a failed write prints: no diff at all, rather than a diff of a change that did not happen", tc.what)
		}
	}
}

// TestDocsProjectLayerStatesTheFailClosedAdmission: the two sentences of
// docs/project-layer.md that describe the phase-1 review's fail-closed
// behaviour, which the code implements and the prose did not.
//
// §5 said "A run with no Cloud Run execution — a local `fugaro exec --provider
// fake` — has no job identity to bind to, so neither check applies to it", and
// that is the fail-open reading the follow-up review of the phase-1 code
// removed: `Local`'s zero value means the cloud (internal/backend's
// platform.go), and a job whose environment was edited after launch carries no
// execution name either, so a process **no backend claims** was exempted from
// the slug↔task binding, the remote's host and the allow-list while its git
// credential stayed scoped to whatever remote that environment named.
// `admissionCheck` skips the checks for a run the CLI resolved as *local*
// (`r.d.Local && r.d.Execution == ""`) and for nothing else; a run the operator
// cannot name that way fails closed.
//
// §7's doctor paragraph said the opposite skew — deployed rules newer than this
// Fugaro — meant the binary "cannot read a policy written under them", which is
// the opposite of `projectpolicy.Read` (a marker at or above `RulesVersion`
// reads as deployed, so a run under newer rules *does* read the published
// policy) and of the sentence `doctorRulesSkew` prints for that state. An
// operator told the policy is unreadable looks for a node that is being read.
//
// Mutation (verified, run and restored): restore either old sentence and this
// test fails naming it.
func TestDocsProjectLayerStatesTheFailClosedAdmission(t *testing.T) {
	doc := readDoc(t, "docs/project-layer.md")
	for _, want := range []string{
		"Only a local invocation",
		"a process in the cloud that no backend claims",
		"a policy published under them **is** read",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/project-layer.md lacks %q: the doc must state the fail-closed admission and what Read does with newer rules", want)
		}
	}
	for _, notWant := range []string{
		"A run with no Cloud Run execution",
		"cannot read a policy written under them",
	} {
		if strings.Contains(doc, notWant) {
			t.Errorf("docs/project-layer.md still says %q, which is the fail-open reading the code does not implement", notWant)
		}
	}
}

// TestDocsProjectLayerSaysWhichGateRefusesAnOAuthLaunch: docs/project-layer.md
// is the operator-facing reference for what a repository may set, and its
// `agent.oauth_token` row and shared-job section said, until this change, that
// no profile may mount a Claude OAuth token "in this release", that every
// project job therefore runs as no account, and that an installation on
// an oauth repository "has no usable shared job until phase 5" — naming
// `internal/cli`'s `checkProjectJobOAuth` as the gate. Named accounts shipped
// (plan task 3): that function is gone, a profile listing an account serves
// that account's token on that account's job, and the `default` account rides
// the profile's no-account job, so the old sentences document the opposite of
// what the binary does at the feature's central point (review finding on this
// change). Nothing pinned them, so this does: the gate the doc must name, the
// condition it must state, and the sentences that must not come back.
//
// Mutation (verified, run and restored): put the reviewed sentence back into
// the `agent.oauth_token` row — "In this release no profile may mount a Claude
// OAuth token (`fugaro update` refuses it), so every project job runs as no
// account" — and this test fails on both the missing wants and the notWant.
func TestDocsProjectLayerSaysWhichGateRefusesAnOAuthLaunch(t *testing.T) {
	doc := readDoc(t, "docs/project-layer.md")
	for _, want := range []string{
		// The paragraph that replaced the shared-job table's OAuth row.
		"Claude OAuth tokens are no longer one of the missing pieces",
		"one shared job per (profile, provider, account)",
		"the `default` account rides the profile's no-account job",
		"admitted when the profile lists the account the run's own credential selects",
		// The gate that exists, on both sides.
		"`projectJobAccountFor`",
		"`checkProjectJobAccount`",
		"`checkProjectJobAccountCovers`",
		"`internal/runner`'s `checkProjectJobAccount`",
		// What a repository's own file may choose among, and where the list is.
		"`claude_accounts`",
		"`accounts.<n>.allow_repos`",
		// The service's own rule, read off the account's record at call time.
		"an account is a candidate only when the project's `allow_repos` admits the repository and the account's own `allow_data_to` admits it",
		// The one half of the old claim that is still true, kept apart from it:
		// a Claude token in a profile's `secrets:` is still refused, and the
		// profile states accounts in `claude_accounts` instead.
		"A profile that mounts a Claude OAuth token in its `secrets:` is still refused",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/project-layer.md lacks %q: the reference must name the shipped gate and the condition an OAuth launch is admitted on", want)
		}
	}
	for _, notWant := range []string{
		"checkProjectJobOAuth",
		"no profile may mount a Claude OAuth token",
		"has no usable shared job",
		"every project job runs as no account",
		"an `agent.auth: oauth` run has no token on a shared job",
		// The same claim in its three other spellings in this file.
		"it is always empty",
		"which is empty in this release",
		"no profile may mount one yet",
	} {
		if strings.Contains(doc, notWant) {
			t.Errorf("docs/project-layer.md still says %q: that was true before named accounts shipped, and the gate it names is gone", notWant)
		}
	}
}

// TestNoShippedTextNamesTheRetiredOAuthGate: `checkProjectJobOAuth` is gone
// (plan task 3 replaced it with the account gate), and a shipped file that
// still names it in prose sends a reader looking for a function that does not
// exist — the review found exactly that in internal/projectpolicy/version.go's
// version-3 note and in docs/project-layer.md's `agent.oauth_token` row. What
// is scanned is what a reader of the binary is pointed at: every non-test Go
// file under internal/ and cmd/, and the operator-facing docs directly under
// docs/ (docs/design and docs/plans are excluded on purpose: they record what
// the code was when they were written, cite line numbers, and are corrected by
// the plan that supersedes them, not by this test).
//
// Mutation (verified, run and restored): write the retired name back into
// internal/projectpolicy/version.go's comment — the file the review found it
// in — and this fails naming that file.
func TestNoShippedTextNamesTheRetiredOAuthGate(t *testing.T) {
	const retired = "checkProjectJobOAuth"
	roots := []string{"../../internal", "../../cmd", "../../docs"}
	var scanned int
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				// The two historical doc trees, and nothing else, are skipped.
				if d.Name() == "design" || d.Name() == "plans" {
					return fs.SkipDir
				}
				return nil
			}
			isGo := strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go")
			isDoc := strings.HasSuffix(path, ".md") && filepath.Dir(path) == "../../docs"
			if !isGo && !isDoc {
				return nil
			}
			scanned++
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if strings.Contains(string(b), retired) {
				t.Errorf("%s names %s, which this release removed: name the gate that exists (internal/cli's projectJobAccountFor, checkProjectJobAccount and checkProjectJobAccountCovers, and internal/runner's checkProjectJobAccount)", path, retired)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if scanned < 100 {
		t.Fatalf("scanned only %d files: the tree has moved, so this check saw nothing", scanned)
	}
}

// TestDocsProjectLayerStatesThePolicyVersionItShips: docs/project-layer.md's
// reference paragraph said, in the present tense, that "the policy is version 2
// from fugaro 0.8.5" — and the bumps raise `projectpolicy.Version` (VersionSince
// [8] = "0.26.0", the release whose own config states the binaries block, AR1,
// VersionSince[9] = "0.26.0", the one-path pool MC20 and MC21 ship,
// VersionSince[10] = "0.26.0", the designated reports repository R14 ships, and
// VersionSince[11] = "0.30.0", the version an identity-issuing installation
// publishes, LM21, and VersionSince[12] = "0.36.0", the version that carries the
// pause switch, R11, VersionSince[13] = "0.38.0", the version whose pause is
// an on-exhausted list, D3853, and VersionSince[14] = "0.40.0", the version
// whose account reach may be a workspace pattern, D3935, and
// VersionSince[15] = "0.41.0", the version whose account record states
// allow_data_to alone, D3800), so the sentence must
// name the version and release this tree writes. The paragraph now leads with
// version 15 and keeps version 14 as the node that came before it, which is what
// the table says.
//
// The version the page names is read from the constants rather than typed
// twice, so the next bump fails here instead of shipping a page describing
// another release's node. The clause after the release is the one part that is
// typed, because it is a description of the member the version carries and not a
// value any constant holds — the bump moves it by hand, and this test is what
// makes that hand move fail loudly when it is not made.
//
// Mutation (verified, run and restored): put back the clause the bump
// replaced — "the release that lets an account reach a whole workspace" for
// "the release whose account record states `allow_data_to` alone" — and this
// test fails naming the sentence it wants.
func TestDocsProjectLayerStatesThePolicyVersionItShips(t *testing.T) {
	doc := readDoc(t, "docs/project-layer.md")
	rel, ok := projectpolicy.VersionRelease(projectpolicy.Version)
	if !ok {
		t.Fatalf("projectpolicy.VersionSince has no row for Version %d, and this page names the release each version came in", projectpolicy.Version)
	}
	want := fmt.Sprintf("**The policy is version %d from fugaro %s, the release whose account record states `allow_data_to` alone**", projectpolicy.Version, rel)
	if !strings.Contains(doc, want) {
		t.Errorf("docs/project-layer.md does not say %q: the page describes the node this release writes, and projectpolicy.Version/%d is that node", want, projectpolicy.Version)
	}
	// The stale sentence, and the table it disagrees with.
	if stale := "The policy is version 2 from fugaro 0.8.5"; strings.Contains(doc, stale) {
		t.Errorf("docs/project-layer.md still says %q: version 3 ships in 0.9.0, and a page naming 0.8.5's node as the current one sends an operator to the wrong release", stale)
	}
	for v, r := range projectpolicy.VersionSince {
		if !strings.Contains(doc, r) {
			t.Errorf("docs/project-layer.md names no release for policy version %d (%s): every version's row is what a refusal quotes, and the page is where an operator reads them", v, r)
		}
	}
}

// TestDocsReleaseChecklistNamesEveryPolicyVersion: docs/release.md's "Before
// you tag" list is where a release is checked against the constants, and its
// `VersionSince` bullet enumerated the table's rows — one and two only, while
// this change adds row 3 ("0.9.0", the account axis). A checklist that stops at
// the row before the one being shipped is a check that reads as complete and
// is not, so the enumeration is read from the table itself here: every row must
// be on the bullet, with the release the table holds.
//
// Mutation (verified, run and restored): delete "; 3 is the account axis — a
// profile's `claude_accounts` and the `accounts` block it is gated by —
// `"0.9.0"`" from the bullet — this fails naming version 3 and its release.
func TestDocsReleaseChecklistNamesEveryPolicyVersion(t *testing.T) {
	doc := readDoc(t, "docs/release.md")
	var bullet string
	for _, line := range strings.Split(doc, "\n") {
		if strings.Contains(line, "`VersionSince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatal("docs/release.md's Before-you-tag list has no VersionSince bullet: the checklist is where a release verifies the table")
	}
	for v, rel := range projectpolicy.VersionSince {
		if !strings.Contains(bullet, fmt.Sprintf("%d is ", v)) || !strings.Contains(bullet, `"`+rel+`"`) {
			t.Errorf("docs/release.md's VersionSince bullet does not carry policy version %d's row (%s): every row the table holds belongs there, or the checklist reads as complete without it", v, rel)
		}
	}
}

// TestDocsProjectLayerSaysWhatTiesARepositoryToAProject: task 4.1's step 4 —
// the doc must state, in one paragraph, the three things that tie a repository
// to a project (design project-centric.md §4.3) and that there is no
// registration record, because the "no record is written" half is what an
// operator has to believe before they trust `repos ls`'s answer, and the three
// ties are what they have to satisfy before a run works at all.
//
// It also pins the two §7 rows the task changes — `repos ls` reads enrolled
// against seen, `sync` offers the App's installed repositories — and that §10
// stopped claiming the discovery surface is missing. An operator told a
// shipped command is "not yet" looks for another way to do the work.
//
// The review's doc findings are pinned here too, because a row that describes
// a command wrongly is one an operator plans against: the `repos ls` row said
// a failed read "says so" (it is an error, and the command prints nothing)
// and that each entry carries its provider (nothing prints one), and §10 said
// the policy commands ship "in this release" where the release is what a
// reader needs. The `sync` row has to say how wide to install the App, because
// what it enumerates is exactly the installation's grant.
//
// Mutation (verified, run and restored): drop the "Three things" paragraph,
// put `repos ls`'s "and the repositories running now" back, restore §10's
// "without the fuller discovery answer phase 4 adds", restore the old
// "(a project with no Firebase backend, or a read that failed, says so …)"
// clause, or drop the App-scope sentence — this test fails, naming it.
func TestDocsProjectLayerSaysWhatTiesARepositoryToAProject(t *testing.T) {
	doc := readDoc(t, "docs/project-layer.md")
	for _, want := range []string{
		"### What ties a repository to a project",
		"**Three things, all of them data**",
		"default-branch `fugaro.yaml` names the project (`project:`",
		"the project's published **allow-list**",
		"provider-side access, the GitHub App installed on the repository",
		"There is **no registration record**",
		"the runs bucket's `runs/<slug>/` prefixes and Firestore's `spendDaily`",
		"Discovery stays **optional and explicit**",
		"| `fugaro project sync [--bitbucket <workspace>] [--bitbucket-project <key>] [--check] [--github-app-id <id>] [--github-app-key]` |",
		"The **enrolled** against the **seen**",
		"the ones the allow-list does not already admit, in **one batch, with no confirmation**",
		"the discovery answer has shipped too",
		"never removes an entry",
		// The review's doc findings (see above).
		"ship in 0.9.5 (§7)",
		"Install the App on the repositories you mean to run, and no wider",
		"a read that **fails** is an error, and the command then prints nothing at all",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/project-layer.md lacks %q", want)
		}
	}
	for _, notWant := range []string{
		"| `fugaro project repos ls` | The allow-list with each entry's source, and the repositories running now |",
		"without the fuller discovery answer phase 4 adds",
		"phase 4's discovery surface is where a durable answer comes from",
		// The rows the review corrected: a failed read is not a note, and no
		// provider is printed, so neither claim may come back.
		"or a read that failed, says so instead of printing an empty history",
		"each with its canonical name and its provider",
	} {
		if strings.Contains(doc, notWant) {
			t.Errorf("docs/project-layer.md still says %q, which task 4.1 made false", notWant)
		}
	}
}

// TestDocsProjectLayerPolicyTableNamesEveryKeyItDescribes pins §5's published
// policy table, row by row. The table is the only place an operator reads what
// a run does with each key of the node, and the `binaries` member shipped
// without a row at all (review finding on AR0 of binary-allow-rule): the
// reference described every key of the node but the one that release added, and
// nothing read the table, so the gap was silent. `providers` is the precedent
// the row has to follow — a key this release decodes, validates and accepts and
// no run applies yet — while `binaries` left that state with AR3 of the
// binary-allow-rule plan, whose finalize enforces it, so the row says what the
// run now does with the block rather than that nothing does. AR4 closed the
// residual the row used to name as still open — the rule is read over the run's
// own diff as well, so a payload the agent committed itself fails the run — and
// AR5 added what the coder and the pull request see, so the row states both
// readings and the sentences that go with them rather than the one reading and
// the hole beside it; it stays the one
// row whose *written block* is a statement at publish time, which the row has to
// state because a publisher reading it is deciding whether to write
// `{"allow": []}` or nothing — and because the database keeps no member for an
// empty list, so the spelling a publisher writes is one the node cannot hold
// (the review finding on AR0: the row promised a difference at the node that
// exists only at the publish).
//
// E2's `model_grades` row is the same kind of row for the same reason: the
// member is decoded, validated and accepted by this release and read by no run
// of it (the ladder's rungs arrive with later tasks), so the row has to say so
// rather than leave an operator believing a published grade is what their runs
// spend on — and it has to say that a grade nobody sets is no grade, because
// that is the answer a rung's refusal prints.
//
// R14's `reports_commit` row is the third of the kind, and the one whose absence
// would be invisible in the way the `binaries` row's was: the member is the
// designation a commit run reads, no run of this release reads it yet (the
// commit run is periodic-reviews R9), and an operator who published one has
// nowhere else to read what a run does with it or who may write it — so the row
// says both, and says that a version-9 reader decodes past the key.
//
// The row set is pinned as a list rather than derived from the Policy struct:
// the table groups the four `budget` members into one row and deliberately
// leaves out the members whose effect is not a run's (base_branch, credentials,
// accounts, clone_urls), so a reflection over the struct would refuse the table
// as it stands. What the list catches is the removal of a row and the return of
// a claim the row no longer carries.
//
// The crafts row is MC25's of the model-crafts activation plan, and it moved the
// one clause that used to say the table left the crafts out: a craft's access is
// what serves a call — a run reads its own craft, the credentials service reads
// a pool's members on every call — so `crafts`, `craft_credentials` and
// `craft_pools` are members whose effect is a run's, and the operator editing
// the node has to read the crossing rule where the node's keys are described.
//
// Mutation (verified, run and restored): delete the `binaries` row — this fails
// naming it; put "decoded, validated and accepted, **not applied**" back as the
// row's whole description without the written-block half — it fails naming that;
// put the residual clause AR4 closed back in place of the two-readings sentence
// — it fails naming the sentence it wants; delete the `model_grades` row — it
// fails naming the key the table stopped describing; delete the crafts row — it
// fails naming the three keys the table stopped describing; delete the
// `reports_commit` row — it fails naming it.
func TestDocsProjectLayerPolicyTableNamesEveryKeyItDescribes(t *testing.T) {
	const header = "| Policy key | What the run does with it today |"
	doc := readDoc(t, "docs/project-layer.md")
	i := strings.Index(doc, header)
	if i < 0 {
		t.Fatalf("docs/project-layer.md's §5 has no %q table: the reference for the node's keys has moved", header)
	}
	// The `|---|` separator sits between the header and the first key row.
	rows := strings.Split(doc[i+len(header):], "\n")
	for len(rows) > 0 && !strings.HasPrefix(rows[0], "| `") {
		rows = rows[1:]
	}
	var keys []string
	for _, line := range rows {
		if !strings.HasPrefix(line, "| `") {
			break
		}
		cell, _, _ := strings.Cut(strings.TrimPrefix(line, "| "), " |")
		for _, key := range strings.Split(cell, ", ") {
			keys = append(keys, strings.Trim(key, "`"))
		}
	}
	want := []string{
		"version",
		"budget.mode", "budget.per_run_usd", "budget.max_run_tokens", "budget.allowed_models",
		"model_prices",
		"allow_repos",
		"providers",
		"binaries",
		"model_grades",
		"crafts", "craft_credentials", "craft_pools",
		"routing",
		"profiles",
		"reports_commit",
	}
	if !slices.Equal(keys, want) {
		t.Errorf("docs/project-layer.md's policy table lists %v, want %v: every key of the node the page describes has a row, and a member that ships without one is invisible to the operator reading what a run does with it", keys, want)
	}
	for _, want := range []string{
		"| `binaries` | decoded, validated and accepted, **applied at finalize**",
		"the block is the owner's grant of the paths a run may add a binary at",
		"**the rule is read twice at finalize, because a binary reaches the branch by two roads**",
		"the run's untracked files and the ones the agent staged itself",
		"a file the project admits at that path and within the cap is committed with the run's work",
		"The second is the run's own diff (`committedRange...HEAD`, the range the review stage is handed), read over the paths the run's own commits added",
		"**the branch carries that file all the same and a person has to delete it**",
		"the implement brief names the admitted paths and the cap (D992, and a project that admits nothing gets no clause, because there is no path to name)",
		"the pull request's status section carries a bounded `binaries: …` line naming the admitted files",
		"the refusal itself names the two readers who have a fix and that no file in the repository can widen the list",
		"the one key of this table whose *written block* is a statement at publish time and not at admission time",
		"the database keeps no member for an empty list, so the node never *holds* that spelling",
		"an empty block and a write of nothing leave the same node, and both admit nothing",
		"A version-5 reader lists the key as unknown and enforces no rule at all, which is why the node is version 6",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/project-layer.md's `binaries` row lacks %q: the row is where an operator reads what the member does today and what writing an empty one means", want)
		}
	}
	for _, want := range []string{
		"| `model_grades` | decoded, validated and accepted, **not applied**",
		"the project's two grades for the escalation ladder",
		"the model its rung runs and the credential or pool its calls go out on",
		"A grade nobody sets is no grade: the rung that needs one refuses and asks, never a hidden default",
		"a repository's `model_grades:` block is dropped, its grade models by the lift (`config.LiftedKeys`), which names them where they are written, and its `.access` rows are read by no layer of a run's merge",
		"the rungs that spend on it arrive with the ladder's own tasks",
		"A version-6 reader lists the key as unknown and runs every rung on whatever its own configuration said, which is why the node is version 7",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/project-layer.md's `model_grades` row lacks %q: the row is where an operator reads what the grades do today, that they are the project's own, and what an unset one means", want)
		}
	}
	for _, want := range []string{
		"| `crafts`, `craft_credentials`, `craft_pools` | **applied**",
		"the credential or pool each of a run's five crafts sends its calls out on",
		"the credentials service reads `craft_credentials` and `craft_pools` on every call",
		"so the pool a craft's `access` names is the list that serves it, in the order the node lists its members",
		"**A pool naming a member of each half of a run is refused here**",
		"at `pools.<name>.members[i]`, in one sentence that names the two members and the fix (two pools, one per half)",
		"which `projectpolicy.Decode` runs",
		"the runner, the credentials service, `fugaro doctor` and `fugaro update` itself all meet the refusal",
		"A crossing pool a node already carries is **repaired rather than refused**",
		"the policy chain's step from 8 splits it into one pool per half and repoints each craft that named it",
		"**The three members are the ones 0.24.0 published and version 9 adds no member**",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/project-layer.md's crafts row lacks %q: the row is where an administrator editing the node reads what a pool's members may be and where a crossing one is refused", want)
		}
	}
	for _, want := range []string{
		"| `reports_commit` | decoded, validated and accepted, **not applied**",
		"the one repository a report run may open its pull request in",
		"`docs/fugaro-reviews-mirror`, a folder `run-digest` never writes, unless the project says otherwise",
		"A block with no `repo` is refused where it is read",
		"a folder that is absolute or walks out of the checkout is refused with it",
		"the commit run that would is [periodic-reviews/](periodic-reviews/) R9",
		"the key is that config's and never `fugaro.yaml`'s",
		"a key there would let a prompt-injected agent designate the repository its own reports are committed to",
		"`layerTopKeys` does not list it, so a layer that writes it is refused by name",
		"a config that states nothing keeps the node's designation",
		"a written empty block is how it is taken away on purpose",
		"An agent's `project policy publish` refuses it",
		"`fugaro project policy show` prints it either way",
		"A version-9 reader lists the key as unknown and decodes past it, which is why the node is version 10",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/project-layer.md's `reports_commit` row lacks %q: the row is where an operator reads what the member does today, who may write it, and what writing an empty one means", want)
		}
	}
}

// TestDocsProjectLayerSaysTheAdmissionsAndTheSkewWarning: the publish row of
// docs/project-layer.md is the operator's only description of what a publish
// writes, and C1.2 added two things to it that the row did not carry before —
// the per-repository admissions (O4) and the direction their two writes take,
// and the warning the diff prints for the two members an older Fugaro refuses
// whole. A row that named neither would leave an operator publishing an account
// list and a cascade with no page telling them what either costs.
//
// Mutation (verified, run and restored): delete the admissions sentence from the
// row — this fails naming the order; delete the warning sentence — it fails
// naming the warning; drop the "own list reaches no enrolled repository" half of
// the sources sentence — it fails naming the accounts that are published
// (security review m-4: the row must say what a publish does with an account
// nothing admits, and both the row and the help now read the account's own
// record); delete the cascade-refusal clause — it fails naming it (security
// review M-1's behaviour is described here too).
func TestDocsProjectLayerSaysTheAdmissionsAndTheSkewWarning(t *testing.T) {
	doc := readDoc(t, "docs/project-layer.md")
	for _, want := range []string{
		"`config/policy/repos/$slug` holding the **names** of its admitted accounts",
		"each repository an account admits gets a child",
		"an account whose own list reaches no enrolled repository gets no child and admits nothing a run reads",
		"is written **before** the shared node while the widening half follows it",
		"leaves the installation tighter than the config asked and never looser",
		"The diff also **warns** when the node it wrote carries a member an older",
		"`routing.claude.via: cascade`, which stops those **and**",
		"refuses to **turn the credentials cascade off**",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/project-layer.md's publish row lacks %q: the row is where an operator reads what a publish writes and what it costs", want)
		}
	}
	// The command's own help is the other text an operator reads before running
	// it, and it carries the same two facts.
	help := newProjectPolicyPublishCmd().Long
	for _, want := range []string{
		"holding the NAMES of its admitted accounts",
		"Each repository an account admits also gets a child",
		"the children are the accounts block inverted",
		"narrowed before the shared node and widened",
		"tighter than the config asked, never looser",
		"the diff warns: older launchers",
		"refuses to turn the credentials cascade off",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("the publish command's help lacks %q: the help is what an operator reads before a publish", want)
		}
	}
}
