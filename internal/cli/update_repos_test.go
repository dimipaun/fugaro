package cli

//fugaro:labels update

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/repofiles"
	"github.com/dimipaun/fugaro/internal/report"
	"github.com/spf13/cobra"
)

// C1's tests are about the contract around the reader: the order of the list
// (and its memo), the hint, and the line. What reads the repositories is
// enrolledReposImpl, which a test stands in for here -- it is git and, after
// I1, the code host's API.

// stubEnrolledRepos stands impl in for the command's reader and restores the
// real one when the test ends.
func stubEnrolledRepos(t *testing.T, impl func(context.Context, enrolledIn) ([]repoView, []string)) {
	t.Helper()
	old := enrolledReposImpl
	t.Cleanup(func() { enrolledReposImpl = old })
	enrolledReposImpl = impl
}

// stubCheckoutRepos stands the working directory's own checkout in for the
// enrolled list, which is the reader R21 kept every existing test green with
// until I1 replaced it with U2's: the converge family's repositories are local
// checkouts with no code host behind them, and what those tests assert about a
// repository is what its own checkout holds.
//
// It is the deleted stub's body, kept here because a test fixture may read a
// directory where no stage of `fugaro update` may: the stages read the list.
// A test that is about the reader itself (update_repos_read_test.go) stands its
// own opener in, and I1's end-to-end tests build newConvergeRigRaw and read for
// real.
func stubCheckoutRepos(t *testing.T) {
	t.Helper()
	stubEnrolledRepos(t, checkoutView)
}

// checkoutView is one repository read out of the working directory: the
// checkout the run was started in as a single view, read the way the stages
// read it before the enrolled list existed, or none outside a checkout.
func checkoutView(ctx context.Context, in enrolledIn) ([]repoView, []string) {
	root, err := gitRead(ctx, ".", "rev-parse", "--show-toplevel")
	if err != nil || root == "" {
		return nil, nil
	}
	oi, ok := readOrigin(ctx, root)
	if !ok {
		return nil, nil
	}
	v := repoView{Repo: oi.Repo, Provider: repoProviderOf(in.LC, oi.Repo)}
	db := defaultBranchParse(ctx, root)
	// The two shapes are whole ones (update_repos.go): a view that can be
	// read gets all of the read shape and a view that cannot gets the reason
	// alone, so a stage never holds half a repository.
	switch {
	case db.ref == "":
		v.Unread = "no origin/HEAD, origin/main or origin/master here, so its default branch could not be read"
	case !db.read:
		v.Unread = "no fugaro.yaml on the default branch"
	case db.cfg == nil:
		v.Unread = "its fugaro.yaml is not valid: " + firstProblemText(db.problems)
	default:
		v.Branch = strings.TrimPrefix(db.ref, "origin/")
		v.Head = headOfDefaultBranch(ctx, root, db.ref)
		v.YAML = db.data
		v.Cfg = db.cfg
		// The Dockerfiles too: the migration asks for those through the run's own
		// reads, which hold nothing this stand-in answered.
		v.Files = checkoutFiles(root, slices.Concat(in.ExtraPaths, jobModelDockerfilePaths(v)))
	}
	if v.Unread != "" {
		v.Unread = unreadReason(v.Unread)
	}
	return []repoView{v}, nil
}

// checkoutFiles is the extra paths a caller asked for, read out of the
// checkout this stand-in knows: a path ending in "/" is a folder and is walked,
// anything else is one file, and each file is keyed by its path in the
// repository -- which is what repoView.Files holds and what repofiles answers
// (U1). A path the checkout does not hold answers no files, which is the
// ordinary case for the paths `fugaro update` asks for (a checkout that keeps
// no backlog) and never a repository nobody could read.
func checkoutFiles(root string, paths []string) map[string][]byte {
	var out map[string][]byte
	for _, p := range paths {
		at := filepath.Join(root, filepath.FromSlash(p))
		if !strings.HasSuffix(p, "/") {
			if data, err := config.ReadRegular(at, config.MaxCheckoutFile); err == nil {
				if out == nil {
					out = map[string][]byte{}
				}
				out[p] = data
			}
			continue
		}
		_ = filepath.WalkDir(at, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return nil
			}
			data, err := config.ReadRegular(path, config.MaxCheckoutFile)
			if err != nil {
				return nil
			}
			if out == nil {
				out = map[string][]byte{}
			}
			out[filepath.ToSlash(rel)] = data
			return nil
		})
	}
	return out
}

// headOfDefaultBranch is the commit a checkout's remote-tracking default
// branch points at, as last fetched, or "" when git cannot resolve it.
func headOfDefaultBranch(ctx context.Context, root, ref string) string {
	sha, err := gitRead(ctx, root, "rev-parse", "--verify", "--quiet", "refs/remotes/"+ref)
	if err != nil {
		return ""
	}
	return sha
}

