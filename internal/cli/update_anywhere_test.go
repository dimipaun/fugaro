package cli

// update_anywhere_test.go is I1's end-to-end half: `fugaro update` run over a
// two-repository project, from an empty directory and from each of its
// checkouts, with the real enrolled-list reader (U2) under it.
//
// The reader is the one thing these tests do differently from the converge
// rigs: the fixture IS that rig — an installation one release behind, in a
// checkout of one of its repositories — with the credentials service's read
// mint stood in for by a server and a forge that serves each repository's
// default branch. Every line a stage reports, every detail it settles on and
// every value it reads out of a repository is the production path, which is
// what makes the stream these tests compare the guard R10 asks for.

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/repofiles"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// The fixture's two repositories. acme/app is the one the converge rig checks
// out, acme/sandbox the sibling the project also lists; both are GitHub here so
// that one forge stands in for both.
const (
	anywhereApp     = "acme/app"
	anywhereSandbox = "acme/sandbox"
	// anywhereSandboxOrigin is the sibling's own origin, so a checkout of it is
	// the second directory a run may be started from.
	anywhereSandboxOrigin = "https://github.com/acme/sandbox.git"
	// anywhereSandboxYAML is the sibling's default branch: the project's own
	// file, with the workflow its local config entry names.
	anywhereSandboxYAML = "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n" +
		"  web: { commands: { build: sh build.sh, test: sh test.sh } }\n"
	// anywhereSandboxEntry is the sibling's local config entry as the shared
	// rig writes it, and anywhereSandboxGitHub is the entry this fixture needs:
	// one forge, and no Bitbucket stand-in to write.
	anywhereSandboxEntry       = "  acme/sandbox: { provider: bitbucket, base_branch: master, workflows: [web] }"
	anywhereSandboxGitHubEntry = "  acme/sandbox: { provider: github, base_branch: main, workflows: [web], github_app_id: \"12345\" }"
)

// anywhereRig is the two-repository project I1's end-to-end tests run on: the
// converge rig with the enrolled list read for real.
type anywhereRig struct {
	*convergeRig
	mint  *readMintStandIn
	forge *enrolledForge
	// sandbox is the sibling's own checkout: the second directory a run is
	// started from, and the reason the fixture's project has two.
	sandbox string
}

// newAnywhereRig is that fixture over a policy node the caller chooses.
//
// It builds the raw converge rig (newConvergeRigRaw) and not newConvergeRig:
// this fixture's subject is the reader, so it installs no stand-in for it —
// what the run reads is what production reads.
func newAnywhereRig(t *testing.T, node map[string]any) *anywhereRig {
	t.Helper()
	r := newConvergeRigRaw(t, node, refreshYAML)
	// The reader is production's, and the whole binary's default is the
	// checkout stand-in the converge's tests were written against (main_test.go):
	// this fixture is the one that reads for real, so it says so.
	stubEnrolledRepos(t, readEnrolledRepos)
	mint := startReadMintStandInTLS(t)
	setReviewReadIdentity(t)
	forge := startEnrolledForgePaths(t, map[string]map[string]string{
		// acme/app's default branch holds the pin the release behind wrote,
		// which is what makes the per-repository notice a fact of the branch
		// and not of the checkout this run happens to be started in (U6a, R15).
		anywhereApp: {
			repofiles.YAML:       refreshYAML,
			enrolledSettingsPath: wiredAt("v" + convergePrev),
		},
		anywhereSandbox: {repofiles.YAML: anywhereSandboxYAML},
	})
	anywhereProjectConfig(t, mint.url)
	// The installation has the credentials service (R22), and this fixture's
	// stand-in for it is the mint: the installation root's own outputs are where
	// an update writes the local config's block from (init.go's writeConfig), so
	// an installation whose outputs carry no service is one whose update CLEARS
	// the block — and then doctor, which reads every repository's default branch
	// through that same service (R15, R16), reads none of them and every
	// per-repository check goes missing. The tfvars carry no block, so the
	// credentials-service stage still reports what a fixture with no deploy says.
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service": map[string]any{"name": infra.CredentialsServiceName, "region": "us-east5", "url": mint.url},
	})}
	r.save(t)
	// Both repositories' secrets are stored, as an installation that has run
	// once already holds them: the secrets stage reads every repository the
	// project lists, and a sibling with none would leave the run needing its
	// owner rather than converging.
	for _, logical := range []string{"github-app-key", "claude-oauth-token"} {
		seedNamedRepoSecret(t, r.initRig, gitprov.KindGitHub, anywhereSandbox, logical)
	}
	return &anywhereRig{convergeRig: r, mint: mint, forge: forge, sandbox: repoCheckout(t, anywhereSandboxOrigin, anywhereSandboxYAML)}
}

