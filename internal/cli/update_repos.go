package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/backlog"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/repofiles"
	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/task"
)

// update_repos.go is contract C1 of docs/update-from-anywhere: the view a
// stage reads one enrolled repository through, the line it reports about it,
// and how it hands those lines to the run.
//
// A stage of `fugaro update` reads no working directory. It asks e.repos for
// the project's repositories -- the same list from every directory, each one
// read at its own default branch -- says one line per repository about what
// it did, and prints the hint's repository first in the human output alone.
// What a stage may rely on is docs/update-from-anywhere/contract-repos.md.

// repoView is one enrolled repository as a stage sees it: read at its default
// branch, or unread with the one reason why.
//
// Exactly one of Unread and the read shape is the answer, as repofiles.Repo's
// is: an unread view carries Branch, Head, YAML, Cfg and Files empty -- the
// reason alone, never half a repository -- and a stage must not plan from one
// (R13). The reader answers one shape or the other whole, so a stage asks
// Read() and not which fields it may use.
type repoView struct {
	// Repo is the canonical owner/name ("acme/app"), the spelling the
	// project's lists and its output use.
	Repo string
	// Provider is the git provider kind (config.Providers), "" when this
	// machine knows none for it.
	Provider string
	// Branch is the default branch the code host names, and Head the commit
	// it points at. Both are "" on an unread view.
	Branch string
	Head   string
	// YAML is the default branch's fugaro.yaml, nil when the repository holds
	// none (which is unread: a repository update cannot read is never planned
	// from, R13) and Cfg its parse over the project layer.
	YAML []byte
	Cfg  *config.Config
	// Files are the extra files a stage asked for, by their path in the
	// repository. A stage reads none it did not ask for, so a view carries
	// none it did not: the reader takes these paths as an option.
	Files map[string][]byte
	// Unread is the one-line reason this repository could not be read, "" when
	// it could. It is sanitised: it can quote a branch name, a provider's own
	// sentence or a file's first problem.
	Unread string
	// Renames is every edit an unread repository's fugaro.yaml needs before it
	// reads, one per line on an old key name: Unread holds the first alone.
	Renames []string
	// Throttle is set beside Unread when Bitbucket's rate limit is why.
	Throttle *repofiles.Throttled
}

// Read reports whether the repository was read: a stage reports an unread one
// and never guesses (R13).
func (v repoView) Read() bool { return v.Unread == "" }

// newRepoLine is one stage line about one repository, built through here so
// that no line reaches a terminal or the --json document unsanitised: the
// repository and the detail can carry repository-controlled text (a branch
// name, a workflow name, a path, a validation problem), so both go through
// pluginwire.Printable and safetext.OneLine (F27, R12). Printable is last, so
// its rune bound is on the text that is finally printed.
func newRepoLine(repo string, state initflow.RepoState, detail string) initflow.RepoLine {
	return initflow.RepoLine{
		Repo:   pluginwire.Printable(oneLine(repo)),
		State:  state,
		Detail: pluginwire.Printable(oneLine(detail)),
	}
}

// enrolledIn is what a read of the enrolled list is made with.
type enrolledIn struct {
	// LC is this machine's local config: the repositories it lists, and the
	// project it selects.
	LC *localcfg.Config
	// Layer is the project layer the run already read, which every
	// repository's fugaro.yaml is parsed over so that the parse makes no
	// bucket read of its own (R13). Nil is no layer, or a caller that read
	// none.
	Layer *config.ProjectRepos
	// ReposFile is a local project layer file (`--project-layer FILE`) read
	// in place of the bucket, which `update --check` passes: with it and no
	// Layer, the check reads the local config's repositories and writes
	// nothing (R13, R17). It is ignored when Layer is set.
	ReposFile string
	// Memo is the run's own list. The first read answers every later call of
	// the same command, so the stages of one run read the repositories once
	// (R21). Nil reads fresh every time, which is what a caller outside a run
	// -- doctor, a test -- gets.
	Memo *reposState
	// Reads is the run's memo of what was fetched, for a step that reads a
	// list of its own (no Memo) and must not fetch a repository again.
	Reads *reposState
	// ExtraPaths are the files to read beside every view's fugaro.yaml, each
	// by its path in the repository (`.claude/settings.json`, `docs/backlog/`).
	// A stage reads none it did not ask for, and the list is read once with
	// every path the run needs, so one stage's request is answered out of the
	// same views as the next one's (contract-repos.md §Extra files).
	ExtraPaths []string
	// InRun is a read the run makes of itself, mid-update. It changes one
	// reason: a project that publishes no credentials service, where a step
	// that read before the credentials stage deployed it must not answer "run
	// `fugaro update`" from inside that very update (enrolledNoServiceInRun).
	// A caller outside a run -- doctor, `update --check` -- leaves it false.
	InRun bool
	// PublishedLayer reads the project layer from the bucket, once per list
	// read, when Layer is nil. `update --check` leaves it false: it reads no
	// bucket (R17).
	PublishedLayer bool
}