// reposOf is the views' repositories, in the order they came.
func reposOf(views []repoView) []string {
	out := make([]string, 0, len(views))
	for _, v := range views {
		out = append(out, v.Repo)
	}
	return out
}

// TestRepoViewOrderIsCanonical: whatever order the reader listed the
// repositories in, every stage and both output members see them in canonical
// owner/name order ("Zeta/app" sorts after "beta/x", which byte order would
// put last), and one run reads the list once (the memo). The caller's copy is
// its own: a stage that reordered it would reorder the run's.
func TestRepoViewOrderIsCanonical(t *testing.T) {
	calls := 0
	stubEnrolledRepos(t, func(context.Context, enrolledIn) ([]repoView, []string) {
		calls++
		return []repoView{{Repo: "Zeta/app"}, {Repo: "beta/x"}, {Repo: "Acme/Web"}}, []string{"github/acme/*"}
	})
	want := []string{"Acme/Web", "beta/x", "Zeta/app"}

	state := &reposState{}
	first, patterns := enrolledRepos(context.Background(), enrolledIn{Memo: state})
	if got := reposOf(first); !slices.Equal(got, want) {
		t.Fatalf("the list came back as %v, want %v: the views are in canonical owner/name order whatever order the reader listed them in", got, want)
	}
	if !slices.Equal(patterns, []string{"github/acme/*"}) {
		t.Errorf("the admit patterns came back as %v, want the one the reader could not list: a pattern is reported, never expanded", patterns)
	}

	first[0].Repo = "mutated/by the caller"
	second, _ := enrolledRepos(context.Background(), enrolledIn{Memo: state})
	if got := reposOf(second); !slices.Equal(got, want) {
		t.Errorf("the second read of the run came back as %v, want %v: the run's list is its own, and a caller's edit must not reach it", got, want)
	}
	if calls != 1 {
		t.Errorf("the repositories were read %d times in one run, want 1: the list is memoized on the engine's state (e.repos)", calls)
	}

	// A caller with no memo (doctor, a test) reads fresh, and still in
	// canonical order.
	fresh, _ := enrolledRepos(context.Background(), enrolledIn{})
	if got := reposOf(fresh); !slices.Equal(got, want) {
		t.Errorf("a read with no memo came back as %v, want %v", got, want)
	}
	if calls != 2 {
		t.Errorf("a read with no memo made %d reads in all, want 2: without a memo nothing is remembered between calls", calls)
	}
}

// TestHintFirstMovesOnlyHumanLines: the hint puts the working directory's
// repository at the top of the human lines and moves nothing else -- the rest
// keep their order -- and it leaves the caller's slice alone, which is the
// one the --json document and the event stream are built from (they are never
// reordered). A hint no line names, or one already first, changes nothing.
func TestHintFirstMovesOnlyHumanLines(t *testing.T) {
	lines := []initflow.RepoLine{{Repo: "acme/app"}, {Repo: "beta/web"}, {Repo: "gamma/x"}}
	before := slices.Clone(lines)

	if got := hintFirst("Beta/Web", lines); !slices.Equal(got, []initflow.RepoLine{lines[1], lines[0], lines[2]}) {
		t.Errorf("hintFirst(beta/web) came back as %v, want the hinted line first and the rest in the order they came", got)
	}
	if !slices.Equal(lines, before) {
		t.Errorf("hintFirst changed the caller's lines: the --json document and the event stream are built from the same slice and keep the canonical order")
	}
	for _, hint := range []string{"", "delta/other", "acme/app"} {
		if got := hintFirst(hint, lines); !slices.Equal(got, lines) {
			t.Errorf("hintFirst(%q) came back as %v, want the lines as they stand: a hint that names no line, and one already first, move nothing", hint, got)
		}
	}
}

// wantUnreadReasonLine fails when reason is not what repoView promises: one
// printable line of a terminal, bounded in length. Unlike noControls a
// newline is refused too, because the field is one line and a stage may print
// it without newRepoLine.
func wantUnreadReasonLine(t *testing.T, reason string) {
	t.Helper()
	for _, r := range reason {
		if (r < 0x20 && r != '\t') || r == 0x7f || (r >= 0x80 && r <= 0x9f) ||
			(r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) || r == 0x2028 || r == 0x2029 {
			t.Errorf("the reason came back holding %q, want one printable line: %q", r, reason)
		}
	}
	if !utf8.ValidString(reason) {
		t.Errorf("the reason came back as invalid UTF-8: %q", reason)
	}
	if n, max := len([]rune(reason)), pluginwire.MaxPrintable+len("... (truncated)"); n > max {
		t.Errorf("the reason came back %d runes long, want at most %d: it is bounded", n, max)
	}
}

