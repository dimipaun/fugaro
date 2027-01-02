package cli

//fugaro:labels settings

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agentenv"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	managedmode "github.com/dimipaun/fugaro/internal/managed"
	"github.com/dimipaun/fugaro/internal/settings"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// settingsWriteHome is the write tests' fixture: a project config on this
// machine and no coding-agent marker, so a write that is meant to land is not
// refused by the session the test binary happens to run in. It returns the
// config home and the selected project config's path.
func settingsWriteHome(t *testing.T) (home, localPath string) {
	t.Helper()
	return settingsWriteHomeWith(t, "")
}

// settingsWriteHomeWith is settingsWriteHome with extra YAML appended to the
// project config, for a test that needs the file to carry a comment or a key
// the edit must leave alone.
func settingsWriteHomeWith(t *testing.T, extra string) (home, localPath string) {
	t.Helper()
	for _, k := range agentMarkers {
		t.Setenv(k, "")
	}
	home = settingsFixture(t, extra)
	return home, os.Getenv("FUGARO_CONFIG")
}

// settingsWriteCheckout is a real checkout of repo, carrying fugaroYAML, with
// the process's working directory moved into it: `--layer repo` without --repo
// takes the current directory's checkout, which is what these tests exercise.
func settingsWriteCheckout(t *testing.T, fugaroYAML string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, dir, "init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "fugaro.yaml"), []byte(fugaroYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	return filepath.Join(dir, "fugaro.yaml")
}

func readFileString(t *testing.T, path string) string {
	t.Helper()
	data, err := localcfg.ReadConfigFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// settingsKeptWriteIsRefused asserts the refusal a coding agent's session reads
// for the two writes AG3 keeps the owner's. want is the class's own phrase.
//
// What the assertion is about is that the class is why, and not the session:
// the sentence names the key — the audit record carries it, and an owner months
// later is looking for it — and prints neither the marker a reader could unset
// nor the command a person would run, because a person at their own terminal
// writes this by typing what they meant to type. The fence prints the diff above
// the sentence, so a reader sees the edit it refused. The file is the caller's
// to compare: a kept write leaves it as it was.
func settingsKeptWriteIsRefused(t *testing.T, err error, out, key, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("the write landed, and %s is the owner's to decide:\n%s", key, out)
	}
	for _, s := range []string{key, want} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("the refusal does not name %q: %v", s, err)
		}
	}
	for _, s := range []string{"CLAUDECODE", "at your own terminal"} {
		if strings.Contains(err.Error(), s) {
			t.Errorf("the refusal reads as the session's rather than the class's (%q names it): %v", s, err)
		}
	}
	if !strings.Contains(out, "  + ") && !strings.Contains(out, "  - ") {
		t.Errorf("the refusal prints no diff:\n%s", out)
	}
}

// TestSettingsSetRefusesAKeyOwnedByAnotherFamily: `settings set` is the
// generic path, and a key a dedicated family writes is refused here with that
// family's command named rather than written by a second path (D853). The
// family check runs before the layer is even looked up, so a refusal never
// depends on where the write would have landed.
func TestSettingsSetRefusesAKeyOwnedByAnotherFamily(t *testing.T) {
	settingsWriteHome(t)
	_, _, err := execute(t, "settings", "set", "agent.model", "claude-sonnet-5", "--layer", "repo")
	if err == nil {
		t.Fatal("settings set wrote a key the models family owns")
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("exit %d, want %d (a user error: nothing was attempted)", ExitCode(err), ExitUserError)
	}
	if !strings.Contains(err.Error(), "fugaro models") {
		t.Errorf("the refusal does not name the family's command: %v", err)
	}
}

// TestSettingsSetRefusesALayerTheKeyMayNotBeSetIn: a key's layers come from the
// registry, and a write at a layer the key may not be set in is refused with
// the layers it may (spec §4.2 step 2).
func TestSettingsSetRefusesALayerTheKeyMayNotBeSetIn(t *testing.T) {
	_, localPath := settingsWriteHome(t)
	before := readFileString(t, localPath)
	_, _, err := execute(t, "settings", "set", "max_parallel", "4", "--layer", "repo")
	if err == nil {
		t.Fatal("settings set wrote max_parallel at --layer repo, which the registry does not allow")
	}
	if !strings.Contains(err.Error(), "local") {
		t.Errorf("the refusal does not name the layers the key may be set in: %v", err)
	}
	if readFileString(t, localPath) != before {
		t.Error("the refused write changed the local config")
	}
}

// TestSettingsSetRefusesAValueTheLoaderRefuses: the edited document is held
// against its own strict loader, so a value the loader would refuse never
// reaches the file, and the refusal carries the loader's own message (spec §4.2
// step 3).
func TestSettingsSetRefusesAValueTheLoaderRefuses(t *testing.T) {
	_, localPath := settingsWriteHome(t)
	before := readFileString(t, localPath)
	_, _, err := execute(t, "settings", "set", "update_check", "maybe", "--layer", "local")
	if err == nil {
		t.Fatal("settings set wrote a value the local config's loader refuses")
	}
	if !strings.Contains(err.Error(), "cannot unmarshal") {
		t.Errorf("the refusal does not carry the loader's own message: %v", err)
	}
	if readFileString(t, localPath) != before {
		t.Error("the refused write changed the local config")
	}
}

// TestSettingsSetRepoLayerWithoutRepoUsesTheCurrentCheckout: with no --repo the
// write lands in the current directory's checkout (spec §4.2 step 2).
func TestSettingsSetRepoLayerWithoutRepoUsesTheCurrentCheckout(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML(""))
	out, _, err := execute(t, "settings", "set", "git.base_branch", "develop", "--layer", "repo")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "base_branch: develop") {
		t.Errorf("fugaro.yaml does not carry the write:\n%s", got)
	}
}

// TestSettingsSetRepoLayerOutsideACheckoutIsRefused: the other half of that
// step. A directory that is not a checkout is refused rather than guessed at,
// and nothing is written anywhere.
func TestSettingsSetRepoLayerOutsideACheckoutIsRefused(t *testing.T) {
	settingsWriteHome(t)
	t.Chdir(t.TempDir())
	_, _, err := execute(t, "settings", "set", "git.base_branch", "develop", "--layer", "repo")
	if err == nil {
		t.Fatal("settings set guessed a repository for --layer repo outside a checkout")
	}
	if !strings.Contains(err.Error(), "--repo") {
		t.Errorf("the refusal does not say what to pass instead: %v", err)
	}
}

// TestSettingsSetWritesInAnAgentSession: the fence SD9 put in front of a coding
// agent's session is gone with AG3 (D3425 as amended), and an ordinary key is
// one a session writes wherever it lands — the local config included, which is
// the file no checkout holds. The two classes that are still refused have their
// own tests below; --yes was never the thing that lifted the fence and is not
// what lifts this one either.
func TestSettingsSetWritesInAnAgentSession(t *testing.T) {
	_, localPath := settingsWriteHome(t)
	t.Setenv("CLAUDECODE", "1")
	out, _, err := execute(t, "settings", "set", "max_parallel", "5", "--layer", "local")
	if err != nil {
		t.Fatalf("a coding agent's session was refused an ordinary key: %v\n%s", err, out)
	}
	if !screenHasLine(out, "max_parallel → 5") {
		t.Errorf("the write does not print the key and its value:\n%s", out)
	}
	if got := readFileString(t, localPath); !strings.Contains(got, "max_parallel: 5") {
		t.Errorf("the local config does not carry the write:\n%s", got)
	}
}

// TestSettingsSetRepoLayerIsAllowedInAnAgentSession: the other half — a file
// inside the repository is one an agent may edit anyway, so an ordinary write
// there runs (spec §4.2 step 4).
func TestSettingsSetRepoLayerIsAllowedInAnAgentSession(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML(""))
	t.Setenv("CLAUDECODE", "1")
	out, _, err := execute(t, "settings", "set", "git.base_branch", "develop", "--layer", "repo")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "base_branch: develop") {
		t.Errorf("fugaro.yaml does not carry the write:\n%s", got)
	}
}

// TestCeilingLooseningRefusesInAnAgentSession: the per-run and per-day ceilings
// are caps like the budget's, so loosening one is the raise AG3 keeps the
// owner's (D3425 as amended) — and what refuses it is the class and not the
// session: the sentence names the key and the class, and prints neither the
// marker a reader could unset nor the command a person would run. The owner's
// own terminal is asked nothing. The direct /config write by a budget admin is
// not this fence's business: it stays an IAM matter.
func TestCeilingLooseningRefusesInAnAgentSession(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML("budget:\n  per_run_usd: 10\n"))
	before := readFileString(t, path)

	agentSession(t)
	out, _, err := execute(t, "settings", "set", "budget.per_run_usd", "50", "--layer", "repo")
	settingsKeptWriteIsRefused(t, err, out, "budget.per_run_usd", "raises a budget")
	if readFileString(t, path) != before {
		t.Error("the refused write changed fugaro.yaml")
	}

	// The owner's own terminal, with nothing typed on it: the widening lands,
	// and the command reads no input at all (D1540: the typed project name this
	// form used to ask for was the last prompt of a raise).
	noAgentSession(t)
	typed(t)
	out, _, err = executeStdin(t, "", "settings", "set", "budget.per_run_usd", "50", "--layer", "repo")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "per_run_usd: 50") {
		t.Errorf("fugaro.yaml does not carry the loosened ceiling:\n%s", got)
	}
}

// TestSettingsSetRepoLayerRefusesALooseningInAnAgentSession: the carve-out AG3
// left in place. The file decides the ceiling of every run the branch starts, so
// a session writes it — the repository's own file is one it could edit anyway —
// except for this edit: a raise is the owner's to decide whoever writes it, at
// --layer repo included and whatever --yes says.
func TestSettingsSetRepoLayerRefusesALooseningInAnAgentSession(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML("budget:\n  per_run_usd: 10\n"))
	before := readFileString(t, path)
	t.Setenv("CLAUDECODE", "1")
	out, _, err := execute(t, "settings", "set", "budget.per_run_usd", "50", "--layer", "repo")
	settingsKeptWriteIsRefused(t, err, out, "budget.per_run_usd", "raises a budget")
	if !strings.Contains(out, "per_run_usd: 50") {
		t.Errorf("the refusal does not print the diff:\n%s", out)
	}
	if readFileString(t, path) != before {
		t.Error("the refused write changed fugaro.yaml")
	}
}

// TestSettingsSetBacksUpAndWritesAtomically: the old file is kept beside the
// new one, mode 0600, and the new bytes are in place (spec §4.2 step 5).
func TestSettingsSetBacksUpAndWritesAtomically(t *testing.T) {
	_, localPath := settingsWriteHome(t)
	before := readFileString(t, localPath)
	out, _, err := execute(t, "settings", "set", "commit_name", "person-1", "--layer", "local")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readFileString(t, localPath); !strings.Contains(got, "commit_name: person-1") {
		t.Errorf("the local config does not carry the write:\n%s", got)
	}
	backups, err := filepath.Glob(localPath + ".bak-*")
	if err != nil {
		t.Fatal(err)
	}
	if len(backups) != 1 {
		t.Fatalf("%d backups beside the config, want one", len(backups))
	}
	if got := readFileString(t, backups[0]); got != before {
		t.Errorf("the backup does not hold the old bytes:\n%s", got)
	}
	fi, err := os.Stat(backups[0])
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("the backup's mode is %o, want 600", perm)
	}
}

// TestSettingsSetAskInAProjectThatIsNotManagedIsANoOp: rule 3 of the flag —
// the no-op — in a write's own terms, and the same assertion update's tests
// make: the flagged run IS the plain run with the flag's one line taken out of
// the middle, and nothing else moved. The flag says why it does nothing here
// (initflow.AskUnmanaged) and then changes nothing at all: no question is
// asked, nothing is refused, and the write lands with the flag exactly as it
// lands without it. Any other answer would be this one command's --ask
// deciding a step in a project the flag says it leaves alone — and, where
// nobody can answer, refusing it with a sentence about a managed project that
// is not this one.
func TestSettingsSetAskInAProjectThatIsNotManagedIsANoOp(t *testing.T) {
	for _, tc := range []struct {
		name     string
		terminal bool
	}{
		{"no terminal", false},
		{"a terminal", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, localPath := settingsWriteHome(t)
			before := readFileString(t, localPath)
			terminal(t, tc.terminal)

			plain, _, err := executeStdin(t, "", "settings", "set", "commit_name", "person-1", "--layer", "local")
			if err != nil {
				t.Fatalf("the run without the flag failed: %v\n%s", err, plain)
			}
			written := readFileString(t, localPath)
			settingsRunAgain(t, localPath, before)

			flagged, _, err := executeStdin(t, "", "settings", "set", "commit_name", "person-1", "--layer", "local", "--ask")
			if err != nil {
				t.Fatalf("--ask failed in a project that is not managed: %v\n%s", err, flagged)
			}
			if !strings.Contains(flagged, initflow.AskUnmanaged()) {
				t.Errorf("--ask did not say what the marks answered:\n%s", flagged)
			}
			if strings.Contains(flagged, initflow.AskRestored()) || strings.Contains(flagged, initflow.AskRefusal(initflow.Conditions{})) {
				t.Errorf("--ask answered as if the project were managed:\n%s", flagged)
			}
			assertNoPrompt(t, flagged)
			if got := readFileString(t, localPath); got != written {
				t.Errorf("--ask wrote a different document than the run without it:\n%s", got)
			}
			// --ask keeps the diff on screen, as a question's diff is read first.
			var kept []string
			for _, l := range strings.Split(strings.Replace(flagged, initflow.AskUnmanaged()+"\n", "", 1), "\n") {
				if !strings.HasPrefix(l, localPath) && !strings.HasPrefix(strings.TrimSpace(l), "+ ") && !strings.HasPrefix(l, "wrote ") {
					kept = append(kept, l)
				}
			}
			if stripped := strings.Join(kept, "\n"); withoutSettingsRunOwn(stripped) != withoutSettingsRunOwn(plain) {
				t.Errorf("--ask changed the run in a project that is not managed (the flag's line stripped from the middle).\nwithout: %s\nwith:    %s", plain, flagged)
			}
		})
	}
}

// settingsRunAgain puts the fixture back the way a run found it — the bytes it
// read, and no backup of the write that followed — so one fixture can carry the
// two runs this test compares.
func settingsRunAgain(t *testing.T, path, text string) {
	t.Helper()
	if err := localcfg.WriteConfigFile(path, []byte(text)); err != nil {
		t.Fatal(err)
	}
	backups, err := filepath.Glob(path + ".bak-*")
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range backups {
		if err := os.Remove(b); err != nil {
			t.Fatal(err)
		}
	}
}

// settingsRunOwnRE is the one thing two runs over one fixture never agree on:
// the second the backup of the write before them was named after.
var settingsRunOwnRE = regexp.MustCompile(`\.bak-\d{8}T\d{6}Z(-\d+)?`)

// withoutSettingsRunOwn is s with that taken out, so the two runs' outputs can
// be compared for equality.
func withoutSettingsRunOwn(s string) string {
	return settingsRunOwnRE.ReplaceAllString(s, ".bak-<the run's own>")
}

// TestSettingsSetKeepsTheRestOfTheFile: the edit splices bytes, so a comment
// and every line the write does not have to touch survive it (D847).
func TestSettingsSetKeepsTheRestOfTheFile(t *testing.T) {
	_, localPath := settingsWriteHomeWith(t, "# the owner's own note, which an edit must not eat\n")
	out, _, err := execute(t, "settings", "set", "commit_name", "person-1", "--layer", "local")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got := readFileString(t, localPath)
	for _, want := range []string{
		"# the owner's own note, which an edit must not eat\n",
		"region: us-east5\n",
		"runs_bucket: fugaro-runs-aurora-gcp\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the edit dropped %q:\n%s", want, got)
		}
	}
}