// updateExtraPaths are the repository files `fugaro update` reads beside every
// enrolled repository's fugaro.yaml: the folder the backlog fold folds (U8).
// U6a adds the plugin pin's .claude/settings.json, and the reader reads the
// whole list in one pass, because the run's views answer every stage at once.
var updateExtraPaths = append(append([]string{}, repoNoticeExtra...), backlog.Dir+"/")

// reposState is one run's per-repository state: the enrolled list it read, the
// lines the stages reported about it, and the ones the steps outside the stage
// loop reported, which are the run's notices.
type reposState struct {
	mu     sync.Mutex
	listed bool
	forgot bool
	// seen are the repositories an earlier list read: a repository read only
	// after forget is one a re-check has not judged yet.
	seen     map[string]bool
	views    []repoView
	patterns []string
	stages   []reportedLines
	steps    []reportedLines
	// reads are the repositories as fetched, by name (readOnce). It has its
	// own lock: readOnce runs under mu (enrolledRepos) and without it (lift).
	readMu sync.Mutex
	reads  map[string]repofiles.Repo
	// count and countEnd, when set, draw a read's progress (converge).
	count    func(answered, total int)
	countEnd func()
	// throttleSaid holds the rate-limit line to one per run (sayThrottle).
	throttleSaid bool
}

// reportedLines is one report: the stage or step it is under, and the lines
// it made. A step after the stage loop has no Stage of its own, which is why
// the name is kept beside the lines.
type reportedLines struct {
	name  string
	lines []initflow.RepoLine
}

// report records the lines a stage reported under its own name while the stage
// loop ran (U13). The loop reads the same lines off the stage and prints them
// under its header, so they are the stage's own: the run's notices are the
// steps' alone (notice).
func (s *reposState) report(name string, lines []initflow.RepoLine) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stages = append(s.stages, reportedLines{name: name, lines: slices.Clone(lines)})
}

// notice records the lines a step outside the stage loop reported under its own
// name. A step has no Stage, so nothing carries them but the run's notices
// (notices).
func (s *reposState) notice(name string, lines []initflow.RepoLine) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.steps = append(s.steps, reportedLines{name: name, lines: slices.Clone(lines)})
}

// readOnce is repofiles.Read through the run's memo: a repository this run has
// already fetched is not fetched again, and one asked for an extra path its
// read did not carry is asked for that path alone. in's Progress and
// StopOnThrottle do not apply: the memo counts its own fetches, and a throttle
// does not stop them.
func (s *reposState) readOnce(ctx context.Context, in repofiles.Input, open gitprov.Opener) ([]repofiles.Repo, []string, error) {
	s.readMu.Lock()
	defer s.readMu.Unlock()
	// With no opener Read fetches nothing and answers the list it would read.
	list, patterns, err := repofiles.Read(ctx, repofiles.Input{Repos: in.Repos, Admits: in.Admits}, nil)
	if err != nil {
		return nil, nil, err
	}
	var fetch []repofiles.Listed
	var widen []repofiles.Want
	at := map[string]int{}
	for i, l := range list {
		at[l.Repo] = i
		r, ok := s.reads[l.Repo]
		if !ok {
			fetch = append(fetch, repofiles.Listed{Repo: l.Repo, Provider: l.Provider})
			continue
		}
		list[i] = r
		if missing := lacking(r, in.ExtraPaths); r.Unread == "" && len(missing) > 0 {
			widen = append(widen, repofiles.Want{Repo: r, Paths: missing})
		}
	}
	if len(fetch) > 0 {
		input, end := s.counted(repofiles.Input{Repos: fetch, ExtraPaths: in.ExtraPaths}, len(fetch))
		got, _, err := repofiles.Read(ctx, input, open)
		end()
		if err != nil {
			return nil, nil, err
		}
		if s.reads == nil {
			s.reads = map[string]repofiles.Repo{}
		}
		for _, r := range got {
			s.reads[r.Repo], list[at[r.Repo]] = r, r
		}
	}
	got, err := s.widen(ctx, widen, open)
	if err != nil {
		return nil, nil, err
	}
	for _, r := range got {
		list[at[r.Repo]] = r
	}
	return list, patterns, nil
}