// TestUnreadRepoViewCarriesTheReasonAlone: the reader's two shapes are whole
// ones. A repository it could not read comes back with its reason and nothing
// else -- no branch, no head commit, no bytes, no parse, no extra files -- so
// Read() alone tells a stage whether there is anything to plan from, and a
// stage can never be handed a file the update must not act on, and the reason
// is one printable line whatever the repository's file held. The read shape is
// the complement: everything the reader read, and no reason.
func TestUnreadRepoViewCarriesTheReasonAlone(t *testing.T) {
	for _, tc := range []struct {
		name string
		yaml string
		want string
		long bool
	}{
		{name: "no fugaro.yaml on the default branch", want: "no fugaro.yaml on the default branch"},
		{name: "a fugaro.yaml that does not validate",
			yaml: "version: 1\nproject: aurora\nnope: 1\n", want: "its fugaro.yaml is not valid"},
		// The parse's sentence about the file is the repository's text: it
		// quotes the field it refused, so a name the repository chose can be
		// as long as the file allows.
		{name: "a fugaro.yaml whose problem quotes more than a line may hold",
			yaml: "version: 1\nproject: aurora\n" + strings.Repeat("x", pluginwire.MaxPrintable+50) + ": 1\n",
			want: "its fugaro.yaml is not valid", long: true},
		// And a field's name the file wrote an override character into: the
		// sentence quotes it, and it comes back escaped rather than raw, so
		// the check below holds a reason the file really did write into.
		{name: "a fugaro.yaml whose refused field holds an override character",
			yaml: "version: 1\nproject: aurora\n\"a\u202eb\": 1\n", want: "its fugaro.yaml is not valid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(repoCheckout(t, "https://github.com/acme/app.git", tc.yaml))

			views, patterns := enrolledReposImpl(context.Background(), enrolledIn{})
			if len(views) != 1 || len(patterns) != 0 {
				t.Fatalf("the reader answered %d views and %d patterns, want the one checkout and none", len(views), len(patterns))
			}
			v := views[0]
			if v.Read() {
				t.Fatalf("the view reads as read, want unread: %q", tc.want)
			}
			if !strings.Contains(v.Unread, tc.want) {
				t.Errorf("the reason came back as %q, want it to name %q", v.Unread, tc.want)
			}
			if v.Branch != "" || v.Head != "" {
				t.Errorf("the unread view carries the branch %q at %q, want neither: an unread view carries the reason alone", v.Branch, v.Head)
			}
			if v.YAML != nil || v.Cfg != nil || len(v.Files) != 0 {
				t.Errorf("the unread view carries bytes %q, a parse %+v and %d files, want none of them: a stage must not plan from a repository update cannot read", v.YAML, v.Cfg, len(v.Files))
			}
			// The reason is one printable line whatever the file held: a
			// stage prints it without newRepoLine (a notice, doctor's row),
			// and the parse's own sentence is not this program's text.
			wantUnreadReasonLine(t, v.Unread)
			if tc.long && !strings.HasSuffix(v.Unread, "(truncated)") {
				t.Errorf("a reason too long for a line came back as %q, want it cut and saying so", v.Unread)
			}
		})
	}

	t.Run("a repository that reads", func(t *testing.T) {
		t.Chdir(repoCheckout(t, "https://github.com/acme/app.git", noBaseBranchYAML))

		views, _ := enrolledReposImpl(context.Background(), enrolledIn{})
		if len(views) != 1 {
			t.Fatalf("the reader answered %d views, want the one checkout", len(views))
		}
		v := views[0]
		if !v.Read() {
			t.Fatalf("the view reads as unread (%q), want read", v.Unread)
		}
		if v.Branch != "main" || v.Head == "" {
			t.Errorf("the read view carries the branch %q at %q, want main and its commit", v.Branch, v.Head)
		}
		if len(v.YAML) == 0 || v.Cfg == nil {
			t.Errorf("the read view carries %d bytes of fugaro.yaml and the parse %+v, want both", len(v.YAML), v.Cfg)
		}
	})
}

// TestUnreadReasonIsOnePrintableLine: the reason an unread view carries is
// the repository's text, and a stage may print it without newRepoLine -- in a
// notice, or in doctor's row -- so the stub runs it through the line
// sanitiser before it hands the view out (repoView, contract-repos.md). The
// text below is what such a reason looks like when nothing upstream made it
// safe: a parse's own sentence about the file it read, quoting a field the
// file named, with a carriage return, a newline, an escape sequence, a bell
// and an override character in it, and more words after the break.
func TestUnreadReasonIsOnePrintableLine(t *testing.T) {
	problem := config.Problem{
		Path: "fugaro.yaml", Line: 3,
		Message: "field a\r\nb\x1b[31m\x07\u202egpj.txt is not a key of this file\nand nothing else in it says more: " +
			strings.Repeat("x", pluginwire.MaxPrintable+50),
	}
	raw := problem.String()
	for _, nasty := range []string{"\r", "\n", "\x1b", "\x07", "\u202e"} {
		if !strings.Contains(raw, nasty) {
			t.Fatalf("the fixture's problem text %q holds no %q, so this test proves nothing", raw, nasty)
		}
	}

	got := unreadReason(raw)
	wantUnreadReasonLine(t, got)
	if want := "fugaro.yaml (line 3): field a??b??gpj.txt is not a key of this file?and nothing else in it says more: "; !strings.HasPrefix(got, want) {
		t.Errorf("the reason came back as %q, want it to begin %q: a newline and a carriage return are marked, an escape sequence goes, and the words either side of the break are still there", got, want)
	}
	if !strings.HasSuffix(got, "(truncated)") {
		t.Errorf("a reason longer than a line came back as %q, want it cut and saying so", got)
	}
}