// TestSettingsAddAndRemoveOnAListKey: a string-list key takes --add and
// --remove, and the edits accumulate rather than replacing the list.
func TestSettingsAddAndRemoveOnAListKey(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML(""))
	if out, _, err := execute(t, "settings", "set", "git.pr.labels", "--add", "bug", "--layer", "repo"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, _, err := execute(t, "settings", "set", "git.pr.labels", "--add", "urgent", "--layer", "repo"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got := readFileString(t, path)
	for _, want := range []string{"- bug", "- urgent"} {
		if !strings.Contains(got, want) {
			t.Errorf("fugaro.yaml does not carry %q:\n%s", want, got)
		}
	}
	if out, _, err := execute(t, "settings", "set", "git.pr.labels", "--remove", "bug", "--layer", "repo"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got = readFileString(t, path)
	if strings.Contains(got, "bug") || !strings.Contains(got, "- urgent") {
		t.Errorf("--remove did not remove exactly one item:\n%s", got)
	}
}

// TestSettingsRefusesEmptyingAListKey: a list key emptied by --remove is
// refused, because the loader tells an absent key from an empty list and the
// two mean different things (spec §4.2).
func TestSettingsRefusesEmptyingAListKey(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML(""))
	if out, _, err := execute(t, "settings", "set", "git.pr.labels", "--add", "bug", "--layer", "repo"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	before := readFileString(t, path)
	_, _, err := execute(t, "settings", "set", "git.pr.labels", "--remove", "bug", "--layer", "repo")
	if err == nil {
		t.Fatal("--remove emptied the list")
	}
	if !strings.Contains(err.Error(), "unset") {
		t.Errorf("the refusal does not name the command that removes the key: %v", err)
	}
	if readFileString(t, path) != before {
		t.Error("the refused write changed fugaro.yaml")
	}
}

// TestSettingsUnsetRemovesTheKeyRatherThanWritingTheDefault: unset hands the
// decision back to the layer below and never writes a default in the key's
// place (spec §4.3).
func TestSettingsUnsetRemovesTheKeyRatherThanWritingTheDefault(t *testing.T) {
	_, localPath := settingsWriteHome(t)
	if out, _, err := execute(t, "settings", "set", "commit_name", "person-1", "--layer", "local"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, _, err := execute(t, "settings", "unset", "commit_name", "--layer", "local"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got := readFileString(t, localPath)
	if strings.Contains(got, "commit_name") {
		t.Errorf("unset left the key behind:\n%s", got)
	}
}

// settingsLayerVision is a layer file whose defaults.agent.models block names
// the vision slot beside another role: the slot is the key these tests remove,
// and the member beside it is what keeps the block a mapping once it leaves —
// the layer's loader refuses a `models:` left with no member under it.
const settingsLayerVision = "defaults:\n  agent:\n    models:\n      vision: claude-opus-5\n      reviewer: claude-opus-5\n"

// TestSettingsUnsetsAModelKeyTheModelsFamilyOwns: every model key is written by
// `fugaro models use`, which has no form that takes one away — so refusing the
// whole family left the key unremovable by any command, which is #6733. A
// removal states no value, so it hands the decision back to the layer below
// exactly as spec §4.3 says, and the key `models use` wrote is what goes.
func TestSettingsUnsetsAModelKeyTheModelsFamilyOwns(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteLayerFile(t, settingsLayerVision)
	noTerminal(t)
	if out, _, err := execute(t, "settings", "unset", "agent.models.vision", "--layer", "project"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got := readFileString(t, path)
	if strings.Contains(got, "vision") {
		t.Errorf("unset left the slot behind:\n%s", got)
	}
	if !strings.Contains(got, "reviewer") {
		t.Errorf("the removal took the role beside it too:\n%s", got)
	}
}

// A block the removal emptied goes with the key: the loader refuses a `models:`
// left with no member.
func TestSettingsUnsetsTheOnlyModelKeyAndItsEmptiedBlocks(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteLayerFile(t, "defaults:\n  agent:\n    models:\n      vision: claude-opus-5\n")
	noTerminal(t)
	if out, _, err := execute(t, "settings", "unset", "agent.models.vision", "--layer", "project"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readFileString(t, path); strings.Contains(got, "defaults") || strings.Contains(got, "models") {
		t.Errorf("unset left an emptied block behind:\n%s", got)
	}
}

func TestSettingsUnsetOfTheABPairCapIsRefusedInAnAgentSession(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteLayerFile(t, "ab:\n  rate: 0.05\n  max_pairs_per_day: 3\n")
	before := readFileString(t, path)
	noTerminal(t)
	t.Setenv("CLAUDECODE", "1")
	out, _, err := execute(t, "settings", "unset", "layer.ab.max_pairs_per_day", "--layer", "project")
	if err == nil || !strings.Contains(err.Error(), "max_pairs_per_day") {
		t.Fatalf("not refused: %v\n%s", err, out)
	}
	t.Log(err)
	if readFileString(t, path) != before {
		t.Error("the file changed in a coding agent's session")
	}
}

// TestSettingsUnsetsAModelKeyAtItsLayerSpelling: the same key at the spelling
// `fugaro models use` writes and the read prints,
// `layer.defaults.agent.models.*` — a removal has to reach it too, or the key a
// write leaves in the layer file has no command that clears it.
func TestSettingsUnsetsAModelKeyAtItsLayerSpelling(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteLayerFile(t, settingsLayerVision)
	noTerminal(t)
	if out, _, err := execute(t, "settings", "unset", "layer.defaults.agent.models.reviewer", "--layer", "project"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got := readFileString(t, path)
	if strings.Contains(got, "reviewer") {
		t.Errorf("unset left the slot behind:\n%s", got)
	}
	if !strings.Contains(got, "vision") {
		t.Errorf("the removal took the slot beside it too:\n%s", got)
	}
}

// The project layer refuses an empty block under defaults, so an unset of a
// block's only key takes the block with it, and stops at one with other keys.
func TestSettingsUnsetTakesTheLayerBlocksItEmpties(t *testing.T) {
	const skills = "layer.defaults.agent.crafts.coder.skills"
	for name, tc := range map[string]struct{ key, layer, want string }{
		"a craft's only key": {skills, "defaults:\n  agent:\n    crafts:\n      coder:\n        skills:\n          - a\n", ""},
		"a craft beside it": {
			skills,
			"defaults:\n  agent:\n    crafts:\n      coder:\n        skills:\n          - a\n      review:\n        skills:\n          - b\n",
			"defaults:\n  agent:\n    crafts:\n      review:\n        skills:\n          - b\n",
		},
		"another block's only key": {"layer.defaults.agent.max_budget_usd", "defaults:\n  agent:\n    max_budget_usd: 5\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			settingsWriteHome(t)
			path := settingsWriteLayerFile(t, tc.layer)
			noTerminal(t)
			head := strings.TrimSuffix(readFileString(t, path), tc.layer)
			if out, _, err := execute(t, "settings", "unset", tc.key, "--layer", "project"); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if got := readFileString(t, path); got != head+tc.want {
				t.Errorf("the layer is\n%s\nwant\n%s", got, head+tc.want)
			}
		})
	}
}

// TestSettingsUnsetStillRefusesAKeyOutsideTheGenericPathsList: the removal
// reaches a family's key only where the generic path's own list carries it
// (spec §4.4), and the sentence for every other one is the one it always was.
// `bitbucket_api_roots` is a key the writer table answers for, so the refusal
// prints the line that writes it; `bitbucket_tokens.*.name` is a key no command of this
// binary writes, so the refusal names the family — the family's sentence and
// not the allowlist's, which is the one the removal path has to keep asking for
// on its own.
func TestSettingsUnsetStillRefusesAKeyOutsideTheGenericPathsList(t *testing.T) {
	settingsWriteHome(t)
	_, _, err := execute(t, "settings", "unset", "bitbucket_api_roots", "--layer", "local")
	if err == nil {
		t.Fatal("settings unset removed a key the generic path's list does not carry")
	}
	if !strings.Contains(err.Error(), "fugaro secrets set --bitbucket-api-root") {
		t.Errorf("the refusal does not print the line that writes the key: %v", err)
	}
	_, _, err = execute(t, "settings", "unset", "bitbucket_tokens.*.name", "--layer", "local")
	if err == nil {
		t.Fatal("settings unset removed a key no command writes")
	}
	if !strings.Contains(err.Error(), "bitbucket_tokens.*.name is written by fugaro secrets, not by the generic path") {
		t.Errorf("the refusal does not name the family: %v", err)
	}
	if strings.Contains(err.Error(), "is not a key the generic path writes") {
		t.Errorf("the refusal names the allowlist instead of the family: %v", err)
	}
}

// TestSettingsUnsetOfACeilingAsksForTheTypedProjectName: removal crosses the
// same boundary as loosening (spec §4.3), so with no terminal and no --yes it
// is refused; --yes is the other answer D1107 allows outside a coding agent's
// session.
func TestSettingsUnsetOfACeilingAsksNothing(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML("budget:\n  per_run_usd: 10\n"))
	noTerminal(t)
	if out, _, err := execute(t, "settings", "unset", "budget.per_run_usd", "--layer", "repo"); err != nil {
		t.Fatalf("removing a ceiling with no terminal asked for an answer: %v\n%s", err, out)
	}
	if got := readFileString(t, path); strings.Contains(got, "per_run_usd") {
		t.Errorf("unset left the ceiling behind:\n%s", got)
	}
}

// TestSettingsUnsetOfNothingIsAnExitZeroSentence: nothing to remove is a no-op
// with a sentence and exit 0, so an idempotent script does not fail (spec §4.3).
func TestSettingsUnsetOfNothingIsAnExitZeroSentence(t *testing.T) {
	settingsWriteHome(t)
	out, _, err := execute(t, "settings", "unset", "commit_name", "--layer", "local")
	if err != nil {
		t.Fatalf("unset of nothing = %v, want exit 0", err)
	}
	if !strings.Contains(out, "nothing to unset") {
		t.Errorf("the no-op prints no sentence:\n%s", out)
	}
	if strings.Contains(out, "next:") {
		t.Errorf("the no-op claims there is something to publish:\n%s", out)
	}
}

// TestSettingsSetNamesNoSecondStep: a local edit ends on what it did and never
// on a list of steps (spec §1, composite AP5). The edit runs the step its key
// declares itself — the policy stage, which the node is derived from — so the
// command that made the change is the command that published it, and the
// operator is sent nowhere else. The one command this file may name is
// `fugaro apply`, and only when the step was left owed (D1563): the second half
// below is that case, and it is the only line of either ending that carries a
// `next:`-shaped hand-off.
func TestSettingsSetNamesNoSecondStep(t *testing.T) {
	settingsWriteHome(t)
	out, _, err := execute(t, "settings", "set", "commit_name", "person-1", "--layer", "local")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "applied "+initflow.Policy) {
		t.Errorf("the local edit does not end on the stage that publishes it:\n%s", out)
	}
	if strings.Contains(out, "next:") || strings.Contains(out, "fugaro update") {
		t.Errorf("the edit hands off to a second command:\n%s", out)
	}

	out, _, err = execute(t, "settings", "set", "commit_name", "person-2", "--layer", "local", "--no-apply")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "saved, not live yet: "+initflow.Policy+" still owed") {
		t.Errorf("--no-apply does not say what is still owed:\n%s", out)
	}
	named := []string{}
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if strings.Contains(line, "fugaro apply") {
			named = append(named, line)
		}
	}
	if len(named) != 1 {
		t.Errorf("the owed ending names `fugaro apply` in %d lines, want exactly the one:\n%s", len(named), out)
	}
}

// TestSettingsSetFollowupLocalOwesPublish: the follow-up block is written at
// `--layer local` (R3 of docs/project-wide-repo-keys) — the layer the write
// refused while the rows were repository-only — and that write owes the policy
// stage, because the published node is where a run reads the block and the node
// is derived from this machine's config (D2615). The command runs that stage, and
// a write that leaves it owed says so.
func TestSettingsSetFollowupLocalOwesPublish(t *testing.T) {
	_, localPath := settingsWriteHome(t)
	noTerminal(t)

	out, errOut, err := execute(t, "settings", "set", "followup.trusted", "--add", "625256", "--layer", "local", "--no-apply")
	if err != nil {
		t.Fatalf("settings set followup.trusted --add 625256 --layer local: %v\n%s%s", err, out, errOut)
	}
	if !strings.Contains(out, "saved, not live yet: "+initflow.Policy+" still owed") {
		t.Errorf("the local write does not say the stage that publishes it is owed:\n%s", out)
	}
	lc, err := localcfg.Load(localPath)
	if err != nil {
		t.Fatalf("the file the write left does not load: %v", err)
	}
	if lc.Followup == nil || len(lc.Followup.Trusted) != 1 || lc.Followup.Trusted[0] != "625256" {
		t.Fatalf("after the write the file's followup block = %+v, want trusted [625256]", lc.Followup)
	}

	// Without --no-apply the command closes on that stage: the command that made
	// the change is the command that published it.
	out, errOut, err = execute(t, "settings", "set", "followup.allow_public", "true", "--layer", "local")
	if err != nil {
		t.Fatalf("settings set followup.allow_public true --layer local: %v\n%s%s", err, out, errOut)
	}
	if !strings.Contains(out, "applied "+initflow.Policy) {
		t.Errorf("the local write does not end on the stage that publishes it:\n%s", out)
	}
	lc, err = localcfg.Load(localPath)
	if err != nil {
		t.Fatalf("the file the write left does not load: %v", err)
	}
	if lc.Followup == nil || !lc.Followup.AllowPublic {
		t.Errorf("after the write the file's followup block = %+v, want allow_public true", lc.Followup)
	}
}

// TestSettingsSetWritesNothingInTheCloud: the write path edits a local file and
// opens nothing else. It runs here with no GCP credentials, no Firebase project
// and no network configured, which a cloud write could not do.
func TestSettingsSetWritesNothingInTheCloud(t *testing.T) {
	for _, k := range []string{"GOOGLE_APPLICATION_CREDENTIALS", "GOOGLE_CLOUD_PROJECT", "CLOUDSDK_CORE_PROJECT", "FUGARO_RTDB_URL"} {
		t.Setenv(k, "")
	}
	_, localPath := settingsWriteHome(t)
	out, _, err := execute(t, "settings", "set", "commit_name", "person-1", "--layer", "local")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(readFileString(t, localPath), "commit_name: person-1") {
		t.Error("the write did not land in the local file")
	}
	for _, word := range []string{"gs://", "bucket", "database", "firebase"} {
		if strings.Contains(strings.ToLower(out), word) {
			t.Errorf("the write mentions %q, which is not a local edit:\n%s", word, out)
		}
	}
}

// TestTheThreeEditorsPreserveBytesTheSameWay: one editor, three documents
// (D847). The same shape of edit — a scalar added under a mapping, with a
// comment above it and lines the edit does not touch — leaves the same things
// standing in the local config, the local layer file and a repository's
// fugaro.yaml.
func TestTheThreeEditorsPreserveBytesTheSameWay(t *testing.T) {
	_, localPath := settingsWriteHome(t)
	layerPath, err := localcfg.ReposFile(os.Getenv, "aurora")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(layerPath, []byte("# the layer's own note\nversion: 1\nproject: aurora\ngcp_project: aurora-gcp\ndefaults:\n  git:\n    provider: github\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	repoPath := settingsWriteCheckout(t, settingsRepoYAML(""))

	cases := []struct {
		name  string
		path  string
		args  []string
		key   string
		added string
	}{
		{"local config", localPath, []string{"settings", "set", "commit_name", "person-1", "--layer", "local"}, "commit_name", "commit_name: person-1"},
		{"project layer", layerPath, []string{"settings", "set", "layer.defaults.agent.max_budget_usd", "30", "--layer", "project"}, "layer.defaults.agent.max_budget_usd", "max_budget_usd: 30"},
		{"fugaro.yaml", repoPath, []string{"settings", "set", "git.base_branch", "develop", "--layer", "repo"}, "git.base_branch", "base_branch: develop"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := readFileString(t, tc.path)
			out, _, err := execute(t, tc.args...)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			after := readFileString(t, tc.path)
			if !strings.Contains(after, tc.added) {
				t.Errorf("the edit did not land:\n%s", after)
			}
			// Every line of the old file that is not the added one stands
			// exactly as it was, comments included.
			for _, line := range strings.Split(strings.TrimRight(before, "\n"), "\n") {
				if !strings.Contains(after, line) {
					t.Errorf("the edit dropped %q:\n%s", line, after)
				}
			}
		})
	}
}

// settingsGetRowLine is the one row `settings get` prints for key: the line
// whose first field is the key, under the table's columns header. The two
// tests below read it by its key rather than by its line number, because `get`
// prints the setting's own label and description above the table as soon as
// the metadata table has an entry for the key (SM-E, D2908) and neither key
// here has one yet: the two lines SM4 adds for max_parallel and commit_name
// move the row down without changing it.
func settingsGetRowLine(t *testing.T, out, key string) string {
	t.Helper()
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	for i, line := range lines {
		fields := strings.Fields(line)
		if i == 0 || len(fields) == 0 || fields[0] != key {
			continue
		}
		if got := strings.Join(strings.Fields(lines[i-1]), " "); got != "KEY SCOPE VALUE WINS DEFAULT STATE" {
			continue
		}
		return line
	}
	t.Fatalf("settings get %s prints no row for it under the table's columns header, got:\n%s", key, out)
	return ""
}

// TestSettingsGetOnAKeySetNowhereIsTheDefaultRowAndExitZero: `get` is this
// task's subcommand, and a key set nowhere prints its default row and exits 0
// rather than failing an idempotent script (spec §4.1, D852).
func TestSettingsGetOnAKeySetNowhereIsTheDefaultRowAndExitZero(t *testing.T) {
	settingsWriteHome(t)
	out, _, err := execute(t, "settings", "get", "max_parallel")
	if err != nil {
		t.Fatalf("settings get on a key set nowhere = %v, want exit 0", err)
	}
	row := settingsGetRowLine(t, out, "max_parallel")
	fields := strings.Fields(row)
	if len(fields) < 5 {
		t.Fatalf("row = %q, want max_parallel and its columns", row)
	}
	if fields[3] != "default" {
		t.Errorf("WINS = %q, want default", fields[3])
	}
	if fields[2] != fields[4] {
		t.Errorf("VALUE = %q and DEFAULT = %q, want the default in both", fields[2], fields[4])
	}
}

// TestSettingsGetShowsTheRowOfAKeyALayerSets: the same subcommand on a key a
// layer does set prints the winning value and names the layer that decided it,
// so `get` is the read and not a second default-printing path.
func TestSettingsGetShowsTheRowOfAKeyALayerSets(t *testing.T) {
	settingsWriteHome(t)
	if out, _, err := execute(t, "settings", "set", "commit_name", "person-1", "--layer", "local"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	out, _, err := execute(t, "settings", "get", "commit_name")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	row := settingsGetRowLine(t, out, "commit_name")
	fields := strings.Fields(row)
	if len(fields) < 5 {
		t.Fatalf("row = %q, want commit_name and its columns", row)
	}
	if fields[2] != "person-1" {
		t.Errorf("VALUE = %q, want the value the layer holds", fields[2])
	}
	if fields[3] != "local" {
		t.Errorf("WINS = %q, want local", fields[3])
	}
}

// TestSettingsGetRefusesAnUnknownKeyWithTheNearest: `get` refuses a name no
// key matches the way the read does — non-zero, with the nearest registry
// names — rather than printing an empty table a script would read as "unset".
func TestSettingsGetRefusesAnUnknownKeyWithTheNearest(t *testing.T) {
	settingsWriteHome(t)
	out, _, err := execute(t, "settings", "get", "budget.per_run_uds")
	if err == nil {
		t.Fatalf("an unknown key is refused, got:\n%s", out)
	}
	if !strings.Contains(err.Error(), "budget.per_run_usd") {
		t.Errorf("refusal = %q, want the nearest registry name", err.Error())
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("exit code = %d, want %d", ExitCode(err), ExitUserError)
	}
}

// TestSettingsSetUnknownKeyHintNamesOnlyKeysItCouldWrite: the refusal's nearest
// names come from the keys `set` writes, not from the whole registry — and the
// two budget rows this test used to name as refused are two of the keys it
// writes (D1179), so a misspelling of one is now answered with the key itself
// rather than with a neighbour the person did not mean.
func TestSettingsSetUnknownKeyHintNamesOnlyKeysItCouldWrite(t *testing.T) {
	settingsWriteHome(t)
	for _, c := range []struct{ key, want string }{
		{"budget.per_day_uds", "budget.per_day_usd"},
		{"budget.per_dy_usd", "budget.per_day_usd"},
		{"budget.mod", "budget.mode"},
		// A row a family owns is not the answer: agent.model is the models
		// family's and auth the routing family's (RA20), and the nearest
		// names this command writes are the agent block's own.
		{"agent.modl", "agent.review"},
	} {
		t.Run(c.key, func(t *testing.T) {
			_, _, err := execute(t, "settings", "set", c.key, "1", "--layer", "local")
			if err == nil {
				t.Fatalf("settings set wrote the unknown key %s", c.key)
			}
			_, hint, ok := strings.Cut(err.Error(), "the nearest are ")
			if !ok {
				t.Fatalf("the refusal names no nearest keys: %v", err)
			}
			settingsHintNeverNames(t, hint)
			if c.want != "" && !strings.Contains(hint, c.want) {
				t.Errorf("the hint does not name %s:\n%s", c.want, hint)
			}
		})
	}
}

// settingsRefusalHint is the nearest-names tail of a refusal: the rows it
// named, or a failure when it named none.
func settingsRefusalHint(t *testing.T, err error) string {
	t.Helper()
	_, hint, ok := strings.Cut(err.Error(), "the nearest are ")
	if !ok {
		t.Fatalf("the refusal names no nearest keys: %v", err)
	}
	return hint
}

// settingsHintNames is the keys a refusal's hint named, in the order it
// printed them.
func settingsHintNames(hint string) []string {
	out := []string{}
	for _, name := range strings.Split(hint, ", ") {
		if name = strings.TrimSpace(name); name != "" {
			out = append(out, name)
		}
	}
	return out
}

// settingsHintNeverNames pins the keys a write's hint must never name: the
// registry rows another command family writes — the hint's whole point is the
// keys this path writes, and a name it cannot write sends the person from this
// refusal to the next one — every endpoints.* name, which is the installation's
// own plumbing, and the rows the registry marks Sensitive, whose value the diff
// a write shows would print. A name is matched whole, the way the hint prints
// it, so a key that merely contains a refused one is not read as it.
func settingsHintNeverNames(t *testing.T, hint string) {
	t.Helper()
	refused := map[string]bool{}
	for _, row := range settings.Rows() {
		_, family := settingsFamilyCommands[row.Owner]
		if family || strings.HasPrefix(row.Key, "endpoints.") || row.Sensitive {
			refused[row.Key] = true
		}
	}
	for _, name := range settingsHintNames(hint) {
		if refused[name] {
			t.Errorf("the hint names %s, which this command refuses:\n%s", name, hint)
		}
	}
}

// settingsWriteFixtures lays out this machine's three writable documents — the
// local project config, the local project layer file and a checkout's
// fugaro.yaml — so a test can probe a key in the layer it is set in.
func settingsWriteFixtures(t *testing.T) {
	t.Helper()
	settingsWriteHome(t)
	settingsWriteLayerFile(t, "")
	settingsWriteCheckout(t, settingsRepoYAML(""))
}

// settingsProbeItem is the item --add writes when a test only needs to know
// whether a key takes a list: a plain string, which a label, a reviewer and a
// model ID all take.
const settingsProbeItem = "probe-item"

// settingsProbeItems are the items of the list keys whose validator is
// stricter than "any string": budget.allowed_models refuses a name that is not
// an explicit model ID (config.CheckModelID), followup.trusted refuses
// anything but a GitHub numeric user ID, and verifier_accounts refuses anything
// but the bare address a Google ID token's email claim carries
// (policy.ValidVerifierAccounts). A plain item is refused by those loaders
// whatever the list says, which is a probe that measures the validator rather
// than the key. The probe writes the item its key needs, and every other key
// takes settingsProbeItem.
var settingsProbeItems = map[string]string{
	"budget.allowed_models": "claude-probe-9-9",
	"followup.trusted":      "100000002",
	"verifier_accounts":     "verifier@example.invalid",
	// The pause step list takes a step and nothing else
	// (projectpolicy.PauseStepHalt), so the plain probe word is refused by the
	// loader and the list key is measured with the member it needs.
	"pause.on_exhausted": "halt",
}

// settingsAddLands reports whether `--add` lands on key, in the layer the row
// is set in. It asks the command rather than a second list, so what "a key that
// takes a list" means is the documents' own loaders' answer. The row comes from
// settingsWriteLookup — the write path's own resolution — rather than from
// settings.Lookup: a wildcard row's concrete spelling (`workflows.web.needs`) is
// the key a write lands on, and no registry row is keyed under it.
func settingsAddLands(t *testing.T, key string) bool {
	t.Helper()
	row, _, ok := settingsWriteLookup(key)
	if !ok {
		t.Fatalf("%s is not a key the write resolves to a row", key)
	}
	layer := settingsDefaultLayer(row)
	if layer == "" {
		t.Fatalf("%s may be set in no layer a write lands in", key)
	}
	item := settingsProbeItem
	if strict, ok := settingsProbeItems[key]; ok {
		item = strict
	}
	_, _, err := execute(t, "settings", "set", key, "--add", item, "--layer", layer)
	return err == nil
}

// TestSettingsSetUnknownKeyHintNamesOnlyRowsTheWriteAccepts: the refusal's
// nearest names come from the rows this command accepts, and never from a
// registry row it refuses (spec §4.4). The allowlist alone is not that set: it
// carries the blocks whole, so `agent.model` reaches the hint through the
// `agent.` prefix while the models family owns the row and `settings set`
// refuses it, and the hint that answered `budget.mod` with it sent the person
// from this refusal to the next one.
func TestSettingsSetUnknownKeyHintNamesOnlyRowsTheWriteAccepts(t *testing.T) {
	settingsWriteHome(t)
	_, _, err := execute(t, "settings", "set", "budget.mod", "1", "--layer", "local")
	if err == nil {
		t.Fatal("settings set wrote the unknown key budget.mod")
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("exit code = %d, want %d", ExitCode(err), ExitUserError)
	}
	hint := settingsRefusalHint(t, err)
	settingsHintNeverNames(t, hint)
	named := settingsHintNames(hint)
	if len(named) == 0 {
		t.Fatalf("the refusal named no key at all: %v", err)
	}
	for _, key := range named {
		if _, err := settingsWriteRow(key); err != nil {
			t.Errorf("the hint names %s, which this command refuses: %v", key, err)
		}
	}
}

// TestSettingsSetAddHintNamesOnlyListKeysTheWriteAccepts: `--add` and `--remove`
// edit a string-list key, so the hint that answers a misspelling of one names
// the keys that take a list and nothing else. A scalar row answered `--add`
// with itself sends the person from this refusal to the loader's, which is
// where `--add` on a scalar ends.
func TestSettingsSetAddHintNamesOnlyListKeysTheWriteAccepts(t *testing.T) {
	settingsWriteFixtures(t)
	_, _, err := execute(t, "settings", "set", "budget.mod", "--add", settingsProbeItem, "--layer", "local")
	if err == nil {
		t.Fatal("settings set --add wrote the unknown key budget.mod")
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("exit code = %d, want %d", ExitCode(err), ExitUserError)
	}
	hint := settingsRefusalHint(t, err)
	settingsHintNeverNames(t, hint)
	named := settingsHintNames(hint)
	if len(named) == 0 {
		t.Fatalf("the refusal named no key at all: %v", err)
	}
	for _, key := range named {
		if _, err := settingsWriteRow(key); err != nil {
			t.Errorf("the hint names %s, which this command refuses: %v", key, err)
		}
		if !settingsAddLands(t, key) {
			t.Errorf("the hint names %s, where --add does not land:\n%s", key, hint)
		}
	}
	if !strings.Contains(hint, "budget.allowed_models") {
		t.Errorf("the hint names no list key near budget.mod:\n%s", hint)
	}
}

// TestSettingsAddHintListKeysAreTheKeysThatTakeAList: the list the --add hint
// draws from is the write path's own answer and not a second opinion. Every row
// the write accepts is probed once, in the layer it is set in, and the probe
// has to agree with the list: --add lands on the rows it names and the
// document's own loader refuses it on the rest. A list key added to the
// registry later — or a row that stops taking one — fails here, where a stale
// list would leave the hint naming keys that cannot take it.
func TestSettingsAddHintListKeysAreTheKeysThatTakeAList(t *testing.T) {
	settingsWriteFixtures(t)
	accepted := 0
	for _, row := range settings.Rows() {
		if !settingsHintRow(row) {
			continue
		}
		accepted++
		if got, want := settingsAddLands(t, row.Key), settingsHintListKeys[row.Key]; got != want {
			t.Errorf("%s: --add lands = %v, the hint's list says %v", row.Key, got, want)
		}
	}
	if accepted == 0 {
		t.Fatal("no row of the registry is one the write accepts: the probe checked nothing")
	}
	// The other direction: a name on the list the write refuses would be a key
	// the loop above never reaches, so it is probed on its own. A wildcard entry
	// is the one exception and is probed at its concrete spelling instead: the
	// literal `*` is a map entry no write lands on — settingsAddLands would
	// measure the map rule rather than the key — while the concrete spelling is
	// the one a person types and the one the writer table's argv is built for
	// (`workflows.web.needs`, W3).
	for key := range settingsHintListKeys {
		if strings.Contains(key, "*") {
			key = writerProbeKey(key)
		}
		if !settingsAddLands(t, key) {
			t.Errorf("%s: the hint's list names it, and --add does not land there", key)
		}
	}
}

// settingsWriteLayerFile writes the local project layer file the way
// `fugaro update` seeds it: the anchors its own loader requires, plus whatever
// the caller adds.
func settingsWriteLayerFile(t *testing.T, extra string) string {
	t.Helper()
	path, err := localcfg.ReposFile(os.Getenv, "aurora")
	if err != nil {
		t.Fatal(err)
	}
	body := "version: 1\nproject: aurora\ngcp_project: aurora-gcp\n" + extra
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestSettingsGenericKeyIsSpec44sAllowlist: the generic path writes spec §4.4's
// names and the two decisions that widened the list, and nothing else. The
// names are spelled the way the registry spells them: the project layer's own
// block carries the `layer.` prefix (SD14), so §4.4's `default_template` and
// `defaults.git.*` are `layer.default_template` and `layer.defaults.git.*` here,
// and a wildcard block is spelled by its pattern (D1161).
//
// `credentials.` left this list with K1 (D2613): §4.4 hands the name to this
// path, but the registry's `credentials.*` rows are the published node's
// spelling of the credentials cascade, whose writer is `fugaro accounts cascade
// set` — and the prefix is what let a `credentials.` name reach the allowlist's
// own branch at all. Every other key under it is refused with it, and the
// refusal names the command rather than this list (settingsRefuseRow's
// family-first order).
//
// The list is the first of the refusals, not the only one: a name it holds is
// still refused when a family owns it (layer.defaults.agent.model) or when it
// has a varying segment (the literal `workflows.*.commands.test`).
func TestSettingsGenericKeyIsSpec44sAllowlist(t *testing.T) {
	allowed := []string{
		// §4.4: "budget.{per_run_usd,max_run_tokens,allowed_models,unreachable_grace}".
		"budget.per_run_usd", "budget.max_run_tokens", "budget.allowed_models", "budget.unreachable_grace",
		"base_branch", "max_parallel", "update_check", "watch.burn_alert_usd_per_hour",
		"commit_name", "commit_email",
		"agent.review_rounds", "agent.max_budget_usd", "agent.recipe",
		"git.base_branch", "git.pr.labels",
		"followup.trusted", "followup.allow_public",
		"governance.review_ratio", "governance.stage_budget", "layer.governance.review_ratio",
		"layer.default_template", "layer.defaults.git.provider", "layer.defaults.agent.review_rounds",
		"clone_urls.github",
		// D1179: the four rows of a repository's own budget block are one set.
		"budget.mode", "budget.per_day_usd",
		// D1161: the wildcard blocks this design manages, in the registry's
		// spelling — the pattern, not a concrete spelling of it.
		"workflows.*.commands.test", "workflows.*.image.apt", "workflows.*.secrets",
		"layer.templates.*.image.apt", "layer.templates.*.cache.*.key", "layer.templates.*.secrets", "layer.ab.rate",
		// D1173 (G10): the four rows of a repository's own entry that a person
		// writes are the generic path's; the machine-written vertex and
		// credentials_service_ready beside them stay the project family's.
		"repos.*.provider", "repos.*.base_branch", "repos.*.workflows", "repos.*.github_app_id",
	}
	for _, key := range allowed {
		if !settingsGenericKey(key) {
			t.Errorf("settingsGenericKey(%q) = false, and a decision hands it to the generic path", key)
		}
	}
	refused := []string{
		"endpoints.compute", "terraform.state_bucket", "policy_generation", "layer_generation",
		"credentials_service.url", "budget.rtdb_url", "budget.firebase_api_key",
		"name", "runs_bucket", "bucket_url", "repos.*.vertex",
		"providers.*.base_url", "bitbucket_api_roots", "model_prices", "routing.claude",
		// K1: the cascade's block left this list's prefixes, and both spellings
		// of a member are the accounts family's — the carrier the command
		// writes and the node's own leaf beside it (D2607, D2613).
		"credentials.fallback", "credentials.concurrency_per_token",
		"credential_cascade.fallback", "credential_cascade.concurrency_per_token",
		// The registry's other wildcard rows, and the blocks the layer's own
		// file holds that this design hands to no command of this path.
		"claude_accounts.*.allow_data_to", "project_secrets.*.proxy",
		"model_prices.*.input_per_m", "layer.claude_models", "layer.gcp_project",
	}
	for _, key := range refused {
		if settingsGenericKey(key) {
			t.Errorf("settingsGenericKey(%q) = true, and no decision hands it to the generic path", key)
		}
	}
}

// TestSettingsSetCredentialsRefusesNamingTheCascadeCommand is item 5 of the
// owner's direction on the cascade (K1, D2613): the generic path does not write
// a cascade member, and the refusal names the command that does — the whole
// command line with the flag that writes the member, so a person who typed the
// key is handed the write rather than a family they would have to look up.
//
// Both spellings are held to it: `credentials.<leaf>` is the published node's
// name for the block, which is the spelling `fugaro settings` reads, and
// `credential_cascade.<leaf>` is this machine's own carrier, which is the file
// the command edits (F23, D2607). A refusal that answered one of the two with
// the allowlist's sentence would send a person looking for a key this release
// does not write either way. The member held to it here is one the command
// still writes: the two R4 retires answer with `fugaro routing set`, which is
// the line that runs (MG4, TestRetiredRowsNameTheRoutingCommand).
func TestSettingsSetCredentialsRefusesNamingTheCascadeCommand(t *testing.T) {
	_, localPath := settingsWriteHome(t)
	before := readFileString(t, localPath)

	for _, key := range []string{"credentials.backoff.cap", "credential_cascade.backoff.cap"} {
		t.Run(key, func(t *testing.T) {
			out, _, err := execute(t, "settings", "set", key, "5h")
			if err == nil {
				t.Fatalf("settings set wrote %s:\n%s", key, out)
			}
			if ExitCode(err) != ExitUserError {
				t.Errorf("exit %d, want a user error: %v", ExitCode(err), err)
			}
			for _, want := range []string{
				key + " is written by fugaro accounts cascade set, not by the generic path",
				"run `fugaro accounts cascade set --backoff-cap <value>`",
			} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal does not carry %q: %v", want, err)
				}
			}
		})
	}
	if got := readFileString(t, localPath); got != before {
		t.Errorf("a refused write changed the file:\n%s", got)
	}
}

// TestSettingsSetRefusesEveryKeyOutsideSpec44: the installation's own plumbing
// is refused by name, so `settings set` can never be turned into a second path
// that writes an endpoint, a Terraform switch or a generation counter (spec
// §4.4, D853). The refusal names the key and nothing is written anywhere.
func TestSettingsSetRefusesEveryKeyOutsideSpec44(t *testing.T) {
	_, localPath := settingsWriteHome(t)
	before := readFileString(t, localPath)
	for _, key := range []string{
		"endpoints.compute", "terraform.state_bucket", "policy_generation", "layer_generation",
		"credentials_service.url", "budget.rtdb_url", "name", "runs_bucket", "bucket_url",
		// The two schedules (R13): the spellings without the layer prefix are
		// refused, because the layer key is the row the generic path writes —
		// `layer.jobs.reports.paused` and `layer.jobs.catalog_check.paused` are
		// its rows since R1 of docs/config-ownership (D2603), and
		// `jobs.reports.paused` names no row at all. `paused: false` is still
		// the one direction here that starts a job, which is the layer write's
		// own question and not this refusal's.
		"jobs.reports.paused", "jobs.catalog_check.paused",
	} {
		t.Run(key, func(t *testing.T) {
			out, _, err := execute(t, "settings", "set", key, "x")
			if err == nil {
				t.Fatalf("settings set wrote %s:\n%s", key, out)
			}
			if ExitCode(err) != ExitUserError {
				t.Errorf("exit %d, want %d (a user error: nothing was attempted)", ExitCode(err), ExitUserError)
			}
			if !strings.Contains(err.Error(), key) {
				t.Errorf("the refusal does not name the key: %v", err)
			}
			if readFileString(t, localPath) != before {
				t.Errorf("the refused write changed the local config")
			}
		})
	}
}

// TestSettingsSetRefusesASensitiveKeyAndNeverPrintsItsValue: a row marked
// Sensitive is refused before the diff is built, so the value the person typed
// never reaches the output — not the diff, not the refusal (spec §2.3).
func TestSettingsSetRefusesASensitiveKeyAndNeverPrintsItsValue(t *testing.T) {
	_, localPath := settingsWriteHome(t)
	before := readFileString(t, localPath)
	const value = "not-a-real-credential-value"
	out, _, err := execute(t, "settings", "set", "budget.firebase_api_key", value, "--layer", "local")
	if err == nil {
		t.Fatalf("settings set wrote a sensitive row:\n%s", out)
	}
	if !strings.Contains(err.Error(), "sensitive") {
		t.Errorf("the refusal does not say why: %v", err)
	}
	if printed := out + err.Error(); strings.Contains(printed, value) {
		t.Errorf("the sensitive value reached the output:\n%s", printed)
	}
	if readFileString(t, localPath) != before {
		t.Error("the refused write changed the local config")
	}
}

// TestSettingsCeilingKeyCoversTheCapsAndTheLayerSpellings: D846's prefix test
// is `budget.*` and `governance.*`, the agent block's two caps are the same
// boundary under their own names, the orchestrator daemon's guardrails are that
// boundary again (D1239, O4) — a raise of one bounds how much work the whole
// project's orchestrator sets going at once — and the project layer is the same
// setting under the `layer.` prefix (SD14): its own block and its `defaults.`
// block, which is the cap every repository the layer templates runs with.
func TestSettingsCeilingKeyCoversTheCapsAndTheLayerSpellings(t *testing.T) {
	for _, key := range []string{
		"budget.per_run_usd", "budget.mode", "budget.allowed_models",
		"governance.review_ratio", "governance.stage_budget",
		"layer.governance.review_ratio",
		"agent.max_budget_usd", "agent.max_run_tokens",
		"layer.defaults.agent.max_budget_usd",
		"orchestrator.max_running", "orchestrator.spawn_per_day",
		"orchestrator.decision_model_per_class",
	} {
		if !settingsCeilingKey(key) {
			t.Errorf("settingsCeilingKey(%q) = false, and D846 makes it a ceiling", key)
		}
	}
	for _, key := range []string{"git.base_branch", "agent.review_rounds", "followup.allow_public", "layer.defaults.git.provider"} {
		if settingsCeilingKey(key) {
			t.Errorf("settingsCeilingKey(%q) = true, and it is no ceiling", key)
		}
	}
}

// TestSettingsLoosensRanksABudgetMode: budget.mode is a ceiling whose values
// are ordered, not compared as numbers: enforce is the tightest, then observe,
// then off, and only a write that moves down the order is a loosening
// (policy.Merge's order). The write path never reaches this — the allowlist
// refuses budget.mode — but the publish door does, so a node republished at a
// stronger mode has to stay outside the loosening it would otherwise be.
func TestSettingsLoosensRanksABudgetMode(t *testing.T) {
	cases := []struct {
		old, new string
		want     bool
	}{
		{"enforce", "observe", true},
		{"enforce", "off", true},
		{"observe", "enforce", false},
		{"observe", "off", true},
		{"enforce", "enforce", false},
	}
	for _, tc := range cases {
		if got := settingsLoosens("budget.mode", tc.old, tc.new); got != tc.want {
			t.Errorf("settingsLoosens(budget.mode, %q, %q) = %v, want %v", tc.old, tc.new, got, tc.want)
		}
	}
}

// TestSettingsLoosensTreatsAWiderModelListAsAWidening: budget.allowed_models
// loosens when the new list holds a model the old one did not — a subset is a
// tightening, so dropping a model is not the typed form.
func TestSettingsLoosensTreatsAWiderModelListAsAWidening(t *testing.T) {
	cases := []struct {
		old, new string
		want     bool
	}{
		{"a,b", "a", false},
		{"a,b", "a,b", false},
		{"a", "a,b", true},
		{"a,b", "a,c", true},
	}
	for _, tc := range cases {
		if got := settingsLoosens("budget.allowed_models", tc.old, tc.new); got != tc.want {
			t.Errorf("settingsLoosens(budget.allowed_models, %q, %q) = %v, want %v", tc.old, tc.new, got, tc.want)
		}
	}
}

// TestSettingsLoosensTreatsAnUnknownValueFormAsAWidening: a ceiling value this
// Fugaro cannot compare is not proof that the write tightens, so it takes the
// typed name. D846's asymmetry — the safe half is asking — is the point.
func TestSettingsLoosensTreatsAnUnknownValueFormAsAWidening(t *testing.T) {
	for _, tc := range []struct{ old, new string }{
		{"10", "many"},
		{"many", "10"},
		{"enforce", "unknown-mode"},
	} {
		if !settingsLoosens("budget.per_run_usd", tc.old, tc.new) {
			t.Errorf("settingsLoosens(budget.per_run_usd, %q, %q) = false, want true (an unknown form is not a proven tightening)", tc.old, tc.new)
		}
	}
}

// TestSettingsSetLooseningAGovernanceCeilingAsksForTheTypedProjectName: the
// other half of D846's prefix test, and the one at --layer repo — a governance
// ratio written into a repository's own file crosses the same boundary.
func TestSettingsSetLooseningAGovernanceCeilingAsksNothing(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML("governance:\n  review_ratio: 0.5\n"))
	before := readFileString(t, path)
	noTerminal(t)
	if out, _, err := execute(t, "settings", "set", "governance.review_ratio", "0.9", "--layer", "repo"); err != nil {
		t.Fatalf("a governance ceiling with no terminal asked for an answer: %v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "review_ratio: 0.9") || got == before {
		t.Errorf("fugaro.yaml does not carry the loosened ceiling:\n%s", got)
	}
}

// TestSettingsSetLayersGovernanceBlockIsAWideningThatAsksNothing: the project
// layer's own `layer.governance.*` is the same ceiling under the prefix SD14
// gives it, so it is the widening direction exactly as `governance.*` is — and
// like every widening it asks nothing for itself (D1552, D1555).
func TestSettingsSetLayersGovernanceBlockIsAWideningThatAsksNothing(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteLayerFile(t, "governance:\n  review_ratio: 0.5\n")
	noTerminal(t)
	if out, _, err := execute(t, "settings", "set", "layer.governance.review_ratio", "0.9", "--layer", "project"); err != nil {
		t.Fatalf("a layer ceiling with no terminal asked for an answer: %v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "review_ratio: 0.9") {
		t.Errorf("the layer file does not carry the loosened ceiling:\n%s", got)
	}
}

// TestSettingsSetTreatsEveryBooleanSpellingAsTurningAFollowupKeyOn: the value
// on the command line is read the way the config decoder reads it, so `True`,
// `TRUE`, `yes` and `on` are the same widening as `true` and ask for the typed
// name just the same. The decoder is asked here, not a second table, so the two
// cannot part company.
func TestSettingsSetTreatsEveryBooleanSpellingAsTurningAFollowupKeyOn(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML(""))
	noTerminal(t)
	for _, spelling := range []string{"true", "True", "TRUE", "yes", "Yes", "on"} {
		t.Run(spelling, func(t *testing.T) {
			// Each spelling lands as the widening it is, from the same
			// no-terminal session: a widening asks nothing (D1552, D1555).
			fresh := settingsWriteCheckout(t, settingsRepoYAML(""))
			_, _, err := execute(t, "settings", "set", "followup.allow_public", spelling, "--layer", "repo")
			if err != nil {
				t.Fatalf("followup.allow_public %s was refused: %v", spelling, err)
			}
			if got := readFileString(t, fresh); !strings.Contains(got, "allow_public: "+spelling) {
				t.Errorf("fugaro.yaml does not carry the turned-on key:\n%s", got)
			}
		})
	}
	// The decoder's own answer, for the spellings above that are not the
	// literal `true`: the file a run reads turns the follow-up on.
	cfg, ps := config.Parse([]byte(settingsRepoYAML("followup:\n  allow_public: yes\n")))
	if len(ps) > 0 {
		t.Fatalf("the decoder refuses the spelling this command reads as true: %s", ps[0].String())
	}
	if !cfg.Followup.AllowPublic {
		t.Error("the config decoder reads followup.allow_public: yes as false")
	}
	// And the other direction: false is not a widening, so --yes writes it.
	if out, _, err := execute(t, "settings", "set", "followup.allow_public", "false", "--layer", "repo"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "allow_public: false") {
		t.Errorf("fugaro.yaml does not carry the tightened key:\n%s", got)
	}
}

// TestSettingsSetComparesACeilingAgainstTheValueARunGets: D846 guards what a
// run gets, not what one file says, so a write into a repository's file that
// raises a ceiling a layer below already set is a widening too — the file it
// edits is not the only place the value comes from. A run gets the tighter of
// the two, so a write that raises either one is the owner's own step.
func TestSettingsSetComparesACeilingAgainstTheValueARunGets(t *testing.T) {
	settingsWriteHomeWith(t, "budget:\n  per_run_usd: 10\n")
	path := settingsWriteCheckout(t, settingsRepoYAML(""))
	before := readFileString(t, path)

	// The repository's file writes no cap; the layer below holds 10, so 50
	// raises what a run gets: the raise AG3 keeps the owner's (D3425 as
	// amended) — the comparison is the reason, not the value on the command
	// line.
	agentSession(t)
	out, _, err := execute(t, "settings", "set", "budget.per_run_usd", "50", "--layer", "repo")
	settingsKeptWriteIsRefused(t, err, out, "budget.per_run_usd", "raises a budget")
	if readFileString(t, path) != before {
		t.Error("the refused write changed fugaro.yaml")
	}
	noAgentSession(t)

	// Tightening under the same layer is the ordinary write, which is what
	// makes the comparison a comparison and not "always a widening".
	if out, _, err := execute(t, "settings", "set", "budget.per_run_usd", "5", "--layer", "repo"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "per_run_usd: 5") {
		t.Errorf("fugaro.yaml does not carry the tightened cap:\n%s", got)
	}

	// The other side of the same rule: the file is looser than the layer
	// below, so a write between the two raises the file's own ceiling even
	// though a run still gets the layer's.
	loose := settingsWriteCheckout(t, settingsRepoYAML("budget:\n  per_run_usd: 50\n"))
	agentSession(t)
	out, _, err = execute(t, "settings", "set", "budget.per_run_usd", "20", "--layer", "repo")
	settingsKeptWriteIsRefused(t, err, out, "budget.per_run_usd", "raises a budget")
	if got := readFileString(t, loose); !strings.Contains(got, "per_run_usd: 50") {
		t.Errorf("the refused write changed fugaro.yaml:\n%s", got)
	}
}

// TestSettingsSetRefusesASymlinkedFugaroYAML: a checkout's file is read through
// config.ReadRegular, the one reader of them, so a symlink is refused rather
// than written through to whatever it names.
func TestSettingsSetRefusesASymlinkedFugaroYAML(t *testing.T) {
	settingsWriteHome(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q")
	target := filepath.Join(t.TempDir(), "elsewhere.yaml")
	if err := os.WriteFile(target, []byte(settingsRepoYAML("")), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "fugaro.yaml")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	before := readFileString(t, target)
	_, _, err := execute(t, "settings", "set", "git.base_branch", "develop", "--layer", "repo")
	if err == nil {
		t.Fatal("settings set wrote through a symlinked fugaro.yaml")
	}
	if !strings.Contains(err.Error(), "symbolic link") {
		t.Errorf("the refusal does not say the file is a symlink: %v", err)
	}
	// The read refuses it, and not only the compare-and-swap the write does
	// just before it: a command that had to read a symlink first would be
	// reading somebody else's file to build the diff it shows.
	if strings.Contains(err.Error(), "re-reading") {
		t.Errorf("the symlink was read and refused only at the write: %v", err)
	}
	if readFileString(t, target) != before {
		t.Error("the refused write reached through the symlink")
	}
}

// TestSettingsSetRepoLayerRefusesACheckoutOfAnotherProject: `--layer repo`
// writes the selected project's own repository, so a checkout whose file is
// anchored to another project is refused rather than edited — the file decides
// the ceiling of a run that belongs to somebody else.
func TestSettingsSetRepoLayerRefusesACheckoutOfAnotherProject(t *testing.T) {
	settingsWriteHome(t)
	other := strings.Replace(settingsRepoYAML(""), "project: aurora", "project: other", 1)
	path := settingsWriteCheckout(t, other)
	before := readFileString(t, path)
	_, _, err := execute(t, "settings", "set", "git.base_branch", "develop", "--layer", "repo")
	if err == nil {
		t.Fatal("settings set edited a checkout of another project")
	}
	for _, want := range []string{"other", "aurora"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if readFileString(t, path) != before {
		t.Error("the refused write changed the other project's fugaro.yaml")
	}
}

// TestSettingsSetRefusesAMapKey: a key with a varying segment is a map entry,
// and a map has no generic form (spec §4.2 step 1), so the `*` spelling is
// refused as a map entry rather than as a key nobody listed.
func TestSettingsSetRefusesAMapKey(t *testing.T) {
	_, localPath := settingsWriteHome(t)
	before := readFileString(t, localPath)
	out, _, err := execute(t, "settings", "set", "workflows.*.commands.test", "go test")
	if err == nil {
		t.Fatalf("settings set wrote a map entry:\n%s", out)
	}
	if !strings.Contains(err.Error(), "map") {
		t.Errorf("the refusal does not say it is a map entry: %v", err)
	}
	if readFileString(t, localPath) != before {
		t.Error("the refused write changed the local config")
	}
}

// TestSettingsSetConcreteWildcardKeyWrites: a concrete spelling of a wildcard
// registry row is a key a person writes, and the row it resolves to is the row
// the run reads — the key stays as written in the document and the diff, and
// the write lands in the layer the row's own Layers name (D1161). The dry run
// is asked first, because it prints the document the console draws its
// confirmation from and writes nothing, and the write then lands in the
// checkout's fugaro.yaml.
func TestSettingsSetConcreteWildcardKeyWrites(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML(""))
	before := readFileString(t, path)
	noTerminal(t)

	doc := settingsDryRunDoc(t, "settings", "set", "workflows.web.commands.test", "go test -race ./...", "--layer", "repo")
	if doc.Key != "workflows.web.commands.test" || doc.Layer != "repo" {
		t.Errorf("the document names %s at layer %s, and the edit was workflows.web.commands.test at layer repo", doc.Key, doc.Layer)
	}
	if !doc.Changed {
		t.Error("the document says the edit changes nothing, and the file holds a test command")
	}
	if doc.Old != "go test ./..." || doc.New != "go test -race ./..." {
		t.Errorf("the document says %q -> %q, and the file holds the workflow's own test command", doc.Old, doc.New)
	}
	if readFileString(t, path) != before {
		t.Error("the dry run changed fugaro.yaml")
	}
	settingsNoBackup(t, path)

	if _, _, err := execute(t, "settings", "set", "workflows.web.commands.test", "go test -race ./...", "--layer", "repo", "--executable-changes"); err != nil {
		t.Fatalf("writing a concrete spelling of a wildcard row was refused: %v", err)
	}
	cfg, ps := config.Parse([]byte(readFileString(t, path)))
	if len(ps) > 0 {
		t.Fatalf("the file the write produced does not read back: %s", ps[0].String())
	}
	if got := cfg.Workflows["web"].Commands.Test; got != "go test -race ./..." {
		t.Errorf("the workflow's test command is %q, want the value the write named", got)
	}
	if got := cfg.Workflows["web"].Commands.Build; got != "go build ./..." {
		t.Errorf("the write moved the key beside it: web's build command is %q", got)
	}
}

// TestSettingsSetConcreteWildcardKeyCreatesTheBlock: D1161's stated cost, and
// the property the plan decides here: nothing enumerates a wildcard block's
// concrete spellings, so writing one key of a block the document does not hold
// **creates the block** rather than refusing an unknown name. The layer file
// carries no template of its own, so the write to it is the case.
func TestSettingsSetConcreteWildcardKeyCreatesTheBlock(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteLayerFile(t, "")
	before := readFileString(t, path)
	noTerminal(t)

	out, _, err := execute(t, "settings", "set", "layer.templates.svc.description", "the service template", "--layer", "project")
	if err != nil {
		t.Fatalf("writing one key of a block the layer file does not hold was refused: %v\n%s", err, out)
	}
	// The block the write created is published by the write itself (composite
	// AP5): a project-layer key owes the layer stage, and the command runs it.
	if !strings.Contains(out, "applied "+initflow.Layer) {
		t.Errorf("a layer write does not close on the stage that publishes it:\n%s", out)
	}
	layer, ps := config.ParseProjectRepos([]byte(readFileString(t, path)), config.ReposAnchor{Project: "aurora", GCPProject: "aurora-gcp"})
	if len(ps) > 0 {
		t.Fatalf("the layer file the write produced does not read back: %s", ps[0].String())
	}
	if got := layer.Templates["svc"].Description; got != "the service template" {
		t.Errorf("the created block's description is %q, want the value the write named", got)
	}
	if !strings.Contains(readFileString(t, path), "version: 1") || !strings.Contains(readFileString(t, path), "project: aurora") {
		t.Errorf("creating the block rewrote the layer file's own anchors:\n%s", readFileString(t, path))
	}
	if before == readFileString(t, path) {
		t.Error("the write the command reported left the layer file as it was")
	}
}

// TestSettingsSetConcreteWildcardKeyRefusesALayerTheRowMayNotBeSetIn: the row a
// concrete spelling resolves to is the registry's own, so a block a write would
// create is still refused where the row's own Layers do not include the layer
// (D1161): nothing is written, and the refusal names the layer the key may be
// set in rather than the name of the block.
func TestSettingsSetConcreteWildcardKeyRefusesALayerTheRowMayNotBeSetIn(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML(""))
	before := readFileString(t, path)

	// workflows.*.dockerfile is a repository-only row (config.Scopes), so the
	// project layer is a layer it may not be set in.
	_, _, err := execute(t, "settings", "set", "workflows.api.dockerfile", "Dockerfile", "--layer", "project")
	if err == nil {
		t.Fatal("settings set wrote a repository-only row at --layer project")
	}
	if !strings.Contains(err.Error(), "repo") {
		t.Errorf("the refusal does not name the layers the key may be set in: %v", err)
	}
	if readFileString(t, path) != before {
		t.Error("the refused write changed fugaro.yaml")
	}
}

// TestSettingsSetWritesBudgetModeAndPerDayUsd: the four rows of a repository's
// own budget block are one answer (D1179), and these two were the ones the
// allowlist refused on purpose — a key `fugaro settings` prints, the local
// config and `fugaro setup` write, and no command owned (F13). Both are
// written here, in the layer their own rows name, and both are read back by the
// document's own loader.
func TestSettingsSetWritesBudgetModeAndPerDayUsd(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML(""))
	for _, c := range []struct{ key, value string }{
		{"budget.mode", "enforce"},
		{"budget.per_day_usd", "25"},
	} {
		t.Run(c.key, func(t *testing.T) {
			if _, _, err := execute(t, "settings", "set", c.key, c.value, "--layer", "repo"); err != nil {
				t.Fatalf("settings set refused %s, which D1179 gives the generic path: %v", c.key, err)
			}
			cfg, ps := config.Parse([]byte(readFileString(t, path)))
			if len(ps) > 0 {
				t.Fatalf("the file the write produced does not read back: %s", ps[0].String())
			}
			switch c.key {
			case "budget.mode":
				if cfg.Budget.Mode != "enforce" {
					t.Errorf("budget.mode is %q, want the value the write named", cfg.Budget.Mode)
				}
			case "budget.per_day_usd":
				if cfg.Budget.PerDayUSD != 25 {
					t.Errorf("budget.per_day_usd is %v, want the value the write named", cfg.Budget.PerDayUSD)
				}
			}
		})
	}
	// The two keys of the same block the allowlist already carried are still
	// written: the four rows of a repository's budget are one set.
	for _, key := range []string{"budget.per_run_usd", "budget.max_run_tokens"} {
		if !settingsGenericKey(key) {
			t.Errorf("settingsGenericKey(%q) = false, and it is a row of the same block", key)
		}
	}
}

// TestSettingsSetWritesTheBakeSwitch: the switch that tells a run's finalize
// step whether to bake the project's images (D1901) is a scalar of the project
// layer, so the generic path writes it, and what it writes is the project config
// the publisher reads the value out of. The map beside it is the opposite case:
// its entry is checked against the repository and the catalog, which needs the
// family's own command, so `settings set` refuses it and names that command
// (D1906).
func TestSettingsSetWritesTheBakeSwitch(t *testing.T) {
	_, path := settingsWriteHome(t)
	out, _, err := execute(t, "settings", "set", "bake_repos", "false", "--layer", "local")
	if err != nil {
		t.Fatalf("settings set refused the bake switch: %v\n%s", err, out)
	}
	lc, err := localcfg.Parse([]byte(readFileString(t, path)))
	if err != nil {
		t.Fatalf("the file the write produced does not read back: %v", err)
	}
	if lc.BakeRepos == nil || *lc.BakeRepos {
		t.Errorf("the written bake_repos is %v, want a written false (absent means true)", lc.BakeRepos)
	}

	// The map is not a generic scalar: the write is refused with the command
	// that does check its entry, and the file keeps the switch it just took.
	before := readFileString(t, path)
	_, _, err = execute(t, "settings", "set", "image_map", "x", "--layer", "local")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "fugaro image map") {
		t.Fatalf("settings set on the map: exit %d, err %v", ExitCode(err), err)
	}
	if readFileString(t, path) != before {
		t.Error("a refused map write still changed the config")
	}
}

// TestSettingsSetRefusesRepoImages: the repository-to-image map's row is the
// map's own (R15), so the generic path refuses it exactly as it refuses
// image_map — an entry is checked against the repository and the catalog, which
// needs the family's command, and the refusal names it (D1906, D3371).
func TestSettingsSetRefusesRepoImages(t *testing.T) {
	_, path := settingsWriteHome(t)
	out, _, err := execute(t, "settings", "set", "repo_images", "x", "--layer", "local")
	if err == nil {
		t.Fatalf("settings set wrote the repository-to-image map:\n%s", out)
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("exit %d, want %d (a user error: nothing was attempted)", ExitCode(err), ExitUserError)
	}
	if !strings.Contains(err.Error(), "fugaro image map") {
		t.Errorf("the refusal does not name the command that writes the map: %v", err)
	}
	if _, statErr := os.Stat(path); statErr == nil {
		if body := readFileString(t, path); strings.Contains(body, "repo_images") {
			t.Errorf("a refused map write still wrote the key:\n%s", body)
		}
	}
}

// TestSettingsSetLiteralStarIsStillRefused: the widening of the allowlist does
// not make the literal `*` a spelling a person writes. `workflows.*.commands.test`
// is the row the concrete key resolves through, and it is refused as the map
// entry it is: the write lands on a path, and a path with a `*` in it is a path
// no file holds (spec §4.2 step 1).
func TestSettingsSetLiteralStarIsStillRefused(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML(""))
	before := readFileString(t, path)

	out, _, err := execute(t, "settings", "set", "workflows.*.commands.test", "go test ./...", "--layer", "repo")
	if err == nil {
		t.Fatalf("settings set wrote the literal * spelling of a wildcard row:\n%s", out)
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("exit %d, want %d (a user error: nothing was attempted)", ExitCode(err), ExitUserError)
	}
	if !strings.Contains(err.Error(), "* is a map entry") && !strings.Contains(err.Error(), "a key with a *") {
		t.Errorf("the refusal does not say the key is a map entry: %v", err)
	}
	if readFileString(t, path) != before {
		t.Error("the refused write changed fugaro.yaml")
	}
}