// readPathsOnce reads, for each repository the memo holds, those of its paths
// the memo does not, and answers the repositories it asked: one it does not
// hold, could not read or holds every path of is not among them.
func (s *reposState) readPathsOnce(ctx context.Context, paths map[string][]string, open gitprov.Opener) ([]repofiles.Repo, error) {
	s.readMu.Lock()
	defer s.readMu.Unlock()
	var want []repofiles.Want
	for _, name := range slices.Sorted(maps.Keys(paths)) {
		r, ok := s.reads[name]
		if !ok || r.Unread != "" {
			continue
		}
		if missing := lacking(r, paths[name]); len(missing) > 0 {
			want = append(want, repofiles.Want{Repo: r, Paths: missing})
		}
	}
	return s.widen(ctx, want, open)
}

// widen is repofiles.ReadPaths into the memo, under readMu. A failed read is
// answered and never replaces the good one the memo holds.
func (s *reposState) widen(ctx context.Context, want []repofiles.Want, open gitprov.Opener) ([]repofiles.Repo, error) {
	if len(want) == 0 {
		return nil, nil
	}
	input, end := s.counted(repofiles.Input{}, len(want))
	got, err := repofiles.ReadPaths(ctx, input, want, open)
	end()
	if err != nil {
		return nil, err
	}
	for _, r := range got {
		if r.Unread == "" {
			s.reads[r.Repo] = r
		}
	}
	return got, nil
}

// counted is in with the run's count, for a read that fetches two or more
// repositories; the returned func ends it.
func (s *reposState) counted(in repofiles.Input, n int) (repofiles.Input, func()) {
	if n < 2 || s.count == nil {
		return in, func() {}
	}
	in.Progress = s.count
	return in, s.countEnd
}

// holds reports whether repo has already been fetched by this run.
func (s *reposState) holds(repo string) bool {
	s.readMu.Lock()
	defer s.readMu.Unlock()
	_, ok := s.reads[repo]
	return ok
}

// sayThrottle prints, once per run, how many repositories Bitbucket's rate
// limit left unread and the latest wait any of them named.
func (e *initEngine) sayThrottle(untils []time.Time) {
	if len(untils) == 0 {
		return
	}
	e.reposState.mu.Lock()
	said := e.reposState.throttleSaid
	e.reposState.throttleSaid = true
	e.reposState.mu.Unlock()
	if said {
		return
	}
	wait := "later"
	if until := slices.MaxFunc(untils, time.Time.Compare); !until.IsZero() {
		wait = "after " + until.Local().Format("15:04")
	}
	n := len(untils)
	fmt.Fprintf(e.r.screen(), "Bitbucket rate limit reached for %d %s; retry %s\n", n, plural(n, "repository", "repositories"), wait)
}

// lacking is those of paths r was not read for.
func lacking(r repofiles.Repo, paths []string) []string {
	return slices.DeleteFunc(slices.Clone(paths), func(p string) bool {
		return slices.ContainsFunc(r.Extra, func(e repofiles.Extra) bool { return e.Path == p })
	})
}

