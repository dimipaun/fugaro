package orchestrator

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/task"
)

// TaskMismatch is what a stored task and the intent of its run disagree about,
// and "" where they agree. The words are a closed set.
type TaskMismatch string

const (
	MismatchNoTask TaskMismatch = "no-task"
	MismatchTask   TaskMismatch = "task"
	MismatchTitle  TaskMismatch = "title"
	MismatchKind   TaskMismatch = "kind"
	MismatchRecipe TaskMismatch = "recipe"
	MismatchEngine TaskMismatch = "engine"
	MismatchBase   TaskMismatch = "base"
)

// TaskMismatches is the whole vocabulary.
var TaskMismatches = []TaskMismatch{MismatchNoTask, MismatchTask, MismatchTitle, MismatchKind, MismatchRecipe, MismatchEngine, MismatchBase}

// StatesTask reports whether the attempt's intent says what its task has to be.
// One from before schema 10 states no kind and no digest.
func (s Spec) StatesTask() bool { return s.Kind != "" || s.TaskDigest != "" }

// Mismatch holds a stored task to what the attempt's intent states: its digest
// first, and then, in the task's own fields, the kind, the pull request, the
// recipe, the engine and the base. digest is of the exact bytes ts was read
// from. It is the one comparison, the resident launcher's and the credentials
// service's.
func (s Spec) Mismatch(ts *task.Spec, digest string) TaskMismatch {
	follows := ts.Branch != "" || ts.PR != 0 || ts.PreviousRun != ""
	reads := !follows && len(ts.ReviewPRs) == 1 && ts.ReviewPRs[0] == s.PR
	kind := false
	switch s.Kind {
	case IntentReview:
		kind = ts.Mode == recipe.ModeReview && reads
	case IntentJudge:
		kind = ts.Mode == recipe.ModeEvaluate && reads
	case "", IntentRun, IntentFollowUp, IntentRebase:
		kind = follows == (s.PR != 0) && ts.PR == s.PR && (s.Kind == "" || follows == (s.Kind != IntentRun)) &&
			len(ts.ReviewPRs) == 0 && ts.Mode != recipe.ModeReview
	}
	switch {
	case s.TaskDigest == "":
		return MismatchNoTask
	case digest != string(s.TaskDigest):
		return MismatchTask
	case ts.TitleLine() == "":
		return MismatchTitle
	case !kind:
		return MismatchKind
	case !s.runsRecipe(StoredRecipe(ts)):
		return MismatchRecipe
	case ts.Engine != s.Engine:
		return MismatchEngine
	case s.Base != TaskBase(ts):
		return MismatchBase
	}
	return ""
}

// runsRecipe reports whether name is what the intent's recipe resolves to: the
// name itself, or the repository's own copy of it. An item that names none runs
// what its repository's agent.recipe says, which no intent states.
func (s Spec) runsRecipe(name string) bool {
	return s.Recipe == "" || name == s.Recipe || slices.ContainsFunc(config.Providers, func(kind string) bool {
		return name == recipe.CopyName(s.Recipe, kind, s.Repo)
	})
}

// StoredRecipe is the name of a task's recipe: a task that carries none runs the
// catalog's default.
func StoredRecipe(ts *task.Spec) string {
	if ts.Recipe == nil {
		return recipe.DefaultName
	}
	return ts.Recipe.Name
}

// TaskBase is the base branch a task is launched on. Its own field is empty for
// the default one, which the ref then names.
func TaskBase(ts *task.Spec) string {
	return cmp.Or(ts.BaseBranch, ts.Ref, config.DefaultBaseBranch)
}

// OpenAttempt is the attempt of s that names runID and has not reported: its id
// and its spec, with what its intent pinned.
func OpenAttempt(s State, runID string) (string, Spec, bool) {
	for _, it := range s.Intents {
		if it.RunID == runID && it.Outcome == "" {
			w, _ := s.Item(IntentItem(it.ID))
			return it.ID, intentSpec(w, it), true
		}
	}
	return "", Spec{}, false
}

// ReadRunState reads the node of one project whose open intent names runID: the
// state node and each imported plan of every orchestrator, and the backlog. It
// is the zero State where no node does, and an error where none does and a node
// could not be read. That is a list of the orchestrators, and for each of them a
// list of its plans and one read a node.
func ReadRunState(ctx context.Context, db ShardDB, project, role, runID string) (State, error) {
	ids, err := NodeIDs(ctx, db)
	if err != nil {
		return State{}, err
	}
	ids = slices.DeleteFunc(ids, func(id string) bool { return id == project || projectOf(id) != project })
	ids = append([]string{project}, ids...)
	type node struct {
		id    string
		shard Shard
	}
	plans, errs := make([][]string, len(ids)), make([]error, len(ids))
	together(len(ids), func(i int) { plans[i], errs[i] = PlanNames(ctx, db, ids[i]) })
	nodes := []node{{project, ShardBacklog}}
	for i, id := range ids {
		nodes = append(nodes, node{id, ShardState})
		for _, name := range plans[i] {
			nodes = append(nodes, node{id, PlanShard(name)})
		}
	}
	states, unread := make([]State, len(nodes)), make([]error, len(nodes))
	together(len(nodes), func(i int) { states[i], unread[i] = ReadShard(ctx, db, nodes[i].id, role, nodes[i].shard) })
	for _, s := range states {
		if _, _, ok := OpenAttempt(s, runID); ok {
			return s, nil
		}
	}
	return State{}, errors.Join(append(errs, unread...)...)
}

// together does n reads, a few at a time: a launch waits for them.
func together(n int, do func(i int)) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for i := range n {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			do(i)
		})
	}
	wg.Wait()
}