// TestSettingsSetConcreteKeyOfAnUnlistedRowIsRefused: a concrete key addresses
// a wildcard row only where the allowlist carries that row, and the rest of the
// registry's wildcard rows are other paths' keys. Such a key keeps the refusal
// an unknown name gets — the nearest keys this command writes — rather than a
// row that was never its own, and nothing is written.
func TestSettingsSetConcreteKeyOfAnUnlistedRowIsRefused(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML(""))
	before := readFileString(t, path)

	for _, key := range []string{"repos.web.vertex", "providers.corp.base_url", "claude_accounts.corp.allow_data_to"} {
		t.Run(key, func(t *testing.T) {
			if _, _, ok := settingsWriteLookup(key); ok {
				t.Errorf("settingsWriteLookup(%q) resolved a wildcard row the allowlist does not carry", key)
			}
			out, _, err := execute(t, "settings", "set", key, "x", "--layer", "repo")
			if err == nil {
				t.Fatalf("settings set wrote %s:\n%s", key, out)
			}
			hint := settingsRefusalHint(t, err)
			if len(settingsHintNames(hint)) == 0 {
				t.Errorf("the refusal names no nearest key at all: %v", err)
			}
			if readFileString(t, path) != before {
				t.Error("the refused write changed fugaro.yaml")
			}
		})
	}
}