// enrolledRepos is the project's repositories, as every stage of `fugaro
// update` reads them: one view per enrolled repository, in canonical order,
// and the admit patterns the reader could not expand into names (R16, R19).
//
// The list is the project's and not a directory's: the caller passes no
// working directory, and the same answer comes back from anywhere. It is
// memoized per run through in.Memo.
//
// It is a free function so that a caller with no engine -- doctor, whose two
// new checks read the same list (R15, R16) -- reads exactly what the stages
// read.
func enrolledRepos(ctx context.Context, in enrolledIn) ([]repoView, []string) {
	if in.Memo == nil {
		views, patterns := enrolledReposImpl(ctx, in)
		return canonicalViews(views), patterns
	}
	in.Memo.mu.Lock()
	defer in.Memo.mu.Unlock()
	if !in.Memo.listed {
		in.Memo.views, in.Memo.patterns = enrolledReposImpl(ctx, in)
		in.Memo.views = canonicalViews(in.Memo.views)
		in.Memo.listed = true
	}
	return slices.Clone(in.Memo.views), slices.Clone(in.Memo.patterns)
}

// forget drops the list so the next read goes through whatever moved since
// (the credentials service, a git value), keeping which repositories it had
// read so the re-checks see only the ones that are new.
func (s *reposState) forget() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.views {
		// Only the first forget counts: a later one would mark reads made
		// through the moved service as already judged.
		if !s.forgot && v.Read() {
			if s.seen == nil {
				s.seen = map[string]bool{}
			}
			s.seen[v.Repo] = true
		}
	}
	s.forgot = true
	s.listed, s.views, s.patterns = false, nil, nil
	// What was read stays read; what was refused is asked again.
	s.readMu.Lock()
	defer s.readMu.Unlock()
	maps.DeleteFunc(s.reads, func(_ string, r repofiles.Repo) bool { return r.Unread != "" })
}

// unseen are the views read now that no earlier list read.
func (s *reposState) unseen(views []repoView) []repoView {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(views), func(v repoView) bool { return !v.Read() || s.seen[v.Repo] })
}

// canonicalViews puts views in canonical owner/name order, which is the order
// --json, the event stream and every summary line use whatever order the
// reader listed them in: only the human output moves the hint's repository
// first (spec §Output).
func canonicalViews(views []repoView) []repoView {
	slices.SortStableFunc(views, func(a, b repoView) int {
		return strings.Compare(repoSortKey(a.Repo), repoSortKey(b.Repo))
	})
	return views
}

// repoSortKey is the string a repository is ordered and compared by: its
// canonical owner/name, or the name itself when it is not one, so an entry
// that names no repository still sorts and compares somewhere.
func repoSortKey(repo string) string {
	if c, err := task.CanonicalRepo(repo); err == nil {
		return c
	}
	return repo
}

// repoProviderOf is the git provider this machine's config records for a
// repository, "" when it lists none. A view carries the provider the reader
// found it by, so this is what a caller reads one out of the config itself for:
// a repository no read reached (unreadRepos, init_policy_migrate.go), whose
// name is only a name until the config says which host it is on.
func repoProviderOf(lc *localcfg.Config, repo string) string {
	if lc == nil {
		return ""
	}
	return lc.Repos[repoConfigKey(lc, repo)].Provider
}

// repos is this run's enrolled repositories, and the admit patterns the
// reader could not list. It reads every file the run's stages need
// (updateExtraPaths): the list is read once, so a stage that asked for a path
// of its own would otherwise be answered out of views read before it asked.
func (e *initEngine) repos(ctx context.Context) ([]repoView, []string) {
	views, patterns := enrolledRepos(ctx, enrolledIn{LC: e.lc, Memo: &e.reposState, Reads: &e.reposState, ExtraPaths: updateExtraPaths, InRun: true, PublishedLayer: true})
	var throttled []time.Time
	for _, v := range views {
		if v.Throttle != nil {
			throttled = append(throttled, v.Throttle.Until)
		}
	}
	e.sayThrottle(throttled)
	return views, patterns
}