// TestNewRepoLineSanitises: a line about a repository can quote a branch name,
// a path or a provider's own sentence, so the repository and the detail are
// made safe for one line of a terminal and bounded in length before anything
// prints them -- while the state, which is this program's own word, is not
// touched.
func TestNewRepoLineSanitises(t *testing.T) {
	line := newRepoLine("acme/\x1b[31mweb\r\n", initflow.RepoNeedsYou,
		"secret \x07 ‮gpj.txt is missing\nrun `fugaro secrets set`")
	if got, want := line.Repo, "acme/web??"; got != want {
		t.Errorf("the repository came back as %q, want %q: an escape sequence is dropped, and every other control becomes a printable one", got, want)
	}
	if got, want := line.Detail, "secret ? ?gpj.txt is missing?run `fugaro secrets set`"; got != want {
		t.Errorf("the detail came back as %q, want %q", got, want)
	}
	if line.State != initflow.RepoNeedsYou {
		t.Errorf("the state came back as %q, want %q: it is this program's own word and is not sanitised", line.State, initflow.RepoNeedsYou)
	}

	long := newRepoLine("acme/app", initflow.RepoDone, strings.Repeat("x", pluginwire.MaxPrintable+100))
	if got, want := len([]rune(long.Detail)), pluginwire.MaxPrintable+len("... (truncated)"); got != want {
		t.Errorf("a detail of %d runes came back %d runes long, want %d: the line is bounded", pluginwire.MaxPrintable+100, got, want)
	}
	if !strings.HasSuffix(long.Detail, "(truncated)") {
		t.Errorf("a long detail came back as %q, and a cut one says so", long.Detail)
	}
}

// TestReposNoticesAreTheStepsAlone: a stage and a step after the loop report
// through the same entry point (C1), and only the step's lines are the run's
// notices -- the document's `notices` member and the stream's `notice` lines.
// A stage's lines are on the stage's own result (`repos`) and printed under
// its header, so a reader that took them from both would count every
// repository twice (U13, R12).
func TestReposNoticesAreTheStepsAlone(t *testing.T) {
	e := &initEngine{r: &initRun{}}
	lines := []initflow.RepoLine{{Repo: "acme/app", State: initflow.RepoNeedsYou, Detail: "the pin"}}

	e.r.inStages = true
	e.reportRepos("plugin", lines)
	if got := e.notices(); len(got) != 0 {
		t.Fatalf("a stage's lines came back as the notices %+v, want none: a stage's lines are its own, and the loop reads them off the stage", got)
	}
	if len(e.reposState.stages) != 1 {
		t.Errorf("the stage's report was not recorded: the run keeps what a stage reported")
	}

	e.r.inStages = false
	e.reportRepos("backlog", lines)
	got := e.notices()
	if len(got) != 1 {
		t.Fatalf("the notices are %+v, want the one line the step reported: a step after the loop has no stage of its own", got)
	}
	if got[0].Step != "backlog" || got[0].Repo != "acme/app" || got[0].State != initflow.RepoNeedsYou || got[0].Detail != "the pin" {
		t.Errorf("the notice is %+v, want the step's own name on the line it reported", got[0])
	}
}