// TestSettingsSetRefusesAWildcardRowOutsideTheGenericKeys: the pattern lookup
// resolves a wildcard registry row only for a spelling settingsGenericKeys
// carries, so a concrete spelling of a row outside it — a repository's
// machine-written `repos.*.vertex`, whose four neighbours are the generic
// path's (D1173), or the models family's `providers.*.*` — is refused like any
// other key the generic path does not write, and nothing is written.
func TestSettingsSetRefusesAWildcardRowOutsideTheGenericKeys(t *testing.T) {
	_, localPath := settingsWriteHome(t)
	before := readFileString(t, localPath)
	for _, key := range []string{"repos.web.vertex", "providers.corp.base_url"} {
		t.Run(key, func(t *testing.T) {
			// The rule itself, so the test says which of the two reasons the
			// refusal has: this key resolves no row here at all.
			if _, _, ok := settingsWriteLookup(key); ok {
				t.Errorf("settingsWriteLookup(%q) resolved a wildcard row the generic allowlist does not carry", key)
			}
			out, _, err := execute(t, "settings", "set", key, "x")
			if err == nil {
				t.Fatalf("settings set wrote %s:\n%s", key, out)
			}
			if ExitCode(err) != ExitUserError {
				t.Errorf("exit %d, want %d (a user error: nothing was attempted)", ExitCode(err), ExitUserError)
			}
			if readFileString(t, localPath) != before {
				t.Errorf("the refused write changed the local config")
			}
		})
	}
}