// reportRepos records the lines a stage or a step after the loop reports under
// its own name (C1). A stage reports while the stage loop runs, and the loop
// reads the same lines back off the stage and prints them under its header
// (RepoLines, printRepoLines); a step reports with no loop running and has no
// stage to carry them, so its lines are the run's notices (notices). The two
// are told apart here, by the run's own phase (inStages), because a stage's
// lines are on its result and must never be the document's notices twice.
func (e *initEngine) reportRepos(name string, lines []initflow.RepoLine) {
	if e.r.inStages {
		e.reposState.report(name, lines)
		return
	}
	e.reposState.notice(name, lines)
}

// printRepoLines is the loop's OnRepos: one line per repository, printed under
// the stage's header in the run's own account — "<repo>: <state>: <detail>",
// the hint's repository first and the rest in the order the lines came
// (hintFirst, spec §Output).
//
// The hint is the working directory's own repository, which is why the order
// is decided here and not in the loop: it is the one thing about these lines
// that is a fact about where the run was started, and the document and the
// feed, built from the same slice in canonical order, never move with it.
func (e *initEngine) printRepoLines(lines []initflow.RepoLine) {
	w := e.r.stageDetail()
	for _, ln := range hintFirst(e.r.o.repoHint, lines) {
		if ln.Detail == "" {
			fmt.Fprintf(w, "%s: %s\n", ln.Repo, ln.State)
			continue
		}
		fmt.Fprintf(w, "%s: %s: %s\n", ln.Repo, ln.State, ln.Detail)
	}
}

// notices is the lines the run's steps after the stage loop reported, in the
// order they were reported, as the document's `notices` member and the stream's
// `notice` lines carry them (R12, R19). A step has no stage of its own, so its
// own name is on every line; a stage's lines are not here at all, because the
// stage's result already carries them (`repos`) and a reader would otherwise
// count every repository twice.
func (e *initEngine) notices() []initflow.Notice {
	held := e.redaction()()
	e.reposState.mu.Lock()
	defer e.reposState.mu.Unlock()
	var out []initflow.Notice
	for _, rep := range e.reposState.steps {
		for _, ln := range rep.lines {
			out = append(out, initflow.Notice{
				Step:   rep.name,
				Repo:   redactHeld(held, ln.Repo),
				State:  ln.State,
				Detail: redactHeld(held, ln.Detail),
			})
		}
	}
	return out
}

// redactHeld is one line with every value the run holds taken out of it, in the
// word the log and the loop's own lines use (report.Redacted). The loop redacts
// a stage's lines as it records them (reposOf) and the run's notices are built
// here, from lines a step reported about the same repositories: a reader of the
// document and of the feed reads the two side by side, so both are redacted with
// the run's values and neither can carry one the other hides (F6).
func redactHeld(held []string, s string) string {
	for _, v := range held {
		if v != "" {
			s = strings.ReplaceAll(s, v, report.Redacted)
		}
	}
	return s
}

// hintFirst is lines with the hinted repository's own line first and the rest
// in the order they came: the human output's order, where the working
// directory is a hint and nothing else (spec §Guiding principles).
//
// lines is never modified -- the --json document and the event stream are
// built from the same slice and keep the canonical order -- so a move copies,
// and a hint that names no line (or already names the first) answers the
// slice as it stands.
func hintFirst(hint string, lines []initflow.RepoLine) []initflow.RepoLine {
	i := slices.IndexFunc(lines, func(l initflow.RepoLine) bool { return repoSortKey(l.Repo) == repoSortKey(hint) })
	if i <= 0 {
		return lines
	}
	out := make([]initflow.RepoLine, 0, len(lines))
	out = append(out, lines[i])
	out = append(out, lines[:i]...)
	return append(out, lines[i+1:]...)
}

// serviceMoves is what a stage says once it changed the credentials service or
// a value it serves from: the repository list and lift's plan were read through
// the service as it was, and what it refused is read again through the new one. A
// preview changes nothing and says nothing.
func (e *initEngine) serviceMoves() {
	if e.r.o.planOnly {
		return
	}
	e.moved = true
	e.r.projects = nil // a lookup that failed before the move is asked again
	e.reposState.forget()
	// Lift's plan is read again only where it holds a repository it could not
	// read: any other would print the same lines.
	if e.lift != nil && (e.lift.p == nil || e.lift.p.unread || e.lift.p.skip != "") {
		e.lift.forget()
	}
}