// TestRunStagesMarksTheLoop: the same guard as the test above, driven the way
// a command drives it. That one sets inStages by hand, and the census below
// reads the source for the one place that may call the loop, so neither holds
// runStages itself to anything: this one runs a real loop through the entry
// point every loop goes through, with a stage that reports from its Check the
// way a real one does (secretsStage.reportList, and every run makes that pass).
// What it pins is the pair -- a stage's lines are the stage's while the loop
// runs, a step's are the run's notices after it, and the run's own phase is
// exactly where it was when the loop returned (C1, U13, R12).
func TestRunStagesMarksTheLoop(t *testing.T) {
	lines := []initflow.RepoLine{{Repo: "acme/app", State: initflow.RepoDone, Detail: "stored"}}
	// A plan-only run reaches every stage's Check, which is where a stage
	// reports its lines, and applies none of them.
	opts := func() initflow.Options { return initflow.Options{PlanOnly: true, Out: &syncBuf{}} }

	e := &initEngine{r: &initRun{}}
	stage := &stubStage{name: initflow.Secrets, onCheck: func() { e.reportRepos(initflow.Secrets, lines) }}
	if _, err := e.r.runStages(context.Background(), []initflow.Stage{stage}, opts()); err != nil {
		t.Fatal(err)
	}
	if n := len(e.reposState.stages); n != 1 {
		t.Fatalf("the stage reported %d times, want 1: a stage reports its lines while the loop runs, and runStages is what makes it a stage's", n)
	}
	if got := e.reposState.stages[0]; got.name != initflow.Secrets || !slices.Equal(got.lines, lines) {
		t.Errorf("the stage's report is %+v, want the lines it reported under its own name", got)
	}
	if got := e.notices(); len(got) != 0 {
		t.Fatalf("a stage's lines came back as the notices %+v, want none: they are the stage's own, on its result", got)
	}
	if e.r.inStages {
		t.Fatalf("the run still says its stage loop is running after runStages returned: a step after the loop would file its lines as a stage's, and the document would carry none of them")
	}

	// The same entry point, after the loop: a step has no stage of its own.
	e.reportRepos("backlog", lines)
	got := e.notices()
	if len(got) != 1 {
		t.Fatalf("the notices are %+v, want the one line the step reported: nothing was running the stage loop", got)
	}
	if got[0].Step != "backlog" || got[0].Repo != "acme/app" {
		t.Errorf("the notice is %+v, want the step's own name on the line it reported", got[0])
	}
	if n := len(e.reposState.stages); n != 1 {
		t.Errorf("the step's line was filed as a stage's (%d stage reports, want 1): only a line reported while the loop runs is one", n)
	}

	t.Run("a loop inside a loop gives back the outer one's phase", func(t *testing.T) {
		e := &initEngine{r: &initRun{}}
		inner := &stubStage{name: initflow.Plugin, onCheck: func() { e.reportRepos(initflow.Plugin, lines) }}
		outer := &stubStage{name: initflow.Secrets, onCheck: func() {
			if _, err := e.r.runStages(context.Background(), []initflow.Stage{inner}, opts()); err != nil {
				t.Errorf("the stage's own loop: %v", err)
			}
			if !e.r.inStages {
				t.Errorf("a loop inside the stage loop left the run saying the stage loop was over: the inner loop gives back the phase it found, and the outer one's stages are still stages")
			}
			// Reported after the inner loop returned: the outer stage's line,
			// which the outer loop is still running for.
			e.reportRepos(initflow.Secrets, lines)
		}}
		if _, err := e.r.runStages(context.Background(), []initflow.Stage{outer}, opts()); err != nil {
			t.Fatal(err)
		}
		if e.r.inStages {
			t.Fatalf("the run still says its stage loop is running after the outer loop returned")
		}
		if n := len(e.reposState.stages); n != 2 {
			t.Errorf("the two loops' stages reported %d times, want 2: each loop's stage is a stage", n)
		}
		if got := e.notices(); len(got) != 0 {
			t.Errorf("the notices are %+v, want none: every line here was reported while a loop was running", got)
		}
	})
}

// TestRepoNoticesAreRedacted: a step's line about a repository can quote a
// value the run holds -- a token its read returned, the installation's own name
// in a URL -- and a notice is a line of the document and of the feed like a
// stage's is. The loop redacts a stage's lines as it records them (reposOf), and
// notices() is the one place the run's notices are built, so a step's lines are
// redacted there, with the run's own values and the same word (F6).
func TestRepoNoticesAreRedacted(t *testing.T) {
	const held = "AGENTSECRETVALUE"
	// The empty string is the normal state of a slot no stage has reached yet:
	// it is a substring of every line, so it is skipped as the loop skips it.
	e := &initEngine{r: &initRun{}, redact: []string{"", held}}
	e.reportRepos("backlog", []initflow.RepoLine{
		{Repo: "acme/" + held, State: initflow.RepoNeedsYou, Detail: "the pin " + held + " is missing"},
	})

	got := e.notices()
	if len(got) != 1 {
		t.Fatalf("the notices are %+v, want the one line the step reported", got)
	}
	for _, s := range []string{got[0].Repo, got[0].Detail} {
		if strings.Contains(s, held) {
			t.Errorf("the notice carries %q, want the value the run holds redacted out of it", s)
		}
	}
	if !strings.Contains(got[0].Detail, report.Redacted) {
		t.Errorf("the notice's detail is %q, want the run's own marker %q in place of the value", got[0].Detail, report.Redacted)
	}
	if got[0].State != initflow.RepoNeedsYou || got[0].Step != "backlog" {
		t.Errorf("the notice is %+v, want the step's own name and the state the line carried: neither is a value the run holds", got[0])
	}
}