// settingsRepoWithEntries is a repository whose one workflow carries the three
// blocks --add-entry and --remove-entry are about: a mapping no registry leaf
// names (commands.rerun_failed), an object list whose entries are addressed by
// name (secrets), and the cache list, whose entries carry no scalar key field
// and are therefore a block the pair refuses (D1163).
const settingsRepoWithEntries = `version: 1
project: aurora
git:
  provider: github
workflows:
  web:
    commands:
      test: go test ./...
      build: go build ./...
      rerun_failed:
        command: go test -run {id} ./...
        each: "{id}"
    cache:
      - key: [go.sum]
        paths: [.gocache]
    secrets:
      - name: app-token
        env: APP_TOKEN
`

// TestSettingsSetAddEntryMapMember: a block whose members no registry leaf
// names is written one member at a time (D1162). A repository's
// `commands.rerun_failed` is a mapping, so `--add-entry member=value` writes
// that one member through the same write path every other setting uses, and
// leaves the member beside it where it was. The dry run answers first, because
// it is the document the console draws its window from and it writes nothing.
func TestSettingsSetAddEntryMapMember(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoWithEntries)
	before := readFileString(t, path)
	noTerminal(t)

	doc := settingsDryRunDoc(t, "settings", "set", "workflows.web.commands.rerun_failed", "--add-entry", "command=go test -race -run {id} ./...", "--layer", "repo")
	if doc.Key != "workflows.web.commands.rerun_failed" || doc.Layer != "repo" {
		t.Errorf("the document names %s at layer %s, and the edit was the workflow's rerun_failed block at layer repo", doc.Key, doc.Layer)
	}
	if !doc.Changed {
		t.Error("the document says the edit changes nothing, and the file holds another command")
	}
	if readFileString(t, path) != before {
		t.Error("the dry run changed fugaro.yaml")
	}
	settingsNoBackup(t, path)

	out, _, err := execute(t, "settings", "set", "workflows.web.commands.rerun_failed", "--add-entry", "command=go test -race -run {id} ./...", "--layer", "repo", "--executable-changes")
	if err != nil {
		t.Fatalf("writing one member of a mapping was refused: %v\n%s", err, out)
	}
	cfg, ps := config.Parse([]byte(readFileString(t, path)))
	if len(ps) > 0 {
		t.Fatalf("the file the write produced does not read back: %s", ps[0].String())
	}
	rf := cfg.Workflows["web"].Commands.RerunFailed
	if rf == nil || rf.Command != "go test -race -run {id} ./..." {
		t.Errorf("commands.rerun_failed.command is %+v, want the value the write named", rf)
	}
	if rf.Each != "{id}" {
		t.Errorf("the write moved the member beside it: rerun_failed.each is %q", rf.Each)
	}
}

// TestSettingsSetAddEntryObjectListEntry: an object list's entry is a mapping
// addressed by its key field and never by position (D1163), so
// `--add-entry name=… env=…` writes the entry whose `name` is that value and
// creates it when the sequence does not hold it yet. One entry per invocation
// (D1167): the entry's members all travel in the one command.
func TestSettingsSetAddEntryObjectListEntry(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoWithEntries)
	before := readFileString(t, path)
	noTerminal(t)

	doc := settingsDryRunDoc(t, "settings", "set", "workflows.web.secrets", "--add-entry", "name=ci-token", "--add-entry", "env=CI_TOKEN", "--layer", "repo")
	if doc.Key != "workflows.web.secrets" || doc.Layer != "repo" {
		t.Errorf("the document names %s at layer %s, and the edit was the workflow's secrets block at layer repo", doc.Key, doc.Layer)
	}
	if !doc.Changed {
		t.Error("the document says the edit changes nothing, and the file holds no entry named ci-token")
	}
	if readFileString(t, path) != before {
		t.Error("the dry run changed fugaro.yaml")
	}
	settingsNoBackup(t, path)

	out, _, err := execute(t, "settings", "set", "workflows.web.secrets", "--add-entry", "name=ci-token", "--add-entry", "env=CI_TOKEN", "--layer", "repo")
	if err != nil {
		t.Fatalf("adding an object-list entry was refused: %v\n%s", err, out)
	}
	cfg, ps := config.Parse([]byte(readFileString(t, path)))
	if len(ps) > 0 {
		t.Fatalf("the file the write produced does not read back: %s", ps[0].String())
	}
	secrets := cfg.Workflows["web"].Secrets
	if len(secrets) != 2 {
		t.Fatalf("the write left %d secrets, want the entry it added beside the one already there: %+v", len(secrets), secrets)
	}
	if secrets[1].Name != "ci-token" || secrets[1].Env != "CI_TOKEN" {
		t.Errorf("the entry written is %+v, want ci-token exposed as CI_TOKEN", secrets[1])
	}
	if secrets[0].Name != "app-token" || secrets[0].Env != "APP_TOKEN" {
		t.Errorf("the write moved the entry beside it: %+v", secrets[0])
	}
}

// TestSettingsSetAddEntryCreatesTheBlock: an entry write reaches a block the
// document does not hold and makes it, which is D1161's stated cost for a
// concrete key and the same behaviour for the entries under it. The file reads
// back, which is the loader's own answer that the block it created is one a run
// can use.
func TestSettingsSetAddEntryCreatesTheBlock(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML(""))
	noTerminal(t)

	out, _, err := execute(t, "settings", "set", "workflows.web.secrets", "--add-entry", "name=ci-token", "--add-entry", "env=CI_TOKEN", "--layer", "repo")
	if err != nil {
		t.Fatalf("adding an entry to a block the file does not hold was refused: %v\n%s", err, out)
	}
	cfg, ps := config.Parse([]byte(readFileString(t, path)))
	if len(ps) > 0 {
		t.Fatalf("the file the write produced does not read back: %s", ps[0].String())
	}
	secrets := cfg.Workflows["web"].Secrets
	if len(secrets) != 1 || secrets[0].Name != "ci-token" || secrets[0].Env != "CI_TOKEN" {
		t.Errorf("the created block holds %+v, want the one entry the write named", secrets)
	}
}

// TestSettingsSetAddEntryRefusesTwoEntries: one entry per invocation (D1167),
// and an entry is the whole of what one command carries. Two members of a map
// are two entries, and two occurrences of an object list's key field are two
// entries: both are refused with nothing written, so a person repeats the
// command rather than getting whichever of them the flag parser kept.
func TestSettingsSetAddEntryRefusesTwoEntries(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoWithEntries)
	before := readFileString(t, path)
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"two map members", []string{"settings", "set", "workflows.web.commands.rerun_failed", "--add-entry", "command=go test ./...", "--add-entry", "each={id}", "--layer", "repo"}},
		{"two object-list entries", []string{"settings", "set", "workflows.web.secrets", "--add-entry", "name=ci-token", "--add-entry", "name=qa-token", "--layer", "repo"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, _, err := execute(t, tc.args...)
			if err == nil {
				t.Fatalf("settings set wrote two entries in one invocation:\n%s", out)
			}
			if !strings.Contains(err.Error(), "one entry") {
				t.Errorf("the refusal does not say one entry is what a command carries: %v", err)
			}
			if readFileString(t, path) != before {
				t.Error("the refused write changed fugaro.yaml")
			}
		})
	}
}

// TestSettingsSetRemoveEntryTakesOneOfADuplicateKey: a removal addresses its
// entry by the key field's value and takes one of them — a value written twice
// loses one entry, not both (D1163, and the editor's own rule) — so a file that
// holds the same name twice is repaired by one invocation rather than by a hand
// edit. The entry beside it is untouched.
func TestSettingsSetRemoveEntryTakesOneOfADuplicateKey(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoWithEntries+`      - name: app-token
        env: APP_TOKEN_LEGACY
`)
	noTerminal(t)

	before, ps := config.Parse([]byte(readFileString(t, path)))
	if len(ps) > 0 {
		t.Fatalf("the fixture does not read back: %s", ps[0].String())
	}
	if len(before.Workflows["web"].Secrets) != 2 {
		t.Fatalf("the fixture holds %d secrets, want the duplicate the removal is about", len(before.Workflows["web"].Secrets))
	}

	if _, _, err := execute(t, "settings", "set", "workflows.web.secrets", "--remove-entry", "app-token", "--layer", "repo"); err != nil {
		t.Fatalf("removing one entry of a duplicate key was refused: %v", err)
	}
	cfg, ps := config.Parse([]byte(readFileString(t, path)))
	if len(ps) > 0 {
		t.Fatalf("the file the removal produced does not read back: %s", ps[0].String())
	}
	secrets := cfg.Workflows["web"].Secrets
	if len(secrets) != 1 {
		t.Fatalf("the removal left %d secrets, want one of the two entries named app-token: %+v", len(secrets), secrets)
	}
	if secrets[0].Name != "app-token" || secrets[0].Env != "APP_TOKEN_LEGACY" {
		t.Errorf("the removal took %+v, and the editor's rule is that the first of the duplicates is the one taken", secrets[0])
	}
}

// TestSettingsSetAddEntryRefusesABlockWithNoKeyField: the pair writes a block
// whose entries it can address (D1163), and a cache entry's key field is `key`
// — a list of files and not a name — which is what the refusal says: D1163 and
// spec §2.2 name the block as one the pair reaches, and this is the recorded
// deviation, refused with a sentence rather than guessed at by position.
func TestSettingsSetAddEntryRefusesABlockWithNoKeyField(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoWithEntries)
	before := readFileString(t, path)
	for _, args := range [][]string{
		{"settings", "set", "workflows.web.cache", "--add-entry", "key=go.sum", "--layer", "repo"},
		{"settings", "set", "workflows.web.cache", "--remove-entry", "go.sum", "--layer", "repo"},
	} {
		out, _, err := execute(t, args...)
		if err == nil {
			t.Fatalf("%v wrote a cache entry:\n%s", args, out)
		}
		if !strings.Contains(err.Error(), "key field") || !strings.Contains(err.Error(), "D1163") {
			t.Errorf("the refusal does not say what the block's key field is and that D1163 decides it: %v", err)
		}
		if readFileString(t, path) != before {
			t.Error("the refused write changed fugaro.yaml")
		}
	}
}

// TestSettingsSetAddEntryRefusesAMapTheFileDoesNotHold: a map's entry is one
// member (D1162) and this block's members are required together, so a map the
// file does not hold cannot be built one member at a time: either order leaves
// the block the loader wants incomplete and is refused with the loader's own
// sentence, with the file unchanged. That is why the help text says the pair
// edits the members of a map the file already holds.
func TestSettingsSetAddEntryRefusesAMapTheFileDoesNotHold(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML(""))
	before := readFileString(t, path)
	for _, pair := range []string{"command=go test -run {id} ./...", "each={id}"} {
		out, _, err := execute(t, "settings", "set", "workflows.web.commands.rerun_failed", "--add-entry", pair, "--layer", "repo")
		if err == nil {
			t.Fatalf("--add-entry %s built half of a map the file did not hold:\n%s", pair, out)
		}
		if !strings.Contains(err.Error(), "workflows.web.commands.rerun_failed") {
			t.Errorf("the refusal does not name the block: %v", err)
		}
		if readFileString(t, path) != before {
			t.Errorf("the refused write left something behind in fugaro.yaml:\n%s", readFileString(t, path))
		}
	}
}

// TestSettingsSetRemoveEntryRefusesToEmptyTheList: the pair takes an object
// list's last entry away the same way --remove takes a string list's last item,
// and the loader tells an absent key from an empty list, so both the write and
// the dry run that describes it are refused with the sentence naming unset
// (spec §4.2). The dry run is refused too because what it would draw is a state
// the file may not hold, and a key that goes absent is what unset is for.
func TestSettingsSetRemoveEntryRefusesToEmptyTheList(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoWithEntries)
	before := readFileString(t, path)
	noTerminal(t)
	for _, args := range [][]string{
		{"settings", "set", "workflows.web.secrets", "--remove-entry", "app-token", "--layer", "repo"},
		{"settings", "set", "workflows.web.secrets", "--remove-entry", "app-token", "--layer", "repo", "--dry-run", "--json"},
	} {
		out, _, err := execute(t, args...)
		if err == nil {
			t.Fatalf("%v emptied workflows.web.secrets:\n%s", args, out)
		}
		if ExitCode(err) != ExitUserError {
			t.Errorf("%v exited %d, want %d (a user error: nothing was attempted)", args, ExitCode(err), ExitUserError)
		}
		if !strings.Contains(err.Error(), "empty list") || !strings.Contains(err.Error(), "unset") {
			t.Errorf("the refusal does not say the list would be left empty and name unset: %v", err)
		}
		if readFileString(t, path) != before {
			t.Error("the refused write changed fugaro.yaml")
		}
	}
}

// TestSettingsSetEntryFlagsRefuseAKeyThatIsNotAnEntryBlock: the pair writes the
// blocks an entry's own name addresses and nothing else, so a key whose entries
// it cannot address — a scalar, or a string list whose items are its own and
// which --add and --remove write — is refused with a sentence saying so rather
// than written as a map of one member.
func TestSettingsSetEntryFlagsRefuseAKeyThatIsNotAnEntryBlock(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoWithEntries)
	before := readFileString(t, path)
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"a scalar key", []string{"settings", "set", "budget.per_run_usd", "--add-entry", "foo=bar", "--layer", "repo"}},
		{"a string-list key", []string{"settings", "set", "workflows.web.commands.reports", "--add-entry", "foo=bar", "--layer", "repo"}},
		{"a scalar key on the removal side", []string{"settings", "set", "budget.per_run_usd", "--remove-entry", "foo", "--layer", "repo"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, _, err := execute(t, tc.args...)
			if err == nil {
				t.Fatalf("settings set wrote an entry for %v:\n%s", tc.args, out)
			}
			if !strings.Contains(err.Error(), "takes no entry") {
				t.Errorf("the refusal does not say the key takes no entry: %v", err)
			}
			if readFileString(t, path) != before {
				t.Error("the refused write changed fugaro.yaml")
			}
		})
	}
}

// TestSettingsSetRemoveEntryRefusesTwoEntries: one entry per invocation (D1167)
// holds for the removal half of the pair too. A second --remove-entry is a
// second entry, and a command that took away only the first would report a
// removal that did not happen, so it is refused with nothing written.
func TestSettingsSetRemoveEntryRefusesTwoEntries(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoWithEntries)
	before := readFileString(t, path)
	args := []string{"settings", "set", "workflows.web.secrets", "--remove-entry", "app-token", "--remove-entry", "ci-token", "--layer", "repo"}
	out, _, err := execute(t, args...)
	if err == nil {
		t.Fatalf("settings set took two entries away in one invocation:\n%s", out)
	}
	if !strings.Contains(err.Error(), "repeat the command") {
		t.Errorf("the refusal does not say one entry is what a command takes away: %v", err)
	}
	if readFileString(t, path) != before {
		t.Error("the refused write changed fugaro.yaml")
	}
}

// TestSettingsSetAddEntryRefusesOneFieldTwice: a member named twice in one
// command is two answers to one question, and the entry's own mapping keeps
// whichever came last — so the write is refused with nothing written rather
// than quietly dropping the first value. The field that names the entry keeps
// its own refusal, because two of those are two entries (D1167).
func TestSettingsSetAddEntryRefusesOneFieldTwice(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoWithEntries)
	before := readFileString(t, path)
	args := []string{"settings", "set", "workflows.web.secrets", "--add-entry", "name=ci-token", "--add-entry", "env=CI_TOKEN", "--add-entry", "env=CI_TOKEN_LEGACY", "--layer", "repo"}
	out, _, err := execute(t, args...)
	if err == nil {
		t.Fatalf("settings set named one member twice and wrote it:\n%s", out)
	}
	if !strings.Contains(err.Error(), "env") || !strings.Contains(err.Error(), "twice") {
		t.Errorf("the refusal does not name the member that was named twice: %v", err)
	}
	if readFileString(t, path) != before {
		t.Error("the refused write changed fugaro.yaml")
	}
}

// TestSettingsSetAddEntryRefusesAnEntryWithNothingBesideItsName: an object
// list's entry is the members it carries beside the field that names it, so a
// command that names one and nothing else has nothing to write — and it is
// refused rather than reported as a change already made, because the upsert
// writes the members it is handed and an empty set of them leaves the document
// as it was, whether or not the entry is in the file at all.
func TestSettingsSetAddEntryRefusesAnEntryWithNothingBesideItsName(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoWithEntries)
	before := readFileString(t, path)
	for _, name := range []string{"ci-token", "app-token"} {
		out, _, err := execute(t, "settings", "set", "workflows.web.secrets", "--add-entry", "name="+name, "--layer", "repo")
		if err == nil {
			t.Fatalf("--add-entry name=%s was accepted with no member beside it:\n%s", name, out)
		}
		if !strings.Contains(err.Error(), "beside") {
			t.Errorf("the refusal does not say the entry's members travel beside the field that names it: %v", err)
		}
		if readFileString(t, path) != before {
			t.Error("the refused write changed fugaro.yaml")
		}
	}
}

// TestSettingsSetAddEntrySecretsMemberIsATypedWidening: an entry write is
// classified exactly as a scalar write is (D1165), and growing a workflow's
// secrets hands a run a credential it did not have — so it is the widening D846
// reserves, askable with --yes and asked nothing where a terminal answers it
// (D1107). The dry run answers for it.
//
// AG3 does not keep it (D3425 as amended): a credential a workflow may reach is
// neither a budget nor allow_data_to, and the fence D846 put in front of a
// coding agent's session is gone, so the write lands there too — the class that
// stays the owner's is a name this command has to take from a person's own
// typed token, which is `credentials` beside it and not this block.
func TestSettingsSetAddEntrySecretsMemberIsATypedWidening(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoWithEntries)
	before := readFileString(t, path)
	noTerminal(t)

	doc := settingsDryRunDoc(t, "settings", "set", "workflows.web.secrets", "--add-entry", "name=ci-token", "--add-entry", "env=CI_TOKEN", "--layer", "repo")
	if !doc.Widening || doc.Why == "" {
		t.Errorf("the document classifies the entry write as widening=%v with why %q, and adding a secrets member widens what a run reaches", doc.Widening, doc.Why)
	}
	if readFileString(t, path) != before {
		t.Error("the dry run changed fugaro.yaml")
	}

	// A widening asks nothing at the owner's own terminal (D1552, D1555) and is
	// a coding agent's session's write as well.
	for _, marker := range agentMarkers {
		t.Run(marker, func(t *testing.T) {
			noTerminal(t) // every one of the six is an agent's session with no terminal
			t.Setenv(marker, "1")
			out, _, err := execute(t, "settings", "set", "workflows.web.secrets", "--add-entry", "name=ci-token", "--add-entry", "env=CI_TOKEN", "--layer", "repo")
			if err != nil {
				t.Fatalf("a coding agent's session was refused a secrets member, which is neither a budget nor allow_data_to: %v\n%s", err, out)
			}
			if got := readFileString(t, path); !strings.Contains(got, "ci-token") {
				t.Errorf("the write did not land:\n%s", got)
			}
			if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
				t.Fatal(err)
			}
		})
	}

	noAgentSession(t)
	if out, _, err := execute(t, "settings", "set", "workflows.web.secrets", "--add-entry", "name=ci-token", "--add-entry", "env=CI_TOKEN", "--layer", "repo"); err != nil {
		t.Fatalf("--yes did not answer the widening outside a coding agent's session: %v\n%s", err, out)
	}
	if !strings.Contains(readFileString(t, path), "ci-token") {
		t.Errorf("the confirmed write left the entry out of fugaro.yaml:\n%s", readFileString(t, path))
	}
}