// afterServiceMoves registers a re-check for the reread stage. It runs once,
// in registration order, and only when the service moved, with the repositories
// first read after the move.
func (e *initEngine) afterServiceMoves(name string, fn func(ctx context.Context, fresh []repoView) error) {
	e.rechecks = append(e.rechecks, recheck{name: name, fn: fn})
}

type recheck struct {
	name string
	fn   func(ctx context.Context, fresh []repoView) error
}

// rereadStage runs the re-checks in a slot of its own: the credentials-service
// stage is skipped when the image is current, so a hook inside it would miss a
// git copy that wrote while the service did not move.
type rereadStage struct{ e *initEngine }

func newRereadStage(e *initEngine) *rereadStage { return &rereadStage{e: e} }

func (rereadStage) Name() string                 { return initflow.Reread }
func (rereadStage) SelfConfirming()              {}
func (rereadStage) Verify(context.Context) error { return nil }
func (rereadStage) Left() initflow.Left {
	return initflow.Left{Stage: initflow.Reread, Kind: initflow.LeftCommand, Text: selfCommand() + " update"}
}

func (s *rereadStage) Check(context.Context) (initflow.Status, error) {
	if !s.e.moved || len(s.e.rechecks) == 0 {
		return initflow.Status{State: initflow.Skipped, Detail: "the credentials service did not move"}, nil
	}
	return initflow.Status{State: initflow.Todo, Detail: "reads the repositories again"}, nil
}

func (s *rereadStage) Plan(context.Context, initflow.Env) (initflow.Plan, error) {
	return initflow.Plan{Detail: "reads the repositories again"}, nil
}

func (s *rereadStage) Apply(ctx context.Context, env initflow.Env) (initflow.Outcome, error) {
	e := s.e
	e.rereadEnv = env
	views, _ := e.repos(ctx)
	fresh := e.reposState.unseen(views)
	checks := e.rechecks
	e.rechecks = nil
	if len(fresh) == 0 {
		return initflow.Outcome{Detail: "no repository was read after the move: re-checks skipped"}, nil
	}
	// A re-check that fails must not stop the ones after it nor the stages that
	// wait on this one: only a hold, a billing pause, a gate or agent refusal
	// or a cancelled run is not a warning; the loop gives those the owner's
	// remedy and a non-zero exit.
	var hold error
	warned := false
	for _, c := range checks {
		err := c.fn(ctx, fresh)
		var needs *initflow.NeedsYouError
		var agent *initflow.AgentError
		var gated *initflow.GatedError
		var billing *initflow.BillingPausedError
		switch {
		case err == nil:
		case ctx.Err() != nil || errors.As(err, &agent) || errors.As(err, &gated):
			return initflow.Outcome{}, err
		case errors.As(err, &needs) || errors.As(err, &billing):
			if hold == nil {
				hold = err
			}
		default:
			cause := redactHeld(e.redact, oneLine(err.Error()))
			e.r.withheld(recheckWarning(c.name, cause), fmt.Sprintf("the %s re-check failed: %s", c.name, cause))
			warned = true
		}
	}
	if hold != nil {
		return initflow.Outcome{}, hold
	}
	out := initflow.Outcome{Changed: true, Warned: warned,
		Detail: fmt.Sprintf("read %d repositories after the move", len(fresh))}
	// A warned re-check keeps its Detail on the screen beside the warning.
	if !warned {
		out.Summary = fmt.Sprintf("read %d %s after the move", len(fresh), plural(len(fresh), "repository", "repositories"))
	}
	return out, nil
}

// recheckWarning is the screen line: the re-check's name and as much of the
// cause as fits; the log line beside it carries the whole.
func recheckWarning(name, cause string) string {
	msg := fmt.Sprintf("%s re-check failed: %s", name, cause)
	if r := []rune(msg); len(r) > 140 {
		msg = string(r[:137]) + "..."
	}
	return msg
}
