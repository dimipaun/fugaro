package cli

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// release_b_refusal_test.go is XB2's half of lift L8 at the launcher: the two
// things release B refuses a launch for — a default branch whose file writes a
// lifted key or is left with an empty rigor: block, and a default branch that
// still holds .fugaro/recipes/ — refused before the task, the token, the claim
// and the execution, with the fix. The folder's refusal carries PR5's lines: the
// removal only where the project store holds every file in it, and the publish
// of the file that has no copy first.
//
// Every case here is judged on an image both of the launch's L8 gates admit
// (liftRefusalSince), so what refuses the launch is release B's own refusal and
// never an image gate: those are XB4's, one release below (TestReleaseBGate).

// l8bLaunch launches a repository whose default branch holds files on an image
// release B admits, with recipes published to the project store, and answers
// with the fixture, the stderr the launch printed and what it said.
func l8bLaunch(t *testing.T, files, recipes map[string]string) (*cloudFixture, string, error) {
	t.Helper()
	f := newCloudFixture(t)
	l8Checkout(t, f, files)
	projectRecipesFixture(t, f, recipes)
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", l8Base(liftRefusalSince))
	_, errOut, err := execute(t, "run", "--run-id", "20261124-100000-abcd", "A task")
	return f, errOut, err
}

// l8bCleanFile is the file a repository release B has nothing to say about: no
// lifted key, no rigor: block, so only the folder can be what a launch of it is
// refused for.
const l8bCleanFile = l8Head + "agent: { auth: api-key }\n" + l8Workflow

// l8bFolderFiles is the folder trigger's repository: its default branch holds
// .fugaro/recipes/team.yaml and its file writes nothing release B refuses. The
// recipe is named team and not default, so nothing in this launcher resolves it
// and the folder alone is what the refusal is about (l8RecipesFolderLaunch).
func l8bFolderFiles() map[string]string {
	return map[string]string{
		"fugaro.yaml":               l8bCleanFile,
		".fugaro/recipes/team.yaml": cleanupTeam,
	}
}

// l8bFolderCopy is the name the project store holds the folder's file under,
// which is the copy a launch of this repository resolves (recipe.LookupOrder).
func l8bFolderCopy(t *testing.T) string {
	t.Helper()
	name := recipe.CopyName("team", "github", "acme/other")
	if name == "" {
		t.Fatal("no copy name for github acme/other: this test is about the store's own name for the file")
	}
	return name
}