// TestSettingsSetEntryFlagsNameOneEdit: the four flags are four different
// edits, and the entry pair takes a key and nothing else — a value beside it is
// a mistake, because the value is the entry's own. Each refusal leaves the file
// alone.
func TestSettingsSetEntryFlagsNameOneEdit(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoWithEntries)
	before := readFileString(t, path)
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"an add beside an add-entry", []string{"settings", "set", "workflows.web.secrets", "--add", "a", "--add-entry", "name=b", "--layer", "repo"}, "different edits"},
		{"an add-entry beside a remove-entry", []string{"settings", "set", "workflows.web.secrets", "--add-entry", "name=b", "--remove-entry", "b", "--layer", "repo"}, "different edits"},
		{"a value beside an add-entry", []string{"settings", "set", "workflows.web.secrets", "x", "--add-entry", "name=b", "--layer", "repo"}, "one key"},
		{"no entry at all", []string{"settings", "set", "workflows.web.secrets", "--add-entry", "nodots", "--layer", "repo"}, "field=value"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, _, err := execute(t, tc.args...)
			if err == nil {
				t.Fatalf("settings set accepted %v:\n%s", tc.args, out)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the refusal does not say %q: %v", tc.want, err)
			}
			if readFileString(t, path) != before {
				t.Error("the refused write changed fugaro.yaml")
			}
		})
	}
}

// TestSettingsSetRepoLayerChecksTheRepoFlag: --repo names a repository, so it
// goes with --layer repo and nowhere else, it has to be owner/name, and the
// checkout it names has to be one this machine remembers. Each is a refusal
// with nothing written.
func TestSettingsSetRepoLayerChecksTheRepoFlag(t *testing.T) {
	_, localPath := settingsWriteHome(t)
	before := readFileString(t, localPath)
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"a repo with a local write", []string{"settings", "set", "commit_name", "person-1", "--layer", "local", "--repo", "owner/repo-a"}, "--layer repo"},
		{"a repo with a layer write", []string{"settings", "set", "layer.default_template", "svc", "--layer", "project", "--repo", "owner/repo-a"}, "--layer repo"},
		{"a repo that is not owner/name", []string{"settings", "set", "git.base_branch", "develop", "--layer", "repo", "--repo", "notarepo"}, "owner/name"},
		{"a repo with no remembered checkout", []string{"settings", "set", "git.base_branch", "develop", "--layer", "repo", "--repo", "owner/repo-a"}, "remembered"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, _, err := execute(t, tc.args...)
			if err == nil {
				t.Fatalf("settings set accepted %v:\n%s", tc.args, out)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the refusal does not mention %q: %v", tc.want, err)
			}
			if readFileString(t, localPath) != before {
				t.Error("the refused write changed the local config")
			}
		})
	}
}

// TestSettingsSetRepoLayerPicksTheNamedCheckout: --repo names one repository,
// and the checkout the write lands in has to be that one. A machine that
// remembers several of the project's checkouts must refuse a --repo that is
// none of them rather than take whichever comes first, so this remembers two
// and names a third: the refusal names it and neither remembered file moves
// (M14). The named one is then written, so the refusal is a comparison and not
// "a remembered checkout is never used".
func TestSettingsSetRepoLayerPicksTheNamedCheckout(t *testing.T) {
	home, _ := settingsWriteHome(t)
	aPath := filepath.Join(settingsCheckout(t, home, "owner/repo-a", settingsRepoYAML("")), "fugaro.yaml")
	bPath := filepath.Join(settingsCheckout(t, home, "owner/repo-b", settingsRepoYAML("")), "fugaro.yaml")
	aBefore, bBefore := readFileString(t, aPath), readFileString(t, bPath)

	_, _, err := execute(t, "settings", "set", "git.base_branch", "develop", "--layer", "repo", "--repo", "owner/repo-c")
	if err == nil {
		t.Fatal("settings set wrote a repository this machine does not remember")
	}
	if !strings.Contains(err.Error(), "owner/repo-c") {
		t.Errorf("the refusal does not name the repository: %v", err)
	}
	if readFileString(t, aPath) != aBefore || readFileString(t, bPath) != bBefore {
		t.Error("the refused write changed a remembered checkout's fugaro.yaml")
	}

	if out, _, err := execute(t, "settings", "set", "git.base_branch", "develop", "--layer", "repo", "--repo", "owner/repo-b"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readFileString(t, bPath); !strings.Contains(got, "base_branch: develop") {
		t.Errorf("the named checkout's fugaro.yaml does not carry the write:\n%s", got)
	}
	if readFileString(t, aPath) != aBefore {
		t.Error("the write landed in the checkout that was not named")
	}
}

// TestSettingsSetReparsesTheRepoAndLayerDocuments: the edited bytes are held
// against the document's own strict loader, so a value that loader refuses
// never reaches a repository's fugaro.yaml or the local project layer file
// (spec §4.2 step 3).
func TestSettingsSetReparsesTheRepoAndLayerDocuments(t *testing.T) {
	settingsWriteHome(t)
	repoPath := settingsWriteCheckout(t, settingsRepoYAML(""))
	repoBefore := readFileString(t, repoPath)
	_, _, err := execute(t, "settings", "set", "git.provider", "nosuchforge", "--layer", "repo")
	if err == nil {
		t.Fatal("settings set wrote a provider the repository's loader refuses")
	}
	if !strings.Contains(err.Error(), "would not read back") {
		t.Errorf("the refusal is not the loader's: %v", err)
	}
	if readFileString(t, repoPath) != repoBefore {
		t.Error("the refused write changed fugaro.yaml")
	}

	layerPath := settingsWriteLayerFile(t, "templates:\n  svc:\n    cpu: \"1\"\n")
	layerBefore := readFileString(t, layerPath)
	_, _, err = execute(t, "settings", "set", "layer.default_template", "nosuchtemplate", "--layer", "project")
	if err == nil {
		t.Fatal("settings set wrote a default template the layer's loader refuses")
	}
	if !strings.Contains(err.Error(), "would not read back") {
		t.Errorf("the refusal is not the loader's: %v", err)
	}
	if readFileString(t, layerPath) != layerBefore {
		t.Error("the refused write changed the layer file")
	}
}

// TestSettingsSetAddOnACeilingAsksForTheTypedProjectName: a member added to a
// ceiling's list widens it — the list is what a run may use — so --add on a
// ceiling is the typed form (D846). --yes is the other answer to it outside a
// coding agent's session (D1107); this is the path with no terminal and none.
func TestSettingsSetAddOnACeilingAsksNothing(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML("budget:\n  allowed_models:\n    - claude-sonnet-5\n"))
	noTerminal(t)
	if out, _, err := execute(t, "settings", "set", "budget.allowed_models", "--add", "claude-opus-5-5", "--layer", "repo"); err != nil {
		t.Fatalf("a model added to a ceiling with no terminal asked for an answer: %v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "claude-opus-5-5") {
		t.Errorf("fugaro.yaml does not carry the added model:\n%s", got)
	}
}

// TestSettingsSetTurningAFollowupKeyOnAsksNothing: a follow-up key turned on
// widens who can steer a run, which makes it a widening — the owner's own step,
// with the agent's session as its fence rather than a prompt (D1552, D1555).
func TestSettingsSetTurningAFollowupKeyOnAsksNothing(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML(""))
	noTerminal(t)
	if out, _, err := execute(t, "settings", "set", "followup.allow_public", "true", "--layer", "repo"); err != nil {
		t.Fatalf("a followup key turned on with no terminal asked for an answer: %v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "allow_public: true") {
		t.Errorf("fugaro.yaml does not carry the key:\n%s", got)
	}
}

// TestSettingsSetTrustedAddIsAWideningThatAsksNothing: a name added to
// followup.trusted widens who can steer a run that holds the repository's
// credentials, so `--add` on this key is the widening D846 types — the owner's
// own step, which asks nothing at their terminal (D1552, D1555) — and not the
// harmless direction `--add` is on a list that narrows something. `--remove`
// takes someone off the list, which is the tightening half and the ordinary
// edit, and it asks nothing either (D1540).
func TestSettingsSetTrustedAddIsAWideningThatAsksNothing(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML("followup:\n  trusted:\n    - \"100000001\"\n"))
	noTerminal(t)
	out, _, err := execute(t, "settings", "set", "followup.trusted", "--add", "100000002", "--layer", "repo")
	if err != nil {
		t.Fatalf("an account added to followup.trusted with no terminal asked for an answer: %v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "100000002") {
		t.Errorf("fugaro.yaml does not carry the added account:\n%s", got)
	}
	// The sentence says what this edit does: it adds an account to a list, and a
	// sentence about turning a key on names neither. It is printed before the
	// write, so the person reads what widens whether the write lands or the
	// session is refused.
	if !strings.Contains(out, "this widens who is trusted") {
		t.Errorf("the confirmation does not say what adding a name widens:\n%s", out)
	}
	if strings.Contains(out, "this turns a followup key on") {
		t.Errorf("adding a name is confirmed with the sentence for turning a key on:\n%s", out)
	}

	// Taking a name off the list narrows who can steer the run, so it is the
	// ordinary write — and the ordinary write asks nothing, terminal or not.
	fakeTerminal(t)
	out, _, err = executeStdin(t, "", "settings", "set", "followup.trusted", "--remove", "100000001", "--layer", "repo")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	assertNoPrompt(t, out)
	if got := readFileString(t, path); strings.Contains(got, "100000001") {
		t.Errorf("fugaro.yaml still carries the removed account:\n%s", got)
	}
}

// TestSettingsSetAgentBudgetRaiseRefusesInAnAgentSession: agent.max_budget_usd
// is a stage's own spend cap, so raising it is a budget raise, one of the two
// classes AG3 keeps the owner's (D3425 as amended): the file it would edit
// decides what every run this branch starts may spend. The comparison is against
// what a run gets today rather than against the file's own text — the project
// layer's defaults and the layer file itself are ceilings of the same kind one
// door along.
func TestSettingsSetAgentBudgetRaiseRefusesInAnAgentSession(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML("agent:\n  max_budget_usd: 30\n"))
	before := readFileString(t, path)
	agentSession(t)
	out, _, err := execute(t, "settings", "set", "agent.max_budget_usd", "40", "--layer", "repo")
	settingsKeptWriteIsRefused(t, err, out, "agent.max_budget_usd", "raises a budget")
	if readFileString(t, path) != before {
		t.Error("the refused write changed fugaro.yaml")
	}

	// The owner's own terminal is asked nothing for the same write (D1552).
	noAgentSession(t)
	noTerminal(t)
	if out, _, err := execute(t, "settings", "set", "agent.max_budget_usd", "40", "--layer", "repo"); err != nil {
		t.Fatalf("a raised agent budget asked for an answer: %v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "max_budget_usd: 40") {
		t.Errorf("fugaro.yaml does not carry the raised budget:\n%s", got)
	}

	// The project layer's own defaults are the same cap for every repository
	// the layer templates, and the layer file holds one: raising it is the same
	// widening under the same fence.
	settingsWriteLayerFile(t, "defaults:\n  agent:\n    max_budget_usd: 30\n")
	agentSession(t)
	out, _, err = execute(t, "settings", "set", "layer.defaults.agent.max_budget_usd", "40", "--layer", "project")
	settingsKeptWriteIsRefused(t, err, out, "layer.defaults.agent.max_budget_usd", "raises a budget")

	// And what a run gets is the resolved value, not the file being edited: a
	// repository's file that writes no cap of its own is the same widening when
	// the layer below already holds one.
	settingsWriteCheckout(t, settingsRepoYAML(""))
	if err := localcfg.SaveReposCache(os.Getenv, "aurora", localcfg.SharedCacheEntry{
		GCPProject: "aurora-gcp",
		Bucket:     "fugaro-runs-aurora-gcp",
		CheckedAt:  time.Now(),
		YAML:       "version: 1\nproject: aurora\ngcp_project: aurora-gcp\ndefaults:\n  agent:\n    max_budget_usd: 30\n",
	}); err != nil {
		t.Fatal(err)
	}
	out, _, err = execute(t, "settings", "set", "agent.max_budget_usd", "40", "--layer", "repo")
	settingsKeptWriteIsRefused(t, err, out, "agent.max_budget_usd", "raises a budget")
}

// TestSettingsSetAgentTokensZeroRefusesInAnAgentSession: agent.max_run_tokens
// is a whole run's token ceiling, and 0 is not a small cap but no cap at all
// (`config.Agent`: "0 is none"), so writing it is the act `unset` is under
// another name — a raise whatever it replaces, a file that holds no cap yet
// included, and AG3 keeps a raise the owner's (D3425 as amended). The two
// spellings are one class apiece: the removal says what it takes away, the
// write of a zero says what it raises.
func TestSettingsSetAgentTokensZeroRefusesInAnAgentSession(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML("agent:\n  max_run_tokens: 300000\n"))
	before := readFileString(t, path)
	agentSession(t)
	out, _, err := execute(t, "settings", "set", "agent.max_run_tokens", "0", "--layer", "repo")
	settingsKeptWriteIsRefused(t, err, out, "agent.max_run_tokens", "raises a budget")
	out, _, err = execute(t, "settings", "unset", "agent.max_run_tokens", "--layer", "repo")
	settingsKeptWriteIsRefused(t, err, out, "agent.max_run_tokens", "hands the decision back to a looser layer")
	if readFileString(t, path) != before {
		t.Error("a refused write changed fugaro.yaml")
	}

	// The owner's own terminal asks nothing for either form.
	noAgentSession(t)
	noTerminal(t)
	if out, _, err := execute(t, "settings", "set", "agent.max_run_tokens", "0", "--layer", "repo"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "max_run_tokens: 0") {
		t.Errorf("fugaro.yaml does not carry the removed cap:\n%s", got)
	}

	// A file that holds no cap at all is the same act: no cap is the loosest a
	// ceiling can be written, so a first write of 0 is the same raise.
	fresh := settingsWriteCheckout(t, settingsRepoYAML(""))
	beforeFresh := readFileString(t, fresh)
	agentSession(t)
	out, _, err = execute(t, "settings", "set", "agent.max_run_tokens", "0", "--layer", "repo")
	settingsKeptWriteIsRefused(t, err, out, "agent.max_run_tokens", "raises a budget")
	if readFileString(t, fresh) != beforeFresh {
		t.Error("the refused write changed fugaro.yaml")
	}
}

// TestSettingsSetAgentBudgetLowerIsNotTyped: lowering an agent spend cap takes
// spend away, so it is the ordinary write — a terminal answering y is enough,
// and it is open to a coding agent's session as well. It is the other half of
// the ruling that makes a raise the owner's own step: the comparison is a
// comparison and not "always a widening".
func TestSettingsSetAgentBudgetLowerIsNotTyped(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML("agent:\n  max_budget_usd: 30\n"))
	fakeTerminal(t)
	if out, _, err := executeStdin(t, "y\n", "settings", "set", "agent.max_budget_usd", "20", "--layer", "repo"); err != nil {
		t.Fatalf("a lowered agent budget is the ordinary write: %v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "max_budget_usd: 20") {
		t.Errorf("fugaro.yaml does not carry the lowered budget:\n%s", got)
	}

	// The project layer's own defaults are the same cap, and lowering one is
	// the ordinary write there too.
	settingsWriteLayerFile(t, "defaults:\n  agent:\n    max_budget_usd: 30\n")
	noTerminal(t)
	if out, _, err := execute(t, "settings", "set", "layer.defaults.agent.max_budget_usd", "20", "--layer", "project"); err != nil {
		t.Fatalf("a lowered layer default is the ordinary write: %v\n%s", err, out)
	}
}

// TestSettingsSetAgentBudgetRaiseFromTheBuiltInDefaultRefusesInAnAgentSession:
// a repository that writes no budget of its own does not start without one —
// the agent block's built-in default is config.DefaultMaxBudgetUSD, and it is a
// ceiling of the same kind as a number written in a file. Raising what no layer
// has written yet is therefore the widening D846 types, and the read answering
// "" for a key whose winning layer is the default is what used to let it
// through as a first write: an agent could name its own spend cap 40 times the
// one it started under, from a file it may edit anyway. The layer's own
// spelling of the same cap is filed under the same default.
func TestSettingsSetAgentBudgetRaiseFromTheBuiltInDefaultRefusesInAnAgentSession(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML(""))
	before := readFileString(t, path)
	agentSession(t)
	out, _, err := execute(t, "settings", "set", "agent.max_budget_usd", "1000", "--layer", "repo")
	settingsKeptWriteIsRefused(t, err, out, "agent.max_budget_usd", "raises a budget")
	if readFileString(t, path) != before {
		t.Error("the refused write changed fugaro.yaml")
	}

	// The layer file's own defaults are the same cap, and a layer file that
	// carries none is under the same built-in one.
	settingsWriteLayerFile(t, "")
	out, _, err = execute(t, "settings", "set", "layer.defaults.agent.max_budget_usd", "1000", "--layer", "project")
	settingsKeptWriteIsRefused(t, err, out, "layer.defaults.agent.max_budget_usd", "raises a budget")

	// Lowering below the built-in default takes spend away, so it stays the
	// ordinary write: a terminal answering y is enough. The base is the default
	// and not "", or every first write would read as a widening.
	noAgentSession(t)
	fakeTerminal(t)
	fakeTerminal(t)
	if out, _, err := executeStdin(t, "y\n", "settings", "set", "agent.max_budget_usd", "10", "--layer", "repo"); err != nil {
		t.Fatalf("a budget lowered below the built-in default is the ordinary write: %v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "max_budget_usd: 10") {
		t.Errorf("fugaro.yaml does not carry the lowered budget:\n%s", got)
	}
}

// TestSettingsSetAgentBudgetRaiseFromTheDefaultRefusedInAnAgentSession: nothing
// a coding agent's session can pass lifts the keep rule. The flag that used to
// answer this command's confirmation is gone (D1540), and a raise was never a
// confirmation's to give in the first place — the class is what refuses it, and
// the class is the owner's (D3425 as amended).
func TestSettingsSetAgentBudgetRaiseFromTheDefaultRefusedInAnAgentSession(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML(""))
	before := readFileString(t, path)
	t.Setenv("CLAUDECODE", "1")

	out, _, err := execute(t, "settings", "set", "agent.max_budget_usd", "1000", "--layer", "repo")
	settingsKeptWriteIsRefused(t, err, out, "agent.max_budget_usd", "raises a budget")
	if !strings.Contains(out, path) {
		t.Errorf("the refusal does not name the file it refused to write:\n%s", out)
	}
	if readFileString(t, path) != before {
		t.Error("the file changed in a coding agent's session")
	}
}