// TestTheLoopsGoThroughRunStages: a stage reports its per-repository lines
// through the same entry point a step does (C1), and the run tells the two
// apart by whether the stage loop is running (initRun.inStages, reportRepos).
// That is right only while every loop the run drives marks it — the converge,
// the wizard's questions, `apply`, `project enroll`, the accounts and the
// after-write door — so this pins the one place that may call the loop.
func TestTheLoopsGoThroughRunStages(t *testing.T) {
	var loops []string
	for _, path := range mustGlob(t, "*.go") {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "initflow.Run(") {
			loops = append(loops, path)
		}
	}
	if len(loops) != 1 || loops[0] != "init_run.go" {
		t.Errorf("the stage loop is called from %v, want init_run.go alone (runStages): a loop that does not mark the run as running files its stages' lines as a step's notices, and the document would carry them twice", loops)
	}
}

// TestUpdateReadsEachRepositoryOnce: one whole update, one read of each
// repository, however many steps ask for it.
func TestUpdateReadsEachRepositoryOnce(t *testing.T) {
	r := newAnywhereRig(t, currentNode())
	// The rig leaves one step to its owner, after every step has run.
	if out, errOut, err := execute(t, "update"); err != nil && !strings.Contains(err.Error(), "left for you") {
		t.Fatalf("fugaro update: %v\n%s\n%s", err, out, errOut)
	}
	if got, want := r.forge.reads(), map[string]int{anywhereApp: 1, anywhereSandbox: 1}; !maps.Equal(got, want) {
		t.Errorf("repository reads = %v, want %v", got, want)
	}
}

// onceRepo is a repository that counts its reads and refuses while told to.
type onceRepo struct {
	gitprov.Provider
	reads  int
	refuse bool
	// yaml is its fugaro.yaml (anywhereSandboxYAML when empty), asked the
	// paths read from it, and refuseFiles refuses those reads.
	yaml        string
	asked       []string
	refuseFiles bool
}

func (r *onceRepo) Repository(context.Context) (gitprov.RepoInfo, error) {
	r.reads++
	if r.refuse {
		return gitprov.RepoInfo{}, errors.New("the service refused the read")
	}
	return gitprov.RepoInfo{DefaultBranch: "main"}, nil
}

func (r *onceRepo) Contents(_ context.Context, path, _ string) ([]byte, error) {
	r.asked = append(r.asked, path)
	if r.refuseFiles {
		return nil, errors.New("the service refused the read")
	}
	return []byte(cmp.Or(r.yaml, anywhereSandboxYAML)), nil
}

func (*onceRepo) Commit(context.Context, string) (string, error) { return reviewHeadSHA, nil }

func (*onceRepo) Tree(context.Context, string, string, gitprov.TreeLimit) ([]gitprov.TreeFile, error) {
	return nil, nil
}

// onceEngine is an engine whose two configured repositories are read for real
// by the enrolled reader, through counting stand-ins.
func onceEngine(t *testing.T) (*initEngine, map[string]*onceRepo) {
	t.Helper()
	clearAgentMarkers(t)
	stubEnrolledRepos(t, readEnrolledRepos)
	repos := map[string]*onceRepo{"acme/app": {}, "acme/web": {}, "acme/admitted": {}}
	oldAdmits, oldOpener, oldLayer := enrolledAdmits, enrolledReadOpener, enrolledLayerRead
	t.Cleanup(func() { enrolledAdmits, enrolledReadOpener, enrolledLayerRead = oldAdmits, oldOpener, oldLayer })
	enrolledAdmits = func(context.Context, enrolledIn) []string { return nil }
	enrolledLayerRead = func(context.Context, *localcfg.Config) (*config.ProjectRepos, string, error) { return nil, "", nil }
	enrolledReadOpener = func(*cloudEnv) gitprov.Opener {
		return func(_ context.Context, _, repo string) (gitprov.Provider, []string, error) {
			return repos[repo], nil, nil
		}
	}
	e := rereadEngine(t)
	e.lc = &localcfg.Config{Repos: map[string]localcfg.Repo{
		"acme/app": {Provider: "github"}, "acme/web": {Provider: "github"},
	}}
	e.lift = newLiftStage(e)
	return e, repos
}

func TestRereadFetchesOnlyRefusedRepositories(t *testing.T) {
	e, repos := onceEngine(t)
	repos["acme/web"].refuse = true
	ctx := context.Background()
	e.repos(ctx)
	if _, _, err := readLiftRepositories(ctx, e, e.lc, nil); err != nil {
		t.Fatal(err)
	}
	repos["acme/web"].refuse = false
	e.serviceMoves()
	views, _ := e.repos(ctx)
	if repos["acme/app"].reads != 1 || repos["acme/web"].reads != 2 {
		t.Errorf("reads: app %d, web %d; want 1 and 2", repos["acme/app"].reads, repos["acme/web"].reads)
	}
	if fresh := e.reposState.unseen(views); len(fresh) != 1 || fresh[0].Repo != "acme/web" {
		t.Errorf("the re-checks would see %v, want acme/web alone", reposOf(fresh))
	}
}