// anywhereProjectConfig is the project's config as this fixture needs it: the
// two repositories both on GitHub, and the credentials service the read mint is
// stood in at. It is the file the run reads (the installation's own, which
// registerInstallation copied), rewritten after the rig built it.
//
// It is idempotent, so that a test which writes the installation's config again
// mid-run (registerInstallation, which takes its own copy) can put the two
// facts back without writing the block twice.
func anywhereProjectConfig(t *testing.T, url string) {
	t.Helper()
	path := anywhereConfigPath()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(data), anywhereSandboxEntry, anywhereSandboxGitHubEntry, 1)
	if !strings.Contains(text, anywhereSandboxGitHubEntry) {
		t.Fatalf("the fixture's config does not carry %q:\n%s", anywhereSandboxEntry, text)
	}
	if block := "credentials_service: { url: " + url + " }\n"; !strings.Contains(text, block) {
		text += block
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// anywhereConfigPath is the project's own config file, the one both doors read
// and the run writes back (FUGARO_CONFIG is cleared by the rig, so the run uses
// the default location under XDG_CONFIG_HOME).
func anywhereConfigPath() string {
	return filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", initProjectName+".yaml")
}

// TestUpdateIsTheSameFromAnyDirectory is acceptance 2 and R10's real guard: the
// event stream of `fugaro update` is byte-identical from an empty directory,
// from each of the project's checkouts, and from one of them dirty in a key
// other than `project:`.
//
// The stream is the whole account a surface reads — every stage's state and
// detail, every repository line and every notice — so a run that read the
// working directory would say something different here: a repository read out
// of the directory it was started in, a line about the checkout rather than
// about the project. An empty directory is the sharpest of the four: there is
// no checkout at all to find.
//
// The repository stage is exempt by name until UO2 of docs/ground-rules
// replaces it (it still converges the checkout it is run in, through
// repoEngine(ctx, ".")); the exemption is what UO2's acceptance removes.
func TestUpdateIsTheSameFromAnyDirectory(t *testing.T) {
	r := newAnywhereRig(t, currentNode())
	// The repository stage is the one stage that may still read the working
	// directory, so this fixture pins it to the single status that reads no
	// tree: a checkout whose default branch has not been fetched. It says the
	// same from every directory and neither waits for a stage nor stops one, so
	// the exemption is one line per run rather than a cascade. With a fetched
	// branch the stage would say "onboards acme/app" in a checkout and "needs
	// you" in a dirty one, and that second answer sets every later stage's
	// `after` to the repository stage and stops the checkout stage — the
	// exempt stage's own answer, and not what this test is about (R10, F29).
	unfetched(t, r.root)
	unfetched(t, r.sandbox)
	empty := t.TempDir()
	type run struct{ name, dir string }
	runs := []run{
		{"an empty directory", empty},
		{"acme/app's checkout", r.root},
		{"acme/sandbox's checkout", r.sandbox},
	}
	// The fourth: acme/app's checkout, dirty in a key other than `project:`
	// (F29). A run that read the file rather than the default branch would
	// report the workflow this edit adds and no other run does.
	checkoutFile(t, filepath.Join(r.root, repofiles.YAML), refreshYAML+
		"  extra: { commands: { build: sh build.sh, test: sh test.sh } }\n")
	runs = append(runs, run{"acme/app's checkout, dirty", r.root})

	var first []string
	for i, ru := range runs {
		t.Chdir(ru.dir)
		out, errOut, err := execute(t, "update", "--plan-only", "--json", "--events")
		if err != nil {
			t.Fatalf("from %s, fugaro update stopped (exit %d):\n%s\n%s", ru.name, ExitCode(err), out, errOut)
		}
		feed := updateFeed(t, out)
		// The fixture is not vacuous: the sibling repository is reported, and
		// it is read out of the project's list and from no directory — there is
		// no checkout of it where the run is started from except its own.
		if !strings.Contains(strings.Join(feed, "\n"), `"repo":"`+anywhereSandbox+`"`) {
			t.Fatalf("from %s, the run reported nothing about %s:\n%s", ru.name, anywhereSandbox, out)
		}
		if i == 0 {
			first = feed
			continue
		}
		if !slices.Equal(feed, first) {
			t.Errorf("the event stream from %s differs from the one from %s:\n%s\n--- want ---\n%s",
				ru.name, runs[0].name, strings.Join(feed, "\n"), strings.Join(first, "\n"))
		}
	}
}

// unfetched takes a checkout's remote-tracking default branch away, as a clone
// that has never fetched has none: the repository stage reads no working tree
// from it (resolveRepoTarget, R3). Its caller says why the fixture needs that.
func unfetched(t *testing.T, dir string) {
	t.Helper()
	testutil.Git(t, dir, "update-ref", "-d", "refs/remotes/origin/main")
	testutil.Git(t, dir, "symbolic-ref", "--delete", "refs/remotes/origin/HEAD")
}

// updateFeed is a run's event feed with the exempt stage's own lines dropped:
// the lines this test holds every directory to, one per line, as they came.
//
// The exemption is one stage and no line of any other: a line belongs to a
// stage by the `stage` it names (a step, a left-for-you and an error) or by its
// own `name` (a stage that settled), and every other line — a notice about a
// repository, the feed's last line — is compared as it stands.
func updateFeed(t *testing.T, out string) []string {
	t.Helper()
	var feed []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		var ev struct {
			Stage string `json:"stage"`
			Name  string `json:"name"`
			Step  string `json:"step"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("the feed's line %q does not decode: %v", line, err)
		}
		if ev.Stage == updateExemptStage || ev.Name == updateExemptStage || ev.Step == updateExemptStage {
			continue
		}
		feed = append(feed, line)
	}
	return feed
}

// updateExemptStage is the one stage I1's two end-to-end tests do not hold to
// the rule yet, by name: the repository stage (init_repo_stage.go) converges
// the checkout the run was started in, reading the working directory through
// repoEngine(ctx, "."). UO2 of docs/ground-rules builds the stage over every
// enrolled repository, and removes this exemption from both tests with it.
const updateExemptStage = initflow.Repository

// TestUpdateStagesReadNoWorkingTree is acceptance 8 and R10's tripwire: no
// stage or step of `fugaro update` reads the working directory, spelled any of
// the six ways the source can.
//
// The scan covers the converge's own files — every stage and step of the update
// door lives in an init*.go, update*.go, workspace*.go, repo_notices.go or
// repo_images_retire.go file, which is the convention that keeps this list from
// being maintained by hand — and fails on a banned spelling outside the four
// sites that may read one, each named with its reason below. A mutation that
// adds a Locate(".") to a stage fails here; the guard against the reads the
// spellings cannot see is the byte-identical stream test above (R10, F40).
func TestUpdateStagesReadNoWorkingTree(t *testing.T) {
	// The spellings R10 bans, as they appear in the source: a read of the
	// directory the run was started in, whatever it is asked for.
	banned := []string{`gitRead(ctx, "."`, `gitCmd(ctx, "."`, `pluginwire.Locate(".")`,
		`loadCheckoutConfigAt(ctx, ".")`, "os.Getwd", "originRepo(ctx)"}
	// The sites that may read one, by file and the function they are in, each
	// with the reason it is not a stage of the converge's. Every other site —
	// including one this list names and the source no longer has — fails, so
	// the list cannot rot.
	allowed := map[string]string{
		"init_inputs.go originOwner":            "the project selector's own default name (suggestName, projectIDSuggestions): which project a run is about is the directory's answer, and no stage reads one (spec §Guiding principles)",
		"init_inputs.go dirName":                "the same default name's second half, when the checkout has no origin to read it from",
		"initsecrets.go resolveCheckout":        "setup --repo's checkout door, which takes the secrets of the repository the person is in; the update door reads the enrolled list (resolveList)",
		"init_repo_target.go resolveRepoTarget": "the repository stage's own target, exempt until UO2 of docs/ground-rules replaces it with the stage over every enrolled repository",
		"update_check.go runUpdateCheck":        "fugaro update --check is its own mode and not a stage of the converge: it names the checkout it is run in (U10, R17)",
	}
	files, err := filepath.Glob("init*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, pattern := range []string{"update*.go", "workspace*.go", "repo_notices.go", "repo_images_retire.go"} {
		more, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, more...)
	}
	if len(files) < 20 {
		t.Fatalf("the scan found %d files: the globs no longer cover the converge's own files", len(files))
	}
	used := map[string]bool{}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		sites := bannedSitesIn(t, path, banned)
		for site, line := range sites {
			if _, ok := allowed[site]; !ok {
				t.Errorf("%s reads the working directory (%s) at line %d, which no stage of fugaro update may do: read the enrolled list instead (R10)", path, site, line)
				continue
			}
			used[site] = true
		}
	}
	for site := range allowed {
		if !used[site] {
			t.Errorf("%s is named as a site that may read the working directory, and the source has none: drop the row", site)
		}
	}
}

// bannedSitesIn is every banned spelling in one file, keyed "file function"
// with the line it is on. The file is parsed, so a site is named by the
// function or method that holds it -- the converge's sites are both (init.go
// holds the whole door, initsecrets.go's are methods) -- which is the naming
// the other scans of this package use (agentSitesInInit).
func bannedSitesIn(t *testing.T, path string, banned []string) map[string]int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, data, 0)
	if err != nil {
		t.Fatalf("parsing %s: %v", path, err)
	}
	sites := map[string]int{}
	for _, decl := range f.Decls {
		name := path + " (package level)"
		if fd, ok := decl.(*ast.FuncDecl); ok {
			name = path + " " + fd.Name.Name
		}
		last := fset.Position(decl.End()).Line
		for i := fset.Position(decl.Pos()).Line - 1; i < last && i < len(lines); i++ {
			if strings.HasPrefix(strings.TrimSpace(lines[i]), "//") {
				continue
			}
			for _, spelling := range banned {
				if strings.Contains(lines[i], spelling) {
					sites[name] = i + 1
				}
			}
		}
	}
	return sites
}

// TestUpdateFromThePreviousReleaseConvergesWithTheEnrolledList is R22's test,
// and the HARD RULE's: an installation at the previous release reaches this one
// with `fugaro update` alone, with every repository of its project read from
// its default branch through the credentials service's read mint.
//
// It carries the plan's own name and one word more, because that name is
// already the identity stage's test of the same installation (init_identity_test.go)
// and a package holds one function per name: `-run
// TestUpdateFromThePreviousReleaseConverges` runs both.
//
// The fixture is that installation (convergePrev), so the same stale facts the
// converge rigs are built with have to move in this one run — the published
// node, the deployed rules generation, the recorded base image, the plugin pin
// and the installed plugin — and the two repositories are read the way a real
// machine reads them. A run that stopped at a repository, or that needed a
// second command for one, is what this test is for.
func TestUpdateFromThePreviousReleaseConvergesWithTheEnrolledList(t *testing.T) {
	r := newAnywhereRig(t, currentNode())
	out := convergeOn(t, r.convergeRig, []string{"policy-rules-skew", "repo-plugin-pin"})
	// The pin the notice names was read out of acme/app's default branch: the
	// run was started in that repository's checkout, and the notice is a fact
	// of the branch and not of the file the checkout holds.
	if !strings.Contains(out, repoNoticePinFile+": "+repoNoticePinEdit) {
		t.Errorf("the run printed no notice for the pin on the default branch:\n%s", out)
	}
	if calls := r.mint.calls(); calls < 2 {
		t.Errorf("the read mint was called %d times, want one per repository: the list is read for every repository of the project", calls)
	}
	if auths := r.forge.auth(); len(auths) == 0 {
		t.Error("the forge was never read: the repositories were not read through the credentials service's mint")
	}
}

// TestUpdateRebuildsTheProjectWhenOneCheckoutIsOnAnotherBranch is the incident
// of 2026-12-01 end to end: an installation one release behind, run from a
// checkout parked on a branch that is not its default one, still takes every
// repository of its project to this release with the one command, and a second
// run changes nothing.
//
// The walk reads every repository at its default branch, so the branch this run
// was started on is not the walk's to refuse (R2): the repository stage covers
// the project, the checkout stage's cloud step builds every repository's job
// images — the sibling's, which no directory here is even in, included — and
// nothing reads the working tree's unmerged edit. Before that, the branch
// stopped the repository stage and, behind it, the images' rebuild for the
// whole project: 0.32.0's go image stayed on the 0.31.0 base and every cloud
// run died at bootstrap.
func TestUpdateRebuildsTheProjectWhenOneCheckoutIsOnAnotherBranch(t *testing.T) {
	r := newAnywhereRig(t, currentNode())
	// acme/app's checkout, where this run is started, is parked on a branch of
	// its own whose fugaro.yaml is not the default branch's: the state the
	// incident's edgeappinc/fugarosandbox was in.
	testutil.Git(t, r.root, "switch", "-q", "-c", "wip")
	checkoutFile(t, filepath.Join(r.root, repofiles.YAML), refreshYAML+
		"  extra: { commands: { build: sh build.sh, test: sh test.sh } }\n")
	testutil.Git(t, r.root, "add", repofiles.YAML)
	testutil.Git(t, r.root, "commit", "-q", "-m", "wip")

	out := convergeOn(t, r.convergeRig, []string{"policy-rules-skew", "repo-plugin-pin"})

	// The sibling's job images moved: acme/sandbox's web workflow is rebuilt
	// from this release's base. A run that skipped the images for the whole
	// project — the incident — builds none of them. (acme/app's own workflows
	// are the project's catalog entries, not derived images, so the checkout
	// stage rebuilds none of them here: M7, D2312.)
	built := map[string]bool{}
	for _, s := range r.builder.specs {
		built[s.Workflow] = true
	}
	if !built["web"] {
		t.Errorf("acme/sandbox's web image was not rebuilt: one checkout on another branch left the project's images on the previous base (the 2026-12-01 incident)\n%s", out)
	}
	// The branch is the walk's to cover, not the user's to fix: the run left
	// nothing for the user at the repository stage.
	if rows := stageRows(out + newestLog(t, "update")); rows[initflow.Repository].word == "left for you" {
		t.Errorf("the repository stage is %q: a checkout on another branch is read at its default branch, not left for the user\n%s", rows[initflow.Repository].word, out)
	}

	// The repeat: nothing is left to do, and nothing is built again. The record
	// the first run's build of acme/sandbox wrote is written here as the build's
	// own record step does in a real Cloud Build: the fixture's fake builder
	// records the spec and writes none (image_record.go), so a second update
	// would read "no build record" and rebuild for ever.
	lc, err := localcfg.Load(anywhereConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	recordBuiltWorkflow(t, anywhereSandbox, "web", lc.BaseImage(config.BaseKind))
	before := len(r.builder.specs)
	out2, errOut2, err := repeatUpdate(t, r.convergeRig)
	if err != nil {
		t.Fatalf("a repeat fugaro update stopped (exit %d), so a second run is not a no-op:\n%s\n%s", ExitCode(err), out2, errOut2)
	}
	if now := len(r.builder.specs); now != before {
		t.Errorf("the repeat run submitted %d job image build(s), want none: there was nothing left to change\n%s", now-before, out2)
	}
}

// recordBuiltWorkflow writes repository repo's workflow wf build record, built
// from base, into the fixture's record store: what the build's own record step
// writes in a real Cloud Build, and what the fake builder cannot.
func recordBuiltWorkflow(t *testing.T, repo, wf, base string) {
	t.Helper()
	slug, err := task.Slug("github", repo)
	if err != nil {
		t.Fatal(err)
	}
	records[imagecheck.RecordKey(slug, wf)] = `{"version":1,"fugaro_version":"` + convergeRelease + `","base_ref":"` + base + `"}`
}