// TestSettingsSetTheNewTypedRowsAreRefusedInAnAgentSession: the fence SD9 puts
// around a coding agent's session belongs to the class now and not to the file,
// not to the edit and not to --yes (D3425 as amended). Auxiliary: the rows D846
// typed are the rows AG3 measured, so each of them holds either the keep
// sentence or the write, and none of them holds a session's fence. The loop is
// over agentenv.Markers itself rather than a copy, so a marker the tree adds is
// one these rows are held to. Every case names a repository's own file.
func TestSettingsSetTheNewTypedRowsAreRefusedInAnAgentSession(t *testing.T) {
	settingsWriteHome(t)
	trusted := "followup:\n  trusted:\n    - \"100000001\"\n"
	tokens := "agent:\n  max_run_tokens: 300000\n"
	for _, marker := range agentenv.Markers {
		t.Run(marker, func(t *testing.T) {
			noTerminal(t) // every one of the six is an agent's session with no terminal
			for _, c := range []struct {
				name    string
				args    []string
				yaml    string
				want    string // the class's phrase, or "" for a write that lands
				touched string // a line the landed write leaves in the file
			}{
				{
					"a name added to followup.trusted",
					[]string{"settings", "set", "followup.trusted", "--add", "100000002", "--layer", "repo"},
					trusted, "widens whose comments steer a run", "",
				},
				{
					"an agent budget raised",
					[]string{"settings", "set", "agent.max_budget_usd", "1000", "--layer", "repo"},
					"", "raises a budget", "max_budget_usd: 1000",
				},
				{
					"an agent token cap taken to 0",
					[]string{"settings", "set", "agent.max_run_tokens", "0", "--layer", "repo"},
					tokens, "raises a budget", "max_run_tokens: 0",
				},
				{
					"an agent token cap unset",
					[]string{"settings", "unset", "agent.max_run_tokens", "--layer", "repo"},
					tokens, "hands the decision back to a looser layer", "",
				},
			} {
				t.Run(c.name, func(t *testing.T) {
					path := settingsWriteCheckout(t, settingsRepoYAML(c.yaml))
					before := readFileString(t, path)
					t.Setenv(marker, "1")

					out, _, err := execute(t, c.args...)
					key := c.args[2]
					if c.want == "" {
						if err != nil {
							t.Fatalf("the write was refused in a coding agent's session and it is not one of the two kept classes: %v\n%s", err, out)
						}
						if got := readFileString(t, path); !strings.Contains(got, c.touched) {
							t.Errorf("the write did not land:\n%s", got)
						}
						return
					}
					settingsKeptWriteIsRefused(t, err, out, key, c.want)
					if readFileString(t, path) != before {
						t.Error("the file changed in a coding agent's session")
					}
				})
			}
		})
	}
}

