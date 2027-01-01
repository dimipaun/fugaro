package cli

// The launch's read of CI (docs/known-failing-tests): what the gate writes on
// the task, and when it refuses.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testreg"
)

// knownFailuresTimeout bounds the whole CI read: a launch never hangs on it.
const knownFailuresTimeout = time.Minute

// readKnownFailures reads CI through a person's minted token; a test swaps it.
var readKnownFailures = func(ctx context.Context, env *cloudEnv, repo, workflow, branch string) (testreg.Failures, error) {
	ci, clean, err := actionsReader(env, repo)
	if err != nil {
		return testreg.Failures{}, err
	}
	f, err := testreg.Latest(ctx, ci, repo, workflow, branch)
	return f, clean(err)
}

// actionsReader reads repo's GitHub Actions, and clean takes its token out of an error.
func actionsReader(env *cloudEnv, repo string) (ci *github.Actions, clean func(error) error, err error) {
	serviceURL := configuredCredentialsServiceURL(env.lc)
	// A resident container knows the service from its published record alone.
	if serviceURL == "" && env.launchService != nil {
		serviceURL = configuredCredentialsServiceURL(env.launchService)
	}
	if serviceURL == "" {
		return nil, nil, errors.New("this installation has no credentials service")
	}
	owner, name, ok := gitprov.SplitRepo(repo)
	if !ok {
		return nil, nil, errors.New("the repository is not owner/name")
	}
	appID := ""
	if r, ok := env.localRepo(repo); ok {
		appID = r.GitHubAppID
	}
	present, alternate := personMintTokens(func(ctx context.Context) (personMint, error) {
		return serviceReadIdentity(ctx, serviceURL, "CI is read")
	})
	// The daemon and the resident service read as the orchestrator (D5417).
	id := env.ciIdentity
	if id == nil {
		id = env.identity
	}
	if id != nil {
		present = func(ctx context.Context) (string, error) { return id(ctx, serviceURL) }
		alternate = nil
	}
	tokens := &github.PersonActionsTokens{URL: serviceURL, Repository: repo, AppID: appID, IDToken: present, AlternateIDToken: alternate}
	ci, err = github.NewActions(github.ActionsOptions{Owner: owner, Repo: name, Token: tokens, BaseURL: serviceReadGitHubAPIURL})
	if err != nil {
		return nil, nil, err
	}
	return ci, func(err error) error {
		if tok := tokens.HeldToken(); err != nil && tok != "" && strings.Contains(err.Error(), tok) {
			return errors.New(strings.ReplaceAll(err.Error(), tok, "[redacted]"))
		}
		return err
	}, nil
}

// knownFailuresOver is the gate's refusal; the daemon holds on it (D5416).
type knownFailuresOver struct {
	error
	by string
}

func (e *knownFailuresOver) Unwrap() error { return e.error }

// ciRead is one read of CI, shared by every run of one launch.
type ciRead struct {
	f   testreg.Failures
	err error
}

// knownFailuresGate writes spec.KnownFailures afresh from CI, whatever the task
// held, and refuses a repository with more failing tests than its limit. Only
// fix_ci is inherited. CI that cannot be read warns and launches with no list.
func knownFailuresGate(ctx context.Context, env *cloudEnv, o *runOptions, slug string, spec *task.Spec, warn io.Writer) error {
	if !gatesKnownFailures(ctx, spec) {
		// A launch that gates none reads nothing, so it carries no list: one a
		// repeat or a retry adopted from the stored task is the job account's
		// own writing, and the runner reads the field whatever the recipe.
		spec.KnownFailures = nil
		return nil
	}
	fix, err := inheritsFixCI(ctx, env, o, slug, spec)
	if err != nil {
		return err
	}
	spec.KnownFailures = nil
	if fix {
		spec.KnownFailures = &task.KnownFailures{FixCI: true}
		return nil
	}
	o.ciUnread = true
	co, _, _, _, _, err := launchWorkflowShape(ctx, env, spec)
	if err != nil {
		warnNoList(warn, "fugaro.yaml not read", err)
		return nil
	}
	if co == nil {
		return nil
	}
	k := co.Workflows[spec.Workflow].KnownFailures
	if k == nil {
		o.ciUnread = false
		return nil
	}
	if p := env.repoProvider(spec.Repo, co); p != gitprov.KindGitHub {
		warnNoList(warn, "CI not read", errors.New("only GitHub Actions is supported"))
		return nil
	}
	branch := co.Git.BaseBranch
	key := spec.Repo + "\x00" + k.Workflow + "\x00" + branch
	r, ok := o.ciReads[key]
	if !ok {
		timeout := knownFailuresTimeout
		if o.ciLeft != nil {
			timeout = min(timeout, *o.ciLeft)
		}
		rctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		start := time.Now()
		r.f, r.err = readKnownFailures(rctx, env, spec.Repo, k.Workflow, branch)
		if o.ciLeft != nil {
			*o.ciLeft -= time.Since(start)
		}
		if o.ciReads == nil {
			o.ciReads = map[string]ciRead{}
		}
		o.ciReads[key] = r
	}
	switch {
	case errors.Is(r.err, github.ErrNoPersonActions):
		fmt.Fprintln(warn, "fugaro: warning: the credentials service is older than this release; launching with no known failures")
		return nil
	case r.err != nil:
		warnNoList(warn, "CI not read", r.err)
		return nil
	case r.f.Unnamed:
		fmt.Fprintf(warn, "fugaro: warning: CI is red on %s but names no failing test; launching with no known failures\n", oneLineCLI(branch))
		return nil
	}
	o.ciUnread = false
	limit := config.DefaultKnownFailuresMax
	if k.Max != nil {
		limit = *k.Max
	}
	if n := len(r.f.Tests); n > limit {
		fix := "fix CI, or launch the fix with --fix-ci"
		if spec.Resumes != "" {
			fix = "fix CI, then resume (or cancel)"
		}
		return &knownFailuresOver{
			error: userErr("CI has %d failing tests on %s (max %d): %s", n, oneLineCLI(branch), limit, fix),
			by:    fmt.Sprintf("%d failing CI tests on %s (max %d)", n, oneLineCLI(branch), limit),
		}
	}
	var names []string
	for _, name := range r.f.Tests {
		if usableTestName(name) {
			names = append(names, name)
		}
	}
	if len(names) > 0 {
		spec.KnownFailures = &task.KnownFailures{Commit: r.f.Commit, RanAt: r.f.RanAt, Tests: names}
		if (task.KnownFailures{Commit: r.f.Commit}).Problem() != "" {
			spec.KnownFailures.Commit = ""
		}
		fmt.Fprintf(warn, "fugaro: %d tests already failing in CI; the run leaves them alone\n", len(names))
	}
	return nil
}