// A read asking for more paths that fails leaves the good one in the memo.
func TestFailedWiderReadKeepsTheGoodOne(t *testing.T) {
	e, repos := onceEngine(t)
	ctx := context.Background()
	in := repofiles.Input{Repos: []repofiles.Listed{{Repo: "acme/web", Provider: "github"}}}
	open := enrolledReadOpener(nil)
	read := func(extra ...string) repofiles.Repo {
		in.ExtraPaths = extra
		out, _, err := e.reposState.readOnce(ctx, in, open)
		if err != nil || len(out) != 1 {
			t.Fatalf("readOnce = %+v, %v", out, err)
		}
		return out[0]
	}
	read()
	repos["acme/web"].refuseFiles = true
	if r := read("x.yaml"); r.Unread == "" {
		t.Fatal("the wider read did not fail")
	}
	if r := read(); r.Unread != "" || repos["acme/web"].reads != 1 {
		t.Errorf("after the failure: unread %q, %d reads", r.Unread, repos["acme/web"].reads)
	}
}

// meetingRepo answers its repository document only once a second read is in
// flight.
type meetingRepo struct {
	*onceRepo
	met *sync.WaitGroup
}

func (r meetingRepo) Repository(ctx context.Context) (gitprov.RepoInfo, error) {
	r.met.Done()
	both := make(chan struct{})
	go func() { r.met.Wait(); close(both) }()
	select {
	case <-both:
		return r.onceRepo.Repository(ctx)
	case <-time.After(10 * time.Second):
		return gitprov.RepoInfo{}, errors.New("no second read is in flight")
	}
}