// TestReleaseBRefusesAtLaunch is release B's refusal at the launcher (XB2, XB1,
// XB3, B16): a default-branch launch whose file writes a lifted key or an empty
// rigor: block, or whose default branch still holds .fugaro/recipes/, is refused
// with the fix, and the folder's refusal prints PR5's lines first — the removal
// only where the store holds every file, the publish of the file that has no
// copy otherwise. A repository that writes neither and holds no folder is the
// control: it is launched, so what refuses the rows above is release B's own
// read and not a gate that refuses every launch.
func TestReleaseBRefusesAtLaunch(t *testing.T) {
	for _, c := range []struct {
		name   string
		launch func(t *testing.T) (*cloudFixture, string, error)
		// want is what the refusal has to name — in the error for the file and
		// the folder's sentence, on stderr for the lines printed before it — and
		// nil for the control, which is launched.
		want []string
	}{
		{
			name: "lifted-key",
			launch: func(t *testing.T) (*cloudFixture, string, error) {
				return l8bLaunch(t, map[string]string{
					"fugaro.yaml": l8Head + "agent: { auth: api-key, models: { background: claude-haiku-4-5 } }\n" + l8Workflow,
				}, nil)
			},
			want: []string{
				"agent.models.background is the project's choice (D3237): remove it from fugaro.yaml; the project sets it with `fugaro models use --layer project`",
				"(the default branch of acme/other)",
			},
		},
		{
			name: "empty-rigor-block",
			launch: func(t *testing.T) (*cloudFixture, string, error) {
				return l8bLaunch(t, map[string]string{"fugaro.yaml": l8Head + "agent: { auth: api-key }\n" + l8bRigorBlock + l8Workflow}, nil)
			},
			want: []string{
				"rigor.default is the project's (D3237): this repository's level is `rigor.repos.<owner/name>` in the project layer; set it with `fugaro rigor set <mode> --repo <owner/name>`.",
				"(the default branch of acme/other)",
			},
		},
		{
			name: "recipes-folder",
			launch: func(t *testing.T) (*cloudFixture, string, error) {
				return l8bLaunch(t, l8bFolderFiles(), map[string]string{l8bFolderCopy(t): cleanupTeam})
			},
			want: []string{
				"the default branch of acme/other still holds .fugaro/recipes/",
				"is in the project store as " + l8bFolderCopy(t),
				"git rm -r .fugaro/recipes",
			},
		},
		{
			name: "recipes-folder-with-no-copy",
			launch: func(t *testing.T) (*cloudFixture, string, error) {
				return l8bLaunch(t, l8bFolderFiles(), nil)
			},
			want: []string{
				"the default branch of acme/other still holds .fugaro/recipes/",
				"fugaro recipes publish .fugaro/recipes/team.yaml",
			},
		},
		{
			name: "nothing-release-b-refuses",
			launch: func(t *testing.T) (*cloudFixture, string, error) {
				return l8bLaunch(t, map[string]string{"fugaro.yaml": l8bCleanFile}, nil)
			},
			want: nil,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, errOut, err := c.launch(t)
			if c.want == nil {
				if err != nil {
					t.Fatalf("err = %v, want the launch: nothing here is release B's to refuse", err)
				}
				if n := len(f.run.Executions()); n == 0 {
					t.Error("no execution: the control's launch did not start")
				}
				return
			}
			if ExitCode(err) != ExitUserError {
				t.Fatalf("err = %v, want the launch refused", err)
			}
			for _, want := range c.want {
				if !strings.Contains(err.Error()+errOut, want) {
					t.Errorf("%v / %q lacks %q", err, errOut, want)
				}
			}
			if n := len(f.run.Executions()); n != 0 {
				t.Errorf("%d executions, want none: a refused launch leaves nothing behind", n)
			}
			// A folder that cannot be removed whole is named file by file and
			// offered no deletion: git rm -r takes the files without a copy with
			// the ones that have one, and the file is the only place that text is.
			if strings.HasSuffix(c.name, "with-no-copy") && strings.Contains(errOut, "git rm -r") {
				t.Errorf("stderr %q offers the removal while a file has no copy", errOut)
			}
		})
	}
}

// l8bRefusedConfig is the file the trigger below moves onto the default branch:
// it writes a lifted key, so release B refuses a launch that reads it.
const l8bRefusedConfig = l8Head + "agent: { auth: api-key, models: { background: claude-haiku-4-5 } }\n" + l8Workflow

// TestReleaseBRefusalIsJudgedOnTheDefaultBranch is which branch release B's
// refusal reads (R16): the repository's default branch, and never the ref the
// run checks out or the branch the launch is made from. A launch from a feature
// branch of a repository whose default branch writes a lifted key is refused
// all the same — the file a run resolves at bootstrap is that branch's — so a
// launch is not admitted by moving the key where the run will not read it.
func TestReleaseBRefusalIsJudgedOnTheDefaultBranch(t *testing.T) {
	f := newCloudFixture(t)
	l8Checkout(t, f, map[string]string{"fugaro.yaml": l8bCleanFile})
	// The default branch moves on to the refused file while the checkout stays
	// on the clean commit: the launch is made from a feature branch whose own
	// file has nothing release B refuses.
	testutil.Git(t, ".", "checkout", "-q", "-b", "feature")
	testutil.WriteFiles(t, ".", map[string]string{"fugaro.yaml": l8bRefusedConfig})
	commitRef(t, ".", "main")
	testutil.Git(t, ".", "reset", "--hard", "HEAD~1")
	projectRecipesFixture(t, f, nil)
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", l8Base(liftRefusalSince))
	_, errOut, err := execute(t, "run", "--run-id", "20261124-100000-abcd", "A task")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want the launch refused: the default branch is what release B reads", err)
	}
	if want := "(the default branch of acme/other)"; !strings.Contains(err.Error()+errOut, want) {
		t.Errorf("%v / %q lacks %q", err, errOut, want)
	}
}