// TestSettingsSetWritesMode0600AndLeavesNoTemporaryBehind: the new file is the
// old file's permissions and the rename is atomic, so no half-written document
// and no temporary is ever visible beside it (spec §4.2 step 5).
func TestSettingsSetWritesMode0600AndLeavesNoTemporaryBehind(t *testing.T) {
	_, localPath := settingsWriteHome(t)
	// The file the person left at 0644 is the one to watch: the write is a new
	// file renamed over it, so the mode is the write path's 0600 whatever the
	// old one was and the inode is the new file's, not the old one's truncated
	// (M29: os.WriteFile in place keeps both).
	if err := os.Chmod(localPath, 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(localPath)
	if err != nil {
		t.Fatal(err)
	}
	if out, _, err := execute(t, "settings", "set", "commit_name", "person-1", "--layer", "local"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	fi, err := os.Stat(localPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("the written file's mode is %o, want 600", perm)
	}
	if os.SameFile(before, fi) {
		t.Error("the write truncated the file in place; the write path renames a new file over it")
	}
	left, err := filepath.Glob(filepath.Join(filepath.Dir(localPath), ".config-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Errorf("the write left temporaries beside the file: %v", left)
	}
}

// TestSettingsSetNoOpOnADocumentThatDoesNotReadBack: the reparse holds what a
// write would produce, so a command asked for no change at all is not run
// through it. The document below is one this Fugaro refuses to read back, and
// the test shows that first: the same document asked for a real change is
// refused by the reparse. The no-op then reports the no-op, and the file is
// left as it was — a write that reports a file's own state as the fault of an
// edit is worse than no answer, because the person is sent to fix a file
// nothing asked to write.
func TestSettingsSetNoOpOnADocumentThatDoesNotReadBack(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteLayerFile(t, "governance:\n  review_ratio: 1\nnonsense: 1\n")
	before := readFileString(t, path)

	_, _, err := execute(t, "settings", "set", "layer.governance.review_ratio", "2", "--layer", "project")
	if err == nil || !strings.Contains(err.Error(), "would not read back") {
		t.Fatalf("a change to a document that does not read back = %v, want the reparse refusal", err)
	}

	out, _, err := execute(t, "settings", "set", "layer.governance.review_ratio", "1", "--layer", "project")
	if err != nil {
		t.Fatalf("a no-op on a document that does not read back: %v\n%s", err, out)
	}
	if !strings.Contains(out, "already reads what was asked for") {
		t.Errorf("the no-op answers something else:\n%s", out)
	}
	if got := readFileString(t, path); got != before {
		t.Errorf("the no-op changed the layer file:\n%s", got)
	}

	// The unset path holds the same order: a key that is not in the document
	// is not a write, so the document's own state is not reported as this
	// command's failure.
	_, _, err = execute(t, "settings", "unset", "layer.governance.max_subagents", "--layer", "project")
	if err != nil {
		t.Fatalf("unsetting a key the document does not carry: %v", err)
	}
	if got := readFileString(t, path); got != before {
		t.Errorf("the no-op unset changed the layer file:\n%s", got)
	}
}

// TestSettingsValueInRendersASequenceTheWayTheListComparisonReadsOne: a
// sequence is the model list, and it is rendered as the members
// settingsListSubset splits on — not as fmt.Sprint's "[a b]", a form no parser
// here reads, which would make every member of a written list read as absent
// and so make every write a widening.
func TestSettingsValueInRendersASequenceTheWayTheListComparisonReadsOne(t *testing.T) {
	data := []byte("budget:\n  allowed_models:\n    - claude-opus-5-5\n    - claude-sonnet-5\n")
	got := settingsValueIn(data, []string{"budget", "allowed_models"})
	if got != "claude-opus-5-5,claude-sonnet-5" {
		t.Fatalf("settingsValueIn = %q, want the members comma-separated", got)
	}
	if settingsLoosens("budget.allowed_models", got, "claude-opus-5-5") {
		t.Error("a list narrower than the file's reads as a widening")
	}
	if !settingsLoosens("budget.allowed_models", got, "claude-opus-5-5,claude-haiku-4-5") {
		t.Error("a list wider than the file's does not read as a widening")
	}
}

// TestSettingsCeilingBaseIsNeverLooserThanTheFile: the base a ceiling write is
// measured against is the tighter of the file's own value and what a run gets
// today, and the file is always one of the two. Here no layer below resolves a
// cap at all — the state a read that could not see a layer leaves behind — so
// the file is the whole of the base: 60 raises it and is the widening, 40
// tightens it and is the ordinary write. A base that fell back to "no layer
// resolves one" would let the first write through as a tightening.
func TestSettingsCeilingBaseIsNeverLooserThanTheFile(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML("budget:\n  per_run_usd: 50\n"))

	agentSession(t)
	out, _, err := execute(t, "settings", "set", "budget.per_run_usd", "60", "--layer", "repo")
	settingsKeptWriteIsRefused(t, err, out, "budget.per_run_usd", "raises a budget")
	if got := readFileString(t, path); !strings.Contains(got, "per_run_usd: 50") {
		t.Errorf("the refused write changed fugaro.yaml:\n%s", got)
	}

	noAgentSession(t)
	if out, _, err := execute(t, "settings", "set", "budget.per_run_usd", "40", "--layer", "repo"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "per_run_usd: 40") {
		t.Errorf("fugaro.yaml does not carry the tightened cap:\n%s", got)
	}
}

// TestSettingsLoosensReadsZeroAsNoCap: 0 is not a small cap, it is no cap at
// all (`config.Budget`: "0 sets none"; the governance block's own rule is "0
// and null mean unset"), so writing it loosens whatever it replaces — and a
// write over a 0 is a tightening however the number rises, because any cap is
// tighter than none.
func TestSettingsLoosensReadsZeroAsNoCap(t *testing.T) {
	for _, c := range []struct {
		old, new string
		want     bool
	}{
		{"3", "0", true},
		{"", "0", true},
		{"0", "3", false},
		{"3", "5", true},
		{"5", "3", false},
		{"", "5", false},
	} {
		if got := settingsLoosens("budget.per_run_usd", c.old, c.new); got != c.want {
			t.Errorf("settingsLoosens(%q, %q) = %v, want %v", c.old, c.new, got, c.want)
		}
	}
}

// TestSettingsSetWritingZeroThatRemovesACapIsAWidening: the command-line half
// of the same rule, over every ceiling key at every layer it may be written at.
// Writing 0 has exactly the effect `unset` has, so it is the widening that
// takes the fence — in a coding agent's session the file is left as it was, and
// the owner's own terminal is asked nothing for it.
func TestSettingsSetWritingZeroThatRemovesACapIsAWidening(t *testing.T) {
	cases := []struct {
		key, layer, cap string
	}{
		// The repository's own block: what a repository's runs read.
		{"budget.per_run_usd", "repo", "3"},
		{"governance.review_ratio", "repo", "3"},
		{"governance.review_floor_calls", "repo", "3"},
		{"governance.max_subagents", "repo", "3"},
		// The local file: the ceiling the deployed job carries.
		{"budget.per_run_usd", "local", "3"},
		{"budget.max_run_tokens", "local", "300000"},
		// The project layer's own block (SD14), which is the same keys.
		{"layer.governance.review_ratio", "project", "3"},
		{"layer.governance.max_subagents", "project", "3"},
	}
	for _, c := range cases {
		t.Run(c.key+"/"+c.layer, func(t *testing.T) {
			_, localPath := settingsWriteHome(t)
			layerPath := settingsWriteLayerFile(t, "")
			repoPath := settingsWriteCheckout(t, settingsRepoYAML(""))
			path := localPath
			switch c.layer {
			case "project":
				path = layerPath
			case "repo":
				path = repoPath
			}

			// A cap where no layer held one is the ordinary write: it takes
			// nothing away, so it is not the widening.
			if out, _, err := execute(t, "settings", "set", c.key, c.cap, "--layer", c.layer); err != nil {
				t.Fatalf("the first write of a cap: %v\n%s", err, out)
			}
			before := readFileString(t, path)

			// Removing a cap is the raise AG3 keeps the owner's (D3425 as
			// amended), whichever spelling took the cap away (D1540).
			agentSession(t)
			out, _, err := execute(t, "settings", "set", c.key, "0", "--layer", c.layer)
			settingsKeptWriteIsRefused(t, err, out, c.key, "raises a budget")
			if got := readFileString(t, path); got != before {
				t.Errorf("the refused write changed the file:\n%s", got)
			}

			// And the owner's own hand still does it, asking nothing.
			noAgentSession(t)
			noTerminal(t)
			if out, _, err := execute(t, "settings", "set", c.key, "0", "--layer", c.layer); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if got := readFileString(t, path); !strings.Contains(got, "0") {
				t.Errorf("the confirmed write did not land:\n%s", got)
			}
		})
	}
}

// With several project configs on the machine, a command run inside a checkout
// is aimed at the project that checkout's fugaro.yaml names (localcfg.Select's
// step 3), for the write and the read alike: the refusal "several project
// configs and nothing selects one" tells a person to run from such a checkout,
// so these commands must read it.
func TestSettingsSelectionReadsTheCheckoutsProject(t *testing.T) {
	isolateProjects(t, t.TempDir())
	settingsBucketAt(t)
	writeProject(t, "aurora", "proj-1")
	writeProject(t, "borealis", "proj-2")
	t.Chdir(gitCheckout(t, filepath.Join(t.TempDir(), "app"), "version: 1\nproject: borealis\n"))

	sel, lc, err := settingsSelection()
	if err != nil || lc == nil || lc.Name != "borealis" || sel.From != "checkout" {
		t.Fatalf("settingsSelection in a checkout of borealis: %+v, %+v, %v", sel, lc, err)
	}
	r, err := readSettings(context.Background(), settingsOptions{}, time.Now())
	if err != nil || r.local == nil || r.local.Name != "borealis" {
		t.Fatalf("readSettings in a checkout of borealis: %+v, %v", r, err)
	}
	t.Chdir(t.TempDir())
	if _, _, err := settingsSelection(); err == nil || !strings.Contains(err.Error(), "several project configs") {
		t.Fatalf("outside a checkout nothing selects one of two project configs, got %v", err)
	}
}

// TestSettingsSetAddToAWideningListRowIsTyped: a row whose TypedWhy names the
// widening direction of a list (verifier_accounts) is marked by `--add` as well
// as by a truthy `set`, so the dry run says widening and the sentence it carries
// is the row's own. The real write carries the same pair: a person who does not
// run --dry-run first reads the sentence the row states, and nothing else about
// the edit is asked of them (D1540, D1552).
func TestSettingsSetAddToAWideningListRowIsTyped(t *testing.T) {
	_, localPath := settingsWriteHome(t)
	settingsWriteCheckout(t, settingsRepoYAML(""))
	noTerminal(t)
	row, ok := settings.Lookup("verifier_accounts")
	if !ok || row.TypedWhy == "" {
		t.Fatal("verifier_accounts carries no TypedWhy")
	}
	item := settingsProbeItems["verifier_accounts"]
	doc := settingsDryRunDoc(t, "settings", "set", "verifier_accounts", "--add", item)
	if !doc.Widening || doc.Why != row.TypedWhy {
		t.Errorf("--add on verifier_accounts says widening=%v why=%q, want true and the row's TypedWhy", doc.Widening, doc.Why)
	}

	out, _, err := execute(t, "settings", "set", "verifier_accounts", "--add", item, "--layer", "local")
	if err != nil {
		t.Fatalf("--add on a widening list row did not write: %v\n%s", err, out)
	}
	if !strings.Contains(out, row.TypedWhy) {
		t.Errorf("the write does not print the row's own sentence saying what it widens:\n%s", out)
	}
	if got := readFileString(t, localPath); !strings.Contains(got, item) {
		t.Errorf("the local config does not carry the account:\n%s", got)
	}
}

// TestSettingsTypedAddCoversTheMobileAllowRows: the three `mobile_allow.*` rows
// a person declares a phone with are marked TypedWhy exactly as
// verifier_accounts is (D231, D1165), so the widening classification is the
// same one — asked of settingsTypedWrite directly, because the rows' own
// spelling carries a `*` and no write lands on one: the literal `*` meets the
// map rule, and a concrete spelling is one no row answers for, so the write
// lands on the block's own name instead (W3 admits `mobile_allow`, and
// settingsEntryRow builds the row an entry write is about from these leaves).
// What the test pins is the half that is true today and the half that has to
// hold the day it is not: the row's TypedWhy is the sentence `--add` and a
// truthy `set` both carry.
func TestSettingsTypedAddCoversTheMobileAllowRows(t *testing.T) {
	for _, key := range []string{"mobile_allow.*.uid", "mobile_allow.*.address", "mobile_allow.*.role"} {
		row, ok := settings.Lookup(key)
		if !ok {
			t.Errorf("%s: no registry row (D231)", key)
			continue
		}
		if row.TypedWhy == "" {
			t.Errorf("%s: no TypedWhy, so growing the declared allowlist is written unasked", key)
			continue
		}
		if typed, why := settingsTypedWrite(row, "", "operator", "add"); !typed || why != row.TypedWhy {
			t.Errorf("settingsTypedWrite(%s, add) = %v %q, want true and the row's own sentence", key, typed, why)
		}
		if typed, why := settingsTypedWrite(row, "", "true", "set"); !typed || why != row.TypedWhy {
			t.Errorf("settingsTypedWrite(%s, set true) = %v %q, want true and the row's own sentence", key, typed, why)
		}
		// `--remove` and `--remove-entry` take an entry away, which narrows the
		// allowlist: neither is the typed form, the same way a ceiling's remove
		// is not.
		if typed, _ := settingsTypedWrite(row, "operator", "", "remove"); typed {
			t.Errorf("settingsTypedWrite(%s, remove) is the widening, and taking an entry away narrows the list", key)
		}
	}

	// Neither spelling is a write today, and each refusal is the one it should
	// be: the literal `*` meets the map rule, and the concrete name is one the
	// lookup does not resolve — the allowlist names the block `mobile_allow`,
	// not a `mobile_allow.` prefix and not a wildcard row of it (W3), so the
	// spelling a person declares a phone with is the block itself (D1162). It is
	// the writer table that would register a leaf's concrete form, which is why
	// all three are testdata/writer_gaps.golden's: a write of
	// `mobile_allow.operator.uid` would edit a mapping the file's own list
	// reader refuses.
	if _, err := settingsWriteRow("mobile_allow.*.uid"); err == nil {
		t.Error("the literal mobile_allow.*.uid is writable, and a key with a `*` is a map entry the generic path never writes")
	} else if !strings.Contains(err.Error(), "a key with a * is a map entry") {
		t.Errorf("the literal spelling is refused with %v, want the map rule's own words", err)
	}
	if _, err := settingsWriteRow("mobile_allow.operator.uid"); err == nil {
		t.Error("mobile_allow.operator.uid is writable, and the allowlist names the block the entries are declared in rather than a leaf of it (D1162)")
	} else if !strings.Contains(err.Error(), "no setting has that name") {
		t.Errorf("the concrete spelling is refused with %v, want the unknown-key answer the allowlist's silence gives", err)
	}
}

// TestSettingsOrchestratorGuardrailsAreMeasuredAgainstTheDaemonBlock: the
// orchestrator's counts are the daemon's project-wide guardrails (D1239, O4),
// and the write that raises them takes the typed name however the layers above
// the file are pinned — because the machine's own block REPLACES the published
// one when it states any key of it (localcfg.OrchestratorEffective), so a file
// that starts stating a figure is a raise whatever the node says. The figure a
// write is measured against is therefore the one a run gets today: the block's
// own value where the file states one, and the guardrails Fugaro ships — with
// this machine's own max_parallel filling the running cap — where it does not.
//
// Every direction that is not a raise is an ordinary write, which is the half
// the fence may not swallow: a person lowering a cap is doing what the block is
// for.
func TestSettingsOrchestratorGuardrailsAreMeasuredAgainstTheDaemonBlock(t *testing.T) {
	_, localPath := settingsWriteHome(t)
	settingsWriteCheckout(t, settingsRepoYAML(""))
	noTerminal(t)
	for _, tc := range []struct {
		widening bool
		args     []string
	}{
		{true, []string{"settings", "set", "orchestrator.spawn_per_day", "600", "--layer", "local"}},
		{false, []string{"settings", "set", "orchestrator.spawn_per_day", "30", "--layer", "local"}},
		{true, []string{"settings", "set", "orchestrator.max_running", "40", "--layer", "local"}},
		{false, []string{"settings", "set", "orchestrator.max_running", "5", "--layer", "local"}},
		{false, []string{"settings", "set", "orchestrator.spawn_per_minute", "1", "--layer", "local"}},
		{true, []string{"settings", "set", "orchestrator.decision_model_per_class", "--add-entry", "routine=haiku", "--layer", "local"}},
	} {
		doc := settingsDryRunDoc(t, tc.args...)
		if doc.Widening != tc.widening {
			t.Errorf("%v: widening = %v (why %q), want %v", tc.args, doc.Widening, doc.Why, tc.widening)
		}
	}

	// The same block once the file states it: the value a run gets is the file's
	// own, so a write raising that figure is the typed one and one lowering it is
	// not — the node is not consulted and no clamp stands under these keys.
	if out, _, err := execute(t, "settings", "set", "orchestrator.spawn_per_day", "30", "--layer", "local"); err != nil {
		t.Fatalf("lowering a guardrail did not write: %v\n%s", err, out)
	}
	if got := readFileString(t, localPath); !strings.Contains(got, "spawn_per_day: 30") {
		t.Fatalf("the local config does not carry the lowered cap:\n%s", got)
	}
	doc := settingsDryRunDoc(t, "settings", "set", "orchestrator.spawn_per_day", "600", "--layer", "local")
	if !doc.Widening {
		t.Errorf("raising the file's own 30 to 600 is not widening (why %q): the daemon gets the file's block", doc.Why)
	}
	// Removing it hands the daemon the guardrail Fugaro ships, which is a looser
	// figure than the 30 the file states.
	if doc := settingsDryRunDoc(t, "settings", "unset", "orchestrator.spawn_per_day", "--layer", "local"); !doc.Widening {
		t.Errorf("removing the file's own guardrail is not widening (why %q): the daemon then runs on the shipped one", doc.Why)
	}
}

// TestSettingsTypedWriteCoversTheEntryBlocksThatWiden: an entry write is
// classified by the block it lands in and not by a row (D1165), so the two
// blocks R1 hands the generic path — the orchestrator's decision-model map and
// the declared mobile allowlist — carry the sentence the fence prints for an
// entry added to them. The mobile block's writer is the allowlist's block name
// (W3), which is what makes the fence reachable at all: registering the widening
// before the writer is what makes the guard hold from the day the writer lands
// rather than a release later.
func TestSettingsTypedWriteCoversTheEntryBlocksThatWiden(t *testing.T) {
	for _, key := range []string{"orchestrator.decision_model_per_class", "mobile_allow"} {
		block, ok := settingsEntryBlocks[key]
		if !ok || !block.widens || block.widensWhy == "" {
			t.Errorf("%s: block = %+v, want a registered block whose entries widen with a sentence of its own", key, block)
			continue
		}
		if typed, why := settingsTypedWrite(settings.Row{Key: key}, "", "haiku", "add-entry"); !typed || why != block.widensWhy {
			t.Errorf("settingsTypedWrite(%s, add-entry) = %v %q, want true and the block's own sentence", key, typed, why)
		}
	}
	// Taking an entry away narrows a block and is no widening, the way a
	// ceiling's own remove is not. It is asked of the mobile list rather than of
	// the decision-model map because that map is a ceiling row as well, and a
	// ceiling's `remove-entry` is typed on its own rule (remove-entry hands the
	// member back to the layer below).
	if typed, _ := settingsTypedWrite(settings.Row{Key: "mobile_allow"}, "operator", "", "remove-entry"); typed {
		t.Error("removing a mobile_allow entry is the widening, and taking one away narrows the list")
	}
	// The workflow's secrets widen for their own reason, and the sentence they
	// carried before the table held it is the sentence they still carry.
	if typed, why := settingsTypedWrite(settings.Row{Key: "workflows.deploy.secrets"}, "", "TOKEN", "add-entry"); !typed || why != settingsEntryBlocks["workflows.*.secrets"].widensWhy {
		t.Errorf("settingsTypedWrite(workflows.deploy.secrets, add-entry) = %v %q, want the block's own sentence", typed, why)
	}
}

// TestSettingsSetWritesThePauseSteps is the owner's door to the pause block
// (R11 of docs/model-credentials-routing; T7 of docs/credsrv-on-exhausted/):
// `pause.on_exhausted` is the one setting of what a run does when a credential
// is exhausted, `settings set` is the command that writes it, so the write
// lands, the file carries the list the credentials service reads (localcfg's
// own load answers OnExhaustedSteps), and a step that is neither of the two the
// release serves is refused naming them both and leaves the file alone. The
// retired switch is not a setting any more, so its name is refused.
func TestSettingsSetWritesThePauseSteps(t *testing.T) {
	_, localPath := settingsWriteHome(t)

	out, errOut, err := execute(t, "settings", "set", "pause.on_exhausted", "--add", "halt", "--layer", "local", "--no-apply")
	if err != nil {
		t.Fatalf("settings set pause.on_exhausted --add halt: %v\n%s%s", err, out, errOut)
	}
	lc, err := localcfg.Load(localPath)
	if err != nil {
		t.Fatalf("the file the write left does not load: %v", err)
	}
	if lc.Pause == nil || len(lc.Pause.OnExhaustedSteps()) != 1 || lc.Pause.OnExhaustedSteps()[0] != "halt" {
		t.Fatalf("after `settings set pause.on_exhausted --add halt`, the file's pause block = %+v: want the list [halt]", lc.Pause)
	}

	before := readFileString(t, localPath)
	out, errOut, err = execute(t, "settings", "set", "pause.on_exhausted", "--add", "maybe", "--layer", "local", "--no-apply")
	if err == nil {
		t.Fatalf("a step that is neither halt nor pause was written:\n%s%s", out, errOut)
	}
	for _, want := range []string{"pause.on_exhausted", "halt", "pause"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if after := readFileString(t, localPath); after != before {
		t.Errorf("a refused write changed the file:\n%s", after)
	}

	if _, _, err := execute(t, "settings", "set", "pause.mode", "off", "--layer", "local", "--no-apply"); err == nil {
		t.Error("settings set pause.mode off landed, and pause.mode is no longer a setting: on_exhausted replaced it")
	}
}

// TestSettingsLayerTemplateSecretsRow: B5 of docs/project-wide-repo-keys. A
// template's workflow secrets are a settings row the owner writes exactly as a
// repository's own `workflows.*.secrets` is — an object list keyed by `name`,
// one word deeper (R10 of the reconciliation, F20) — and one that widens as
// that block does: an entry added here mounts a credential into every run that
// takes the template. The registry carries the block's leaves and no row of the
// block itself, so the row the write is about is the one settingsEntryRow
// builds from them, and the entry table is what says an entry of the block may
// be written at all (D1175).
func TestSettingsLayerTemplateSecretsRow(t *testing.T) {
	block, ok := settingsEntryBlocks["layer.templates.*.secrets"]
	if !ok {
		t.Fatal("the entry table names no layer.templates.*.secrets, so an entry write of the block is refused as one no row names")
	}
	if block.kind != settingsEntryList || block.keyField != "name" {
		t.Errorf("the block is %+v, and a template's secrets are an object list addressed by `name`, the shape B0 gives it", block)
	}
	if !block.widens || block.widensWhy == "" {
		t.Errorf("the block is widening=%v with why %q, and mounting a credential into every run that takes the template widens what those runs reach", block.widens, block.widensWhy)
	}
	if !slices.Contains(settingsEntryBlockOrder, "layer.templates.*.secrets") {
		t.Error("the block is not in the lookup's own order, so the walk never reaches it")
	}

	// A template secret is published only once the installation config has its
	// workflow_secrets entry (the config publish refuses one without), so the
	// write's own publish step needs it to be live.
	settingsWriteHomeWith(t, "workflow_secrets:\n  ci-token: { allow_data_to: [acme/app] }\n")
	path := settingsWriteLayerFile(t, settingsLayerTemplates)
	before := readFileString(t, path)
	noTerminal(t)

	doc := settingsDryRunDoc(t, "settings", "set", "layer.templates.web.secrets", "--add-entry", "name=ci-token", "--add-entry", "env=CI_TOKEN", "--layer", "project")
	if doc.Key != "layer.templates.web.secrets" || doc.Layer != "project" {
		t.Errorf("the document names %s at layer %s, and the edit was the template's secrets block at layer project", doc.Key, doc.Layer)
	}
	if !doc.Widening || doc.Why != block.widensWhy {
		t.Errorf("the document classifies the entry as widening=%v with why %q, want the block's own %q", doc.Widening, doc.Why, block.widensWhy)
	}
	if readFileString(t, path) != before {
		t.Error("the dry run changed the layer file")
	}
	settingsNoBackup(t, path)

	out, _, err := execute(t, "settings", "set", "layer.templates.web.secrets", "--add-entry", "name=ci-token", "--add-entry", "env=CI_TOKEN", "--layer", "project")
	if err != nil {
		t.Fatalf("adding a template's secrets entry was refused: %v\n%s", err, out)
	}
	l := parseLayerOrFatal(t, readFileString(t, path))
	secrets := l.Templates["web"].Secrets
	if len(secrets) != 1 || secrets[0].Name != "ci-token" || secrets[0].Env != "CI_TOKEN" {
		t.Errorf("the template holds %+v, want the one entry the write named", secrets)
	}
}

// TestAgentSessionRefusedLayerTemplateSecrets: R10 of docs/project-wide-repo-keys
// — the one fence this row needs is the one the project layer's templates
// already carry. A coding agent's session is refused every `layer.templates.*`
// write by settingsTemplatesRefusal (spec §4.2's executable-key guard), and a
// template's secrets are a member of that block like any other. The entry
// mechanism opens no door of its own (D1180): the write reaches the managed
// gate, the templates rule stops it there, and the refusal is recorded like every
// other (D1025), with the file untouched.
func TestAgentSessionRefusedLayerTemplateSecrets(t *testing.T) {
	r := newSettingsManagedRig(t, settingsMarksManaged)
	r.managedRunsBucket(t)
	path := settingsManagedLayerFile(t, minimalAnchored+settingsLayerTemplates)
	before := readFileString(t, path)
	agentSession(t)

	out, _, err := execute(t, "settings", "set", "layer.templates.web.secrets", "--add-entry", "name=ci-token", "--add-entry", "env=CI_TOKEN", "--layer", "project")
	if err == nil {
		t.Fatalf("a session wrote a template's secrets:\n%s", out)
	}
	if !errors.Is(err, managedmode.ErrNotConverged) {
		t.Fatalf("the entry write was not refused by the gate: %v", err)
	}
	if readFileString(t, path) != before {
		t.Error("the layer file changed under a refused template-secrets entry")
	}
	recs := r.audits(t)
	if len(recs) != 1 || recs[0].Verdict != managedmode.AuditRefused {
		t.Fatalf("the refusal left %+v, want exactly one refused record", recs)
	}
	if !slices.ContainsFunc(recs[0].Rules, func(s string) bool { return strings.Contains(s, settingsTemplatesRule) }) {
		t.Errorf("the record names %v, and the rule that refused is the project layer's templates one (%q)", recs[0].Rules, settingsTemplatesRule)
	}
}

// On a list the values are the whole new list, and a dry run writes nothing.
func TestSettingsSetReplacesAList(t *testing.T) {
	settingsWriteFixtures(t)
	if _, _, err := execute(t, "settings", "set", "git.pr.labels", "old", "kept"); err != nil {
		t.Fatal(err)
	}
	before := readFileString(t, "fugaro.yaml")
	if _, _, err := execute(t, "settings", "set", "git.pr.labels", "kept", "new", "--dry-run"); err != nil {
		t.Fatal(err)
	}
	if got := readFileString(t, "fugaro.yaml"); got != before {
		t.Fatalf("the dry run wrote:\n%s", got)
	}
	if _, _, err := execute(t, "settings", "set", "git.pr.labels", "kept", "new"); err != nil {
		t.Fatal(err)
	}
	if got := settingsListIn([]byte(readFileString(t, "fugaro.yaml")), []string{"git", "pr", "labels"}); !slices.Equal(got, []string{"kept", "new"}) {
		t.Errorf("labels = %v", got)
	}
	if _, _, err := execute(t, "settings", "set", "base_branch", "a", "b"); err == nil {
		t.Error("two values landed on a key that takes one")
	}
}

func TestSettingsSetWhatNamesTheNewValue(t *testing.T) {
	settingsWriteHome(t)
	out, _, err := execute(t, "settings", "set", "base_branch", "main")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !screenHasLine(out, "base_branch → main") {
		t.Errorf("the screen has no line naming the key and its new value:\n%s", out)
	}
	if strings.Contains(out, "backup at") {
		t.Errorf("the backup line is on the screen:\n%s", out)
	}
}

func TestSettingsSetNoApplyPrintsTheDetailsOnce(t *testing.T) {
	settingsWriteHome(t)
	out, _, err := execute(t, "settings", "set", "orchestrator.max_running", "3", "--no-apply")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"backup at", "+   max_running: 3"} {
		if n := strings.Count(out, want); n != 1 {
			t.Errorf("%q prints %d times without the hook:\n%s", want, n, out)
		}
	}
}

func TestSettingsSetAfterWriteIsTwoLines(t *testing.T) {
	afterWriteFixture(t)
	settingsWriteHome(t)
	out, _, err := execute(t, "settings", "set", "orchestrator.max_running", "3")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !screenHasLine(out, "orchestrator.max_running → 3") {
		t.Errorf("the screen has no line naming the key and its new value:\n%s", out)
	}
	for _, bare := range []string{"backup at", "\n  + "} {
		if strings.Contains(out, bare) {
			t.Errorf("the screen carries %q:\n%s", bare, out)
		}
	}
}

func TestSettingsSetFailureDoesNotPrintTheDetailsTwice(t *testing.T) {
	_, path := settingsWriteHome(t)
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	dir := filepath.Dir(path)
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute(t, "settings", "set", "base_branch", "main")
	if err == nil {
		t.Skipf("the write was not refused here:\n%s", out)
	}
	if n := strings.Count(out, "+ base_branch: main"); n != 1 {
		t.Errorf("the diff prints %d times after a failed write:\n%s", n, out)
	}
}

// TestSettingsContinueAddedJudgesEveryWriteSpelling: a continue step spends the
// account's extra usage outside the budget, so the keep rule refuses a write
// that leaves one the list did not hold — a new token or a later expiry, by
// --add, an entry or a whole-list set — and lets a removal or an unchanged step
// through. It is the unit because the loader refuses a list ending in a
// continue step before the fence is asked, so --add alone cannot reach it yet.
func TestSettingsContinueAddedJudgesEveryWriteSpelling(t *testing.T) {
	const had = "continue:tok@2099-01-01T00:00:00Z,halt"
	for _, c := range []struct {
		name, key, old, next, mode string
		want                       bool
	}{
		{"add a token", "pause.on_exhausted", had, "continue:tok@2099-01-01T00:00:00Z,continue:b@2099-01-01T00:00:00Z,halt", "set", true},
		{"renew an expiry", "pause.on_exhausted", had, "continue:tok@2099-02-01T00:00:00Z,halt", "set", true},
		{"whole list from nothing", "pause.on_exhausted", "", "continue:tok@2099-01-01T00:00:00Z,halt", "set", true},
		{"entry", "pause.on_exhausted", "pause", "continue:x@2099-01-01T00:00:00Z,pause", "add-entry", true},
		{"a dead step added behind a halt", "pause.on_exhausted", "halt", "halt,continue:x@2099-01-01T00:00:00Z,pause", "add", false},
		{"removing the halt wakes a dead step", "pause.on_exhausted", "halt,continue:x@2099-01-01T00:00:00Z,pause", "continue:x@2099-01-01T00:00:00Z,pause", "remove", true},
		{"removing a pause wakes a dead step", "pause.on_exhausted", "pause,continue:x@2099-01-01T00:00:00Z,halt", "continue:x@2099-01-01T00:00:00Z,halt", "remove", true},
		{"a step moved behind a halt", "pause.on_exhausted", had, "halt,continue:tok@2099-01-01T00:00:00Z", "set", false},
		{"a leading step ends sooner", "pause.on_exhausted", had, "continue:tok@2098-01-01T00:00:00Z,halt", "set", false},
		{"a dead step renewed", "pause.on_exhausted", "halt,continue:x@2099-01-01T00:00:00Z,pause", "halt,continue:x@2099-02-01T00:00:00Z,pause", "set", false},
		{"adding pause elsewhere", "pause.on_exhausted", had, had + ",pause", "add", false},
		{"unchanged step", "pause.on_exhausted", had, had + ",halt", "add", false},
		{"remove", "pause.on_exhausted", had, "halt", "remove", false},
		{"unset", "pause.on_exhausted", had, "", "unset", false},
		{"another key", "agent.model", "", "continue:x@2099-01-01T00:00:00Z", "set", false},
	} {
		if got := settingsContinueAdded(c.key, c.old, c.next, c.mode); got != c.want {
			t.Errorf("%s: settingsContinueAdded = %v, want %v", c.name, got, c.want)
		}
	}
	if keep := settingsAgentKeepRefusal("pause.on_exhausted", "pause", "continue:x@2099-01-01T00:00:00Z,pause", "add-entry"); !strings.Contains(keep, "continue step") || len(keep) > 140 {
		t.Errorf("the keep sentence = %q: want one naming a continue step, within 140 characters", keep)
	}
}

func TestSettingsSetLevelEffortNamesTheCraftKey(t *testing.T) {
	settingsWriteHome(t)
	for key, craft := range map[string]string{"agent.levels.l1.effort": "review", "layer.defaults.agent.levels.l3.effort": "security-review"} {
		_, _, err := execute(t, "settings", "set", key, "high", "--layer", "repo")
		if err == nil || !strings.Contains(err.Error(), "fugaro models use crafts."+craft+".effort high") {
			t.Errorf("%s: %v", key, err)
		}
	}
}

// A write never lands in another project than the checkout's because the
// environment or the saved default said so; a read, a flag and a directory
// outside a checkout are as before.
func TestAWriteRefusesAnotherProjectThanTheCheckouts(t *testing.T) {
	isolateProjects(t, t.TempDir())
	writeProject(t, "aurora", "proj-1")
	borealis := writeProject(t, "borealis", "proj-2")
	for _, k := range agentMarkers {
		t.Setenv(k, "")
	}
	checkout := gitCheckout(t, filepath.Join(t.TempDir(), "app"), "version: 1\nproject: aurora\n")

	for _, c := range []struct{ name, envProject, envConfig, def, says string }{
		{name: "FUGARO_PROJECT", envProject: "borealis", says: "FUGARO_PROJECT says borealis"},
		{name: "FUGARO_CONFIG", envConfig: borealis, says: "FUGARO_CONFIG says borealis"},
		{name: "saved default", def: "borealis", says: "the saved default says borealis"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", os.Getenv("XDG_CONFIG_HOME"))
			t.Setenv("FUGARO_PROJECT", c.envProject)
			t.Setenv("FUGARO_CONFIG", c.envConfig)
			if c.def != "" {
				if err := localcfg.WriteDefaultProject(os.Getenv, c.def); err != nil {
					t.Fatal(err)
				}
			}
			t.Chdir(checkout)
			_, _, err := settingsSelection()
			want := "this checkout belongs to project aurora; " + c.says
			if err == nil || !strings.Contains(err.Error(), want) || len(err.Error()) > 140 {
				t.Fatalf("write: want %q within 140 characters, got %v", want, err)
			}
			if _, _, err := settingsReadSelection(settingsWriteOptions{}); err != nil {
				t.Errorf("read: %v", err)
			}
			if c.envProject == "" { // FUGARO_PROJECT refuses every selection given the checkout
				if _, lc, err := settingsAimedSelection(settingsWriteOptions{project: "borealis"}); err != nil || lc.Name != "borealis" {
					t.Errorf("--project: %v", err)
				}
			}
			if _, lc, err := settingsAimedSelection(settingsWriteOptions{config: borealis}); err != nil || lc.Name != "borealis" {
				t.Errorf("--config: %v", err)
			}
			t.Chdir(t.TempDir())
			if _, lc, err := settingsSelection(); err != nil || lc.Name != "borealis" {
				t.Errorf("outside a checkout: %v", err)
			}
		})
	}
}

// The machine's only project config is not another checkout's project, and the
// checkout's own name is never printed into a command unchecked.
func TestAWriteRefusesTheOnlyConfigInAnotherProjectsCheckout(t *testing.T) {
	isolateProjects(t, t.TempDir())
	writeProject(t, "borealis", "proj-2")
	for _, k := range agentMarkers {
		t.Setenv(k, "")
	}
	for _, c := range []struct{ project, want string }{
		{"aurora", "this checkout belongs to project aurora; the only project config is borealis: leave the checkout"},
		{`"x; touch /tmp/PWNED #"`, "which is not a project name"},
	} {
		t.Chdir(gitCheckout(t, filepath.Join(t.TempDir(), "app"), "version: 1\nproject: "+c.project+"\n"))
		_, _, err := settingsSelection()
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "export") || len(err.Error()) > 140 {
			t.Fatalf("write: want %q, got %v", c.want, err)
		}
		if _, _, err := settingsReadSelection(settingsWriteOptions{}); err != nil {
			t.Errorf("read: %v", err)
		}
		if _, _, err := execute(t, "workspace", "project", "save"); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("workspace project save: want %q, got %v", c.want, err)
		}
	}
}