func TestReadOnceFetchesInParallel(t *testing.T) {
	e, _ := onceEngine(t)
	var met sync.WaitGroup
	met.Add(2)
	in := repofiles.Input{Repos: []repofiles.Listed{{Repo: "acme/app", Provider: "github"}, {Repo: "acme/web", Provider: "github"}}}
	out, _, err := e.reposState.readOnce(context.Background(), in, func(context.Context, string, string) (gitprov.Provider, []string, error) {
		return meetingRepo{&onceRepo{}, &met}, nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range out {
		if r.Unread != "" {
			t.Errorf("%s: %s", r.Repo, r.Unread)
		}
	}
}

// TestReadOnceCountsOnlyWhatItFetches: the count is of the repositories this
// read fetches, and a read of fewer than two draws none.
func TestReadOnceCountsOnlyWhatItFetches(t *testing.T) {
	e, _ := onceEngine(t)
	var counts []string
	e.reposState.count = func(n, total int) { counts = append(counts, fmt.Sprintf("%d/%d", n, total)) }
	e.reposState.countEnd = func() { counts = append(counts, "end") }
	read := func(names ...string) {
		t.Helper()
		var in repofiles.Input
		for _, n := range names {
			in.Repos = append(in.Repos, repofiles.Listed{Repo: n, Provider: "github"})
		}
		if _, _, err := e.reposState.readOnce(context.Background(), in, enrolledReadOpener(nil)); err != nil {
			t.Fatal(err)
		}
	}
	read("acme/app")
	read("acme/app", "acme/web", "acme/admitted")
	read("acme/app", "acme/web", "acme/admitted")
	if want := []string{"0/2", "1/2", "2/2", "end"}; !slices.Equal(counts, want) {
		t.Errorf("counts %v, want %v", counts, want)
	}
}

// TestDockerfilePassFetchesOnlyMissingPaths: a repository is asked for the
// Dockerfiles its own workflows name, at the commit held, and read once.
func TestDockerfilePassFetchesOnlyMissingPaths(t *testing.T) {
	e, repos := onceEngine(t)
	repos["acme/app"].yaml = jobModelReaderYAML
	ctx := context.Background()
	e.jobModelViews(ctx)
	views := e.jobModelViews(ctx)
	count := func(repo, path string) (n int) {
		for _, p := range repos[repo].asked {
			if p == path {
				n++
			}
		}
		return n
	}
	for name, want := range map[string]int{"acme/app": 1, "acme/web": 0} {
		if got := count(name, "docker/web.Dockerfile"); got != want {
			t.Errorf("%s: the Dockerfile read %d times, want %d", name, got, want)
		}
		if got := count(name, repofiles.YAML); got != 1 || repos[name].reads != 1 {
			t.Errorf("%s: fugaro.yaml read %d times and the repository %d, want once", name, got, repos[name].reads)
		}
	}
	for _, v := range views {
		if _, ok := v.Files["docker/web.Dockerfile"]; ok != (v.Repo == "acme/app") {
			t.Errorf("%s: holds the Dockerfile = %v", v.Repo, ok)
		}
	}
}

// TestMigrationBuildsAreNamedOnScreen: the early line says what the run waits
// for, and gets its text back.
func TestMigrationBuildsAreNamedOnScreen(t *testing.T) {
	e, out := progressEngine(updateDoor.name)
	e.r.cmd = &cobra.Command{Use: "update"}
	label := func() string {
		e.r.rep.Step("").Abandon() // a text change is drawn at the next redraw
		m := spinLineRe.FindAllStringSubmatch(termText(out.String()), -1)
		if len(m) == 0 {
			return ""
		}
		return m[0][1]
	}
	old := catalogRebuild
	t.Cleanup(func() { catalogRebuild = old })
	var during string
	catalogRebuild = func(*cobra.Command, string, imageBuildOptions) error {
		during = label()
		return nil
	}
	e.openEarly()
	e.startJobModelBuilds(context.Background(), []jobModelEntry{{Name: "web", New: true}})
	if after := label(); during != "Building images" || after != "Reading the installation" {
		t.Errorf("the line read %q during the build and %q after", during, after)
	}
	e.endEarly()
}

// TestUpdateCountsTheRepositoriesItReads: the run's memo draws on the screen.
func TestUpdateCountsTheRepositoriesItReads(t *testing.T) {
	newAnywhereRig(t, currentNode())
	fakeTerminal(t)
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm")
	oldTerm, oldOpener := writerIsTerminal, enrolledReadOpener
	t.Cleanup(func() { writerIsTerminal, enrolledReadOpener = oldTerm, oldOpener })
	writerIsTerminal = func(io.Writer) bool { return true }
	enrolledReadOpener = func(env *cloudEnv) gitprov.Opener {
		open := oldOpener(env)
		return func(ctx context.Context, kind, repo string) (gitprov.Provider, []string, error) {
			time.Sleep(300 * time.Millisecond) // long enough for a redraw
			return open(ctx, kind, repo)
		}
	}
	out := &lockedBuf{}
	cmd := NewRootCmd()
	cmd.SetIn(strings.NewReader("aurora\n"))
	cmd.SetOut(out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"update"})
	if err := cmd.Execute(); err != nil && !strings.Contains(err.Error(), "left for you") {
		t.Fatalf("update: %v\n%s", err, termText(out.String()))
	}
	if !strings.Contains(out.String(), "Reading repositories 0/2") {
		t.Errorf("no count was drawn:\n%s", termText(out.String()))
	}
}

// Lift plans again after the service moved where its plan could not read.
func TestServiceMoveReplansAnUnreadLift(t *testing.T) {
	for name, p := range map[string]*liftPlan{"unread": {unread: true}, "skipped": {skip: "no list"}} {
		e, _ := onceEngine(t)
		e.lift.p, e.lift.planned = p, true
		e.serviceMoves()
		if e.lift.planned {
			t.Errorf("%s: the plan was kept", name)
		}
	}
}

func TestLiftReadsTheCarriedForwardAdmits(t *testing.T) {
	e, repos := onceEngine(t)
	read, _, err := readLiftRepositories(context.Background(), e, e.lc, []string{"github/acme/admitted"})
	if err != nil {
		t.Fatal(err)
	}
	if len(read) != 3 || repos["acme/admitted"].reads != 1 {
		t.Errorf("lift read %+v, want the admitted repository too", read)
	}
}

func TestEnrolledStepsSeeTodaysSet(t *testing.T) {
	e, repos := onceEngine(t)
	ctx := context.Background()
	if _, _, err := readLiftRepositories(ctx, e, e.lc, []string{"github/acme/admitted"}); err != nil {
		t.Fatal(err)
	}
	views, _ := e.repos(ctx)
	if got, want := reposOf(views), []string{"acme/app", "acme/web"}; !slices.Equal(got, want) {
		t.Errorf("the steps see %v, want %v", got, want)
	}
	if repos["acme/app"].reads != 1 || repos["acme/web"].reads != 1 {
		t.Errorf("reads: app %d, web %d; want 1 each", repos["acme/app"].reads, repos["acme/web"].reads)
	}
}

func TestLiftInAnAgentSessionReadsAsToday(t *testing.T) {
	e, repos := onceEngine(t)
	t.Setenv("CLAUDECODE", "1")
	// Lift's own opener reaches no service here, so each repository is unread
	// with its reason and the run's shared read is never made.
	read, _, err := readLiftRepositories(context.Background(), e, e.lc, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(read) != 2 || read[0].Unreadable == "" || read[0].Unreadable == enrolledAgentReason {
		t.Errorf("lift read %+v, want its own reason for each repository", read)
	}
	if repos["acme/app"].reads != 0 {
		t.Errorf("the run's shared reader was used in an agent session")
	}
}