// sameKnownFailures reports whether two lists excuse the same tests; the commit
// and the time they were read at change with every CI run.
func sameKnownFailures(a, b *task.KnownFailures) bool {
	read := func(k *task.KnownFailures) (bool, []string) {
		if k == nil {
			return false, nil
		}
		return k.FixCI, slices.Sorted(slices.Values(k.Tests))
	}
	aFix, aTests := read(a)
	bFix, bTests := read(b)
	return aFix == bFix && slices.Equal(aTests, bTests)
}

// usableTestName is whether task.Validate takes name. A cut or cleaned name
// would match nothing, so an unusable one is left out.
func usableTestName(name string) bool {
	return name != "" && len(name) <= task.MaxKnownFailureBytes && utf8.ValidString(name) &&
		!strings.ContainsFunc(name, func(r rune) bool { return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' })
}

func warnNoList(warn io.Writer, what string, err error) {
	cause := []rune(oneLineCLI(err.Error()))
	// A refusal names its fix last, so the cut keeps the tail: cutting the head
	// would drop the one part a person can act on (the login fix, say).
	if len(cause) > 60 {
		cause = append([]rune{'.', '.', '.'}, cause[len(cause)-57:]...)
	}
	fmt.Fprintf(warn, "fugaro: warning: %s (%s); launching with no known failures\n", what, string(cause))
}

// gatesKnownFailures is false for a launch that changes no code to verify: a
// review, a rebase or a run that delivers files (D5415).
func gatesKnownFailures(ctx context.Context, spec *task.Spec) bool {
	if len(spec.ReviewPRs) > 0 || (spec.Mode != "" && spec.Mode != recipe.ModeImplement) {
		return false
	}
	r, _ := launchRecipeForLevels(ctx, spec)
	return r == nil || (r.Mode == recipe.ModeImplement && !recipe.UsesRebase(r))
}

// inheritsFixCI is whether this launch fixes CI: it says so, or its stored task,
// the run it follows or the run --continues names did (D5413).
func inheritsFixCI(ctx context.Context, env *cloudEnv, o *runOptions, slug string, spec *task.Spec) (bool, error) {
	if o.fixCI || (spec.KnownFailures != nil && spec.KnownFailures.FixCI) {
		return true, nil
	}
	var from []*runstore.Store
	// The run's own stored task, the one a repeated --run-id and the daemon's
	// re-issue keep: its fix_ci is inherited as a resume's is, never its list.
	if spec.RunID != "" {
		from = append(from, runstore.Open(env.bucket.Bucket, slug, spec.RunID))
	}
	if spec.PreviousRun != "" {
		from = append(from, runstore.Open(env.bucket.Bucket, slug, spec.PreviousRun))
	}
	if o.continues != "" {
		cslug, id, err := locateRun(ctx, env, o.continues)
		if err != nil {
			return false, err
		}
		from = append(from, runstore.Open(env.bucket.Bucket, cslug, id))
	}
	for _, s := range from {
		prev, err := s.ReadTask(ctx)
		if errors.Is(err, runstore.ErrNotFound) || corruptObject(err) {
			continue
		}
		if err != nil {
			return false, remote(err)
		}
		if prev.KnownFailures != nil && prev.KnownFailures.FixCI {
			return true, nil
		}
	}
	return false, nil
}

// restampKnownFailures rewrites a --retry's stored task with what was just
// read: a run's job account can write task.json, so its list is never trusted.
func restampKnownFailures(ctx context.Context, env *cloudEnv, s *runstore.Store, spec *task.Spec, warn io.Writer) error {
	have, err := s.ReadTask(ctx)
	if err != nil {
		return remote(err)
	}
	a, err1 := json.Marshal(have.KnownFailures)
	b, err2 := json.Marshal(spec.KnownFailures)
	if err := errors.Join(err1, err2); err != nil || string(a) == string(b) {
		return err
	}
	// A launch may be going before its launch.json is written, and a run is held
	// to the task it was launched with, so its task is never rewritten.
	started, err := startedOrStarting(ctx, env, s)
	if err != nil || started {
		return err
	}
	if err := heldByClaimedLaunch(ctx, env, s, s.RunID()); err != nil {
		return err
	}
	have.KnownFailures = spec.KnownFailures
	if have.KnownFailures != nil {
		// The runner upgrades to this release, which reads the field.
		have.CLIVersion = releaseVersion()
		if err := refuseBelowRunnerFloor(ctx, env, s.Slug(), have, warn); err != nil {
			return err
		}
	}
	if err := s.WriteTask(ctx, have); err != nil {
		return remote(err)
	}
	return nil
}
