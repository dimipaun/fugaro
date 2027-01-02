package credsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/task"
)

// A run ID that an open intent names starts only as that intent says, whoever
// asks (ST2 of docs/orchestrator-reliability). The rule for an intent that
// states less is in docs/orchestrator-reliability/state-v10.md.

// intentRefusal is a run refused for what its intent says: a word of
// identitywire's closed set. The audit line and the answer carry it.
type intentRefusal struct {
	code string
	err  error
}

func refusedByIntent(code string, err error) error { return &intentRefusal{code: code, err: err} }

func (e *intentRefusal) Error() string { return e.err.Error() }
func (e *intentRefusal) Unwrap() error { return e.err }

// said is the refusal's fixed text, which quotes nothing of the ask.
func (e *intentRefusal) said() string {
	r, _ := identitywire.IntentReason(e.code)
	return r
}

// askedTask is the stored task of the run an ask is for, handed to the scope
// check beside the ask, as withProjects hands it the project lookup.
type askedTask struct {
	// read answers the task and the digest of its exact bytes. It is called only
	// where an intent states a task.
	read func(ctx context.Context) (task.Spec, string, error)
	// ticket says the ask itself names what the run's identity is signed, so the
	// ask is held to the task too. The launch route signs from the task.
	ticket bool
	// unread is told of a person's run whose intent could not be looked up.
	unread func(error)
}

type askedTaskKey struct{}

func withAskedTask(ctx context.Context, t askedTask) context.Context {
	return context.WithValue(ctx, askedTaskKey{}, t)
}

// storedTask reads a run's task.json for a route that has not read it. One that
// is missing or is not a task is its zero value, which no intent names.
func (s *Server) storedTask(slug, run string) func(ctx context.Context) (task.Spec, string, error) {
	return func(ctx context.Context) (spec task.Spec, digest string, err error) {
		tasks, ok := s.cfg.ConfigObjects.(launchTasks)
		if !ok {
			return spec, "", errors.New("this service reads no runs bucket")
		}
		raw, _, err := tasks.ReadMax(ctx, "runs/"+slug+"/"+run+"/task.json", maxTaskBytes)
		if err != nil && !errors.Is(err, blobx.ErrNotExist) {
			return spec, "", err
		}
		// Lenient, as on the launch route (F5): the digest is what binds it.
		if json.Unmarshal(raw, &spec) != nil {
			spec = task.Spec{}
		}
		return spec, task.Digest(raw), nil
	}
}

// intentUnread logs a run that is let through unjudged: it may be the caller's
// own, and the state that would say so could not be read.
func (s *Server) intentUnread(slug, run string) func(error) {
	return func(err error) {
		s.log.Warn("credsvc: the orchestrators' state could not be read, so a run was not held to an intent", "repository", slug, "run", run, "error", err)
	}
}

// heldToIntent refuses an ask for a run that an open intent names unless the
// intent says so. A run that none names is the caller's own and needs none, and
// a state nobody could read is today's answer for it: the run is the caller's.
func (c orchestratedScope) heldToIntent(ctx context.Context, caller IdentityCaller, ask identitywire.TicketRequest) error {
	state, err := c.record.State(ctx, ask.Run)
	if err != nil {
		if t, ok := ctx.Value(askedTaskKey{}).(askedTask); ok && t.unread != nil {
			t.unread(err)
		}
		return nil
	}
	attempt, spec, named := orchestrator.OpenAttempt(state, ask.Run)
	if !named {
		return nil
	}
	if !askNamesTheItemsRepo(ask.Slug, spec.Repo) {
		return refusedByIntent(identitywire.IntentRepository, errors.New("the run's intent is another repository's"))
	}
	if !spec.StatesTask() {
		// An intent from before schema 10: its daemon may be a release behind and
		// its run under way while `fugaro update` goes on.
		return nil
	}
	if _, err := orchestrator.ReissuableAttempt(state, attempt, ask.Run); err != nil {
		return refusedByIntent(identitywire.IntentClosed, err)
	}
	return taskIsTheIntents(ctx, caller, ask, spec)
}

// taskIsTheIntents holds the run's stored task to an intent that states one.
func taskIsTheIntents(ctx context.Context, caller IdentityCaller, ask identitywire.TicketRequest, spec orchestrator.Spec) error {
	fault := func(err error) error {
		return &OrchestratedFault{ScopeFault: &ScopeFault{What: "the run's stored task", Err: err}, Caller: caller}
	}
	t, ok := ctx.Value(askedTaskKey{}).(askedTask)
	if !ok {
		return fault(errors.New("the ask came with no reader of its task"))
	}
	stored, digest, err := t.read(ctx)
	if err != nil {
		return fault(err)
	}
	if what := spec.Mismatch(&stored, digest); what != "" {
		return refusedByIntent("intent-"+string(what), fmt.Errorf("the run's stored task and its intent differ: %s", what))
	}
	if t.ticket && !asksItsTask(caller, ask, stored) {
		return refusedByIntent(identitywire.IntentAsk, errors.New("the ask is not for the run's stored task"))
	}
	return nil
}

// asksItsTask reports whether a ticket's ask names what the launch route would
// sign from the task itself.
func asksItsTask(caller IdentityCaller, ask identitywire.TicketRequest, stored task.Spec) bool {
	branch, ok := launchBranch(stored)
	return ok && ask.Branch == branch && slices.Equal(ask.PullRequests, launchPRs(stored)) && ask.Workflow == stored.Workflow &&
		// The orchestrator's ask names no context repository at all (D3136).
		(caller.Class == identitywire.ClassOrchestrator || slices.Equal(ask.ContextRepos, launchContextRepos(stored)))
}
